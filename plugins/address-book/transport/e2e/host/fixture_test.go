//go:build tailrtc

package main

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/Shu1t3/tailremote/plugins/address-book/transport"
)

func TestSyntheticSession(t *testing.T) {
	dir := t.TempDir()
	videoPath, audioPath := filepath.Join(dir, "video"), filepath.Join(dir, "audio")
	if err := os.WriteFile(videoPath, []byte{0, 0, 0, 1, 9, 1, 0, 0, 0, 1, 9, 2}, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(audioPath, make([]byte, 320), 0600); err != nil {
		t.Fatal(err)
	}
	s, err := newSynthetic(transport.Config{Policy: "auto"}, videoPath, audioPath)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if s.Quality(121, 500) == nil || s.Display("3") == nil || s.Quality(5, 500) != nil || s.Audio(false) != nil {
		t.Fatal("controls")
	}
	start := time.Now()
	if v, a := s.media.next(start); len(v) != 6 || v[5] != 1 || a != nil {
		t.Fatal("video fixture")
	}
	if v, _ := s.media.next(start.Add(100 * time.Millisecond)); len(v) > 0 {
		t.Fatal("frame rate")
	}
	if s.Audio(true) != nil || s.Display("2") != nil {
		t.Fatal("track switch")
	}
	if v, a := s.media.next(start.Add(200 * time.Millisecond)); len(v) != 6 || v[5] != 1 || len(a) != 160 {
		t.Fatal("audio fixture")
	}
	var wg sync.WaitGroup
	wg.Go(s.Close)
	wg.Go(s.Close)
	wg.Wait()
	if _, err := s.Answer("v=0\r\n"); err == nil || s.Audio(true) == nil || s.Display("1") == nil || s.Quality(15, 1000) == nil {
		t.Fatal("closed session accepted media")
	}
}
