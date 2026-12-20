package tools

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// testCompanyCA returns a company authority and, signed by it, a server
// certificate and key for localhost, all PEM.
func testCompanyCA(t *testing.T) (authority, server, serverKey []byte) {
	t.Helper()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	ca := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Pogo Test Company CA"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageCRLSign}
	caDER, err := x509.CreateCertificate(rand.Reader, ca, ca, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	ca, _ = x509.ParseCertificate(caDER)
	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	leaf := &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "localhost"}, DNSNames: []string{"localhost"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	leafDER, err := x509.CreateCertificate(rand.Reader, leaf, ca, &leafKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(leafKey)
	if err != nil {
		t.Fatal(err)
	}
	encode := func(kind string, der []byte) []byte { return pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: der}) }
	return encode("CERTIFICATE", caDER), encode("CERTIFICATE", leafDER), encode("EC PRIVATE KEY", keyDER)
}

// companyCAEnvironment snapshots what SetupCompanyCA may change, and puts it
// back when the test ends.
func companyCAEnvironment(t *testing.T) map[string]string {
	t.Helper()
	names := append(slices.Clone(CompanyCAVariables), EnvSandboxEnvPass, EnvSandboxSystemDirs)
	before := map[string]string{}
	for _, name := range names {
		if value, ok := os.LookupEnv(name); ok {
			before[name] = value
		}
	}
	t.Cleanup(func() {
		for _, name := range names {
			if value, ok := before[name]; ok {
				os.Setenv(name, value)
			} else {
				os.Unsetenv(name)
			}
		}
	})
	for _, name := range names {
		os.Unsetenv(name)
	}
	return before
}

func TestCompanyCertificatesAreReadLikeSSLCertDir(t *testing.T) {
	authority, server, key := testCompanyCA(t)
	other, _, _ := testCompanyCA(t)
	dir := t.TempDir()
	if certs, skipped, err := companyCertificates(filepath.Join(dir, "missing")); certs != nil || skipped != nil || err != nil {
		t.Fatalf("a missing directory is no certificate: %v %v %v", certs, skipped, err)
	}
	files := map[string][]byte{
		"b-company.pem": authority,
		"a-server.crt":  append(append(append([]byte("notes\n"), server...), key...), other...),
		"c-again.pem":   authority,
		"README.txt":    []byte("put the company CA here\n"),
		"stray.key":     key,
		"broken.pem":    []byte("-----BEGIN CERTIFICATE-----\nAAAA\n-----END CERTIFICATE-----\n"),
		"huge.pem":      append(slices.Clone(authority), bytes.Repeat([]byte("x"), 1<<20)...),
	}
	for name, data := range files {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(dir, "nested.pem"), 0o755); err != nil {
		t.Fatal(err)
	}
	certs, skipped, err := companyCertificates(dir)
	if err != nil {
		t.Fatal(err)
	}
	der := func(p []byte) []byte { block, _ := pem.Decode(p); return block.Bytes }
	want := [][]byte{der(server), der(other), der(authority)}
	if len(certs) != len(want) {
		t.Fatalf("got %d certificates, want %d (server, the other authority, the company's once)", len(certs), len(want))
	}
	for i := range want {
		if !bytes.Equal(certs[i], want[i]) {
			t.Fatalf("certificate %d is not the expected one, in file-name order", i)
		}
	}
	if !slices.Equal(skipped, []string{"broken.pem: not a valid certificate", "huge.pem: larger than 1 MiB"}) {
		t.Fatalf("skipped: %q", skipped)
	}
}

func TestCompanyCAIsTheSystemsBundleThenTheCompanys(t *testing.T) {
	companyCAEnvironment(t)
	authority, _, key := testCompanyCA(t)
	dir, out, system := t.TempDir(), t.TempDir(), filepath.Join(t.TempDir(), "ca-certificates.crt")
	if err := os.WriteFile(system, []byte("-----BEGIN CERTIFICATE-----\nSYSTEM\n-----END CERTIFICATE-----\n\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "company-ca.pem"), append(slices.Clone(authority), key...), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("NODE_EXTRA_CA_CERTS", "/operator/own.pem")
	t.Setenv(EnvSandboxEnvPass, "JAVA_HOME,SSL_CERT_FILE")
	t.Setenv(EnvSandboxSystemDirs, "/opt/suite")
	c, err := setupCompanyCA(dir, out, []string{filepath.Join(t.TempDir(), "absent"), system})
	if err != nil || c == nil {
		t.Fatalf("setup: %v %v", c, err)
	}
	bundle, _ := os.ReadFile(c.Bundle)
	company, _ := os.ReadFile(c.Company)
	if string(bundle) != "-----BEGIN CERTIFICATE-----\nSYSTEM\n-----END CERTIFICATE-----\n"+string(authority) {
		t.Fatalf("the bundle is the system's, then the company's:\n%s", bundle)
	}
	if string(company) != string(authority) || bytes.Contains(bundle, []byte("PRIVATE KEY")) {
		t.Fatal("only certificates go into the files, never a key beside them")
	}
	for _, path := range []string{c.Bundle, c.Company} {
		if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o644 {
			t.Fatalf("%s must be readable by every command: %v %v", path, info, err)
		}
	}
	if entries, _ := os.ReadDir(out); len(entries) != 2 {
		t.Fatalf("nothing but the two files: %v", entries)
	}
	for name, want := range map[string]string{"SSL_CERT_FILE": c.Bundle, "REQUESTS_CA_BUNDLE": c.Bundle, "PIP_CERT": c.Bundle, "GIT_SSL_CAINFO": c.Bundle, "NODE_EXTRA_CA_CERTS": "/operator/own.pem"} {
		if got := os.Getenv(name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	if !slices.Equal(c.Set, []string{"SSL_CERT_FILE", "REQUESTS_CA_BUNDLE", "PIP_CERT", "GIT_SSL_CAINFO"}) {
		t.Fatalf("one the operator set stays theirs: %q", c.Set)
	}
	if got := os.Getenv(EnvSandboxEnvPass); got != "JAVA_HOME,SSL_CERT_FILE,REQUESTS_CA_BUNDLE,PIP_CERT,GIT_SSL_CAINFO,NODE_EXTRA_CA_CERTS" {
		t.Fatalf("%s = %q", EnvSandboxEnvPass, got)
	}
	if got := os.Getenv(EnvSandboxSystemDirs); got != "/opt/suite"+string(os.PathListSeparator)+filepath.Clean(out) {
		t.Fatalf("%s = %q", EnvSandboxSystemDirs, got)
	}
	// Both sandboxes take them from there: the shared one's names, the per-session one's directories.
	if pass := sandboxEnvPass(os.Getenv(EnvSandboxEnvPass)); !slices.Contains(pass, "GIT_SSL_CAINFO") || !slices.Contains(pass, "NODE_EXTRA_CA_CERTS") {
		t.Fatalf("the sandbox does not pass them: %q", pass)
	}
	if !slices.Contains(ScopeSystemDirs(), filepath.Clean(out)) {
		t.Fatalf("the per-session sandbox does not show %s: %q", out, ScopeSystemDirs())
	}
	scoped := strings.Join(scopedEnvironment(os.Environ(), "/home/scoped"), "\n")
	if !strings.Contains(scoped, "\nSSL_CERT_FILE="+c.Bundle+"\n") || !strings.Contains(scoped, "\nPIP_CERT="+c.Bundle+"\n") {
		t.Fatalf("the per-session sandbox's environment lacks them:\n%s", scoped)
	}
	// A second start (a subagent inherits all of it) adds nothing twice.
	again, err := setupCompanyCA(dir, out, []string{system})
	if err != nil || again == nil || len(again.Set) != 0 {
		t.Fatalf("again: %+v %v", again, err)
	}
	if strings.Count(os.Getenv(EnvSandboxEnvPass), "PIP_CERT") != 1 || strings.Count(os.Getenv(EnvSandboxSystemDirs), filepath.Clean(out)) != 1 {
		t.Fatal("a second start must not repeat names or directories")
	}
}

func TestWithoutACompanyCertificateNothingChanges(t *testing.T) {
	companyCAEnvironment(t)
	_, _, key := testCompanyCA(t)
	dir, out, system := t.TempDir(), t.TempDir(), filepath.Join(t.TempDir(), "ca-certificates.crt")
	if err := os.WriteFile(system, []byte("system\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string][]byte{"README.txt": []byte("put the company CA here\n"), "stray.key": key} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	before := os.Environ()
	for _, candidate := range []string{dir, filepath.Join(dir, "missing")} {
		if c, err := setupCompanyCA(candidate, out, []string{system}); c != nil || err != nil {
			t.Fatalf("%s: %+v %v", candidate, c, err)
		}
	}
	if !slices.Equal(os.Environ(), before) {
		t.Fatal("the environment changed without a company certificate")
	}
	if entries, _ := os.ReadDir(out); len(entries) != 0 {
		t.Fatalf("files were written without a company certificate: %v", entries)
	}
}

func TestCompanyCAWithNowhereToWriteChangesNothing(t *testing.T) {
	companyCAEnvironment(t)
	authority, _, _ := testCompanyCA(t)
	dir, system := t.TempDir(), filepath.Join(t.TempDir(), "ca-certificates.crt")
	if err := os.WriteFile(system, []byte("system\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "company-ca.pem"), authority, 0o644); err != nil {
		t.Fatal(err)
	}
	before := os.Environ()
	for name, call := range map[string]func() (*CompanyCA, error){
		"no bundle directory": func() (*CompanyCA, error) {
			return setupCompanyCA(dir, filepath.Join(t.TempDir(), "absent"), []string{system})
		},
		"no system bundle": func() (*CompanyCA, error) {
			return setupCompanyCA(dir, t.TempDir(), []string{filepath.Join(t.TempDir(), "absent")})
		},
	} {
		if c, err := call(); c != nil || err == nil || !strings.Contains(err.Error(), "company CA:") {
			t.Fatalf("%s: %+v %v", name, c, err)
		}
	}
	if !slices.Equal(os.Environ(), before) {
		t.Fatal("a setup that could not write changed the environment")
	}
}
