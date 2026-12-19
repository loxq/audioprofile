# Peaks after mp3 encoding

[← Back to the README](../README.md)

The [limiter](blocks.md#limiter) bounds the samples of the PCM it returns. The mp3 encoding then transforms the signal: once decoded, it can exceed this ceiling, and even full scale (0 dBFS). A player that decodes to 16 bits then clips these samples.

**In short:** before an mp3 encoding, the −1 dBFS ceiling of the `radio-*` profiles is not enough below 320 kbit/s. Lowering the ceiling reduces the overshoots, at the cost of some loudness. A *true peak* limiter would not change much.

## What was measured

Eight tracks (the three in `testdata/` and five others, not versioned), from −19.1 to −7.7 LUFS before processing, run through the seven `radio-*` profiles at intensity 1, i.e. **56 files per cell**. Each file is encoded with libmp3lame 3.100 (ffmpeg 6.1.1, constant bitrate, default settings), then decoded to floating point, where nothing is clipped. Everything is 44.1 kHz stereo.

Two ways of feeding the chain:

- **A**: the track as is, attenuated by 1 dB at decoding, without `-level`;
- **B**: the track brought to −11 LUFS by a fixed gain, with `-level -11`.

### With the current ceiling (−1 dBFS)

Each cell gives the maximum peak after decoding, then the number of files that exceed 0 dBFS.

| Bitrate    | A                 | B                 |
|------------|-------------------|-------------------|
| 96 kbit/s  | +2.4 dBFS (27/56) | +1.4 dBFS (27/56) |
| 128 kbit/s | +2.6 dBFS (23/56) | +1.8 dBFS (16/56) |
| 192 kbit/s | +2.0 dBFS (10/56) | +1.1 dBFS (8/56)  |
| 320 kbit/s | +0.1 dBFS (3/56)  | +0.2 dBFS (1/56)  |

Before encoding, the sample peak is at −1.00 dBFS. Few samples overshoot: in the most affected file, 0.0025% at 96 kbit/s, 0.0018% at 128 and 0.0005% at 192. The effect when listening has not been evaluated.

**The encoder also overshoots without processing.** The same tracks, encoded without going through the library (peaks of at most 0 dBFS before encoding), rise to +1.9 dBFS at 128 kbit/s, +1.0 at 160, +1.6 at 192, +0.9 at 256 and +0.6 at 320.

### With a lower ceiling

Input A.

| Bitrate    | −1 dBFS (current) | −2 dBFS           | −3 dBFS          |
|------------|-------------------|-------------------|------------------|
| 128 kbit/s | +2.6 dBFS (23/56) | +1.4 dBFS (8/56)  | +0.7 dBFS (2/56) |
| 160 kbit/s | +1.8 dBFS (13/56) | +0.7 dBFS (4/56)  | +0.2 dBFS (1/56) |
| 192 kbit/s | +2.0 dBFS (10/56) | +0.3 dBFS (2/56)  | −0.8 dBFS (0/56) |
| 256 kbit/s | +0.9 dBFS (9/56)  | −0.3 dBFS (0/56)  | −1.1 dBFS (0/56) |
| 320 kbit/s | +0.1 dBFS (3/56)  | −0.8 dBFS (0/56)  | −1.7 dBFS (0/56) |

Lowering the ceiling costs loudness: on average 0.35 LU at −2 dBFS and 0.8 LU at −3 dBFS.

### A *true peak* limiter?

It was simulated, outside the library: the profile's output is oversampled four times, limited again at −1 dBFS, then brought back to 44.1 kHz. The true peak before encoding (measured by ffmpeg, `ebur128=peak=true`) then drops from +1.5 to at most −0.8 dBFS, but overshoots remain after encoding: 19 files out of 56 at 128 kbit/s (at most +1.8 dBFS), 7 at 192 (+1.8), none at 320. Most of the overshoot comes from the encoding, not from the peaks between samples.

## Lowering the ceiling

From these measurements, starting points by bitrate:

| Encoder bitrate  | Ceiling |
|------------------|---------|
| 320 kbit/s       | −1 dBFS |
| 192 to 256 kbit/s | −2 dBFS |
| 128 to 160 kbit/s | −3 dBFS |

They do not guarantee the absence of overshoot: some remain below 256 kbit/s and, at 320, on 3 files out of 56 (+0.1 dBFS at most).

The output ceiling is set with `live.Pipeline.Ceiling`, specific to each stream, or with [`-ceiling`](cli.md#capping-the-output--ceiling) in the command:

```go
pl := live.Pipeline{Profile: "radio-hits", Intensity: 1, Rate: 44100, Channels: 2, Ceiling: -3} // 128 kbit/s stream
build, _ := pl.Build(nil)
sw := audioprofile.NewSwitcher(src, pl.Rate, pl.Channels, build)
io.Copy(out, sw)
```

No sample peak of the chain exceeds this ceiling, effects included, including when the source level is given (`Level`). On a profile with a limiter and no effects, this amounts to lowering its limiter, which is what was measured here. With another profile, an amp or effects, a limiter is added at the end of the chain: the ceiling is held, but these cases have not been measured after encoding.

Without the `live` package, lower the profile's limiter ceiling (`ProfileSettings.Limiter.CeilingDB`, or `limiter: {ceiling: -3}` in the [settings file](tuning.md)).

## The limits of the measurement

- Only the `radio-*` profiles are measured. The other profiles have no limiter without a source level; adding one to them also changes their automatic gain.
- A single encoder, at constant bitrate. Another encoder, a variable bitrate or other settings can give other figures.
- The lost loudness, the −2 and −3 dBFS ceilings and the 160 and 256 kbit/s bitrates are measured with input A only.
- Eight tracks of music, no speech.
