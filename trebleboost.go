package audioprofile

import "io"

const trebleCutoffHz = 4000.0 // cutoff frequency of the treble shelf

// TrebleBoost returns a PCM stream (s16le, interleaved) whose treble is
// boosted or cut (high-shelf filter at 4 kHz, ±15 dB).
//
// The parameters are the same as those of BassBoost:
// intensity goes from -1.0 (treble −15 dB) to +1.0 (treble +15 dB), 0.0 = no effect.
// If the cutoff frequency is above the Nyquist frequency
// (sampleRate < 8000 Hz), the stream is returned as is.
func TrebleBoost(src io.Reader, sampleRate, channels int, intensity float64) io.Reader {
	return singleBand(src, sampleRate, channels, intensity, Band{Type: HighShelf, FreqHz: trebleCutoffHz})
}
