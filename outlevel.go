package audioprofile

import "math"

// outLevel is a slow gain controller that steers the loudness of the stream it
// listens to toward a target. It is the closed-loop counterpart of the fixed
// output gain of ApplyProfileAtLevel: instead of a precomputed offset, the gain is
// corrected from what comes out of the chain.
//
// It is made of two halves, which a chain calls at different points:
//
//   - apply multiplies a frame by the current gain. It sits before the limiter.
//   - observe measures a frame as it leaves the chain, after the limiter, and
//     steers the gain. The limiter delays the signal by its look-ahead, so the two
//     calls do not see the same instant of the signal; the loop delay (a few
//     milliseconds) is negligible against the time constants below.
//
// The measure is the one of LoudnessMeter (K-weighting, 100 ms steps, same energy
// definition) over a sliding window of outLevelWindowSteps steps. Steps under the absolute
// gate are left out of the mean, so that silence, a pause or a gap between
// two tracks neither lowers the measure nor makes the gain climb. When fewer
// than outLevelMinSteps steps are above the gate, the gain is held.
//
// Once per step, the gain moves toward the value that would put the measure on the target:
// a fraction stepSeconds / outLevelResponseS of the error, at most outLevelRiseDBPerS upward and
// outLevelFallDBPerS downward, and within the range around the starting gain. Between
// two steps the gain follows a ramp (one multiplication per frame), never a jump.
//
// It adds no latency and allocates nothing after its construction. Silence stays
// exact silence.
type outLevel struct {
	channels int
	hop      int // frames per 100 ms step
	stepS    float64
	s        outLevelSettings

	shelf, hp []biquad // K-weighting (shelf then high-pass), one pair per channel

	acc   float64 // sum of the filtered squares of the current step, all channels combined
	inHop int     // frames observed in the current step

	ring   [outLevelWindowSteps]float64 // mean energy of the last steps
	head   int                          // where the next step goes
	filled int                          // steps in the ring (up to outLevelWindowSteps)

	goalDB float64 // gain reached at the end of the current ramp
	gLin   float64 // gain applied to the current frame
	ratio  float64 // per-frame multiplier of gLin during a ramp
	ramp   int     // frames left in the ramp
	forced bool    // blockRise(true): the gain does not go up

	// energy before the limiter (what apply hands out) and after it (what observe sees), per step: their ratio is
	// the loudness the limiter eats. Same window as the measure.
	preAcc, postAcc   float64
	preRing, postRing [outLevelWindowSteps]float64

	gateEnergy float64 // energy of a step at the absolute gate
}

// outLevelSettings describes the controller. Zero values mean "default", except SeedDB.
type outLevelSettings struct {
	TargetLUFS float64     // loudness to reach, clamped to [-70, 0] LUFS; NaN: no controller
	SeedDB     float64     // starting gain in dB, applied from the first frame, and center of the range; clamped to ±24
	RangeDB    float64     // the gain stays within SeedDB ± RangeDB, clamped to [0, 24]; <= 0 → outLevelDefaultRangeDB
	State      *LevelState // if not nil: the correction (gain − SeedDB) is read at construction and written at every step
}

const (
	outLevelWindowSteps = 30    // measure window: 30 steps of 100 ms = 3 s, as the short-term loudness
	outLevelMinSteps    = 10    // steps above the gate needed before the gain moves (1 s of signal)
	outLevelGateLUFS    = -50.0 // steps under it are ignored
	outLevelResponseS   = 5.0   // time constant of the correction, in seconds (measured on 7 tracks: 8 s settled slower, 4 s moved the gain more)
	outLevelRiseDBPerS  = 1.0   // fastest increase of the gain
	outLevelFallDBPerS  = 2.0   // fastest decrease of the gain (a fall is safer than a rise)

	outLevelMaxReductionDB = 3.0 // loudness the limiter eats, in dB, above which the gain stops rising

	outLevelDefaultRangeDB = DefaultLevelRangeDB
	outLevelMaxDB          = MaxLevelRangeDB
	outLevelMinTargetLUFS  = -70.0
)

// newOutLevel returns the controller, or nil if there is nothing to do: sampleRate <= 0,
// fewer than one channel or a NaN target.
func newOutLevel(sampleRate float64, channels int, s outLevelSettings) *outLevel {
	if !(sampleRate > 0) || channels < 1 || math.IsNaN(s.TargetLUFS) {
		return nil
	}
	s.TargetLUFS = math.Max(outLevelMinTargetLUFS, math.Min(0, s.TargetLUFS))
	if math.IsNaN(s.SeedDB) {
		s.SeedDB = 0
	}
	s.SeedDB = math.Max(-outLevelMaxDB, math.Min(outLevelMaxDB, s.SeedDB))
	if !(s.RangeDB > 0) {
		s.RangeDB = outLevelDefaultRangeDB
	}
	s.RangeDB = math.Min(outLevelMaxDB, s.RangeDB)

	// a controller that takes over from another one (Switcher.Swap) starts from the correction it had reached
	start := s.SeedDB
	if s.State != nil {
		start = math.Max(s.SeedDB-s.RangeDB, math.Min(s.SeedDB+s.RangeDB, s.SeedDB+s.State.CorrectionDB()))
	}

	hop := int(math.Round(loudnessHopMs / 1000 * sampleRate))
	if hop < 1 {
		hop = 1
	}
	l := &outLevel{
		channels:   channels,
		hop:        hop,
		stepS:      loudnessHopMs / 1000,
		s:          s,
		goalDB:     start,
		gLin:       math.Pow(10, start/20),
		gateEnergy: math.Pow(10, (outLevelGateLUFS-lufsOffset)/10),
	}
	sh, hp := kWeighting(sampleRate)
	l.shelf = make([]biquad, channels)
	l.hp = make([]biquad, channels)
	for ch := range l.shelf {
		l.shelf[ch].coef = sh
		l.hp[ch].coef = hp
	}
	return l
}

// apply multiplies the frame (one sample per channel, int16 scale) by the current gain.
func (l *outLevel) apply(frame []float64) {
	if l.ramp > 0 {
		l.gLin *= l.ratio
		l.ramp--
		if l.ramp == 0 { // no drift: land exactly on the goal
			l.gLin = math.Pow(10, l.goalDB/20)
		}
	}
	for i := range frame {
		frame[i] *= l.gLin
		l.preAcc += frame[i] * frame[i]
	}
}

// observe measures a frame of the output (one sample per channel, int16 scale) and, at the end of
// each 100 ms step, steers the gain. It does not modify the frame.
func (l *outLevel) observe(frame []float64) {
	for ch := 0; ch < l.channels; ch++ {
		z := l.hp[ch].process(l.shelf[ch].process(frame[ch] / 32768))
		l.acc += z * z
		l.postAcc += frame[ch] * frame[ch]
	}
	l.inHop++
	if l.inHop == l.hop {
		l.endStep(l.acc / float64(l.hop))
		l.acc, l.inHop = 0, 0
	}
}

// blockRise forbids (true) or allows (false) the gain to go up, whatever the limiter does.
func (l *outLevel) blockRise(block bool) { l.forced = block }

// gainDB returns the gain, in dB, that the controller is steering to (the end of the current ramp).
func (l *outLevel) gainDB() float64 { return l.goalDB }

// measure returns the loudness of the window, averaged over the steps above the gate, and the number of those steps.
func (l *outLevel) measure() (lufsValue float64, steps int) {
	var sum float64
	for _, e := range l.ring[:l.filled] {
		if e >= l.gateEnergy {
			sum += e
			steps++
		}
	}
	if steps == 0 {
		return silenceLevelDB, 0
	}
	return lufs(sum / float64(steps)), steps
}

// limited reports whether the limiter eats more than outLevelMaxReductionDB of loudness over the window: the
// energy that apply handed to it against the energy that came out. When it does, the gain stops going up, because
// more gain would only push the signal further into the limiter (more distortion, little more loudness). Lowering
// the gain stays possible. The comparison is by energy, not by mean gain: a limiter that clamps short loud peaks
// is working hard even if its gain is 1 most of the time.
func (l *outLevel) limited() bool {
	var pre, post float64
	for i := 0; i < l.filled; i++ {
		pre += l.preRing[i]
		post += l.postRing[i]
	}
	return post > 0 && 10*math.Log10(pre/post) > outLevelMaxReductionDB
}

// endStep takes in the energy of a finished step and plans the ramp of the next one.
func (l *outLevel) endStep(energy float64) {
	l.ring[l.head] = energy
	l.preRing[l.head], l.postRing[l.head] = l.preAcc, l.postAcc
	l.preAcc, l.postAcc = 0, 0
	l.head = (l.head + 1) % outLevelWindowSteps
	if l.filled < outLevelWindowSteps {
		l.filled++
	}

	cur := 20 * math.Log10(l.gLin) // where the ramp stands, even if it did not finish
	limited := l.limited()
	if level, steps := l.measure(); steps >= outLevelMinSteps {
		delta := (l.s.TargetLUFS - level) * l.stepS / outLevelResponseS
		delta = math.Max(-outLevelFallDBPerS*l.stepS, math.Min(outLevelRiseDBPerS*l.stepS, delta))
		if delta > 0 && (l.forced || limited) {
			delta = 0
		}
		l.goalDB = math.Max(l.s.SeedDB-l.s.RangeDB, math.Min(l.s.SeedDB+l.s.RangeDB, l.goalDB+delta))
	}
	if l.s.State != nil {
		l.s.State.set(l.goalDB - l.s.SeedDB)
	}
	if l.goalDB == cur {
		return
	}
	l.ratio = math.Pow(10, (l.goalDB-cur)/20/float64(l.hop)) // dB per frame, in floating point
	l.ramp = l.hop
}
