package audioprofile

import (
	"math"
	"strings"
)

// TubeAmpPreset is a tube amplifier preset for TubeAmp.
//
// The three presets are set for a full track: the cabinet is
// disabled (enable TubeAmpSettings.Cabinet yourself, with the muffled sound
// this gives on a mix), and the saturation stays more restrained than on a solo
// guitar. Their level is calibrated to stay close to that of the input.
type TubeAmpPreset int

const (
	AmpClean  TubeAmpPreset = iota // discreet warmth: barely audible saturation
	AmpCrunch                      // clear saturation but still musical
	AmpLead                        // heavy saturation, very pronounced on a mix
	numAmpPresets
)

var ampPresetNames = [numAmpPresets]string{AmpClean: "clean", AmpCrunch: "crunch", AmpLead: "lead"}

// ampPresets gives the settings of each preset at intensity 1. These values
// are starting points, verified by measurement and not by ear.
var ampPresets = [numAmpPresets]TubeAmpSettings{
	AmpClean:  {DriveDB: 4, Stages: 2, Bias: 0.15, BassDB: 1, OutputDB: -3.5},
	AmpCrunch: {DriveDB: 9, Stages: 2, Bias: 0.25, BassDB: 2, MidDB: -1, TrebleDB: 1, OutputDB: -2.5},
	AmpLead:   {DriveDB: 14, Stages: 3, Bias: 0.35, BassDB: 1, MidDB: 2, TrebleDB: 1, OutputDB: -5},
}

// TubeAmpPresets returns all available presets.
func TubeAmpPresets() []TubeAmpPreset {
	ps := make([]TubeAmpPreset, numAmpPresets)
	for i := range ps {
		ps[i] = TubeAmpPreset(i)
	}
	return ps
}

// String returns the preset name ("clean", "crunch", "lead"), or "unknown".
func (p TubeAmpPreset) String() string {
	if p < 0 || p >= numAmpPresets {
		return "unknown"
	}
	return ampPresetNames[p]
}

// ParseTubeAmpPreset finds a preset by its name (case-insensitive).
func ParseTubeAmpPreset(name string) (TubeAmpPreset, bool) {
	name = strings.ToLower(strings.TrimSpace(name))
	for i, n := range ampPresetNames {
		if n == name {
			return TubeAmpPreset(i), true
		}
	}
	return AmpClean, false
}

// Settings returns the preset settings at intensity 1 (zero settings for
// an unknown preset). The result can be modified freely, for example
// to enable Cabinet, then passed to TubeAmp.
func (p TubeAmpPreset) Settings() TubeAmpSettings {
	if p < 0 || p >= numAmpPresets {
		return TubeAmpSettings{}
	}
	return ampPresets[p]
}

// Scaled scales the settings to an intensity: 0 = no effect,
// 1 = settings unchanged, above 1 = exaggerated. The intensity is clamped to
// [0, MaxIntensity]; NaN is 0.
//
// The drive and the tone control are multiplied by the intensity. The negative
// output gain is too. The asymmetry and a positive output gain do not
// grow beyond intensity 1: the asymmetry, at high drive and over
// several stages, would push the operating point into the saturated zone
// and the level would collapse; a positive gain would exceed the margin. The number
// of stages and Cabinet do not change.
func (s TubeAmpSettings) Scaled(intensity float64) TubeAmpSettings {
	if math.IsNaN(intensity) || intensity < 0 {
		intensity = 0
	}
	intensity = math.Min(MaxIntensity, intensity)
	s.DriveDB *= intensity
	s.Bias *= math.Min(intensity, 1)
	s.BassDB *= intensity
	s.MidDB *= intensity
	s.TrebleDB *= intensity
	if s.OutputDB > 0 {
		s.OutputDB *= math.Min(intensity, 1)
	} else {
		s.OutputDB *= intensity
	}
	return s
}
