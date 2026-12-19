package audioprofile

import (
	"bytes"
	"io"
	"math"
	"testing"
	"testing/iotest"
)

func shape(t *testing.T, in []byte, ch int, s TransientSettings) []byte {
	t.Helper()
	out, err := io.ReadAll(TransientShaper(bytes.NewReader(in), 44100, ch, s))
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// pluck: a sound that starts all at once (sharp attack) and decays exponentially, like a
// snare hit. The silence before and after lets the envelopes fall back. Peak level levelDB.
func pluck(fs int, levelDB, freq, decayMs float64) []float64 {
	n := fs * 2
	out := make([]float64, n)
	start := fs / 2
	for i := start; i < n; i++ {
		tt := float64(i-start) / float64(fs)
		out[i] = math.Round(ampOf(levelDB) * math.Exp(-tt*1000/decayMs) * math.Sin(2*math.Pi*freq*tt))
	}
	return out
}

func rmsRange(v []float64, from, to int) float64 {
	var s float64
	for _, x := range v[from:to] {
		s += x * x
	}
	return math.Sqrt(s / float64(to-from))
}

func floats(pcm []byte) []float64 { return sampleFloats(pcm) }

// gainDB measures, in dB, the ratio of RMS levels over a window.
func windowGainDB(in, out []float64, from, to int) float64 {
	return 20 * math.Log10(rmsRange(out, from, to)/rmsRange(in, from, to))
}

func TestTransientNoEffectIsBitExact(t *testing.T) {
	const fs = 44100
	in := interleave(pluck(fs, -12, 200, 80), pluck(fs, -14, 300, 60))
	for name, s := range map[string]TransientSettings{
		"zero":   {},
		"NaN":    {Attack: math.NaN(), Sustain: math.NaN()},
		"zero 2": {Attack: 0, Sustain: math.Copysign(0, -1)},
	} {
		if out := shape(t, in, 2, s); !bytes.Equal(in, out) {
			t.Errorf("%s: the signal must stay intact", name)
		}
	}
	if out, _ := io.ReadAll(TransientShaper(bytes.NewReader(in), 0, 2, TransientSettings{Attack: 1})); !bytes.Equal(in, out) {
		t.Error("sampleRate 0: the signal must stay intact")
	}
}

// The test that decides whether it works: a steady sound is not touched, even at extreme
// settings and even in the bass, where the envelope ripple would turn into
// modulation. Level within ±0.2 dB and distortion below −45 dB, at two input levels.
func TestTransientSteadyTonesAreUntouched(t *testing.T) {
	const fs = 44100
	for _, f := range []float64{40, 50, 100, 1000, 8000} {
		for _, lv := range []float64{-20, -6} {
			in := tone(f, ampOf(lv), fs, 3*fs)
			for _, s := range []TransientSettings{{Attack: 1, Sustain: 1}, {Attack: -1, Sustain: -1}, {Attack: 1}, {Sustain: -1}} {
				out := shape(t, in, 1, s)
				a, o := floats(in)[fs:], floats(out)[fs:] // we ignore the first second
				// best gain g such that o ≈ g·a, then the energy of the residual
				var ao, aa float64
				for i := range a {
					ao += a[i] * o[i]
					aa += a[i] * a[i]
				}
				g := ao / aa
				var res float64
				for i := range a {
					d := o[i] - g*a[i]
					res += d * d
				}
				gDB, resDB := 20*math.Log10(g), 10*math.Log10(res/(g*g*aa))
				if math.Abs(gDB) > 0.2 || resDB > -45 {
					t.Errorf("%g Hz at %g dBFS, setting %+v: gain %.3f dB, residual %.1f dB (want ±0.2 and < −45)", f, lv, s, gDB, resDB)
				}
			}
		}
	}
}

// Attack acts on the first milliseconds, not on the tail; Sustain the opposite.
func TestTransientAttackAndSustainActOnTheirOwnPart(t *testing.T) {
	const fs = 44100
	const onset = fs / 2
	in := pluck(fs, -14, 180, 90)
	pcm := interleave(in)
	first := [2]int{onset, onset + fs/100}               // first 10 ms
	tail := [2]int{onset + fs*15/100, onset + fs*40/100} // from 150 to 400 ms after the attack
	g := func(s TransientSettings) (head, queue float64) {
		out := floats(shape(t, pcm, 1, s))
		return windowGainDB(in, out, first[0], first[1]), windowGainDB(in, out, tail[0], tail[1])
	}
	for _, tc := range []struct {
		name             string
		s                TransientSettings
		headMin, headMax float64
		tailMin, tailMax float64
	}{
		{"attack +1", TransientSettings{Attack: 1}, 3, 12.1, -1, 1},
		{"attack −1", TransientSettings{Attack: -1}, -12.1, -3, -1, 1},
		{"tenue +1", TransientSettings{Sustain: 1}, -1.5, 1.5, 3, 12.1},
		{"sustain −1", TransientSettings{Sustain: -1}, -1.5, 1.5, -12.1, -3},
	} {
		head, queue := g(tc.s)
		t.Logf("%-10s: first 10 ms %+.1f dB, tail %+.1f dB", tc.name, head, queue)
		if head < tc.headMin || head > tc.headMax {
			t.Errorf("%s: start %+.1f dB, want between %+.1f and %+.1f", tc.name, head, tc.headMin, tc.headMax)
		}
		if queue < tc.tailMin || queue > tc.tailMax {
			t.Errorf("%s: tail %+.1f dB, want between %+.1f and %+.1f", tc.name, queue, tc.tailMin, tc.tailMax)
		}
	}
	// the effect grows with the setting
	h1, _ := g(TransientSettings{Attack: 0.3})
	h2, _ := g(TransientSettings{Attack: 1})
	if !(h1 > 0.5 && h2 > h1+1) {
		t.Errorf("attack: %+.1f dB at 0.3 then %+.1f dB at 1, the effect must grow", h1, h2)
	}
}

// The same sound at two levels is treated the same way: the effect follows the shape, not the level.
func TestTransientIsLevelIndependent(t *testing.T) {
	const fs = 44100
	const onset = fs / 2
	var heads []float64
	for _, lv := range []float64{-40, -30, -20} { // under the soft ceiling, which would compress the loudest peaks
		in := pluck(fs, lv, 180, 90)
		out := floats(shape(t, interleave(in), 1, TransientSettings{Attack: 1}))
		heads = append(heads, windowGainDB(in, out, onset, onset+fs/100))
	}
	t.Logf("gain on the attack at −40 / −30 / −20 dBFS: %+.2f / %+.2f / %+.2f dB", heads[0], heads[1], heads[2])
	for _, h := range heads {
		if math.Abs(h-heads[1]) > 1 {
			t.Errorf("gains %v: gap > 1 dB between levels", heads)
		}
	}
}

// Linked detection: a single gain for both channels, dictated by the loudest.
func TestTransientLinkedStereo(t *testing.T) {
	const fs = 44100
	left := pluck(fs, -12, 200, 90)
	right := make([]float64, len(left))
	for i := range right {
		right[i] = math.Round(ampOf(-30) * math.Sin(2*math.Pi*500*float64(i)/fs)) // weak, steady sine
	}
	out := shape(t, interleave(left, right), 2, TransientSettings{Attack: 1, Sustain: 1})
	lo, ro := channel(out, 0), channel(out, 1)
	var worst float64
	for i := fs / 2; i < fs; i++ {
		if math.Abs(right[i]) < 300 || math.Abs(left[i]) < 100 {
			continue
		}
		gl := float64(lo[i]) / left[i]
		gr := float64(ro[i]) / right[i]
		worst = math.Max(worst, math.Abs(20*math.Log10(math.Abs(gl)/math.Abs(gr))))
	}
	if worst > 0.1 {
		t.Errorf("left and right gains differ by %.3f dB", worst)
	}
	// and the steady sine on the right was indeed modified by the gain dictated by the left
	if windowGainDB(right, floats(channelsToPCM(ro)), fs/2, fs/2+fs/100) < 2 {
		t.Error("the right channel must follow the attack gain of the left channel")
	}
}

func channelsToPCM(c []int16) []byte { return pcm16(c) }

// Below −70 dBFS nothing is touched (no pumping of the noise floor), and silence stays silence.
func TestTransientLeavesQuietNoiseAndSilence(t *testing.T) {
	const fs = 44100
	noise := make([]float64, fs)
	seed := uint32(7)
	for i := range noise {
		seed = seed*1664525 + 1013904223
		noise[i] = float64(int16(seed>>16)) / 32768 * 5 // ≈ ±5 LSB : −76 dBFS
	}
	for i := range noise {
		noise[i] = math.Round(noise[i] * 32768 / 5 * 3 / 32768 * 5) // a few LSB
	}
	in := interleave(noise)
	if out := shape(t, in, 1, TransientSettings{Attack: 1, Sustain: 1}); !bytes.Equal(in, out) {
		t.Error("noise below −70 dBFS must stay intact")
	}
	silence := make([]byte, 2*fs)
	if out := shape(t, silence, 1, TransientSettings{Attack: 1, Sustain: 1}); !bytes.Equal(silence, out) {
		t.Error("silence must stay silence")
	}
}

// The soft ceiling: a boosted attack on a loud signal never clips.
func TestTransientNoHardClip(t *testing.T) {
	const fs = 44100
	in := interleave(pluck(fs, -0.5, 150, 100), pluck(fs, -0.5, 250, 100))
	out := shape(t, in, 2, TransientSettings{Attack: 1})
	for _, v := range samples(out) {
		if v >= 32767 || v <= -32768 {
			t.Fatalf("clipped sample (%d)", v)
		}
	}
}

func TestTransientClampsSettings(t *testing.T) {
	const fs = 44100
	in := interleave(pluck(fs, -14, 180, 90))
	if !bytes.Equal(shape(t, in, 1, TransientSettings{Attack: 7, Sustain: -9}), shape(t, in, 1, TransientSettings{Attack: 1, Sustain: -1})) {
		t.Error("settings outside [-1, 1] must be clamped")
	}
	if !bytes.Equal(shape(t, in, 1, TransientSettings{Attack: 0.5, Sustain: math.NaN()}), shape(t, in, 1, TransientSettings{Attack: 0.5})) {
		t.Error("NaN must count as 0")
	}
}

// Length preserved, fragmented read identical, states specific to each stream.
func TestTransientStreaming(t *testing.T) {
	const fs = 44100
	in := interleave(pluck(fs, -14, 180, 90)[:30000], pluck(fs, -16, 260, 70)[:30000])
	s := TransientSettings{Attack: 0.8, Sustain: -0.4}
	want := shape(t, in, 2, s)
	if len(want) != len(in) {
		t.Fatalf("length %d, want %d", len(want), len(in))
	}
	if bytes.Equal(want, in) {
		t.Fatal("the processing must modify the signal")
	}
	got, err := io.ReadAll(iotest.OneByteReader(TransientShaper(bytes.NewReader(in), fs, 2, s)))
	if err != nil || !bytes.Equal(got, want) {
		t.Errorf("the fragmented read must give the same result (err=%v)", err)
	}
}

// On a synthetic drum loop, Attack > 0 increases the crest factor
// (peak / RMS) and Attack < 0 decreases it.
func TestTransientChangesCrestFactor(t *testing.T) {
	const fs = 44100
	n := 4 * fs
	loop := make([]float64, n)
	for beat := 0; beat < 8; beat++ {
		start := beat * fs / 2
		for i := start; i < start+fs/2 && i < n; i++ {
			tt := float64(i-start) / float64(fs)
			loop[i] = math.Round(ampOf(-10) * math.Exp(-tt*1000/70) * math.Sin(2*math.Pi*120*tt))
		}
	}
	crest := func(v []float64) float64 {
		peak := 0.0
		for _, x := range v {
			peak = math.Max(peak, math.Abs(x))
		}
		return 20 * math.Log10(peak/rmsRange(v, 0, len(v)))
	}
	base := crest(loop)
	up := crest(floats(shape(t, interleave(loop), 1, TransientSettings{Attack: 0.8})))
	down := crest(floats(shape(t, interleave(loop), 1, TransientSettings{Attack: -0.8})))
	t.Logf("crest factor: %.1f dB (original), %.1f dB (attack +0.8), %.1f dB (attack −0.8)", base, up, down)
	if !(up > base+0.5 && down < base-0.5) {
		t.Errorf("peak %.1f → %.1f / %.1f dB: Attack must increase or decrease it", base, up, down)
	}
}
