package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/loxq/audioprofile"
	"github.com/loxq/audioprofile/config"
	"github.com/loxq/audioprofile/live"
	"github.com/loxq/audioprofile/panel"
)

// options configures the radio.
type options struct {
	playlist string // track list file (see parsePlaylist)
	output   string // where the encoder sends the sound: icecast://source:pw@host:8000/mount, or a file
	bitrate  string // mp3 bitrate of the encoder
	rate     int    // sample rate of the processed stream
	channels int    // number of channels of the processed stream

	config    string   // YAML settings file (optional): custom profiles
	profile   string   // default profile; empty: no processing
	intensity float64  // intensity of the profile
	level     float64  // loudness of the files (LUFS), preserved by the profiles; 0: not compensated
	ceiling   float64  // output ceiling (dBFS), for headroom before encoding; 0: no ceiling added
	outLUFS   float64  // loudness regulated at the output (LUFS), whatever the track and the profile; 0: not regulated
	outRange  float64  // correction range of the regulation, in dB around its starting gain; 0: 6
	fx        []string // effects after the profile, in the format of fx.Parse
	panel     string   // address of the tuning panel (loopback); empty: no panel
	loop      bool     // replay the list when it is finished

	ffmpeg        string // ffmpeg program
	iceName       string // station name, announced by the encoder to Icecast
	adminUser     string // Icecast administration: to announce the current title
	adminPassword string // empty: no announcement
	retry         time.Duration
	announceEvery time.Duration // pause between two attempts to announce the title; <= 0: half a second
	speed         float64       // 1 = real time; more: for tests

	hooks hooks // your own scheduler and decoder, in place of the list and ffmpeg
	logf  func(format string, args ...any)
}

// hooks are the two places where your program plugs in: what is broadcast next, and how it is decoded.
// A nil field takes the example's value (the -playlist list, the ffmpeg decoder).
type hooks struct {
	sched scheduler
	open  opener
}

// radio is the running chain: scheduler → decoder → processing → encoder → Icecast.
type radio struct {
	o        options
	ctx      context.Context
	cancel   context.CancelFunc
	cfg      *config.Config
	pl       live.Pipeline
	sw       *audioprofile.Switcher
	out      io.Reader   // the processed stream read by the encoder: the Switcher, or the measured Switcher
	tuner    *live.Tuner // non-nil if the panel is open
	admin    *adminClient
	frame    int
	done     chan struct{}
	stopPane func()
	wg       sync.WaitGroup
	stopOnce sync.Once

	PanelURL string // the address of the panel (empty without a panel)

	mu      sync.Mutex
	current string // profile in place

	annMu  sync.Mutex
	annSeq int // number of the last announcement: an older announcement is no longer retried
}

// start builds the whole chain and starts it. It runs until Stop, or until the end of the list if it does not loop.
func start(parent context.Context, o options) (*radio, error) {
	if o.rate <= 0 || o.channels < 1 {
		return nil, fmt.Errorf("-rate and -channels must be positive (got %d and %d)", o.rate, o.channels)
	}
	if o.output == "" {
		return nil, errors.New("-output is required (icecast://source:password@host:8000/mount, or an .mp3 file)")
	}
	if o.speed <= 0 {
		o.speed = 1
	}
	if o.logf == nil {
		o.logf = func(string, ...any) {}
	}
	if o.retry <= 0 {
		o.retry = 3 * time.Second
	}
	if o.ffmpeg == "" {
		o.ffmpeg = "ffmpeg"
	}
	if _, err := exec.LookPath(o.ffmpeg); err != nil {
		return nil, fmt.Errorf("ffmpeg not found (%w): it encodes the processed stream", err)
	}

	// 1. what is broadcast: the list (or your scheduler) and the decoder
	sched, open := o.hooks.sched, o.hooks.open
	if sched == nil {
		f, err := os.Open(o.playlist)
		if err != nil {
			return nil, err
		}
		tracks, err := parsePlaylist(f, filepath.Dir(o.playlist))
		f.Close()
		if err != nil {
			return nil, fmt.Errorf("%s: %w", o.playlist, err)
		}
		sched = &playlistScheduler{tracks: tracks, loop: o.loop}
	}
	if open == nil {
		open = ffmpegOpener(o.ffmpeg, o.rate, o.channels)
	}

	// 2. the processing: the default profile, checked before starting
	cfg, err := config.Load(o.config) // "": the default values
	if err != nil {
		return nil, err
	}
	pl := live.Pipeline{Level: o.level, Ceiling: o.ceiling, Profile: o.profile, Intensity: o.intensity, Rate: o.rate, Channels: o.channels, FX: o.fx}
	if o.outLUFS != 0 {
		// one state for the whole broadcast: at each change of show, the new chain carries on from the correction reached
		// (every Pipeline copied from pl below shares it), so that the level does not jump at the profile change
		pl.OutputLUFS, pl.OutputRangeDB, pl.LevelState = o.outLUFS, o.outRange, &audioprofile.LevelState{}
	}
	build, err := pl.Build(cfg)
	if err != nil {
		return nil, err
	}

	ctx, cancel := context.WithCancel(parent)
	r := &radio{o: o, ctx: ctx, cancel: cancel, cfg: cfg, pl: pl, frame: o.channels * 2, done: make(chan struct{}), current: o.profile}

	// 3. the source: the tracks chained together, delivered at real-time speed, in a Switcher that allows changing
	// profile without a click (at a change of show, for example)
	tracks := &trackSource{ctx: ctx, sched: sched, open: open, frameSize: r.frame, onTrack: r.trackStarted, logf: o.logf}
	paced := newPacedReader(ctx, tracks, o.rate, o.channels, o.speed)
	// with the panel, measurements before and after the chain: VU meters, loudness and spectrum of the stream going to Icecast
	var src io.Reader = paced
	var meterIn, meterOut *audioprofile.Meter
	if o.panel != "" {
		meterIn, meterOut = audioprofile.NewMeter(o.rate, o.channels), audioprofile.NewMeter(o.rate, o.channels)
		src = meterIn.Wrap(paced)
	}
	r.sw = audioprofile.NewSwitcher(src, o.rate, o.channels, build)
	r.out = r.sw // what the encoder reads
	if meterOut != nil {
		r.out = meterOut.Wrap(r.sw)
	}

	// 4. the tuning tools, to keep during development
	if o.panel != "" {
		if r.tuner, err = live.NewTuner(cfg, pl, r.sw); err != nil {
			cancel()
			return nil, err
		}
		r.tuner.SetMeters(meterIn, meterOut)
		url, stop, err := panel.Serve(o.panel, r.tuner)
		if err != nil {
			cancel()
			return nil, err
		}
		r.PanelURL, r.stopPane = url, stop
		o.logf("tuning panel: %s", url)
	}

	// 5. the announcement of titles
	if target, ok := parseIcecastURL(o.output); ok && o.adminPassword != "" {
		r.admin = newAdminClient(target, o.adminUser, o.adminPassword)
	}

	r.wg.Add(1)
	go func() { defer r.wg.Done(); defer close(r.done); r.run() }()
	return r, nil
}

// Wait waits for the end of the broadcast: the list is finished (without a loop), or Stop was called.
func (r *radio) Wait() { <-r.done }

// Stop stops everything and waits for the processes and goroutines to end.
func (r *radio) Stop() {
	r.stopOnce.Do(func() {
		r.cancel()
		if r.stopPane != nil {
			r.stopPane()
		}
		r.wg.Wait()
	})
}

// trackStarted is called when a track starts entering the chain: this is where the schedule acts on the sound
// (profile) and on the display (title).
func (r *radio) trackStarted(t Track) {
	r.o.logf("now playing: %s", t.Title)
	profile := t.Profile
	if profile == "" {
		profile = r.o.profile
	}
	if err := r.applyProfile(profile); err != nil {
		r.o.logf("profile %q ignored, the previous one stays: %v", profile, err)
	}
	if r.admin != nil {
		r.announce(t.Title)
	}
}

// Icecast does not know the mount point yet when the first track starts (the encoder is not connected):
// the announcement then fails. It is retried for a while, as long as no more recent title has taken its place.
const (
	announceAttempts = 20
	announceEvery    = 500 * time.Millisecond
)

// announce announces the current title, off the sound path: a failure never interrupts the broadcast.
func (r *radio) announce(title string) {
	r.annMu.Lock()
	r.annSeq++
	seq := r.annSeq
	r.annMu.Unlock()
	every := r.o.announceEvery
	if every <= 0 {
		every = announceEvery
	}
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		var err error
		for attempt := 0; attempt < announceAttempts; attempt++ {
			ctx, cancel := context.WithTimeout(r.ctx, 5*time.Second)
			err = r.admin.UpdateSong(ctx, title)
			cancel()
			r.annMu.Lock()
			stale := r.annSeq != seq
			r.annMu.Unlock()
			if err == nil || stale {
				return
			}
			select {
			case <-time.After(every):
			case <-r.ctx.Done():
				return
			}
		}
		r.o.logf("title %q not announced: %v", title, err)
	}()
}

// applyProfile switches the chain to the requested profile, without a click. A profile identical to the one in place costs nothing.
// With the panel open, the change goes through it so that it stays consistent: the schedule then wins over the
// manual settings, at each profile change.
func (r *radio) applyProfile(name string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if name == r.current {
		return nil
	}
	if r.tuner != nil {
		st := r.tuner.State()
		st.Kind, st.Name, st.Profile, st.Amp = panel.KindNone, "", nil, nil
		if name != "" {
			pp, _, err := r.tuner.Preset(panel.KindProfile, name)
			if err != nil {
				return err
			}
			st.Kind, st.Name, st.Profile = panel.KindProfile, name, pp
		}
		if err := r.tuner.Apply(st); err != nil {
			return err
		}
	} else {
		pl := r.pl
		pl.Profile = name
		build, err := pl.Build(r.cfg)
		if err != nil {
			return err
		}
		r.sw.Swap(build)
	}
	r.current = name
	return nil
}

// ---------------------------------------------------------------- the encoder and Icecast

// encoderArgs is the encoder's command line: PCM on standard input, mp3 to the output.
func (o options) encoderArgs() []string {
	args := []string{"-hide_banner", "-loglevel", "warning",
		"-f", "s16le", "-ar", strconv.Itoa(o.rate), "-ac", strconv.Itoa(o.channels), "-i", "pipe:0",
		"-c:a", "libmp3lame", "-b:a", o.bitrate}
	if strings.HasPrefix(o.output, "icecast://") || strings.HasPrefix(o.output, "icecast+tls://") {
		args = append(args, "-content_type", "audio/mpeg")
		if o.iceName != "" {
			args = append(args, "-ice_name", o.iceName)
		}
	}
	return append(args, "-f", "mp3", o.output)
}

// run keeps the encoder going: if it stops (Icecast restarted, network cut), it restarts it after a pause, and the
// broadcast resumes where the playlist is, like a live radio (the sound of the outage is lost).
func (r *radio) run() {
	for r.ctx.Err() == nil {
		finished, err := r.encodeOnce()
		if finished {
			if err != nil {
				r.o.logf("encoder: %v", err)
			}
			return
		}
		if r.ctx.Err() != nil {
			return
		}
		r.o.logf("encoder stopped (%v): trying again in %v", err, r.o.retry)
		select {
		case <-time.After(r.o.retry):
		case <-r.ctx.Done():
		}
	}
}

// encodeOnce starts the encoder and sends it the processed stream. finished is true when the stream is over (end of the
// list): the encoder has then received everything and ends by itself.
func (r *radio) encodeOnce() (finished bool, err error) {
	cmd := exec.CommandContext(r.ctx, r.o.ffmpeg, r.o.encoderArgs()...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return false, err
	}
	var stderr bytes.Buffer
	cmd.Stderr = &lineLogger{logf: r.o.logf, prefix: "ffmpeg: ", buf: &stderr}
	if err := cmd.Start(); err != nil {
		return false, err
	}
	_, copyErr := io.Copy(stdin, r.out) // the processed stream, at real-time pace
	stdin.Close()
	waitErr := cmd.Wait()
	if copyErr == nil { // the Switcher reached its end
		return true, waitErr
	}
	if waitErr != nil {
		return false, waitErr
	}
	return false, copyErr
}

// lineLogger passes each written line (ffmpeg's error output) to logf.
type lineLogger struct {
	logf   func(string, ...any)
	prefix string
	buf    *bytes.Buffer
}

func (l *lineLogger) Write(p []byte) (int, error) {
	l.buf.Write(p)
	for {
		i := bytes.IndexByte(l.buf.Bytes(), '\n')
		if i < 0 {
			break
		}
		line := strings.TrimSpace(string(l.buf.Next(i + 1)))
		if line != "" {
			l.logf("%s%s", l.prefix, line)
		}
	}
	return len(p), nil
}
