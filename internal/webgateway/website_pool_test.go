package webgateway

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yosukeno/pogo/webservice"
)

// peerListener hands out connections whose peer address the test chooses: no
// test host can be made to dial from the website pool itself.
type peerListener struct {
	conns  chan net.Conn
	closed chan struct{}
	once   sync.Once
}

func newPeerListener(t *testing.T) *peerListener {
	t.Helper()
	l := &peerListener{conns: make(chan net.Conn), closed: make(chan struct{})}
	t.Cleanup(func() { l.Close() })
	return l
}

func (l *peerListener) Accept() (net.Conn, error) {
	select {
	case conn := <-l.conns:
		return conn, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}
func (l *peerListener) Close() error {
	l.once.Do(func() { close(l.closed) })
	return nil
}
func (l *peerListener) Addr() net.Addr { return &net.TCPAddr{IP: net.IPv4zero, Port: 19770} }

type peerConn struct {
	net.Conn
	remote net.Addr
	linger chan int
}

func (c *peerConn) RemoteAddr() net.Addr { return c.remote }
func (c *peerConn) SetLinger(seconds int) error {
	select {
	case c.linger <- seconds:
	default:
	}
	return nil
}

// connect offers one connection and returns the peer's end of it. The pipe has
// no buffer, so a byte the gateway never reads is a byte the peer cannot send.
func (l *peerListener) connect(t *testing.T, remote net.Addr) (net.Conn, *peerConn) {
	t.Helper()
	server, client := net.Pipe()
	t.Cleanup(func() { server.Close(); client.Close() })
	_ = client.SetDeadline(time.Now().Add(testTimeout))
	conn := &peerConn{Conn: server, remote: remote, linger: make(chan int, 1)}
	select {
	case l.conns <- conn:
	case <-time.After(testTimeout):
		t.Fatal("the listener stopped accepting")
	}
	return client, conn
}

// peer builds the address an accepted socket reports. Go stores an IPv4 peer of
// a dual-stack listener in sixteen bytes; that form must be recognized too.
func peer(raw string, mapped bool) *net.TCPAddr {
	address := netip.MustParseAddr(raw)
	ip := net.IP(address.WithZone("").AsSlice())
	if mapped {
		ip = ip.To16()
	}
	return &net.TCPAddr{IP: ip, Port: 40000, Zone: address.Zone()}
}

func testPool(t *testing.T, raw string) *WebsitePool {
	t.Helper()
	pool, err := ParseWebsitePool(raw, nil)
	if err != nil || pool == nil {
		t.Fatalf("pool %q: %v", raw, err)
	}
	return pool
}

func assertRefused(t *testing.T, client net.Conn, hello []byte) {
	t.Helper()
	if n, err := client.Write(hello); n != 0 || !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("a website's bytes were read: n=%d err=%v", n, err)
	}
	if n, err := client.Read(make([]byte, 64)); n != 0 || err != io.EOF {
		t.Fatalf("a website was answered: n=%d err=%v", n, err)
	}
}

func TestParseWebsitePool(t *testing.T) {
	for _, raw := range []string{"10.213.0.0/16", "10.0.0.0/8", "172.16.0.0/12", "172.31.255.248/29", "192.168.0.0/16", "192.168.64.0/18"} {
		pool, err := ParseWebsitePool(raw, nil)
		if err != nil || pool.String() != raw {
			t.Errorf("private pool %q was refused or rewritten: %q %v", raw, pool.String(), err)
		}
	}
	for _, raw := range []string{
		// Not a network at all.
		"10.213.0.0", "10.213.0.0/", "/16", "10.213.0.0/33", "10.213.0.0/-1", "10.213.0.0/016", "pool", " ", " 10.213.0.0/16", "10.213.0.0/16 ", "10.213.0.0/16,10.214.0.0/16",
		// A host address: silently widening it would cover addresses the administrator did not write.
		"10.213.0.1/16", "10.213.4.0/16",
		// Not private, or only partly: the first address of the last three is private.
		"8.8.8.0/24", "0.0.0.0/0", "127.0.0.0/8", "169.254.0.0/16", "100.64.0.0/10", "224.0.0.0/4", "172.15.0.0/16", "172.32.0.0/16", "10.0.0.0/7", "172.16.0.0/11", "192.168.0.0/15",
		// Website networks are IPv4.
		"fd00::/8", "::ffff:10.213.0.0/112",
	} {
		if pool, err := ParseWebsitePool(raw, nil); err == nil {
			t.Errorf("invalid pool %q was accepted as %q", raw, pool.String())
		}
	}
}

func TestWebsitePoolIsInertWhenUnset(t *testing.T) {
	pool, err := ParseWebsitePool("", nil)
	if err != nil || pool != nil || pool.String() != "" {
		t.Fatalf("an empty pool is not off: %v %v", pool, err)
	}
	listener := newPeerListener(t)
	if guarded := pool.Guard(listener); guarded != net.Listener(listener) {
		t.Fatal("an unset pool changed the listener")
	}
	if pool.Contains(netip.MustParseAddr("10.213.0.10")) {
		t.Fatal("an unset pool contains an address")
	}
}

func TestGuardRefusesExactlyTheWebsitePool(t *testing.T) {
	pool := testPool(t, "10.213.0.0/16")
	base := newPeerListener(t)
	guarded := pool.Guard(base)
	if guarded.Addr().String() != base.Addr().String() {
		t.Fatal("the guarded listener reports another address")
	}
	type accepted struct {
		conn net.Conn
		err  error
	}
	results := make(chan accepted, 32)
	go func() {
		for {
			conn, err := guarded.Accept()
			results <- accepted{conn, err}
			if err != nil {
				return
			}
		}
	}()
	for _, tc := range []struct {
		name    string
		remote  net.Addr
		refused bool
	}{
		{"first address", peer("10.213.0.0", false), true},
		{"website", peer("10.213.0.10", false), true},
		{"website on a dual-stack socket", peer("10.213.0.10", true), true},
		{"last address", peer("10.213.255.255", false), true},
		{"no address", nil, true},
		{"empty address", &net.TCPAddr{Port: 40000}, true},
		{"not TCP", &net.UnixAddr{Name: "/run/x.sock", Net: "unix"}, true},
		{"just below", peer("10.212.255.255", false), false},
		{"just above", peer("10.214.0.0", true), false},
		{"self-probe", peer("127.0.0.1", true), false},
		{"LAN client", peer("192.168.1.20", true), false},
		{"container on the edge network", peer("172.18.0.1", false), false},
		{"IPv6 self-probe", peer("::1", false), false},
		{"IPv6 client", peer("fd00::10", false), false},
		{"IPv6 link-local client", peer("fe80::10%eth0", false), false},
		// The last 32 bits spell 10.213.0.10, but this is an IPv6 address.
		{"IPv6 lookalike", peer("2001:db8::ad5:a", false), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, conn := base.connect(t, tc.remote)
			if tc.refused {
				assertRefused(t, client, []byte("GET / HTTP/1.1\r\n"))
				select {
				case seconds := <-conn.linger:
					if seconds != 0 {
						t.Fatalf("the refused socket lingers for %d s", seconds)
					}
				default:
					t.Fatal("the refused socket is not reset, so every attempt leaves TIME_WAIT state behind")
				}
				select {
				case got := <-results:
					t.Fatalf("a website was handed to the server: %v %v", got.conn, got.err)
				default:
				}
				return
			}
			select {
			case got := <-results:
				if got.err != nil || got.conn != net.Conn(conn) {
					t.Fatalf("an ordinary peer was changed: %v %v", got.conn, got.err)
				}
			case <-time.After(testTimeout):
				t.Fatal("an ordinary peer was refused")
			}
			select {
			case <-conn.linger:
				t.Fatal("an admitted socket was told to reset")
			default:
			}
		})
	}
	base.Close()
	select {
	case got := <-results:
		if got.conn != nil || !errors.Is(got.err, net.ErrClosed) {
			t.Fatalf("closing the listener returned %v %v", got.conn, got.err)
		}
	case <-time.After(testTimeout):
		t.Fatal("closing the listener did not end Accept")
	}
}

// The guard sits below TLS and below the HTTP/TURN split, so a refused website
// is not classified, never reaches either upstream and costs no slot: with room
// for one connection and one probe, ordinary peers are still served.
func TestEntryRefusesWebsitePeersBeforeAnythingElse(t *testing.T) {
	hello := map[string][]byte{
		"HTTP":   []byte("GET / HTTP/1.1\r\nHost: pogo.test\r\n\r\n"),
		"TURN":   stunFrame(0x0003, 1),
		"TLS":    {0x16, 0x03, 0x01, 0x00, 0x05, 0x01},
		"silent": {0},
	}
	for _, secure := range []bool{false, true} {
		t.Run(fmt.Sprintf("tls=%v", secure), func(t *testing.T) {
			upstream, dialled := newTestUpstream(t, func(c net.Conn) { _, _ = io.Copy(c, c) })
			cfg := Config{TURNAddress: upstream, MaxConnections: 1, MaxProbes: 1, QueueSize: 1}
			if secure {
				cfg.TLSConfig = &tls.Config{Certificates: []tls.Certificate{testCertificate()}, MinVersion: tls.VersionTLS12}
			}
			base := newPeerListener(t)
			requests := make(chan string, 16)
			serveTestEntry(t, testPool(t, "10.213.0.0/16").Guard(base), cfg, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests <- r.RemoteAddr
				_, _ = io.WriteString(w, "main-site")
			}))
			for kind, data := range hello {
				for i := range 8 {
					client, _ := base.connect(t, peer("10.213.0.10", i%2 == 0))
					t.Run(kind, func(t *testing.T) { assertRefused(t, client, data) })
				}
			}
			select {
			case <-dialled:
				t.Fatal("a website reached the TURN upstream")
			case from := <-requests:
				t.Fatalf("a website reached the main site: %s", from)
			default:
			}
			open := func() net.Conn {
				client, _ := base.connect(t, peer("192.168.1.20", true))
				if secure {
					return tls.Client(client, &tls.Config{InsecureSkipVerify: true}) // Local httptest certificate only.
				}
				return client
			}
			client := open()
			writeExact(t, client, []byte("GET / HTTP/1.1\r\nHost: pogo.test\r\nConnection: close\r\n\r\n"))
			response, err := http.ReadResponse(bufio.NewReader(client), nil)
			if err != nil {
				t.Fatalf("an ordinary client was not served: %v", err)
			}
			body, _ := io.ReadAll(response.Body)
			if response.StatusCode != http.StatusOK || string(body) != "main-site" {
				t.Fatalf("an ordinary client got %d %q", response.StatusCode, body)
			}
			// The pipe has no buffer: take the server's TLS close before closing.
			_, _ = io.Copy(io.Discard, client)
			client.Close()
			// The HTTP connection's slot is released asynchronously.
			frame := stunFrame(0x0001, 9)
			deadline := time.Now().Add(testTimeout)
			for {
				client = open()
				if _, err := client.Write(frame); err == nil {
					got := make([]byte, len(frame))
					if _, err := io.ReadFull(client, got); err == nil {
						break
					}
				}
				client.Close()
				if time.Now().After(deadline) {
					t.Fatal("an ordinary TURN client was not tunnelled")
				}
			}
			waitAccepted(t, dialled)
		})
	}
}

func TestWebsiteDropLogIsBoundedAndCarriesNoContent(t *testing.T) {
	var lines []string
	pool, err := ParseWebsitePool("10.213.0.0/16", func(format string, args ...any) { lines = append(lines, fmt.Sprintf(format, args...)) })
	if err != nil {
		t.Fatal(err)
	}
	clock := time.Unix(1_800_000_000, 0)
	pool.drops.now = func() time.Time { return clock }
	base := newPeerListener(t)
	guarded := pool.Guard(base)
	go func() {
		for {
			conn, err := guarded.Accept()
			if err != nil {
				return
			}
			conn.Close()
		}
	}()
	// A connection is closed before it is logged. Being handed the next one means
	// the listener is done with the last, log line included.
	ordinary := func() { base.connect(t, peer("192.168.1.20", false)) }
	refuse := func(raw string) {
		t.Helper()
		client, _ := base.connect(t, peer(raw, false))
		assertRefused(t, client, []byte("secret-content"))
		ordinary()
	}
	refuse("10.213.0.10")
	if len(lines) != 1 || !strings.Contains(lines[0], "10.213.0.10") || !strings.Contains(lines[0], "closed 1 connection") {
		t.Fatalf("the first refusal was not reported at once: %q", lines)
	}
	for i := range 500 {
		refuse(fmt.Sprintf("10.213.0.%d", 10+8*(i%20)))
	}
	clock = clock.Add(websiteDropInterval - time.Second)
	refuse("10.213.0.10")
	if len(lines) != 1 {
		t.Fatalf("websites can fill the log: %d lines", len(lines))
	}
	clock = clock.Add(time.Second)
	refuse("10.213.9.9")
	if len(lines) != 2 || !strings.Contains(lines[1], "closed 502 connection") || !strings.Contains(lines[1], "10.213.0.18") || !strings.Contains(lines[1], "and others") {
		t.Fatalf("the refusals in between were lost: %q", lines[1:])
	}
	if strings.Count(lines[1], "10.213.") > websiteDropPeers+1 || len(lines[1]) > 400 {
		t.Fatalf("the summary is unbounded: %q", lines[1])
	}
	clock = clock.Add(websiteDropInterval)
	refuse("10.213.0.10")
	if len(lines) != 3 || !strings.Contains(lines[2], "closed 1 connection") || strings.Contains(lines[2], "10.213.0.18") || strings.Contains(lines[2], "and others") {
		t.Fatalf("a report repeated what an earlier one already said: %q", lines[2:])
	}
	if all := strings.Join(lines, "\n"); strings.Contains(all, "secret") || strings.Contains(all, "GET") {
		t.Fatalf("content reached the log: %q", all)
	}
	// Ordinary traffic is not logged at all, even when a line would be due.
	clock = clock.Add(websiteDropInterval)
	ordinary()
	ordinary()
	if len(lines) != 3 {
		t.Fatalf("an ordinary client was logged: %q", lines[3:])
	}
}

func TestRouterRejectsAPoolAroundItsOwnAddresses(t *testing.T) {
	for _, tc := range []struct {
		name, pool string
		change     func(*RouterOptions)
		allowed    bool
	}{
		{"no pool", "", func(o *RouterOptions) { o.MainUpstream = "http://10.213.4.4:7777" }, true},
		{"unrelated pool", "10.213.0.0/16", nil, true},
		{"public address", "192.168.0.0/16", nil, false},
		{"another main host", "10.213.0.0/16", func(o *RouterOptions) { o.MainHosts = append(o.MainHosts, "10.213.4.4:19770") }, false},
		{"another main host, mapped", "10.213.0.0/16", func(o *RouterOptions) { o.MainHosts = append(o.MainHosts, "[::ffff:10.213.4.4]:19770") }, false},
		{"preview address", "10.213.0.0/16", func(o *RouterOptions) { o.PreviewOrigin = "http://10.213.4.4:19771" }, false},
		{"main upstream", "10.213.0.0/16", func(o *RouterOptions) { o.MainUpstream = "http://10.213.4.4:7777" }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opts := RouterOptions{MainUpstream: "http://pogo:7777", MainHosts: []string{"192.168.1.10:19770", "pogo.example.test:19770"}, PublicOrigin: "http://192.168.1.10:19770", PreviewOrigin: "http://192.168.1.10:19771", PreviewMode: "path", AllowInsecureHTTP: true}
			if tc.pool != "" {
				opts.WebsitePool = testPool(t, tc.pool)
			}
			if tc.change != nil {
				tc.change(&opts)
			}
			router, err := NewRouter(opts)
			if router != nil {
				defer router.Close()
			}
			if tc.allowed && err != nil {
				t.Fatalf("valid configuration refused: %v", err)
			}
			if !tc.allowed && (err == nil || !strings.Contains(err.Error(), "website pool must not contain")) {
				t.Fatalf("the pool covers the gateway's own address: %v", err)
			}
		})
	}
}

// A website on the loopback layout has no outbound filter of its own. It may
// only be routed where this gateway refuses the connections it could open.
func TestLoopbackNetworkRoutesMustBeInTheWebsitePool(t *testing.T) {
	for _, tc := range []struct {
		name, pool, network, upstream string
		allowLoopback, allowed        bool
	}{
		{"inside", "10.213.0.0/16", webservice.NetworkLoopback, "10.213.0.10:8080", false, true},
		{"last address", "10.213.0.0/16", webservice.NetworkLoopback, "10.213.255.255:8080", false, true},
		{"inside, mapped", "10.213.0.0/16", webservice.NetworkLoopback, "[::ffff:10.213.0.10]:8080", false, true},
		{"just below", "10.213.0.0/16", webservice.NetworkLoopback, "10.212.255.255:8080", false, false},
		{"just above", "10.213.0.0/16", webservice.NetworkLoopback, "10.214.0.0:8080", false, false},
		{"legacy network address", "10.213.0.0/16", webservice.NetworkLoopback, "172.20.0.2:8080", false, false},
		{"private IPv6", "10.213.0.0/16", webservice.NetworkLoopback, "[fd00::10]:8080", false, false},
		{"public address", "10.213.0.0/16", webservice.NetworkLoopback, "8.8.8.8:8080", false, false},
		{"another port", "10.213.0.0/16", webservice.NetworkLoopback, "10.213.0.10:9090", false, false},
		// Loopback upstreams for local QA are something else entirely.
		{"QA loopback upstream", "10.213.0.0/16", webservice.NetworkLoopback, "127.0.0.1:8080", true, false},
		{"no pool", "", webservice.NetworkLoopback, "10.213.0.10:8080", false, false},
		{"no pool, QA loopback upstream", "", webservice.NetworkLoopback, "127.0.0.1:8080", true, false},
		// A layout this gateway has never heard of cannot be vouched for.
		{"unknown network", "10.213.0.0/16", "egress", "10.213.0.10:8080", false, false},
		{"unknown network without a pool", "", "host", "172.20.0.2:8080", false, false},
		// Records without the field are treated as before, wherever they are.
		{"legacy record", "10.213.0.0/16", webservice.NetworkLegacy, "172.20.0.2:8080", false, true},
		{"legacy record inside the pool", "10.213.0.0/16", webservice.NetworkLegacy, "10.213.0.10:8080", false, true},
		{"legacy record without a pool", "", webservice.NetworkLegacy, "172.20.0.2:8080", false, true},
		{"legacy QA record", "10.213.0.0/16", webservice.NetworkLegacy, "127.0.0.1:8080", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := testRouter(t, nil, nil, func(o *RouterOptions) {
				o.AllowLoopbackUpstream = tc.allowLoopback
				if tc.pool != "" {
					o.WebsitePool = testPool(t, tc.pool)
				}
			}, false)
			rec := f.record()
			rec.Instance.Upstream = tc.upstream
			rec.Runtime = webservice.RuntimeConfig{InternalPort: 8080, CPUs: 1, MemoryMiB: 512, Network: tc.network}
			// Over the management socket, as the host sends it.
			socket := adminSocketPath(t)
			server, err := ListenAdmin(socket, f.router)
			if err != nil {
				t.Fatal(err)
			}
			defer server.Close()
			client := NewAdminClient(socket)
			defer client.Close()
			err = client.Apply(context.Background(), rec)
			_, openErr := client.Open(context.Background(), rec)
			if tc.allowed {
				if err != nil || openErr != nil {
					t.Fatalf("a safe route was refused: %v %v", err, openErr)
				}
				return
			}
			if errorCode(err) != "INVALID_ROUTE" {
				t.Fatalf("an unsafe route was accepted: %v", err)
			}
			if errorCode(openErr) != "STALE_ROUTE" {
				t.Fatalf("a refused route can be opened: %v", openErr)
			}
		})
	}
}

// A website that is moved to an unsafe address loses the new route, not the one
// that is being served.
func TestRefusedLoopbackRouteLeavesTheServedOneAlone(t *testing.T) {
	f := testRouter(t, nil, nil, func(o *RouterOptions) { o.WebsitePool = testPool(t, "10.213.0.0/16") }, false)
	rec := f.record()
	rec.Runtime = webservice.RuntimeConfig{InternalPort: 8080, CPUs: 1, MemoryMiB: 512}
	grant := applyOpen(t, f, rec)
	next := rec
	next.Generation++
	next.Revision++
	next.Runtime.Network = webservice.NetworkLoopback
	if err := f.router.Apply(context.Background(), next); errorCode(err) != "INVALID_ROUTE" {
		t.Fatalf("an unsafe generation was accepted: %v", err)
	}
	if resp, _ := response(t, f.client, http.MethodGet, grant.PreviewURL, nil, nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("the served generation was disturbed: %d", resp.StatusCode)
	}
	if err := f.router.Revoke(context.Background(), next); err != nil {
		t.Fatalf("a refused generation cannot be stopped: %v", err)
	}
	if resp, _ := response(t, f.client, http.MethodGet, grant.PreviewURL, nil, nil); resp.StatusCode == http.StatusOK {
		t.Fatal("the website is still served after it was stopped")
	}
}
