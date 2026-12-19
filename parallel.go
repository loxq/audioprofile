package audioprofile

import (
	"io"
	"math"
)

// ParallelCompressionSettings configures parallel compression.
type ParallelCompressionSettings struct {
	Compressor CompressorSettings // the compressor, usually heavily set (low threshold, high ratio, strong makeup)
	Mix        float64            // share of the compressed signal, from 0 (dry sound, no effect) to 1 (fully compressed)
}

// ParallelCompressor returns a PCM stream (s16le, interleaved) in which a heavily compressed signal is mixed with the
// original signal ("parallel" or "New York" compression).
//
// An ordinary compressor squashes the peaks to bring loud passages closer to quiet ones. Here, the
// signal also goes through a heavily set compressor, whose makeup strongly lifts the quiet
// passages, then the two are mixed: output = (1 − Mix) × dry + Mix × compressed. The quiet passages,
// raised by the compressed signal, gain density and detail; the loud passages, which the compressor has
// flattened, stay dominated by the dry signal and keep their transients. Since the dry and compressed signals are almost
// identical in shape (it is the same signal, up to a gain), the mix is linear.
//
// The compressor is that of Compressor (detection linked on the loudest channel, same gain for all
// channels). If Mix is zero, if the compressor has no effect (ratio <= 1 and zero makeup), or if
// sampleRate <= 0, the stream is returned as is. Mix is clamped to [0, 1] (NaN counts as 0).
// A soft ceiling (knee at 0.8) rounds the peaks that would exceed full scale, because the makeup
// raises the level.
func ParallelCompressor(src io.Reader, sampleRate, channels int, s ParallelCompressionSettings) io.Reader {
	return newChainReader(src, sampleRate, channels, chain{effects: []effectSpec{s}})
}

// stage builds the parallel compression stage (nil if it has no effect).
func (s ParallelCompressionSettings) stage(fs float64, channels int) frameStage {
	mix := s.Mix
	if math.IsNaN(mix) {
		mix = 0
	}
	mix = math.Max(0, math.Min(1, mix))
	c := newCompressor(fs, &s.Compressor)
	if mix == 0 || c == nil || channels < 1 {
		return nil
	}
	return &parallelComp{c: c, mix: mix, wet: make([]float64, channels)}
}

type parallelComp struct {
	c   *compressor
	mix float64
	wet []float64
}

func (p *parallelComp) apply(frame []float64) {
	copy(p.wet, frame)
	p.c.apply(p.wet)
	for i := range frame {
		frame[i] = frame[i]*(1-p.mix) + p.wet[i]*p.mix
	}
}
