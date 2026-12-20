package webegress

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	api "github.com/yosukeno/pogo/webegress"
)

var (
	testPool   = netip.MustParsePrefix("10.213.0.0/16")
	testForbid = []netip.Prefix{netip.MustParsePrefix("172.18.0.0/16"), netip.MustParsePrefix("192.168.1.20/32")}
	// The gateway's own way out, as its interfaces have it.
	testOwn  = []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8"), netip.MustParsePrefix("172.30.0.0/16")}
	loopback = netip.MustParseAddr("127.0.0.1")
)

// clock is a time that a test moves.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func newClock(at string) *clock {
	t, err := time.Parse(time.RFC3339, at)
	if err != nil {
		panic(err)
	}
	return &clock{t: t}
}

func (c *clock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

// lines collects what is written to it.
type lines struct {
	mu   sync.Mutex
	text strings.Builder
}

func (l *lines) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.text.Write(p)
}

func (l *lines) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.text.String()
}

// rig is a gateway whose connections go where a test says.
type rig struct {
	*Gateway
	t       *testing.T
	target  atomic.Value // netip.AddrPort: where the next connection was going
	mu      sync.Mutex
	routes  map[netip.AddrPort]string // where a connection to an address really goes
	dialed  atomic.Int32
	minutes *lines
	logged  *lines
	clock   *clock
}

func newRig(t *testing.T, change func(*Options)) *rig {
	t.Helper()
	// Everything a test does happens in the same minute, unless it says.
	r := &rig{t: t, routes: map[netip.AddrPort]string{}, minutes: &lines{}, logged: &lines{}, clock: newClock("2026-12-11T10:00:30Z")}
	opts := Options{
		StateDir: t.TempDir(), Pool: testPool, Forbid: testForbid, Upstream: netip.MustParseAddrPort("127.0.0.1:9"),
		Version: "v-test", Minutes: r.minutes,
		Logf: func(format string, args ...any) {
			r.logged.Write([]byte(strings.TrimSpace(fmt.Sprintf(format, args...)) + "\n"))
		},
		now:         r.clock.now,
		originalDst: r.originalDst,
		dial:        r.dial,
		interfaces:  func() ([]netip.Prefix, error) { return testOwn, nil },
		hostNames:   func(context.Context) []netip.Addr { return nil },
		route:       func() string { return "172.30.0.1" },
		noChores:    true,
		dnsTimeout:  300 * time.Millisecond,
		helloWait:   time.Second,
	}
	if change != nil {
		change(&opts)
	}
	g, err := New(opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { g.Close() })
	r.Gateway = g
	return r
}

func (r *rig) originalDst(net.Conn) (netip.AddrPort, error) {
	to, ok := r.target.Load().(netip.AddrPort)
	if !ok || !to.IsValid() {
		return netip.AddrPort{}, errors.New("the test said nothing")
	}
	return to, nil
}

func (r *rig) dial(ctx context.Context, to netip.AddrPort) (net.Conn, error) {
	r.dialed.Add(1)
	r.mu.Lock()
	address, ok := r.routes[to]
	r.mu.Unlock()
	if !ok {
		return nil, errors.New("connection refused")
	}
	return (&net.Dialer{}).DialContext(ctx, "tcp", address)
}

// route has connections to an address go to a listener of the test.
func (r *rig) route(to string, l net.Listener) netip.AddrPort {
	ap := netip.MustParseAddrPort(to)
	r.mu.Lock()
	r.routes[ap] = l.Addr().String()
	r.mu.Unlock()
	return ap
}

// serve puts a service at an address, as the runner would, but without the
// checks: a test's connections come from 127.0.0.1.
func (r *rig) serve(address, id string, generation int, policy string) *service {
	r.t.Helper()
	p, err := api.ParsePolicy(policy)
	if err != nil {
		r.t.Fatal(err)
	}
	a := netip.MustParseAddr(address)
	s := api.Service{Address: address, Network: "10.213.0.0/29", ServiceID: id, Generation: generation, Owner: "o", Policy: policy}
	r.Gateway.mu.Lock()
	defer r.Gateway.mu.Unlock()
	if old := r.services[a]; old != nil {
		r.retire(old)
	}
	r.services[a] = newService(s, a, p)
	return r.services[a]
}

// proxyListener runs the gateway's proxy on a listener of the test.
func (r *rig) proxyListener() net.Listener {
	r.t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		r.t.Fatal(err)
	}
	go r.ServeProxy(l)
	return l
}

// entries is what the log says of a service now.
func (r *rig) entries(id string) []api.LogEntry {
	return r.log.page(id, maxLogLimit, r.opts.now()).Entries
}

// waitFor waits until the log of a service has an entry that matches.
func (r *rig) waitFor(id string, match func(api.LogEntry) bool) api.LogEntry {
	r.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		for _, e := range r.entries(id) {
			if match(e) {
				return e
			}
		}
		if time.Now().After(deadline) {
			r.t.Fatalf("no such entry in %+v", r.entries(id))
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// listen is a server of the test, which handles each connection with a
// function.
func listen(t *testing.T, handle func(net.Conn)) net.Listener {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				handle(c)
			}()
		}
	}()
	return l
}

// echo sends back what it is sent, and closes its side when the client has.
func echo(c net.Conn) {
	_, _ = io.Copy(c, c)
	_ = c.(*net.TCPConn).CloseWrite()
}

func dialTest(t *testing.T, l net.Listener) *net.TCPConn {
	t.Helper()
	c, err := net.Dial("tcp", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	_ = c.SetDeadline(time.Now().Add(20 * time.Second))
	return c.(*net.TCPConn)
}
