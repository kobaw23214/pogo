package webegress

import (
	"bufio"
	"bytes"
	"crypto/tls"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"syscall"
	"testing"
	"time"

	api "github.com/yosukeno/pogo/webegress"
)

// turnedAway connects, and expects the gateway to reset the connection: so
// fast, at times, that connecting already says so.
func turnedAway(t *testing.T, l net.Listener) {
	t.Helper()
	c, err := net.Dial("tcp", l.Addr().String())
	if errors.Is(err, syscall.ECONNRESET) {
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(20 * time.Second))
	_, _ = c.Write([]byte("hello"))
	_, err = c.Read(make([]byte, 1))
	if !errors.Is(err, syscall.ECONNRESET) && err != io.EOF {
		t.Fatalf("it was not turned away: %v", err)
	}
}

func TestAllowedConnectionsAreCarriedAndCounted(t *testing.T) {
	r := newRig(t, nil)
	r.serve("127.0.0.1", "svc_one", 3, "list 93.184.215.0/24:443")
	to := r.route("93.184.215.14:443", listen(t, echo))
	r.target.Store(to)
	c := dialTest(t, r.proxyListener())
	if _, err := c.Write([]byte("hello, world")); err != nil {
		t.Fatal(err)
	}
	if err := c.CloseWrite(); err != nil {
		t.Fatal(err)
	}
	back, err := io.ReadAll(c)
	if err != nil || string(back) != "hello, world" {
		t.Fatalf("%q %v", back, err)
	}
	e := r.waitFor("svc_one", func(e api.LogEntry) bool { return e.BytesIn == 12 })
	want := api.LogEntry{At: e.At, ServiceID: "svc_one", Generation: 3, Kind: api.KindTCP, Address: "93.184.215.14", Port: 443, Allowed: true, Count: 1, BytesOut: 12, BytesIn: 12}
	if e != want {
		t.Errorf("%+v", e)
	}
	if !e.At.Equal(r.opts.now().UTC().Truncate(time.Minute)) && !e.At.Equal(r.opts.now().UTC().Truncate(time.Minute).Add(-time.Minute)) {
		t.Errorf("at %v", e.At)
	}
}

// A port of this machine that the policy names is carried as any connection
// and logged by its address; one it does not name, and a platform port though
// named, are turned away, each with its reason.
func TestThisMachinesPortsAreCarriedOrTurnedAway(t *testing.T) {
	r := newRig(t, nil)
	r.serve("127.0.0.1", "svc_one", 2, "list pogo-host.invalid:19770 pogo-host.invalid:9100")
	to := r.route("192.168.1.20:9100", listen(t, echo))
	r.target.Store(to)
	c := dialTest(t, r.proxyListener())
	if _, err := c.Write([]byte("hello")); err != nil {
		t.Fatal(err)
	}
	if err := c.CloseWrite(); err != nil {
		t.Fatal(err)
	}
	if back, err := io.ReadAll(c); err != nil || string(back) != "hello" {
		t.Fatalf("%q %v", back, err)
	}
	e := r.waitFor("svc_one", func(e api.LogEntry) bool { return e.Port == 9100 && e.BytesIn == 5 })
	if want := (api.LogEntry{At: e.At, ServiceID: "svc_one", Generation: 2, Kind: api.KindTCP, Address: "192.168.1.20", Port: 9100, Allowed: true, Count: 1, BytesOut: 5, BytesIn: 5}); e != want {
		t.Errorf("%+v", e)
	}
	upstream := listen(t, echo)
	l := r.proxyListener()
	for _, c := range []struct{ to, reason string }{
		{"192.168.1.20:19770", api.ReasonPlatformPort},
		{"192.168.1.20:22", api.ReasonHostPort},
		{"172.18.0.1:9100", api.ReasonNowhere},
	} {
		to := r.route(c.to, upstream)
		r.target.Store(to)
		turnedAway(t, l)
		r.waitFor("svc_one", func(e api.LogEntry) bool {
			return e.Address == to.Addr().String() && e.Port == int(to.Port()) && !e.Allowed && e.Reason == c.reason && e.Count == 1
		})
	}
	if r.dialed.Load() != 1 {
		t.Errorf("it connected %d times", r.dialed.Load())
	}
}

func TestRefusedConnectionsAreReset(t *testing.T) {
	r := newRig(t, nil)
	r.serve("127.0.0.1", "svc_one", 1, "list 10.20.0.0/16:5432 api.example.com:443")
	upstream := listen(t, echo)
	l := r.proxyListener()
	for _, c := range []struct{ to, reason string }{
		{"1.1.1.1:443", api.ReasonNotListed},
		{"10.20.1.5:22", api.ReasonInside},
		{"169.254.169.254:80", api.ReasonNowhere},
		{"172.30.0.1:19770", api.ReasonNowhere},
		{"10.213.0.1:443", api.ReasonNowhere},
	} {
		to := r.route(c.to, upstream)
		r.target.Store(to)
		turnedAway(t, l)
		r.waitFor("svc_one", func(e api.LogEntry) bool {
			return e.Address == to.Addr().String() && e.Port == int(to.Port()) && !e.Allowed && e.Reason == c.reason && e.Count == 1
		})
	}
	if r.dialed.Load() != 0 {
		t.Errorf("it connected %d times", r.dialed.Load())
	}
}

func TestUnknownSendersAreReset(t *testing.T) {
	r := newRig(t, nil)
	r.target.Store(netip.MustParseAddrPort("1.1.1.1:443"))
	turnedAway(t, r.proxyListener())
	deadline := time.Now().Add(10 * time.Second)
	for {
		r.log.flush(r.opts.now().Add(time.Minute), false)
		if strings.Contains(r.minutes.String(), "0 allowed, 1 denied; from addresses it was not told about: 127.0.0.1") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("%q", r.minutes.String())
		}
		time.Sleep(10 * time.Millisecond)
	}
	// Nor is one that cannot say where it was going let through.
	r.serve("127.0.0.1", "svc_one", 1, "open")
	r.target.Store(netip.AddrPort{})
	turnedAway(t, r.proxyListener())
	if r.dialed.Load() != 0 || len(r.entries("svc_one")) != 0 {
		t.Errorf("%d %+v", r.dialed.Load(), r.entries("svc_one"))
	}
}

func TestUnreachableIsAllowedButFailed(t *testing.T) {
	r := newRig(t, nil)
	r.serve("127.0.0.1", "svc_one", 1, "open")
	r.target.Store(netip.MustParseAddrPort("1.1.1.1:443"))
	turnedAway(t, r.proxyListener())
	r.waitFor("svc_one", func(e api.LogEntry) bool {
		return e.Allowed && e.Reason == api.ReasonUnreachable && e.Address == "1.1.1.1"
	})
}

func TestConnectionsAreLimited(t *testing.T) {
	// Of one service, and of all together.
	for _, limits := range [][2]int{{2, 8}, {8, 2}} {
		r := newRig(t, func(o *Options) { o.MaxPerService, o.MaxConnections = limits[0], limits[1] })
		r.serve("127.0.0.1", "svc_one", 1, "open")
		// A server that ends when its client has.
		r.target.Store(r.route("1.1.1.1:443", listen(t, func(c net.Conn) { c.Write([]byte("hi")); io.Copy(io.Discard, c) })))
		l := r.proxyListener()
		var open []net.Conn
		for range 2 {
			c := dialTest(t, l)
			if _, err := io.ReadFull(c, make([]byte, 2)); err != nil {
				t.Fatal(err)
			}
			open = append(open, c)
		}
		turnedAway(t, l)
		r.waitFor("svc_one", func(e api.LogEntry) bool {
			return !e.Allowed && e.Reason == api.ReasonLimit && e.Count == 1 && e.Address == "1.1.1.1"
		})
		// One that ended counts no more, and one turned away never did.
		open[0].Close()
		deadline := time.Now().Add(10 * time.Second)
		for {
			r.Gateway.mu.Lock()
			n, each := r.open, r.services[loopback].open
			r.Gateway.mu.Unlock()
			if n == 1 && each == 1 {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("%d open, %d of the service", n, each)
			}
			time.Sleep(5 * time.Millisecond)
		}
		c := dialTest(t, l)
		if _, err := io.ReadFull(c, make([]byte, 2)); err != nil {
			t.Fatal(err)
		}
	}
}

// In some protocols the server speaks first: the gateway reads the client
// only after the client has heard it.
func TestTheServerMaySpeakFirst(t *testing.T) {
	r := newRig(t, nil)
	r.serve("127.0.0.1", "svc_one", 1, "list mail.example.com:25")
	s := r.services[loopback]
	r.Gateway.mu.Lock()
	s.remember(netip.MustParseAddr("93.184.215.14"), "mail.example.com", r.opts.now().Add(time.Hour), r.opts.now())
	r.Gateway.mu.Unlock()
	r.target.Store(r.route("93.184.215.14:25", listen(t, func(c net.Conn) {
		io.WriteString(c, "220 ready\r\n")
		line, _ := bufio.NewReader(c).ReadString('\n')
		io.WriteString(c, "221 "+line)
	})))
	c := dialTest(t, r.proxyListener())
	in := bufio.NewReader(c)
	if line, err := in.ReadString('\n'); err != nil || line != "220 ready\r\n" {
		t.Fatalf("%q %v", line, err)
	}
	io.WriteString(c, "QUIT\r\n")
	if line, err := in.ReadString('\n'); err != nil || line != "221 QUIT\r\n" {
		t.Fatalf("%q %v", line, err)
	}
	r.waitFor("svc_one", func(e api.LogEntry) bool { return e.Allowed && e.Name == "mail.example.com" && e.Port == 25 })
}

// Either side may close its half and still hear the other.
func TestHalfClose(t *testing.T) {
	r := newRig(t, nil)
	r.serve("127.0.0.1", "svc_one", 1, "open")
	r.target.Store(r.route("1.1.1.1:5432", listen(t, func(c net.Conn) {
		got, _ := io.ReadAll(c)
		time.Sleep(50 * time.Millisecond)
		io.WriteString(c, "got "+string(got))
	})))
	c := dialTest(t, r.proxyListener())
	io.WriteString(c, "ping")
	if err := c.CloseWrite(); err != nil {
		t.Fatal(err)
	}
	back, err := io.ReadAll(c)
	if err != nil || string(back) != "got ping" {
		t.Fatalf("%q %v", back, err)
	}
	// And the server first.
	r.target.Store(r.route("1.1.1.1:6379", listen(t, func(c net.Conn) {
		io.WriteString(c, "bye")
		c.(*net.TCPConn).CloseWrite()
		got, _ := io.ReadAll(c)
		io.WriteString(io.Discard, string(got))
	})))
	c = dialTest(t, r.proxyListener())
	if back, err := io.ReadAll(c); err != nil || string(back) != "bye" {
		t.Fatalf("%q %v", back, err)
	}
	if _, err := io.WriteString(c, "still here"); err != nil {
		t.Fatal(err)
	}
}

// A name's address is reached only by TLS for a name the list allows there.
func TestServerNameMustBeListed(t *testing.T) {
	r := newRig(t, nil)
	r.serve("127.0.0.1", "svc_one", 1, "list 104.18.0.0/16:8443 api.example.com:443")
	s := r.services[loopback]
	r.Gateway.mu.Lock()
	s.remember(netip.MustParseAddr("104.18.0.7"), "api.example.com", r.opts.now().Add(time.Hour), r.opts.now())
	r.Gateway.mu.Unlock()
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "ok") }))
	server.Config.ErrorLog = log.New(io.Discard, "", 0)
	server.StartTLS()
	defer server.Close()
	l := r.proxyListener()
	handshake := func(to, name string) error {
		r.target.Store(r.route(to, server.Listener))
		c := tls.Client(dialTest(t, l), &tls.Config{ServerName: name, InsecureSkipVerify: true})
		defer c.Close()
		return c.Handshake()
	}
	if err := handshake("104.18.0.7:443", "API.example.com"); err != nil {
		t.Fatal(err)
	}
	r.waitFor("svc_one", func(e api.LogEntry) bool {
		return e.Allowed && e.Name == "api.example.com" && e.Address == "104.18.0.7"
	})
	if err := handshake("104.18.0.7:443", "evil.example.net"); err == nil {
		t.Fatal("another name was let through")
	}
	r.waitFor("svc_one", func(e api.LogEntry) bool {
		return !e.Allowed && e.Reason == api.ReasonSNI && e.Name == "evil.example.net" && e.Port == 443
	})
	// An address entry does not ask for the name, nor does a service that may
	// go anywhere.
	if err := handshake("104.18.0.7:8443", "evil.example.net"); err != nil {
		t.Fatal(err)
	}
	r.serve("127.0.0.1", "svc_one", 2, "open")
	if err := handshake("104.18.0.9:443", "evil.example.net"); err != nil {
		t.Fatal(err)
	}
	// Nor is what is not TLS turned away.
	r.serve("127.0.0.1", "svc_one", 3, "list api.example.com:443")
	s = r.services[loopback]
	r.Gateway.mu.Lock()
	s.remember(netip.MustParseAddr("104.18.0.7"), "api.example.com", r.opts.now().Add(time.Hour), r.opts.now())
	r.Gateway.mu.Unlock()
	r.target.Store(r.route("104.18.0.7:443", listen(t, echo)))
	c := dialTest(t, l)
	io.WriteString(c, "GET / HTTP/1.0\r\n\r\n")
	c.CloseWrite()
	if back, err := io.ReadAll(c); err != nil || string(back) != "GET / HTTP/1.0\r\n\r\n" {
		t.Fatalf("%q %v", back, err)
	}
	r.waitFor("svc_one", func(e api.LogEntry) bool { return e.Generation == 3 && e.Allowed && e.Name == "api.example.com" })
}

// A service that goes takes its connections along; its next generation
// starts without what it was given.
func TestConnectionsEndWithTheirService(t *testing.T) {
	r := newRig(t, nil)
	r.serve("127.0.0.1", "svc_one", 1, "open")
	r.target.Store(r.route("1.1.1.1:5432", listen(t, func(c net.Conn) { io.WriteString(c, "hi"); io.Copy(io.Discard, c) })))
	c := dialTest(t, r.proxyListener())
	if _, err := io.ReadFull(c, make([]byte, 2)); err != nil {
		t.Fatal(err)
	}
	r.serve("127.0.0.1", "svc_one", 2, "open")
	if _, err := c.Read(make([]byte, 1)); err == nil {
		t.Fatal("the connection outlived its generation")
	}
	r.waitFor("svc_one", func(e api.LogEntry) bool { return e.Generation == 1 && e.Allowed && e.BytesIn == 2 })
}

// counting is a server that says how much each connection sent it.
func counting(t *testing.T) (net.Listener, chan int64) {
	got := make(chan int64, 16)
	return listen(t, func(c net.Conn) {
		n, _ := io.Copy(io.Discard, c)
		got <- n
	}), got
}

func sentToServer(t *testing.T, got chan int64) int64 {
	t.Helper()
	select {
	case n := <-got:
		return n
	case <-time.After(10 * time.Second):
		t.Fatal("the server heard nothing of it")
	}
	return 0
}

// A ClientHello that a name's address is sent must be read, and must say a
// name that is allowed there. The ways round it that a review found
// (2026-12-11), each of which got through and was logged as allowed for the
// listed name: a ClientHello begun and then held back until the gateway gave
// up waiting, one larger than it read, and one without a name. Now each is
// turned away before the server hears a byte of it, and logged with the name
// it said, or with none.
func TestServerNameCannotBeGoneRound(t *testing.T) {
	r := newRig(t, nil)
	r.serve("127.0.0.1", "svc_one", 1, "list 104.18.0.0/16:8443 api.example.com:443")
	s := r.services[loopback]
	r.Gateway.mu.Lock()
	s.remember(netip.MustParseAddr("104.18.0.7"), "api.example.com", r.opts.now().Add(time.Hour), r.opts.now())
	r.Gateway.mu.Unlock()
	server, got := counting(t)
	l := r.proxyListener()
	evil := clientHello(t, "evil.example.net")
	large := func(name string) []byte {
		return clientHelloWith(t, &tls.Config{ServerName: name, InsecureSkipVerify: true, NextProtos: longProtocols(100)})
	}
	// send sends a ClientHello in parts, waiting between them, and says
	// whether the gateway let it through.
	send := func(to string, wait time.Duration, parts ...[]byte) bool {
		t.Helper()
		r.target.Store(r.route(to, server))
		c := dialTest(t, l)
		for i, p := range parts {
			if i > 0 {
				time.Sleep(wait)
			}
			c.Write(p)
		}
		c.CloseWrite()
		_, err := c.Read(make([]byte, 1))
		through := err == io.EOF
		if !through && !errors.Is(err, syscall.ECONNRESET) {
			t.Fatalf("%v", err)
		}
		return through
	}
	turnedAway := func(what, name string, parts ...[]byte) {
		t.Helper()
		var size int64
		for _, p := range parts {
			size += int64(len(p))
		}
		before := len(r.entries("svc_one"))
		if send("104.18.0.7:443", r.opts.helloWait+300*time.Millisecond, parts...) {
			t.Fatalf("%s: it got through", what)
		}
		if n := sentToServer(t, got); n != 0 {
			t.Fatalf("%s: the server was sent %d of %d bytes", what, n, size)
		}
		e := r.waitFor("svc_one", func(e api.LogEntry) bool { return !e.Allowed && e.Reason == api.ReasonSNI && e.Name == name })
		if e.Address != "104.18.0.7" || e.Port != 443 || len(r.entries("svc_one")) <= before && e.Count < 2 {
			t.Fatalf("%s: %+v", what, e)
		}
	}
	turnedAway("held back", "", evil[:1], evil[1:])
	turnedAway("held back after its first record's header", "", evil[:5], evil[5:])
	turnedAway("large", "evil.example.net", large("evil.example.net"))
	turnedAway("larger than any", "", append([]byte{0x16, 0x03, 0x01, 0x40, 0x00, 0x01, 0x01, 0x00, 0x01}, make([]byte, 0x4000-4)...))
	turnedAway("no name", "", clientHelloWith(t, &tls.Config{InsecureSkipVerify: true}))
	turnedAway("not a ClientHello", "", []byte{0x16, 0x03, 0x01, 0x00, 0x04, 0x02, 0x00, 0x00, 0x00})
	for _, e := range r.entries("svc_one") {
		if e.Allowed {
			t.Errorf("logged as allowed: %+v", e)
		}
	}
	// A large ClientHello for the name gets through whole.
	allowed := large("api.example.com")
	if !send("104.18.0.7:443", 0, allowed) {
		t.Fatal("a large ClientHello for the name was turned away")
	}
	if n := sentToServer(t, got); n != int64(len(allowed)) {
		t.Fatalf("the server was sent %d of %d bytes", n, len(allowed))
	}
	r.waitFor("svc_one", func(e api.LogEntry) bool { return e.Allowed && e.Name == "api.example.com" })
	// Where the name does not matter, none of it does either: an address
	// entry, and a service that may go anywhere.
	for _, policy := range []string{"", "open"} {
		to := "104.18.0.7:8443"
		if policy != "" {
			r.serve("127.0.0.1", "svc_one", 2, policy)
			to = "104.18.0.9:443"
		}
		for what, parts := range map[string][][]byte{
			"held back": {evil[:1], evil[1:]},
			"no name":   {clientHelloWith(t, &tls.Config{InsecureSkipVerify: true})},
		} {
			if !send(to, r.opts.helloWait+300*time.Millisecond, parts...) {
				t.Fatalf("%s %s: turned away", policy, what)
			}
			if n := sentToServer(t, got); n != int64(len(bytes.Join(parts, nil))) {
				t.Fatalf("%s %s: the server was sent %d bytes", policy, what, n)
			}
		}
	}
}
