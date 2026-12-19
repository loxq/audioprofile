package audioprofile

import (
	"bytes"
	"math"
	"testing"
)

// musicLike: a deterministic stereo signal that looks a little like music (four sines whose
// amplitude is slowly modulated, kick drum impulses), at about level levelDB
// (in dBFS, RMS level).
func musicLike(fs, seconds int, levelDB float64) []byte {
	n := fs * seconds
	l, r := make([]float64, n), make([]float64, n)
	for i := range l {
		t := float64(i) / float64(fs)
		am := 0.6 + 0.4*math.Sin(2*math.Pi*0.4*t)
		kick := math.Exp(-math.Mod(t, 0.5)*30) * math.Sin(2*math.Pi*60*t)
		a := am*math.Sin(2*math.Pi*220*t) + 0.5*math.Sin(2*math.Pi*1500*t) + 0.3*math.Sin(2*math.Pi*6000*t) + 1.2*kick
		b := am*math.Sin(2*math.Pi*330*t+1) + 0.5*math.Sin(2*math.Pi*2500*t) + 0.2*math.Sin(2*math.Pi*8000*t) + 1.2*kick
		l[i], r[i] = a, b
	}
	var e float64
	for i := range l {
		e += l[i]*l[i] + r[i]*r[i]
	}
	scale := ampOf(levelDB) / math.Sqrt(e/float64(2*n))
	for i := range l {
		l[i], r[i] = math.Round(l[i]*scale), math.Round(r[i]*scale)
	}
	return interleave(l, r)
}

func normalize(t *testing.T, pcm []byte, fs int, o NormalizeOptions) ([]byte, NormalizeResult) {
	t.Helper()
	out, res, err := NormalizeLoudness(pcm, fs, 2, o)
	if err != nil {
		t.Fatal(err)
	}
	return out, res
}

func peakOf(pcm []byte) float64 { return maxAbs(samples(pcm)) }

func TestNormalizeReachesTarget(t *testing.T) {
	const fs = 44100
	for name, tc := range map[string]struct {
		levelDB float64 // RMS level of the test track
		target  float64
	}{
		"raise a quiet track": {-34, -23},
		"lower a loud track":  {-10, -16},
		"streaming target":    {-24, -14},
	} {
		pcm := musicLike(fs, 12, tc.levelDB)
		out, res := normalize(t, pcm, fs, NormalizeOptions{TargetLUFS: tc.target, CeilingDB: -1})
		got := measure(t, out, fs, 2)
		t.Logf("%s: %.2f → %.2f LUFS (target %g), gain %+.2f dB, limited=%v, peak %.0f", name, res.Before.IntegratedLUFS, got.IntegratedLUFS, tc.target, res.GainDB, res.Limited, peakOf(out))
		if !res.Reached || math.Abs(got.IntegratedLUFS-tc.target) > 0.15 {
			t.Errorf("%s: %.3f LUFS (reached=%v, reason %q), want %g ± 0.15", name, got.IntegratedLUFS, res.Reached, res.Reason, tc.target)
		}
		if got.IntegratedLUFS != res.After.IntegratedLUFS {
			t.Errorf("%s: After (%.3f) does not match the output (%.3f)", name, res.After.IntegratedLUFS, got.IntegratedLUFS)
		}
		if p := peakOf(out); p > ceilingAmp(-1)+0.5 {
			t.Errorf("%s: peak %.0f above the −1 dBFS ceiling", name, p)
		}
		if len(out) != len(pcm) {
			t.Errorf("%s: length %d, want %d", name, len(out), len(pcm))
		}
	}
}

// Lowering does not need the limiter: the result is exactly the signal up to a gain.
func TestNormalizeAttenuationIsPlainGain(t *testing.T) {
	const fs = 44100
	pcm := musicLike(fs, 8, -20)
	out, res := normalize(t, pcm, fs, NormalizeOptions{TargetLUFS: -30, CeilingDB: -1})
	if res.Limited || !res.Reached {
		t.Fatalf("limited=%v reached=%v", res.Limited, res.Reached)
	}
	if !bytes.Equal(out, ApplyGain(pcm, res.GainDB)) {
		t.Error("lowering the loudness must be just a gain")
	}
	if res.GainDB >= 0 {
		t.Errorf("gain %.2f dB, want negative", res.GainDB)
	}
}

// Raising a track whose peaks overshoot: the limiter steps in, the target is reached if
// the energy allows it, and the ceiling holds.
func TestNormalizeBoostUsesLimiter(t *testing.T) {
	const fs = 44100
	pcm := musicLike(fs, 12, -22)
	// without a limiter, the target would exceed the ceiling: the necessary gain (+12 dB) brings the
	// peaks to about +2 dBFS
	out, res := normalize(t, pcm, fs, NormalizeOptions{TargetLUFS: -10, CeilingDB: -3})
	if !res.Limited {
		t.Error("the limiter must have acted")
	}
	if p := peakOf(out); p > ceilingAmp(-3)+0.5 {
		t.Errorf("peak %.0f > ceiling of −3 dBFS", p)
	}
	if !res.Reached {
		t.Errorf("target not reached: %.2f LUFS (%s)", res.After.IntegratedLUFS, res.Reason)
	}
}

// Unreachable target: the result says so and returns what is closest, under the ceiling.
func TestNormalizeUnreachableTargets(t *testing.T) {
	const fs = 44100
	// 1) ceiling too low for the requested loudness: a sine at −20 dBFS (peak) gives −20 LUFS at most
	sine := tone(1000, ampOf(-3), fs, 6*fs)
	pcm := interleave(sampleFloats(sine), sampleFloats(sine))
	out, res := normalize(t, pcm, fs, NormalizeOptions{TargetLUFS: -5, CeilingDB: -20})
	if res.Reached || res.Reason == "" {
		t.Errorf("ceiling of −20 dBFS, target −5 LUFS: reached=%v reason=%q, want not reached with a reason", res.Reached, res.Reason)
	}
	if p := peakOf(out); p > ceilingAmp(-20)+0.5 {
		t.Errorf("peak %.0f above the ceiling", p)
	}
	if res.After.IntegratedLUFS > -19 || res.After.IntegratedLUFS < -21 {
		t.Errorf("loudness obtained %.2f LUFS, want ≈ −20 (the ceiling)", res.After.IntegratedLUFS)
	}
	// 2) maximum gain: a track at about −70 LUFS cannot be raised by more than 24 dB
	quiet := musicLike(fs, 12, -62)
	out2, res2 := normalize(t, quiet, fs, NormalizeOptions{TargetLUFS: -14, CeilingDB: -1})
	if res2.Reached || res2.GainDB > 24.01 {
		t.Errorf("very quiet track: reached=%v gain=%.2f dB, want not reached and gain ≤ 24 dB", res2.Reached, res2.GainDB)
	}
	if res2.Reason == "" || res2.After.IntegratedLUFS >= -14 || len(out2) != len(quiet) {
		t.Errorf("raison %q, sonie %.2f", res2.Reason, res2.After.IntegratedLUFS)
	}
	// 3) an explicit, smaller maximum gain
	_, res3 := normalize(t, musicLike(fs, 12, -40), fs, NormalizeOptions{TargetLUFS: -14, CeilingDB: -1, MaxBoostDB: 6})
	if res3.Reached || math.Abs(res3.GainDB-6) > 0.01 {
		t.Errorf("MaxBoostDB 6: reached=%v gain=%.2f", res3.Reached, res3.GainDB)
	}
}

func sampleFloats(b []byte) []float64 {
	s := samples(b)
	out := make([]float64, len(s))
	for i, v := range s {
		out[i] = float64(v)
	}
	return out
}

// Normalizing twice no longer changes anything audible.
func TestNormalizeIsIdempotent(t *testing.T) {
	const fs = 44100
	opts := NormalizeOptions{TargetLUFS: -18, CeilingDB: -1}
	once, _ := normalize(t, musicLike(fs, 10, -30), fs, opts)
	twice, res := normalize(t, once, fs, opts)
	if math.Abs(res.GainDB) > 0.15 || !res.Reached {
		t.Errorf("second pass: gain %.3f dB (reached=%v), want ≈ 0", res.GainDB, res.Reached)
	}
	if a, b := measure(t, once, fs, 2).IntegratedLUFS, measure(t, twice, fs, 2).IntegratedLUFS; math.Abs(a-b) > 0.15 {
		t.Errorf("loudness %.3f then %.3f LUFS", a, b)
	}
}

// A single gain for both channels: the stereo image does not move.
func TestNormalizeKeepsStereoBalance(t *testing.T) {
	const fs = 44100
	pcm := musicLike(fs, 10, -34)
	out, _ := normalize(t, pcm, fs, NormalizeOptions{TargetLUFS: -23, CeilingDB: -1})
	lin, rin := channel(pcm, 0), channel(pcm, 1)
	lout, rout := channel(out, 0), channel(out, 1)
	var el, er, el2, er2 float64
	for i := range lin {
		el += float64(lin[i]) * float64(lin[i])
		er += float64(rin[i]) * float64(rin[i])
		el2 += float64(lout[i]) * float64(lout[i])
		er2 += float64(rout[i]) * float64(rout[i])
	}
	if d := math.Abs(10*math.Log10(el/er) - 10*math.Log10(el2/er2)); d > 0.1 {
		t.Errorf("left/right balance modified by %.2f dB", d)
	}
}

func TestNormalizeSilenceShortAndInvalid(t *testing.T) {
	const fs = 44100
	for name, pcm := range map[string][]byte{
		"silence": make([]byte, 4*fs*2),
		"vide":    nil,
		"100 ms":  musicLike(fs, 1, -20)[:4*fs/10],
	} {
		out, res, err := NormalizeLoudness(pcm, fs, 2, NormalizeOptions{TargetLUFS: -14, CeilingDB: -1})
		if err != nil || !bytes.Equal(out, pcm) || res.GainDB != 0 || res.Reached || res.Reason == "" {
			t.Errorf("%s: err=%v, identique=%v, %+v", name, err, bytes.Equal(out, pcm), res)
		}
	}
	pcm := musicLike(fs, 2, -20)
	for name, o := range map[string]NormalizeOptions{
		"NaN target":       {TargetLUFS: math.NaN()},
		"target > 0":       {TargetLUFS: 3},
		"target < -70":     {TargetLUFS: -80},
		"NaN ceiling":      {TargetLUFS: -14, CeilingDB: math.NaN()},
		"ceiling > 0":      {TargetLUFS: -14, CeilingDB: 1},
		"ceiling < -40":    {TargetLUFS: -14, CeilingDB: -60},
		"NaN maximum gain": {TargetLUFS: -14, MaxBoostDB: math.NaN()},
	} {
		out, _, err := NormalizeLoudness(pcm, fs, 2, o)
		if err == nil || !bytes.Equal(out, pcm) {
			t.Errorf("%s: error expected and signal intact (err=%v)", name, err)
		}
	}
	if _, _, err := NormalizeLoudness(pcm, 0, 2, NormalizeOptions{TargetLUFS: -14}); err == nil {
		t.Error("zero rate: error expected")
	}
	// the input is never modified
	orig := append([]byte{}, pcm...)
	NormalizeLoudness(pcm, fs, 2, NormalizeOptions{TargetLUFS: -30, CeilingDB: -1})
	if !bytes.Equal(pcm, orig) {
		t.Error("the input must not be modified")
	}
}

// A gain of more than 24 dB (a Gain band is limited to ±24 dB) is spread over several bands.
func TestNormalizeLargeGainSplitsAcrossBands(t *testing.T) {
	for _, db := range []float64{0, 5, 24, 30, 55.5, -30, -60} {
		var sum float64
		for _, b := range gainBands(db) {
			if math.Abs(b.GainDB) > maxBandDB {
				t.Errorf("%g dB: band of %g dB outside ±%g", db, b.GainDB, maxBandDB)
			}
			sum += b.GainDB
		}
		if math.Abs(sum-db) > 1e-9 {
			t.Errorf("%g dB: sum of bands %g", db, sum)
		}
	}
	const fs = 44100
	quiet := musicLike(fs, 12, -66)
	out, res := normalize(t, quiet, fs, NormalizeOptions{TargetLUFS: -23, CeilingDB: -1, MaxBoostDB: 60})
	if !res.Reached || res.GainDB < 25 {
		t.Errorf("gain %.1f dB, reached=%v (%s): a rise of more than 24 dB was requested", res.GainDB, res.Reached, res.Reason)
	}
	if got := measure(t, out, fs, 2).IntegratedLUFS; math.Abs(got+23) > 0.15 {
		t.Errorf("loudness %.3f LUFS, want -23", got)
	}
}
