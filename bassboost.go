package audioprofile

import "io"

const (
	cutoffHz  = 120.0 // cutoff frequency of the bass shelf
	maxGainDB = 15.0  // gain at |intensity| = 1 for BassBoost, MidBoost, TrebleBoost
)

// BassBoost returns a PCM stream (s16le, interleaved) whose bass is
// boosted (low shelf at 120 Hz). Processing happens on the fly,
// without loading everything into memory.
//
//   - src        : input PCM stream (16-bit signed little-endian)
//   - sampleRate : sample rate in Hz (e.g. 44100)
//   - channels   : number of channels (1 = mono, 2 = stereo...)
//   - intensity  : effect intensity from -1.0 (bass cut by 15 dB)
//     to +1.0 (bass boosted by 15 dB), 0.0 = no effect.
//     Values outside this interval are clamped to [-1, 1].
func BassBoost(src io.Reader, sampleRate, channels int, intensity float64) io.Reader {
	return singleBand(src, sampleRate, channels, intensity, Band{Type: LowShelf, FreqHz: cutoffHz})
}
