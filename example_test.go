package audioprofile_test

import (
	"bytes"
	"fmt"
	"io"
	"math"

	"github.com/loxq/audioprofile"
)

// The examples work on synthetic signals: tone(freq, amp, seconds, channels) is a sine wave
// of amplitude amp (out of 32767) at 44.1 kHz. In a real program, src is your application's PCM stream.

func Example() {
	src := bytes.NewReader(tone(1000, 30000, 1, 2)) // peak at −0.8 dBFS

	// Each block wraps the previous one: nothing is computed until r is read.
	var r io.Reader = src
	r = audioprofile.HighPassFilter(r, 44100, 2, 80, 2) // cuts below 80 Hz
	r = audioprofile.Compressor(r, 44100, 2, audioprofile.CompressorSettings{ThresholdDB: -18, Ratio: 3, AttackMs: 10, ReleaseMs: 120, KneeDB: 6})
	r = audioprofile.Limiter(r, 44100, 2, audioprofile.LimiterSettings{CeilingDB: -3}) // peaks under −3 dBFS

	out, _ := io.ReadAll(r)
	fmt.Println(len(out), "bytes out")
	fmt.Println("peaks under -3 dBFS:", peak(out) <= ceiling(-3))
	// Output:
	// 176400 bytes out
	// peaks under -3 dBFS: true
}

func ExampleApplyProfile() {
	in := tone(60, 8000, 1, 2)

	// the Rock profile at 80% of its intensity (0 = no effect, 1 = full, up to 3 to exaggerate it)
	out, _ := io.ReadAll(audioprofile.ApplyProfile(bytes.NewReader(in), 44100, 2, audioprofile.Rock, 0.8))

	fmt.Println("same length:", len(out) == len(in))
	fmt.Println("signal modified:", !bytes.Equal(out, in))
	// Output:
	// same length: true
	// signal modified: true
}

func ExampleParseProfile() {
	p, ok := audioprofile.ParseProfile("Rock") // case is ignored
	fmt.Println(p, ok)

	_, ok = audioprofile.ParseProfile("metal")
	fmt.Println(ok)

	for _, p := range audioprofile.Profiles()[:3] {
		fmt.Println(p)
	}
	// Output:
	// rock true
	// false
	// flat
	// rock
	// pop
}

func ExampleProfile_Settings() {
	// the full settings of a profile, as a copy: modify them at will
	s := audioprofile.Rock.Settings()
	fmt.Println(len(s.Bands), "bands, compressor:", s.Compression != nil)

	s.Compression = nil                                      // without the compressor
	s.Bands[0].GainDB = 8                                    // and louder bass
	s.Limiter = &audioprofile.LimiterSettings{CeilingDB: -1} // with a limiter

	r := audioprofile.ApplyProfileSettings(bytes.NewReader(tone(60, 8000, 1, 2)), 44100, 2, s, 1)
	out, _ := io.ReadAll(r)
	fmt.Println(len(out), "bytes")
	// Output:
	// 4 bands, compressor: true
	// 176400 bytes
}

func ExampleEqualizer() {
	// a +6 dB bell at 1 kHz: the requested gain is reached exactly at the center frequency
	bands := []audioprofile.Band{{Type: audioprofile.Peaking, FreqHz: 1000, GainDB: 6, Q: 1}}

	in := tone(1000, 8000, 1, 1)
	out, _ := io.ReadAll(audioprofile.Equalizer(bytes.NewReader(in), 44100, 1, bands))
	fmt.Printf("%+.0f dB at 1 kHz\n", levelDB(out, 1)-levelDB(in, 1))
	// Output: +6 dB at 1 kHz
}

func ExampleHighPassFilter() {
	// 2nd-order Butterworth at 1 kHz: 12 dB per octave, hence −24 dB two octaves lower
	in := tone(250, 8000, 1, 1)
	out, _ := io.ReadAll(audioprofile.HighPassFilter(bytes.NewReader(in), 44100, 1, 1000, 2))
	fmt.Printf("%.0f dB at 250 Hz\n", levelDB(out, 1)-levelDB(in, 1))
	// Output: -24 dB at 250 Hz
}

func ExampleCompressor() {
	in := tone(1000, 16000, 1, 1)
	out, _ := io.ReadAll(audioprofile.Compressor(bytes.NewReader(in), 44100, 1, audioprofile.CompressorSettings{
		ThresholdDB: -20, // above this level, the signal is reduced
		Ratio:       4,   // 4:1
		AttackMs:    1,
		ReleaseMs:   50,
	}))
	fmt.Printf("reduction: %.0f dB\n", levelDB(in, 1)-levelDB(out, 1))
	// Output: reduction: 10 dB
}

func ExampleLimiter() {
	in := tone(1000, 30000, 1, 2) // peak at −0.8 dBFS
	out, _ := io.ReadAll(audioprofile.Limiter(bytes.NewReader(in), 44100, 2, audioprofile.LimiterSettings{CeilingDB: -3}))

	// no peak above the ceiling, and the output is realigned with the input (same length)
	fmt.Println(peak(out) <= ceiling(-3), len(out) == len(in))
	// Output: true true
}

func ExampleTubeAmp() {
	// the "crunch" preset, made for a full track: the level stays close to the input
	in := tone(200, 8000, 1, 1)
	s := audioprofile.AmpCrunch.Settings().Scaled(1.5) // 1.5 = more pronounced
	out, _ := io.ReadAll(audioprofile.TubeAmp(bytes.NewReader(in), 44100, 1, s))

	fmt.Println("saturated signal:", !bytes.Equal(out, in))
	fmt.Println("level within 1 dB:", math.Abs(levelDB(out, 1)-levelDB(in, 1)) < 1)
	// Output:
	// saturated signal: true
	// level within 1 dB: true
}

func ExampleDelay() {
	// an impulse of amplitude 20000 in a stereo stream
	in := make([]byte, 2*44100*4)
	in[0], in[1] = 0x20, 0x4e

	out, _ := io.ReadAll(audioprofile.Delay(bytes.NewReader(in), 44100, 2, audioprofile.DelaySettings{
		TimeMs: 100, Feedback: 0.5, Mix: 0.5,
	}))

	// the dry signal, then an echo every 100 ms (4410 frames), half as loud each time
	fmt.Println(frame(out, 0), frame(out, 4410), frame(out, 8820))
	// Output: 20000 10000 5000
}

func ExampleMeasureLoudness() {
	// a 10 s stereo sine, peak at −20 dBFS
	l, err := audioprofile.MeasureLoudness(bytes.NewReader(tone(1000, 3277, 10, 2)), 44100, 2)
	fmt.Printf("%.1f LUFS, valid: %v, error: %v\n", l.IntegratedLUFS, l.Valid, err)
	// Output: -20.0 LUFS, valid: true, error: <nil>
}

func ExampleNormalizeLoudness() {
	in := tone(1000, 3277, 10, 2) // −20 LUFS

	// −23 LUFS (EBU R128 broadcast), peaks under −1 dBFS
	out, res, err := audioprofile.NormalizeLoudness(in, 44100, 2, audioprofile.NormalizeOptions{TargetLUFS: -23, CeilingDB: -1})
	fmt.Printf("before %.1f LUFS, after %.1f LUFS, gain %.1f dB, reached: %v, error: %v\n",
		res.Before.IntegratedLUFS, res.After.IntegratedLUFS, res.GainDB, res.Reached, err)
	fmt.Println(len(out) == len(in))
	// Output:
	// before -20.0 LUFS, after -23.0 LUFS, gain -3.0 dB, reached: true, error: <nil>
	// true
}

func ExampleMatchGains() {
	original := tone(1000, 8000, 3, 1)
	louder, _ := io.ReadAll(audioprofile.Equalizer(bytes.NewReader(original), 44100, 1,
		[]audioprofile.Band{{Type: audioprofile.Gain, GainDB: 6}})) // a processing that raises the level by 6 dB

	// to compare at equal loudness, we lower the louder one: nothing is ever raised
	origDB, procDB := audioprofile.MatchGains(original, louder, 44100, 1)
	fmt.Printf("original %.1f dB, processed %.1f dB\n", origDB, procDB)

	// a true A/B: both sources alternating every second, without interrupting the music
	ab := audioprofile.Alternate(audioprofile.ApplyGain(original, origDB), audioprofile.ApplyGain(louder, procDB), 44100, 1, 1)
	fmt.Println(len(ab) == len(original))
	// Output:
	// original 0.0 dB, processed -6.0 dB
	// true
}

func ExampleNewSwitcher() {
	// the chain: a plain gain
	gain := func(db float64) func(io.Reader) io.Reader {
		return func(r io.Reader) io.Reader {
			return audioprofile.Equalizer(r, 44100, 1, []audioprofile.Band{{Type: audioprofile.Gain, GainDB: db}})
		}
	}
	in := tone(440, 8000, 4, 1)
	sw := audioprofile.NewSwitcher(bytes.NewReader(in), 44100, 1, gain(-12))

	// we read two seconds, then change the chain: the rest comes out with the new setting, without a click
	head := make([]byte, 2*44100*2)
	io.ReadFull(sw, head)
	sw.Swap(gain(-3)) // safe from any goroutine
	rest, _ := io.ReadAll(sw)
	out := append(head, rest...)

	fmt.Printf("%.0f dB before, %.0f dB after, %d bytes\n",
		levelDB(out[:2*44100], 1)-levelDB(in[:2*44100], 1),     // the first second
		levelDB(out[3*2*44100:], 1)-levelDB(in[3*2*44100:], 1), // the last
		len(out))
	// Output: -12 dB before, -3 dB after, 352800 bytes
}

func ExampleMeter() {
	// one Meter for the stream before the chain, another for the stream after: the gap shows what the chain does
	in, out := audioprofile.NewMeter(44100, 2), audioprofile.NewMeter(44100, 2)
	src := bytes.NewReader(tone(1000, 16384, 4, 2)) // a sine at −6 dBFS, four seconds

	gain := []audioprofile.Band{{Type: audioprofile.Gain, GainDB: -6}}
	chain := audioprofile.Equalizer(in.Wrap(src), 44100, 2, gain) // Wrap returns the stream as is, measuring it on the way
	io.Copy(io.Discard, out.Wrap(chain))

	a, b := in.Snapshot(), out.Snapshot() // readable from any goroutine, without disturbing the stream
	fmt.Printf("peak: %.0f dBFS in, %.0f dBFS out\n", a.PeakDBFS[0], b.PeakDBFS[0])
	fmt.Printf("short-term loudness: %.0f LUFS, then %.0f LUFS (valid: %v)\n", a.ShortTermLUFS, b.ShortTermLUFS, b.ShortTermValid)
	freqs := in.SpectrumFreqs() // the center frequency of each spectrum band
	fmt.Printf("%d bands, from %.0f Hz to %.0f Hz\n", len(a.SpectrumDBFS), freqs[0], freqs[len(freqs)-1])
	// Output:
	// peak: -6 dBFS in, -12 dBFS out
	// short-term loudness: -6 LUFS, then -12 LUFS (valid: true)
	// 64 bands, from 21 Hz to 18949 Hz
}

func ExampleBandsResponse() {
	// the equalizer curve, to draw over an analyzer: the gain at each frequency
	bands := []audioprofile.Band{{Type: audioprofile.Peaking, FreqHz: 1000, GainDB: 6, Q: 1}}
	r := audioprofile.BandsResponse(44100, bands, []float64{100, 1000, 10000})
	fmt.Printf("%.1f dB at 1 kHz, %.1f dB at 100 Hz\n", r[1], r[0])
	// Output: 6.0 dB at 1 kHz, 0.1 dB at 100 Hz
}

func ExampleApplyProfileToTarget() {
	// a stream 3 LU under the wanted loudness, no profile (flat): the output is steered to −23 LUFS
	in := tone(1000, 1642, 90, 2) // −26 LUFS
	out, _ := io.ReadAll(audioprofile.ApplyProfileToTarget(bytes.NewReader(in), 44100, 2, audioprofile.ProfileSettings{}, 1, 0,
		audioprofile.LevelTarget{LUFS: -23}))

	last10s := out[len(out)-10*44100*2*2:] // 10 s of stereo s16le
	l, _ := audioprofile.MeasureLoudness(bytes.NewReader(last10s), 44100, 2)
	fmt.Println("same length:", len(out) == len(in))
	fmt.Println("within 0.5 LU of the target:", math.Abs(l.IntegratedLUFS-(-23)) < 0.5)
	// Output:
	// same length: true
	// within 0.5 LU of the target: true
}

func ExampleApplyProfileAtLevel() {
	// files all normalized to −15 LUFS: we say so, and the output stays close to that level
	in := tone(1000, 8000, 2, 2)
	s := audioprofile.RadioHits.Settings()
	out, _ := io.ReadAll(audioprofile.ApplyProfileAtLevel(bytes.NewReader(in), 44100, 2, s, 1, -15))

	fmt.Printf("compensated offset: %.1f LU\n", s.LevelOffsetLU)
	fmt.Println("same length:", len(out) == len(in))
	// Output:
	// compensated offset: 5.4 LU
	// same length: true
}
