package audioprofile

import "math"

const (
	maxDriveDB  = 24.0 // maximum accepted drive
	maxOutputDB = 24.0 // maximum accepted |output gain|
	maxBias     = 1.0  // maximum accepted |asymmetry|

	oversample   = 4    // oversampling factor of the nonlinear stage
	oversampleHz = 0.43 // cutoff of the oversampling filters, as a fraction of the sample rate
	dcCutoffHz   = 7.0  // cutoff of the DC-blocking filter (when the stage is asymmetric)
	maxStages    = 4    // maximum number of cascaded stages
	couplingHz   = 30.0 // cutoff of the coupling filter between two stages
	ceilingKnee  = 0.9  // beyond this (in normalized value), the soft ceiling of the saturation rounds the peaks
)

// ceilingTop is the asymptote of the soft ceilings: two quantization steps below
// full scale, so that the output rounded to int16 never touches ±32767.
const ceilingTop = 1 - 2.0/32768

// softCeilingAt rounds the peaks beyond knee and makes them tend toward
// ceilingTop without reaching it: continuous, with slope 1 at the knee.
func softCeilingAt(x, knee float64) float64 {
	a := math.Abs(x)
	if a <= knee {
		return x
	}
	span := ceilingTop - knee
	return math.Copysign(knee+span*math.Tanh((a-knee)/span), x)
}

// softCeiling is softCeilingAt at the ceilingKnee knee.
func softCeiling(x float64) float64 { return softCeilingAt(x, ceilingKnee) }

// butterworth8Q gives the Q factors of the 4 sections of an 8th-order Butterworth filter
// (Q = 1 / (2·sin((2k−1)π/16))).
var butterworth8Q = [4]float64{0.5098, 0.6013, 0.9000, 2.5629}

// saturation describes the saturation stage of a profile. A zero field = no effect.
type saturation struct {
	driveDB  float64 // gain pushed into the saturation (the higher, the more pronounced the grain)
	bias     float64 // asymmetry β: 0 = symmetric (odd harmonics), > 0 adds even harmonics
	outputDB float64 // final output gain, to set the level after saturation
	stages   int     // cascaded stages (0 or 1 = a single one); the drive is shared among them
}

// highPass1: first-order high-pass filter (coupling capacitor).
type highPass1 struct{ r, x, y float64 }

func (h *highPass1) process(x float64) float64 {
	y := x - h.x + h.r*h.y
	h.x, h.y = x, y
	return y
}

// saturator applies a soft tube-type saturation, then an output gain.
// It keeps state (oversampling filters, DC-blocking filter): one
// instance per channel is therefore needed.
//
// With g = 10^(driveDB/20) and an asymmetry β, on x normalized to [-1, 1]:
//
//	f(x) = tanh(g·x + β) − tanh(β)
//
// then normalization so that full scale stays at full scale.
// The tanh(β) term guarantees f(0) = 0 (silence stays silence). With
// β = 0 the curve is symmetric (odd harmonics only); with β > 0
// it is asymmetric, like that of a tube, and adds even harmonics
// (2nd, 4th…), perceived as warmer. A high-pass filter then removes the
// DC component that the asymmetry introduces.
//
// β is expressed in the argument of tanh, hence independent of the drive: the gain of
// small signals is g·sech²(β) (up to the normalization factor) and does not
// collapse when the drive is raised. (A bias expressed in the input domain,
// tanh(g·(x+b)), would on the contrary push the operating point
// into the saturated zone as g grows: sech²(g·b) → 0.)
//
// The output of a saturated wave, once band-limited, can exceed
// full scale (the fundamental of a square wave is 4/π ≈ 1.27 times its
// peak, and the filtering removes the harmonics that kept it
// below). A soft ceiling (softCeiling) rounds these peaks instead of
// letting them clip hard at the end of the chain.
//
// The nonlinearity runs at oversample × the sample rate,
// between two 8th-order low-pass filters (cutoff 0.43·fs): harmonics
// that would exceed Nyquist are attenuated before folding back (aliasing)
// into the audible spectrum. These filters slightly round off the extreme
// treble (see README).
type saturator struct {
	drive   float64 // g; 0 = no saturation (output gain only)
	bias    float64
	biasOff float64 // tanh(β)
	norm    float64 // full-scale normalization
	out     float64 // linear output gain

	up, down [4]biquad // oversampling / decimation filters
	stages   int
	coupling [maxStages - 1]highPass1 // coupling between stages, at the oversampled rate
	dcBlock  bool
	dc       highPass1 // DC blocker at the output, at the original rate
}

// newSaturators returns one saturator per channel, or nil if the stage has no effect
// (zero drive and zero output gain) or is invalid (NaN).
func newSaturators(fs float64, channels int, s saturation) []*saturator {
	if fs <= 0 || channels < 1 || math.IsNaN(s.driveDB) || math.IsNaN(s.outputDB) || math.IsNaN(s.bias) {
		return nil
	}
	driveDB := math.Max(0, math.Min(maxDriveDB, s.driveDB))
	outputDB := math.Max(-maxOutputDB, math.Min(maxOutputDB, s.outputDB))
	if driveDB == 0 && outputDB == 0 {
		return nil
	}
	proto := saturator{out: math.Pow(10, outputDB/20)}
	proto.stages = 1
	if driveDB > 0 {
		if s.stages > 1 {
			proto.stages = min(s.stages, maxStages)
		}
		proto.drive = math.Pow(10, driveDB/float64(proto.stages)/20) // drive shared among the stages
		proto.bias = math.Max(-maxBias, math.Min(maxBias, s.bias))
		proto.biasOff = math.Tanh(proto.bias)
		raw := func(x float64) float64 { return math.Tanh(proto.drive*x+proto.bias) - proto.biasOff }
		proto.norm = 1 / math.Max(math.Abs(raw(1)), math.Abs(raw(-1)))

		fsUp := fs * oversample
		for i, q := range butterworth8Q {
			c := lowPass(fsUp, oversampleHz*fs, q)
			proto.up[i] = biquad{coef: c}
			proto.down[i] = biquad{coef: c}
		}
		for i := range proto.coupling {
			proto.coupling[i].r = math.Exp(-2 * math.Pi * couplingHz / fsUp)
		}
		if proto.bias != 0 {
			proto.dcBlock = true
			proto.dc.r = math.Exp(-2 * math.Pi * dcCutoffHz / fs)
		}
	}
	sats := make([]*saturator, channels)
	for i := range sats {
		c := proto // copy: each channel has its own states
		sats[i] = &c
	}
	return sats
}

// shape is the static saturation curve, on normalized x.
func (s *saturator) shape(x float64) float64 {
	return (math.Tanh(s.drive*x+s.bias) - s.biasOff) * s.norm
}

// apply processes a sample expressed on the int16 scale.
func (s *saturator) apply(y float64) float64 {
	x := y / 32768
	if s.drive > 0 {
		var o float64
		for k := 0; k < oversample; k++ {
			u := 0.0
			if k == 0 {
				u = x * oversample // zero insertion, compensated by the factor
			}
			for i := range s.up {
				u = s.up[i].process(u)
			}
			for st := 0; st < s.stages; st++ {
				u = -s.shape(u) // a tube stage inverts the phase
				if st < s.stages-1 {
					u = s.coupling[st].process(u) // coupling: removes the DC between stages
				}
			}
			if s.stages%2 == 1 {
				u = -u // odd number of stages: restore the original polarity
			}
			for i := range s.down {
				u = s.down[i].process(u)
			}
			o = u // decimation: keep the last output of the group
		}
		x = o
		if s.dcBlock {
			x = s.dc.process(x)
		}
	}
	x *= s.out
	if s.drive > 0 {
		x = softCeiling(x)
	}
	return x * 32768
}
