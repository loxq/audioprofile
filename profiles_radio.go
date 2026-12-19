package audioprofile

// "Radio" profiles: broadcast processing chain, in order
//
//	equalization → AGC (slow compressor) → multiband compression → saturation
//	→ stereo widening → limiter at −1 dBFS
//
// inspired by the structure of broadcast processors (cleaning, level,
// per-band shaping, limiting). The settings are starting points
// chosen by measurement, not a copy of an existing product.
//
// Unlike the other profiles, their level is not calibrated to that of the input:
// it converges toward a common value. A quiet or average track comes out louder, an
// already very loud master comes out quieter (integrated loudness measured: from −4.5 to +8.3 LU depending on the track), and
// the peaks never exceed the ceiling. The loudness range is reduced by 0.9 to 5.4 LU
// (compression and limiting); if the sound seems more lively, it is rather through the
// slow release of the bass bands, the presence of the mids and treble, and
// the stereo widening.

// radioStage groups the stages specific to the radio profiles.
type radioStage struct {
	multi *MultibandSettings // multiband compression (nil = none)
	width float64            // stereo width at intensity 1 (0 = no widening)
	limit *LimiterSettings   // peak limiter, last stage (nil = none)
}

// radioCrossovers splits the bands sub-bass | mids | presence | air.
var radioCrossovers = []float64{120, 1200, 6000}

// radioCeilingDB is the ceiling of the radio profiles: 1 dB of margin for
// inter-sample peaks.
const radioCeilingDB = -1.0

func band(thresholdDB, ratio, attackMs, releaseMs, makeupDB float64) CompressorSettings {
	return CompressorSettings{ThresholdDB: thresholdDB, Ratio: ratio, AttackMs: attackMs, ReleaseMs: releaseMs, KneeDB: 6, MakeupDB: makeupDB}
}

func radioMulti(low, mid, presence, air CompressorSettings) *MultibandSettings {
	return &MultibandSettings{
		Crossovers: append([]float64(nil), radioCrossovers...),
		Bands:      []CompressorSettings{low, mid, presence, air},
	}
}

func radioLimit(releaseMs float64) *LimiterSettings {
	return &LimiterSettings{CeilingDB: radioCeilingDB, LookaheadMs: 5, ReleaseMs: releaseMs}
}

var profileRadio = [numProfiles]radioStage{
	RadioHits: {
		multi: radioMulti(band(-22, 2.5, 30, 250, 2), band(-21, 2, 20, 180, 2.5), band(-23, 2.5, 10, 120, 3), band(-26, 2, 5, 80, 3.5)),
		width: 1.25,
		limit: radioLimit(80),
	},
	RadioRock: {
		multi: radioMulti(band(-22, 3, 15, 150, 2), band(-21, 2.5, 15, 150, 2.5), band(-23, 3, 8, 100, 3), band(-26, 2, 5, 80, 3)),
		width: 1.2,
		limit: radioLimit(80),
	},
	RadioUrban: {
		multi: radioMulti(band(-22, 3, 40, 200, 2.5), band(-21, 2, 20, 180, 2.5), band(-23, 2, 10, 120, 2.5), band(-26, 2, 5, 80, 3.5)),
		width: 1.15,
		limit: radioLimit(80),
	},
	RadioClub: {
		multi: radioMulti(band(-22, 3.5, 10, 120, 3), band(-21, 3, 10, 100, 3), band(-23, 3, 5, 80, 3.5), band(-26, 2.5, 3, 60, 4)),
		width: 1.4,
		limit: radioLimit(50),
	},
	RadioTalk: {
		multi: radioMulti(band(-22, 1.8, 30, 250, 1), band(-21, 3, 5, 150, 3), band(-23, 2.5, 5, 100, 2.5), band(-26, 2, 5, 80, 2.5)),
		limit: radioLimit(120),
	},
	RadioGold: {
		multi: radioMulti(band(-22, 1.8, 40, 300, 1.5), band(-21, 1.8, 25, 200, 1.5), band(-23, 1.8, 15, 150, 2), band(-26, 1.5, 10, 100, 2)),
		width: 1.15,
		limit: radioLimit(120),
	},
	RadioNatural: {
		multi: radioMulti(band(-20, 1.5, 50, 300, 1), band(-20, 1.5, 40, 250, 1), band(-22, 1.5, 30, 200, 1), band(-25, 1.5, 20, 150, 1)),
		limit: radioLimit(150),
	},
}

// active tells whether the profile has at least one stage specific to the radio profiles.
func (r radioStage) active() bool { return r.multi != nil || r.width != 0 || r.limit != nil }
