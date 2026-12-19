package audioprofile_test

import "math"

// tone returns a PCM s16le sine wave of the given duration, at 44.1 kHz, identical on each channel.
func tone(freq, amp, seconds float64, channels int) []byte {
	frames := int(seconds * 44100)
	b := make([]byte, 0, frames*channels*2)
	for i := 0; i < frames; i++ {
		v := int16(math.Round(amp * math.Sin(2*math.Pi*freq*float64(i)/44100)))
		for c := 0; c < channels; c++ {
			b = append(b, byte(uint16(v)), byte(uint16(v)>>8))
		}
	}
	return b
}

// sample reads sample i of a PCM s16le stream.
func sample(pcm []byte, i int) float64 {
	return float64(int16(uint16(pcm[2*i]) | uint16(pcm[2*i+1])<<8))
}

// frame reads the value of the first channel at frame i of a stereo stream.
func frame(pcm []byte, i int) float64 { return sample(pcm, 2*i) }

// peak returns the largest absolute sample value.
func peak(pcm []byte) float64 {
	m := 0.0
	for i := 0; i < len(pcm)/2; i++ {
		m = math.Max(m, math.Abs(sample(pcm, i)))
	}
	return m
}

// levelDB returns the RMS level (dBFS) of the second half of a stream (the transient is let through).
// channels is the number of channels in the stream.
func levelDB(pcm []byte, channels int) float64 {
	n := len(pcm) / 2
	var sum float64
	count := 0
	for i := n / 2; i < n; i++ {
		v := sample(pcm, i)
		sum += v * v
		count++
	}
	return 10 * math.Log10(sum/float64(count)/32768/32768)
}

// ceiling returns the sample value that a ceiling in dBFS must not exceed: samples are
// integers, the signal is rounded, hence the half-value tolerance.
func ceiling(dB float64) float64 { return 32768*math.Pow(10, dB/20) + 0.5 }
