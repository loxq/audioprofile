package audioprofile

import (
	"io"
	"math"
)

// CrossfeedSettings configures the crossfeed for headphones.
type CrossfeedSettings struct {
	Strength float64 // from 0 (no effect) to 1 (bass almost brought to the center); 0.5 to 0.7 is a common setting
	CutoffHz float64 // frequency below which the channels mix; <= 0 → 700
	DelayMs  float64 // delay of the crossed signal, from 0 to 1 ms; 0 by default (see the description)
}

const (
	defaultCrossfeedHz = 700.0
	maxCrossfeedDelay  = 1.0 // ms
)

// Crossfeed returns a PCM stream (s16le, interleaved) suited to headphone listening: it mixes a little of each
// channel into the other, as the air does between two speakers, which reduces the listening fatigue of a stereo
// mix that isolates the two ears too much (a guitar on the left, a bass on the right). It is the inverse of
// StereoWidth, which widens the image for speakers.
//
// Each channel receives a share of the opposite channel filtered by a first-order low-pass at CutoffHz, and loses the
// equivalent share of itself:
//
//	L' = L + k × (LP(R) − LP(L))      R' = R + k × (LP(L) − LP(R))      with k = Strength / 2
//
// In mid/side terms, the mid (L + R) is never touched, so the result stays mono-compatible and a sound
// at the center comes out identical; only the side (L − R) is reduced below CutoffHz, by a factor close to
// (1 − Strength) at low frequency: Strength = 0.6 reduces the side by 7.5 dB at 100 Hz, Strength = 1 by 17 dB (the phase shift of the
// low-pass prevents exact cancellation). Above a few times CutoffHz, nothing moves.
//
// DelayMs delays the crossed signal (about 0.25 ms imitates the time difference between the two ears),
// which gives more depth but colors center sounds between 300 Hz and 1 kHz (up to about 2.4 dB at Strength = 0.6): the
// mid is then no longer strictly preserved. It is 0 by default.
//
// Only stereo streams (channels = 2) are processed. No effect (identical stream) if Strength is zero or NaN, if
// sampleRate <= 0 or if CutoffHz is >= Nyquist. Values are clamped to their bounds.
func Crossfeed(src io.Reader, sampleRate, channels int, s CrossfeedSettings) io.Reader {
	return newChainReader(src, sampleRate, channels, chain{effects: []effectSpec{s}})
}

// stage builds the crossfeed stage (nil if it has no effect).
func (s CrossfeedSettings) stage(fs float64, channels int) frameStage {
	strength := s.Strength
	if math.IsNaN(strength) {
		strength = 0
	}
	strength = math.Max(0, math.Min(1, strength))
	f := s.CutoffHz
	if f <= 0 {
		f = defaultCrossfeedHz
	}
	if strength == 0 || channels != 2 || fs <= 0 || math.IsNaN(f) || f >= fs/2 {
		return nil
	}
	delay := s.DelayMs
	if math.IsNaN(delay) {
		delay = 0
	}
	d := int(math.Round(math.Max(0, math.Min(maxCrossfeedDelay, delay)) / 1000 * fs))
	c := &crossfeed{k: strength / 2, d: d}
	for ch := range c.lp {
		c.lp[ch] = biquad{coef: onePole(fs, f, false)}
		c.ring[ch] = make([]float64, d)
	}
	return c
}

type crossfeed struct {
	k    float64
	d    int // delay of the crossed signal, in frames
	lp   [2]biquad
	ring [2][]float64 // delay of each channel's low-pass
	pos  int
}

func (c *crossfeed) apply(frame []float64) {
	lpL, lpR := c.lp[0].process(frame[0]), c.lp[1].process(frame[1])
	crossL, crossR := lpL, lpR // what each channel sends to the other
	if c.d > 0 {
		crossL, crossR = c.ring[0][c.pos], c.ring[1][c.pos]
		c.ring[0][c.pos], c.ring[1][c.pos] = lpL, lpR
		if c.pos++; c.pos == c.d {
			c.pos = 0
		}
	}
	frame[0] += c.k * (crossR - lpL)
	frame[1] += c.k * (crossL - lpR)
}
