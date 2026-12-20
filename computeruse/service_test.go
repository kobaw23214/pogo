package computeruse

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yosukeno/pogo/computeruse/protocol"
	"nhooyr.io/websocket"
)

// The production HTTPS/WSS listener is bound only to loopback with a private
// throwaway identity. No system trust roots, credentials or app data are used.
type serviceLab struct {
	*Service
	t   *testing.T
	ctx context.Context
	web *http.Client
}

func checkLab(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func newServiceLab(t *testing.T) *serviceLab {
	t.Helper()
	s, err := Listen("127.0.0.1:0", "", filepath.Join(t.TempDir(), "private"))
	checkLab(t, err)
	t.Cleanup(func() { checkLab(t, s.Close()) })
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	t.Cleanup(cancel)
	h := &serviceLab{Service: s, t: t, ctx: ctx}
	h.web = h.client()
	return h
}

func (h *serviceLab) client(pair ...tls.Certificate) *http.Client {
	root := h.server.TLSConfig.Certificates[0].Leaf
	if root == nil || Fingerprint(root) != h.Pin {
		h.t.Fatal("mismatched server identity")
	}
	pool := x509.NewCertPool()
	pool.AddCert(root)
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{
		MinVersion: tls.VersionTLS13, RootCAs: pool, Certificates: pair,
	}}}
	h.t.Cleanup(client.CloseIdleConnections)
	return client
}

func (h *serviceLab) post(c *http.Client, path, mime, token string, body []byte, want int, result any) {
	h.t.Helper()
	req, err := http.NewRequestWithContext(h.ctx, http.MethodPost, h.Endpoint+path, bytes.NewReader(body))
	checkLab(h.t, err)
	req.Header.Set("Content-Type", mime)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := c.Do(req)
	checkLab(h.t, err)
	defer res.Body.Close()
	if res.StatusCode != want || res.Header.Get("Cache-Control") != "no-store" {
		h.t.Fatalf("POST %s returned %d, want %d with no-store", path, res.StatusCode, want)
	}
	if result != nil {
		checkLab(h.t, json.NewDecoder(res.Body).Decode(result))
	}
}

func (h *serviceLab) enroll(op, token string, body any, want int, result any) {
	h.t.Helper()
	b, err := json.Marshal(body)
	checkLab(h.t, err)
	h.post(h.web, "/device-enroll/v1/"+op, "application/json", token, b, want, result)
}

type labPair struct {
	ID          string `json:"request_id"`
	Code        string `json:"user_code"`
	Secret      string `json:"poll_secret"`
	TTL         int    `json:"expires_in"`
	Fingerprint string `json:"fingerprint"`
	key         *ecdsa.PrivateKey
}

func (h *serviceLab) request() labPair {
	h.t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	checkLab(h.t, err)
	csr, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{
		Subject: pkix.Name{CommonName: "claimed-name"}, DNSNames: []string{"forbidden.invalid"},
	}, key)
	checkLab(h.t, err)
	var p labPair
	h.enroll("requests", "", map[string]any{"name": "Windows PC", "csr": csr}, 200, &p)
	pub, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	checkLab(h.t, err)
	hash := sha256.Sum256(pub)
	if p.ID == "" || len(p.Code) != 8 || len(p.Secret) < 43 || p.TTL != 300 || p.Fingerprint != hex.EncodeToString(hash[:]) {
		h.t.Fatal("invalid bootstrap response or public key fingerprint")
	}
	p.key = key
	return p
}

func (h *serviceLab) approve(p labPair) map[string]any {
	h.t.Helper()
	checkLab(h.t, h.Approve("owner", "alice", p.Code, p.Fingerprint[:12], "Lab PC"))
	if h.Approve("other", "bob", p.Code, p.Fingerprint, "Different PC") == nil {
		h.t.Fatal("code was reusable")
	}
	var approval map[string]string
	h.enroll("poll", p.Secret, map[string]string{"request_id": p.ID}, 200, &approval)
	if approval["state"] != "approved" || approval["principal"] != "owner" || approval["alias"] != "Lab PC" || approval["account"] != "alice" || approval["challenge"] == "" {
		h.t.Fatal("node cannot verify approval")
	}
	digest := sha256.Sum256([]byte(approval["challenge"]))
	sig, err := ecdsa.SignASN1(rand.Reader, p.key, digest[:])
	checkLab(h.t, err)
	return map[string]any{"request_id": p.ID, "signature": sig}
}

func (h *serviceLab) issue() (string, *http.Client) {
	h.t.Helper()
	p := h.request()
	proof := h.approve(p)
	var result struct {
		Device, Principal string
		Certificate       []byte
	}
	h.enroll("confirm", p.Secret, proof, 200, &result)
	h.enroll("confirm", p.Secret, proof, 400, nil)
	leaf, err := x509.ParseCertificate(result.Certificate)
	checkLab(h.t, err)
	if result.Principal != "owner" || result.Device == "" || leaf.Subject.CommonName != result.Device || leaf.IsCA || len(leaf.DNSNames) != 0 ||
		!p.key.PublicKey.Equal(leaf.PublicKey) || leaf.CheckSignatureFrom(h.issuer) != nil ||
		len(leaf.ExtKeyUsage) != 1 || leaf.ExtKeyUsage[0] != x509.ExtKeyUsageClientAuth {
		h.t.Fatal("certificate did not bind the approved key to the server-assigned device")
	}
	devices, err := h.List("owner")
	checkLab(h.t, err)
	match := false
	for _, device := range devices {
		if device.ID == result.Device && device.Fingerprint == p.Fingerprint {
			match = true
		}
	}
	if !match {
		h.t.Fatal("device display fingerprint differs from approved key")
	}
	return result.Device, h.client(tls.Certificate{Leaf: leaf, PrivateKey: p.key, Certificate: [][]byte{leaf.Raw}})
}

func TestServicePairing(t *testing.T) {
	h := newServiceLab(t)
	id, client := h.issue()
	rows, err := h.List("owner")
	checkLab(t, err)
	if len(rows) != 1 || rows[0].ID != id || rows[0].Name != "Lab PC" || rows[0].State != "offline" {
		t.Fatal("wrong device registration")
	}
	foreign, err := h.List("other")
	checkLab(t, err)
	if len(foreign) != 0 || h.Revoke("other", id) == nil {
		t.Fatal("cross-account device access")
	}
	checkLab(t, h.Revoke("owner", id))
	rows, err = h.List("owner")
	checkLab(t, err)
	if len(rows) != 0 {
		t.Fatal("revoked device retained")
	}
	// The HTTPS listener allows anonymous enrollment. Its upgrade endpoint
	// must still require the correct, currently authorized mTLS credential.
	for _, caller := range []*http.Client{h.web, client} {
		ws, resp, err := websocket.Dial(h.ctx, "wss://"+strings.TrimPrefix(h.Endpoint, "https://")+ConnectPath,
			&websocket.DialOptions{HTTPClient: caller, Subprotocols: []string{protocol.Subprotocol}})
		if err == nil {
			ws.CloseNow()
			t.Fatal("revoked or anonymous connection upgraded")
		}
		if resp == nil || resp.StatusCode != http.StatusForbidden {
			t.Fatal("expected denial by device authentication")
		}
	}
}

func TestServicePairingRefusals(t *testing.T) {
	h := newServiceLab(t)
	h.enroll("requests", "", map[string]any{"name": "pc", "csr": []byte("bad")}, 400, nil)
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	checkLab(t, err)
	csr, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{}, key)
	checkLab(t, err)
	h.enroll("requests", "", map[string]any{"name": "pc", "csr": csr, "principal": "owner"}, 400, nil)
	csr[len(csr)-1] ^= 1
	h.enroll("requests", "", map[string]any{"name": "pc", "csr": csr}, 400, nil)
	p := h.request()
	query := map[string]string{"request_id": p.ID}
	h.enroll("poll", "wrong", query, 400, nil)
	var status map[string]string
	h.enroll("poll", p.Secret, query, 200, &status)
	if len(status) != 1 || status["state"] != "pending" {
		t.Fatal("unapproved node received account data")
	}
	h.enroll("poll", p.Secret, query, 400, nil)
	h.enroll("confirm", p.Secret, query, 400, nil)
	if h.Approve("owner", "alice", p.Code, strings.Repeat("z", 12), "pc") == nil {
		t.Fatal("wrong fingerprint approved")
	}
	proof := h.approve(p)
	h.enroll("confirm", "wrong", proof, 400, nil)
	bad := map[string]any{"request_id": p.ID, "signature": []byte("bad")}
	h.enroll("confirm", p.Secret, bad, 400, nil)
	h.enroll("confirm", p.Secret, proof, 400, nil)
	p = h.request()
	proof = h.approve(p)
	h.CancelPairing("owner")
	h.enroll("confirm", p.Secret, proof, 400, nil)
	p = h.request()
	h.pairMu.Lock()
	h.pairs[p.ID].expires = time.Now().Add(-time.Second)
	h.pairMu.Unlock()
	if h.Approve("owner", "alice", p.Code, p.Fingerprint, "pc") == nil {
		t.Fatal("expired pairing accepted")
	}
	rows, err := h.List("owner")
	checkLab(t, err)
	if len(rows) != 0 {
		t.Fatal("failed pairing created a registration")
	}
}

// Drive a real visual request across WSS and use its single-use upload ticket
// on a second TLS connection, as the Windows node does.
func (h *serviceLab) visualLease() (*Lease, *http.Client, *websocket.Conn) {
	h.t.Helper()
	id, client := h.issue()
	ws, _, err := websocket.Dial(h.ctx, "wss://"+strings.TrimPrefix(h.Endpoint, "https://")+ConnectPath, &websocket.DialOptions{HTTPClient: client, Subprotocols: []string{protocol.Subprotocol}})
	checkLab(h.t, err)
	h.t.Cleanup(func() { ws.CloseNow() })
	caps := []string{"tree", "image", "point"}
	hello := protocol.Message{Type: "hello", ID: protocol.NewID(), Device: id, Login: "session", ClientVersion: "unit", State: "ready", Capabilities: caps}
	h.send(ws, hello)
	welcome, err := readMessage(h.ctx, ws)
	checkLab(h.t, err)
	if welcome.Type != "welcome" || welcome.ReplyTo != hello.ID {
		h.t.Fatal("unexpected handshake")
	}
	for {
		if _, err := h.lookup("owner", id); err == nil {
			break
		}
		select {
		case <-h.ctx.Done():
			h.t.Fatal("node not ready")
		case <-time.After(time.Millisecond):
		}
	}
	type result struct {
		l   *Lease
		err error
	}
	ch := make(chan result, 1)
	go func() {
		l, err := h.Acquire(h.ctx, Binding{Principal: "owner", Device: id, Agent: "agent", Revision: "r1", Session: "chat", Run: "run", ModelRoute: "local", Capabilities: caps, TTL: time.Minute})
		ch <- result{l, err}
	}()
	q, err := readMessage(h.ctx, ws)
	checkLab(h.t, err)
	if q.Type != "lease.request" || q.Mode != "local_confirm" || q.Conn != welcome.Conn {
		h.t.Fatal("expected local confirmation")
	}
	h.send(ws, protocol.Message{Type: "lease.granted", ID: protocol.NewID(), Conn: q.Conn, ReplyTo: q.ID, Lease: q.Lease, Fence: q.Fence, Window: "window", TTLMS: q.TTLMS, Capabilities: caps})
	r := <-ch
	checkLab(h.t, r.err)
	return r.l, client, ws
}

func (h *serviceLab) send(ws *websocket.Conn, m protocol.Message) {
	h.t.Helper()
	b, err := protocol.Encode(m)
	checkLab(h.t, err)
	checkLab(h.t, ws.Write(h.ctx, websocket.MessageText, b))
}

func TestServiceFrameTicket(t *testing.T) {
	for _, variant := range []string{"valid", "mismatch", "expired", "wrong_mime", "bad_png", "oversized", "stop"} {
		t.Run(variant, func(t *testing.T) {
			h := newServiceLab(t)
			l, client, ws := h.visualLease()
			type result struct {
				o   Observation
				err error
			}
			ch := make(chan result, 1)
			go func() { o, err := l.ObserveVisual(h.ctx); ch <- result{o, err} }()
			q, err := readMessage(h.ctx, ws)
			checkLab(t, err)
			if q.Type != "observe" || q.Mode != "visual" || q.UploadTicket == "" {
				t.Fatal("no visual permission ticket")
			}
			var buf bytes.Buffer
			checkLab(t, png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 4, 3))))
			path := "/node/v1/frames/" + q.ID
			data := buf.Bytes()
			upload := func(want int, out any) {
				t.Helper()
				h.post(client, path, "image/png", q.UploadTicket, data, want, out)
			}
			switch variant {
			case "expired":
				slot := l.p.slot.Load()
				slot.mu.Lock()
				slot.until = time.Now().Add(-time.Second)
				slot.mu.Unlock()
				upload(403, nil)
				return
			case "wrong_mime", "bad_png", "oversized":
				mime, body := "image/jpeg", data
				if variant == "bad_png" {
					mime, body = "image/png", data[:16]
				}
				if variant == "oversized" {
					mime, body = "image/png", make([]byte, (2<<20)+1)
				}
				h.post(client, path, mime, q.UploadTicket, body, 400, nil)
				upload(403, nil)
				return
			case "stop":
				stopped := make(chan error, 1)
				go func() { stopped <- l.Stop(h.ctx) }()
				stop, err := readMessage(h.ctx, ws)
				checkLab(t, err)
				if stop.Type != "stop" {
					t.Fatal("expected stop to interrupt visual observation")
				}
				h.send(ws, protocol.Message{Type: "stopped", ID: protocol.NewID(), Conn: q.Conn, Lease: q.Lease, Fence: q.Fence, ReplyTo: stop.ID})
				checkLab(t, <-stopped)
				if (<-ch).err == nil {
					t.Fatal("stopped observation succeeded")
				}
				upload(403, nil)
				return
			}
			_, other := h.issue()
			h.post(h.web, path, "image/png", q.UploadTicket, data, 403, nil)
			h.post(other, path, "image/png", q.UploadTicket, data, 403, nil)
			h.post(client, path, "image/png", "wrong", data, 403, nil)
			h.post(client, path+"-other", "image/png", q.UploadTicket, data, 403, nil)
			var f protocol.Frame
			upload(200, &f)
			upload(403, nil)
			hash := sha256.Sum256(data)
			if f.Width != 4 || f.Height != 3 || f.SHA256 != hex.EncodeToString(hash[:]) || f.FrameID == "" {
				t.Fatal("incorrect image receipt")
			}
			if variant == "mismatch" {
				f.Width++
			}
			h.send(ws, protocol.Message{Type: "observed", ID: protocol.NewID(), ReplyTo: q.ID, Conn: q.Conn, Lease: q.Lease, Fence: q.Fence, Window: q.Window, Observation: "o1", ValidMS: 10000, Frame: &f})
			r := <-ch
			if variant == "mismatch" {
				if !errors.Is(r.err, ErrProtocol) || len(r.o.Pixels) != 0 {
					t.Fatal("mismatched receipt reached application")
				}
				return
			}
			checkLab(t, r.err)
			if r.o.Frame == nil || *r.o.Frame != f || !bytes.Equal(data, r.o.Pixels) || r.o.MIME != "image/png" || l.p.slot.Load() != nil {
				t.Fatal("incorrect or retained frame")
			}
			for _, op := range []protocol.Operation{{Kind: "point", FrameID: f.FrameID, X: 4, Y: 0}, {Kind: "point", FrameID: "other", X: 0, Y: 0}} {
				if _, err := l.Act(h.ctx, "o1", op); !errors.Is(err, ErrDenied) {
					t.Fatal("unbound point action admitted")
				}
			}
		})
	}
}
