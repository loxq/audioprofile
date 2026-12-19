package panel

import (
	"math"

	"github.com/loxq/audioprofile"
)

// The schema describes the parameters to the page: label, slider bounds, step, scale. The bounds of a slider are
// those where the setting makes sense; the validation, for its part, stays that of the host (a value typed outside the slider is
// accepted if the host accepts it).

// Field describes a numeric (or boolean) parameter.
type Field struct {
	Key      string  `json:"key"`
	Label    string  `json:"label"`
	Unit     string  `json:"unit,omitempty"`
	Min      float64 `json:"min"`
	Max      float64 `json:"max"`
	Step     float64 `json:"step"`
	Log      bool    `json:"log,omitempty"`  // logarithmic-scale slider (frequencies, times)
	Int      bool    `json:"int,omitempty"`  // integer
	Bool     bool    `json:"bool,omitempty"` // 0 or 1: checkbox
	Def      float64 `json:"def"`
	Required bool    `json:"required,omitempty"`
	Doc      string  `json:"doc,omitempty"`
}

// FXSchema describes an effect.
type FXSchema struct {
	Name   string  `json:"name"`
	Doc    string  `json:"doc"`
	Params []Field `json:"params"`
}

// Schema is everything the page needs to know to build its sliders. NewSchema fills in what is specific
// to profiles and amps; the host adds the effects and the names (FX, Profiles, Amps).
type Schema struct {
	Rate        int       `json:"rate"`
	Channels    int       `json:"channels"`
	Intensity   Field     `json:"intensity"`
	Width       Field     `json:"width"`
	LevelOffset Field     `json:"levelOffset"`
	Levels      []float64 `json:"levels"` // proposed source levels (LUFS); the page also keeps the level in place
	// OutputLevels and OutputRanges are the proposed output loudness targets (LUFS) and correction ranges (dB); the page
	// also keeps the value in place. The server judges what it receives.
	OutputLevels []float64 `json:"outputLevels"`
	OutputRanges []float64 `json:"outputRanges"`
	// OutputRangeDefault is the range that applies when the state says 0.
	OutputRangeDefault float64    `json:"outputRangeDefault"`
	BandTypes          []string   `json:"bandTypes"` // in the order of the selector
	Band               []Field    `json:"band"`
	Compressor         []Field    `json:"compressor"`
	Saturation         []Field    `json:"saturation"`
	Limiter            []Field    `json:"limiter"`
	Amp                []Field    `json:"amp"`
	FX                 []FXSchema `json:"fx"`
	Profiles           []string   `json:"profiles"`
	Amps               []string   `json:"amps"`
	// MeterFreqs: center frequencies (Hz) of the spectrum bands of MeterFrame; empty if the Backend does not measure, and
	// the page then does not show the meters.
	MeterFreqs []float64 `json:"meterFreqs,omitempty"`
	// Defaults: values of a stage that is enabled when the profile has none.
	Defaults struct {
		Compression *Comp    `json:"compression"`
		Saturation  *Sat     `json:"saturation"`
		Multiband   *Multi   `json:"multiband"`
		Limiter     *Limiter `json:"limiter"`
	} `json:"defaults"`
}

// NumField describes a numeric parameter with bounds [lo, hi] and starting value def; the step is chosen according to the
// range. log: logarithmic scale (lo > 0); integer: integer values.
func NumField(key, label, unit string, lo, hi, def float64, log, integer bool) Field {
	f := Field{Key: key, Label: label, Unit: unit, Min: lo, Max: hi, Def: def, Log: log, Int: integer}
	switch span := hi - lo; {
	case integer:
		f.Step = 1
	case log: // the slider position already gives the progression
	case span <= 2:
		f.Step = 0.01
	case span <= 30:
		f.Step = 0.1
	case span <= 300:
		f.Step = 0.5
	default:
		f.Step = 1
	}
	return f
}

// NewSchema builds the part of the schema that describes profiles and amps, for a given sample rate
// (the maximum frequency of a band stays below Nyquist).
func NewSchema(rate, channels int) Schema {
	fmax := math.Min(20000, math.Floor(float64(rate)/2*0.95))
	s := Schema{Rate: rate, Channels: channels}
	s.Intensity = NumField("intensity", "Intensity", "", 0, audioprofile.MaxIntensity, 1, false, false)
	s.Width = NumField("width", "Stereo width", "×", 0, audioprofile.MaxWidth, 1, false, false)
	s.LevelOffset = NumField("levelOffset", "Compensated offset", "LU", -12, 12, 0, false, false)
	s.Levels = []float64{-11, -15, -19}
	s.OutputLevels = []float64{-23, -18, -16, -14, -12}
	s.OutputRanges = []float64{3, 6, 9, 12, 18, 24}
	s.OutputRangeDefault = audioprofile.DefaultLevelRangeDB
	s.BandTypes = []string{"lowshelf", "peaking", "highshelf", "highpass", "lowpass", "notch", "gain"}
	s.Band = []Field{
		NumField("freq", "Frequency", "Hz", 20, fmax, 1000, true, false),
		NumField("gain", "Gain", "dB", -24, 24, 0, false, false),
		NumField("q", "Q", "", 0.1, 20, 1, true, false),
		NumField("order", "Order", "", 1, 8, 2, false, true),
	}
	s.Compressor = []Field{
		NumField("threshold", "Threshold", "dBFS", -80, 0, -20, false, false),
		NumField("ratio", "Ratio", ":1", 1, 20, 2, false, false),
		NumField("attack", "Attack", "ms", 0.1, 1000, 10, true, false),
		NumField("release", "Release", "ms", 1, 5000, 100, true, false),
		NumField("knee", "Knee", "dB", 0, 24, 6, false, false),
		NumField("makeup", "Makeup", "dB", -12, 24, 0, false, false),
	}
	s.Saturation = []Field{
		NumField("drive", "Drive", "dB", 0, 36, 3, false, false),
		NumField("bias", "Asymmetry", "", 0, 1, 0, false, false),
		NumField("output", "Output", "dB", -24, 24, 0, false, false),
		NumField("stages", "Stages", "", 0, 4, 1, false, true),
	}
	s.Limiter = []Field{
		NumField("ceiling", "Ceiling", "dBFS", -40, 0, -1, false, false),
		NumField("lookahead", "Look-ahead", "ms", 0.1, 50, 5, true, false),
		NumField("release", "Release", "ms", 1, 1000, 100, true, false),
	}
	s.Amp = []Field{
		NumField("drive", "Drive", "dB", 0, 36, 6, false, false),
		NumField("stages", "Stages", "", 1, 4, 2, false, true),
		NumField("bias", "Asymmetry", "", 0, 1, 0.2, false, false),
		NumField("bass", "Bass", "dB", -12, 12, 0, false, false),
		NumField("mid", "Mids", "dB", -12, 12, 0, false, false),
		NumField("treble", "Treble", "dB", -12, 12, 0, false, false),
		NumField("output", "Output", "dB", -24, 12, 0, false, false),
	}
	s.Defaults.Compression = &Comp{Threshold: -20, Ratio: 2, Attack: 10, Release: 100, Knee: 6}
	s.Defaults.Saturation = &Sat{Drive: 3, Stages: 1}
	s.Defaults.Limiter = &Limiter{Ceiling: -1, Lookahead: 5, Release: 100}
	s.Defaults.Multiband = ProfileFrom(audioprofile.RadioNatural.Settings()).Multiband
	return s
}
