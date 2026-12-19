// Package live assembles what is needed to tune audio processing live: the requested chain (a profile or an
// amp, then effects), its hot reloading from a settings file, and the link with the web
// panel (package panel). Everything goes through an audioprofile.Switcher, which changes chain without clicks.
//
// A streaming program that wants to offer these tools to its developers writes roughly:
//
//	cfg, _ := config.Load("settings.yaml")
//	pl := live.Pipeline{Profile: "rock", Intensity: 1, Rate: 44100, Channels: 2}
//	build, _ := pl.Build(cfg)
//	sw := audioprofile.NewSwitcher(src, pl.Rate, pl.Channels, build)
//	tuner, _ := live.NewTuner(cfg, pl, sw)
//	url, stop, _ := panel.Serve("127.0.0.1:8080", tuner) // or live.Watch(...) to reload the file
//	defer stop()
//	// read sw: the processed stream
package live

import (
	"fmt"
	"io"
	"math"
	"strings"

	"github.com/loxq/audioprofile"
	"github.com/loxq/audioprofile/config"
	"github.com/loxq/audioprofile/fx"
)

// Pipeline is the requested chain: a profile or an amp (at most one), then the effects. Its settings come
// from a configuration, which can therefore be replaced live (Watch, Tuner).
type Pipeline struct {
	Profile   string   // name of a profile (predefined or from the file); empty: none
	Amp       string   // name of an amp preset; empty: none. Takes precedence over Profile.
	Cabinet   bool     // with an amp: forces the cabinet (otherwise, the file or the preset decides)
	Intensity float64  // intensity of the profile or the amp, from 0 to audioprofile.MaxIntensity
	Rate      int      // sample rate of the stream
	Channels  int      // number of channels
	FX        []string // effects, in order, in the format of fx.Parse
	// Level is the loudness (LUFS) of the source when it is known, for example files all normalized to −15:
	// the profile then works the same way at any level and returns the stream at that level (audioprofile.ApplyProfileAtLevel).
	// 0: unknown, nothing is compensated. No effect on an amp; the FX effects come after the compensation.
	Level float64
	// Ceiling is the output ceiling in dBFS, from -40 to less than 0: no sample peak of the whole chain,
	// effects included, exceeds it. It is used to keep margin before an encoding, since an mp3 can exceed the ceiling
	// once decoded. It never raises a ceiling: a profile's limiter keeps its own if it is lower.
	// 0: no ceiling added.
	Ceiling float64

	// OutputLUFS regulates the loudness of the output in a closed loop (audioprofile.ApplyProfileToTarget): from -36 to
	// -6 LUFS, 0: no regulation. The gain starts at the value that Level and the profile's offset give, then a slow
	// correction brings the short-term loudness measured at the output onto the target. It works with a profile, an amp,
	// effects or nothing at all (a stream leveled without coloring it); the effects come before it, so that it
	// regulates what they produce. With an amp or effects the starting gain is not calibrated: the correction does the
	// work, within OutputRangeDB.
	OutputLUFS float64
	// OutputRangeDB bounds the correction to ± this many dB around the starting gain, up to 24; <= 0: 6.
	OutputRangeDB float64
	// LevelState carries the correction from one chain to the next: with OutputLUFS, give the same state to every
	// chain built for a stream (Build, Watch, Tuner copy the Pipeline, so the state set here is the one they share),
	// otherwise each Switcher.Swap restarts the correction from the starting gain and the level jumps. One state per
	// stream. nil: no continuity.
	LevelState *audioprofile.LevelState
}

// maxOutputRangeDB bounds OutputRangeDB.
const maxOutputRangeDB = 24.0

// checkOutputLevel checks the output loudness target (0: none) and the range of its correction.
func checkOutputLevel(lufs, rangeDB float64) error {
	if lufs != 0 && !(lufs >= audioprofile.MinLevelLUFS && lufs <= audioprofile.MaxLevelLUFS) {
		return fmt.Errorf("output loudness: 0 (none) or in [%g, %g] LUFS (got %g)", audioprofile.MinLevelLUFS, audioprofile.MaxLevelLUFS, lufs)
	}
	if math.IsNaN(rangeDB) || rangeDB > maxOutputRangeDB {
		return fmt.Errorf("output loudness range: at most %g dB, 0 for the default (got %g)", maxOutputRangeDB, rangeDB)
	}
	return nil
}

// checkCeiling checks an output ceiling: 0 (none) or in [-40, 0[ dBFS.
func checkCeiling(ceiling float64) error {
	if ceiling != 0 && !(ceiling >= minCeilingDB && ceiling < 0) {
		return fmt.Errorf("output ceiling: 0 (none) or from %g to less than 0 dBFS (got %g)", minCeilingDB, ceiling)
	}
	return nil
}

// minCeilingDB is the lowest ceiling accepted, that of the limiter.
const minCeilingDB = -40.0

// checkLevel checks a source level: 0 (unknown) or within the bounds of ApplyProfileAtLevel.
func checkLevel(level float64) error {
	if level != 0 && !(level >= audioprofile.MinLevelLUFS && level <= audioprofile.MaxLevelLUFS) {
		return fmt.Errorf("source level: 0 (unknown) or in [%g, %g] LUFS (got %g)", audioprofile.MinLevelLUFS, audioprofile.MaxLevelLUFS, level)
	}
	return nil
}

// Build resolves and checks the settings in cfg and returns the function that wraps a stream in the chain
// (the form expected by audioprofile.NewSwitcher and Switcher.Swap). cfg may be nil.
func (p Pipeline) Build(cfg *config.Config) (func(io.Reader) io.Reader, error) {
	var (
		ps audioprofile.ProfileSettings
		as audioprofile.TubeAmpSettings
		ok bool
	)
	if err := checkLevel(p.Level); err != nil {
		return nil, err
	}
	if err := checkCeiling(p.Ceiling); err != nil {
		return nil, err
	}
	if err := checkOutputLevel(p.OutputLUFS, p.OutputRangeDB); err != nil {
		return nil, err
	}
	if p.Amp != "" && p.Level != 0 {
		return nil, fmt.Errorf("the source level is only used with a profile, not with an amp")
	}
	if p.Amp != "" {
		if as, ok = cfg.Amp(p.Amp); !ok {
			return nil, fmt.Errorf("unknown amp %q (amps: %s)", p.Amp, strings.Join(cfg.AmpNames(), ", "))
		}
	} else if p.Profile != "" {
		if ps, ok = cfg.Profile(p.Profile); !ok {
			return nil, fmt.Errorf("unknown profile %q (profiles: %s)", p.Profile, strings.Join(cfg.ProfileNames(), ", "))
		}
	}
	if err := cfg.Validate(p.Rate); err != nil {
		return nil, err
	}
	var effects []fx.Effect
	for _, spec := range p.FX {
		e, err := fx.Parse(spec, cfg.FXDefaults())
		if err != nil {
			return nil, err
		}
		if err := e.Validate(p.Rate, p.Channels); err != nil {
			return nil, err
		}
		effects = append(effects, e)
	}
	return p.Assemble(ps, as, effects), nil
}

// Assemble builds the function that wraps a stream in the chain: the profile or the amp with the given
// settings, then the effects, in order, then the loudness regulation (OutputLUFS), then the output ceiling (Ceiling).
// The settings must already be checked.
func (p Pipeline) Assemble(ps audioprofile.ProfileSettings, as audioprofile.TubeAmpSettings, effects []fx.Effect) func(io.Reader) io.Reader {
	// A profile's limiter is lowered to the ceiling, on a copy: ps may come from the configuration. A profile without a
	// limiter does not get one, otherwise it would lose its automatic gain.
	if p.Ceiling != 0 && ps.Limiter != nil {
		l := *ps.Limiter
		l.CeilingDB = math.Min(l.CeilingDB, p.Ceiling)
		ps.Limiter = &l
	}
	return func(src io.Reader) io.Reader {
		r := src
		switch {
		case p.Amp != "":
			s := as.Scaled(p.Intensity)
			if p.Cabinet { // without Cabinet, the configuration file decides
				s.Cabinet = true
			}
			r = audioprofile.TubeAmp(r, p.Rate, p.Channels, s)
		case p.Profile != "" && p.regulates() && len(effects) == 0:
			// the profile and the regulation in one stage: the starting gain is calibrated on the profile's offset
			return p.ceilinged(audioprofile.ApplyProfileToTarget(r, p.Rate, p.Channels, ps, p.Intensity, p.Level, p.levelTarget()))
		case p.Profile != "":
			r = audioprofile.ApplyProfileAtLevel(r, p.Rate, p.Channels, ps, p.Intensity, p.Level) // Level 0: ApplyProfileSettings
		}
		for _, e := range effects {
			r = e.Apply(r, p.Rate, p.Channels)
		}
		if p.regulates() { // after the amp and the effects: it regulates what comes out of them
			// a profile that came before keeps the level of the source (Level), which gives the starting gain
			start := 0.0
			if p.Profile != "" {
				start = p.Level
			}
			r = audioprofile.ApplyProfileToTarget(r, p.Rate, p.Channels, audioprofile.ProfileSettings{}, 1, start, p.levelTarget())
		}
		return p.ceilinged(r)
	}
}

// regulates reports whether the output loudness is regulated.
func (p Pipeline) regulates() bool { return p.OutputLUFS != 0 }

func (p Pipeline) levelTarget() audioprofile.LevelTarget {
	return audioprofile.LevelTarget{LUFS: p.OutputLUFS, RangeDB: p.OutputRangeDB, State: p.LevelState}
}

// ceilinged adds the output ceiling as the last stage: it covers the amp, the effects and the profiles without a limiter.
func (p Pipeline) ceilinged(r io.Reader) io.Reader {
	if p.Ceiling != 0 {
		r = audioprofile.Limiter(r, p.Rate, p.Channels, audioprofile.LimiterSettings{CeilingDB: p.Ceiling})
	}
	return r
}
