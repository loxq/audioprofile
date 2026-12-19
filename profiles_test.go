package audioprofile

import (
	"bytes"
	"io"
	"math"
	"testing"
)

func TestProfileNames(t *testing.T) {
	for _, p := range Profiles() {
		got, ok := ParseProfile(p.String())
		if !ok || got != p {
			t.Errorf("ParseProfile(%q) = %v, %v", p.String(), got, ok)
		}
	}
	if p, ok := ParseProfile("  ROCK "); !ok || p != Rock {
		t.Error("ParseProfile must ignore case and spaces")
	}
	if _, ok := ParseProfile("unknown"); ok {
		t.Error("an unknown name must not be recognized")
	}
	if Profile(99).String() != "unknown" || Profile(99).Bands() != nil {
		t.Error("unknown profile mishandled")
	}
}

func TestProfileBandsIsCopy(t *testing.T) {
	b := Rock.Bands()
	b[0].GainDB = 99
	if Rock.Bands()[0].GainDB == 99 {
		t.Error("Bands() must return a copy")
	}
}

func TestProfileIdentity(t *testing.T) {
	in := sine(1000, 44100, 2000)
	for name, tc := range map[string]struct {
		p         Profile
		intensity float64
	}{
		"flat":            {Flat, 1},
		"unknown profile": {Profile(99), 1},
		"zero intensity":  {Rock, 0},
		"intensity < 0":   {Rock, -1},
		"NaN intensity":   {Rock, math.NaN()},
	} {
		out, _ := io.ReadAll(ApplyProfile(bytes.NewReader(in), 44100, 1, tc.p, tc.intensity))
		if !bytes.Equal(in, out) {
			t.Errorf("%s: the signal must stay intact", name)
		}
	}
}

// No profile must exceed 0 dB (thanks to the automatic global gain),
// at any intensity, and each must indeed modify the sound.
func TestProfilesPeakAtZeroDB(t *testing.T) {
	for _, fs := range []float64{44100, 48000} {
		for _, p := range Profiles() {
			if p == Flat {
				continue
			}
			for _, intensity := range []float64{0.5, 1, 2, MaxIntensity} {
				bands := p.Bands()
				for i := range bands {
					bands[i].GainDB *= intensity
				}
				peak := peakResponseDB(fs, designBands(fs, bands))
				bands = append(bands, Band{Type: Gain, GainDB: -peak})
				got := peakResponseDB(fs, designBands(fs, bands))
				if math.Abs(got) > 0.01 {
					t.Errorf("%v @%.0f i=%.1f: peak at %+.3f dB, want 0", p, fs, intensity, got)
				}
			}
		}
	}
}

// withoutDynamics disables compressors and saturations for the duration of a test,
// to examine only the equalization curve.
func withoutDynamics(t *testing.T) {
	t.Helper()
	comp, sat, radio := profileCompression, profileSaturation, profileRadio
	profileCompression = [numProfiles]*CompressorSettings{}
	profileSaturation = [numProfiles]saturation{}
	profileRadio = [numProfiles]radioStage{}
	t.Cleanup(func() { profileCompression, profileSaturation, profileRadio = comp, sat, radio })
}

func TestProfileShape(t *testing.T) {
	withoutDynamics(t)
	const fs = 44100
	ratio := func(p Profile, freq float64) float64 {
		in := sine(freq, fs, fs)
		out, _ := io.ReadAll(ApplyProfile(bytes.NewReader(in), fs, 1, p, 1))
		return rms(out) / rms(in)
	}
	// Rock: smile (bass and treble > mids), with the peak at 0 dB
	if !(ratio(Rock, 40) > ratio(Rock, 400)*1.5 && ratio(Rock, 15000) > ratio(Rock, 400)*1.5) {
		t.Error("Rock: the extremes must dominate the mids")
	}
	// Vocal: reduced bass, raised presence
	if !(ratio(Vocal, 40) < ratio(Vocal, 3500)*0.6) {
		t.Error("Vocal: the bass must be clearly below the presence")
	}
	// Hip-hop: higher bass/mid ratio than Classical
	// (profiles are normalized to 0 dB at the peak: we compare ratios)
	bm := func(p Profile) float64 { return ratio(p, 40) / ratio(p, 1000) }
	if !(bm(HipHop) > bm(Classical)*1.5) {
		t.Errorf("HipHop must have much more relative bass than Classical (%.2f vs %.2f)", bm(HipHop), bm(Classical))
	}
	// Without compressor or saturation, a profile never returns louder than
	// the input (peak at 0 dB). The others deliberately raise the level
	// (makeup, saturation): their absence of clipping is checked in
	// TestProfilesNoClipping.
	for _, p := range Profiles() {
		if hasDynamicsEffects(p) {
			continue
		}
		for _, f := range []float64{40, 100, 400, 1000, 3000, 8000, 15000} {
			if r := ratio(p, f); r > 1.02 {
				t.Errorf("%v at %.0f Hz: ratio %.3f > 1", p, f, r)
			}
		}
	}
}

func TestProfileStereoOddChunks(t *testing.T) {
	in := sine(60, 44100, 2*3001)
	out, err := io.ReadAll(ApplyProfile(io.MultiReader(bytes.NewReader(in[:7]), bytes.NewReader(in[7:])), 44100, 2, Rock, 0.7))
	ref, _ := io.ReadAll(ApplyProfile(bytes.NewReader(in), 44100, 2, Rock, 0.7))
	if err != nil || !bytes.Equal(out, ref) {
		t.Fatalf("err=%v: the fragmented read must give the same result", err)
	}
}

// hasDynamicsEffects tells whether the profile has a compressor, a saturation or
// radio stages (multiband, widening, limiter).
func hasDynamicsEffects(p Profile) bool {
	return profileCompression[p] != nil || profileSaturation[p] != saturation{} || profileRadio[p].active()
}

// isRadio tells whether p is a radio profile (see profiles_radio.go).
func isRadio(p Profile) bool { return profileRadio[p].active() }

// Profiles with effects return roughly the input level at a normal
// listening level (-18 dBFS, 1 kHz): compensation of the automatic gain.
func TestProfilesLevelNearUnity(t *testing.T) {
	const fs = 44100
	for _, p := range Profiles() {
		if !hasDynamicsEffects(p) || isRadio(p) { // radio profiles are louder by construction: see profiles_radio_test.go
			continue
		}
		in := tone(1000, ampOf(-18), fs, fs)
		out, _ := io.ReadAll(ApplyProfile(bytes.NewReader(in), fs, 1, p, 1))
		got := 20 * math.Log10(rms(out)/rms(in))
		t.Logf("%-10v: %+.2f dB", p, got)
		if math.Abs(got) > 0.75 {
			t.Errorf("%v: level %+.2f dB, want ≈ 0 ± 0.75", p, got)
		}
	}
}

// At -3 dBFS (a realistic peak) no profile must clip, at any frequency.
func TestProfilesNoClipping(t *testing.T) {
	const fs = 44100
	for _, intensity := range []float64{1, 2, MaxIntensity} { // including exaggerated
		for _, p := range Profiles() {
			for _, f := range []float64{40, 100, 400, 1000, 3000, 8000, 15000} {
				in := tone(f, ampOf(-3), fs, fs)
				out, _ := io.ReadAll(ApplyProfile(bytes.NewReader(in), fs, 1, p, intensity))
				for i := 0; i+1 < len(out); i += 2 {
					if v := int16(uint16(out[i]) | uint16(out[i+1])<<8); v == 32767 || v == -32768 {
						t.Fatalf("%v @%.0f Hz, intensity %.0f: clipping at sample %d", p, f, intensity, i/2)
					}
				}
			}
		}
	}
}

// Above 1 the effect is exaggerated, capped at MaxIntensity.
func TestProfileIntensityAboveOne(t *testing.T) {
	withoutDynamics(t)
	const fs = 44100
	// bass/mid ratio (EQ only): grows with the intensity
	bm := func(intensity float64) float64 {
		r := func(f float64) float64 {
			in := sine(f, fs, fs)
			out, _ := io.ReadAll(ApplyProfile(bytes.NewReader(in), fs, 1, Rock, intensity))
			return rms(out) / rms(in)
		}
		return r(40) / r(400)
	}
	b1, b2, b3 := bm(1), bm(2), bm(MaxIntensity)
	t.Logf("Rock bass/mids: %.2f @1, %.2f @2, %.2f @%.0f", b1, b2, b3, MaxIntensity)
	if !(b2 > b1*1.3 && b3 > b2) {
		t.Errorf("the effect must grow beyond 1 (%.2f, %.2f, %.2f)", b1, b2, b3)
	}
	// capped: 3 and 10 give exactly the same output
	in := sine(60, fs, 4000)
	a, _ := io.ReadAll(ApplyProfile(bytes.NewReader(in), fs, 1, Rock, MaxIntensity))
	b, _ := io.ReadAll(ApplyProfile(bytes.NewReader(in), fs, 1, Rock, 10))
	if !bytes.Equal(a, b) {
		t.Error("the intensity must be capped at MaxIntensity")
	}
}

// Regression: at exaggerated intensity, the level does not collapse (the asymmetry
// scaled with the drive made Jazz and Tube nearly silent at 3).
func TestProfilesLevelDoesNotCollapseAboveOne(t *testing.T) {
	const fs = 44100
	in := tone(1000, ampOf(-18), fs, fs)
	for _, p := range Profiles() {
		for _, intensity := range []float64{1, 2, MaxIntensity} {
			out, _ := io.ReadAll(ApplyProfile(bytes.NewReader(in), fs, 1, p, intensity))
			got := 20 * math.Log10(rms(out)/rms(in))
			max := 10.0
			if isRadio(p) {
				max = 15 // louder by construction: the limiter bounds the peaks, not the average level
			}
			if got < -15 || got > max {
				t.Errorf("%v intensity %.0f: level %+.1f dB, want between -15 and %+.0f", p, intensity, got, max)
			}
		}
	}
}

// ApplyProfile is just ApplyProfileSettings on the profile's settings: same stream, byte for byte.
func TestApplyProfileSettingsMatchesApplyProfile(t *testing.T) {
	in := sine(440, 44100, 6000)
	for _, p := range Profiles() {
		for _, intensity := range []float64{0.5, 1, 2.5} {
			a, _ := io.ReadAll(ApplyProfile(bytes.NewReader(in), 44100, 1, p, intensity))
			b, _ := io.ReadAll(ApplyProfileSettings(bytes.NewReader(in), 44100, 1, p.Settings(), intensity))
			if !bytes.Equal(a, b) {
				t.Errorf("%s at intensity %g: the streams differ", p, intensity)
			}
		}
	}
	if out, _ := io.ReadAll(ApplyProfileSettings(bytes.NewReader(in), 44100, 1, ProfileSettings{}, 1)); !bytes.Equal(in, out) {
		t.Error("empty settings must leave the signal intact")
	}
}

// Settings returns a deep copy: modifying it does not touch the package's tables.
func TestProfileSettingsIsDeepCopy(t *testing.T) {
	s := RadioHits.Settings()
	s.Bands[0].GainDB = 99
	s.Compression.Ratio = 99
	s.Multiband.Crossovers[0] = 99
	s.Multiband.Bands[0].Ratio = 99
	s.Limiter.CeilingDB = -30
	if got := RadioHits.Settings(); got.Bands[0].GainDB == 99 || got.Compression.Ratio == 99 ||
		got.Multiband.Crossovers[0] == 99 || got.Multiband.Bands[0].Ratio == 99 || got.Limiter.CeilingDB == -30 {
		t.Error("Settings() must return a deep copy")
	}
	if (Profile(99).Settings().active()) || (Flat.Settings().active()) {
		t.Error("Flat and an unknown profile have no stage")
	}
}
