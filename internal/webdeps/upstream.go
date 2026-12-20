package webdeps

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	api "github.com/yosukeno/pogo/webdeps"
)

const (
	maxRedirects = 5
	userAgent    = "pogo-web-deps"
)

// An upstream is where the things of one kind come from, as an administrator
// set it. It does not change: other settings are another upstream.
type upstream struct {
	kind    api.Kind
	base    *url.URL        // has no user, query, fragment or slash at its end
	sums    *url.URL        // of Go's checksum database, or nil
	hosts   map[string]bool // that requests go to, as host:port
	private bool
	account string // for the Authorization header, and only for base's scheme, host and port
	origin  string // base and sums, as the cache remembers where things are from
	client  *http.Transport
	limits  limits
	outage  atomic.Pointer[outage]
}

// An outage is that there has been no connection, or no answer. For a while
// nobody waits for one again: a tool asks for hundreds of things, and most of
// them may be in the cache.
type outage struct {
	until time.Time
	fail  *failure
}

func (p *Proxy) newUpstream(kind api.Kind, s savedRepository) (*upstream, error) {
	base, err := url.Parse(s.URL)
	if err != nil {
		return nil, errors.New("the saved address cannot be read")
	}
	up := &upstream{kind: kind, base: base, private: s.AllowPrivate, origin: strings.TrimSpace(s.URL + " " + s.SumDB), hosts: map[string]bool{}, limits: p.limits}
	up.hosts[hostPort(base)] = true
	if s.SumDB != "" {
		if up.sums, err = url.Parse(s.SumDB); err != nil {
			return nil, errors.New("the saved address of the checksum database cannot be read")
		}
		up.hosts[hostPort(up.sums)] = true
	}
	for _, host := range s.FileHosts {
		if _, _, err := net.SplitHostPort(host); err == nil {
			up.hosts[host] = true
			continue
		}
		up.hosts[net.JoinHostPort(host, "443")] = true
		if up.private {
			up.hosts[net.JoinHostPort(host, "80")] = true
		}
	}
	if s.Account != nil && s.Account.Origin == originOf(base) {
		up.account = s.Account.header()
	}
	dial := dialer{private: up.private, forbidden: p.opts.Forbidden, resolve: p.opts.resolve, reach: p.opts.reach, timeout: p.limits.connect}
	up.client = &http.Transport{
		// No proxy from the environment: what it connects to would be the
		// proxy's business and not this one's.
		Proxy:                  nil,
		DialContext:            dial.dial,
		TLSClientConfig:        &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: p.opts.Roots},
		TLSHandshakeTimeout:    p.limits.connect,
		ResponseHeaderTimeout:  p.limits.answer,
		MaxResponseHeaderBytes: 256 << 10,
		MaxIdleConnsPerHost:    16,
		MaxConnsPerHost:        maxFetches, // so that none waits for another to end
		IdleConnTimeout:        90 * time.Second,
		ForceAttemptHTTP2:      true,
	}
	return up, nil
}

// hostPort is where an address connects to.
func hostPort(u *url.URL) string {
	port := u.Port()
	if port == "" {
		port = "443"
		if u.Scheme == "http" {
			port = "80"
		}
	}
	return net.JoinHostPort(strings.ToLower(u.Hostname()), port)
}

// originOf is what an account is for.
func originOf(u *url.URL) string { return u.Scheme + "://" + hostPort(u) }

// hostName is a host as an administrator writes it.
func hostName(u *url.URL) string {
	if u.Port() == "" || u.Scheme == "https" && u.Port() == "443" || u.Scheme == "http" && u.Port() == "80" {
		return strings.ToLower(u.Hostname())
	}
	return strings.ToLower(u.Host)
}

// permit says whether a request may go there. It is asked before each one, also
// those that a redirect or a repository's index leads to.
func (up *upstream) permit(u *url.URL) *failure {
	name := title(up.kind)
	if u.Scheme != "https" && u.Scheme != "http" || u.Hostname() == "" {
		f := refused(api.ProblemBadAnswer, "the %s repository leads to something that is not a web address", name)
		f.host = hostName(up.base)
		return f
	}
	if !up.hosts[hostPort(u)] || u.User != nil || u.Scheme == "http" && !up.private {
		f := refused(api.ProblemFileHost, "the %s repository keeps this at a place that is not allowed in its settings", name)
		f.host = hostName(u)
		switch {
		case u.Scheme == "http" && !up.private:
			f.detail = "it leads to plain http, which is only for repositories that may be on the internal network"
		case u.User != nil:
			f.detail = "it leads to an address with an account in it"
		default:
			f.lacks = f.host
			f.detail = "it keeps files on " + f.host + ", which is not among its file hosts"
		}
		return f
	}
	return nil
}

// get makes one request and follows where it leads to, within the settings.
// What it sends is its own: the caller's header is that of this package.
func (up *upstream) get(ctx context.Context, method string, target *url.URL, header http.Header) (*http.Response, *failure) {
	for range maxRedirects + 1 {
		if f := up.permit(target); f != nil {
			return nil, f
		}
		req, err := http.NewRequestWithContext(ctx, method, target.String(), nil)
		if err != nil {
			return nil, up.badAnswer(target, "it leads to an address that cannot be asked")
		}
		if header != nil {
			req.Header = header.Clone()
		}
		req.Header.Set("User-Agent", userAgent)
		if up.account != "" && originOf(target) == originOf(up.base) {
			req.Header.Set("Authorization", up.account)
		}
		// Not through a Client, which would keep cookies and follow redirects
		// in its own way.
		res, err := up.client.RoundTrip(req)
		if err != nil {
			return nil, up.explain(ctx, err, hostName(target))
		}
		switch res.StatusCode {
		case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther, http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
		default:
			return res, nil
		}
		location := res.Header.Get("Location")
		_, _ = io.CopyN(io.Discard, res.Body, 8<<10)
		res.Body.Close()
		next, err := target.Parse(location)
		if location == "" || err != nil {
			return nil, up.badAnswer(target, "it redirects to nowhere")
		}
		target = next
	}
	return nil, up.badAnswer(target, "it redirects without an end")
}

func (up *upstream) badAnswer(u *url.URL, detail string) *failure {
	f := &failure{
		status: http.StatusBadGateway, code: api.ProblemBadAnswer, host: hostName(u), detail: detail,
		text: "the " + title(up.kind) + " repository does not answer as one does",
	}
	return f
}

// explain says what a request that got no answer means. The error's own text
// stays here, but for what is safe of it.
func (up *upstream) explain(ctx context.Context, err error, host string) *failure {
	name := title(up.kind)
	f := &failure{status: http.StatusBadGateway, code: api.ProblemUnreachable, host: host}
	f.text = "the " + name + " repository cannot be reached"
	if cause := context.Cause(ctx); errors.Is(cause, errStalled) {
		err = cause
	}
	var op *net.OpError
	f.unconnected = errors.As(err, &op) && op.Op == "dial" || strings.Contains(err.Error(), "TLS handshake timeout")
	var (
		address  *addressError
		dns      *net.DNSError
		timeout  net.Error
		record   tls.RecordHeaderError
		verify   *tls.CertificateVerificationError
		unknown  x509.UnknownAuthorityError
		invalid  x509.CertificateInvalidError
		hostname x509.HostnameError
	)
	switch {
	case errors.As(err, &address):
		f = refused(api.ProblemAddress, "the %s repository is at an address that is not allowed", name)
		f.host, f.detail = host, address.Error()
	case errors.As(err, &dns):
		f.code, f.detail, f.unconnected = api.ProblemDNS, "its name cannot be resolved", true
		if dns.IsNotFound {
			f.status, f.detail = http.StatusFailedDependency, "its name is unknown"
		}
	case errors.As(err, &verify), errors.As(err, &unknown), errors.As(err, &invalid), errors.As(err, &hostname), errors.As(err, &record):
		f = refused(api.ProblemTLS, "the %s repository has no certificate that is trusted here", name)
		f.host = host
	case errors.Is(err, errStalled), errors.As(err, &timeout) && timeout.Timeout():
		f.status, f.code = http.StatusGatewayTimeout, api.ProblemTimeout
		f.text = "the " + name + " repository did not answer in time"
	case errors.Is(err, context.Canceled):
		f.status, f.code = http.StatusServiceUnavailable, ""
		f.text = "this is not being asked for any more"
	}
	return f
}

var errStalled = errors.New("the answer has stopped coming")

// judge says what an answer means that is not what was asked for.
func (up *upstream) judge(res *http.Response) *failure {
	name, code := title(up.kind), res.StatusCode
	f := &failure{status: http.StatusFailedDependency, code: api.ProblemError, detail: fmt.Sprintf("it answered %d", code)}
	f.text = fmt.Sprintf("the %s repository refused this (%d)", name, code)
	switch {
	case code == http.StatusNotFound || code == http.StatusGone:
		f = notFound("the " + name + " repository has no such thing")
	case code == http.StatusUnauthorized || code == http.StatusForbidden || code == http.StatusProxyAuthRequired:
		f.code = api.ProblemUnauthorized
		f.text = fmt.Sprintf("the %s repository does not give this out to this installation (%d)", name, code)
		f.detail += ": the account is wrong, or it needs one"
	case code == http.StatusTooManyRequests:
		f.status, f.code = code, api.ProblemBusy
		f.text = "the " + name + " repository wants to be asked less often"
		if seconds, err := strconv.Atoi(res.Header.Get("Retry-After")); err == nil && seconds > 0 && seconds <= 3600 {
			f.again = seconds
		}
	case code >= 500:
		f.status = http.StatusBadGateway
		f.text = fmt.Sprintf("the %s repository failed (%d)", name, code)
	case code < 400:
		f = up.badAnswer(res.Request.URL, fmt.Sprintf("it answered %d, which it was not asked for", code))
	}
	f.host, f.got = hostName(res.Request.URL), code
	return f
}

// An answer is a repository's, on its way. Closing it ends the request.
type answer struct {
	*http.Response
	up      *upstream
	ctx     context.Context
	stop    context.CancelCauseFunc
	stalled *time.Timer
	release func()
}

// Read waits for more as long as there is some from time to time.
func (a *answer) Read(data []byte) (int, error) {
	n, err := a.Body.Read(data)
	if n > 0 {
		a.stalled.Reset(a.up.limits.stall)
	}
	return n, err
}

func (a *answer) close() {
	a.stalled.Stop()
	a.Body.Close()
	a.stop(nil)
	a.release()
}

// ask gets an answer that says yes, or that nothing has changed. It tries twice
// if that may help.
func (p *Proxy) ask(ctx context.Context, up *upstream, target *url.URL, header http.Header, patience time.Duration) (*answer, *failure) {
	if o := up.outage.Load(); o != nil && time.Now().Before(o.until) {
		return nil, o.fail
	}
	select {
	case p.slots <- struct{}{}:
	case <-ctx.Done():
		return nil, up.explain(ctx, ctx.Err(), hostName(target))
	}
	release := func() { <-p.slots }
	conditional := header.Get("If-None-Match") != "" || header.Get("If-Modified-Since") != ""
	for again := false; ; again = true {
		a := &answer{up: up, release: release}
		a.ctx, a.stop = context.WithCancelCause(ctx)
		a.stalled = time.AfterFunc(patience, func() { a.stop(errStalled) })
		var f *failure
		if a.Response, f = up.get(a.ctx, http.MethodGet, target, header); f == nil {
			up.outage.Store(nil)
			if a.StatusCode == http.StatusOK || a.StatusCode == http.StatusNotModified && conditional {
				a.stalled.Reset(up.limits.stall)
				return a, nil
			}
			f = up.judge(a.Response)
			_, _ = io.CopyN(io.Discard, a.Body, 8<<10) // the connection can be used again
			a.Body.Close()
		}
		a.stalled.Stop()
		a.stop(nil)
		if f.unconnected && again || f.code == api.ProblemTimeout && (f.unconnected || patience < up.limits.answer) {
			up.outage.Store(&outage{until: time.Now().Add(up.limits.outage), fail: f})
		}
		if again || f.status != http.StatusBadGateway || f.code == api.ProblemBadAnswer {
			release()
			return nil, f
		}
		select {
		case <-time.After(up.limits.retry):
		case <-ctx.Done():
			release()
			return nil, f
		}
	}
}

// A dialer connects to addresses that it has looked at itself, so that a name
// cannot mean one thing to the check and another to the connection.
type dialer struct {
	private   bool
	forbidden []netip.Prefix
	resolve   func(ctx context.Context, host string) ([]netip.Addr, error)
	reach     func(netip.Addr) bool
	timeout   time.Duration
}

type addressError struct{ text string }

func (e *addressError) Error() string { return e.text }

func (d dialer) dial(ctx context.Context, _, address string) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, d.timeout)
	defer cancel()
	host, portText, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	port, err := strconv.ParseUint(portText, 10, 16)
	if err != nil {
		return nil, err
	}
	var addresses []netip.Addr
	if literal, err := netip.ParseAddr(host); err == nil {
		addresses = []netip.Addr{literal}
	} else if d.resolve != nil {
		addresses, err = d.resolve(ctx, host)
		if err != nil {
			return nil, err
		}
	} else {
		addresses, err = net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		if err != nil {
			return nil, err
		}
	}
	if len(addresses) == 0 {
		return nil, &net.DNSError{Err: "no address", Name: host, IsNotFound: true}
	}
	// All of them: one that is not allowed among others that are is no accident.
	for i, a := range addresses {
		addresses[i] = a.Unmap().WithZone("")
		if reason := d.refuse(addresses[i]); reason != "" {
			return nil, &addressError{reason}
		}
	}
	slices.SortStableFunc(addresses, func(a, b netip.Addr) int { return a.BitLen() - b.BitLen() })
	each := max(d.timeout/time.Duration(len(addresses)), d.timeout/3)
	var last error
	for _, a := range addresses {
		attempt, stop := context.WithTimeout(ctx, each)
		conn, err := (&net.Dialer{}).DialContext(attempt, "tcp", netip.AddrPortFrom(a, uint16(port)).String())
		stop()
		if err == nil {
			return conn, nil
		}
		if last = err; ctx.Err() != nil {
			break
		}
	}
	return nil, last
}

// refuse says why not to connect to an address, or nothing.
func (d dialer) refuse(a netip.Addr) string {
	if d.reach != nil && d.reach(a) {
		return ""
	}
	for _, network := range d.forbidden {
		if network.Contains(a) {
			return "it is in a network that this installation itself is on"
		}
	}
	switch placeOf(a) {
	case placeNowhere:
		return "its address is this machine's, or one that no repository has"
	case placeInside:
		if !d.private {
			return "its address is on the internal network, which its settings do not allow"
		}
	}
	if own, err := net.InterfaceAddrs(); err == nil {
		for _, address := range own {
			if prefix, err := netip.ParsePrefix(address.String()); err == nil && prefix.Addr().Unmap() == a {
				return "its address is this proxy's"
			}
		}
	}
	return ""
}

type place int

const (
	placeNowhere place = iota // no repository is there
	placeInside               // on the internal network
	placePublic
)

var (
	insideNetworks = prefixes(
		"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "fc00::/7",
		"100.64.0.0/10", // carriers', and some clouds' inside
		"198.18.0.0/15", // what resolvers of some VPNs answer
	)
	nowhereNetworks = prefixes(
		"0.0.0.0/8", "127.0.0.0/8", "169.254.0.0/16", "192.0.0.0/24", "192.0.2.0/24", "198.51.100.0/24", "203.0.113.0/24", "224.0.0.0/4", "240.0.0.0/4",
		"::/96", "64:ff9b:1::/48", "100::/64", "2001::/32", "2001:db8::/32", "fe80::/10", "fec0::/10", "ff00::/8",
		// Where clouds keep what a machine is told about itself, if it is not
		// link-local anyway: Alibaba, Azure, AWS, Google.
		"100.100.100.200/32", "168.63.129.16/32", "fd00:ec2::254/128", "fd20:ce::254/128",
	)
	nat64 = netip.MustParsePrefix("64:ff9b::/96")
	sixTo = netip.MustParsePrefix("2002::/16")
)

func prefixes(list ...string) []netip.Prefix {
	out := make([]netip.Prefix, len(list))
	for i, text := range list {
		out[i] = netip.MustParsePrefix(text)
	}
	return out
}

func placeOf(a netip.Addr) place {
	a = a.Unmap().WithZone("")
	if !a.IsValid() {
		return placeNowhere
	}
	contains := func(n netip.Prefix) bool { return n.Contains(a) }
	if slices.ContainsFunc(nowhereNetworks, contains) {
		return placeNowhere
	}
	if a.Is6() {
		// These carry an IPv4 address, which is the one that is meant.
		bytes := a.As16()
		if nat64.Contains(a) {
			return placeOf(netip.AddrFrom4([4]byte(bytes[12:16])))
		}
		if sixTo.Contains(a) {
			return placeOf(netip.AddrFrom4([4]byte(bytes[2:6])))
		}
	}
	if slices.ContainsFunc(insideNetworks, contains) {
		return placeInside
	}
	return placePublic
}
