package audioprofile

import (
	"io"
	"math"
	"slices"
	"sync"
)

const (
	switchWarmupMs = 2000.0 // history replayed into the new chain so that it reaches steady state (AGC, reverb…)
	switchFadeMs   = 30.0   // crossfade between the old and the new chain
	switchBlock    = 1024   // frames processed per pass: granularity of the change
	hubReadSize    = 32 * 1024
)

// Switcher is a stream whose processing chain can be replaced during playback, without clicks,
// for example to tune parameters by ear.
//
// It runs the source through a chain built by build (ApplyProfile, TubeAmp, a
// series of effects… : any function that wraps an io.Reader). Swap installs another one:
//
//   - the new chain is built on the same source, re-read over the last two seconds
//     already processed. Its output is thrown away: it serves to bring the filters, the compressor
//     envelopes and the delay lines up to steady state, so that the change is not a cold restart;
//   - then a 30 ms crossfade goes from the old output to the new one, frame by frame,
//     aligned on the same instant of the signal.
//
// What cannot be caught up: a tail longer than two seconds (very long reverb, echo with strong
// feedback), or an effect whose state depends on the whole past, restarts from what the history allows to
// reconstruct. The output-level regulation of ApplyProfileToTarget is one of these: slow by nature, it would
// restart from its starting gain and the level would jump at the change; give every chain of the stream the same
// LevelTarget.State and it carries on from the correction already reached.
//
// The stream keeps the length of the source, and a change adds no latency. Read must be called by
// a single goroutine at a time; Swap can be called from any other. A change requested
// during a fade waits for its end; two changes requested before it is taken into account: only the last counts.
type Switcher struct {
	rate, channels int
	frameSize      int
	warmup, fade   int // in frames

	hub     *hub
	cur     io.Reader
	old     io.Reader // chain at end of life during a fade (nil otherwise)
	fadeAt  int       // fade frames already done
	emitted int64     // output frames already produced: the instant of the signal to which the next one belongs
	out     []byte
	buf     []byte // output block
	oldBuf  []byte // block of the old chain during a fade
	err     error

	mu      sync.Mutex
	pending func(io.Reader) io.Reader
}

// NewSwitcher returns a Switcher that processes src with the chain build. If sampleRate <= 0, no
// change is possible and build is applied as is.
func NewSwitcher(src io.Reader, sampleRate, channels int, build func(io.Reader) io.Reader) *Switcher {
	if channels < 1 {
		channels = 1
	}
	s := &Switcher{
		rate: sampleRate, channels: channels, frameSize: channels * bytesPerSm,
		warmup: int(switchWarmupMs / 1000 * float64(sampleRate)),
		fade:   int(switchFadeMs / 1000 * float64(sampleRate)),
		hub:    &hub{src: src},
	}
	s.cur = build(s.hub.branch(0))
	return s
}

// Swap replaces the chain with build, at the next block. Safe from any goroutine.
func (s *Switcher) Swap(build func(io.Reader) io.Reader) {
	s.mu.Lock()
	s.pending = build
	s.mu.Unlock()
}

func (s *Switcher) Read(p []byte) (int, error) {
	for len(s.out) == 0 {
		if s.err != nil {
			return 0, s.err
		}
		s.next()
	}
	n := copy(p, s.out)
	s.out = s.out[n:]
	return n, nil
}

// next produces an output block.
func (s *Switcher) next() {
	if s.old == nil && s.rate > 0 {
		s.mu.Lock()
		build := s.pending
		s.pending = nil
		s.mu.Unlock()
		if build != nil {
			s.startFade(build)
		}
	}
	// reused buffers: next is only called when all of s.out, which points to s.buf, has been returned
	if s.buf == nil {
		s.buf = make([]byte, switchBlock*s.frameSize)
	}
	buf := s.buf
	n, err := io.ReadFull(s.cur, buf)
	buf = buf[:n-n%s.frameSize]
	if s.old != nil {
		if s.oldBuf == nil {
			s.oldBuf = make([]byte, switchBlock*s.frameSize)
		}
		old := s.oldBuf[:len(buf)]
		m, _ := io.ReadFull(s.old, old)
		m -= m % s.frameSize
		s.mix(buf[:m], old[:m])
		if m < len(buf) { // the old chain ends earlier: should not happen, both have the same length
			s.old = nil
		}
	}
	s.emitted += int64(len(buf) / s.frameSize)
	s.hub.trim((s.emitted - int64(s.warmup)) * int64(s.frameSize))
	s.out = buf
	if err != nil {
		if err == io.ErrUnexpectedEOF {
			err = io.EOF
		}
		s.err = err
	}
}

// startFade builds the new chain, brings it up to steady state on the history and starts the fade.
func (s *Switcher) startFade(build func(io.Reader) io.Reader) {
	start := s.emitted - int64(s.warmup)
	if start < 0 {
		start = 0
	}
	if base := s.hub.base / int64(s.frameSize); start < base { // history already discarded (should not happen)
		start = base
	}
	nc := build(s.hub.branch(start * int64(s.frameSize)))
	// the output of frames [start, emitted[ has already been heard: we throw it away
	io.CopyN(io.Discard, nc, (s.emitted-start)*int64(s.frameSize))
	s.old, s.cur, s.fadeAt = s.cur, nc, 0
}

// mix takes buf (new chain) from the old output old to the new one, linearly.
func (s *Switcher) mix(buf, old []byte) {
	frames := len(old) / s.frameSize
	for f := 0; f < frames; f++ {
		t := 1.0
		if s.fadeAt+f < s.fade {
			t = float64(s.fadeAt+f+1) / float64(s.fade)
		}
		for ch := 0; ch < s.channels; ch++ {
			j := f*s.frameSize + ch*bytesPerSm
			a := float64(int16(uint16(old[j]) | uint16(old[j+1])<<8))
			b := float64(int16(uint16(buf[j]) | uint16(buf[j+1])<<8))
			v := uint16(int16(math.Max(-32768, math.Min(32767, math.Round(a+(b-a)*t)))))
			buf[j], buf[j+1] = byte(v), byte(v>>8)
		}
	}
	s.fadeAt += frames
	if s.fadeAt >= s.fade {
		s.old = nil
	}
}

// ---------------------------------------------------------------- hub

// hub reads the source only once and keeps what it has read: several branches (the old and the new
// chain) each walk through it at their own position. Bytes before base are discarded.
type hub struct {
	src  io.Reader
	data []byte
	base int64 // absolute position (in bytes) of the first byte of data
	err  error
}

func (h *hub) end() int64 { return h.base + int64(len(h.data)) }

// trim discards the bytes before pos, in batches so as not to copy the history at every block.
func (h *hub) trim(pos int64) {
	if n := pos - h.base; n >= 2*hubReadSize {
		if n > int64(len(h.data)) {
			n = int64(len(h.data))
		}
		h.data = append(h.data[:0], h.data[n:]...)
		h.base += n
	}
}

func (h *hub) branch(pos int64) *branch { return &branch{h: h, pos: pos} }

type branch struct {
	h   *hub
	pos int64
}

func (b *branch) Read(p []byte) (int, error) {
	h := b.h
	for b.pos >= h.end() {
		if h.err != nil {
			return 0, h.err
		}
		// the source writes directly after the history, without an intermediate buffer
		end := len(h.data)
		h.data = slices.Grow(h.data, hubReadSize)
		n, err := h.src.Read(h.data[end : end+hubReadSize])
		h.data = h.data[:end+n]
		h.err = err
	}
	n := copy(p, h.data[b.pos-h.base:])
	b.pos += int64(n)
	return n, nil
}
