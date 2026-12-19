package audioprofile

import (
	"bytes"
	"io"
	"math"
	"testing"
	"testing/iotest"
)

func deEss(t *testing.T, in []byte, ch int, s DeEsserSettings) []byte {
	t.Helper()
	out, err := io.ReadAll(DeEsser(bytes.NewReader(in), 44100, ch, s))
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// mixTones: sum of sines (freq, dBFS level), mono, with a start and an end in frames.
func burstTones(fs, n int, tones ...[3]float64) []float64 { // {freq, dBFS, ...}
	out := make([]float64, n)
	for _, tn := range tones {
		for i := range out {
			out[i] += ampOf(tn[1]) * math.Sin(2*math.Pi*tn[0]*float64(i)/float64(fs))
		}
	}
	for i := range out {
		out[i] = math.Round(out[i])
	}
	return out
}

func levelAt(pcm []byte, freq float64, fs int) float64 {
	return 20 * math.Log10(goertzel(pcm, freq, fs)/32768)
}

func TestDeEsserNoEffectIsBitExact(t *testing.T) {
	const fs = 44100
	in := interleave(burstTones(fs, fs, [3]float64{7000, -12, 0}))
	for name, s := range map[string]DeEsserSettings{
		"rapport 1":     {ThresholdDB: -30, Ratio: 1},
		"rapport < 1":   {ThresholdDB: -30, Ratio: 0.5},
		"zero ratio":    {ThresholdDB: -30},
		"NaN ratio":     {ThresholdDB: -30, Ratio: math.NaN()},
		"NaN threshold": {ThresholdDB: math.NaN(), Ratio: 4},
		"Nyquist split": {FreqHz: 22050, ThresholdDB: -30, Ratio: 4},
		"NaN split":     {FreqHz: math.NaN(), ThresholdDB: -30, Ratio: 4},
	} {
		if out := deEss(t, in, 1, s); !bytes.Equal(in, out) {
			t.Errorf("%s: the signal must stay intact", name)
		}
	}
	if out, _ := io.ReadAll(DeEsser(bytes.NewReader(in), 0, 1, DeEsserSettings{ThresholdDB: -30, Ratio: 4})); !bytes.Equal(in, out) {
		t.Error("sampleRate 0: the signal must stay intact")
	}
}

// A sibilant (7 kHz, loud) is reduced; a low note playing underneath is not touched,
// neither before, during nor after the sibilant.
func TestDeEsserReducesSibilanceOnly(t *testing.T) {
	const fs = 44100
	n := 3 * fs
	bass := burstTones(fs, n, [3]float64{500, -20, 0})
	sib := burstTones(fs, n, [3]float64{7000, -12, 0})
	mix := make([]float64, n)
	for i := range mix {
		mix[i] = bass[i]
		if i >= fs && i < fs+fs/2 { // 0.5 s sibilant in the middle
			mix[i] += sib[i]
		}
	}
	in := interleave(mix)
	out := deEss(t, in, 1, DeEsserSettings{ThresholdDB: -30, Ratio: 8})
	win := func(pcm []byte, from, to int) []byte { return pcm[2*from : 2*to] }
	during := [2]int{fs + fs/10, fs + fs/2 - fs/20}
	redu := levelAt(win(out, during[0], during[1]), 7000, fs) - levelAt(win(in, during[0], during[1]), 7000, fs)
	if redu > -6 {
		t.Errorf("sibilant: %+.1f dB, want a reduction of more than 6 dB", redu)
	}
	for name, w := range map[string][2]int{"before": {fs / 5, fs - fs/5}, "during": during, "after": {fs + fs, 3*fs - fs/10}} {
		g := levelAt(win(out, w[0], w[1]), 500, fs) - levelAt(win(in, w[0], w[1]), 500, fs)
		if math.Abs(g) > 0.3 {
			t.Errorf("500 Hz note %s the sibilant: %+.2f dB, want unchanged (±0.3)", name, g)
		}
	}
	// the gain comes back after the sibilant: 7 kHz under the threshold (−45 dBFS) passes through within ±0.3 dB
	quiet := interleave(burstTones(fs, fs, [3]float64{7000, -45, 0}))
	qo := deEss(t, quiet, 1, DeEsserSettings{ThresholdDB: -30, Ratio: 8})
	if g := levelAt(win(qo, fs/4, fs), 7000, fs) - levelAt(win(quiet, fs/4, fs), 7000, fs); math.Abs(g) > 0.3 {
		t.Errorf("7 kHz under the threshold: %+.2f dB, want unchanged (±0.3)", g)
	}
	t.Logf("sibilant: %+.1f dB", redu)
}

// The threshold and the ratio set the reduction; the split frequency decides what is monitored.
func TestDeEsserSettings(t *testing.T) {
	const fs = 44100
	in := interleave(burstTones(fs, 2*fs, [3]float64{7000, -14, 0}))
	level := func(s DeEsserSettings) float64 {
		return levelAt(deEss(t, in, 1, s)[2*fs/2:], 7000, fs) - levelAt(in[2*fs/2:], 7000, fs)
	}
	// higher ratio → more reduction; higher threshold → less reduction
	r2, r8 := level(DeEsserSettings{ThresholdDB: -30, Ratio: 2}), level(DeEsserSettings{ThresholdDB: -30, Ratio: 8})
	lo, hi := level(DeEsserSettings{ThresholdDB: -40, Ratio: 4}), level(DeEsserSettings{ThresholdDB: -20, Ratio: 4})
	if !(r8 < r2-2) || !(lo < hi-2) {
		t.Errorf("ratio 2 / 8: %+.1f / %+.1f dB; threshold −40 / −20: %+.1f / %+.1f dB", r2, r8, lo, hi)
	}
	// split above 7 kHz: the sibilant is in the low band, hence intact
	if g := level(DeEsserSettings{FreqHz: 12000, ThresholdDB: -40, Ratio: 8}); math.Abs(g) > 0.5 {
		t.Errorf("split at 12 kHz: 7 kHz modified by %+.2f dB, want unchanged", g)
	}
	// default value of the frequency: 5 kHz
	if a, b := level(DeEsserSettings{ThresholdDB: -30, Ratio: 4}), level(DeEsserSettings{FreqHz: 5000, ThresholdDB: -30, Ratio: 4}); a != b {
		t.Errorf("FreqHz 0 must be 5000: %+.3f versus %+.3f", a, b)
	}
}

// Linked detection: a sibilant on a single channel reduces both channels the same way.
func TestDeEsserLinkedStereo(t *testing.T) {
	const fs = 44100
	n := fs
	left := burstTones(fs, n, [3]float64{7000, -12, 0})
	right := burstTones(fs, n, [3]float64{7000, -40, 0}) // same frequency, much weaker
	in := interleave(left, right)
	out := deEss(t, in, 2, DeEsserSettings{ThresholdDB: -30, Ratio: 8})
	l, r := monoOf(out, 0), monoOf(out, 1)
	li, ri := monoOf(in, 0), monoOf(in, 1)
	gl := levelAt(l[2*fs/2:], 7000, fs) - levelAt(li[2*fs/2:], 7000, fs)
	gr := levelAt(r[2*fs/2:], 7000, fs) - levelAt(ri[2*fs/2:], 7000, fs)
	if gl > -4 || math.Abs(gl-gr) > 0.3 {
		t.Errorf("left gain %.2f dB, right %.2f dB: strong, identical reduction expected", gl, gr)
	}
}

func TestDeEsserStreaming(t *testing.T) {
	const fs = 44100
	s := DeEsserSettings{ThresholdDB: -30, Ratio: 5}
	in := interleave(burstTones(fs, 20000, [3]float64{7000, -12, 0}, [3]float64{400, -22, 0}),
		burstTones(fs, 20000, [3]float64{6500, -14, 0}, [3]float64{300, -20, 0}))
	want := deEss(t, in, 2, s)
	if len(want) != len(in) || bytes.Equal(want, in) {
		t.Fatalf("length %d/%d, identique=%v", len(want), len(in), bytes.Equal(want, in))
	}
	got, err := io.ReadAll(iotest.OneByteReader(DeEsser(bytes.NewReader(in), fs, 2, s)))
	if err != nil || !bytes.Equal(got, want) {
		t.Errorf("the fragmented read must give the same result (err=%v)", err)
	}
}
