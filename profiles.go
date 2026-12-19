package audioprofile

import (
	"io"
	"math"
	"math/cmplx"
	"strings"
)

// Profile is a predefined equalizer profile, suited to a musical genre.
type Profile int

const (
	Flat       Profile = iota // no correction
	Rock                      // smile: bass and treble raised, mids scooped
	Pop                       // vocals forward, moderate bass and brightness
	Classical                 // natural, slight boost of the extremes
	Jazz                      // warm, soft mids, airy treble
	HipHop                    // deep bass, detached vocals
	Electronic                // pronounced sub-bass and treble, scooped mids
	Acoustic                  // natural, presence of the strings and of the air
	Vocal                     // spoken / sung voice: intelligibility, reduced bass
	Tube                      // warmth of a tube amplifier on a full track

	// "Radio" profiles: full broadcast processing chain (equalization,
	// multiband compression, stereo widening, limiter at −1 dBFS). Their level is
	// brought back toward a common value (louder for a quiet track, quieter
	// for a very loud master): see profiles_radio.go.
	RadioHits    // current hits: loud, bright, wide
	RadioRock    // rock: aggressive mids, tight bass, light saturation
	RadioUrban   // hip-hop, R&B: deep bass, crisp treble
	RadioClub    // dance: powerful bass, hard limiting, very wide
	RadioTalk    // spoken voice: intelligibility, steady level, centered image
	RadioGold    // classics: warmth and presence, period character preserved
	RadioNatural // transparent broadcast: natural dynamics, light control
	numProfiles
)

var profileNames = [numProfiles]string{
	Flat: "flat", Rock: "rock", Pop: "pop", Classical: "classical", Jazz: "jazz",
	HipHop: "hiphop", Electronic: "electronic", Acoustic: "acoustic", Vocal: "vocal", Tube: "tube",
	RadioHits: "radio-hits", RadioRock: "radio-rock", RadioUrban: "radio-urban", RadioClub: "radio-club",
	RadioTalk: "radio-talk", RadioGold: "radio-gold", RadioNatural: "radio-natural",
}

// profileBands gives the curve of each profile at intensity 1. These values
// are reasonable starting points, not a standard: there is no
// official standard for these curves.
var profileBands = [numProfiles][]Band{
	Flat: nil,
	Rock: {
		{Type: LowShelf, FreqHz: 100, GainDB: 5},
		{Type: Peaking, FreqHz: 400, GainDB: -4, Q: 1},
		{Type: Peaking, FreqHz: 3000, GainDB: 4, Q: 1},
		{Type: HighShelf, FreqHz: 8000, GainDB: 3},
	},
	Pop: {
		{Type: LowShelf, FreqHz: 80, GainDB: 2},
		{Type: Peaking, FreqHz: 250, GainDB: -2, Q: 1},
		{Type: Peaking, FreqHz: 2500, GainDB: 3, Q: 1},
		{Type: HighShelf, FreqHz: 8000, GainDB: 2},
	},
	Classical: {
		{Type: LowShelf, FreqHz: 80, GainDB: 1.5},
		{Type: Peaking, FreqHz: 2000, GainDB: 1, Q: 0.7},
		{Type: HighShelf, FreqHz: 8000, GainDB: 2},
	},
	Jazz: {
		{Type: LowShelf, FreqHz: 120, GainDB: 3},
		{Type: Peaking, FreqHz: 800, GainDB: -1, Q: 1},
		{Type: Peaking, FreqHz: 3000, GainDB: 2, Q: 1},
		{Type: HighShelf, FreqHz: 10000, GainDB: 1.5},
	},
	HipHop: {
		{Type: LowShelf, FreqHz: 60, GainDB: 6},
		{Type: Peaking, FreqHz: 300, GainDB: -2, Q: 1},
		{Type: Peaking, FreqHz: 3000, GainDB: 2, Q: 1},
		{Type: HighShelf, FreqHz: 10000, GainDB: 2},
	},
	Electronic: {
		{Type: LowShelf, FreqHz: 60, GainDB: 5},
		{Type: Peaking, FreqHz: 500, GainDB: -3, Q: 1},
		{Type: Peaking, FreqHz: 4000, GainDB: 2, Q: 1},
		{Type: HighShelf, FreqHz: 9000, GainDB: 4},
	},
	Acoustic: {
		{Type: LowShelf, FreqHz: 100, GainDB: 2},
		{Type: Peaking, FreqHz: 3500, GainDB: 2.5, Q: 0.8},
		{Type: HighShelf, FreqHz: 9000, GainDB: 2.5},
	},
	Vocal: {
		{Type: LowShelf, FreqHz: 120, GainDB: -4},
		{Type: Peaking, FreqHz: 1500, GainDB: 2, Q: 0.8},
		{Type: Peaking, FreqHz: 3500, GainDB: 3, Q: 1},
	},
	Tube: {
		{Type: LowShelf, FreqHz: 100, GainDB: 2},
		{Type: Peaking, FreqHz: 3000, GainDB: 1, Q: 1},
		{Type: HighShelf, FreqHz: 9000, GainDB: -2},
	},
	RadioHits: {
		{Type: LowShelf, FreqHz: 100, GainDB: 2},
		{Type: Peaking, FreqHz: 3000, GainDB: 1.5, Q: 1},
		{Type: HighShelf, FreqHz: 9000, GainDB: 2.5},
	},
	RadioRock: {
		{Type: LowShelf, FreqHz: 80, GainDB: 2},
		{Type: Peaking, FreqHz: 400, GainDB: -2, Q: 1},
		{Type: Peaking, FreqHz: 2500, GainDB: 3, Q: 0.9},
		{Type: HighShelf, FreqHz: 8000, GainDB: 2},
	},
	RadioUrban: {
		{Type: LowShelf, FreqHz: 60, GainDB: 5},
		{Type: Peaking, FreqHz: 300, GainDB: -2, Q: 1},
		{Type: HighShelf, FreqHz: 10000, GainDB: 3},
	},
	RadioClub: {
		{Type: LowShelf, FreqHz: 60, GainDB: 4},
		{Type: Peaking, FreqHz: 500, GainDB: -2, Q: 1},
		{Type: HighShelf, FreqHz: 9000, GainDB: 3},
	},
	RadioTalk: {
		{Type: LowShelf, FreqHz: 120, GainDB: -4},
		{Type: Peaking, FreqHz: 1500, GainDB: 2, Q: 0.8},
		{Type: Peaking, FreqHz: 3500, GainDB: 3, Q: 1},
	},
	RadioGold: {
		{Type: LowShelf, FreqHz: 120, GainDB: 2},
		{Type: Peaking, FreqHz: 3000, GainDB: 1, Q: 1},
		{Type: HighShelf, FreqHz: 9000, GainDB: -1},
	},
	RadioNatural: nil,
}

// profileCompression gives, for the profiles that have one, the compressor
// applied right after the equalization, at intensity 1 (nil = none).
var profileCompression = [numProfiles]*CompressorSettings{
	Rock:       {ThresholdDB: -20, Ratio: 3, AttackMs: 10, ReleaseMs: 120, KneeDB: 6},
	Pop:        {ThresholdDB: -20, Ratio: 2.5, AttackMs: 15, ReleaseMs: 150, KneeDB: 6, MakeupDB: 2.5},
	HipHop:     {ThresholdDB: -20, Ratio: 3, AttackMs: 20, ReleaseMs: 100, KneeDB: 6, MakeupDB: 1.5},
	Electronic: {ThresholdDB: -20, Ratio: 4, AttackMs: 5, ReleaseMs: 80, KneeDB: 6, MakeupDB: 1.5},
	Vocal:      {ThresholdDB: -22, Ratio: 3, AttackMs: 5, ReleaseMs: 150, KneeDB: 6, MakeupDB: 3},
	Tube:       {ThresholdDB: -20, Ratio: 1.8, AttackMs: 15, ReleaseMs: 150, KneeDB: 6}, // slight sag

	// radio profiles: AGC, a very slow wideband compressor that levels the volume differences
	// from one track to the next before the per-band compression
	RadioHits:    {ThresholdDB: -22, Ratio: 1.5, AttackMs: 150, ReleaseMs: 1200, KneeDB: 6, MakeupDB: 7.5},
	RadioRock:    {ThresholdDB: -22, Ratio: 1.5, AttackMs: 150, ReleaseMs: 1200, KneeDB: 6, MakeupDB: 5},
	RadioUrban:   {ThresholdDB: -22, Ratio: 1.5, AttackMs: 150, ReleaseMs: 1200, KneeDB: 6, MakeupDB: 6},
	RadioClub:    {ThresholdDB: -22, Ratio: 1.6, AttackMs: 100, ReleaseMs: 800, KneeDB: 6, MakeupDB: 7},
	RadioTalk:    {ThresholdDB: -22, Ratio: 2, AttackMs: 100, ReleaseMs: 800, KneeDB: 6, MakeupDB: 7},
	RadioGold:    {ThresholdDB: -22, Ratio: 1.4, AttackMs: 200, ReleaseMs: 1500, KneeDB: 6, MakeupDB: 4},
	RadioNatural: {ThresholdDB: -22, Ratio: 1.3, AttackMs: 200, ReleaseMs: 1500, KneeDB: 6, MakeupDB: 3.5},
}

// profileSaturation gives, for the profiles that have one, the soft saturation and
// the output gain applied after the compressor, at intensity 1.
// driveDB: gain pushed into the saturation (the higher, the more pronounced the grain);
// outputDB: final output gain, to set the level after saturation.
var profileSaturation = [numProfiles]saturation{
	Rock:       {driveDB: 6, outputDB: -1},
	HipHop:     {driveDB: 3, outputDB: 0},
	Electronic: {driveDB: 3, outputDB: 0},
	Jazz:       {driveDB: 3, bias: 0.3, outputDB: 2},
	Tube:       {driveDB: 6, bias: 0.4, outputDB: 0},
	RadioRock:  {driveDB: 4, outputDB: -0.5},
	RadioClub:  {driveDB: 3},
	RadioGold:  {driveDB: 3, bias: 0.3},
}

// Profiles returns all available profiles.
func Profiles() []Profile {
	ps := make([]Profile, numProfiles)
	for i := range ps {
		ps[i] = Profile(i)
	}
	return ps
}

// String returns the profile name ("rock", "pop"...), or "unknown".
func (p Profile) String() string {
	if p < 0 || p >= numProfiles {
		return "unknown"
	}
	return profileNames[p]
}

// ParseProfile finds a profile by its name (case-insensitive).
func ParseProfile(name string) (Profile, bool) {
	name = strings.ToLower(strings.TrimSpace(name))
	for i, n := range profileNames {
		if n == name {
			return Profile(i), true
		}
	}
	return Flat, false
}

// Bands returns a copy of the profile's equalization bands at intensity 1 (nil
// for Flat, RadioNatural or an unknown profile). Useful to display them or to start
// from a profile to build your own with Equalizer. For a radio profile, this is
// only its equalization: multiband, widening and limiter are not in it.
func (p Profile) Bands() []Band {
	if p < 0 || p >= numProfiles {
		return nil
	}
	return append([]Band(nil), profileBands[p]...)
}

// MaxIntensity is the maximum intensity accepted by ApplyProfile.
const MaxIntensity = 3.0

// ApplyProfile applies a predefined profile to a PCM stream (s16le, interleaved).
//
// intensity scales the curve: 0 = no effect, 1 = full profile,
// above 1 = exaggerated profile (gains, compressor ratio and saturation
// drive multiplied accordingly). Values are clamped to
// [0, MaxIntensity]. Above 1, the level is no longer calibrated to that of
// the input and a very loud signal may clip.
//
// Some profiles (Rock) also add a compressor, then a soft saturation
// followed by an output gain: their dosage follows the intensity (0 = no effect).
//
// To avoid clipping, a negative global gain is added automatically:
// it brings back to 0 dB the frequency most boosted by the profile. The perceived
// volume therefore drops by as much; compensate for it downstream if needed.
//
// The radio profiles (RadioHits, RadioRock…) add multiband compression, stereo
// widening and a limiter at −1 dBFS. They have no automatic gain
// (the limiter guarantees their ceiling at any intensity) and their level converges toward a
// common value: louder for a quiet track, quieter for a very loud master.
// See profiles_radio.go. Their multiband is ignored if a
// crossover exceeds the Nyquist frequency (sampleRate < 12 kHz or so).
func ApplyProfile(src io.Reader, sampleRate, channels int, p Profile, intensity float64) io.Reader {
	return ApplyProfileSettings(src, sampleRate, channels, p.Settings(), intensity)
}

// peakResponseDB returns the maximum gain (in dB) of the filter chain,
// measured on a logarithmic grid from 20 Hz to almost Nyquist.
func peakResponseDB(fs float64, chain []coeffs) float64 {
	const points = 400
	lo, hi := 20.0, math.Min(20000, fs/2*0.99)
	if hi <= lo {
		return 0
	}
	peak := math.Inf(-1)
	for i := 0; i < points; i++ {
		f := lo * math.Pow(hi/lo, float64(i)/(points-1))
		z := cmplx.Rect(1, -2*math.Pi*f/fs) // z^-1
		h := complex(1, 0)
		for _, c := range chain {
			num := complex(c.b0, 0) + complex(c.b1, 0)*z + complex(c.b2, 0)*z*z
			den := 1 + complex(c.a1, 0)*z + complex(c.a2, 0)*z*z
			h *= num / den
		}
		peak = math.Max(peak, 20*math.Log10(cmplx.Abs(h)))
	}
	return peak
}
