//go:build unix

package tools

import (
	"bufio"
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestEgressAllowList(t *testing.T) {
	rules := parseEgressAllow([]string{"PyPI.org", ".corp.example", "*.svc.example", "git.example.com:8443",
		"203.0.113.7", "bad/entry", "x.example:0", "", "trailing.example."})
	for _, c := range []struct {
		host string
		port int
		want bool
	}{
		{"pypi.org", 443, true}, {"pypi.org", 80, true}, {"pypi.org", 22, false},
		{"evil-pypi.org", 443, false}, {"pypi.org.evil", 443, false}, {"sub.pypi.org", 443, false},
		{"a.corp.example", 443, true}, {"corp.example", 443, true}, {"a.b.svc.example", 80, true},
		{"git.example.com", 8443, true}, {"git.example.com", 443, false},
		{"203.0.113.7", 443, true}, {"bad", 443, false}, {"x.example", 443, false}, {"trailing.example", 443, true},
	} {
		if got := egressAllowed(rules, c.host, c.port); got != c.want {
			t.Errorf("%s:%d allowed=%v, want %v", c.host, c.port, got, c.want)
		}
	}
	// Every default entry is a plain host name the list reads back.
	if got := parseEgressAllow(DefaultEgressAllow); len(got) != len(DefaultEgressAllow) {
		t.Errorf("the default list reads as %d rules, has %d entries", len(got), len(DefaultEgressAllow))
	}
}

// startEgressProxy serves a proxy with the given allowlist on a socket of its
// own. The test names resolve to the loopback, mixed.test to a public and a
// private address; public decides which addresses count as public (nil: the
// real rule).
func startEgressProxy(t *testing.T, allow []string, public func(net.IP) bool) string {
	t.Helper()
	p := newEgressProxy(parseEgressAllow(allow))
	p.log = io.Discard
	p.resolve = func(_ context.Context, host string) ([]net.IP, error) {
		switch host {
		case "allowed.test", "other.test":
			return []net.IP{net.IPv4(127, 0, 0, 1)}, nil
		case "mixed.test":
			return []net.IP{net.ParseIP("203.0.113.9"), net.ParseIP("10.0.0.8")}, nil
		}
		return nil, fmt.Errorf("no such host %s", host)
	}
	if public != nil {
		p.public = public
	}
	socket, err := serveEgressProxy(p)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(filepath.Dir(socket)) })
	return socket
}

func loopbackCountsAsPublic(ip net.IP) bool { return ip.IsLoopback() || webFetchPublic(ip) }

func startEgressEcho(t *testing.T) int {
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
			go func() { defer c.Close(); _, _ = io.Copy(c, c) }()
		}
	}()
	return l.Addr().(*net.TCPAddr).Port
}

// egressConnect sends CONNECT target over the socket and returns the status
// line and, after a 200, what one line sent through the tunnel came back as.
func egressConnect(t *testing.T, socket, target string) (status, echoed string) {
	t.Helper()
	c, err := net.Dial("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(10 * time.Second))
	fmt.Fprintf(c, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", target, target)
	r := bufio.NewReader(c)
	line, _ := r.ReadString('\n')
	status = strings.TrimSpace(line)
	if !strings.HasPrefix(status, "HTTP/1.1 200") {
		return status, ""
	}
	_, _ = r.ReadString('\n') // the blank line
	fmt.Fprint(c, "ping\n")
	back, _ := r.ReadString('\n')
	return status, strings.TrimSpace(back)
}

func egressClient(socket string) *http.Client {
	return &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{
		Proxy: http.ProxyURL(&url.URL{Scheme: "http", Host: "egress.invalid"}),
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", socket)
		},
		DisableKeepAlives: true,
	}}
}

func egressGet(t *testing.T, c *http.Client, target string) (int, string) {
	t.Helper()
	resp, err := c.Get(target)
	if err != nil {
		t.Fatalf("GET %s: %v", target, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body)
}

// What the proxy lets through: a CONNECT to an allowed host and port, which
// then carries bytes both ways; a plain request to one. What it refuses even
// so: a redirect to a host off the list or to the metadata address (the
// client's next request is checked again), another port of an allowed host,
// a host off the list.
func TestEgressProxyLetsThroughOnlyTheList(t *testing.T) {
	echo := startEgressEcho(t)
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/away":
			http.Redirect(w, r, "http://other.test:"+r.URL.Port()+"/ok", http.StatusFound)
		case "/meta":
			http.Redirect(w, r, "http://169.254.169.254/latest/meta-data/", http.StatusFound)
		default:
			fmt.Fprint(w, "ok")
		}
	}))
	defer site.Close()
	port := strconv.Itoa(site.Listener.Addr().(*net.TCPAddr).Port)
	socket := startEgressProxy(t, []string{"allowed.test:" + strconv.Itoa(echo), "allowed.test:" + port}, loopbackCountsAsPublic)

	if status, back := egressConnect(t, socket, "allowed.test:"+strconv.Itoa(echo)); !strings.HasPrefix(status, "HTTP/1.1 200") || back != "ping" {
		t.Errorf("CONNECT to an allowed host: %q, echoed %q", status, back)
	}
	client := egressClient(socket)
	if code, body := egressGet(t, client, "http://allowed.test:"+port+"/ok"); code != 200 || body != "ok" {
		t.Errorf("GET from an allowed host: %d %q", code, body)
	}
	for _, path := range []string{"/away", "/meta"} {
		if code, body := egressGet(t, client, "http://allowed.test:"+port+path); code != http.StatusForbidden || !strings.Contains(body, "not on this instance's allowlist") {
			t.Errorf("a redirect from %s: %d %q, want the next request refused", path, code, body)
		}
	}
	for _, target := range []string{"allowed.test:22", "elsewhere.test:443", "other.test:" + port} {
		if status, _ := egressConnect(t, socket, target); !strings.HasPrefix(status, "HTTP/1.1 403") || !strings.Contains(status, "not on the allowlist") {
			t.Errorf("CONNECT %s: %q", target, status)
		}
	}
}

// Addresses that are not public are refused whatever the list says: a name
// that resolves to the loopback, one with a private address among its
// answers, the metadata address and a private one written as numbers.
func TestEgressProxyNeverConnectsToANonPublicAddress(t *testing.T) {
	echo := strconv.Itoa(startEgressEcho(t))
	socket := startEgressProxy(t, []string{"allowed.test:" + echo, "mixed.test", "169.254.169.254", "10.1.2.3", "[::ffff:127.0.0.1]:" + echo, "127.0.0.1:" + echo}, nil)
	for _, target := range []string{"allowed.test:" + echo, "mixed.test:443", "169.254.169.254:80", "10.1.2.3:443",
		"[::ffff:127.0.0.1]:" + echo, "127.0.0.1:" + echo} {
		if status, _ := egressConnect(t, socket, target); !strings.HasPrefix(status, "HTTP/1.1 403") || !strings.Contains(status, "not a public address") {
			t.Errorf("CONNECT %s: %q", target, status)
		}
	}
	if code, body := egressGet(t, egressClient(socket), "http://169.254.169.254/latest/meta-data/"); code != http.StatusForbidden || !strings.Contains(body, "never connects") {
		t.Errorf("GET from the metadata address: %d %q", code, body)
	}
}

// The bridge, as the boundary starts it: the program itself with the socket
// in its environment, in front of the command. It listens where the proxy
// variables point, carries a connection to the proxy, keeps its own variable
// from the command and exits as the command did.
func TestEgressBridgeCarriesTheCommandToTheProxy(t *testing.T) {
	echo := startEgressEcho(t)
	socket := startEgressProxy(t, []string{"allowed.test:" + strconv.Itoa(echo)}, loopbackCountsAsPublic)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	free := l.Addr().(*net.TCPAddr).Port
	l.Close()
	script := fmt.Sprintf(`exec 3<>/dev/tcp/127.0.0.1/%d || exit 3
printf 'CONNECT allowed.test:%d HTTP/1.1\r\n\r\n' >&3
IFS= read -r status <&3; IFS= read -r blank <&3
printf 'ping\n' >&3; IFS= read -r back <&3
echo "status=${status%%$'\r'} back=$back bridge=${POGO_EGRESS_BRIDGE:-unset}"
exit 7`, free, echo)
	cmd := exec.Command(os.Args[0], "/bin/bash", "-c", script)
	cmd.Args[0] = egressInsideBridge // as the boundary starts it
	cmd.Env = append(os.Environ(), envEgressBridge+"="+socket, "HTTP_PROXY=http://127.0.0.1:"+strconv.Itoa(free))
	out, err := cmd.CombinedOutput()
	if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != 7 {
		t.Errorf("exit: %v, want the command's 7", err)
	}
	if want := "status=HTTP/1.1 200 Connection established back=ping bridge=unset"; !strings.Contains(string(out), want) {
		t.Errorf("output %q, want %q", out, want)
	}
}

// The socket travels to a subagent's process with the rest of the scope.
func TestEgressSocketTravelsWithTheScope(t *testing.T) {
	t.Setenv(EnvCommandScope, CommandScopeEnv(&CommandScope{Cwd: "/w", Egress: "/tmp/pogo-egress-1/proxy.sock"}))
	if got := CommandScopeFromEnvironment(); got == nil || got.Egress != "/tmp/pogo-egress-1/proxy.sock" || got.Network {
		t.Fatalf("scope from the environment: %+v", got)
	}
}

// connectThenTLS opens a tunnel to target and starts TLS in it naming
// serverName, and reports whether the handshake went through.
func connectThenTLS(t *testing.T, socket, target, serverName string) error {
	t.Helper()
	c, err := net.Dial("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(10 * time.Second))
	fmt.Fprintf(c, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", target, target)
	resp, err := http.ReadResponse(bufio.NewReader(c), &http.Request{Method: http.MethodConnect})
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("CONNECT %s: %v %v", target, err, resp)
	}
	return tls.Client(c, &tls.Config{ServerName: serverName, InsecureSkipVerify: true}).Handshake()
}

// A tunnel carries TLS only for the host it was opened for: a ClientHello
// that names another site (one the same CDN serves, say) is cut off.
func TestEgressTunnelCarriesTLSOnlyForTheHostItNamed(t *testing.T) {
	site := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "ok") }))
	defer site.Close()
	target := "allowed.test:" + strconv.Itoa(site.Listener.Addr().(*net.TCPAddr).Port)
	socket := startEgressProxy(t, []string{target}, loopbackCountsAsPublic)
	if err := connectThenTLS(t, socket, target, "allowed.test"); err != nil {
		t.Errorf("TLS for the host the tunnel named: %v", err)
	}
	if err := connectThenTLS(t, socket, target, "elsewhere.test"); err == nil {
		t.Error("TLS for another host went through the tunnel")
	}
}

// On the ports every entry allows (80, 443) a tunnel must start with TLS: in
// plain HTTP its Host header could name any site the server in front holds.
// On a port an entry names, what speaks there is the operator's choice.
func TestEgressTunnelOnTheCommonPortsMustBeTLS(t *testing.T) {
	p := newEgressProxy(nil)
	p.log = io.Discard
	plain := "GET / HTTP/1.1\r\nHost: elsewhere.test\r\n\r\n"
	if _, err := p.admitTunnel(strings.NewReader(plain), "allowed.test:443", "allowed.test", false); err == nil {
		t.Error("plain HTTP passed in a tunnel to port 443")
	}
	if seen, err := p.admitTunnel(strings.NewReader(plain), "allowed.test:2222", "allowed.test", true); err != nil || string(seen) != plain[:1] {
		t.Errorf("a tunnel to a port the entry names: %q, %v", seen, err)
	}
}

// Only the program bound into a boundary as the bridge is one: a server
// whose environment happens to carry the variable starts as itself.
func TestEgressBridgeOnlyAtItsOwnPath(t *testing.T) {
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	cmd.Env = append(os.Environ(), envEgressBridge+"=/nonexistent/egress.sock", "HTTP_PROXY=http://127.0.0.1:1")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("the program did not start as itself: %v\n%s", err, out)
	}
}
