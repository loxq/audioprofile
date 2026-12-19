package audioprofile

import (
	"bytes"
	"io"
	"math"
	"math/cmplx"
	"testing"
	"testing/iotest"
)

// responseDB: gain (dB) of a chain of sections at frequency f.
func responseDB(chain []coeffs, fs, f float64) float64 {
	z := cmplx.Rect(1, -2*math.Pi*f/fs)
	h := complex(1, 0)
	for _, c := range chain {
		h *= (complex(c.b0, 0) + complex(c.b1, 0)*z + complex(c.b2, 0)*z*z) / (1 + complex(c.a1, 0)*z + complex(c.a2, 0)*z*z)
	}
	return 20 * math.Log10(cmplx.Abs(h))
}

// −3 dB at the cutoff frequency, for all orders, in high-pass as in low-pass.
func TestButterworthIsMinus3dBAtCutoff(t *testing.T) {
	for _, fs := range []float64{44100, 48000, 96000} {
		for order := 1; order <= butterworthMaxOrder; order++ {
			for _, high := range []bool{true, false} {
				chain := butterworth(fs, 1000, 0, order, high)
				if got := responseDB(chain, fs, 1000); math.Abs(got+3.0103) > 0.05 {
					t.Errorf("%.0f Hz, order %d, high=%v: %.3f dB at the cutoff, want −3.01", fs, order, high, got)
				}
			}
		}
	}
}

// Slope of 6·n dB per octave: at 2 and 4 times (or half and a quarter of) the cutoff, the gain
// follows the Butterworth curve 10·log10(1 + r^2n).
func TestButterworthSlope(t *testing.T) {
	const fs = 96000
	for order := 1; order <= butterworthMaxOrder; order++ {
		for _, r := range []float64{2, 4} {
			want := -10 * math.Log10(1+math.Pow(r, 2*float64(order)))
			if got := responseDB(butterworth(fs, 1000, 0, order, false), fs, 1000*r); math.Abs(got-want) > 0.5 {
				t.Errorf("low-pass order %d at %g×fc: %.2f dB, want %.2f", order, r, got, want)
			}
			if got := responseDB(butterworth(fs, 1000, 0, order, true), fs, 1000/r); math.Abs(got-want) > 0.5 {
				t.Errorf("high-pass order %d at fc/%g: %.2f dB, want %.2f", order, r, got, want)
			}
		}
	}
}

// The passband is flat, and a single filter does not go through the same sections twice.
func TestButterworthPassbandIsFlat(t *testing.T) {
	const fs = 44100
	for order := 1; order <= butterworthMaxOrder; order++ {
		if g := responseDB(butterworth(fs, 500, 0, order, true), fs, 10000); math.Abs(g) > 0.1 {
			t.Errorf("high-pass order %d at 10 kHz: %.3f dB", order, g)
		}
		if g := responseDB(butterworth(fs, 8000, 0, order, false), fs, 400); math.Abs(g) > 0.1 {
			t.Errorf("low-pass order %d at 400 Hz: %.3f dB", order, g)
		}
	}
}

// Order 2: the Q of the band is respected (1/√2 by default), and the Q resonance shows at the cutoff.
func TestFilterOrderTwoUsesQ(t *testing.T) {
	const fs = 44100
	if g := responseDB(butterworth(fs, 1000, 0, 2, false), fs, 1000); math.Abs(g+3.0103) > 0.05 {
		t.Errorf("default Q: %.3f dB at the cutoff", g)
	}
	if g := responseDB(butterworth(fs, 1000, 2, 2, false), fs, 1000); math.Abs(g-6.02) > 0.1 {
		t.Errorf("Q = 2: %.3f dB at the cutoff, want +6.02 (gain = Q)", g)
	}
	// order 0 equals order 2; an out-of-bounds order is clamped to [1, 8]
	for _, tc := range [][2]int{{0, 2}, {-3, 2}, {99, 8}} {
		a := butterworth(fs, 1000, 0, tc[0], true)
		b := butterworth(fs, 1000, 0, tc[1], true)
		if len(a) != len(b) || responseDB(a, fs, 300) != responseDB(b, fs, 300) {
			t.Errorf("order %d: must behave like order %d", tc[0], tc[1])
		}
	}
}

// The gain of a filter band is meaningless: it is ignored, including at 0 (which, for the
// other types, disables the band).
func TestFilterBandsIgnoreGain(t *testing.T) {
	const fs = 44100
	for _, typ := range []BandType{HighPass, LowPass} {
		ref := designBands(fs, []Band{{Type: typ, FreqHz: 1000, Order: 4}})
		if len(ref) != 2 {
			t.Fatalf("type %d: %d sections, want 2", typ, len(ref))
		}
		for _, g := range []float64{0, 12, -12, math.NaN()} {
			got := designBands(fs, []Band{{Type: typ, FreqHz: 1000, Order: 4, GainDB: g}})
			if len(got) != len(ref) || responseDB(got, fs, 500) != responseDB(ref, fs, 500) {
				t.Errorf("type %d, gain %v: the gain must be ignored", typ, g)
			}
		}
	}
}

// Zero, negative, NaN frequency or beyond Nyquist: the band is ignored.
func TestFilterInvalidCutoffsAreIgnored(t *testing.T) {
	const fs = 44100
	in := sine(1000, fs, 4000)
	for _, f := range []float64{0, -100, math.NaN(), fs / 2, 30000} {
		for _, typ := range []BandType{HighPass, LowPass} {
			out, _ := io.ReadAll(Equalizer(bytes.NewReader(in), fs, 1, []Band{{Type: typ, FreqHz: f}}))
			if !bytes.Equal(in, out) {
				t.Errorf("type %d, frequency %v: the signal must stay intact", typ, f)
			}
		}
	}
	for _, c := range []func(io.Reader, int, int, float64, int) io.Reader{HighPassFilter, LowPassFilter} {
		if out, _ := io.ReadAll(c(bytes.NewReader(in), 0, 1, 1000, 2)); !bytes.Equal(in, out) {
			t.Error("sampleRate 0: the signal must stay intact")
		}
	}
}

// End to end, on a stream: gain measured at several frequencies, for both functions.
func TestHighLowPassFilterStream(t *testing.T) {
	const fs = 44100
	gain := func(f func(io.Reader, int, int, float64, int) io.Reader, freq float64, order int) float64 {
		in := tone(freq, 8000, fs, 2*fs)
		out, err := io.ReadAll(f(bytes.NewReader(in), fs, 1, 1000, order))
		if err != nil || len(out) != len(in) {
			t.Fatalf("err=%v length %d/%d", err, len(out), len(in))
		}
		return 20 * math.Log10(goertzel(out, freq, fs)/goertzel(in, freq, fs))
	}
	for _, order := range []int{1, 2, 3, 4} { // beyond, the attenuation falls below the 16-bit quantization floor
		wantHigh := -10 * math.Log10(1+math.Pow(4, 2*float64(order))) // at fc/4
		if g := gain(HighPassFilter, 250, order); math.Abs(g-wantHigh) > 1 {
			t.Errorf("high-pass order %d at 250 Hz: %.2f dB, want %.2f", order, g, wantHigh)
		}
		if g := gain(HighPassFilter, 8000, order); math.Abs(g) > 0.2 {
			t.Errorf("high-pass order %d at 8 kHz: %.2f dB, want 0", order, g)
		}
		if g := gain(LowPassFilter, 4000, order); math.Abs(g-wantHigh) > 1 {
			t.Errorf("low-pass order %d at 4 kHz: %.2f dB, want %.2f", order, g, wantHigh)
		}
		if g := gain(LowPassFilter, 100, order); math.Abs(g) > 0.2 {
			t.Errorf("low-pass order %d at 100 Hz: %.2f dB, want 0", order, g)
		}
	}
}

// The filters combine with the other bands of an Equalizer, in order, and the fragmented
// read gives the same result.
func TestFilterCombinesWithOtherBands(t *testing.T) {
	const fs = 44100
	bands := []Band{
		{Type: HighPass, FreqHz: 80, Order: 4},
		{Type: Peaking, FreqHz: 1000, GainDB: 6, Q: 1},
		{Type: LowPass, FreqHz: 12000, Order: 2},
	}
	in := sine(1000, fs, 8000)
	one, _ := io.ReadAll(Equalizer(bytes.NewReader(in), fs, 1, bands))
	if g := 20 * math.Log10(goertzel(one, 1000, fs)/goertzel(in, 1000, fs)); math.Abs(g-6) > 0.3 {
		t.Errorf("+6 dB bell between the two filters: %.2f dB", g)
	}
	// order 4: 2 sections; bell: 1; order 2: 1
	if n := len(designBands(fs, bands)); n != 4 {
		t.Errorf("%d sections, want 4", n)
	}
	got, _ := io.ReadAll(iotest.OneByteReader(Equalizer(bytes.NewReader(in), fs, 1, bands)))
	if !bytes.Equal(got, one) {
		t.Error("the fragmented read must give the same result")
	}
}
