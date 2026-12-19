package live

import (
	"bytes"
	"io"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/loxq/audioprofile"
	"github.com/loxq/audioprofile/config"
)

func run(t *testing.T, build func(io.Reader) io.Reader, in []byte) []byte {
	t.Helper()
	out, err := io.ReadAll(build(bytes.NewReader(in)))
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestPipelineBuild(t *testing.T) {
	in := pcm(100, 20000, 2)
	base := Pipeline{Rate: 44100, Channels: 2, Intensity: 1}

	// nothing requested: the stream passes as is, with or without a configuration
	build, err := base.Build(nil)
	if err != nil || !bytes.Equal(run(t, build, in), in) {
		t.Errorf("empty chain: %v", err)
	}

	// predefined profile = ApplyProfile; amp = TubeAmp; effect = fx
	p := base
	p.Profile = "rock"
	build, err = p.Build(nil)
	if err != nil {
		t.Fatal(err)
	}
	want, _ := io.ReadAll(audioprofile.ApplyProfile(bytes.NewReader(in), 44100, 2, audioprofile.Rock, 1))
	if got := run(t, build, in); !bytes.Equal(got, want) {
		t.Error("the rock profile must give the same stream as ApplyProfile")
	}
	p = base
	p.Amp, p.Profile = "crunch", "rock" // the amp takes precedence
	build, err = p.Build(nil)
	if err != nil {
		t.Fatal(err)
	}
	want, _ = io.ReadAll(audioprofile.TubeAmp(bytes.NewReader(in), 44100, 2, audioprofile.AmpCrunch.Settings()))
	if got := run(t, build, in); !bytes.Equal(got, want) {
		t.Error("the crunch amp must give the same stream as TubeAmp")
	}
	p.Cabinet = true
	cab, _ := p.Build(nil)
	if bytes.Equal(run(t, cab, in), want) {
		t.Error("Cabinet must enable the cabinet")
	}

	// the settings of the file apply
	cfg, err := config.Parse(strings.NewReader("profiles:\n  tuned:\n    bands:\n      - {type: gain, gain: -12}\n"))
	if err != nil {
		t.Fatal(err)
	}
	p = base
	p.Profile = "tuned"
	build, err = p.Build(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if a := amplitude(run(t, build, in), 5000, 20000); math.Abs(a-2000) > 150 {
		t.Errorf("amplitude %g with the file's gain, want ~2000", a)
	}

	// the effects come after, with the defaults of the file
	cfg, _ = config.Parse(strings.NewReader("fx:\n  lpf: {freq: 500}\n"))
	p = base
	p.FX = []string{"lpf"}
	build, err = p.Build(cfg)
	if err != nil {
		t.Fatal(err)
	}
	direct := Pipeline{Rate: 44100, Channels: 2, Intensity: 1, FX: []string{"lpf:freq=500"}}
	build2, _ := direct.Build(nil)
	if !bytes.Equal(run(t, build, in), run(t, build2, in)) {
		t.Error("a default from the file must equal the written parameter")
	}
}

func TestPipelineBuildErrors(t *testing.T) {
	base := Pipeline{Rate: 44100, Channels: 2, Intensity: 1}
	for name, tc := range map[string]struct {
		p    Pipeline
		yml  string
		want string
	}{
		"unknown profile":     {Pipeline{Profile: "nope"}, "", `unknown profile "nope"`},
		"unknown amp":         {Pipeline{Amp: "nope"}, "", `unknown amp "nope"`},
		"unknown effect":      {Pipeline{FX: []string{"wah"}}, "", `unknown effect "wah"`},
		"required param":      {Pipeline{FX: []string{"hpf"}}, "", `"freq" is required`},
		"param out of bounds": {Pipeline{FX: []string{"reverb:room=3"}}, "", "room must be in"},
		"invalid file":        {Pipeline{Profile: "rock"}, "profiles:\n  rock:\n    compression: {ratio: 500}\n", "ratio"},
	} {
		tc.p.Rate, tc.p.Channels, tc.p.Intensity = base.Rate, base.Channels, base.Intensity
		cfg, err := config.Parse(strings.NewReader(tc.yml))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tc.p.Build(cfg); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", name, err, tc.want)
		}
	}
}

// Watch reloads the file into the Switcher's chain, reports what is invalid and stops cleanly.
func TestWatch(t *testing.T) {
	if _, err := Watch("/nowhere/file.yaml", nil, Pipeline{}, WatchOptions{}); err == nil {
		t.Error("a missing file must be an error")
	}
	path := writeCfg(t, "profiles:\n  tuned:\n    bands:\n      - {type: gain, gain: -12}\n")
	pl := Pipeline{Profile: "tuned", Rate: 44100, Channels: 2, Intensity: 1}
	cfg, _ := config.Load(path)
	build, err := pl.Build(cfg)
	if err != nil {
		t.Fatal(err)
	}
	const frames = 4 * 44100
	in := pcm(100, frames, 2)
	pr, pw := io.Pipe()
	sw := audioprofile.NewSwitcher(pr, 44100, 2, build)

	var logs syncLog
	stop, err := Watch(path, sw, pl, WatchOptions{Interval: 5 * time.Millisecond, Logf: logs.logf})
	if err != nil {
		t.Fatal(err)
	}
	defer stop()

	go func() { // first half, then wait for the reload, then the rest
		pw.Write(in[:2*44100*4])
		waitForT(logs.has, "reloaded")
		pw.Write(in[2*44100*4:])
		pw.Close()
	}()
	head := make([]byte, 44100*4)
	if _, err := io.ReadFull(sw, head); err != nil {
		t.Fatal(err)
	}
	rewrite(t, path, "profiles:\n  tuned:\n    bands:\n      - {type: gain, gain: -3}\n")
	waitFor(t, "reload", func() bool { return logs.has("reloaded") })
	rest, err := io.ReadAll(sw)
	if err != nil {
		t.Fatal(err)
	}
	out := append(head, rest...)
	if len(out) != len(in) {
		t.Fatalf("%d bytes, want %d", len(out), len(in))
	}
	if a := amplitude(out, 10000, 40000); math.Abs(a-2000) > 150 {
		t.Errorf("before: amplitude %g, want ~2000 (−12 dB)", a)
	}
	if a := amplitude(out, 3*44100, frames); math.Abs(a-5660) > 300 {
		t.Errorf("after: amplitude %g, want ~5660 (−3 dB)", a)
	}
	stop()
	stop() // no effect
	n := logs.count()
	rewrite(t, path, "profiles: [\n")
	time.Sleep(60 * time.Millisecond)
	if logs.count() != n {
		t.Error("after stop, Logf must no longer be called")
	}
}
