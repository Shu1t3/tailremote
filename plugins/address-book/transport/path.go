package transport

import (
	"context"
	"errors"
	"time"

	"github.com/pion/ice/v4"
)

// Path is one controlled ICE generation. Native platforms supply the DTLS
// answer from their own TailRTC build. The owner closes Path on every exit.
type Path struct {
	*endpoint
	user, password string
}

func Prepare(ctx context.Context, cfg Config, offer string, lost func()) (*Path, error) {
	e, err := gather(ctx, cfg)
	if err != nil {
		return nil, err
	}
	if err = e.OnConnectionStateChange(func(state ice.ConnectionState) {
		if state == ice.ConnectionStateDisconnected || state == ice.ConnectionStateFailed {
			lost()
		}
	}); err != nil {
		e.Close()
		return nil, errors.New("ICE state listener unavailable")
	}
	u, p, err := e.remote(offer)
	if err != nil {
		e.Close()
		return nil, err
	}
	return &Path{e, u, p}, nil
}

func (e *Path) Answer(sdp string) (string, error) { return e.answer(sdp) }

func (e *Path) Connect(parent context.Context) (*ice.Conn, error) {
	ctx, cancel := context.WithTimeout(parent, 15*time.Second)
	defer cancel()
	conn, err := e.Accept(ctx, e.user, e.password)
	if err != nil {
		return nil, err
	}
	pair, err := e.GetSelectedCandidatePair()
	if err != nil || pair == nil || (e.cfg.Policy == "relay" && (pair.Local.Type() != ice.CandidateTypeRelay || pair.Remote.Type() != ice.CandidateTypeRelay)) {
		return nil, errors.New("invalid selected ICE pair")
	}
	if f := e.cfg.OnPair; f != nil {
		f(pair.Local.Type().String(), pair.Remote.Type().String())
	}
	if f := e.cfg.OnRelayProtocol; f != nil {
		protocol := "direct"
		for _, stat := range e.GetLocalCandidatesStats() {
			if stat.IP == pair.Local.Address() && stat.Port == pair.Local.Port() && stat.RelayProtocol != "" {
				protocol = stat.RelayProtocol
			}
		}
		f(protocol)
	}
	return conn, nil
}
