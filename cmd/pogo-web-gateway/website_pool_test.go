//go:build unix

package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yosukeno/pogo/internal/webgateway"
	"github.com/yosukeno/pogo/webservice"
)

const (
	testMainListen    = "0.0.0.0:19770"
	testPreviewListen = "0.0.0.0:19771"
)

// publicListener stands in for a listening socket, so that a test can connect
// from any address without owning it.
type publicListener struct {
	address net.Addr
	conns   chan net.Conn
	closed  chan struct{}
	once    sync.Once
}

func (l *publicListener) Accept() (net.Conn, error) {
	select {
	case conn := <-l.conns:
		return conn, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}
func (l *publicListener) Close() error {
	l.once.Do(func() { close(l.closed) })
	return nil
}
func (l *publicListener) Addr() net.Addr { return l.address }

type publicConn struct {
	net.Conn
	remote net.Addr
	linger chan int
}

func (c publicConn) RemoteAddr() net.Addr { return c.remote }
func (c publicConn) SetLinger(seconds int) error {
	c.linger <- seconds
	return nil
}

// connect returns the peer's end of a connection and what the gateway set its
// end to linger for. The pipe has no buffer, so a byte the gateway never reads
// is a byte the peer cannot send.
func (l *publicListener) connect(t *testing.T, from string) (net.Conn, <-chan int) {
	t.Helper()
	server, client := net.Pipe()
	t.Cleanup(func() { server.Close(); client.Close() })
	_ = client.SetDeadline(time.Now().Add(5 * time.Second))
	conn := publicConn{Conn: server, remote: net.TCPAddrFromAddrPort(netip.MustParseAddrPort(from)), linger: make(chan int, 4)}
	select {
	case l.conns <- conn:
	case <-time.After(5 * time.Second):
		t.Fatal("the gateway does not accept on this listener")
	}
	return client, conn.linger
}

// Unix socket paths must be short, and this one may not pass through a symlink.
func testAdminSocket(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "gw")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	if dir, err = filepath.EvalSymlinks(dir); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(dir, "admin", "c.sock")
}

// startGateway runs the real command with its TCP listeners replaced, against a
// stand-in main site, and returns the listeners it opened and the admin socket.
func startGateway(t *testing.T, args ...string) (map[string]*publicListener, string) {
	t.Helper()
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "main-site") }))
	t.Cleanup(site.Close)
	socket, upstream := testAdminSocket(t), strings.TrimPrefix(site.URL, "http://")
	previousListen, previousFlags, previousArgs := listenTCP, flag.CommandLine, os.Args
	opened := make(chan *publicListener, 8)
	listenTCP = func(network, address string) (net.Listener, error) {
		if network != "tcp" {
			return nil, errors.New("unexpected public network " + network)
		}
		l := &publicListener{address: net.TCPAddrFromAddrPort(netip.MustParseAddrPort(address)), conns: make(chan net.Conn), closed: make(chan struct{})}
		opened <- l
		return l, nil
	}
	flag.CommandLine = flag.NewFlagSet("gateway-test", flag.ContinueOnError)
	flag.CommandLine.SetOutput(io.Discard)
	os.Args = append([]string{"gateway-test", "-listen", testMainListen, "-preview-mode", "path", "-preview-listen", testPreviewListen, "-allow-http",
		"-main-upstream", site.URL, "-turn-address", upstream, "-main-hosts", "192.168.1.10:19770", "-public-origin", "http://192.168.1.10:19770", "-admin-socket", socket}, args...)
	done := make(chan error, 1)
	go func() { done <- run() }()
	listeners := map[string]*publicListener{}
	t.Cleanup(func() {
		for _, l := range listeners {
			l.Close()
		}
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("gateway: %v", err)
			}
		case <-time.After(10 * time.Second):
			t.Error("the gateway did not stop")
		}
		listenTCP, flag.CommandLine, os.Args = previousListen, previousFlags, previousArgs
	})
	for len(listeners) < 2 {
		select {
		case l := <-opened:
			listeners[l.address.String()] = l
		case err := <-done:
			done <- err
			t.Fatalf("the gateway did not start: %v", err)
		case <-time.After(5 * time.Second):
			t.Fatal("the gateway did not open its listeners")
		}
	}
	return listeners, socket
}

func get(t *testing.T, client net.Conn, host string) (int, string) {
	t.Helper()
	if _, err := io.WriteString(client, "GET / HTTP/1.1\r\nHost: "+host+"\r\nConnection: close\r\n\r\n"); err != nil {
		t.Fatalf("an ordinary client was refused: %v", err)
	}
	response, err := http.ReadResponse(bufio.NewReader(client), nil)
	if err != nil {
		t.Fatalf("an ordinary client was not answered: %v", err)
	}
	body, _ := io.ReadAll(response.Body)
	return response.StatusCode, strings.TrimSpace(string(body))
}

// Both public listeners of the running command hang up on websites and serve
// everyone else, and the management socket says so. Without a pool nothing is
// different from before.
func TestPublicListenersRefuseWebsitePeers(t *testing.T) {
	for _, tc := range []struct {
		name    string
		args    []string
		refused bool
		want    webservice.GatewayCapabilities
	}{
		{"no pool", nil, false, webservice.GatewayCapabilities{WorkspacePreview: true}},
		{"empty pool", []string{"-website-pool", ""}, false, webservice.GatewayCapabilities{WorkspacePreview: true}},
		{"pool", []string{"-website-pool", "10.213.0.0/16"}, true, webservice.GatewayCapabilities{WorkspacePreview: true, WebsitePool: "10.213.0.0/16", DropsWebsitePeers: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			listeners, socket := startGateway(t, tc.args...)
			manager := webgateway.NewAdminClient(socket)
			defer manager.Close()
			if got, err := manager.Capabilities(context.Background()); err != nil || got != tc.want {
				t.Fatalf("capabilities: %+v %v", got, err)
			}
			for _, public := range []struct {
				listen, host string
				status       int
				body         string
			}{
				{testMainListen, "192.168.1.10:19770", http.StatusOK, "main-site"},
				{testPreviewListen, "192.168.1.10:19771", http.StatusNotFound, "404 page not found"},
			} {
				listener := listeners[public.listen]
				if listener == nil {
					t.Fatalf("the gateway did not listen on %s: %v", public.listen, listeners)
				}
				// The second form is how a dual-stack socket reports an IPv4 peer.
				for _, website := range []string{"10.213.0.10:40000", "[::ffff:10.213.255.254]:40000"} {
					if !tc.refused {
						client, _ := listener.connect(t, website)
						if status, body := get(t, client, public.host); status != public.status || body != public.body {
							t.Fatalf("%s: without a pool %s got %d %q", public.listen, website, status, body)
						}
						continue
					}
					for _, hello := range []string{"GET / HTTP/1.1\r\nHost: " + public.host + "\r\n\r\n", "\x00\x03\x00\x08\x21\x12\xa4\x42"} {
						client, linger := listener.connect(t, website)
						if n, err := io.WriteString(client, hello); n != 0 || !errors.Is(err, io.ErrClosedPipe) {
							t.Fatalf("%s: read from %s: n=%d err=%v", public.listen, website, n, err)
						}
						if n, err := client.Read(make([]byte, 64)); n != 0 || err != io.EOF {
							t.Fatalf("%s: answered %s: n=%d err=%v", public.listen, website, n, err)
						}
						// TLS and the connection limit both hide the socket, so a
						// reset is only possible below them.
						select {
						case seconds := <-linger:
							if seconds != 0 {
								t.Fatalf("%s: lingers %d s over %s", public.listen, seconds, website)
							}
						default:
							t.Fatalf("%s: the guard is not the innermost wrapper", public.listen)
						}
					}
				}
				for _, ordinary := range []string{"192.168.1.20:40000", "[::ffff:172.18.0.1]:40000", "127.0.0.1:40000", "10.214.0.1:40000"} {
					client, _ := listener.connect(t, ordinary)
					if status, body := get(t, client, public.host); status != public.status || body != public.body {
						t.Fatalf("%s: %s got %d %q", public.listen, ordinary, status, body)
					}
				}
			}
		})
	}
}

func TestUnusableWebsitePoolStopsTheGatewayBeforeItListens(t *testing.T) {
	previousListen, previousFlags, previousArgs := listenTCP, flag.CommandLine, os.Args
	defer func() { listenTCP, flag.CommandLine, os.Args = previousListen, previousFlags, previousArgs }()
	listenTCP = func(string, string) (net.Listener, error) {
		t.Error("a public listener was opened")
		return nil, errors.New("must not listen")
	}
	start := func(pool string) error {
		flag.CommandLine = flag.NewFlagSet("gateway-test", flag.ContinueOnError)
		flag.CommandLine.SetOutput(io.Discard)
		os.Args = []string{"gateway-test", "-website-pool", pool, "-preview-mode", "path", "-allow-http", "-public-origin", "http://192.168.1.10:19770", "-main-hosts", "192.168.1.10:19770", "-admin-socket", testAdminSocket(t)}
		return run()
	}
	for _, pool := range []string{"10.213.0.0", "10.213.0.1/16", "8.8.8.0/24", "10.0.0.0/7", "fd00::/8", "true"} {
		if err := start(pool); err == nil || !strings.Contains(err.Error(), "website pool must be one private IPv4 network") {
			t.Fatalf("pool %q: %v", pool, err)
		}
	}
	// A pool around the address people open the site at would disconnect them.
	if err := start("192.168.0.0/16"); err == nil || !strings.Contains(err.Error(), "website pool must not contain") {
		t.Fatalf("a pool containing the public address: %v", err)
	}
}
