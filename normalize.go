package audioprofile

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"math"
)

// NormalizeOptions configures NormalizeLoudness.
type NormalizeOptions struct {
	TargetLUFS float64 // target integrated loudness, in [-70, 0] (for example -14 for streaming, -23 for EBU R128 broadcast)
	CeilingDB  float64 // sample peak ceiling in dBFS, in [-40, 0] (0 = full scale); see Limiter
	MaxBoostDB float64 // maximum gain granted, in dB; <= 0 → 24
}

// NormalizeResult describes what NormalizeLoudness did.
type NormalizeResult struct {
	Before, After Loudness // loudness before and after (After = Before if nothing was done)
	GainDB        float64  // gain applied before the limiter
	Reached       bool     // the target integrated loudness is reached to within 0.1 LU
	Limited       bool     // the limiter had to reduce peaks
	Reason        string   // if Reached is false: why
}

const (
	defaultMaxBoostDB    = 24.0
	normalizeToleranceLU = 0.1
	normalizeMaxPasses   = 8
)

// gainBands expresses a gain in dB as Gain-type bands (each is limited to ±24 dB).
func gainBands(db float64) []Band {
	var bands []Band
	for db != 0 {
		step := math.Max(-maxBandDB, math.Min(maxBandDB, db))
		bands = append(bands, Band{Type: Gain, GainDB: step})
		db -= step
	}
	return bands
}

// NormalizeLoudness brings the integrated loudness (LUFS, see MeasureLoudness) of a PCM signal
// (s16le, interleaved, in memory) to o.TargetLUFS, and returns the result without modifying the input.
//
// The signal receives a gain (in floating point, without clipping), then a [Limiter] at o.CeilingDB (5 ms look-ahead) that guarantees that
// sample peaks do not exceed the ceiling. Since the limiter lowers the loudness a little,
// the measurement is redone and the gain corrected until it lands on the target (up to 8 passes). The
// original signal is always taken up again for each pass: the result does not depend on the number of
// passes.
//
// The target is not always reachable; the result says so (Reached, Reason) and returns what
// was obtained that is closest, without exceeding the ceiling:
//   - a very quiet track would require more than MaxBoostDB of gain;
//   - a very "peaky" track (strong peaks, little energy) cannot be raised without
//     the limiter squashing it: we stop when the gain no longer brings loudness.
//
// A silent signal, or one with less than 400 ms of audible signal (no integrated loudness), is
// returned as is, without error. An invalid target or ceiling (NaN, out of bounds) gives an
// error and the signal as is.
//
// The ceiling applies to sample peaks, not to inter-sample peaks (true peak).
func NormalizeLoudness(pcm []byte, sampleRate, channels int, o NormalizeOptions) ([]byte, NormalizeResult, error) {
	same := func() []byte { return ApplyGain(pcm, 0) }
	var res NormalizeResult
	if math.IsNaN(o.TargetLUFS) || o.TargetLUFS < -70 || o.TargetLUFS > 0 {
		return same(), res, fmt.Errorf("target %g LUFS outside [-70, 0]", o.TargetLUFS)
	}
	if math.IsNaN(o.CeilingDB) || o.CeilingDB < minCeilingDB || o.CeilingDB > 0 {
		return same(), res, fmt.Errorf("ceiling %g dBFS outside [%g, 0]", o.CeilingDB, minCeilingDB)
	}
	if math.IsNaN(o.MaxBoostDB) {
		return same(), res, errors.New("maximum gain is NaN")
	}
	if sampleRate <= 0 || channels < 1 {
		return same(), res, errors.New("invalid sample rate or number of channels")
	}
	maxBoost := o.MaxBoostDB
	if maxBoost <= 0 {
		maxBoost = defaultMaxBoostDB
	}
	pcm = pcm[:len(pcm)-len(pcm)%(channels*bytesPerSm)] // whole frames

	before, err := MeasureLoudness(bytes.NewReader(pcm), sampleRate, channels)
	if err != nil {
		return same(), res, err
	}
	res.Before, res.After = before, before
	if !before.Valid {
		res.Reason = "silent signal or shorter than 400 ms: no loudness to normalize"
		return same(), res, nil
	}

	// render applies the gain then the limiter, and measures the result. The gain and the limiter are
	// in the same chain, in floating point: a gain that exceeds full scale is not
	// clipped before the limiter sees it.
	render := func(gain float64) ([]byte, Loudness, error) {
		out, err := io.ReadAll(newChainReader(bytes.NewReader(pcm), sampleRate, channels,
			chain{bands: gainBands(gain), limit: &LimiterSettings{CeilingDB: o.CeilingDB}}))
		if err != nil {
			return nil, Loudness{}, err
		}
		l, err := MeasureLoudness(bytes.NewReader(out), sampleRate, channels)
		return out, l, err
	}

	gain := math.Min(maxBoost, o.TargetLUFS-before.IntegratedLUFS)
	var best []byte
	var bestL Loudness
	bestGain, bestErr := 0.0, math.Inf(1)
	prevGain, prevL := math.NaN(), math.NaN()
	for pass := 0; pass < normalizeMaxPasses; pass++ {
		out, l, err := render(gain)
		if err != nil {
			return same(), res, err
		}
		if !l.Valid {
			break
		}
		if e := math.Abs(l.IntegratedLUFS - o.TargetLUFS); e < bestErr {
			best, bestL, bestGain, bestErr = out, l, gain, e
		}
		if bestErr <= normalizeToleranceLU {
			break
		}
		// The next gain corrects the observed gap. If the last gain added almost nothing to the
		// loudness (the limiter eats everything), we are at the end: continuing would only harden the limiter.
		next := gain + (o.TargetLUFS - l.IntegratedLUFS)
		if next > maxBoost {
			next = maxBoost
		}
		if !math.IsNaN(prevGain) && gain != prevGain && (l.IntegratedLUFS-prevL) < 0.25*(gain-prevGain) {
			res.Reason = fmt.Sprintf("the limiter at %g dBFS prevents going louder", o.CeilingDB)
			break
		}
		if math.Abs(next-gain) < 0.01 {
			break
		}
		prevGain, prevL, gain = gain, l.IntegratedLUFS, next
	}
	if best == nil {
		return same(), res, nil
	}
	res.GainDB, res.After = bestGain, bestL
	res.Reached = bestErr <= normalizeToleranceLU
	if !res.Reached && res.Reason == "" {
		if bestGain >= maxBoost-0.01 {
			res.Reason = fmt.Sprintf("maximum gain of %g dB reached", maxBoost)
		} else {
			res.Reason = fmt.Sprintf("the limiter at %g dBFS prevents going louder", o.CeilingDB)
		}
	}
	// has the limiter acted? yes if the gain alone would have exceeded the ceiling
	res.Limited = !bytes.Equal(best, ApplyGain(pcm, bestGain))
	return best, res, nil
}
