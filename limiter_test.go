package audioprofile

import (
	"bytes"
	"encoding/binary"
	"io"
	"math"
	"testing"
	"testing/iotest"
)

func runLim(t *testing.T, in []byte, ch int, s LimiterSettings) []byte {
	t.Helper()
	out, err := io.ReadAll(Limiter(bytes.NewReader(in), 44100, ch, s))
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func samples(b []byte) []int16 {
	out := make([]int16, len(b)/2)
	for i := range out {
		out[i] = int16(binary.LittleEndian.Uint16(b[2*i:]))
	}
	return out
}

func pcm16(v []int16) []byte {
	b := make([]byte, 2*len(v))
	for i, x := range v {
		binary.LittleEndian.PutUint16(b[2*i:], uint16(x))
	}
	return b
}

func maxAbs(v []int16) float64 {
	m := 0.0
	for _, x := range v {
		m = math.Max(m, math.Abs(float64(x)))
	}
	return m
}

// ceilingAmp is the sample ceiling (int16 scale) for a ceiling in dBFS.
func ceilingAmp(dB float64) float64 { return math.Min(32767, ampOf(dB)) }

// Under the ceiling, the signal comes out bit-for-bit identical, with the same
// length: the internal delay is entirely made up.
func TestLimiterBelowCeilingIsBitExact(t *testing.T) {
	const fs = 44100
	in := tone(440, ampOf(-6), fs, fs)
	out := runLim(t, in, 1, LimiterSettings{CeilingDB: -1})
	if !bytes.Equal(in, out) {
		t.Error("a signal under the ceiling must stay intact")
	}
	st := stereoPCM(fs, sineFn(300, ampOf(-8), fs), sineFn(900, ampOf(-3), fs))
	if out := runLim(t, st, 2, LimiterSettings{CeilingDB: -1}); !bytes.Equal(st, out) {
		t.Error("stereo under the ceiling: the signal must stay intact")
	}
}

// An impulse is returned at the frame where it was received, and inputs
// shorter than the look-ahead keep their length.
func TestLimiterKeepsAlignmentAndLength(t *testing.T) {
	for _, n := range []int{1, 7, 50, 220, 221, 222, 1000} {
		v := make([]int16, n)
		k := n / 2
		v[k] = 12345
		out := samples(runLim(t, pcm16(v), 1, LimiterSettings{CeilingDB: -1}))
		if len(out) != n {
			t.Fatalf("n=%d: length %d", n, len(out))
		}
		if out[k] != 12345 {
			t.Errorf("n=%d: impulse at frame %d = %d, want 12345", n, k, out[k])
		}
	}
	if out := runLim(t, nil, 1, LimiterSettings{}); len(out) != 0 {
		t.Errorf("empty input: %d bytes", len(out))
	}
}

// No peak exceeds the ceiling, even on a full-scale signal from
// the first sample, loud noise or a sudden burst.
func TestLimiterNeverExceedsCeiling(t *testing.T) {
	const fs = 44100
	burst := make([]int16, fs)
	for i := range burst {
		if i >= fs/2 && i < fs/2+300 {
			burst[i] = int16(32000 * math.Sin(2*math.Pi*3000*float64(i)/fs)) // sudden burst
		} else {
			burst[i] = int16(1000 * math.Sin(2*math.Pi*200*float64(i)/fs))
		}
	}
	noise := make([]int16, fs)
	seed := uint32(1)
	for i := range noise {
		seed = seed*1664525 + 1013904223
		noise[i] = int16(seed >> 16) // full-scale white noise
	}
	for name, in := range map[string][]int16{
		"loud sine from the start": samples(tone(1000, 32767, fs, fs)),
		"sudden burst":             burst,
		"full-scale noise":         noise,
	} {
		for _, c := range []float64{0, -1, -6, -20} {
			out := samples(runLim(t, pcm16(in), 1, LimiterSettings{CeilingDB: c}))
			if got, max := maxAbs(out), ceilingAmp(c)+0.5; got > max {
				t.Errorf("%s, ceiling %g dB: peak %.0f > %.1f", name, c, got, max)
			}
		}
	}
}

// The look-ahead: the reduction starts before the burst, and the level returns
// after the release.
func TestLimiterLooksAhead(t *testing.T) {
	const fs = 44100
	const onset = fs / 2
	in := make([]int16, 2*fs)
	for i := range in {
		in[i] = int16(4000 * math.Sin(2*math.Pi*500*float64(i)/fs))
		if i >= onset && i < onset+2000 {
			in[i] = int16(30000 * math.Sin(2*math.Pi*500*float64(i)/fs))
		}
	}
	lim := LimiterSettings{CeilingDB: -6, LookaheadMs: 5, ReleaseMs: 100}
	out := samples(runLim(t, pcm16(in), 1, lim))

	peakIn := func(v []int16, a, b int) float64 { return maxAbs(v[a:b]) }
	before := peakIn(out, onset-100, onset) / peakIn(in, onset-100, onset) // 2 ms before the burst
	if before > 0.95 {
		t.Errorf("the reduction must start before the burst: gain %.2f 2 ms before", before)
	}
	if got, max := maxAbs(out), ceilingAmp(-6)+0.5; got > max {
		t.Errorf("peak %.0f > %.1f", got, max)
	}
	// 5 release constants after the end of the burst: level back to within ±0.5 dB
	end := onset + 2000 + 5*fs/10
	after := peakIn(out, end, end+400) / peakIn(in, end, end+400)
	if math.Abs(20*math.Log10(after)) > 0.5 {
		t.Errorf("after the release, gain %.2f dB", 20*math.Log10(after))
	}
	// and the ramp does not eat into the burst more than necessary: the output peak reaches the ceiling
	if got := maxAbs(out[onset : onset+2000]); got < ceilingAmp(-6)*0.9 {
		t.Errorf("burst attenuated too much: peak %.0f for a ceiling of %.0f", got, ceilingAmp(-6))
	}
}

// Linked detection: a peak on a single channel reduces both the same way.
func TestLimiterLinkedStereo(t *testing.T) {
	const fs = 44100
	in := stereoPCM(fs, sineFn(500, 30000, fs), sineFn(500, 3000, fs))
	out := runLim(t, in, 2, LimiterSettings{CeilingDB: -6})
	l, r := channel(out, 0), channel(out, 1)
	li, ri := channel(in, 0), channel(in, 1)
	a := maxAbs(l[fs/2:]) / maxAbs(li[fs/2:])
	b := maxAbs(r[fs/2:]) / maxAbs(ri[fs/2:])
	if a > 0.6 || math.Abs(a-b) > 0.01 {
		t.Errorf("left gain %.3f and right %.3f: strong, identical reduction expected", a, b)
	}
}

// Byte-by-byte read, and a source that returns data and EOF together: the final flush
// and the incomplete frames behave as with a simple read.
func TestLimiterStreaming(t *testing.T) {
	const fs = 44100
	in := stereoPCM(6000, sineFn(700, 32000, fs), sineFn(1100, 20000, fs))
	s := LimiterSettings{CeilingDB: -3, LookaheadMs: 2}
	want := runLim(t, in, 2, s)
	if len(want) != len(in) {
		t.Fatalf("length %d, want %d", len(want), len(in))
	}
	if bytes.Equal(want, in) {
		t.Fatal("the limiter must act on this signal")
	}
	for name, r := range map[string]io.Reader{
		"byte by byte":      iotest.OneByteReader(Limiter(bytes.NewReader(in), fs, 2, s)),
		"data + EOF":        Limiter(iotest.DataErrReader(bytes.NewReader(in)), fs, 2, s),
		"fragmented source": Limiter(iotest.OneByteReader(bytes.NewReader(in)), fs, 2, s),
	} {
		got, err := io.ReadAll(r)
		if err != nil || !bytes.Equal(got, want) {
			t.Errorf("%s: different result (err=%v, %d bytes)", name, err, len(got))
		}
	}
	// an incomplete frame at the end of the stream is ignored, as with the other effects
	got := runLim(t, append(append([]byte{}, in...), 1, 2, 3), 2, s)
	if !bytes.Equal(got, want) {
		t.Error("extra bytes at the end of the stream: the output must stay that of the complete frames")
	}
}

func TestLimiterSilenceAndInvalid(t *testing.T) {
	const fs = 44100
	silence := make([]byte, 4*fs)
	if out := runLim(t, silence, 2, LimiterSettings{CeilingDB: -1}); !bytes.Equal(out, silence) {
		t.Error("silence must stay exactly silent")
	}
	hot := tone(1000, 32000, fs, 4000)
	for name, s := range map[string]LimiterSettings{
		"NaN ceiling":    {CeilingDB: math.NaN()},
		"NaN look-ahead": {LookaheadMs: math.NaN()},
		"NaN release":    {ReleaseMs: math.NaN()},
	} {
		if out := runLim(t, hot, 1, s); !bytes.Equal(out, hot) {
			t.Errorf("%s: the signal must stay intact", name)
		}
	}
	if out, _ := io.ReadAll(Limiter(bytes.NewReader(hot), 0, 1, LimiterSettings{})); !bytes.Equal(out, hot) {
		t.Error("sampleRate 0: the signal must stay intact")
	}
	// out-of-bounds values: clamped to the limits, no panic
	out := samples(runLim(t, hot, 1, LimiterSettings{CeilingDB: -100, LookaheadMs: 9999, ReleaseMs: -5}))
	if got, max := maxAbs(out), ceilingAmp(minCeilingDB)+0.5; got > max {
		t.Errorf("ceiling clamped to %g dB: peak %.0f > %.1f", minCeilingDB, got, max)
	}
}

// Over a long duration, the running average does not drift: after several
// recomputation periods, the ceiling still holds and the weak signal stays intact.
func TestLimiterLongRunStaysExact(t *testing.T) {
	const fs = 44100
	n := 3 * limiterResync
	v := make([]int16, n)
	for i := range v {
		v[i] = int16(2000 * math.Sin(2*math.Pi*300*float64(i)/fs))
		if i%20000 < 50 { // a brief regular peak
			v[i] = 32000
		}
	}
	out := samples(runLim(t, pcm16(v), 1, LimiterSettings{CeilingDB: -3}))
	if got, max := maxAbs(out), ceilingAmp(-3)+0.5; got > max {
		t.Errorf("peak %.0f > %.1f", got, max)
	}
	// far from the peaks (10,000 frames later), the signal is back to within ±0.3 dB
	i := n - 5000
	a, b := maxAbs(out[i:i+200]), maxAbs(v[i:i+200])
	if math.Abs(20*math.Log10(a/b)) > 0.3 {
		t.Errorf("final level %.2f dB", 20*math.Log10(a/b))
	}
}

// The reduction is a ramp spread over the look-ahead, not a step: on a continuous
// step input, the gain never changes by more than (1 − final gain) / D per frame.
func TestLimiterRampIsGradual(t *testing.T) {
	const fs = 44100
	const d = 220 // 5 ms at 44.1 kHz
	const step = 6000
	in := make([]int16, 2000)
	for i := range in {
		in[i] = 4000
		if i >= step/10 {
			in[i] = 20000
		}
	}
	out := samples(runLim(t, pcm16(in), 1, LimiterSettings{CeilingDB: -6, LookaheadMs: 5, ReleaseMs: 100}))
	final := ceilingAmp(-6) / 20000 // gain needed on the step
	worst, steps := 0.0, 0
	prev := float64(out[0]) / float64(in[0])
	for i := 1; i < len(out); i++ {
		g := float64(out[i]) / float64(in[i])
		worst = math.Max(worst, math.Abs(g-prev))
		if g != prev {
			steps++
		}
		prev = g
	}
	if limit := (1 - final) / d * 1.5; worst > limit {
		t.Errorf("maximum gain variation %.4f per frame > %.4f: the reduction must be a ramp", worst, limit)
	}
	if steps < d/2 {
		t.Errorf("the ramp only spreads over %d frames, want ≈ %d", steps, d)
	}
	if got := float64(out[len(out)-1]); math.Abs(got-ceilingAmp(-6)) > 2 {
		t.Errorf("final level %.0f, want the ceiling %.0f", got, ceilingAmp(-6))
	}
}
