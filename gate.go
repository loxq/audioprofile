package audioprofile

import (
	"io"
	"math"
)

// GateSettings configures the gate (downward expander).
type GateSettings struct {
	ThresholdDB float64 // threshold in dBFS: below it, the signal is reduced
	Ratio       float64 // expansion ratio: 2 = soft expander, 100 = hard gate; <= 1: no effect
	RangeDB     float64 // maximum reduction in dB (positive); <= 0 → 40
	AttackMs    float64 // opening time when the level rises, in ms; <= 0 → 2
	ReleaseMs   float64 // closing time when the level falls, in ms; <= 0 → 100
}

const (
	defaultGateRangeDB   = 40.0
	defaultGateAttackMs  = 2.0
	defaultGateReleaseMs = 100.0
	maxGateRangeDB       = 90.0
	gateKneeDB           = 6.0
	gateDetectAttackMs   = 0.2  // detector: follows the level closely when it rises
	gateDetectReleaseMs  = 30.0 // … and falls in 30 ms, so as not to chop up low frequencies
)

// Gate returns a PCM stream (s16le, interleaved) in which quiet passages are reduced (downward
// expander, or gate with a high ratio): background noise between phrases, hiss
// between notes. It is the inverse of a compressor: above the threshold nothing changes, below it
// the level drops Ratio times faster than it falls at the input. With Ratio = 2, a passage 10 dB
// below the threshold comes out 20 dB below the threshold (reduced by 10 dB); with a ratio of 100, it is
// reduced by RangeDB (the gate).
//
// The level is detected on the loudest channel (the same gain applies to all channels: the stereo
// image does not move), with a peak detector that rises in 0.2 ms and falls in 30 ms. The curve has a 6 dB
// knee. The reduction, capped at RangeDB, is smoothed: opening follows AttackMs, closing ReleaseMs.
//
// There is no look-ahead: the very start of a sound coming out of silence may be attenuated for AttackMs. A
// stable signal above the threshold is not touched, and silence stays exactly silence.
//
// No effect (identical stream) if Ratio <= 1 or NaN, or if sampleRate <= 0. RangeDB, AttackMs and ReleaseMs
// are clamped to their bounds; a NaN threshold returns the stream as is.
func Gate(src io.Reader, sampleRate, channels int, s GateSettings) io.Reader {
	return newChainReader(src, sampleRate, channels, chain{effects: []effectSpec{s}})
}

// stage builds the gate stage (nil if it has no effect).
func (s GateSettings) stage(fs float64, channels int) frameStage {
	if !(s.Ratio > 1) || math.IsNaN(s.ThresholdDB) || math.IsNaN(s.RangeDB) || math.IsNaN(s.AttackMs) || math.IsNaN(s.ReleaseMs) || fs <= 0 || channels < 1 {
		return nil
	}
	rng := s.RangeDB
	if rng <= 0 {
		rng = defaultGateRangeDB
	}
	att, rel := s.AttackMs, s.ReleaseMs
	if att <= 0 {
		att = defaultGateAttackMs
	}
	if rel <= 0 {
		rel = defaultGateReleaseMs
	}
	coef := func(ms float64) float64 { return math.Exp(-1 / (ms / 1000 * fs)) }
	return &gate{
		thresh: s.ThresholdDB, ratio: math.Min(maxRatio, s.Ratio), rng: math.Min(maxGateRangeDB, rng),
		ca: coef(att), cr: coef(rel), da: coef(gateDetectAttackMs), dr: coef(gateDetectReleaseMs),
	}
}

type gate struct {
	thresh, ratio, rng float64
	ca, cr, da, dr     float64 // smoothing of the gain (opening, closing) and of the detector (rise, fall)
	env                float64 // detected level (int16 scale)
	gr                 float64 // smoothed reduction (dB, <= 0)
}

// reduction returns the static reduction (dB, <= 0) for a level lvl (dBFS).
func (g *gate) reduction(lvl float64) float64 {
	over := lvl - g.thresh
	slope := g.ratio - 1
	var r float64
	switch {
	case over >= gateKneeDB/2:
		return 0
	case over <= -gateKneeDB/2:
		r = slope * over
	default: // knee: quadratic blend with the line
		d := over - gateKneeDB/2
		r = -slope * d * d / (2 * gateKneeDB)
	}
	return math.Max(-g.rng, r)
}

func (g *gate) apply(frame []float64) {
	peak := 0.0
	for _, y := range frame {
		peak = math.Max(peak, math.Abs(y))
	}
	if peak > g.env {
		g.env = g.da*g.env + (1-g.da)*peak
	} else {
		g.env = g.dr*g.env + (1-g.dr)*peak
	}
	lvl := silenceDB
	if g.env > 0 {
		lvl = math.Max(silenceDB, 20*math.Log10(g.env/32768))
	}
	target := g.reduction(lvl)
	if target > g.gr { // the level rises: the gate opens
		g.gr = g.ca*g.gr + (1-g.ca)*target
	} else { // the level falls: the gate closes
		g.gr = g.cr*g.gr + (1-g.cr)*target
	}
	if g.gr > -1e-9 {
		g.gr = 0
		return
	}
	k := math.Pow(10, g.gr/20)
	for i := range frame {
		frame[i] *= k
	}
}
