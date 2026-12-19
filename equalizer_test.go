package audioprofile

import (
	"bytes"
	"io"
	"math"
	"testing"
)

func ratioAt(t *testing.T, freq float64, fs int, bands []Band) float64 {
	t.Helper()
	in := sine(freq, fs, fs)
	out, err := io.ReadAll(Equalizer(bytes.NewReader(in), fs, 1, bands))
	if err != nil || len(out) != len(in) {
		t.Fatalf("err=%v len=%d/%d", err, len(out), len(in))
	}
	return rms(out) / rms(in)
}

func db(g float64) float64 { return math.Pow(10, g/20) }

// "Rock" curve: a smile with a dip at 400 Hz and presence at 3 kHz.
func TestEqualizerMultiBand(t *testing.T) {
	const fs = 44100
	bands := []Band{
		{Type: LowShelf, FreqHz: 100, GainDB: 5},
		{Type: Peaking, FreqHz: 400, GainDB: -4, Q: 1},
		{Type: Peaking, FreqHz: 3000, GainDB: 4, Q: 1},
		{Type: HighShelf, FreqHz: 8000, GainDB: 3},
	}
	for _, tc := range []struct {
		freq   float64
		wantDB float64
		tolDB  float64
	}{
		{400, -4, 0.7},  // dip
		{3000, 4, 0.7},  // presence
		{20, 5, 0.7},    // bass plateau
		{18000, 3, 0.7}, // treble plateau
		{1000, 0, 2.0},  // between the bands: close to 0
	} {
		got := 20 * math.Log10(ratioAt(t, tc.freq, fs, bands))
		t.Logf("%.0f Hz: %+.2f dB (want %+.1f)", tc.freq, got, tc.wantDB)
		if math.Abs(got-tc.wantDB) > tc.tolDB {
			t.Errorf("%.0f Hz: %+.2f dB, want %+.1f ± %.1f", tc.freq, got, tc.wantDB, tc.tolDB)
		}
	}
}

func TestEqualizerQ(t *testing.T) {
	const fs = 44100
	// one octave from the center, a narrow bell acts less than a wide one
	wide := ratioAt(t, 2000, fs, []Band{{Type: Peaking, FreqHz: 1000, GainDB: 6, Q: 0.5}})
	narrow := ratioAt(t, 2000, fs, []Band{{Type: Peaking, FreqHz: 1000, GainDB: 6, Q: 4}})
	if !(wide > narrow) {
		t.Errorf("wide Q (%.2f) must act farther from the center than narrow Q (%.2f)", wide, narrow)
	}
	// at the center, the gain is exactly the requested one whatever Q
	for _, q := range []float64{0.5, 1, 4} {
		got := ratioAt(t, 1000, fs, []Band{{Type: Peaking, FreqHz: 1000, GainDB: 6, Q: q}})
		if math.Abs(got-db(6)) > 0.05*db(6) {
			t.Errorf("Q=%.1f: ratio %.2f, want %.2f", q, got, db(6))
		}
	}
}

func TestEqualizerIgnoredBands(t *testing.T) {
	in := sine(1000, 44100, 1000)
	for name, bands := range map[string][]Band{
		"no band":        nil,
		"zero gain":      {{Type: Peaking, FreqHz: 1000, GainDB: 0}},
		"frequency <= 0": {{Type: LowShelf, FreqHz: 0, GainDB: 6}},
		"above Nyquist":  {{Type: HighShelf, FreqHz: 30000, GainDB: 6}},
		"NaN gain":       {{Type: Peaking, FreqHz: 1000, GainDB: math.NaN()}},
	} {
		out, _ := io.ReadAll(Equalizer(bytes.NewReader(in), 44100, 1, bands))
		if !bytes.Equal(in, out) {
			t.Errorf("%s: the signal must stay intact", name)
		}
	}
	out, _ := io.ReadAll(Equalizer(bytes.NewReader(in), 0, 1, []Band{{Type: Peaking, FreqHz: 1000, GainDB: 6}}))
	if !bytes.Equal(in, out) {
		t.Error("sampleRate <= 0: the signal must stay intact")
	}
}

func TestEqualizerGainClamped(t *testing.T) {
	const fs = 44100
	// 60 dB requested → clamped to 24 dB; measured on a weak signal to avoid clipping
	in := sine(1000, fs, fs)
	for i := 0; i+1 < len(in); i += 2 { // /16: amplitude 500
		v := int16(uint16(in[i])|uint16(in[i+1])<<8) / 16
		in[i], in[i+1] = byte(uint16(v)), byte(uint16(v)>>8)
	}
	out, _ := io.ReadAll(Equalizer(bytes.NewReader(in), fs, 1, []Band{{Type: Peaking, FreqHz: 1000, GainDB: 60, Q: 1}}))
	got := rms(out) / rms(in)
	if math.Abs(got-db(24)) > 0.05*db(24) {
		t.Errorf("ratio %.2f, want ≈ %.2f (24 dB)", got, db(24))
	}
}

func TestEqualizerStereoOddChunks(t *testing.T) {
	in := sine(60, 44100, 2*3001)
	bands := []Band{{Type: LowShelf, FreqHz: 100, GainDB: 6}, {Type: Peaking, FreqHz: 1000, GainDB: -3}}
	out, err := io.ReadAll(Equalizer(io.MultiReader(bytes.NewReader(in[:7]), bytes.NewReader(in[7:])), 44100, 2, bands))
	if err != nil || len(out) != len(in) {
		t.Fatalf("err=%v len=%d/%d", err, len(out), len(in))
	}
	// the result must be identical to a single-block read
	ref, _ := io.ReadAll(Equalizer(bytes.NewReader(in), 44100, 2, bands))
	if !bytes.Equal(out, ref) {
		t.Error("the fragmented read must give the same result")
	}
}

func TestBandTypeNames(t *testing.T) {
	for _, bt := range BandTypes() {
		got, ok := ParseBandType(bt.String())
		if !ok || got != bt {
			t.Errorf("ParseBandType(%q) = %v, %v", bt.String(), got, ok)
		}
	}
	if len(BandTypes()) != 7 || BandType(99).String() != "unknown" || BandType(-1).String() != "unknown" {
		t.Error("BandTypes or String out of bounds")
	}
	if bt, ok := ParseBandType("  HighShelf "); !ok || bt != HighShelf {
		t.Error("ParseBandType must ignore case and spaces")
	}
	if _, ok := ParseBandType("shelf"); ok {
		t.Error("an unknown name must not be recognized")
	}
}
