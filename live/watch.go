package live

import (
	"bytes"
	"errors"
	"os"
	"sync"
	"time"

	"github.com/loxq/audioprofile"
	"github.com/loxq/audioprofile/config"
)

// DefaultWatchInterval is the interval between two looks at the file.
const DefaultWatchInterval = 250 * time.Millisecond

type fileKey struct {
	mod  time.Time
	size int64
}

func statKey(path string) (fileKey, error) {
	st, err := os.Stat(path)
	if err != nil {
		return fileKey{}, err
	}
	return fileKey{st.ModTime(), st.Size()}, nil
}

// watchConfig watches the configuration file until stop is closed. When it changes, it
// rereads it and calls apply with the new configuration; an error (invalid YAML, out-of-bounds value, profile
// gone) is reported through logf and leaves the previous settings in place.
//
// An editor sometimes writes in two steps (file emptied, then filled): we only act once the file has stayed
// identical for a whole interval. Content already seen, valid or not, is not reloaded twice, and a
// file that disappears for a moment (save by rename) is simply waited for.
func watchConfig(path string, last []byte, interval time.Duration, stop <-chan struct{}, apply func(*config.Config) error, logf func(format string, args ...any)) {
	seen, _ := statKey(path)
	dirty := false
	tick := time.NewTicker(interval)
	defer tick.Stop()
	for {
		select {
		case <-stop:
			return
		case <-tick.C:
		}
		k, err := statKey(path)
		if err != nil {
			continue
		}
		if k != seen {
			seen, dirty = k, true
			continue
		}
		if !dirty {
			continue
		}
		dirty = false
		data, err := os.ReadFile(path)
		if err != nil || bytes.Equal(data, last) {
			continue
		}
		last = data
		cfg, err := config.Parse(bytes.NewReader(data))
		if err == nil {
			err = apply(cfg)
		}
		if err != nil {
			logf("config %s: %v (previous settings kept)", path, err)
			continue
		}
		logf("config %s: reloaded", path)
	}
}

// WatchOptions configures Watch.
type WatchOptions struct {
	Interval time.Duration                    // interval between two looks; <= 0: DefaultWatchInterval
	Logf     func(format string, args ...any) // receives "reloaded" and reload errors; nil: nothing
}

// Watch watches the settings file and, when it changes, rebuilds the chain of p with the new configuration
// and passes it to sw (Switcher.Swap): the change is heard without a click. An invalid or refused file is reported through
// Logf and leaves the previous settings in place.
//
// The watcher waits for the file to have stayed identical for a whole interval (an editor sometimes writes
// in two steps) and does not reload the same content twice. Watch reads the file once on entry: an error
// is returned. It returns the function that stops the watching and waits for it to finish (safe to call several times);
// after it, Logf is no longer called.
func Watch(path string, sw *audioprofile.Switcher, p Pipeline, o WatchOptions) (stop func(), err error) {
	last, err := os.ReadFile(path)
	if err != nil {
		return nil, errors.New("watch: " + err.Error())
	}
	if o.Interval <= 0 {
		o.Interval = DefaultWatchInterval
	}
	logf := o.Logf
	if logf == nil {
		logf = func(string, ...any) {}
	}
	done, quit := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		watchConfig(path, last, o.Interval, quit, func(cfg *config.Config) error {
			process, err := p.Build(cfg)
			if err == nil {
				sw.Swap(process)
			}
			return err
		}, logf)
	}()
	var once sync.Once
	return func() { once.Do(func() { close(quit); <-done }) }, nil
}
