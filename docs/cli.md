# The `audioprofile` command

[← Back to the README](../README.md)


The tool ([cmd/audioprofile](../cmd/audioprofile/main.go)) reads s16le PCM on standard input and writes the result on standard output, so it slots directly into a pipe with ffmpeg.

```sh
go build -o audioprofile ./cmd/audioprofile    # or: go run ./cmd/audioprofile ...
```

```sh
# Listen to a track with the rock profile
ffmpeg -loglevel error -i music.mp3 -f s16le -ar 44100 -ac 2 - \
  | ./audioprofile -profile rock \
  | ffplay -f s16le -ar 44100 -ac 2 -nodisp -

# Produce a WAV file, with a half-dosed profile
ffmpeg -loglevel error -i music.mp3 -f s16le -ar 44100 -ac 2 - \
  | ./audioprofile -profile pop -intensity 0.5 \
  | ffmpeg -f s16le -ar 44100 -ac 2 -i - music_pop.wav

# Exaggerate a profile to hear it better (up to 3)
ffmpeg -loglevel error -i music.mp3 -f s16le -ar 44100 -ac 2 - \
  | ./audioprofile -profile rock -intensity 2 \
  | ffplay -f s16le -ar 44100 -ac 2 -nodisp -

# Broadcast processing: radio profile, half-dosed
ffmpeg -loglevel error -i music.mp3 -f s16le -ar 44100 -ac 2 - \
  | ./audioprofile -profile radio-hits -intensity 0.5 \
  | ffplay -f s16le -ar 44100 -ac 2 -nodisp -

# Tube amp: crunch preset, more pronounced (intensity 2)
ffmpeg -loglevel error -i music.mp3 -f s16le -ar 44100 -ac 2 - \
  | ./audioprofile -amp crunch -intensity 2 \
  | ffplay -f s16le -ar 44100 -ac 2 -nodisp -

# Compare without a pipe, with raw files
./audioprofile -profile jazz < music.raw > music_jazz.raw
```

| Option        | Default | Description                                                       |
|---------------|---------|-------------------------------------------------------------------|
| `-profile`    | —       | Profile to apply, including `radio-*` (`-profile` or `-amp` is required, except with `-fx`) |
| `-amp`        | —       | Tube amp preset: `clean`, `crunch` or `lead` (mutually exclusive with `-profile`) |
| `-cabinet`    | `false` | With `-amp`: adds the cabinet simulation (muffled sound on a full track) |
| `-intensity`  | `1`     | Profile or amp: `0` = no effect, `1` = full setting, up to `3` to exaggerate it |
| `-target-lufs` | —      | Brings the integrated loudness of the output to this value (from −70 to 0 LUFS); reads the whole stream |
| `-ceiling`    | —       | Sample peak ceiling, in dBFS (from −40 to 0): of the whole chain ([details](#capping-the-output--ceiling)), or of the normalization with `-target-lufs` (−1 if absent) |
| `-fx`         | —       | Adds an effect after the profile or the amp (repeatable; see [`-fx`](#adding-effects--fx)) |
| `-list-fx`    | —       | Prints the `-fx` effects and their parameters and exits |
| `-loudness`   | `false` | Prints on the error output the loudness (integrated, range, peak) of the original and the processed signal |
| `-ab`         | `false` | Alternates the original (A) and the processed signal (B), at equal loudness |
| `-ab-seconds` | `5`     | With `-ab`: duration of each segment, in seconds |
| `-ab-delay`   | `0`     | With `-ab`: delays the display of A / B by this number of seconds (player buffer) |
| `-rate`       | `44100` | Sample rate in Hz                                                 |
| `-channels`   | `2`     | Number of channels                                                |
| `-list`       | —       | Prints the available profiles and exits                           |
| `-list-amps`  | —       | Prints the available amp presets and exits                        |

## Tuning with the panel (`-serve`)

`-serve` opens a tuning panel in the browser: sliders on the profile, the amp and the effects, applied to the running stream, with the VU meters, the loudness and the before / after spectrum. Looping the track (`-stream_loop -1`) lets you tune without stopping; the address of the panel is printed on the error output.

```sh
ffmpeg -loglevel error -stream_loop -1 -i music.mp3 -f s16le -ar 44100 -ac 2 - \
  | ./audioprofile -serve 127.0.0.1:8080 -profile rock \
  | ffplay -f s16le -ar 44100 -ac 2 -nodisp -
```

Without `-profile` or `-amp`, you start without processing and choose in the page. `-serve` is incompatible with `-watch`, `-ab` and `-target-lufs`. The details are in [Tuning live](tuning.md#tuning-panel--serve).

## Keeping the source level (`-level`)

`-level -15` indicates that the input is at −15 LUFS: the profile returns it at that level ([details and accuracy](profiles.md#keeping-the-source-level)).

```sh
audioprofile -profile radio-hits -level -15 -loudness < input.raw > output.raw
```

`-level` is used with `-profile` (or `-serve`), not with `-amp`. The `-fx` effects come after the compensation and can move the level.

## Holding the output loudness (`-out-lufs`)

`-out-lufs -16` steers the loudness of the output toward −16 LUFS **on the fly**, whatever the track: a slow gain, corrected from the loudness measured after the limiter, at most 1 dB per second upward and 2 dB downward, never a jump. Nothing is read ahead, so it works in a pipe and with `-serve` and `-watch`, unlike `-target-lufs` (which normalizes the whole stream and reads it all before writing). [How it works, with its measurements and limits](profiles.md#steering-the-output-level).

```sh
# a stream leveled to −16 LUFS, without coloring it
audioprofile -out-lufs -16 < input.raw > output.raw

# a radio profile on files normalized to −15, with a calibrated start
audioprofile -profile radio-hits -level -15 -out-lufs -16 < input.raw > output.raw
```

- It works alone, with `-profile`, with `-amp` or with `-fx`. With a profile and `-level`, the starting gain is calibrated on the profile's offset; otherwise it starts at 0 dB and the correction does the work. On a 62 s track at −13.3 LUFS, with a target of −16, the integrated loudness of the output ends at −15.5 LUFS from an uncalibrated start (`-out-lufs -16` alone), and at −15.8 LUFS with `radio-hits` and `-level -13`: the shorter the track, the more the start counts.
- `-out-range 12` lets the correction go up to 12 dB from its starting gain (6 by default, 24 at most): widen it when the source is far from the target and the level of the files is not given. It is only used with `-out-lufs`.
- The effects (`-fx`) come before it: it regulates what they produce. The output ceiling (`-ceiling`) comes after.
- The value goes from −36 to −6 LUFS. `-out-lufs 0` is refused (0 would mean no regulation), as are `-target-lufs` and `-ab` with it: both already set the loudness.
- With `-serve`, the panel keeps the regulation when you change the settings, and "Original" is not regulated. The page has an "Output loudness" selector (off or a target, and its range) that starts at the command-line values, shows the correction applied, and "Export" reminds the target.

## Capping the output (`-ceiling`)

`-ceiling -3` guarantees that no sample peak of the output exceeds −3 dBFS, whatever the profile, the amp and the effects. It is the margin to keep before an mp3 encoding ([which value for which bitrate](mp3-peaks.md)).

```sh
audioprofile -profile radio-hits -ceiling -3 < input.raw > output.raw
```

The limiter of a profile is lowered to this value (it keeps its own if it is lower), and a last limiter covers the rest. Absent: no ceiling added (`-ceiling 0` without `-target-lufs` is refused, as it would do nothing). Under the ceiling, the signal is unchanged. With `-target-lufs`, `-ceiling` is the ceiling of the normalization, and `-1` if absent.

## Adding effects (`-fx`)

```sh
# A 4th-order (24 dB/octave) 80 Hz high-pass alone, without a profile
./audioprofile -fx hpf:freq=80,order=4 < music.raw > output.raw

# After a profile, several effects, in order: high-pass then low-pass
./audioprofile -profile rock -fx hpf:freq=60 -fx lpf:freq=14000,order=4 < music.raw > output.raw
```

`-fx name` or `-fx name:key=value,key=value` adds an effect **after the profile or the amp**, in the order the `-fx` appear. The option is repeatable, and **`-profile` becomes optional as soon as an `-fx` is given**. `./audioprofile -list-fx` prints the effects, their parameters and their default values.

| Effect | Parameters | Role |
|--------|------------|------|
| `crossfeed` | `strength` (0.6), `cutoff` (Hz, 700), `delay` (ms, 0) | crossfeed for headphones (stereo only) |
| `notch` | `freq` (Hz, required), `q` (0.1 to 1000, default 10) | narrow notch filter (mains hum) |
| `gate` | `threshold` (−50), `ratio` (4), `range` (dB, 30), `attack` (ms, 2), `release` (ms, 120) | gate / downward expander |
| `parcomp` | `threshold` (−30), `ratio` (8), `attack` (ms, 10), `release` (ms, 120), `makeup` (dB, 16), `mix` (0.3) | parallel compression |
| `deess` | `freq` (5000), `threshold` (dBFS, −30), `ratio` (4) | de-esser: attenuates sibilants above the threshold |
| `exciter` | `freq` (3000), `amount` (0.3), `drive` (dB, 20), `warmth` (0) | harmonics added to strong treble |
| `lofi` | `lowcut` (Hz, 100), `highcut` (Hz, 5000), `bits` (12), `samplerate` (Hz, 0), `wobble` (0.4), `drive` (dB, 4), `crackle` (0.3), `hiss` (0.2); 0 disables a part | lo-fi: an old medium (tape, magnetic tape, vinyl) |
| `chorus` | `delay` (ms, 18), `depth` (ms, 3), `rate` (Hz, 0.8), `voices` (3), `mix` (0.5) | chorus: modulated delayed voices |
| `flanger` | `delay` (ms, 2), `depth` (ms, 1.5), `rate` (Hz, 0.25), `feedback` (0.5), `mix` (0.5) | flanger: sweeping comb, with feedback |
| `delay` | `time` (ms, 350), `feedback` (0.4), `mix` (0.3), `damping` (Hz, 0 = none), `pingpong` (0 or 1) | echoes, with stereo ping-pong |
| `reverb` | `room` (0.5), `damping` (0.5), `width` (1), `predelay` (ms, 0), `mix` (0.25) | reverb (Freeverb), tail cut at the end of the stream |
| `transient` | `attack`, `sustain` (from −1 to 1, default 0) | transient shaper |
| `hpf` | `freq` (Hz, required), `order` (1 to 8, default 2) | Butterworth high-pass filter |
| `lpf` | `freq` (Hz, required), `order` (1 to 8, default 2) | Butterworth low-pass filter |

**Any `-fx` effect enables a soft ceiling** (knee at 0.8: peaks above about −1.9 dBFS are rounded): effects that add energy (attack, harmonics, reverb) could otherwise cause clipping, and the measurement does not distinguish an effect that is working from an inactive one. On a master whose peaks are already at 0 dBFS, this therefore touches up the peaks a little even with a neutral setting.

Parsing is strict: an unknown effect or parameter (the message lists the valid ones), a required parameter missing or given twice, a value that is not a finite number, or a frequency outside `]0, rate/2[` are errors. The effects are in the processing chain: `-ab`, `-loudness` and `-target-lufs` hear them (with `-ab`, the B side is named after the chain: `processed (flat + lpf:freq=3000)`).


## Comparing by ear (`-ab`)

```sh
ffmpeg -loglevel error -i music.mp3 -f s16le -ar 44100 -ac 2 - \
  | ./audioprofile -profile radio-hits -ab \
  | ffplay -nostats -loglevel error -f s16le -ar 44100 -ac 2 -nodisp -
```

(`-nostats` keeps ffplay's status line from mixing with the announcements below.)

The output alternates the **original (A)** for 5 s, then the **processed signal (B)** for 5 s, and so on, over the same music (we change source, not position). `-ab-seconds` sets the duration of the segments (`-ab-seconds 2` to compare faster). Before playing, the command prints on the error output the convention (A = original, B = processed), the duration of the segments and **the applied gain**: the louder side is attenuated so that both have the same loudness (LUFS, see [`MatchGains`](measurement.md#ab-comparison-at-equal-loudness)).

- **The current source is announced on the console**, with the time, at each change (in color if the error output is a terminal, unless `NO_COLOR` is set):

  ```
  A/B: processing the track, playback will start in a few seconds…
  A/B: A = original, B = processed (radio-hits); 5 s segments: A from 0 to 5 s, B from 5 to 10 s, etc.
  A/B: the processed signal is louder than the original: gain of -2.7 dB applied to B to equalize the loudness (the original is not modified).
  [0:00.0] A  original
  [0:05.0] B  processed (radio-hits)
  [0:10.0] A  original
  ```

  Each announcement goes out just before its segment is written, and the segments are written one by one: when the output is a pipe, the write blocks as soon as the pipe is full, which keeps the announcement in step with playback. **It stays ahead by about the player's buffer memory**: with a perfectly paced player and a 64 KB pipe, I measured 0.3 s of lead (the pipe alone); ffplay, which reads about 1 s ahead, should add as much (not measured with a real audio player). `-ab-delay 1` delays the display by 1 s to compensate; adjust it by ear. Redirect the error output (`2> /dev/null`) to not display them.
- **The whole stream is read and processed before the first note**: there are a few seconds of waiting, and the memory used is proportional to the duration of the track (measured: 232 MB for a track of 3 min 51 s, about 60 MB per minute of stereo at 44.1 kHz).
- Works with `-profile` as with `-amp`. With a profile without effect (`flat`, or intensity 0), the output is identical to the input, bit for bit.
- `-ab-seconds` and `-ab-delay` without `-ab` are an error.


## Measuring the loudness (`-loudness`)

```sh
ffmpeg -loglevel error -i music.mp3 -f s16le -ar 44100 -ac 2 - \
  | ./audioprofile -profile radio-hits -loudness \
  | ffplay -f s16le -ar 44100 -ac 2 -nodisp -
```

```
Loudness (EBU R128)            original  processed
  integrated (LUFS)               -13.3      -10.6
  range (LU)                        8.7        3.9
  sample peak (dBFS)               -0.2       -1.0
```

The table is printed on the error output at the end of the stream; the audio output is not modified (byte for byte). The measurement is done on the fly, without keeping the track in memory. To keep only the measurement, send the output to `/dev/null`: `… | ./audioprofile -profile radio-hits -loudness > /dev/null`. With `-ab`, the two whole streams are measured (not the alternation). A "—" signals an impossible measurement (silence, less than 400 ms of signal, less than 3 s for the range).


## Setting the loudness (`-target-lufs`)

```sh
# Bring a track to −14 LUFS (streaming), peaks limited to −1 dBFS
ffmpeg -loglevel error -i music.mp3 -f s16le -ar 44100 -ac 2 - \
  | ./audioprofile -profile flat -target-lufs -14 \
  | ffmpeg -f s16le -ar 44100 -ac 2 -i - music_14lufs.wav

# A radio profile, then the loudness set and displayed before / after
./audioprofile -profile radio-hits -target-lufs -16 -loudness < music.raw > output.raw
```

Error output on the medium track of `testdata/` (`sample02`), for the first command then for the second (`radio-hits`, `-target-lufs -16 -loudness`):

```
Normalization: integrated loudness -13.3 → -14.0 LUFS (target -14.0), gain of -0.7 dB before the limiter at -1.0 dBFS, limiter acted.
```

```
Normalization: integrated loudness -10.6 → -16.0 LUFS (target -16.0), gain of -5.4 dB before the limiter at -1.0 dBFS.
Loudness (EBU R128)            original  processed
  integrated (LUFS)               -13.3      -16.0
  range (LU)                        8.7        3.9
  sample peak (dBFS)               -0.2       -6.4
```

The "limiter acted" of the first output comes from the peaks of this track (−0.2 dBFS), higher than the −1 dBFS ceiling: even when lowering the loudness by 0.7 dB, the limiter touches up the spikes.

The normalization comes **after** the profile or the amp: the "before" loudness of the summary is that of the already processed signal. With `-profile flat`, it is a plain normalization. `-ceiling` sets the peak ceiling (−1 dBFS by default). If the target is not reachable, the output is the best approach possible and the summary explains it: `Normalization: target of -3.0 LUFS not reached: -7.9 LUFS obtained, from -19.2 (the limiter at -1 dBFS prevents going louder).` (measured on the quiet track of `testdata/`).

- **The whole stream is read before writing**, as with `-ab`: memory proportional to the duration (measured: 247 MB for a track of 3 min 51 s), and only the gain + limiter part is redone at each normalization pass (the profile or the amp runs only once). `-loudness` alone stays streaming (11 MB).
- `-target-lufs` and `-ab` are mutually exclusive (`-ab` already equalizes the loudness).
- The ceiling applies to sample peaks, not to inter-sample peaks (*true peak*).

**`-rate` and `-channels` must match ffmpeg's `-ar` and `-ac` options**: the raw stream has no header, the tool cannot guess them. An incorrect value does not cause an error but gives a wrong sound (bass and treble misplaced, channels mixed).

The tool refuses to read from a terminal without a pipe or redirection, and to write raw PCM to a terminal. Errors (unknown profile, invalid option) exit with code 2.
