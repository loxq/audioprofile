package audioprofile

import (
	"io"
	"math"
	"strings"
)

const (
	bytesPerSm = 2              // 16-bit PCM
	readChunk  = 4096           // read size (in frames) per pass
	defaultQ   = math.Sqrt2 / 2 // default Q (1/√2): flattest response without a resonance peak
	minQ       = 0.1
	maxBandDB  = 24.0 // maximum |gain| accepted per band

	postCeilingKnee = 0.8 // knee of the soft ceiling after the final filters (wider margin: they phase-shift the saturated wave)
)

// BandType is the filter type of an equalization band.
type BandType int

const (
	LowShelf  BandType = iota // boosts/cuts everything below FreqHz
	Peaking                   // bell centered on FreqHz
	HighShelf                 // boosts/cuts everything above FreqHz
	Gain                      // global gain over the whole spectrum (FreqHz and Q ignored)
	HighPass                  // Butterworth high-pass: cuts below FreqHz (GainDB ignored; see Order)
	LowPass                   // Butterworth low-pass: cuts above FreqHz (GainDB ignored; see Order)
	Notch                     // narrow band-stop centered on FreqHz, for example a 50 Hz hum (GainDB ignored; Q <= 0 → 10)
)

var bandTypeNames = [...]string{LowShelf: "lowshelf", Peaking: "peaking", HighShelf: "highshelf", Gain: "gain", HighPass: "highpass", LowPass: "lowpass", Notch: "notch"}

// BandTypes returns all band types, in the order of their constants.
func BandTypes() []BandType {
	ts := make([]BandType, len(bandTypeNames))
	for i := range ts {
		ts[i] = BandType(i)
	}
	return ts
}

// String returns the type name ("lowshelf", "peaking", "highshelf", "gain", "highpass", "lowpass", "notch"),
// or "unknown".
func (t BandType) String() string {
	if t < 0 || int(t) >= len(bandTypeNames) {
		return "unknown"
	}
	return bandTypeNames[t]
}

// ParseBandType finds a band type by its name (case- and space-insensitive).
func ParseBandType(name string) (BandType, bool) {
	name = strings.ToLower(strings.TrimSpace(name))
	for i, n := range bandTypeNames {
		if n == name {
			return BandType(i), true
		}
	}
	return LowShelf, false
}

// Band describes one band of a parametric equalizer.
type Band struct {
	Type   BandType
	FreqHz float64 // cutoff (shelf) or center (peaking) frequency
	GainDB float64 // gain in dB (positive = boosted), clamped to [-24, +24]
	Q      float64 // quality factor; <= 0 → 1/√2. The larger Q is, the narrower the band
	Order  int     // HighPass and LowPass only: filter order, from 1 to 8 (6 dB per octave and per order); <= 0 → 2
}

// Equalizer returns a PCM stream (s16le, interleaved) to which the bands are
// applied in series, in a single pass and without loading everything into memory.
//
//   - src        : input PCM stream (16-bit signed little-endian)
//   - sampleRate : sample rate in Hz (e.g. 44100)
//   - channels   : number of channels (1 = mono, 2 = stereo...)
//   - bands      : bands to apply
//
// Bands with no effect (zero gain, or frequency <= 0 or >= Nyquist outside the Gain type) are ignored;
// for HighPass and LowPass, the gain is meaningless and only the frequency matters.
// If none remain, or if sampleRate <= 0, the stream is returned as is.
func Equalizer(src io.Reader, sampleRate, channels int, bands []Band) io.Reader {
	return newEqualizerReader(src, sampleRate, channels, bands, nil, nil)
}

// chain describes the processing chain of a reader, in order:
// equalization → compressor → multiband compressor → saturation (+ output
// gain) → final filters → stereo widener → limiter.
type chain struct {
	bands  []Band              // equalization
	comp   *CompressorSettings // compressor (nil = none)
	multi  *MultibandSettings  // multiband compressor, after the compressor (nil = none)
	sat    *saturation         // saturation (nil = none)
	post   []coeffs            // filters applied after the saturation (tone, cabinet…)
	stereo *stereoSettings     // stereo widener (nil = none)
	limit  *LimiterSettings    // peak limiter, last stage (nil = none)

	// outLevel steers the loudness of the output of this chain (nil = none): its gain is applied just before
	// the limiter, and it measures what comes out of the limiter.
	outLevel *outLevelSettings

	// effects: frame-by-frame effects (transient shaper, reverb…),
	// applied in order after the widener and before the limiter.
	effects []effectSpec

	// then: chain applied next, without going back to integers (nil: none)
	then *chain
}

// frameStage is a processing stage that modifies a frame in place (one sample per
// channel, int16 scale).
type frameStage interface{ apply(frame []float64) }

// latencyStage is implemented by stages that delay their output by a few frames (for example a delay line
// modulated around a mean delay). The reader makes up for this delay: it discards the first output frames and flushes
// the end with silence, as for the limiter, so that the stream keeps its length and alignment.
type latencyStage interface{ latency() int }

// effectSpec is the setting of an effect: it knows how to build its stage for a given sample rate
// and number of channels, or returns nil if the effect has no effect.
type effectSpec interface {
	stage(fs float64, channels int) frameStage
}

// newEqualizerReader is Equalizer with, optionally, a compressor then a
// saturation applied in that order after the filters.
func newEqualizerReader(src io.Reader, sampleRate, channels int, bands []Band, comp *CompressorSettings, sat *saturation) io.Reader {
	return newChainReader(src, sampleRate, channels, chain{bands: bands, comp: comp, sat: sat})
}

// newChainReader builds a reader that applies the chain c.
func newChainReader(src io.Reader, sampleRate, channels int, c chain) io.Reader {
	if channels < 1 {
		channels = 1
	}
	var coefs, post []coeffs
	var cmp *compressor
	var sats []*saturator
	if sampleRate > 0 {
		fs := float64(sampleRate)
		coefs = designBands(fs, c.bands)
		cmp = newCompressor(fs, c.comp)
		if c.sat != nil {
			sats = newSaturators(fs, channels, *c.sat)
		}
		post = c.post
	}
	var next *reader
	if c.then != nil {
		next = newChainReader(nil, sampleRate, channels, *c.then).(*reader)
	}
	var wid *widener
	var mb *multiband
	var lim *limiter
	var lvl *outLevel
	var fx []frameStage
	fxLatency := 0
	if sampleRate > 0 {
		lim = newLimiter(float64(sampleRate), channels, c.limit)
		if c.outLevel != nil {
			lvl = newOutLevel(float64(sampleRate), channels, *c.outLevel)
		}
		wid = newWidener(float64(sampleRate), channels, c.stereo)
		mb = newMultiband(float64(sampleRate), channels, c.multi)
		for _, e := range c.effects {
			if st := e.stage(float64(sampleRate), channels); st != nil {
				fx = append(fx, st)
				if ls, ok := st.(latencyStage); ok {
					fxLatency += ls.latency()
				}
			}
		}
	}
	r := &reader{
		src: src, channels: channels, sat: sats, comp: cmp, multi: mb, wid: wid, lim: lim, lvl: lvl, fx: fx, skip: fxLatency, fxLatency: fxLatency,
		passthru: len(coefs) == 0 && sats == nil && cmp == nil && mb == nil && len(post) == 0 && wid == nil && lim == nil && lvl == nil && len(fx) == 0 && next == nil,
		next:     next,
		frame:    make([]float64, channels),
	}
	if !r.passthru {
		r.filters = make([][]biquad, channels)
		r.post = make([][]biquad, channels)
		for ch := range r.filters {
			r.filters[ch] = make([]biquad, len(coefs))
			for i, co := range coefs {
				r.filters[ch][i] = biquad{coef: co}
			}
			r.post[ch] = make([]biquad, len(post))
			for i, co := range post {
				r.post[ch][i] = biquad{coef: co}
			}
		}
	}
	return r
}

// designBands computes the coefficients of the useful bands (ignores the others).
func designBands(fs float64, bands []Band) []coeffs {
	var coefs []coeffs
	for _, b := range bands {
		if b.Type == HighPass || b.Type == LowPass {
			if b.FreqHz > 0 && b.FreqHz < fs/2 {
				coefs = append(coefs, butterworth(fs, b.FreqHz, b.Q, b.Order, b.Type == HighPass)...)
			}
			continue
		}
		if b.Type == Notch {
			if b.FreqHz > 0 && b.FreqHz < fs/2 {
				q := b.Q
				if q <= 0 {
					q = defaultNotchQ
				}
				coefs = append(coefs, notch(fs, b.FreqHz, math.Max(minQ, q)))
			}
			continue
		}
		if b.GainDB == 0 || math.IsNaN(b.GainDB) {
			continue
		}
		gain := math.Max(-maxBandDB, math.Min(maxBandDB, b.GainDB))
		if b.Type == Gain {
			coefs = append(coefs, coeffs{b0: math.Pow(10, gain/20)})
			continue
		}
		if b.FreqHz <= 0 || b.FreqHz >= fs/2 {
			continue
		}
		q := b.Q
		if q <= 0 {
			q = defaultQ
		}
		q = math.Max(minQ, q)
		switch b.Type {
		case LowShelf:
			coefs = append(coefs, lowShelf(fs, b.FreqHz, gain, q))
		case Peaking:
			coefs = append(coefs, peaking(fs, b.FreqHz, gain, q))
		case HighShelf:
			coefs = append(coefs, highShelf(fs, b.FreqHz, gain, q))
		}
	}
	return coefs
}

// defaultNotchQ is the quality factor of a Notch when Q <= 0: a narrow band
// (at 50 Hz, about 5 Hz wide at −3 dB), much narrower than the 1/√2 of the other bands.
const defaultNotchQ = 10.0

// butterworthMaxOrder is the maximum order of a HighPass or LowPass filter.
const butterworthMaxOrder = 8

// butterworth returns the sections of a high-pass (high) or low-pass Butterworth filter
// of order order (clamped to [1, 8], 2 if <= 0), with −3 dB at f0. Order 2 uses q
// (<= 0 → 1/√2); other orders impose the Q of each section: Q_j = 1/(2·sin((2j−1)π/2n))
// for the pole pairs, plus a first-order section if the order is odd.
func butterworth(fs, f0, q float64, order int, high bool) []coeffs {
	if order <= 0 {
		order = 2
	}
	if order > butterworthMaxOrder {
		order = butterworthMaxOrder
	}
	section := func(q float64) coeffs {
		if high {
			return highPass(fs, f0, q)
		}
		return lowPass(fs, f0, q)
	}
	if order == 2 {
		if q <= 0 {
			q = defaultQ
		}
		return []coeffs{section(math.Max(minQ, q))}
	}
	var out []coeffs
	if order%2 == 1 {
		out = append(out, onePole(fs, f0, high))
	}
	for j := 1; j <= order/2; j++ {
		out = append(out, section(1/(2*math.Sin(float64(2*j-1)*math.Pi/float64(2*order)))))
	}
	return out
}

// onePole: first-order filter (6 dB per octave), by bilinear transform.
func onePole(fs, f0 float64, high bool) coeffs {
	k := math.Tan(math.Pi * f0 / fs)
	a1 := (k - 1) / (1 + k)
	if high {
		return coeffs{b0: 1 / (1 + k), b1: -1 / (1 + k), a1: a1}
	}
	return coeffs{b0: k / (1 + k), b1: k / (1 + k), a1: a1}
}

// HighPassFilter returns a PCM stream (s16le, interleaved) whose bass below cutoffHz is cut
// (Butterworth filter of order order, from 1 to 8; 6 dB per octave and per order; <= 0 → 2).
// At the cutoff frequency, the gain is −3 dB. A frequency <= 0 or >= Nyquist leaves the
// stream as is.
func HighPassFilter(src io.Reader, sampleRate, channels int, cutoffHz float64, order int) io.Reader {
	return Equalizer(src, sampleRate, channels, []Band{{Type: HighPass, FreqHz: cutoffHz, Order: order}})
}

// LowPassFilter is the counterpart of HighPassFilter: it cuts the treble above cutoffHz.
func LowPassFilter(src io.Reader, sampleRate, channels int, cutoffHz float64, order int) io.Reader {
	return Equalizer(src, sampleRate, channels, []Band{{Type: LowPass, FreqHz: cutoffHz, Order: order}})
}

// NotchFilter returns a PCM stream (s16le, interleaved) in which a narrow band around freqHz is removed
// (second-order band-stop filter: the gain is zero at freqHz, and the −3 dB width is
// freqHz / q). q <= 0 → 10. To remove mains hum: NotchFilter(src, rate, ch, 50, 10),
// then 100, 150… for its harmonics. A frequency <= 0, NaN or >= Nyquist leaves the stream as is.
func NotchFilter(src io.Reader, sampleRate, channels int, freqHz, q float64) io.Reader {
	return Equalizer(src, sampleRate, channels, []Band{{Type: Notch, FreqHz: freqHz, Q: q}})
}

// singleBand applies a single band whose gain is intensity × maxGainDB,
// with intensity clamped to [-1, 1]. Used by the BassBoost, MidBoost
// and TrebleBoost presets.
func singleBand(src io.Reader, sampleRate, channels int, intensity float64, b Band) io.Reader {
	b.GainDB = math.Max(-1, math.Min(1, intensity)) * maxGainDB
	return Equalizer(src, sampleRate, channels, []Band{b})
}

// ---------------------------------------------------------------- reader

type reader struct {
	src       io.Reader
	channels  int
	filters   [][]biquad   // filters[channel][band]
	comp      *compressor  // compressor, after the filters (may be nil)
	multi     *multiband   // multiband compressor, after the compressor (may be nil)
	sat       []*saturator // saturation + output gain, one per channel, after the compressor (may be nil)
	post      [][]biquad   // post[channel][filter]: filters applied after the saturation
	wid       *widener     // stereo widener, after the final filters (may be nil)
	lim       *limiter     // look-ahead limiter, last stage (may be nil)
	lvl       *outLevel    // output-level controller: gain before the limiter, measure after it (may be nil)
	fx        []frameStage // frame-by-frame effects, after the widener and before the limiter
	skip      int          // effect output frames still to discard (their latency), before the limiter
	fxLatency int          // total latency of the effects, in frames
	frame     []float64    // work buffer: one frame (one sample per channel)
	passthru  bool
	next      *reader // next chain: it receives this one's frames as floats, without quantization (nil: none)

	buf     []byte // read buffer, processed in place
	pending []byte // bytes read but not yet forming a complete frame
	out     []byte // processed bytes, not yet returned to the caller
	err     error
}

func (r *reader) Read(p []byte) (int, error) {
	for len(r.out) == 0 {
		if r.err != nil {
			return 0, r.err
		}
		r.fill()
	}
	n := copy(p, r.out)
	r.out = r.out[n:]
	return n, nil
}

// fill reads a block from the source and processes the complete frames.
func (r *reader) fill() {
	frameSize := r.channels * bytesPerSm
	// the buffer is reused: fill is only called when all of r.out, which points to it, has been returned
	if r.buf == nil {
		r.buf = make([]byte, readChunk*frameSize)
	}
	buf := r.buf
	copy(buf, r.pending)
	n, err := r.src.Read(buf[len(r.pending):])
	total := len(r.pending) + n

	usable := total - total%frameSize
	r.pending = append(r.pending[:0], buf[usable:total]...)
	r.out = r.process(buf[:usable])

	if err != nil {
		// the limiter delays the signal: we flush its buffer so that the output
		// has the same length as the input
		r.out = append(r.out, r.flush()...)
		r.err = err // a possible incomplete final frame is ignored
	}
}

// process handles the complete frames of b. The output is written in place
// in b: it never has more frames than the input already read, and has fewer
// while the limiter fills its delay.
func (r *reader) process(b []byte) []byte {
	if r.passthru {
		return b
	}
	step := r.channels * bytesPerSm
	out := b[:0]
	for i := 0; i+step <= len(b); i += step {
		for ch := 0; ch < r.channels; ch++ {
			j := i + ch*bytesPerSm
			r.frame[ch] = float64(int16(uint16(b[j]) | uint16(b[j+1])<<8))
		}
		out = r.run(out)
	}
	return out
}

// flush empties the delay of the limiter and of the latency effects by running silence through them.
func (r *reader) flush() []byte {
	n := r.fxLatency
	if r.lim != nil {
		n += r.lim.delay
	}
	if r.passthru {
		return nil
	}
	var out []byte
	for i := 0; i < n; i++ {
		for ch := range r.frame {
			r.frame[ch] = 0
		}
		out = r.run(out)
	}
	if r.next != nil {
		out = append(out, r.next.flush()...)
	}
	return out
}

// run runs the frame of r.frame (raw int16 values) through the whole chain
// and appends the resulting frame to out, unless the limiter has no output yet.
func (r *reader) run(out []byte) []byte {
	for ch := 0; ch < r.channels; ch++ {
		y := r.frame[ch]
		for k := range r.filters[ch] {
			y = r.filters[ch][k].process(y)
		}
		r.frame[ch] = y
	}
	if r.comp != nil {
		r.comp.apply(r.frame)
	}
	if r.multi != nil {
		r.multi.apply(r.frame)
	}
	for ch := 0; ch < r.channels; ch++ {
		y := r.frame[ch]
		if r.sat != nil {
			y = r.sat[ch].apply(y)
		}
		for k := range r.post[ch] {
			y = r.post[ch][k].process(y)
		}
		r.frame[ch] = y
	}
	if r.wid != nil {
		r.wid.apply(r.frame)
	}
	for _, st := range r.fx {
		st.apply(r.frame)
	}
	if r.skip > 0 { // the effects' output is not yet aligned with the input
		r.skip--
		return out
	}
	if r.lvl != nil {
		r.lvl.apply(r.frame)
	}
	if r.lim != nil {
		if !r.lim.apply(r.frame) {
			return out
		}
	}
	if r.lvl != nil {
		r.lvl.observe(r.frame)
	}
	for ch := 0; ch < r.channels; ch++ {
		y := r.frame[ch]
		if r.lim == nil && (len(r.post[ch]) > 0 || r.wid != nil || len(r.fx) > 0) {
			// the final filters phase-shift the saturated wave and the widening adds
			// the side to the middle: peaks can exceed full scale even with
			// a gain of at most 0 dB (the limiter, for its part, guarantees its ceiling)
			y = 32768 * softCeilingAt(y/32768, postCeilingKnee)
		}
		if r.next != nil {
			r.next.frame[ch] = y
			continue
		}
		// clip to avoid integer overflow
		y = math.Max(-32768, math.Min(32767, math.Round(y)))
		v := uint16(int16(y))
		out = append(out, byte(v), byte(v>>8))
	}
	if r.next != nil {
		return r.next.run(out)
	}
	return out
}

// ---------------------------------------------------------------- biquad

type coeffs struct{ b0, b1, b2, a1, a2 float64 }

// biquad: transposed direct form II (one state per channel and per band).
type biquad struct {
	coef   coeffs
	z1, z2 float64
}

func (f *biquad) process(x float64) float64 {
	c := &f.coef
	y := c.b0*x + f.z1
	f.z1 = c.b1*x - c.a1*y + f.z2
	f.z2 = c.b2*x - c.a2*y
	return y
}

// ---------------------------------------------------------------- filters
// Formulas from the RBJ Audio EQ Cookbook. With q = 1/√2, the shelves are equivalent to
// a slope S = 1.

func lowShelf(fs, f0, gainDB, q float64) coeffs {
	A := math.Pow(10, gainDB/40)
	w0 := 2 * math.Pi * f0 / fs
	cosw, sinw := math.Cos(w0), math.Sin(w0)
	alpha := sinw / (2 * q)
	tsa := 2 * math.Sqrt(A) * alpha

	a0 := (A + 1) + (A-1)*cosw + tsa
	return coeffs{
		b0: A * ((A + 1) - (A-1)*cosw + tsa) / a0,
		b1: 2 * A * ((A - 1) - (A+1)*cosw) / a0,
		b2: A * ((A + 1) - (A-1)*cosw - tsa) / a0,
		a1: -2 * ((A - 1) + (A+1)*cosw) / a0,
		a2: ((A + 1) + (A-1)*cosw - tsa) / a0,
	}
}

func highShelf(fs, f0, gainDB, q float64) coeffs {
	A := math.Pow(10, gainDB/40)
	w0 := 2 * math.Pi * f0 / fs
	cosw, sinw := math.Cos(w0), math.Sin(w0)
	alpha := sinw / (2 * q)
	tsa := 2 * math.Sqrt(A) * alpha

	a0 := (A + 1) - (A-1)*cosw + tsa
	return coeffs{
		b0: A * ((A + 1) + (A-1)*cosw + tsa) / a0,
		b1: -2 * A * ((A - 1) + (A+1)*cosw) / a0,
		b2: A * ((A + 1) + (A-1)*cosw - tsa) / a0,
		a1: 2 * ((A - 1) - (A+1)*cosw) / a0,
		a2: ((A + 1) - (A-1)*cosw - tsa) / a0,
	}
}

// peaking: bell filter. The gain gainDB is reached at f0; the
// ends of the spectrum stay unchanged.
func peaking(fs, f0, gainDB, q float64) coeffs {
	A := math.Pow(10, gainDB/40)
	w0 := 2 * math.Pi * f0 / fs
	cosw, sinw := math.Cos(w0), math.Sin(w0)
	alpha := sinw / (2 * q)

	a0 := 1 + alpha/A
	return coeffs{
		b0: (1 + alpha*A) / a0,
		b1: -2 * cosw / a0,
		b2: (1 - alpha*A) / a0,
		a1: -2 * cosw / a0,
		a2: (1 - alpha/A) / a0,
	}
}

// lowPass: second-order low-pass filter (RBJ Audio EQ Cookbook).
func lowPass(fs, f0, q float64) coeffs {
	w0 := 2 * math.Pi * f0 / fs
	cosw, sinw := math.Cos(w0), math.Sin(w0)
	alpha := sinw / (2 * q)

	a0 := 1 + alpha
	return coeffs{
		b0: (1 - cosw) / 2 / a0,
		b1: (1 - cosw) / a0,
		b2: (1 - cosw) / 2 / a0,
		a1: -2 * cosw / a0,
		a2: (1 - alpha) / a0,
	}
}

// notch: second-order band-stop filter (RBJ Audio EQ Cookbook).
func notch(fs, f0, q float64) coeffs {
	w0 := 2 * math.Pi * f0 / fs
	cosw, sinw := math.Cos(w0), math.Sin(w0)
	alpha := sinw / (2 * q)

	a0 := 1 + alpha
	return coeffs{
		b0: 1 / a0,
		b1: -2 * cosw / a0,
		b2: 1 / a0,
		a1: -2 * cosw / a0,
		a2: (1 - alpha) / a0,
	}
}

// highPass: second-order high-pass filter (RBJ Audio EQ Cookbook).
func highPass(fs, f0, q float64) coeffs {
	w0 := 2 * math.Pi * f0 / fs
	cosw, sinw := math.Cos(w0), math.Sin(w0)
	alpha := sinw / (2 * q)

	a0 := 1 + alpha
	return coeffs{
		b0: (1 + cosw) / 2 / a0,
		b1: -(1 + cosw) / a0,
		b2: (1 + cosw) / 2 / a0,
		a1: -2 * cosw / a0,
		a2: (1 - alpha) / a0,
	}
}
