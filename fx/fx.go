// Package fx is the library's registry of effects, by name: "delay:time=300,feedback=0.4" becomes a built and
// validated effect. This is what makes it possible to compose a chain from a text, a settings file
// or an interface, without knowing the settings structures of each effect.
//
// Each effect has a name, numeric parameters (default value, useful slider bounds, unit) and a
// validation. The bounds of Param are for building sliders; the validation of an effect (Effect.Validate) is
// the only one that counts.
package fx

import (
	"fmt"
	"io"
	"math"
	"sort"
	"strconv"
	"strings"

	"github.com/loxq/audioprofile"
)

// Param describes an effect parameter.
type Param struct {
	Key      string
	Default  float64
	Required bool // no default value: must be supplied
	Doc      string

	// Useful range of a slider (not a validation rule), scale and unit.
	Min, Max float64
	Log      bool // logarithmic scale (frequencies, durations)
	Int      bool // integer number
	Bool     bool // 0 or 1
	Unit     string
}

// Def describes an effect of the registry.
type Def struct {
	Name   string
	Doc    string
	Params []Param
	// check validates the values (all present: the defaults are already filled in) for a
	// given sample rate and number of channels.
	check func(v map[string]float64, rate, channels int) error
	// build builds the effect.
	build func(v map[string]float64) func(src io.Reader, rate, channels int) io.Reader
}

// defs is the list of effects, in the display order of Listing.
var defs = []Def{
	{
		Name:   "hpf",
		Doc:    "Butterworth high-pass filter (−3 dB at freq, 6 dB per octave and per order)",
		Params: []Param{{Key: "freq", Default: 0, Required: true, Doc: "cutoff frequency in Hz"}, {Key: "order", Default: 2, Required: false, Doc: "filter order, from 1 to 8"}},
		check:  checkFilter,
		build: func(v map[string]float64) func(io.Reader, int, int) io.Reader {
			return func(src io.Reader, rate, channels int) io.Reader {
				return audioprofile.HighPassFilter(src, rate, channels, v["freq"], int(v["order"]))
			}
		},
	},
	{
		Name:   "lpf",
		Doc:    "Butterworth low-pass filter (−3 dB at freq, 6 dB per octave and per order)",
		Params: []Param{{Key: "freq", Default: 0, Required: true, Doc: "cutoff frequency in Hz"}, {Key: "order", Default: 2, Required: false, Doc: "filter order, from 1 to 8"}},
		check:  checkFilter,
		build: func(v map[string]float64) func(io.Reader, int, int) io.Reader {
			return func(src io.Reader, rate, channels int) io.Reader {
				return audioprofile.LowPassFilter(src, rate, channels, v["freq"], int(v["order"]))
			}
		},
	},
	{
		Name: "parcomp",
		Doc:  "parallel compression: a heavily compressed (and made-up) signal mixed with the dry signal, for more density while keeping the transients",
		Params: []Param{
			{Key: "threshold", Default: -30, Required: false, Doc: "compressor threshold in dBFS, from -80 to 0"},
			{Key: "ratio", Default: 8, Required: false, Doc: "compression ratio, from 1 to 100"},
			{Key: "attack", Default: 10, Required: false, Doc: "attack in ms, from 0.1 to 1000"},
			{Key: "release", Default: 120, Required: false, Doc: "release in ms, from 1 to 5000"},
			{Key: "makeup", Default: 16, Required: false, Doc: "makeup of the compressed signal in dB, from 0 to 24"},
			{Key: "mix", Default: 0.3, Required: false, Doc: "share of the compressed signal, from 0 (dry) to 1"},
		},
		check: func(v map[string]float64, rate, channels int) error {
			for _, c := range []struct {
				key    string
				lo, hi float64
			}{{"threshold", -80, 0}, {"ratio", 1, 100}, {"attack", 0.1, 1000}, {"release", 1, 5000}, {"makeup", 0, 24}, {"mix", 0, 1}} {
				if v[c.key] < c.lo || v[c.key] > c.hi {
					return fmt.Errorf("%s must be in [%g, %g] (got %g)", c.key, c.lo, c.hi, v[c.key])
				}
			}
			return nil
		},
		build: func(v map[string]float64) func(io.Reader, int, int) io.Reader {
			return func(src io.Reader, rate, channels int) io.Reader {
				return audioprofile.ParallelCompressor(src, rate, channels, audioprofile.ParallelCompressionSettings{
					Compressor: audioprofile.CompressorSettings{ThresholdDB: v["threshold"], Ratio: v["ratio"], AttackMs: v["attack"], ReleaseMs: v["release"], KneeDB: 6, MakeupDB: v["makeup"]},
					Mix:        v["mix"]})
			}
		},
	},
	{
		Name: "lofi",
		Doc:  "lo-fi: an old medium (reduced bandwidth, tape saturation, wow and flutter, quantization, vinyl crackle, hiss); 0 disables a part",
		Params: []Param{
			{Key: "lowcut", Default: 100, Required: false, Doc: "high-pass in Hz (0: none), from 10 to Nyquist"},
			{Key: "highcut", Default: 5000, Required: false, Doc: "low-pass in Hz (0: none), from 100 to Nyquist"},
			{Key: "bits", Default: 12, Required: false, Doc: "quantization to 1 to 15 bits (0 or 16: none)"},
			{Key: "samplerate", Default: 0, Required: false, Doc: "reduced sample rate in Hz, from 1000 to that of the stream (0: none)"},
			{Key: "wobble", Default: 0.4, Required: false, Doc: "wow and flutter, from 0 to 1"},
			{Key: "drive", Default: 4, Required: false, Doc: "tape saturation in dB, from 0 to 24"},
			{Key: "crackle", Default: 0.3, Required: false, Doc: "vinyl crackle, from 0 to 1"},
			{Key: "hiss", Default: 0.2, Required: false, Doc: "tape hiss, from 0 to 1 (1 = -40 dBFS)"},
		},
		check: func(v map[string]float64, rate, channels int) error {
			nyq := float64(rate) / 2
			if v["lowcut"] != 0 && (v["lowcut"] < 10 || v["lowcut"] >= nyq) {
				return fmt.Errorf("lowcut must be 0 or in [10, %g[ Hz (got %g)", nyq, v["lowcut"])
			}
			if v["highcut"] != 0 && (v["highcut"] < 100 || v["highcut"] >= nyq) {
				return fmt.Errorf("highcut must be 0 or in [100, %g[ Hz (got %g)", nyq, v["highcut"])
			}
			if b := v["bits"]; b != math.Trunc(b) || b < 0 || b > 16 {
				return fmt.Errorf("bits must be an integer from 0 to 16 (got %g)", b)
			}
			if sr := v["samplerate"]; sr != 0 && (sr < 1000 || sr >= float64(rate)) {
				return fmt.Errorf("samplerate must be 0 or in [1000, %d[ Hz (got %g)", rate, sr)
			}
			for _, k := range []string{"wobble", "crackle", "hiss"} {
				if v[k] < 0 || v[k] > 1 {
					return fmt.Errorf("%s must be in [0, 1] (got %g)", k, v[k])
				}
			}
			if v["drive"] < 0 || v["drive"] > 24 {
				return fmt.Errorf("drive must be in [0, 24] dB (got %g)", v["drive"])
			}
			return nil
		},
		build: func(v map[string]float64) func(io.Reader, int, int) io.Reader {
			return func(src io.Reader, rate, channels int) io.Reader {
				return audioprofile.LoFi(src, rate, channels, audioprofile.LoFiSettings{
					LowCutHz: v["lowcut"], HighCutHz: v["highcut"], Bits: int(v["bits"]), SampleRateHz: v["samplerate"],
					Wobble: v["wobble"], DriveDB: v["drive"], Crackle: v["crackle"], Hiss: v["hiss"]})
			}
		},
	},
	{
		Name: "chorus",
		Doc:  "chorus: several slightly delayed copies whose delay oscillates (thickens, widens in stereo)",
		Params: []Param{
			{Key: "delay", Default: 18, Required: false, Doc: "mean delay in ms, from 1 to 50"},
			{Key: "depth", Default: 3, Required: false, Doc: "modulation amplitude in ms, from 0.01 to 49.5 (never more than delay - 0.5)"},
			{Key: "rate", Default: 0.8, Required: false, Doc: "modulation speed in Hz, from 0.05 to 10"},
			{Key: "voices", Default: 3, Required: false, Doc: "number of voices, from 1 to 6"},
			{Key: "mix", Default: 0.5, Required: false, Doc: "level of the voices, from 0 (no effect) to 1"},
		},
		check: func(v map[string]float64, rate, channels int) error {
			for _, c := range []struct {
				key    string
				lo, hi float64
			}{{"delay", 1, 50}, {"depth", 0.01, 49.5}, {"rate", 0.05, 10}, {"voices", 1, 6}, {"mix", 0, 1}} {
				if v[c.key] < c.lo || v[c.key] > c.hi {
					return fmt.Errorf("%s must be in [%g, %g] (got %g)", c.key, c.lo, c.hi, v[c.key])
				}
			}
			if v["voices"] != math.Trunc(v["voices"]) {
				return fmt.Errorf("voices must be an integer (got %g)", v["voices"])
			}
			if v["depth"] > v["delay"]-0.5 {
				return fmt.Errorf("depth (%g) must not exceed delay - 0.5 (%g)", v["depth"], v["delay"]-0.5)
			}
			return nil
		},
		build: func(v map[string]float64) func(io.Reader, int, int) io.Reader {
			return func(src io.Reader, rate, channels int) io.Reader {
				return audioprofile.Chorus(src, rate, channels, audioprofile.ChorusSettings{DelayMs: v["delay"], DepthMs: v["depth"], RateHz: v["rate"], Voices: int(v["voices"]), Mix: v["mix"]})
			}
		},
	},
	{
		Name: "flanger",
		Doc:  "flanger: a very short copy whose delay oscillates, with feedback (the \"jet plane\" sound)",
		Params: []Param{
			{Key: "delay", Default: 2, Required: false, Doc: "mean delay in ms, from 0.3 to 10"},
			{Key: "depth", Default: 1.5, Required: false, Doc: "modulation amplitude in ms, from 0.01 to 9.8 (never more than delay - 0.2)"},
			{Key: "rate", Default: 0.25, Required: false, Doc: "modulation speed in Hz, from 0.05 to 10"},
			{Key: "feedback", Default: 0.5, Required: false, Doc: "feedback, from -0.95 to 0.95"},
			{Key: "mix", Default: 0.5, Required: false, Doc: "level of the delayed signal, from 0 (no effect) to 1"},
		},
		check: func(v map[string]float64, rate, channels int) error {
			for _, c := range []struct {
				key    string
				lo, hi float64
			}{{"delay", 0.3, 10}, {"depth", 0.01, 9.8}, {"rate", 0.05, 10}, {"feedback", -0.95, 0.95}, {"mix", 0, 1}} {
				if v[c.key] < c.lo || v[c.key] > c.hi {
					return fmt.Errorf("%s must be in [%g, %g] (got %g)", c.key, c.lo, c.hi, v[c.key])
				}
			}
			if v["depth"] > v["delay"]-0.2 {
				return fmt.Errorf("depth (%g) must not exceed delay - 0.2 (%g)", v["depth"], v["delay"]-0.2)
			}
			return nil
		},
		build: func(v map[string]float64) func(io.Reader, int, int) io.Reader {
			return func(src io.Reader, rate, channels int) io.Reader {
				return audioprofile.Flanger(src, rate, channels, audioprofile.FlangerSettings{DelayMs: v["delay"], DepthMs: v["depth"], RateHz: v["rate"], Feedback: v["feedback"], Mix: v["mix"]})
			}
		},
	},
	{
		Name: "delay",
		Doc:  "delay (echo): echoes of the signal, with feedback, treble damping and stereo ping-pong; the tail is cut at the end of the stream",
		Params: []Param{
			{Key: "time", Default: 350, Required: false, Doc: "time between two echoes in ms, from 1 to 2000"},
			{Key: "feedback", Default: 0.4, Required: false, Doc: "share fed back at each echo, from 0 to 0.95"},
			{Key: "mix", Default: 0.3, Required: false, Doc: "level of the echoes, from 0 (no effect) to 1"},
			{Key: "damping", Default: 0, Required: false, Doc: "low-pass in the loop in Hz (0: none): each echo is darker"},
			{Key: "pingpong", Default: 0, Required: false, Doc: "1: the echoes bounce between left and right (stereo), 0: no"},
		},
		check: func(v map[string]float64, rate, channels int) error {
			if v["time"] < 1 || v["time"] > 2000 {
				return fmt.Errorf("time must be in [1, 2000] ms (got %g)", v["time"])
			}
			if v["feedback"] < 0 || v["feedback"] > 0.95 {
				return fmt.Errorf("feedback must be in [0, 0.95] (got %g)", v["feedback"])
			}
			if v["mix"] < 0 || v["mix"] > 1 {
				return fmt.Errorf("mix must be in [0, 1] (got %g)", v["mix"])
			}
			if v["damping"] != 0 && (v["damping"] < 20 || v["damping"] >= float64(rate)/2) {
				return fmt.Errorf("damping must be 0 or in [20, %g[ Hz (got %g)", float64(rate)/2, v["damping"])
			}
			if v["pingpong"] != 0 && v["pingpong"] != 1 {
				return fmt.Errorf("pingpong must be 0 or 1 (got %g)", v["pingpong"])
			}
			return nil
		},
		build: func(v map[string]float64) func(io.Reader, int, int) io.Reader {
			return func(src io.Reader, rate, channels int) io.Reader {
				return audioprofile.Delay(src, rate, channels, audioprofile.DelaySettings{
					TimeMs: v["time"], Feedback: v["feedback"], Mix: v["mix"], DampingHz: v["damping"], PingPong: v["pingpong"] == 1})
			}
		},
	},
	{
		Name: "crossfeed",
		Doc:  "crossfeed for headphones: mixes a little of each channel into the other in the bass (stereo only), mid preserved",
		Params: []Param{
			{Key: "strength", Default: 0.6, Required: false, Doc: "strength, from 0 (no effect) to 1 (bass almost mono)"},
			{Key: "cutoff", Default: 700, Required: false, Doc: "frequency in Hz below which the channels mix"},
			{Key: "delay", Default: 0, Required: false, Doc: "delay of the crossed signal in ms, from 0 to 1 (0.25 gives depth but colors the center)"},
		},
		check: func(v map[string]float64, rate, channels int) error {
			if v["strength"] < 0 || v["strength"] > 1 {
				return fmt.Errorf("strength must be in [0, 1] (got %g)", v["strength"])
			}
			if !(v["cutoff"] > 0) || v["cutoff"] >= float64(rate)/2 {
				return fmt.Errorf("cutoff must be in ]0, %g[ Hz (got %g)", float64(rate)/2, v["cutoff"])
			}
			if v["delay"] < 0 || v["delay"] > 1 {
				return fmt.Errorf("delay must be in [0, 1] ms (got %g)", v["delay"])
			}
			return nil
		},
		build: func(v map[string]float64) func(io.Reader, int, int) io.Reader {
			return func(src io.Reader, rate, channels int) io.Reader {
				return audioprofile.Crossfeed(src, rate, channels, audioprofile.CrossfeedSettings{Strength: v["strength"], CutoffHz: v["cutoff"], DelayMs: v["delay"]})
			}
		},
	},
	{
		Name: "notch",
		Doc:  "narrow notch filter (exact zero at freq, −3 dB width of freq/q): removes a 50 or 60 Hz hum, then its harmonics with other -fx notch",
		Params: []Param{
			{Key: "freq", Default: 0, Required: true, Doc: "removed frequency in Hz"},
			{Key: "q", Default: 10, Required: false, Doc: "quality factor, from 0.1 to 1000: the larger it is, the narrower the band"},
		},
		check: func(v map[string]float64, rate, channels int) error {
			if !(v["freq"] > 0) || v["freq"] >= float64(rate)/2 {
				return fmt.Errorf("freq must be in ]0, %g[ Hz (got %g)", float64(rate)/2, v["freq"])
			}
			if v["q"] < 0.1 || v["q"] > 1000 {
				return fmt.Errorf("q must be in [0.1, 1000] (got %g)", v["q"])
			}
			return nil
		},
		build: func(v map[string]float64) func(io.Reader, int, int) io.Reader {
			return func(src io.Reader, rate, channels int) io.Reader {
				return audioprofile.NotchFilter(src, rate, channels, v["freq"], v["q"])
			}
		},
	},
	{
		Name: "gate",
		Doc:  "gate / downward expander: reduces passages below the threshold (background noise between phrases or notes); ratio 100 = hard gate",
		Params: []Param{
			{Key: "threshold", Default: -50, Required: false, Doc: "threshold in dBFS, from -90 to 0: below it, the signal is reduced"},
			{Key: "ratio", Default: 4, Required: false, Doc: "expansion ratio, from 1 (no effect) to 100 (gate)"},
			{Key: "range", Default: 30, Required: false, Doc: "maximum reduction in dB, from 1 to 90"},
			{Key: "attack", Default: 2, Required: false, Doc: "opening in ms, from 0.05 to 500"},
			{Key: "release", Default: 120, Required: false, Doc: "closing in ms, from 1 to 5000"},
		},
		check: func(v map[string]float64, rate, channels int) error {
			for _, c := range []struct {
				key    string
				lo, hi float64
			}{{"threshold", -90, 0}, {"ratio", 1, 100}, {"range", 1, 90}, {"attack", 0.05, 500}, {"release", 1, 5000}} {
				if v[c.key] < c.lo || v[c.key] > c.hi {
					return fmt.Errorf("%s must be in [%g, %g] (got %g)", c.key, c.lo, c.hi, v[c.key])
				}
			}
			return nil
		},
		build: func(v map[string]float64) func(io.Reader, int, int) io.Reader {
			return func(src io.Reader, rate, channels int) io.Reader {
				return audioprofile.Gate(src, rate, channels, audioprofile.GateSettings{ThresholdDB: v["threshold"], Ratio: v["ratio"], RangeDB: v["range"], AttackMs: v["attack"], ReleaseMs: v["release"]})
			}
		},
	},
	{
		Name: "deess",
		Doc:  "de-esser: attenuates sibilants (above freq) when they exceed the threshold; the threshold is absolute, to be set for each source",
		Params: []Param{
			{Key: "freq", Default: 5000, Required: false, Doc: "split frequency in Hz: what is above it is monitored"},
			{Key: "threshold", Default: -30, Required: false, Doc: "threshold in dBFS, from -80 to 0"},
			{Key: "ratio", Default: 4, Required: false, Doc: "compression ratio of the high band, from 1 (no effect) to 100"},
		},
		check: func(v map[string]float64, rate, channels int) error {
			if !(v["freq"] > 0) || v["freq"] >= float64(rate)/2 {
				return fmt.Errorf("freq must be in ]0, %g[ Hz (got %g)", float64(rate)/2, v["freq"])
			}
			if v["threshold"] < -80 || v["threshold"] > 0 {
				return fmt.Errorf("threshold must be in [-80, 0] dBFS (got %g)", v["threshold"])
			}
			if v["ratio"] < 1 || v["ratio"] > 100 {
				return fmt.Errorf("ratio must be in [1, 100] (got %g)", v["ratio"])
			}
			return nil
		},
		build: func(v map[string]float64) func(io.Reader, int, int) io.Reader {
			return func(src io.Reader, rate, channels int) io.Reader {
				return audioprofile.DeEsser(src, rate, channels, audioprofile.DeEsserSettings{FreqHz: v["freq"], ThresholdDB: v["threshold"], Ratio: v["ratio"]})
			}
		},
	},
	{
		Name: "exciter",
		Doc:  "exciter: adds harmonics to the treble (above freq); they only appear if the treble is strong enough, raise drive to get some on quiet treble",
		Params: []Param{
			{Key: "freq", Default: 3000, Required: false, Doc: "split frequency in Hz: only what is above it is enriched"},
			{Key: "amount", Default: 0.3, Required: false, Doc: "share of harmonics added, from 0 (no effect) to 1"},
			{Key: "drive", Default: 20, Required: false, Doc: "gain pushed into the saturation in dB, from 3 to 24"},
			{Key: "warmth", Default: 0, Required: false, Doc: "asymmetry, from 0 (odd harmonics) to 1 (even ones added)"},
		},
		check: func(v map[string]float64, rate, channels int) error {
			if !(v["freq"] > 0) || v["freq"] >= float64(rate)/2 {
				return fmt.Errorf("freq must be in ]0, %g[ Hz (got %g)", float64(rate)/2, v["freq"])
			}
			for _, k := range []string{"amount", "warmth"} {
				if v[k] < 0 || v[k] > 1 {
					return fmt.Errorf("%s must be in [0, 1] (got %g)", k, v[k])
				}
			}
			if v["drive"] < 3 || v["drive"] > 24 {
				return fmt.Errorf("drive must be in [3, 24] dB (got %g)", v["drive"])
			}
			return nil
		},
		build: func(v map[string]float64) func(io.Reader, int, int) io.Reader {
			return func(src io.Reader, rate, channels int) io.Reader {
				return audioprofile.Exciter(src, rate, channels, audioprofile.ExciterSettings{FreqHz: v["freq"], Amount: v["amount"], DriveDB: v["drive"], Warmth: v["warmth"]})
			}
		},
	},
	{
		Name: "reverb",
		Doc:  "reverb (Freeverb): the tail is cut at the end of the stream, add silence to let it die out",
		Params: []Param{
			{Key: "room", Default: 0.5, Required: false, Doc: "room size, from 0 (small) to 1 (large)"},
			{Key: "damping", Default: 0.5, Required: false, Doc: "treble absorption, from 0 to 1"},
			{Key: "width", Default: 1, Required: false, Doc: "stereo width of the reverb, from 0 (mono) to 1"},
			{Key: "predelay", Default: 0, Required: false, Doc: "delay before the reverb, from 0 to 200 ms"},
			{Key: "mix", Default: 0.25, Required: false, Doc: "share of reverb, from 0 (dry) to 1"},
		},
		check: func(v map[string]float64, rate, channels int) error {
			for _, k := range []string{"room", "damping", "width", "mix"} {
				if v[k] < 0 || v[k] > 1 {
					return fmt.Errorf("%s must be in [0, 1] (got %g)", k, v[k])
				}
			}
			if v["predelay"] < 0 || v["predelay"] > 200 {
				return fmt.Errorf("predelay must be in [0, 200] ms (got %g)", v["predelay"])
			}
			return nil
		},
		build: func(v map[string]float64) func(io.Reader, int, int) io.Reader {
			return func(src io.Reader, rate, channels int) io.Reader {
				return audioprofile.Reverb(src, rate, channels, audioprofile.ReverbSettings{
					RoomSize: v["room"], Damping: v["damping"], Width: v["width"], PreDelayMs: v["predelay"], Mix: v["mix"]})
			}
		},
	},
	{
		Name: "transient",
		Doc:  "transient shaper: boosts or softens the attack and the tail of sounds, without a threshold",
		Params: []Param{
			{Key: "attack", Default: 0, Required: false, Doc: "attack, from -1 (flattened) to 1 (pronounced)"},
			{Key: "sustain", Default: 0, Required: false, Doc: "tail of the sounds, from -1 (shortened) to 1 (lengthened)"},
		},
		check: func(v map[string]float64, rate, channels int) error {
			for _, k := range []string{"attack", "sustain"} {
				if v[k] < -1 || v[k] > 1 {
					return fmt.Errorf("%s must be in [-1, 1] (got %g)", k, v[k])
				}
			}
			return nil
		},
		build: func(v map[string]float64) func(io.Reader, int, int) io.Reader {
			return func(src io.Reader, rate, channels int) io.Reader {
				return audioprofile.TransientShaper(src, rate, channels, audioprofile.TransientSettings{Attack: v["attack"], Sustain: v["sustain"]})
			}
		},
	},
}

func checkFilter(v map[string]float64, rate, channels int) error {
	if !(v["freq"] > 0) || v["freq"] >= float64(rate)/2 {
		return fmt.Errorf("freq must be in ]0, %g[ Hz, half the sample rate (got %g)", float64(rate)/2, v["freq"])
	}
	if o := v["order"]; o != math.Trunc(o) || o < 1 || o > 8 {
		return fmt.Errorf("order must be an integer from 1 to 8 (got %g)", o)
	}
	return nil
}

// Defs returns the effects of the registry, in display order. The list is shared: do not modify it.
func Defs() []Def { return defs }

// Lookup returns the effect of this name (case-insensitive), or nil.
func Lookup(name string) *Def {
	name = strings.ToLower(strings.TrimSpace(name))
	for i := range defs {
		if defs[i].Name == name {
			return &defs[i]
		}
	}
	return nil
}

// Names returns the effect names, in the order of the registry.
func Names() []string {
	names := make([]string, len(defs))
	for i, d := range defs {
		names[i] = d.Name
	}
	return names
}

// Effect is a chosen effect, with all its values: ready to be validated then applied.
type Effect struct {
	Spec string // original text ("delay:time=300"), or the name if built by New
	Def  *Def
	Vals map[string]float64 // a value for each parameter
}

// New builds an effect from named values. Missing parameters take their value from defaults
// (by effect name, then parameter name; nil: none) then their default value; a required parameter that
// nobody supplies is an error. Unknown names and non-finite values are refused. The bounds (Validate)
// are not checked here.
func New(name string, vals map[string]float64, defaults map[string]map[string]float64) (Effect, error) {
	def := Lookup(name)
	if def == nil {
		return Effect{}, fmt.Errorf("fx: unknown effect %q (effects: %s)", strings.TrimSpace(name), strings.Join(Names(), ", "))
	}
	known := map[string]bool{}
	var valid []string
	for _, p := range def.Params {
		known[p.Key] = true
		valid = append(valid, p.Key)
	}
	out := map[string]float64{}
	keys := make([]string, 0, len(vals))
	for k := range vals {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		v := vals[k]
		if !known[k] {
			return Effect{}, fmt.Errorf("fx %s: unknown parameter %q (parameters: %s)", def.Name, k, strings.Join(valid, ", "))
		}
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return Effect{}, fmt.Errorf("fx %s: %s=%v is not a finite number", def.Name, k, v)
		}
		out[k] = v
	}
	for _, p := range def.Params {
		if _, ok := out[p.Key]; ok {
			continue
		}
		if v, ok := defaults[def.Name][p.Key]; ok { // default value from the configuration file
			out[p.Key] = v
			continue
		}
		if p.Required {
			return Effect{}, fmt.Errorf("fx %s: parameter %q is required (example: %s:%s=...)", def.Name, p.Key, def.Name, p.Key)
		}
		out[p.Key] = p.Default
	}
	return Effect{Spec: def.Name, Def: def, Vals: out}, nil
}

// Parse parses "name" or "name:key=value,key=value". defaults gives, per effect, default values
// that replace those of the code (nil: those of the code).
func Parse(spec string, defaults map[string]map[string]float64) (Effect, error) {
	spec = strings.TrimSpace(spec)
	name, rest, hasParams := strings.Cut(spec, ":")
	name = strings.ToLower(strings.TrimSpace(name))
	if Lookup(name) == nil {
		return Effect{}, fmt.Errorf("fx: unknown effect %q (effects: %s)", name, strings.Join(Names(), ", "))
	}
	vals := map[string]float64{}
	if hasParams && strings.TrimSpace(rest) != "" {
		for _, kv := range strings.Split(rest, ",") {
			k, v, ok := strings.Cut(kv, "=")
			k = strings.ToLower(strings.TrimSpace(k))
			if !ok {
				return Effect{}, fmt.Errorf("fx %s: %q is not of the form key=value", name, strings.TrimSpace(kv))
			}
			if _, dup := vals[k]; dup {
				return Effect{}, fmt.Errorf("fx %s: parameter %q given twice", name, k)
			}
			f, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
			if err != nil {
				return Effect{}, fmt.Errorf("fx %s: %s=%q is not a finite number", name, k, strings.TrimSpace(v))
			}
			vals[k] = f
		}
	}
	e, err := New(name, vals, defaults)
	if err != nil {
		return Effect{}, err
	}
	e.Spec = spec
	return e, nil
}

// Validate checks the values for a given sample rate and number of channels.
func (e Effect) Validate(rate, channels int) error {
	if e.Def.check == nil {
		return nil
	}
	if err := e.Def.check(e.Vals, rate, channels); err != nil {
		return fmt.Errorf("fx %s: %w", e.Def.Name, err)
	}
	return nil
}

// Apply wraps src in the effect. The values must have been validated.
func (e Effect) Apply(src io.Reader, rate, channels int) io.Reader {
	return e.Def.build(e.Vals)(src, rate, channels)
}

// Listing describes the effects and their parameters, as text (for a -list-fx option, for example).
func Listing() string {
	var b strings.Builder
	for _, d := range defs {
		fmt.Fprintf(&b, "%-10s %s\n", d.Name, d.Doc)
		for _, p := range d.Params {
			req := fmt.Sprintf("default %g", p.Default)
			if p.Required {
				req = "required"
			}
			fmt.Fprintf(&b, "             %-10s %s (%s)\n", p.Key, p.Doc, req)
		}
	}
	return b.String()
}
