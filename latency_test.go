package audioprofile

import (
	"bytes"
	"io"
	"testing"
	"testing/iotest"
)

// fakeDelaySpec is a test effect: a plain delay of n frames, which announces its latency.
type fakeDelaySpec struct{ n int }

func (f fakeDelaySpec) stage(fs float64, channels int) frameStage {
	d := &fakeDelay{n: f.n}
	for ch := 0; ch < channels; ch++ {
		d.ring = append(d.ring, make([]float64, f.n))
	}
	return d
}

type fakeDelay struct {
	n    int
	ring [][]float64
	pos  int
}

func (d *fakeDelay) latency() int { return d.n }

func (d *fakeDelay) apply(frame []float64) {
	for ch := range frame {
		out := d.ring[ch][d.pos]
		d.ring[ch][d.pos] = frame[ch]
		frame[ch] = out
	}
	if d.pos++; d.pos == d.n {
		d.pos = 0
	}
}

func runChain(t *testing.T, in []byte, ch int, c chain) []byte {
	t.Helper()
	out, err := io.ReadAll(newChainReader(bytes.NewReader(in), 44100, ch, c))
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// An effect that delays its output by n frames and declares it: the stream keeps its length and its alignment,
// to the frame (an impulse comes out at the frame where it went in), as with the limiter, including on
// an input shorter than the latency.
func TestEffectLatencyIsCompensated(t *testing.T) {
	for _, n := range []int{1, 50, 176, 1000} {
		for _, frames := range []int{10, 49, 176, 177, 3000} {
			v := make([]float64, frames)
			v[frames/2] = 12345
			in := interleave(v, v)
			out := runChain(t, in, 2, chain{effects: []effectSpec{fakeDelaySpec{n}}})
			if !bytes.Equal(in, out) {
				t.Fatalf("latency %d, %d frames: the stream must come out identical (length %d/%d)", n, frames, len(out), len(in))
			}
		}
	}
}

// The latency of the effects adds up, and combines with that of the limiter: same alignment, same length.
func TestEffectLatencyWithLimiterAndStacking(t *testing.T) {
	v := make([]float64, 5000)
	v[2000], v[2001] = 9000, -7000
	in := interleave(v)
	c := chain{effects: []effectSpec{fakeDelaySpec{120}, fakeDelaySpec{77}}, limit: &LimiterSettings{CeilingDB: -1, LookaheadMs: 5}}
	if out := runChain(t, in, 1, c); !bytes.Equal(in, out) {
		t.Errorf("two effects with latency and a limiter: the stream must come out identical (length %d/%d)", len(out), len(in))
	}
	// a signal above the ceiling: alignment preserved (the limiter acts, but at the same place)
	hot := make([]float64, 5000)
	hot[3000] = 32000
	out := samples(runChain(t, interleave(hot), 1, c))
	peakAt := 0
	for i, x := range out {
		if x > out[peakAt] {
			peakAt = i
		}
	}
	if len(out) != 5000 || peakAt != 3000 {
		t.Errorf("length %d, peak at frame %d: want 5000 and 3000", len(out), peakAt)
	}
}

// Byte-by-byte read or a source that returns data and EOF together: same result.
func TestEffectLatencyStreaming(t *testing.T) {
	v := make([]float64, 4000)
	for i := range v {
		v[i] = float64((i % 97) * 100)
	}
	in := interleave(v, v)
	c := chain{effects: []effectSpec{fakeDelaySpec{200}}}
	for name, r := range map[string]io.Reader{
		"byte by byte": iotest.OneByteReader(newChainReader(bytes.NewReader(in), 44100, 2, c)),
		"data + EOF":   newChainReader(iotest.DataErrReader(bytes.NewReader(in)), 44100, 2, c),
	} {
		if got, err := io.ReadAll(r); err != nil || !bytes.Equal(got, in) {
			t.Errorf("%s: different result (err=%v, %d bytes)", name, err, len(got))
		}
	}
	// extra bytes at the end of the stream: ignored
	if got := runChain(t, append(append([]byte{}, in...), 1, 2, 3), 2, c); !bytes.Equal(got, in) {
		t.Error("extra bytes: the output must stay that of the complete frames")
	}
}
