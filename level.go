package audioprofile

import (
	"io"
	"math"
	"sync/atomic"
)

const (
	// ReferenceLUFS is the loudness at which a profile works when the source level is given: the one at
	// which the profile level offsets (ProfileSettings.LevelOffsetLU) were measured.
	ReferenceLUFS = -19.0

	// MinLevelLUFS and MaxLevelLUFS bound the source level accepted by ApplyProfileAtLevel.
	MinLevelLUFS = -36.0
	MaxLevelLUFS = -6.0

	levelCeilingDB = -1.0 // ceiling of the final limiter

	// DefaultLevelRangeDB is the range of the correction of ApplyProfileToTarget when LevelTarget.RangeDB is <= 0, and
	// MaxLevelRangeDB its upper bound.
	DefaultLevelRangeDB = 6.0
	MaxLevelRangeDB     = 24.0
)

// profileLevelOffset gives, for each profile, the loudness offset (output − input, in LU) measured at intensity 1 on
// a source at ReferenceLUFS: average over five music tracks.
var profileLevelOffset = [numProfiles]float64{
	Rock: -0.3, Pop: -2.0, Classical: -1.5, Jazz: 1.5, HipHop: -0.7, Electronic: -0.9, Acoustic: -1.6, Vocal: -3.5, Tube: -0.9,
	RadioHits: 5.4, RadioRock: 7.2, RadioUrban: 4.0, RadioClub: 8.2, RadioTalk: 3.2, RadioGold: 4.0, RadioNatural: 2.2,
}

// ApplyProfileAtLevel applies a profile to a source whose loudness is known, and returns the stream at the same level:
// for files all normalized to levelLUFS, the output stays close to levelLUFS.
//
//	gain (ReferenceLUFS − levelLUFS) → profile → gain (levelLUFS − ReferenceLUFS − s.LevelOffsetLU) → limiter
//
// The first gain makes the profile work the same way whatever the source level (same thresholds reached, same
// compression). The second is fixed: no gain variation during a track, and nothing to analyze in advance. The
// accuracy is therefore that of s.LevelOffsetLU, an average: measured to within 1.5 LU on five tracks, which are
// also those of the measurement (up to 1.6 LU for Vocal). If you modify a profile, measure its offset again (see
// Meter) and correct LevelOffsetLU. The final limiter caps peaks at −1 dBFS, or at the profile's limiter ceiling if
// that is lower.
//
// The offset is measured at intensity 1; below that, it is reduced in proportion (approximation), above it, it is
// not increased.
//
// levelLUFS is clamped to [MinLevelLUFS, MaxLevelLUFS]. NaN or a value >= 0 means "unknown level":
// ApplyProfileSettings is then applied as is, as for empty settings, zero intensity or
// sampleRate <= 0.
func ApplyProfileAtLevel(src io.Reader, sampleRate, channels int, s ProfileSettings, intensity, levelLUFS float64) io.Reader {
	if math.IsNaN(levelLUFS) || levelLUFS >= 0 || sampleRate <= 0 || !s.active() || !(intensity > 0) {
		return ApplyProfileSettings(src, sampleRate, channels, s, intensity)
	}
	level := math.Max(MinLevelLUFS, math.Min(MaxLevelLUFS, levelLUFS))
	intensity = math.Min(MaxIntensity, intensity)
	offset := s.LevelOffsetLU
	if math.IsNaN(offset) {
		offset = 0
	}

	c := s.chain(float64(sampleRate), intensity)
	// the input gain is in the chain, in floating point: a positive gain does not clip before the profile
	c.bands = append(gainBands(ReferenceLUFS-level), c.bands...)
	ceiling := levelCeilingDB
	if s.Limiter != nil {
		ceiling = math.Min(ceiling, s.Limiter.CeilingDB)
	}
	out := level - ReferenceLUFS - offset*math.Min(intensity, 1)
	// the profile output goes on in floating point: nothing is clipped before the output gain
	c.then = &chain{bands: gainBands(out), limit: &LimiterSettings{CeilingDB: ceiling}}
	return newChainReader(src, sampleRate, channels, c)
}

// LevelTarget is the output loudness that ApplyProfileToTarget steers toward.
type LevelTarget struct {
	LUFS    float64 // loudness to reach, clamped to [MinLevelLUFS, MaxLevelLUFS]. NaN or >= 0: no target
	RangeDB float64 // the gain correction stays within ± RangeDB of its starting value, up to 24; <= 0 → 6

	// State carries the correction from one chain to the next. When a Switcher replaces the chain (Swap), the new chain
	// starts from the correction the old one had reached, instead of from the starting gain: the level does not jump
	// at the change. Give the same State to every chain built for the same stream, and a different one to each stream.
	// nil: each chain starts from its starting gain.
	State *LevelState
}

// LevelState is the correction that the output-level regulation has reached, shared between the successive chains
// of a stream (LevelTarget.State). The zero value is ready to use and means "no correction yet". It is safe to
// read from another goroutine while the stream runs, for example to display it.
type LevelState struct{ bits atomic.Uint64 }

// CorrectionDB is the correction the regulation has added to the starting gain, in dB: positive when it has raised the
// level to reach the target, negative when it has lowered it.
func (s *LevelState) CorrectionDB() float64 { return math.Float64frombits(s.bits.Load()) }

func (s *LevelState) set(db float64) { s.bits.Store(math.Float64bits(db)) }

// Reset forgets the correction: the next chain built with this state starts from its starting gain. Call it when the
// regulation is switched off and on again, so that a correction made for other material does not come back.
func (s *LevelState) Reset() { s.set(0) }

// ApplyProfileToTarget is ApplyProfileAtLevel with a loudness regulated in a closed loop: the stream comes out at
// t.LUFS, and stays there when the programme changes (a quiet track, then a loud one).
//
//	gain (ReferenceLUFS − levelLUFS) → profile → controlled gain → limiter ─┬─▶ output
//	                                                  ▲                     │
//	                                                  └──── short-term loudness (K-weighted, 3 s)
//
// The controlled gain starts at the open-loop value of ApplyProfileAtLevel (the fixed offset of the profile, brought
// to t.LUFS), then a slow correction takes out what that average does not know: the real loudness of the
// output, measured after the limiter, is brought to the target by at most 1 dB per second upward and 2 dB downward,
// with a time constant of 5 s. It never jumps, and it is slow next to a phrase: it is a
// trim, not a second AGC.
//
//   - The measure ignores what is under −50 LUFS (silence, pauses, gaps between tracks): they do not make the gain
//     climb. The gain is held until 1 s of signal has been heard.
//   - The correction stays within t.RangeDB of the starting gain. A source far from levelLUFS (more than the range)
//     is therefore not fully corrected: give the level of your files, or widen the range.
//   - When the limiter reduces by more than 3 dB on average, the gain stops rising: a target above what the
//     material can reach under the ceiling is approached, not forced through the limiter.
//   - It is a short-term loudness (3 s) held on the target, not the integrated loudness of a track.
//
// levelLUFS is the loudness of the source, as for ApplyProfileAtLevel (0, NaN or a positive value: unknown, the profile
// then receives the source as is and the starting gain is 0 dB). A profile that is empty or at intensity <= 0 is not
// applied, but the loudness is still regulated: this is how to level a stream without coloring it. The output ceiling
// is that of ApplyProfileAtLevel (−1 dBFS, or the profile's limiter if lower).
//
// With no valid target (NaN or >= 0), this is ApplyProfileAtLevel as is. sampleRate <= 0 returns the stream as is.
func ApplyProfileToTarget(src io.Reader, sampleRate, channels int, s ProfileSettings, intensity, levelLUFS float64, t LevelTarget) io.Reader {
	if math.IsNaN(t.LUFS) || t.LUFS >= 0 || sampleRate <= 0 {
		return ApplyProfileAtLevel(src, sampleRate, channels, s, intensity, levelLUFS)
	}
	target := math.Max(MinLevelLUFS, math.Min(MaxLevelLUFS, t.LUFS))
	known := !math.IsNaN(levelLUFS) && levelLUFS < 0
	level := math.Max(MinLevelLUFS, math.Min(MaxLevelLUFS, levelLUFS))
	ceiling := levelCeilingDB
	if s.Limiter != nil {
		ceiling = math.Min(ceiling, s.Limiter.CeilingDB)
	}

	var c chain
	seed := 0.0
	ctl := &outLevelSettings{TargetLUFS: target, RangeDB: t.RangeDB, State: t.State}
	if s.active() && intensity > 0 {
		intensity = math.Min(MaxIntensity, intensity)
		c = s.chain(float64(sampleRate), intensity)
		if known {
			offset := s.LevelOffsetLU
			if math.IsNaN(offset) {
				offset = 0
			}
			c.bands = append(gainBands(ReferenceLUFS-level), c.bands...)
			seed = target - ReferenceLUFS - offset*math.Min(intensity, 1)
		}
		ctl.SeedDB = seed
		c.then = &chain{outLevel: ctl, limit: &LimiterSettings{CeilingDB: ceiling}}
	} else {
		if known {
			seed = target - level // no profile: the plain gain from the source level to the target
		}
		ctl.SeedDB = seed
		c = chain{outLevel: ctl, limit: &LimiterSettings{CeilingDB: ceiling}}
	}
	return newChainReader(src, sampleRate, channels, c)
}
