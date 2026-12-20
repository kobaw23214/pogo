package culabcert

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func newLab(t *testing.T) *CA {
	t.Helper()
	c, err := New(net.IPv4(127, 0, 0, 1))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func issue(t *testing.T, c *CA, id string) tls.Certificate {
	t.Helper()
	p, err := c.Issue(id)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestCertScopes(t *testing.T) {
	for _, ip := range []net.IP{nil, net.IP{1}, net.IPv4zero, net.IPv6zero} {
		if _, err := New(ip); err == nil {
			t.Errorf("accepted non-concrete IP %v", ip)
		}
	}
	c := newLab(t)
	client := issue(t, c, "pc-A")
	if client.Leaf == nil || c.Server.Leaf == nil || !bytes.Equal(client.Leaf.Raw, client.Certificate[0]) {
		t.Fatal("missing or invalid leaf")
	}
	if bytes.Equal(client.Leaf.RawSubjectPublicKeyInfo, issue(t, c, "pc-A").Leaf.RawSubjectPublicKeyInfo) {
		t.Fatal("reused client key")
	}
	serverOpts := x509.VerifyOptions{Roots: c.Pool, DNSName: "127.0.0.1"}
	clientOpts := x509.VerifyOptions{Roots: c.Pool, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}
	if _, err := c.Server.Leaf.Verify(serverOpts); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Leaf.Verify(clientOpts); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Server.Leaf.Verify(clientOpts); err == nil {
		t.Fatal("server usable as client")
	}
	if _, err := client.Leaf.Verify(x509.VerifyOptions{Roots: c.Pool}); err == nil {
		t.Fatal("client usable as server")
	}
	if c.Server.Leaf.VerifyHostname("127.0.0.2") == nil {
		t.Fatal("server covers unrelated SAN")
	}
	clientOpts.CurrentTime = time.Now().Add(-time.Minute)
	if _, err := client.Leaf.Verify(clientOpts); err != nil {
		t.Fatal(err)
	}
	clientOpts.CurrentTime = time.Now().Add(31 * time.Minute)
	if _, err := client.Leaf.Verify(clientOpts); err == nil {
		t.Fatal("credential outlives lab")
	}
}

func TestExport(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("export requires Unix directory permissions")
	}
	c := newLab(t)
	dir := filepath.Join(t.TempDir(), "credentials")
	for _, id := range []string{"pc-A", "pc-B"} {
		pair := issue(t, c, id)
		if err := c.Export(dir, id, pair); err != nil {
			t.Fatal(err)
		}
		if err := c.Export(dir, id, issue(t, c, id)); err == nil {
			t.Fatal("replaced existing client")
		}
		read, err := tls.LoadX509KeyPair(filepath.Join(dir, id+".crt"), filepath.Join(dir, id+".key"))
		if err != nil || !bytes.Equal(read.Certificate[0], pair.Certificate[0]) {
			t.Fatal("exported key pair mismatch", err)
		}
	}
	info, err := os.Stat(dir)
	if err != nil || info.Mode().Perm() != 0700 {
		t.Fatal("export directory not private")
	}
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 5 {
		t.Fatal("unexpected exported files", err)
	}
	for _, f := range files {
		i, err := f.Info()
		if err != nil || !i.Mode().IsRegular() || i.Mode().Perm() != 0600 {
			t.Fatal("exported files must be private", err)
		}
	}
	b, err := os.ReadFile(filepath.Join(dir, "ca.pem"))
	block, rest := pem.Decode(b)
	if err != nil || block == nil || block.Type != "CERTIFICATE" || !bytes.Equal(block.Bytes, c.cert.Raw) || len(rest) != 0 {
		t.Fatal("expected only CA certificate")
	}
	other := newLab(t)
	if err := other.Export(dir, "pc-C", issue(t, other, "pc-C")); err == nil {
		t.Fatal("mixed distinct labs")
	}
}

func TestExportRejectsInvalidInputs(t *testing.T) {
	c := newLab(t)
	dir := t.TempDir()
	p := issue(t, c, "test")
	for _, invalid := range []string{"", "../bad", "a/b", "a.key", `a\b`, "COM1", "nul", "abc:ads"} {
		if _, err := c.Issue(invalid); err == nil {
			t.Errorf("accepted invalid name %q", invalid)
		}
		if err := c.Export(dir, invalid, p); err == nil {
			t.Errorf("exported invalid name %q", invalid)
		}
	}
	for _, invalid := range []tls.Certificate{c.Server, issue(t, c, "someone_else"), issue(t, newLab(t), "test"), {Certificate: p.Certificate, PrivateKey: c.key}} {
		if err := c.Export(dir, "test", invalid); err == nil {
			t.Fatal("accepted unrelated key or certificate")
		}
	}
	if runtime.GOOS == "windows" {
		return
	}
	if err := os.Chmod(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := c.Export(dir, "test", p); err == nil {
		t.Fatal("accepted public directory")
	}
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "linked")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	if err := c.Export(link, "test", p); err == nil {
		t.Fatal("followed symlink directory")
	}
	key := filepath.Join(dir, "test.key")
	if err := os.WriteFile(key, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := c.Export(dir, "test", p); err == nil {
		t.Fatal("overwrote key")
	}
	if b, err := os.ReadFile(key); err != nil || string(b) != "keep" {
		t.Fatal("original key was changed")
	}
	if _, err := os.Lstat(filepath.Join(dir, "test.crt")); !os.IsNotExist(err) {
		t.Fatal("left a partial pair")
	}
}
