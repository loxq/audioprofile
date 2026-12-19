# audioprofile

**Composable** audio processing blocks for Go, a few well-judged presets, and the tooling to tune and debug them: a test command, a settings file that reloads hot, and a web panel of sliders.

Everything happens **on the fly** on `io.Reader`s: you plug in a PCM stream, you get another `io.Reader` back, without loading the file in memory. The blocks chain together.

[![The audioprofile tuning panel tuning the radio-hits profile: VU meters, loudness and before / after spectrum ("Source level" at −15 LUFS, "Output loudness" held at −16 LUFS, with the correction the regulation applies shown under the loudness table) with the equalizer curve dotted, then the sliders for the bands, the compressor, the limiter and the stereo width](docs/audioprofile-web.png)](docs/tuning.md#tuning-panel--serve)

*The tuning panel (`-serve`) during playback, on the `radio-hits` profile: VU meters, loudness and before / after spectrum with the equalizer curve, and the profile sliders, applied live.*

## Quick start

```sh
go get github.com/loxq/audioprofile
```

**A preset profile** on a file:

```go
package main

import (
	"io"
	"os"

	"github.com/loxq/audioprofile"
)

func main() {
	in, _ := os.Open("music.raw") // s16le PCM, 44.1 kHz, stereo
	defer in.Close()

	out, _ := os.Create("music_rock.raw")
	defer out.Close()

	// Rock profile at 80% of its intensity
	io.Copy(out, audioprofile.ApplyProfile(in, 44100, 2, audioprofile.Rock, 0.8))
}
```

**Chained blocks**: each takes an `io.Reader` and returns another.

```go
r := audioprofile.HighPassFilter(src, 44100, 2, 80, 2) // cuts below 80 Hz
r = audioprofile.Compressor(r, 44100, 2, audioprofile.CompressorSettings{ThresholdDB: -18, Ratio: 3, AttackMs: 10, ReleaseMs: 120, KneeDB: 6})
r = audioprofile.Reverb(r, 44100, 2, audioprofile.ReverbSettings{RoomSize: 0.4, Mix: 0.15})
r = audioprofile.Limiter(r, 44100, 2, audioprofile.LimiterSettings{CeilingDB: -1}) // peaks under −1 dBFS
```

**Try it by ear**, without writing code, with the command and `ffmpeg`:

```sh
go build -o audioprofile ./cmd/audioprofile

ffmpeg -loglevel error -i music.mp3 -f s16le -ar 44100 -ac 2 - \
  | ./audioprofile -profile rock \
  | ffplay -f s16le -ar 44100 -ac 2 -nodisp -
```

To **tune live** with the panel (sliders, VU meters, loudness, spectrum), loop the track and add `-serve`; the address of the panel is printed on the error output:

```sh
ffmpeg -loglevel error -stream_loop -1 -i music.mp3 -f s16le -ar 44100 -ac 2 - \
  | ./audioprofile -serve 127.0.0.1:8080 -profile rock \
  | ffplay -f s16le -ar 44100 -ac 2 -nodisp -
```

`./audioprofile -list` gives the profiles, `-list-amps` the amps, `-list-fx` the effects. See [the command](docs/cli.md).

## Input / output format

**16-bit signed little-endian interleaved** PCM (s16le). No header is handled: no WAV, no other container, only the raw data. A possible incomplete frame at the end of the stream is ignored.

All the entry points take the same basic parameters:

| Parameter    | Description                                                              |
|--------------|--------------------------------------------------------------------------|
| `src`        | Interleaved s16le PCM stream                                             |
| `sampleRate` | Sample rate in Hz (e.g. `44100`)                                         |
| `channels`   | Number of channels (1 = mono, 2 = stereo…). A value < 1 is brought back to 1 |

If `sampleRate <= 0`, the stream is returned as is. One filter state is kept per channel, so mono, stereo and multichannel all work.

## The blocks

| Block | What it does |
|-------|--------------|
| [`ApplyProfile`](docs/profiles.md), [`ApplyProfileToTarget`](docs/profiles.md#steering-the-output-level) | a **preset profile** (Rock, Pop, Jazz…, tube amp, **radio** profiles) with an adjustable intensity; the second one regulates the output loudness on a target in LUFS |
| [`Equalizer`](docs/blocks.md#parametric-equalizer), `HighPassFilter`, `LowPassFilter`, `NotchFilter` | parametric equalizer with free bands, Butterworth filters, notch |
| [`BassBoost`, `MidBoost`, `TrebleBoost`](docs/blocks.md#single-band-presets) | single-band presets, set by a single intensity |
| [`Compressor`](docs/blocks.md#compressor), [`ParallelCompressor`](docs/blocks.md#parallel-compression), [`MultibandCompressor`](docs/blocks.md#multiband-compressor) | dynamics compression: simple, parallel, per band |
| [`Limiter`](docs/blocks.md#limiter) | look-ahead peak limiter: guaranteed ceiling |
| [`Gate`](docs/blocks.md#gate--expander), [`DeEsser`](docs/blocks.md#de-esser), [`TransientShaper`](docs/blocks.md#transient-shaper) | reduction of background noise and sibilants, shaping of attacks |
| [`TubeAmp`](docs/blocks.md#tube-amp), [`Exciter`](docs/blocks.md#exciter), [`LoFi`](docs/blocks.md#lo-fi) | color: tube saturation, harmonics in the treble, old media |
| [`Chorus`, `Flanger`](docs/blocks.md#chorus-and-flanger), [`Delay`](docs/blocks.md#delay-echo), [`Reverb`](docs/blocks.md#reverb) | modulation, echo, reverb |
| [`StereoWidth`](docs/blocks.md#stereo-widener), [`Crossfeed`](docs/blocks.md#crossfeed-for-headphones) | stereo image: mid/side widening, crossfeed for headphones |
| [`MeasureLoudness`, `NormalizeLoudness`, `Alternate`](docs/measurement.md) | EBU R128 loudness, normalization, A/B comparison at equal loudness |
| [`Meter`](docs/measurement.md#continuous-measurement-meter) | continuous measurement of a stream: VU meters, loudness, spectrum, for a display or monitoring |
| [`Switcher`](docs/streaming.md#the-switcher) | **hot** chain change, without a click |

## Tune and debug

- **[The command](docs/cli.md)**: a profile or an amp, inline effects (`-fx`), an A/B comparison at equal loudness (`-ab`), loudness measurement and setting (`-loudness`, `-target-lufs`), output loudness held on the fly (`-out-lufs`).
- **[A YAML settings file](docs/tuning.md)** (`-config`): change the profiles, the amps and the default values of the effects without touching the code. With `-watch`, the file is **reloaded hot**: edit, save, listen.
- **[A web panel](docs/tuning.md#tuning-panel--serve)** (`-serve`): sliders on the profile, the amp and the effects, applied during playback, with A/B toggle, export of the setting as YAML, and live **VU meters, loudness and before / after spectrum** with the equalizer curve on top.

```sh
ffmpeg -loglevel error -stream_loop -1 -i music.mp3 -f s16le -ar 44100 -ac 2 - \
  | ./audioprofile -serve 127.0.0.1:8080 -profile rock \
  | ffplay -f s16le -ar 44100 -ac 2 -nodisp -
# open the address printed on the error output
```

## In a streaming program

The same pieces as the command, without the command: the processed stream is an `io.Reader`, and the panel tunes the chain while it flows.

```go
cfg, _ := config.Load("settings.yaml")
pl := live.Pipeline{Profile: "rock", Intensity: 1, Rate: 44100, Channels: 2, FX: []string{"delay:time=300"}}
build, _ := pl.Build(cfg)

sw := audioprofile.NewSwitcher(src, pl.Rate, pl.Channels, build) // read sw: the processed stream
tuner, _ := live.NewTuner(cfg, pl, sw)
url, stop, _ := panel.Serve("127.0.0.1:8080", tuner) // the panel, to keep in development
defer stop()
```

Details, packages and advice for production: [In a streaming program](docs/streaming.md). For a **Go → Icecast web radio**, a complete, tested example shows where to slot in between the decoder and the encoder, with a profile per show: [examples/webradio](examples/webradio/README.md).

## Repository layout

```
.                  the processing, the profiles, the Switcher, the loudness measurement (no external dependency)
fx/                registry of effects by name: fx.Parse("delay:time=300")
config/            YAML settings file
panel/             web tuning panel
live/              Pipeline, hot reload (Watch), Tuner (panel plugged on a Switcher)
cmd/audioprofile/  the test command
docs/              the detailed documentation
examples/webradio/  a Go → Icecast web radio: playlist, decoding, per-show processing, encoding, title announcements
```

## Documentation

| Document | Contents |
|----------|----------|
| [Preset profiles](docs/profiles.md) | the profiles, the intensity, the radio profiles, the processing chain |
| [The blocks](docs/blocks.md) | each processing: signature, parameters, behavior, examples |
| [Loudness, normalization, A/B](docs/measurement.md) | EBU R128 measurement, normalization, comparison at equal loudness |
| [The command](docs/cli.md) | all the options of `audioprofile` |
| [Tuning live](docs/tuning.md) | settings file, hot reload, web panel |
| [In a streaming program](docs/streaming.md) | the packages, the `Switcher`, plugging everything together, production |
| [Go reference](https://pkg.go.dev/github.com/loxq/audioprofile) | the documentation of the packages and their runnable examples (`go doc`, pkg.go.dev) |
| [Memory and load](docs/memory.md) | what the chain consumes, measured over a long broadcast |
| [Peaks after mp3 encoding](docs/mp3-peaks.md) | by how much the output exceeds the ceiling once encoded, and the setting to use |
| [Known limits](docs/limits.md) | what is not done, what has not been validated by ear |
| [Tests](docs/tests.md) | what each test checks |

## Limits

The settings of the profiles are **starting points checked by measurement**, not by ear. Only the s16le format is handled. `-ab`, `-target-lufs` and `NormalizeLoudness` work in memory (about 60 MB per minute of stereo at 44.1 kHz). Full list: [Known limits](docs/limits.md).

```sh
go test ./...
```

## License

[MIT](LICENSE) © 2026 Adrien Loxq.
