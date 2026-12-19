package live

import (
	"bytes"
	"io"
	"math"
	"testing"

	"github.com/loxq/audioprofile"
	"github.com/loxq/audioprofile/panel"
)

// meteredTuner sets up a chain measured before and after, as a program that plugs in the panel does: a Meter on
// the source, a Meter on the processed stream, and the Tuner that knows them.
func meteredTuner(t *testing.T, pl Pipeline, in []byte) (*Tuner, io.Reader) {
	t.Helper()
	pl.Rate, pl.Channels, pl.Intensity = 44100, 2, 1
	build, err := pl.Build(nil)
	if err != nil {
		t.Fatal(err)
	}
	meterIn, meterOut := audioprofile.NewMeter(44100, 2), audioprofile.NewMeter(44100, 2)
	sw := audioprofile.NewSwitcher(meterIn.Wrap(bytes.NewReader(in)), 44100, 2, build)
	tuner, err := NewTuner(nil, pl, sw)
	if err != nil {
		t.Fatal(err)
	}
	tuner.SetMeters(meterIn, meterOut)
	return tuner, meterOut.Wrap(sw)
}

func TestTunerWithoutMetersDoesNotMeasure(t *testing.T) {
	p, _ := newTestTuner(t, nil, Pipeline{}, pcm(100, 1000, 2))
	if _, ok := p.Meters(); ok {
		t.Error("without SetMeters, Meters must return ok = false")
	}
	if f := p.Schema().MeterFreqs; len(f) != 0 {
		t.Errorf("without measurement, the schema must not announce bands: %v", f)
	}
}

// The Tuner measures the input and the output; a setting made by the panel can be read in the gap between the two.
func TestTunerMetersShowWhatTheChainDoes(t *testing.T) {
	in := pcm(1000, 3*44100, 2) // sine of amplitude 8000
	tuner, out := meteredTuner(t, Pipeline{}, in)

	if f := tuner.Schema().MeterFreqs; len(f) != 64 {
		t.Fatalf("bands announced: %d", len(f))
	}
	head := make([]byte, 4*44100)
	if _, err := io.ReadFull(out, head); err != nil {
		t.Fatal(err)
	}
	f, ok := tuner.Meters()
	if !ok {
		t.Fatal("no measurement")
	}
	want := 20 * math.Log10(8000.0/32768)
	for side, s := range map[string]panel.MeterSide{"input": f.In, "output": f.Out} {
		if math.Abs(s.PeakDB[0]-want) > 0.1 || len(s.PeakDB) != 2 || len(s.Spectrum) != 64 {
			t.Errorf("%s: peak %v, want %.2f; %d bands", side, s.PeakDB, want, len(s.Spectrum))
		}
	}
	if len(f.Curve) != 0 {
		t.Errorf("without processing, no curve: %v", f.Curve)
	}

	// a −12 dB gain set from the panel: the output drops by 12 dB, the input does not move
	st := tuner.State()
	st.Kind, st.Name, st.Profile = panel.KindProfile, "tuned", &panel.Profile{Bands: []panel.Band{{Type: "gain", Gain: -12}}}
	if err := tuner.Apply(st); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(out, head[:2*44100]); err != nil {
		t.Fatal(err)
	}
	f, _ = tuner.Meters()
	if d := f.Out.PeakDB[0] - f.In.PeakDB[0]; math.Abs(d+12) > 0.5 {
		t.Errorf("output − input gap: %.2f dB, want −12", d)
	}
	if len(f.Curve) != 64 {
		t.Fatalf("curve: %d points", len(f.Curve))
	}
	for i, g := range f.Curve {
		if math.Abs(g+12) > 0.01 { // a global gain: flat at −12 dB
			t.Errorf("curve[%d] = %.3f dB, want −12", i, g)
			break
		}
	}
}

// The curve is that of the equalizer of the profile in force, at the intensity in force; nothing for an amp, the original or
// a chain without a profile.
func TestTunerMeterCurve(t *testing.T) {
	tuner, _ := meteredTuner(t, Pipeline{Profile: "rock"}, pcm(200, 4410, 2))
	freqs := tuner.Schema().MeterFreqs
	f, _ := tuner.Meters()
	ps, _ := tuner.cfg.Profile("rock")
	want := ps.EQResponse(44100, 1, freqs)
	if len(f.Curve) != len(want) {
		t.Fatalf("curve: %d points, want %d", len(f.Curve), len(want))
	}
	maxG := math.Inf(-1)
	for i := range want {
		if math.Abs(f.Curve[i]-want[i]) > 1e-9 {
			t.Fatalf("curve[%d] = %g, want %g", i, f.Curve[i], want[i])
		}
		maxG = math.Max(maxG, f.Curve[i])
	}
	if maxG > 0.05 || maxG < -0.5 { // the automatic gain brings the peak back to 0 dB
		t.Errorf("peak of the rock curve: %.2f dB", maxG)
	}
	// the intensity changes the curve
	st := tuner.State()
	st.Intensity = 0.5
	if err := tuner.Apply(st); err != nil {
		t.Fatal(err)
	}
	half, _ := tuner.Meters()
	if want := ps.EQResponse(44100, 0.5, freqs); math.Abs(half.Curve[10]-want[10]) > 1e-9 || half.Curve[10] == f.Curve[10] {
		t.Errorf("intensity 0.5: %g, want %g (and different from %g)", half.Curve[10], want[10], f.Curve[10])
	}
	// the original (A/B) and the amp: no curve
	st = tuner.State()
	st.Bypass = true
	tuner.Apply(st)
	if f, _ = tuner.Meters(); len(f.Curve) != 0 {
		t.Errorf("original: %v", f.Curve)
	}
	_, pa, _ := tuner.Preset(panel.KindAmp, "clean")
	st = tuner.State()
	st.Bypass, st.Kind, st.Name, st.Profile, st.Amp = false, panel.KindAmp, "clean", nil, pa
	if err := tuner.Apply(st); err != nil {
		t.Fatal(err)
	}
	if f, _ = tuner.Meters(); len(f.Curve) != 0 {
		t.Errorf("ampli: %v", f.Curve)
	}
}
