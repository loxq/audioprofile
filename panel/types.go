package panel

import (
	"fmt"
	"math"

	"github.com/loxq/audioprofile"
)

// The types in this file are what travels as JSON between the page and the server: everything the page tunes.
// The conversions to the library's settings do not check their bounds (that is the job of the host, which
// knows the sample rate): they only refuse what makes no sense, such as an unknown band type.

// Band is an equalization band.
type Band struct {
	Type  string  `json:"type"`
	Freq  float64 `json:"freq"`
	Gain  float64 `json:"gain"`
	Q     float64 `json:"q"`
	Order int     `json:"order"`
}

// Comp is a compressor.
type Comp struct {
	Threshold float64 `json:"threshold"`
	Ratio     float64 `json:"ratio"`
	Attack    float64 `json:"attack"`
	Release   float64 `json:"release"`
	Knee      float64 `json:"knee"`
	Makeup    float64 `json:"makeup"`
}

// Sat is the saturation of a profile.
type Sat struct {
	Drive  float64 `json:"drive"`
	Bias   float64 `json:"bias"`
	Output float64 `json:"output"`
	Stages int     `json:"stages"`
}

// Multi is a multiband compression: len(Bands) = len(Crossovers)+1.
type Multi struct {
	Crossovers []float64 `json:"crossovers"`
	Bands      []Comp    `json:"bands"`
}

// Limiter is a peak limiter.
type Limiter struct {
	Ceiling   float64 `json:"ceiling"`
	Lookahead float64 `json:"lookahead"`
	Release   float64 `json:"release"`
}

// Profile is a complete profile; an absent stage is null.
type Profile struct {
	Bands       []Band   `json:"bands"`
	Compression *Comp    `json:"compression"`
	Saturation  *Sat     `json:"saturation"`
	Multiband   *Multi   `json:"multiband"`
	Width       float64  `json:"width"`
	Limiter     *Limiter `json:"limiter"`
	LevelOffset float64  `json:"levelOffset"` // LU added by the profile, compensated when State.Level is set
}

// Amp is a tube amplifier.
type Amp struct {
	Drive   float64 `json:"drive"`
	Stages  int     `json:"stages"`
	Bias    float64 `json:"bias"`
	Bass    float64 `json:"bass"`
	Mid     float64 `json:"mid"`
	Treble  float64 `json:"treble"`
	Cabinet bool    `json:"cabinet"`
	Output  float64 `json:"output"`
}

// FX is an effect of the chain, with all its parameters.
type FX struct {
	Name    string             `json:"name"`
	Enabled bool               `json:"enabled"`
	Params  map[string]float64 `json:"params"`
}

// Kinds of the main processing.
const (
	KindNone    = "none"
	KindProfile = "profile"
	KindAmp     = "amp"
)

// State is everything the page tunes.
type State struct {
	Kind      string  `json:"kind"` // KindProfile, KindAmp or KindNone
	Name      string  `json:"name"`
	Intensity float64 `json:"intensity"`
	Bypass    bool    `json:"bypass"` // true: the original, for comparison
	Level     float64 `json:"level"`  // loudness of the source (LUFS) to find again at the output; 0: unknown
	// OutputLUFS is the output loudness regulated in a closed loop (LUFS); 0: no regulation. OutputRange bounds its
	// correction around the starting gain, in dB; 0: the default.
	OutputLUFS  float64  `json:"outputLufs"`
	OutputRange float64  `json:"outputRange"`
	Profile     *Profile `json:"profile,omitempty"`
	Amp         *Amp     `json:"amp,omitempty"`
	FX          []FX     `json:"fx"`
}

// CompFrom converts a library compressor.
func CompFrom(c audioprofile.CompressorSettings) Comp {
	return Comp{c.ThresholdDB, c.Ratio, c.AttackMs, c.ReleaseMs, c.KneeDB, c.MakeupDB}
}

// Settings converts to the library.
func (c Comp) Settings() audioprofile.CompressorSettings {
	return audioprofile.CompressorSettings{ThresholdDB: c.Threshold, Ratio: c.Ratio, AttackMs: c.Attack, ReleaseMs: c.Release, KneeDB: c.Knee, MakeupDB: c.Makeup}
}

// ProfileFrom converts the settings of a profile. The library's default values (zero Q and order) are
// made explicit, so that the page has a value to show: the sound is the same.
func ProfileFrom(s audioprofile.ProfileSettings) *Profile {
	pp := &Profile{Bands: []Band{}, Width: s.Width, LevelOffset: s.LevelOffsetLU}
	for _, b := range s.Bands {
		q, order := b.Q, b.Order
		if q <= 0 {
			q = math.Sqrt2 / 2
			if b.Type == audioprofile.Notch {
				q = 10
			}
		}
		if order <= 0 {
			order = 2
		}
		pp.Bands = append(pp.Bands, Band{Type: b.Type.String(), Freq: b.FreqHz, Gain: b.GainDB, Q: q, Order: order})
	}
	if s.Compression != nil {
		c := CompFrom(*s.Compression)
		pp.Compression = &c
	}
	if s.Saturation != (audioprofile.SaturationSettings{}) {
		pp.Saturation = &Sat{s.Saturation.DriveDB, s.Saturation.Bias, s.Saturation.OutputDB, s.Saturation.Stages}
	}
	if m := s.Multiband; m != nil {
		pm := &Multi{Crossovers: append([]float64{}, m.Crossovers...), Bands: []Comp{}}
		for _, c := range m.Bands {
			pm.Bands = append(pm.Bands, CompFrom(c))
		}
		pp.Multiband = pm
	}
	if l := s.Limiter; l != nil {
		pp.Limiter = &Limiter{l.CeilingDB, l.LookaheadMs, l.ReleaseMs}
	}
	return pp
}

// Settings converts to the library.
func (pp *Profile) Settings() (audioprofile.ProfileSettings, error) {
	var s audioprofile.ProfileSettings
	for i, b := range pp.Bands {
		t, ok := audioprofile.ParseBandType(b.Type)
		if !ok {
			return s, fmt.Errorf("bands[%d]: unknown type %q", i, b.Type)
		}
		s.Bands = append(s.Bands, audioprofile.Band{Type: t, FreqHz: b.Freq, GainDB: b.Gain, Q: b.Q, Order: b.Order})
	}
	if pp.Compression != nil {
		c := pp.Compression.Settings()
		s.Compression = &c
	}
	if sat := pp.Saturation; sat != nil {
		s.Saturation = audioprofile.SaturationSettings{DriveDB: sat.Drive, Bias: sat.Bias, OutputDB: sat.Output, Stages: sat.Stages}
	}
	if m := pp.Multiband; m != nil {
		ms := &audioprofile.MultibandSettings{Crossovers: append([]float64(nil), m.Crossovers...)}
		for _, c := range m.Bands {
			ms.Bands = append(ms.Bands, c.Settings())
		}
		s.Multiband = ms
	}
	s.Width = pp.Width
	s.LevelOffsetLU = pp.LevelOffset
	if l := pp.Limiter; l != nil {
		s.Limiter = &audioprofile.LimiterSettings{CeilingDB: l.Ceiling, LookaheadMs: l.Lookahead, ReleaseMs: l.Release}
	}
	return s, nil
}

// AmpFrom converts the settings of an amp.
func AmpFrom(s audioprofile.TubeAmpSettings) *Amp {
	return &Amp{s.DriveDB, s.Stages, s.Bias, s.BassDB, s.MidDB, s.TrebleDB, s.Cabinet, s.OutputDB}
}

// Settings converts to the library.
func (a *Amp) Settings() audioprofile.TubeAmpSettings {
	return audioprofile.TubeAmpSettings{DriveDB: a.Drive, Stages: a.Stages, Bias: a.Bias, BassDB: a.Bass, MidDB: a.Mid, TrebleDB: a.Treble, Cabinet: a.Cabinet, OutputDB: a.Output}
}

// MeterSide is the measurement of one side of the chain (before or after the processing). Levels are in dBFS, loudness in
// LUFS; -120 means silence or a value not yet known.
type MeterSide struct {
	PeakDB        []float64 `json:"peakDb"`    // per channel: sample peak over the last 200 ms
	RMSDB         []float64 `json:"rmsDb"`     // per channel: RMS level over the last 300 ms
	Clips         int64     `json:"clips"`     // samples at full scale since the start (cumulative)
	MomentaryLUFS float64   `json:"momentary"` // loudness over 400 ms
	ShortTermLUFS float64   `json:"shortTerm"` // loudness over 3 s
	Spectrum      []float64 `json:"spectrum"`  // level of each band of Schema.MeterFreqs
}

// MeterFrame is a frame of measurements: the stream before the chain, the stream after, and the equalizer curve.
type MeterFrame struct {
	In  MeterSide `json:"in"`
	Out MeterSide `json:"out"`
	// Curve is the gain (dB) of the equalizer in force at each frequency of Schema.MeterFreqs, to draw over the spectrum;
	// empty when there is none (amp, no processing, original).
	Curve []float64 `json:"curve,omitempty"`
	// Regulation describes the output-loudness regulation in force; nil when there is none (not set, or the original).
	Regulation *Regulation `json:"regulation,omitempty"`
}

// Regulation is what the output-loudness regulation is doing: the gain it has added to its starting gain, and the
// limit of that correction. When |CorrectionDB| reaches RangeDB, the regulation is at its limit and cannot do more.
type Regulation struct {
	CorrectionDB float64 `json:"correctionDb"` // dB added to the starting gain (negative: lowered)
	RangeDB      float64 `json:"rangeDb"`      // the correction stays within ± this many dB
}
