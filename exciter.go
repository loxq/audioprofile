package audioprofile

import (
	"io"
	"math"
)

// ExciterSettings configures the exciter (harmonic enhancer).
type ExciterSettings struct {
	FreqHz  float64 // split frequency: only what is above it is enhanced; <= 0 → 3000
	Amount  float64 // share of harmonics added, from 0 (no effect) to 1; see the description
	DriveDB float64 // gain pushed into the saturation, from 3 to 24 dB; <= 0 → 20
	Warmth  float64 // saturation asymmetry, from 0 (odd harmonics only) to 1 (even harmonics added)
}

const (
	defaultExciterHz    = 3000.0
	defaultExciterDrive = 20.0
	minExciterDrive     = 3.0
	maxExciterDrive     = 24.0
	maxExciterBias      = 0.5 // maximum asymmetry (Warmth = 1)
)

// Exciter returns a PCM stream (s16le, interleaved) whose treble is enriched with harmonics: brightness
// and presence, which a plain equalization (which only raises what exists) does not give.
//
// The signal goes through a 4th-order Linkwitz-Riley high-pass filter at FreqHz, then through the library's tube-type saturation
// (tanh curve, ×4 oversampling: little aliasing). The same oversampling chain without saturation, which has exactly the
// same delay, is subtracted from it: only what the saturation **added** remains (the harmonics, and the slight compression
// of the fundamental). A second high-pass removes what falls below FreqHz, and the result, multiplied by Amount, is
// added to the original signal, which is never delayed or modified:
//
//	output = input + Amount × highpass(saturation(highpass(input)) − same chain without saturation)
//
// The alignment of the delays is essential: adding the saturated path directly (delayed by a few samples
// by the oversampling filters) to the dry signal would make a comb filter, with a 13 dB notch at 10 kHz.
//
// The saturation is calibrated to return a weak signal identically: **harmonics only appear if the
// treble is strong enough to make it work** (the drive is absolute, in dBFS); on a weak signal, the exciter
// does almost nothing. Increase DriveDB to get some on quieter treble. Warmth > 0 makes the saturation
// asymmetric, which adds even harmonics (octave, warmth) to the odd ones (fifth, bite). Since the
// fundamental is slightly compressed by the saturation, its level moves by ±1.6 dB at most at Amount = 1 on a treble tone at −20 dBFS
// (up to −4.6 dB on a very loud treble tone, at −14 dBFS: deep saturation); it does not move on a small signal.
//
// Channels are processed separately. Since the added harmonics can exceed full
// scale, a soft ceiling (knee at 0.8) rounds the peaks. Values are clamped to their bounds
// (NaN counts as 0). If Amount is zero, or if sampleRate <= 0 or FreqHz >= Nyquist, the stream is returned as is.
func Exciter(src io.Reader, sampleRate, channels int, s ExciterSettings) io.Reader {
	return newChainReader(src, sampleRate, channels, chain{effects: []effectSpec{s}})
}

// stage builds the exciter stage (nil if it has no effect).
func (s ExciterSettings) stage(fs float64, channels int) frameStage {
	clamp := func(v, lo, hi float64) float64 {
		if math.IsNaN(v) {
			return 0
		}
		return math.Max(lo, math.Min(hi, v))
	}
	amount := clamp(s.Amount, 0, 1)
	f := s.FreqHz
	if f <= 0 {
		f = defaultExciterHz
	}
	if amount == 0 || fs <= 0 || channels < 1 || math.IsNaN(f) || f >= fs/2 {
		return nil
	}
	drive := s.DriveDB
	if !(drive > 0) {
		drive = defaultExciterDrive
	}
	drive = clamp(drive, minExciterDrive, maxExciterDrive)
	warmth := clamp(s.Warmth, 0, 1)

	e := &exciter{amount: amount, chans: make([]exciterChannel, channels)}
	sats := newSaturators(fs, channels, saturation{driveDB: drive, bias: warmth * maxExciterBias, stages: 1})
	// small-signal gain of the saturation: what must be divided out so that a weak signal
	// comes out identical, and only strong, compressed signals produce harmonics
	const eps = 1e-4
	lin := sats[0].shape(eps) / eps
	e.invLin = 1 / lin
	for ch := range e.chans {
		e.chans[ch] = exciterChannel{pre: newLR4(highPass(fs, f, defaultQ)), post: newLR4(highPass(fs, f, defaultQ)), sat: sats[ch], lin: newLinearOversampler(fs)}
	}
	return e
}

type exciterChannel struct {
	pre, post lr4
	sat       *saturator
	lin       *linearOversampler
}

// linearOversampler is the saturator's oversampling chain without the saturation: same filters,
// hence same delay and same frequency response. Subtracted from the saturator's output, it leaves only what
// the nonlinearity added.
type linearOversampler struct {
	up, down [4]biquad
}

func newLinearOversampler(fs float64) *linearOversampler {
	l := &linearOversampler{}
	for i, q := range butterworth8Q {
		c := lowPass(fs*oversample, oversampleHz*fs, q)
		l.up[i], l.down[i] = biquad{coef: c}, biquad{coef: c}
	}
	return l
}

// process takes a sample (int16 scale) and returns it delayed as the saturator does.
func (l *linearOversampler) process(y float64) float64 {
	x := y / 32768
	var o float64
	for k := 0; k < oversample; k++ {
		u := 0.0
		if k == 0 {
			u = x * oversample
		}
		for i := range l.up {
			u = l.up[i].process(u)
		}
		for i := range l.down {
			u = l.down[i].process(u)
		}
		o = u
	}
	return o * 32768
}

type exciter struct {
	amount, invLin float64
	chans          []exciterChannel
}

func (e *exciter) apply(frame []float64) {
	for ch, x := range frame {
		c := &e.chans[ch]
		hi := c.pre.process(x)
		added := c.sat.apply(hi)*e.invLin - c.lin.process(hi) // only what the saturation adds
		frame[ch] = x + e.amount*c.post.process(added)
	}
}
