package audioprofile

import (
	"io"
	"math"
	"math/cmplx"
)

// SaturationSettings configures the soft saturation stage of a profile, applied after the
// compressor. All fields zero: no effect.
type SaturationSettings struct {
	DriveDB  float64 // gain pushed into the saturation (the higher, the more pronounced the grain)
	Bias     float64 // asymmetry β, from 0 (odd harmonics) to 1 (adds even harmonics)
	OutputDB float64 // final output gain, to set the level after saturation
	Stages   int     // cascaded stages (0 or 1 = a single one); the drive is shared among them
}

// ProfileSettings describes a complete profile, at intensity 1: it is what ApplyProfile reads in its
// tables. The stages are applied in order
//
//	equalization → compressor → multiband → saturation → stereo widening → limiter
//
// and a zero stage (nil, 0 or empty) is absent. Get the starting point with Profile.Settings, modify it,
// then pass it to ApplyProfileSettings.
type ProfileSettings struct {
	Bands       []Band              // equalization (the automatic gain is not part of it: it is computed on application)
	Compression *CompressorSettings // compressor after the equalization (nil: none)
	Saturation  SaturationSettings
	Multiband   *MultibandSettings // multiband compression (nil: none)
	Width       float64            // stereo width at intensity 1 (0: no widening)
	Limiter     *LimiterSettings   // peak limiter, last stage (nil: none)

	// LevelOffsetLU is by how much this profile raises (or lowers, if negative) the loudness of a source at ReferenceLUFS, at
	// intensity 1. Only ApplyProfileAtLevel uses it, to return the stream at the level of the source.
	LevelOffsetLU float64
}

// Settings returns a copy of the profile settings at intensity 1 (empty settings for Flat or an unknown
// profile). Unlike Bands, all stages are in it: compressor, saturation, multiband, width
// and limiter. The result can be modified freely.
func (p Profile) Settings() ProfileSettings {
	if p < 0 || p >= numProfiles {
		return ProfileSettings{}
	}
	s := ProfileSettings{Bands: p.Bands(), LevelOffsetLU: profileLevelOffset[p]}
	if c := profileCompression[p]; c != nil {
		cc := *c
		s.Compression = &cc
	}
	sat := profileSaturation[p]
	s.Saturation = SaturationSettings{DriveDB: sat.driveDB, Bias: sat.bias, OutputDB: sat.outputDB, Stages: sat.stages}
	r := profileRadio[p]
	if r.multi != nil {
		m := cloneMultiband(*r.multi)
		s.Multiband = &m
	}
	s.Width = r.width
	if r.limit != nil {
		l := *r.limit
		s.Limiter = &l
	}
	return s
}

func cloneMultiband(m MultibandSettings) MultibandSettings {
	return MultibandSettings{Crossovers: append([]float64(nil), m.Crossovers...), Bands: append([]CompressorSettings(nil), m.Bands...)}
}

// active tells whether the settings modify the sound.
func (s ProfileSettings) active() bool {
	return len(s.Bands) > 0 || s.Compression != nil || s.Saturation != SaturationSettings{} ||
		s.Multiband != nil || s.Width != 0 || s.Limiter != nil
}

// ApplyProfileSettings is ApplyProfile with free settings: ApplyProfile(src, …, p, i) is equivalent to
// ApplyProfileSettings(src, …, p.Settings(), i). The intensity and the automatic gain behave the same way
// (the automatic gain is recomputed for the given bands, unless a limiter is present). The stream is returned
// as is if the settings are empty, if the intensity is <= 0 or NaN, or if sampleRate <= 0.
func ApplyProfileSettings(src io.Reader, sampleRate, channels int, s ProfileSettings, intensity float64) io.Reader {
	if sampleRate <= 0 || !s.active() || intensity <= 0 || math.IsNaN(intensity) {
		return Equalizer(src, sampleRate, channels, nil)
	}
	return newChainReader(src, sampleRate, channels, s.chain(float64(sampleRate), math.Min(MaxIntensity, intensity)))
}

// chain builds the chain of the settings at an intensity already clamped to ]0, MaxIntensity].
func (s ProfileSettings) chain(fs, intensity float64) chain {
	bands := s.eqBands(fs, intensity)
	var comp *CompressorSettings
	if s.Compression != nil {
		sc := scaleCompression(*s.Compression, intensity)
		comp = &sc
	}
	// The asymmetry does not grow beyond intensity 1: at high drive, it would push
	// the operating point into the saturated zone and weak signals would collapse.
	sat := s.Saturation
	out := sat.OutputDB * intensity
	if sat.OutputDB > 0 { // a positive gain does not grow beyond intensity 1: it would exceed the margin
		out = sat.OutputDB * math.Min(intensity, 1)
	}
	c := chain{
		bands: bands,
		comp:  comp,
		sat:   &saturation{driveDB: sat.DriveDB * intensity, bias: sat.Bias * math.Min(intensity, 1), outputDB: out, stages: sat.Stages},
	}
	if s.Multiband != nil {
		m := scaleMultiband(*s.Multiband, intensity)
		c.multi = &m
	}
	if s.Width != 0 {
		c.stereo = &stereoSettings{width: 1 + (s.Width-1)*intensity}
	}
	if s.Limiter != nil {
		l := *s.Limiter
		c.limit = &l
	}
	return c
}

// eqBands returns the equalization bands as ApplyProfileSettings applies them: gains multiplied by the intensity
// (already clamped to [0, MaxIntensity]), then, for a profile without a limiter, a negative global gain that brings the
// most boosted frequency back to 0 dB. Profiles with a limiter do not need it: the limiter already guarantees their ceiling.
func (s ProfileSettings) eqBands(fs, intensity float64) []Band {
	bands := append([]Band(nil), s.Bands...)
	for i := range bands {
		bands[i].GainDB *= intensity
	}
	if peak := peakResponseDB(fs, designBands(fs, bands)); peak > 0 && s.Limiter == nil {
		bands = append(bands, Band{Type: Gain, GainDB: -peak})
	}
	return bands
}

// EQResponse returns the gain (dB) of the profile's equalizer at each of the frequencies freqsHz, for a stream of sampleRate Hz,
// at the given intensity: that of ApplyProfileSettings, automatic gain included. Only the equalization is in it: no compressor,
// saturation or multiband, which depend on the signal. It is the curve to draw over a spectrum analyzer. An
// intensity <= 0 or NaN, settings without equalization or a sample rate <= 0 give zeros.
func (s ProfileSettings) EQResponse(sampleRate int, intensity float64, freqsHz []float64) []float64 {
	if sampleRate <= 0 || intensity <= 0 || math.IsNaN(intensity) {
		return make([]float64, len(freqsHz))
	}
	return BandsResponse(sampleRate, s.eqBands(float64(sampleRate), math.Min(MaxIntensity, intensity)), freqsHz)
}

// BandsResponse returns the gain (dB) of the series of equalization bands at each of the frequencies freqsHz (Hz), for a
// stream of sampleRate Hz: the frequency response of what Equalizer(src, sampleRate, channels, bands) would apply.
// A frequency <= 0 or beyond Nyquist gives 0.
func BandsResponse(sampleRate int, bands []Band, freqsHz []float64) []float64 {
	out := make([]float64, len(freqsHz))
	if sampleRate <= 0 {
		return out
	}
	fs := float64(sampleRate)
	chain := designBands(fs, bands)
	for i, f := range freqsHz {
		if !(f > 0) || f >= fs/2 {
			continue
		}
		z := cmplx.Rect(1, -2*math.Pi*f/fs) // z^-1
		h := complex(1, 0)
		for _, c := range chain {
			num := complex(c.b0, 0) + complex(c.b1, 0)*z + complex(c.b2, 0)*z*z
			den := 1 + complex(c.a1, 0)*z + complex(c.a2, 0)*z*z
			h *= num / den
		}
		out[i] = 20 * math.Log10(cmplx.Abs(h))
	}
	return out
}
