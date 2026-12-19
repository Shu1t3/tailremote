// Isolated one-session test harness, never linked to the product or its server.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pion/ice/v4"
)

type session struct {
	inner, outer            *endpoint
	protocol                atomic.Value
	process                 *exec.Cmd
	cancel                  context.CancelFunc
	wg                      sync.WaitGroup
	until                   atomic.Int64
	sent, received, dropped atomic.Int64
}

func (s *session) close() error {
	var failure error
	if s == nil {
		return nil
	}
	s.cancel()
	if s.outer != nil {
		_ = s.outer.Close()
	}
	if s.inner != nil {
		_ = s.inner.Close()
	}
	s.wg.Wait()
	if s.process != nil && s.process.Process != nil {
		if err := s.process.Wait(); err != nil && !errors.Is(err, context.Canceled) {
			failure = err
			log.Printf("media stopped: %v", err)
		}
	}
	log.Printf("closed: tx=%d rx=%d loss=%d", s.sent.Load(), s.received.Load(), s.dropped.Load())
	return failure
}

func (s *session) media(ctx context.Context, offer string) (string, error) {
	cmd := exec.CommandContext(ctx, "/lab/tr-media", "/lab/sample.h264")
	cmd.Stderr = os.Stderr
	s.process = cmd
	input, err := cmd.StdinPipe()
	if err != nil {
		return "", err
	}

	cmd.Cancel = input.Close
	cmd.WaitDelay = 2 * time.Second
	output, err := cmd.StdoutPipe()
	if err != nil {
		return "", err
	}
	if err = cmd.Start(); err != nil {
		return "", err
	}
	if _, err = io.WriteString(input, offer+"\r\n"); err != nil {
		return "", err
	}
	reader := bufio.NewReader(io.LimitReader(output, 65536))
	var answer strings.Builder
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return "", fmt.Errorf("read answer: %w", err)
		}
		if line == "\r\n" || line == "\n" {
			return answer.String(), nil
		}
		answer.WriteString(line)
	}
}

// Each ICE Conn transports opaque DTLS/SRTP datagrams, not a byte stream.
// The local leg lets the original TailRTC socket keep its normal ICE checks.
func (s *session) pump(dst, src *ice.Conn, count *atomic.Int64) {
	defer s.wg.Done()
	buf := make([]byte, 65536)
	for {
		n, err := src.Read(buf)
		if err != nil {
			return
		}
		if time.Now().UnixNano() < s.until.Load() {
			s.dropped.Add(1)
			continue
		}
		if _, err = dst.Write(buf[:n]); err != nil {
			return
		}
		count.Add(int64(n))
	}
}

func (s *session) start(ctx context.Context, mode, offer string) (string, error) {
	timeout, stop := context.WithTimeout(ctx, 15*time.Second)
	defer stop()
	var err error
	s.outer, err = gather(timeout, mode)
	if err != nil {
		return "", err
	}
	u, p, err := s.outer.remote(offer)
	if err != nil {
		return "", err
	}
	s.inner, err = gather(timeout, "local")
	if err != nil {
		return "", err
	}
	answer, err := s.media(ctx, s.inner.replaceICE(offer))
	if err != nil {
		return "", err
	}
	lu, lp, err := s.inner.remote(answer)
	if err != nil {
		return "", err
	}
	local, err := s.inner.Dial(timeout, lu, lp)
	if err != nil {
		return "", fmt.Errorf("loopback ICE: %w", err)
	}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		dial, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		outside, err := s.outer.Accept(dial, u, p)
		if err != nil {
			log.Printf("browser ICE: %v", err)
			return
		}
		pair, err := s.outer.GetSelectedCandidatePair()
		if err != nil || pair == nil {
			return
		}
		protocol := "direct"
		if pair.Local.Type() == ice.CandidateTypeRelay {
			protocol = ""
			for _, stat := range s.outer.GetLocalCandidatesStats() {
				if stat.IP == pair.Local.Address() && stat.Port == pair.Local.Port() {
					protocol = stat.RelayProtocol
				}
			}
		}
		s.protocol.Store(protocol)
		log.Printf("%s selected %s/%s", mode, pair.Local.Type(), pair.Remote.Type())
		s.wg.Add(2)
		go s.pump(outside, local, &s.sent)
		go s.pump(local, outside, &s.received)
	}()
	return s.outer.replaceICE(answer), nil
}

type lab struct {
	mu      sync.Mutex
	current *session
}

func (l *lab) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	remote, _, _ := net.SplitHostPort(r.RemoteAddr)
	if remote != viewerIP || r.Host != hostIP+":8080" {
		http.Error(w, "lab only", 403)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	mode := r.URL.Query().Get("mode")
	if r.URL.Path == "/offer" || r.URL.Path == "/config" {
		if _, ok := turnURLs[mode]; !ok && mode != "direct" {
			http.Error(w, "invalid mode", 400)
			return
		}
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	switch r.Method + " " + r.URL.Path {
	case "GET /":
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, "<!doctype html><title>TailRTC transport lab</title>")
	case "GET /config":
		servers := []map[string]string{}
		policy := "all"
		if mode != "direct" {
			policy = "relay"
			servers = append(servers, map[string]string{"urls": turnURLs[mode], "username": turnUser, "credential": turnPassword})
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"iceServers": servers, "iceTransportPolicy": policy})
	case "POST /offer":
		if l.current != nil {
			http.Error(w, "session active", 409)
			return
		}
		b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 48<<10))
		if err != nil || !strings.HasPrefix(string(b), "v=0\r\n") || strings.Contains(string(b), "\r\n\r\n") {
			http.Error(w, "bad offer", 400)
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 70*time.Second)
		s := &session{cancel: cancel}
		answer, err := s.start(ctx, mode, string(b))
		if err != nil {
			log.Printf("offer: %v", err)
			s.close()
			http.Error(w, "negotiation failed", 502)
			return
		}
		l.current = s
		go func() {
			<-ctx.Done()
			l.mu.Lock()
			defer l.mu.Unlock()
			if l.current == s {
				l.current = nil
				s.close()
			}
		}()
		w.Header().Set("Content-Type", "application/sdp")
		fmt.Fprint(w, answer)
	case "POST /loss":
		ms, err := strconv.Atoi(r.URL.Query().Get("ms"))
		if l.current == nil || err != nil || ms <= 0 || ms > 5000 {
			http.Error(w, "invalid interval", 400)
			return
		}
		l.current.until.Store(time.Now().Add(time.Duration(ms) * time.Millisecond).UnixNano())
		w.WriteHeader(204)
	case "GET /stats":
		if l.current == nil {
			http.Error(w, "no session", 404)
			return
		}
		s := l.current
		json.NewEncoder(w).Encode(map[string]any{"protocol": s.protocol.Load(), "tx": s.sent.Load(), "rx": s.received.Load(), "dropped": s.dropped.Load()})
	case "POST /stop":
		err := l.current.close()
		l.current = nil
		if err != nil {
			http.Error(w, "media failed", 500)
			return
		}
		w.WriteHeader(204)
	default:
		http.NotFound(w, r)
	}
}

func main() {
	if _, err := os.Stat("/.dockerenv"); err != nil {
		log.Fatal("only run inside the isolated lab")
	}
	srv := http.Server{Addr: hostIP + ":8080", Handler: &lab{}, ReadTimeout: 5 * time.Second, WriteTimeout: 25 * time.Second, IdleTimeout: 30 * time.Second}
	log.Print("lab listening")
	if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
}
