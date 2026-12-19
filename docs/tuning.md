# Tuning live: file, hot reload, panel

[← Back to the README](../README.md)

## Settings file (`-config`)

`-config settings.yaml` changes the settings of the profiles, the amp presets and the default values of the effects, without touching the code. **Everything the file does not specify keeps its hard-coded value**: an empty file changes nothing. Without `-config`, nothing is read.

```sh
./audioprofile -dump-config > settings.yaml   # all current settings, ready to edit
# (keep only what you change, or keep everything)
ffmpeg -loglevel error -i music.mp3 -f s16le -ar 44100 -ac 2 - \
  | ./audioprofile -config settings.yaml -profile rock \
  | ffplay -f s16le -ar 44100 -ac 2 -nodisp -
```

```yaml
profiles:
  rock:                          # a preset profile: only the keys written change
    compression: {ratio: 4}
    saturation: {drive: 8}
  dark-jazz:                     # a new name: one more profile, usable with -profile
    base: jazz                   # (optional) starts from a preset profile
    bands:
      - {type: highshelf, freq: 8000, gain: -3}
amps:
  crunch: {drive: 11}
fx:
  delay: {time: 350, pingpong: true}   # defaults of -fx delay; the command line wins
```

- **Merging**: the fields of a section (`compression`, `saturation`, `limiter`…) are merged with the values of the profile; the bands of `multiband` are merged band by band, from the lowest to the highest (a list shorter than the profile only changes the first bands: the following ones keep their starting value, and `{}` leaves a band unchanged); the `bands` list of the equalizer is **replaced as a whole**. `enabled: false` removes a stage (`compression`, `saturation`, `multiband`, `limiter`), `width: 0` removes the widening. A stage that the profile does not have starts from neutral values (compressor: −20 dBFS, 2:1, 10 ms, 100 ms, 6 dB knee; limiter: −1 dBFS, 5 ms, 100 ms).
- **Validation**: unknown keys, unknown band types and out-of-bounds values (gain, frequency beyond Nyquist, ratio, ceiling…) are refused with a message, for all the profiles of the file even if they are not used.
- **Amps**: `-cabinet` enables the cabinet even if the file disables it; without `-cabinet`, the file decides.
- `-list` and `-list-amps` also show the names defined by the file. The complete, commented example is [audioprofile.example.yaml](../audioprofile.example.yaml).

### Hot reload (`-watch`)

With `-watch`, the file is watched: when it is saved, the new settings apply **during playback**, without restarting or clicking. This is how to tune by ear: edit, save, listen.

```sh
ffmpeg -loglevel error -i music.mp3 -f s16le -ar 44100 -ac 2 - \
  | ./audioprofile -config settings.yaml -watch -profile rock \
  | ffplay -f s16le -ar 44100 -ac 2 -nodisp -
# other terminal: edit settings.yaml, save → "-config settings.yaml: reloaded" on the error output
```

- **No click**: the new chain is first warmed up on the last 2 seconds already processed (filters, compressor envelopes, AGC, delay lines), then a 30 ms crossfade goes from the old to the new output, on the same instant of the signal. The stream keeps the length of the source and no latency is added. Each change costs, once, 25 to 55 ms of computation (`rock` and `radio-hits` profiles, measured).
- **What is reloaded**: the profiles, amps and `-fx` default values of the file. The chosen profile or amp, `-intensity` and the list of `-fx` stay those of the command line.
- **Invalid file** (broken YAML, out-of-bounds value, missing profile): the error is reported on the error output and **the previous settings stay**. Fixing the file is enough. The two-step saving of some editors (file emptied then filled) is tolerated: we wait for the file to be stable for 250 ms.
- **Listening delay**: the output is written in packets of 8 KB (46 ms), but ffplay reads about 1 s ahead and the pipe holds a little: the setting is heard with this delay (see `-ab-delay` for the same topic).
- **Limits**: a tail longer than 2 s (very long reverb, echo with strong feedback) restarts from what the history allows to rebuild. `-watch` is incompatible with `-ab` and `-target-lufs`, which read the whole stream before outputting.

On the library side, `Profile.Settings()` returns the complete settings of a profile (a copy to modify freely) and `ApplyProfileSettings` applies them: `ApplyProfile(src, …, p, i)` is equivalent to `ApplyProfileSettings(src, …, p.Settings(), i)`. `NewSwitcher(src, rate, channels, build)` returns a stream whose chain is replaced hot with `Swap(build)` (safe from another goroutine): this is what `-watch` does, and what a tuning panel would plug into.


### Source level (`level_offset`)

With a source level (`-level`, [Keeping the source level](profiles.md#keeping-the-source-level)), each profile removes at the output what it adds to the loudness. This offset is set per profile, from −24 to 24 LU:

```yaml
profiles:
  radio-hits:
    level_offset: 4.8
```

A new profile takes that of its `base`, or 0 without a base. In the panel, the header chooses the "Source level" and the "Level" section sets the compensated offset; the "Offset" column of the measurements says whether it is right (aim for 0).

## Tuning panel (`-serve`)

`-serve 127.0.0.1:8080` opens a small local server and a page of sliders: you tune the profile, the amp and the effects **while listening**, without editing a file. Each change applies during playback, without a click (same mechanism as `-watch`).

![The tuning panel on the radio-hits profile: VU meters, loudness with the output held at −16 LUFS, and before / after spectrum with the equalizer curve, then the profile sliders](audioprofile-web.png)

```sh
# loop a track to tune at leisure
ffmpeg -loglevel error -stream_loop -1 -i music.mp3 -f s16le -ar 44100 -ac 2 - \
  | ./audioprofile -serve 127.0.0.1:8080 -profile rock \
  | ffplay -f s16le -ar 44100 -ac 2 -nodisp -
# audioprofile writes "tuning panel: http://127.0.0.1:8080/": open this address
```

- **What you tune**: the profile (equalization bands to add, remove or change type, compressor, limiter, saturation, stereo width, multiband compression) or the amp (drive, stages, bias, tone, cabinet), the intensity, and the effects chain (adding, removing, order, enabling and parameters of each). You can change profile or amp in the page; a stage absent from a profile is enabled by its checkbox.
- **Measurements**: at the top of the page, what the chain does, seen **before and after** the processing and updated about twenty times per second:
  - **VU meters** per channel (RMS level, peak with its hold, clipping indicator);
  - the momentary (400 ms) and short-term (3 s) **loudness** in LUFS, and their output − input difference in LU;
  - the **spectrum** in 64 bands (20 Hz to 20 kHz, logarithmic scale), the input in gray and the output in color, with, on top of it, on its own axis (± 24 dB), the **equalizer curve** in force: you see the effect of a band setting while you make it. The "equalizer curve" checkbox hides it; it only exists for a profile (not for an amp or the original).

  With `-serve`, the measurements are plugged in automatically. In your own program, create two `Meter`s (see [Continuous measurement](measurement.md#continuous-measurement-meter)), wrap the source with the first and the processed stream with the second, then `Tuner.SetMeters(in, out)` before serving: the page receives the frames through an event stream (`GET /api/meters`, Server-Sent Events) and hides the section if the `Backend` does not measure. The peak is a sample peak, not an inter-sample peak.
- **Comparing**: the "Original (A/B)" checkbox switches off all the processing without touching the settings. It does not equalize the levels itself, and the louder one often seems better. With a profile, first set "Source level" to the loudness of your files (the page reminds you while it is "unknown"): the output then comes back close to that level. Measured with `radio-hits` on eight tracks, output compared with the original:

  | "Source level" | Offset |
  |----------------|--------|
  | unknown, non-normalized tracks | from −2.9 to +5.5 LU |
  | −15, tracks normalized to −15 | from −1.0 to +1.2 LU |
  | −11, tracks normalized to −11 | from −1.5 to +0.5 LU |

  The remaining offset is read in the "Offset" column of the measurements. With an output ceiling (`-ceiling`), the processed version can lose a little more level than the original, which is capped but otherwise untouched. The command also has [`-ab`](cli.md), which equalizes the loudness but alternates by itself and reads the whole track before playing.
- **Keeping a setting**: "Export" gives the YAML of the profile or the amp (to paste into the `-config` file) and the equivalent command line, effects included.
- **Start**: the starting state is that of the command line, `-config` included. Without `-profile` or `-amp`, you start without processing and choose in the page.
- **Refused settings**: an out-of-bounds value (or two incompatible parameters, such as `depth` larger than `delay` of a chorus) is shown in red and changes nothing of what you hear.
- **Sliders**: frequencies and durations on a logarithmic scale. A value typed outside the slider widens the slider; only the server judges. Sends are limited to about one every 140 ms, because each change replays 2 s of signal (see `-watch`).
- **Security**: the server has no password. It is made for a loopback address (`127.0.0.1`): it then refuses requests whose host is not `localhost`, `127.0.0.1` or `::1` (DNS rebinding) or whose origin is foreign, and only accepts modifications as JSON. It can only tune the sound of this process, it writes no file. Do not expose it on a network.
- **Output loudness** (header, next to "Source level"): `off` or a target in LUFS, with a range (± dB) once a target is set. It is the closed-loop regulation of `-out-lufs` / `Pipeline.OutputLUFS` ([how it works](profiles.md#steering-the-output-level)). Under the loudness table the page shows **the correction the regulation has added** to its starting gain, against its range (`Regulation: +2.2 dB of ±6 dB`), in the warning color and with "at its limit" when it cannot go further. The correction is kept when you change the chain, and starts again from zero when you switch the regulation off and on. The export reminds the target. "Original" (A/B) is not regulated.
- An output ceiling (`-ceiling`, `Pipeline.Ceiling`) is not set in the page: the starting one stays in place whatever the setting, and the export reminds it. The "Ceiling" slider of a profile's limiter therefore has no effect above it. The original (A/B) is capped too: the ceiling is the last stage in every case.
- `-serve` is incompatible with `-watch` (the panel and the file would correct each other), `-ab` and `-target-lufs`. `-serve 127.0.0.1:0` picks a free port.
