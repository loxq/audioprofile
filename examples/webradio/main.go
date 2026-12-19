// Command webradio shows where to slot audioprofile into a Go → Icecast web radio: a scheduled playlist is
// decoded, processed by a profile (which can change from one show to the next), re-encoded to mp3 and pushed to
// Icecast, with the announcement of the current title.
//
//	go run ./examples/webradio -playlist playlist.txt -output icecast://source:password@127.0.0.1:8000/live
//
// See README.md in this folder.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"strings"
	"time"
)

type fxFlags []string

func (f *fxFlags) String() string     { return strings.Join(*f, " ") }
func (f *fxFlags) Set(v string) error { *f = append(*f, v); return nil }

func main() {
	var o options
	var fx fxFlags
	flag.StringVar(&o.playlist, "playlist", "", "track list file (one path per line; \"#profile: name\" changes the profile)")
	flag.StringVar(&o.output, "output", "", "encoder output: icecast://source:password@host:8000/mount, or an .mp3 file to try it out")
	flag.StringVar(&o.bitrate, "bitrate", "128k", "mp3 bitrate")
	flag.IntVar(&o.rate, "rate", 44100, "sample rate of the stream, in Hz")
	flag.IntVar(&o.channels, "channels", 2, "number of channels of the stream")
	flag.StringVar(&o.config, "config", "", "YAML settings file: custom profiles (optional)")
	flag.StringVar(&o.profile, "profile", "", "default profile, for tracks that do not ask for one (empty: no processing)")
	flag.Float64Var(&o.intensity, "intensity", 1, "intensity of the profile")
	flag.Float64Var(&o.level, "level", 0, "loudness of your files in LUFS (for example -15): the profiles preserve it (0: not compensated)")
	flag.Float64Var(&o.ceiling, "ceiling", 0, "output ceiling in dBFS, to keep headroom before the mp3 encoding (for example -3 at 128k, -2 at 192k; 0: no ceiling added)")
	flag.Float64Var(&o.outLUFS, "out-lufs", 0, "loudness regulated at the output in LUFS (for example -16), whatever the track and the profile: a slow gain correction (0: not regulated)")
	flag.Float64Var(&o.outRange, "out-range", 0, "with -out-lufs: the correction stays within this many dB of its starting gain (default 6)")
	flag.Var(&fx, "fx", "effect after the profile, as name:key=value (repeatable)")
	flag.StringVar(&o.panel, "panel", "", "address of the tuning panel, for example 127.0.0.1:8080 (empty: no panel)")
	flag.BoolVar(&o.loop, "loop", true, "replay the list when it is finished")
	flag.StringVar(&o.ffmpeg, "ffmpeg", "ffmpeg", "ffmpeg program (encoder and decoder)")
	flag.StringVar(&o.iceName, "ice-name", "audioprofile webradio", "station name announced to Icecast")
	flag.StringVar(&o.adminUser, "admin-user", "admin", "Icecast administration user")
	flag.StringVar(&o.adminPassword, "admin-password", "", "Icecast administration password: announces the current title (empty: no announcement)")
	flag.DurationVar(&o.retry, "retry", 3*time.Second, "pause before restarting the encoder if it stops")
	flag.Float64Var(&o.speed, "speed", 1, "playback speed, 1 = real time (faster: for tests)")
	flag.Parse()
	o.fx = fx
	o.logf = log.Printf

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	r, err := start(ctx, o)
	if err != nil {
		fmt.Fprintln(os.Stderr, "webradio :", err)
		os.Exit(1)
	}
	defer r.Stop()
	go func() { <-ctx.Done(); r.Stop() }()
	r.Wait()
}
