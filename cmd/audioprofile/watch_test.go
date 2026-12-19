package main

import (
	"bytes"
	"io"
	"math"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

// syncBuf is a buffer usable by several goroutines.
type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) { s.mu.Lock(); defer s.mu.Unlock(); return s.b.Write(p) }

func (s *syncBuf) String() string { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if cond() {
			return
		}
	}
	t.Fatalf("deadline exceeded: %s", what)
}

// rewrite replaces the content of the file, surely changing its modification date.
func rewrite(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	later := time.Now().Add(time.Hour * time.Duration(1+rewriteCount()))
	if err := os.Chtimes(path, later, later); err != nil {
		t.Fatal(err)
	}
}

var (
	rewriteMu sync.Mutex
	rewrites  int
)

func rewriteCount() int { rewriteMu.Lock(); defer rewriteMu.Unlock(); rewrites++; return rewrites }

// gatedReader returns data, but stops at cut until release is closed; paused is closed when it stops.
type gatedReader struct {
	data    []byte
	pos     int
	cut     int
	paused  chan struct{}
	release chan struct{}
	once    sync.Once
}

func (g *gatedReader) Read(p []byte) (int, error) {
	if g.pos >= len(g.data) {
		return 0, io.EOF
	}
	end := len(g.data)
	if g.pos < g.cut {
		end = g.cut
	} else if g.pos == g.cut {
		g.once.Do(func() { close(g.paused) })
		<-g.release
	}
	n := copy(p, g.data[g.pos:end])
	g.pos += n
	return n, nil
}

// amplitude returns the maximum amplitude of the first channel over the frames [from, to[ of a stereo stream.
func amplitude(b []byte, from, to int) float64 {
	m := 0.0
	for i := from; i < to; i++ {
		v := float64(int16(uint16(b[4*i]) | uint16(b[4*i+1])<<8))
		m = math.Max(m, math.Abs(v))
	}
	return m
}

func gainCfg(db string) string {
	return "profiles:\n  tuned:\n    bands:\n      - {type: gain, gain: " + db + "}\n"
}

// The setting changes mid-stream: the output amplitude follows the new file, without interruption.
func TestWatchEndToEnd(t *testing.T) {
	const frames = 4 * 44100
	in := pcm(100, frames, 2)
	cfg := writeCfg(t, gainCfg("-12"))
	g := &gatedReader{data: in, cut: 2 * 44100 * 4, paused: make(chan struct{}), release: make(chan struct{})}
	var stdout bytes.Buffer
	var stderr syncBuf
	done := make(chan error, 1)
	old := watchInterval
	watchInterval = 5 * time.Millisecond
	defer func() { watchInterval = old }()
	go func() {
		done <- run([]string{"-config", cfg, "-watch", "-profile", "tuned"}, g, &stdout, &stderr)
	}()

	<-g.paused
	rewrite(t, cfg, gainCfg("-3"))
	waitFor(t, "reload", func() bool { return strings.Contains(stderr.String(), "reloaded") })
	close(g.release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	out := stdout.Bytes()
	if len(out) != len(in) {
		t.Fatalf("%d bytes, want %d", len(out), len(in))
	}
	// before: −12 dB (× 0.25); after: −3 dB (× 0.708) on a sine of amplitude 8000
	if a := amplitude(out, 44100, 2*44100-4096); math.Abs(a-2000) > 150 {
		t.Errorf("amplitude before the change: %g, want ~2000", a)
	}
	if a := amplitude(out, 3*44100, frames); math.Abs(a-5660) > 300 {
		t.Errorf("amplitude after the change: %g, want ~5660", a)
	}
}

// An invalid file midway does not interrupt the stream: the previous settings stay.
func TestWatchInvalidConfigKeepsPrevious(t *testing.T) {
	in := pcm(100, 3*44100, 2)
	cfg := writeCfg(t, gainCfg("-12"))
	g := &gatedReader{data: in, cut: 44100 * 4, paused: make(chan struct{}), release: make(chan struct{})}
	var stdout bytes.Buffer
	var stderr syncBuf
	done := make(chan error, 1)
	old := watchInterval
	watchInterval = 5 * time.Millisecond
	defer func() { watchInterval = old }()
	go func() { done <- run([]string{"-config", cfg, "-watch", "-profile", "tuned"}, g, &stdout, &stderr) }()
	<-g.paused
	rewrite(t, cfg, "profiles:\n  tuned:\n    bands:\n      - {type: peaking, freq: 100, gain: 99}\n") // gain out of bounds
	waitFor(t, "error reported", func() bool { return strings.Contains(stderr.String(), "kept") })
	close(g.release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if a := amplitude(stdout.Bytes(), 2*44100, 3*44100); math.Abs(a-2000) > 150 {
		t.Errorf("amplitude %g: the previous settings (×0.25) must stay", a)
	}
}

func TestWatchFlagErrors(t *testing.T) {
	in := pcm(100, 1000, 2)
	cfg := writeCfg(t, "")
	for name, tc := range map[string]struct {
		args []string
		want string
	}{
		"without -config": {[]string{"-watch", "-profile", "rock"}, "-config"},
		"with -ab":        {[]string{"-config", cfg, "-watch", "-ab", "-profile", "rock"}, "-ab"},
		"with -target":    {[]string{"-config", cfg, "-watch", "-target-lufs", "-14", "-profile", "rock"}, "-target-lufs"},
		"missing file":    {[]string{"-config", "/nowhere/missing.yaml", "-watch", "-profile", "rock"}, "missing.yaml"},
	} {
		if _, _, err := runCLI(t, in, tc.args...); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want an error on %q", name, err, tc.want)
		}
	}
}

// Without a change of the file, -watch gives exactly the same stream as without -watch.
func TestWatchWithoutChangeMatchesPlainRun(t *testing.T) {
	in := pcm(100, 20000, 2)
	cfg := writeCfg(t, "")
	plain, _, err := runCLI(t, in, "-config", cfg, "-profile", "radio-hits")
	if err != nil {
		t.Fatal(err)
	}
	watched, _, err := runCLI(t, in, "-config", cfg, "-watch", "-profile", "radio-hits")
	if err != nil || watched != plain {
		t.Errorf("-watch without change must return the same stream (err %v)", err)
	}
}
