package audioprofile

import (
	"io"
	"math"
)

// DeEsserSettings configures the de-esser.
type DeEsserSettings struct {
	FreqHz      float64 // split frequency: everything above it is monitored; <= 0 → 5000
	ThresholdDB float64 // threshold in dBFS, measured on the high band, beyond which it is reduced
	Ratio       float64 // compression ratio of the high band (for example 4 = 4:1); <= 1: no effect
}

const (
	defaultDeEsserHz = 5000.0
	deEsserAttackMs  = 0.5  // sibilants start all at once
	deEsserReleaseMs = 40.0 // and only last about a hundred milliseconds
	deEsserKneeDB    = 3.0
)

// DeEsser returns a PCM stream (s16le, interleaved) in which sibilants (the "s" and "ch" sounds of a
// voice, around 5 to 8 kHz) are attenuated when they stand out too much, without touching the rest of the sound.
//
// The spectrum is split in two at FreqHz by a 4th-order Linkwitz-Riley filter (like
// MultibandCompressor, of which this is a two-band case): the low band passes intact, the high
// band goes through a compressor with fast attack (0.5 ms) and 40 ms release. As long as the
// high band stays under the threshold, it is not touched.
//
// Limits: the threshold is **absolute** (in dBFS): it depends on the recording level, and
// it must be set for each source. The high band contains everything above FreqHz (cymbals
// as well as sibilants): a loud cymbal is therefore attenuated too. Detection is linked (the same
// gain for all channels). Even under the threshold, the stream is not returned identical: the sum of the
// two bands has a flat magnitude to ±0.1 dB, but its phase rotates.
//
// The stream is returned as is if Ratio <= 1, if sampleRate <= 0 or if FreqHz is >= the Nyquist
// frequency.
func DeEsser(src io.Reader, sampleRate, channels int, s DeEsserSettings) io.Reader {
	return newChainReader(src, sampleRate, channels, chain{effects: []effectSpec{s}})
}

// stage builds the de-esser stage (nil if it has no effect).
func (s DeEsserSettings) stage(fs float64, channels int) frameStage {
	f := s.FreqHz
	if f <= 0 {
		f = defaultDeEsserHz
	}
	if math.IsNaN(f) || math.IsNaN(s.ThresholdDB) || !(s.Ratio > 1) || fs <= 0 || f >= fs/2 {
		return nil
	}
	m := newMultiband(fs, channels, &MultibandSettings{
		Crossovers: []float64{f},
		Bands: []CompressorSettings{
			{}, // the low band is not touched
			{ThresholdDB: s.ThresholdDB, Ratio: s.Ratio, AttackMs: deEsserAttackMs, ReleaseMs: deEsserReleaseMs, KneeDB: deEsserKneeDB},
		},
	})
	if m == nil {
		return nil
	}
	return m
}
