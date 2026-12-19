package panel

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// fake is a Backend that keeps what it is sent.
type fake struct {
	state    State
	applied  []State
	applyErr error
	exportOK bool
}

func (f *fake) Schema() Schema {
	s := NewSchema(44100, 2)
	s.Profiles, s.Amps = []string{"rock"}, []string{"clean"}
	s.FX = []FXSchema{{Name: "delay", Doc: "echo", Params: []Field{NumField("time", "time", "ms", 1, 2000, 350, true, false)}}}
	return s
}
func (f *fake) State() State { return f.state }
func (f *fake) Apply(s State) error {
	if f.applyErr != nil {
		return f.applyErr
	}
	f.applied = append(f.applied, s)
	f.state = s
	return nil
}
func (f *fake) Preset(kind, name string) (*Profile, *Amp, error) {
	switch {
	case kind == KindProfile && name == "rock":
		return &Profile{Bands: []Band{{Type: "gain", Gain: -3}}}, nil, nil
	case kind == KindAmp && name == "clean":
		return nil, &Amp{Drive: 4, Stages: 2}, nil
	}
	return nil, nil, errors.New("unknown")
}
func (f *fake) Export() (string, error) {
	if !f.exportOK {
		return "", errors.New("export impossible")
	}
	return "profiles:\n  rock: {}\n", nil
}

func do(h http.Handler, method, path, body string, hdr map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestHandlerRoutes(t *testing.T) {
	f := &fake{state: State{Kind: KindProfile, Name: "rock", Intensity: 1.5, FX: []FX{}}, exportOK: true}
	h := Handler(f)

	rec := do(h, "GET", "/", "", nil)
	if rec.Code != 200 || !strings.Contains(rec.Header().Get("Content-Type"), "text/html") || !strings.Contains(rec.Body.String(), "<title>") {
		t.Errorf("page: %d %q", rec.Code, rec.Header().Get("Content-Type"))
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Error("the page must not be cached: it changes with the program")
	}
	var sc Schema
	if err := json.Unmarshal(do(h, "GET", "/api/schema", "", nil).Body.Bytes(), &sc); err != nil || len(sc.FX) != 1 || sc.Profiles[0] != "rock" || sc.Rate != 44100 {
		t.Errorf("schema: %v %+v", err, sc)
	}
	var st State
	if err := json.Unmarshal(do(h, "GET", "/api/state", "", nil).Body.Bytes(), &st); err != nil || st.Name != "rock" || st.Intensity != 1.5 {
		t.Errorf("state: %v %+v", err, st)
	}
	var pr struct {
		Profile *Profile `json:"profile"`
		Amp     *Amp     `json:"amp"`
	}
	json.Unmarshal(do(h, "GET", "/api/preset?kind=profile&name=rock", "", nil).Body.Bytes(), &pr)
	if pr.Profile == nil || pr.Profile.Bands[0].Gain != -3 || pr.Amp != nil {
		t.Errorf("profile preset: %+v", pr)
	}
	json.Unmarshal(do(h, "GET", "/api/preset?kind=amp&name=clean", "", nil).Body.Bytes(), &pr)
	if pr.Amp == nil || pr.Amp.Drive != 4 {
		t.Errorf("amp preset: %+v", pr)
	}
	if rec := do(h, "GET", "/api/preset?kind=profile&name=nope", "", nil); rec.Code != 404 || !strings.Contains(rec.Body.String(), "unknown") {
		t.Errorf("unknown preset: %d %s", rec.Code, rec.Body)
	}
	if rec := do(h, "GET", "/api/yaml", "", nil); rec.Code != 200 || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/plain") || !strings.Contains(rec.Body.String(), "rock") {
		t.Errorf("yaml: %d %q", rec.Code, rec.Body)
	}
	f.exportOK = false
	if rec := do(h, "GET", "/api/yaml", "", nil); rec.Code != 500 || !strings.Contains(rec.Body.String(), "export impossible") {
		t.Errorf("yaml in error: %d %s", rec.Code, rec.Body)
	}
	for _, path := range []string{"/nowhere", "/api", "/index.html"} {
		if rec := do(h, "GET", path, "", nil); rec.Code != 404 {
			t.Errorf("%s: %d, want 404", path, rec.Code)
		}
	}
	if rec := do(h, "POST", "/api/state", `{}`, nil); rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST /api/state: %d", rec.Code)
	}
}

func TestHandlerPutState(t *testing.T) {
	f := &fake{}
	h := Handler(f)
	body := `{"kind":"amp","name":"clean","intensity":2,"bypass":true,"amp":{"drive":9,"stages":3,"bias":0.1,"bass":0,"mid":0,"treble":0,"cabinet":true,"output":-2},"fx":[{"name":"delay","enabled":true,"params":{"time":120}}]}`
	if rec := do(h, "PUT", "/api/state", body, nil); rec.Code != 200 {
		t.Fatalf("PUT: %d %s", rec.Code, rec.Body)
	}
	if len(f.applied) != 1 {
		t.Fatal("the state was not passed on")
	}
	got := f.applied[0]
	if got.Kind != KindAmp || got.Intensity != 2 || !got.Bypass || got.Amp.Drive != 9 || !got.Amp.Cabinet || got.FX[0].Params["time"] != 120 {
		t.Errorf("state received: %+v", got)
	}

	for name, tc := range map[string]struct {
		body string
		hdr  map[string]string
		code int
		want string
	}{
		"unknown field": {`{"kind":"none","intensity":1,"fx":[],"bogus":1}`, nil, 400, "bogus"},
		"broken json":   {`{`, nil, 400, ""},
		"wrong type":    {`{"kind":"none","intensity":"loud","fx":[]}`, nil, 400, "intensity"},
		"content-type":  {`{}`, map[string]string{"Content-Type": "text/plain"}, 415, "application/json"},
		"with charset":  {`{"kind":"none","intensity":1,"fx":[]}`, map[string]string{"Content-Type": "application/json; charset=utf-8"}, 200, ""},
	} {
		rec := do(h, "PUT", "/api/state", tc.body, tc.hdr)
		if rec.Code != tc.code || !strings.Contains(rec.Body.String(), tc.want) {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body)
		}
	}
	n := len(f.applied)
	f.applyErr = errors.New("gain out of bounds")
	rec := do(h, "PUT", "/api/state", `{"kind":"none","intensity":1,"fx":[]}`, nil)
	var e map[string]string
	json.Unmarshal(rec.Body.Bytes(), &e)
	if rec.Code != 400 || e["error"] != "gain out of bounds" || len(f.applied) != n {
		t.Errorf("host refusal: %d %s", rec.Code, rec.Body)
	}
	// a huge body is cut: the JSON does not end
	huge := `{"kind":"none","name":"` + strings.Repeat("x", 2<<20) + `","intensity":1,"fx":[]}`
	f.applyErr = nil
	if rec := do(h, "PUT", "/api/state", huge, nil); rec.Code != 400 {
		t.Errorf("body too big: %d", rec.Code)
	}
}

func TestHandlerRefusesForeignOrigin(t *testing.T) {
	h := Handler(&fake{})
	body := `{"kind":"none","intensity":1,"fx":[]}`
	if rec := do(h, "PUT", "/api/state", body, map[string]string{"Origin": "http://evil.example"}); rec.Code != 403 {
		t.Errorf("foreign origin: %d", rec.Code)
	}
	if rec := do(h, "GET", "/api/state", "", map[string]string{"Origin": "null"}); rec.Code != 403 {
		t.Errorf("null origin: %d", rec.Code)
	}
	if rec := do(h, "PUT", "/api/state", body, map[string]string{"Origin": "http://example.com"}); rec.Code != 200 { // httptest: Host = example.com
		t.Errorf("same origin: %d", rec.Code)
	}
}

func TestLoopbackHost(t *testing.T) {
	for _, host := range []string{"localhost:8080", "[::1]:9", "127.0.0.1", "127.0.0.1:1234"} {
		if !loopbackHost(host) {
			t.Errorf("%s must be accepted", host)
		}
	}
	for _, host := range []string{"evil.example:8080", "192.168.1.5:8080", "127.0.0.1.evil.example", "", "localhost.evil.example:80"} {
		if loopbackHost(host) {
			t.Errorf("%s must be refused", host)
		}
	}
}

// Serve: real listening on a free port, refusal of a foreign Host (DNS rebinding), clean and repeatable stop.
func TestServe(t *testing.T) {
	f := &fake{state: State{Kind: KindNone, Intensity: 1, FX: []FX{}}}
	url, stop, err := Serve("127.0.0.1:0", f)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(url, "http://127.0.0.1:") || !strings.HasSuffix(url, "/") {
		t.Errorf("url %q", url)
	}
	resp, err := http.Get(url + "api/state")
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("GET: %v %v", err, resp)
	}
	resp.Body.Close()

	req, _ := http.NewRequest("GET", url+"api/state", nil)
	req.Host = "evil.example:" + strings.Split(strings.TrimSuffix(url, "/"), ":")[2]
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 403 {
		t.Errorf("foreign host: %d, want 403", resp.StatusCode)
	}

	stop()
	stop() // no effect
	if _, err := http.Get(url + "api/state"); err == nil {
		t.Error("the server must be stopped")
	}
	if _, _, err := Serve("256.256.256.256:1", f); err == nil {
		t.Error("an invalid address must be an error")
	}
	// a port already taken
	_, stop2, err := Serve("127.0.0.1:0", f)
	if err != nil {
		t.Fatal(err)
	}
	defer stop2()
}

// The page reminds, next to the A/B checkbox, that levels are not equalized while the source level is unknown.
func TestPageHasTheABHint(t *testing.T) {
	body := do(Handler(&fake{}), "GET", "/", "", nil).Body.String()
	for _, want := range []string{`id="ab-hint"`, `state.kind !== "profile" || !!state.level`} {
		if !strings.Contains(body, want) {
			t.Errorf("%q missing from the page", want)
		}
	}
}

// The embedded page contains what is needed to display the measurements and plug into the event stream.
func TestPageHasTheMeters(t *testing.T) {
	body := do(Handler(&fake{}), "GET", "/", "", nil).Body.String()
	for _, want := range []string{`id="meters"`, `id="vu"`, `id="spectrum"`, `/api/meters`, "EventSource", "meterFreqs", `id="lufs-in-m"`} {
		if !strings.Contains(body, want) {
			t.Errorf("%q missing from the page", want)
		}
	}
}

// The schema offers the regulation's targets and ranges, and the page wires them to the state.
func TestSchemaAndPageCarryTheRegulation(t *testing.T) {
	h := Handler(&fake{})
	var sc Schema
	if err := json.Unmarshal(do(h, "GET", "/api/schema", "", nil).Body.Bytes(), &sc); err != nil {
		t.Fatal(err)
	}
	if len(sc.OutputLevels) == 0 || len(sc.OutputRanges) == 0 || sc.OutputRangeDefault <= 0 {
		t.Fatalf("schema without regulation choices: %v %v %v", sc.OutputLevels, sc.OutputRanges, sc.OutputRangeDefault)
	}
	for _, l := range sc.OutputLevels {
		if l >= 0 {
			t.Errorf("target %v LUFS is not negative", l)
		}
	}
	body := do(h, "GET", "/", "", nil).Body.String()
	for _, want := range []string{`id="out-lufs"`, `id="out-range"`, `id="reg"`, "outputLevels", "outputRangeDefault", "f.regulation", "state.outputLufs"} {
		if !strings.Contains(body, want) {
			t.Errorf("%q missing from the page", want)
		}
	}
}

// The state and the meter frame carry the regulation through JSON; a frame without it omits the field.
func TestRegulationJSON(t *testing.T) {
	var st State
	if err := json.Unmarshal([]byte(`{"kind":"none","fx":[],"outputLufs":-16,"outputRange":9}`), &st); err != nil || st.OutputLUFS != -16 || st.OutputRange != 9 {
		t.Errorf("%v %+v", err, st)
	}
	b, _ := json.Marshal(MeterFrame{Regulation: &Regulation{CorrectionDB: -1.5, RangeDB: 6}})
	if !strings.Contains(string(b), `"regulation":{"correctionDb":-1.5,"rangeDb":6}`) {
		t.Errorf("frame: %s", b)
	}
	b, _ = json.Marshal(MeterFrame{})
	if strings.Contains(string(b), "regulation") {
		t.Errorf("empty frame mentions the regulation: %s", b)
	}
}
