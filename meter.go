package audioprofile

import (
	"io"
	"math"
	"sync"
)

const (
	// MeterFloorDB is the value returned for a zero or unknown level (silence, window not yet filled): a finite
	// number, so that a snapshot can be written as is in JSON.
	MeterFloorDB = -120.0

	meterSubMs     = 10  // duration of a measurement step
	meterPeakSteps = 20  // peak window: 200 ms
	meterRMSSteps  = 30  // RMS level window: 300 ms (that of a VU meter)
	meterMomSteps  = 40  // momentary loudness: 400 ms
	meterShortStep = 300 // short-term loudness: 3 s
	meterFFTSize   = 4096
	meterBands     = 64
	meterLowHz     = 20.0
	meterHighHz    = 20000.0
)

// Meter measures a PCM stream (s16le, interleaved) on the fly without modifying it: peak and RMS levels per channel,
// momentary and short-term loudness (EBU R128), spectrum in bands. It is what is needed to display a VU meter or
// an analyzer, or to monitor a stream in production (silence, clipping, loudness drift).
//
// A Meter plugs in like an io.TeeReader: Wrap returns the stream, identical, measured on the way; or Write receives the
// bytes (it is an io.Writer, for io.MultiWriter or io.TeeReader). Bytes can arrive in pieces of
// any size. Snapshot can be read from any goroutine, without disturbing the stream: it consumes
// nothing, and several readers (several open pages) see the same values.
//
// One Meter for the stream before processing and another for the stream after show what the chain does.
type Meter struct {
	rate, channels int
	valid          bool
	subFrames      int // frames per measurement step

	mu      sync.Mutex
	pending []byte // bytes of an incomplete frame
	frames  int64  // frames measured since the start
	clips   int64  // samples at full scale
	shelf   [][2]biquad
	// current step
	curN     int
	curSumSq []float64
	curPeak  []float64
	curKW    float64
	// ring of finished steps
	ringSumSq []float64 // [step*channels + channel]
	ringPeak  []float64
	ringKW    []float64 // K-weighted energy of the step, summed over the channels, per frame
	ringHead  int       // next step to write
	ringCount int       // steps written, at most meterShortStep
	// spectrum: the last meterFFTSize frames, mixed to mono
	mono     []float32
	monoHead int
	spectrum spectrumAnalyzer
}

// spectrumAnalyzer keeps what is needed to compute the spectrum: window, transform, bands, and the last result.
type spectrumAnalyzer struct {
	mu       sync.Mutex // protects the work buffers and the cache
	fft      *fft
	window   []float64
	re, im   []float64
	loBin    []int // first and last bin of each band
	hiBin    []int
	freqs    []float64
	cacheKey int64 // number of frames of the last computation (−1: none)
	cache    []float64
}

// MeterSnapshot is the state of a Meter at a given moment. Levels are in dBFS (0 = full scale of a sine), loudness in
// LUFS; MeterFloorDB means silence or a value not yet known.
type MeterSnapshot struct {
	Frames int64 // frames measured since the start

	PeakDBFS  []float64 // per channel: sample peak over the last 200 ms
	RMSDBFS   []float64 // per channel: RMS level over the last 300 ms
	ClipCount int64     // samples at full scale since the start (cumulative: compare two snapshots)

	MomentaryLUFS  float64 // loudness over 400 ms
	MomentaryValid bool    // at least 400 ms measured
	ShortTermLUFS  float64 // loudness over 3 s
	ShortTermValid bool    // at least 3 s measured

	// SpectrumDBFS: level of each band of SpectrumFreqs, over the last 4096 frames (Hann window). In a
	// band, it is the strongest bin of the transform: a sine of amplitude A reads 20·log10(A) there to within 1.4 dB, noise reads
	// flat.
	SpectrumDBFS []float64
}

// NewMeter returns a meter for a stream of sampleRate Hz and channels channels. With invalid parameters, it ignores
// what is sent to it and only returns silence values.
func NewMeter(sampleRate, channels int) *Meter {
	m := &Meter{rate: sampleRate, channels: channels}
	m.spectrum.cacheKey = -1
	if sampleRate <= 0 || channels < 1 {
		m.spectrum.freqs = []float64{}
		return m
	}
	m.valid = true
	m.subFrames = int(math.Round(float64(meterSubMs) / 1000 * float64(sampleRate))) // careful: meterSubMs / 1000 alone would be an integer division
	if m.subFrames < 1 {
		m.subFrames = 1
	}
	s, h := kWeighting(float64(sampleRate))
	m.shelf = make([][2]biquad, channels)
	for ch := range m.shelf {
		m.shelf[ch] = [2]biquad{{coef: s}, {coef: h}}
	}
	m.curSumSq = make([]float64, channels)
	m.curPeak = make([]float64, channels)
	m.ringSumSq = make([]float64, meterShortStep*channels)
	m.ringPeak = make([]float64, meterShortStep*channels)
	m.ringKW = make([]float64, meterShortStep)
	m.mono = make([]float32, meterFFTSize)
	m.initSpectrum()
	return m
}

func (m *Meter) initSpectrum() {
	sp := &m.spectrum
	sp.fft = newFFT(meterFFTSize)
	sp.window = make([]float64, meterFFTSize)
	for i := range sp.window {
		sp.window[i] = 0.5 - 0.5*math.Cos(2*math.Pi*float64(i)/float64(meterFFTSize)) // periodic Hann
	}
	sp.re, sp.im = make([]float64, meterFFTSize), make([]float64, meterFFTSize)
	hi := math.Min(meterHighHz, float64(m.rate)/2*0.95)
	lo := meterLowHz
	if hi <= lo*2 { // tiny sample rate: a single flat band
		hi = lo * 2
	}
	binHz := float64(m.rate) / meterFFTSize
	ratio := math.Pow(hi/lo, 1.0/meterBands)
	maxBin := meterFFTSize/2 - 1
	for b := 0; b < meterBands; b++ {
		fLo, fHi := lo*math.Pow(ratio, float64(b)), lo*math.Pow(ratio, float64(b+1))
		center := math.Sqrt(fLo * fHi)
		first, last := int(math.Ceil(fLo/binHz)), int(math.Floor(fHi/binHz))
		if last < first { // band narrower than a bin: the bin closest to the center
			first = int(math.Round(center / binHz))
			last = first
		}
		first, last = min(max(first, 1), maxBin), min(max(last, 1), maxBin)
		sp.loBin, sp.hiBin = append(sp.loBin, first), append(sp.hiBin, last)
		sp.freqs = append(sp.freqs, center)
	}
}

// SpectrumFreqs returns the center frequency (Hz) of each band of SpectrumDBFS: 64 bands spread on a
// logarithmic scale from 20 Hz to 20 kHz (or a little below Nyquist). The list is the same for the whole life of the Meter.
func (m *Meter) SpectrumFreqs() []float64 { return append([]float64{}, m.spectrum.freqs...) }

// Write measures p. It always returns len(p), nil: a Meter never interrupts a stream.
func (m *Meter) Write(p []byte) (int, error) {
	n := len(p)
	if !m.valid || n == 0 {
		return n, nil
	}
	frameSize := m.channels * bytesPerSm
	m.mu.Lock()
	defer m.mu.Unlock()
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

// Wrap returns src unchanged, measuring what passes.
func (m *Meter) Wrap(src io.Reader) io.Reader { return &meterReader{src: src, m: m} }

type meterReader struct {
	src io.Reader
	m   *Meter
}

func (r *meterReader) Read(p []byte) (int, error) {
	n, err := r.src.Read(p)
	if n > 0 {
		r.m.Write(p[:n])
	}
	return n, err
}

// frame measures a complete frame (m.mu held).
func (m *Meter) frame(b []byte) {
	var mono float64
	for ch := 0; ch < m.channels; ch++ {
		raw := int16(uint16(b[2*ch]) | uint16(b[2*ch+1])<<8)
		v := float64(raw)
		if raw == math.MaxInt16 || raw == math.MinInt16 {
			m.clips++
		}
		a := math.Abs(v)
		m.curSumSq[ch] += v * v
		if a > m.curPeak[ch] {
			m.curPeak[ch] = a
		}
		z := m.shelf[ch][1].process(m.shelf[ch][0].process(v / 32768))
		m.curKW += z * z
		mono += v
	}
	m.mono[m.monoHead] = float32(mono / float64(m.channels) / 32768)
	if m.monoHead++; m.monoHead == len(m.mono) {
		m.monoHead = 0
	}
	m.frames++
	if m.curN++; m.curN == m.subFrames {
		m.endStep()
	}
}

// endStep stores the step that has just finished in the ring.
func (m *Meter) endStep() {
	base := m.ringHead * m.channels
	copy(m.ringSumSq[base:base+m.channels], m.curSumSq)
	copy(m.ringPeak[base:base+m.channels], m.curPeak)
	m.ringKW[m.ringHead] = m.curKW / float64(m.subFrames)
	for ch := range m.curSumSq {
		m.curSumSq[ch], m.curPeak[ch] = 0, 0
	}
	m.curKW, m.curN = 0, 0
	if m.ringHead++; m.ringHead == meterShortStep {
		m.ringHead = 0
	}
	if m.ringCount < meterShortStep {
		m.ringCount++
	}
}

func toDB(power float64) float64 {
	if !(power > 1e-12) { // includes NaN and zero
		return MeterFloorDB
	}
	return math.Max(MeterFloorDB, 10*math.Log10(power))
}

// lastSteps returns the indices of the last n steps written, from most recent to oldest (at most ringCount).
func (m *Meter) lastSteps(n int) []int {
	n = min(n, m.ringCount)
	idx := make([]int, n)
	for i := range idx {
		idx[i] = (m.ringHead - 1 - i + meterShortStep) % meterShortStep
	}
	return idx
}

// Snapshot returns the state of the measurement. It consumes nothing and can be called from any goroutine.
func (m *Meter) Snapshot() MeterSnapshot {
	if !m.valid {
		return MeterSnapshot{PeakDBFS: []float64{}, RMSDBFS: []float64{}, SpectrumDBFS: []float64{}, MomentaryLUFS: MeterFloorDB, ShortTermLUFS: MeterFloorDB}
	}
	m.mu.Lock()
	snap := MeterSnapshot{Frames: m.frames, ClipCount: m.clips, PeakDBFS: make([]float64, m.channels), RMSDBFS: make([]float64, m.channels),
		MomentaryLUFS: MeterFloorDB, ShortTermLUFS: MeterFloorDB}
	peakIdx, rmsIdx := m.lastSteps(meterPeakSteps), m.lastSteps(meterRMSSteps)
	for ch := 0; ch < m.channels; ch++ {
		peak, sum := 0.0, 0.0
		for _, i := range peakIdx {
			peak = math.Max(peak, m.ringPeak[i*m.channels+ch])
		}
		peak = math.Max(peak, m.curPeak[ch]) // the current step counts too: a peak must not wait 10 ms
		for _, i := range rmsIdx {
			sum += m.ringSumSq[i*m.channels+ch]
		}
		snap.PeakDBFS[ch] = peakDB(peak)
		if len(rmsIdx) > 0 {
			snap.RMSDBFS[ch] = toDB(sum / float64(len(rmsIdx)*m.subFrames) / 32768 / 32768)
		} else {
			snap.RMSDBFS[ch] = MeterFloorDB
		}
	}
	snap.MomentaryLUFS, snap.MomentaryValid = m.loudness(meterMomSteps)
	snap.ShortTermLUFS, snap.ShortTermValid = m.loudness(meterShortStep)
	frames := m.frames
	var ring []float32
	if frames > 0 { // before the ring is full, its empty bins are zeros, the oldest ones
		ring = make([]float32, len(m.mono))
		copy(ring, m.mono[m.monoHead:]) // oldest first
		copy(ring[len(m.mono)-m.monoHead:], m.mono[:m.monoHead])
	}
	m.mu.Unlock()

	snap.SpectrumDBFS = m.spectrumOf(frames, ring)
	return snap
}

func peakDB(v float64) float64 {
	if v <= 0 {
		return MeterFloorDB
	}
	return math.Max(MeterFloorDB, 20*math.Log10(v/32768))
}

// loudness gives the loudness over the last steps steps; valid is false until the window is full.
func (m *Meter) loudness(steps int) (lufsValue float64, valid bool) {
	idx := m.lastSteps(steps)
	if len(idx) == 0 {
		return MeterFloorDB, false
	}
	sum := 0.0
	for _, i := range idx {
		sum += m.ringKW[i]
	}
	e := sum / float64(len(idx))
	if !(e > 1e-12) {
		return MeterFloorDB, len(idx) == steps
	}
	return math.Max(MeterFloorDB, lufs(e)), len(idx) == steps
}

// spectrumOf computes the spectrum of the last frames (ring: oldest first, or nil if there are none). The result
// is kept as long as no frame arrives: several readers at the same moment do not redo the computation.
func (m *Meter) spectrumOf(frames int64, ring []float32) []float64 {
	sp := &m.spectrum
	sp.mu.Lock()
	defer sp.mu.Unlock()
	if sp.cacheKey == frames && sp.cache != nil {
		return append([]float64(nil), sp.cache...)
	}
	out := make([]float64, meterBands)
	for i := range out {
		out[i] = MeterFloorDB
	}
	if ring != nil {
		for i := range sp.re {
			sp.re[i], sp.im[i] = float64(ring[i])*sp.window[i], 0
		}
		sp.fft.transform(sp.re, sp.im)
		// a sine of amplitude A gives |X| = A·N/4 with a Hann window (coherent gain 1/2): A = 4|X|/N
		scale := 4.0 / meterFFTSize
		for b := range out {
			peak := 0.0
			for k := sp.loBin[b]; k <= sp.hiBin[b]; k++ {
				peak = math.Max(peak, math.Hypot(sp.re[k], sp.im[k]))
			}
			if a := peak * scale; a > 1e-6 {
				out[b] = math.Max(MeterFloorDB, 20*math.Log10(a))
			}
		}
	}
	sp.cacheKey, sp.cache = frames, append([]float64(nil), out...)
	return out
}
