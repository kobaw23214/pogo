package web

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
)

// The login lockout counts per client address. Behind a reverse proxy every
// connection comes from the proxy, so the address is taken from
// X-Forwarded-For only when the proxy is one the deployment named as trusted,
// and then it is the rightmost address that is not one of those proxies.
// Without the setting nothing changes: the connection's own address counts.

func TestParseTrustedProxies(t *testing.T) {
	got, err := ParseTrustedProxies(" 10.0.0.0/8, 192.168.1.10  ::1\tfd00::/8 ")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"10.0.0.0/8", "192.168.1.10/32", "::1/128", "fd00::/8"}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if got[i].String() != want[i] {
			t.Errorf("entry %d: %s, want %s", i, got[i], want[i])
		}
	}
	if none, err := ParseTrustedProxies("  "); err != nil || len(none) != 0 {
		t.Errorf("empty setting: %v %v", none, err)
	}
	for _, bad := range []string{"proxy.internal", "10.0.0.0/33", "10.0.0.1/8x"} {
		if _, err := ParseTrustedProxies(bad); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
}

func TestTheLoginAddressIsTheClientBehindATrustedProxy(t *testing.T) {
	prefixes := func(s string) []netip.Prefix {
		p, err := ParseTrustedProxies(s)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	for _, c := range []struct {
		name, trusted, peer string
		forwarded           []string
		want                string
	}{
		{"no setting: the connection's address", "", "10.0.0.5:1234", []string{"198.51.100.1"}, "10.0.0.5"},
		{"a trusted proxy: the client it saw", "10.0.0.0/8", "10.0.0.5:1234", []string{"198.51.100.1"}, "198.51.100.1"},
		{"what the client wrote itself is not taken", "10.0.0.0/8", "10.0.0.5:1234", []string{"203.0.113.66, 198.51.100.1"}, "198.51.100.1"},
		{"two trusted proxies", "10.0.0.0/8", "10.0.0.5:1234", []string{"198.51.100.1, 10.0.0.7"}, "198.51.100.1"},
		{"several header lines", "10.0.0.0/8", "10.0.0.5:1234", []string{"203.0.113.66", "198.51.100.1"}, "198.51.100.1"},
		{"an address with a port", "10.0.0.0/8", "10.0.0.5:1234", []string{"198.51.100.1:5678"}, "198.51.100.1"},
		{"IPv6", "::1", "[::1]:8080", []string{"2001:db8::1"}, "2001:db8::1"},
		{"a connection not from a trusted proxy: the header is not read", "10.0.0.0/8", "203.0.113.9:5555", []string{"198.51.100.1"}, "203.0.113.9"},
		{"a trusted proxy that sent no header", "10.0.0.0/8", "10.0.0.5:1234", nil, "10.0.0.5"},
		{"an entry that is no address", "10.0.0.0/8", "10.0.0.5:1234", []string{"not-an-address"}, "10.0.0.5"},
		{"everyone on the way trusted: the first of them", "10.0.0.0/8", "10.0.0.5:1234", []string{"10.1.2.3, 10.0.0.7"}, "10.1.2.3"},
	} {
		s := &Server{opts: ServerOptions{}}
		if c.trusted != "" {
			s.opts.TrustedProxies = prefixes(c.trusted)
		}
		r := httptest.NewRequest(http.MethodPost, "/api/login", nil)
		r.RemoteAddr = c.peer
		for _, v := range c.forwarded {
			r.Header.Add("X-Forwarded-For", v)
		}
		if got := s.clientIP(r); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

func TestTheLoginLockoutIsPerClientBehindATrustedProxy(t *testing.T) {
	login := func(t *testing.T, url, client, password string) int {
		t.Helper()
		req, _ := http.NewRequest(http.MethodPost, url+"/api/login", strings.NewReader(`{"username":"alice","password":"`+password+`"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Forwarded-For", client)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	lockOut := func(t *testing.T, url string) {
		t.Helper()
		for i := 0; i < maxLoginFails; i++ {
			if got := login(t, url, "198.51.100.1", "wrong"); got != http.StatusUnauthorized {
				t.Fatalf("failed attempt %d: %d", i+1, got)
			}
		}
		if got := login(t, url, "198.51.100.1", "pw-test-1"); got != http.StatusTooManyRequests {
			t.Fatalf("the client that failed %d times: %d, want 429", maxLoginFails, got)
		}
	}

	// The proxy (this test's loopback) named as trusted: one client's
	// failures lock out that client, not the next one.
	ts, srv, _ := authHarnessWithServer(t)
	trusted, err := ParseTrustedProxies("127.0.0.1 ::1")
	if err != nil {
		t.Fatal(err)
	}
	srv.opts.TrustedProxies = trusted
	lockOut(t, ts.URL)
	if got := login(t, ts.URL, "198.51.100.2", "pw-test-1"); got != http.StatusOK {
		t.Errorf("another client behind the same trusted proxy: %d, want 200", got)
	}

	// Without the setting, as before: everyone behind the proxy shares one
	// count, and the header changes nothing.
	ts2, _, _ := authHarnessWithServer(t)
	lockOut(t, ts2.URL)
	if got := login(t, ts2.URL, "198.51.100.2", "pw-test-1"); got != http.StatusTooManyRequests {
		t.Errorf("without trusted proxies, another X-Forwarded-For: %d, want the shared lockout's 429", got)
	}
}
