package audioprofile

import (
	"bytes"
	"io"
	"math"
	"math/rand"
	"sync"
	"testing"
	"time"
)

// swFrames is the size of one second of the stereo stream of these tests, in bytes.
const swSecond = 44100 * 4

// swLevel reads seconds of sw and returns their level, as the peak level of the equivalent sine (the RMS of the left
// channel plus 3.01 dB).
func swLevel(t *testing.T, sw io.Reader, seconds float64) float64 {
	t.Helper()
	b := make([]byte, int(seconds*44100)*4)
	if _, err := io.ReadFull(sw, b); err != nil {
		t.Fatal(err)
	}
	var sumsq float64
	for i := 0; i+3 < len(b); i += 4 {
		v := float64(int16(uint16(b[i]) | uint16(b[i+1])<<8))
		sumsq += v * v
	}
	return 10*math.Log10(sumsq/float64(len(b)/4)/32768/32768) + 3.0103
}

func swSource(seconds int, db float64) io.Reader {
	a := ampOf(db)
	return bytes.NewReader(mtone(1000, []float64{a, a}, 44100, seconds*44100))
}

func flatTarget(lufs float64, st *LevelState) func(io.Reader) io.Reader {
	return func(r io.Reader) io.Reader {
		return ApplyProfileToTarget(r, 44100, 2, ProfileSettings{}, 1, 0, LevelTarget{LUFS: lufs, RangeDB: 12, State: st})
	}
}

// With a shared State, a chain swap does not drop the level back to the starting gain: the correction reached is kept.
// Without it, the new chain restarts from the starting gain (the control that proves the test can fail).
func TestTargetSwapKeepsTheCorrection(t *testing.T) {
	const src, target = -26.0, -23.0 // 3 dB to gain
	for _, c := range []struct {
		name  string
		state *LevelState
		keep  bool
	}{{"shared State", &LevelState{}, true}, {"no State", nil, false}} {
		sw := NewSwitcher(swSource(120, src), 44100, 2, flatTarget(target, c.state))
		swLevel(t, sw, 70)
		before := swLevel(t, sw, 1)
		sw.Swap(flatTarget(target, c.state))
		after := swLevel(t, sw, 0.5)
		t.Logf("%s: %.2f dBFS before the swap, %.2f after (target %g)", c.name, before, after, target)
		if math.Abs(before-target) > 0.2 {
			t.Fatalf("%s: %.2f dBFS before the swap, want the target %g", c.name, before, target)
		}
		if c.keep && math.Abs(after-before) > 0.15 {
			t.Errorf("%s: the level moved by %.2f dB at the swap", c.name, after-before)
		}
		if !c.keep && before-after < 1.5 {
			t.Errorf("%s: the level only moved by %.2f dB, the control must show the drop the State prevents", c.name, before-after)
		}
	}
}

// A swap that changes the target keeps the level at the change, then the loop carries on toward the new target.
func TestTargetSwapToAnotherTarget(t *testing.T) {
	st := &LevelState{}
	sw := NewSwitcher(swSource(180, -30), 44100, 2, flatTarget(-26, st))
	swLevel(t, sw, 70)
	before := swLevel(t, sw, 1)
	sw.Swap(flatTarget(-23, st))
	after := swLevel(t, sw, 0.5)
	// no jump: the loop keeps rising toward the new target during the 2 s replay, so a few tenths of a dB are
	// expected; a restart from the starting gain would drop by the whole correction (+4 dB)
	if d := after - before; d < -0.2 || d > 1 {
		t.Errorf("the level moved by %+.2f dB at the swap", d)
	}
	swLevel(t, sw, 90)
	if end := swLevel(t, sw, 1); math.Abs(end-(-23)) > 0.3 {
		t.Errorf("%.2f dBFS 90 s after the swap, new target −23", end)
	}
	if c := st.CorrectionDB(); math.Abs(c-7) > 0.4 {
		t.Errorf("State says a correction of %+.2f dB, the stream was brought up by about +7", c)
	}
}

// Swaps from another goroutine while the stream is read and the State is read: for go test -race.
func TestTargetSwapRace(t *testing.T) {
	st := &LevelState{}
	const seconds = 15
	sw := NewSwitcher(swSource(seconds, -26), 44100, 2, flatTarget(-23, st))
	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		rng := rand.New(rand.NewSource(1))
		// a bounded number of requests: each one makes the Switcher replay 2 s of history
		for i := 0; i < 12; i++ {
			select {
			case <-stop:
				return
			default:
			}
			sw.Swap(flatTarget(-23+rng.Float64()*2, st))
			time.Sleep(time.Millisecond) // spaces the requests out; the test does not wait on this time for a result
		}
	}()
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
				if c := st.CorrectionDB(); math.IsNaN(c) || math.Abs(c) > 24 {
					t.Errorf("correction out of bounds: %v", c)
					return
				}
			}
		}
	}()
	out, err := io.ReadAll(sw)
	close(stop)
	wg.Wait()
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != seconds*swSecond {
		t.Errorf("%d bytes out for %d in", len(out), seconds*swSecond)
	}
	if p := maxAbs(samples(out)); p > ceilingAmp(levelCeilingDB)+0.5 {
		t.Errorf("peak %g above the ceiling", p)
	}
}

// The State starts at zero, follows the controller, and a new controller starts from it within its own range.
func TestLevelState(t *testing.T) {
	var st LevelState
	if st.CorrectionDB() != 0 {
		t.Fatalf("zero State: %v, want 0", st.CorrectionDB())
	}
	l := mustOutLevel(t, 2, outLevelSettings{TargetLUFS: -20, SeedDB: 2, State: &st})
	if l.gainDB() != 2 {
		t.Errorf("new State: gain %v, want the seed 2", l.gainDB())
	}
	olRun(l, 2, olSeg{60, -26})
	if got, want := st.CorrectionDB(), l.gainDB()-2; math.Abs(got-want) > 1e-12 || got < 3 {
		t.Errorf("State %+.3f dB, controller correction %+.3f dB", got, want)
	}
	// a controller with a narrower range, or another seed, takes over from what it can
	st.set(10)
	if g := mustOutLevel(t, 2, outLevelSettings{TargetLUFS: -20, SeedDB: 1, RangeDB: 6, State: &st}).gainDB(); g != 7 {
		t.Errorf("correction 10 dB, range 6: gain %v, want 7 (seed 1 + 6)", g)
	}
	st.set(-10)
	if g := mustOutLevel(t, 2, outLevelSettings{TargetLUFS: -20, SeedDB: 1, RangeDB: 6, State: &st}).gainDB(); g != -5 {
		t.Errorf("correction −10 dB, range 6: gain %v, want −5 (seed 1 − 6)", g)
	}
	// Reset puts it back to zero: the next controller starts from its seed
	st.Reset()
	if st.CorrectionDB() != 0 {
		t.Errorf("after Reset: %v, want 0", st.CorrectionDB())
	}
	if g := mustOutLevel(t, 2, outLevelSettings{TargetLUFS: -20, SeedDB: 1, State: &st}).gainDB(); g != 1 {
		t.Errorf("after Reset: gain %v, want the seed 1", g)
	}
}
