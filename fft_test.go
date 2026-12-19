package audioprofile

import (
	"math"
	"math/cmplx"
	"math/rand"
	"testing"
)

func naiveDFT(re, im []float64) ([]float64, []float64) {
	n := len(re)
	outRe, outIm := make([]float64, n), make([]float64, n)
	for k := 0; k < n; k++ {
		var s complex128
		for t := 0; t < n; t++ {
			s += complex(re[t], im[t]) * cmplx.Rect(1, -2*math.Pi*float64(k*t)/float64(n))
		}
		outRe[k], outIm[k] = real(s), imag(s)
	}
	return outRe, outIm
}

// The fast transform gives that of the definition, for several sizes and arbitrary complex inputs.
func TestFFTMatchesNaiveDFT(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	for _, n := range []int{2, 4, 8, 16, 64, 256} {
		re, im := make([]float64, n), make([]float64, n)
		for i := range re {
			re[i], im[i] = rng.NormFloat64(), rng.NormFloat64()
		}
		wantRe, wantIm := naiveDFT(re, im)
		newFFT(n).transform(re, im)
		for k := range re {
			if math.Abs(re[k]-wantRe[k]) > 1e-9 || math.Abs(im[k]-wantIm[k]) > 1e-9 {
				t.Fatalf("n=%d, bin %d: (%g, %g), want (%g, %g)", n, k, re[k], im[k], wantRe[k], wantIm[k])
			}
		}
	}
}

func TestFFTKnownSignals(t *testing.T) {
	const n = 1024
	f := newFFT(n)
	// an impulse has a flat spectrum
	re, im := make([]float64, n), make([]float64, n)
	re[0] = 1
	f.transform(re, im)
	for k := range re {
		if math.Abs(re[k]-1) > 1e-12 || math.Abs(im[k]) > 1e-12 {
			t.Fatalf("impulsion: case %d = (%g, %g)", k, re[k], im[k])
		}
	}
	// a cosine of 100 cycles falls in bin 100 (and its mirror), with amplitude n/2
	for i := range re {
		re[i], im[i] = math.Cos(2*math.Pi*100*float64(i)/n), 0
	}
	f.transform(re, im)
	for k := range re {
		mag := math.Hypot(re[k], im[k])
		if k == 100 || k == n-100 {
			if math.Abs(mag-n/2) > 1e-6 {
				t.Errorf("bin %d: %g, want %d", k, mag, n/2)
			}
		} else if mag > 1e-6 {
			t.Errorf("bin %d: %g, want 0", k, mag)
		}
	}
	// Parseval: energy is conserved (up to a factor n)
	rng := rand.New(rand.NewSource(2))
	var energy float64
	for i := range re {
		re[i], im[i] = rng.NormFloat64(), 0
		energy += re[i] * re[i]
	}
	f.transform(re, im)
	var spectral float64
	for k := range re {
		spectral += re[k]*re[k] + im[k]*im[k]
	}
	if math.Abs(spectral/n-energy) > 1e-6*energy {
		t.Errorf("Parseval: %g versus %g", spectral/n, energy)
	}
}
