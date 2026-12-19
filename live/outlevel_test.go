package live

import (
	"bytes"
	"io"
	"math"
	"strings"
	"testing"

	"github.com/loxq/audioprofile"
	"github.com/loxq/audioprofile/panel"
)

// toneDB returns seconds of a stereo 1 kHz sine at 44.1 kHz whose peak level is db dBFS: its loudness is db LUFS
// (EBU Tech 3341).
func toneDB(db float64, seconds int) []byte {
	a := 32768 * math.Pow(10, db/20)
	n := seconds * 44100
	b := make([]byte, 0, n*4)
	for i := 0; i < n; i++ {
		v := uint16(int16(math.Round(a * math.Sin(2*math.Pi*1000*float64(i)/44100))))
		b = append(b, byte(v), byte(v>>8), byte(v), byte(v>>8))
	}
	return b
}

// levelOf reads seconds of r and returns their level as the peak level of the equivalent sine (the left channel's RMS
// plus 3.01 dB), which is the loudness for these stereo sines.
func levelOf(t *testing.T, r io.Reader, seconds float64) float64 {
	t.Helper()
	b := make([]byte, int(seconds*44100)*4)
	if _, err := io.ReadFull(r, b); err != nil {
		t.Fatal(err)
	}
	var sumsq float64
	for i := 0; i+3 < len(b); i += 4 {
		v := float64(int16(uint16(b[i]) | uint16(b[i+1])<<8))
		sumsq += v * v
	}
	return 10*math.Log10(sumsq/float64(len(b)/4)/32768/32768) + 3.0103
}

func tailLUFS(t *testing.T, pcm []byte, seconds int) float64 {
	t.Helper()
	m, err := audioprofile.MeasureLoudness(bytes.NewReader(pcm[len(pcm)-seconds*44100*4:]), 44100, 2)
	if err != nil || !m.Valid {
		t.Fatalf("measure: %v (valid %v)", err, m.Valid)
	}
	return m.IntegratedLUFS
}

func TestPipelineOutputLevelErrors(t *testing.T) {
	for name, tc := range map[string]struct {
		lufs, rng float64
		want      string
	}{
		"too loud":      {-3, 0, "output loudness"},
		"positive":      {5, 0, "output loudness"},
		"too quiet":     {-40, 0, "output loudness"},
		"NaN":           {math.NaN(), 0, "output loudness"},
		"range too big": {-16, 30, "output loudness range"},
		"range NaN":     {-16, math.NaN(), "output loudness range"},
	} {
		p := Pipeline{Rate: 44100, Channels: 2, Intensity: 1, Profile: "flat", OutputLUFS: tc.lufs, OutputRangeDB: tc.rng}
		if _, err := p.Build(nil); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", name, err, tc.want)
		}
	}
	for _, ok := range []Pipeline{{OutputLUFS: -16}, {OutputLUFS: -36}, {OutputLUFS: -6, OutputRangeDB: 24}, {OutputLUFS: -16, OutputRangeDB: 3}} {
		ok.Rate, ok.Channels, ok.Intensity = 44100, 2, 1
		if _, err := ok.Build(nil); err != nil {
			t.Errorf("%+v: %v", ok, err)
		}
	}
	// the Tuner refuses them too: they are fixed for its life
	if _, err := NewTuner(nil, Pipeline{Rate: 44100, Channels: 2, Intensity: 1, OutputLUFS: 5}, nil); err == nil || !strings.Contains(err.Error(), "output loudness") {
		t.Errorf("NewTuner with a bad target: %v", err)
	}
}

// Whatever the chain (profile alone, profile and effects, effects alone, nothing, amp), the output reaches the target.
func TestPipelineOutputLevelReachesTheTarget(t *testing.T) {
	const target = -23.0
	in := toneDB(-28, 100) // 5 LU under the target
	for name, p := range map[string]Pipeline{
		"profile":             {Profile: "flat"},
		"profile and effects": {Profile: "flat", FX: []string{"hpf:freq=20"}},
		"effects alone":       {FX: []string{"hpf:freq=20"}},
		"nothing else":        {},
		"amp":                 {Amp: "clean", OutputRangeDB: 12},
	} {
		p.Rate, p.Channels, p.Intensity, p.OutputLUFS = 44100, 2, 1, target
		if p.OutputRangeDB == 0 {
			p.OutputRangeDB = 8
		}
		build, err := p.Build(nil)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		out := run(t, build, in)
		if len(out) != len(in) {
			t.Errorf("%s: %d bytes out for %d in", name, len(out), len(in))
		}
		if got := tailLUFS(t, out, 15); math.Abs(got-target) > 0.5 {
			t.Errorf("%s: %.2f LUFS at the end, target %g", name, got, target)
		}
	}
}

// The panel changes the chain while the regulation runs: the level does not move at the change, the original goes
// back to the source level (no processing), and the return picks up the correction where it was.
func TestTunerKeepsTheRegulation(t *testing.T) {
	const target = -23.0
	st := &audioprofile.LevelState{}
	p := Pipeline{Rate: 44100, Channels: 2, Intensity: 1, Profile: "flat", OutputLUFS: target, OutputRangeDB: 8, LevelState: st}
	tn, sw := newTestTuner(t, nil, p, toneDB(-28, 200))
	levelOf(t, sw, 70)
	before := levelOf(t, sw, 1)
	if math.Abs(before-target) > 0.3 {
		t.Fatalf("%.2f dBFS before any change, target %g", before, target)
	}

	s := tn.State()
	s.Intensity = 0.5 // another chain, built by the Tuner
	if err := tn.Apply(s); err != nil {
		t.Fatal(err)
	}
	if after := levelOf(t, sw, 0.5); math.Abs(after-before) > 0.3 {
		t.Errorf("the level moved from %.2f to %.2f dBFS when the Tuner changed the chain", before, after)
	}

	s.Bypass = true
	if err := tn.Apply(s); err != nil {
		t.Fatal(err)
	}
	levelOf(t, sw, 0.2)
	if orig := levelOf(t, sw, 1); math.Abs(orig-(-28)) > 0.3 {
		t.Errorf("original at %.2f dBFS, want the source level −28 (no regulation on the original)", orig)
	}

	s.Bypass = false
	if err := tn.Apply(s); err != nil {
		t.Fatal(err)
	}
	levelOf(t, sw, 0.2)
	if back := levelOf(t, sw, 0.5); math.Abs(back-target) > 0.5 {
		t.Errorf("back on the processed chain: %.2f dBFS, want about %g at once (the correction was kept)", back, target)
	}
	if c := st.CorrectionDB(); math.Abs(c-5) > 0.5 {
		t.Errorf("state: correction %+.2f dB, want about +5", c)
	}
}

func TestTunerExportMentionsTheRegulation(t *testing.T) {
	p := Pipeline{Rate: 44100, Channels: 2, Intensity: 1, Profile: "rock", OutputLUFS: -16, OutputRangeDB: 8}
	tn, _ := newTestTuner(t, nil, p, toneDB(-20, 1))
	out, err := tn.Export()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "-out-lufs -16 -out-range 8") {
		t.Errorf("export without the regulation:\n%s", out)
	}
	p.OutputLUFS, p.OutputRangeDB = 0, 0
	tn, _ = newTestTuner(t, nil, p, toneDB(-20, 1))
	if out, _ := tn.Export(); strings.Contains(out, "-out-") {
		t.Errorf("export mentions a regulation that is not on:\n%s", out)
	}
}

// The page switches the regulation on and off: the target and the range travel in the state, the loop reaches the target,
// the measurements say what it is doing, and switching it off and on again starts from nothing.
func TestTunerPanelDrivesTheRegulation(t *testing.T) {
	tuner, out := meteredTuner(t, Pipeline{Profile: "flat"}, toneDB(-28, 300))
	levelOf(t, out, 5)
	if f, _ := tuner.Meters(); f.Regulation != nil {
		t.Fatalf("no regulation requested, the frame says %+v", f.Regulation)
	}

	s := tuner.State()
	s.OutputLUFS, s.OutputRange = -23, 8
	if err := tuner.Apply(s); err != nil {
		t.Fatal(err)
	}
	if got := tuner.State(); got.OutputLUFS != -23 || got.OutputRange != 8 {
		t.Errorf("state: %+v", got)
	}
	levelOf(t, out, 60)
	if got := levelOf(t, out, 1); math.Abs(got-(-23)) > 0.3 {
		t.Errorf("%.2f dBFS after 60 s, target −23", got)
	}
	f, ok := tuner.Meters()
	if !ok || f.Regulation == nil {
		t.Fatalf("no regulation in the frame: %+v", f)
	}
	if r := f.Regulation; math.Abs(r.CorrectionDB-5) > 0.4 || r.RangeDB != 8 {
		t.Errorf("regulation %+v, want a correction of about +5 dB within ±8", r)
	}

	// the original is not regulated, and the frame says so
	s.Bypass = true
	if err := tuner.Apply(s); err != nil {
		t.Fatal(err)
	}
	if f, _ := tuner.Meters(); f.Regulation != nil {
		t.Errorf("original: the frame must not show a regulation: %+v", f.Regulation)
	}
	s.Bypass = false

	// off, then on again: the correction of the previous run does not come back
	s.OutputLUFS = 0
	if err := tuner.Apply(s); err != nil {
		t.Fatal(err)
	}
	s.OutputLUFS = -23
	if err := tuner.Apply(s); err != nil {
		t.Fatal(err)
	}
	if c := tuner.pl.LevelState.CorrectionDB(); c != 0 {
		t.Errorf("correction %+.2f dB right after switching on again, want 0", c)
	}
}

func TestTunerRefusesABadRegulation(t *testing.T) {
	tuner, _ := newTestTuner(t, nil, Pipeline{Profile: "flat"}, toneDB(-28, 2))
	before := tuner.State()
	for name, mod := range map[string]func(*panel.State){
		"too loud":       func(s *panel.State) { s.OutputLUFS = 5 },
		"too quiet":      func(s *panel.State) { s.OutputLUFS = -50 },
		"range too wide": func(s *panel.State) { s.OutputLUFS, s.OutputRange = -16, 30 },
	} {
		s := before
		mod(&s)
		if err := tuner.Apply(s); err == nil || !strings.Contains(err.Error(), "output loudness") {
			t.Errorf("%s: %v", name, err)
		}
	}
	if got := tuner.State(); got.OutputLUFS != before.OutputLUFS {
		t.Errorf("a refused state must change nothing: %+v", got)
	}
}

// The schema offers targets and ranges, all of which the server accepts.
func TestTunerSchemaOffersValidTargets(t *testing.T) {
	tuner, _ := newTestTuner(t, nil, Pipeline{Profile: "flat"}, toneDB(-28, 2))
	sc := tuner.Schema()
	if len(sc.OutputLevels) == 0 || len(sc.OutputRanges) == 0 {
		t.Fatalf("schema: %v %v", sc.OutputLevels, sc.OutputRanges)
	}
	for _, l := range sc.OutputLevels {
		if err := checkOutputLevel(l, 0); err != nil {
			t.Errorf("proposed target %g: %v", l, err)
		}
	}
	for _, r := range sc.OutputRanges {
		if err := checkOutputLevel(-16, r); err != nil {
			t.Errorf("proposed range %g: %v", r, err)
		}
	}
}
