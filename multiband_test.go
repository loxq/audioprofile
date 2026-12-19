package audioprofile

import (
	"bytes"
	"io"
	"math"
	"testing"
	"testing/iotest"
)

// inert is a compressor that exists (hence splits and recombines the band) but never
// reduces anything: its threshold is at 0 dBFS, never reached by the test signals.
var inert = CompressorSettings{ThresholdDB: 0, Ratio: 2}

func fourBands(c ...CompressorSettings) MultibandSettings {
	return MultibandSettings{Crossovers: []float64{120, 1200, 6000}, Bands: c}
}

func runMB(t *testing.T, in []byte, ch int, s MultibandSettings) []byte {
	t.Helper()
	out, err := io.ReadAll(MultibandCompressor(bytes.NewReader(in), 44100, ch, s))
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// mbGainDB measures the gain of an 8000-frame sine at freq.
func mbGainDB(t *testing.T, s MultibandSettings, freq float64) float64 {
	t.Helper()
	const fs = 44100
	n := 2 * fs // 2 s: the steady state of the bass needs time
	in := tone(freq, 8000, fs, n)
	out := runMB(t, in, 1, s)
	return 20 * math.Log10(goertzel(out, freq, fs)/goertzel(in, freq, fs))
}

// The sum of the bands has a flat magnitude from 20 Hz to 18 kHz, including at the crossovers:
// this is what the all-pass compensation of the bass bands guarantees.
func TestMultibandSumIsFlat(t *testing.T) {
	s := fourBands(inert, inert, inert, inert)
	for _, f := range []float64{20, 40, 80, 120, 200, 400, 800, 1200, 2000, 3500, 6000, 9000, 14000, 18000} {
		if g := mbGainDB(t, s, f); math.Abs(g) > 0.1 {
			t.Errorf("%.0f Hz: gain %.3f dB, want 0 ± 0.1", f, g)
		}
	}
	// two bands only
	two := MultibandSettings{Crossovers: []float64{500}, Bands: []CompressorSettings{inert, inert}}
	for _, f := range []float64{100, 500, 3000} {
		if g := mbGainDB(t, two, f); math.Abs(g) > 0.1 {
			t.Errorf("2 bands, %.0f Hz: gain %.3f dB", f, g)
		}
	}
}

// Compressing the bass must not lower the treble, unlike the
// wideband compressor with the same settings.
func TestMultibandBandsAreIndependent(t *testing.T) {
	const fs = 44100
	bass := tone(80, ampOf(-6), fs, 2*fs)
	treble := tone(6000, ampOf(-30), fs, 2*fs)
	mix := make([]byte, len(bass))
	for i := 0; i < len(mix); i += 2 {
		v := int(int16(uint16(bass[i])|uint16(bass[i+1])<<8)) + int(int16(uint16(treble[i])|uint16(treble[i+1])<<8))
		mix[i], mix[i+1] = byte(uint16(int16(v))), byte(uint16(int16(v))>>8)
	}
	comp := CompressorSettings{ThresholdDB: -30, Ratio: 8, AttackMs: 2, ReleaseMs: 50}
	s := fourBands(comp, inert, inert, inert)
	out := runMB(t, mix, 1, s)
	bassDB := 20 * math.Log10(goertzel(out, 80, fs)/goertzel(mix, 80, fs))
	trebleDB := 20 * math.Log10(goertzel(out, 6000, fs)/goertzel(mix, 6000, fs))
	if bassDB > -10 {
		t.Errorf("bass: %.1f dB, want a strong reduction (< −10 dB)", bassDB)
	}
	if math.Abs(trebleDB) > 0.3 {
		t.Errorf("treble: %.2f dB, want unchanged (±0.3 dB)", trebleDB)
	}

	wide, _ := io.ReadAll(Compressor(bytes.NewReader(mix), fs, 1, comp))
	wideDB := 20 * math.Log10(goertzel(wide, 6000, fs)/goertzel(mix, 6000, fs))
	t.Logf("treble: multiband %.2f dB, wideband %.2f dB", trebleDB, wideDB)
	if wideDB > -3 {
		t.Errorf("wideband control: treble %.2f dB, the comparison is meaningless", wideDB)
	}
}

// The makeup of each band only applies to it.
func TestMultibandPerBandMakeup(t *testing.T) {
	s := fourBands(inert, inert, inert, CompressorSettings{Ratio: 1, MakeupDB: 6})
	if g := mbGainDB(t, s, 12000); math.Abs(g-6) > 0.3 {
		t.Errorf("12 kHz: gain %.2f dB, want +6", g)
	}
	if g := mbGainDB(t, s, 300); math.Abs(g) > 0.2 {
		t.Errorf("300 Hz: gain %.2f dB, want 0", g)
	}
	if g := mbGainDB(t, s, 2500); math.Abs(g) > 0.5 { // far from 6 kHz: about −24 dB for the treble band
		t.Errorf("2.5 kHz: gain %.2f dB, want ≈ 0", g)
	}
}

func TestMultibandInvalidSettingsAreIdentity(t *testing.T) {
	const fs = 44100
	in := tone(1000, 8000, fs, 4000)
	comp := CompressorSettings{ThresholdDB: -30, Ratio: 4}
	for name, s := range map[string]MultibandSettings{
		"vide":                  {},
		"too many bands":        {Crossovers: []float64{500}, Bands: []CompressorSettings{comp, comp, comp}},
		"missing bands":         {Crossovers: []float64{500, 2000}, Bands: []CompressorSettings{comp, comp}},
		"a single band":         {Bands: []CompressorSettings{comp}},
		"decreasing crossovers": {Crossovers: []float64{2000, 500}, Bands: []CompressorSettings{comp, comp, comp}},
		"equal crossovers":      {Crossovers: []float64{500, 500}, Bands: []CompressorSettings{comp, comp, comp}},
		"zero crossover":        {Crossovers: []float64{0}, Bands: []CompressorSettings{comp, comp}},
		"NaN crossover":         {Crossovers: []float64{math.NaN()}, Bands: []CompressorSettings{comp, comp}},
		"crossover > Nyquist":   {Crossovers: []float64{30000}, Bands: []CompressorSettings{comp, comp}},
		"no active band":        {Crossovers: []float64{500}, Bands: []CompressorSettings{{}, {Ratio: 1}}},
	} {
		if out := runMB(t, in, 1, s); !bytes.Equal(in, out) {
			t.Errorf("%s: the signal must stay intact", name)
		}
	}
	out, _ := io.ReadAll(MultibandCompressor(bytes.NewReader(in), 0, 1, fourBands(comp, comp, comp, comp)))
	if !bytes.Equal(in, out) {
		t.Error("sampleRate 0: the signal must stay intact")
	}
}

// Linked detection per band: the same reduction on both channels, and a silent
// channel stays exactly silent (no crosstalk through the filters).
func TestMultibandLinkedStereo(t *testing.T) {
	const fs = 44100
	comp := CompressorSettings{ThresholdDB: -30, Ratio: 6, AttackMs: 2, ReleaseMs: 50}
	s := MultibandSettings{Crossovers: []float64{500}, Bands: []CompressorSettings{comp, inert}}

	in := stereoPCM(2*fs, sineFn(100, ampOf(-6), fs), sineFn(100, ampOf(-24), fs))
	out := runMB(t, in, 2, s)
	gl := 20 * math.Log10(goertzel(monoOf(out, 0), 100, fs)/goertzel(monoOf(in, 0), 100, fs))
	gr := 20 * math.Log10(goertzel(monoOf(out, 1), 100, fs)/goertzel(monoOf(in, 1), 100, fs))
	if gl > -8 || math.Abs(gl-gr) > 0.1 {
		t.Errorf("left gain %.2f dB, right %.2f dB: strong, identical reduction expected", gl, gr)
	}

	in = stereoPCM(fs, sineFn(100, ampOf(-6), fs), func(int) float64 { return 0 })
	for i, v := range channel(runMB(t, in, 2, s), 1) {
		if v != 0 {
			t.Fatalf("silent channel: %d at frame %d", v, i)
		}
	}
}

// monoOf extracts a channel of a stereo stream as a mono stream.
func monoOf(b []byte, ch int) []byte {
	out := make([]byte, len(b)/2)
	for i := 0; i < len(b)/4; i++ {
		copy(out[2*i:], b[4*i+2*ch:4*i+2*ch+2])
	}
	return out
}

func TestMultibandStreamingAndLength(t *testing.T) {
	const fs = 44100
	comp := CompressorSettings{ThresholdDB: -30, Ratio: 4, AttackMs: 5, ReleaseMs: 80, KneeDB: 6}
	s := fourBands(comp, comp, comp, comp)
	in := stereoPCM(6001, sineFn(150, 9000, fs), sineFn(3000, 6000, fs))
	want := runMB(t, in, 2, s)
	if len(want) != len(in) {
		t.Fatalf("length %d, want %d", len(want), len(in))
	}
	if bytes.Equal(want, in) {
		t.Error("the processing must modify the signal")
	}
	got, err := io.ReadAll(iotest.OneByteReader(MultibandCompressor(bytes.NewReader(in), fs, 2, s)))
	if err != nil || !bytes.Equal(got, want) {
		t.Errorf("the fragmented read must give the same result (err=%v)", err)
	}
}

func TestScaleMultiband(t *testing.T) {
	s := fourBands(CompressorSettings{Ratio: 3, MakeupDB: 2}, inert, inert, inert)
	orig := s.Bands[0]
	h := scaleMultiband(s, 0.5)
	if h.Bands[0].Ratio != 2 || h.Bands[0].MakeupDB != 1 {
		t.Errorf("intensity 0.5: %+v", h.Bands[0])
	}
	if d := scaleMultiband(s, 3); d.Bands[0].Ratio != 7 || d.Bands[0].MakeupDB != 2 {
		t.Errorf("intensity 3: %+v (makeup capped at that of intensity 1)", d.Bands[0])
	}
	if s.Bands[0] != orig {
		t.Error("scaleMultiband must not modify its argument")
	}
}
