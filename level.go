package audioprofile

import (
	"io"
	"math"
)

const (
	// ReferenceLUFS est la sonie à laquelle un profil travaille quand on donne le niveau de la source : celle à
	// laquelle les écarts de niveau des profils (ProfileSettings.LevelOffsetLU) ont été mesurés.
	ReferenceLUFS = -19.0

	// MinLevelLUFS et MaxLevelLUFS bornent le niveau de source accepté par ApplyProfileAtLevel.
	MinLevelLUFS = -36.0
	MaxLevelLUFS = -6.0

	levelCeilingDB = -1.0 // plafond du limiteur final
)

// profileLevelOffset donne, pour chaque profil, l'écart de sonie (sortie − entrée, en LU) mesuré à intensité 1 sur
// une source à ReferenceLUFS : moyenne sur cinq morceaux de musique.
var profileLevelOffset = [numProfiles]float64{
	Rock: -0.3, Pop: -2.0, Classical: -1.5, Jazz: 1.5, HipHop: -0.7, Electronic: -0.9, Acoustic: -1.6, Vocal: -3.5, Tube: -0.9,
	RadioHits: 5.4, RadioRock: 7.2, RadioUrban: 4.0, RadioClub: 8.2, RadioTalk: 3.2, RadioGold: 4.0, RadioNatural: 2.2,
}

// ApplyProfileAtLevel applique un profil à une source dont la sonie est connue, et rend le flux au même niveau :
// pour des fichiers tous normalisés à levelLUFS, la sortie reste proche de levelLUFS.
//
//	gain (ReferenceLUFS − levelLUFS) → profil → gain (levelLUFS − ReferenceLUFS − s.LevelOffsetLU) → limiteur
//
// Le premier gain fait travailler le profil de la même façon quel que soit le niveau de la source (mêmes seuils
// atteints, même compression). Le second est fixe : aucune variation de gain en cours de morceau, et rien à analyser
// à l'avance. La précision est donc celle de s.LevelOffsetLU, une moyenne : mesurée à 1,5 LU près
// sur cinq morceaux, qui sont aussi ceux de la mesure (jusqu'à 1,6 LU pour Vocal). Si vous modifiez un profil,
// remesurez son écart (voir Meter) et corrigez LevelOffsetLU. Le limiteur final plafonne les crêtes à −1 dBFS, ou
// au plafond du limiteur du profil s'il est plus bas.
//
// L'écart est mesuré à intensité 1 ; en dessous, il est réduit en proportion (approximation), au-delà il n'est
// pas augmenté.
//
// levelLUFS est ramené dans [MinLevelLUFS, MaxLevelLUFS]. NaN ou une valeur >= 0 signifie « niveau inconnu » :
// ApplyProfileSettings est alors appliqué tel quel, comme pour des réglages vides, une intensité nulle ou
// sampleRate <= 0.
func ApplyProfileAtLevel(src io.Reader, sampleRate, channels int, s ProfileSettings, intensity, levelLUFS float64) io.Reader {
	if math.IsNaN(levelLUFS) || levelLUFS >= 0 || sampleRate <= 0 || !s.active() || !(intensity > 0) {
		return ApplyProfileSettings(src, sampleRate, channels, s, intensity)
	}
	level := math.Max(MinLevelLUFS, math.Min(MaxLevelLUFS, levelLUFS))
	intensity = math.Min(MaxIntensity, intensity)
	offset := s.LevelOffsetLU
	if math.IsNaN(offset) {
		offset = 0
	}

	c := s.chain(float64(sampleRate), intensity)
	// le gain d'entrée est dans la chaîne, en nombres flottants : un gain positif n'écrête pas avant le profil
	c.bands = append(gainBands(ReferenceLUFS-level), c.bands...)
	ceiling := levelCeilingDB
	if s.Limiter != nil {
		ceiling = math.Min(ceiling, s.Limiter.CeilingDB)
	}
	out := level - ReferenceLUFS - offset*math.Min(intensity, 1)
	// la sortie du profil passe à la suite en flottants : rien n'est écrêté avant le gain de sortie
	c.then = &chain{bands: gainBands(out), limit: &LimiterSettings{CeilingDB: ceiling}}
	return newChainReader(src, sampleRate, channels, c)
}
