package tools

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// The egress proxy (POGO_EGRESS_PROXY=1, off by default). A conversation's
// boundary then has no network of its own (--unshare-net): the only way out
// is a Unix socket bound into it, behind which this proxy, in the host
// process and outside every boundary, connects to the hosts on its allowlist
// and to nothing else. Inside, a small bridge (egress_bridge.go) listens on
// the loopback where the command's proxy variables point.
//
// What it decides, for every connection and every request, after every
// redirect (the client makes the next request through it again; the proxy
// never follows one itself):
//
//   - the host and port must be on the allowlist (DefaultEgressAllow and
//     POGO_EGRESS_ALLOW); and
//   - every address the name resolves to must be public (webFetchPublic: no
//     loopback, private, link-local and so no cloud metadata, carrier NAT,
//     multicast or reserved address, nor IPv6 spellings of them), and the
//     proxy connects only to an address it checked. No allowlist entry
//     overrides this.
//
// A host off the list is refused at once, with the reason, rather than held
// while a card asks: a client waiting on a held connection times out and
// retries before a person answers, each retry would be another card, and the
// way to ask for more already exists: a command that needs another host asks
// with escalate, which raises a card every time and, approved, runs that one
// command with the network directly.
const (
	EnvEgressProxy = "POGO_EGRESS_PROXY"
	EnvEgressAllow = "POGO_EGRESS_ALLOW"
	// envEgressBridge, inside a boundary, is the path of the proxy's socket:
	// set, the process is the bridge (egress_bridge.go).
	envEgressBridge = "POGO_EGRESS_BRIDGE"
	// Where the bridge listens inside the boundary, which has a network
	// namespace of its own, and where the socket and the bridge's program are
	// bound.
	egressBridgeAddr   = "127.0.0.1:3128"
	egressInsideSocket = "/run/pogo/egress.sock"
	egressInsideBridge = "/run/pogo/egress-bridge"
)

// DefaultEgressAllow is what the proxy lets through when the deployment adds
// nothing: package registries and code hosting, and the mirrors commonly used
// in place of them. Ports 80 and 443 only.
var DefaultEgressAllow = []string{
	"pypi.org", "files.pythonhosted.org",
	"registry.npmjs.org", "registry.yarnpkg.com",
	"proxy.golang.org", "sum.golang.org",
	"crates.io", "index.crates.io", "static.crates.io",
	"github.com", "codeload.github.com", "objects.githubusercontent.com", "raw.githubusercontent.com",
	"gitlab.com",
	"mirrors.aliyun.com", "mirrors.tuna.tsinghua.edu.cn", "pypi.tuna.tsinghua.edu.cn",
	"registry.npmmirror.com", "goproxy.cn",
}

// EgressProxyEnabled reports POGO_EGRESS_PROXY=1.
func EgressProxyEnabled() bool { return strings.TrimSpace(os.Getenv(EnvEgressProxy)) == "1" }

type egressRule struct {
	host   string
	suffix bool // the host's subdomains too
	port   int  // 0: 80 and 443
}

// parseEgressAllow reads allowlist entries: a host name ("pypi.org"), a host
// and its subdomains (".example.com" or "*.example.com"), either with a port
// ("git.example.com:8443"; without one, 80 and 443), or an address. Entries
// it cannot read are dropped.
func parseEgressAllow(entries []string) []egressRule {
	var rules []egressRule
	for _, entry := range entries {
		entry = strings.ToLower(strings.TrimSpace(entry))
		if entry == "" {
			continue
		}
		var rule egressRule
		if host, port, err := net.SplitHostPort(entry); err == nil {
			n, err := strconv.Atoi(port)
			if err != nil || n <= 0 || n > 65535 {
				continue
			}
			entry, rule.port = host, n
		}
		if rest, ok := strings.CutPrefix(entry, "*."); ok {
			entry, rule.suffix = rest, true
		} else if rest, ok := strings.CutPrefix(entry, "."); ok {
			entry, rule.suffix = rest, true
		}
		entry = strings.TrimSuffix(entry, ".")
		if entry == "" || strings.ContainsAny(entry, "/*@ \t") {
			continue
		}
		rule.host = entry
		rules = append(rules, rule)
	}
	return rules
}

func egressAllowFromEnv() []egressRule {
	entries := append([]string(nil), DefaultEgressAllow...)
	entries = append(entries, strings.FieldsFunc(os.Getenv(EnvEgressAllow), func(r rune) bool {
		return r == ',' || r == ';' || r == ' ' || r == '\n' || r == '\t'
	})...)
	return parseEgressAllow(entries)
}

func egressAllowed(rules []egressRule, host string, port int) bool {
	for _, rule := range rules {
		if rule.port == 0 && port != 80 && port != 443 || rule.port != 0 && rule.port != port {
			continue
		}
		if host == rule.host || rule.suffix && strings.HasSuffix(host, "."+rule.host) {
			return true
		}
	}
	return false
}

// egressPortNamed reports an entry that lets host through on port by naming
// that port: what speaks there is the operator's choice (admitTunnel).
func egressPortNamed(rules []egressRule, host string, port int) bool {
	for _, rule := range rules {
		if rule.port == port && (host == rule.host || rule.suffix && strings.HasSuffix(host, "."+rule.host)) {
			return true
		}
	}
	return false
}

// egressRefusal is a connection the proxy will not make, with why.
type egressRefusal struct {
	target, short, why string
}

func (e *egressRefusal) Error() string {
	return "pogo egress proxy refused " + e.target + ": " + e.why
}

type egressProxy struct {
	rules   []egressRule
	resolve func(ctx context.Context, host string) ([]net.IP, error)
	public  func(net.IP) bool
	forward *httputil.ReverseProxy
	logged  sync.Map
	log     io.Writer
}

func newEgressProxy(rules []egressRule) *egressProxy {
	p := &egressProxy{rules: rules, resolve: webFetchResolve, public: webFetchPublic, log: os.Stderr}
	p.forward = &httputil.ReverseProxy{
		// The request already names its target; nothing is added to it.
		Rewrite: func(*httputil.ProxyRequest) {},
		Transport: &http.Transport{
			Proxy:                 nil,
			DialContext:           func(ctx context.Context, _, addr string) (net.Conn, error) { return p.dial(ctx, addr) },
			DisableKeepAlives:     true,
			ResponseHeaderTimeout: 2 * time.Minute,
		},
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, err error) {
			var refused *egressRefusal
			if errors.As(err, &refused) {
				http.Error(w, refused.Error(), http.StatusForbidden)
				return
			}
			http.Error(w, "pogo egress proxy: "+err.Error(), http.StatusBadGateway)
		},
	}
	return p
}

func (p *egressProxy) refuse(target, short, why string) error {
	refusal := &egressRefusal{target: target, short: short, why: why}
	if _, said := p.logged.LoadOrStore(target+" "+short, true); !said && p.log != nil {
		fmt.Fprintf(p.log, "pogo: %s\n", refusal.Error())
	}
	return refusal
}

// dial connects to hostport if the proxy may: on the allowlist, and every
// address the name resolves to public. It connects only to an address it
// checked: the name is not resolved a second time.
func (p *egressProxy) dial(ctx context.Context, hostport string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(hostport)
	n, perr := strconv.Atoi(port)
	if err != nil || perr != nil || n <= 0 || n > 65535 {
		return nil, p.refuse(hostport, "not host:port", "the target is not host:port")
	}
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	if !egressAllowed(p.rules, host, n) {
		return nil, p.refuse(net.JoinHostPort(host, port), "not on the allowlist",
			"the host is not on this instance's allowlist (POGO_EGRESS_ALLOW); a command that needs it has to ask with escalate")
	}
	var ips []net.IP
	if ip := net.ParseIP(host); ip != nil {
		ips = []net.IP{ip}
	} else if ips, err = p.resolve(ctx, host); err != nil || len(ips) == 0 {
		return nil, fmt.Errorf("%s does not resolve: %v", host, err)
	}
	for _, ip := range ips {
		if !p.public(ip) {
			return nil, p.refuse(net.JoinHostPort(host, port), "not a public address",
				"it resolves to "+ip.String()+", and the proxy never connects to a loopback, private, link-local (cloud metadata) or reserved address")
		}
	}
	dialer := net.Dialer{Timeout: 15 * time.Second}
	var last error
	for _, ip := range ips {
		conn, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort(ip.String(), port))
		if err == nil {
			return conn, nil
		}
		last = err
	}
	return nil, last
}

func (p *egressProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodConnect {
		p.tunnel(w, r)
		return
	}
	if r.URL.Scheme != "http" || r.URL.Host == "" {
		http.Error(w, "pogo egress proxy: send an absolute http:// URL, or CONNECT for https", http.StatusBadRequest)
		return
	}
	p.forward.ServeHTTP(w, r)
}

// tunnel answers CONNECT. A refusal says why in the status line too, which
// is all most clients print ("Tunnel connection failed: 403 …").
func (p *egressProxy) tunnel(w http.ResponseWriter, r *http.Request) {
	hijacker, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "pogo egress proxy: cannot tunnel", http.StatusInternalServerError)
		return
	}
	client, buf, err := hijacker.Hijack()
	if err != nil {
		return
	}
	defer client.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	upstream, err := p.dial(ctx, r.URL.Host)
	cancel()
	if err != nil {
		status := "502 Bad Gateway"
		var refused *egressRefusal
		if errors.As(err, &refused) {
			status = "403 Forbidden by pogo egress proxy: " + strings.NewReplacer("\r", " ", "\n", " ").Replace(refused.target+" "+refused.short)
		}
		body := err.Error() + "\n"
		fmt.Fprintf(client, "HTTP/1.1 %s\r\nContent-Type: text/plain; charset=utf-8\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s", status, len(body), body)
		return
	}
	defer upstream.Close()
	if _, err := io.WriteString(client, "HTTP/1.1 200 Connection established\r\n\r\n"); err != nil {
		return
	}
	// What the tunnel starts with decides whether it carries anything; a
	// refusal now can only close it (the 200 is sent), and is logged.
	host, port, _ := net.SplitHostPort(r.URL.Host)
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	n, _ := strconv.Atoi(port)
	_ = client.SetReadDeadline(time.Now().Add(20 * time.Second))
	seen, err := p.admitTunnel(buf.Reader, r.URL.Host, host, egressPortNamed(p.rules, host, n))
	if err != nil {
		return
	}
	_ = client.SetReadDeadline(time.Time{})
	if _, err := upstream.Write(seen); err != nil {
		return
	}
	pipeConns(client, buf.Reader, upstream)
}

// admitTunnel looks at how a tunnel starts, before anything reaches the
// upstream, and returns what it read, for the upstream. TLS must name the
// host the tunnel was opened for: the server name travels in the clear, and
// a CDN in front of an allowed host routes by it, so another name could reach
// another site on the same addresses. What TLS carries inside (its Host
// header) stays unseen. Anything but TLS passes only on a port an entry
// names; on 80 and 443 a plain request's Host header could name any site
// behind the same address.
func (p *egressProxy) admitTunnel(client io.Reader, target, host string, explicit bool) ([]byte, error) {
	rec := &recordingReader{r: client}
	first := make([]byte, 1)
	if _, err := io.ReadFull(rec, first); err != nil {
		return nil, err
	}
	if first[0] != 0x16 { // not a TLS handshake record
		if explicit {
			return rec.seen, nil
		}
		return nil, p.refuse(target, "not TLS", "a tunnel to port 80 or 443 has to start with TLS for the host it named")
	}
	var name string
	read := false
	_ = tls.Server(helloConn{io.MultiReader(bytes.NewReader(first), rec)}, &tls.Config{
		GetConfigForClient: func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
			name, read = hello.ServerName, true
			return nil, errors.New("read")
		},
	}).Handshake()
	name = strings.TrimSuffix(strings.ToLower(name), ".")
	switch {
	case !read:
		return nil, p.refuse(target, "unreadable TLS", "the tunnel did not start with a TLS ClientHello the proxy could read")
	case name == host, name == "" && net.ParseIP(host) != nil:
		return rec.seen, nil
	}
	return nil, p.refuse(target, "another TLS server name", fmt.Sprintf("its TLS asks for %q, not the host the tunnel was opened for", name))
}

// recordingReader keeps what it has read, so that it can be passed on.
type recordingReader struct {
	r    io.Reader
	seen []byte
}

func (r *recordingReader) Read(b []byte) (int, error) {
	n, err := r.r.Read(b)
	r.seen = append(r.seen, b[:n]...)
	return n, err
}

// helloConn is what a TLS server reads a ClientHello from in admitTunnel.
// It writes nowhere: the alert the aborted handshake sends must not reach
// the client, whose handshake is with the upstream.
type helloConn struct{ io.Reader }

func (helloConn) Write(b []byte) (int, error)      { return len(b), nil }
func (helloConn) Close() error                     { return nil }
func (helloConn) LocalAddr() net.Addr              { return &net.UnixAddr{Net: "unix"} }
func (helloConn) RemoteAddr() net.Addr             { return &net.UnixAddr{Net: "unix"} }
func (helloConn) SetDeadline(time.Time) error      { return nil }
func (helloConn) SetReadDeadline(time.Time) error  { return nil }
func (helloConn) SetWriteDeadline(time.Time) error { return nil }

// pipeConns copies both ways until both ends are done, closing each side's
// writing half when its source ends. from is what reads a's side (a's
// connection, or a buffer in front of it).
func pipeConns(a net.Conn, from io.Reader, b net.Conn) {
	if from == nil {
		from = a
	}
	done := make(chan struct{}, 2)
	half := func(c net.Conn) {
		if w, ok := c.(interface{ CloseWrite() error }); ok {
			_ = w.CloseWrite()
		} else {
			_ = c.Close()
		}
	}
	go func() { _, _ = io.Copy(b, from); half(b); done <- struct{}{} }()
	go func() { _, _ = io.Copy(a, b); half(a); done <- struct{}{} }()
	<-done
	<-done
}

var egressServer struct {
	once sync.Once
	path string
	err  error
}

// EgressProxySocket starts this process's egress proxy, once, and returns
// the path of its socket on the host: in a directory of its own beside,
// never inside, what a boundary mounts as /tmp.
func EgressProxySocket() (string, error) {
	egressServer.once.Do(func() {
		path, err := serveEgressProxy(newEgressProxy(egressAllowFromEnv()))
		egressServer.path, egressServer.err = path, err
	})
	return egressServer.path, egressServer.err
}

func serveEgressProxy(p *egressProxy) (string, error) {
	dir, err := os.MkdirTemp("", "pogo-egress-")
	if err != nil {
		return "", err
	}
	socket := filepath.Join(dir, "proxy.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		_ = os.RemoveAll(dir)
		return "", err
	}
	if err := os.Chmod(socket, 0o600); err != nil {
		listener.Close()
		_ = os.RemoveAll(dir)
		return "", err
	}
	go func() {
		_ = (&http.Server{Handler: p, ReadHeaderTimeout: 30 * time.Second}).Serve(listener)
	}()
	return socket, nil
}

// egressEnvironment is what a command inside a boundary behind the proxy
// gets: the proxy variables every common client reads (both spellings), the
// loopback left direct, and the bridge's socket.
func egressEnvironment() []string {
	url := "http://" + egressBridgeAddr
	direct := "localhost,127.0.0.1,::1"
	return []string{
		envEgressBridge + "=" + egressInsideSocket,
		"HTTP_PROXY=" + url, "HTTPS_PROXY=" + url, "ALL_PROXY=" + url, "NO_PROXY=" + direct,
		"http_proxy=" + url, "https_proxy=" + url, "all_proxy=" + url, "no_proxy=" + direct,
	}
}
