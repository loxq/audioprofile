package audioprofile

import "math"

// modDelay is a fractional-read delay line, for modulation effects (chorus,
// flanger, vibrato). The read interpolates over four points (Catmull-Rom, a cubic Hermite): a delay
// that varies by less than one sample moves the fraction at every frame, and a linear
// interpolation would then make the treble level oscillate by several dB (a "gurgling" sound).
type modDelay struct {
	buf  []float64
	mask int
	pos  int // index of the last sample written
}

// newModDelay returns a line able to render a delay of up to maxSamples samples.
func newModDelay(maxSamples int) *modDelay {
	size := 8
	for size < maxSamples+4 {
		size *= 2
	}
	return &modDelay{buf: make([]float64, size), mask: size - 1}
}

// push writes the current sample.
func (m *modDelay) push(x float64) {
	m.pos = (m.pos + 1) & m.mask
	m.buf[m.pos] = x
}

// read returns the sample written d samples ago (d >= 2, fractional): d = 1 would be the last
// sample written, but the interpolation reads one point more recent, which does not exist yet; hence
// d >= 2. Before the first push, everything is zero.
func (m *modDelay) read(d float64) float64 {
	i := int(d)
	t := d - float64(i)
	at := func(k int) float64 { return m.buf[(m.pos-k+1)&m.mask] }
	y0, y1, y2, y3 := at(i-1), at(i), at(i+1), at(i+2) // from most recent to oldest, around d
	c1 := 0.5 * (y2 - y0)
	c2 := y0 - 2.5*y1 + 2*y2 - 0.5*y3
	c3 := 0.5*(y3-y0) + 1.5*(y1-y2)
	return ((c3*t+c2)*t+c1)*t + y1
}

// lfo is a low-frequency sine oscillator.
type lfo struct{ phase, inc float64 }

func newLFO(rateHz, fs, phase float64) lfo { return lfo{phase: phase, inc: rateHz / fs} }

// next returns the current value (in [-1, 1]) then advances.
func (l *lfo) next() float64 {
	v := math.Sin(2 * math.Pi * l.phase)
	l.phase += l.inc
	if l.phase >= 1 {
		l.phase -= math.Floor(l.phase)
	}
	return v
}
