package audioprofile

import (
	"io"
	"math"
	"sort"
)

// Loudness is the result of a loudness measurement according to ITU-R BS.1770-4 and EBU R128.
type Loudness struct {
	IntegratedLUFS float64 // integrated loudness, with double gating (−70 LUFS absolute, −10 LU relative); valid if Valid
	RangeLU        float64 // loudness range (LRA, EBU Tech 3342), in LU; valid if HasRange
	PeakDBFS       float64 // sample peak, in dBFS (silenceLevelDB for silence)

	Valid    bool // at least one 400 ms block above the gate: IntegratedLUFS is meaningful
	HasRange bool // at least one short-term level (3 s) above the gate: RangeLU is meaningful
}

const (
	lufsOffset      = -0.691 // offset of ITU-R BS.1770: −0.691 + 10·log10(sum of the filtered squares)
	absoluteGateLU  = -70.0  // absolute gate
	relativeGateLU  = -10.0  // relative gate of the integrated loudness
	rangeGateLU     = -20.0  // relative gate of the loudness range
	loudnessHopMs   = 100.0  // block step: one 400 ms block every 100 ms (75% overlap)
	momentaryBlocks = 4      // 400 ms = 4 steps
	shortTermBlocks = 30     // 3 s = 30 steps
)

// kWeighting returns the two filters of the K-weighting of ITU-R BS.1770: a high shelf
// (+4 dB around 1.7 kHz, which models the head) then a high-pass (38 Hz). The coefficients are
// computed for the sample rate (libebur128 formulas); at 48 kHz, they
// fall back on those of the recommendation's table.
func kWeighting(fs float64) (shelf, highPass coeffs) {
	{
		const f0, gainDB, q = 1681.974450955533, 3.999843853973347, 0.7071752369554196
		k := math.Tan(math.Pi * f0 / fs)
		vh := math.Pow(10, gainDB/20)
		vb := math.Pow(vh, 0.4996667741545416)
		a0 := 1 + k/q + k*k
		shelf = coeffs{
			b0: (vh + vb*k/q + k*k) / a0,
			b1: 2 * (k*k - vh) / a0,
			b2: (vh - vb*k/q + k*k) / a0,
			a1: 2 * (k*k - 1) / a0,
			a2: (1 - k/q + k*k) / a0,
		}
	}
	{
		const f0, q = 38.13547087602444, 0.5003270373238773
		k := math.Tan(math.Pi * f0 / fs)
		a0 := 1 + k/q + k*k
		highPass = coeffs{b0: 1, b1: -2, b2: 1, a1: 2 * (k*k - 1) / a0, a2: (1 - k/q + k*k) / a0}
	}
	return
}

// LoudnessMeter measures the loudness of a PCM stream (s16le, interleaved) on the fly: it
// receives bytes through Write, in pieces of any size, and keeps in
// memory only the energy of each 100 ms step.
//
// All channels have the same weight: this is exact in mono and stereo, approximate beyond
// (the recommendation weights the surround channels of 5.1 and ignores the bass channel).
type LoudnessMeter struct {
	channels int
	hop      int // frames per 100 ms step
	valid    bool

	shelf, hp [][2]biquad // a pair of filters per channel: [0] = shelf, [1] = high-pass
	pending   []byte      // bytes of an incomplete frame

	acc   float64   // sum of the filtered squares of the current step, all channels combined
	inHop int       // frames in the current step
	steps []float64 // mean energy of each finished step (sum over the channels, per sample)
	peak  float64   // largest absolute value seen (16-bit scale)
}

// NewLoudnessMeter returns a loudness meter for a stream of sampleRate Hz and channels
// channels. With invalid parameters, it ignores what is sent to it and produces no
// valid result.
func NewLoudnessMeter(sampleRate, channels int) *LoudnessMeter {
	m := &LoudnessMeter{channels: channels}
	if sampleRate <= 0 || channels < 1 {
		return m
	}
	m.valid = true
	m.hop = int(math.Round(loudnessHopMs / 1000 * float64(sampleRate)))
	if m.hop < 1 {
		m.hop = 1
	}
	s, h := kWeighting(float64(sampleRate))
	m.shelf = make([][2]biquad, channels)
	for ch := range m.shelf {
		m.shelf[ch] = [2]biquad{{coef: s}, {coef: h}}
	}
	return m
}

// Write adds samples to the measurement. It always returns len(p), nil.
func (m *LoudnessMeter) Write(p []byte) (int, error) {
	n := len(p)
	if !m.valid {
		return n, nil
	}
	frameSize := m.channels * bytesPerSm
	if len(m.pending) > 0 {
		need := frameSize - len(m.pending)
		if len(p) < need {
			m.pending = append(m.pending, p...)
			return n, nil
		}
		m.pending = append(m.pending, p[:need]...)
		m.frame(m.pending)
		m.pending = m.pending[:0]
		p = p[need:]
	}
	for len(p) >= frameSize {
		m.frame(p[:frameSize])
		p = p[frameSize:]
	}
	m.pending = append(m.pending, p...)
	return n, nil
}

// frame processes a complete frame.
func (m *LoudnessMeter) frame(b []byte) {
	for ch := 0; ch < m.channels; ch++ {
		v := float64(int16(uint16(b[2*ch]) | uint16(b[2*ch+1])<<8))
		m.peak = math.Max(m.peak, math.Abs(v))
		z := m.shelf[ch][1].process(m.shelf[ch][0].process(v / 32768))
		m.acc += z * z
	}
	m.inHop++
	if m.inHop == m.hop {
		m.steps = append(m.steps, m.acc/float64(m.hop))
		m.acc, m.inHop = 0, 0
	}
}

// lufs converts a mean energy (sum over the channels) to LUFS.
func lufs(energy float64) float64 { return lufsOffset + 10*math.Log10(energy) }

// Loudness returns the measurement over everything received. It can be called at any time,
// and the measurement can continue afterwards.
func (m *LoudnessMeter) Loudness() Loudness {
	res := Loudness{PeakDBFS: silenceLevelDB}
	if m.peak > 0 {
		res.PeakDBFS = 20 * math.Log10(m.peak/32768)
	}
	// 400 ms blocks (average of 4 steps) and 3 s short-term levels (average of 30 steps)
	blocks := slidingMean(m.steps, momentaryBlocks)
	if g, ok := gatedMean(blocks, absoluteGateLU, relativeGateLU); ok {
		res.IntegratedLUFS, res.Valid = lufs(g), true
	}
	short := slidingMean(m.steps, shortTermBlocks)
	if lra, ok := loudnessRange(short); ok {
		res.RangeLU, res.HasRange = lra, true
	}
	return res
}

// slidingMean returns the sliding mean, over n values, of v (one value per complete window).
func slidingMean(v []float64, n int) []float64 {
	if len(v) < n {
		return nil
	}
	out := make([]float64, 0, len(v)-n+1)
	var sum float64
	for i, x := range v {
		sum += x
		if i >= n {
			sum -= v[i-n]
		}
		if i >= n-1 {
			out = append(out, sum/float64(n))
		}
	}
	return out
}

// gatedMean applies the absolute gate (absLU) then the relative gate (relLU below the mean of the
// remaining blocks) to block energies, and returns the mean energy of the retained blocks.
// Both gates are computed on the mean of the energies, never on a mean of LUFS.
func gatedMean(energies []float64, absLU, relLU float64) (float64, bool) {
	absE := math.Pow(10, (absLU-lufsOffset)/10)
	mean := func(keep func(e float64) bool) (float64, int) {
		var s float64
		var n int
		for _, e := range energies {
			if e > absE && keep(e) {
				s += e
				n++
			}
		}
		if n == 0 {
			return 0, 0
		}
		return s / float64(n), n
	}
	ungated, n := mean(func(float64) bool { return true })
	if n == 0 {
		return 0, false
	}
	relE := math.Pow(10, (lufs(ungated)+relLU-lufsOffset)/10)
	g, n := mean(func(e float64) bool { return e > relE })
	return g, n > 0
}

// loudnessRange computes the loudness range (EBU Tech 3342) from the short-term energies:
// absolute gate at −70 LUFS, relative gate at −20 LU, then the gap between the 10% and 95% percentiles.
func loudnessRange(shortTerm []float64) (float64, bool) {
	absE := math.Pow(10, (absoluteGateLU-lufsOffset)/10)
	var s float64
	var n int
	for _, e := range shortTerm {
		if e > absE {
			s += e
			n++
		}
	}
	if n == 0 {
		return 0, false
	}
	relE := math.Pow(10, (lufs(s/float64(n))+rangeGateLU-lufsOffset)/10)
	var levels []float64
	for _, e := range shortTerm {
		if e > absE && e > relE {
			levels = append(levels, lufs(e))
		}
	}
	if len(levels) == 0 {
		return 0, false
	}
	sort.Float64s(levels)
	at := func(p float64) float64 { return levels[int(p*float64(len(levels)-1)+0.5)] }
	return at(0.95) - at(0.10), true
}

// MeasureLoudness reads all of src and returns its loudness. Nothing is kept in memory apart from
// the energy of each 100 ms step (about 10 values per second).
func MeasureLoudness(src io.Reader, sampleRate, channels int) (Loudness, error) {
	m := NewLoudnessMeter(sampleRate, channels)
	_, err := io.Copy(m, src)
	return m.Loudness(), err
}
