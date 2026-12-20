package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"io"
	"log"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yosukeno/pogo/computeruse/protocol"
	"nhooyr.io/websocket"
)

type testGateway struct {
	ctx           context.Context
	dir, endpoint string
	connections   chan link
}

type link struct {
	*websocket.Conn
	id string
}

func gateway(t *testing.T, subprotocol string, mutual bool) *testGateway {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	t.Cleanup(cancel)
	g := &testGateway{ctx: ctx, dir: t.TempDir(), connections: make(chan link, 2)}
	write := func(name, kind string, der []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(g.dir, name), pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: der}), 0600); err != nil {
			t.Fatal(err)
		}
	}
	clients := x509.NewCertPool()
	for i, id := range []string{"win_a", "win_b"} {
		pub, key, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		template := &x509.Certificate{SerialNumber: big.NewInt(int64(i + 1)), Subject: pkix.Name{CommonName: id}, NotBefore: time.Now().Add(-time.Hour),
			NotAfter: time.Now().Add(time.Hour), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}
		der, err := x509.CreateCertificate(rand.Reader, template, template, pub, key)
		if err != nil {
			t.Fatal(err)
		}
		cert, err := x509.ParseCertificate(der)
		if err != nil {
			t.Fatal(err)
		}
		clients.AddCert(cert)
		rawKey, err := x509.MarshalPKCS8PrivateKey(key)
		if err != nil {
			t.Fatal(err)
		}
		write(id+".crt", "CERTIFICATE", der)
		write(id+".key", "PRIVATE KEY", rawKey)
	}
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		opts := &websocket.AcceptOptions{}
		if subprotocol != "" {
			opts.Subprotocols = []string{subprotocol}
		}
		ws, err := websocket.Accept(w, r, opts)
		if err != nil {
			return
		}
		if !mutual || subprotocol == "" {
			defer ws.CloseNow()
			if _, _, err := ws.Read(ctx); err == nil {
				t.Error("sent hello without mutual TLS or protocol")
			}
			return
		}
		msg, err := receive(ctx, ws)
		if err != nil || msg.Type != "hello" || msg.Device != r.TLS.PeerCertificates[0].Subject.CommonName || msg.State != "ready" {
			ws.CloseNow()
			t.Error("bad hello or device mismatch")
			return
		}
		conn := protocol.NewID()
		err = send(ctx, ws, protocol.Message{Type: "welcome", ID: protocol.NewID(), Conn: conn, ReplyTo: msg.ID,
			ServerTimeMS: time.Now().UnixMilli(), PingMS: 15000, RenewMS: 3000, WatchdogMS: 10000})
		if err != nil {
			ws.CloseNow()
			return
		}
		// The test owns the upgraded connection after the welcome.
		select {
		case g.connections <- link{ws, conn}:
		case <-ctx.Done():
			ws.CloseNow()
		}
	}))
	server.Config.ErrorLog = log.New(io.Discard, "", 0)
	if mutual {
		server.TLS = &tls.Config{ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: clients}
	}
	server.StartTLS()
	t.Cleanup(server.Close)
	write("ca.pem", "CERTIFICATE", server.Certificate().Raw)
	g.endpoint = "wss" + strings.TrimPrefix(server.URL, "https") + "/node/v1/connect"
	return g
}

func send(ctx context.Context, ws *websocket.Conn, m protocol.Message) error {
	data, err := protocol.Encode(m)
	if err != nil {
		return err
	}
	return ws.Write(ctx, websocket.MessageText, data)
}

func receive(ctx context.Context, ws *websocket.Conn) (protocol.Message, error) {
	kind, data, err := ws.Read(ctx)
	if err != nil {
		return protocol.Message{}, err
	}
	if kind != websocket.MessageText {
		return protocol.Message{}, protocol.ErrInvalid
	}
	return protocol.Decode(data)
}

func (g *testGateway) next(t *testing.T) link {
	t.Helper()
	select {
	case ws := <-g.connections:
		t.Cleanup(func() { ws.CloseNow() })
		return ws
	case <-g.ctx.Done():
		t.Fatal("missing hello")
		return link{}
	}
}

func TestCLIConnectAndClose(t *testing.T) {
	g := gateway(t, protocol.Subprotocol, true)
	for _, devices := range []string{"win_a", "win_a,win_b"} {
		done := make(chan error, 1)
		go func() { done <- run(g.ctx, g.endpoint, g.dir, devices, 5*time.Second) }()
		for range strings.Split(devices, ",") {
			if err := g.next(t).Close(websocket.StatusNormalClosure, ""); err != nil {
				t.Fatal(err)
			}
		}
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	for _, devices := range []string{"win_a,win_a", "../win_a", "win_a,", "unregistered"} {
		if _, err := load(g.dir, devices); err == nil {
			t.Fatalf("accepted %q", devices)
		}
	}
	for _, ext := range []string{".key", ".crt"} {
		raw, err := os.ReadFile(filepath.Join(g.dir, "win_a"+ext))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(g.dir, "win_b"+ext), raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := load(g.dir, "win_a,win_b"); err == nil {
		t.Fatal("allowed shared private keys")
	}
}

func TestCLIHandshakeAndFailureExit(t *testing.T) {
	g := gateway(t, protocol.Subprotocol, true)
	noClient := gateway(t, protocol.Subprotocol, false)
	noVersion := gateway(t, "", true)
	for _, target := range []*testGateway{noClient, noVersion} {
		if err := run(g.ctx, target.endpoint, target.dir, "win_a", 3*time.Second); err == nil || errors.Is(err, context.DeadlineExceeded) {
			t.Fatal("did not reject insecure handshake")
		}
	}
	for _, url := range []string{strings.Replace(g.endpoint, "wss:", "ws:", 1), g.endpoint + "?ticket=secret", g.endpoint + "#x", strings.Replace(g.endpoint, "127.0.0.1", "localhost", 1)} {
		if err := run(g.ctx, url, g.dir, "win_a", 2*time.Second); err == nil || strings.Contains(err.Error(), "secret") {
			t.Fatal("invalid URL or host escaped checks")
		}
	}
	done := make(chan error, 1)
	go func() { done <- run(g.ctx, g.endpoint, g.dir, "win_a", 5*time.Second) }()
	ws := g.next(t)
	ws.CloseNow()
	if err := <-done; err == nil || errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("unexpected disconnect not reported")
	}
	go func() { done <- run(g.ctx, g.endpoint, g.dir, "win_a", 200*time.Millisecond) }()
	g.next(t)
	if err := <-done; !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("timeout: %v", err)
	}
}

func TestReconnectReconcilesWithoutRestoringControl(t *testing.T) {
	g := gateway(t, protocol.Subprotocol, true)
	devices, err := load(g.dir, "win_a")
	if err != nil {
		t.Fatal(err)
	}
	d := devices[0]
	done := make(chan error, 1)
	connect := func() link {
		go func() { done <- d.node.Run(g.ctx, g.endpoint, d.config) }()
		return g.next(t)
	}
	wire := connect()
	exchange := func(m protocol.Message, kinds ...string) protocol.Message {
		t.Helper()
		m.ID, m.Conn = protocol.NewID(), wire.id
		if err := send(g.ctx, wire.Conn, m); err != nil {
			t.Fatal(err)
		}
		var reply protocol.Message
		for _, kind := range kinds {
			reply, err = receive(g.ctx, wire.Conn)
			if err != nil || reply.Type != kind || reply.Conn != wire.id || reply.ReplyTo != m.ID {
				t.Fatalf("wanted %s for %s, got %s: %v", kind, m.Type, reply.Type, err)
			}
		}
		return reply
	}
	lease := protocol.Message{Type: "lease.request", Lease: "lease", Fence: 1, Principal: "acct", Agent: "bot", Revision: "rev",
		Session: "session", Run: "run", ModelRoute: "model", Capabilities: []string{"tree", "invoke"}, Mode: "preapproved", Slot: "demo", TTLMS: 60000}
	grant := exchange(lease, "lease.granted")
	observe := protocol.Message{Type: "observe", Lease: lease.Lease, Fence: 1, Window: grant.Window, Mode: "semantic"}
	view := exchange(observe, "observed")
	act := protocol.Message{Type: "act", Lease: lease.Lease, Fence: 1, Window: grant.Window, ActionID: "a", Seq: 1,
		Observation: view.Observation, Op: &protocol.Operation{Kind: "invoke", Ref: "save"}, DeadlineMS: time.Now().Add(3 * time.Second).UnixMilli()}
	exchange(act, "accepted", "result")
	exchange(act, "result")
	wire.CloseNow()
	if err := <-done; err == nil {
		t.Fatal("abnormal shutdown reported success")
	}

	wire = connect()
	if receipt := exchange(protocol.Message{Type: "receipt.get", ActionID: "a"}, "receipt"); receipt.Status != "verified" || receipt.Evidence != "ui_state" {
		t.Fatal("lost original receipt")
	}
	for _, stale := range []protocol.Message{observe, act, lease} {
		if r := exchange(stale, "error"); r.Code != "STALE_LEASE" {
			t.Fatal("old grant survived reconnect")
		}
	}
	lease.Fence, lease.Lease, lease.TTLMS = 2, "new", 1000
	grant = exchange(lease, "lease.granted")
	observe.Fence, observe.Lease, observe.Window = lease.Fence, lease.Lease, grant.Window
	view = exchange(observe, "observed")
	if view.Nodes[1].Name != "保存（1）" {
		t.Fatal("unexpected side-effect count")
	}
	stop, err := receive(g.ctx, wire.Conn)
	if err != nil || stop.Type != "stop" || stop.Reason != "TIMEOUT" || stop.Fence != 2 {
		t.Fatal("local timeout did not revoke lease")
	}
	err = send(g.ctx, wire.Conn, protocol.Message{Type: "stopped", ID: protocol.NewID(), Conn: wire.id, Lease: lease.Lease, Fence: 2, ReplyTo: stop.ID})
	if err != nil {
		t.Fatal(err)
	}
	if r := exchange(observe, "error"); r.Code != "STALE_LEASE" {
		t.Fatal("expired lease survived timeout")
	}
	if err := wire.Close(websocket.StatusNormalClosure, ""); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
