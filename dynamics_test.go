package audioprofile

import (
	"bytes"
	"encoding/binary"
	"io"
	"math"
	"testing"
)

// tone generates n mono samples of a sine of amplitude amp (int16 scale).
func tone(freq, amp float64, fs, n int) []byte {
	buf := new(bytes.Buffer)
	for i := 0; i < n; i++ {
		binary.Write(buf, binary.LittleEndian, int16(amp*math.Sin(2*math.Pi*freq*float64(i)/float64(fs))))
	}
	return buf.Bytes()
}

func dbfs(amp float64) float64 { return 20 * math.Log10(amp/32768) }
func ampOf(dB float64) float64 { return 32768 * math.Pow(10, dB/20) }

// Static curve: below the threshold nothing changes, above it the slope follows the ratio.
func TestCompressorStaticCurve(t *testing.T) {
	const fs = 44100
	c := CompressorSettings{ThresholdDB: -20, Ratio: 4, AttackMs: 1, ReleaseMs: 50}
	for _, tc := range []struct{ inDB, wantGainDB float64 }{
		{-30, 0},  // below the threshold
		{-20, 0},  // at the threshold
		{-12, -6}, // 8 dB above → -8*(1-1/4)
		{-4, -12}, // 16 dB above → -16*(3/4)
	} {
		in := tone(1000, ampOf(tc.inDB), fs, fs)
		out, err := io.ReadAll(Compressor(bytes.NewReader(in), fs, 1, c))
		if err != nil || len(out) != len(in) {
			t.Fatalf("err=%v len=%d/%d", err, len(out), len(in))
		}
		got := 20 * math.Log10(rms(out)/rms(in))
		t.Logf("input %+.0f dBFS: gain %+.2f dB (want %+.1f)", tc.inDB, got, tc.wantGainDB)
		// tolerance: smoothing leaves slightly less reduction between peaks
		if got > tc.wantGainDB+1.5 || got < tc.wantGainDB-0.7 {
			t.Errorf("%+.0f dBFS: gain %+.2f dB, want %+.1f", tc.inDB, got, tc.wantGainDB)
		}
	}
}

func TestCompressorKneeIsSofter(t *testing.T) {
	c := newCompressor(44100, &CompressorSettings{ThresholdDB: -20, Ratio: 4, KneeDB: 10})
	hard := newCompressor(44100, &CompressorSettings{ThresholdDB: -20, Ratio: 4})
	// at the threshold, a soft knee already starts to reduce
	if !(c.reduction(-20) < hard.reduction(-20)-0.5) {
		t.Errorf("soft knee: %.2f dB at the threshold, hard knee: %.2f dB", c.reduction(-20), hard.reduction(-20))
	}
	// the curve is continuous and decreasing around the knee
	prev := 1.0
	for l := -40.0; l <= 0; l += 0.25 {
		r := c.reduction(l)
		if r > prev+1e-9 {
			t.Fatalf("non-decreasing reduction at %.2f dB", l)
		}
		if math.Abs(r-prev) > 0.3 && prev != 1.0 {
			t.Fatalf("jump in reduction at %.2f dB", l)
		}
		prev = r
	}
	// far above the knee: slope of the ratio
	if got := c.reduction(0); math.Abs(got-(-20*0.75)) > 1e-9 {
		t.Errorf("reduction at 0 dBFS: %.2f, want -15", got)
	}
}

// Attack: a strong signal is first barely reduced then the reduction sets in;
// release: after the strong signal ends, the gain rises progressively.
func TestCompressorAttackRelease(t *testing.T) {
	const fs = 44100
	c := CompressorSettings{ThresholdDB: -30, Ratio: 10, AttackMs: 20, ReleaseMs: 200}
	loud := tone(1000, ampOf(-6), fs, fs/2)
	quiet := tone(1000, ampOf(-40), fs, fs/2)
	in := append(append([]byte{}, loud...), quiet...)
	out, _ := io.ReadAll(Compressor(bytes.NewReader(in), fs, 1, c))

	win := func(b, ref []byte, from, to int) float64 { // mean gain (dB) over [from, to) samples
		var so, si float64
		for i := from; i < to; i++ {
			o := float64(int16(binary.LittleEndian.Uint16(b[2*i:])))
			x := float64(int16(binary.LittleEndian.Uint16(ref[2*i:])))
			so += o * o
			si += x * x
		}
		return 10 * math.Log10(so/si)
	}
	ms := func(m float64) int { return int(m / 1000 * fs) }
	start := win(out, in, 0, ms(2))
	settled := win(out, in, ms(300), ms(400))
	tail0 := win(out, in, len(loud)/2, len(loud)/2+ms(20)) // just after the cut
	tail1 := win(out, in, len(loud)/2+ms(400), len(loud)/2+ms(480))
	t.Logf("start %.1f dB, settled %.1f dB; release: %.1f dB then %.1f dB", start, settled, tail0, tail1)
	if !(start > settled+6) {
		t.Errorf("the attack must be progressive (start %.1f, settled %.1f)", start, settled)
	}
	if !(tail0 < tail1-6) {
		t.Errorf("the release must be progressive (%.1f then %.1f)", tail0, tail1)
	}
}

// Linked detection: a loud channel also reduces the other, the L/R ratio is preserved.
func TestCompressorStereoLinked(t *testing.T) {
	const fs = 44100
	l := tone(1000, ampOf(-6), fs, fs)
	r := tone(1000, ampOf(-36), fs, fs)
	in := make([]byte, 0, 2*len(l))
	for i := 0; i < len(l); i += 2 {
		in = append(in, l[i], l[i+1], r[i], r[i+1])
	}
	out, _ := io.ReadAll(Compressor(bytes.NewReader(in), fs, 2, CompressorSettings{ThresholdDB: -20, Ratio: 6, AttackMs: 1}))
	chan2 := func(b []byte, ch int) []byte {
		o := make([]byte, 0, len(b)/2)
		for i := 0; i+3 < len(b); i += 4 {
			o = append(o, b[i+2*ch], b[i+2*ch+1])
		}
		return o
	}
	inRatio := rms(chan2(in, 0)) / rms(chan2(in, 1))
	outRatio := rms(chan2(out, 0)) / rms(chan2(out, 1))
	t.Logf("L/R ratio: %.2f at the input, %.2f at the output", inRatio, outRatio)
	if math.Abs(outRatio-inRatio) > 0.03*inRatio {
		t.Errorf("the stereo image must be preserved (%.2f → %.2f)", inRatio, outRatio)
	}
	if rms(chan2(out, 1)) > 0.8*rms(chan2(in, 1)) {
		t.Error("the weak channel must also be reduced (linked detection)")
	}
}

func TestCompressorMakeupAndIdentity(t *testing.T) {
	const fs = 44100
	in := tone(1000, 3000, fs, 2000)
	out, _ := io.ReadAll(Compressor(bytes.NewReader(in), fs, 1, CompressorSettings{ThresholdDB: -20, Ratio: 1}))
	if !bytes.Equal(in, out) {
		t.Error("ratio 1 without makeup: intact signal expected")
	}
	out, _ = io.ReadAll(Compressor(bytes.NewReader(in), 0, 1, CompressorSettings{ThresholdDB: -20, Ratio: 4}))
	if !bytes.Equal(in, out) {
		t.Error("sampleRate <= 0: intact signal expected")
	}
	// makeup alone: constant gain
	out, _ = io.ReadAll(Compressor(bytes.NewReader(in), fs, 1, CompressorSettings{Ratio: 1, MakeupDB: 6}))
	got := 20 * math.Log10(rms(out)/rms(in))
	if math.Abs(got-6) > 0.05 {
		t.Errorf("makeup: %+.2f dB, want +6", got)
	}
	if newCompressor(fs, nil) != nil || newCompressor(fs, &CompressorSettings{Ratio: math.NaN()}) != nil {
		t.Error("invalid or absent setting: nil expected")
	}
}

func TestCompressorOddChunks(t *testing.T) {
	in := tone(60, 20000, 44100, 2*3001)
	c := CompressorSettings{ThresholdDB: -20, Ratio: 3, KneeDB: 6}
	out, err := io.ReadAll(Compressor(io.MultiReader(bytes.NewReader(in[:7]), bytes.NewReader(in[7:])), 44100, 2, c))
	ref, _ := io.ReadAll(Compressor(bytes.NewReader(in), 44100, 2, c))
	if err != nil || !bytes.Equal(out, ref) {
		t.Fatalf("err=%v: the fragmented read must give the same result", err)
	}
}

func TestScaleCompression(t *testing.T) {
	base := CompressorSettings{ThresholdDB: -20, Ratio: 3, MakeupDB: 4}
	if got := scaleCompression(base, 0); got.Ratio != 1 || got.MakeupDB != 0 {
		t.Errorf("intensity 0: %+v", got)
	}
	if got := scaleCompression(base, 1); got != base {
		t.Errorf("intensity 1: %+v", got)
	}
	if got := scaleCompression(base, 0.5); got.Ratio != 2 || got.MakeupDB != 2 || got.ThresholdDB != -20 {
		t.Errorf("intensity 0.5: %+v", got)
	}
	// beyond 1: the ratio keeps growing, the makeup stays fixed
	if got := scaleCompression(base, 2); got.Ratio != 5 || got.MakeupDB != 4 {
		t.Errorf("intensity 2: %+v", got)
	}
}

// Hard knee: no NaN, including exactly at the threshold (0/0 in a naive knee formula).
func TestCompressorHardKneeNoNaN(t *testing.T) {
	c := newCompressor(44100, &CompressorSettings{ThresholdDB: -20, Ratio: 4})
	for _, l := range []float64{-120, -30, -20.000001, -20, -19.999999, -10, 0} {
		if r := c.reduction(l); math.IsNaN(r) || r > 0 {
			t.Errorf("reduction(%v) = %v", l, r)
		}
	}
	if c.reduction(-20) != 0 || c.reduction(-30) != 0 {
		t.Error("no reduction at or below the threshold with a hard knee")
	}
	// a stream whose level passes exactly through the threshold stays healthy
	frame := []float64{ampOf(-20)}
	for i := 0; i < 1000; i++ {
		c.apply(frame[:1])
		frame[0] = ampOf(-20)
	}
	if math.IsNaN(c.gr) {
		t.Error("the compressor state became NaN")
	}
}

// Rock compresses: compared to Rock without a compressor, the gap between loud
// and quiet signals shrinks.
func TestRockCompressesDynamics(t *testing.T) {
	const fs = 44100
	gap := func() float64 { // gain(weak) - gain(loud), in dB
		level := func(amp float64) float64 {
			in := tone(1000, amp, fs, fs)
			out, _ := io.ReadAll(ApplyProfile(bytes.NewReader(in), fs, 1, Rock, 1))
			return 20 * math.Log10(rms(out)/rms(in))
		}
		return level(ampOf(-40)) - level(ampOf(-6))
	}
	with := gap()
	saved := profileCompression[Rock]
	profileCompression[Rock] = nil
	defer func() { profileCompression[Rock] = saved }()
	without := gap()
	t.Logf("weak/loud gap: %.1f dB with compressor, %.1f dB without", with, without)
	if !(with > without+2) {
		t.Errorf("the compressor must widen the gain gap (%.1f vs %.1f)", with, without)
	}
}
