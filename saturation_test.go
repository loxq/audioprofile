package audioprofile

import (
	"bytes"
	"io"
	"math"
	"testing"
)

// goertzel returns the amplitude of the component at freq in the 2nd half of the signal.
func goertzel(b []byte, freq float64, fs int) float64 {
	n := len(b) / 2
	var re, im float64
	start := n / 2
	for i := start; i < n; i++ {
		v := float64(int16(uint16(b[2*i]) | uint16(b[2*i+1])<<8))
		a := 2 * math.Pi * freq * float64(i) / float64(fs)
		re += v * math.Cos(a)
		im += v * math.Sin(a)
	}
	return 2 * math.Hypot(re, im) / float64(n-start)
}

// strongSine returns a mono sine of amplitude ≈ amp (int16 scale).
func strongSine(freq, amp float64, fs, n int) []byte { return tone(freq, amp, fs, n) }

func mustSat(t *testing.T, fs float64, s saturation) *saturator {
	t.Helper()
	sats := newSaturators(fs, 1, s)
	if sats == nil {
		t.Fatalf("saturation %+v: stage wanted", s)
	}
	return sats[0]
}

func TestSaturatorShape(t *testing.T) {
	s := mustSat(t, 44100, saturation{driveDB: 6})
	g := math.Pow(10, 6.0/20)
	if got := s.shape(1); math.Abs(got-1) > 1e-9 {
		t.Errorf("full scale: %.6f, want 1", got)
	}
	// weak signals: gain ≈ g/tanh(g)
	want := g / math.Tanh(g)
	if got := s.shape(0.001) / 0.001; math.Abs(got-want) > 0.01*want {
		t.Errorf("small signal: gain %.3f, want %.3f", got, want)
	}
	prev := math.Inf(-1)
	for x := -1.0; x <= 1; x += 0.01 { // monotonic and odd
		v := s.shape(x)
		if v < prev {
			t.Fatalf("not monotonic at %v", x)
		}
		if math.Abs(s.shape(-x)+v) > 1e-9 {
			t.Fatalf("not odd at %v", x)
		}
		prev = v
	}
}

func TestSaturatorBiasShape(t *testing.T) {
	s := mustSat(t, 44100, saturation{driveDB: 9, bias: 0.3})
	if s.shape(0) != 0 {
		t.Errorf("shape(0) = %v: silence must stay silence", s.shape(0))
	}
	// neither side exceeds full scale, and one reaches it
	hi, lo := s.shape(1), s.shape(-1)
	if math.Max(math.Abs(hi), math.Abs(lo)) > 1+1e-9 || math.Abs(math.Max(math.Abs(hi), math.Abs(lo))-1) > 1e-9 {
		t.Errorf("full scale badly normalized: %.6f / %.6f", hi, lo)
	}
	// asymmetric: the two half-waves are not symmetric
	if math.Abs(s.shape(0.5)+s.shape(-0.5)) < 0.05 {
		t.Errorf("symmetric curve despite the bias (%.4f, %.4f)", s.shape(0.5), s.shape(-0.5))
	}
	prev := math.Inf(-1)
	for x := -1.0; x <= 1; x += 0.01 {
		if v := s.shape(x); v < prev {
			t.Fatalf("not monotonic at %v", x)
		} else {
			prev = v
		}
	}
}

func TestNewSaturators(t *testing.T) {
	for name, s := range map[string]saturation{
		"no effect": {}, "NaN drive": {driveDB: math.NaN()}, "NaN output": {outputDB: math.NaN()},
		"NaN bias": {driveDB: 3, bias: math.NaN()}, "negative drive": {driveDB: -3},
	} {
		if newSaturators(44100, 2, s) != nil {
			t.Errorf("%s: nil wanted", name)
		}
	}
	if newSaturators(0, 2, saturation{driveDB: 3}) != nil || newSaturators(44100, 0, saturation{driveDB: 3}) != nil {
		t.Error("fs <= 0 or 0 channels: nil wanted")
	}
	sats := newSaturators(44100, 3, saturation{driveDB: 3, bias: 0.2})
	if len(sats) != 3 || sats[0] == sats[1] || sats[1] == sats[2] {
		t.Error("a distinct saturator per channel wanted")
	}
	// output gain alone: constant, without oversampling
	if got := mustSat(t, 44100, saturation{outputDB: -6}).apply(10000) / 10000; math.Abs(got-math.Pow(10, -6.0/20)) > 1e-9 {
		t.Errorf("output gain alone: %.4f", got)
	}
}

func loudSine(freq float64, fs int) []byte { return strongSine(freq, 20000, fs, fs) }

func TestSaturationAddsOddHarmonics(t *testing.T) {
	const fs = 44100
	in := loudSine(200, fs)
	sat, _ := io.ReadAll(newEqualizerReader(bytes.NewReader(in), fs, 1, nil, nil, &saturation{driveDB: 9}))
	h3 := goertzel(sat, 600, fs) / goertzel(sat, 200, fs)
	even := goertzel(sat, 400, fs) / goertzel(sat, 200, fs)
	t.Logf("3rd harmonic: %.1f %%, 2nd: %.3f %%", 100*h3, 100*even)
	if h3 < 0.03 {
		t.Errorf("3rd harmonic too weak: %.3f", h3)
	}
	if even > 0.005 {
		t.Errorf("unexpected 2nd harmonic: %.4f (symmetric saturation)", even)
	}
}

func TestBiasAddsEvenHarmonicsWithoutDC(t *testing.T) {
	const fs = 44100
	in := loudSine(200, fs)
	run := func(bias float64) []byte {
		out, _ := io.ReadAll(newEqualizerReader(bytes.NewReader(in), fs, 1, nil, nil, &saturation{driveDB: 9, bias: bias}))
		return out
	}
	sym, asym := run(0), run(0.3)
	even0 := goertzel(sym, 400, fs) / goertzel(sym, 200, fs)
	even := goertzel(asym, 400, fs) / goertzel(asym, 200, fs)
	t.Logf("2nd harmonic: %.3f %% without bias, %.1f %% with bias 0.3", 100*even0, 100*even)
	if even < 0.02 || even < 20*even0 {
		t.Errorf("the bias must make the 2nd harmonic appear (%.4f versus %.5f)", even, even0)
	}
	// the DC component is removed: mean ≈ 0 over the second half
	var sum float64
	n := len(asym) / 2
	for i := n / 2; i < n; i++ {
		sum += float64(int16(uint16(asym[2*i]) | uint16(asym[2*i+1])<<8))
	}
	if mean := sum / float64(n-n/2); math.Abs(mean) > 0.01*20000 {
		t.Errorf("residual DC component: %.0f (amplitude 20000)", mean)
	}
}

func TestSaturationSilenceStaysSilent(t *testing.T) {
	in := make([]byte, 4*3000) // stereo, silence
	out, _ := io.ReadAll(newEqualizerReader(bytes.NewReader(in), 44100, 2, nil, nil, &saturation{driveDB: 12, bias: 0.4}))
	if !bytes.Equal(in, out) {
		t.Error("silence must stay exact silence, even with bias")
	}
}

// Oversampling attenuates aliasing: at 44.1 kHz, the 3rd
// harmonic of a 15 kHz tone (45 kHz) folds back to 900 Hz. Moderate setting, so that
// the output stays under the soft ceiling and only the oversampling plays a role.
func TestOversamplingReducesAliasing(t *testing.T) {
	const fs = 44100
	in := strongSine(15000, 16000, fs, fs)
	s := saturation{driveDB: 6}
	over, _ := io.ReadAll(newEqualizerReader(bytes.NewReader(in), fs, 1, nil, nil, &s))

	naive := mustSat(t, fs, s) // same curve, applied without oversampling
	raw := make([]byte, len(in))
	for i := 0; i+1 < len(in); i += 2 {
		x := float64(int16(uint16(in[i])|uint16(in[i+1])<<8)) / 32768
		v := int16(math.Round(naive.shape(x) * 32768))
		raw[i], raw[i+1] = byte(uint16(v)), byte(uint16(v)>>8)
	}
	aNaive := goertzel(raw, 900, fs) / goertzel(raw, 15000, fs)
	aOver := goertzel(over, 900, fs) / goertzel(over, 15000, fs)
	t.Logf("aliasing at 900 Hz: %.2f %% without, %.3f %% with oversampling (%.0f dB)", 100*aNaive, 100*aOver, 20*math.Log10(aNaive/aOver))
	if aNaive < 0.02 {
		t.Fatalf("irrelevant test: the aliasing without oversampling is too weak (%.4f)", aNaive)
	}
	if aOver > aNaive/10 { // at least 20 dB
		t.Errorf("oversampling must reduce the aliasing by at least 20 dB (%.4f → %.4f)", aNaive, aOver)
	}
}

// Even when pushed hard, the stage never produces full scale (soft ceiling):
// the end of the chain therefore does not have to clip.
func TestSaturationNeverReachesFullScale(t *testing.T) {
	const fs = 44100
	for _, f := range []float64{100, 1000, 8000, 15000} {
		in := strongSine(f, 32000, fs, fs)
		out, _ := io.ReadAll(newEqualizerReader(bytes.NewReader(in), fs, 1, nil, nil, &saturation{driveDB: 18, bias: 0.2}))
		for i := 0; i+1 < len(out); i += 2 {
			if v := int16(uint16(out[i]) | uint16(out[i+1])<<8); v >= 32767 || v <= -32768 {
				t.Fatalf("%.0f Hz: full scale reached at sample %d", f, i/2)
			}
		}
	}
}

func TestSoftCeiling(t *testing.T) {
	for _, x := range []float64{0, 0.3, 0.9, -0.9} {
		if softCeiling(x) != x {
			t.Errorf("softCeiling(%v) = %v: identity wanted below the knee", x, softCeiling(x))
		}
	}
	prev := -1.0
	for x := 0.0; x <= 3; x += 0.01 {
		y := softCeiling(x)
		if y < prev || y > ceilingTop {
			t.Fatalf("softCeiling(%.2f) = %v: monotonic and ≤ %.5f wanted", x, y, ceilingTop)
		}
		prev = y
	}
	if softCeiling(-1.5) != -softCeiling(1.5) {
		t.Error("softCeiling must be odd")
	}
	// adjustable knee: identity below, never full scale above
	if softCeilingAt(0.7, 0.8) != 0.7 || softCeilingAt(1.6, 0.8) > ceilingTop || softCeilingAt(1.6, 0.8) <= 0.8 {
		t.Errorf("softCeilingAt badly calibrated: %v, %v", softCeilingAt(0.7, 0.8), softCeilingAt(1.6, 0.8))
	}
}

// The states (filters, DC blocker) belong to each channel: a silent
// channel stays silent, and a fragmented read gives the same result.
func TestSaturationPerChannelState(t *testing.T) {
	const fs = 44100
	l := loudSine(120, fs)
	in := make([]byte, 0, 2*len(l))
	for i := 0; i+1 < len(l); i += 2 {
		in = append(in, l[i], l[i+1], 0, 0) // left loud, right silent
	}
	sat := saturation{driveDB: 12, bias: 0.3}
	out, _ := io.ReadAll(newEqualizerReader(bytes.NewReader(in), fs, 2, nil, nil, &sat))
	for i := 0; i+3 < len(out); i += 4 {
		if out[i+2] != 0 || out[i+3] != 0 {
			t.Fatalf("crosstalk: the right channel is no longer silent at frame %d", i/4)
		}
	}
	chunked, _ := io.ReadAll(newEqualizerReader(io.MultiReader(bytes.NewReader(in[:7]), bytes.NewReader(in[7:])), fs, 2, nil, nil, &sat))
	if !bytes.Equal(out, chunked) {
		t.Error("the fragmented read must give the same result")
	}
}

func TestRockSaturationScalesWithIntensity(t *testing.T) {
	const fs = 44100
	// isolate the saturation: we remove Rock's compressor for the duration of the test
	saved := profileCompression[Rock]
	profileCompression[Rock] = nil
	defer func() { profileCompression[Rock] = saved }()

	// In the bass, where Rock is at the maximum of its equalization, the level
	// entering the saturation follows the drive: more intensity, more grain.
	// (At 200 Hz, the automatic gain exactly compensates the drive: no difference.)
	in := sine(50, fs, fs)
	for i := 0; i+1 < len(in); i += 2 { // amplitude ≈ 20000
		v := int16(int(int16(uint16(in[i])|uint16(in[i+1])<<8)) * 5 / 2)
		in[i], in[i+1] = byte(uint16(v)), byte(uint16(v)>>8)
	}
	thd := func(p Profile, intensity float64) float64 {
		out, _ := io.ReadAll(ApplyProfile(bytes.NewReader(in), fs, 1, p, intensity))
		return goertzel(out, 150, fs) / goertzel(out, 50, fs)
	}
	lo, hi := thd(Rock, 0.4), thd(Rock, 1)
	t.Logf("Rock 3rd harmonic @50 Hz: %.2f %% @0.4, %.2f %% @1", 100*lo, 100*hi)
	if !(hi > lo*1.3 && lo > 0) {
		t.Errorf("the saturation must grow with the intensity (%.4f → %.4f)", lo, hi)
	}
	// the other profiles add no saturation
	if h := thd(Pop, 1); h > 0.005 {
		t.Errorf("Pop must not saturate (3rd harmonic %.4f)", h)
	}
}

// At a normal listening level (-18 dBFS, 1 kHz), Rock must return roughly the
// input level: the saturation makes up for the drop of the automatic gain.
func TestRockLevelNearUnity(t *testing.T) {
	const fs = 44100
	in := sine(1000, fs, fs)
	for i := 0; i+1 < len(in); i += 2 { // 8000 → ≈ -12 dBFS; /2 → ≈ -18 dBFS
		v := int16(uint16(in[i])|uint16(in[i+1])<<8) / 2
		in[i], in[i+1] = byte(uint16(v)), byte(uint16(v)>>8)
	}
	out, _ := io.ReadAll(ApplyProfile(bytes.NewReader(in), fs, 1, Rock, 1))
	got := 20 * math.Log10(rms(out)/rms(in))
	t.Logf("Rock @1 kHz, -18 dBFS: %+.2f dB", got)
	if math.Abs(got) > 1.5 {
		t.Errorf("level %+.2f dB, want ≈ 0 ± 1.5", got)
	}
}

func TestSaturatedOutputNeverClips(t *testing.T) {
	const fs = 44100
	in := sine(100, fs, fs)
	for i := 0; i+1 < len(in); i += 2 { // amplitude ≈ 32000
		v := int16(uint16(in[i])|uint16(in[i+1])<<8) * 4
		in[i], in[i+1] = byte(uint16(v)), byte(uint16(v)>>8)
	}
	out, _ := io.ReadAll(ApplyProfile(bytes.NewReader(in), fs, 1, Rock, 1))
	for i := 0; i+1 < len(out); i += 2 {
		if v := int16(uint16(out[i]) | uint16(out[i+1])<<8); v == 32767 || v == -32768 {
			t.Fatalf("clipping at sample %d", i/2)
		}
	}
}

// Only asymmetric profiles (bias > 0) produce even harmonics.
func TestOnlyBiasedProfilesAddEvenHarmonics(t *testing.T) {
	const fs = 44100
	in := tone(200, ampOf(-9), fs, fs)
	biased := 0
	for _, p := range Profiles() {
		out, _ := io.ReadAll(ApplyProfile(bytes.NewReader(in), fs, 1, p, 1))
		even := goertzel(out, 400, fs) / goertzel(out, 200, fs)
		t.Logf("%-10v 2nd harmonic: %.2f %%", p, 100*even)
		if profileSaturation[p].bias > 0 {
			biased++
			if even < 0.02 {
				t.Errorf("%v is asymmetric: even harmonics wanted (%.4f)", p, even)
			}
		} else if even > 0.005 {
			t.Errorf("%v must not produce an even harmonic (%.4f)", p, even)
		}
	}
	if biased < 2 {
		t.Errorf("Jazz and Tube must be asymmetric (%d found)", biased)
	}
}

func TestSoftCeilingNeverRoundsToFullScale(t *testing.T) {
	for _, x := range []float64{0.95, 1, 1.5, 3, 10, 1000} {
		for _, k := range []float64{ceilingKnee, postCeilingKnee} {
			if v := math.Round(32768 * softCeilingAt(x, k)); v >= 32767 {
				t.Errorf("x=%v knee=%v: rounded to %v", x, k, v)
			}
		}
	}
}

// Regression: the asymmetry is independent of the drive. With a bias expressed in
// the input domain, the gain of small signals collapsed as the drive
// increased (sech²(g·b) → 0).
func TestBiasDoesNotCollapseSmallSignalGain(t *testing.T) {
	gain := func(driveDB float64) float64 {
		s := mustSat(t, 44100, saturation{driveDB: driveDB, bias: 0.4})
		return s.shape(0.0005) / 0.0005
	}
	prev := 0.0
	for _, d := range []float64{3, 6, 12, 18, 24} {
		g := gain(d)
		if g <= prev {
			t.Errorf("drive %.0f dB: small-signal gain %.2f, must grow with the drive (previous %.2f)", d, g, prev)
		}
		prev = g
	}
	// theoretical gain: g·sech²(β) / max(|f(1)|, |f(-1)|)
	s := mustSat(t, 44100, saturation{driveDB: 12, bias: 0.4})
	g := math.Pow(10, 12.0/20)
	want := g / math.Pow(math.Cosh(0.4), 2) * s.norm
	if got := s.shape(0.0005) / 0.0005; math.Abs(got-want) > 0.01*want {
		t.Errorf("gain %.4f, want g·sech²(β)·norm = %.4f", got, want)
	}
}
