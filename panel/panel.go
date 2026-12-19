// Package panel is the tuning panel: a local HTTP server and a page of sliders that tune, by
// listening, the processing of an audio stream.
//
// The package only knows how to speak HTTP and describe what the page tunes (State, Schema). What a state means (which
// profile, which bounds, how to build the processing chain) is the job of the host, which implements Backend.
package panel

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

//go:embed panel.html
var page []byte

// Backend is what the host provides to the panel.
type Backend interface {
	// Schema describes the parameters: slider bounds, effects, names of the profiles and amps.
	Schema() Schema
	// State gives the current state, the one the page displays on load.
	State() State
	// Apply checks a new state and, if it is valid, puts it into effect. An error is shown to the user and
	// leaves the previous state in place.
	Apply(State) error
	// Preset gives the starting settings of a profile (kind KindProfile) or an amp (KindAmp); an error if the name
	// is unknown.
	Preset(kind, name string) (*Profile, *Amp, error)
	// Export writes the current state in a form worth keeping (the YAML of a profile, the equivalent command line).
	Export() (string, error)
}

// Metered is a Backend that measures the stream: the page then shows VU meters, the loudness and the spectrum, before and after
// the processing. The Backend returns the current measurements (ok false while there are none); the page receives them through an
// event stream, about twenty times per second.
type Metered interface {
	Backend
	Meters() (frame MeterFrame, ok bool)
}

// meterInterval is the delay between two frames of measurements (a variable for the tests).
var meterInterval = 40 * time.Millisecond

const maxBody = 1 << 20

// Handler returns the HTTP handler of the panel.
//
// The server has no authentication: it only talks to a page of the same origin. Requests with a foreign origin
// are refused, and modifications only accept JSON (which forces a preflight request on the pages
// of another site). To protect against DNS rebinding on a loopback address, see Serve.
func Handler(b Backend) http.Handler {
	return handler(b, nil)
}

// handler is Handler with, in addition, a filter on the Host header (nil: none).
func handler(b Backend, allowHost func(host string) bool) http.Handler {
	schema := b.Schema()
	mux := http.NewServeMux()
	writeJSON := func(w http.ResponseWriter, code int, v any) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(code)
		json.NewEncoder(w).Encode(v)
	}
	fail := func(w http.ResponseWriter, code int, err error) {
		writeJSON(w, code, map[string]string{"error": err.Error()})
	}

	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Write(page)
	})
	mux.HandleFunc("GET /api/schema", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, http.StatusOK, schema) })
	mux.HandleFunc("GET /api/state", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, http.StatusOK, b.State()) })
	mux.HandleFunc("PUT /api/state", func(w http.ResponseWriter, r *http.Request) {
		if mt := strings.TrimSpace(strings.Split(r.Header.Get("Content-Type"), ";")[0]); mt != "application/json" {
			fail(w, http.StatusUnsupportedMediaType, errors.New("Content-Type must be application/json"))
			return
		}
		var s State
		dec := json.NewDecoder(io.LimitReader(r.Body, maxBody))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&s); err != nil {
			fail(w, http.StatusBadRequest, err)
			return
		}
		if err := b.Apply(s); err != nil {
			fail(w, http.StatusBadRequest, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	})
	if mb, ok := b.(Metered); ok {
		mux.HandleFunc("GET /api/meters", func(w http.ResponseWriter, r *http.Request) { serveMeters(w, r, mb) })
	}
	mux.HandleFunc("GET /api/preset", func(w http.ResponseWriter, r *http.Request) {
		pp, pa, err := b.Preset(r.URL.Query().Get("kind"), r.URL.Query().Get("name"))
		if err != nil {
			fail(w, http.StatusNotFound, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"profile": pp, "amp": pa})
	})
	mux.HandleFunc("GET /api/yaml", func(w http.ResponseWriter, r *http.Request) {
		out, err := b.Export()
		if err != nil {
			fail(w, http.StatusInternalServerError, err)
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		io.WriteString(w, out)
	})

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if allowHost != nil && !allowHost(r.Host) {
			http.Error(w, "host refused", http.StatusForbidden)
			return
		}
		if o := r.Header.Get("Origin"); o != "" {
			if u, err := url.Parse(o); err != nil || u.Host != r.Host {
				http.Error(w, "origin refused", http.StatusForbidden)
				return
			}
		}
		mux.ServeHTTP(w, r)
	})
}

// loopbackHost accepts the host names of a loopback address: a page from another site that points its
// name to 127.0.0.1 (DNS rebinding) presents its own name in Host and is refused.
func loopbackHost(host string) bool {
	h, _, err := net.SplitHostPort(host)
	if err != nil {
		h = host
	}
	h = strings.Trim(h, "[]")
	return h == "localhost" || h == "127.0.0.1" || h == "::1"
}

// Serve listens on addr ("127.0.0.1:8080", or "127.0.0.1:0" for a free port) and serves the panel. It returns
// the URL of the page and the function that stops the server (safe to call several times).
//
// On a loopback address, requests whose host is not localhost, 127.0.0.1 or ::1 are refused (DNS rebinding).
// On any other address, nothing protects the panel: do not expose it on a network.
func Serve(addr string, b Backend) (pageURL string, stop func(), err error) {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return "", nil, err
	}
	var allow func(string) bool
	if ta, ok := ln.Addr().(*net.TCPAddr); ok && ta.IP.IsLoopback() {
		allow = loopbackHost
	}
	srv := &http.Server{Handler: handler(b, allow), ReadHeaderTimeout: 5 * time.Second}
	done := make(chan struct{})
	go func() { defer close(done); srv.Serve(ln) }()
	var once sync.Once
	return fmt.Sprintf("http://%s/", ln.Addr()), func() { once.Do(func() { srv.Close(); <-done }) }, nil
}

// serveMeters sends the measurements to the client as an event stream (Server-Sent Events): a JSON "data:" line
// per frame, until the client leaves. A slow client slows nothing down: it receives the current frame, not the backlog.
func serveMeters(w http.ResponseWriter, r *http.Request, b Metered) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "event stream not supported", http.StatusInternalServerError)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Accel-Buffering", "no") // no buffer in an nginx proxy
	io.WriteString(w, "retry: 1000\n\n")
	flusher.Flush()
	tick := time.NewTicker(meterInterval)
	defer tick.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-tick.C:
		}
		frame, ok := b.Meters()
		if !ok {
			continue
		}
		data, err := json.Marshal(frame)
		if err != nil { // a non-finite value: we skip the frame rather than cut the stream
			continue
		}
		if _, err := fmt.Fprintf(w, "data: %s\n\n", data); err != nil {
			return
		}
		flusher.Flush()
	}
}
