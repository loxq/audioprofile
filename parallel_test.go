package audioprofile

import (
	"bytes"
	"io"
	"math"
	"testing"
	"testing/iotest"
)

// heavy: a heavily set compressor, whose makeup strongly lifts the quiet passages.
var heavy = CompressorSettings{ThresholdDB: -40, Ratio: 10, AttackMs: 5, ReleaseMs: 120, KneeDB: 6, MakeupDB: 12}

func parallel(t *testing.T, in []byte, ch int, s ParallelCompressionSettings) []byte {
	t.Helper()
	out, err := io.ReadAll(ParallelCompressor(bytes.NewReader(in), 44100, ch, s))
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestParallelNoEffectIsBitExact(t *testing.T) {
	const fs = 44100
	in := interleave(pluck(fs, -12, 200, 80), pluck(fs, -14, 300, 60))
	for name, s := range map[string]ParallelCompressionSettings{
		"zero mix":                  {Compressor: heavy},
		"NaN mix":                   {Compressor: heavy, Mix: math.NaN()},
		"negative mix":              {Compressor: heavy, Mix: -1},
		"compressor with no effect": {Compressor: CompressorSettings{ThresholdDB: -20, Ratio: 1}, Mix: 0.5},
		"NaN threshold":             {Compressor: CompressorSettings{ThresholdDB: math.NaN(), Ratio: 4}, Mix: 0.5},
	} {
		if out := parallel(t, in, 2, s); !bytes.Equal(in, out) {
			t.Errorf("%s: the signal must stay intact", name)
		}
	}
	if out, _ := io.ReadAll(ParallelCompressor(bytes.NewReader(in), 0, 2, ParallelCompressionSettings{Compressor: heavy, Mix: 0.5})); !bytes.Equal(in, out) {
		t.Error("sampleRate 0: the signal must stay intact")
	}
}

// Mix = 1 gives the compressor alone, Mix = 0.5 the average of the dry and the compressed (to within 1 LSB).
func TestParallelMixBlendsDryAndCompressed(t *testing.T) {
	const fs = 44100
	c := CompressorSettings{ThresholdDB: -40, Ratio: 6, AttackMs: 5, ReleaseMs: 120, KneeDB: 6, MakeupDB: 4}
	in := interleave(pluck(fs, -30, 200, 150), pluck(fs, -34, 300, 120)) // weak enough: no soft ceiling
	comp, _ := io.ReadAll(Compressor(bytes.NewReader(in), fs, 2, c))
	if one := parallel(t, in, 2, ParallelCompressionSettings{Compressor: c, Mix: 1}); !bytes.Equal(one, comp) {
		t.Error("Mix = 1 must give exactly the compressor alone")
	}
	half := samples(parallel(t, in, 2, ParallelCompressionSettings{Compressor: c, Mix: 0.5}))
	d, w := samples(in), samples(comp)
	worst := 0.0
	for i := range half {
		worst = math.Max(worst, math.Abs(float64(half[i])-(0.5*float64(d[i])+0.5*float64(w[i]))))
	}
	if worst > 1.01 {
		t.Errorf("maximum gap %.2f LSB from the average of the dry and the compressed", worst)
	}
	if bytes.Equal(parallel(t, in, 2, ParallelCompressionSettings{Compressor: c, Mix: 0.5}), in) {
		t.Error("the mix must modify the signal")
	}
}

// The point of parallel compression: a quiet passage is raised much more than a loud one,
// and transients survive better than with the compressor alone.
func TestParallelLiftsQuietPartsAndKeepsTransients(t *testing.T) {
	const fs = 44100
	gain := func(level, mix float64) float64 {
		in := tone(1000, ampOf(level), fs, 2*fs)
		out := parallel(t, in, 1, ParallelCompressionSettings{Compressor: heavy, Mix: mix})
		return 20 * math.Log10(goertzel(out, 1000, fs)/goertzel(in, 1000, fs))
	}
	quiet, loud := gain(-55, 0.5), gain(-10, 0.5)
	t.Logf("gain of a sine at −55 dBFS: %+.1f dB; at −10 dBFS: %+.1f dB (Mix 0.5)", quiet, loud)
	if quiet-loud < 3 {
		t.Errorf("the quiet passage (%+.1f dB) must be raised by at least 3 dB more than the loud one (%+.1f dB)", quiet, loud)
	}
	// a sound that starts all at once and fades: the (weak) tail is raised much more than the (strong) attack
	fast := heavy
	fast.AttackMs, fast.ReleaseMs = 1, 30
	const onset = fs / 2
	in := pluck(fs, -14, 150, 120)
	out := floats(parallel(t, interleave(in), 1, ParallelCompressionSettings{Compressor: fast, Mix: 0.5}))
	head := windowGainDB(in, out, onset, onset+fs/200)      // first 5 ms
	tail := windowGainDB(in, out, onset+fs/5, onset+fs*2/5) // from 200 to 400 ms
	t.Logf("fading sound, Mix 0.5: attack %+.1f dB, tail %+.1f dB", head, tail)
	if tail-head < 4 {
		t.Errorf("tail %+.1f dB versus attack %+.1f dB: the tail must be raised by at least 4 dB more", tail, head)
	}
}

// Linked detection: the same factor applies to both channels.
func TestParallelLinkedStereo(t *testing.T) {
	const fs = 44100
	l := pluck(fs, -20, 200, 150)
	r := pluck(fs, -44, 330, 150)
	in := interleave(l, r)
	out := parallel(t, in, 2, ParallelCompressionSettings{Compressor: heavy, Mix: 0.5})
	lo, ro := channel(out, 0), channel(out, 1)
	var worst float64
	for i := fs / 2; i < fs; i++ {
		if math.Abs(l[i]) < 200 || math.Abs(r[i]) < 40 {
			continue
		}
		worst = math.Max(worst, math.Abs(20*math.Log10(math.Abs(float64(lo[i])/l[i])/math.Abs(float64(ro[i])/r[i]))))
	}
	if worst > 0.5 { // rounding on weak samples
		t.Errorf("input/output ratios differ between channels by %.2f dB", worst)
	}
}

func TestParallelSilenceClampAndStreaming(t *testing.T) {
	const fs = 44100
	silence := make([]byte, 4*fs)
	if o := parallel(t, silence, 2, ParallelCompressionSettings{Compressor: heavy, Mix: 0.5}); !bytes.Equal(o, silence) {
		t.Error("silence must stay silence")
	}
	in := interleave(pluck(fs, -30, 200, 150)[:30000], pluck(fs, -34, 300, 120)[:30000])
	if !bytes.Equal(parallel(t, in, 2, ParallelCompressionSettings{Compressor: heavy, Mix: 7}), parallel(t, in, 2, ParallelCompressionSettings{Compressor: heavy, Mix: 1})) {
		t.Error("Mix > 1 must be clamped to 1")
	}
	s := ParallelCompressionSettings{Compressor: heavy, Mix: 0.4}
	want := parallel(t, in, 2, s)
	if len(want) != len(in) || bytes.Equal(want, in) {
		t.Fatalf("length %d/%d, identical=%v", len(want), len(in), bytes.Equal(want, in))
	}
	got, err := io.ReadAll(iotest.OneByteReader(ParallelCompressor(bytes.NewReader(in), fs, 2, s)))
	if err != nil || !bytes.Equal(got, want) {
		t.Errorf("the fragmented read must give the same result (err=%v)", err)
	}
}
