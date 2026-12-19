# Example: a Go → Icecast web radio with sound processing

[← Back to the README](../../README.md)

This example shows **where to slot** audioprofile into a web radio: a scheduled playlist is decoded, processed by a profile (which can change from one show to the next), re-encoded to mp3 and pushed to Icecast, with the announcement of the current title.

```
 your program                       audioprofile                      your program
┌──────────────────────┐        ┌──────────────────────┐         ┌──────────────────────────┐
│ schedule ──▶ decoding │ ─ PCM ▶│ Switcher             │ ─ PCM ─▶│ mp3 encoding ──▶ Icecast │
│  (next track)         │        │  profile, compressor,│         │  (ffmpeg in the example) │
│                       │        │  limiter, effects…   │         └──────────────────────────┘
└─────────┬─────────────┘        └──────────▲───────────┘                    
          │ at the start of each track:     │ Swap, no click
          └─ profile of the track ──────────┘     + title announcement (Icecast admin)
```

The processing slots in **between your decoder and your encoder**, where the sound is PCM. Your files are already normalized (same codec, same bitrate, same sample rate): there is nothing to resample, and the processing stage is only there for color and protection (equalization, compression, limiter).

## Try it

You need `ffmpeg` (with `libmp3lame`) and a running Icecast server, for example your distribution's `icecast2` package with its source password.

```sh
go run ./examples/webradio \
  -playlist playlist.txt \
  -output icecast://source:PASSWORD@127.0.0.1:8000/live \
  -admin-password ADMIN-PASSWORD \
  -config settings.yaml
```

Listen to `http://127.0.0.1:8000/live`: the titles show up at each track and the profile changes with the list. Without Icecast, `-output output.mp3` writes a file to try it out.

### The list

One path per line. `#profile: name` applies to the following tracks (a bare `#profile:` goes back to the default profile), and what follows the first vertical bar is the announced title. Relative paths are relative to the list.

```text
# the morning
#profile: radio-talk
news.mp3 | The news
column.mp3

#profile: radio-hits
music/a.mp3 | Artist - Title
music/b.mp3
```

The profiles are those of the library (`radio-talk`, `radio-hits`, `tube`…) or those of your `-config` file ([the format](../../docs/tuning.md)). An unknown profile is reported and the chain keeps the previous one.

### The options

| Option | Role |
|--------|------|
| `-playlist` | the track list |
| `-output` | `icecast://source:pw@host:8000/mount`, or an `.mp3` file |
| `-bitrate` | mp3 bitrate (128k by default) |
| `-rate`, `-channels` | format of the processed stream: 44100 Hz, 2 channels (must be that of your files) |
| `-config`, `-profile`, `-intensity`, `-fx` | custom profiles, default profile (empty: no processing), intensity, effects after the profile |
| `-level -15` | level of your files in LUFS, preserved by the profiles ([details](../../docs/profiles.md#keeping-the-source-level)); 0: not compensated |
| `-out-lufs -16` | loudness regulated at the output, whatever the track and the show's profile: a slow gain (at most 1 dB/s up, 2 dB/s down) steered by the loudness measured after the limiter, which carries on across profile changes ([details](../../docs/profiles.md#steering-the-output-level)); with `-level` the start is calibrated; 0: not regulated |
| `-out-range 12` | with `-out-lufs`: how far the correction may go from its starting gain, in dB (6 by default) |
| `-ceiling -3` | output ceiling in dBFS, to keep headroom before the mp3 encoding ([which value for which `-bitrate`](../../docs/mp3-peaks.md)); 0: no ceiling added |
| `-admin-user`, `-admin-password` | Icecast administration: announces the current title (empty: no announcement) |
| `-panel 127.0.0.1:8080` | opens the tuning panel on the stream going to Icecast, with its VU meters, its loudness and its before / after spectrum |
| `-loop` | replay the list when it is finished (true by default) |
| `-retry` | pause before restarting the encoder if it stops (3 s) |

## What the example does, and what you take over

Three pieces of code are worth taking over; the rest is ffmpeg plumbing that you already have:

- **`trackSource`** ([source.go](source.go)): chains the decoded tracks into **a single continuous PCM stream**. This is what lets the chain live from one track to the next: the AGC, the compressor and the limiter keep their state, and nothing is flushed at each end of file. It calls `onTrack` when a track enters the chain, skips a track that does not open (a radio does not stop for a broken file), and always returns whole frames.
- **`applyProfile`** ([radio.go](radio.go)): at the start of each track, switches the chain to the requested profile with `Switcher.Swap` (`live.Pipeline.Build`), without a click, and does nothing if the profile is already in place. With the panel open, the change goes through `live.Tuner` so that the panel stays consistent.
- **The title announcement** ([icecast.go](icecast.go)): Icecast's `/admin/metadata?mode=updinfo`, off the sound path. At startup, the first title is announced before the encoder is connected: Icecast refuses it, so the announcement is retried for a while.

The two places where your program plugs in are small interfaces:

<!-- doccheck:skip -->
```go
type scheduler interface{ Next(ctx context.Context) (Track, bool) }                 // the next track
type opener func(ctx context.Context, path string) (io.ReadCloser, error)           // s16le PCM sound of the track
```

Replace the list with your scheduler and the ffmpeg decoder with your Go decoder: `options.hooks` takes both. The encoder and the push to Icecast are handled here by ffmpeg (`-f mp3 icecast://…`), a single process that receives the processed PCM; if you already have your own encoder and Icecast client, plug them on the output of the `Switcher` (`io.Copy(yourEncoder, sw)`).

The program restarts the encoder if it stops (Icecast restarted, network cut) and resumes where the list is, like a live radio: the sound of the outage is lost.

## Good to know

- **Regulating the loudness.** `-level` preserves the level on average (an offset per profile); `-out-lufs` holds it: the output loudness is measured and the gain corrected, over seconds, so that a quiet track and a loud one, or two shows with different profiles, come out at the same level. The correction is carried across the profile changes. It is a short-term loudness (3 s) held on the target: on the tracks measured, a whole track ends within about 0.3 LU above it with a calibrated start (`-level`), and a change of level between tracks takes 17 to 19 s to be absorbed ([details](../../docs/profiles.md#steering-the-output-level)). It is not the integrated loudness of each track.
- **The level.** The profiles change the loudness. Give the level of your files with `-level` to preserve it (to within about 1.5 LU at intensity 1, see [Preset profiles](../../docs/profiles.md#keeping-the-source-level)).
- **The announced title** arrives when the track enters the chain; listeners hear it a little later, by the size of the encoder and Icecast buffers.
- **The chaining** does not open the next track in advance: the decoder start-up (a few tens of milliseconds) is absorbed by the buffers. For a chaining without any hiccup, open the next one while the current one plays.
- **No crossfade** between two tracks: they are put end to end.
- The panel has no password: it is only listened on a loopback address. With it, the schedule wins over your settings at each profile change.

## Tests

```sh
go test ./examples/webradio
```

The end-to-end tests (which need `ffmpeg` with `libmp3lame`, and are skipped otherwise) run the real chain against a fake Icecast that speaks enough protocol for ffmpeg to connect to it, at 10 times real time. They check: the authentication and the headers of the source, **a different profile per track measured in the received mp3** (+9 dB between `quiet` and `loud`), the announcement of titles in order (the first one is retried), a broken or missing file skipped without being announced, an unknown profile that leaves the previous one, the encoder restarted when the connection is cut, and a panel setting that changes the sound sent. The unit tests cover the list, the chaining of tracks, the real-time pacing and the announcement.

I also tried it against a real Icecast 2.4.4 locally: the stream is received and listenable, the titles show up, and the level changes between the two tracks as expected.
