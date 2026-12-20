// Package culabcert creates an ephemeral PKI for isolated Computer Use tests.
// It never persists the signing key or server key. Do not use it for enrollment.
package culabcert

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"time"
)

// CA holds one isolated test instance. The pool trusts only this lab CA.
type CA struct {
	Pool   *x509.CertPool
	Server tls.Certificate
	cert   *x509.Certificate
	key    *ecdsa.PrivateKey
	export sync.Mutex
}

func sign(template, issuer *x509.Certificate, key, signer *ecdsa.PrivateKey) (tls.Certificate, error) {
	der, err := x509.CreateCertificate(rand.Reader, template, issuer, &key.PublicKey, signer)
	if err != nil {
		return tls.Certificate{}, err
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		return tls.Certificate{}, err
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leaf}, nil
}

// New issues a server certificate for the specified IP only. All credentials
// expire 30 minutes from now, allowing two minutes of initial clock skew.
func New(ip net.IP) (*CA, error) {
	if ip.To16() == nil || ip.IsUnspecified() || ip.IsMulticast() {
		return nil, errors.New("lab server needs a concrete IP address")
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	root := &x509.Certificate{
		Subject:               pkix.Name{CommonName: "Pogo Computer Use lab CA"},
		NotBefore:             now.Add(-2 * time.Minute),
		NotAfter:              now.Add(30 * time.Minute),
		BasicConstraintsValid: true,
		IsCA:                  true,
		MaxPathLenZero:        true,
		KeyUsage:              x509.KeyUsageCertSign,
	}
	pair, err := sign(root, root, key, key)
	if err != nil {
		return nil, err
	}
	c := &CA{Pool: x509.NewCertPool(), cert: pair.Leaf, key: key}
	c.Pool.AddCert(c.cert)
	c.Server, err = c.issue("Pogo Computer Use lab gateway", x509.ExtKeyUsageServerAuth, []net.IP{ip})
	if err != nil {
		return nil, err
	}
	return c, nil
}

func (c *CA) issue(name string, usage x509.ExtKeyUsage, ips []net.IP) (tls.Certificate, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, err
	}
	template := &x509.Certificate{
		Subject:     pkix.Name{CommonName: name},
		IPAddresses: ips,
		NotBefore:   c.cert.NotBefore,
		NotAfter:    c.cert.NotAfter,
		KeyUsage:    x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{usage},
	}
	return sign(template, c.cert, key, c.key)
}

var deviceID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,96}$`)
var reserved = regexp.MustCompile(`(?i)^(con|prn|aux|nul|com[1-9]|lpt[1-9])$`)

func validDevice(name string) bool { return deviceID.MatchString(name) && !reserved.MatchString(name) }

// Issue generates a unique client-only key and certificate for a mock device.
func (c *CA) Issue(device string) (tls.Certificate, error) {
	if !validDevice(device) {
		return tls.Certificate{}, errors.New("invalid lab device name")
	}
	return c.issue(device, x509.ExtKeyUsageClientAuth, nil)
}

// Export writes just ca.pem and a single client's .crt and PKCS#8 .key.
// The export host must enforce Unix private-directory permissions.
func (c *CA) Export(dir, device string, pair tls.Certificate) error {
	if dir == "" || !validDevice(device) || len(pair.Certificate) != 1 {
		return errors.New("invalid lab device or certificate")
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	key, ok := pair.PrivateKey.(*ecdsa.PrivateKey)
	if err != nil || !ok || key == nil || !key.PublicKey.Equal(leaf.PublicKey) ||
		leaf.Subject.CommonName != device || leaf.IsCA || len(leaf.ExtKeyUsage) != 1 ||
		leaf.ExtKeyUsage[0] != x509.ExtKeyUsageClientAuth || leaf.CheckSignatureFrom(c.cert) != nil {
		return errors.New("expected this lab's matching device credential")
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return err
	}
	// Concurrent fixture setup must never read a half-written ca.pem.
	c.export.Lock()
	defer c.export.Unlock()
	dir = filepath.Clean(dir)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode().Perm() != 0700 {
		return errors.New("lab export requires a private 0700 directory")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	current, err := root.Stat(".")
	if err != nil || !os.SameFile(info, current) {
		return errors.New("lab export directory changed")
	}

	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: c.cert.Raw})
	if err := writeNew(root, "ca.pem", ca); err != nil {
		if !errors.Is(err, os.ErrExist) {
			return err
		}
		stat, e := root.Lstat("ca.pem")
		if e != nil || !stat.Mode().IsRegular() || stat.Size() != int64(len(ca)) {
			return errors.New("unexpected existing ca.pem")
		}
		data, e := root.ReadFile("ca.pem")
		if e != nil || !bytes.Equal(data, ca) {
			return errors.New("ca.pem belongs to another lab")
		}
	}
	cert := device + ".crt"
	if err := writeNew(root, cert, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: leaf.Raw})); err != nil {
		return err
	}
	if err := writeNew(root, device+".key", pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})); err != nil {
		root.Remove(cert)
		return err
	}
	return nil
}

func writeNew(root *os.Root, name string, data []byte) error {
	f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		root.Remove(name)
	}
	return err
}
