package audioprofile

import (
	"bytes"
	"io"
	"math"
	"math/rand"
	"testing"
	"testing/iotest"
)

// programPCM returns seconds of a music-like stereo (or n-channel) signal at 44.1 kHz, at the integrated loudness lufs:
// three tones and low-passed noise, with a slow swell (amplitude ±swellDepth around 1−swellDepth, period 9 s), scaled so that MeasureLoudness reads lufs. The channels
// differ slightly.
func programPCM(seconds, channels int, lufs, swellDepth float64) []byte {
	const fs = 44100
	n := seconds * fs
	rng := rand.New(rand.NewSource(7))
	x := make([]float64, n*channels)
	lp := make([]float64, channels)
	for i := 0; i < n; i++ {
		t := float64(i) / fs
		swell := 1 - swellDepth + swellDepth*math.Sin(2*math.Pi*t/9)
		for c := 0; c < channels; c++ {
			lp[c] += 0.15 * (rng.NormFloat64() - lp[c])
			v := 0.5*math.Sin(2*math.Pi*110*t+float64(c)) + 0.3*math.Sin(2*math.Pi*880*t+2*float64(c)) + 0.15*math.Sin(2*math.Pi*3000*t) + 1.2*lp[c]
			x[i*channels+c] = swell * v
		}
	}
	toPCM := func(gain float64) []byte {
		b := make([]byte, 2*len(x))
		for i, v := range x {
			s := int16(math.Max(-32768, math.Min(32767, math.Round(v*gain))))
			b[2*i], b[2*i+1] = byte(uint16(s)), byte(uint16(s)>>8)
		}
		return b
	}
	g := 1000.0
	m, _ := MeasureLoudness(bytes.NewReader(toPCM(g)), fs, channels)
	return toPCM(g * math.Pow(10, (lufs-m.IntegratedLUFS)/20))
}

// tailLoudness is the integrated loudness of the last seconds of a stream.
func tailLoudness(t *testing.T, pcm []byte, channels, seconds int) float64 {
	t.Helper()
	n := seconds * 44100 * channels * 2
	m, err := MeasureLoudness(bytes.NewReader(pcm[len(pcm)-n:]), 44100, channels)
	if err != nil || !m.Valid {
		t.Fatalf("measure: %v (valid %v)", err, m.Valid)
	}
	return m.IntegratedLUFS
}

func readStream(t *testing.T, r io.Reader) []byte {
	t.Helper()
	b, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// A flat stream (no profile) is brought to the target, whatever the number of channels: all channels weigh the same
// in the controller and in the measure.
func TestTargetLevelsAStreamWithoutProfile(t *testing.T) {
	const target = -23.0
	for _, channels := range []int{1, 2, 3} {
		in := programPCM(120, channels, -28, 0.03) // 5 LU under the target, within the 6 dB range; nearly steady
		out := readStream(t, ApplyProfileToTarget(bytes.NewReader(in), 44100, channels, ProfileSettings{}, 1, 0, LevelTarget{LUFS: target}))
		if len(out) != len(in) {
			t.Fatalf("%d channels: %d bytes out for %d in", channels, len(out), len(in))
		}
		if got := tailLoudness(t, out, channels, 20); math.Abs(got-target) > 0.3 {
			t.Errorf("%d channels: %.2f LUFS at the end, target %g", channels, got, target)
		}
	}
}

// With a radio profile and the source level given, the output reaches the target, up and down, and keeps the ceiling.
// The open-loop result (ApplyProfileAtLevel) is logged for comparison: it is only as good as the profile's average offset.
func TestTargetWithARadioProfile(t *testing.T) {
	in := programPCM(70, 2, -15, 0.25)
	s := RadioHits.Settings()
	open := readStream(t, ApplyProfileAtLevel(bytes.NewReader(in), 44100, 2, s, 1, -15))
	t.Logf("open loop, source −15: %.2f LUFS (target −15)", tailLoudness(t, open, 2, 20))
	for _, target := range []float64{-18, -15, -13} {
		out := readStream(t, ApplyProfileToTarget(bytes.NewReader(in), 44100, 2, s, 1, -15, LevelTarget{LUFS: target, RangeDB: 12}))
		got := tailLoudness(t, out, 2, 20)
		t.Logf("closed loop, target %g: %.2f LUFS, peak %.2f dBFS", target, got, 20*math.Log10(peakOf(out)/32768))
		if math.Abs(got-target) > 0.5 {
			t.Errorf("target %g: %.2f LUFS at the end", target, got)
		}
		if p := peakOf(out); p > (ceilingAmp(levelCeilingDB) + 0.5) {
			t.Errorf("target %g: peak %g above the −1 dBFS ceiling (%g)", target, p, (ceilingAmp(levelCeilingDB) + 0.5))
		}
	}
}

// The peaks stay under the ceiling and the gain does not pile up against a limiter that is already working hard:
// short loud bursts in silence cannot reach a high loudness without a heavy reduction.
func TestTargetDoesNotPushIntoTheLimiter(t *testing.T) {
	const fs = 44100
	// 8 ms of a loud 1 kHz tone every 200 ms, silence in between: only the steps with a burst are above the gate
	frames := 120 * fs
	in := make([]byte, 0, frames*4)
	for i := 0; i < frames; i++ {
		var v int16
		if (i % (fs / 5)) < fs*8/1000 {
			v = int16(ampOf(-6) * math.Sin(2*math.Pi*1000*float64(i)/fs))
		}
		in = append(in, byte(uint16(v)), byte(uint16(v)>>8), byte(uint16(v)), byte(uint16(v)>>8))
	}
	r := ApplyProfileToTarget(bytes.NewReader(in), fs, 2, ProfileSettings{}, 1, 0, LevelTarget{LUFS: -10, RangeDB: 24})
	out := readStream(t, r)
	if p := peakOf(out); p > (ceilingAmp(levelCeilingDB) + 0.5) {
		t.Errorf("peak %g above the ceiling %g", p, (ceilingAmp(levelCeilingDB) + 0.5))
	}
	lvl := r.(*reader).lvl
	t.Logf("gain reached: %+.1f dB of the +24 allowed", lvl.gainDB())
	// without the stop, the gain would run to the +24 dB limit: with it, it stops as soon as the limiter is above its threshold
	if lvl.gainDB() > 18 {
		t.Errorf("gain %+.1f dB: it kept rising against the limiter", lvl.gainDB())
	}
}

// Reading byte by byte gives exactly what a single large read gives, and the length is that of the input.
func TestTargetFragmentedReading(t *testing.T) {
	in := programPCM(8, 2, -20, 0.25)
	build := func(src io.Reader) io.Reader {
		return ApplyProfileToTarget(src, 44100, 2, RadioHits.Settings(), 1, -20, LevelTarget{LUFS: -14})
	}
	want := readStream(t, build(bytes.NewReader(in)))
	if len(want) != len(in) {
		t.Fatalf("%d bytes out for %d in", len(want), len(in))
	}
	if got := readStream(t, build(iotest.OneByteReader(bytes.NewReader(in)))); !bytes.Equal(got, want) {
		t.Error("byte-by-byte reading differs from a single read")
	}
}

// Exact silence in, exact silence out, with the same length.
func TestTargetSilence(t *testing.T) {
	in := make([]byte, 10*44100*4)
	for _, s := range []ProfileSettings{{}, RadioHits.Settings()} {
		out := readStream(t, ApplyProfileToTarget(bytes.NewReader(in), 44100, 2, s, 1, -15, LevelTarget{LUFS: -12}))
		if !bytes.Equal(out, in) {
			t.Errorf("silence is not preserved (length %d for %d)", len(out), len(in))
		}
	}
}

// Without a valid target, or with a sampleRate <= 0, it is exactly ApplyProfileAtLevel; an out-of-bounds target is brought back.
func TestTargetDegradesAndClamps(t *testing.T) {
	in := programPCM(6, 2, -18, 0.25)
	s := RadioRock.Settings()
	at := func(r io.Reader) []byte { return readStream(t, r) }
	want := at(ApplyProfileAtLevel(bytes.NewReader(in), 44100, 2, s, 1, -15))
	for _, lufs := range []float64{math.NaN(), 0, 3} {
		got := at(ApplyProfileToTarget(bytes.NewReader(in), 44100, 2, s, 1, -15, LevelTarget{LUFS: lufs}))
		if !bytes.Equal(got, want) {
			t.Errorf("target %v: must be ApplyProfileAtLevel", lufs)
		}
	}
	if got := at(ApplyProfileToTarget(bytes.NewReader(in), 0, 2, s, 1, -15, LevelTarget{LUFS: -12})); !bytes.Equal(got, in) {
		t.Error("sampleRate <= 0: the stream must come back as is")
	}
	low := at(ApplyProfileToTarget(bytes.NewReader(in), 44100, 2, s, 1, -15, LevelTarget{LUFS: -100}))
	if !bytes.Equal(low, at(ApplyProfileToTarget(bytes.NewReader(in), 44100, 2, s, 1, -15, LevelTarget{LUFS: MinLevelLUFS}))) {
		t.Error("a target under MinLevelLUFS must be brought back to it")
	}
}

// The starting gain is the open-loop one: a profile at its measured offset starts near the target, before any correction.
func TestTargetStartsFromTheOpenLoopGain(t *testing.T) {
	in := programPCM(8, 2, -15, 0.25)
	s := RadioHits.Settings()
	open := readStream(t, ApplyProfileAtLevel(bytes.NewReader(in), 44100, 2, s, 1, -15))
	closed := readStream(t, ApplyProfileToTarget(bytes.NewReader(in), 44100, 2, s, 1, -15, LevelTarget{LUFS: -15}))
	// 1 s is held before anything moves: the first second is the open-loop one, bit for bit
	n := 44100 * 4
	if !bytes.Equal(open[:n], closed[:n]) {
		t.Error("the first second must be identical to ApplyProfileAtLevel at the same level")
	}
}

// noisyPCM returns seconds of a tone plus low-passed noise at any rate and channel count, at peak-free level dBFS (tone amplitude).
func noisyPCM(seconds, rate, channels int, dBFS float64) []byte {
	rng := rand.New(rand.NewSource(11))
	frames := seconds * rate
	b := make([]byte, 0, frames*channels*2)
	lp := make([]float64, channels)
	for i := 0; i < frames; i++ {
		for c := 0; c < channels; c++ {
			lp[c] += 0.15 * (rng.NormFloat64() - lp[c])
			v := ampOf(dBFS) * (0.6*math.Sin(2*math.Pi*220*float64(i)/float64(rate)+float64(c)) + 0.4*lp[c])
			s := int16(math.Max(-32768, math.Min(32767, math.Round(v))))
			b = append(b, byte(uint16(s)), byte(uint16(s)>>8))
		}
	}
	return b
}

// The regulation is written in steps of 100 ms of audio, not of samples: it reaches the target at the usual
// sample rates (the 48 kHz of most encoders included), length preserved.
func TestTargetAtOtherSampleRates(t *testing.T) {
	const target = -20.0
	for _, rate := range []int{22050, 48000, 96000} {
		in := noisyPCM(90, rate, 2, -18)
		m, err := MeasureLoudness(bytes.NewReader(in), rate, 2)
		if err != nil || !m.Valid || m.IntegratedLUFS > target-1 || m.IntegratedLUFS < target-5 {
			t.Fatalf("%d Hz: bad test signal (%v LUFS, %v)", rate, m.IntegratedLUFS, err)
		}
		out := readStream(t, ApplyProfileToTarget(bytes.NewReader(in), rate, 2, ProfileSettings{}, 1, 0, LevelTarget{LUFS: target}))
		if len(out) != len(in) {
			t.Fatalf("%d Hz: %d bytes out for %d in", rate, len(out), len(in))
		}
		tail := out[len(out)-20*rate*4:]
		got, err := MeasureLoudness(bytes.NewReader(tail), rate, 2)
		if err != nil || !got.Valid || math.Abs(got.IntegratedLUFS-target) > 0.4 {
			t.Errorf("%d Hz: %.2f LUFS at the end, target %g (input %.2f)", rate, got.IntegratedLUFS, target, m.IntegratedLUFS)
		}
	}
}

// A change of track in the middle of the stream: the new, louder material is brought down toward the target
// without a jump (about 1.4 dB/s at most here: the proportional law acts before the 2 dB/s cap).
func TestTargetFollowsAChangeOfTrack(t *testing.T) {
	const rate, target = 44100, -23.0
	quiet := noisyPCM(40, rate, 2, -27)
	loud := noisyPCM(80, rate, 2, -20) // about 7 LU louder
	in := append(append([]byte{}, quiet...), loud...)
	out := readStream(t, ApplyProfileToTarget(bytes.NewReader(in), rate, 2, ProfileSettings{}, 1, 0, LevelTarget{LUFS: target}))
	if len(out) != len(in) {
		t.Fatalf("%d bytes out for %d in", len(out), len(in))
	}
	// the gain applied, read second by second from the RMS ratio, falls by about 1.4 dB/s at most here, 2 dB/s being the cap (the margin is the measure noise)
	rms := func(b []byte, sec int) float64 {
		s := samples(b[sec*rate*4 : (sec+1)*rate*4])
		var sum float64
		for _, v := range s {
			sum += float64(v) * float64(v)
		}
		return 10 * math.Log10(sum/float64(len(s))+1e-9)
	}
	prev := math.NaN()
	for sec := 0; sec < 119; sec++ {
		g := rms(out, sec) - rms(in, sec)
		if !math.IsNaN(prev) && sec != 39 && sec != 40 && prev-g > 1.9 { // the second of the change itself mixes both tracks
			t.Errorf("second %d: gain falls from %+.2f to %+.2f dB in 1 s", sec, prev, g)
		}
		prev = g
	}
	if got := tailLoudness(t, out, 2, 20); math.Abs(got-target) > 0.5 {
		t.Errorf("%.2f LUFS at the end, target %g", got, target)
	}
}

// With a profile, mono and six channels: length kept, byte-by-byte reading identical, peaks under the ceiling.
func TestTargetProfileOnOtherChannelCounts(t *testing.T) {
	for _, channels := range []int{1, 6} {
		in := noisyPCM(12, 44100, channels, -20)
		build := func(src io.Reader) io.Reader {
			return ApplyProfileToTarget(src, 44100, channels, RadioHits.Settings(), 1, -18, LevelTarget{LUFS: -14})
		}
		want := readStream(t, build(bytes.NewReader(in)))
		if len(want) != len(in) {
			t.Fatalf("%d channels: %d bytes out for %d in", channels, len(want), len(in))
		}
		if got := readStream(t, build(iotest.OneByteReader(bytes.NewReader(in)))); !bytes.Equal(got, want) {
			t.Errorf("%d channels: byte-by-byte reading differs from a single read", channels)
		}
		if p := peakOf(want); p > ceilingAmp(levelCeilingDB)+0.5 {
			t.Errorf("%d channels: peak %g above the ceiling", channels, p)
		}
	}
}
