package main

import (
	"crypto/x509"
	"flag"
	"io"
	"net"
	"os"
	"testing"
	"time"
)

func TestBrowserRouteVerifiedRequiresExplicitBoolCLIOptIn(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		want bool
	}{{"default", nil, false}, {"false", []string{"-browser-route-verified=false"}, false}, {"true", []string{"-browser-route-verified=true"}, true}, {"zero", []string{"-browser-route-verified=0"}, false}} {
		t.Run(tc.name, func(t *testing.T) {
			previousFlags, previousArgs := flag.CommandLine, os.Args
			defer func() { flag.CommandLine, os.Args = previousFlags, previousArgs }()
			flag.CommandLine = flag.NewFlagSet("gateway-test", flag.ContinueOnError)
			flag.CommandLine.SetOutput(io.Discard)
			// Reject the preview mode after parsing to exercise the real CLI
			// without opening sockets, reading credentials or starting a server.
			os.Args = append([]string{"gateway-test", "-preview-mode", "invalid"}, tc.args...)
			if err := run(); err == nil || err.Error() != "preview mode must be subdomain or path" {
				t.Fatalf("unexpected pre-listener result: %v", err)
			}
			value := flag.CommandLine.Lookup("browser-route-verified")
			if value == nil || value.Value.(flag.Getter).Get() != tc.want {
				t.Fatalf("native route assertion did not preserve explicit bool %v", tc.want)
			}
		})
	}
}

func TestCertificateRequirementsFollowPreviewMode(t *testing.T) {
	mainOnly := &x509.Certificate{DNSNames: []string{"pogo.example.test"}}
	if err := validateCertificateNames(mainOnly, "pogo.example.test", "", "path"); err != nil {
		t.Fatalf("path required wildcard: %v", err)
	}
	if err := validateCertificateNames(mainOnly, "pogo.example.test", "preview.example.test", "subdomain"); err == nil {
		t.Fatal("missing wildcard accepted")
	}
	if err := validateCertificateNames(mainOnly, "wrong.example.test", "", "path"); err == nil {
		t.Fatal("main SAN unchecked")
	}
	both := &x509.Certificate{DNSNames: []string{"pogo.example.test", "*.preview.example.test"}}
	if err := validateCertificateNames(both, "pogo.example.test", "preview.example.test", "subdomain"); err != nil {
		t.Fatal(err)
	}
	ipOnly := &x509.Certificate{IPAddresses: []net.IP{net.ParseIP("192.168.1.50")}}
	if err := validateCertificateNames(ipOnly, "192.168.1.50", "", "path"); err != nil {
		t.Fatal(err)
	}
}

func TestPreviewAddressDerivation(t *testing.T) {
	for _, tc := range []struct {
		name, listen, origin, probe, public, wantOrigin, wantProbe string
	}{
		{"lan", "0.0.0.0:19771", "", "", "http://192.168.1.10:19770", "http://192.168.1.10:19771", "127.0.0.1:19771"},
		{"localhost", "127.0.0.1:19771", "", "", "http://localhost:19770", "http://localhost:19771", "127.0.0.1:19771"},
		{"ipv6-tls", "[::]:19771", "", "", "https://[fd00::1]:19770", "https://[fd00::1]:19771", "127.0.0.1:19771"},
		{"external-port", "0.0.0.0:19771", "http://localhost:29771", "[::1]:19771", "http://localhost:19770", "http://localhost:29771", "[::1]:19771"},
		{"legacy", "", "", "", "http://localhost:19770", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			origin, probe, err := previewAddresses("path", tc.listen, tc.origin, tc.probe, tc.public)
			if err != nil || origin != tc.wantOrigin || probe != tc.wantProbe {
				t.Fatalf("origin=%q probe=%q err=%v", origin, probe, err)
			}
		})
	}
	for _, tc := range []struct{ mode, listen, origin, probe, public string }{
		{"subdomain", "0.0.0.0:19771", "", "", "https://pogo.example.test:19770"},
		{"path", "0.0.0.0:0", "", "", "http://localhost:19770"},
		{"path", "0.0.0.0:65536", "", "", "http://localhost:19770"},
		{"path", "invalid", "", "", "http://localhost:19770"},
		{"path", "0.0.0.0:19771", "", "", "invalid"},
		{"path", "0.0.0.0:19771", "https://localhost:19771", "", "http://localhost:19770"},
		{"path", "", "http://localhost:19771", "", "http://localhost:19770"},
		{"path", "", "", "localhost:19771", "http://localhost:19770"},
	} {
		if _, _, err := previewAddresses(tc.mode, tc.listen, tc.origin, tc.probe, tc.public); err == nil {
			t.Fatalf("invalid preview CLI configuration accepted: %+v", tc)
		}
	}
}

func TestPreviewListenerCLIRejectsSubdomainModeBeforeOpeningSockets(t *testing.T) {
	previousFlags, previousArgs := flag.CommandLine, os.Args
	defer func() { flag.CommandLine, os.Args = previousFlags, previousArgs }()
	flag.CommandLine = flag.NewFlagSet("gateway-test", flag.ContinueOnError)
	flag.CommandLine.SetOutput(io.Discard)
	os.Args = []string{"gateway-test", "-preview-listen", "0.0.0.0:19771", "-preview-mode", "subdomain"}
	if err := run(); err == nil || err.Error() != "separate preview listener requires path mode" {
		t.Fatalf("unexpected CLI result: %v", err)
	}
}

type queuedPreviewListener struct {
	net.Listener
	connections <-chan net.Conn
}

func (l queuedPreviewListener) Accept() (net.Conn, error) {
	conn, ok := <-l.connections
	if !ok {
		return nil, net.ErrClosed
	}
	return conn, nil
}

func TestPreviewListenerConnectionLimitAndRelease(t *testing.T) {
	connections := make(chan net.Conn, 1)
	defer close(connections)
	listener := &limitedListener{Listener: queuedPreviewListener{connections: connections}, slots: make(chan struct{}, 1)}
	first, firstPeer := net.Pipe()
	defer firstPeer.Close()
	connections <- first
	accepted, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer accepted.Close()
	overflow, overflowPeer := net.Pipe()
	defer overflowPeer.Close()
	connections <- overflow
	next := make(chan net.Conn, 1)
	go func() {
		conn, _ := listener.Accept()
		next <- conn
	}()
	_ = overflowPeer.SetReadDeadline(time.Now().Add(time.Second))
	if _, err := overflowPeer.Read(make([]byte, 1)); err != io.EOF {
		t.Fatalf("connection above the limit was not closed: %v", err)
	}
	accepted.Close()
	accepted.Close() // Repeated closes must not consume another connection's slot.
	third, thirdPeer := net.Pipe()
	defer thirdPeer.Close()
	connections <- third
	select {
	case conn := <-next:
		if conn == nil {
			t.Fatal("released slot was not reusable")
		}
		conn.Close()
	case <-time.After(time.Second):
		t.Fatal("released slot was not reusable")
	}
}
