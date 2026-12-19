package audioprofile

import (
	"bytes"
	"math"
	"testing"
)

// constPCM returns n mono frames of a constant value.
func constPCM(v int16, n int) []byte {
	b := make([]byte, 0, 2*n)
	for i := 0; i < n; i++ {
		b = append(b, byte(uint16(v)), byte(uint16(v)>>8))
	}
	return b
}

func TestRMSLevel(t *testing.T) {
	const fs = 44100
	sin := tone(1000, 10000, fs, fs)
	want := 20 * math.Log10(10000/math.Sqrt2/32768)
	if got := rmsLevelDB(sin, fs, 1); math.Abs(got-want) > 0.05 {
		t.Errorf("level %.3f dB, want %.3f", got, want)
	}
	// a long digital silence does not pull the measurement down
	padded := append(append([]byte{}, sin...), make([]byte, 4*fs)...)
	if got := rmsLevelDB(padded, fs, 1); math.Abs(got-want) > 0.05 {
		t.Errorf("with silence: %.3f dB, want %.3f", got, want)
	}
	if got := rmsLevelDB(make([]byte, 2*fs), fs, 1); got != silenceLevelDB {
		t.Errorf("silence: %.1f, want %.1f", got, silenceLevelDB)
	}
	if rmsLevelDB(sin, 0, 1) != silenceLevelDB || rmsLevelDB(sin, fs, 0) != silenceLevelDB || rmsLevelDB(nil, fs, 1) != silenceLevelDB {
		t.Error("invalid parameters or empty stream: silenceLevelDB expected")
	}
}

func TestMatchGains(t *testing.T) {
	const fs = 44100
	quiet := tone(1000, ampOf(-20), fs, fs)
	loud := tone(1000, ampOf(-14), fs, fs)
	for name, tc := range map[string]struct {
		orig, proc   []byte
		wantO, wantP float64
	}{
		"processed louder": {quiet, loud, 0, -6},
		"original louder":  {loud, quiet, -6, 0},
		"equal levels":     {quiet, quiet, 0, 0},
		"silence":          {quiet, make([]byte, len(quiet)), 0, 0},
	} {
		gO, gP := MatchGains(tc.orig, tc.proc, fs, 1)
		if math.Abs(gO-tc.wantO) > 0.05 || math.Abs(gP-tc.wantP) > 0.05 {
			t.Errorf("%s: gains (%.2f, %.2f), want (%.0f, %.0f)", name, gO, gP, tc.wantO, tc.wantP)
		}
		if gO > 0 || gP > 0 {
			t.Errorf("%s: a positive gain would risk clipping", name)
		}
	}
	// once applied, the levels are equal
	gO, gP := MatchGains(quiet, loud, fs, 1)
	lo := measure(t, ApplyGain(quiet, gO), fs, 1).IntegratedLUFS
	lp := measure(t, ApplyGain(loud, gP), fs, 1).IntegratedLUFS
	if math.Abs(lo-lp) > 0.05 {
		t.Errorf("loudness after gain: %.3f and %.3f LUFS", lo, lp)
	}
}

// The measurement is K-weighted loudness, not RMS level: at equal RMS level, a
// bass signal (barely audible) is less "loud" than a 3 kHz signal, and the gain accounts for it.
func TestMatchGainsUsesLoudnessNotRMS(t *testing.T) {
	const fs = 44100
	bass := tone(40, ampOf(-20), fs, 2*fs)
	mid := tone(3000, ampOf(-20), fs, 2*fs)
	if r1, r2 := rmsLevelDB(bass, fs, 1), rmsLevelDB(mid, fs, 1); math.Abs(r1-r2) > 0.05 {
		t.Fatalf("control: RMS levels %.2f and %.2f dB, expected equal", r1, r2)
	}
	gO, gP := MatchGains(bass, mid, fs, 1)
	if gO != 0 || gP > -3 {
		t.Errorf("bass (original) and 3 kHz (processed) at the same RMS level: gains (%.2f, %.2f), the 3 kHz must be attenuated by at least 3 dB", gO, gP)
	}
}

// Less than 400 ms: no integrated loudness, falls back on the RMS level.
func TestMatchGainsShortExcerptFallsBackToRMS(t *testing.T) {
	const fs = 44100
	a := tone(1000, ampOf(-20), fs, fs/4)
	b := tone(1000, ampOf(-14), fs, fs/4)
	if gO, gP := MatchGains(a, b, fs, 1); gO != 0 || math.Abs(gP+6) > 0.1 {
		t.Errorf("gains (%.2f, %.2f), want (0, -6)", gO, gP)
	}
}

func TestApplyGain(t *testing.T) {
	in := constPCM(1000, 10)
	if out := ApplyGain(in, 0); !bytes.Equal(out, in) {
		t.Error("0 dB must leave the signal identical")
	}
	if out := ApplyGain(in, math.NaN()); !bytes.Equal(out, in) {
		t.Error("NaN must leave the signal identical")
	}
	if got := samples(ApplyGain(in, -20*math.Log10(2)))[0]; got != 500 {
		t.Errorf("-6.02 dB: %d, want 500", got)
	}
	if got := samples(ApplyGain(constPCM(30000, 4), 20))[0]; got != 32767 {
		t.Errorf("+20 dB: %d, want clipping at 32767", got)
	}
	if got := samples(ApplyGain(constPCM(-30000, 4), 20))[0]; got != -32768 {
		t.Errorf("+20 dB: %d, want clipping at -32768", got)
	}
	if out := ApplyGain(append(append([]byte{}, in...), 7), -3); len(out) != len(in) {
		t.Errorf("the lone byte at the end of the stream must be ignored (%d bytes)", len(out))
	}
	if &ApplyGain(in, 0)[0] == &in[0] {
		t.Error("ApplyGain must return a copy")
	}
}

// 1000 frames per second and a 15 ms crossfade (15 frames, from -7 to +8 around the boundary).
const altFS, altSeg, altFade, altHalf = 1000, 1000, 15, 7

func TestAlternateSegmentsAndFades(t *testing.T) {
	const n = 3500 // 3 and a half segments: the last one is partial
	a, b := constPCM(1000, n), constPCM(5000, n)
	out := samples(Alternate(a, b, altFS, 1, 1))
	if len(out) != n {
		t.Fatalf("length %d, want %d", len(out), n)
	}
	for i, v := range out {
		k := i / altSeg
		inWindow := false
		for m := 1; m <= 3; m++ {
			if i >= m*altSeg-altHalf && i < m*altSeg+altFade-altHalf {
				inWindow = true
			}
		}
		if inWindow {
			continue
		}
		want := int16(1000)
		if k%2 == 1 {
			want = 5000
		}
		if v != want {
			t.Fatalf("frame %d (segment %d): %d, want %d (outside the fade: the source must be pure)", i, k, v, want)
		}
	}
	// the first segment starts with A, the first crossfade goes from A to B, linearly
	if out[0] != 1000 {
		t.Errorf("the first frame must be A (%d)", out[0])
	}
	prev := int16(1000)
	for i := altSeg - altHalf; i < altSeg+altFade-altHalf; i++ {
		if out[i] <= prev {
			t.Fatalf("fade A→B: not strictly increasing at frame %d (%d ≤ %d)", i, out[i], prev)
		}
		if step := out[i] - prev; i > altSeg-altHalf && math.Abs(float64(step)-4000.0/altFade) > 2 {
			t.Fatalf("non-linear fade at frame %d: step of %d, want ≈ %.0f", i, step, 4000.0/altFade)
		}
		prev = out[i]
	}
	// fade B→A: strictly decreasing
	prev = 5000
	for i := 2*altSeg - altHalf; i < 2*altSeg+altFade-altHalf; i++ {
		if out[i] >= prev {
			t.Fatalf("fade B→A: not strictly decreasing at frame %d", i)
		}
		prev = out[i]
	}
}

// Two identical streams: the constant-gain crossfade changes nothing, bit for bit.
func TestAlternateIdenticalSourcesAreBitExact(t *testing.T) {
	const fs = 44100
	a := tone(440, 12000, fs, 3*fs)
	for _, seg := range []float64{0.01, 0.5, 1} {
		if out := Alternate(a, a, fs, 1, seg); !bytes.Equal(out, a) {
			t.Errorf("%g s segments: two identical streams must come out identical", seg)
		}
	}
	st := stereoPCM(5000, sineFn(300, 9000, fs), sineFn(700, 4000, fs))
	if out := Alternate(st, st, fs, 2, 0.05); !bytes.Equal(out, st) {
		t.Error("stereo: two identical streams must come out identical")
	}
}

// In stereo, the two channels stay interleaved in the crossfade and in the segments.
func TestAlternateStereoInterleaving(t *testing.T) {
	const n = 3000
	a := stereoPCM(n, func(int) float64 { return 1000 }, func(int) float64 { return -1000 })
	b := stereoPCM(n, func(int) float64 { return 5000 }, func(int) float64 { return -5000 })
	out := Alternate(a, b, altFS, 2, 1)
	if len(out) != len(a) {
		t.Fatalf("length %d, want %d", len(out), len(a))
	}
	l, r := channel(out, 0), channel(out, 1)
	for i := range l {
		if l[i] != -r[i] {
			t.Fatalf("frame %d: left %d, right %d, they must stay opposite (interleaving)", i, l[i], r[i])
		}
	}
	if l[500] != 1000 || l[1500] != 5000 || l[2500] != 1000 {
		t.Errorf("segments: %d, %d, %d", l[500], l[1500], l[2500])
	}
}

func TestAlternateLengthAndInvalid(t *testing.T) {
	a, b := constPCM(1000, 3000), constPCM(5000, 2000)
	if got := len(Alternate(a, b, altFS, 1, 1)); got != 2*2000 {
		t.Errorf("length %d, want that of the shorter (%d bytes)", got, 2*2000)
	}
	odd := append(constPCM(1, 10), 9)
	if got := len(Alternate(odd, constPCM(2, 10), altFS, 1, 1)); got != 20 {
		t.Errorf("lone byte: length %d, want 20", got)
	}
	for name, out := range map[string][]byte{
		"zero rate":         Alternate(a, b, 0, 1, 1),
		"zero channels":     Alternate(a, b, altFS, 0, 1),
		"zero duration":     Alternate(a, b, altFS, 1, 0),
		"negative duration": Alternate(a, b, altFS, 1, -1),
		"NaN duration":      Alternate(a, b, altFS, 1, math.NaN()),
		"infinite duration": Alternate(a, b, altFS, 1, math.Inf(1)),
	} {
		if !bytes.Equal(out, a) {
			t.Errorf("%s: a must be returned as is", name)
		}
	}
	// segment shorter than the crossfade: no panic, length preserved
	short := Alternate(constPCM(1000, 500), constPCM(5000, 500), altFS, 1, 0.004)
	if len(short) != 1000 {
		t.Errorf("very short segments: length %d", len(short))
	}
}
