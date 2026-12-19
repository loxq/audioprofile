package audioprofile

import (
	"io"
	"math"
)

// LimiterSettings describes a look-ahead peak limiter.
type LimiterSettings struct {
	CeilingDB   float64 // peak ceiling in dBFS, clamped to [-40, 0] (0 = full scale)
	LookaheadMs float64 // look-ahead in ms, clamped to [0.1, 50]; <= 0 → 5
	ReleaseMs   float64 // release time in ms; <= 0 → 100
}

const (
	defaultLookaheadMs = 5.0
	maxLookaheadMs     = 50.0
	defaultLimitRelMs  = 100.0
	minCeilingDB       = -40.0
	limiterResync      = 1 << 16 // frames between two exact recomputations of the running average
)

// Limiter returns a PCM stream (s16le, interleaved) in which no sample
// peak exceeds the CeilingDB ceiling.
//
// The limiter reads ahead: the gain needed for each frame is computed
// LookaheadMs earlier, then the reduction is spread as a ramp over that duration,
// so that it is already complete when the peak arrives (no attack
// distortion as with a compressor). The release is exponential. The level is
// detected on the loudest channel and the same gain applies to all channels.
//
// The signal is delayed by the look-ahead internally, but the output stream
// is realigned: it has exactly the same length and the same time alignment
// as the input (the delay is made up by flushing the buffer at the end of the stream).
// As long as no peak exceeds the ceiling, the signal comes out bit-for-bit
// identical.
//
// The ceiling applies to sample values, not to inter-sample peaks
// (true peak): a downstream converter can reconstruct some
// that exceed it by 1 to 2 dB. A ceiling of −1 dBFS leaves a little margin, but not enough before an MP3 encoding at less
// than 320 kbit/s (docs/mp3-peaks.md).
//
// The stream is returned as is if sampleRate <= 0 or if CeilingDB is NaN.
func Limiter(src io.Reader, sampleRate, channels int, s LimiterSettings) io.Reader {
	return newChainReader(src, sampleRate, channels, chain{limit: &s})
}

// limiter: state of a look-ahead limiter. For the incoming frame n, with
// D frames of look-ahead:
//
//	g[n] = minimal gain that keeps frame n under the ceiling
//	m[n] = min g[n-D..n]                            (the gain is ready D frames before the peak)
//	r[n] = m[n] immediately if lower, otherwise rises exponentially   (release; r <= m)
//	G    = average of r[n-D..n]                     (attack ramp over D frames)
//
// and the output frame is x[n-D] × G. The window of G always contains m[n-D+i]
// for i = 0..D, each <= g[n-D]: the ceiling is therefore guaranteed.
type limiter struct {
	channels int
	delay    int // D
	ceil     float64
	rc       float64 // release coefficient

	frames []float64 // ring of the last D+1 input frames: frames[pos*channels+ch]
	rs     []float64 // ring of the last D+1 values of r
	sum    float64   // sum of rs
	rPrev  float64
	n      int64 // number of frames received

	// monotonic queue (sliding minimum of g over D+1 frames), as a ring
	qIdx         []int64
	qVal         []float64
	qHead, qSize int
}

// newLimiter returns nil if the limiter has no effect.
func newLimiter(fs float64, channels int, s *LimiterSettings) *limiter {
	if s == nil || fs <= 0 || channels < 1 || math.IsNaN(s.CeilingDB) || math.IsNaN(s.LookaheadMs) || math.IsNaN(s.ReleaseMs) {
		return nil
	}
	look, rel := s.LookaheadMs, s.ReleaseMs
	if look <= 0 {
		look = defaultLookaheadMs
	}
	look = math.Max(0.1, math.Min(maxLookaheadMs, look))
	if rel <= 0 {
		rel = defaultLimitRelMs
	}
	d := int(math.Round(look / 1000 * fs))
	if d < 1 {
		d = 1
	}
	ceil := 32768 * math.Pow(10, math.Max(minCeilingDB, math.Min(0, s.CeilingDB))/20)
	l := &limiter{
		channels: channels,
		delay:    d,
		ceil:     math.Min(32767, ceil),
		rc:       math.Exp(-1 / (rel / 1000 * fs)),
		frames:   make([]float64, (d+1)*channels),
		rs:       make([]float64, d+1),
		sum:      float64(d + 1),
		rPrev:    1,
		qIdx:     make([]int64, d+2),
		qVal:     make([]float64, d+2),
	}
	for i := range l.rs {
		l.rs[i] = 1
	}
	return l
}

// pushMin adds g (frame n) to the sliding window and returns its minimum.
func (l *limiter) pushMin(g float64) float64 {
	c := len(l.qIdx)
	for l.qSize > 0 && l.qVal[(l.qHead+l.qSize-1)%c] >= g { // larger values will never be the minimum
		l.qSize--
	}
	t := (l.qHead + l.qSize) % c
	l.qIdx[t], l.qVal[t] = l.n, g
	l.qSize++
	for l.qIdx[l.qHead] < l.n-int64(l.delay) { // leaving the window
		l.qHead = (l.qHead + 1) % c
		l.qSize--
	}
	return l.qVal[l.qHead]
}

// apply takes the incoming frame (int16 scale) and replaces it in place with the
// limited frame, delayed by D frames. It returns false as long as the delay
// is not filled: there is then no output yet.
func (l *limiter) apply(frame []float64) bool {
	ring := l.delay + 1
	pos := int(l.n % int64(ring))
	old := int((l.n + 1) % int64(ring)) // frame n-D: the oldest in the ring

	peak := 0.0
	for _, y := range frame {
		peak = math.Max(peak, math.Abs(y))
	}
	g := 1.0
	if peak > l.ceil {
		g = l.ceil / peak
	}
	m := l.pushMin(g)
	r := m
	if m > l.rPrev {
		r = m + l.rc*(l.rPrev-m) // release
	}
	l.rPrev = r
	l.sum += r - l.rs[pos]
	l.rs[pos] = r

	ready := l.n >= int64(l.delay)
	gain := l.sum / float64(ring)
	for ch := range frame {
		delayed := l.frames[old*l.channels+ch]
		l.frames[pos*l.channels+ch] = frame[ch]
		frame[ch] = delayed * gain
	}
	l.n++
	if l.n%limiterResync == 0 { // avoids drift of the running sum
		l.sum = 0
		for _, v := range l.rs {
			l.sum += v
		}
	}
	return ready
}
