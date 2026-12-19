package audioprofile

import (
	"io"
	"math"
)

const (
	// MaxWidth is the maximum stereo width accepted by StereoWidth.
	MaxWidth = 3.0

	sideHighPassHz = 200.0 // below this frequency, the side is not modified: bass stays centered
)

// stereoSettings describes the stereo widener of a chain.
type stereoSettings struct{ width float64 }

// StereoWidth returns a PCM stream (s16le, interleaved) whose stereo image is
// widened or narrowed by mid/side processing.
//
// width multiplies the "side" signal (S = (L − R) / 2) above 200 Hz:
// 1 = unchanged, above 1 = wider (up to MaxWidth), below 1 =
// narrower (0 = mono above 200 Hz). The "mid" signal
// (M = (L + R) / 2, what is at the center: vocals, kick, bass) is
// never touched, so L + R is preserved: the result stays mono-compatible.
// The side is not modified below 200 Hz (it is only phase-shifted by the split
// filter, which leaves the mid and hence the mono intact): bass
// stays centered.
//
// Only stereo streams (channels = 2) are processed; others are returned
// as is, as are width = 1 or a NaN value.
//
// Widening can push an already loud signal past full scale: the
// peaks are then rounded by the soft ceiling (knee at 0.8), not hard-clipped.
func StereoWidth(src io.Reader, sampleRate, channels int, width float64) io.Reader {
	return newChainReader(src, sampleRate, channels, chain{stereo: &stereoSettings{width: width}})
}

// widener applies mid/side widening to a stereo frame. The side is
// split at 200 Hz by a 4th-order Linkwitz-Riley filter (two cascaded
// Butterworth biquads on each side): S' = LF(S) + width × HF(S).
type widener struct {
	width  float64
	lo, hi [2]biquad
}

// newWidener returns nil if the widening has no effect.
func newWidener(fs float64, channels int, s *stereoSettings) *widener {
	if s == nil || channels != 2 || fs <= 0 || math.IsNaN(s.width) || fs/2 <= sideHighPassHz {
		return nil
	}
	width := math.Max(0, math.Min(MaxWidth, s.width))
	if width == 1 {
		return nil
	}
	w := &widener{width: width}
	for i := range w.lo {
		w.lo[i] = biquad{coef: lowPass(fs, sideHighPassHz, defaultQ)}
		w.hi[i] = biquad{coef: highPass(fs, sideHighPassHz, defaultQ)}
	}
	return w
}

// apply processes a stereo frame (int16 scale) in place.
func (w *widener) apply(frame []float64) {
	m := (frame[0] + frame[1]) / 2
	s := (frame[0] - frame[1]) / 2
	lo, hi := s, s
	for i := range w.lo {
		lo = w.lo[i].process(lo)
		hi = w.hi[i].process(hi)
	}
	s = lo + w.width*hi
	frame[0], frame[1] = m+s, m-s
}
