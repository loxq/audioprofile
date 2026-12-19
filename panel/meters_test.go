package panel

import (
	"bufio"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// meteredFake is a Backend that measures: at each call of Meters, it returns the next frame.
type meteredFake struct {
	fake
	mu     sync.Mutex
	frames []MeterFrame
	calls  atomic.Int64
	ok     bool
}

func (m *meteredFake) Meters() (MeterFrame, bool) {
	n := int(m.calls.Add(1)) - 1
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.ok || len(m.frames) == 0 {
		return MeterFrame{}, false
	}
	return m.frames[n%len(m.frames)], true
}

func frame(peak float64, curve []float64) MeterFrame {
	side := MeterSide{PeakDB: []float64{peak, peak - 1}, RMSDB: []float64{peak - 10, peak - 11}, Clips: 3,
		MomentaryLUFS: -20, ShortTermLUFS: -21, Spectrum: []float64{-50, -40, -60}}
	return MeterFrame{In: side, Out: side, Curve: curve}
}

func withFastMeters(t *testing.T) {
	old := meterInterval
	meterInterval = 5 * time.Millisecond
	t.Cleanup(func() { meterInterval = old })
}

// readEvents reads n "data:" events from an event stream.
func readEvents(t *testing.T, resp *http.Response, n int) []MeterFrame {
	t.Helper()
	var out []MeterFrame
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for len(out) < n && sc.Scan() {
		if data, ok := strings.CutPrefix(sc.Text(), "data: "); ok {
			var f MeterFrame
			if err := json.Unmarshal([]byte(data), &f); err != nil {
				t.Fatalf("unreadable event: %v\n%s", err, data)
			}
			out = append(out, f)
		}
	}
	if len(out) < n {
		t.Fatalf("%d events received, want %d (%v)", len(out), n, sc.Err())
	}
	return out
}

func TestMetersStream(t *testing.T) {
	withFastMeters(t)
	f := &meteredFake{ok: true, frames: []MeterFrame{frame(-6, []float64{0, 3, 6}), frame(-12, nil)}}
	srv := httptest.NewServer(Handler(f))
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/api/meters")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "text/event-stream" || resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("%d %v", resp.StatusCode, resp.Header)
	}
	evs := readEvents(t, resp, 4)
	// the frames arrive in order, with all their fields
	if evs[0].In.PeakDB[0] != -6 || evs[1].In.PeakDB[0] != -12 || evs[2].In.PeakDB[0] != -6 {
		t.Errorf("frame order: %v %v %v", evs[0].In.PeakDB, evs[1].In.PeakDB, evs[2].In.PeakDB)
	}
	e := evs[0]
	if e.In.Clips != 3 || e.In.MomentaryLUFS != -20 || e.In.ShortTermLUFS != -21 || len(e.In.Spectrum) != 3 || len(e.In.RMSDB) != 2 || len(e.Curve) != 3 || e.Curve[2] != 6 {
		t.Errorf("image: %+v", e)
	}
	if len(evs[1].Curve) != 0 {
		t.Errorf("without a curve: %v", evs[1].Curve)
	}
	// the JSON names are those the page reads
	raw, _ := json.Marshal(e)
	for _, key := range []string{`"in":`, `"out":`, `"curve":`, `"peakDb":`, `"rmsDb":`, `"clips":`, `"momentary":`, `"shortTerm":`, `"spectrum":`} {
		if !strings.Contains(string(raw), key) {
			t.Errorf("key %s missing from %s", key, raw)
		}
	}
}

// The stream ends when the client leaves, and the server can then stop without waiting.
func TestMetersStreamStopsWhenTheClientLeaves(t *testing.T) {
	withFastMeters(t)
	f := &meteredFake{ok: true, frames: []MeterFrame{frame(-6, nil)}}
	srv := httptest.NewServer(Handler(f))
	resp, err := http.Get(srv.URL + "/api/meters")
	if err != nil {
		t.Fatal(err)
	}
	readEvents(t, resp, 2)
	resp.Body.Close()
	time.Sleep(50 * time.Millisecond) // time for the server to see the disconnection
	before := f.calls.Load()
	time.Sleep(60 * time.Millisecond)
	if after := f.calls.Load(); after > before+1 {
		t.Errorf("the server keeps measuring after the client left (%d more calls)", after-before)
	}
	done := make(chan struct{})
	go func() { srv.Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("the server does not stop: an event stream stayed open")
	}
}

// Without an available measurement, no event; a backend that does not measure has no route.
func TestMetersAbsent(t *testing.T) {
	withFastMeters(t)
	idle := &meteredFake{ok: false}
	srv := httptest.NewServer(Handler(idle))
	defer srv.Close()
	resp, err := http.Get(srv.URL + "/api/meters")
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(60 * time.Millisecond)
	if idle.calls.Load() < 3 {
		t.Errorf("the stream must query the backend at each frame (%d calls)", idle.calls.Load())
	}
	resp.Body.Close()

	plain := httptest.NewServer(Handler(&fake{}))
	defer plain.Close()
	r2, err := http.Get(plain.URL + "/api/meters")
	if err != nil {
		t.Fatal(err)
	}
	r2.Body.Close()
	if r2.StatusCode != 404 {
		t.Errorf("backend without measurement: %d, want 404", r2.StatusCode)
	}
}

// A non-finite value (which cannot be written as JSON) makes the frame be skipped, not the stream cut.
func TestMetersSkipsNonFiniteFrames(t *testing.T) {
	withFastMeters(t)
	bad := frame(-6, nil)
	bad.In.PeakDB[0] = math.Inf(-1)
	f := &meteredFake{ok: true, frames: []MeterFrame{bad, frame(-9, nil)}}
	srv := httptest.NewServer(Handler(f))
	defer srv.Close()
	resp, err := http.Get(srv.URL + "/api/meters")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	for _, e := range readEvents(t, resp, 3) {
		if e.In.PeakDB[0] != -9 {
			t.Errorf("only valid frames must pass: %v", e.In.PeakDB)
		}
	}
}

// The same origin protection as the rest of the panel.
func TestMetersRefusesForeignOrigin(t *testing.T) {
	h := Handler(&meteredFake{ok: true, frames: []MeterFrame{frame(-6, nil)}})
	rec := do(h, "GET", "/api/meters", "", map[string]string{"Origin": "http://evil.example"})
	if rec.Code != 403 {
		t.Errorf("foreign origin: %d", rec.Code)
	}
}

func TestSchemaCarriesMeterFreqs(t *testing.T) {
	f := &meteredFake{}
	f.fake.state = State{Kind: KindNone, FX: []FX{}}
	h := Handler(&schemaWithMeters{meteredFake: f, freqs: []float64{50, 500, 5000}})
	var sc Schema
	if err := json.Unmarshal(do(h, "GET", "/api/schema", "", nil).Body.Bytes(), &sc); err != nil || len(sc.MeterFreqs) != 3 || sc.MeterFreqs[1] != 500 {
		t.Errorf("%v %v", err, sc.MeterFreqs)
	}
	// without measurement: the field does not exist (the page then hides the meters)
	body := do(Handler(&fake{}), "GET", "/api/schema", "", nil).Body.String()
	if strings.Contains(body, "meterFreqs") {
		t.Error("meterFreqs must not appear in the schema of a backend that does not measure")
	}
}

type schemaWithMeters struct {
	*meteredFake
	freqs []float64
}

func (s *schemaWithMeters) Schema() Schema {
	sc := s.fake.Schema()
	sc.MeterFreqs = s.freqs
	return sc
}
