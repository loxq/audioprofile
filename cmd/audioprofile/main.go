// Command audioprofile: applies an equalizer profile to a PCM s16le stream
// read on standard input and writes the result on standard output.
//
//	ffmpeg -i music.mp3 -f s16le -ar 44100 -ac 2 - \
//	  | audioprofile -profile rock \
//	  | ffplay -f s16le -ar 44100 -ac 2 -nodisp -
package main

import (
	"bufio"
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/loxq/audioprofile"
	"github.com/loxq/audioprofile/config"
	"github.com/loxq/audioprofile/fx"
	"github.com/loxq/audioprofile/live"
	"github.com/loxq/audioprofile/panel"
)

func main() {
	if err := run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr); err != nil {
		if !errors.Is(err, flag.ErrHelp) {
			fmt.Fprintln(os.Stderr, "audioprofile:", err)
		}
		os.Exit(2)
	}
}

// run contains all the logic, separated from main so that it can be tested.
func run(args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("audioprofile", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var (
		profile    = fs.String("profile", "", "equalizer profile to apply (see -list)")
		amp        = fs.String("amp", "", "tube amp preset to apply instead of a profile (see -list-amps)")
		cabinet    = fs.Bool("cabinet", false, "with -amp: adds the cabinet simulation (muffled sound on a full track)")
		intensity  = fs.Float64("intensity", 1, fmt.Sprintf("intensity of the profile or the amp: 0 = no effect, 1 = full, up to %g to exaggerate it", audioprofile.MaxIntensity))
		level      = fs.Float64("level", 0, fmt.Sprintf("with -profile: loudness of the source in LUFS (from %g to %g); the profile then works the same at any level and returns that level (0: unknown)", audioprofile.MinLevelLUFS, audioprofile.MaxLevelLUFS))
		outLUFS    = fs.Float64("out-lufs", 0, fmt.Sprintf("regulates the loudness of the output on the fly toward this value (LUFS, from %g to %g): a slow gain correction measured after the limiter, no delay, no reading ahead. With -profile and -level the starting gain is calibrated; without a profile it levels the stream without coloring it", audioprofile.MinLevelLUFS, audioprofile.MaxLevelLUFS))
		outRange   = fs.Float64("out-range", 0, "with -out-lufs: the correction stays within this many dB of its starting gain (up to 24; default 6)")
		ab         = fs.Bool("ab", false, "compare by ear: alternates original and processed, at equal level (reads the whole stream before playing, memory proportional to the duration)")
		abSeconds  = fs.Float64("ab-seconds", 5, "with -ab: duration of each segment, in seconds")
		abDelay    = fs.Float64("ab-delay", 0, "with -ab: delays the display of A / B by this number of seconds, to account for the player's buffer (ffplay reads about 1 s ahead)")
		targetLUFS = fs.Float64("target-lufs", 0, "brings the integrated loudness of the output to this value (LUFS, from -70 to 0; -14: streaming, -23: EBU R128 broadcast), with a peak limiter (reads the whole stream before writing)")
		ceiling    = fs.Float64("ceiling", 0, "sample peak ceiling in dBFS, from -40 to 0. With -target-lufs: that of the normalization (-1 if absent). Without: no peak of the chain exceeds it (margin before an mp3 encoding); absent: no ceiling added (0 is refused)")
		loudness   = fs.Bool("loudness", false, "prints on the error output the loudness (EBU R128: integrated, range, peak) of the original and the processed signal")
		rate       = fs.Int("rate", 44100, "sample rate in Hz (must match that of ffmpeg)")
		channels   = fs.Int("channels", 2, "number of channels (must match that of ffmpeg)")
		list       = fs.Bool("list", false, "prints the available profiles and exits")
		listAmps   = fs.Bool("list-amps", false, "prints the available amp presets and exits")
		configPath = fs.String("config", "", "YAML settings file: profiles, amp presets and default values of the effects (what it does not specify keeps its default value; see -dump-config)")
		watch      = fs.Bool("watch", false, "with -config: reloads the file when it changes and changes the settings during playback, without clicks (the warm-up replays 2 s of signal)")
		serve      = fs.String("serve", "", "opens a tuning panel in the browser at this address (e.g. 127.0.0.1:8080, or 127.0.0.1:0 for a free port): sliders on the profile, the amp and the effects, applied during playback")
		dumpConfig = fs.Bool("dump-config", false, "writes as YAML the effective settings of all profiles, amps and effects (with -config: file included) and exits: a starting point to edit")
		listFX     = fs.Bool("list-fx", false, "prints the -fx effects and their parameters, and exits")
	)
	var fxs fxList
	fs.Var(&fxs, "fx", "adds an effect after the profile or the amp: name or name:key=value,key=value (repeatable, applied in order; see -list-fx)")
	fs.Usage = func() {
		fmt.Fprintf(stderr, `Usage: audioprofile (-profile NAME | -amp NAME) [options] < input.raw > output.raw

Reads interleaved 16-bit signed little-endian PCM (s16le) on standard input
and writes the same format on standard output. Example:

    ffmpeg -i music.mp3 -f s16le -ar 44100 -ac 2 - \
    | audioprofile -profile rock \
    | ffplay -f s16le -ar 44100 -ac 2 -nodisp -

Panel               : -serve 127.0.0.1:8080 opens a panel of sliders in the browser (profile, amp,
                      effects), applied during playback; to loop a track: ffmpeg -stream_loop -1 -i ...
Settings            : -config settings.yaml changes the settings of profiles, amps and effects
                      (what it does not specify keeps its default value); -dump-config
                      writes all current settings, a starting point to edit
Effects             : -fx hpf:freq=80 -fx lpf:freq=12000,order=4 (after the profile or the amp,
                      in order; -list-fx for the list; -profile becomes optional)
Equalizer profiles  : -profile rock, pop, jazz, tube…
Radio profiles      : -profile radio-hits, radio-rock, radio-talk… (multiband, widened
                      stereo, limiter at -1 dBFS: level brought back toward a
                      common value, a quiet track comes out louder, a very loud master quieter)
Tube amp            : -amp clean, crunch or lead (-cabinet adds the cabinet)

Compare by ear: -ab alternates the original (A) and the processed signal (B) every 5 s, at equal
loudness (the louder one is attenuated), and announces the current source on the console. Reads the whole
stream before playing: memory proportional to the duration, a few seconds of waiting.
Measure: -loudness prints the loudness (EBU R128) before and after, on the error output.
Set the loudness: -target-lufs -14 brings the output to -14 LUFS (peak ceiling: -ceiling).
Reads the whole stream before writing, like -ab.
Hold the loudness on the fly: -out-lufs -16 steers the output toward -16 LUFS with a slow gain
(at most 1 dB/s up, 2 dB/s down), whatever the track, without reading ahead; it works alone
(levels the stream), with -profile (add -level, the loudness of your files, for a calibrated start)
or with -amp / -fx. It follows -serve and -watch.
Keep margin before an mp3 encoding: -ceiling -3, without -target-lufs, on the fly.

Options:
`)
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q (the data goes through standard input)", fs.Arg(0))
	}

	cfg, err := config.Load(*configPath)
	if err != nil {
		return err
	}

	if *dumpConfig {
		return cfg.Dump(stdout)
	}

	if *list {
		for _, n := range cfg.ProfileNames() {
			fmt.Fprintln(stdout, n)
		}
		return nil
	}

	if *listFX {
		fmt.Fprint(stdout, fx.Listing())
		return nil
	}

	if *listAmps {
		for _, n := range cfg.AmpNames() {
			fmt.Fprintln(stdout, n)
		}
		return nil
	}

	var effects []fx.Effect
	for _, spec := range fxs {
		e, err := fx.Parse(spec, cfg.FXDefaults())
		if err != nil {
			return err
		}
		effects = append(effects, e)
	}
	set := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { set[f.Name] = true })
	if *profile == "" && *amp == "" && len(effects) == 0 && *serve == "" && !set["out-lufs"] {
		fs.Usage()
		return errors.New("-profile or -amp is required, unless at least one -fx or -out-lufs is given (profiles: " + strings.Join(cfg.ProfileNames(), ", ") + "; amps: " + strings.Join(cfg.AmpNames(), ", ") + "; effects: " + strings.Join(fx.Names(), ", ") + ")")
	}
	if *profile != "" && *amp != "" {
		return errors.New("-profile and -amp are mutually exclusive: choose one or the other")
	}
	if *cabinet && *amp == "" {
		return errors.New("-cabinet is only used with -amp")
	}
	if *abSeconds <= 0 || math.IsNaN(*abSeconds) || math.IsInf(*abSeconds, 0) {
		return fmt.Errorf("-ab-seconds must be > 0 (got %g)", *abSeconds)
	}
	if set["ab-seconds"] && !*ab {
		return errors.New("-ab-seconds is only used with -ab")
	}
	if set["ab-delay"] && !*ab {
		return errors.New("-ab-delay is only used with -ab")
	}
	if *abDelay < 0 || math.IsNaN(*abDelay) || math.IsInf(*abDelay, 0) {
		return fmt.Errorf("-ab-delay must be >= 0 (got %g)", *abDelay)
	}
	if *serve != "" {
		switch {
		case *watch:
			return errors.New("-serve and -watch are mutually exclusive: the panel and the file would correct each other")
		case *ab:
			return errors.New("-serve and -ab are mutually exclusive: -ab reads the whole stream before playing")
		case set["target-lufs"]:
			return errors.New("-serve and -target-lufs are mutually exclusive: -target-lufs reads the whole stream before writing")
		}
	}
	if *watch {
		switch {
		case *configPath == "":
			return errors.New("-watch is only used with -config")
		case *ab:
			return errors.New("-watch and -ab are mutually exclusive: -ab reads the whole stream before playing")
		case set["target-lufs"]:
			return errors.New("-watch and -target-lufs are mutually exclusive: -target-lufs reads the whole stream before writing")
		}
	}
	if set["ceiling"] && (math.IsNaN(*ceiling) || *ceiling < -40 || *ceiling > 0) {
		return fmt.Errorf("-ceiling must be in [-40, 0] (got %g)", *ceiling)
	}
	if set["out-lufs"] {
		switch {
		case *outLUFS == 0:
			return fmt.Errorf("-out-lufs 0 does nothing (0 means no regulation): give a value from %g to %g", audioprofile.MinLevelLUFS, audioprofile.MaxLevelLUFS)
		case set["target-lufs"]:
			return errors.New("-out-lufs and -target-lufs both set the output loudness: -out-lufs regulates it on the fly, -target-lufs normalizes the whole stream (it reads it all before writing)")
		case *ab:
			return errors.New("-out-lufs and -ab are mutually exclusive: -ab already equalizes the loudness of the original and the processed signal")
		}
	} else if set["out-range"] {
		return errors.New("-out-range is only used with -out-lufs")
	}
	if set["ceiling"] && *ceiling == 0 && !set["target-lufs"] {
		return errors.New("-ceiling 0 does nothing without -target-lufs (0 means no ceiling): give a value from -40 to less than 0, or add -target-lufs")
	}
	if set["target-lufs"] {
		if *ab {
			return errors.New("-target-lufs and -ab are mutually exclusive: -ab already equalizes the loudness of the original and the processed signal")
		}
		if math.IsNaN(*targetLUFS) || *targetLUFS < -70 || *targetLUFS > 0 {
			return fmt.Errorf("-target-lufs must be in [-70, 0] (got %g)", *targetLUFS)
		}
	}
	if *rate <= 0 {
		return fmt.Errorf("-rate must be > 0 (got %d)", *rate)
	}
	if *channels < 1 {
		return fmt.Errorf("-channels must be >= 1 (got %d)", *channels)
	}
	if *intensity < 0 || *intensity > audioprofile.MaxIntensity {
		return fmt.Errorf("-intensity must be in [0, %g] (got %g)", audioprofile.MaxIntensity, *intensity)
	}
	if set["level"] && *profile == "" && *serve == "" {
		return errors.New("-level is only used with -profile")
	}
	pl := live.Pipeline{Level: *level, Profile: *profile, Amp: *amp, Cabinet: *cabinet, Intensity: *intensity, Rate: *rate, Channels: *channels, FX: fxs}
	if set["out-lufs"] {
		// one state for the stream: -watch and -serve rebuild the chain, which must carry on from the correction reached
		pl.OutputLUFS, pl.OutputRangeDB, pl.LevelState = *outLUFS, *outRange, &audioprofile.LevelState{}
	}
	if set["ceiling"] && !set["target-lufs"] { // with -target-lufs, the normalization holds the ceiling
		pl.Ceiling = *ceiling
	}
	process, err := pl.Build(cfg)
	if err != nil {
		return err
	}
	if isTerminal(stdin) {
		return errors.New("no data on standard input: use a pipe (ffmpeg ... - | audioprofile ...) or a redirection (< file.raw)")
	}
	if isTerminal(stdout) {
		return errors.New("refusing to write raw PCM to a terminal: redirect the output (> file.raw) or use a pipe (| ffplay ...)")
	}

	outSize := 64 * 1024
	if *watch || *serve != "" { // small packets: a setting must be heard quickly, not after 370 ms of buffer
		outSize = 8 * 1024
	}
	out := bufio.NewWriterSize(stdout, outSize)
	if *ab {
		var parts []string
		switch {
		case *amp != "":
			parts = append(parts, "amp "+*amp)
		case *profile != "":
			parts = append(parts, *profile)
		}
		for _, e := range effects {
			parts = append(parts, e.Spec)
		}
		label := strings.Join(parts, " + ")
		if err := runAB(out, stderr, stdin, process, *rate, *channels, *abSeconds, *abDelay, label, *loudness); err != nil {
			return err
		}
		return out.Flush()
	}
	if set["target-lufs"] {
		if !set["ceiling"] {
			*ceiling = -1 // ceiling of the normalization when -ceiling is absent
		}
		if err := runNormalize(out, stderr, stdin, process, *rate, *channels, audioprofile.NormalizeOptions{TargetLUFS: *targetLUFS, CeilingDB: *ceiling}, *loudness); err != nil {
			return err
		}
		return out.Flush()
	}
	var src io.Reader = stdin
	var dst io.Writer = out
	var inMeter, outMeter *audioprofile.LoudnessMeter
	if *loudness { // measure on the fly, keeping nothing in memory
		inMeter = audioprofile.NewLoudnessMeter(*rate, *channels)
		outMeter = audioprofile.NewLoudnessMeter(*rate, *channels)
		src = io.TeeReader(stdin, inMeter)
		dst = io.MultiWriter(out, outMeter)
	}
	var proc io.Reader
	stopWatch := func() {}
	if *watch || *serve != "" {
		// with the panel, measurements before and after the chain: VU meters, loudness and spectrum
		var meterIn, meterOut *audioprofile.Meter
		if *serve != "" {
			meterIn, meterOut = audioprofile.NewMeter(*rate, *channels), audioprofile.NewMeter(*rate, *channels)
			src = meterIn.Wrap(src)
		}
		sw := audioprofile.NewSwitcher(src, *rate, *channels, process)
		if *watch {
			logf := func(format string, args ...any) { fmt.Fprintf(stderr, format+"\n", args...) }
			if stopWatch, err = live.Watch(*configPath, sw, pl, live.WatchOptions{Interval: watchInterval, Logf: logf}); err != nil {
				return err
			}
		} else {
			pn, err := live.NewTuner(cfg, pl, sw)
			if err != nil {
				return err
			}
			pn.SetMeters(meterIn, meterOut)
			url, stopServe, err := panel.Serve(*serve, pn)
			if err != nil {
				return fmt.Errorf("-serve: %w", err)
			}
			fmt.Fprintf(stderr, "tuning panel: %s\n", url)
			stopWatch = stopServe
		}
		defer stopWatch()
		proc = sw
		if meterOut != nil {
			proc = meterOut.Wrap(sw)
		}
	} else {
		proc = process(src)
	}
	_, err = io.Copy(dst, proc)
	stopWatch() // before writing to stderr: the watcher goroutine (or the server) writes there too
	if err != nil {
		return fmt.Errorf("processing: %w", err)
	}
	if err := out.Flush(); err != nil {
		return err
	}
	if *loudness {
		printLoudness(stderr, inMeter.Loudness(), outMeter.Loudness())
	}
	return nil
}

// runNormalize reads the whole stream, processes it, brings the loudness of the result to the target (with a limiter
// on the peaks) and writes everything. The summary goes to the error output.
func runNormalize(out io.Writer, stderr io.Writer, stdin io.Reader, process func(io.Reader) io.Reader, rate, channels int, opts audioprofile.NormalizeOptions, loudness bool) error {
	orig, err := io.ReadAll(stdin)
	if err != nil {
		return fmt.Errorf("reading: %w", err)
	}
	orig = orig[:len(orig)-len(orig)%(channels*2)] // whole frames
	proc, err := io.ReadAll(process(bytes.NewReader(orig)))
	if err != nil {
		return fmt.Errorf("processing: %w", err)
	}
	final, res, err := audioprofile.NormalizeLoudness(proc, rate, channels, opts)
	if err != nil {
		return fmt.Errorf("normalization: %w", err)
	}
	switch {
	case !res.Before.Valid:
		fmt.Fprintf(stderr, "Normalization: %s.\n", res.Reason)
	case res.Reached:
		fmt.Fprintf(stderr, "Normalization: integrated loudness %.1f → %.1f LUFS (target %.1f), gain of %+.1f dB before the limiter at %.1f dBFS%s.\n",
			res.Before.IntegratedLUFS, res.After.IntegratedLUFS, opts.TargetLUFS, res.GainDB, opts.CeilingDB, limitedNote(res.Limited))
	default:
		fmt.Fprintf(stderr, "Normalization: target of %.1f LUFS not reached: %.1f LUFS obtained, from %.1f (%s).\n",
			opts.TargetLUFS, res.After.IntegratedLUFS, res.Before.IntegratedLUFS, res.Reason)
	}
	if loudness {
		lo, _ := audioprofile.MeasureLoudness(bytes.NewReader(orig), rate, channels)
		lf, _ := audioprofile.MeasureLoudness(bytes.NewReader(final), rate, channels)
		printLoudness(stderr, lo, lf)
	}
	_, err = out.Write(final)
	return err
}

func limitedNote(limited bool) string {
	if limited {
		return ", limiter acted"
	}
	return ""
}

// printLoudness prints the loudness of the original and the processed signal, in two columns.
func printLoudness(w io.Writer, orig, proc audioprofile.Loudness) {
	num := func(ok bool, v float64) string {
		if !ok {
			return "—"
		}
		return fmt.Sprintf("%.1f", v)
	}
	peak := func(l audioprofile.Loudness) string { return num(l.PeakDBFS > -150, l.PeakDBFS) }
	fmt.Fprintf(w, "Loudness (EBU R128)          %10s %10s\n", "original", "processed")
	fmt.Fprintf(w, "  integrated (LUFS)          %10s %10s\n", num(orig.Valid, orig.IntegratedLUFS), num(proc.Valid, proc.IntegratedLUFS))
	fmt.Fprintf(w, "  range (LU)                 %10s %10s\n", num(orig.HasRange, orig.RangeLU), num(proc.HasRange, proc.RangeLU))
	fmt.Fprintf(w, "  sample peak (dBFS)         %10s %10s\n", peak(orig), peak(proc))
	if !orig.Valid || !proc.Valid {
		fmt.Fprintln(w, "  (\"—\": less than 400 ms of audible signal, or silence; the range also requires 3 s)")
	} else if !orig.HasRange || !proc.HasRange {
		fmt.Fprintln(w, "  (\"—\": the loudness range requires at least 3 s of audible signal)")
	}
}

// runAB reads the whole stream, processes it, equalizes the levels of the original and the processed signal, then writes
// a stream that alternates between them (the original first).
func runAB(out *bufio.Writer, stderr io.Writer, stdin io.Reader, process func(io.Reader) io.Reader, rate, channels int, seconds, delay float64, label string, loudness bool) error {
	fmt.Fprintln(stderr, "A/B: processing the track, playback will start in a few seconds…")
	orig, err := io.ReadAll(stdin)
	if err != nil {
		return fmt.Errorf("reading: %w", err)
	}
	orig = orig[:len(orig)-len(orig)%(channels*2)] // whole frames
	proc, err := io.ReadAll(process(bytes.NewReader(orig)))
	if err != nil {
		return fmt.Errorf("processing: %w", err)
	}
	gOrig, gProc := audioprofile.MatchGains(orig, proc, rate, channels)
	if loudness {
		lo, _ := audioprofile.MeasureLoudness(bytes.NewReader(orig), rate, channels)
		lp, _ := audioprofile.MeasureLoudness(bytes.NewReader(proc), rate, channels)
		printLoudness(stderr, lo, lp)
	}
	fmt.Fprintf(stderr, "A/B: A = original, B = processed (%s); %g s segments: A from 0 to %g s, B from %g to %g s, etc.\n",
		label, seconds, seconds, seconds, 2*seconds)
	switch {
	case gOrig == 0 && gProc == 0:
		fmt.Fprintln(stderr, "A/B: loudness already equal (or silent signal), no gain applied.")
	case gOrig < 0:
		fmt.Fprintf(stderr, "A/B: the original is louder than the processed signal: gain of %.1f dB applied to A to equalize the loudness (the processed signal is not modified).\n", gOrig)
	default:
		fmt.Fprintf(stderr, "A/B: the processed signal is louder than the original: gain of %.1f dB applied to B to equalize the loudness (the original is not modified).\n", gProc)
	}
	mixed := audioprofile.Alternate(audioprofile.ApplyGain(orig, gOrig), audioprofile.ApplyGain(proc, gProc), rate, channels, seconds)
	return playAB(out, stderr, mixed, rate, channels, seconds, delay, label)
}

// playAB writes the alternating stream segment by segment and announces on the error output the current
// source (A or B). Each announcement goes out just before the segment is written, and each segment is
// flushed before the next: if the output is a pipe to a player, the write blocks when the
// pipe is full, which keeps the display in step with playback, to within the player's buffer
// (ffplay reads about 1 s ahead: -ab-delay delays the display by as much).
func playAB(out *bufio.Writer, stderr io.Writer, mixed []byte, rate, channels int, seconds, delay float64, label string) error {
	step := channels * 2
	segBytes := audioprofile.SegmentFrames(rate, seconds) * step
	color := isTerminal(stderr) && os.Getenv("NO_COLOR") == ""
	announce := func(k int, at float64) {
		name, text, code := "A", "original", "1;36"
		if k%2 == 1 {
			name, text, code = "B", "processed ("+label+")", "1;33"
		}
		line := fmt.Sprintf("[%d:%04.1f] %s  %s", int(at)/60, at-60*float64(int(at)/60), name, text)
		if color {
			line = "\x1b[" + code + "m" + line + "\x1b[0m"
		}
		fmt.Fprintln(stderr, line)
	}
	// Announcements that are delayed go through a single goroutine, in order: two close announcements
	// cannot overtake each other.
	type due struct {
		when time.Time
		k    int
		at   float64
	}
	var queue chan due
	var done sync.WaitGroup
	if delay > 0 {
		queue = make(chan due, len(mixed)/segBytes+2)
		done.Add(1)
		go func() {
			defer done.Done()
			for d := range queue {
				time.Sleep(time.Until(d.when))
				announce(d.k, d.at)
			}
		}()
		defer func() {
			close(queue)
			done.Wait()
		}()
	}
	for k, start := 0, 0; start < len(mixed); k, start = k+1, start+segBytes {
		end := start + segBytes
		if end > len(mixed) {
			end = len(mixed)
		}
		at := float64(start/step) / float64(rate)
		if delay > 0 {
			queue <- due{when: time.Now().Add(time.Duration(delay * float64(time.Second))), k: k, at: at}
		} else {
			announce(k, at)
		}
		if _, err := out.Write(mixed[start:end]); err != nil {
			return err
		}
		if err := out.Flush(); err != nil {
			return err
		}
	}
	return nil
}

// isTerminal tells whether r is a terminal (and not a pipe or a file).
func isTerminal(v any) bool {
	f, ok := v.(*os.File)
	if !ok {
		return false
	}
	st, err := f.Stat()
	if err != nil || st.Mode()&os.ModeCharDevice == 0 {
		return false
	}
	// /dev/null is a character device, but not a terminal: the output can be sent there
	// (useful to keep only the measurement: ... | audioprofile -profile flat -loudness > /dev/null)
	if null, err := os.Stat(os.DevNull); err == nil && os.SameFile(st, null) {
		return false
	}
	return true
}
