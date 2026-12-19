# In a streaming program

[← Back to the README](../README.md)

audioprofile is made to be **imported**: the processing is a series of `io.Reader → io.Reader` functions, with no global state or hidden goroutine. The `audioprofile` command is only a test tool built on top of it, and the tuning tooling (YAML file, hot reload, web panel) is provided as separate packages so that your program can embed it in development and do without it in production.

## The packages

```
.                  package audioprofile: the processing (equalizer, dynamics, effects, amp, profiles), the
                   Switcher (hot chain change) and the loudness measurement. No external dependency.
fx/                registry of effects by name: fx.Parse("delay:time=300"), parameters, bounds, validation
config/            YAML settings file: load, validate, merge with the default values, write
panel/             web tuning panel: HTTP server, embedded page, types and schema of the sliders
live/              assembly for live tuning: Pipeline (the requested chain), Watch (file reload),
                   Tuner (panel plugged on a Switcher)
cmd/audioprofile/  the test command: options, A/B comparison, loudness measurement, -serve, -watch
```

The dependencies go in one direction only: `cmd` → `live` → (`panel`, `config`, `fx`) → `audioprofile`.

- `panel` only knows the library: it does not know what a setting means. It is `live.Tuner` (which implements `panel.Backend`) that checks the states received from the page and changes the chain.
- `config` and `fx` only depend on the library (`config` uses `fx` for the default values of the effects).
- The only external dependency is `gopkg.in/yaml.v3`, pulled in by `config` (so by `live` and `cmd`): importing `audioprofile`, `fx` or `panel` adds nothing to your binary.

## Plugging in the processing

The processed stream is an `io.Reader`: you read `sw`, you write wherever you want. The panel tunes the chain while the stream flows.

```go
cfg, _ := config.Load("settings.yaml") // "" or nil: the default values
pl := live.Pipeline{Profile: "rock", Intensity: 1, Rate: 44100, Channels: 2, FX: []string{"delay:time=300"}}
build, _ := pl.Build(cfg)

sw := audioprofile.NewSwitcher(src, pl.Rate, pl.Channels, build) // the processed stream: read sw
tuner, _ := live.NewTuner(cfg, pl, sw)
url, stop, _ := panel.Serve("127.0.0.1:8080", tuner) // the panel, to keep in development
defer stop()
// or: stop, _ := live.Watch("settings.yaml", sw, pl, live.WatchOptions{Logf: log.Printf})
```

- `live.Pipeline` describes the chain (a profile **or** an amp, then effects in the format of `fx.Parse`, then an optional loudness regulation, `OutputLUFS`, then an optional output ceiling, `Ceiling`). `Build(cfg)` checks it and returns the function that `NewSwitcher` and `Swap` expect.
- `OutputLUFS` (with `OutputRangeDB`) regulates the output loudness in a closed loop ([details](profiles.md#steering-the-output-level)). **Set `LevelState`** to a new `&audioprofile.LevelState{}`, once per stream, before building the first chain: `Build`, `Watch`, `Tuner` and your own `Swap`s then share it, and the level does not jump when the chain changes ([why](#the-switcher)). `Pipeline` is copied by value, so the state is set on the one you start from.
- `live.Watch` reloads the file when it changes; `panel.Serve` opens the panel. Both go through `Switcher.Swap`. They are mutually exclusive in the command (the panel and the file would correct each other), not in the library: it is up to you to decide.
- The panel server has no password. Only listen on a loopback address (`127.0.0.1`); see [Tuning live](tuning.md#tuning-panel--serve) for what it refuses.

## In a web radio (Go → Icecast)

If your program already decodes files and re-encodes to Icecast, the processing stage slots in **between the decoder and the encoder**, where the sound is PCM:

```
schedule ──▶ decoding ──▶ [ Switcher: profile + effects ] ──▶ encoding ──▶ Icecast
                                     ▲
              at the start of each track: Swap to the show's profile
```

- **A single continuous stream**: give the `Switcher` a single reader that chains the decoded tracks, not one reader per file. The AGC, the compressor and the limiter thus keep their state from one track to the next, and nothing is flushed at each end of file.
- **A profile per show**: at a track or show change, `Switcher.Swap` (with `live.Pipeline.Build`) changes the chain without a click; an identical profile costs nothing.
- **A fixed format**: the library does not resample. Files with the same sample rate and the same number of channels, decoded as s16le, are what you need.
- **The pacing**: the stream must go out at real-time pace (a decoder reads much faster than the music plays). The example does this before the processing.

A complete, tested example, with ffmpeg, a real Icecast protocol and title announcements: [examples/webradio](../examples/webradio/README.md).

## Seeing what the chain does: the measurements

The panel displays VU meters, the loudness and the spectrum, before and after the processing. Two `Meter`s around the chain are enough: one on the source, one on the processed stream.

```
source ──▶ [input Meter] ──▶ Switcher (chain) ──▶ [output Meter] ──▶ encoder
                │                                          │
                └──── Tuner.SetMeters ─────────────────────┘ ──▶ panel (measurements page)
```

```go
pl := live.Pipeline{Profile: "rock", Intensity: 1, Rate: 44100, Channels: 2}
build, _ := pl.Build(nil)

in, out := audioprofile.NewMeter(44100, 2), audioprofile.NewMeter(44100, 2)
sw := audioprofile.NewSwitcher(in.Wrap(src), 44100, 2, build)
processed := out.Wrap(sw) // this is the stream you read and send to the encoder

tuner, _ := live.NewTuner(nil, pl, sw)
tuner.SetMeters(in, out) // before panel.Serve
```

The same `Meter`s serve for **monitoring in production**, without a page: read `Snapshot` from time to time to detect silence (`PeakDBFS` at the floor for too long), clipping (`ClipCount` increasing) or loudness drift (`ShortTermLUFS`). A `Meter` costs less than one percent of a core per stream and never interrupts the stream.

## Keeping the level of the files

If your files are normalized to a known level (a setting specific to each station), pass it to the chain: `live.Pipeline{Level: -15, …}`, or `ApplyProfileAtLevel`. It is preserved from one profile to the next. See [Keeping the source level](profiles.md#keeping-the-source-level).

## The Switcher

`NewSwitcher(src, rate, channels, build)` returns a stream whose chain is replaced hot with `Swap(build)`.

- **No click**: the new chain is first warmed up on the last 2 seconds already processed (filters, compressor envelopes, AGC, delay lines); its output is discarded. Then a 30 ms crossfade goes from the old output to the new one, on the same instant of the signal.
- **No latency added**, and the stream keeps exactly the length of the source.
- **Cost**: a change replays 2 s of signal, i.e. 25 to 55 ms of computation (`rock` and `radio-hits` profiles, measured). Do not trigger it at every frame: the panel limits its sends to about one every 140 ms.
- **Concurrency**: `Read` must be called by a single goroutine at a time; `Swap` can be called from any other. A change requested during a crossfade waits for its end; two changes requested before one is taken into account: only the last counts.
- **Limit**: a tail longer than 2 s (very long reverb, echo with strong feedback) restarts from what the history allows to rebuild.
- **Loudness regulation across a change**: the regulation of [`ApplyProfileToTarget`](profiles.md#steering-the-output-level) is slow (seconds), so 2 s of replay do not bring it up to date: a new chain would start from its starting gain and the level would drop by the whole correction (−2.1 dB measured with a 3 dB correction). Create one `audioprofile.LevelState` per stream and give it to every chain you build (`LevelTarget{State: st}`): the new chain starts from the correction the old one had reached, and the level does not move at the change (0.00 dB measured in the same case).

```go
st := &audioprofile.LevelState{} // one per stream
build := func(src io.Reader) io.Reader {
	return audioprofile.ApplyProfileToTarget(src, 44100, 2, audioprofile.RadioHits.Settings(), 1, -15,
		audioprofile.LevelTarget{LUFS: -16, State: st})
}
sw := audioprofile.NewSwitcher(src, 44100, 2, build)
sw.Swap(build) // for example after a change of settings: the correction is kept
```

## In production

The panel, `Watch` and `config` are only for tuning and debugging. Once the settings are found:

- keep a fixed chain: `audioprofile.ApplyProfile(src, rate, channels, audioprofile.Rock, 1)`, or the blocks assembled by hand (see [The blocks](blocks.md)), or profile settings kept in Go (`Profile.Settings()` then `ApplyProfileSettings`);
- the panel's export ("Export") gives the YAML of the tuned profile and the equivalent command line;
- `fx.Parse` remains useful in production to build an effects chain from a text or a configuration of your application;
- before an mp3 encoding, keep some margin: `live.Pipeline{Ceiling: -3, …}` caps the whole chain; the −1 dBFS of the `radio-*` profiles is not enough below 320 kbit/s ([Peaks after mp3 encoding](mp3-peaks.md)).

## Plugging another engine into the panel

`panel.Serve` and `panel.Handler` take a `panel.Backend`: five methods (`Schema`, `State`, `Apply`, `Preset`, `Export`). `live.Tuner` is an implementation of it for the chains of this repository; if your program has its own notion of a chain, implement the interface and keep the page, the server and their protections.
