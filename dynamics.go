package audioprofile

import (
	"io"
	"math"
)

// CompressorSettings describes a dynamics compressor.
type CompressorSettings struct {
	ThresholdDB float64 // threshold in dBFS (e.g. -20) above which the level is reduced
	Ratio       float64 // compression ratio (e.g. 3 = 3:1); <= 1 = no compression
	AttackMs    float64 // attack time in ms; <= 0 → 10
	ReleaseMs   float64 // release time in ms; <= 0 → 100
	KneeDB      float64 // knee width in dB (0 = hard knee, 6 = soft)
	MakeupDB    float64 // makeup gain applied after compression
}

// Compressor returns a PCM stream (s16le, interleaved) whose dynamics are
// compressed: passages whose peak level exceeds the threshold are
// attenuated according to the Ratio, with smoothed attack and release.
//
// The level is detected on the loudest channel of each frame and the same
// gain is applied to all channels ("linked" detection), which preserves
// the stereo image.
//
// No effect (stream returned as is) if sampleRate <= 0, or if Ratio <= 1
// and MakeupDB = 0.
func Compressor(src io.Reader, sampleRate, channels int, c CompressorSettings) io.Reader {
	return newEqualizerReader(src, sampleRate, channels, nil, &c, nil)
}

const (
	defaultAttackMs  = 10.0
	defaultReleaseMs = 100.0
	maxRatio         = 100.0
	maxMakeupDB      = 24.0
	silenceDB        = -120.0 // detector floor
)

// compressor: feed-forward compressor, gain computed in dB
// with a soft knee then smoothed (attack when the reduction increases, release
// when it decreases).
type compressor struct {
	thresh, ratio, knee float64
	makeup              float64
	ca, cr              float64 // attack / release smoothing coefficients
	gr                  float64 // smoothed gain reduction (dB, <= 0)
}

// newCompressor returns nil if the compressor has no effect.
func newCompressor(fs float64, s *CompressorSettings) *compressor {
	if s == nil || fs <= 0 || math.IsNaN(s.ThresholdDB) || math.IsNaN(s.Ratio) || math.IsNaN(s.MakeupDB) {
		return nil
	}
	ratio := math.Max(1, math.Min(maxRatio, s.Ratio))
	makeup := math.Max(-maxMakeupDB, math.Min(maxMakeupDB, s.MakeupDB))
	if ratio == 1 && makeup == 0 {
		return nil
	}
	att, rel := s.AttackMs, s.ReleaseMs
	if att <= 0 {
		att = defaultAttackMs
	}
	if rel <= 0 {
		rel = defaultReleaseMs
	}
	coef := func(ms float64) float64 { return math.Exp(-1 / (ms / 1000 * fs)) }
	return &compressor{
		thresh: s.ThresholdDB,
		ratio:  ratio,
		knee:   math.Max(0, s.KneeDB),
		makeup: makeup,
		ca:     coef(att),
		cr:     coef(rel),
	}
}

// reduction returns the static gain reduction (dB, <= 0) for a level lvl (dBFS).
func (c *compressor) reduction(lvl float64) float64 {
	over := lvl - c.thresh
	if 2*over < -c.knee {
		return 0
	}
	slope := 1/c.ratio - 1
	if c.knee > 0 && 2*math.Abs(over) <= c.knee {
		d := over + c.knee/2
		return slope * d * d / (2 * c.knee)
	}
	return slope * over // above the knee (or hard knee: over >= 0)
}

// apply processes a frame (one sample per channel, int16 scale) in place.
func (c *compressor) apply(frame []float64) {
	peak := 0.0
	for _, y := range frame {
		peak = math.Max(peak, math.Abs(y))
	}
	lvl := silenceDB
	if peak > 0 {
		lvl = math.Max(silenceDB, 20*math.Log10(peak/32768))
	}
	target := c.reduction(lvl)
	if target < c.gr {
		c.gr = c.ca*c.gr + (1-c.ca)*target // attack: the reduction increases
	} else {
		c.gr = c.cr*c.gr + (1-c.cr)*target // release
	}
	g := math.Pow(10, (c.gr+c.makeup)/20)
	for i := range frame {
		frame[i] *= g
	}
}

// scaleCompression scales a compressor setting to an intensity:
// the ratio goes from 1 (nothing) to Ratio at intensity 1, then keeps growing
// beyond. The makeup follows up to intensity 1 then stays fixed: the profile's automatic
// gain grows with the effect, and a makeup that also grew
// would exceed the available margin (clipping).
func scaleCompression(c CompressorSettings, intensity float64) CompressorSettings {
	c.Ratio = 1 + (c.Ratio-1)*intensity
	c.MakeupDB *= math.Min(intensity, 1)
	return c
}
