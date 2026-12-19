package audioprofile

import (
	"io"
	"math"
)

// ChorusSettings configures the chorus.
type ChorusSettings struct {
	DelayMs float64 // mean delay of each voice, from 1 to 50 ms; <= 0 → 18
	DepthMs float64 // amplitude of the delay modulation, in ms; <= 0 → 3 (clamped to at most DelayMs − 0.5)
	RateHz  float64 // modulation speed, from 0.05 to 10 Hz; <= 0 → 0.8
	Voices  int     // number of voices, from 1 to 6; <= 0 → 3
	Mix     float64 // level of the voices relative to the dry signal, from 0 (no effect) to 1
}

// FlangerSettings configures the flanger.
type FlangerSettings struct {
	DelayMs  float64 // mean delay, from 0.3 to 10 ms; <= 0 → 2
	DepthMs  float64 // amplitude of the delay modulation, in ms; <= 0 → 1.5 (clamped to at most DelayMs − 0.2)
	RateHz   float64 // modulation speed, from 0.05 to 10 Hz; <= 0 → 0.25
	Feedback float64 // feedback, from −0.95 to 0.95: strengthens the resonance; its sign changes the timbre
	Mix      float64 // level of the delayed signal relative to the dry signal, from 0 (no effect) to 1
}

const (
	defaultChorusDelayMs = 18.0
	defaultChorusDepthMs = 3.0
	defaultChorusRateHz  = 0.8
	defaultChorusVoices  = 3
	maxChorusVoices      = 6
	defaultFlangerDelay  = 2.0
	defaultFlangerDepth  = 1.5
	defaultFlangerRate   = 0.25
	maxModRateHz         = 10.0
	minModRateHz         = 0.05
	stereoLFOOffset      = 0.25 // phase offset of the modulation between two channels (a quarter turn)
)

// Chorus returns a PCM stream (s16le, interleaved) thickened by slightly delayed copies, whose delay
// slowly oscillates: the effect of an ensemble of several instruments, never quite in tune.
//
// Each voice reads the signal at a delay of DelayMs ± DepthMs (sine of frequency RateHz, offset by one
// turn divided by the number of voices); the read interpolates over four points. The varying delay makes
// the pitch vary: the frequency deviation is 2π × RateHz × DepthMs (for example ±1.5% for 0.8 Hz and 3 ms, the default values,
// about 26 cents: reduce DepthMs if that is too much).
// The voices are averaged (adding more does not make the effect stronger) then added to the dry signal:
// output = dry + Mix × average of the voices. In stereo, the modulation of the right channel is offset by a quarter
// turn: the effect widens the image. The dry signal is neither delayed nor modified.
//
// Values are clamped to their bounds (NaN counts as 0, hence as the default value). A soft
// ceiling (knee at 0.8) rounds the peaks. No effect (identical stream) if Mix is zero or if sampleRate <= 0.
func Chorus(src io.Reader, sampleRate, channels int, s ChorusSettings) io.Reader {
	return newChainReader(src, sampleRate, channels, chain{effects: []effectSpec{s}})
}

// Flanger returns a PCM stream (s16le, interleaved) whose sound is mixed with a very short copy (0.3 to 10 ms)
// whose delay oscillates: a comb filter sweeping the spectrum, the "jet plane" sound of the 1970s.
//
// The delayed signal is added to the dry signal (output = dry + Mix × delayed) and fed back with Feedback. A delay
// of τ creates notches at frequencies (k + 1/2)/τ; at Mix = 1, with no feedback or modulation, a tone at 1/(2τ)
// is suppressed by more than 30 dB. Feedback deepens the comb and adds resonance; a
// negative feedback shifts the notches and the peaks. The modulation of the right channel is offset by a quarter turn.
//
// Values are clamped to their bounds (NaN counts as 0). A soft ceiling (knee at 0.8) rounds the
// peaks. No effect (identical stream) if Mix is zero or if sampleRate <= 0.
func Flanger(src io.Reader, sampleRate, channels int, s FlangerSettings) io.Reader {
	return newChainReader(src, sampleRate, channels, chain{effects: []effectSpec{s}})
}

func clampOr(v, def, lo, hi float64) float64 {
	if math.IsNaN(v) || v <= 0 {
		return def
	}
	return math.Max(lo, math.Min(hi, v))
}

func unitMix(v float64) float64 {
	if math.IsNaN(v) {
		return 0
	}
	return math.Max(0, math.Min(1, v))
}

// stage builds the chorus stage (nil if it has no effect).
func (s ChorusSettings) stage(fs float64, channels int) frameStage {
	mix := unitMix(s.Mix)
	if mix == 0 || fs <= 0 || channels < 1 {
		return nil
	}
	delay := clampOr(s.DelayMs, defaultChorusDelayMs, 1, 50)
	depth := math.Min(clampOr(s.DepthMs, defaultChorusDepthMs, 0.01, 50), delay-0.5)
	voices := s.Voices
	if voices <= 0 {
		voices = defaultChorusVoices
	}
	if voices > maxChorusVoices {
		voices = maxChorusVoices
	}
	return newModulation(fs, channels, delay, depth, clampOr(s.RateHz, defaultChorusRateHz, minModRateHz, maxModRateHz), voices, 0, mix)
}

// stage builds the flanger stage (nil if it has no effect).
func (s FlangerSettings) stage(fs float64, channels int) frameStage {
	mix := unitMix(s.Mix)
	if mix == 0 || fs <= 0 || channels < 1 {
		return nil
	}
	delay := clampOr(s.DelayMs, defaultFlangerDelay, 0.3, 10)
	depth := math.Min(clampOr(s.DepthMs, defaultFlangerDepth, 0.01, 10), delay-0.2)
	fb := s.Feedback
	if math.IsNaN(fb) {
		fb = 0
	}
	fb = math.Max(-0.95, math.Min(0.95, fb))
	return newModulation(fs, channels, delay, depth, clampOr(s.RateHz, defaultFlangerRate, minModRateHz, maxModRateHz), 1, fb, mix)
}

// modulation is the stage common to the chorus (several voices, no feedback) and the flanger (one voice, with feedback).
type modulation struct {
	mix, fb      float64
	delaySamples float64
	depthSamples float64
	voices       int
	lines        []*modDelay // one delay line per channel
	lfo          [][]lfo     // lfo[channel][voice]
}

func newModulation(fs float64, channels int, delayMs, depthMs, rateHz float64, voices int, fb, mix float64) *modulation {
	m := &modulation{
		mix: mix, fb: fb, voices: voices,
		delaySamples: delayMs / 1000 * fs, depthSamples: depthMs / 1000 * fs,
	}
	// four-point interpolation needs a delay of at least 2 samples, even at a low sample rate
	m.delaySamples = math.Max(m.delaySamples, 3)
	m.depthSamples = math.Min(m.depthSamples, m.delaySamples-2)
	for ch := 0; ch < channels; ch++ {
		m.lines = append(m.lines, newModDelay(int(math.Ceil(m.delaySamples+m.depthSamples))+4))
		var l []lfo
		for v := 0; v < voices; v++ {
			l = append(l, newLFO(rateHz, fs, float64(v)/float64(voices)+stereoLFOOffset*float64(ch)))
		}
		m.lfo = append(m.lfo, l)
	}
	return m
}

func (m *modulation) apply(frame []float64) {
	for ch := range frame {
		line := m.lines[ch]
		var wet float64
		for v := range m.lfo[ch] {
			d := m.delaySamples + m.depthSamples*m.lfo[ch][v].next()
			wet += line.read(d) // d samples before the one we are about to write
		}
		wet /= float64(m.voices)
		line.push(flushTiny(frame[ch] + m.fb*wet))
		frame[ch] += m.mix * wet
	}
}
