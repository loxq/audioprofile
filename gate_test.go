package audioprofile

import (
	"bytes"
	"io"
	"math"
	"testing"
	"testing/iotest"
)

func gated(t *testing.T, in []byte, ch int, s GateSettings) []byte {
	t.Helper()
	out, err := io.ReadAll(Gate(bytes.NewReader(in), 44100, ch, s))
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func gateGain(t *testing.T, freq, level float64, s GateSettings) float64 {
	t.Helper()
	const fs = 44100
	in := tone(freq, ampOf(level), fs, 3*fs)
	out := gated(t, in, 1, s)
	return 20 * math.Log10(goertzel(out, freq, fs)/goertzel(in, freq, fs))
}

func TestGateNoEffectIsBitExact(t *testing.T) {
	const fs = 44100
	in := interleave(pluck(fs, -50, 200, 80), pluck(fs, -60, 300, 60))
	for name, s := range map[string]GateSettings{
		"rapport 1":     {ThresholdDB: -40, Ratio: 1},
		"rapport < 1":   {ThresholdDB: -40, Ratio: 0.3},
		"zero ratio":    {ThresholdDB: -40},
		"NaN ratio":     {ThresholdDB: -40, Ratio: math.NaN()},
		"NaN threshold": {ThresholdDB: math.NaN(), Ratio: 4},
		"NaN range":     {ThresholdDB: -40, Ratio: 4, RangeDB: math.NaN()},
		"NaN attack":    {ThresholdDB: -40, Ratio: 4, AttackMs: math.NaN()},
	} {
		if out := gated(t, in, 2, s); !bytes.Equal(in, out) {
			t.Errorf("%s: the signal must stay intact", name)
		}
	}
	if out, _ := io.ReadAll(Gate(bytes.NewReader(in), 0, 2, GateSettings{ThresholdDB: -40, Ratio: 4})); !bytes.Equal(in, out) {
		t.Error("sampleRate 0: the signal must stay intact")
	}
}

// Static curve: nothing above the threshold, a slope of Ratio − 1 below it, a jump-free blend
// across the knee, and a reduction capped at RangeDB.
func TestGateStaticCurve(t *testing.T) {
	g := GateSettings{ThresholdDB: -40, Ratio: 3, RangeDB: 30}.stage(44100, 1).(*gate)
	for _, tc := range []struct{ lvl, want float64 }{
		{-20, 0}, {-40, -1.5 * 0}, {-34, 0},
		{-45, -10}, // 5 dB below the threshold, slope 2 → −10 dB
		{-50, -20}, // 10 dB below the threshold → −20 dB
		{-60, -30}, // 20 dB below the threshold would give −40: capped at RangeDB = 30
		{-100, -30},
	} {
		if tc.lvl == -40 { // at the threshold, in the knee: the exact value comes from the quadratic blend
			if r := g.reduction(tc.lvl); r > 0 || r < -2.5 {
				t.Errorf("at the threshold: %.2f dB, want a small negative", r)
			}
			continue
		}
		if r := g.reduction(tc.lvl); math.Abs(r-tc.want) > 0.01 {
			t.Errorf("level %g dBFS: reduction %.2f dB, want %.2f", tc.lvl, r, tc.want)
		}
	}
	// continuity over the whole axis: no jump of more than 0.1 dB for a 0.05 dB step
	prev := g.reduction(-20)
	for lvl := -20.05; lvl > -80; lvl -= 0.05 {
		r := g.reduction(lvl)
		if math.Abs(r-prev) > 0.25 { // maximum slope of 2 × 0.05 = 0.1 dB per step, with margin
			t.Fatalf("jump of %.2f dB at %.2f dBFS", r-prev, lvl)
		}
		if r > 0 {
			t.Fatalf("positive reduction (%.2f dB) at %.2f dBFS", r, lvl)
		}
		prev = r
	}
}

// Above the threshold, a steady signal is not touched, even in the bass (where the peak
// detector ripples); below it, it is reduced according to the curve, by RangeDB at most.
func TestGateSteadyTones(t *testing.T) {
	s := GateSettings{ThresholdDB: -40, Ratio: 2, RangeDB: 40}
	for _, f := range []float64{40, 50, 100, 1000, 8000} {
		for _, lv := range []float64{-30, -12} {
			if g := gateGain(t, f, lv, s); math.Abs(g) > 0.1 {
				t.Errorf("%g Hz at %g dBFS (above the threshold): %+.2f dB, want intact", f, lv, g)
			}
		}
	}
	// 15 dB below the threshold with a ratio of 2: −15 dB (±2)
	if g := gateGain(t, 1000, -55, s); math.Abs(g+15) > 2 {
		t.Errorf("ratio 2, 15 dB below the threshold: %+.1f dB, want ≈ −15", g)
	}
	// hard gate: reduced by RangeDB (±3)
	if g := gateGain(t, 1000, -60, GateSettings{ThresholdDB: -40, Ratio: 100, RangeDB: 35}); math.Abs(g+35) > 3 {
		t.Errorf("gate: %+.1f dB, want ≈ −35", g)
	}
}

// A gate on simulated speech: loud bursts separated by background noise. The noise is
// reduced between the bursts, the bursts pass intact (after opening), and the shorter
// the attack, the more of the start of the burst gets through.
func TestGateOpensAndCloses(t *testing.T) {
	const fs = 44100
	n := 4 * fs
	sig := make([]float64, n)
	noise := make([]float64, n)
	seed := uint32(3)
	for i := range noise {
		seed = seed*1664525 + 1013904223
		noise[i] = float64(int16(seed>>16)) / 32768 * ampOf(-58) * 1.7 // background noise ≈ −60 dBFS RMS
	}
	for i := range sig {
		sig[i] = noise[i]
		if i%fs >= fs/2 && i%fs < fs/2+fs/4 { // a 250 ms burst every second
			sig[i] += ampOf(-20) * math.Sin(2*math.Pi*500*float64(i)/fs)
		}
	}
	for i := range sig {
		sig[i] = math.Round(sig[i])
	}
	in := interleave(sig)
	s := GateSettings{ThresholdDB: -45, Ratio: 20, RangeDB: 40, AttackMs: 2, ReleaseMs: 80}
	out := floats(gated(t, in, 1, s))
	// noise between the bursts, after closing: reduced by at least 25 dB
	floor := func(sec int) (a, b float64) {
		from, to := sec*fs+fs*95/100, sec*fs+fs*145/100 // from 450 ms after the end of the burst to 50 ms before the next: the gate is closed
		return rmsRange(sig, from, to), rmsRange(out, from, to)
	}
	a, b := floor(1)
	if r := 20 * math.Log10(b/a); r > -25 {
		t.Errorf("background noise between the bursts: %.1f dB, want a reduction of at least 25 dB", r)
	}
	// burst: from 20 to 240 ms after its start, level intact within ±0.5 dB
	b0 := 2*fs + fs/2
	if g := 20 * math.Log10(rmsRange(out, b0+fs/50, b0+fs/4-fs/100)/rmsRange(sig, b0+fs/50, b0+fs/4-fs/100)); math.Abs(g) > 0.5 {
		t.Errorf("burst: %+.2f dB, want intact", g)
	}
	// short attack versus long attack: the start of the burst (first 4 ms) gets through better
	head := func(att float64) float64 {
		o := floats(gated(t, in, 1, GateSettings{ThresholdDB: -45, Ratio: 20, RangeDB: 40, AttackMs: att, ReleaseMs: 80}))
		return 20 * math.Log10(rmsRange(o, b0, b0+fs/250)/rmsRange(sig, b0, b0+fs/250))
	}
	short, long := head(0.5), head(40)
	t.Logf("first 4 ms of the burst: %+.1f dB (attack 0.5 ms), %+.1f dB (attack 40 ms)", short, long)
	if short < long+5 {
		t.Errorf("attack 0.5 ms (%+.1f dB) must let through at least 5 dB more than 40 ms (%+.1f dB)", short, long)
	}
}

// Linked detection: a loud voice on the left keeps the gate open for both channels; weak noise
// alone closes it for both, by the same factor.
func TestGateLinkedStereo(t *testing.T) {
	const fs = 44100
	l := make([]float64, 2*fs)
	r := make([]float64, 2*fs)
	for i := range l {
		r[i] = math.Round(ampOf(-52) * math.Sin(2*math.Pi*700*float64(i)/fs)) // weak, below the threshold
		if i < fs {
			l[i] = math.Round(ampOf(-15) * math.Sin(2*math.Pi*300*float64(i)/fs)) // loud during the first second
		}
	}
	out := gated(t, interleave(l, r), 2, GateSettings{ThresholdDB: -40, Ratio: 50, RangeDB: 40, ReleaseMs: 50})
	ro := floats(monoOf(out, 1))
	first := 20 * math.Log10(rmsRange(ro, fs/5, fs*9/10)/rmsRange(r, fs/5, fs*9/10))            // during the left voice
	second := 20 * math.Log10(rmsRange(ro, fs*13/10, fs*19/10)/rmsRange(r, fs*13/10, fs*19/10)) // after
	if math.Abs(first) > 0.3 || second > -25 {
		t.Errorf("right channel: %+.2f dB during the left voice (want intact), %+.1f dB after (want reduced)", first, second)
	}
}

func TestGateSilenceClampAndStreaming(t *testing.T) {
	const fs = 44100
	silence := make([]byte, 4*fs)
	if o := gated(t, silence, 2, GateSettings{ThresholdDB: -40, Ratio: 10}); !bytes.Equal(o, silence) {
		t.Error("silence must stay silence")
	}
	in := interleave(pluck(fs, -30, 200, 150)[:30000], pluck(fs, -38, 300, 120)[:30000])
	if !bytes.Equal(gated(t, in, 2, GateSettings{ThresholdDB: -40, Ratio: 1e6, RangeDB: 1e6}), gated(t, in, 2, GateSettings{ThresholdDB: -40, Ratio: maxRatio, RangeDB: maxGateRangeDB})) {
		t.Error("out-of-bounds ratio and range must be clamped")
	}
	s := GateSettings{ThresholdDB: -35, Ratio: 6, RangeDB: 30}
	want := gated(t, in, 2, s)
	if len(want) != len(in) || bytes.Equal(want, in) {
		t.Fatalf("length %d/%d, identique=%v", len(want), len(in), bytes.Equal(want, in))
	}
	got, err := io.ReadAll(iotest.OneByteReader(Gate(bytes.NewReader(in), fs, 2, s)))
	if err != nil || !bytes.Equal(got, want) {
		t.Errorf("the fragmented read must give the same result (err=%v)", err)
	}
}
