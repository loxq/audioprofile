# The processing blocks

[← Back to the README](../README.md)

Each block takes an s16le PCM `io.Reader` and returns another: they chain together. See [the input and output format](../README.md#input--output-format).

## Parametric equalizer

```go
func Equalizer(src io.Reader, sampleRate, channels int, bands []Band) io.Reader

type Band struct {
	Type   BandType // LowShelf, Peaking, HighShelf, Gain, HighPass, LowPass or Notch
	FreqHz float64  // cutoff frequency (shelf, high-pass, low-pass) or center frequency (peaking)
	GainDB float64  // gain in dB, brought back into [-24, +24] (ignored by HighPass, LowPass and Notch)
	Q      float64  // quality factor; <= 0 → 1/√2 (10 for Notch)
	Order  int      // HighPass and LowPass: filter order, from 1 to 8; <= 0 → 2
}
```

Example, a "smile" curve for rock:

```go
rock := []audioprofile.Band{
	{Type: audioprofile.LowShelf, FreqHz: 100, GainDB: 5},
	{Type: audioprofile.Peaking, FreqHz: 400, GainDB: -4, Q: 1},  // anti-"mud" dip
	{Type: audioprofile.Peaking, FreqHz: 3000, GainDB: 4, Q: 1},  // presence
	{Type: audioprofile.HighShelf, FreqHz: 8000, GainDB: 3},
}
io.Copy(out, audioprofile.Equalizer(in, 44100, 2, rock))
```

- **Types**: `LowShelf` and `HighShelf` act below / above `FreqHz`; `Peaking` is a bell centered on `FreqHz`; `Gain` is a global gain over the whole spectrum (`FreqHz` and `Q` are ignored); `HighPass` and `LowPass` are cutoff filters and `Notch` a narrow notch (see below).
- **Q**: the larger it is, the narrower the band. For a bell, the requested gain is reached exactly at the center frequency whatever Q.
- The bands are applied in order, in series, in a single pass over the samples.
- Bands without effect are ignored: zero or NaN gain (except for `HighPass`, `LowPass` and `Notch`, which have no gain), or (except `Gain`) frequency <= 0 or >= Nyquist. If none remain, the stream is returned as is.
- Biquad filters in transposed direct form II (formulas from the *RBJ Audio EQ Cookbook*).

### High-pass and low-pass filters

```go
func HighPassFilter(src io.Reader, sampleRate, channels int, cutoffHz float64, order int) io.Reader
func LowPassFilter(src io.Reader, sampleRate, channels int, cutoffHz float64, order int) io.Reader
```

**Butterworth** filters (flattest possible response in the passband): **−3 dB at the cutoff frequency**, then **6 dB per octave and per order**, from order 1 (6 dB/octave) to order 8 (48 dB/octave); `order <= 0` gives order 2 (12 dB/octave), and an order outside [1, 8] is brought back inside. The high-pass removes rumble and handling noise (for example 40–80 Hz), the low-pass softens the treble or removes a hiss.

- They also exist as band types (`HighPass`, `LowPass`) in [`Equalizer`](#parametric-equalizer): `Band{Type: audioprofile.HighPass, FreqHz: 80, Order: 4}`. The gain of such a band is ignored (including 0, which disables the other types).
- At order 2, `Q` sets the filter as for the other bands (`<= 0` → 1/√2, Butterworth); at the other orders, each section has the Butterworth Q that corresponds to it (`1 / (2·sin((2j−1)π / 2n))`), and an odd order adds a first-order section.
- A frequency <= 0, NaN or >= Nyquist leaves the stream as is.
- From order 8, the attenuation at two octaves exceeds 90 dB: it falls below the quantization floor of a 16-bit stream.

### Notch filter

```go
func NotchFilter(src io.Reader, sampleRate, channels int, freqHz, q float64) io.Reader
```

Second-order notch filter: the gain is **zero at `freqHz`** (a true zero: −100 dB and below) and the removed band is `freqHz / q` wide at −3 dB. `q <= 0` gives 10 (at 50 Hz, about 5 Hz wide), much narrower than the 1/√2 of the other bands. The larger `q` is, the narrower the band. The typical use is to remove **mains hum** (50 or 60 Hz), then its harmonics (100, 150 Hz…) with other notches: on a test with a hum at −30 dBFS, it drops by more than 40 dB while the music at 330 Hz and 1 kHz stays within ±0.1 dB.

- Also exists as a band type (`Band{Type: audioprofile.Notch, FreqHz: 50, Q: 12}`); the gain of such a band is ignored.
- The −3 dB width follows `freqHz / q` to within 0.4 dB up to 1 kHz (measured for three `q` and three sample rates); towards 8 kHz, the warping of the bilinear transform widens the band a little (−2.1 dB at the computed edges). An octave either side, the signal passes within ±0.1 dB (for `q >= 10`).
- A frequency <= 0, NaN or >= Nyquist leaves the stream as is. A very large `q` gives a very selective filter but with a long transient response (of the order of `q / (π × freqHz)` seconds).


## Compressor

```go
func Compressor(src io.Reader, sampleRate, channels int, c CompressorSettings) io.Reader

type CompressorSettings struct {
	ThresholdDB float64 // threshold in dBFS (e.g. -20)
	Ratio       float64 // ratio (3 = 3:1); <= 1 = no compression
	AttackMs    float64 // attack in ms; <= 0 → 10
	ReleaseMs   float64 // release in ms; <= 0 → 100
	KneeDB      float64 // knee width (0 = hard knee, 6 = soft)
	MakeupDB    float64 // makeup gain after compression
}
```

```go
io.Copy(out, audioprofile.Compressor(in, 44100, 2, audioprofile.CompressorSettings{
	ThresholdDB: -20, Ratio: 3, AttackMs: 10, ReleaseMs: 120, KneeDB: 6, MakeupDB: 2,
}))
```

- The level is detected on the **peak of the loudest channel** of each frame, and the **same gain** is applied to all channels (linked detection): the stereo image is preserved.
- The gain is computed in dB (quadratic knee), then smoothed: attack when the reduction increases, release when it decreases.
- No effect (stream returned as is) if `Ratio <= 1` and `MakeupDB = 0`.


## Limiter

```go
type LimiterSettings struct {
	CeilingDB   float64 // peak ceiling in dBFS, in [-40, 0] (0 = full scale)
	LookaheadMs float64 // look-ahead in ms, in [0.1, 50]; <= 0 → 5
	ReleaseMs   float64 // release in ms; <= 0 → 100
}

func Limiter(src io.Reader, sampleRate, channels int, s LimiterSettings) io.Reader
```

**Look-ahead** peak limiter: no sample peak exceeds `CeilingDB` (to within half a sample value: the signal is rounded to the integer). The gain needed for each frame is computed `LookaheadMs` earlier and the reduction is spread as a ramp over this duration, so that it is already complete when the peak arrives. The compressor lets a brief peak through during its attack time; the limiter never lets it through, and without the distortion of clipping.

- **No visible latency**: the signal is delayed by the look-ahead internally, but the output is realigned: same length and same alignment as the input (the buffer is flushed at the end of the stream).
- **Transparent under the ceiling**: as long as no peak exceeds it, the signal comes out **bit for bit identical**.
- Linked detection: the same gain for all channels.
- The ceiling applies to sample values, not to inter-sample peaks (*true peak*): a downstream converter can reconstruct some that exceed by 1 to 2 dB. `-1` dBFS leaves a little margin, but not enough before an mp3 encoding below 320 kbit/s: see [Peaks after mp3 encoding](mp3-peaks.md).
- In a profile chain, the limiter replaces the soft ceiling: it is the last stage.


## Gate / expander

```go
type GateSettings struct {
	ThresholdDB float64 // threshold in dBFS: below it, the signal is reduced
	Ratio       float64 // 2 = soft expander, 100 = hard gate; <= 1: no effect
	RangeDB     float64 // maximum reduction in dB (positive); <= 0 → 40
	AttackMs    float64 // opening, in ms; <= 0 → 2
	ReleaseMs   float64 // closing, in ms; <= 0 → 100
}

func Gate(src io.Reader, sampleRate, channels int, s GateSettings) io.Reader
```

Reduces the **weak passages**: background noise between phrases, hiss between notes. It is the opposite of a compressor: above the threshold nothing changes, below it the level drops `Ratio` times faster than it falls at the input. With `Ratio = 2`, a passage 10 dB under the threshold comes out 10 dB lower (soft expander); with a high ratio, it is reduced by `RangeDB` (gate).

- **Curve**: a line of slope `Ratio − 1` under the threshold, joined without a jump by a 6 dB quadratic knee, and reduction capped at `RangeDB` (tested point by point, with continuity over the whole axis).
- **Detection**: peak of the loudest channel, with a detector that rises in 0.2 ms and falls in 30 ms (so as not to chop the low frequencies); the same gain applies to all channels. The reduction is smoothed: the opening follows `AttackMs`, the closing `ReleaseMs` (the reduction reaches 86% of the range after two release times; measured with an 80 ms release and a 40 dB range: −34 dB 0.25 s after the end of a burst).
- **Measured** (on signals under the soft ceiling common to all `-fx`, which rounds the peaks above about −1.9 dBFS): a sine from 40 Hz to 8 kHz above the threshold comes out within ±0.1 dB (including the low frequencies, where the envelope ripples); 15 dB under the threshold with `Ratio = 2`, −15 dB ±2; a hard gate reduces by `RangeDB` ±3. On bursts at −20 dBFS separated by a noise floor at −60 dBFS, the noise is reduced by more than 25 dB between bursts and the bursts pass within ±0.5 dB; a 0.5 ms opening lets through 36 dB more of the first 4 milliseconds of a burst than a 40 ms opening.
- **No look-ahead**: the very start of a sound coming out of silence can be attenuated for `AttackMs`. Silence stays exactly silence.
- **On the tracks of `testdata/`, it does almost nothing** (`-fx gate` at defaults, −50 dBFS: loudness and loudness range unchanged, peak 0.0 to 0.4 dB lower because of the soft ceiling of the `-fx`): they are continuous music, with nothing under −40 dBFS. It is meant for voice and for recordings with background noise, which I have not tried.
- **Cost**: 231 s of stereo processed in 0.7 s.
- No effect (identical stream) if `Ratio <= 1` or NaN, if the threshold is NaN, or if `sampleRate <= 0`. Out-of-bounds ratio and range are brought back inside.


## Parallel compression

```go
type ParallelCompressionSettings struct {
	Compressor CompressorSettings // generally very pronounced: low threshold, high ratio, strong makeup
	Mix        float64            // 0 (dry, no effect) to 1 (fully compressed)
}

func ParallelCompressor(src io.Reader, sampleRate, channels int, s ParallelCompressionSettings) io.Reader
```

"Parallel" or "New York" compression: the signal also goes through a very pronounced compressor, whose makeup strongly raises the weak passages, then the two are mixed: `output = (1 − Mix) × dry + Mix × compressed`. The weak passages, raised by the compressed signal, gain in **density and detail**; the strong passages, flattened in the compressed signal, stay dominated by the dry and keep their transients. The dry and the compressed being the same music up to a gain, the mix is **linear**.

- It is the compressor of [`Compressor`](#compressor) (linked detection on the loudest channel, same gain for all channels).
- **Measured** with a compressor at −40 dBFS, 10:1, 12 dB makeup and `Mix = 0.5`: a sine at −55 dBFS is raised by +7.9 dB, a sine at −10 dBFS is lowered by 4.5 dB; on a dying sound, the tail gains +3.5 dB when the attack loses 1.3 dB.
- `Mix = 1` gives exactly the compressor alone; `Mix = 0.5` the average of the dry and the compressed, to 1 LSB (tested on a signal weak enough that the soft ceiling common to all `-fx` does not intervene: above about −1.9 dBFS, the peaks are rounded).
- No effect (identical stream) if `Mix` is zero or NaN, if the compressor has no effect (ratio <= 1 and zero makeup) or if `sampleRate <= 0`. A soft ceiling (knee at 0.8) rounds the peaks, because the makeup raises the level.
- **Measured with `-fx parcomp`** (defaults: −30 dBFS, 8:1, attack 10 ms, release 120 ms, makeup 16 dB, `Mix = 0.3`) on the three tracks of `testdata/`: integrated loudness +1.5 / +0.2 / −1.2 LU (quiet / medium / very loud), loudness range −1.1 / −3.0 / −1.8 LU, peak from −2.8 to −3.3, from −0.2 to −0.9 and from 0.0 to 0.0 dBFS. **The effect depends on the level**: on the quiet track, there is a lot to raise; on the very loud master, where almost everything exceeds the threshold, the compressed signal is itself greatly reduced and the mix lowers the loudness.


## Multiband compressor

```go
type MultibandSettings struct {
	Crossovers []float64            // splits in Hz, strictly increasing (n splits = n+1 bands)
	Bands      []CompressorSettings // one compressor per band, from low to high: len(Crossovers)+1
}

func MultibandCompressor(src io.Reader, sampleRate, channels int, s MultibandSettings) io.Reader
```

Each frequency band is compressed separately, with the same parameters as [`Compressor`](#compressor) (threshold, ratio, attack, release, knee, makeup). This is what lets you tighten the bass without making the treble "pump": on a test with a strong bass and a weak treble, the treble stays at 0.0 dB with a multiband compressor against −20 dB with a wideband compressor at the same settings.

```go
s := audioprofile.MultibandSettings{
	Crossovers: []float64{120, 1200, 6000}, // sub-bass | mids | presence | air
	Bands: []audioprofile.CompressorSettings{
		{ThresholdDB: -24, Ratio: 3, AttackMs: 30, ReleaseMs: 200, KneeDB: 6},
		{ThresholdDB: -22, Ratio: 2.5, AttackMs: 15, ReleaseMs: 150, KneeDB: 6},
		{ThresholdDB: -22, Ratio: 2, AttackMs: 8, ReleaseMs: 100, KneeDB: 6},
		{Ratio: 1}, // treble left as is
	},
}
out := audioprofile.MultibandCompressor(in, 44100, 2, s)
```

- **Split**: 4th-order Linkwitz-Riley filters (−6 dB at the split frequency). From three splits, the low bands also go through an all-pass at the higher splits: without compression, the magnitude response is flat to ±0.1 dB from 20 Hz to 18 kHz (only the phase rotates). The filters are **minimum-phase**; linear phase would require block processing with a latency of several tens of milliseconds, out of reach of a streaming processing of this kind.
- **Linked detection** per band: the same gain is applied to both channels, which preserves the stereo image.
- The stream is returned as is if the settings are invalid (number of bands different from splits + 1, splits not increasing or beyond Nyquist) or if no band has an effect.


## Tube amp

```go
func TubeAmp(src io.Reader, sampleRate, channels int, s TubeAmpSettings) io.Reader

type TubeAmpSettings struct {
	DriveDB  float64 // total gain pushed into the stages, shared among them (0 = no saturation)
	Stages   int     // cascaded tube stages, from 1 to 4; <= 0 → 2
	Bias     float64 // asymmetry β of the tubes, from 0 to 1; adds even harmonics

	BassDB   float64 // tone stack: shelf at 100 Hz
	MidDB    float64 //                       bell at 650 Hz (Q = 0.8)
	TrebleDB float64 //                       shelf at 4 kHz

	Cabinet  bool    // cabinet and speaker simulation
	OutputDB float64 // final output gain
}
```

```go
io.Copy(out, audioprofile.TubeAmp(in, 44100, 2, audioprofile.TubeAmpSettings{
	DriveDB: 9, Stages: 2, Bias: 0.15, BassDB: 2, TrebleDB: -1,
}))
```

The chain is: saturation stages → tone stack → cabinet (if requested) → soft ceiling.

- **Cascaded stages**: each stage is the oversampled [tube-type saturation](profiles.md#tube-type-saturation). The total drive is shared equally among the stages, the phase is inverted from one stage to the next (as in a real preamp), then restored at the output: the original polarity is preserved whatever the number of stages. Between two stages, a 30 Hz coupling filter removes the DC component that the asymmetry brings out. Everything is computed in the ×4 oversampled domain, with a single set of filters.
- **Tone**: three bands applied *after* the stages, like the tone stack of an amp.
- **Cabinet**: 80 Hz high-pass, +3 dB resonance at 110 Hz, +3 dB presence at 2.8 kHz, then a 4th-order low-pass at 5 kHz. **On a full track, it gives a deliberately muffled, "radio" sound** (10 kHz at −28 dB measured on `sample01.mp3`): to be kept for creative use, or for a lone guitar. The cabinet filters whose frequency exceeds Nyquist are ignored.
- **Automatic gain**: the filters placed after the stages (tone, cabinet) are followed by a gain that brings their maximum response back to 0 dB; a tone boost therefore lowers the rest by as much. No other level compensation is made: the saturation raises weak signals (+3 dB of RMS on `sample01.mp3` with the settings above), adjust `OutputDB`.
- **Soft ceiling**: a filter at 0 dB maximum can shift the phase of the harmonics of a saturated wave so that their peaks add up (up to 1.36 times full scale measured with the cabinet, +8 dB of bass and 18 dB of drive). A soft ceiling (knee at 0.8) rounds these peaks instead of clipping them hard; the output never touches ±32767.
- No effect (stream returned as is) if `sampleRate <= 0`, or if all the settings are zero and `Cabinet` is false. `Bias` alone, without drive, has no effect.
- Measured on `sample01.mp3` (settings above): DC component of 0.14% of the original reduced to 0.001%, no full-scale sample.

### Amp presets

```go
func TubeAmpPresets() []TubeAmpPreset                 // AmpClean, AmpCrunch, AmpLead
func ParseTubeAmpPreset(name string) (TubeAmpPreset, bool)
func (p TubeAmpPreset) Settings() TubeAmpSettings      // a copy, modifiable
func (s TubeAmpSettings) Scaled(intensity float64) TubeAmpSettings
```

```go
s := audioprofile.AmpCrunch.Settings().Scaled(1.5) // 1.5 = more pronounced
s.Cabinet = false                                  // the cabinet is disabled by default
io.Copy(out, audioprofile.TubeAmp(in, 44100, 2, s))
```

Tuned for a **full track**: the cabinet is disabled, the saturation stays more measured than on a lone guitar, and the output gain is calibrated so that the level at −18 dBFS and 1 kHz stays within 0.3 dB of the input.

| Preset      | Drive | Stages | Asymmetry | Tone (bass / mids / treble) | Output | Distortion at 200 Hz, −12 dBFS |
|-------------|-------|--------|-----------|-----------------------------|--------|--------------------------------|
| `AmpClean`  | 4 dB  | 2 | 0.15 | +1 / 0 / 0     | −3.5 dB | 2.1%: discreet warmth |
| `AmpCrunch` | 9 dB  | 2 | 0.25 | +2 / −1 / +1   | −2.5 dB | 3.7%: clear saturation |
| `AmpLead`   | 14 dB | 3 | 0.35 | +1 / +2 / +1   | −5 dB   | 9.9%: heavy saturation |

**Stages and even harmonics**: the phase is inverted from one stage to the next, so with an even number of stages the even harmonics partly cancel (at 200 Hz and −12 dBFS, the share of even harmonics in the distortion is 0.8% for `AmpClean`, 1.7% for `AmpCrunch`, and rises to 7.7% for `AmpLead` at 3 stages). This is why the asymmetry of `AmpClean` and `AmpCrunch` weighs less than the column suggests; the `Tube` profile, with a single stage, is more "even".

`Scaled(intensity)` scales the drive and the tone (0 = no effect, 1 = unchanged, up to `MaxIntensity` = 3). A negative output gain follows the intensity. The asymmetry and a positive output gain do not grow beyond 1: the asymmetry, at high drive and over several stages, would make the level collapse (`AmpLead` at −29 dB at intensity 3), and a positive gain would exceed the margin. The number of stages and `Cabinet` do not change.

Measurements on three tracks of `testdata/` (via the CLI, intensity 1, without cabinet):

- **No full-scale sample**, and a negligible DC component: at most 0.08%, against 0.24% for Rock on the first track, whose original already has 0.14% that its bass shelf boosts.
- **On a quiet track** (RMS −21 dBFS), the level stays within 1.5 dB of the original. **On a very loud master** (RMS −9.7 dBFS, peak 0 dBFS), the saturation compresses the strong passages: the volume drops by 2 to 6 dB.
- **`AmpClean` and `AmpCrunch` change a quiet track little** (their drive barely saturates there: gap with the original of −14 dB on the first track). At intensity 2, `AmpCrunch` departs from it clearly more (−7 dB). `AmpLead` is audible from intensity 1 (−8 dB). On a very loud master, the gap is smaller (the saturation is already engaged).


## De-esser

```go
type DeEsserSettings struct {
	FreqHz      float64 // split; what is above it is monitored; <= 0 → 5000
	ThresholdDB float64 // threshold, in dBFS, measured on the high band
	Ratio       float64 // compression ratio of the high band; <= 1: no effect
}

func DeEsser(src io.Reader, sampleRate, channels int, s DeEsserSettings) io.Reader
```

Attenuates **sibilants** (the "s" and "sh" of a voice, around 5 to 8 kHz) when they stand out too much, without touching the rest of the sound. It is a two-band [multiband compressor](#multiband-compressor): the spectrum is split at `FreqHz` by a 4th-order Linkwitz-Riley filter, the low band passes intact and the high band goes through a compressor with a fast attack (0.5 ms) and a 40 ms release (3 dB knee). As long as the high band stays under the threshold, it is not touched.

- **Measured**: a 7 kHz sine at −12 dBFS (a "sibilant") is reduced by 9.2 dB with `Ratio = 8` and `ThresholdDB = −30`, while a 500 Hz note played at the same time stays within ±0.3 dB (before, during and after the sibilant); a 7 kHz at −45 dBFS, under the threshold, passes within ±0.3 dB. A higher ratio or a lower threshold reduces more.
- Linked detection: the same gain for all channels.
- **The threshold is absolute** (in dBFS): it depends on the level of the recording, and must be set for each source. **It has not been tried on voice**: the tracks of `testdata/` are music.
- **The high band contains everything above `FreqHz`**, cymbals and hi-hat included: on music, a de-esser set too sensitive attenuates them too. Measured with `-fx deess` (threshold −30 dBFS, ratio 4) on the three tracks of `testdata/`, the loudness above 5 kHz drops by 0.0 / 3.0 / 8.7 dB (quiet / medium / very loud) and the total loudness by 0.0 / 0.2 / 0.7 LU; with a threshold of −40 dBFS and a ratio of 6, by 0.1 / 6.0 / 11.5 dB. The very loud track, with sustained treble, is the most affected.
- Even under the threshold, the stream is not returned identically: the sum of the two bands has a magnitude flat to ±0.1 dB, but its phase rotates. **And the soft ceiling common to all effects** (knee at 0.8, i.e. around −1.9 dBFS) rounds the peaks even when the effect does nothing: with `deess:threshold=0`, which never triggers, the peak of the medium track goes from −0.2 to −0.6 dBFS (loudness unchanged, −13.3 LUFS). This is a small bias to keep in mind when comparing very loud masters with `-ab`.
- A 7 kHz sibilant with a split at 5 kHz is almost entirely in the high band (94%); the closer the split is to the sibilant, the more partial the reduction (a split at 6 kHz lets a notable share of a 7 kHz into the low band). The stream is returned as is if `Ratio <= 1`, `sampleRate <= 0` or if `FreqHz` exceeds Nyquist.
- **Cost**: 231 s of stereo processed in 1.6 s.


## Exciter

```go
type ExciterSettings struct {
	FreqHz  float64 // split: only what is above it is enriched; <= 0 → 3000
	Amount  float64 // share of harmonics added, from 0 (no effect) to 1
	DriveDB float64 // gain pushed into the saturation, from 3 to 24 dB; <= 0 → 20
	Warmth  float64 // 0: odd harmonics; 1: even harmonics added as well
}

func Exciter(src io.Reader, sampleRate, channels int, s ExciterSettings) io.Reader
```

Adds **harmonics** to the treble: the brightness and presence that an equalization, which only raises what exists, does not give.

```
output = input + Amount × high-pass( saturation(high-pass(input)) − same chain without saturation )
```

The signal goes through a 4th-order Linkwitz-Riley high-pass at `FreqHz`, then through the library's [tube-type saturation](profiles.md#tube-type-saturation) (×4 oversampling). From it, the **same oversampling chain without saturation** is subtracted, which has exactly the same delay: only what the nonlinearity added remains (harmonics and a small compression of the fundamental). A second high-pass removes what falls under `FreqHz`, and the result, multiplied by `Amount`, is added to the original signal, which is never delayed or modified.

- **Why the delays are aligned**: adding the saturated path directly, delayed by a few samples by the oversampling filters, to the dry signal makes a comb filter. The first version of this effect dug 13 dB at 10 kHz; a test now sweeps the response (5 settings, 15 frequencies, three levels) and guarantees the absence of dips.
- **Transparent at small signal**: at −55 dBFS, the gain is 0.00 dB at all frequencies. At −20 dBFS, the fundamental moves by ±1.6 dB at most (the saturation compresses it a little); on a very strong treble tone (−14 dBFS, deep saturation), from −4.6 to +3.2 dB, without cancellation.
- **The harmonics only appear if the treble is strong enough** to make the saturation work (the drive is absolute, in dBFS). With `DriveDB = 20` and `Amount = 1`, a 5 kHz tone produces a 3rd harmonic at −45 dBc at −30 dBFS, −28 dBc at −20 dBFS and −22 dBc at −14 dBFS. Increase `DriveDB` to get some on quieter treble.
- **`Warmth`** makes the saturation asymmetric: the 2nd harmonic (the octave, the warmth) goes from −107 dBc (symmetric saturation: it only has odd harmonics) to −24 dBc with `Warmth = 0.6` (5 kHz at −14 dBFS).
- **Aliasing**: −38.7 dBc at 17.1 kHz for a 9 kHz sine at −10 dBFS pushed to 24 dB (its 3rd harmonic, at 27 kHz, would fold back there without the oversampling).
- Channels processed separately (a silent channel stays silent), soft ceiling (knee at 0.8) for the peaks, values brought back into their bounds. No effect if `Amount` is zero, `sampleRate <= 0` or `FreqHz` >= Nyquist.
- **Measured with `-fx exciter`** (defaults: `Amount = 0.3`, `DriveDB = 20`, split at 3 kHz) on the three tracks of `testdata/`: the loudness above 9 kHz moves by 0.0 / +0.2 / +0.6 dB (quiet / medium / very loud) and the total loudness by at most 0.1 LU; with `Amount = 0.6` and `Warmth = 0.4`, by 0.0 / +0.5 / +1.3 dB. **The effect is discreet by construction**: it is only clear on strong treble, and null on the quiet track.
- **Cost**: 231 s of stereo processed in 3.7 s.


## Lo-fi

```go
type LoFiSettings struct {
	LowCutHz     float64 // 2nd-order high-pass; 0: none
	HighCutHz    float64 // 4th-order low-pass; 0: none
	Bits         int     // quantization, from 1 to 15 bits; 0 or >= 16: none
	SampleRateHz float64 // reduced sample rate, without anti-aliasing; 0: none
	Wobble       float64 // wow and flutter, from 0 to 1
	DriveDB      float64 // tape saturation, from 0 to 24 dB
	Crackle      float64 // vinyl crackle, from 0 to 1
	Hiss         float64 // tape hiss, from 0 to 1
}

func LoFi(src io.Reader, sampleRate, channels int, s LoFiSettings) io.Reader
```

Degrades the sound like an old medium. **A zero field disables its part**: an empty structure has no effect (identical stream), and `-fx lofi` without parameters applies a ready-to-use "lo-fi" setting. The stages, in order:

1. **`DriveDB`**: soft magnetic tape saturation (the [tube-type saturation](profiles.md#tube-type-saturation), oversampled), calibrated so as not to change weak signals at all (±0.1 dB at −50 dBFS).
2. **`Wobble`**: speed instability, the **pitch oscillates**. A slow *wow* (0.6 Hz, ±0.4% at `Wobble = 1`) and a fast *flutter* (7.3 Hz, ±0.12%) go through the Hermite-interpolated delay line of the [chorus](#chorus-and-flanger); both channels drift together. Measured on a 1 kHz tone by zero crossings: deviation of **4.01 Hz** for the wow (4.00 expected, speed 0.60 Hz), **1.20 Hz** for the flutter (1.20 expected, 7.30 Hz) and **5.20 Hz** at `Wobble = 1` (2.62 Hz at 0.5), with an unchanged mean frequency (1,000.008 Hz).
3. **`SampleRateHz`**: sample rate reduced by sample-and-hold, **without an anti-aliasing filter**: the treble folds back into the audible spectrum, which is the sound of old samplers. A non-integer ratio (44,100 → 8,000, i.e. 5.51) goes through a phase accumulator: 8,000 new values per second to within 2%; a 9 kHz tone at 11,025 Hz folds to 2,025 Hz, a 5 kHz tone at 8,000 Hz to 3,000 Hz.
4. **`Bits`**: quantization of each sample to this number of bits, without dither: a quantization distortion more and more audible at low levels. Measured on a sine at −6 dBFS: all the samples are multiples of the step, and the signal-to-noise ratio is 20.4 / 44.1 / 68.0 dB at 4 / 8 / 12 bits (theory: 19.8 / 43.9 / 68.0 dB).
5. **`LowCutHz` and `HighCutHz`**: reduced bandwidth (2nd-order high-pass: −24 dB at two octaves under the cutoff; 4th-order low-pass: −24 dB at one octave above), like a small speaker or a telephone.
6. **`Crackle` and `Hiss`**: vinyl crackle (impulses of random sign and amplitude that die out in 0.5 ms, **shared by the channels** as on a groove, about `2 + 18 × Crackle` per second, up to −18 dBFS) and tape hiss (white noise filtered at 6 kHz, **independent on each channel**, from −60 dBFS RMS for almost nothing to **−40 dBFS** at `Hiss = 1`; tested: −40 and −50 dBFS at `Hiss = 1` and `0.5`, to within 1.5 dB, with a correlation between channels below 0.05).

- **With noise, silence is no longer silence**: the effect adds some. Without `Crackle` or `Hiss`, silence stays exactly silence.
- **Reproducible**: the noise comes from a fixed-seed generator whose state is in the stage. Two passes over the same stream, or a byte-by-byte reading, give exactly the same result. Crackle density: the average over 30 seeds is within 5% of `2 + 18 × Crackle` (tested); with the fixed seed, 22.9 and 8.5 crackles per second measured for 20 and 7.4 expected (the chance of a Poisson process over 20 s).
- **Alignment preserved**: the delay line of the wow and flutter has a mean delay of 4 ms, **made up** by the reader: the stream keeps its length and its alignment with the input, which matters for the A/B comparison (`-ab`). Tested: an impulse comes out at the input frame within ±55 frames (the pitch drift itself, at most 1.2 ms), and within ±15 frames on average. This mechanism is general: any effect that announces a latency (`latency()`) is made up like the limiter, including when several add up or when a limiter follows (tested with a dummy delay effect, to the frame, including for an input shorter than the latency).
- Nothing is compensated in level: reducing the bandwidth lowers the loudness. A soft ceiling (knee at 0.8) rounds the peaks. Values brought back into their bounds (NaN counts as 0).
- **Measured on the three tracks of `testdata/`**, at the defaults of `-fx lofi` (100 Hz–5 kHz, 12 bits, wobble 0.4, saturation 4 dB, crackle 0.3, hiss 0.2): integrated loudness −0.9 / −1.4 / −5.4 LU (quiet / medium / very loud), loudness range −0.4 / −1.3 / −2.7 LU, loudness above 6 kHz **+0.6 / −9.1 / −15.6 dB**. The quiet track has almost nothing above 6 kHz: the hiss and the quantization add some. With a harder setting (`bits=8,samplerate=12000,wobble=0.8,crackle=0.6,hiss=0.4,highcut=4000,lowcut=200`): −2.9 / −2.8 / −7.3 LU, and above 6 kHz +4.0 / −15.4 / −21.4 dB.
- **Cost**: 231 s of stereo processed in 2.8 s.


## Chorus and flanger

```go
type ChorusSettings struct {
	DelayMs float64 // mean delay of each voice, from 1 to 50 ms; <= 0 → 18
	DepthMs float64 // amplitude of the delay modulation; <= 0 → 3 (at most DelayMs − 0.5)
	RateHz  float64 // speed, from 0.05 to 10 Hz; <= 0 → 0.8
	Voices  int     // from 1 to 6; <= 0 → 3
	Mix     float64 // level of the voices, from 0 (no effect) to 1
}

type FlangerSettings struct {
	DelayMs  float64 // mean delay, from 0.3 to 10 ms; <= 0 → 2
	DepthMs  float64 // amplitude of the modulation; <= 0 → 1.5 (at most DelayMs − 0.2)
	RateHz   float64 // speed, from 0.05 to 10 Hz; <= 0 → 0.25
	Feedback float64 // feedback, from −0.95 to 0.95
	Mix      float64 // level of the delayed signal, from 0 (no effect) to 1
}

func Chorus(src io.Reader, sampleRate, channels int, s ChorusSettings) io.Reader
func Flanger(src io.Reader, sampleRate, channels int, s FlangerSettings) io.Reader
```

Two **modulation** effects: the signal is mixed with delayed copies whose delay oscillates slowly, `output = dry + Mix × copies`. The dry is neither delayed nor modified.

- **Chorus**: several voices (from 1 to 6), each at `DelayMs ± DepthMs` (a sine of speed `RateHz`, offset by one turn divided by the number of voices). The effect of an ensemble of instruments never quite in tune. **The voices are averaged**: adding some does not make the effect stronger. In stereo, the modulation of the right channel is offset by a quarter turn: the image widens (two channels identical at the input are no longer so at the output).
- **Flanger**: a single, very short copy (0.3 to 10 ms), fed back with `Feedback`. It is a comb filter that sweeps the spectrum. A delay of τ creates notches at `(k + ½)/τ`: at `Mix = 1`, without modulation or feedback, a tone at `1/(2τ)` is removed by more than 30 dB and a tone at `1/τ` is doubled (+6.02 dB, measured). The feedback deepens the comb and adds resonance; its sign shifts the notches and the peaks. The impulse response decays to exact zero for `Feedback = ±0.95`.
- **Four-point Hermite interpolation** (Catmull-Rom). A delay that varies by less than a sample makes the read fraction change at each frame; a linear interpolation would make the treble level oscillate (up to 1.5 dB at 8 kHz, a "gurgling"). Measured over all the fractions: level gap of 0.02 dB at 4 kHz (0.36 dB linear) and 0.31 dB at 8 kHz (1.49 dB linear).
- **The pitch oscillates**: the varying delay makes the frequency vary by `2π × RateHz × DepthMs` in relative value (**±1.5% for the chorus defaults, 0.8 Hz and 3 ms**, about 26 cents: reduce `depth` if the result makes you seasick). Measured on a 1 kHz tone (by zero crossings) with 1 ms depth at 2 Hz: deviation of 12.59 Hz for 12.57 Hz expected, mean frequency 1,000.08 Hz (the mean pitch does not move), and zero deviation at zero depth.
- A soft ceiling (knee at 0.8) rounds the peaks. Values are brought back into their bounds (NaN counts as the default value). The minimum delay is 2 samples even at a low sample rate. No effect if `Mix` is zero or `sampleRate <= 0`.
- **Measured with `-fx chorus`** (defaults: 18 ms, ±3 ms, 0.8 Hz, 3 voices, mix 0.5) on the three tracks of `testdata/`: integrated loudness +0.6 / +0.4 / +0.1 LU (quiet / medium / very loud), loudness range −0.1 / −0.4 / −0.2 LU; cost: 231 s of stereo in 1.7 s. **With `-fx flanger`** (defaults: 2 ms, ±1.5 ms, 0.25 Hz, feedback 0.5, mix 0.5): loudness +0.6 / +1.0 / +1.4 LU, loudness range −1.1 / +0.6 / +0.3 LU; cost: 0.95 s. The flanger's comb and its feedback add energy.


## Delay (echo)

```go
type DelaySettings struct {
	TimeMs    float64 // between two echoes, from 1 to 2000 ms
	Feedback  float64 // share fed back at each echo, from 0 (a single echo) to 0.95
	Mix       float64 // level of the echoes relative to the dry, from 0 (no effect) to 1
	DampingHz float64 // low-pass in the loop: each echo is darker; <= 0: none
	PingPong  bool    // stereo: the echoes bounce between left and right
}

func Delay(src io.Reader, sampleRate, channels int, s DelaySettings) io.Reader
```

Adds **echoes** to the signal: `output = dry + Mix × echoes`. The dry is neither delayed nor attenuated.

- **Exact echoes**: echo k arrives at `k × TimeMs` (to the frame) with amplitude `Mix × Feedback^(k−1)` (tested impulse by impulse up to the 6th echo, and nothing between two echoes). `Feedback = 0` gives a single echo. The tail reaches −60 dB after about `TimeMs × 6.9 / −ln(Feedback)`.
- **Each channel has its delay line**: the left voice keeps its echoes on the left, the right one on the right; a silent channel stays exactly silent.
- **`DampingHz`** places a first-order low-pass in the loop: at each round, the echoes lose the gain of the low-pass in addition to `Feedback`, as in a tape echo (measured on a 6 kHz treble tone with 2 kHz: echo 2 loses the filter gain once, echo 3 twice, to within 1 dB).
- **`PingPong`** (stereo only): the input is the average of the two channels; the first echo comes out on the left, the second on the right, the third on the left, etc. (tested at the exact frames, with `Feedback^(k−1)`). The original stereo image is only kept by the dry. Ignored in mono and with more than two channels.
- **The tail is cut at the end of the stream**: the output has the length of the input, the last echoes stop dead. To let them die out, add silence at the end (`ffmpeg … -af apad=pad_dur=4`).
- Tiny states are brought back to zero: after a long silence, the residual echo is exactly zero (no denormal numbers).
- A soft ceiling (knee at 0.8) rounds the peaks that would exceed full scale. Values brought back into their bounds (NaN counts as 0). No effect if `Mix` is zero or `sampleRate <= 0`.
- **Measured with `-fx delay`** (defaults: 350 ms, feedback 0.4, mix 0.3) on the three tracks of `testdata/`: integrated loudness +0.1 / +0.4 / +0.4 LU (quiet / medium / very loud), loudness range +0.1 / +0.1 / −0.1 LU; with `time=300,feedback=0.5,mix=0.4,damping=3000,pingpong=1`: +0.5 / +0.4 / +0.3 LU. The echoes add to the dry: the loudness rises a little (unlike the reverb, which mixes at constant power).
- **Cost**: 231 s of stereo processed in 0.37 s.


## Reverb

```go
type ReverbSettings struct {
	RoomSize   float64 // 0 (small room, short tail) to 1 (large, long tail)
	Damping    float64 // 0 (bright room) to 1 (muffled room: the treble dies out quickly)
	Width      float64 // 0 (mono) to 1 (decorrelated)
	PreDelayMs float64 // 0 to 200 ms
	Mix        float64 // 0 (dry, no effect) to 1 (reverb only)
}

func Reverb(src io.Reader, sampleRate, channels int, s ReverbSettings) io.Reader
```

Adds space to a sound: the reverb of a room, from the small hall to the large nave. It is the **spatialization** effect par excellence, not to be confused with [`StereoWidth`](#stereo-widener), which widens the image without adding a room.

- **Algorithm**: that of "Freeverb" (Jezar at Dreampoint, public domain), by Schroeder and Moorer: per channel, **eight comb filters** with treble damping in the loop, in parallel, followed by **four all-pass filters** in series. The lengths, chosen for 44.1 kHz, are scaled to the other sample rates (the tail duration is the same at 44.1, 48 and 96 kHz: 1.27 s for `RoomSize = 0.6`). Each channel has lengths offset by 23 samples: the reverb is decorrelated between left and right. The input is the average of the channels, delayed by `PreDelayMs`.
- **Tail duration** (RT60 measured on the impulse response, damping 0.3): 0.6 s at `RoomSize = 0.1`, 0.9 s at 0.4, 1.6 s at 0.7 and 5.3 s at 0.95.
- **Damping**: at `RoomSize = 0.8`, the treble / bass ratio of the tail (from 0.6 to 1.6 s) goes from +12.5 dB without damping to −23 dB with `Damping = 1`.
- **Calibrated level**: the reverberated part is scaled on the energy of the impulse response, computed at startup: white noise comes out of the reverb with the same power as at the input (±1.5 dB measured for five combinations of size, damping and delay). `Mix` blends the dry and the wet **at constant power** (`cos(Mix·π/2)` for the dry, `sin(Mix·π/2)` for the wet): the volume barely moves when the mix is raised (a linear fade would lower it by 3 dB at 0.5). `Mix = 0.25` puts 15% of the power in reverb, `0.5` half.
- **`Width`** blends the two channels of the reverberated part (stereo only): `0` makes them identical, `1` leaves them decorrelated. Ignored in mono and beyond two channels.
- **The tail is cut at the end of the stream.** The output has exactly the length of the input, like all the effects: the reverb of a track stops dead with the last sample. To let it die out, add silence at the end of the input (`ffmpeg … -af apad=pad_dur=4`). After the end of the signal, the tail of a small room reaches exactly zero, and tiny states are brought back to zero (no denormal numbers, which would slow the computation after a long silence).
- Values are brought back into their bounds (NaN counts as 0). If `Mix` is zero, or if `sampleRate <= 0`, the stream is returned as is. A soft ceiling (knee at 0.8) rounds the peaks that would exceed full scale.
- **Cost**: 231 s of stereo (`sample03`) processed in 1.9 s (about 120 times real time), 11 MB of memory.
- **Measured on the three tracks of `testdata/`** (`-fx reverb`, default settings: `RoomSize = 0.5`, `Damping = 0.5`, `Mix = 0.25`): the integrated loudness moves by −0.2 to 0 LU (−19.4 / −13.3 / −7.9 LUFS) and the peak by 0 to 0.6 dB downwards; the loudness range (LRA) drops by 0.2 to 0.3 LU: a reverb fills the gaps between notes.


## Transient shaper

```go
type TransientSettings struct {
	Attack  float64 // from -1 (flattened attack) to +1 (pronounced attack)
	Sustain float64 // from -1 (shortened tail) to +1 (lengthened tail)
}

func TransientShaper(src io.Reader, sampleRate, channels int, s TransientSettings) io.Reader
```

Accentuates or softens the **attack** of sounds (the impact of a kick drum, a snare, a pick) and **their tail** (the resonance that follows), **without a threshold**: the effect follows the shape of the sounds, not their level. It is the only effect of the library that really increases (or decreases) the dynamics at the scale of the note, where the compressor and the limiter can only reduce it.

- **Principle**: two envelopes of the peak level are compared, a fast one (rises in 1 ms, falls in 50 ms) and a slow one (rises in 25 ms, falls in 350 ms). At the start of a sound, the fast one leads the slow one: this is the attack. In the tail of a dying sound, the slow one stays above: this is the sustain. The gain in dB is proportional to the gap: `Attack = +1` doubles, in dB, the lead of the attack over the body of the sound; `Attack = −1` removes it; `Sustain` does the same with the tail (it mostly acts on the end of the resonance, from 100 to 300 ms after the attack for a sound that decays in 90 ms: it changes the slope of the decay).
- **Independent of level**: the same snare hit is processed the same way at −40, −30 and −20 dBFS (gain of +10.7, +11.2 and +11.4 dB on the attack at `Attack = 1`).
- **A steady sound is not touched**: a sine from 40 Hz to 8 kHz comes out within ±0.2 dB with less than −45 dB of distortion, even at the extreme settings. Under 2 dB of gap between the envelopes, no gain is applied ("dead zone"): it absorbs the ripple of the envelope of very low frequencies, which would otherwise turn into modulation.
- Gain limited to ±12 dB and smoothed over 0.5 ms. **Nothing is touched under −70 dBFS** (slow envelope): no pumping of the background noise, and silence stays exactly silence.
- **Linked detection** (loudest channel, same gain for all): the stereo image does not move.
- **No look-ahead**: the gain cannot precede the very first millisecond of a sound. Flattening an attack (`Attack < 0`) therefore keeps the very first periods almost intact.
- Boosting the attack makes the peaks climb, without compensation: a **soft ceiling** (knee at 0.8) rounds those that would exceed full scale. **On a very loud master, whose peaks are already at 0 dBFS, there is almost nothing left to gain on the attack.**
- No effect (identical stream) if `Attack` and `Sustain` are zero or NaN, or if `sampleRate <= 0`. Values are brought back into [−1, 1].

**Measured on the three tracks of `testdata/`** (`-fx transient:attack=0.7 -loudness`, peak / integrated loudness ratio, called PLR, before → after):

| Track (original peak) | `attack=0.7` | `attack=-0.7` | `sustain=0.7` | `sustain=-0.7` |
|-----------------------|--------------|---------------|---------------|----------------|
| quiet (−2.8 dBFS) | PLR 16.4 → 17.8 (+1.4) | 16.4 → 14.6 (−1.8) | −0.1 | 0.0 |
| medium (−0.2 dBFS) | 13.1 → 12.8 (−0.3) | 13.1 → 12.6 (−0.5) | −0.3 | −0.3 |
| very loud (0.0 dBFS) | 7.7 → 7.5 (−0.2) | 7.7 → 7.5 (−0.2) | −0.1 | −0.3 |

The effect is only clear on the quiet track: on the other two, whose peaks are already at the ceiling, the peak can no longer rise and the attack gain is absorbed by the soft ceiling (the peak stays at −0.1 / 0.0 dBFS). The loudness range (LRA), which measures 3 s windows, barely moves (from −0.9 to +0.6 LU): it is not the right measure for dynamics at the scale of the note, hence the PLR and the crest factor (tested on a synthetic drum loop: 14.3 dB → 20.3 dB at `Attack = 0.8` and 13.4 dB at `−0.8`).


## Crossfeed for headphones

```go
type CrossfeedSettings struct {
	Strength float64 // 0 (no effect) to 1 (bass almost brought to the center)
	CutoffHz float64 // below it, the channels mix; <= 0 → 700
	DelayMs  float64 // delay of the crossed signal, from 0 to 1 ms; 0 by default
}

func Crossfeed(src io.Reader, sampleRate, channels int, s CrossfeedSettings) io.Reader
```

Adapts a stereo mix to listening on **headphones**: it mixes a little of each channel into the other, as the air does between two speakers, which reduces the listening fatigue of a mix that isolates the two ears too much (a guitar on the left, a bass on the right). It is the opposite of [`StereoWidth`](#stereo-widener), which widens the image for speakers.

```
L' = L + k × (LP(R) − LP(L))      R' = R + k × (LP(L) − LP(R))      with k = Strength / 2
```

`LP` is a first-order low-pass at `CutoffHz`. In mid / side terms:

- **the mid (`L + R`) is never touched**: the result stays mono compatible, and a sound at the center comes out **identical, bit for bit** (tested at −12 dBFS) as long as its peaks stay under the soft ceiling common to all `-fx` (see [`-fx`](cli.md#adding-effects--fx)): on `sample03` copied as `L = R`, 3% of the samples differ, all of them peaks above −1.9 dBFS (maximum gap 1,563 out of 32,768);
- **only the side (`L − R`) is reduced under the cutoff**, by a factor close to `1 − Strength` at low frequencies: `Strength = 0.6` reduces the side by 7.5 dB at 100 Hz, `Strength = 1` by 17 dB (the phase shift of the low-pass prevents exact cancellation); the treble barely moves (side at 2 kHz: −0.5 dB, at 8 kHz: −0.03 dB, at `Strength = 1`).
- A sound entirely on the left leaks to the right in the bass only: −10.5 dB at 100 Hz and less than −30 dB at 8 kHz for `Strength = 0.6`.
- **`DelayMs`** delays the crossed signal (about 0.25 ms imitates the time difference between the two ears): more depth, but center sounds are colored (2.4 dB at most between 300 Hz and 1 kHz at `Strength = 0.6`), and the mid is then no longer strictly preserved. 0 by default.
- Only stereo streams (`channels = 2`) are processed; mono and more than two channels are returned as is, as are zero or NaN `Strength`, `sampleRate <= 0` or `CutoffHz >= Nyquist`. Values are brought back into their bounds.
- **Measured with `-fx crossfeed`** (`Strength = 0.6`) on the three tracks of `testdata/` (loudness of the mid and the side, computed on `(L+R)/2` and `(L−R)/2`): the mid does not move (−24.3 / −16.8 / −11.1 LUFS before and after); the side drops by 5.2 / 1.2 / 0.5 dB (quiet / medium / very loud). The quiet track is the one whose bass is the most lateral; on the other two, the bass is already almost at the center and there is little to bring back.


## Stereo widener

```go
func StereoWidth(src io.Reader, sampleRate, channels int, width float64) io.Reader
```

Mid/side processing: `width` multiplies the "side" signal (`(L − R) / 2`) above **200 Hz**. `1` = unchanged, `1.5` to `2` = clearly wider, `0` = mono above 200 Hz; the value is brought back into `[0, MaxWidth]` (`MaxWidth = 3`).

- The mid (`(L + R) / 2`: voice, kick drum, bass) is never modified, so **`L + R` is preserved**: the result stays mono compatible (to 1 LSB of rounding).
- Under 200 Hz, the side keeps its level (it is only phase-shifted by the 4th-order Linkwitz-Riley split filter): the bass stays at the center.
- Only stereo streams (`channels = 2`) are processed; mono, more than two channels, `width = 1` or `NaN` return the stream as is.
- Widening can push an already loud signal over full scale: the peaks are rounded by a soft ceiling (knee at 0.8), not clipped hard. There is no makeup gain: the level of the center stays the same.

It is a **spatialization** effect: it does not touch the dynamics.


## Single-band presets

```go
func BassBoost(src io.Reader, sampleRate, channels int, intensity float64) io.Reader
func MidBoost(src io.Reader, sampleRate, channels int, intensity float64) io.Reader
func TrebleBoost(src io.Reader, sampleRate, channels int, intensity float64) io.Reader
```

| Function      | Filter                                          |
|---------------|-------------------------------------------------|
| `BassBoost`   | low-shelf at **120 Hz**                         |
| `MidBoost`    | bell (peaking) at **1 kHz**, Q = 0.7 (wide, about 2 octaves) |
| `TrebleBoost` | high-shelf at **4 kHz**                         |

`intensity` goes from `-1.0` (band −15 dB) to `+1.0` (band +15 dB); `0` = signal unchanged, and values outside the interval are brought back into `[-1, 1]`. For `TrebleBoost`, the stream is returned as is if the cutoff exceeds Nyquist (`sampleRate < 8000`).
