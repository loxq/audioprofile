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

// burst renvoie frames trames stéréo : un sinus faible avec des salves d'amplitude amp, de quoi faire travailler les
// compresseurs puis surprendre leur attaque.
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

// maxSample renvoie la plus grande valeur absolue d'un flux s16le.
func maxSample(b []byte) float64 {
	peak := 0.0
	for i := 0; i+1 < len(b); i += 2 {
		peak = math.Max(peak, math.Abs(float64(int16(binary.LittleEndian.Uint16(b[i:])))))
	}
	return peak
}

// limitAt est la plus grande valeur d'échantillon permise par un plafond de db dBFS (au demi-pas d'arrondi près).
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
		"profil radio":            {Profile: "radio-hits"},
		"profil radio avec Level": {Profile: "radio-hits", Level: -11},
		"profil sans limiteur":    {Profile: "rock"},
		"sans limiteur, Level":    {Profile: "rock", Level: -11},
		"ampli":                   {Amp: "lead"},
		"effet après limiteur":    {Profile: "radio-hits", FX: []string{"delay:time=250,feedback=0.6,mix=1"}},
		"aucun traitement":        {},
	} {
		free := run(t, build(t, p, nil), in)
		if maxSample(free) <= limitAt(-12) {
			t.Fatalf("%s : le signal d'essai ne dépasse pas -12 dBFS, le cas ne prouve rien (%g)", name, maxSample(free))
		}
		p.Ceiling = -12
		out := run(t, build(t, p, nil), in)
		if len(out) != len(in) || maxSample(out) > limitAt(-12) {
			t.Errorf("%s : %d octets (attendu %d), crête %g > %g", name, len(out), len(in), maxSample(out), limitAt(-12))
		}
	}
}

// Sous le plafond, rien ne change : ni le gain automatique d'un profil sans limiteur, ni le signal.
func TestPipelineCeilingLeavesQuietSignalUntouched(t *testing.T) {
	in := burst(44100, 3000)
	for _, profile := range []string{"rock", "pop", "radio-hits"} {
		free := run(t, build(t, Pipeline{Profile: profile}, nil), in)
		capped := run(t, build(t, Pipeline{Profile: profile, Ceiling: -0.1}, nil), in)
		if maxSample(free) > limitAt(-1) || !bytes.Equal(free, capped) {
			t.Errorf("%s : crête %g, sortie identique : %v", profile, maxSample(free), bytes.Equal(free, capped))
		}
	}
	quietRock := run(t, build(t, Pipeline{Profile: "rock"}, nil), in)
	if !bytes.Equal(quietRock, run(t, build(t, Pipeline{Profile: "rock", Ceiling: -3}, nil), in)) {
		t.Error("rock : un plafond non atteint a changé la sortie (gain automatique perdu ?)")
	}
}

// Sur un profil à limiteur sans effets, le plafond vaut un limiteur de profil abaissé (ce que mesure docs/cretes-mp3.md).
// Le second limiteur ne peut retoucher que l'arrondi.
func TestPipelineCeilingLowersTheProfileLimiter(t *testing.T) {
	in := burst(44100, 32000)
	s := audioprofile.RadioHits.Settings()
	s.Limiter.CeilingDB = -3
	want, _ := io.ReadAll(audioprofile.ApplyProfileSettings(bytes.NewReader(in), 44100, 2, s, 1))
	got := run(t, build(t, Pipeline{Profile: "radio-hits", Ceiling: -3}, nil), in)
	if len(got) != len(want) {
		t.Fatalf("%d octets, attendu %d", len(got), len(want))
	}
	for i := 0; i+1 < len(got); i += 2 {
		if d := int(int16(binary.LittleEndian.Uint16(got[i:]))) - int(int16(binary.LittleEndian.Uint16(want[i:]))); d < -1 || d > 1 {
			t.Fatalf("échantillon %d : écart de %d", i/2, d)
		}
	}
}

// Le plafond ne relève rien et ne touche pas à la configuration chargée.
func TestPipelineCeilingOnlyLowers(t *testing.T) {
	cfg, err := config.Parse(strings.NewReader("profiles:\n  radio-hits:\n    limiter: {ceiling: -4}\n"))
	if err != nil {
		t.Fatal(err)
	}
	in := burst(44100, 32000)
	for _, ceiling := range []float64{-2, -6} {
		out := run(t, build(t, Pipeline{Profile: "radio-hits", Ceiling: ceiling}, cfg), in)
		if want := limitAt(math.Min(-4, ceiling)); maxSample(out) > want {
			t.Errorf("plafond %g : crête %g > %g", ceiling, maxSample(out), want)
		}
		if ps, _ := cfg.Profile("radio-hits"); ps.Limiter.CeilingDB != -4 {
			t.Fatalf("plafond %g : la configuration a été modifiée (%g)", ceiling, ps.Limiter.CeilingDB)
		}
	}
}

func TestPipelineCeilingBounds(t *testing.T) {
	for _, bad := range []float64{1, -41, math.NaN(), math.Inf(-1), math.Inf(1)} {
		p := Pipeline{Profile: "rock", Intensity: 1, Rate: 44100, Channels: 2, Ceiling: bad}
		if _, err := p.Build(nil); err == nil || !strings.Contains(err.Error(), "plafond de sortie") {
			t.Errorf("%g : %v", bad, err)
		}
	}
}

// Le panneau garde le plafond d'un réglage à l'autre et l'exporte ; l'original (A/B) n'est pas plafonné.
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
		t.Errorf("après changement de profil : crête %g > %g", maxSample(out), limitAt(-6))
	}
	if exp, err := tuner.Export(); err != nil || !strings.Contains(exp, "-ceiling -6") {
		t.Errorf("export : %v\n%s", err, exp)
	}
	st.Bypass = true
	process, _, err := tuner.resolve(st)
	if err != nil || !bytes.Equal(run(t, process, in), in) {
		t.Errorf("l'original doit rester intact : %v", err)
	}
}
