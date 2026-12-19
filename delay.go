package audioprofile

import (
	"io"
	"math"
)

// DelaySettings configures the delay (echo).
type DelaySettings struct {
	TimeMs    float64 // time between two echoes, from 1 to 2000 ms
	Feedback  float64 // share fed back at each echo, from 0 (a single echo) to 0.95; echo k has amplitude Feedback^(k−1)
	Mix       float64 // level of the echoes relative to the dry signal, from 0 (no effect) to 1
	DampingHz float64 // low-pass in the loop: each echo is darker than the previous one; <= 0: none
	PingPong  bool    // stereo: echoes bounce between left (first echo) and right
}

const (
	maxDelayMs       = 2000.0
	maxDelayFeedback = 0.95
)

// Delay returns a PCM stream (s16le, interleaved) to which echoes are added: output = dry + Mix × echoes.
// The dry signal is neither delayed nor attenuated.
//
// Each channel has its own TimeMs delay line, with a Feedback of feedback: the left
// voice keeps its echoes on the left, the right one on the right. Echo k arrives at k × TimeMs with an
// amplitude of Mix × Feedback^(k−1) (the tail duration is of the order of TimeMs × 6.9 / −ln(Feedback)
// for −60 dB). DampingHz places a first-order low-pass in the loop: successive echoes
// lose their treble, as in a tape echo.
//
// PingPong (stereo only) makes the echoes bounce from one side to the other: the input is the average
// of the two channels, the first echo comes out on the left, the second on the right, the third on the left, etc. The original stereo
// image is kept only by the dry signal. For any other number of channels, PingPong is ignored.
//
// **The tail is cut at the end of the stream**: the output has exactly the length of the input. To let the
// last echoes die out, add silence at the end of the input.
//
// A soft ceiling (knee at 0.8) rounds the peaks that would exceed full scale. Values are
// clamped to their bounds (NaN counts as 0). If Mix is zero, or if sampleRate <= 0, the stream is
// returned as is.
func Delay(src io.Reader, sampleRate, channels int, s DelaySettings) io.Reader {
	return newChainReader(src, sampleRate, channels, chain{effects: []effectSpec{s}})
}

// stage builds the delay stage (nil if it has no effect).
func (s DelaySettings) stage(fs float64, channels int) frameStage {
	clamp := func(v, lo, hi float64) float64 {
		if math.IsNaN(v) {
			return 0
		}
		return math.Max(lo, math.Min(hi, v))
	}
	mix := clamp(s.Mix, 0, 1)
	if mix == 0 || fs <= 0 || channels < 1 {
		return nil
	}
	n := int(math.Round(clamp(s.TimeMs, 1, maxDelayMs) / 1000 * fs))
	if n < 1 {
		n = 1
	}
	d := &delay{mix: mix, fb: clamp(s.Feedback, 0, maxDelayFeedback), pingpong: s.PingPong && channels == 2}
	for ch := 0; ch < channels; ch++ {
		d.buf = append(d.buf, make([]float64, n))
	}
	if s.DampingHz > 0 && !math.IsNaN(s.DampingHz) && s.DampingHz < fs/2 {
		d.damp = make([]biquad, channels)
		for ch := range d.damp {
			d.damp[ch] = biquad{coef: onePole(fs, s.DampingHz, false)}
		}
	}
	return d
}

type delay struct {
	mix, fb  float64
	pingpong bool
	buf      [][]float64 // one delay line per channel
	damp     []biquad    // loop low-pass, per channel (nil: none)
	pos      int
}

func (d *delay) apply(frame []float64) {
	n := len(d.buf[0])
	if d.pingpong {
		out0, out1 := d.buf[0][d.pos], d.buf[1][d.pos]
		fb0, fb1 := out1, out0 // the echoes switch sides
		if d.damp != nil {
			fb0, fb1 = d.damp[0].process(fb0), d.damp[1].process(fb1)
		}
		in := (frame[0] + frame[1]) / 2
		d.buf[0][d.pos] = flushTiny(in + d.fb*fb0)
		d.buf[1][d.pos] = flushTiny(d.fb * fb1)
		frame[0] += d.mix * out0
		frame[1] += d.mix * out1
	} else {
		for ch := range frame {
			out := d.buf[ch][d.pos]
			fb := out
			if d.damp != nil {
				fb = d.damp[ch].process(out)
			}
			d.buf[ch][d.pos] = flushTiny(frame[ch] + d.fb*fb)
			frame[ch] += d.mix * out
		}
	}
	if d.pos++; d.pos == n {
		d.pos = 0
	}
}
