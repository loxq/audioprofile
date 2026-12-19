package audioprofile

import (
	"io"
	"math"
)

// TubeAmpSettings describes a simulated tube amplifier.
type TubeAmpSettings struct {
	DriveDB float64 // total gain pushed into the stages, shared among them (0 = no saturation)
	Stages  int     // cascaded tube stages, from 1 to 4; <= 0 → 2
	Bias    float64 // asymmetry β of the tubes, from 0 (symmetric) to 1; adds even harmonics, independent of the drive

	// Tone control, applied after the stages (in dB, + = boosted).
	BassDB   float64 // bass: shelf at 100 Hz
	MidDB    float64 // mids: bell at 650 Hz (Q = 0.8)
	TrebleDB float64 // treble: shelf at 4 kHz

	// Cabinet enables a simulation of a speaker cabinet: cut below
	// 80 Hz, resonance bump at 110 Hz, presence at 2.8 kHz, treble roll-off
	// around 5 kHz. On a full track, this gives a deliberately muffled,
	// "radio" sound: to be reserved for creative use (or a solo guitar).
	Cabinet bool

	OutputDB float64 // final output gain
}

const (
	defaultStages = 2

	toneBassHz   = 100.0
	toneMidHz    = 650.0
	toneMidQ     = 0.8
	toneTrebleHz = 4000.0

	cabHighPassHz = 80.0
	cabResonHz    = 110.0
	cabResonDB    = 3.0
	cabResonQ     = 1.2
	cabPresenceHz = 2800.0
	cabPresenceDB = 3.0
	cabPresenceQ  = 1.0
	cabLowPassHz  = 5000.0
)

// TubeAmp returns a PCM stream (s16le, interleaved) run through a simulated
// tube amplifier: cascaded asymmetric saturation stages, then a
// tone control and, optionally, a cabinet.
//
// Each stage uses the oversampled tube-type saturation described
// in the README (asymmetric tanh curve, ×4 oversampling, soft ceiling).
// Between two stages, the phase is inverted, as in a real preamp, and a
// coupling filter (30 Hz) removes the DC component that the asymmetry
// introduces. The total drive is shared equally among the stages.
//
// The filters placed after the stages (tone and cabinet) are followed by an automatic
// gain that brings their maximum response back to 0 dB, so as not to clip
// the output: a tone boost therefore lowers the rest by as much.
//
// A soft ceiling at the output (knee at 0.8) rounds the peaks that would still
// exceed full scale instead of hard-clipping them: a filter at 0 dB maximum
// can indeed phase-shift the harmonics of a saturated wave so as to add up
// their peaks (an overshoot of 1.36 times full scale was measured with the cabinet,
// +8 dB of bass and 18 dB of drive).
//
// No level compensation is made for the rest: the saturation lifts
// weak signals; adjust OutputDB as needed.
//
// No effect (stream returned as is) if sampleRate <= 0 or if all the settings
// are zero and Cabinet is false.
func TubeAmp(src io.Reader, sampleRate, channels int, s TubeAmpSettings) io.Reader {
	stages := s.Stages
	if stages <= 0 {
		stages = defaultStages
	}
	c := chain{
		sat:  &saturation{driveDB: s.DriveDB, bias: s.Bias, outputDB: s.OutputDB, stages: stages},
		post: tubeAmpPost(float64(sampleRate), s),
	}
	return newChainReader(src, sampleRate, channels, c)
}

// tubeAmpPost computes the filters placed after the stages: tone control,
// then cabinet, then automatic gain.
func tubeAmpPost(fs float64, s TubeAmpSettings) []coeffs {
	if fs <= 0 {
		return nil
	}
	post := designBands(fs, []Band{
		{Type: LowShelf, FreqHz: toneBassHz, GainDB: s.BassDB},
		{Type: Peaking, FreqHz: toneMidHz, GainDB: s.MidDB, Q: toneMidQ},
		{Type: HighShelf, FreqHz: toneTrebleHz, GainDB: s.TrebleDB},
	})
	if s.Cabinet {
		post = append(post, cabinetFilters(fs)...)
	}
	if len(post) == 0 {
		return nil
	}
	if peak := peakResponseDB(fs, post); peak > 0 {
		post = append(post, coeffs{b0: math.Pow(10, -peak/20)})
	}
	return post
}

// cabinetFilters returns the filters of a cabinet: high-pass, resonance,
// presence, then 4th-order low-pass. Filters whose frequency exceeds
// Nyquist are ignored.
func cabinetFilters(fs float64) []coeffs {
	var f []coeffs
	ok := func(hz float64) bool { return hz < fs/2 }
	if ok(cabHighPassHz) {
		f = append(f, highPass(fs, cabHighPassHz, defaultQ))
	}
	if ok(cabResonHz) {
		f = append(f, peaking(fs, cabResonHz, cabResonDB, cabResonQ))
	}
	if ok(cabPresenceHz) {
		f = append(f, peaking(fs, cabPresenceHz, cabPresenceDB, cabPresenceQ))
	}
	if ok(cabLowPassHz) {
		f = append(f, lowPass(fs, cabLowPassHz, 0.5412), lowPass(fs, cabLowPassHz, 1.3066)) // 4th-order Butterworth
	}
	return f
}
