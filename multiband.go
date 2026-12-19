package audioprofile

import (
	"io"
	"math"
)

// MultibandSettings describes a multiband compressor.
type MultibandSettings struct {
	// Crossovers gives the split frequencies in Hz, strictly increasing:
	// n frequencies cut the spectrum into n+1 bands.
	Crossovers []float64
	// Bands gives the compressor of each band, from lowest to highest:
	// len(Bands) must equal len(Crossovers)+1. A compressor with no effect (ratio ≤ 1 and
	// zero makeup) leaves its band intact.
	Bands []CompressorSettings
}

// MultibandCompressor returns a PCM stream (s16le, interleaved) in which each frequency
// band is compressed separately: loud bass no longer makes the treble
// "pump", as it would with a wideband compressor.
//
// The spectrum is split by 4th-order Linkwitz-Riley filters (two
// cascaded Butterworths on each side, −6 dB at the crossover frequency).
// With three crossovers or more, the low bands also go through an
// all-pass filter at the higher crossovers, so that the sum of the bands keeps
// a flat magnitude: without compression, the response is flat to ±0.1 dB (only the
// phase rotates). The filters are minimum-phase, not linear-phase.
//
// In each band, the level is detected on the loudest channel and the same
// gain is applied to all channels (linked detection, like Compressor).
//
// The stream is returned as is if sampleRate <= 0, if len(Bands) != len(Crossovers)+1,
// if the crossovers are not strictly increasing and between 0 and
// the Nyquist frequency, or if no band has any effect.
func MultibandCompressor(src io.Reader, sampleRate, channels int, s MultibandSettings) io.Reader {
	return newChainReader(src, sampleRate, channels, chain{multi: &s})
}

// lr4 is a 4th-order Linkwitz-Riley filter: two cascaded 2nd-order Butterworths.
type lr4 [2]biquad

func newLR4(c coeffs) lr4 { return lr4{{coef: c}, {coef: c}} }

func (f *lr4) process(x float64) float64 { return f[1].process(f[0].process(x)) }

// bandSplitter splits a channel into bands and recombines them.
type bandSplitter struct {
	lp, hp []lr4   // split at each frequency: lp[j] keeps band j, hp[j] goes on to the rest
	ap     [][]lr4 // ap[i][k]: low half of the all-pass applied to band i at crossover i+1+k
	aph    [][]lr4 // ... and its high half (low + high = all-pass)
}

// multiband compresses each band of a multichannel stream.
type multiband struct {
	split []bandSplitter // one per channel
	comps []*compressor  // one per band (nil = band left intact)
	sig   [][]float64    // sig[band][channel]: work buffer
}

// newMultiband returns nil if the configuration is invalid or has no effect.
func newMultiband(fs float64, channels int, s *MultibandSettings) *multiband {
	if s == nil || fs <= 0 || channels < 1 || len(s.Bands) != len(s.Crossovers)+1 || len(s.Bands) < 2 {
		return nil
	}
	prev := 0.0
	for _, f := range s.Crossovers {
		if math.IsNaN(f) || f <= prev || f >= fs/2 {
			return nil
		}
		prev = f
	}
	nb := len(s.Bands)
	m := &multiband{comps: make([]*compressor, nb), sig: make([][]float64, nb)}
	active := false
	for b := range s.Bands {
		m.comps[b] = newCompressor(fs, &s.Bands[b])
		active = active || m.comps[b] != nil
		m.sig[b] = make([]float64, channels)
	}
	if !active {
		return nil
	}
	n := nb - 1
	m.split = make([]bandSplitter, channels)
	for ch := range m.split {
		sp := &m.split[ch]
		for _, f := range s.Crossovers {
			sp.lp = append(sp.lp, newLR4(lowPass(fs, f, defaultQ)))
			sp.hp = append(sp.hp, newLR4(highPass(fs, f, defaultQ)))
		}
		sp.ap = make([][]lr4, n)
		sp.aph = make([][]lr4, n)
		for i := 0; i < n; i++ {
			for j := i + 1; j < n; j++ {
				sp.ap[i] = append(sp.ap[i], newLR4(lowPass(fs, s.Crossovers[j], defaultQ)))
				sp.aph[i] = append(sp.aph[i], newLR4(highPass(fs, s.Crossovers[j], defaultQ)))
			}
		}
	}
	return m
}

// apply processes a frame (one sample per channel, int16 scale) in place.
func (m *multiband) apply(frame []float64) {
	n := len(m.comps) - 1
	for ch, x := range frame {
		sp := &m.split[ch]
		rest := x
		for i := 0; i < n; i++ {
			low := sp.lp[i].process(rest)
			rest = sp.hp[i].process(rest)
			for k := range sp.ap[i] { // all-pass of the higher crossovers
				low = sp.ap[i][k].process(low) + sp.aph[i][k].process(low)
			}
			m.sig[i][ch] = low
		}
		m.sig[n][ch] = rest
	}
	for b, c := range m.comps {
		if c != nil {
			c.apply(m.sig[b])
		}
	}
	for ch := range frame {
		y := 0.0
		for b := range m.sig {
			y += m.sig[b][ch]
		}
		frame[ch] = y
	}
}

// scaleMultiband scales a multiband setting to an intensity (see scaleCompression).
func scaleMultiband(s MultibandSettings, intensity float64) MultibandSettings {
	bands := make([]CompressorSettings, len(s.Bands))
	for i, c := range s.Bands {
		bands[i] = scaleCompression(c, intensity)
	}
	s.Bands = bands
	return s
}
