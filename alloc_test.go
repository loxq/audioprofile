package audioprofile

import (
	"io"
	"testing"
)

// endless relit data en boucle, sans allouer.
type endless struct {
	data []byte
	pos  int
}

func (l *endless) Read(p []byte) (int, error) {
	n := copy(p, l.data[l.pos:])
	l.pos = (l.pos + n) % len(l.data)
	return n, nil
}

// allocsPerSecond lit r en régime établi et renvoie le nombre d'allocations par seconde de stéréo à 44,1 kHz.
func allocsPerSecond(t *testing.T, r io.Reader) float64 {
	t.Helper()
	buf := make([]byte, 44100*4)
	read := func() {
		if _, err := io.ReadFull(r, buf); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 6; i++ { // le temps que les tampons prennent leur taille (historique du Switcher : 2 s)
		read()
	}
	return testing.AllocsPerRun(20, read)
}

// Une diffusion ne doit pas allouer en régime établi : les tampons sont réutilisés d'un bloc à l'autre.
func TestStreamingDoesNotAllocate(t *testing.T) {
	src := func() io.Reader { return &endless{data: mtone(440, []float64{8000, 6000}, 44100, 44100)} }
	for _, p := range Profiles() {
		s := p.Settings()
		for name, r := range map[string]io.Reader{
			"profil": ApplyProfile(src(), 44100, 2, p, 1),
			"niveau": ApplyProfileAtLevel(src(), 44100, 2, s, 1, -15),
		} {
			if n := allocsPerSecond(t, r); n > 0 {
				t.Errorf("%s (%s) : %g allocations par seconde de son", p, name, n)
			}
		}
	}
	in, out := NewMeter(44100, 2), NewMeter(44100, 2)
	sw := NewSwitcher(in.Wrap(src()), 44100, 2, func(r io.Reader) io.Reader {
		return ApplyProfileAtLevel(r, 44100, 2, RadioHits.Settings(), 1, -15)
	})
	if n := allocsPerSecond(t, out.Wrap(sw)); n > 0 {
		t.Errorf("Switcher et mesures : %g allocations par seconde de son", n)
	}
}

// Réutiliser les tampons ne doit rien changer au son, y compris avec des lectures de tailles très irrégulières.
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
		"chaîne":   build(),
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
			t.Errorf("%s : sortie différente (%d octets, attendu %d)", name, len(got), len(want))
		}
	}
}

// sliceReader rend b par morceaux irréguliers.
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
