package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/loxq/audioprofile"
	"github.com/loxq/audioprofile/config"
	"github.com/loxq/audioprofile/live"
	"github.com/loxq/audioprofile/panel"
)

// ---------------------------------------------------------------- tools

type syncLog struct {
	mu   sync.Mutex
	msgs []string
}

func (l *syncLog) logf(format string, args ...any) {
	l.mu.Lock()
	l.msgs = append(l.msgs, fmt.Sprintf(format, args...))
	l.mu.Unlock()
}

func (l *syncLog) has(sub string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, m := range l.msgs {
		if strings.Contains(m, sub) {
			return true
		}
	}
	return false
}

func (l *syncLog) all() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Join(l.msgs, "\n")
}

func waitFor(t *testing.T, what string, timeout time.Duration, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(timeout); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if cond() {
			return
		}
	}
	t.Fatalf("deadline exceeded: %s", what)
}

// needFFmpeg skips the test if ffmpeg (with the mp3 encoder) is not installed: the end-to-end tests use it.
func needFFmpeg(t *testing.T) {
	t.Helper()
	path, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg missing")
	}
	out, _ := exec.Command(path, "-hide_banner", "-encoders").Output()
	if !bytes.Contains(out, []byte("libmp3lame")) {
		t.Skip("ffmpeg without libmp3lame")
	}
}

// makeTrack writes a synthetic mp3 (440 Hz sine, stereo, 44.1 kHz, 128 kb/s) and returns its path.
func makeTrack(t *testing.T, dir, name string, seconds int) string {
	t.Helper()
	p := filepath.Join(dir, name)
	out, err := exec.Command("ffmpeg", "-hide_banner", "-loglevel", "error", "-y", "-f", "lavfi",
		"-i", fmt.Sprintf("sine=frequency=440:duration=%d:sample_rate=44100", seconds),
		"-ac", "2", "-c:a", "libmp3lame", "-b:a", "128k", p).CombinedOutput()
	if err != nil {
		t.Fatalf("ffmpeg: %v\n%s", err, out)
	}
	return p
}

func writeFile(t *testing.T, dir, name, content string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

const profilesYAML = `profiles:
  quiet:
    bands:
      - {type: gain, gain: -12}
  loud:
    bands:
      - {type: gain, gain: -3}
`

// radioOptions: everything set for the tests (fast, without panel, without waiting).
func radioOptions(t *testing.T, playlist, output string, logf func(string, ...any)) options {
	return options{
		playlist: playlist, output: output, bitrate: "128k", rate: 44100, channels: 2, intensity: 1, loop: false,
		ffmpeg: "ffmpeg", iceName: "Test station", adminUser: "admin", adminPassword: "adminpw",
		retry: 50 * time.Millisecond, announceEvery: 20 * time.Millisecond, speed: 10, logf: logf,
	}
}

// decodeLevels decodes the mp3 received by Icecast and returns the RMS level (dBFS) of each half-second slice.
func decodeLevels(t *testing.T, mp3 []byte) []float64 {
	t.Helper()
	cmd := exec.Command("ffmpeg", "-hide_banner", "-loglevel", "error", "-i", "pipe:0", "-f", "s16le", "-ac", "1", "-ar", "44100", "pipe:1")
	cmd.Stdin = bytes.NewReader(mp3)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("decoding the received stream: %v", err)
	}
	const window = 44100 / 2
	var levels []float64
	for i := 0; i+window <= len(out)/2; i += window {
		var sum float64
		for j := i; j < i+window; j++ {
			v := float64(int16(binary.LittleEndian.Uint16(out[2*j:])))
			sum += v * v
		}
		levels = append(levels, 10*math.Log10(sum/window/32768/32768+1e-20))
	}
	return levels
}

func mean(v []float64) float64 {
	s := 0.0
	for _, x := range v {
		s += x
	}
	return s / float64(len(v))
}

// run starts the radio and cleans it up at the end of the test.
func run(t *testing.T, o options) *radio {
	t.Helper()
	r, err := start(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Stop)
	return r
}

// ---------------------------------------------------------------- end to end (ffmpeg)

// The full path: playlist → decoding → per-track profile → mp3 → Icecast, with the announcement of titles.
func TestRadioEndToEnd(t *testing.T) {
	needFFmpeg(t)
	dir := t.TempDir()
	makeTrack(t, dir, "t.mp3", 3)
	cfg := writeFile(t, dir, "settings.yaml", profilesYAML)
	pl := writeFile(t, dir, "playlist.txt", "#profile: quiet\nt.mp3 | Artist - Title A\n#profile: loud\nt.mp3 | Title B & co\n")
	ice := newFakeIcecast(t)
	var logs syncLog
	o := radioOptions(t, pl, ice.URL("/live"), logs.logf)
	o.config = cfg
	r := run(t, o)
	r.Wait()

	// the encoder introduced itself as an Icecast source
	srcs := ice.Sources()
	if len(srcs) != 1 {
		t.Fatalf("%d source connections\n%s", len(srcs), logs.all())
	}
	s := srcs[0]
	wantAuth := "Basic " + base64.StdEncoding.EncodeToString([]byte("source:hackme"))
	if s.Method != "PUT" || s.Path != "/live" || s.Header["authorization"] != wantAuth || s.Header["content-type"] != "audio/mpeg" || !strings.Contains(s.Header["ice-name"], "Test station") {
		t.Errorf("source request: %s %s %v", s.Method, s.Path, s.Header)
	}

	// two 3 s tracks: 6 s of sound, and the second is 9 dB louder (−12 dB then −3 dB)
	levels := decodeLevels(t, s.Body())
	if n := len(levels); n < 11 || n > 13 {
		t.Fatalf("%d slices of 0.5 s, want ~12 (6 s)\n%s", n, logs.all())
	}
	first, second := mean(levels[1:5]), mean(levels[7:11]) // away from the joins
	if d := second - first; math.Abs(d-9) > 1.5 {
		t.Errorf("the 2nd track is louder by %.1f dB, want 9 (quiet −12 dB, loud −3 dB); levels %v", d, levels)
	}

	// the titles were announced, in order, with the administration credentials (the 1st announcement had to be retried:
	// the encoder was not connected yet)
	var songs []string
	for _, a := range ice.Admin() {
		if !a.Accepted {
			continue
		}
		q, _ := url.ParseQuery(strings.TrimPrefix(a.Query, "/admin/metadata?"))
		wantAdmin := "Basic " + base64.StdEncoding.EncodeToString([]byte("admin:adminpw"))
		if a.Auth != wantAdmin || q.Get("mount") != "/live" || q.Get("mode") != "updinfo" {
			t.Errorf("annonce: %+v", a)
		}
		songs = append(songs, q.Get("song"))
	}
	if strings.Join(songs, "|") != "Artist - Title A|Title B & co" {
		t.Errorf("announced titles: %q\n%s", songs, logs.all())
	}
}

// A broken file does not cut the radio: it is reported, skipped, and neither announced nor processed.
func TestRadioSkipsABrokenTrack(t *testing.T) {
	needFFmpeg(t)
	dir := t.TempDir()
	makeTrack(t, dir, "t.mp3", 2)
	writeFile(t, dir, "broken.mp3", "this is not an mp3")
	pl := writeFile(t, dir, "playlist.txt", "t.mp3 | Before\nbroken.mp3 | Broken\nmissing.mp3 | Missing\nt.mp3 | After\n")
	ice := newFakeIcecast(t)
	var logs syncLog
	r := run(t, radioOptions(t, pl, ice.URL("/live"), logs.logf))
	r.Wait()

	if !logs.has("track skipped") || !logs.has("missing.mp3") || !logs.has("broken.mp3") {
		t.Errorf("the broken tracks must be reported:\n%s", logs.all())
	}
	if n := len(decodeLevels(t, ice.Sources()[0].Body())); n < 7 || n > 9 { // 2 × 2 s
		t.Errorf("%d slices, want ~8: the two good tracks must go through", n)
	}
	for _, a := range ice.Admin() {
		if strings.Contains(a.Query, "Cass") || strings.Contains(a.Query, "Absent") {
			t.Errorf("a broken track must not be announced: %s", a.Query)
		}
	}
}

// An unknown profile in the list is reported, and the chain keeps the profile in place.
func TestRadioUnknownProfileKeepsThePrevious(t *testing.T) {
	needFFmpeg(t)
	dir := t.TempDir()
	makeTrack(t, dir, "t.mp3", 2)
	cfg := writeFile(t, dir, "settings.yaml", profilesYAML)
	pl := writeFile(t, dir, "playlist.txt", "#profile: quiet\nt.mp3 | A\n#profile: metal\nt.mp3 | B\n")
	ice := newFakeIcecast(t)
	var logs syncLog
	o := radioOptions(t, pl, ice.URL("/live"), logs.logf)
	o.config = cfg
	r := run(t, o)
	r.Wait()
	if !logs.has(`profile "metal" ignored`) {
		t.Errorf("the unknown profile must be reported:\n%s", logs.all())
	}
	levels := decodeLevels(t, ice.Sources()[0].Body())
	if d := mean(levels[5:7]) - mean(levels[1:3]); math.Abs(d) > 1.5 { // same level: the quiet profile stayed
		t.Errorf("the level changed by %.1f dB despite the refused profile; %v", d, levels)
	}
}

// If Icecast cuts the connection, the encoder is restarted and the broadcast resumes, without the radio stopping.
func TestRadioRestartsTheEncoder(t *testing.T) {
	needFFmpeg(t)
	dir := t.TempDir()
	makeTrack(t, dir, "t.mp3", 3)
	pl := writeFile(t, dir, "playlist.txt", "t.mp3 | Boucle\n")
	ice := newFakeIcecast(t)
	ice.dropFirstAfter = 20000
	var logs syncLog
	o := radioOptions(t, pl, ice.URL("/live"), logs.logf)
	o.loop = true // the radio does not stop by itself
	r := run(t, o)

	waitFor(t, "a second source connection", 20*time.Second, func() bool {
		s := ice.Sources()
		return len(s) >= 2 && len(s[1].Body()) > 30000
	})
	r.Stop()
	if !logs.has("encoder stopped") {
		t.Errorf("the encoder stopping must be reported:\n%s", logs.all())
	}
	if n := len(decodeLevels(t, ice.Sources()[1].Body())); n < 2 {
		t.Errorf("the resumption must contain decodable sound (%d slices)", n)
	}
}

// With the panel, a setting made during the broadcast changes the sound going to Icecast.
func TestRadioPanelTunesTheOutgoingStream(t *testing.T) {
	needFFmpeg(t)
	dir := t.TempDir()
	makeTrack(t, dir, "t.mp3", 3)
	pl := writeFile(t, dir, "playlist.txt", "t.mp3 | Boucle\n")
	ice := newFakeIcecast(t)
	var logs syncLog
	o := radioOptions(t, pl, ice.URL("/live"), logs.logf)
	o.loop, o.panel = true, "127.0.0.1:0"
	r := run(t, o)
	if !strings.HasPrefix(r.PanelURL, "http://127.0.0.1:") {
		t.Fatalf("panneau: %q", r.PanelURL)
	}
	body := func() []byte {
		s := ice.Sources()
		if len(s) == 0 {
			return nil
		}
		return s[0].Body()
	}
	waitFor(t, "one second of sound", 20*time.Second, func() bool { return len(body()) > 16000 })

	state := `{"kind":"profile","name":"reglage","intensity":1,"bypass":false,
	  "profile":{"bands":[{"type":"gain","freq":0,"gain":-12,"q":0,"order":0}],"compression":null,"saturation":null,"multiband":null,"width":0,"limiter":null},"fx":[]}`
	req, _ := http.NewRequest("PUT", r.PanelURL+"api/state", strings.NewReader(state))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("PUT: %v %v", err, resp)
	}
	resp.Body.Close()
	before := len(body())
	waitFor(t, "two seconds of sound after the setting", 20*time.Second, func() bool { return len(body()) > before+40000 })
	r.Stop()

	levels := decodeLevels(t, body())
	early, late := mean(levels[1:2]), mean(levels[len(levels)-3:len(levels)-1])
	if d := late - early; math.Abs(d+12) > 2 {
		t.Errorf("the −12 dB setting gives %.1f dB; levels %v", d, levels)
	}
}

// -ceiling reaches the stream sent to Icecast: the same track comes out much lower with a ceiling at -30 dBFS.
func TestRadioCeiling(t *testing.T) {
	needFFmpeg(t)
	dir := t.TempDir()
	makeTrack(t, dir, "t.mp3", 2)
	pl := writeFile(t, dir, "playlist.txt", "t.mp3 | A\n")
	level := func(ceiling float64) float64 {
		ice := newFakeIcecast(t)
		var logs syncLog
		o := radioOptions(t, pl, ice.URL("/live"), logs.logf)
		o.ceiling = ceiling
		r := run(t, o)
		r.Wait()
		levels := decodeLevels(t, ice.Sources()[0].Body())
		return mean(levels[1 : len(levels)-1])
	}
	free, capped := level(0), level(-30)
	if capped > -32 || free-capped < 6 {
		t.Errorf("level %.1f dBFS without ceiling, %.1f with a ceiling at -30", free, capped)
	}
}

// ---------------------------------------------------------------- units: schedule, source, announcements

// ---------------------------------------------------------------- the list

func TestParsePlaylist(t *testing.T) {
	text := `# the morning list
#profile: radio-talk
news.mp3 | The news
 column.mp3

#PROFILE:   radio-hits
/abs/music.mp3 | Artist - Title | with a bar
#note: any comment
#profile:
end.wav
`
	tracks, err := parsePlaylist(strings.NewReader(text), "/radio")
	if err != nil {
		t.Fatal(err)
	}
	want := []Track{
		{Path: "/radio/news.mp3", Title: "The news", Profile: "radio-talk"},
		{Path: "/radio/column.mp3", Title: "column", Profile: "radio-talk"},
		{Path: "/abs/music.mp3", Title: "Artist - Title | with a bar", Profile: "radio-hits"},
		{Path: "/radio/end.wav", Title: "end", Profile: ""},
	}
	if len(tracks) != len(want) {
		t.Fatalf("%d tracks: %+v", len(tracks), tracks)
	}
	for i := range want {
		if tracks[i] != want[i] {
			t.Errorf("track %d: %+v, want %+v", i, tracks[i], want[i])
		}
	}
	for name, text := range map[string]string{"empty": "", "only comments": "# nothing\n#profile: x\n", "empty path": " | title\n"} {
		if _, err := parsePlaylist(strings.NewReader(text), "."); err == nil {
			t.Errorf("%s: must fail", name)
		}
	}
}

func TestPlaylistScheduler(t *testing.T) {
	tracks := []Track{{Path: "a"}, {Path: "b"}}
	var got []string
	once := &playlistScheduler{tracks: tracks}
	for {
		tr, ok := once.Next(context.Background())
		if !ok {
			break
		}
		got = append(got, tr.Path)
	}
	if strings.Join(got, "") != "ab" {
		t.Errorf("without loop: %v", got)
	}
	looping := &playlistScheduler{tracks: tracks, loop: true}
	got = nil
	for i := 0; i < 5; i++ {
		tr, _ := looping.Next(context.Background())
		got = append(got, tr.Path)
	}
	if strings.Join(got, "") != "ababa" {
		t.Errorf("looping: %v", got)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, ok := looping.Next(ctx); ok {
		t.Error("after cancellation, there is nothing left to play")
	}
}

// fakeOpener serves in-memory tracks, or an error.
func fakeOpener(tracks map[string][]byte, closeErr map[string]error) opener {
	return func(ctx context.Context, path string) (io.ReadCloser, error) {
		data, ok := tracks[path]
		if !ok {
			return nil, errors.New("file not found")
		}
		return &fakeTrack{Reader: bytes.NewReader(data), err: closeErr[path]}, nil
	}
}

type fakeTrack struct {
	*bytes.Reader
	err error
}

func (f *fakeTrack) Close() error { return f.err }

func readAll(t *testing.T, r io.Reader) []byte {
	t.Helper()
	b, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// The tracks are chained without gap or duplicate, each is announced before its first byte, tracks that do not open
// are skipped, and an incomplete frame at the end of a track is dropped to keep alignment.
func TestTrackSourceChainsTracks(t *testing.T) {
	data := map[string][]byte{
		"a": {1, 1, 1, 1, 2, 2, 2, 2},
		"b": {3, 3, 3, 3, 4, 4, 4, 4, 5, 5}, // 10 bytes: the last frame is incomplete (2 bytes)
		"c": {6, 6, 6, 6},
	}
	var logs syncLog
	var started []string
	src := &trackSource{
		ctx:       context.Background(),
		sched:     &playlistScheduler{tracks: []Track{{Path: "a", Title: "A"}, {Path: "absent", Title: "X"}, {Path: "b", Title: "B"}, {Path: "c", Title: "C"}}},
		open:      fakeOpener(data, map[string]error{"c": errors.New("decoder broken")}),
		frameSize: 4,
		onTrack:   func(tr Track) { started = append(started, tr.Title) },
		logf:      logs.logf,
	}
	got := readAll(t, src)
	want := []byte{1, 1, 1, 1, 2, 2, 2, 2, 3, 3, 3, 3, 4, 4, 4, 4, 6, 6, 6, 6}
	if !bytes.Equal(got, want) {
		t.Errorf("stream %v, want %v", got, want)
	}
	if strings.Join(started, ",") != "A,B,C" {
		t.Errorf("announcements: %v (the missing track is not announced)", started)
	}
	if !logs.has("track skipped (absent)") || !logs.has("decoding c: decoder broken") {
		t.Errorf("logs:\n%s", logs.all())
	}
}

// onTrack is called before the first byte of the track, never after.
func TestTrackSourceAnnouncesBeforeTheFirstByte(t *testing.T) {
	var order []string
	src := &trackSource{
		ctx:       context.Background(),
		sched:     &playlistScheduler{tracks: []Track{{Path: "a", Title: "A"}, {Path: "b", Title: "B"}}},
		open:      fakeOpener(map[string][]byte{"a": {1, 1, 1, 1}, "b": {2, 2, 2, 2}}, nil),
		frameSize: 4, logf: func(string, ...any) {},
	}
	src.onTrack = func(tr Track) { order = append(order, "start "+tr.Title) }
	buf := make([]byte, 4)
	for i := 0; i < 2; i++ {
		if _, err := io.ReadFull(src, buf); err != nil {
			t.Fatal(err)
		}
		order = append(order, fmt.Sprint("byte ", buf[0]))
	}
	if got := strings.Join(order, ", "); got != "start A, byte 1, start B, byte 2" {
		t.Errorf("ordre: %s", got)
	}
}

func TestTrackSourceStopsOnCancelAndWhenEmpty(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	src := &trackSource{ctx: ctx, frameSize: 4, logf: func(string, ...any) {},
		sched: &playlistScheduler{tracks: []Track{{Path: "a"}}, loop: true}, open: fakeOpener(map[string][]byte{"a": {1, 1, 1, 1}}, nil)}
	buf := make([]byte, 4)
	if _, err := io.ReadFull(src, buf); err != nil {
		t.Fatal(err)
	}
	cancel()
	if _, err := src.Read(buf); err != io.EOF {
		t.Errorf("after cancellation: %v, want io.EOF", err)
	}
	// a list in which no track opens ends instead of spinning idle
	empty := &trackSource{ctx: context.Background(), frameSize: 4, logf: func(string, ...any) {},
		sched: &playlistScheduler{tracks: []Track{{Path: "x"}, {Path: "y"}}}, open: fakeOpener(nil, nil)}
	if got := readAll(t, empty); len(got) != 0 {
		t.Errorf("%d bytes", len(got))
	}
}

func TestPacedReader(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// 0.5 s of sound at 10 times real time: ~50 ms
	r := newPacedReader(ctx, bytes.NewReader(make([]byte, 44100*4)), 44100, 2, 10)
	start := time.Now()
	buf := make([]byte, 44100*4/2)
	if _, err := io.ReadFull(r, buf); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d < 40*time.Millisecond || d > 400*time.Millisecond {
		t.Errorf("0.5 s at ×10 took %v, want ~50 ms", d)
	}
	cancel()
	if _, err := r.Read(buf); err != io.EOF {
		t.Errorf("after cancellation: %v, want io.EOF", err)
	}
}

// Regression: once the context is cancelled, the source must really stop, even when the delivery deadline has
// already passed (a select may then pick the deadline every time, and io.ReadFull ignores an io.EOF that accompanies
// a complete block).
func TestPacedReaderStopsAfterCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	r := newPacedReader(ctx, &loopOf{data: make([]byte, 400)}, 44100, 2, 1000)
	buf := make([]byte, 3528)
	if _, err := io.ReadFull(r, buf); err != nil {
		t.Fatal(err)
	}
	cancel()
	for i := 0; i < 200; i++ {
		if _, err := io.ReadFull(r, buf); err == nil {
			t.Fatalf("read %d succeeded after cancellation", i)
		}
	}
}

// loopOf reads data in a loop.
type loopOf struct {
	data []byte
	pos  int
}

func (l *loopOf) Read(p []byte) (int, error) {
	n := 0
	for n < len(p) {
		c := copy(p[n:], l.data[l.pos:])
		n += c
		l.pos = (l.pos + c) % len(l.data)
	}
	return n, nil
}

func TestParseIcecastURL(t *testing.T) {
	tg, ok := parseIcecastURL("icecast://source:pw@radio.example:8000/live.mp3")
	if !ok || tg.baseURL != "http://radio.example:8000" || tg.mount != "/live.mp3" {
		t.Errorf("%+v %v", tg, ok)
	}
	if tg, ok = parseIcecastURL("icecast+tls://source:pw@radio.example/live"); !ok || tg.baseURL != "https://radio.example" {
		t.Errorf("tls: %+v %v", tg, ok)
	}
	for _, out := range []string{"output.mp3", "/tmp/output.mp3", "http://radio.example/live", "icecast://", "icecast://host"} {
		if _, ok := parseIcecastURL(out); ok {
			t.Errorf("%q is not an Icecast output", out)
		}
	}
}

func TestAdminClientUpdateSong(t *testing.T) {
	var got struct {
		path, user, pass string
		query            url.Values
	}
	status, body := 200, "<iceresponse><message>Metadata update successful</message><return>1</return></iceresponse>"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got.path, got.query = r.URL.Path, r.URL.Query()
		got.user, got.pass, _ = r.BasicAuth()
		w.WriteHeader(status)
		io.WriteString(w, body)
	}))
	defer srv.Close()
	a := newAdminClient(icecastTarget{baseURL: srv.URL, mount: "/live"}, "admin", "pw")

	if err := a.UpdateSong(context.Background(), "Beyoncé & Jay-Z = 100 %"); err != nil {
		t.Fatal(err)
	}
	if got.path != "/admin/metadata" || got.user != "admin" || got.pass != "pw" ||
		got.query.Get("mount") != "/live" || got.query.Get("mode") != "updinfo" || got.query.Get("song") != "Beyoncé & Jay-Z = 100 %" {
		t.Errorf("request: %+v", got)
	}
	status = 400
	if err := a.UpdateSong(context.Background(), "x"); err == nil || !strings.Contains(err.Error(), "400") {
		t.Errorf("400: %v", err)
	}
	status, body = 200, "<iceresponse><message>No such mount</message><return>0</return></iceresponse>"
	if err := a.UpdateSong(context.Background(), "x"); err == nil || !strings.Contains(err.Error(), "refused") {
		t.Errorf("return 0: %v", err)
	}
	srv.Close()
	if err := a.UpdateSong(context.Background(), "x"); err == nil {
		t.Error("server stopped: must fail")
	}
}

func TestEncoderArgs(t *testing.T) {
	o := options{rate: 48000, channels: 1, bitrate: "96k", iceName: "My radio", output: "icecast://source:pw@h:8000/live"}
	got := strings.Join(o.encoderArgs(), " ")
	for _, want := range []string{"-f s16le -ar 48000 -ac 1 -i pipe:0", "-c:a libmp3lame -b:a 96k", "-content_type audio/mpeg", "-ice_name My radio", "-f mp3 icecast://source:pw@h:8000/live"} {
		if !strings.Contains(got, want) {
			t.Errorf("%q missing from %q", want, got)
		}
	}
	o.output = "output.mp3" // a file: the Icecast options make no sense
	got = strings.Join(o.encoderArgs(), " ")
	if strings.Contains(got, "ice_name") || strings.Contains(got, "content_type") || !strings.HasSuffix(got, "-f mp3 output.mp3") {
		t.Errorf("file output: %q", got)
	}
}

// applyProfile: an identical profile costs nothing, an unknown profile leaves the previous one, "" removes the processing.
func TestApplyProfile(t *testing.T) {
	cfgFile := writeFile(t, t.TempDir(), "settings.yaml", profilesYAML)
	var cfgErr error
	r := &radio{o: options{profile: "quiet", logf: func(string, ...any) {}}}
	r.cfg, cfgErr = loadTestConfig(cfgFile)
	if cfgErr != nil {
		t.Fatal(cfgErr)
	}
	r.pl = live.Pipeline{Profile: "quiet", Intensity: 1, Rate: 44100, Channels: 2}
	build, err := r.pl.Build(r.cfg)
	if err != nil {
		t.Fatal(err)
	}
	in := bytes.Repeat([]byte{0x40, 0x1f}, 44100*2) // 1 s of stereo at 8000
	r.sw = audioprofile.NewSwitcher(bytes.NewReader(in), 44100, 2, build)
	r.current = "quiet"

	if err := r.applyProfile("quiet"); err != nil {
		t.Errorf("identical profile: %v", err)
	}
	if err := r.applyProfile("metal"); err == nil || r.current != "quiet" {
		t.Errorf("unknown profile: %v, profile in place %q", err, r.current)
	}
	if err := r.applyProfile("loud"); err != nil || r.current != "loud" {
		t.Errorf("loud: %v %q", err, r.current)
	}
	if err := r.applyProfile(""); err != nil || r.current != "" {
		t.Errorf("without processing: %v %q", err, r.current)
	}
}

func TestStartErrors(t *testing.T) {
	dir := t.TempDir()
	good := writeFile(t, dir, "playlist.txt", "a.mp3\n")
	empty := writeFile(t, dir, "empty.txt", "# nothing\n")
	cfg := writeFile(t, dir, "settings.yaml", profilesYAML)
	base := options{playlist: good, output: "sortie.mp3", bitrate: "128k", rate: 44100, channels: 2, intensity: 1,
		ffmpeg: os.Args[0]} // an executable that exists: only the validation is at stake, nothing is launched
	for name, tc := range map[string]struct {
		mod  func(*options)
		want string
	}{
		"frequency":       {func(o *options) { o.rate = 0 }, "-rate"},
		"canaux":          {func(o *options) { o.channels = 0 }, "-channels"},
		"without output":  {func(o *options) { o.output = "" }, "-output"},
		"missing ffmpeg":  {func(o *options) { o.ffmpeg = "/nowhere/ffmpeg" }, "ffmpeg not found"},
		"missing list":    {func(o *options) { o.playlist = "/nowhere/list.txt" }, "list.txt"},
		"empty list":      {func(o *options) { o.playlist = empty }, "no track"},
		"unknown profile": {func(o *options) { o.profile = "metal" }, `unknown profile "metal"`},
		"invalid effect":  {func(o *options) { o.fx = []string{"reverb:room=3"} }, "room must be in"},
		"missing config":  {func(o *options) { o.config = "/nowhere/missing.yaml" }, "missing.yaml"},
		"panel address":   {func(o *options) { o.config, o.panel = cfg, "256.256.256.256:1" }, "256.256.256.256"},
	} {
		o := base
		tc.mod(&o)
		r, err := start(context.Background(), o)
		if err == nil {
			r.Stop()
			t.Errorf("%s: must fail", name)
			continue
		}
		if !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", name, err, tc.want)
		}
	}
}

func loadTestConfig(path string) (*config.Config, error) { return config.Load(path) }

// With the panel, the measurements cover the stream going to Icecast: the input is the decoded sound, the output the processed sound.
func TestRadioPanelMetersTheOutgoingStream(t *testing.T) {
	needFFmpeg(t)
	dir := t.TempDir()
	makeTrack(t, dir, "t.mp3", 3)
	pl := writeFile(t, dir, "playlist.txt", "t.mp3 | Boucle\n")
	ice := newFakeIcecast(t)
	o := radioOptions(t, pl, ice.URL("/live"), func(string, ...any) {})
	o.loop, o.panel = true, "127.0.0.1:0"
	r := run(t, o)
	size := func() int {
		s := ice.Sources()
		if len(s) == 0 {
			return 0
		}
		return len(s[0].Body())
	}
	waitFor(t, "one second of sound", 20*time.Second, func() bool { return size() > 16000 })

	state := `{"kind":"profile","name":"reglage","intensity":1,"bypass":false,
	  "profile":{"bands":[{"type":"gain","freq":0,"gain":-12,"q":0,"order":0}],"compression":null,"saturation":null,"multiband":null,"width":0,"limiter":null},"fx":[]}`
	req, _ := http.NewRequest("PUT", r.PanelURL+"api/state", strings.NewReader(state))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("PUT: %v %v", err, resp)
	}
	resp.Body.Close()
	before := size()
	waitFor(t, "one second of sound after the setting", 20*time.Second, func() bool { return size() > before+16000 })

	sse, err := http.Get(r.PanelURL + "api/meters")
	if err != nil {
		t.Fatal(err)
	}
	defer sse.Body.Close()
	var f panel.MeterFrame
	br := bufio.NewReader(sse.Body)
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		if data, ok := strings.CutPrefix(line, "data: "); ok {
			json.Unmarshal([]byte(data), &f)
			if f.In.PeakDB[0] > -60 { // the stream has started
				break
			}
		}
	}
	// the lavfi sine is at −18 dBFS, and the mono to stereo conversion lowers it by 3 dB: ~−21 dBFS. After −12 dB, the
	// output is ~12 dB lower than the input
	if math.Abs(f.In.PeakDB[0]+21) > 1.5 {
		t.Errorf("input: %.1f dBFS, want ~−21", f.In.PeakDB[0])
	}
	if d := f.Out.PeakDB[0] - f.In.PeakDB[0]; math.Abs(d+12) > 1.5 {
		t.Errorf("output − input gap: %.1f dB, want −12", d)
	}
	if len(f.Out.Spectrum) != 64 || len(f.Curve) != 64 {
		t.Errorf("%d bands, %d curve points", len(f.Out.Spectrum), len(f.Curve))
	}
}

// With -out-lufs, two shows whose profiles differ by 9 dB come out at the same level, and the change of profile carries
// the correction over. (Without it, the 2nd track is 9 dB louder: TestRadioEndToEnd.)
func TestRadioOutLUFS(t *testing.T) {
	needFFmpeg(t)
	dir := t.TempDir()
	makeTrack(t, dir, "t.mp3", 60)
	cfg := writeFile(t, dir, "settings.yaml", profilesYAML)
	pl := writeFile(t, dir, "playlist.txt", "#profile: quiet\nt.mp3 | A\n#profile: loud\nt.mp3 | B\n")
	ice := newFakeIcecast(t)
	var logs syncLog
	o := radioOptions(t, pl, ice.URL("/live"), logs.logf)
	o.config, o.outLUFS, o.outRange = cfg, -24, 12
	r := run(t, o)
	if r.pl.OutputLUFS != -24 || r.pl.LevelState == nil {
		t.Fatalf("the regulation is not wired into the pipeline: %+v", r.pl)
	}
	r.Wait()

	levels := decodeLevels(t, ice.Sources()[0].Body()) // one slice per 0.5 s
	if n := len(levels); n < 235 || n > 245 {
		t.Fatalf("%d slices of 0.5 s, want ~240 (120 s)\n%s", n, logs.all())
	}
	first, second := mean(levels[90:118]), mean(levels[210:238]) // the last 14 s of each track
	t.Logf("end of track 1: %.2f dBFS, end of track 2: %.2f dBFS", first, second)
	if d := second - first; math.Abs(d) > 1.5 {
		t.Errorf("the tracks end %.1f dB apart, want the same level (the profiles differ by 9 dB)", d)
	}
	// decodeLevels gives an RMS level, which is the loudness minus 3.01 dB for a sine (the same on both channels)
	if want := -24 - 3.01; math.Abs(second-want) > 0.7 {
		t.Errorf("end of track 2 at %.2f dBFS RMS, want about %.2f (the target, −24 LUFS)", second, want)
	}
	// the join of the two shows (at 60 s = slice 120): no jump of the size of the profile change (9 dB)
	if d := math.Abs(mean(levels[122:126]) - mean(levels[114:118])); d > 6 {
		t.Errorf("the join of the shows moves the level by %.1f dB", d)
	}
}

func TestRadioOutLUFSRefusedOutOfBounds(t *testing.T) {
	needFFmpeg(t)
	dir := t.TempDir()
	makeTrack(t, dir, "t.mp3", 1)
	pl := writeFile(t, dir, "playlist.txt", "t.mp3 | A\n")
	o := radioOptions(t, pl, "out.mp3", func(string, ...any) {})
	o.outLUFS = 5
	if _, err := start(context.Background(), o); err == nil || !strings.Contains(err.Error(), "output loudness") {
		t.Errorf("start with -out-lufs 5: %v", err)
	}
}
