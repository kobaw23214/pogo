package webegress

import (
	"context"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	api "github.com/yosukeno/pogo/webegress"
)

// A client that says nothing is in the log all the same, once it has been
// silent for a while, and counted once.
func TestSilentConnectionsAreLogged(t *testing.T) {
	r := newRig(t, func(o *Options) { o.helloWait = 100 * time.Millisecond })
	r.serve("127.0.0.1", "svc_one", 1, "open")
	r.target.Store(r.route("1.1.1.1:5432", listen(t, func(c net.Conn) { io.Copy(io.Discard, c) })))
	c := dialTest(t, r.proxyListener())
	r.waitFor("svc_one", func(e api.LogEntry) bool { return e.Allowed && e.Count == 1 && e.Port == 5432 })
	io.WriteString(c, "late")
	c.CloseWrite()
	e := r.waitFor("svc_one", func(e api.LogEntry) bool { return e.BytesOut == 4 })
	if e.Count != 1 || len(r.entries("svc_one")) != 1 {
		t.Errorf("%+v", r.entries("svc_one"))
	}
}

// Every minute what is past is forgotten, and what is left is kept for the
// next start.
func TestTheMinutesChores(t *testing.T) {
	dir := t.TempDir()
	r := newRig(t, func(o *Options) { o.StateDir = dir })
	s := r.serve("127.0.0.1", "svc_one", 1, "list api.example.com:443")
	now := r.opts.now()
	r.Gateway.mu.Lock()
	s.remember(netip.MustParseAddr("104.18.0.7"), "api.example.com", now.Add(time.Hour), now)
	s.remember(netip.MustParseAddr("104.18.0.8"), "api.example.com", now.Add(3*time.Hour), now)
	r.answersChanged = true
	r.Gateway.mu.Unlock()
	r.log.add(entryKey{service: "svc_one", kind: api.KindTCP, address: "1.1.1.1", port: 443, reason: api.ReasonNotListed}, now)
	r.clock.add(2 * time.Hour)
	r.minute(r.opts.now())
	r.Gateway.mu.Lock()
	count, changed := s.count, r.answersChanged
	r.Gateway.mu.Unlock()
	if count != 1 || changed {
		t.Errorf("%d remembered, changed %v", count, changed)
	}
	data, err := os.ReadFile(filepath.Join(dir, answersFile))
	if err != nil || !strings.Contains(string(data), "104.18.0.8") || strings.Contains(string(data), "104.18.0.7") {
		t.Errorf("%s %v", data, err)
	}
	if !strings.Contains(r.minutes.String(), "2026-12-11 10:00Z 0 allowed, 1 denied") {
		t.Errorf("%q", r.minutes.String())
	}
	if entries, err := os.ReadDir(filepath.Join(dir, "log")); err != nil || len(entries) != 1 {
		t.Errorf("%v %v", entries, err)
	}
}

// The gateway looks at its own networks again, and keeps what Docker
// Desktop's names for the host ever meant out of reach.
func TestRefresh(t *testing.T) {
	var mu sync.Mutex
	own := []netip.Prefix{netip.MustParsePrefix("172.30.0.0/16")}
	hosts := []netip.Addr{netip.MustParseAddr("192.168.65.254")}
	r := newRig(t, func(o *Options) {
		o.interfaces = func() ([]netip.Prefix, error) {
			mu.Lock()
			defer mu.Unlock()
			return slices.Clone(own), nil
		}
		o.hostNames = func(context.Context) []netip.Addr {
			mu.Lock()
			defer mu.Unlock()
			return slices.Clone(hosts)
		}
	})
	p := policy(t, "list 10.20.0.0/16 192.168.65.0/24")
	r.Gateway.mu.Lock()
	f := r.fence()
	r.Gateway.mu.Unlock()
	if decide(p, f, nil, netip.MustParseAddrPort("192.168.65.254:80")).allowed || !decide(p, f, nil, netip.MustParseAddrPort("10.20.0.5:80")).allowed {
		t.Fatal("before")
	}
	mu.Lock()
	own = append(own, netip.MustParsePrefix("10.20.0.0/24"))
	hosts = nil
	mu.Unlock()
	r.clock.add(namesEvery)
	r.refresh(false)
	r.Gateway.mu.Lock()
	f = r.fence()
	r.Gateway.mu.Unlock()
	if decide(p, f, nil, netip.MustParseAddrPort("10.20.0.5:80")).allowed || decide(p, f, nil, netip.MustParseAddrPort("192.168.65.254:80")).allowed || !decide(p, f, nil, netip.MustParseAddrPort("10.20.1.5:80")).allowed {
		t.Fatal("after")
	}
}

// Closing ends what goes on and keeps what is to be kept; what comes after
// is turned away.
func TestClose(t *testing.T) {
	dir := t.TempDir()
	r := newRig(t, func(o *Options) { o.StateDir = dir })
	r.serve("127.0.0.1", "svc_one", 1, "open")
	r.target.Store(r.route("1.1.1.1:5432", listen(t, func(c net.Conn) { io.WriteString(c, "hi"); io.Copy(io.Discard, c) })))
	l := r.proxyListener()
	c := dialTest(t, l)
	if _, err := io.ReadFull(c, make([]byte, 2)); err != nil {
		t.Fatal(err)
	}
	done := make(chan error)
	go func() { done <- r.Close() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("it does not close")
	}
	if _, err := c.Read(make([]byte, 1)); err == nil {
		t.Error("the connection outlived the gateway")
	}
	if _, err := net.Dial("tcp", l.Addr().String()); err == nil {
		t.Error("it still listens")
	}
	if err := r.ServeProxy(l); err != net.ErrClosed {
		t.Error(err)
	}
	day := r.opts.now().UTC().Format(dayLayout)
	if data, err := os.ReadFile(filepath.Join(dir, "log", day+".jsonl")); err != nil || !strings.Contains(string(data), `"bytes_in":2`) {
		t.Errorf("%s %v", data, err)
	}
}
