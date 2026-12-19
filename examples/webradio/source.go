package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// opener opens a track and returns its interleaved s16le PCM, in the format of the stream. It is the other entry point of your
// program: if you already decode your mp3s (in Go, with a library), return what your decoder produces.
// Close must release the decoder; its error reports a decoding that ended badly.
type opener func(ctx context.Context, path string) (io.ReadCloser, error)

// ffmpegOpener decodes with ffmpeg: one process per track, the PCM on its standard output. Opening waits for the
// first bytes: a missing or unreadable file is refused here, with ffmpeg's message, before the track is
// announced or its profile is applied.
func ffmpegOpener(ffmpeg string, rate, channels int) opener {
	return func(ctx context.Context, path string) (io.ReadCloser, error) {
		cmd := exec.CommandContext(ctx, ffmpeg, "-nostdin", "-hide_banner", "-loglevel", "error",
			"-i", path, "-vn", "-f", "s16le", "-ar", strconv.Itoa(rate), "-ac", strconv.Itoa(channels), "pipe:1")
		out, err := cmd.StdoutPipe()
		if err != nil {
			return nil, err
		}
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		if err := cmd.Start(); err != nil {
			return nil, err
		}
		d := &decoder{cmd: cmd, out: out, r: bufio.NewReaderSize(out, 64*1024)}
		if _, err := d.r.Peek(1); err != nil {
			d.Close()
			if msg := strings.TrimSpace(stderr.String()); msg != "" {
				return nil, errors.New(msg)
			}
			return nil, fmt.Errorf("no sound decoded: %w", err)
		}
		return d, nil
	}
}

type decoder struct {
	cmd *exec.Cmd
	out io.ReadCloser
	r   *bufio.Reader
	eof bool // the decoder returned everything: it ends by itself
}

func (d *decoder) Read(p []byte) (int, error) {
	n, err := d.r.Read(p)
	if err == io.EOF {
		d.eof = true
	}
	return n, err
}

// Close releases the decoder. Stopped before the end (we move on to the next track, or the radio stops), it is killed without
// that being an error; having reached the end, it reports a possible decoding failure.
func (d *decoder) Close() error {
	d.out.Close()
	if !d.eof && d.cmd.Process != nil {
		d.cmd.Process.Kill()
		d.cmd.Wait()
		return nil
	}
	return d.cmd.Wait()
}

// trackSource chains the tracks into a single continuous PCM stream: this is what lets the processing chain live
// from one track to the next (the AGC, the compressor and the limiter keep their state, nothing is flushed at each end of file).
//
// A track that does not open, or whose decoding fails, is reported and skipped: a radio does not stop for a
// broken file. onTrack is called when the first byte of a track is about to be read.
type trackSource struct {
	ctx       context.Context
	sched     scheduler
	open      opener
	frameSize int
	onTrack   func(Track)
	logf      func(format string, args ...any)

	cur     io.ReadCloser
	curName string
	carry   []byte // bytes read that do not yet form a whole frame
	ready   []byte // whole frames ready to be returned
}

func (s *trackSource) Read(p []byte) (int, error) {
	for len(s.ready) == 0 {
		if s.ctx.Err() != nil {
			return 0, io.EOF
		}
		if s.cur == nil {
			if err := s.openNext(); err != nil {
				return 0, err
			}
			continue
		}
		buf := make([]byte, 16*1024)
		n, err := s.cur.Read(buf)
		s.carry = append(s.carry, buf[:n]...)
		whole := len(s.carry) - len(s.carry)%s.frameSize
		s.ready = append(s.ready, s.carry[:whole]...)
		s.carry = append(s.carry[:0], s.carry[whole:]...)
		if err != nil { // end of the track (io.EOF) or read error: a final incomplete frame is ignored
			if cerr := s.cur.Close(); cerr != nil && s.ctx.Err() == nil {
				s.logf("decoding %s: %v", s.curName, cerr)
			}
			s.cur, s.carry = nil, s.carry[:0]
		}
	}
	n := copy(p, s.ready)
	s.ready = s.ready[n:]
	return n, nil
}

// openNext opens the next playable track. It returns io.EOF when there are none left.
func (s *trackSource) openNext() error {
	for {
		t, ok := s.sched.Next(s.ctx)
		if !ok {
			return io.EOF
		}
		rc, err := s.open(s.ctx, t.Path)
		if err != nil {
			s.logf("track skipped (%s): %v", t.Path, err)
			continue
		}
		s.cur, s.curName = rc, t.Path
		if s.onTrack != nil {
			s.onTrack(t)
		}
		return nil
	}
}

// pacedReader delivers r at real-time speed (times speed): a radio broadcasts at the pace of the music, not at the pace of the
// disk. It stops (io.EOF) when ctx is cancelled. If delivery has fallen more than a second behind (the
// decoder stalled), it restarts from the present instant instead of catching up all at once.
type pacedReader struct {
	ctx         context.Context
	r           io.Reader
	bytesPerSec float64
	start       time.Time
	sent        int64
}

const paceChunk = 20 * time.Millisecond

func newPacedReader(ctx context.Context, r io.Reader, rate, channels int, speed float64) *pacedReader {
	return &pacedReader{ctx: ctx, r: r, bytesPerSec: float64(rate*channels*2) * speed}
}

func (p *pacedReader) Read(b []byte) (int, error) {
	if p.ctx.Err() != nil { // otherwise, when the deadline has already passed, select may pick the other branch every time
		return 0, io.EOF
	}
	now := time.Now()
	if p.start.IsZero() {
		p.start = now
	}
	frame := 4 // lower bound: one stereo s16le frame
	max := int(p.bytesPerSec * paceChunk.Seconds())
	max -= max % frame
	if max < frame {
		max = frame
	}
	if len(b) > max {
		b = b[:max]
	}
	n, err := p.r.Read(b)
	p.sent += int64(n)
	due := p.start.Add(time.Duration(float64(p.sent) / p.bytesPerSec * float64(time.Second)))
	if late := now.Sub(due); late > time.Second {
		p.start = p.start.Add(late) // we do not catch up: live does not go backwards
		due = now
	}
	select {
	case <-time.After(time.Until(due)):
	case <-p.ctx.Done():
		return 0, io.EOF // without the bytes read: io.ReadFull would ignore the error if the block is complete
	}
	return n, err
}
