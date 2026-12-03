package live

import (
	"bytes"
	"io"
	"math"
	"strings"
	"testing"

	"github.com/loxq/audioprofile"
)

func TestPipelineLevel(t *testing.T) {
	in := pcm(300, 20000, 2)
	p := Pipeline{Profile: "radio-hits", Intensity: 1, Rate: 44100, Channels: 2, Level: -15}
	build, err := p.Build(nil)
	if err != nil {
		t.Fatal(err)
	}
	want, _ := io.ReadAll(audioprofile.ApplyProfileAtLevel(bytes.NewReader(in), 44100, 2, audioprofile.RadioHits.Settings(), 1, -15))
	if !bytes.Equal(run(t, build, in), want) {
		t.Error("Pipeline.Level doit passer par ApplyProfileAtLevel")
	}
	for name, bad := range map[string]Pipeline{
		"trop fort":   {Profile: "rock", Level: -2},
		"trop faible": {Profile: "rock", Level: -50},
		"positif":     {Profile: "rock", Level: 15},
		"NaN":         {Profile: "rock", Level: math.NaN()},
		"avec ampli":  {Amp: "clean", Level: -15},
	} {
		bad.Rate, bad.Channels, bad.Intensity = 44100, 2, 1
		if _, err := bad.Build(nil); err == nil || !strings.Contains(err.Error(), "niveau") {
			t.Errorf("%s : %v", name, err)
		}
	}
}

func TestTunerLevel(t *testing.T) {
	tuner, _ := newTestTuner(t, nil, Pipeline{Profile: "radio-hits", Rate: 44100, Channels: 2, Intensity: 1, Level: -15}, pcm(100, 1000, 2))
	st := tuner.State()
	if st.Level != -15 || st.Profile.LevelOffset != 5.4 {
		t.Fatalf("état de départ : niveau %g, écart %g", st.Level, st.Profile.LevelOffset)
	}
	if out, err := tuner.Export(); err != nil || !strings.Contains(out, "-level -15") || !strings.Contains(out, "level_offset: 5.4") {
		t.Errorf("export : %v\n%s", err, out)
	}
	st.Level = -11
	st.Profile.LevelOffset = 4
	if err := tuner.Apply(st); err != nil || tuner.State().Level != -11 {
		t.Errorf("changement de niveau : %v", err)
	}
	st.Level = -3
	if err := tuner.Apply(st); err == nil || tuner.State().Level != -11 {
		t.Errorf("niveau hors bornes accepté : %v", err)
	}
	st.Level, st.Profile.LevelOffset = -11, 99
	if err := tuner.Apply(st); err == nil || !strings.Contains(err.Error(), "level_offset") {
		t.Errorf("écart hors bornes : %v", err)
	}
	if s := tuner.Schema(); len(s.Levels) != 3 || s.LevelOffset.Key != "levelOffset" {
		t.Errorf("schéma : %v %+v", s.Levels, s.LevelOffset)
	}
}
