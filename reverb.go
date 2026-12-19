package audioprofile

import (
	"io"
	"math"
)

// ReverbSettings configures the reverb.
type ReverbSettings struct {
	RoomSize   float64 // room size, from 0 (small, short tail) to 1 (large, long tail)
	Damping    float64 // absorption of the treble in the tail, from 0 (bright room) to 1 (muffled room)
	Width      float64 // stereo width of the reverb, from 0 (mono) to 1 (decorrelated)
	PreDelayMs float64 // delay before the reverb, from 0 to 200 ms
	Mix        float64 // share of reverb, from 0 (dry sound, no effect) to 1 (reverb only)
}

// Settings of the Schroeder-Moorer algorithm popularized by "Freeverb" (Jezar at Dreampoint,
// public domain): eight damped comb filters in parallel, then four
// all-pass filters in series. The lengths were chosen for 44.1 kHz and are scaled
// to other sample rates.
var (
	reverbCombLengths    = [8]int{1116, 1188, 1277, 1356, 1422, 1491, 1557, 1617}
	reverbAllpassLengths = [4]int{556, 441, 341, 225}
)

const (
	reverbStereoSpread = 23    // length offset between channels (decorrelation)
	reverbInputGain    = 0.015 // Freeverb's input gain
	reverbBaseFeedback = 0.7   // feedback at size 0
	reverbFeedbackSpan = 0.28  // … at size 1: 0.98
	reverbMaxDamp      = 0.4   // maximum damping (Freeverb)
	reverbAllpassGain  = 0.5   // feedback of the all-pass filters
	reverbMaxPreDelay  = 200.0 // ms
	reverbFlush        = 1e-15 // below this, a state is brought back to 0: no denormal numbers
	reverbNormMaxSecs  = 30    // maximum duration of the simulated response used to calibrate the level
)

// Reverb returns a PCM stream (s16le, interleaved) to which a reverb is added.
//
// Each channel goes through its own eight comb filters and four all-pass filters, of a length
// slightly different from one channel to the other (23 samples apart at 44.1 kHz); the input is the
// average of the channels, delayed by PreDelayMs. The level of the reverberated part is calibrated at
// startup on the energy of the impulse response: white noise (identical on the channels)
// comes out of the reverb with the same power as at the input, whatever RoomSize, Damping
// and Width. Mix therefore blends
// the dry and the wet at constant power (cosine and sine law): output = cos(Mix·π/2) × dry +
// sin(Mix·π/2) × reverb. Since the two are weakly correlated, the volume stays about that of the dry sound
// (a linear fade would lower it by 2 dB at Mix = 0.25). Mix = 0.25 gives 15% of the power as reverb,
// Mix = 0.5 gives half of it.
//
// Width mixes the two channels of the reverb (stereo only): 1 leaves it decorrelated,
// 0 makes it identical on left and right. For a single channel, or more than two, Width is ignored.
//
// **The tail is cut at the end of the stream**: the output has exactly the length of the input, like
// all the library's effects, so the reverb of a track stops dead with the
// last sample. To let it die out, add silence at the end of the input.
//
// Values are clamped to their bounds (NaN counts as 0). If Mix is zero, or if
// sampleRate <= 0, the stream is returned as is. A soft ceiling (knee at 0.8) rounds the peaks
// that would exceed full scale.
func Reverb(src io.Reader, sampleRate, channels int, s ReverbSettings) io.Reader {
	return newChainReader(src, sampleRate, channels, chain{effects: []effectSpec{s}})
}

type reverbComb struct {
	buf        []float64
	idx        int
	store      float64
	fb, d1, d2 float64
}

func (c *reverbComb) process(x float64) float64 {
	out := c.buf[c.idx]
	c.store = flushTiny(out*c.d2 + c.store*c.d1)
	c.buf[c.idx] = flushTiny(x + c.store*c.fb)
	if c.idx++; c.idx == len(c.buf) {
		c.idx = 0
	}
	return out
}

type reverbAllpass struct {
	buf []float64
	idx int
}

func (a *reverbAllpass) process(x float64) float64 {
	b := a.buf[a.idx]
	out := b - x
	a.buf[a.idx] = flushTiny(x + b*reverbAllpassGain)
	if a.idx++; a.idx == len(a.buf) {
		a.idx = 0
	}
	return out
}

func flushTiny(x float64) float64 {
	if x < reverbFlush && x > -reverbFlush {
		return 0
	}
	return x
}

// reverbBank is the reverb of one channel.
type reverbBank struct {
	combs [8]reverbComb
	aps   [4]reverbAllpass
}

func newReverbBank(fs float64, spread int, feedback, damp float64) *reverbBank {
	scale := fs / 44100
	length := func(n int) int { return int(math.Round(float64(n+spread) * scale)) }
	b := &reverbBank{}
	for i, n := range reverbCombLengths {
		b.combs[i] = reverbComb{buf: make([]float64, length(n)), fb: feedback, d1: damp, d2: 1 - damp}
	}
	for i, n := range reverbAllpassLengths {
		b.aps[i] = reverbAllpass{buf: make([]float64, length(n))}
	}
	return b
}

func (b *reverbBank) process(x float64) float64 {
	var sum float64
	for i := range b.combs {
		sum += b.combs[i].process(x)
	}
	for i := range b.aps {
		sum = b.aps[i].process(sum)
	}
	return sum
}

type reverb struct {
	dry, wetMix float64 // dry and wet gains (constant power law), wet calibration included
	w1, w2      float64 // stereo mix of the reverberated part
	stereo      bool
	pre         []float64
	preIdx      int
	banks       []*reverbBank
	wet         []float64
}

// stage builds the reverb stage (nil if it has no effect).
func (s ReverbSettings) stage(fs float64, channels int) frameStage {
	clamp := func(v, lo, hi float64) float64 {
		if math.IsNaN(v) {
			return 0
		}
		return math.Max(lo, math.Min(hi, v))
	}
	mix := clamp(s.Mix, 0, 1)
	if fs <= 0 || channels < 1 || mix == 0 {
		return nil
	}
	room, damp := clamp(s.RoomSize, 0, 1), clamp(s.Damping, 0, 1)
	width, pre := clamp(s.Width, 0, 1), clamp(s.PreDelayMs, 0, reverbMaxPreDelay)
	feedback := reverbBaseFeedback + reverbFeedbackSpan*room
	damping := reverbMaxDamp * damp

	r := &reverb{dry: math.Cos(mix * math.Pi / 2), stereo: channels == 2, wet: make([]float64, channels)}
	if mix == 1 {
		r.dry = 0 // cos(π/2) is 6e-17: no leftover dry sound in the reverb-only case
	}
	if n := int(math.Round(pre / 1000 * fs)); n > 0 {
		r.pre = make([]float64, n)
	}
	for ch := 0; ch < channels; ch++ {
		r.banks = append(r.banks, newReverbBank(fs, reverbStereoSpread*ch, feedback, damping))
	}
	r.w1, r.w2 = 1, 0
	if r.stereo {
		r.w1, r.w2 = width/2+0.5, (1-width)/2
	}
	r.wetMix = math.Sin(mix*math.Pi/2) * reverbWetGain(fs, channels, feedback, damping) / math.Hypot(r.w1, r.w2)
	return r
}

// reverbWetGain calibrates the level of the reverberated part: the inverse of the square root of the energy of the
// impulse response of a channel (averaged over the channels, simulated until it dies out), so that
// white noise keeps its power.
func reverbWetGain(fs float64, channels int, feedback, damp float64) float64 {
	banks := channels
	if banks > 2 {
		banks = 2 // the channels beyond have almost the same energy
	}
	var total float64
	for b := 0; b < banks; b++ {
		bank := newReverbBank(fs, reverbStereoSpread*b, feedback, damp)
		var energy, window float64
		maxN := int(reverbNormMaxSecs * fs)
		for n := 0; n < maxN; n++ {
			in := 0.0
			if n == 0 {
				in = reverbInputGain
			}
			y := bank.process(in)
			energy += y * y
			window += y * y
			if (n+1)%4096 == 0 {
				if window < 1e-12*energy {
					break // the rest no longer counts
				}
				window = 0
			}
		}
		total += energy
	}
	return 1 / math.Sqrt(total/float64(banks))
}

func (r *reverb) apply(frame []float64) {
	var in float64
	for _, y := range frame {
		in += y
	}
	in = in / float64(len(frame)) * reverbInputGain
	if len(r.pre) > 0 {
		delayed := r.pre[r.preIdx]
		r.pre[r.preIdx] = in
		if r.preIdx++; r.preIdx == len(r.pre) {
			r.preIdx = 0
		}
		in = delayed
	}
	for ch, b := range r.banks {
		r.wet[ch] = b.process(in)
	}
	for ch := range frame {
		w := r.wet[ch]
		if r.stereo {
			w = r.wet[ch]*r.w1 + r.wet[1-ch]*r.w2
		}
		frame[ch] = frame[ch]*r.dry + r.wetMix*w
	}
}
