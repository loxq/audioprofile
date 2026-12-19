package config

import (
	"bytes"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/loxq/audioprofile"
	"github.com/loxq/audioprofile/fx"
)

func parseCfg(t *testing.T, yml string) *Config {
	t.Helper()
	c, err := Parse(strings.NewReader(yml))
	if err != nil {
		t.Fatalf("parseConfig: %v", err)
	}
	return c
}

// An empty or missing file changes no setting.
func TestConfigEmptyKeepsDefaults(t *testing.T) {
	for name, c := range map[string]*Config{"empty": parseCfg(t, ""), "comments": parseCfg(t, "# nothing\n"), "nil": nil} {
		for _, p := range audioprofile.Profiles() {
			got, ok := c.Profile(p.String())
			if !ok || !reflect.DeepEqual(got, p.Settings()) {
				t.Errorf("%s: profile %s modified", name, p)
			}
		}
		for _, a := range audioprofile.TubeAmpPresets() {
			if got, ok := c.Amp(a.String()); !ok || got != a.Settings() {
				t.Errorf("%s: amp %s modified", name, a)
			}
		}
	}
}

// A re-read -dump-config gives exactly the same settings: the YAML schema loses nothing.
func TestConfigDumpRoundTrip(t *testing.T) {
	var buf bytes.Buffer
	if err := (&Config{}).Dump(&buf); err != nil {
		t.Fatal(err)
	}
	c := parseCfg(t, buf.String())
	for _, p := range audioprofile.Profiles() {
		got, _ := c.Profile(p.String())
		if !reflect.DeepEqual(got, p.Settings()) {
			t.Errorf("profile %s: %+v, want %+v", p, got, p.Settings())
		}
	}
	for _, a := range audioprofile.TubeAmpPresets() {
		if got, _ := c.Amp(a.String()); got != a.Settings() {
			t.Errorf("amp %s: %+v, want %+v", a, got, a.Settings())
		}
	}
	if err := c.Validate(44100); err != nil {
		t.Errorf("the default values must be valid: %v", err)
	}
}

// The dump of a modified configuration reads back identically, removed stages included.
func TestConfigDumpRoundTripWithOverrides(t *testing.T) {
	c := parseCfg(t, `
profiles:
  radio-hits:
    limiter: {enabled: false}
    multiband: {enabled: false}
    width: 0
    compression: {enabled: false}
  rock:
    bands: []
    saturation: {enabled: false}
  mon-profil:
    base: jazz
    width: 1.3
`)
	var buf bytes.Buffer
	if err := c.Dump(&buf); err != nil {
		t.Fatal(err)
	}
	c2 := parseCfg(t, buf.String())
	for _, n := range c.ProfileNames() {
		a, _ := c.Profile(n)
		b, _ := c2.Profile(n)
		if !reflect.DeepEqual(a, b) {
			t.Errorf("profile %s: %+v, want %+v", n, b, a)
		}
	}
}

func TestConfigPartialOverride(t *testing.T) {
	c := parseCfg(t, `
profiles:
  Rock:
    compression: {ratio: 6}
    saturation: {drive: 9}
  radio-hits:
    width: 1.5
    limiter: {ceiling: -2}
    multiband:
      bands:
        - {ratio: 4}
amps:
  crunch: {drive: 12, cabinet: true}
`)
	def := audioprofile.Rock.Settings()
	got, _ := c.Profile("rock")
	if got.Compression.Ratio != 6 || got.Compression.ThresholdDB != def.Compression.ThresholdDB || got.Compression.ReleaseMs != def.Compression.ReleaseMs {
		t.Errorf("compression: %+v (the rest must keep %+v)", got.Compression, def.Compression)
	}
	if got.Saturation.DriveDB != 9 || got.Saturation.OutputDB != def.Saturation.OutputDB {
		t.Errorf("saturation: %+v", got.Saturation)
	}
	if !reflect.DeepEqual(got.Bands, def.Bands) {
		t.Error("unspecified bands must stay those of the profile")
	}
	hits, _ := c.Profile("radio-hits")
	hdef := audioprofile.RadioHits.Settings()
	if hits.Width != 1.5 || hits.Limiter.CeilingDB != -2 || hits.Limiter.ReleaseMs != hdef.Limiter.ReleaseMs {
		t.Errorf("radio-hits: width %g, limiter %+v", hits.Width, hits.Limiter)
	}
	// a single named band: it is merged with the band of the same rank, the others keep their starting value
	if len(hits.Multiband.Bands) != 4 || hits.Multiband.Bands[0].Ratio != 4 || hits.Multiband.Bands[0].ThresholdDB != hdef.Multiband.Bands[0].ThresholdDB {
		t.Errorf("multiband merged band by band: %+v", hits.Multiband.Bands)
	}
	if !reflect.DeepEqual(hits.Multiband.Bands[1:], hdef.Multiband.Bands[1:]) {
		t.Errorf("unnamed bands must keep their starting value: %+v", hits.Multiband.Bands[1:])
	}
	if err := c.Validate(44100); err != nil {
		t.Errorf("the configuration is valid: %v", err)
	}
	amp, _ := c.Amp("crunch")
	adef := audioprofile.AmpCrunch.Settings()
	if amp.DriveDB != 12 || !amp.Cabinet || amp.BassDB != adef.BassDB || amp.Stages != adef.Stages {
		t.Errorf("amp: %+v", amp)
	}
	// the package is not modified
	if !reflect.DeepEqual(audioprofile.Rock.Settings(), def) {
		t.Error("the configuration modified the package's values")
	}
}

func TestConfigNewProfile(t *testing.T) {
	c := parseCfg(t, `
profiles:
  soft:
    bands:
      - {type: highshelf, freq: 8000, gain: -3}
  warm:
    base: Jazz
    saturation: {drive: 5}
`)
	soft, ok := c.Profile("soft")
	if !ok || len(soft.Bands) != 1 || soft.Bands[0].Type != audioprofile.HighShelf || soft.Compression != nil || soft.Limiter != nil {
		t.Errorf("new profile: %+v", soft)
	}
	warm, _ := c.Profile("warm")
	if !reflect.DeepEqual(warm.Bands, audioprofile.Jazz.Settings().Bands) || warm.Saturation.DriveDB != 5 {
		t.Errorf("profile on a base: %+v", warm)
	}
	names := strings.Join(c.ProfileNames(), " ")
	if !strings.Contains(names, "rock") || !strings.HasSuffix(names, "soft warm") {
		t.Errorf("profileNames: %s", names)
	}
}

func TestConfigErrors(t *testing.T) {
	for name, tc := range map[string]struct{ yml, want string }{
		"unknown key":       {"profiles:\n  rock:\n    compresion: {ratio: 2}\n", "compresion"},
		"section key":       {"profiles:\n  rock:\n    compression: {ratioo: 2}\n", "ratioo"},
		"unknown section":   {"profile: {}\n", "profile"},
		"unknown base":      {"profiles:\n  x:\n    base: nope\n", "base"},
		"band type":         {"profiles:\n  x:\n    bands:\n      - {type: shelf, freq: 100}\n", "shelf"},
		"unknown effect":    {"fx:\n  reverbe: {mix: 1}\n", "reverbe"},
		"unknown parameter": {"fx:\n  delay: {temps: 1}\n", "temps"},
		"not a number":      {"fx:\n  delay: {time: lots}\n", "not a number"},
		"invalid yaml":      {"profiles: [\n", "yaml"},
		"band enabled":      {"profiles:\n  radio-hits:\n    multiband:\n      bands:\n        - {enabled: false}\n", "enabled"},
	} {
		_, err := Parse(strings.NewReader(tc.yml))
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: error %v, want it to contain %q", name, err, tc.want)
		}
	}
	for name, tc := range map[string]struct{ yml, want string }{
		"gain":       {"profiles:\n  x:\n    bands:\n      - {type: peaking, freq: 100, gain: 40}\n", "gain"},
		"frequency":  {"profiles:\n  x:\n    bands:\n      - {type: peaking, freq: 30000, gain: 1}\n", "freq"},
		"ratio":      {"profiles:\n  rock:\n    compression: {ratio: 500}\n", "ratio"},
		"width":      {"profiles:\n  x:\n    width: 9\n    bands:\n      - {type: gain, gain: 1}\n", "width"},
		"limiter":    {"profiles:\n  x:\n    limiter: {ceiling: 3}\n", "limiter"},
		"saturation": {"profiles:\n  x:\n    saturation: {drive: 3, bias: 2}\n", "saturation"},
		"amp":        {"amps:\n  clean: {bias: 5}\n", "amp"},
		"nan":        {"profiles:\n  x:\n    bands:\n      - {type: peaking, freq: .nan}\n", "x"},
	} {
		c := parseCfg(t, tc.yml)
		if err := c.Validate(44100); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: error %v, want it to contain %q", name, err, tc.want)
		}
	}
	if _, err := Load(filepath.Join(t.TempDir(), "absent.yaml")); err == nil {
		t.Error("a missing file must be an error (the path is explicit)")
	}
}

func TestConfigFXDefaults(t *testing.T) {
	c := parseCfg(t, "fx:\n  delay: {time: 350, pingpong: true}\n  hpf: {freq: 80}\n")
	d := c.FXDefaults()
	if d["delay"]["time"] != 350 || d["delay"]["pingpong"] != 1 || d["hpf"]["freq"] != 80 {
		t.Errorf("default values read: %v", d)
	}
	// what fx.Parse makes of it: the command line wins, and a default makes freq optional
	e, err := fx.Parse("delay:feedback=0.2", d)
	if err != nil || e.Vals["time"] != 350 || e.Vals["pingpong"] != 1 || e.Vals["feedback"] != 0.2 {
		t.Errorf("delay: %v %v", err, e.Vals)
	}
	if e, _ = fx.Parse("delay:time=100", d); e.Vals["time"] != 100 {
		t.Error("the given value must win over the file")
	}
	if e, err = fx.Parse("hpf", d); err != nil || e.Vals["freq"] != 80 {
		t.Errorf("a default from the file makes the parameter optional: %v, %v", e.Vals, err)
	}
	if (*Config)(nil).FXDefaults() != nil || parseCfg(t, "").FXDefaults() != nil {
		t.Error("without a file, no default values")
	}
}

// The starting values of an enabled stage are public, so that the panel shows the same ones.
func TestStartValues(t *testing.T) {
	if c := StartCompressor(); c.Ratio != 2 || c.ThresholdDB != -20 || c.KneeDB != 6 {
		t.Errorf("StartCompressor: %+v", c)
	}
	c := parseCfg(t, "profiles:\n  x:\n    limiter: {ceiling: -3}\n    compression: {ratio: 5}\n")
	x, _ := c.Profile("x")
	if x.Limiter.LookaheadMs != StartLimiter().LookaheadMs || x.Limiter.ReleaseMs != StartLimiter().ReleaseMs || x.Compression.ThresholdDB != StartCompressor().ThresholdDB {
		t.Errorf("an enabled stage starts from the starting values: %+v %+v", x.Limiter, x.Compression)
	}
}

// MarshalProfile and MarshalAmp write what Parse reads back.
func TestMarshalRoundTrip(t *testing.T) {
	ps := audioprofile.RadioHits.Settings()
	ps.Width = 1.5
	b, err := MarshalProfile("My-Profile", ps)
	if err != nil || !strings.HasPrefix(string(b), "profiles:\n  my-profile:") {
		t.Fatalf("MarshalProfile: %v\n%s", err, b)
	}
	c := parseCfg(t, string(b))
	if got, ok := c.Profile("my-profile"); !ok || !reflect.DeepEqual(got, ps) {
		t.Errorf("profile read back: %+v", got)
	}
	as := audioprofile.AmpCrunch.Settings()
	as.Cabinet = true
	b, err = MarshalAmp("crunch", as)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := parseCfg(t, string(b)).Amp("crunch"); got != as {
		t.Errorf("amp read back: %+v", got)
	}
}

// Bands of the multiband: those not named keep their starting value, as long as the profile has one to keep.
func TestConfigMultibandMissingBands(t *testing.T) {
	hdef := audioprofile.RadioHits.Settings().Multiband // 3 crossovers, 4 bands
	load := func(yml string) (audioprofile.MultibandSettings, error) {
		c := parseCfg(t, yml)
		s, _ := c.Profile("radio-hits")
		return *s.Multiband, c.Validate(44100)
	}
	// 1. the 2nd band alone: {} in front or a shorter list, same result as naming everything
	m, err := load("profiles:\n  radio-hits:\n    multiband:\n      bands:\n        - {}\n        - {ratio: 5}\n")
	if err != nil || len(m.Bands) != 4 || m.Bands[1].Ratio != 5 || m.Bands[0] != hdef.Bands[0] || m.Bands[2] != hdef.Bands[2] || m.Bands[3] != hdef.Bands[3] {
		t.Errorf("band 2 alone: %v %+v", err, m.Bands)
	}
	// 2. all named: nothing changed
	m, err = load("profiles:\n  radio-hits:\n    multiband:\n      bands: [{}, {}, {}, {}]\n")
	if err != nil || !reflect.DeepEqual(m, *hdef) {
		t.Errorf("quatre {}: %v %+v", err, m)
	}
	// 3. three bands (two crossovers): the given list is enough, nothing is added
	m, err = load("profiles:\n  radio-hits:\n    multiband:\n      crossovers: [200, 3000]\n      bands: [{ratio: 5}, {}, {}]\n")
	if err != nil || len(m.Bands) != 3 || m.Bands[0].Ratio != 5 {
		t.Errorf("three bands: %v %+v", err, m.Bands)
	}
	// 4. three bands requested, only one named: ranks 2 and 3 come from the base profile
	m, err = load("profiles:\n  radio-hits:\n    multiband:\n      crossovers: [200, 3000]\n      bands: [{ratio: 5}]\n")
	if err != nil || len(m.Bands) != 3 || m.Bands[1] != hdef.Bands[1] || m.Bands[2] != hdef.Bands[2] {
		t.Errorf("three bands, one named: %v %+v", err, m.Bands)
	}
	// 5. more bands than the profile has: nothing to keep for the 5th, the error says how many are needed
	_, err = load("profiles:\n  radio-hits:\n    multiband:\n      crossovers: [100, 500, 2000, 8000]\n      bands: [{ratio: 5}]\n")
	if err == nil || !strings.Contains(err.Error(), "4 crossovers require 5 bands (got 4)") {
		t.Errorf("five bands, one named: %v", err)
	}
	// 6. more bands named than crossovers: refused, the list is not truncated
	_, err = load("profiles:\n  radio-hits:\n    multiband:\n      bands: [{}, {}, {}, {}, {}]\n")
	if err == nil || !strings.Contains(err.Error(), "3 crossovers require 4 bands (got 5)") {
		t.Errorf("five bands for three crossovers: %v", err)
	}
	// 7. a new profile has nothing to keep: the bands start from the starting compressor and the list must be complete
	c := parseCfg(t, "profiles:\n  fresh:\n    multiband:\n      crossovers: [1000]\n      bands: [{ratio: 3}]\n")
	fresh, _ := c.Profile("fresh")
	if len(fresh.Multiband.Bands) != 1 || fresh.Multiband.Bands[0].ThresholdDB != StartCompressor().ThresholdDB {
		t.Errorf("new profile: %+v", fresh.Multiband)
	}
	if err := c.Validate(44100); err == nil || !strings.Contains(err.Error(), "1 crossovers require 2 bands (got 1)") {
		t.Errorf("new profile, missing band: %v", err)
	}
}

func TestConfigLevelOffset(t *testing.T) {
	c := parseCfg(t, "profiles:\n  radio-hits:\n    level_offset: 4.5\n  fresh:\n    base: rock\n")
	hits, _ := c.Profile("radio-hits")
	fresh, _ := c.Profile("fresh")
	if hits.LevelOffsetLU != 4.5 || fresh.LevelOffsetLU != audioprofile.Rock.Settings().LevelOffsetLU {
		t.Errorf("gaps: %g and %g", hits.LevelOffsetLU, fresh.LevelOffsetLU)
	}
	if err := parseCfg(t, "profiles:\n  rock:\n    level_offset: 40\n").Validate(44100); err == nil || !strings.Contains(err.Error(), "level_offset") {
		t.Errorf("out of bounds: %v", err)
	}
}
