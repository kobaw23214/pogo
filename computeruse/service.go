package computeruse

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sync"
	"time"

	"github.com/yosukeno/pogo/computeruse/ledger"
)

// Service owns the opt-in, dedicated device listener. The main web listener
// never accepts device certificates as user credentials or issues commands to
// clients over HTTP. A finite lab and a persistent installation use the same
// control plane, but not the same trust roots.
type Service struct {
	*Gateway
	Endpoint, Pin string
	issuer        *x509.Certificate
	key           *ecdsa.PrivateKey
	listener      net.Listener
	server        *http.Server
	pairMu        sync.Mutex
	pairs         map[string]*pairing
	limits        map[string]attempts
}

type certificates struct {
	Issuer, IssuerKey, Server, ServerKey []byte
}

func createCertificates(host string) (certificates, error) {
	var data certificates
	start := time.Now().Add(-5 * time.Minute)
	for _, ca := range []bool{true, false} {
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			return data, err
		}
		der, err := x509.MarshalECPrivateKey(key)
		if err != nil {
			return data, err
		}
		spec := &x509.Certificate{Subject: pkix.Name{CommonName: "Pogo computer gateway"}, NotBefore: start,
			NotAfter: start.AddDate(2, 0, 0), BasicConstraintsValid: true, KeyUsage: x509.KeyUsageDigitalSignature}
		if ca {
			spec.Subject.CommonName = "Pogo device issuer"
			spec.NotAfter = start.AddDate(10, 0, 0)
			spec.IsCA = true
			spec.MaxPathLenZero = true
			spec.KeyUsage = x509.KeyUsageCertSign
		} else {
			spec.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}
			if ip := net.ParseIP(host); ip != nil {
				spec.IPAddresses = []net.IP{ip}
			} else {
				spec.DNSNames = []string{host}
			}
		}
		cert, err := x509.CreateCertificate(rand.Reader, spec, spec, &key.PublicKey, key)
		if err != nil {
			return data, err
		}
		if ca {
			data.Issuer, data.IssuerKey = cert, der
		} else {
			data.Server, data.ServerKey = cert, der
		}
	}
	return data, nil
}

func privateState(dir, host string) (certificates, error) {
	var data certificates
	if !filepath.IsAbs(dir) {
		return data, errors.New("POGO_COMPUTER_DIR must be an absolute private directory")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return data, err
	}
	private := func(s os.FileInfo) bool { return runtime.GOOS == "windows" || s.Mode().Perm()&0077 == 0 }
	if info, err := os.Lstat(dir); err != nil || !info.IsDir() || !private(info) {
		return data, errors.New("computer directory must be private (0700) and not a symlink")
	}
	path := filepath.Join(dir, "identity.json")
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		if _, dbErr := os.Lstat(filepath.Join(dir, "devices.db")); !errors.Is(dbErr, os.ErrNotExist) {
			return data, errors.New("existing computer ledger has no matching identity")
		}
		data, err = createCertificates(host)
		if err != nil {
			return data, err
		}
		f, err := os.OpenFile(path, os.O_EXCL|os.O_CREATE|os.O_WRONLY, 0600)
		if err != nil {
			return data, err
		}
		err = json.NewEncoder(f).Encode(data)
		return data, errors.Join(err, f.Sync(), f.Close())
	}
	if err != nil || !info.Mode().IsRegular() || !private(info) || info.Size() > 32768 {
		return data, errors.New("invalid computer identity file")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return data, err
	}
	err = json.Unmarshal(raw, &data)
	return data, err
}

// Listen starts only on explicit configuration. PublicURL is an HTTPS
// origin, used when the local listener is behind a TCP port mapping.
func Listen(addr, publicURL, dir string) (*Service, error) {
	return ListenWithServerName(addr, publicURL, dir, "Pogo")
}

// ListenWithServerName advertises the host's display name to AwesomeDive.
// This public label does not replace certificate verification or pairing.
func ListenWithServerName(addr, publicURL, dir, name string) (*Service, error) {
	discovery, err := DiscoveryHandler(name)
	if err != nil {
		return nil, err
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	ok := false
	defer func() {
		if !ok {
			ln.Close()
		}
	}()
	local := ln.Addr().(*net.TCPAddr)
	if publicURL == "" {
		if local.IP.IsUnspecified() {
			return nil, errors.New("wildcard computer listener requires POGO_COMPUTER_PUBLIC_URL")
		}
		publicURL = "https://" + local.String()
	}
	u, err := url.Parse(publicURL)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Path != "" && u.Path != "/" || u.RawQuery != "" || u.Fragment != "" || u.ForceQuery {
		return nil, errors.New("expected HTTPS computer gateway origin")
	}
	data, err := privateState(dir, u.Hostname())
	if err != nil {
		return nil, err
	}
	cert, err := x509.ParseCertificate(data.Server)
	if err != nil {
		return nil, err
	}
	key, err := x509.ParseECPrivateKey(data.ServerKey)
	if err != nil || !key.PublicKey.Equal(cert.PublicKey) || cert.VerifyHostname(u.Hostname()) != nil || time.Now().After(cert.NotAfter) {
		return nil, errors.New("computer server certificate invalid or bound to another host")
	}
	ca, err := x509.ParseCertificate(data.Issuer)
	if err != nil {
		return nil, err
	}
	signer, err := x509.ParseECPrivateKey(data.IssuerKey)
	if err != nil || !ca.IsCA || !signer.PublicKey.Equal(ca.PublicKey) || time.Now().After(ca.NotAfter) {
		return nil, errors.New("invalid computer issuer")
	}
	db, err := ledger.Open(filepath.Join(dir, "devices.db"))
	if err != nil {
		return nil, err
	}
	srv := &Service{Gateway: New(db), Endpoint: "https://" + u.Host, Pin: Fingerprint(cert), issuer: ca, key: signer, listener: ln, pairs: map[string]*pairing{}, limits: map[string]attempts{}}
	pool := x509.NewCertPool()
	pool.AddCert(ca)
	tlsConfig := ServerTLS(tls.Certificate{Certificate: [][]byte{cert.Raw}, PrivateKey: key, Leaf: cert}, pool)
	// Discovery and enrollment precede issuance. All node handlers check
	// VerifiedChains and the exact certificate pin in the ledger.
	tlsConfig.ClientAuth = tls.VerifyClientCertIfGiven
	mux := http.NewServeMux()
	mux.Handle(DiscoveryPath, discovery)
	mux.HandleFunc("POST /device-enroll/v1/{op}", srv.enroll)
	mux.Handle("GET "+ConnectPath, srv.Gateway)
	mux.Handle("GET "+ManagementPath, srv.Gateway)
	mux.Handle("GET "+PreviewPath, srv.Gateway)
	mux.HandleFunc("POST /node/v1/frames/{id}", srv.Gateway.uploadFrame)
	srv.server = &http.Server{Handler: mux, TLSConfig: tlsConfig, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, WriteTimeout: 15 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 8192}
	ok = true
	go func() {
		if e := srv.server.ServeTLS(ln, "", ""); e != nil && !errors.Is(e, http.ErrServerClosed) {
			fmt.Fprintln(os.Stderr, "pogo: computer gateway stopped:", e)
			srv.Gateway.Close()
		}
	}()
	return srv, nil
}

func (s *Service) Close() error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := s.server.Shutdown(ctx)
	s.listener.Close()
	s.Gateway.Close()
	return errors.Join(err, s.store.Close())
}

type Item struct {
	ID               string `json:"id"`
	Name             string `json:"name"`
	Fingerprint      string `json:"fingerprint"`
	State            string `json:"state"`
	Busy             bool   `json:"busy"`
	LiveControl      bool   `json:"live_control"`
	Managed          bool   `json:"managed"`
	ControlConnected bool   `json:"control_connected"`
	Version          string `json:"client_version,omitempty"`
	// A private remote endpoint is only a routing hint, never a credential.
	Address      string   `json:"-"`
	Capabilities []string `json:"capabilities"`
	Pending      int      `json:"pending_actions"`
}

func (s *Service) List(principal string) ([]Item, error) {
	display, err := s.store.DisplayIdentities(principal)
	if err != nil {
		return nil, err
	}
	devices, err := s.Devices(principal)
	if err != nil {
		return nil, err
	}
	items := make([]Item, 0, len(devices))
	for _, d := range devices {
		if d.Capabilities == nil {
			d.Capabilities = []string{}
		}
		pending, err := s.store.Unresolved(principal, d.Device)
		if err != nil {
			return nil, err
		}
		items = append(items, Item{
			ID: d.Device, Name: display[d.Device].Name, Fingerprint: display[d.Device].Fingerprint,
			State: d.State, Busy: d.Busy, LiveControl: d.LiveControl, Capabilities: d.Capabilities, Pending: len(pending),
			Version: d.Version, Address: d.Address, Managed: d.Managed, ControlConnected: d.ControlConnected,
		})
	}
	return items, nil
}

var safeName = regexp.MustCompile(`^[^[:cntrl:]<>]{1,40}$`)

// CheckReceipts only queries the original node's durable action records.
// An HTTP caller cannot assert success or clear the write barrier itself.
func (s *Service) CheckReceipts(ctx context.Context, principal, device string) (int, error) {
	list, err := s.store.Unresolved(principal, device)
	if err != nil || len(list) == 0 {
		return 0, err
	}
	for _, r := range list {
		if _, err = s.Reconcile(ctx, principal, device, r.ActionID); err != nil && !errors.Is(err, ErrUnknown) {
			return len(list), err
		}
	}
	left, err := s.store.Unresolved(principal, device)
	return len(left), err
}
