package sim

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"time"

	"github.com/yosukeno/pogo/computeruse/protocol"
	"nhooyr.io/websocket"
)

var (
	errDial = errors.New("Computer Use mTLS connection failed")
	errLink = errors.New("Computer Use connection lost")
)

// Run opens one authenticated connection. Normal WebSocket shutdown returns
// nil. Cancellation, unexpected disconnect and protocol failures abort the
// connection without retrying or carrying over any grant.
func (n *Node) Run(ctx context.Context, endpoint string, cfg *tls.Config) error {
	if !n.running.TryLock() {
		return errors.New("simulated node already running")
	}
	defer n.running.Unlock()
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "wss" || u.Hostname() == "" || u.User != nil ||
		u.EscapedPath() != "/node/v1/connect" || strings.ContainsAny(endpoint, "?#") {
		return errors.New("expected wss://host/node/v1/connect without credentials")
	}
	if cfg == nil || cfg.InsecureSkipVerify || cfg.RootCAs == nil ||
		(cfg.ServerName != "" && cfg.ServerName != u.Hostname()) ||
		len(cfg.Certificates) != 1 || len(cfg.Certificates[0].Certificate) == 0 || cfg.Certificates[0].PrivateKey == nil {
		return errors.New("expected a trusted server CA and one client certificate")
	}
	cert := cfg.Certificates[0]
	if err := n.bind(endpoint, sha256.Sum256(cert.Certificate[0])); err != nil {
		return err
	}
	hello := protocol.Message{Type: "hello", ID: protocol.NewID(), Login: n.login, Device: n.Device,
		ClientVersion: clientVersion, Capabilities: capabilities, State: "ready"}
	data, err := protocol.Encode(hello)
	if err != nil {
		return errProtocol
	}

	// Require a TLS client certificate request on every connection. Neither
	// redirects nor proxy settings can forward device credentials elsewhere.
	var requested atomic.Bool
	settings := &tls.Config{
		MinVersion: tls.VersionTLS13, ServerName: u.Hostname(), RootCAs: cfg.RootCAs,
		NextProtos: []string{"http/1.1"},
		GetClientCertificate: func(req *tls.CertificateRequestInfo) (*tls.Certificate, error) {
			if err := req.SupportsCertificate(&cert); err != nil {
				return nil, err
			}
			requested.Store(true)
			return &cert, nil
		},
	}
	transport := &http.Transport{TLSClientConfig: settings}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	dial, cancel := context.WithTimeout(ctx, 5*time.Second)
	ws, response, err := websocket.Dial(dial, endpoint, &websocket.DialOptions{HTTPClient: client, Subprotocols: []string{protocol.Subprotocol}})
	cancel()
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errDial
	}
	defer ws.CloseNow()
	if !requested.Load() || ws.Subprotocol() != protocol.Subprotocol || len(response.Header.Values("Sec-WebSocket-Protocol")) != 1 {
		return errDial
	}

	ws.SetReadLimit(protocol.MaxBytes)
	handshake, done := context.WithTimeout(ctx, 5*time.Second)
	defer done()
	sent := time.Now()
	if err = ws.Write(handshake, websocket.MessageText, data); err != nil {
		return errDial
	}
	welcome, err := read(handshake, ws)
	done()
	if err != nil {
		return errDial
	}
	s, err := n.open(hello.ID, welcome, sent, time.Now)
	if err != nil {
		return err
	}
	err = s.serve(ctx, ws, time.Duration(welcome.PingMS)*time.Millisecond)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	switch websocket.CloseStatus(err) {
	case websocket.StatusNormalClosure, websocket.StatusGoingAway:
		return nil
	}
	// Peer close reasons, TLS errors and decoder diagnostics may contain data.
	if errors.Is(err, errProtocol) {
		return errProtocol
	}
	return errLink
}

func read(ctx context.Context, ws *websocket.Conn) (protocol.Message, error) {
	kind, data, err := ws.Read(ctx)
	if err != nil {
		return protocol.Message{}, err
	}
	if kind != websocket.MessageText {
		return protocol.Message{}, errProtocol
	}
	m, err := protocol.Decode(data)
	if err != nil {
		return protocol.Message{}, errProtocol
	}
	return m, nil
}

// The read pump keeps WebSocket control frames flowing while the session
// waits for pong. No application command queue survives a disconnect.
func (s *session) serve(ctx context.Context, ws *websocket.Conn, ping time.Duration) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer func() { s.active = nil }()
	in := make(chan protocol.Message)
	lost := make(chan error, 1)
	go func() {
		for {
			m, err := read(ctx, ws)
			if err != nil {
				lost <- err
				cancel()
				return
			}
			select {
			case in <- m:
			case <-ctx.Done():
				return
			}
		}
	}()
	go func() {
		tick := time.NewTicker(ping)
		defer tick.Stop()
		misses := 0
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				probe, finish := context.WithTimeout(ctx, ping)
				err := ws.Ping(probe)
				finish()
				if err == nil {
					misses = 0
					continue
				}
				misses++
				if misses >= 2 {
					cancel()
					return
				}
			}
		}
	}()

	send := func(m protocol.Message) error {
		data, err := protocol.Encode(m)
		if err != nil {
			return errProtocol
		}
		write, done := context.WithTimeout(ctx, 2*time.Second)
		defer done()
		if err := ws.Write(write, websocket.MessageText, data); err != nil {
			return err
		}
		return ctx.Err()
	}
	timer := time.NewTimer(time.Hour)
	defer timer.Stop()
	for {
		var alarm <-chan time.Time
		if s.active != nil {
			timer.Reset(time.Until(s.active.expires()))
			alarm = timer.C
		}
		select {
		case <-ctx.Done():
			select {
			case err := <-lost:
				return err
			default:
				return ctx.Err()
			}
		case <-alarm:
			if stop := s.expire(); stop != nil {
				if err := send(*stop); err != nil {
					return err
				}
			}
		case m := <-in:
			if err := s.handle(m, send); err != nil {
				return err
			}
		}
	}
}
