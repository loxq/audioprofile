package audioprofile

import (
	"bytes"
	"io"
	"math"
	"testing"
	"testing/iotest"
)

// lv applique ApplyProfileAtLevel à un flux stéréo à 44,1 kHz.
func lv(t *testing.T, in []byte, s ProfileSettings, intensity, level float64) []byte {
	t.Helper()
	out, err := io.ReadAll(ApplyProfileAtLevel(bytes.NewReader(in), 44100, 2, s, intensity, level))
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// plus6 est un profil qui ne fait que monter de 6 dB (compensation d'un compresseur sans compression).
func plus6() ProfileSettings {
	return ProfileSettings{Compression: &CompressorSettings{Ratio: 1, MakeupDB: 6}, LevelOffsetLU: 6}
}

// Niveau inconnu, réglages vides ou intensité nulle : exactement ApplyProfileSettings.
func TestApplyProfileAtLevelUnknownLevel(t *testing.T) {
	in := mtone(440, []float64{8000, 8000}, 44100, 20000)
	rock := Rock.Settings()
	want, _ := io.ReadAll(ApplyProfileSettings(bytes.NewReader(in), 44100, 2, rock, 1))
	for _, level := range []float64{0, 3, math.NaN()} {
		if !bytes.Equal(lv(t, in, rock, 1, level), want) {
			t.Errorf("niveau %v : doit valoir ApplyProfileSettings", level)
		}
	}
	for name, got := range map[string][]byte{
		"réglages vides":  lv(t, in, ProfileSettings{LevelOffsetLU: 6}, 1, -15),
		"intensité nulle": lv(t, in, rock, 0, -15),
		"intensité NaN":   lv(t, in, rock, math.NaN(), -15),
	} {
		if !bytes.Equal(got, in) {
			t.Errorf("%s : le flux doit passer tel quel", name)
		}
	}
}

// L'écart du profil est retiré : la sortie retrouve le niveau d'entrée, quel que soit le niveau annoncé.
func TestApplyProfileAtLevelRemovesTheOffset(t *testing.T) {
	in := mtone(1000, []float64{6000, 6000}, 44100, 44100)
	for _, level := range []float64{-11, -15, -19, -30} {
		out := lv(t, in, plus6(), 1, level)
		if len(out) != len(in) {
			t.Fatalf("niveau %g : longueur %d, attendu %d", level, len(out), len(in))
		}
		near(t, "écart de niveau", rms(out)/rms(in), 1, 0.01)
	}
	// à demi-intensité, la compensation du compresseur (3 dB) et l'écart retiré (3 dB) sont réduits ensemble
	near(t, "demi-intensité", rms(lv(t, in, plus6(), 0.5, -15))/rms(in), 1, 0.01)
	// écart non fini : compté pour zéro
	s := plus6()
	s.LevelOffsetLU = math.NaN()
	near(t, "écart NaN", 20*math.Log10(rms(lv(t, in, s, 1, -19))/rms(in)), 6, 0.05)
}

// Le profil travaille pareil à tout niveau : des sources écartées de 8 dB, annoncées comme telles, subissent la même
// compression et ressortent écartées de 8 dB.
func TestApplyProfileAtLevelCompressesAlikeAtAnyLevel(t *testing.T) {
	s := ProfileSettings{Compression: &CompressorSettings{ThresholdDB: -30, Ratio: 4, AttackMs: 5, ReleaseMs: 200}}
	loud := mtone(1000, []float64{16000, 16000}, 44100, 44100)
	soft := mtone(1000, []float64{16000 * math.Pow(10, -8.0/20), 16000 * math.Pow(10, -8.0/20)}, 44100, 44100)
	a := 20 * math.Log10(rms(lv(t, loud, s, 1, -11))/rms(loud))
	b := 20 * math.Log10(rms(lv(t, soft, s, 1, -19))/rms(soft))
	if a > -3 {
		t.Fatalf("le test suppose une compression franche, mesuré %.2f dB", a)
	}
	near(t, "même réduction aux deux niveaux", a, b, 0.1)
}

// Les gains se font en flottants : un gain d'entrée de +17 dB sur un signal fort n'écrête rien.
func TestApplyProfileAtLevelDoesNotClipInside(t *testing.T) {
	in := mtone(500, []float64{20000, 20000}, 44100, 20000)
	s := ProfileSettings{Compression: &CompressorSettings{Ratio: 1, MakeupDB: 0.0001}}
	out := lv(t, in, s, 1, MinLevelLUFS)
	for i := 0; i+1 < len(in); i += 2 {
		a := int16(uint16(in[i]) | uint16(in[i+1])<<8)
		b := int16(uint16(out[i]) | uint16(out[i+1])<<8)
		if d := int(a) - int(b); d < -2 || d > 2 {
			t.Fatalf("échantillon %d : %d devenu %d", i/2, a, b)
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
	s.LevelOffsetLU = -6 // la sortie monterait de 12 dB sans limiteur
	if p := maxAbsDB(lv(t, in, s, 1, -19)); p > -0.99 {
		t.Errorf("crête %.2f dBFS, plafond attendu −1", p)
	}
	s.Limiter = &LimiterSettings{CeilingDB: -6}
	if p := maxAbsDB(lv(t, in, s, 1, -19)); p > -5.99 {
		t.Errorf("crête %.2f dBFS, plafond du profil attendu −6", p)
	}
	rock := Rock.Settings()
	if !bytes.Equal(lv(t, in, rock, 1, -200), lv(t, in, rock, 1, MinLevelLUFS)) || !bytes.Equal(lv(t, in, rock, 1, -1), lv(t, in, rock, 1, MaxLevelLUFS)) {
		t.Error("le niveau doit être ramené dans ses bornes")
	}
}

func TestApplyProfileAtLevelStreams(t *testing.T) {
	in := mtone(440, []float64{9000, 4000}, 44100, 3000)
	s := RadioHits.Settings()
	if n := len(lv(t, in, s, 1, -15)); n != len(in) { // deux limiteurs à la suite : leurs deux retards sont vidés
		t.Errorf("longueur %d, attendu %d", n, len(in))
	}
	got, err := io.ReadAll(ApplyProfileAtLevel(iotest.OneByteReader(bytes.NewReader(in)), 44100, 2, s, 1, -15))
	if err != nil || !bytes.Equal(got, lv(t, in, s, 1, -15)) {
		t.Errorf("lecture octet par octet différente (%v)", err)
	}
	silence := make([]byte, 4000)
	if !bytes.Equal(lv(t, silence, s, 1, -15), silence) {
		t.Error("le silence doit rester exact")
	}
}

// Chaque profil qui a des effets a un écart mesuré.
func TestEveryProfileHasALevelOffset(t *testing.T) {
	for _, p := range Profiles() {
		if s := p.Settings(); s.active() && s.LevelOffsetLU == 0 {
			t.Errorf("%s : écart de niveau non mesuré", p)
		}
	}
}
