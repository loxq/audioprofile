package audioprofile

import "io"

const (
	midCenterHz = 1000.0 // center frequency of the midrange bell
	midQ        = 0.7    // quality factor: wide bell (~2 octaves)
)

// MidBoost returns a PCM stream (s16le, interleaved) whose midrange
// frequencies are boosted or cut (bell / peaking filter
// centered at 1 kHz, ±15 dB).
//
// The parameters are the same as those of BassBoost:
// intensity goes from -1.0 (mids −15 dB) to +1.0 (mids +15 dB), 0.0 = no effect.
func MidBoost(src io.Reader, sampleRate, channels int, intensity float64) io.Reader {
	return singleBand(src, sampleRate, channels, intensity, Band{Type: Peaking, FreqHz: midCenterHz, Q: midQ})
}
