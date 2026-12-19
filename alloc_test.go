package audioprofile

import (
	"io"
	"testing"
)

// endless reads data in a loop, without allocating.
type endless struct {
	data []byte
	pos  int
}

func (l *endless) Read(p []byte) (int, error) {
	n := copy(p, l.data[l.pos:])
	l.pos = (l.pos + n) % len(l.data)
	return n, nil
}

// allocsPerSecond reads r in steady state and returns the number of allocations per second of 44.1 kHz stereo.
func allocsPerSecond(t *testing.T, r io.Reader) float64 {
	t.Helper()
	buf := make([]byte, 44100*4)
	read := func() {
		if _, err := io.ReadFull(r, buf); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 6; i++ { // time for the buffers to reach their size (Switcher history: 2 s)
		read()
	}
	return testing.AllocsPerRun(20, read)
}

// Streaming must not allocate in steady state: buffers are reused from one block to the next.
func TestStreamingDoesNotAllocate(t *testing.T) {
	src := func() io.Reader { return &endless{data: mtone(440, []float64{8000, 6000}, 44100, 44100)} }
	for _, p := range Profiles() {
		s := p.Settings()
		for name, r := range map[string]io.Reader{
			"profil": ApplyProfile(src(), 44100, 2, p, 1),
			"level":  ApplyProfileAtLevel(src(), 44100, 2, s, 1, -15),
			"target": ApplyProfileToTarget(src(), 44100, 2, s, 1, -15, LevelTarget{LUFS: -12}),
		} {
			if n := allocsPerSecond(t, r); n > 0 {
				t.Errorf("%s (%s): %g allocations per second of sound", p, name, n)
			}
		}
	}
	in, out := NewMeter(44100, 2), NewMeter(44100, 2)
	sw := NewSwitcher(in.Wrap(src()), 44100, 2, func(r io.Reader) io.Reader {
		return ApplyProfileAtLevel(r, 44100, 2, RadioHits.Settings(), 1, -15)
	})
	if n := allocsPerSecond(t, out.Wrap(sw)); n > 0 {
		t.Errorf("Switcher and meters: %g allocations per second of sound", n)
	}
}

// Reusing buffers must not change the sound, including with very irregular read sizes.
func TestBufferReuseKeepsOutput(t *testing.T) {
	in := mtone(330, []float64{12000, 9000}, 44100, 30000)
	build := func() io.Reader {
		return ApplyProfileAtLevel(&sliceReader{b: in}, 44100, 2, RadioHits.Settings(), 1, -15)
	}
	want, err := io.ReadAll(build())
	if err != nil {
		t.Fatal(err)
	}
	for name, r := range map[string]io.Reader{
		"chain":    build(),
		"Switcher": NewSwitcher(&sliceReader{b: in}, 44100, 2, func(s io.Reader) io.Reader { return ApplyProfileAtLevel(s, 44100, 2, RadioHits.Settings(), 1, -15) }),
	} {
		var got []byte
		sizes := []int{1, 7, 40000, 3, 4096, 100}
		for i := 0; ; i++ {
			p := make([]byte, sizes[i%len(sizes)])
			n, err := r.Read(p)
			got = append(got, p[:n]...)
			if err == io.EOF {
				break
			}
			if err != nil {
				t.Fatal(err)
			}
		}
		if string(got) != string(want) {
			t.Errorf("%s: different output (%d bytes, want %d)", name, len(got), len(want))
		}
	}
}

// sliceReader returns b in irregular pieces.
type sliceReader struct {
	b []byte
	i int
}

func (s *sliceReader) Read(p []byte) (int, error) {
	if len(s.b) == 0 {
		return 0, io.EOF
	}
	s.i++
	n := copy(p, s.b[:min(len(s.b), 1+(s.i*977)%9000)])
	s.b = s.b[n:]
	return n, nil
}
