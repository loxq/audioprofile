package audioprofile

import (
	"io"
	"math"
)

const (
	// ReferenceLUFS is the loudness at which a profile works when the source level is given: the one at
	// which the profile level offsets (ProfileSettings.LevelOffsetLU) were measured.
	ReferenceLUFS = -19.0

	// MinLevelLUFS and MaxLevelLUFS bound the source level accepted by ApplyProfileAtLevel.
	MinLevelLUFS = -36.0
	MaxLevelLUFS = -6.0

	levelCeilingDB = -1.0 // ceiling of the final limiter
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
