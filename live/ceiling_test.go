package live

import (
	"bytes"
	"encoding/binary"
	"io"
	"math"
	"strings"
	"testing"

	"github.com/loxq/audioprofile"
	"github.com/loxq/audioprofile/config"
	"github.com/loxq/audioprofile/panel"
)

// burst returns frames stereo frames: a weak sine with bursts of amplitude amp, enough to make the
// compressors work and then surprise their attack.
func burst(frames int, amp float64) []byte {
	buf := new(bytes.Buffer)
	for i := 0; i < frames; i++ {
		a := amp / 8
		if i%11025 < 2205 {
			a = amp
		}
		v := int16(a * math.Sin(2*math.Pi*220*float64(i)/44100))
		binary.Write(buf, binary.LittleEndian, [2]int16{v, v})
	}
	return buf.Bytes()
}

// maxSample returns the largest absolute value of an s16le stream.
func maxSample(b []byte) float64 {
	peak := 0.0
	for i := 0; i+1 < len(b); i += 2 {
		peak = math.Max(peak, math.Abs(float64(int16(binary.LittleEndian.Uint16(b[i:])))))
	}
	return peak
}

// limitAt is the largest sample value allowed by a ceiling of db dBFS (to within half a rounding step).
func limitAt(db float64) float64 { return 32768*math.Pow(10, db/20) + 0.5 }

func build(t *testing.T, p Pipeline, cfg *config.Config) func(io.Reader) io.Reader {
	t.Helper()
	p.Rate, p.Channels, p.Intensity = 44100, 2, 1
	b, err := p.Build(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestPipelineCeiling(t *testing.T) {
	in := burst(44100, 32000)
	for name, p := range map[string]Pipeline{
		"radio profile":            {Profile: "radio-hits"},
		"radio profile with Level": {Profile: "radio-hits", Level: -11},
		"profile without limiter":  {Profile: "rock"},
		"without limiter, Level":   {Profile: "rock", Level: -11},
		"ampli":                    {Amp: "lead"},
		"effect after limiter":     {Profile: "radio-hits", FX: []string{"delay:time=250,feedback=0.6,mix=1"}},
		"no processing":            {},
	} {
		free := run(t, build(t, p, nil), in)
		if maxSample(free) <= limitAt(-12) {
			t.Fatalf("%s: the test signal does not exceed -12 dBFS, the case proves nothing (%g)", name, maxSample(free))
		}
		p.Ceiling = -12
		out := run(t, build(t, p, nil), in)
		if len(out) != len(in) || maxSample(out) > limitAt(-12) {
			t.Errorf("%s: %d bytes (want %d), peak %g > %g", name, len(out), len(in), maxSample(out), limitAt(-12))
		}
	}
}

// Under the ceiling, nothing changes: neither the automatic gain of a profile without a limiter, nor the signal.
func TestPipelineCeilingLeavesQuietSignalUntouched(t *testing.T) {
	in := burst(44100, 3000)
	for _, profile := range []string{"rock", "pop", "radio-hits"} {
		free := run(t, build(t, Pipeline{Profile: profile}, nil), in)
		capped := run(t, build(t, Pipeline{Profile: profile, Ceiling: -0.1}, nil), in)
		if maxSample(free) > limitAt(-1) || !bytes.Equal(free, capped) {
			t.Errorf("%s: peak %g, identical output: %v", profile, maxSample(free), bytes.Equal(free, capped))
		}
	}
	quietRock := run(t, build(t, Pipeline{Profile: "rock"}, nil), in)
	if !bytes.Equal(quietRock, run(t, build(t, Pipeline{Profile: "rock", Ceiling: -3}, nil), in)) {
		t.Error("rock: a ceiling that is not reached changed the output (automatic gain lost?)")
	}
}

// On a profile with a limiter and no effects, the ceiling is worth a lowered profile limiter (what docs/mp3-peaks.md measures).
// The second limiter can only touch up the rounding.
func TestPipelineCeilingLowersTheProfileLimiter(t *testing.T) {
	in := burst(44100, 32000)
	s := audioprofile.RadioHits.Settings()
	s.Limiter.CeilingDB = -3
	want, _ := io.ReadAll(audioprofile.ApplyProfileSettings(bytes.NewReader(in), 44100, 2, s, 1))
	got := run(t, build(t, Pipeline{Profile: "radio-hits", Ceiling: -3}, nil), in)
	if len(got) != len(want) {
		t.Fatalf("%d bytes, want %d", len(got), len(want))
	}
	for i := 0; i+1 < len(got); i += 2 {
		if d := int(int16(binary.LittleEndian.Uint16(got[i:]))) - int(int16(binary.LittleEndian.Uint16(want[i:]))); d < -1 || d > 1 {
			t.Fatalf("sample %d: gap of %d", i/2, d)
		}
	}
}

// The ceiling raises nothing and does not touch the loaded configuration.
func TestPipelineCeilingOnlyLowers(t *testing.T) {
	cfg, err := config.Parse(strings.NewReader("profiles:\n  radio-hits:\n    limiter: {ceiling: -4}\n"))
	if err != nil {
		t.Fatal(err)
	}
	in := burst(44100, 32000)
	for _, ceiling := range []float64{-2, -6} {
		out := run(t, build(t, Pipeline{Profile: "radio-hits", Ceiling: ceiling}, cfg), in)
		if want := limitAt(math.Min(-4, ceiling)); maxSample(out) > want {
			t.Errorf("ceiling %g: peak %g > %g", ceiling, maxSample(out), want)
		}
		if ps, _ := cfg.Profile("radio-hits"); ps.Limiter.CeilingDB != -4 {
			t.Fatalf("ceiling %g: the configuration was modified (%g)", ceiling, ps.Limiter.CeilingDB)
		}
	}
}

func TestPipelineCeilingBounds(t *testing.T) {
	for _, bad := range []float64{1, -41, math.NaN(), math.Inf(-1), math.Inf(1)} {
		p := Pipeline{Profile: "rock", Intensity: 1, Rate: 44100, Channels: 2, Ceiling: bad}
		if _, err := p.Build(nil); err == nil || !strings.Contains(err.Error(), "output ceiling") {
			t.Errorf("%g: %v", bad, err)
		}
	}
}

// The panel keeps the ceiling from one setting to the next and exports it; the original (A/B) is not capped.
func TestTunerCeiling(t *testing.T) {
	in := burst(44100, 32000)
	tuner, sw := newTestTuner(t, nil, Pipeline{Profile: "radio-hits", Rate: 44100, Channels: 2, Intensity: 1, Ceiling: -6}, in)
	st := tuner.State()
	preset, _, err := tuner.Preset(panel.KindProfile, "rock")
	if err != nil {
		t.Fatal(err)
	}
	st.Name, st.Profile = "rock", preset
	if err := tuner.Apply(st); err != nil {
		t.Fatal(err)
	}
	out, _ := io.ReadAll(sw)
	if maxSample(out) > limitAt(-6) {
		t.Errorf("after profile change: peak %g > %g", maxSample(out), limitAt(-6))
	}
	if exp, err := tuner.Export(); err != nil || !strings.Contains(exp, "-ceiling -6") {
		t.Errorf("export: %v\n%s", err, exp)
	}
	st.Bypass = true
	process, _, err := tuner.resolve(st)
	if err != nil {
		t.Fatal(err)
	}
	if got := maxSample(run(t, process, in)); got > limitAt(-6) {
		t.Errorf("the original (bypass) must keep the ceiling: peak %g > %g", got, limitAt(-6))
	}
}

// A ceiling out of bounds is refused once, by NewTuner, rather than on every Apply.
func TestNewTunerRefusesBadCeiling(t *testing.T) {
	for _, c := range []float64{3, -80, math.NaN()} {
		if _, err := NewTuner(nil, Pipeline{Rate: 44100, Channels: 2, Intensity: 1, Ceiling: c}, audioprofile.NewSwitcher(bytes.NewReader(nil), 44100, 2, func(r io.Reader) io.Reader { return r })); err == nil {
			t.Errorf("ceiling %g accepted", c)
		}
	}
}
