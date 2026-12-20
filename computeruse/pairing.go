package computeruse

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"strings"
	"time"

	strict "github.com/go-json-experiment/json"
	"github.com/yosukeno/pogo/computeruse/ledger"
	"github.com/yosukeno/pogo/computeruse/protocol"
)

const pairTTL = 5 * time.Minute

type attempts struct {
	expires time.Time
	count   int
}
type pairing struct {
	expires, nextPoll                                       time.Time
	code, principal, account, alias, fingerprint, challenge string
	secret                                                  [32]byte
	pub                                                     *ecdsa.PublicKey
	misses                                                  int
}

var ErrPairing = errors.New("pairing could not be completed")

func randomSecret() string {
	var buf [32]byte
	rand.Read(buf[:])
	return base64.RawURLEncoding.EncodeToString(buf[:])
}

func (s *Service) allowLocked(key string, limit int, now time.Time) bool {
	for id, p := range s.pairs {
		if !now.Before(p.expires) {
			delete(s.pairs, id)
		}
	}
	for id, a := range s.limits {
		if !now.Before(a.expires) {
			delete(s.limits, id)
		}
	}
	a := s.limits[key]
	if a.count == 0 {
		if len(s.limits) >= 1024 {
			return false
		}
		a.expires = now.Add(time.Minute)
	}
	if a.count >= limit {
		return false
	}
	a.count++
	s.limits[key] = a
	return true
}

func (s *Service) Approve(principal, account, code, finger, alias string) error {
	now := time.Now()
	s.pairMu.Lock()
	defer s.pairMu.Unlock()
	if !s.allowLocked("approve:"+principal, 12, now) {
		return ErrPairing
	}
	code = strings.ToUpper(strings.TrimSpace(code))
	finger = strings.ToLower(strings.TrimSpace(finger))
	alias = strings.TrimSpace(alias)
	if principal == "" || len(code) != 8 || !safeName.MatchString(alias) || (len(finger) != 12 && len(finger) != 64) {
		return ErrPairing
	}
	for id, p := range s.pairs {
		if p.code != code || p.principal != "" {
			continue
		}
		if !strings.HasPrefix(p.fingerprint, finger) {
			p.misses++
			if p.misses >= 5 {
				delete(s.pairs, id)
			}
			return ErrPairing
		}
		p.code = ""
		p.principal, p.account, p.alias, p.challenge = principal, account, alias, randomSecret()
		p.nextPoll = time.Time{}
		return nil
	}
	return ErrPairing
}

// Invalidate pending approvals before an account or login loses authority.
func (s *Service) CancelPairing(principal string) {
	s.pairMu.Lock()
	defer s.pairMu.Unlock()
	for k, p := range s.pairs {
		if p.principal == principal {
			delete(s.pairs, k)
		}
	}
}

func respond(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(v)
}

func (s *Service) enroll(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.TLS == nil || r.Header.Get("Cookie") != "" || r.Header.Get("Origin") != "" || r.URL.RawQuery != "" {
		http.Error(w, "invalid enrollment", 400)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 8192)
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	op := r.PathValue("op")
	if op != "requests" && op != "poll" && op != "confirm" {
		http.NotFound(w, r)
		return
	}
	s.pairMu.Lock()
	allowed := s.allowLocked("node:"+host+":"+op, 60, time.Now())
	s.pairMu.Unlock()
	if !allowed {
		http.Error(w, "rate limited", 429)
		return
	}
	obj, err := s.pairStep(op, r)
	if err != nil {
		http.Error(w, "invalid or expired enrollment", 400)
		return
	}
	respond(w, obj)
}
func (s *Service) pairStep(op string, r *http.Request) (any, error) {
	now := time.Now()
	if op == "requests" {
		var in struct {
			Name string `json:"name"`
			CSR  []byte `json:"csr"`
		}
		if strict.UnmarshalRead(r.Body, &in, strict.RejectUnknownMembers(true)) != nil || !safeName.MatchString(in.Name) {
			return nil, ErrPairing
		}
		csr, err := x509.ParseCertificateRequest(in.CSR)
		if err != nil || csr.CheckSignature() != nil {
			return nil, ErrPairing
		}
		pub, ok := csr.PublicKey.(*ecdsa.PublicKey)
		if !ok || pub.Curve != elliptic.P256() {
			return nil, ErrPairing
		}
		h := sha256.Sum256(csr.RawSubjectPublicKeyInfo)
		secret, id := randomSecret(), protocol.NewID()
		p := &pairing{expires: now.Add(pairTTL), pub: pub, fingerprint: hex.EncodeToString(h[:]), secret: sha256.Sum256([]byte(secret))}
		s.pairMu.Lock()
		defer s.pairMu.Unlock()
		if len(s.pairs) >= 128 {
			return nil, ErrPairing
		}
		for {
			p.code = rand.Text()[:8]
			unique := true
			for _, other := range s.pairs {
				if other.code == p.code {
					unique = false
					break
				}
			}
			if unique {
				break
			}
		}
		s.pairs[id] = p
		return map[string]any{"request_id": id, "user_code": p.code, "poll_secret": secret, "expires_in": 300, "fingerprint": p.fingerprint}, nil
	}
	var in struct {
		RequestID string `json:"request_id"`
		Signature []byte `json:"signature,omitempty"`
	}
	if strict.UnmarshalRead(r.Body, &in, strict.RejectUnknownMembers(true)) != nil {
		return nil, ErrPairing
	}
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	h := sha256.Sum256([]byte(token))
	s.pairMu.Lock()
	defer s.pairMu.Unlock()
	p := s.pairs[in.RequestID]
	if !ok || p == nil || !now.Before(p.expires) || subtle.ConstantTimeCompare(h[:], p.secret[:]) != 1 {
		return nil, ErrPairing
	}
	if op == "poll" {
		if now.Before(p.nextPoll) {
			return nil, ErrPairing
		}
		p.nextPoll = now.Add(4 * time.Second)
		if p.principal == "" {
			return map[string]string{"state": "pending"}, nil
		}
		return map[string]string{"state": "approved", "account": p.account, "alias": p.alias, "challenge": p.challenge, "principal": p.principal}, nil
	}
	if p.principal == "" {
		return nil, ErrPairing
	}
	delete(s.pairs, in.RequestID)
	digest := sha256.Sum256([]byte(p.challenge))
	if !ecdsa.VerifyASN1(p.pub, digest[:], in.Signature) {
		return nil, ErrPairing
	}
	id := protocol.NewID()
	leaf := &x509.Certificate{Subject: pkix.Name{CommonName: id}, NotBefore: now.Add(-2 * time.Minute), NotAfter: now.Add(30 * 24 * time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}, BasicConstraintsValid: true}
	der, err := x509.CreateCertificate(rand.Reader, leaf, s.issuer, p.pub, s.key)
	if err != nil {
		return nil, err
	}
	hash := sha256.Sum256(der)
	d := ledger.Device{ID: id, Principal: p.principal, Fingerprint: hex.EncodeToString(hash[:])}
	if err := s.store.RegisterNamed(d, p.alias, p.fingerprint); err != nil {
		return nil, err
	}
	return map[string]any{"device": id, "principal": p.principal, "certificate": der}, nil
}
