package audioprofile

import (
	"math"
	"testing"
)

// The loudness of a 1 kHz sine of peak level X dBFS, the same on every channel of a stereo stream, is X LUFS
// (EBU Tech 3341). Each test derives its expectation from that, and from the target it gives to the controller:
// nothing is compared with a frozen output.

const olRate = 44100

// olSeg is `sec` whole seconds of a 1 kHz sine of peak level db (dBFS); -Inf is digital silence.
type olSeg struct {
	sec int
	db  float64
}

// olResult has one value per second of the run. level is the output level, as the peak level of
// the equivalent sine (the RMS plus 3.01 dB); peak is the largest output sample; gain is the gain the controller
// is steering to at the end of the second.
type olResult struct{ level, peak, gain []float64 }

// olRun runs the segments through the controller the way a chain does: apply, then a hard ceiling at full
// scale (standing in for the limiter), then observe. Every channel carries the same sine.
func olRun(l *outLevel, channels int, segs ...olSeg) olResult {
	var r olResult
	frame := make([]float64, channels)
	i := 0
	for _, sg := range segs {
		amp := ampOf(sg.db)
		for s := 0; s < sg.sec; s++ {
			var sumsq, pk float64
			for k := 0; k < olRate; k++ {
				v := amp * math.Sin(2*math.Pi*1000*float64(i)/olRate)
				i++
				for c := range frame {
					frame[c] = v
				}
				l.apply(frame)
				for c := range frame {
					frame[c] = math.Max(-32768, math.Min(32767, frame[c]))
				}
				l.observe(frame)
				sumsq += frame[0] * frame[0]
				pk = math.Max(pk, math.Abs(frame[0]))
			}
			r.level = append(r.level, 10*math.Log10(sumsq/olRate/32768/32768)+3.0103)
			r.peak = append(r.peak, pk)
			r.gain = append(r.gain, l.gainDB())
		}
	}
	return r
}

func last(v []float64) float64 { return v[len(v)-1] }

func mustOutLevel(t *testing.T, channels int, s outLevelSettings) *outLevel {
	t.Helper()
	l := newOutLevel(olRate, channels, s)
	if l == nil {
		t.Fatal("newOutLevel returned nil")
	}
	return l
}

// The measure is that of LoudnessMeter, and reads X LUFS on a sine of X dBFS.
func TestOutLevelMeasureMatchesLoudnessMeter(t *testing.T) {
	for _, db := range []float64{-14, -23, -35} {
		l := mustOutLevel(t, 2, outLevelSettings{TargetLUFS: -23})
		lm := NewLoudnessMeter(olRate, 2)
		frame := make([]float64, 2)
		for i := 0; i < 10*olRate; i++ {
			v := math.Round(ampOf(db) * math.Sin(2*math.Pi*1000*float64(i)/olRate))
			frame[0], frame[1] = v, v
			l.observe(frame)
			lm.Write(pcm16([]int16{int16(v), int16(v)}))
		}
		got, steps := l.measure()
		if steps != outLevelWindowSteps {
			t.Fatalf("%g dBFS: %d steps in the window, want %d", db, steps, outLevelWindowSteps)
		}
		ref := lm.Loudness()
		if math.Abs(got-ref.IntegratedLUFS) > 0.01 {
			t.Errorf("%g dBFS: controller %.3f LUFS, LoudnessMeter %.3f LUFS", db, got, ref.IntegratedLUFS)
		}
		if math.Abs(got-db) > 0.05 {
			t.Errorf("%g dBFS sine measures %.3f LUFS, want %g", db, got, db)
		}
	}
}

// The output goes to the target, up and down, with the error derived from the target alone.
func TestOutLevelConverges(t *testing.T) {
	const target = -23.0
	l := mustOutLevel(t, 2, outLevelSettings{TargetLUFS: target})
	r := olRun(l, 2, olSeg{120, -26}, olSeg{120, -20}, olSeg{120, -26})
	for _, c := range []struct {
		name string
		at   int
		gain float64
	}{{"3 dB too quiet", 119, +3}, {"3 dB too loud", 239, -3}, {"quiet again", 359, +3}} {
		if d := r.level[c.at] - target; math.Abs(d) > 0.2 {
			t.Errorf("%s: output at %.2f dBFS after %d s, target %g", c.name, r.level[c.at], c.at+1, target)
		}
		if math.Abs(r.gain[c.at]-c.gain) > 0.2 {
			t.Errorf("%s: gain %.2f dB, want about %+g", c.name, r.gain[c.at], c.gain)
		}
	}
	t.Logf("level after 10, 30, 60, 120 s on the first segment: %.2f %.2f %.2f %.2f (target %g)", r.level[9], r.level[29], r.level[59], r.level[119], target)
}

// An error larger than the range is not corrected beyond it; the range is around the starting gain.
func TestOutLevelRange(t *testing.T) {
	for _, c := range []struct {
		name       string
		s          outLevelSettings
		src        float64
		wantGainDB float64
	}{
		{"default range, too quiet", outLevelSettings{TargetLUFS: -20}, -40, +outLevelDefaultRangeDB},
		{"default range, too loud", outLevelSettings{TargetLUFS: -30}, -12, -outLevelDefaultRangeDB},
		{"range 3 dB", outLevelSettings{TargetLUFS: -20, RangeDB: 3}, -40, +3},
		{"range around the seed", outLevelSettings{TargetLUFS: -20, SeedDB: -4, RangeDB: 6}, -40, +2},
	} {
		r := olRun(mustOutLevel(t, 2, c.s), 2, olSeg{150, c.src})
		if math.Abs(last(r.gain)-c.wantGainDB) > 1e-9 {
			t.Errorf("%s: gain %.3f dB, want %+g", c.name, last(r.gain), c.wantGainDB)
		}
		if want := c.src + c.wantGainDB; math.Abs(last(r.level)-want) > 0.05 {
			t.Errorf("%s: output at %.2f dBFS, want %.2f", c.name, last(r.level), want)
		}
	}
}

// The seed applies from the first frame, before the controller has measured anything.
func TestOutLevelSeedFromFirstFrame(t *testing.T) {
	l := mustOutLevel(t, 2, outLevelSettings{TargetLUFS: -20, SeedDB: -4})
	r := olRun(l, 2, olSeg{1, -20})
	if math.Abs(r.level[0]-(-24)) > 0.05 {
		t.Errorf("first second at %.2f dBFS, want −24 (−20 and the −4 dB seed)", r.level[0])
	}
}

// The gain never moves faster than the rise and fall rates, and does reach them when the error is large.
func TestOutLevelSlewRate(t *testing.T) {
	maxStep := func(g []float64, up bool) float64 {
		m := 0.0
		for i := 1; i < len(g); i++ {
			d := g[i] - g[i-1]
			if !up {
				d = -d
			}
			m = math.Max(m, d)
		}
		return m
	}
	// 20 dB too quiet: the correction asks for more than 1 dB/s
	up := olRun(mustOutLevel(t, 2, outLevelSettings{TargetLUFS: -20, RangeDB: 24}), 2, olSeg{40, -40})
	if m := maxStep(up.gain, true); m > outLevelRiseDBPerS+1e-9 || m < 0.95*outLevelRiseDBPerS {
		t.Errorf("fastest rise %.3f dB over 1 s, want the rate %g", m, outLevelRiseDBPerS)
	}
	// 28 dB too loud: the correction asks for more than 2 dB/s
	down := olRun(mustOutLevel(t, 2, outLevelSettings{TargetLUFS: -30, RangeDB: 24}), 2, olSeg{20, -2})
	if m := maxStep(down.gain, false); m > outLevelFallDBPerS+1e-9 || m < 0.95*outLevelFallDBPerS {
		t.Errorf("fastest fall %.3f dB over 1 s, want the rate %g", m, outLevelFallDBPerS)
	}
}

// The gain moves along a ramp, not by steps: from one frame to the next, it changes by a few millionths.
func TestOutLevelGainIsARamp(t *testing.T) {
	l := mustOutLevel(t, 1, outLevelSettings{TargetLUFS: -20, RangeDB: 24})
	sine := func(i int) float64 { return ampOf(-40) * math.Sin(2*math.Pi*1000*float64(i)/olRate) }
	frame := make([]float64, 1)
	prev := l.gLin
	worst, moved := 0.0, 0
	for i := 0; i < 20*olRate; i++ {
		frame[0] = sine(i)
		l.apply(frame)
		l.observe(frame)
		if r := math.Abs(l.gLin/prev - 1); r > 0 {
			moved++
			worst = math.Max(worst, r)
		}
		prev = l.gLin
	}
	if moved == 0 {
		t.Fatal("the gain never moved")
	}
	// at most 1 dB/s, i.e. 0.1 dB per step spread over a step of frames
	if limit := math.Pow(10, outLevelRiseDBPerS*l.stepS/20/float64(l.hop)) - 1; worst > limit*1.01 {
		t.Errorf("gain change between two frames up to %.3g, a ramp stays under %.3g", worst, limit)
	}
}

// Silence and signal under the gate do not move the gain, and silence stays exact silence.
func TestOutLevelGate(t *testing.T) {
	l := mustOutLevel(t, 2, outLevelSettings{TargetLUFS: -23})
	r := olRun(l, 2, olSeg{60, -26}, olSeg{30, math.Inf(-1)}, olSeg{30, -26})
	before := r.gain[59]
	// the window (3 s) still holds signal at the start of the silence, and the loop has a last
	// fraction of a dB to finish: the gain may drift by a hair there, then it is exactly held
	const windowS = outLevelWindowSteps / 10
	for s := 60; s < 90; s++ {
		if s < 60+windowS {
			if math.Abs(r.gain[s]-before) > 0.01 {
				t.Fatalf("second %d of silence: gain %.4f dB, was %.4f dB before", s, r.gain[s], before)
			}
		} else if r.gain[s] != r.gain[60+windowS] {
			t.Fatalf("second %d of silence (window empty): gain %.6f dB, want it held at %.6f dB", s, r.gain[s], r.gain[60+windowS])
		}
		if r.peak[s] != 0 {
			t.Fatalf("second %d of silence: output peak %g, want exact silence", s, r.peak[s])
		}
	}
	if math.Abs(r.gain[119]-before) > 0.2 {
		t.Errorf("signal back: gain %.3f dB, was %.3f dB", r.gain[119], before)
	}

	// well under the gate (−70 dBFS ≈ −70 LUFS, the gate is at −50): the controller does not chase it
	quiet := olRun(mustOutLevel(t, 2, outLevelSettings{TargetLUFS: -23}), 2, olSeg{60, -70})
	if last(quiet.gain) != 0 {
		t.Errorf("signal under the gate: gain %.3f dB, want it held at the seed (0)", last(quiet.gain))
	}
}

// A programme with pauses (5 s of signal, 2 s of silence) is leveled on its signal: the pauses do not
// make the gain climb.
func TestOutLevelPausesDoNotPump(t *testing.T) {
	var segs []olSeg
	for i := 0; i < 25; i++ {
		segs = append(segs, olSeg{5, -26}, olSeg{2, math.Inf(-1)})
	}
	r := olRun(mustOutLevel(t, 2, outLevelSettings{TargetLUFS: -23}), 2, segs...)
	if g := last(r.gain); math.Abs(g-3) > 0.2 {
		t.Errorf("gain %.2f dB with pauses, want about +3 (the pauses must not count)", g)
	}
	// in the last 7 s period, the gain moves only while the signal is there
	n := len(r.gain)
	if d := math.Abs(r.gain[n-1] - r.gain[n-8]); d > 0.1 {
		t.Errorf("gain still moving by %.3f dB over the last period, want steady", d)
	}
}

// With the rise blocked (the limiter is working hard), the gain does not go up, but it can still go down.
func TestOutLevelBlockRise(t *testing.T) {
	l := mustOutLevel(t, 2, outLevelSettings{TargetLUFS: -20})
	l.blockRise(true)
	r := olRun(l, 2, olSeg{60, -30})
	if last(r.gain) != 0 {
		t.Errorf("rise blocked, signal 10 dB too quiet: gain %.3f dB, want 0", last(r.gain))
	}
	r = olRun(l, 2, olSeg{60, -14})
	if last(r.gain) > -3 {
		t.Errorf("rise blocked, signal 6 dB too loud: gain %.3f dB, a fall must still happen", last(r.gain))
	}
	l.blockRise(false)
	r = olRun(l, 2, olSeg{60, -30})
	if last(r.gain) <= -1 {
		t.Errorf("rise allowed again: gain %.3f dB, want it to climb", last(r.gain))
	}
}

// All channels weigh the same: a mono signal measures 3.01 dB under the same sine on two channels,
// three channels 1.76 dB over.
func TestOutLevelChannelCount(t *testing.T) {
	const target = -23.0
	for _, c := range []struct {
		channels int
		offset   float64 // output level (dBFS of the sine) = target + offset
	}{{1, +10 * math.Log10(2)}, {2, 0}, {3, -10 * math.Log10(1.5)}} {
		r := olRun(mustOutLevel(t, c.channels, outLevelSettings{TargetLUFS: target}), c.channels, olSeg{150, -26 + c.offset})
		if want := target + c.offset; math.Abs(last(r.level)-want) > 0.2 {
			t.Errorf("%d channels: output at %.2f dBFS, want %.2f", c.channels, last(r.level), want)
		}
	}
}

// Nothing to do: the controller is not built.
func TestOutLevelDisabled(t *testing.T) {
	if newOutLevel(olRate, 2, outLevelSettings{TargetLUFS: math.NaN()}) != nil {
		t.Error("a NaN target must give no controller")
	}
	if newOutLevel(0, 2, outLevelSettings{TargetLUFS: -20}) != nil || newOutLevel(-1, 2, outLevelSettings{TargetLUFS: -20}) != nil {
		t.Error("sampleRate <= 0 must give no controller")
	}
	if newOutLevel(olRate, 0, outLevelSettings{TargetLUFS: -20}) != nil {
		t.Error("no channel must give no controller")
	}
}

// Out-of-bounds settings are brought back to their bounds.
func TestOutLevelBounds(t *testing.T) {
	l := mustOutLevel(t, 2, outLevelSettings{TargetLUFS: 12, SeedDB: 100, RangeDB: 1000})
	if l.s.TargetLUFS != 0 || l.s.SeedDB != outLevelMaxDB || l.s.RangeDB != outLevelMaxDB {
		t.Errorf("bounds: got %+v", l.s)
	}
	l = mustOutLevel(t, 2, outLevelSettings{TargetLUFS: -200, SeedDB: math.NaN(), RangeDB: -3})
	if l.s.TargetLUFS != outLevelMinTargetLUFS || l.s.SeedDB != 0 || l.s.RangeDB != outLevelDefaultRangeDB {
		t.Errorf("bounds: got %+v", l.s)
	}
}

// The steady state allocates nothing (alloc_test.go requires it of the whole chain).
func TestOutLevelNoAllocation(t *testing.T) {
	l := mustOutLevel(t, 2, outLevelSettings{TargetLUFS: -20, RangeDB: 24})
	frame := []float64{1000, -1000}
	i := 0
	allocs := testing.AllocsPerRun(5, func() {
		for k := 0; k < olRate; k++ { // one second, with steps and ramps in it
			frame[0] = 3000 * math.Sin(float64(i)*0.1)
			frame[1] = frame[0]
			i++
			l.apply(frame)
			l.observe(frame)
		}
	})
	if allocs != 0 {
		t.Errorf("%v allocations per second of audio, want 0", allocs)
	}
}
