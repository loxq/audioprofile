package audioprofile

import (
	"math"
	"math/bits"
)

// fft is a fast Fourier transform (radix 2, in place) of fixed size. It is used for Meter's spectrum analysis;
// it is not thread-safe (the work buffers belong to the caller).
type fft struct {
	n        int
	cos, sin []float64 // the n/2 roots of unity, cos(2πk/n) and −sin(2πk/n)
	rev      []int     // bit-reversal permutation
}

// newFFT prepares a transform of size n, a power of two of at least 2.
func newFFT(n int) *fft {
	f := &fft{n: n, cos: make([]float64, n/2), sin: make([]float64, n/2), rev: make([]int, n)}
	for k := range f.cos {
		a := 2 * math.Pi * float64(k) / float64(n)
		f.cos[k], f.sin[k] = math.Cos(a), -math.Sin(a)
	}
	shift := bits.UintSize - bits.Len(uint(n-1))
	for i := range f.rev {
		f.rev[i] = int(bits.Reverse(uint(i)) >> shift)
	}
	return f
}

// transform computes the forward transform of (re, im), of length n, in place.
func (f *fft) transform(re, im []float64) {
	for i, j := range f.rev {
		if i < j {
			re[i], re[j] = re[j], re[i]
			im[i], im[j] = im[j], im[i]
		}
	}
	for size := 2; size <= f.n; size <<= 1 {
		half, step := size/2, f.n/size
		for start := 0; start < f.n; start += size {
			for k := 0; k < half; k++ {
				c, s := f.cos[k*step], f.sin[k*step]
				a, b := start+k, start+k+half
				tr := re[b]*c - im[b]*s
				ti := re[b]*s + im[b]*c
				re[b], im[b] = re[a]-tr, im[a]-ti
				re[a], im[a] = re[a]+tr, im[a]+ti
			}
		}
	}
}
