package audioprofile

import (
	"bytes"
	"encoding/binary"
	"io"
	"math"
	"math/cmplx"
	"testing"
	"testing/iotest"
)

// levelStepSine: sine of freq Hz whose level goes through steps (dBFS) of equal duration.
func steppedSine(freq float64, fs int, levels []float64, secondsPerLevel int) []float64 {
	n := fs * secondsPerLevel * len(levels)
	out := make([]float64, n)
	for i := range out {
		lv := levels[i/(fs*secondsPerLevel)]
		out[i] = math.Round(ampOf(lv) * math.Sin(2*math.Pi*freq*float64(i)/float64(fs)))
	}
	return out
}

func interleave(chans ...[]float64) []byte {
	n := len(chans[0])
	b := make([]byte, 0, n*len(chans)*2)
	for i := 0; i < n; i++ {
		for _, c := range chans {
			b = binary.LittleEndian.AppendUint16(b, uint16(int16(c[i])))
		}
	}
	return b
}

func measure(t *testing.T, pcm []byte, fs, ch int) Loudness {
	t.Helper()
	l, err := MeasureLoudness(bytes.NewReader(pcm), fs, ch)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

// The 48 kHz coefficients fall back on those of the ITU-R BS.1770-4 table.
func TestKWeightingMatchesBS1770Table(t *testing.T) {
	shelf, hp := kWeighting(48000)
	near := func(name string, got, want float64) {
		if math.Abs(got-want) > 1e-9 {
			t.Errorf("%s = %.14f, want %.14f", name, got, want)
		}
	}
	near("stage 1 b0", shelf.b0, 1.53512485958697)
	near("stage 1 b1", shelf.b1, -2.69169618940638)
	near("stage 1 b2", shelf.b2, 1.19839281085285)
	near("stage 1 a1", shelf.a1, -1.69065929318241)
	near("stage 1 a2", shelf.a2, 0.73248077421585)
	near("stage 2 b0", hp.b0, 1)
	near("stage 2 b1", hp.b1, -2)
	near("stage 2 b2", hp.b2, 1)
	near("stage 2 a1", hp.a1, -1.99004745483398)
	near("stage 2 a2", hp.a2, 0.99007225036621)
}

// Gain of the K-weighting at 1 kHz: about +0.69 dB, hence the −0.691 offset of the
// recommendation. At all sample rates.
func TestKWeightingGainAt1kHz(t *testing.T) {
	for _, fs := range []float64{44100, 48000, 96000} {
		shelf, hp := kWeighting(fs)
		z := cmplx.Rect(1, -2*math.Pi*1000/fs)
		h := complex(1, 0)
		for _, c := range []coeffs{shelf, hp} {
			h *= (complex(c.b0, 0) + complex(c.b1, 0)*z + complex(c.b2, 0)*z*z) / (1 + complex(c.a1, 0)*z + complex(c.a2, 0)*z*z)
		}
		if g := 20 * math.Log10(cmplx.Abs(h)); math.Abs(g-0.691) > 0.03 {
			t.Errorf("%.0f Hz: gain at 1 kHz %.3f dB, want ≈ +0.69", fs, g)
		}
	}
}

// Calibration: a 1 kHz sine at X dBFS on both channels gives X LUFS; on a single channel
// (mono), 3.01 dB less. This is the test case of EBU Tech 3341 (−23 dBFS → −23.0 LUFS).
func TestLoudnessCalibration(t *testing.T) {
	for _, fs := range []int{44100, 48000, 96000} {
		for _, x := range []float64{-23, -20, -10} {
			s := steppedSine(1000, fs, []float64{x}, 20)
			stereo := measure(t, interleave(s, s), fs, 2)
			if !stereo.Valid || math.Abs(stereo.IntegratedLUFS-x) > 0.1 {
				t.Errorf("%d Hz, stereo %g dBFS: %.3f LUFS (valid=%v), want %g", fs, x, stereo.IntegratedLUFS, stereo.Valid, x)
			}
			mono := measure(t, interleave(s), fs, 1)
			if math.Abs(mono.IntegratedLUFS-(x-3.01)) > 0.1 {
				t.Errorf("%d Hz, mono %g dBFS: %.3f LUFS, want %.2f", fs, x, mono.IntegratedLUFS, x-3.01)
			}
			if math.Abs(stereo.PeakDBFS-x) > 0.01 {
				t.Errorf("peak %.3f dBFS, want %g", stereo.PeakDBFS, x)
			}
		}
	}
}

// Reference values: measured with ffmpeg's ebur128 filter (metadata=1, lavfi.r128.I and
// lavfi.r128.LRA, last value) on exactly these signals at 48 kHz. These tests do not call
// ffmpeg; they check agreement to within ±0.1 LU (integrated loudness) and ±1 LU (range).
func TestLoudnessAgreesWithFFmpegEBUR128(t *testing.T) {
	const fs = 48000
	// S1: stereo, 30 s; left 1 kHz in 10 s steps (−20, −32, −24 dBFS), right 3 kHz at −28 dBFS
	left := steppedSine(1000, fs, []float64{-20, -32, -24}, 10)
	right := steppedSine(3000, fs, []float64{-28, -28, -28}, 10)
	s1 := measure(t, interleave(left, right), fs, 2)
	check := func(name string, l Loudness, wantI, wantLRA float64) {
		t.Helper()
		t.Logf("%s: I = %.3f LUFS, LRA = %.3f LU (ffmpeg: %.3f, %.3f)", name, l.IntegratedLUFS, l.RangeLU, wantI, wantLRA)
		if !l.Valid || math.Abs(l.IntegratedLUFS-wantI) > 0.1 {
			t.Errorf("%s: integrated loudness %.3f LUFS, want %.3f ± 0.1", name, l.IntegratedLUFS, wantI)
		}
		if !l.HasRange || math.Abs(l.RangeLU-wantLRA) > 1 {
			t.Errorf("%s: range %.3f LU, want %.3f ± 1", name, l.RangeLU, wantLRA)
		}
	}
	check("S1", s1, -23.929, 5.340)
	// S2: mono, 24 s; 1 kHz at −20 dBFS for 12 s then −32 dBFS
	check("S2", measure(t, interleave(steppedSine(1000, fs, []float64{-20, -32}, 12)), fs, 1), -25.755, 12.000)
}

// Absolute gate (−70 LUFS) and relative gate (−10 LU): the quiet part does not lower the integrated loudness.
func TestLoudnessGating(t *testing.T) {
	const fs = 48000
	loud := steppedSine(1000, fs, []float64{-20}, 10)
	quiet := steppedSine(1000, fs, []float64{-50}, 10) // 30 LU lower: cut by the relative gate
	silence := make([]float64, 10*fs)
	both := func(a, b []float64) []byte {
		return interleave(append(append([]float64{}, a...), b...), append(append([]float64{}, a...), b...))
	}

	alone := measure(t, both(loud, nil), fs, 2).IntegratedLUFS
	for name, pcm := range map[string][]byte{
		"with a quiet passage (−50 dBFS)": both(loud, quiet),
		"with digital silence":            both(loud, silence),
		"quiet at the start":              both(quiet, loud),
	} {
		if got := measure(t, pcm, fs, 2).IntegratedLUFS; math.Abs(got-alone) > 0.1 {
			t.Errorf("%s: %.3f LUFS, want %.3f (the gates must discard the quiet part)", name, got, alone)
		}
	}
	// control: without a gate, the plain mean would be much lower (−23 LU less than −20 → ≈ −23)
	if ungated := lufs((math.Pow(10, (alone-lufsOffset)/10) + math.Pow(10, (alone-30-lufsOffset)/10)) / 2); ungated > alone-2.5 {
		t.Fatalf("control without gate at %.2f LUFS: the test distinguishes nothing", ungated)
	}
	// a level just above the relative gate is retained (−8 LU), a level below
	// (−12 LU) is not
	near := steppedSine(1000, fs, []float64{-28}, 10) // −8 dB below −20: kept
	got := measure(t, both(loud, near), fs, 2).IntegratedLUFS
	wantKept := lufs((math.Pow(10, (alone-lufsOffset)/10) + math.Pow(10, (alone-8-lufsOffset)/10)) / 2)
	if math.Abs(got-wantKept) > 0.15 {
		t.Errorf("passage at −8 LU: %.3f LUFS, want %.3f (retained by the gate)", got, wantKept)
	}
}

// Loudness range: zero on a steady signal, ≈ the gap on two levels.
func TestLoudnessRange(t *testing.T) {
	const fs = 48000
	flat := measure(t, interleave(steppedSine(1000, fs, []float64{-20}, 30)), fs, 1)
	if !flat.HasRange || flat.RangeLU > 0.3 {
		t.Errorf("steady signal: range %.2f LU (valid=%v), want ≈ 0", flat.RangeLU, flat.HasRange)
	}
	two := measure(t, interleave(steppedSine(1000, fs, []float64{-20, -30}, 15)), fs, 1)
	if math.Abs(two.RangeLU-10) > 1 {
		t.Errorf("two levels 10 dB apart: range %.2f LU, want ≈ 10", two.RangeLU)
	}
}

// Silence, empty or too short stream: an explicit "not valid" result, never −Inf or NaN.
func TestLoudnessInvalidCases(t *testing.T) {
	const fs = 48000
	short := interleave(steppedSine(1000, fs, []float64{-20}, 1))[:2*fs/5] // 200 ms
	for name, l := range map[string]Loudness{
		"silence":       measure(t, make([]byte, 4*fs*2), fs, 2),
		"empty stream":  measure(t, nil, fs, 2),
		"200 ms":        measure(t, short, fs, 1),
		"zero rate":     measure(t, short, 0, 1),
		"zero channels": measure(t, short, fs, 0),
	} {
		if l.Valid {
			t.Errorf("%s: the integrated loudness must not be valid", name)
		}
		for _, v := range []float64{l.IntegratedLUFS, l.RangeLU, l.PeakDBFS} {
			if math.IsNaN(v) || math.IsInf(v, 0) {
				t.Errorf("%s: non-finite value (%+v)", name, l)
			}
		}
	}
	if l := measure(t, make([]byte, 4*fs), fs, 1); l.PeakDBFS != silenceLevelDB {
		t.Errorf("silence peak: %v, want %v", l.PeakDBFS, silenceLevelDB)
	}
	// 3 s: no range (short-term levels of 3 s: barely one), but 400 ms is enough for the loudness
	if l := measure(t, interleave(steppedSine(1000, fs, []float64{-20}, 1))[:2*fs/2], fs, 1); !l.Valid {
		t.Error("500 ms: the integrated loudness must be valid")
	}
}

// Whatever the size of the pieces received, the result is identical, to the byte.
func TestLoudnessMeterChunking(t *testing.T) {
	const fs = 44100
	left := steppedSine(440, fs, []float64{-18, -30}, 4)
	right := steppedSine(1500, fs, []float64{-24, -20}, 4)
	pcm := interleave(left, right)
	want := measure(t, pcm, fs, 2)
	for name, r := range map[string]io.Reader{
		"byte by byte": iotest.OneByteReader(bytes.NewReader(pcm)),
		"3 bytes":      &chunkReader{b: pcm, n: 3},
		"4097 bytes":   &chunkReader{b: pcm, n: 4097},
	} {
		got, err := MeasureLoudness(r, fs, 2)
		if err != nil || got != want {
			t.Errorf("%s: %+v (err=%v), want %+v", name, got, err, want)
		}
	}
	// a lone byte at the end of the stream is ignored
	if got := measure(t, append(append([]byte{}, pcm...), 5), fs, 2); got != want {
		t.Errorf("lone byte: %+v, want %+v", got, want)
	}
}

type chunkReader struct {
	b []byte
	n int
}

func (c *chunkReader) Read(p []byte) (int, error) {
	if len(c.b) == 0 {
		return 0, io.EOF
	}
	k := c.n
	if k > len(c.b) {
		k = len(c.b)
	}
	if k > len(p) {
		k = len(p)
	}
	copy(p, c.b[:k])
	c.b = c.b[k:]
	return k, nil
}

// Several channels: no panic, and the channels add their energy.
func TestLoudnessChannels(t *testing.T) {
	const fs = 48000
	s := steppedSine(1000, fs, []float64{-20}, 10)
	one := measure(t, interleave(s), fs, 1).IntegratedLUFS
	for ch := 2; ch <= 4; ch++ {
		chans := make([][]float64, ch)
		for i := range chans {
			chans[i] = s
		}
		got := measure(t, interleave(chans...), fs, ch).IntegratedLUFS
		if want := one + 10*math.Log10(float64(ch)); math.Abs(got-want) > 0.05 {
			t.Errorf("%d channels: %.3f LUFS, want %.3f", ch, got, want)
		}
	}
}
