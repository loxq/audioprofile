package audioprofile

import (
	"bytes"
	"io"
	"math"
	"math/cmplx"
	"testing"
	"testing/iotest"
)

func cross(t *testing.T, in []byte, ch int, s CrossfeedSettings) []byte {
	t.Helper()
	out, err := io.ReadAll(Crossfeed(bytes.NewReader(in), 44100, ch, s))
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestCrossfeedNoEffectIsBitExact(t *testing.T) {
	const fs = 44100
	st := interleave(pluck(fs, -12, 200, 80), pluck(fs, -14, 300, 60))
	for name, s := range map[string]CrossfeedSettings{
		"zero strength":     {},
		"NaN strength":      {Strength: math.NaN()},
		"negative strength": {Strength: -1},
		"Nyquist cutoff":    {Strength: 0.6, CutoffHz: 22050},
		"NaN cutoff":        {Strength: 0.6, CutoffHz: math.NaN()},
	} {
		if out := cross(t, st, 2, s); !bytes.Equal(st, out) {
			t.Errorf("%s: the signal must stay intact", name)
		}
	}
	if out, _ := io.ReadAll(Crossfeed(bytes.NewReader(st), 0, 2, CrossfeedSettings{Strength: 0.6})); !bytes.Equal(st, out) {
		t.Error("sampleRate 0: the signal must stay intact")
	}
	// only stereo streams are processed
	mono := tone(300, 8000, fs, 4000)
	if out := cross(t, mono, 1, CrossfeedSettings{Strength: 1}); !bytes.Equal(mono, out) {
		t.Error("mono: the signal must stay intact")
	}
	three := interleave(pluck(fs, -12, 200, 80)[:3000], pluck(fs, -14, 300, 60)[:3000], pluck(fs, -16, 400, 60)[:3000])
	if out := cross(t, three, 3, CrossfeedSettings{Strength: 1}); !bytes.Equal(three, out) {
		t.Error("three channels: the signal must stay intact")
	}
}

// A sound at the center comes out identical (bit for bit), and the mid (L + R) of any signal is
// preserved to within 1 LSB: the effect is mono-compatible.
func TestCrossfeedKeepsCenterAndMono(t *testing.T) {
	const fs = 44100
	centered := interleave(burstTones(fs, fs, [3]float64{300, -12, 0}, [3]float64{4000, -20, 0}),
		burstTones(fs, fs, [3]float64{300, -12, 0}, [3]float64{4000, -20, 0}))
	for _, st := range []float64{0.3, 0.6, 1} {
		if out := cross(t, centered, 2, CrossfeedSettings{Strength: st}); !bytes.Equal(centered, out) {
			t.Errorf("strength %g: a sound at the center must stay identical", st)
		}
	}
	in := interleave(burstTones(fs, fs, [3]float64{220, -10, 0}, [3]float64{3100, -18, 0}),
		burstTones(fs, fs, [3]float64{330, -12, 0}, [3]float64{5300, -16, 0}))
	li, ri := channel(in, 0), channel(in, 1)
	for _, st := range []float64{0.3, 0.6, 1} {
		out := cross(t, in, 2, CrossfeedSettings{Strength: st})
		lo, ro := channel(out, 0), channel(out, 1)
		worst := 0
		for i := range lo {
			d := (int(lo[i]) + int(ro[i])) - (int(li[i]) + int(ri[i]))
			if d < 0 {
				d = -d
			}
			if d > worst {
				worst = d
			}
		}
		if worst > 1 {
			t.Errorf("strength %g: L+R modified by %d LSB", st, worst)
		}
	}
}

// The side (L − R) is reduced below the cutoff by (1 − Strength) and left almost intact well above it.
func TestCrossfeedReducesSideBelowCutoff(t *testing.T) {
	const fs = 44100
	side := func(freq float64, s CrossfeedSettings) float64 {
		in := interleave(burstTones(fs, 2*fs, [3]float64{freq, -12, 0}), burstTones(fs, 2*fs, [3]float64{freq, -12 - 6.0206*0, 0}))
		// pure side: R = −L
		l := burstTones(fs, 2*fs, [3]float64{freq, -12, 0})
		r := make([]float64, len(l))
		for i := range l {
			r[i] = -l[i]
		}
		in = interleave(l, r)
		out := cross(t, in, 2, s)
		_, so := midSide(t, out, freq, fs)
		_, si := midSide(t, in, freq, fs)
		return 20 * math.Log10(so/si)
	}
	// side at the output / side at the input = |1 − Strength × H|, H being the (complex) response of the first-order
	// low-pass: at 100 Hz, H is almost 1, but its phase prevents exact cancellation
	lp := onePole(fs, defaultCrossfeedHz, false)
	for _, st := range []float64{0.3, 0.6, 0.8, 1} {
		z := cmplx.Rect(1, -2*math.Pi*100/fs)
		h := (complex(lp.b0, 0) + complex(lp.b1, 0)*z) / (1 + complex(lp.a1, 0)*z)
		want := 20 * math.Log10(cmplx.Abs(1-complex(st, 0)*h))
		if g := side(100, CrossfeedSettings{Strength: st}); math.Abs(g-want) > 0.4 {
			t.Errorf("strength %g at 100 Hz: side %+.2f dB, want %+.2f", st, g, want)
		}
	}
	if g := side(100, CrossfeedSettings{Strength: 1}); g > -15 {
		t.Errorf("strength 1 at 100 Hz: side %+.1f dB, want at least −15 dB", g)
	}
	// well above the cutoff: almost nothing (8 kHz, first-order low-pass at 700 Hz)
	if g := side(8000, CrossfeedSettings{Strength: 1}); g < -1 {
		t.Errorf("8 kHz: side %+.2f dB, want almost intact", g)
	}
	// the cutoff is adjustable: at 3 kHz, a 5 kHz cutoff acts, a 300 Hz cutoff does not
	if hi, lo := side(3000, CrossfeedSettings{Strength: 1, CutoffHz: 5000}), side(3000, CrossfeedSettings{Strength: 1, CutoffHz: 300}); hi > lo-3 {
		t.Errorf("3 kHz: side %+.1f dB (5 kHz cutoff) versus %+.1f dB (300 Hz cutoff): the high cutoff must reduce much more", hi, lo)
	}
}

// A sound entirely on the left leaks a little to the right, in the bass only: −10.5 dB at 100 Hz for Strength = 0.6.
func TestCrossfeedBleedsHardLeftIntoRight(t *testing.T) {
	const fs = 44100
	bleed := func(freq float64) float64 {
		in := interleave(burstTones(fs, 2*fs, [3]float64{freq, -10, 0}), make([]float64, 2*fs))
		out := cross(t, in, 2, CrossfeedSettings{Strength: 0.6})
		return levelAt(monoOf(out, 1), freq, fs) - levelAt(monoOf(in, 0), freq, fs)
	}
	if g := bleed(100); math.Abs(g+10.5) > 0.6 {
		t.Errorf("100 Hz: leak of %+.1f dB to the right, want ≈ −10.5", g)
	}
	if g := bleed(8000); g > -30 {
		t.Errorf("8 kHz: leak of %+.1f dB to the right, want < −30 (the treble stays separate)", g)
	}
}

// The delay shifts the crossed signal, and colors the center a little; without delay, no coloration.
func TestCrossfeedDelay(t *testing.T) {
	const fs = 44100
	// the impulse on the left arrives on the right after the delay
	for _, ms := range []float64{0, 0.25, 0.5} {
		d := int(math.Round(ms / 1000 * fs))
		l := make([]float64, 400)
		l[100] = 20000
		out := cross(t, interleave(l, make([]float64, 400)), 2, CrossfeedSettings{Strength: 1, DelayMs: ms})
		first := -1
		for i, v := range channel(out, 1) {
			if v != 0 {
				first = i
				break
			}
		}
		if first != 100+d {
			t.Errorf("delay of %g ms: the leak to the right starts at frame %d, want %d", ms, first, 100+d)
		}
	}
	// coloration of the center: on the order of 2 dB between 300 Hz and 1 kHz with 0.25 ms
	worst := 0.0
	for _, f := range []float64{200, 300, 500, 700, 1000, 2000} {
		in := interleave(burstTones(fs, 2*fs, [3]float64{f, -12, 0}), burstTones(fs, 2*fs, [3]float64{f, -12, 0}))
		out := cross(t, in, 2, CrossfeedSettings{Strength: 0.6, DelayMs: 0.25})
		worst = math.Max(worst, math.Abs(levelAt(monoOf(out, 0), f, fs)-levelAt(monoOf(in, 0), f, fs)))
	}
	t.Logf("maximum coloration of the center with 0.25 ms delay: %.2f dB", worst)
	if worst > 3 || worst < 0.3 {
		t.Errorf("coloration %.2f dB, want between 0.3 and 3 dB", worst)
	}
}

func TestCrossfeedChannelsClampAndStreaming(t *testing.T) {
	const fs = 44100
	silence := make([]byte, 8*fs)
	if o := cross(t, silence, 2, CrossfeedSettings{Strength: 1, DelayMs: 0.5}); !bytes.Equal(o, silence) {
		t.Error("silence must stay silence")
	}
	in := interleave(pluck(fs, -12, 220, 100)[:30000], pluck(fs, -16, 340, 70)[:30000])
	if !bytes.Equal(cross(t, in, 2, CrossfeedSettings{Strength: 9, CutoffHz: 700, DelayMs: 50}), cross(t, in, 2, CrossfeedSettings{Strength: 1, CutoffHz: 700, DelayMs: maxCrossfeedDelay})) {
		t.Error("out-of-bounds strength and delay must be clamped")
	}
	s := CrossfeedSettings{Strength: 0.6, DelayMs: 0.25}
	want := cross(t, in, 2, s)
	if len(want) != len(in) || bytes.Equal(want, in) {
		t.Fatalf("length %d/%d, identique=%v", len(want), len(in), bytes.Equal(want, in))
	}
	got, err := io.ReadAll(iotest.OneByteReader(Crossfeed(bytes.NewReader(in), fs, 2, s)))
	if err != nil || !bytes.Equal(got, want) {
		t.Errorf("the fragmented read must give the same result (err=%v)", err)
	}
}
