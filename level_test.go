package audioprofile

import (
	"bytes"
	"io"
	"math"
	"testing"
	"testing/iotest"
)

// lv applies ApplyProfileAtLevel to a 44.1 kHz stereo stream.
func lv(t *testing.T, in []byte, s ProfileSettings, intensity, level float64) []byte {
	t.Helper()
	out, err := io.ReadAll(ApplyProfileAtLevel(bytes.NewReader(in), 44100, 2, s, intensity, level))
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// plus6 is a profile that only raises the level by 6 dB (makeup of a compressor with no compression).
func plus6() ProfileSettings {
	return ProfileSettings{Compression: &CompressorSettings{Ratio: 1, MakeupDB: 6}, LevelOffsetLU: 6}
}

// Unknown level, empty settings or zero intensity: exactly ApplyProfileSettings.
func TestApplyProfileAtLevelUnknownLevel(t *testing.T) {
	in := mtone(440, []float64{8000, 8000}, 44100, 20000)
	rock := Rock.Settings()
	want, _ := io.ReadAll(ApplyProfileSettings(bytes.NewReader(in), 44100, 2, rock, 1))
	for _, level := range []float64{0, 3, math.NaN()} {
		if !bytes.Equal(lv(t, in, rock, 1, level), want) {
			t.Errorf("level %v: must equal ApplyProfileSettings", level)
		}
	}
	for name, got := range map[string][]byte{
		"empty settings": lv(t, in, ProfileSettings{LevelOffsetLU: 6}, 1, -15),
		"zero intensity": lv(t, in, rock, 0, -15),
		"NaN intensity":  lv(t, in, rock, math.NaN(), -15),
	} {
		if !bytes.Equal(got, in) {
			t.Errorf("%s: the stream must pass as is", name)
		}
	}
}

// The profile's offset is removed: the output returns to the input level, whatever the announced level.
func TestApplyProfileAtLevelRemovesTheOffset(t *testing.T) {
	in := mtone(1000, []float64{6000, 6000}, 44100, 44100)
	for _, level := range []float64{-11, -15, -19, -30} {
		out := lv(t, in, plus6(), 1, level)
		if len(out) != len(in) {
			t.Fatalf("level %g: length %d, want %d", level, len(out), len(in))
		}
		near(t, "level offset", rms(out)/rms(in), 1, 0.01)
	}
	// at half intensity, the compressor makeup (3 dB) and the removed offset (3 dB) are reduced together
	near(t, "half intensity", rms(lv(t, in, plus6(), 0.5, -15))/rms(in), 1, 0.01)
	// non-finite offset: counted as zero
	s := plus6()
	s.LevelOffsetLU = math.NaN()
	near(t, "NaN offset", 20*math.Log10(rms(lv(t, in, s, 1, -19))/rms(in)), 6, 0.05)
}

// The profile works the same at any level: sources 8 dB apart, announced as such, undergo the same
// compression and come out 8 dB apart.
func TestApplyProfileAtLevelCompressesAlikeAtAnyLevel(t *testing.T) {
	s := ProfileSettings{Compression: &CompressorSettings{ThresholdDB: -30, Ratio: 4, AttackMs: 5, ReleaseMs: 200}}
	loud := mtone(1000, []float64{16000, 16000}, 44100, 44100)
	soft := mtone(1000, []float64{16000 * math.Pow(10, -8.0/20), 16000 * math.Pow(10, -8.0/20)}, 44100, 44100)
	a := 20 * math.Log10(rms(lv(t, loud, s, 1, -11))/rms(loud))
	b := 20 * math.Log10(rms(lv(t, soft, s, 1, -19))/rms(soft))
	if a > -3 {
		t.Fatalf("the test assumes a hard compression, measured %.2f dB", a)
	}
	near(t, "same reduction at both levels", a, b, 0.1)
}

// Gains are applied in floating point: a +17 dB input gain on a loud signal clips nothing.
func TestApplyProfileAtLevelDoesNotClipInside(t *testing.T) {
	in := mtone(500, []float64{20000, 20000}, 44100, 20000)
	s := ProfileSettings{Compression: &CompressorSettings{Ratio: 1, MakeupDB: 0.0001}}
	out := lv(t, in, s, 1, MinLevelLUFS)
	for i := 0; i+1 < len(in); i += 2 {
		a := int16(uint16(in[i]) | uint16(in[i+1])<<8)
		b := int16(uint16(out[i]) | uint16(out[i+1])<<8)
		if d := int(a) - int(b); d < -2 || d > 2 {
			t.Fatalf("sample %d: %d became %d", i/2, a, b)
		}
	}
}

func TestApplyProfileAtLevelCeilingAndBounds(t *testing.T) {
	in := mtone(500, []float64{30000, 30000}, 44100, 20000)
	maxAbsDB := func(b []byte) float64 {
		m := NewMeter(44100, 2)
		m.Write(b)
		return m.Snapshot().PeakDBFS[0]
	}
	s := plus6()
	s.LevelOffsetLU = -6 // the output would rise by 12 dB without a limiter
	if p := maxAbsDB(lv(t, in, s, 1, -19)); p > -0.99 {
		t.Errorf("peak %.2f dBFS, ceiling want −1", p)
	}
	s.Limiter = &LimiterSettings{CeilingDB: -6}
	if p := maxAbsDB(lv(t, in, s, 1, -19)); p > -5.99 {
		t.Errorf("peak %.2f dBFS, profile ceiling want −6", p)
	}
	rock := Rock.Settings()
	if !bytes.Equal(lv(t, in, rock, 1, -200), lv(t, in, rock, 1, MinLevelLUFS)) || !bytes.Equal(lv(t, in, rock, 1, -1), lv(t, in, rock, 1, MaxLevelLUFS)) {
		t.Error("the level must be clamped to its bounds")
	}
}

func TestApplyProfileAtLevelStreams(t *testing.T) {
	in := mtone(440, []float64{9000, 4000}, 44100, 3000)
	s := RadioHits.Settings()
	if n := len(lv(t, in, s, 1, -15)); n != len(in) { // two limiters in a row: both their delays are flushed
		t.Errorf("length %d, want %d", n, len(in))
	}
	got, err := io.ReadAll(ApplyProfileAtLevel(iotest.OneByteReader(bytes.NewReader(in)), 44100, 2, s, 1, -15))
	if err != nil || !bytes.Equal(got, lv(t, in, s, 1, -15)) {
		t.Errorf("byte-by-byte read differs (%v)", err)
	}
	silence := make([]byte, 4000)
	if !bytes.Equal(lv(t, silence, s, 1, -15), silence) {
		t.Error("silence must stay exact")
	}
}

// Every profile that has effects has a measured offset.
func TestEveryProfileHasALevelOffset(t *testing.T) {
	for _, p := range Profiles() {
		if s := p.Settings(); s.active() && s.LevelOffsetLU == 0 {
			t.Errorf("%s: level offset not measured", p)
		}
	}
}
