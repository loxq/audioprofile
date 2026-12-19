# Loudness measurement, normalization and A/B comparison

[← Back to the README](../README.md)

## Loudness measurement

```go
type Loudness struct {
	IntegratedLUFS float64 // integrated loudness (valid if Valid)
	RangeLU        float64 // loudness range, LRA (valid if HasRange)
	PeakDBFS       float64 // sample peak
	Valid, HasRange bool
}

func MeasureLoudness(src io.Reader, sampleRate, channels int) (Loudness, error)
func NewLoudnessMeter(sampleRate, channels int) *LoudnessMeter // io.Writer: Write, then Loudness()
```

Measures according to **ITU-R BS.1770-4** and **EBU R128**, the reference for broadcast and streaming:

- **Integrated loudness (LUFS)**: the signal goes through K-weighting (a +4 dB high shelf around 1.7 kHz that models the head, then a 38 Hz high-pass), then the energy is averaged over 400 ms blocks (75% overlap) with a **double gate**: −70 LUFS absolute, then −10 LU under the mean of the remaining blocks. Quiet passages and silence therefore do not pull the measurement down. The gates are computed on the mean of the energies, never on a mean of LUFS values.
- **Loudness range (LRA, EBU Tech 3342)**: the gap between the 10% and 95% percentiles of the short-term levels (3 s), after the −70 LUFS and −20 LU gates. A steady signal gives 0; two levels 10 dB apart give about 10 LU. It is the measure of the **dynamics** at the scale of a track.
- **Sample peak (dBFS)**: not the inter-sample peak (*true peak*).
- Calibration: a 1 kHz sine at X dBFS on both channels gives X LUFS (−23 dBFS → −23.0 LUFS, EBU Tech 3341 test case); on a single channel, 3.01 dB less.
- **Streaming**: `LoudnessMeter` receives the bytes through `Write`, in chunks of any size (even byte by byte: the result is identical), and only keeps the energy of each 100 ms step (about 10 values per second).
- **"Not valid" result** (`Valid` or `HasRange` false, never `-Inf` or `NaN`): silence, empty stream, less than 400 ms of audible signal, and for the range, less than 3 s.
- All channels have the same weight: exact in mono and stereo, approximate beyond (the recommendation weights the surround channels of 5.1 and ignores the bass channel).
- **Cross-checked with ffmpeg**: on two synthetic signals at 48 kHz, the difference with ffmpeg's `ebur128` filter is 0.007 LU on the integrated loudness and 0.001 LU on the range; on the three tracks of `testdata/` and a processed output, it is at most 0.1 LU (integrated loudness and range), up to the rounding of the display. The filter coefficients at 48 kHz are those of the recommendation's table, to within 10⁻⁹.


## Loudness normalization

```go
type NormalizeOptions struct {
	TargetLUFS float64 // target integrated loudness, in [-70, 0]
	CeilingDB  float64 // sample peak ceiling, in [-40, 0] (0 = full scale)
	MaxBoostDB float64 // maximum gain granted; <= 0 → 24
}

func NormalizeLoudness(pcm []byte, sampleRate, channels int, o NormalizeOptions) ([]byte, NormalizeResult, error)
```

Brings the **integrated loudness** of a track to a target, for example **−14 LUFS** (reference level of many streaming services) or **−23 LUFS** (EBU R128 broadcast). The signal receives a gain, then the [limiter](blocks.md#limiter) at `CeilingDB` (−1 dBFS in general): the peaks never exceed the ceiling. The gain and the limiter are in the same chain, in floating point: a gain that exceeds full scale is not clipped before the limiter sees it.

- **Iteration**: the limiter lowers the obtained loudness a little, so the gain is corrected and the loudness measured again, until it falls within 0.1 LU of the target (at most 8 passes). Each pass starts again from the original signal. Measured with ffmpeg on the three tracks of `testdata/`, at −14 and −23 LUFS: from −14.039 to −14.005 and from −23.007 to −23.005 LUFS.
- **Lowering** does not need the limiter (if the peaks stay under the ceiling): the result is then exactly the signal multiplied by a gain.
- **Unreachable target**: the result says so (`Reached`, `Reason`) and returns the closest that was obtained, without exceeding the ceiling. Two cases: a very weak track that would need more than `MaxBoostDB` of gain, and a ceiling (or peaks) that prevents going louder (the limiter would crush the track: we stop when the gain no longer brings loudness).
- `NormalizeResult` also gives the `Before` and `After` loudness, the applied gain, and whether the limiter acted (`Limited`).
- Silence, empty stream or less than 400 ms of signal: returned as is, without error (`Reason` explains). An invalid target or ceiling (NaN, out of bounds) gives an error and the signal as is. The input is never modified.
- The ceiling applies to sample peaks, **not to inter-sample peaks** (*true peak*): aim for −1 dBFS or less for margin.
- Works on an in-memory buffer.


## Continuous measurement (Meter)

`Meter` measures a stream as it flows **without modifying it**: peak and RMS level per channel, momentary and short-term loudness, and spectrum. It is used to display a VU meter or an analyzer, or to monitor a stream in production (silence, clipping, loudness drift). With a `Meter` before the chain and another after it, the difference between the two shows what it does: this is what the [tuning panel](tuning.md#tuning-panel--serve) displays.

```go
func NewMeter(sampleRate, channels int) *Meter
func (m *Meter) Wrap(src io.Reader) io.Reader
func (m *Meter) Write(p []byte) (int, error)
func (m *Meter) Snapshot() MeterSnapshot
func (m *Meter) SpectrumFreqs() []float64

type MeterSnapshot struct {
	Frames int64

	PeakDBFS  []float64
	RMSDBFS   []float64
	ClipCount int64

	MomentaryLUFS  float64
	MomentaryValid bool
	ShortTermLUFS  float64
	ShortTermValid bool

	SpectrumDBFS []float64
}
```

```go
in, out := audioprofile.NewMeter(44100, 2), audioprofile.NewMeter(44100, 2)
chain := audioprofile.ApplyProfile(in.Wrap(src), 44100, 2, audioprofile.Rock, 1) // Wrap returns the stream as is, measured in passing
processed := out.Wrap(chain)

// later, from any goroutine: the snapshot consumes nothing and does not disturb the stream
snap := out.Snapshot()
```

- **Plugging in**: `Wrap(src)` returns the stream identically while measuring it, like an `io.TeeReader`; `Write` receives the bytes (it is an `io.Writer`, for `io.MultiWriter`). The bytes can arrive in chunks of any size.
- **Reading**: `Snapshot` can be read from any goroutine, without a long lock or any effect on the stream, and several readers (several open pages) see the same values. A snapshot is independent of the previous ones.
- **Levels**: in dBFS, 0 being the full scale of a sine. `PeakDBFS` is the **sample** peak (not the inter-sample peak, *true peak*) over the last 200 ms; `RMSDBFS` the RMS level over the last 300 ms, the window of a VU meter. `ClipCount` counts the full-scale samples since the start: compare two snapshots to see a recent clipping.
- **Loudness**: ITU-R BS.1770 K-weighting, like `MeasureLoudness`. `MomentaryLUFS` covers 400 ms, `ShortTermLUFS` 3 s, and each is only valid (`…Valid`) once its window is full. On a steady signal, they give the integrated loudness of `MeasureLoudness` to within 0.1 LU. The integrated loudness (with gates) is not there: use `LoudnessMeter`.
- **Spectrum**: `SpectrumDBFS` gives the level of 64 bands spread on a logarithmic scale from 20 Hz to 20 kHz (a little less at a low sample rate), whose center frequencies `SpectrumFreqs` gives. It is computed on the last 4096 frames, mixed to mono, with a Hann window. In a band, it is the **strongest bin** of the transform: a sine of amplitude A reads `20·log10(A)` there to within 1.4 dB, and noise reads flat. The bands narrower than a bin (low frequencies) share the same bins.
- **Silence**: a zero or not yet known value is `MeterFloorDB` (−120), never −Inf or NaN, so that a snapshot can be written as is in JSON.
- **Cost**: about 0.6 ms to measure one second of stereo at 44.1 kHz (measured), and 90 µs per snapshot, Fourier transform included, which is only redone if new frames have arrived. A stream and its measurements page cost less than one percent of a core.
- With invalid parameters (`sampleRate <= 0`, `channels < 1`), a `Meter` ignores what is sent to it and only returns silence values.

### Equalizer curve

```go
func BandsResponse(sampleRate int, bands []Band, freqsHz []float64) []float64
func (s ProfileSettings) EQResponse(sampleRate int, intensity float64, freqsHz []float64) []float64
```

`BandsResponse` gives the gain (dB) of a series of bands at each of the frequencies: the response of what `Equalizer` would apply. `EQResponse` gives it for the equalizer of a profile, **at the requested intensity and with the automatic gain included** (that of `ApplyProfileSettings`): this is the curve to draw on the spectrum. Only the equalization is in it, not the compressor, the saturation or the multiband, which depend on the signal. Invalid frequencies or ones beyond Nyquist give 0; a zero or NaN intensity gives zeros.

## Holding a loudness on the fly

`NormalizeLoudness` needs the whole track. For a stream, [`ApplyProfileToTarget`](profiles.md#steering-the-output-level) measures the K-weighted loudness of its own output (the same filter and gate as above, in 100 ms steps over a 3 s window) and corrects a gain slowly toward a target; the command-line form is [`-out-lufs`](cli.md#holding-the-output-loudness--out-lufs).

## A/B comparison at equal loudness

```go
func MatchGains(original, processed []byte, sampleRate, channels int) (originalDB, processedDB float64)
func ApplyGain(pcm []byte, gainDB float64) []byte
func Alternate(a, b []byte, sampleRate, channels int, segmentSeconds float64) []byte
func SegmentFrames(sampleRate int, segmentSeconds float64) int
```

Comparing a processed sound with the original when it is louder is misleading: the louder one almost always seems "better". These functions work on in-memory buffers (not on streams):

- **`MatchGains`** measures the **loudness** of the two signals ([integrated LUFS](#loudness-measurement), which follow what we hear better than the RMS level: at equal RMS level, a low-pitched signal seems less loud than a 3 kHz signal) and returns the gains to apply to equalize them. On an excerpt of less than 400 ms, which has no integrated loudness, it falls back on the RMS level. **The louder one is attenuated, the other is never raised**: no risk of clipping. A silent signal receives no gain.
- **`ApplyGain`** returns a copy multiplied by a gain in dB, rounded and clipped to 16 bits (0 dB = identical copy).
- **`SegmentFrames`** gives the length of a segment in frames: this is what lets the command announce the source changes.
- **`Alternate`** alternates `a` and `b` every `segmentSeconds` seconds, starting with `a`. It is a true A/B: both streams are read at the same position, the music does not break off, only the source changes. Each change is a **15 ms linear crossfade** (constant gain: `a` and `b` being the same music, a constant-power crossfade would add 3 dB). Two identical streams come out identical, bit for bit. The output has the length of the shorter of the two.

The command assembles them with the `-ab` option ([see the command](cli.md#comparing-by-ear--ab)).
