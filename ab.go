package audioprofile

import (
	"bytes"
	"math"
)

const (
	// abCrossfadeMs is the duration of the crossfade between two Alternate segments:
	// long enough to avoid a click (the two streams do not have the same phase), short enough
	// not to get in the way of the comparison.
	abCrossfadeMs = 15.0

	levelWindowMs  = 100.0 // level measurement window
	levelGateDBFS  = -60.0 // quieter windows (digital silence, end of a fade) do not count
	silenceLevelDB = -200.0
)

// matchLevels gives the level (in dB) of each of the two signals, by the same measurement: the
// integrated loudness in LUFS (see MeasureLoudness) when both have at least 400 ms of
// audible signal, otherwise the RMS level (rmsLevelDB), which also works on a very short excerpt.
// A silent signal gives silenceLevelDB.
func matchLevels(original, processed []byte, sampleRate, channels int) (lo, lp float64) {
	a, errA := MeasureLoudness(bytes.NewReader(original), sampleRate, channels)
	b, errB := MeasureLoudness(bytes.NewReader(processed), sampleRate, channels)
	if errA == nil && errB == nil && a.Valid && b.Valid {
		return a.IntegratedLUFS, b.IntegratedLUFS
	}
	return rmsLevelDB(original, sampleRate, channels), rmsLevelDB(processed, sampleRate, channels)
}

// rmsLevelDB is the RMS level (in dBFS) of the average of the 100 ms windows
// that exceed −60 dBFS.
func rmsLevelDB(pcm []byte, sampleRate, channels int) float64 {
	if sampleRate <= 0 || channels < 1 {
		return silenceLevelDB
	}
	win := int(levelWindowMs / 1000 * float64(sampleRate))
	if win < 1 {
		win = 1
	}
	step := channels * bytesPerSm
	frames := len(pcm) / step
	var sum float64
	var kept int
	for start := 0; start < frames; start += win {
		end := start + win
		if end > frames {
			end = frames
		}
		var e float64
		for i := start * channels; i < end*channels; i++ {
			v := float64(int16(uint16(pcm[2*i]) | uint16(pcm[2*i+1])<<8))
			e += v * v
		}
		n := (end - start) * channels
		if 10*math.Log10(e/float64(n)/(32768*32768)+1e-30) < levelGateDBFS {
			continue
		}
		sum += e
		kept += n
	}
	if kept == 0 {
		return silenceLevelDB
	}
	return 10 * math.Log10(sum/float64(kept)/(32768*32768))
}

// MatchGains returns the gains (in dB, <= 0) to apply to the original and to the processed signal
// so that they have the same loudness (integrated LUFS, K-weighting of ITU-R BS.1770, which follows
// what is heard better than the RMS level). The louder one is always attenuated and the other is never
// raised: no risk of clipping. Silent signals receive no
// gain. On an excerpt of less than 400 ms, which has no integrated loudness, the measurement falls back
// on the RMS level.
//
// Comparing two sounds at different levels is misleading: the louder one always seems
// "better". That is why the -ab command equalizes levels before alternating.
func MatchGains(original, processed []byte, sampleRate, channels int) (originalDB, processedDB float64) {
	lo, lp := matchLevels(original, processed, sampleRate, channels)
	if lo <= silenceLevelDB || lp <= silenceLevelDB {
		return 0, 0
	}
	if lo > lp {
		return lp - lo, 0
	}
	return 0, lo - lp
}

// ApplyGain returns a copy of the PCM signal (s16le) multiplied by gainDB, rounded and
// clipped to the 16-bit scale. A gain of 0 dB returns the signal unchanged.
func ApplyGain(pcm []byte, gainDB float64) []byte {
	out := make([]byte, len(pcm)-len(pcm)%bytesPerSm)
	if gainDB == 0 || math.IsNaN(gainDB) {
		copy(out, pcm)
		return out
	}
	g := math.Pow(10, gainDB/20)
	for i := 0; i+1 < len(out); i += 2 {
		v := float64(int16(uint16(pcm[i])|uint16(pcm[i+1])<<8)) * g
		v = math.Max(-32768, math.Min(32767, math.Round(v)))
		u := uint16(int16(v))
		out[i], out[i+1] = byte(u), byte(u>>8)
	}
	return out
}

// SegmentFrames returns the length, in frames, of the Alternate segments for segmentSeconds
// (at least 1), or 0 if sampleRate or segmentSeconds is invalid. It lets the caller
// know where the source changes fall, for example to announce them.
func SegmentFrames(sampleRate int, segmentSeconds float64) int {
	if sampleRate <= 0 || !(segmentSeconds > 0) || math.IsInf(segmentSeconds, 0) {
		return 0
	}
	seg := int(math.Round(segmentSeconds * float64(sampleRate)))
	if seg < 1 {
		seg = 1
	}
	return seg
}

// Alternate returns a PCM stream (s16le, interleaved) that alternates between a and b every
// segmentSeconds seconds, starting with a: a during the first segment, b during the
// second, etc. It is a true A/B: both streams are read at the same position, the music
// does not stop, only the source changes.
//
// Each change is a 15 ms linear crossfade (constant gain: a and b are the
// same music, a constant-power fade would add 3 dB), which avoids the click.
//
// The output has the length of the shorter of the two streams, rounded to a whole frame. It
// returns a as is if sampleRate <= 0, channels < 1 or segmentSeconds <= 0.
func Alternate(a, b []byte, sampleRate, channels int, segmentSeconds float64) []byte {
	step := channels * bytesPerSm
	if sampleRate <= 0 || channels < 1 || !(segmentSeconds > 0) || math.IsInf(segmentSeconds, 0) {
		return a
	}
	n := len(a)
	if len(b) < n {
		n = len(b)
	}
	frames := n / step
	seg := SegmentFrames(sampleRate, segmentSeconds)
	fade := int(math.Round(abCrossfadeMs / 1000 * float64(sampleRate)))
	if fade > seg {
		fade = seg // a fade does not spill over onto the next segment
	}
	out := make([]byte, frames*step)
	src := [2][]byte{a, b}
	half := fade / 2
	for i := 0; i < frames; i++ {
		// Crossfade centered on each segment boundary m*seg (m >= 1): from
		// m*seg - fade/2 (inclusive) to m*seg + fade - fade/2 (exclusive). The windows do not
		// overlap, since fade <= seg.
		cur, w := (i/seg)%2, 1.0 // current source and its weight
		if m := (i + half) / seg; m >= 1 && fade > 0 {
			if offset := i - m*seg; offset < fade-half {
				cur = m % 2
				w = (float64(offset+half) + 0.5) / float64(fade) // 0 → 1: from the old source to the new one
			}
		}
		for c := 0; c < channels; c++ {
			j := i*step + c*bytesPerSm
			x := float64(int16(uint16(src[cur][j]) | uint16(src[cur][j+1])<<8))
			if w != 1 {
				y := float64(int16(uint16(src[1-cur][j]) | uint16(src[1-cur][j+1])<<8))
				x = x*w + y*(1-w)
			}
			u := uint16(int16(math.Round(x)))
			out[j], out[j+1] = byte(u), byte(u>>8)
		}
	}
	return out
}
