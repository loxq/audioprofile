package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"math"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/loxq/audioprofile/panel"
)

func TestCLIServeEndToEnd(t *testing.T) {
	const frames = 4 * 44100
	in := pcm(100, frames, 2)
	g := &gatedReader{data: in, cut: 2 * 44100 * 4, paused: make(chan struct{}), release: make(chan struct{})}
	var stdout bytes.Buffer
	var stderr syncBuf
	done := make(chan error, 1)
	go func() { done <- run([]string{"-serve", "127.0.0.1:0", "-profile", "flat"}, g, &stdout, &stderr) }()
	var url string
	waitFor(t, "panel address", func() bool {
		m := regexp.MustCompile(`http://\S+/`).FindString(stderr.String())
		url = m
		return m != ""
	})
	<-g.paused
	resp, err := http.Get(url + "api/state")
	if err != nil {
		t.Fatal(err)
	}
	var st panel.State
	json.NewDecoder(resp.Body).Decode(&st)
	resp.Body.Close()
	if st.Kind != "profile" || st.Name != "flat" {
		t.Fatalf("state: %+v", st)
	}
	st.Kind, st.Name = "profile", "doux"
	st.Profile.Bands = []panel.Band{{Type: "gain", Gain: -12}}
	b, _ := json.Marshal(st)
	req, _ := http.NewRequest("PUT", url+"api/state", bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	resp, err = http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("PUT: %v %v", err, resp)
	}
	resp.Body.Close()
	close(g.release)
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("run does not finish")
	}
	out := stdout.Bytes()
	if len(out) != len(in) {
		t.Fatalf("%d bytes, want %d", len(out), len(in))
	}
	if a := amplitude(out, 44100, 2*44100-4096); math.Abs(a-8000) > 100 {
		t.Errorf("before: amplitude %g, want 8000 (flat profile)", a)
	}
	if a := amplitude(out, 3*44100, frames); math.Abs(a-2000) > 150 {
		t.Errorf("after: amplitude %g, want ~2000", a)
	}
	if _, err := http.Get(url + "api/state"); err == nil {
		t.Error("the server must be stopped at the end of the stream")
	}
}

func TestCLIServeFlagErrors(t *testing.T) {
	in := pcm(100, 1000, 2)
	for name, tc := range map[string][]string{
		"-watch":       {"-serve", "127.0.0.1:0", "-config", writeCfg(t, ""), "-watch"},
		"-ab":          {"-serve", "127.0.0.1:0", "-profile", "rock", "-ab"},
		"-target-lufs": {"-serve", "127.0.0.1:0", "-profile", "rock", "-target-lufs", "-14"},
	} {
		if _, _, err := runCLI(t, in, tc...); err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, _, err := runCLI(t, in, "-serve", "256.256.256.256:1", "-profile", "rock"); err == nil || !strings.Contains(err.Error(), "-serve") {
		t.Errorf("invalid address: %v", err)
	}
}

// The starting values of a compressor enabled from the page are those of the configuration file.

// With -serve, the page receives measurements before and after the chain: the input level, the output level, the spectrum
// bands, and the equalizer curve of the profile in force.
func TestCLIServeMeters(t *testing.T) {
	const frames = 4 * 44100
	in := pcm(1000, frames, 2) // sine of amplitude 8000
	g := &gatedReader{data: in, cut: 2 * 44100 * 4, paused: make(chan struct{}), release: make(chan struct{})}
	var stdout bytes.Buffer
	var stderr syncBuf
	done := make(chan error, 1)
	go func() { done <- run([]string{"-serve", "127.0.0.1:0", "-profile", "rock"}, g, &stdout, &stderr) }()
	var url string
	waitFor(t, "panel address", func() bool {
		url = regexp.MustCompile(`http://\S+/`).FindString(stderr.String())
		return url != ""
	})
	<-g.paused // 2 s of sound have gone through: the measurements are frozen on what they saw

	var sc panel.Schema
	resp, err := http.Get(url + "api/schema")
	if err != nil {
		t.Fatal(err)
	}
	json.NewDecoder(resp.Body).Decode(&sc)
	resp.Body.Close()
	if len(sc.MeterFreqs) != 64 {
		t.Fatalf("announced bands: %d", len(sc.MeterFreqs))
	}

	resp, err = http.Get(url + "api/meters")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if ct := resp.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("type: %q", ct)
	}
	var f panel.MeterFrame
	br := bufio.NewReader(resp.Body)
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		if data, ok := strings.CutPrefix(line, "data: "); ok {
			if err := json.Unmarshal([]byte(data), &f); err != nil {
				t.Fatal(err)
			}
			break
		}
	}
	want := 20 * math.Log10(8000.0/32768) // −12.25 dBFS
	if math.Abs(f.In.PeakDB[0]-want) > 0.2 {
		t.Errorf("input: peak %.2f dBFS, want %.2f", f.In.PeakDB[0], want)
	}
	if f.Out.PeakDB[0] == f.In.PeakDB[0] || math.IsNaN(f.Out.PeakDB[0]) || f.Out.PeakDB[0] < -60 {
		t.Errorf("output: peak %.2f dBFS (rock changes the level, it is not mute)", f.Out.PeakDB[0])
	}
	if len(f.In.Spectrum) != 64 || len(f.Out.Spectrum) != 64 || len(f.Curve) != 64 {
		t.Errorf("bands: %d, %d and %d curve points", len(f.In.Spectrum), len(f.Out.Spectrum), len(f.Curve))
	}
	// the 1 kHz sine dominates the input spectrum, in the right band
	best := 0
	for i, v := range f.In.Spectrum {
		if v > f.In.Spectrum[best] {
			best = i
		}
	}
	if fr := sc.MeterFreqs[best]; fr < 900 || fr > 1110 {
		t.Errorf("spectrum peak at %.0f Hz, want ~1000", fr)
	}
	if f.In.MomentaryLUFS < -40 || f.In.MomentaryLUFS > -10 {
		t.Errorf("input loudness: %.1f LUFS", f.In.MomentaryLUFS)
	}
	close(g.release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if len(stdout.Bytes()) != len(in) {
		t.Errorf("%d bytes, want %d: the measurement must not change the length of the stream", len(stdout.Bytes()), len(in))
	}
}

// With -serve and -out-lufs, a change made in the panel does not move the level: the regulation carries on from the
// correction it had reached (one shared state for the whole stream).
func TestCLIServeKeepsTheRegulation(t *testing.T) {
	const cutS = 70
	in := pcm(100, 90*44100, 2)
	srcLUFS := loudnessOf(t, in).IntegratedLUFS // K-weighted: a 100 Hz sine reads lower than its peak level
	g := &gatedReader{data: in, cut: cutS * 44100 * 4, paused: make(chan struct{}), release: make(chan struct{})}
	var stdout bytes.Buffer
	var stderr syncBuf
	done := make(chan error, 1)
	go func() {
		done <- run([]string{"-serve", "127.0.0.1:0", "-profile", "flat", "-out-lufs", "-17", "-out-range", "8"}, g, &stdout, &stderr)
	}()
	var url string
	waitFor(t, "panel address", func() bool {
		url = regexp.MustCompile(`http://\S+/`).FindString(stderr.String())
		return url != ""
	})
	<-g.paused
	resp, err := http.Get(url + "api/state")
	if err != nil {
		t.Fatal(err)
	}
	var st panel.State
	json.NewDecoder(resp.Body).Decode(&st)
	resp.Body.Close()
	st.Intensity = 0.5 // a change of chain
	b, _ := json.Marshal(st)
	req, _ := http.NewRequest("PUT", url+"api/state", bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	if resp, err = http.DefaultClient.Do(req); err != nil || resp.StatusCode != 200 {
		t.Fatalf("PUT: %v %v", err, resp)
	}
	resp.Body.Close()
	close(g.release)
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("run does not finish")
	}
	out := stdout.Bytes()
	cut := cutS * 44100
	before := amplitude(out, cut-44100, cut)
	after := amplitude(out, cut+4410, cut+44100/2)
	if want := 8000 * math.Pow(10, (-17-srcLUFS)/20); math.Abs(before-want) > 0.03*want {
		t.Fatalf("before the change: amplitude %g, want about %g (regulated to −17 LUFS, source %.2f)", before, want, srcLUFS)
	}
	if d := 20 * math.Log10(after/before); math.Abs(d) > 0.3 {
		t.Errorf("the level moved by %.2f dB when the panel changed the chain", d)
	}
}
