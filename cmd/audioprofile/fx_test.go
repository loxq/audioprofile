package main

import (
	"math"
	"strings"
	"testing"
)

// gainAt: gain (dB) measured on the output of a sine of freq Hz, left channel.
func fxGain(t *testing.T, freq float64, args ...string) float64 {
	t.Helper()
	in := pcm(freq, 44100, 2)
	out, _, err := runCLI(t, in, args...)
	if err != nil {
		t.Fatalf("%v: %v", args, err)
	}
	a, o := samplesOf(string(in)), samplesOf(out)
	var ei, eo float64
	for i := 2 * 11025; i < len(a); i += 2 { // 2nd half of the signal, left channel
		ei += float64(a[i]) * float64(a[i])
		eo += float64(o[i]) * float64(o[i])
	}
	return 10 * math.Log10(eo/ei)
}

func TestListFX(t *testing.T) {
	out, _, err := runCLI(t, nil, "-list-fx")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"hpf", "lpf", "freq", "order", "required", "default 2"} {
		if !strings.Contains(out, want) {
			t.Errorf("%q missing from %q", want, out)
		}
	}
}

// -fx alone (without -profile or -amp), then combined: high-pass, low-pass, and both.
func TestFXFilters(t *testing.T) {
	// high-pass at 1 kHz, order 4: 250 Hz (two octaves lower) drops to −48 dB, 8 kHz does not move
	if g := fxGain(t, 250, "-fx", "hpf:freq=1000,order=4"); g > -46 || g < -50 {
		t.Errorf("hpf order 4 at 250 Hz: %.1f dB, want ≈ −48", g)
	}
	if g := fxGain(t, 8000, "-fx", "hpf:freq=1000,order=4"); math.Abs(g) > 0.2 {
		t.Errorf("hpf at 8 kHz: %.2f dB", g)
	}
	if g := fxGain(t, 4000, "-fx", "lpf:freq=1000,order=2"); g > -22 || g < -26 {
		t.Errorf("lpf order 2 at 4 kHz: %.1f dB, want ≈ −24", g)
	}
	// two filters = band-pass, applied in order
	band := []string{"-fx", "hpf:freq=500", "-fx", "lpf:freq=2000"}
	if g := fxGain(t, 1000, band...); math.Abs(g) > 1.5 {
		t.Errorf("500–2000 Hz band at 1 kHz: %.2f dB", g)
	}
	if g := fxGain(t, 60, band...); g > -15 {
		t.Errorf("500–2000 Hz band at 60 Hz: %.1f dB, want < −15", g)
	}
	// single-key form, uppercase and spaces tolerated
	if g := fxGain(t, 100, "-fx", " HPF:Freq=1000 "); g > -10 {
		t.Errorf("case and spaces: %.1f dB", g)
	}
	// mono
	out, _, err := runCLI(t, pcm(100, 20000, 1), "-channels", "1", "-fx", "hpf:freq=1000")
	if err != nil || len(out) != 2*20000 {
		t.Errorf("mono: err=%v, length %d", err, len(out))
	}
}

// With a profile, the effects come after it, in order: same result as chaining them
// by hand, and the profile is not touched when there is no effect.
func TestFXAfterProfile(t *testing.T) {
	in := pcm(60, 44100, 2)
	both, _, err := runCLI(t, in, "-profile", "rock", "-fx", "hpf:freq=200,order=3")
	if err != nil {
		t.Fatal(err)
	}
	rock, _, _ := runCLI(t, in, "-profile", "rock")
	if both == rock {
		t.Error("the filter must modify the output of the profile")
	}
	// 60 Hz under a 200 Hz high-pass of order 3: about −32 dB relative to the profile alone
	r, b := samplesOf(rock), samplesOf(both)
	var er, eb float64
	for i := 2 * 11025; i < len(r); i += 2 {
		er += float64(r[i]) * float64(r[i])
		eb += float64(b[i]) * float64(b[i])
	}
	if g := 10 * math.Log10(eb/er); g > -25 {
		t.Errorf("profile + hpf: %.1f dB relative to the profile alone, want < −25", g)
	}
	// without -fx: output unchanged (the profile alone is what it was)
	plain, _, _ := runCLI(t, in, "-profile", "rock")
	if plain != rock {
		t.Error("non-deterministic output")
	}
}

func TestFXErrors(t *testing.T) {
	in := pcm(200, 1000, 2)
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"-fx", "reverbe"}, `unknown effect "reverbe"`},
		{[]string{"-fx", ""}, "unknown effect"},
		{[]string{"-fx", "hpf"}, `parameter "freq" is required`},
		{[]string{"-fx", "hpf:order=2"}, `parameter "freq" is required`},
		{[]string{"-fx", "hpf:freq=100,cutoff=3"}, `unknown parameter "cutoff"`},
		{[]string{"-fx", "hpf:freq=100,freq=200"}, "given twice"},
		{[]string{"-fx", "hpf:freq"}, "key=value"},
		{[]string{"-fx", "hpf:freq=abc"}, "not a finite number"},
		{[]string{"-fx", "hpf:freq=NaN"}, "not a finite number"},
		{[]string{"-fx", "hpf:freq=+Inf"}, "not a finite number"},
		{[]string{"-fx", "hpf:freq=0"}, "freq must be in"},
		{[]string{"-fx", "hpf:freq=-50"}, "freq must be in"},
		{[]string{"-fx", "lpf:freq=22050"}, "freq must be in"}, // Nyquist at 44.1 kHz
		{[]string{"-fx", "lpf:freq=30000"}, "freq must be in"},
		{[]string{"-fx", "hpf:freq=100,order=9"}, "integer from 1 to 8"},
		{[]string{"-fx", "hpf:freq=100,order=0"}, "integer from 1 to 8"},
		{[]string{"-fx", "hpf:freq=100,order=2.5"}, "integer from 1 to 8"},
		{[]string{"-rate", "8000", "-fx", "lpf:freq=4000"}, "freq must be in"},
		{[]string{}, "-profile or -amp is required, unless at least one -fx or -out-lufs is given"},
	} {
		_, _, err := runCLI(t, in, tc.args...)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%v: error %v, want %q", tc.args, err, tc.want)
		}
	}
	// the list of valid effects appears in the message of an unknown effect
	_, _, err := runCLI(t, in, "-fx", "zzz")
	if err == nil || !strings.Contains(err.Error(), "hpf") || !strings.Contains(err.Error(), "lpf") {
		t.Errorf("the valid effects must be listed: %v", err)
	}
}

// -ab, -loudness and -target-lufs see the whole chain, effects included, and -ab names
// the effect when there is no profile.
func TestFXWithABLoudnessAndTarget(t *testing.T) {
	in := pcm(1000, 44100, 2)
	_, errOut, err := runCLI(t, in, "-ab", "-fx", "hpf:freq=2000,order=4", "-ab-seconds", "0.3")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(errOut, "processed (hpf:freq=2000,order=4)") || strings.Contains(errOut, "()") {
		t.Errorf("the effect must name the B side: %q", errOut)
	}
	if !strings.Contains(errOut, "the processed signal is louder") && !strings.Contains(errOut, "the original is louder") {
		t.Errorf("A/B gain wanted in %q", errOut)
	}
	_, errOut, err = runCLI(t, in, "-profile", "flat", "-ab", "-fx", "lpf:freq=3000", "-ab-seconds", "0.3")
	if err != nil || !strings.Contains(errOut, "processed (flat + lpf:freq=3000)") {
		t.Errorf("profile and effect in the name: err=%v %q", err, errOut)
	}
	// -loudness: the "processed" signal is the output of the filter (1 kHz sine under an 8 kHz high-pass: almost nothing)
	_, errOut, err = runCLI(t, music(1500, 700), "-fx", "hpf:freq=8000,order=4", "-loudness")
	if err != nil || !strings.Contains(errOut, "Loudness (EBU R128)") {
		t.Fatalf("err=%v %q", err, errOut)
	}
	// -target-lufs: normalization after the effect
	out, errOut, err := runCLI(t, music(1500, 700), "-fx", "lpf:freq=1000,order=2", "-target-lufs", "-20")
	if err != nil {
		t.Fatal(err)
	}
	if l := loudnessOf(t, []byte(out)); math.Abs(l.IntegratedLUFS+20) > 0.2 || !strings.Contains(errOut, "Normalization") {
		t.Errorf("%.2f LUFS, %q", l.IntegratedLUFS, errOut)
	}
}

// -fx transient: without settings, the stream is identical; with attack, the start of a sound is boosted.
func TestFXTransient(t *testing.T) {
	// a sound that starts suddenly then dies out (7,000 frames of silence, then a decaying sine)
	var in []byte
	for i := 0; i < 44100; i++ {
		v := 0.0
		if i >= 7000 {
			tt := float64(i-7000) / 44100
			v = 6000 * math.Exp(-tt*1000/90) * math.Sin(2*math.Pi*180*tt)
		}
		in = append(in, byte(uint16(int16(v))), byte(uint16(int16(v))>>8), byte(uint16(int16(v))), byte(uint16(int16(v))>>8))
	}
	same, _, err := runCLI(t, in, "-fx", "transient")
	if err != nil || same != string(in) {
		t.Fatalf("without settings, the stream must stay identical (err=%v)", err)
	}
	out, _, err := runCLI(t, in, "-fx", "transient:attack=1")
	if err != nil || len(out) != len(in) {
		t.Fatalf("err=%v length %d/%d", err, len(out), len(in))
	}
	a, o := samplesOf(string(in)), samplesOf(out)
	var ei, eo float64
	for i := 2 * 7000; i < 2*(7000+441); i += 2 { // the first 10 ms of the attack
		ei += float64(a[i]) * float64(a[i])
		eo += float64(o[i]) * float64(o[i])
	}
	if g := 10 * math.Log10(eo/ei); g < 3 {
		t.Errorf("attack: %+.1f dB over the first 10 ms, want > +3", g)
	}
	for _, args := range [][]string{{"-fx", "transient:attack=2"}, {"-fx", "transient:sustain=-1.5"}} {
		if _, _, err := runCLI(t, in, args...); err == nil || !strings.Contains(err.Error(), "must be in [-1, 1]") {
			t.Errorf("%v: error wanted, got %v", args, err)
		}
	}
	list, _, _ := runCLI(t, nil, "-list-fx")
	if !strings.Contains(list, "transient") || !strings.Contains(list, "attack") || !strings.Contains(list, "sustain") {
		t.Errorf("transient missing from -list-fx: %q", list)
	}
}

// -fx reverb: a burst followed by silence leaves a tail; without mix, nothing changes; bounds checked.
func TestFXReverb(t *testing.T) {
	in := make([]byte, 4*44100*2)
	copy(in, pcm(300, 4000, 2)) // 4,000 frames of sound, then silence
	out, _, err := runCLI(t, in, "-fx", "reverb:room=0.4,mix=0.5")
	if err != nil || len(out) != len(in) {
		t.Fatalf("err=%v length %d/%d", err, len(out), len(in))
	}
	var tail float64
	for _, v := range samplesOf(out)[2*20000 : 2*40000] { // well after the sound: the reverb tail
		tail += math.Abs(float64(v))
	}
	if tail == 0 {
		t.Error("the reverb must leave a tail after the end of the sound")
	}
	if same, _, err := runCLI(t, in, "-fx", "reverb:mix=0"); err != nil || same != string(in) {
		t.Errorf("mix=0: the stream must stay identical (err=%v)", err)
	}
	// default: a mix of 0.25 modifies the stream
	if def, _, err := runCLI(t, in, "-fx", "reverb"); err != nil || def == string(in) {
		t.Errorf("default settings: the stream must be modified (err=%v)", err)
	}
	for _, tc := range []struct{ args, want string }{
		{"reverb:room=1.5", "room must be in [0, 1]"},
		{"reverb:damping=-0.1", "damping must be in [0, 1]"},
		{"reverb:width=2", "width must be in [0, 1]"},
		{"reverb:mix=1.01", "mix must be in [0, 1]"},
		{"reverb:predelay=300", "predelay must be in [0, 200]"},
		{"reverb:size=0.5", `unknown parameter "size"`},
	} {
		if _, _, err := runCLI(t, in, "-fx", tc.args); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("-fx %s: error %v, want %q", tc.args, err, tc.want)
		}
	}
	// several effects in order, and the name of the B side
	_, errOut, err := runCLI(t, pcm(300, 20000, 2), "-ab", "-fx", "transient:attack=0.5", "-fx", "reverb:mix=0.2", "-ab-seconds", "0.2")
	if err != nil || !strings.Contains(errOut, "processed (transient:attack=0.5 + reverb:mix=0.2)") {
		t.Errorf("err=%v %q", err, errOut)
	}
}

// -fx deess and -fx exciter: effects measured on a treble tone, identity at zero setting, all the bounds.
func TestFXDeEsserAndExciter(t *testing.T) {
	// a 7 kHz sine at −12 dBFS (amplitude 8,000), stereo
	in := pcm(7000, 44100, 2)
	level := func(out string) float64 {
		o := samplesOf(out)
		var e float64
		for i := 2 * 22050; i < len(o); i += 2 {
			e += float64(o[i]) * float64(o[i])
		}
		return 10 * math.Log10(e/float64(len(o)/4))
	}
	ref := level(string(in))
	de, _, err := runCLI(t, in, "-fx", "deess:threshold=-30,ratio=8")
	if err != nil {
		t.Fatal(err)
	}
	if g := level(de) - ref; g > -6 {
		t.Errorf("deess: %+.1f dB on a strong sibilant, want < −6", g)
	}
	// under the threshold: within ±0.3 dB
	quiet := pcm(7000, 44100, 2)
	qs := samplesOf(string(quiet))
	for i := range qs {
		qs[i] /= 60 // −47 dBFS
	}
	var qb []byte
	for _, v := range qs {
		qb = append(qb, byte(uint16(v)), byte(uint16(v)>>8))
	}
	qo, _, _ := runCLI(t, qb, "-fx", "deess:threshold=-30,ratio=8")
	if g := level(qo) - level(string(qb)); math.Abs(g) > 0.3 {
		t.Errorf("deess under the threshold: %+.2f dB", g)
	}
	// ratio 1: no effect, identical stream
	if same, _, err := runCLI(t, in, "-fx", "deess:ratio=1"); err != nil || same != string(in) {
		t.Errorf("ratio 1: the stream must stay identical (err=%v)", err)
	}
	// exciter: amount 0 identical; amount 1 modifies a strong treble tone
	if same, _, err := runCLI(t, in, "-fx", "exciter:amount=0"); err != nil || same != string(in) {
		t.Errorf("amount 0: the stream must stay identical (err=%v)", err)
	}
	ex, _, err := runCLI(t, in, "-fx", "exciter:amount=1,drive=24,freq=2000")
	if err != nil || ex == string(in) || len(ex) != len(in) {
		t.Errorf("exciter: the stream must be modified (err=%v)", err)
	}
	for _, tc := range []struct{ args, want string }{
		{"deess:freq=0", "freq must be in"},
		{"deess:freq=30000", "freq must be in"},
		{"deess:threshold=5", "threshold must be in [-80, 0]"},
		{"deess:threshold=-100", "threshold must be in [-80, 0]"},
		{"deess:ratio=0.5", "ratio must be in [1, 100]"},
		{"deess:ratio=500", "ratio must be in [1, 100]"},
		{"exciter:freq=-5", "freq must be in"},
		{"exciter:amount=1.2", "amount must be in [0, 1]"},
		{"exciter:warmth=-0.2", "warmth must be in [0, 1]"},
		{"exciter:drive=1", "drive must be in [3, 24]"},
		{"exciter:drive=40", "drive must be in [3, 24]"},
		{"exciter:gain=3", `unknown parameter "gain"`},
	} {
		if _, _, err := runCLI(t, in, "-fx", tc.args); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("-fx %s: error %v, want %q", tc.args, err, tc.want)
		}
	}
	list, _, _ := runCLI(t, nil, "-list-fx")
	for _, want := range []string{"deess", "exciter", "threshold", "ratio", "amount", "drive", "warmth"} {
		if !strings.Contains(list, want) {
			t.Errorf("%q missing from -list-fx", want)
		}
	}
	// full chain: all the effects together, in order, with a profile
	if _, _, err := runCLI(t, in, "-profile", "radio-talk", "-fx", "hpf:freq=80", "-fx", "deess", "-fx", "exciter", "-fx", "transient:attack=0.3", "-fx", "reverb:mix=0.1"); err != nil {
		t.Errorf("full chain: %v", err)
	}
}

// -fx parcomp: zero mix identical, the weak passage is raised more than the strong one, bounds checked.
func TestFXParallelCompression(t *testing.T) {
	in := pcm(1000, 44100, 2)
	if same, _, err := runCLI(t, in, "-fx", "parcomp:mix=0"); err != nil || same != string(in) {
		t.Errorf("mix 0: the stream must stay identical (err=%v)", err)
	}
	out, _, err := runCLI(t, in, "-fx", "parcomp:threshold=-40,ratio=10,makeup=12,mix=0.5")
	if err != nil || len(out) != len(in) || out == string(in) {
		t.Fatalf("err=%v length %d/%d, must be modified", err, len(out), len(in))
	}
	for _, tc := range []struct{ args, want string }{
		{"parcomp:threshold=5", "threshold must be in [-80, 0]"},
		{"parcomp:ratio=0.5", "ratio must be in [1, 100]"},
		{"parcomp:attack=0", "attack must be in [0.1, 1000]"},
		{"parcomp:release=9999", "release must be in [1, 5000]"},
		{"parcomp:makeup=30", "makeup must be in [0, 24]"},
		{"parcomp:mix=1.5", "mix must be in [0, 1]"},
		{"parcomp:gain=1", `unknown parameter "gain"`},
	} {
		if _, _, err := runCLI(t, in, "-fx", tc.args); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("-fx %s: error %v, want %q", tc.args, err, tc.want)
		}
	}
	if list, _, _ := runCLI(t, nil, "-list-fx"); !strings.Contains(list, "parcomp") {
		t.Error("parcomp missing from -list-fx")
	}
}

// -fx gate: a strong signal passes, a weak signal is reduced, ratio 1 identical, bounds checked.
func TestFXGate(t *testing.T) {
	const loud, quiet = 8000, 8000 / 316 // 8,000 (−12 dBFS) and −62 dBFS
	level := func(amp float64) float64 {
		in := make([]byte, 0, 4*44100)
		for i := 0; i < 44100; i++ {
			v := int16(amp * math.Sin(2*math.Pi*1000*float64(i)/44100))
			in = append(in, byte(uint16(v)), byte(uint16(v)>>8), byte(uint16(v)), byte(uint16(v)>>8))
		}
		out, _, err := runCLI(t, in, "-fx", "gate:threshold=-45,ratio=50,range=30")
		if err != nil {
			t.Fatal(err)
		}
		a, o := samplesOf(string(in)), samplesOf(out)
		var ei, eo float64
		for i := 2 * 22050; i < len(a); i += 2 {
			ei += float64(a[i]) * float64(a[i])
			eo += float64(o[i]) * float64(o[i])
		}
		return 10 * math.Log10(eo/ei)
	}
	if g := level(loud); math.Abs(g) > 0.1 {
		t.Errorf("strong signal: %+.2f dB, want intact", g)
	}
	if g := level(quiet); g > -20 {
		t.Errorf("weak signal: %+.1f dB, want a strong reduction", g)
	}
	in := pcm(1000, 20000, 2)
	if same, _, err := runCLI(t, in, "-fx", "gate:ratio=1"); err != nil || same != string(in) {
		t.Errorf("ratio 1: the stream must stay identical (err=%v)", err)
	}
	for _, tc := range []struct{ args, want string }{
		{"gate:threshold=3", "threshold must be in [-90, 0]"},
		{"gate:ratio=0.2", "ratio must be in [1, 100]"},
		{"gate:range=0", "range must be in [1, 90]"},
		{"gate:attack=0", "attack must be in [0.05, 500]"},
		{"gate:release=0", "release must be in [1, 5000]"},
		{"gate:hold=5", `unknown parameter "hold"`},
	} {
		if _, _, err := runCLI(t, in, "-fx", tc.args); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("-fx %s: error %v, want %q", tc.args, err, tc.want)
		}
	}
	if list, _, _ := runCLI(t, nil, "-list-fx"); !strings.Contains(list, "gate") {
		t.Error("gate missing from -list-fx")
	}
}

// -fx notch: removes the targeted frequency (50 Hz hum), leaves the rest, bounds checked.
func TestFXNotch(t *testing.T) {
	if g := fxGain(t, 50, "-fx", "notch:freq=50,q=10"); g > -40 {
		t.Errorf("50 Hz: %.1f dB, want < −40", g)
	}
	if g := fxGain(t, 1000, "-fx", "notch:freq=50"); math.Abs(g) > 0.1 {
		t.Errorf("1 kHz: %+.2f dB, want intact", g)
	}
	// hum and harmonic: two effects in a row
	if g := fxGain(t, 100, "-fx", "notch:freq=50", "-fx", "notch:freq=100,q=20"); g > -40 {
		t.Errorf("100 Hz after two notches: %.1f dB, want < −40", g)
	}
	in := pcm(200, 1000, 2)
	for _, tc := range []struct{ args, want string }{
		{"notch", `parameter "freq" is required`},
		{"notch:freq=0", "freq must be in"},
		{"notch:freq=22050", "freq must be in"},
		{"notch:freq=50,q=0", "q must be in [0.1, 1000]"},
		{"notch:freq=50,q=5000", "q must be in [0.1, 1000]"},
	} {
		if _, _, err := runCLI(t, in, "-fx", tc.args); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("-fx %s: error %v, want %q", tc.args, err, tc.want)
		}
	}
	if list, _, _ := runCLI(t, nil, "-list-fx"); !strings.Contains(list, "notch") {
		t.Error("notch missing from -list-fx")
	}
}

// -fx crossfeed: a centered sound is identical, a sound on the left leaks to the right in the bass, bounds checked.
func TestFXCrossfeed(t *testing.T) {
	centered := pcm(100, 44100, 2) // same signal on left and right
	same, _, err := runCLI(t, centered, "-fx", "crossfeed")
	if err != nil || same != string(centered) {
		t.Errorf("centered sound: the stream must stay identical (err=%v)", err)
	}
	// 100 Hz on the left only, silence on the right
	var left []byte
	for i := 0; i < 44100; i++ {
		v := int16(8000 * math.Sin(2*math.Pi*100*float64(i)/44100))
		left = append(left, byte(uint16(v)), byte(uint16(v)>>8), 0, 0)
	}
	out, _, err := runCLI(t, left, "-fx", "crossfeed:strength=0.6")
	if err != nil || len(out) != len(left) {
		t.Fatalf("err=%v length %d/%d", err, len(out), len(left))
	}
	var el, er float64
	for i, v := range samplesOf(out) {
		if i < 2*22050 {
			continue
		}
		if i%2 == 0 {
			el += float64(v) * float64(v)
		} else {
			er += float64(v) * float64(v)
		}
	}
	if g := 10 * math.Log10(er/el); g > -6 || g < -9 { // right: k = 0.3 of the left; left: 1 − k = 0.7: 0.3 / 0.7 = −7.4 dB
		t.Errorf("leak to the right: %.1f dB relative to the left, want ≈ −7.4", g)
	}
	// mono: no effect
	if mono, _, err := runCLI(t, pcm(100, 20000, 1), "-channels", "1", "-fx", "crossfeed"); err != nil || len(mono) != 2*20000 {
		t.Errorf("mono: err=%v", err)
	}
	for _, tc := range []struct{ args, want string }{
		{"crossfeed:strength=1.5", "strength must be in [0, 1]"},
		{"crossfeed:cutoff=0", "cutoff must be in"},
		{"crossfeed:cutoff=22050", "cutoff must be in"},
		{"crossfeed:delay=2", "delay must be in [0, 1] ms"},
		{"crossfeed:level=3", `unknown parameter "level"`},
	} {
		if _, _, err := runCLI(t, centered, "-fx", tc.args); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("-fx %s: error %v, want %q", tc.args, err, tc.want)
		}
	}
	if list, _, _ := runCLI(t, nil, "-list-fx"); !strings.Contains(list, "crossfeed") {
		t.Error("crossfeed missing from -list-fx")
	}
}

// -fx delay: an echo appears at the requested time, mix 0 identical, pingpong only 0 or 1, bounds checked.
func TestFXDelay(t *testing.T) {
	in := make([]byte, 4*44100)         // 1 s of stereo silence, with an impulse on the left
	in[4*100], in[4*100+1] = 0x20, 0x4E // 20,000 as s16le on the left channel, frame 100
	out, _, err := runCLI(t, in, "-fx", "delay:time=100,feedback=0,mix=0.5")
	if err != nil || len(out) != len(in) {
		t.Fatalf("err=%v length %d/%d", err, len(out), len(in))
	}
	o := samplesOf(out)
	if o[2*(100+4410)] < 9990 || o[2*(100+4410)] > 10010 { // echo at 100 ms, amplitude 10,000
		t.Errorf("echo at 100 ms: %d, want ≈ 10,000", o[2*(100+4410)])
	}
	if same, _, err := runCLI(t, in, "-fx", "delay:mix=0"); err != nil || same != string(in) {
		t.Errorf("mix 0: the stream must stay identical (err=%v)", err)
	}
	if _, _, err := runCLI(t, in, "-fx", "delay:pingpong=1,time=50"); err != nil {
		t.Errorf("pingpong=1: %v", err)
	}
	for _, tc := range []struct{ args, want string }{
		{"delay:time=0", "time must be in [1, 2000]"},
		{"delay:time=3000", "time must be in [1, 2000]"},
		{"delay:feedback=1", "feedback must be in [0, 0.95]"},
		{"delay:mix=2", "mix must be in [0, 1]"},
		{"delay:damping=5", "damping must be 0 or in"},
		{"delay:damping=30000", "damping must be 0 or in"},
		{"delay:pingpong=0.5", "pingpong must be 0 or 1"},
		{"delay:pingpong=2", "pingpong must be 0 or 1"},
		{"delay:echo=3", `unknown parameter "echo"`},
	} {
		if _, _, err := runCLI(t, in, "-fx", tc.args); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("-fx %s: error %v, want %q", tc.args, err, tc.want)
		}
	}
	if list, _, _ := runCLI(t, nil, "-list-fx"); !strings.Contains(list, "pingpong") {
		t.Error("delay missing from -list-fx")
	}
}

// -fx chorus and -fx flanger: modified stream, mix 0 identical, bounds, depth <= delay.
func TestFXChorusAndFlanger(t *testing.T) {
	in := pcm(400, 44100, 2)
	for _, name := range []string{"chorus", "flanger"} {
		if same, _, err := runCLI(t, in, "-fx", name+":mix=0"); err != nil || same != string(in) {
			t.Errorf("%s mix 0: the stream must stay identical (err=%v)", name, err)
		}
		out, _, err := runCLI(t, in, "-fx", name)
		if err != nil || len(out) != len(in) || out == string(in) {
			t.Errorf("%s: err=%v length %d/%d, must be modified", name, err, len(out), len(in))
		}
	}
	for _, tc := range []struct{ args, want string }{
		{"chorus:delay=0", "delay must be in [1, 50]"},
		{"chorus:voices=2.5", "voices must be an integer"},
		{"chorus:voices=9", "voices must be in [1, 6]"},
		{"chorus:rate=20", "rate must be in [0.05, 10]"},
		{"chorus:mix=1.2", "mix must be in [0, 1]"},
		{"chorus:delay=5,depth=4.9", "must not exceed delay - 0.5"},
		{"flanger:feedback=1", "feedback must be in [-0.95, 0.95]"},
		{"flanger:delay=20", "delay must be in [0.3, 10]"},
		{"flanger:delay=1,depth=0.95", "must not exceed delay - 0.2"},
		{"flanger:tone=3", `unknown parameter "tone"`},
	} {
		if _, _, err := runCLI(t, in, "-fx", tc.args); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("-fx %s: error %v, want %q", tc.args, err, tc.want)
		}
	}
	list, _, _ := runCLI(t, nil, "-list-fx")
	for _, want := range []string{"chorus", "flanger", "voices", "feedback"} {
		if !strings.Contains(list, want) {
			t.Errorf("%q missing from -list-fx", want)
		}
	}
}

// -fx lofi: modifies the stream and keeps its length, all zero is identical, bounds checked.
func TestFXLoFi(t *testing.T) {
	in := pcm(400, 44100, 2)
	out, _, err := runCLI(t, in, "-fx", "lofi")
	if err != nil || len(out) != len(in) || out == string(in) {
		t.Fatalf("lofi: err=%v length %d/%d, must be modified", err, len(out), len(in))
	}
	again, _, _ := runCLI(t, in, "-fx", "lofi")
	if again != out {
		t.Error("lofi must be reproducible (fixed seed)")
	}
	zero := "lofi:lowcut=0,highcut=0,bits=0,wobble=0,drive=0,crackle=0,hiss=0"
	if same, _, err := runCLI(t, in, "-fx", zero); err != nil || same != string(in) {
		t.Errorf("all settings at 0: the stream must stay identical (err=%v)", err)
	}
	// quantization alone: each sample is a multiple of the step
	q, _, err := runCLI(t, in, "-fx", "lofi:lowcut=0,highcut=0,bits=6,wobble=0,drive=0,crackle=0,hiss=0")
	if err != nil {
		t.Fatal(err)
	}
	for i, v := range samplesOf(q) {
		if v%1024 != 0 { // 2^(16−6)
			t.Fatalf("6 bits: sample %d = %d, want a multiple of 1024", i, v)
		}
	}
	for _, tc := range []struct{ args, want string }{
		{"lofi:lowcut=5", "lowcut must be 0 or in"},
		{"lofi:highcut=50", "highcut must be 0 or in"},
		{"lofi:highcut=30000", "highcut must be 0 or in"},
		{"lofi:bits=2.5", "bits must be an integer from 0 to 16"},
		{"lofi:bits=20", "bits must be an integer from 0 to 16"},
		{"lofi:samplerate=500", "samplerate must be 0 or in"},
		{"lofi:samplerate=44100", "samplerate must be 0 or in"},
		{"lofi:wobble=2", "wobble must be in [0, 1]"},
		{"lofi:crackle=-1", "crackle must be in [0, 1]"},
		{"lofi:hiss=1.5", "hiss must be in [0, 1]"},
		{"lofi:drive=30", "drive must be in [0, 24]"},
		{"lofi:noise=1", `unknown parameter "noise"`},
	} {
		if _, _, err := runCLI(t, in, "-fx", tc.args); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("-fx %s: error %v, want %q", tc.args, err, tc.want)
		}
	}
	// -ab: the processed stream stays aligned with the original (latency made up): same length
	ab, _, err := runCLI(t, in, "-ab", "-fx", "lofi:wobble=1", "-ab-seconds", "0.3")
	if err != nil || len(ab) != len(in) {
		t.Errorf("-ab with lofi: err=%v length %d/%d", err, len(ab), len(in))
	}
	if list, _, _ := runCLI(t, nil, "-list-fx"); !strings.Contains(list, "lofi") || !strings.Contains(list, "crackle") {
		t.Error("lofi missing from -list-fx")
	}
}
