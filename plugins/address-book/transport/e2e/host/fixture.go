//go:build tailrtc

package main

import (
	"bytes"
	"errors"
	"os"
	"sync"
	"time"

	"github.com/Shu1t3/tailremote/plugins/address-book/transport"
)

// Synthetic capture for the isolated integration host. Every access unit
// is an IDR. Rate changes can skip frames without re-encoding dependencies.
type fixture struct {
	sync.Mutex
	video                      [][]byte
	opus                       []byte
	index, offset              int
	fps, kbps                  int
	muted, reverse             bool
	nextVideo, nextAudio, last time.Time
	frames, bytes              int
	measuredFPS                float64
	measuredKbps               int
}

func loadFixture(videoPath, audioPath string) (*fixture, error) {
	data, err := os.ReadFile(videoPath)
	if err != nil {
		return nil, err
	}
	f := &fixture{fps: 10, kbps: 2000}
	aud := []byte{0, 0, 0, 1, 9}
	for bytes.HasPrefix(data, aud) {
		i := bytes.Index(data[5:], aud)
		if i < 0 {
			f.video = append(f.video, data)
			break
		}
		f.video = append(f.video, data[:5+i])
		data = data[5+i:]
	}
	if len(f.video) == 0 {
		return nil, errors.New("missing video units")
	}
	if audioPath != "" {
		f.opus, err = os.ReadFile(audioPath)
		if err != nil || len(f.opus) == 0 || len(f.opus)%160 != 0 {
			return nil, errors.New("invalid Opus fixture")
		}
	}
	return f, nil
}

func (f *fixture) next(now time.Time) (video, audio []byte) {
	f.Lock()
	defer f.Unlock()
	if !now.Before(f.nextAudio) && !f.muted && len(f.opus) > 0 {
		audio = f.opus[f.offset : f.offset+160]
		f.offset = (f.offset + 160) % len(f.opus)
		f.nextAudio = now.Add(20 * time.Millisecond)
	}
	if !now.Before(f.nextVideo) {
		i := f.index
		if f.reverse {
			i = len(f.video) - 1 - i
		}
		video = f.video[i]
		f.index = (f.index + 1) % len(f.video)
		f.nextVideo = now.Add(max(time.Second/time.Duration(f.fps), time.Millisecond*time.Duration(len(video)*8/f.kbps)))
		f.frames++
		f.bytes += len(video)
	}
	if f.last.IsZero() {
		f.last = now
	}
	if d := now.Sub(f.last); d >= time.Second {
		f.measuredFPS = float64(f.frames) / d.Seconds()
		f.measuredKbps = int(float64(f.bytes*8) / d.Seconds() / 1000)
		f.last = now
		f.frames, f.bytes = 0, 0
	}
	return
}

func (s *syntheticSession) Quality(fps, kbps int) error {
	if fps < 1 || fps > 120 || kbps < 1 || kbps > 100000 || s.closed() {
		return errors.New("invalid quality")
	}
	s.media.Lock()
	s.media.fps, s.media.kbps = fps, kbps
	s.media.Unlock()
	return nil
}

func (s *syntheticSession) Audio(enabled bool) error {
	if s.closed() || len(s.media.opus) == 0 {
		return errors.New("audio unavailable")
	}
	s.media.Lock()
	s.media.muted = !enabled
	s.media.Unlock()
	return nil
}

func (s *syntheticSession) Display(id string) error {
	if s.closed() || (id != "1" && id != "2") {
		return errors.New("display unavailable")
	}
	s.media.Lock()
	s.media.reverse = id == "2"
	s.media.Unlock()
	return nil
}

func (s *syntheticSession) Stats() (float64, int) {
	s.media.Lock()
	defer s.media.Unlock()
	return s.media.measuredFPS, s.media.measuredKbps
}

type syntheticSession struct {
	*transport.Session
	media   *fixture
	stopped chan struct{}
}

func newSynthetic(cfg transport.Config, videoPath, audioPath string) (*syntheticSession, error) {
	f, err := loadFixture(videoPath, audioPath)
	if err != nil {
		return nil, err
	}
	rt, err := transport.New(cfg)
	if err != nil {
		return nil, err
	}
	s := &syntheticSession{Session: rt, media: f, stopped: make(chan struct{})}
	go s.stream()
	return s, nil
}

func (s *syntheticSession) closed() bool {
	select {
	case <-s.Done():
		return true
	default:
		return false
	}
}

func (s *syntheticSession) Close() {
	s.Session.Close()
	<-s.stopped
}

func (s *syntheticSession) stream() {
	defer close(s.stopped)
	select {
	case <-s.Connected():
	case <-s.Done():
		return
	}
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	start := time.Now()
	for {
		select {
		case <-s.Done():
			return
		case now := <-ticker.C:
			video, audio := s.media.next(now)
			elapsed := now.Sub(start)
			if len(audio) > 0 {
				_ = s.SendOpus(audio, uint32(elapsed.Milliseconds()*48))
			}
			if len(video) > 0 {
				_, _ = s.SendH264(video, uint32(elapsed.Milliseconds()*90), true)
			}
		}
	}
}
