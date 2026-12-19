package audioprofile

import (
	"io"
	"math"
)

// TransientSettings configures the transient shaper.
type TransientSettings struct {
	// Attack acts on the start of sounds (the impact of a kick drum, a snare, a
	// pick attack), from -1 (flattened attack) to +1 (pronounced attack). 0 = unchanged.
	Attack float64
	// Sustain acts on the tail of sounds (the resonance, the hold, the ambience following the impact),
	// from -1 (shortened tail, drier sound) to +1 (lengthened tail, fuller sound). 0 = unchanged.
	Sustain float64
}

const (
	transientFastAttackMs  = 1.0   // fast envelope: follows the signal closely
	transientFastReleaseMs = 50.0  //   … and falls in 50 ms
	transientSlowAttackMs  = 25.0  // slow envelope: has not risen yet at the start of a sound
	transientSlowReleaseMs = 350.0 //   … and falls much more slowly than the signal
	transientGainSmoothMs  = 0.5   // gain smoothing: no crackle
	transientDeadbandDB    = 2.0   // minimum gap between the envelopes to act
	transientMaxDiffDB     = 18.0  // largest gap taken into account
	transientMaxGainDB     = 12.0  // maximum boost or cut
	transientFloorDBFS     = -70.0 // below this level (slow envelope), nothing is touched: no pumping of the noise floor
)

// TransientShaper returns a PCM stream (s16le, interleaved) whose transients are boosted or
// softened, with no threshold: the effect follows the shape of sounds, not their level.
//
// Two envelopes of the peak level are compared. The fast envelope rises in 1 ms and falls in
// 80 ms; the slow one rises in 25 ms and falls in 350 ms. At the start of a sound, the fast one leads the
// slow one: that is the attack. During the tail of a fading sound, the slow one stays above the
// fast one: that is the sustain. The gain in dB is proportional to this gap:
//
//	gain = Attack × gap(fast above slow) + Sustain × gap(slow above fast)
//
// Attack = +1 therefore doubles, in dB, the lead of the attack over the body of the sound; Attack = −1
// removes it. Since two envelopes of the same signal are compared, the result does not depend on the
// input level: the same snare hit is treated the same way at −30 and at −12 dBFS.
//
// A steady sound (a sine, a held note) is not touched: under a 2 dB gap between the
// envelopes, no gain is applied (a "dead zone", which absorbs the envelope ripple
// of very low frequencies). The gain is limited to ±12 dB and smoothed over 2 ms. It does not act below
// −70 dBFS (slow envelope), so as not to make the noise floor pump.
//
// The level is detected on the loudest channel and the same gain applies to all channels
// (linked detection): the stereo image does not move. Since the attack is boosted without compensation,
// the peaks can climb: a soft ceiling (knee at 0.8) rounds those that would exceed
// full scale. On a very loud master, whose peaks are already at 0 dBFS, there is therefore almost
// nothing to gain on the attack.
//
// The values of Attack and Sustain are clamped to [-1, 1] (NaN counts as 0). If both
// are zero, or if sampleRate <= 0, the stream is returned as is.
func TransientShaper(src io.Reader, sampleRate, channels int, s TransientSettings) io.Reader {
	return newChainReader(src, sampleRate, channels, chain{effects: []effectSpec{s}})
}

// stage builds the transient shaper stage (nil if it has no effect).
func (s TransientSettings) stage(fs float64, channels int) frameStage {
	clamp := func(v float64) float64 {
		if math.IsNaN(v) {
			return 0
		}
		return math.Max(-1, math.Min(1, v))
	}
	att, sus := clamp(s.Attack), clamp(s.Sustain)
	if fs <= 0 || (att == 0 && sus == 0) {
		return nil
	}
	coef := func(ms float64) float64 { return math.Exp(-1 / (ms / 1000 * fs)) }
	return &transient{
		attack: att, sustain: sus,
		fastA: coef(transientFastAttackMs), fastR: coef(transientFastReleaseMs),
		slowA: coef(transientSlowAttackMs), slowR: coef(transientSlowReleaseMs),
		smooth: coef(transientGainSmoothMs),
		floor:  32768 * math.Pow(10, transientFloorDBFS/20),
	}
}

type transient struct {
	attack, sustain            float64
	fastA, fastR, slowA, slowR float64
	smooth                     float64
	floor                      float64 // amplitude below which the slow envelope allows no gain
	fast, slow                 float64 // envelopes (int16 scale)
	gainDB                     float64 // smoothed gain
}

// follow makes env follow the level x, with the attack coefficient when x rises and the
// release coefficient when it falls.
func follow(env, x, a, r float64) float64 {
	if x > env {
		return a*env + (1-a)*x
	}
	return r*env + (1-r)*x
}

func (t *transient) apply(frame []float64) {
	peak := 0.0
	for _, y := range frame {
		peak = math.Max(peak, math.Abs(y))
	}
	t.fast = follow(t.fast, peak, t.fastA, t.fastR)
	t.slow = follow(t.slow, peak, t.slowA, t.slowR)

	target := 0.0
	if t.slow > t.floor && t.fast > 0 {
		diff := 20 * math.Log10(t.fast/t.slow) // > 0: start of a sound; < 0: tail of a sound
		switch {
		case diff > transientDeadbandDB:
			target = t.attack * math.Min(diff-transientDeadbandDB, transientMaxDiffDB)
		case diff < -transientDeadbandDB:
			target = t.sustain * math.Min(-diff-transientDeadbandDB, transientMaxDiffDB)
		}
		target = math.Max(-transientMaxGainDB, math.Min(transientMaxGainDB, target))
	}
	t.gainDB = t.smooth*t.gainDB + (1-t.smooth)*target
	if t.gainDB == 0 {
		return
	}
	g := math.Pow(10, t.gainDB/20)
	for i := range frame {
		frame[i] *= g
	}
}
