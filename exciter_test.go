package audioprofile

import (
	"bytes"
	"io"
	"math"
	"testing"
	"testing/iotest"
)

func excite(t *testing.T, in []byte, ch int, s ExciterSettings) []byte {
	t.Helper()
	out, err := io.ReadAll(Exciter(bytes.NewReader(in), 44100, ch, s))
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestExciterNoEffectIsBitExact(t *testing.T) {
	const fs = 44100
	in := interleave(burstTones(fs, fs, [3]float64{5000, -12, 0}))
	for name, s := range map[string]ExciterSettings{
		"zero amount":     {Amount: 0, DriveDB: 18},
		"NaN amount":      {Amount: math.NaN()},
		"negative amount": {Amount: -1},
		"Nyquist split":   {FreqHz: 22050, Amount: 1},
	} {
		if out := excite(t, in, 1, s); !bytes.Equal(in, out) {
			t.Errorf("%s: the signal must stay intact", name)
		}
	}
	if out, _ := io.ReadAll(Exciter(bytes.NewReader(in), 0, 1, ExciterSettings{Amount: 1})); !bytes.Equal(in, out) {
		t.Error("sampleRate 0: the signal must stay intact")
	}
}

// Harmonics appear above the split: the 3rd always, the 2nd only with
// Warmth; and a low note (200 Hz), well below, is not touched.
func TestExciterAddsHarmonics(t *testing.T) {
	const fs = 44100
	in := interleave(burstTones(fs, 2*fs, [3]float64{5000, -14, 0}))
	rel := func(out []byte, f float64) float64 { return levelAt(out[2*fs:], f, fs) - levelAt(out[2*fs:], 5000, fs) } // dBc, 2nd half
	plain := excite(t, in, 1, ExciterSettings{Amount: 1})
	warm := excite(t, in, 1, ExciterSettings{Amount: 1, Warmth: 0.6})
	h2p, h3p, h2w := rel(plain, 10000), rel(plain, 15000), rel(warm, 10000)
	t.Logf("5 kHz at −14 dBFS: 2nd harmonic %.1f dBc (symmetric), %.1f dBc (Warmth 0.6); 3rd harmonic %.1f dBc", h2p, h2w, h3p)
	if h3p < -45 {
		t.Errorf("3rd harmonic at %.1f dBc, want above −45", h3p)
	}
	if h2p > -60 {
		t.Errorf("2nd harmonic at %.1f dBc without Warmth, want below −60 (symmetric saturation)", h2p)
	}
	if h2w < -50 || h2w < h2p+15 {
		t.Errorf("2nd harmonic at %.1f dBc with Warmth, want above −50 and 15 dB higher than without", h2w)
	}
	// the original input is still there: the fundamental does not drop
	if g := levelAt(plain[2*fs:], 5000, fs) - levelAt(in[2*fs:], 5000, fs); g < -0.5 {
		t.Errorf("the fundamental drops by %.2f dB", g)
	}
	// a low note is intact
	low := interleave(burstTones(fs, fs, [3]float64{200, -10, 0}))
	if g := levelAt(excite(t, low, 1, ExciterSettings{Amount: 1})[fs:], 200, fs) - levelAt(low[fs:], 200, fs); math.Abs(g) > 0.1 {
		t.Errorf("200 Hz: %+.2f dB, want unchanged", g)
	}
}

// No comb filter: the added path is aligned with the dry signal (same delay), so no
// frequency cancels. On a small signal the exciter is transparent, everywhere, including around the
// split frequency (without the delay alignment, it dug 13 dB at 10 kHz); at −20 dBFS, the
// fundamental only moves by ±1.8 dB (the saturation compresses it a little); and even on a very loud treble tone
// (−14 dBFS, deep saturation), no destructive cancellation.
func TestExciterHasNoCombDips(t *testing.T) {
	const fs = 44100
	freqs := []float64{100, 300, 1000, 1500, 2000, 2500, 3000, 3500, 4000, 5000, 6000, 8000, 10000, 12000, 16000}
	for _, tc := range []ExciterSettings{{Amount: 1}, {Amount: 1, Warmth: 0.5}, {Amount: 0.5}, {Amount: 1, FreqHz: 1500}, {Amount: 1, FreqHz: 8000}} {
		for _, lim := range []struct{ level, lo, hi float64 }{{-55, -0.3, 0.3}, {-20, -1.8, 1.8}, {-14, -5, 3.5}} {
			worst, best := 0.0, 0.0
			var worstF float64
			for _, f := range freqs {
				in := interleave(burstTones(fs, fs, [3]float64{f, lim.level, 0}))
				g := levelAt(excite(t, in, 1, tc)[fs:], f, fs) - levelAt(in[fs:], f, fs)
				if g < worst {
					worst, worstF = g, f
				}
				best = math.Max(best, g)
			}
			t.Logf("%+v at %g dBFS: from %.2f dB (at %g Hz) to %+.2f dB", tc, lim.level, worst, worstF, best)
			if worst < lim.lo || best > lim.hi {
				t.Errorf("%+v at %g dBFS: from %.2f dB (at %g Hz) to %+.2f dB, want between %.1f and %+.1f", tc, lim.level, worst, worstF, best, lim.lo, lim.hi)
			}
		}
	}
}

// Little aliasing: a 9 kHz sine whose 3rd harmonic (27 kHz) would fold back to 17.1 kHz.
func TestExciterAliasingStaysLow(t *testing.T) {
	const fs = 44100
	in := interleave(burstTones(fs, 2*fs, [3]float64{9000, -10, 0}))
	out := excite(t, in, 1, ExciterSettings{Amount: 1, DriveDB: 24})
	alias := levelAt(out[2*fs:], 17100, fs) - levelAt(out[2*fs:], 9000, fs)
	t.Logf("aliasing at 17.1 kHz: %.1f dBc", alias)
	if alias > -30 {
		t.Errorf("aliasing at %.1f dBc, want below −30", alias)
	}
}

// Channels processed separately (a silent channel stays silent), exact silence, no clipping.
func TestExciterChannelsSilenceAndClipping(t *testing.T) {
	const fs = 44100
	loud := burstTones(fs, fs, [3]float64{6000, -0.5, 0})
	in := interleave(loud, make([]float64, fs))
	out := excite(t, in, 2, ExciterSettings{Amount: 1, DriveDB: 24, Warmth: 1})
	for i, v := range channel(out, 1) {
		if v != 0 {
			t.Fatalf("silent right channel: %d at frame %d", v, i)
		}
	}
	for _, v := range channel(out, 0) {
		if v >= 32767 || v <= -32768 {
			t.Fatalf("clipped sample (%d)", v)
		}
	}
	silence := make([]byte, 4*fs)
	if o := excite(t, silence, 1, ExciterSettings{Amount: 1, Warmth: 1}); !bytes.Equal(o, silence) {
		t.Error("silence must stay silence")
	}
}

func TestExciterClampsAndStreams(t *testing.T) {
	const fs = 44100
	in := interleave(burstTones(fs, 15000, [3]float64{5000, -14, 0}), burstTones(fs, 15000, [3]float64{4200, -16, 0}))
	a := excite(t, in, 2, ExciterSettings{Amount: 9, DriveDB: 999, Warmth: 5})
	b := excite(t, in, 2, ExciterSettings{Amount: 1, DriveDB: maxExciterDrive, Warmth: 1})
	if !bytes.Equal(a, b) {
		t.Error("out-of-bounds values must be clamped")
	}
	s := ExciterSettings{Amount: 0.7, DriveDB: 15, Warmth: 0.3}
	want := excite(t, in, 2, s)
	if len(want) != len(in) || bytes.Equal(want, in) {
		t.Fatalf("length %d/%d, identique=%v", len(want), len(in), bytes.Equal(want, in))
	}
	got, err := io.ReadAll(iotest.OneByteReader(Exciter(bytes.NewReader(in), fs, 2, s)))
	if err != nil || !bytes.Equal(got, want) {
		t.Errorf("the fragmented read must give the same result (err=%v)", err)
	}
}
