# Preset profiles

[← Back to the README](../README.md)

```go
func ApplyProfile(src io.Reader, sampleRate, channels int, p Profile, intensity float64) io.Reader
```

| Profile      | Name (`ParseProfile`) | Character                                          |
|--------------|-----------------------|----------------------------------------------------|
| `Flat`       | `flat`                | No correction                                      |
| `Rock`       | `rock`                | Smile: bass and treble raised, mids scooped        |
| `Pop`        | `pop`                 | Voice forward, moderate bass and brightness        |
| `Classical`  | `classical`           | Natural, slight boost of the extremes              |
| `Jazz`       | `jazz`                | Warm, soft mids, airy treble                       |
| `HipHop`     | `hiphop`              | Deep bass, detached voice                          |
| `Electronic` | `electronic`          | Pronounced sub-bass and treble, mids scooped       |
| `Acoustic`   | `acoustic`            | Natural, presence of strings and air               |
| `Vocal`      | `vocal`               | Voice: intelligibility, reduced lows               |
| `Tube`       | `tube`                | Tube amp warmth on a full track                    |
| `RadioHits`  | `radio-hits`          | Current hits: loud, bright, wide                   |
| `RadioRock`  | `radio-rock`          | Aggressive mids, tight bass, light saturation      |
| `RadioUrban` | `radio-urban`         | Hip-hop, R&B: deep bass, crisp treble              |
| `RadioClub`  | `radio-club`          | Dance: powerful bass, firm limiting, very wide     |
| `RadioTalk`  | `radio-talk`          | Spoken voice: intelligibility, steady level, centered image |
| `RadioGold`  | `radio-gold`          | Classics: warmth and presence, period character preserved |
| `RadioNatural` | `radio-natural`     | Transparent broadcast: natural dynamics, light control |

- **Intensity**: `0` = no effect, `1` = full profile. It scales the gains, the compressor ratio and the saturation drive.
- **Exaggerating a profile**: an intensity **above 1** (up to `MaxIntensity` = 3) amplifies the effect, useful to judge a profile by ear or for a more marked rendering. The automatic gain grows with the effect, so the volume drops (by 1 to 7 dB at intensity 3 depending on the profile, measured at −18 dBFS and 1 kHz); `Tube` is an exception: its saturation raises weak signals (+8 dB at 3). The `radio-*` profiles have no automatic gain: their level depends on the AGC and the multiband, and their peaks stay under −1 dBFS at any intensity (see [Radio profiles](#radio-profiles)). The compressor makeup, the positive output gain and the saturation asymmetry do not grow beyond their intensity 1 value: the first two to avoid clipping, the last because at high drive the asymmetry would bring the level to almost nothing. Values outside [0, `MaxIntensity`] are brought back inside.
- **Automatic gain**: to avoid clipping, a negative global gain is added so that the most boosted frequency stays at 0 dB. The perceived volume therefore drops by as much, except for profiles with effects (see below) and for the `radio-*` profiles, which have no automatic gain: it is their limiter that bounds the peaks.
- **Processing chain**: equalization → compressor → [multiband] → saturation → output gain → [stereo widening] → [limiter]. Only some profiles have the stages following the equalization; the widening and the limiter (in brackets) only concern the radio profiles.
- **Values**: the curves are reasonable starting points, not a standard (there is no official standard). They are defined in [profiles.go](../profiles.go).
- **Utilities**: `Profiles()` lists the profiles, `ParseProfile("rock")` finds one by its name (case-insensitive), `p.String()` gives its name, and `p.Bands()` returns a copy of its equalization bands to start from them with `Equalizer` (for a `radio-*` profile, this is only the equalization: the multiband, widening and limiter are not in it; `radio-natural` has no band).

### Dynamic effects per profile

| Profile      | Compressor (threshold, ratio, attack / release, makeup) | Saturation (drive / asymmetry / output gain) | Why |
|--------------|------------------------------------------------------------------|-------------------------------------|----------|
| `Rock`       | −20 dBFS, 3:1, 10 / 120 ms, 0 dB                                 | +6 dB / — / −1 dB                   | density and grain |
| `Pop`        | −20 dBFS, 2.5:1, 15 / 150 ms, +2.5 dB                            | —                                   | highly compressed genre, but clean |
| `HipHop`     | −20 dBFS, 3:1, 20 / 100 ms, +1.5 dB                              | +3 dB / — / 0 dB                    | slow attack to keep the punch, warmth of the bass |
| `Electronic` | −20 dBFS, 4:1, 5 / 80 ms, +1.5 dB                                | +3 dB / — / 0 dB                    | dense, tight sound |
| `Vocal`      | −22 dBFS, 3:1, 5 / 150 ms, +3 dB                                 | —                                   | steadiness and intelligibility of the voice |
| `Tube`       | −20 dBFS, 1.8:1, 15 / 150 ms, 0 dB                               | +6 dB / 0.4 / 0 dB                  | slight sag and even harmonics; soft curve: bass +2 dB, treble −2 dB |
| `Jazz`       | —                                                                | +3 dB / 0.3 / +2 dB                 | tube warmth (even harmonics) without crushing the dynamics |

`Flat`, `Classical` and `Acoustic` keep the original dynamics. All compressors have a 6 dB knee.

The compressor makeup and the saturation raise the level to counterbalance the drop of the automatic gain: at −18 dBFS and 1 kHz, each profile with effects in this table returns the input level to within 0.4 dB. The `radio-*` profiles do not follow this rule (see [Radio profiles](#radio-profiles)). The settings are in `profileCompression` and `profileSaturation` ([profiles.go](../profiles.go)).

### Radio profiles

The `radio-*` profiles apply a complete broadcast chain, whose structure is inspired by that of broadcast processors (cleaning, level, shaping by bands, limiting):

```
equalization → AGC → multiband (4 bands) → saturation (some) → stereo widening → limiter −1 dBFS
```

- **AGC**: a very slow wideband compressor (attack 100–200 ms, release 0.8–1.5 s) that levels out the volume differences from one track to the next, with a makeup of 3.5 to 7.5 dB.
- **Multiband**: four bands split at 120 Hz, 1.2 kHz and 6 kHz (sub-bass, mids, presence, air), threshold of −20 to −26 dBFS, ratios from 1.5:1 (`radio-natural`) to 3.5:1 (`radio-club`).
- **Widening**: `radio-hits` ×1.25, `radio-rock` ×1.2, `radio-urban` ×1.15, `radio-club` ×1.4, `radio-gold` ×1.15; `radio-talk` and `radio-natural` keep the original image.
- **Limiter**: ceiling at −1 dBFS (1 dB of margin for inter-sample peaks), 5 ms look-ahead, release from 50 ms (`radio-club`) to 150 ms (`radio-natural`). It is the last stage and **it replaces the automatic gain** of the other profiles: the guarantee comes from the limiter, not from a negative gain.
- Saturation: `radio-rock` (+4 dB), `radio-club` (+3 dB) and `radio-gold` (+3 dB, asymmetry 0.3).

All the settings are in [profiles.go](../profiles.go) and [profiles_radio.go](../profiles_radio.go).

**Their loudness converges to a common value and their loudness range is smaller: a quiet or medium track comes out louder, an already very loud master comes out quieter, and the peaks never exceed −1 dBFS.** On the three tracks of `testdata/` (values measured on the output stream, intensity 1):

| Profile | Integrated loudness¹ (quiet / medium / very loud) | Loudness range¹ (LRA) | Peak | Side/mid² |
|---------|----------------------------------------------------|-----------------------|------|-----------|
| `radio-hits`    | +5.5 / +2.7 / −2.9 LU | −1.7 / −4.8 / −4.2 LU | ≤ −1.0 dBFS | +0.8 / +2.0 / +4.8 dB |
| `radio-rock`    | +7.0 / +4.8 / −0.5 LU | −2.0 / −4.7 / −4.6 LU | ≤ −1.0 dBFS | +0.5 / +1.8 / +4.6 dB |
| `radio-urban`   | +4.1 / +1.8 / −3.1 LU | −1.6 / −3.9 / −4.2 LU | ≤ −1.0 dBFS | +0.4 / +1.0 / +3.7 dB |
| `radio-club`    | +8.3 / +5.3 / −0.3 LU | −2.0 / −5.0 / −4.7 LU | ≤ −1.0 dBFS | +1.1 / +2.8 / +5.6 dB |
| `radio-talk`    | +2.8 / +0.8 / −4.5 LU | −2.1 / −5.4 / −3.9 LU | ≤ −1.0 dBFS | −0.2 / +1.0 / +4.2 dB |
| `radio-gold`    | +4.1 / +2.0 / −2.2 LU | −1.4 / −3.7 / −4.0 LU | ≤ −1.0 dBFS | +0.5 / +0.9 / +2.8 dB |
| `radio-natural` | +2.3 / +0.8 / −3.1 LU | −0.9 / −2.8 / −3.3 LU | ≤ −1.0 dBFS | −0.1 / −0.2 / +1.5 dB |

For reference, the three original tracks measure −19.2 / −13.3 / −7.7 LUFS (integrated loudness) and 2.7 / 8.7 / 6.7 LU (loudness range).

¹ Measured with `-loudness` (ITU-R BS.1770 / EBU R128, see [Loudness measurement](measurement.md#loudness-measurement)), as a difference with the original; the same values, for the original and a few outputs, were cross-checked with ffmpeg's `ebur128` filter to within 0.1 LU, the rounding of the display (for example −13.302 LUFS and 8.71 LU for the medium track, against −13.3 and 8.7 here). ² Side/mid energy ratio, in dB. The widener alone contributes `20·log10(width)` (+1.9 dB for ×1.25); the rest comes from the compression of the bass, which is very centered, increasing the relative share of the side.

What to read in this table:

- **The loudness converges** to a common value: a quiet track is raised by 2 to 8 LU, a very loud master is **lowered** by 0.3 to 4.5 LU (the AGC and the multiband compress it before the limiter). It is not a guaranteed maximum volume.
- **The loudness range is reduced by 0.9 to 5.4 LU.** If these profiles give the impression of a more "lively" sound, it would rather be through the slow release of the low bands (the punch stays), the raised presence of the mids and treble and the stereo widening: this is a hypothesis, not a measurement. A transient shaper or an expansion, which would really increase the dynamics, are not implemented.
- **Intensity**: `0` leaves the signal intact (byte for byte); below 1, ratios, widening and equalization are reduced proportionally; above 1, ratios and widening grow (width ×1.75 for `radio-hits` at intensity 3) while the level compensations stay at their intensity 1 value. The −1 dBFS ceiling holds at any intensity.
- On a sine at −18 dBFS, these profiles raise the level by +3.6 dB (`radio-natural`) to +10.4 dB (`radio-club`): a weak signal is raised by the makeup without the bands compressing it. This is what an AGC does with quiet passages; `radio-natural` and `radio-gold` are the least marked.
- With a low `sampleRate` (splits beyond Nyquist, for example 8 kHz), the multiband is ignored; the rest of the chain and the limiter keep acting.

### Tube-type saturation

The saturation ([saturation.go](../saturation.go)) applies, on the normalized signal, `f(x) = tanh(g·x + β) − tanh(β)` then normalizes so that full scale stays at full scale (`g` = drive, `β` = asymmetry). It rounds the peaks instead of clipping them.

- **Asymmetry**: at `β = 0` (Rock, HipHop, Electronic), the curve is symmetric and only produces **odd harmonics** (3rd, 5th…), rather harsh. With `β > 0` (Jazz, Tube, RadioGold), it is asymmetric like that of a tube and adds **even harmonics** (2nd, 4th…), perceived as warmer. At 200 Hz, 2nd harmonic of 1.9% (Jazz) and 3.7% (Tube) at −18 dBFS, 8.8% and 9.6% at −3 dBFS, against 0 for the profiles without asymmetry. A high-pass filter (7 Hz) removes the DC component that the asymmetry introduces, and silence stays exact silence.
- **`β` is expressed in the argument of `tanh`, so independent of the drive**: the small-signal gain is `g·sech²(β)` (up to the normalization factor) and grows with the drive. An asymmetry expressed in the input domain, `tanh(g·(x+b))`, on the contrary pushes the operating point into the saturated zone as `g` grows: scaled with the intensity, it made `Jazz` almost mute at −18 dB and `Tube` at −49 dB at intensity 3. A regression test guards this behavior.
- **×4 oversampling**: the nonlinearity runs at 4 times the sample rate, between two order-8 low-pass filters (cutoff 0.43 × fs). The harmonics that would exceed Nyquist are attenuated before folding back into the audible spectrum: on a 15 kHz sine pushed by 6 dB, the aliasing at 900 Hz drops from 6.4% to 0.35% (−25 dB). These filters slightly round off the extreme treble of the saturated profiles (measured at 44.1 kHz: −0.2 dB at 15 kHz, −3 dB at 18 kHz, −10 dB at 20 kHz).
- **Several stages**: the stage can be cascaded (see [Tube amp](blocks.md#tube-amp)), with phase inversion and coupling between stages.
- **Soft ceiling**: a saturated wave, once band-limited, can exceed full scale (the fundamental of a square wave is 1.27 times its top). A soft ceiling rounds these peaks instead of letting them clip hard: the saturation never produces full scale.
- **One state per channel**: the filters and the DC-blocking filter are specific to each channel; a silent channel stays silent (no crosstalk).
- **The grain is mostly heard in the bass**: the automatic gain compensates the drive where the equalization is below its peak.

## Keeping the source level

A profile changes the loudness. When all your files are normalized to the same level (for example −15 LUFS, depending on the station), `ApplyProfileAtLevel` brings it back at the output:

```go
func ApplyProfileAtLevel(src io.Reader, sampleRate, channels int, s ProfileSettings, intensity, levelLUFS float64) io.Reader
```

```go
r := audioprofile.ApplyProfileAtLevel(src, 44100, 2, audioprofile.RadioHits.Settings(), 1, -15)
```

```
gain (−19 − level) ─▶ profile ─▶ gain (level + 19 − profile offset) ─▶ limiter −1 dBFS
```

- **At the input**, the profile always receives `ReferenceLUFS` (−19): it compresses the same whatever the level of the files.
- **At the output**, a fixed gain removes `LevelOffsetLU`, what the profile adds to the loudness. No gain varies during a track and nothing is analyzed in advance.
- `levelLUFS` ranges from −36 to −6; 0 (or positive, or NaN): unknown level, `ApplyProfileSettings` as is.

| Profile | Offset (LU) | Profile | Offset (LU) |
|---|---|---|---|
| `rock` | −0.3 | `radio-hits` | +5.4 |
| `pop` | −2.0 | `radio-rock` | +7.2 |
| `classical` | −1.5 | `radio-urban` | +4.0 |
| `jazz` | +1.5 | `radio-club` | +8.2 |
| `hiphop` | −0.7 | `radio-talk` | +3.2 |
| `electronic` | −0.9 | `radio-gold` | +4.0 |
| `acoustic` | −1.6 | `radio-natural` | +2.2 |
| `vocal` | −3.5 | `tube` | −0.9 |

**Accuracy.** The offsets are averages over five tracks of music. On those same tracks, at intensity 1 and at −11, −15 and −19, the output stayed between −1.5 and +0.8 LU of the requested level. On other tracks, the error will probably be a little larger, and speech was not measured separately. At −11, the limiter holds the level back a little (up to −0.5 LU on average).

**Intensity.** The offset was measured at 1. At 0.5, it is halved and the error reaches ±2 LU; above 1 it is not increased and the output can deviate by nearly 4 LU (`tube` at 2).

**Modified profile.** If you change its settings, measure again with a [`Meter`](measurement.md#continuous-measurement-meter) or the "Offset" column of the panel, and correct `LevelOffsetLU` (`level_offset` in the [settings file](tuning.md)). The amps are not compensated.

## Steering the output level

`ApplyProfileAtLevel` returns the source level thanks to an average offset per profile. When what you want is a **given loudness at the output** (for example −16 LUFS), whatever the track, `ApplyProfileToTarget` regulates it in a closed loop:

```go
type LevelTarget struct {
	LUFS    float64
	RangeDB float64
	State   *LevelState
}

func ApplyProfileToTarget(src io.Reader, sampleRate, channels int, s ProfileSettings, intensity, levelLUFS float64, t LevelTarget) io.Reader
```

```go
r := audioprofile.ApplyProfileToTarget(src, 44100, 2, audioprofile.RadioHits.Settings(), 1, -15, audioprofile.LevelTarget{LUFS: -16})
```

```
gain (ReferenceLUFS − levelLUFS) → profile → controlled gain → limiter ─┬─▶ output
                                                  ▲                     │
                                                  └─ short-term loudness (K-weighted, 3 s)
```

- **Starting point**: the controlled gain starts at the open-loop value of `ApplyProfileAtLevel` (the offset of the profile, brought to `LUFS`). For the first second, the output is exactly that of `ApplyProfileAtLevel` at the same level.
- **Correction**: the loudness of the output, measured after the limiter, is compared with the target; the gain moves toward the value that cancels the difference, with a time constant of 5 s, at most **1 dB per second upward and 2 dB downward**, along a ramp (never a jump). It is a trim, not a second AGC: it is slow next to a phrase (whether that is inaudible is for the ear to judge, it was not).
- **Range**: the gain stays within `RangeDB` of its starting value (6 dB if `RangeDB <= 0`, 24 at most). A source farther from `levelLUFS` than the range is not fully corrected.
- **Silence and pauses**: what is under −50 LUFS is left out of the measure. Silence, a pause or a gap between two tracks neither lowers the measure nor makes the gain climb; the gain is held until 1 s of signal has been heard.
- **The limiter has the last word**: the peaks stay under the ceiling (−1 dBFS, or that of the profile's limiter if lower). When the limiter eats more than 3 dB of loudness (energy before against energy after, over the 3 s window), the gain stops rising: a target above what the material can reach is approached, not forced through the limiter.
- **No profile**: with empty settings or an intensity of 0, the profile is not applied but the loudness is still regulated. This is how to level a stream without coloring it. `levelLUFS` is then the source level (the starting gain brings it to the target), or 0 if unknown (starting gain 0 dB).
- **Across a [`Switcher`](streaming.md#the-switcher) change**: set `LevelTarget.State` (a `*LevelState`, one per stream, the same for every chain you build). The new chain then starts from the correction the old one had reached, instead of from its starting gain, and the level does not jump when a profile or a setting changes. The correction is relative to the starting gain, so a change of profile carries over what the regulation had to add on top of the profile's offset. `State.CorrectionDB()` reads it, from any goroutine, for example to display it. Without a `State`, each chain starts over.
- **No valid target** (NaN or ≥ 0): this is `ApplyProfileAtLevel`. `LUFS` is clamped to [`MinLevelLUFS`, `MaxLevelLUFS`].

The regulation is also in `live.Pipeline` (`OutputLUFS`, see [In a streaming program](streaming.md)) and in the command (`-out-lufs`, see [the command](cli.md#holding-the-output-loudness--out-lufs)). With a profile and no effects, the profile and the regulation form a single stage, as above; with an amp, effects or no profile, the regulation comes after them and starts at 0 dB (or at the level given for a profile followed by effects), so give a wider range when the source is far from the target.

**What was measured.** The two longer tracks of `testdata/`, whole track, integrated loudness of the output (ITU-R BS.1770, as for `-loudness`), intensity 1, default range, `levelLUFS` set to the measured loudness of the track. In parentheses, the gap with the target.

| Track | Target | no profile | `radio-hits` | `radio-natural` |
|-------|--------|------------|--------------|-----------------|
| `sample02` (−13.3 LUFS, LRA 8.7 LU) | −16 | −15.62 (+0.38) | −15.81 (+0.19) | −15.73 (+0.27) |
| | −12 | −11.72 (+0.28) | −11.84 (+0.16) | −11.80 (+0.20) |
| `sample03` (−7.7 LUFS, LRA 6.7 LU) | −16 | −15.89 (+0.11) | −15.87 (+0.13) | −15.86 (+0.14) |
| | −12 | −11.95 (+0.05) | −11.94 (+0.06) | −11.91 (+0.09) |

By comparison, `ApplyProfileAtLevel` given the same level lands +1.15 LU (`radio-hits`) and +0.59 LU (`radio-natural`) above the source on `sample02`, and −2.49 and −2.29 LU below it on `sample03`.

**Seven tracks, and how the speed was chosen.** The same measurement on the two tracks above and five others (not versioned), 62 to 283 s long, at a target of −16 LUFS, with a time constant of 5 s:

| Start | Gap over the whole track | Gap over the second half |
|-------|--------------------------|--------------------------|
| calibrated (`radio-hits`, `levelLUFS` = measured) | −0.01 to +0.31 LU (mean +0.12) | −0.42 to +0.43 LU |
| not calibrated (no profile, range 12 dB, starts at 0 dB) | +0.21 to +1.10 LU (mean +0.51) | −0.43 to +0.66 LU |

The whole-track gap is positive or nil on all seven tracks (−0.01 LU at the lowest) but the second-half gap has both signs: what is above the target comes mostly from settling, not from a regulation that overshoots once settled. (An earlier explanation, that the loop holds the mean of the short-term loudness in dB while the integrated loudness weighs loud passages more, was not confirmed: windows of 2, 3, 6 and 10 s gave the same gaps.) With the uncalibrated start the sources are louder than the target, so the start is above it by construction.

The seven tracks chained into one programme (as they are, with levels from −9 to −13 LUFS, or all normalized to −15 LUFS) measure what happens at each join. Mean absolute gap per track and time to come back within 1 LU of the target after a join, with `radio-hits` calibrated:

| Time constant | Gap per track | Back within 1 LU | Activity of the gain¹ |
|---------------|---------------|------------------|-----------------------|
| 8 s | 0.52 to 0.60 LU | 23 s | 0.20 dB/s |
| 6 s | 0.41 to 0.47 LU | 20 to 21 s | 0.22 dB/s |
| **5 s (chosen)** | 0.35 to 0.40 LU | 17 to 19 s | 0.23 dB/s |
| 4 s | 0.28 to 0.33 LU | 15 s | 0.26 dB/s |

¹ Mean absolute change of the gain per second after the first 40 s of a track, with no profile. A shorter time constant corrects better and faster, and moves the gain more: that is the price, and whether it is audible as pumping is for the ear to judge, it was not. 5 s is a compromise, not an optimum; a program with fewer level changes between tracks can afford 8 s. Raising the rate limits (2 dB/s up, 3 down) or shortening the hold before the first correction changed nothing or made the gap worse (the measure lags the gain, so a faster gain overshoots).

It is a short-term loudness held on the target, not the integrated loudness of a track, and not a guarantee for a given track. With a 3 dB error on a steady signal, the output is within 0.25 dB of the target after 10 s and within 0.05 dB after 30 s.
