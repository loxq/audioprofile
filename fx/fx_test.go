package fx

import (
	"bytes"
	"io"
	"math"
	"strings"
	"testing"
)

func TestBoundsCoverEveryParam(t *testing.T) {
	for _, d := range Defs() {
		for _, p := range d.Params {
			b, ok := fxBounds[d.Name][p.Key]
			if !ok {
				t.Errorf("%s.%s: bounds missing from fxBounds", d.Name, p.Key)
				continue
			}
			if !(p.Min < p.Max) || (p.Log && p.Min <= 0) {
				t.Errorf("%s.%s: inconsistent range [%g, %g]", d.Name, p.Key, p.Min, p.Max)
			}
			if p.Min != b.lo || p.Max != b.hi {
				t.Errorf("%s.%s: range not applied", d.Name, p.Key)
			}
			if !p.Required && (p.Default < p.Min || p.Default > p.Max) {
				t.Errorf("%s.%s: default %g outside the range [%g, %g]", d.Name, p.Key, p.Default, p.Min, p.Max)
			}
		}
		if len(fxBounds[d.Name]) != len(d.Params) {
			t.Errorf("%s: fxBounds has parameters that do not exist", d.Name)
		}
	}
	for name := range fxBounds {
		if Lookup(name) == nil {
			t.Errorf("fxBounds: unknown effect %q", name)
		}
	}
	if p := Lookup("delay").Params[4]; !p.Bool || p.Key != "pingpong" {
		t.Errorf("pingpong must be a boolean: %+v", p)
	}
	if p := Lookup("hpf").Params[1]; !p.Int || p.Unit != "" {
		t.Errorf("order must be an integer: %+v", p)
	}
	if p := Lookup("hpf").Params[0]; !p.Log || p.Unit != "Hz" {
		t.Errorf("freq must be logarithmic in Hz: %+v", p)
	}
}

// The ends of each range are accepted by the effect's validation (the other parameters at their default),
// except for dependencies between parameters that a slider alone cannot respect.
func TestRangeEndsAreValid(t *testing.T) {
	skip := map[string]bool{"chorus.depth": true, "flanger.depth": true, "chorus.delay": true, "flanger.delay": true,
		"lofi.lowcut": true, "lofi.highcut": true, "lofi.samplerate": true}
	for _, d := range Defs() {
		if d.check == nil {
			continue
		}
		for _, f := range d.Params {
			if skip[d.Name+"."+f.Key] {
				continue
			}
			for _, v := range []float64{f.Min, f.Max, f.Default} {
				vals := map[string]float64{}
				for _, p := range d.Params {
					vals[p.Key] = p.Default
					if p.Required {
						vals[p.Key] = 1000
					}
				}
				vals[f.Key] = v
				if f.Required && v == f.Default {
					continue
				}
				if err := d.check(vals, 44100, 2); err != nil {
					t.Errorf("%s.%s = %g: %v", d.Name, f.Key, v, err)
				}
			}
		}
	}
}

func TestLookupAndNames(t *testing.T) {
	if Lookup("  Reverb ") == nil || Lookup("reverbe") != nil || Lookup("") != nil {
		t.Error("Lookup: case and spaces ignored, unknown = nil")
	}
	names := Names()
	if len(names) != len(Defs()) || names[0] != "hpf" {
		t.Errorf("Names: %v", names)
	}
	seen := map[string]bool{}
	for _, n := range names {
		if seen[n] {
			t.Errorf("duplicate effect %q", n)
		}
		seen[n] = true
	}
	l := Listing()
	for _, want := range []string{"hpf", "reverb", "transient", "required", "default 2"} {
		if !strings.Contains(l, want) {
			t.Errorf("Listing: %q missing", want)
		}
	}
}

func TestParse(t *testing.T) {
	e, err := Parse(" Delay : Time=120 , feedback=0.2 ", nil)
	if err != nil {
		t.Fatal(err)
	}
	if e.Def.Name != "delay" || e.Vals["time"] != 120 || e.Vals["feedback"] != 0.2 || e.Vals["mix"] != 0.3 || len(e.Vals) != 5 || e.Spec != "Delay : Time=120 , feedback=0.2" {
		t.Errorf("Parse: %+v", e)
	}
	if e, err := Parse("delay:", nil); err != nil || e.Vals["time"] != 350 {
		t.Errorf("colon without parameter: %v %+v", err, e)
	}
	for spec, want := range map[string]string{
		"":                      "unknown effect",
		"wah":                   `unknown effect "wah"`,
		"hpf":                   `parameter "freq" is required`,
		"hpf:order=2":           `parameter "freq" is required`,
		"hpf:freq=100,cutoff=3": `unknown parameter "cutoff"`,
		"hpf:freq=100,freq=200": "given twice",
		"hpf:freq":              "key=value",
		"hpf:freq=beaucoup":     "not a finite number",
		"hpf:freq=NaN":          "not a finite number",
		"hpf:freq=+Inf":         "not a finite number",
	} {
		if _, err := Parse(spec, nil); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("Parse(%q): %v, want %q", spec, err, want)
		}
	}
}

func TestNewAndDefaults(t *testing.T) {
	defaults := map[string]map[string]float64{"delay": {"time": 500, "pingpong": 1}, "hpf": {"freq": 80}}
	e, err := New("delay", map[string]float64{"feedback": 0.1}, defaults)
	if err != nil || e.Vals["time"] != 500 || e.Vals["pingpong"] != 1 || e.Vals["feedback"] != 0.1 || e.Vals["mix"] != 0.3 {
		t.Errorf("New with defaults: %v %+v", err, e)
	}
	if e, _ = New("delay", map[string]float64{"time": 100}, defaults); e.Vals["time"] != 100 {
		t.Error("a given value takes precedence over the defaults")
	}
	if e, err = New("hpf", nil, defaults); err != nil || e.Vals["freq"] != 80 {
		t.Errorf("a default makes a required parameter optional: %v %+v", err, e)
	}
	if _, err = New("hpf", nil, nil); err == nil {
		t.Error("without a default, freq stays required")
	}
	if _, err = New("hpf", map[string]float64{"freq": math.NaN()}, nil); err == nil {
		t.Error("NaN must be refused")
	}
	if _, err = New("hpf", map[string]float64{"freq": 100, "bogus": 1}, nil); err == nil || !strings.Contains(err.Error(), "bogus") {
		t.Errorf("unknown parameter: %v", err)
	}
	if _, err = New("nope", nil, nil); err == nil {
		t.Error("unknown effect")
	}
}

func TestValidateAndApply(t *testing.T) {
	e, _ := Parse("reverb:room=1.5", nil)
	if err := e.Validate(44100, 2); err == nil || !strings.Contains(err.Error(), "room must be in [0, 1]") || !strings.HasPrefix(err.Error(), "fx reverb: ") {
		t.Errorf("Validate: %v", err)
	}
	e, _ = Parse("hpf:freq=30000", nil)
	if err := e.Validate(44100, 2); err == nil {
		t.Error("freq beyond Nyquist")
	}
	if err := e.Validate(96000, 2); err != nil {
		t.Errorf("valid freq at 96 kHz: %v", err)
	}
	// each effect, with its defaults, validates and applies without changing the stream length
	in := make([]byte, 4*3000)
	for i := range in {
		in[i] = byte(i * 7)
	}
	for _, d := range Defs() {
		vals := map[string]float64{}
		for _, p := range d.Params {
			if p.Required {
				vals[p.Key] = 1000
			}
		}
		e, err := New(d.Name, vals, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := e.Validate(44100, 2); err != nil {
			t.Errorf("%s with its defaults: %v", d.Name, err)
			continue
		}
		out, err := io.ReadAll(e.Apply(bytes.NewReader(in), 44100, 2))
		if err != nil || len(out) != len(in) {
			t.Errorf("%s: %d bytes, want %d (%v)", d.Name, len(out), len(in), err)
		}
	}
}
