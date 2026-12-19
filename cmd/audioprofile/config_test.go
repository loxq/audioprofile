package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeCfg(t *testing.T, yml string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "settings.yaml")
	if err := os.WriteFile(p, []byte(yml), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestCLIConfigChangesOutput(t *testing.T) {
	in := pcm(60, 20000, 2)
	base, _, err := runCLI(t, in, "-profile", "rock")
	if err != nil {
		t.Fatal(err)
	}
	same, _, err := runCLI(t, in, "-config", writeCfg(t, "# empty\n"), "-profile", "rock")
	if err != nil || same != base {
		t.Errorf("an empty file must change nothing (err %v)", err)
	}
	changed, _, err := runCLI(t, in, "-config", writeCfg(t, "profiles:\n  rock:\n    bands:\n      - {type: lowshelf, freq: 100, gain: -6}\n"), "-profile", "rock")
	if err != nil || changed == base {
		t.Errorf("the configuration must change the sound (err %v)", err)
	}
	// the new profile is usable, listed, and tuned like the others
	cfg := writeCfg(t, "profiles:\n  my-rock:\n    base: rock\n    width: 0\n    bands:\n      - {type: lowshelf, freq: 100, gain: -6}\n")
	mine, _, err := runCLI(t, in, "-config", cfg, "-profile", "my-rock")
	if err != nil || mine != changed {
		t.Errorf("my-rock must equal the modified rock (err %v)", err)
	}
	if list, _, _ := runCLI(t, nil, "-config", cfg, "-list"); !strings.Contains(list, "my-rock\n") || !strings.Contains(list, "rock\n") {
		t.Errorf("-list: %q", list)
	}
	if _, _, err = runCLI(t, in, "-profile", "my-rock"); err == nil || !strings.Contains(err.Error(), "unknown") {
		t.Errorf("without the file, my-rock is unknown (err %v)", err)
	}
}

func TestCLIConfigAmpAndFX(t *testing.T) {
	in := pcm(200, 20000, 2)
	cfg := writeCfg(t, "amps:\n  clean: {drive: 14}\nfx:\n  lpf: {freq: 500}\n")
	base, _, _ := runCLI(t, in, "-amp", "clean")
	loud, _, err := runCLI(t, in, "-config", cfg, "-amp", "clean")
	if err != nil || loud == base {
		t.Errorf("the drive of the file must change the amp (err %v)", err)
	}
	plain, _, _ := runCLI(t, in, "-fx", "lpf:freq=500")
	viaCfg, _, err := runCLI(t, in, "-config", cfg, "-fx", "lpf")
	if err != nil || viaCfg != plain {
		t.Errorf("-fx lpf with the file's default freq = -fx lpf:freq=500 (err %v)", err)
	}
}

func TestCLIConfigErrors(t *testing.T) {
	in := pcm(60, 1000, 2)
	if _, _, err := runCLI(t, in, "-config", writeCfg(t, "profiles:\n  rock: {bogus: 1}\n"), "-profile", "rock"); err == nil || !strings.Contains(err.Error(), "bogus") {
		t.Errorf("unknown key: %v", err)
	}
	if _, _, err := runCLI(t, in, "-config", writeCfg(t, "profiles:\n  rock:\n    compression: {ratio: 500}\n"), "-profile", "pop"); err == nil || !strings.Contains(err.Error(), "ratio") {
		t.Errorf("an invalid profile in the file is refused even if it is not used: %v", err)
	}
	if _, _, err := runCLI(t, in, "-config", "/nowhere/missing.yaml", "-profile", "rock"); err == nil {
		t.Error("missing file")
	}
}

func TestCLIDumpConfig(t *testing.T) {
	out, _, err := runCLI(t, nil, "-dump-config")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"profiles:", "radio-hits:", "amps:", "crunch:", "fx:", "delay:"} {
		if !strings.Contains(out, want) {
			t.Errorf("-dump-config: %q missing", want)
		}
	}
	// with a file, the dump shows the effective values
	out, _, err = runCLI(t, nil, "-config", writeCfg(t, "profiles:\n  rock:\n    saturation: {drive: 11}\n"), "-dump-config")
	if err != nil || !strings.Contains(out, "drive: 11") {
		t.Errorf("-dump-config must reflect the file (err %v)", err)
	}
}
