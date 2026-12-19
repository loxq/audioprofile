package audioprofile

import (
	"io"
	"math"
)

// LoFiSettings configures the lo-fi effect. A zero field disables its part: an empty struct has no effect.
type LoFiSettings struct {
	LowCutHz     float64 // 2nd-order high-pass: removes the bass, like a small speaker; 0: none
	HighCutHz    float64 // 4th-order low-pass: removes the treble, like an old tape or a telephone; 0: none
	Bits         int     // quantization to this number of bits, from 1 to 15: the grain of an old converter; 0 or >= 16: none
	SampleRateHz float64 // sample-rate reduction, by sample-and-hold (the aliasing is intended); 0 or >= that of the stream: none
	Wobble       float64 // from 0 to 1: speed instability of a turntable or a cassette (wow and flutter)
	DriveDB      float64 // soft magnetic-tape saturation, from 0 to 24 dB
	Crackle      float64 // from 0 to 1: vinyl crackle, about 2 + 18 × Crackle per second
	Hiss         float64 // from 0 to 1: tape hiss, from −60 dBFS RMS (almost nothing) to −40 dBFS (Hiss = 1)
}

const (
	lofiWowRateHz     = 0.6    // wow speed (slow pitch drift)
	lofiFlutterRateHz = 7.3    // flutter speed (fast tremble)
	lofiWowDeviation  = 0.004  // pitch deviation of the wow at Wobble = 1: ±0.4%
	lofiFlutterDev    = 0.0012 // pitch deviation of the flutter at Wobble = 1: ±0.12%
	lofiBaseDelayMs   = 4.0    // mean delay of the line that modulates the pitch, made up by the reader
	lofiHissBaseDB    = -60.0
	lofiHissSpanDB    = 20.0
	lofiHissCutoffHz  = 6000.0 // the hiss is filtered: more bass than hissing
	lofiCrackleBaseHz = 2.0
	lofiCrackleSpanHz = 18.0
	lofiClickDecayMs  = 0.5
	lofiClickBaseDB   = -45.0
	lofiClickSpanDB   = 27.0
	lofiLowCutOrder   = 2
	lofiHighCutOrder  = 4
	lofiSeed          = 88172645463325252 // arbitrary seed (the one from Marsaglia's example)
)

// LoFi returns a PCM stream (s16le, interleaved) degraded like an old medium: a "lo-fi" sound.
//
// The stages, in order, are all optional (a zero field disables it):
//
//  1. DriveDB: soft magnetic-tape saturation (the library's tube-type saturation, oversampled),
//     calibrated to change nothing on weak signals;
//  2. Wobble: speed instability, that is, the pitch oscillating. Two oscillations add up: a slow wow (0.6 Hz,
//     ±0.4% at Wobble = 1) and a fast flutter (7.3 Hz, ±0.12%). They go through a delay line with interpolated reads
//     (see Chorus); both channels drift together. The mean delay of 4 ms is made up: the stream keeps its
//     length and its alignment with the input;
//  3. SampleRateHz: sample rate reduced by sample-and-hold, with no anti-aliasing filter: the
//     treble folds back into the audible spectrum, which is the sound of old samplers. A non-integer ratio
//     (44100 → 8000) is handled by a phase accumulator;
//  4. Bits: quantization of each sample to this number of bits, without dither: a quantization
//     distortion, more and more audible at low levels;
//  5. LowCutHz and HighCutHz: reduced bandwidth (2nd-order high-pass, 4th-order low-pass);
//  6. Crackle and Hiss: crackles (impulses that die out in 0.5 ms, of random amplitude, shared by the
//     channels, as on a groove) and hiss (white noise filtered at 6 kHz, independent on each channel).
//
// **With noise (Crackle or Hiss), silence is no longer silence**: the effect adds some. The noise comes from a
// fixed-seed generator whose state is in the stage: two passes over the same stream give the same result, whatever
// the way of reading. Without noise, silence stays exactly silence.
//
// Nothing is compensated in level: reducing the bandwidth lowers the loudness. A soft ceiling (knee at 0.8)
// rounds the peaks. Values are clamped to their bounds (NaN counts as 0). If all fields are zero,
// or if sampleRate <= 0, the stream is returned as is.
func LoFi(src io.Reader, sampleRate, channels int, s LoFiSettings) io.Reader {
	return newChainReader(src, sampleRate, channels, chain{effects: []effectSpec{s}})
}

// stage builds the lo-fi stage (nil if it has no effect).
func (s LoFiSettings) stage(fs float64, channels int) frameStage {
	wobble := unitMix(s.Wobble)
	l := newLoFi(fs, channels, s, lofiWowDeviation*wobble, lofiFlutterDev*wobble)
	if l == nil {
		return nil // no nil *lofi in the interface: the reader would take it for a stage
	}
	return l
}

// lofi is the lo-fi stage.
type lofi struct {
	channels int
	delay    int // mean delay of the pitch line, in frames (the latency made up)

	sats   []*saturator // saturation (may be nil)
	invLin float64

	lines []*modDelay // delay line of each channel (nil without Wobble)
	wow   lfo
	flut  lfo
	wowD  float64 // amplitude of the wow delay, in samples
	flutD float64 // and of the flutter

	srStep  float64 // phase increment of the sample-and-hold (nil: 0)
	srPhase float64
	held    []float64

	step float64 // quantization step, int16 scale (0: none)

	filters [][]biquad // bandwidth filters, per channel

	hiss   float64 // hiss amplitude (before normalization)
	hissLP []biquad
	crack  float64 // crackle probability per frame (0: none)
	click  float64 // current value of the crackle in progress (shared)
	clickK float64 // decay per frame
	crackC float64 // Crackle, for the amplitude
	rng    uint64
}

// newLoFi builds the stage; wowDev and flutterDev are the relative pitch deviations (0.004 = ±0.4%).
func newLoFi(fs float64, channels int, s LoFiSettings, wowDev, flutterDev float64) *lofi {
	if fs <= 0 || channels < 1 {
		return nil
	}
	clean := func(v float64) float64 {
		if math.IsNaN(v) || v < 0 {
			return 0
		}
		return v
	}
	l := &lofi{channels: channels, rng: lofiSeed}
	active := false

	if drive := math.Min(maxDriveDB, clean(s.DriveDB)); drive > 0 {
		l.sats = newSaturators(fs, channels, saturation{driveDB: drive, stages: 1})
		const eps = 1e-4
		l.invLin = eps / l.sats[0].shape(eps)
		active = true
	}
	if wowDev > 0 || flutterDev > 0 {
		l.delay = int(math.Round(lofiBaseDelayMs / 1000 * fs))
		if l.delay < 8 {
			l.delay = 8
		}
		// pitch deviation d (relative) at speed r: delay depth d / (2π r) seconds
		l.wowD = wowDev / (2 * math.Pi * lofiWowRateHz) * fs
		l.flutD = flutterDev / (2 * math.Pi * lofiFlutterRateHz) * fs
		maxD := l.wowD + l.flutD
		if maxD > float64(l.delay)-3 { // the delay must stay >= 2 samples for the interpolation
			scale := (float64(l.delay) - 3) / maxD
			l.wowD, l.flutD = l.wowD*scale, l.flutD*scale
		}
		for ch := 0; ch < channels; ch++ {
			l.lines = append(l.lines, newModDelay(l.delay+int(math.Ceil(l.wowD+l.flutD))+4))
		}
		l.wow, l.flut = newLFO(lofiWowRateHz, fs, 0), newLFO(lofiFlutterRateHz, fs, 0.3)
		active = true
	}
	if sr := clean(s.SampleRateHz); sr > 0 && sr < fs {
		l.srStep = sr / fs
		l.srPhase = 1 - l.srStep // the first sample is taken, then one every 1/srStep
		l.held = make([]float64, channels)
		active = true
	}
	if s.Bits >= 1 && s.Bits <= 15 {
		l.step = math.Pow(2, float64(16-s.Bits))
		active = true
	}
	var coefs []coeffs
	if f := clean(s.LowCutHz); f > 0 && f < fs/2 {
		coefs = append(coefs, butterworth(fs, f, 0, lofiLowCutOrder, true)...)
	}
	if f := clean(s.HighCutHz); f > 0 && f < fs/2 {
		coefs = append(coefs, butterworth(fs, f, 0, lofiHighCutOrder, false)...)
	}
	if len(coefs) > 0 {
		for ch := 0; ch < channels; ch++ {
			f := make([]biquad, len(coefs))
			for i, c := range coefs {
				f[i] = biquad{coef: c}
			}
			l.filters = append(l.filters, f)
		}
		active = true
	}
	if h := unitMix(s.Hiss); h > 0 {
		rmsDB := lofiHissBaseDB + lofiHissSpanDB*h
		lp := onePole(fs, math.Min(lofiHissCutoffHz, fs/2*0.9), false)
		// the hiss is filtered white noise: we normalize so that its RMS level is the announced one
		probe := biquad{coef: lp}
		var energy float64
		for n := 0; n < 4096; n++ {
			x := 0.0
			if n == 0 {
				x = 1
			}
			y := probe.process(x)
			energy += y * y
		}
		l.hiss = 32768 * math.Pow(10, rmsDB/20) * math.Sqrt(3) / math.Sqrt(energy) // uniform noise: RMS = amplitude / √3
		for ch := 0; ch < channels; ch++ {
			l.hissLP = append(l.hissLP, biquad{coef: lp})
		}
		active = true
	}
	if c := unitMix(s.Crackle); c > 0 {
		l.crack = (lofiCrackleBaseHz + lofiCrackleSpanHz*c) / fs
		l.clickK = math.Exp(-1 / (lofiClickDecayMs / 1000 * fs))
		l.crackC = c
		active = true
	}
	if !active {
		return nil
	}
	return l
}

func (l *lofi) latency() int {
	if l.lines == nil {
		return 0
	}
	return l.delay
}

// uniform returns a number in [0, 1) (xorshift64*, fixed seed: the result only depends on the number of draws).
func (l *lofi) uniform() float64 {
	l.rng ^= l.rng >> 12
	l.rng ^= l.rng << 25
	l.rng ^= l.rng >> 27
	return float64((l.rng*0x2545F4914F6CDD1D)>>11) / (1 << 53)
}

func (l *lofi) apply(frame []float64) {
	var wowFlut float64
	if l.lines != nil {
		wowFlut = l.wowD*l.wow.next() + l.flutD*l.flut.next()
	}
	srTick := false
	if l.srStep > 0 {
		l.srPhase += l.srStep
		if l.srPhase >= 1 {
			l.srPhase -= 1
			srTick = true
		}
	}
	for ch := range frame {
		y := frame[ch]
		if l.sats != nil {
			y = l.sats[ch].apply(y) * l.invLin
		}
		if l.lines != nil {
			l.lines[ch].push(y)
			y = l.lines[ch].read(float64(l.delay) + wowFlut)
		}
		if l.srStep > 0 {
			if srTick {
				l.held[ch] = y
			}
			y = l.held[ch]
		}
		if l.step > 0 {
			y = math.Round(y/l.step) * l.step
		}
		if l.filters != nil {
			for i := range l.filters[ch] {
				y = l.filters[ch][i].process(y)
			}
		}
		if l.hiss > 0 {
			y += l.hissLP[ch].process((2*l.uniform()-1)*1) * l.hiss
		}
		frame[ch] = y
	}
	if l.crack > 0 {
		if l.uniform() < l.crack { // a crackle: random sign and amplitude
			amp := 32768 * math.Pow(10, (lofiClickBaseDB+lofiClickSpanDB*l.crackC*(0.2+0.8*l.uniform()))/20)
			if l.uniform() < 0.5 {
				amp = -amp
			}
			l.click += amp
		}
		for ch := range frame {
			frame[ch] += l.click
		}
		l.click = flushTiny(l.click * l.clickK)
	}
}
