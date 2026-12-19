package live

import (
	"errors"
	"fmt"
	"io"
	"math"
	"sort"
	"strings"
	"sync"

	"github.com/loxq/audioprofile"
	"github.com/loxq/audioprofile/config"
	"github.com/loxq/audioprofile/fx"
	"github.com/loxq/audioprofile/panel"
)

// Tuner links the tuning panel (package panel) to a live chain: it knows what a state means (which profile,
// which bounds, which effects), checks it and changes the chain of the Switcher. It implements panel.Backend.
type Tuner struct {
	cfg *config.Config
	pl  Pipeline // the starting chain: rate, channels
	sw  *audioprofile.Switcher

	mu    sync.Mutex
	state panel.State
	in    *audioprofile.Meter // the stream before the chain (nil: no measurement)
	out   *audioprofile.Meter // the stream after
}

var (
	_ panel.Backend = (*Tuner)(nil)
	_ panel.Metered = (*Tuner)(nil)
)

// NewTuner prepares the panel: the starting state is that of p (profile or amp, effects), with the values of cfg
// (which may be nil). sw must be the Switcher whose starting chain is p.Build(cfg).
func NewTuner(cfg *config.Config, p Pipeline, sw *audioprofile.Switcher) (*Tuner, error) {
	if err := checkCeiling(p.Ceiling); err != nil { // fixed for the Tuner's life: checked once, not on every Apply
		return nil, err
	}
	if err := checkOutputLevel(p.OutputLUFS, p.OutputRangeDB); err != nil {
		return nil, err
	}
	if p.LevelState == nil { // the page can switch the regulation on: the chains it builds share one state
		p.LevelState = &audioprofile.LevelState{}
	}
	st := panel.State{Kind: panel.KindNone, Intensity: p.Intensity, Level: p.Level, OutputLUFS: p.OutputLUFS, OutputRange: p.OutputRangeDB, FX: []panel.FX{}}
	switch {
	case p.Amp != "":
		s, ok := cfg.Amp(p.Amp)
		if !ok {
			return nil, fmt.Errorf("unknown amp %q", p.Amp)
		}
		if p.Cabinet {
			s.Cabinet = true
		}
		st.Kind, st.Name, st.Amp = panel.KindAmp, p.Amp, panel.AmpFrom(s)
	case p.Profile != "":
		s, ok := cfg.Profile(p.Profile)
		if !ok {
			return nil, fmt.Errorf("unknown profile %q", p.Profile)
		}
		st.Kind, st.Name, st.Profile = panel.KindProfile, p.Profile, panel.ProfileFrom(s)
	}
	for _, spec := range p.FX {
		e, err := fx.Parse(spec, cfg.FXDefaults())
		if err != nil {
			return nil, err
		}
		st.FX = append(st.FX, panel.FX{Name: e.Def.Name, Enabled: true, Params: e.Vals})
	}
	return &Tuner{cfg: cfg, pl: p, sw: sw, state: st}, nil
}

// SetMeters plugs in the measurements: in measures the stream before the chain (wrap the source with in.Wrap), out the stream
// after (wrap the Switcher with out.Wrap). The panel page then shows VU meters, the loudness and the spectrum
// before and after the processing, with the equalizer curve in force. Call before serving the panel. Both
// must have been created with the sample rate and number of channels of the chain.
func (t *Tuner) SetMeters(in, out *audioprofile.Meter) {
	t.mu.Lock()
	t.in, t.out = in, out
	t.mu.Unlock()
}

func (t *Tuner) meters() (in, out *audioprofile.Meter) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.in, t.out
}

func meterSide(s audioprofile.MeterSnapshot) panel.MeterSide {
	return panel.MeterSide{PeakDB: s.PeakDBFS, RMSDB: s.RMSDBFS, Clips: s.ClipCount,
		MomentaryLUFS: s.MomentaryLUFS, ShortTermLUFS: s.ShortTermLUFS, Spectrum: s.SpectrumDBFS}
}

// Meters returns the current measurements, with the equalizer curve of the profile in force (nothing for an amp, a
// chain without a profile or the original). ok is false without SetMeters.
func (t *Tuner) Meters() (panel.MeterFrame, bool) {
	in, out := t.meters()
	if in == nil || out == nil {
		return panel.MeterFrame{}, false
	}
	frame := panel.MeterFrame{In: meterSide(in.Snapshot()), Out: meterSide(out.Snapshot())}
	if st := t.State(); st.OutputLUFS != 0 && !st.Bypass { // the original is not regulated
		rng := st.OutputRange
		if rng <= 0 {
			rng = audioprofile.DefaultLevelRangeDB
		}
		frame.Regulation = &panel.Regulation{CorrectionDB: t.pl.LevelState.CorrectionDB(), RangeDB: rng}
	}
	if st := t.State(); st.Kind == panel.KindProfile && !st.Bypass && st.Profile != nil {
		if ps, err := st.Profile.Settings(); err == nil {
			frame.Curve = ps.EQResponse(t.pl.Rate, st.Intensity, in.SpectrumFreqs())
		}
	}
	return frame, true
}

// Schema describes the sliders: profiles, amps and effects.
func (t *Tuner) Schema() panel.Schema {
	s := panel.NewSchema(t.pl.Rate, t.pl.Channels)
	comp, lim := config.StartCompressor(), config.StartLimiter() // the same values as the settings file
	c := panel.CompFrom(comp)
	s.Defaults.Compression = &c
	s.Defaults.Limiter = &panel.Limiter{Ceiling: lim.CeilingDB, Lookahead: lim.LookaheadMs, Release: lim.ReleaseMs}
	s.FX = fxSchemas()
	s.Profiles = t.cfg.ProfileNames()
	s.Amps = t.cfg.AmpNames()
	if in, _ := t.meters(); in != nil {
		s.MeterFreqs = in.SpectrumFreqs()
	}
	return s
}

// State returns the current state.
func (t *Tuner) State() panel.State {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.state
}

// resolve checks the state and builds the chain that corresponds to it. It also returns the completed state (missing
// effect parameters filled in with their default).
func (t *Tuner) resolve(s panel.State) (func(io.Reader) io.Reader, panel.State, error) {
	if math.IsNaN(s.Intensity) || s.Intensity < 0 || s.Intensity > audioprofile.MaxIntensity {
		return nil, s, fmt.Errorf("intensity must be in [0, %g]", audioprofile.MaxIntensity)
	}
	if err := checkLevel(s.Level); err != nil {
		return nil, s, err
	}
	if err := checkOutputLevel(s.OutputLUFS, s.OutputRange); err != nil {
		return nil, s, err
	}
	pl := t.pl
	pl.Level = s.Level
	pl.OutputLUFS, pl.OutputRangeDB = s.OutputLUFS, s.OutputRange
	pl.Intensity, pl.Profile, pl.Amp, pl.Cabinet = s.Intensity, "", "", false
	var ps audioprofile.ProfileSettings
	var as audioprofile.TubeAmpSettings
	switch s.Kind {
	case panel.KindProfile:
		if s.Profile == nil || strings.TrimSpace(s.Name) == "" {
			return nil, s, errors.New("a profile requires a name and its settings")
		}
		var err error
		if ps, err = s.Profile.Settings(); err != nil {
			return nil, s, err
		}
		if err = config.ValidateProfile(ps, pl.Rate); err != nil {
			return nil, s, err
		}
		pl.Profile = s.Name
	case panel.KindAmp:
		if s.Amp == nil || strings.TrimSpace(s.Name) == "" {
			return nil, s, errors.New("an amp requires a name and its settings")
		}
		as = s.Amp.Settings()
		if err := config.ValidateAmp(as); err != nil {
			return nil, s, err
		}
		pl.Amp = s.Name
	case panel.KindNone:
	default:
		return nil, s, fmt.Errorf("unknown kind %q (profile, amp or none)", s.Kind)
	}
	var effects []fx.Effect
	canon := s
	canon.FX = make([]panel.FX, 0, len(s.FX))
	for i, f := range s.FX {
		e, err := fx.New(f.Name, f.Params, nil)
		if err != nil {
			return nil, s, fmt.Errorf("fx[%d]: %w", i, err)
		}
		if err := e.Validate(pl.Rate, pl.Channels); err != nil {
			return nil, s, err
		}
		canon.FX = append(canon.FX, panel.FX{Name: e.Def.Name, Enabled: f.Enabled, Params: e.Vals})
		if f.Enabled {
			effects = append(effects, e)
		}
	}
	if s.Bypass {
		// Original: no profile, amp or effect, but the output ceiling stays (Assemble keeps only its final limiter).
		bp := t.pl
		bp.Profile, bp.Amp, bp.Cabinet = "", "", false
		bp.OutputLUFS = 0 // the original is not processed: the regulation is a processing. Its state stays for the return.
		return bp.Assemble(audioprofile.ProfileSettings{}, audioprofile.TubeAmpSettings{}, nil), canon, nil
	}
	return pl.Assemble(ps, as, effects), canon, nil
}

// Apply checks the state, changes the chain and remembers it. An error leaves everything in place.
func (t *Tuner) Apply(s panel.State) error {
	process, canon, err := t.resolve(s)
	if err != nil {
		return err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.state.OutputLUFS == 0 && canon.OutputLUFS != 0 {
		t.pl.LevelState.Reset() // switched on again: a correction made for other material must not come back
	}
	t.sw.Swap(process)
	t.state = canon
	return nil
}

// Preset returns the starting settings of a profile or an amp (file values included).
func (t *Tuner) Preset(kind, name string) (*panel.Profile, *panel.Amp, error) {
	switch kind {
	case panel.KindProfile:
		if s, ok := t.cfg.Profile(name); ok {
			return panel.ProfileFrom(s), nil, nil
		}
		return nil, nil, fmt.Errorf("unknown profile %q", name)
	case panel.KindAmp:
		if s, ok := t.cfg.Amp(name); ok {
			return nil, panel.AmpFrom(s), nil
		}
		return nil, nil, fmt.Errorf("unknown amp %q", name)
	}
	return nil, nil, fmt.Errorf("unknown kind %q", kind)
}

// Export writes the state as YAML (profile or amp, in the settings file format) and the equivalent command line.
func (t *Tuner) Export() (string, error) {
	s := t.State()
	var out strings.Builder
	name := strings.ToLower(s.Name)
	switch s.Kind {
	case panel.KindProfile:
		ps, err := s.Profile.Settings()
		if err != nil {
			return "", err
		}
		b, err := config.MarshalProfile(name, ps)
		if err != nil {
			return "", err
		}
		out.Write(b)
	case panel.KindAmp:
		b, err := config.MarshalAmp(name, s.Amp.Settings())
		if err != nil {
			return "", err
		}
		out.Write(b)
	}
	// equivalent command line (effects do not go in the file: they come from -fx)
	args := []string{"audioprofile"}
	switch s.Kind {
	case panel.KindProfile:
		args = append(args, "-config", "settings.yaml", "-profile", name)
	case panel.KindAmp:
		args = append(args, "-config", "settings.yaml", "-amp", name)
	}
	if s.Kind != panel.KindNone && s.Intensity != 1 {
		args = append(args, "-intensity", fmt.Sprint(s.Intensity))
	}
	if s.Kind == panel.KindProfile && s.Level != 0 {
		args = append(args, "-level", fmt.Sprint(s.Level))
	}
	if s.OutputLUFS != 0 {
		args = append(args, "-out-lufs", fmt.Sprint(s.OutputLUFS))
		if s.OutputRange > 0 {
			args = append(args, "-out-range", fmt.Sprint(s.OutputRange))
		}
	}
	if t.pl.Ceiling != 0 {
		args = append(args, "-ceiling", fmt.Sprint(t.pl.Ceiling))
	}
	for _, e := range s.FX {
		if !e.Enabled {
			continue
		}
		keys := make([]string, 0, len(e.Params))
		for k := range e.Params {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		var kv []string
		for _, k := range keys {
			kv = append(kv, fmt.Sprintf("%s=%g", k, e.Params[k]))
		}
		args = append(args, "-fx", e.Name+":"+strings.Join(kv, ","))
	}
	fmt.Fprintf(&out, "\n# equivalent command line:\n# %s\n", strings.Join(args, " "))
	return out.String(), nil
}
