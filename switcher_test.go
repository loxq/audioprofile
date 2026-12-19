package audioprofile

import (
	"bytes"
	"io"
	"math"
	"math/rand"
	"sync"
	"testing"
	"testing/iotest"
	"time"
)

const swRate = 44100

// swSignal returns n stereo frames of a mix of harmonics and noise (deterministic).
func swSignal(n int) []byte {
	rng := rand.New(rand.NewSource(1))
	b := make([]byte, 0, n*4)
	for i := 0; i < n; i++ {
		t := float64(i) / swRate
		base := 3000*math.Sin(2*math.Pi*110*t) + 2000*math.Sin(2*math.Pi*880*t) + 1500*math.Sin(2*math.Pi*4400*t)
		for ch := 0; ch < 2; ch++ {
			v := int16(base*(1-0.2*float64(ch)) + 1500*(rng.Float64()-0.5))
			b = append(b, byte(uint16(v)), byte(uint16(v)>>8))
		}
	}
	return b
}

func profileBuild(p Profile, intensity float64) func(io.Reader) io.Reader {
	return func(r io.Reader) io.Reader { return ApplyProfile(r, swRate, 2, p, intensity) }
}

func readAll(t *testing.T, r io.Reader) []byte {
	t.Helper()
	b, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func sample(b []byte, i int) float64 { return float64(int16(uint16(b[2*i]) | uint16(b[2*i+1])<<8)) }

func maxDiff(a, b []byte, from, to int) float64 {
	m := 0.0
	for i := from; i < to; i++ {
		m = math.Max(m, math.Abs(sample(a, i)-sample(b, i)))
	}
	return m
}

// readSwap reads atBytes bytes, requests build, then reads the rest.
func readSwap(t *testing.T, sw *Switcher, atBytes int, build func(io.Reader) io.Reader) []byte {
	t.Helper()
	head := make([]byte, atBytes)
	if _, err := io.ReadFull(sw, head); err != nil {
		t.Fatal(err)
	}
	sw.Swap(build)
	return append(head, readAll(t, sw)...)
}

// Without Swap, a Switcher is exactly the chain, even with a source that returns tiny reads.
func TestSwitcherWithoutSwapIsTheChain(t *testing.T) {
	in := swSignal(20000)
	for _, p := range []Profile{Rock, RadioHits} {
		want := readAll(t, profileBuild(p, 1)(bytes.NewReader(in)))
		for name, src := range map[string]io.Reader{
			"whole":  bytes.NewReader(in),
			"1 byte": iotest.OneByteReader(bytes.NewReader(in)),
			"half":   iotest.HalfReader(bytes.NewReader(in)),
		} {
			if got := readAll(t, NewSwitcher(src, swRate, 2, profileBuild(p, 1))); !bytes.Equal(got, want) {
				t.Errorf("%s, %s: the stream differs from the chain", p, name)
			}
		}
	}
}

// Switching to an identical chain is inaudible: the new one, warmed up on the history, gives back
// the same signal (even a radio profile with a slow AGC and a look-ahead limiter).
func TestSwitcherSwapToSameChainIsTransparent(t *testing.T) {
	in := swSignal(6 * swRate)
	for _, p := range []Profile{Rock, RadioHits, Tube} {
		want := readAll(t, profileBuild(p, 1)(bytes.NewReader(in)))
		got := readSwap(t, NewSwitcher(bytes.NewReader(in), swRate, 2, profileBuild(p, 1)), 4*swRate*4, profileBuild(p, 1))
		if len(got) != len(want) {
			t.Fatalf("%s: %d bytes, want %d", p, len(got), len(want))
		}
		if d := maxDiff(got, want, 0, len(got)/2); d > 400 { // 1.2% of full scale, for peaks of ~10000
			t.Errorf("%s: maximum gap %g after a change to the same chain", p, d)
		}
		if !bytes.Equal(got[:4*swRate*4], want[:4*swRate*4]) {
			t.Errorf("%s: before the change, the stream must be that of the old chain", p)
		}
	}
}

// To another chain: the old one until the change, a crossfade, then the new one; same length
// as the source, with no gap or jump.
func TestSwitcherSwapToOtherChain(t *testing.T) {
	in := swSignal(6 * swRate)
	oldB := readAll(t, profileBuild(Rock, 1)(bytes.NewReader(in)))
	newB := readAll(t, profileBuild(Electronic, 2)(bytes.NewReader(in)))
	at := 3 * swRate // in frames, a multiple of a block: 3*44100 = 132300; we align on the next block
	at -= at % switchBlock
	got := readSwap(t, NewSwitcher(bytes.NewReader(in), swRate, 2, profileBuild(Rock, 1)), at*4, profileBuild(Electronic, 2))
	if len(got) != len(in) {
		t.Fatalf("%d bytes, want %d", len(got), len(in))
	}
	if !bytes.Equal(got[:at*4], oldB[:at*4]) {
		t.Error("before the change: this must be the old chain, identical")
	}
	fade := int(switchFadeMs / 1000 * swRate)
	if d := maxDiff(got, newB, 2*(at+fade+swRate/10), len(got)/2); d > 600 {
		t.Errorf("after the fade: gap %g with the new chain", d)
	}
	// no jump: the gap between two successive samples stays of the order of those of the streams themselves
	maxStep := func(b []byte, from, to int) float64 {
		m := 0.0
		for i := from + 2; i < to; i += 2 { // one channel
			m = math.Max(m, math.Abs(sample(b, i)-sample(b, i-2)))
		}
		return m
	}
	from, to := 2*(at-swRate/2), 2*(at+swRate/2) // sample indices (two channels per frame)
	ref := math.Max(maxStep(oldB, from, to), maxStep(newB, from, to))
	if s := maxStep(got, from, to); s > 1.5*ref {
		t.Errorf("jump at the change: maximum step %g, versus %g for the streams alone", s, ref)
	}
}

// The lengths stay those of the source, whatever the moment of the change: at the very start (history
// shorter than the warm-up), in the middle of a fade, and just before the end.
func TestSwitcherKeepsLength(t *testing.T) {
	in := swSignal(3 * swRate)
	for name, tc := range map[string]struct{ at []int }{
		"before the first read": {[]int{0}},
		"from the first block":  {[]int{switchBlock * 4}},
		"during a fade":         {[]int{switchBlock * 8, switchBlock*8 + switchBlock*4}},
		"near the end":          {[]int{len(in) - switchBlock*4*2}},
		"two changes":           {[]int{swRate * 4, swRate * 4 * 2}},
	} {
		sw := NewSwitcher(bytes.NewReader(in), swRate, 2, profileBuild(RadioHits, 1))
		var got []byte
		prev := 0
		for i, at := range tc.at {
			buf := make([]byte, at-prev)
			if _, err := io.ReadFull(sw, buf); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			got = append(got, buf...)
			prev = at
			sw.Swap(profileBuild([]Profile{RadioClub, RadioTalk}[i%2], 1))
		}
		got = append(got, readAll(t, sw)...)
		if len(got) != len(in) {
			t.Errorf("%s: %d bytes, want %d", name, len(got), len(in))
		}
	}
}

// A change to a chain with no effect lets the signal through as is once the fade is over.
func TestSwitcherSwapToPassthrough(t *testing.T) {
	in := swSignal(2 * swRate)
	at := 20 * switchBlock
	got := readSwap(t, NewSwitcher(bytes.NewReader(in), swRate, 2, profileBuild(Rock, 1)), at*4, func(r io.Reader) io.Reader { return r })
	fade := int(switchFadeMs / 1000 * swRate)
	if !bytes.Equal(got[(at+fade+switchBlock)*4:], in[(at+fade+switchBlock)*4:]) {
		t.Error("after the fade, an empty chain must return the source")
	}
}

// A source error comes back up, once the data already read has been processed.
func TestSwitcherSourceError(t *testing.T) {
	in := swSignal(5000)
	sw := NewSwitcher(io.MultiReader(bytes.NewReader(in), iotest.ErrReader(io.ErrClosedPipe)), swRate, 2, profileBuild(Rock, 1))
	got, err := io.ReadAll(sw)
	if err != io.ErrClosedPipe {
		t.Errorf("error %v, want %v", err, io.ErrClosedPipe)
	}
	if len(got) == 0 {
		t.Error("the data before the error must come out")
	}
}

// Swap from another goroutine during reading (run with -race); the history memory stays bounded.
func TestSwitcherConcurrentSwap(t *testing.T) {
	in := swSignal(4 * swRate)
	sw := NewSwitcher(bytes.NewReader(in), swRate, 2, profileBuild(Rock, 1))
	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			default:
				sw.Swap(profileBuild([]Profile{Pop, Jazz, RadioHits}[i%3], 1))
				time.Sleep(40 * time.Millisecond)
			}
		}
	}()
	var got []byte
	buf := make([]byte, switchBlock*4)
	for { // read in blocks, with a pause: the Swap goroutine has time to slip in several
		n, err := sw.Read(buf)
		got = append(got, buf[:n]...)
		if err != nil {
			break
		}
		time.Sleep(2 * time.Millisecond)
	}
	close(stop)
	wg.Wait()
	if len(got) != len(in) {
		t.Errorf("%d bytes, want %d", len(got), len(in))
	}
	if limit := (int(switchWarmupMs/1000*swRate) + 4*switchBlock) * 4 * 3; len(sw.hub.data) > limit {
		t.Errorf("the history keeps %d bytes, more than ~%d", len(sw.hub.data), limit)
	}
}

// Cost of a change: the warm-up replays two seconds of signal.
func BenchmarkSwitcherSwap(b *testing.B) {
	in := swSignal(4 * swRate)
	for _, p := range []Profile{Rock, RadioHits} {
		b.Run(p.String(), func(b *testing.B) {
			for i := 0; i < b.N; i++ {
				b.StopTimer()
				sw := NewSwitcher(bytes.NewReader(in), swRate, 2, profileBuild(p, 1))
				io.CopyN(io.Discard, sw, 3*swRate*4)
				sw.Swap(profileBuild(p, 1))
				b.StartTimer()
				io.CopyN(io.Discard, sw, switchBlock*4) // the block that takes the change into account
			}
		})
	}
}
