package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"math"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/loxq/audioprofile"
)

func pcm(freq float64, n, channels int) []byte {
	buf := new(bytes.Buffer)
	for i := 0; i < n; i++ {
		v := int16(8000 * math.Sin(2*math.Pi*freq*float64(i)/44100))
		for c := 0; c < channels; c++ {
			binary.Write(buf, binary.LittleEndian, v)
		}
	}
	return buf.Bytes()
}

func runCLI(t *testing.T, in []byte, args ...string) (out, errOut string, err error) {
	t.Helper()
	var so, se bytes.Buffer
	err = run(args, bytes.NewReader(in), &so, &se)
	return so.String(), se.String(), err
}

func TestList(t *testing.T) {
	out, _, err := runCLI(t, nil, "-list")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"flat", "rock", "pop", "classical", "jazz", "hiphop", "electronic", "acoustic", "vocal", "tube",
		"radio-hits", "radio-rock", "radio-urban", "radio-club", "radio-talk", "radio-gold", "radio-natural"} {
		if !strings.Contains(out, want+"\n") {
			t.Errorf("-list: %q missing from %q", want, out)
		}
	}
}

func TestProcessesStream(t *testing.T) {
	in := pcm(60, 5000, 2)
	out, _, err := runCLI(t, in, "-profile", "rock")
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != len(in) {
		t.Fatalf("length %d, want %d", len(out), len(in))
	}
	if out == string(in) {
		t.Error("rock must modify the signal")
	}
}

// A radio profile goes through the CLI: same length (the limiter delay is made up),
// modified signal, peaks under the -1 dBFS ceiling, and intensity 0 without effect.
func TestRadioProfileThroughCLI(t *testing.T) {
	in := pcm(1000, 20000, 2) // 8000 amplitude: well below the ceiling
	out, _, err := runCLI(t, in, "-profile", "radio-hits")
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != len(in) {
		t.Fatalf("length %d, want %d", len(out), len(in))
	}
	if out == string(in) {
		t.Error("radio-hits must modify the signal")
	}
	hot := pcm(1000, 20000, 2)
	for i := 0; i+1 < len(hot); i += 2 { // same signal, but at full scale
		v := int16(uint16(hot[i]) | uint16(hot[i+1])<<8)
		v = int16(int(v) * 4)
		hot[i], hot[i+1] = byte(uint16(v)), byte(uint16(v)>>8)
	}
	hout, _, err := runCLI(t, hot, "-profile", "radio-club", "-intensity", "3")
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i+1 < len(hout); i += 2 {
		v := int(int16(uint16(hout[i]) | uint16(hout[i+1])<<8))
		if v > 29205 || v < -29205 { // -1 dBFS ceiling = 29204.5: 29205 after rounding
			t.Fatalf("sample %d at frame %d: above the -1 dBFS ceiling", v, i/4)
		}
	}
	same, _, err := runCLI(t, in, "-profile", "radio-hits", "-intensity", "0")
	if err != nil || same != string(in) {
		t.Errorf("intensity 0: the signal must stay intact (err=%v)", err)
	}
}

func TestFlatAndZeroIntensityAreIdentity(t *testing.T) {
	in := pcm(200, 3000, 2)
	for _, args := range [][]string{
		{"-profile", "flat"},
		{"-profile", "rock", "-intensity", "0"},
		{"-profile", "ROCK", "-intensity", "0"}, // case ignored
	} {
		out, _, err := runCLI(t, in, args...)
		if err != nil || out != string(in) {
			t.Errorf("%v: signal must stay intact (err=%v)", args, err)
		}
	}
}

func TestMonoRateAndChannels(t *testing.T) {
	in := pcm(100, 4000, 1)
	out, _, err := runCLI(t, in, "-profile", "pop", "-rate", "48000", "-channels", "1")
	if err != nil || len(out) != len(in) {
		t.Fatalf("err=%v len=%d/%d", err, len(out), len(in))
	}
}

func TestErrors(t *testing.T) {
	for name, tc := range map[string]struct {
		args []string
		want string
	}{
		"missing profile":  {[]string{}, "-profile or -amp is required"},
		"unknown profile":  {[]string{"-profile", "disco"}, "unknown profile"},
		"invalid rate":     {[]string{"-profile", "rock", "-rate", "0"}, "-rate"},
		"invalid channels": {[]string{"-profile", "rock", "-channels", "0"}, "-channels"},
		"intensity > max":  {[]string{"-profile", "rock", "-intensity", "3.5"}, "-intensity"},
		"intensity < 0":    {[]string{"-profile", "rock", "-intensity", "-0.5"}, "-intensity"},
		"extra argument":   {[]string{"-profile", "rock", "file.raw"}, "unexpected argument"},
		"unknown option":   {[]string{"-profile", "rock", "-nope"}, "nope"},
	} {
		_, errOut, err := runCLI(t, pcm(100, 100, 2), tc.args...)
		if err == nil {
			t.Errorf("%s: error wanted", name)
			continue
		}
		if !strings.Contains(err.Error()+errOut, tc.want) {
			t.Errorf("%s: %q / %q does not contain %q", name, err, errOut, tc.want)
		}
	}
}

func TestEmptyInput(t *testing.T) {
	out, _, err := runCLI(t, nil, "-profile", "rock")
	if err != nil || out != "" {
		t.Errorf("empty input: empty output wanted (err=%v, %d bytes)", err, len(out))
	}
}

func TestIntensityAboveOne(t *testing.T) {
	in := pcm(60, 5000, 2)
	one, _, err1 := runCLI(t, in, "-profile", "rock", "-intensity", "1")
	two, _, err2 := runCLI(t, in, "-profile", "rock", "-intensity", "2")
	max, _, err3 := runCLI(t, in, "-profile", "rock", "-intensity", "3")
	if err1 != nil || err2 != nil || err3 != nil {
		t.Fatalf("erreurs: %v %v %v", err1, err2, err3)
	}
	if one == two || two == max {
		t.Error("a stronger intensity must give a different result")
	}
	if len(two) != len(in) {
		t.Errorf("length %d, want %d", len(two), len(in))
	}
}

func TestListAmps(t *testing.T) {
	out, _, err := runCLI(t, nil, "-list-amps")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"clean", "crunch", "lead"} {
		if !strings.Contains(out, want+"\n") {
			t.Errorf("-list-amps: %q missing from %q", want, out)
		}
	}
}

func TestTubeProfileListed(t *testing.T) {
	out, _, _ := runCLI(t, nil, "-list")
	if !strings.Contains(out, "tube\n") {
		t.Errorf("-list must contain the tube profile: %q", out)
	}
	if _, _, err := runCLI(t, pcm(100, 100, 2), "-profile", "tube"); err != nil {
		t.Errorf("-profile tube: %v", err)
	}
}

func TestAmpPresets(t *testing.T) {
	in := pcm(100, 5000, 2)
	outs := map[string]string{}
	for _, name := range []string{"clean", "crunch", "lead"} {
		out, _, err := runCLI(t, in, "-amp", name)
		if err != nil || len(out) != len(in) {
			t.Fatalf("-amp %s: err=%v len=%d/%d", name, err, len(out), len(in))
		}
		if out == string(in) {
			t.Errorf("-amp %s must modify the signal", name)
		}
		outs[name] = out
	}
	if outs["clean"] == outs["crunch"] || outs["crunch"] == outs["lead"] {
		t.Error("the presets must give different sounds")
	}
	// case ignored, zero intensity = intact signal
	if out, _, err := runCLI(t, in, "-amp", "CRUNCH", "-intensity", "0"); err != nil || out != string(in) {
		t.Errorf("-amp with intensity 0: intact signal wanted (err=%v)", err)
	}
	// exaggerated intensity accepted, different from 1
	one, _, _ := runCLI(t, in, "-amp", "crunch", "-intensity", "1")
	two, _, err := runCLI(t, in, "-amp", "crunch", "-intensity", "2")
	if err != nil || one == two {
		t.Errorf("-intensity 2 must give a different result (err=%v)", err)
	}
}

func TestAmpCabinet(t *testing.T) {
	in := pcm(3000, 5000, 2) // 3 kHz: the cabinet acts
	plain, _, _ := runCLI(t, in, "-amp", "clean")
	cab, _, err := runCLI(t, in, "-amp", "clean", "-cabinet")
	if err != nil || len(cab) != len(in) {
		t.Fatalf("err=%v len=%d/%d", err, len(cab), len(in))
	}
	if plain == cab {
		t.Error("-cabinet must change the sound")
	}
}

func TestAmpErrors(t *testing.T) {
	for name, tc := range map[string]struct {
		args []string
		want string
	}{
		"unknown amp":         {[]string{"-amp", "fuzz"}, "unknown amp"},
		"profile and amp":     {[]string{"-profile", "rock", "-amp", "lead"}, "mutually exclusive"},
		"cabinet without amp": {[]string{"-profile", "rock", "-cabinet"}, "-cabinet"},
		"amp intensity":       {[]string{"-amp", "lead", "-intensity", "9"}, "-intensity"},
	} {
		_, errOut, err := runCLI(t, pcm(100, 100, 2), tc.args...)
		if err == nil || !strings.Contains(err.Error()+errOut, tc.want) {
			t.Errorf("%s: %v / %q does not contain %q", name, err, errOut, tc.want)
		}
	}
}

func samplesOf(s string) []int16 {
	out := make([]int16, len(s)/2)
	for i := range out {
		out[i] = int16(uint16(s[2*i]) | uint16(s[2*i+1])<<8)
	}
	return out
}

// With a profile without effect (flat, or intensity 0), -ab returns the signal bit for bit: the gain
// is 0 dB and the crossfade of two identical streams changes nothing.
func TestABWithNoEffectIsBitExact(t *testing.T) {
	in := pcm(300, 30000, 2)
	for _, args := range [][]string{
		{"-ab", "-profile", "flat", "-ab-seconds", "0.1"},
		{"-ab", "-profile", "rock", "-intensity", "0", "-ab-seconds", "0.1"},
	} {
		out, errOut, err := runCLI(t, in, args...)
		if err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		if out != string(in) {
			t.Errorf("%v: the signal must stay intact", args)
		}
		if !strings.Contains(errOut, "A = original") || !strings.Contains(errOut, "no gain") {
			t.Errorf("%v: A/B convention or gain missing from %q", args, errOut)
		}
	}
}

// With a real profile: same length, first segment = original up to the gain, second
// segment different, and the convention (A = original, which side is attenuated) is announced.
func TestABAlternatesAndReports(t *testing.T) {
	in := pcm(60, 44100, 2) // 1 s
	out, errOut, err := runCLI(t, in, "-ab", "-profile", "rock", "-ab-seconds", "0.25")
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != len(in) {
		t.Fatalf("length %d, want %d", len(out), len(in))
	}
	for _, want := range []string{"A = original", "B = processed (rock)", "0.25 s segments", "gain of"} {
		if !strings.Contains(errOut, want) {
			t.Errorf("%q missing from %q", want, errOut)
		}
	}
	a, o := samplesOf(string(in)), samplesOf(out)
	// output/input ratio in the first segment (outside the fade): constant
	ratio := func(from, to int) (lo, hi float64) {
		lo, hi = math.Inf(1), math.Inf(-1)
		for i := from; i < to; i += 2 { // left channel
			if a[i] > 4000 || a[i] < -4000 {
				r := float64(o[i]) / float64(a[i])
				lo, hi = math.Min(lo, r), math.Max(hi, r)
			}
		}
		return
	}
	l1, h1 := ratio(0, 2*(11025-400))
	if h1-l1 > 0.02 {
		t.Errorf("first segment: the output/input ratio varies from %.3f to %.3f, want constant (original up to the gain)", l1, h1)
	}
	// the second segment is the processed signal: it departs from the original at the same gain
	c1 := (l1 + h1) / 2
	worst := 0.0
	for i := 2 * (11025 + 400); i < 2*(22050-400); i += 2 {
		worst = math.Max(worst, math.Abs(float64(o[i])-c1*float64(a[i])))
	}
	if worst < 400 { // 5% of the amplitude (8000)
		t.Errorf("the second segment must be the processed signal (maximum deviation %.0f)", worst)
	}
}

func TestABFlagErrors(t *testing.T) {
	in := pcm(200, 1000, 2)
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"-profile", "rock", "-ab-seconds", "2"}, "-ab-seconds is only used with -ab"},
		{[]string{"-profile", "rock", "-ab", "-ab-seconds", "0"}, "-ab-seconds must be > 0"},
		{[]string{"-profile", "rock", "-ab", "-ab-seconds", "-3"}, "-ab-seconds must be > 0"},
		{[]string{"-profile", "rock", "-ab", "-ab-seconds", "NaN"}, "-ab-seconds must be > 0"},
		{[]string{"-profile", "rock", "-ab", "-ab-seconds", "+Inf"}, "-ab-seconds must be > 0"},
	} {
		_, _, err := runCLI(t, in, tc.args...)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%v: error %v, want %q", tc.args, err, tc.want)
		}
	}
}

// -ab also works with an amp, and on mono.
func TestABWithAmpAndMono(t *testing.T) {
	in := pcm(200, 20000, 1)
	out, errOut, err := runCLI(t, in, "-ab", "-amp", "lead", "-channels", "1", "-ab-seconds", "0.1")
	if err != nil || len(out) != len(in) {
		t.Fatalf("err=%v length %d/%d", err, len(out), len(in))
	}
	if !strings.Contains(errOut, "amp lead") {
		t.Errorf("the amp must be named in %q", errOut)
	}
}

// -loudness does not alter the output, and prints the loudness of the original and the processed signal: a 1 kHz
// sine of amplitude 8000 (−12.3 dBFS) on both channels measures −12.25 LUFS.
func TestLoudnessReport(t *testing.T) {
	in := pcm(1000, 44100, 2)
	plain, _, err := runCLI(t, in, "-profile", "rock")
	if err != nil {
		t.Fatal(err)
	}
	out, errOut, err := runCLI(t, in, "-profile", "rock", "-loudness")
	if err != nil || out != plain {
		t.Fatalf("-loudness must not change the output (err=%v)", err)
	}
	flat, errFlat, err := runCLI(t, in, "-profile", "flat", "-loudness")
	if err != nil || flat != string(in) {
		t.Fatalf("flat: output differs from the input (err=%v)", err)
	}
	for _, want := range []string{"Loudness (EBU R128)", "original", "processed", "integrated (LUFS)", "range (LU)", "sample peak (dBFS)"} {
		if !strings.Contains(errOut, want) {
			t.Errorf("%q missing from %q", want, errOut)
		}
	}
	// flat: the original and the processed signal have exactly the same loudness
	for _, line := range strings.Split(errFlat, "\n") {
		if strings.Contains(line, "integrated (LUFS)") {
			f := strings.Fields(line)
			v, err := strconv.ParseFloat(f[len(f)-1], 64)
			if len(f) < 4 || f[len(f)-1] != f[len(f)-2] || err != nil || math.Abs(v+12.25) > 0.1 {
				t.Errorf("integrated loudness of flat: %q, want ≈ -12.25 on both sides", line)
			}
		}
	}
	// rock changes the loudness of the processed signal but not that of the original
	var origRock, procRock, origFlat string
	for _, line := range strings.Split(errOut, "\n") {
		if strings.Contains(line, "integrated (LUFS)") {
			f := strings.Fields(line)
			origRock, procRock = f[len(f)-2], f[len(f)-1]
		}
	}
	for _, line := range strings.Split(errFlat, "\n") {
		if strings.Contains(line, "integrated (LUFS)") {
			f := strings.Fields(line)
			origFlat = f[len(f)-2]
		}
	}
	if origRock != origFlat || procRock == origRock {
		t.Errorf("original %s (flat %s), processed %s: the original must be the same and the processed one differ", origRock, origFlat, procRock)
	}
}

func TestLoudnessReportNotMeasured(t *testing.T) {
	_, errOut, err := runCLI(t, pcm(1000, 4000, 2), "-profile", "flat", "-loudness") // 90 ms
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(errOut, "—") || !strings.Contains(errOut, "400 ms") {
		t.Errorf("signal too short: explanation wanted in %q", errOut)
	}
	if strings.Contains(errOut, "NaN") || strings.Contains(errOut, "Inf") {
		t.Errorf("non-finite value in %q", errOut)
	}
	_, errOut, err = runCLI(t, make([]byte, 4*44100*2), "-profile", "flat", "-loudness") // silence
	if err != nil || !strings.Contains(errOut, "—") || strings.Contains(errOut, "Inf") {
		t.Errorf("silence: err=%v, %q", err, errOut)
	}
}

// With -ab, -loudness measures the two whole streams (not the alternation).
func TestLoudnessWithAB(t *testing.T) {
	_, errOut, err := runCLI(t, pcm(1000, 44100, 2), "-ab", "-profile", "rock", "-loudness", "-ab-seconds", "0.2")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(errOut, "Loudness (EBU R128)") || !strings.Contains(errOut, "A = original") || !strings.Contains(errOut, "loudness") {
		t.Errorf("table and A/B convention wanted in %q", errOut)
	}
}

// Trap met earlier: /dev/null is a character device but not a terminal. To keep only
// the measurement, the output must be able to go there.
func TestOutputToDevNullIsAllowed(t *testing.T) {
	null, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Skip(err)
	}
	defer null.Close()
	var se bytes.Buffer
	if err := run([]string{"-profile", "flat", "-loudness"}, bytes.NewReader(pcm(1000, 44100, 2)), null, &se); err != nil {
		t.Fatalf("output to %s: %v", os.DevNull, err)
	}
	if !strings.Contains(se.String(), "Loudness (EBU R128)") {
		t.Errorf("measurement wanted on the error output: %q", se.String())
	}
	if isTerminal(null) {
		t.Error("/dev/null is not a terminal")
	}
}

// music: two sines at different levels, long enough (6 s) to have an integrated loudness.
func music(amp1, amp2 float64) []byte {
	const n = 6 * 44100
	buf := new(bytes.Buffer)
	for i := 0; i < n; i++ {
		t := float64(i) / 44100
		l := int16(amp1*math.Sin(2*math.Pi*220*t) + amp2*math.Sin(2*math.Pi*2000*t))
		r := int16(amp1*math.Sin(2*math.Pi*330*t) + amp2*math.Sin(2*math.Pi*3000*t))
		binary.Write(buf, binary.LittleEndian, l)
		binary.Write(buf, binary.LittleEndian, r)
	}
	return buf.Bytes()
}

func loudnessOf(t *testing.T, b []byte) audioprofile.Loudness {
	t.Helper()
	l, err := audioprofile.MeasureLoudness(bytes.NewReader(b), 44100, 2)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func TestTargetLUFS(t *testing.T) {
	in := music(1500, 700)
	for _, target := range []string{"-14", "-23", "-30"} {
		out, errOut, err := runCLI(t, in, "-profile", "flat", "-target-lufs", target)
		if err != nil {
			t.Fatal(err)
		}
		if len(out) != len(in) {
			t.Fatalf("length %d, want %d", len(out), len(in))
		}
		want, _ := strconv.ParseFloat(target, 64)
		l := loudnessOf(t, []byte(out))
		if math.Abs(l.IntegratedLUFS-want) > 0.15 {
			t.Errorf("target %s: %.2f LUFS obtained", target, l.IntegratedLUFS)
		}
		if !strings.Contains(errOut, "Normalization: integrated loudness") || !strings.Contains(errOut, "target "+target+".0") {
			t.Errorf("summary wanted in %q", errOut)
		}
		for _, v := range samplesOf(out) {
			if math.Abs(float64(v)) > 29205 {
				t.Fatalf("peak %d above the default -1 dBFS ceiling", v)
			}
		}
	}
}

// With a profile: the normalization comes after the processing, and the -loudness table compares
// the original with the normalized output.
func TestTargetLUFSAfterProfileAndWithLoudness(t *testing.T) {
	in := music(1500, 700)
	out, errOut, err := runCLI(t, in, "-profile", "radio-hits", "-target-lufs", "-16", "-loudness")
	if err != nil {
		t.Fatal(err)
	}
	if l := loudnessOf(t, []byte(out)); math.Abs(l.IntegratedLUFS+16) > 0.2 {
		t.Errorf("%.2f LUFS, want -16", l.IntegratedLUFS)
	}
	if !strings.Contains(errOut, "Normalization") || !strings.Contains(errOut, "Loudness (EBU R128)") {
		t.Errorf("summary and table wanted in %q", errOut)
	}
}

func TestTargetLUFSUnreachableAndSilent(t *testing.T) {
	// ceiling too low: the target is not reached, and it says so
	out, errOut, err := runCLI(t, music(3000, 0), "-profile", "flat", "-target-lufs", "-5", "-ceiling", "-20")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(errOut, "not reached") || !strings.Contains(errOut, "limiter") {
		t.Errorf("\"not reached\" and the reason wanted in %q", errOut)
	}
	for _, v := range samplesOf(out) {
		if math.Abs(float64(v)) > 3277+1 { // -20 dBFS
			t.Fatalf("peak %d above the -20 dBFS ceiling", v)
		}
	}
	// silence: identical output, clear message
	silent := make([]byte, 4*44100*2)
	out, errOut, err = runCLI(t, silent, "-profile", "flat", "-target-lufs", "-14")
	if err != nil || out != string(silent) || !strings.Contains(errOut, "silent signal") || strings.Contains(errOut, "NaN") || strings.Contains(errOut, "Inf") {
		t.Errorf("silence: err=%v, identical=%v, %q", err, out == string(silent), errOut)
	}
}

func TestTargetLUFSFlagErrors(t *testing.T) {
	in := music(1500, 700)
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"-profile", "rock", "-target-lufs", "NaN"}, "-target-lufs must be in [-70, 0]"},
		{[]string{"-profile", "rock", "-target-lufs", "-90"}, "-target-lufs must be in [-70, 0]"},
		{[]string{"-profile", "rock", "-target-lufs", "5"}, "-target-lufs must be in [-70, 0]"},
		{[]string{"-profile", "rock", "-target-lufs", "+Inf"}, "-target-lufs must be in [-70, 0]"},
		{[]string{"-profile", "rock", "-target-lufs", "-14", "-ceiling", "3"}, "-ceiling must be in [-40, 0]"},
		{[]string{"-profile", "rock", "-target-lufs", "-14", "-ceiling", "NaN"}, "-ceiling must be in [-40, 0]"},
		{[]string{"-profile", "rock", "-target-lufs", "-14", "-ceiling", "-80"}, "-ceiling must be in [-40, 0]"},
		{[]string{"-profile", "rock", "-ceiling", "3"}, "-ceiling must be in [-40, 0]"},
		{[]string{"-profile", "rock", "-ceiling", "NaN"}, "-ceiling must be in [-40, 0]"},
		{[]string{"-profile", "rock", "-ceiling", "0"}, "-ceiling 0 does nothing without -target-lufs"},
		{[]string{"-profile", "rock", "-ab", "-target-lufs", "-14"}, "-target-lufs and -ab are mutually exclusive"},
	} {
		_, _, err := runCLI(t, in, tc.args...)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%v: error %v, want %q", tc.args, err, tc.want)
		}
	}
}

// -ceiling without -target-lufs caps the chain; absent, nothing changes (an explicit 0 is refused, see the error table).
func TestCeilingFlag(t *testing.T) {
	in := music(16000, 16000)
	free, _, err := runCLI(t, in, "-profile", "radio-hits")
	if err != nil {
		t.Fatal(err)
	}
	capped, _, err := runCLI(t, in, "-profile", "radio-hits", "-ceiling", "-6")
	if err != nil {
		t.Fatal(err)
	}
	limit := 32768*math.Pow(10, -6.0/20) + 0.5
	peak := func(s string) (p float64) {
		for i := 0; i+1 < len(s); i += 2 {
			p = math.Max(p, math.Abs(float64(int16(uint16(s[i])|uint16(s[i+1])<<8))))
		}
		return p
	}
	if peak(free) <= limit || peak(capped) > limit || len(capped) != len(in) {
		t.Errorf("peaks: %g without ceiling, %g with (limit %g), %d bytes out of %d", peak(free), peak(capped), limit, len(capped), len(in))
	}
	// with -target-lufs and without -ceiling, the normalization keeps its -1 dBFS ceiling
	loud, _, err := runCLI(t, in, "-profile", "flat", "-target-lufs", "0")
	if at := 32768*math.Pow(10, -1.0/20) + 0.5; err != nil || peak(loud) > at || peak(loud) < at-100 {
		t.Errorf("-target-lufs without -ceiling: peak %g, want near %g (%v)", peak(loud), at, err)
	}
}

// Without -target-lufs, the output is unchanged: the new options have no effect by default.
func TestNoTargetLeavesOutputUnchanged(t *testing.T) {
	in := music(1500, 700)
	a, _, err := runCLI(t, in, "-profile", "rock")
	if err != nil {
		t.Fatal(err)
	}
	b, _, _ := runCLI(t, in, "-profile", "rock", "-loudness")
	if a != b {
		t.Error("-loudness must not change the output")
	}
	if a == string(in) {
		t.Error("rock must modify the signal")
	}
}

// syncLog notes, at each announcement line written on the error output, how many bytes have
// already been written on the standard output: enough to check that the announcement precedes its segment.
type syncLog struct {
	mu      sync.Mutex
	written int
	labels  []string
	at      []int // bytes already written at the time of each announcement
	other   []string
}

type logStdout struct{ l *syncLog }
type logStderr struct{ l *syncLog }

func (w logStdout) Write(p []byte) (int, error) {
	w.l.mu.Lock()
	defer w.l.mu.Unlock()
	w.l.written += len(p)
	return len(p), nil
}

func (w logStderr) Write(p []byte) (int, error) {
	w.l.mu.Lock()
	defer w.l.mu.Unlock()
	for _, line := range strings.Split(strings.TrimRight(string(p), "\n"), "\n") {
		if strings.HasPrefix(line, "[") {
			w.l.labels = append(w.l.labels, line)
			w.l.at = append(w.l.at, w.l.written)
		} else {
			w.l.other = append(w.l.other, line)
		}
	}
	return len(p), nil
}

// The current source is announced on the console when its segment goes out: A, B, A, B…
// with the time, and each announcement comes just before the bytes of its segment.
func TestABAnnouncesCurrentSource(t *testing.T) {
	in := pcm(300, 44100, 2) // 1 s, 176,400 bytes
	var l syncLog
	if err := run([]string{"-ab", "-profile", "rock", "-ab-seconds", "0.2"}, bytes.NewReader(in), logStdout{&l}, logStderr{&l}); err != nil {
		t.Fatal(err)
	}
	want := []string{"[0:00.0] A  original", "[0:00.2] B  processed (rock)", "[0:00.4] A  original", "[0:00.6] B  processed (rock)", "[0:00.8] A  original"}
	if strings.Join(l.labels, "|") != strings.Join(want, "|") {
		t.Fatalf("annonces %q, want %q", l.labels, want)
	}
	const segBytes = 8820 * 4
	for k, at := range l.at {
		if at != k*segBytes {
			t.Errorf("announcement %d: %d bytes already written, want %d (just before its segment)", k, at, k*segBytes)
		}
	}
	if l.written != len(in) {
		t.Errorf("%d bytes written, want %d", l.written, len(in))
	}
	joined := strings.Join(l.other, "\n")
	if !strings.Contains(joined, "processing the track") || !strings.Contains(joined, "A = original") {
		t.Errorf("waiting message and convention wanted in %q", joined)
	}
}

// The announcements do not alter the audio stream: same output as the full alternating stream, and without
// color when the error output is not a terminal.
func TestABAnnouncementsDoNotChangeAudio(t *testing.T) {
	in := pcm(300, 44100, 2)
	var so, se bytes.Buffer
	if err := run([]string{"-ab", "-profile", "flat", "-ab-seconds", "0.3"}, bytes.NewReader(in), &so, &se); err != nil {
		t.Fatal(err)
	}
	if so.String() != string(in) {
		t.Error("flat: the output must stay identical to the input")
	}
	if strings.Contains(se.String(), "\x1b[") {
		t.Errorf("no color outside a terminal: %q", se.String())
	}
	// the last, partial segments are announced too: 1 s in 0.3 s segments = 4 announcements
	if n := strings.Count(se.String(), "\n[0:0"); n != 4 {
		t.Errorf("%d announcements, want 4 in %q", n, se.String())
	}
}

// With -ab-delay, the announcement goes out later but all arrive before the end of the command, in order.
func TestABDelayedAnnouncements(t *testing.T) {
	in := pcm(300, 44100, 2)
	var l syncLog
	start := time.Now()
	if err := run([]string{"-ab", "-profile", "rock", "-ab-seconds", "0.5", "-ab-delay", "0.15"}, bytes.NewReader(in), logStdout{&l}, logStderr{&l}); err != nil {
		t.Fatal(err)
	}
	if time.Since(start) < 150*time.Millisecond {
		t.Error("the command must wait for the delayed announcements")
	}
	if len(l.labels) != 2 || !strings.Contains(l.labels[0], "A  original") || !strings.Contains(l.labels[1], "B  processed") {
		t.Errorf("annonces %q", l.labels)
	}
	if l.at[0] == 0 && l.written == 0 {
		t.Error("nothing was written")
	}
	if l.at[0] < len(in)/2 { // 0.15 s later: the first segment is already written
		t.Errorf("delayed A announcement: %d bytes already written, want at least the first segment", l.at[0])
	}
}

func TestABDelayFlagErrors(t *testing.T) {
	in := pcm(200, 1000, 2)
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"-profile", "rock", "-ab-delay", "1"}, "-ab-delay is only used with -ab"},
		{[]string{"-profile", "rock", "-ab", "-ab-delay", "-1"}, "-ab-delay must be >= 0"},
		{[]string{"-profile", "rock", "-ab", "-ab-delay", "NaN"}, "-ab-delay must be >= 0"},
		{[]string{"-profile", "rock", "-ab", "-ab-delay", "+Inf"}, "-ab-delay must be >= 0"},
	} {
		_, _, err := runCLI(t, in, tc.args...)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%v: error %v, want %q", tc.args, err, tc.want)
		}
	}
}

func TestLevel(t *testing.T) {
	in := pcm(300, 20000, 2)
	out, _, err := runCLI(t, in, "-profile", "radio-hits", "-level", "-15")
	if err != nil {
		t.Fatal(err)
	}
	want, _ := io.ReadAll(audioprofile.ApplyProfileAtLevel(bytes.NewReader(in), 44100, 2, audioprofile.RadioHits.Settings(), 1, -15))
	if out != string(want) {
		t.Error("-level must go through ApplyProfileAtLevel")
	}
	plain, _, _ := runCLI(t, in, "-profile", "radio-hits")
	if zero, _, err := runCLI(t, in, "-profile", "radio-hits", "-level", "0"); err != nil || zero != plain || plain == out {
		t.Errorf("-level 0 must not compensate anything (%v)", err)
	}
	for _, args := range [][]string{
		{"-profile", "rock", "-level", "-2"},
		{"-amp", "clean", "-level", "-15"},
		{"-fx", "hpf:freq=80", "-level", "-15"},
	} {
		if _, _, err := runCLI(t, in, args...); err == nil || !strings.Contains(err.Error(), "level") {
			t.Errorf("%v: %v", args, err)
		}
	}
}

// longMusic repeats music() to make a stream long enough for the regulation (seconds, rounded up to 6 s pieces).
func longMusic(amp1, amp2 float64, seconds int) []byte {
	return bytes.Repeat(music(amp1, amp2), (seconds+5)/6)
}

func TestOutLUFS(t *testing.T) {
	in := longMusic(1500, 600, 120)
	src := loudnessOf(t, in).IntegratedLUFS
	target := math.Round(src) + 4 // above the source, within the default range of 6 dB
	out, _, err := runCLI(t, in, "-out-lufs", fmt.Sprint(target))
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != len(in) {
		t.Fatalf("%d bytes out for %d in", len(out), len(in))
	}
	tail := []byte(out)[len(out)-20*44100*4:]
	if got := loudnessOf(t, tail).IntegratedLUFS; math.Abs(got-target) > 0.5 {
		t.Errorf("-out-lufs %g: %.2f LUFS at the end (the source is %.2f)", target, got, src)
	}
	// with a profile and the source level: exactly ApplyProfileToTarget, which starts from the profile's offset
	short := pcm(300, 20000, 2)
	got, _, err := runCLI(t, short, "-profile", "radio-hits", "-level", "-15", "-out-lufs", "-16")
	if err != nil {
		t.Fatal(err)
	}
	want, _ := io.ReadAll(audioprofile.ApplyProfileToTarget(bytes.NewReader(short), 44100, 2, audioprofile.RadioHits.Settings(), 1, -15, audioprofile.LevelTarget{LUFS: -16}))
	if got != string(want) {
		t.Error("-profile -level -out-lufs must go through ApplyProfileToTarget")
	}
	// -out-range widens what the correction may do: 10 dB under the target is out of the default range
	quiet := longMusic(480, 190, 120)
	qsrc := loudnessOf(t, quiet).IntegratedLUFS
	qtarget := math.Round(qsrc) + 10
	narrow, _, _ := runCLI(t, quiet, "-out-lufs", fmt.Sprint(qtarget))
	wide, _, err := runCLI(t, quiet, "-out-lufs", fmt.Sprint(qtarget), "-out-range", "12")
	if err != nil {
		t.Fatal(err)
	}
	tl := func(s string) float64 { return loudnessOf(t, []byte(s)[len(s)-20*44100*4:]).IntegratedLUFS }
	if g := tl(narrow); math.Abs(g-(qsrc+6)) > 0.7 {
		t.Errorf("default range: %.2f LUFS, want about the source %.2f + 6", g, qsrc)
	}
	if g := tl(wide); math.Abs(g-qtarget) > 0.7 {
		t.Errorf("-out-range 12: %.2f LUFS, target %g", g, qtarget)
	}
}

func TestOutLUFSFlagErrors(t *testing.T) {
	in := pcm(200, 1000, 2)
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"-out-lufs", "0"}, "-out-lufs 0 does nothing"},
		{[]string{"-out-lufs", "5"}, "output loudness"},
		{[]string{"-out-lufs", "-50"}, "output loudness"},
		{[]string{"-out-lufs", "NaN"}, "output loudness"},
		{[]string{"-profile", "rock", "-out-lufs", "-16", "-target-lufs", "-14"}, "-out-lufs and -target-lufs"},
		{[]string{"-profile", "rock", "-out-lufs", "-16", "-ab"}, "-out-lufs and -ab are mutually exclusive"},
		{[]string{"-profile", "rock", "-out-range", "6"}, "-out-range is only used with -out-lufs"},
		{[]string{"-out-lufs", "-16", "-out-range", "40"}, "output loudness range"},
	} {
		_, _, err := runCLI(t, in, tc.args...)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%v: error %v, want %q", tc.args, err, tc.want)
		}
	}
}
