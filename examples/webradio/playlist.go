package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
)

// Track is a track to broadcast.
type Track struct {
	Path    string // file to decode
	Title   string // what is announced to listeners ("Artist - Title")
	Profile string // processing profile for this track; empty: the default profile
}

// scheduler gives the next track. Replace it with your own scheduler: it is the only entry point of
// your program in this example. Next blocks until there is something to play; false: nothing left
// (end of the broadcast).
type scheduler interface {
	Next(ctx context.Context) (Track, bool)
}

// playlistScheduler replays a list of tracks, once or in a loop.
type playlistScheduler struct {
	tracks []Track
	loop   bool
	next   int
}

func (p *playlistScheduler) Next(ctx context.Context) (Track, bool) {
	if ctx.Err() != nil || len(p.tracks) == 0 {
		return Track{}, false
	}
	if p.next >= len(p.tracks) {
		if !p.loop {
			return Track{}, false
		}
		p.next = 0
	}
	t := p.tracks[p.next]
	p.next++
	return t, true
}

// parsePlaylist reads a list of tracks, one per line:
//
//	# comment
//	#profile: radio-talk            (applies to the following tracks; a bare "#profile:" goes back to the default profile)
//	music/a.mp3                     (the announced title is the file name)
//	music/b.mp3 | Artist - Title    (everything after the first vertical bar)
//
// Relative paths are relative to baseDir.
func parsePlaylist(r io.Reader, baseDir string) ([]Track, error) {
	var tracks []Track
	profile := ""
	sc := bufio.NewScanner(r)
	for n := 1; sc.Scan(); n++ {
		line := strings.TrimSpace(sc.Text())
		switch {
		case line == "":
		case strings.HasPrefix(line, "#"):
			if d, ok := strings.CutPrefix(strings.ToLower(line), "#profile:"); ok {
				profile = strings.TrimSpace(d)
			} // the other "#" lines are comments
		default:
			path, title, hasTitle := strings.Cut(line, "|") // the title is what follows the first bar
			path = strings.TrimSpace(path)
			if path == "" {
				return nil, fmt.Errorf("line %d: empty path", n)
			}
			if !filepath.IsAbs(path) {
				path = filepath.Join(baseDir, path)
			}
			if title = strings.TrimSpace(title); !hasTitle || title == "" {
				title = strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
			}
			tracks = append(tracks, Track{Path: path, Title: title, Profile: profile})
		}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if len(tracks) == 0 {
		return nil, errors.New("the list contains no track")
	}
	return tracks, nil
}
