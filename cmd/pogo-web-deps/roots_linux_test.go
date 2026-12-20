//go:build linux

package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// signed returns a certificate authority and a server certificate it signed, both DER.
func signed(t *testing.T, name string) (authority, server []byte) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	ca := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: name + " CA"}, IsCA: true, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageCertSign, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}
	authority, err = x509.CreateCertificate(rand.Reader, ca, ca, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	ca, _ = x509.ParseCertificate(authority)
	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	leaf := &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: name}, DNSNames: []string{name},
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}
	server, err = x509.CreateCertificate(rand.Reader, leaf, ca, &leafKey.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return authority, server
}

// The offline bundle mounts the company's CA (init/ca) at /etc/pogo-ca in the
// proxy and names it in SSL_CERT_DIR, which Go's system pool reads on Linux.
// -ca-file adds its certificates to that pool rather than replacing it, so a
// repository signed by either is trusted. The system pool is read once per
// process, so the check runs in a child started with the variable set.
func TestRootsKeepTheCompanyCAOfSSLCertDirAndAddTheFile(t *testing.T) {
	if os.Getenv("POGO_WEB_DEPS_ROOTS_CHILD") == "1" {
		read := func(name string) *x509.Certificate {
			data, err := os.ReadFile(os.Getenv(name))
			if err != nil {
				t.Fatal(err)
			}
			block, _ := pem.Decode(data)
			certificate, err := x509.ParseCertificate(block.Bytes)
			if err != nil {
				t.Fatal(err)
			}
			return certificate
		}
		company, repository := read("POGO_WEB_DEPS_ROOTS_COMPANY_SERVER"), read("POGO_WEB_DEPS_ROOTS_FILE_SERVER")
		pool, err := roots(os.Getenv("POGO_WEB_DEPS_ROOTS_FILE"))
		if err != nil {
			t.Fatal(err)
		}
		for name, certificate := range map[string]*x509.Certificate{"the company's (SSL_CERT_DIR)": company, "the -ca-file's": repository} {
			if _, err := certificate.Verify(x509.VerifyOptions{Roots: pool}); err != nil {
				t.Errorf("with -ca-file, a server signed by %s CA is not trusted: %v", name, err)
			}
		}
		// Without -ca-file the proxy keeps Go's default, the same system pool.
		if pool, err := roots(""); pool != nil || err != nil {
			t.Fatalf("without -ca-file: %v %v", pool, err)
		}
		if _, err := company.Verify(x509.VerifyOptions{}); err != nil {
			t.Errorf("without -ca-file, the company's CA from SSL_CERT_DIR is not trusted: %v", err)
		}
		if _, err := repository.Verify(x509.VerifyOptions{}); err == nil {
			t.Error("a CA named nowhere is trusted: the check proves nothing")
		}
		return
	}
	dir := t.TempDir()
	companyCA, companyServer := signed(t, "repo.company.example")
	fileCA, fileServer := signed(t, "mirror.company.example")
	write := func(name string, der []byte) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o644); err != nil {
			t.Fatal(err)
		}
		return path
	}
	ca := filepath.Join(dir, "pogo-ca")
	if err := os.Mkdir(ca, 0o755); err != nil {
		t.Fatal(err)
	}
	write("pogo-ca/company-ca.pem", companyCA)
	cmd := exec.Command(os.Args[0], "-test.run=^TestRootsKeepTheCompanyCAOfSSLCertDirAndAddTheFile$", "-test.count=1", "-test.v")
	cmd.Env = append(os.Environ(), "POGO_WEB_DEPS_ROOTS_CHILD=1", "SSL_CERT_DIR=/etc/ssl/certs:"+ca,
		"POGO_WEB_DEPS_ROOTS_FILE="+write("repository-ca.pem", fileCA),
		"POGO_WEB_DEPS_ROOTS_COMPANY_SERVER="+write("company-server.pem", companyServer),
		"POGO_WEB_DEPS_ROOTS_FILE_SERVER="+write("file-server.pem", fileServer))
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "--- PASS: TestRootsKeepTheCompanyCAOfSSLCertDirAndAddTheFile") {
		t.Fatalf("the child did not pass the checks: %v\n%s", err, out)
	}
}
