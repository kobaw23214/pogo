package tools

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// PublicHTTP sends one request to a public address and follows nothing. It is
// web_fetch's way out (WebFetch.get), shared with what else the host sends to
// an address someone gave it — the notification webhook in web/ — so there is
// one answer to "may the host send this there" (parity list #2, 11-16).
//
// The name is resolved once and every address it has must be public
// (webFetchPublic). Directly, the dialler is given those addresses and never
// the name, so a name that answers differently the second time gets nowhere.
// Through a proxy the name goes to the proxy, unless PinProxy: then the
// request is addressed to the first checked address, with the name as the
// Host header and the TLS server name, so the proxy connects where this side
// checked. Redirects are not followed: the response comes back as it is.
type PublicHTTP struct {
	// AllowAddr lets tests reach a fixture on loopback; nil in production.
	AllowAddr func(ip net.IP, port int) bool
	// Resolve and Proxy stand in for the resolver and the proxy settings in
	// tests; nil uses the system's.
	Resolve func(ctx context.Context, host string) ([]net.IP, error)
	Proxy   func(*http.Request) (*url.URL, error)
	// PinProxy asks a proxy for the checked address instead of the name.
	PinProxy bool
	// Refusal ends the error for an address that is not public: what the
	// caller only does ("web_fetch only fetches public pages").
	Refusal string
}

// NotPublicError is a request refused before it was made: the name resolves
// to an address that is not public.
type NotPublicError struct {
	Host    string
	IP      net.IP
	Refusal string
}

func (e *NotPublicError) Error() string {
	msg := fmt.Sprintf("%s resolves to %s, which is not a public address", e.Host, e.IP)
	if e.Refusal != "" {
		msg += "; " + e.Refusal
	}
	return msg
}

func (p PublicHTTP) allowed(ip net.IP, port int) bool {
	if p.AllowAddr != nil && p.AllowAddr(ip, port) {
		return true
	}
	return webFetchPublic(ip)
}

// Do makes the request. The caller sets the method, the body and the headers;
// the address is req.URL's. The error never carries the whole address: a
// url.Error, which would print it (with its query, where a webhook's token
// is), is unwrapped to its cause.
func (p PublicHTTP) Do(ctx context.Context, req *http.Request) (*http.Response, error) {
	u := req.URL
	host, port := u.Hostname(), webFetchPort(u)
	resolve := p.Resolve
	if resolve == nil {
		resolve = webFetchResolve
	}
	ips, err := resolve(ctx, host)
	if err != nil {
		return nil, fmt.Errorf("resolving %s: %w", host, err)
	}
	if len(ips) == 0 {
		return nil, fmt.Errorf("resolving %s: no address", host)
	}
	for _, ip := range ips {
		if !p.allowed(ip, port) {
			return nil, &NotPublicError{Host: host, IP: ip, Refusal: p.Refusal}
		}
	}
	proxy := p.Proxy
	if proxy == nil {
		proxy = http.ProxyFromEnvironment
	}
	// Asked with the name, so that NO_PROXY is matched against it.
	via, err := proxy(req)
	if err != nil {
		return nil, fmt.Errorf("the proxy setting: %w", err)
	}
	dialer := &net.Dialer{Timeout: 10 * time.Second}
	transport := &http.Transport{
		// One request, one connection: nothing is left open behind a result.
		DisableKeepAlives:      true,
		TLSHandshakeTimeout:    10 * time.Second,
		ResponseHeaderTimeout:  15 * time.Second,
		MaxResponseHeaderBytes: 64 << 10,
	}
	if via == nil {
		transport.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
			var last error
			for _, ip := range ips {
				conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), strconv.Itoa(port)))
				if err == nil {
					return conn, nil
				}
				last = err
			}
			return nil, last
		}
	} else {
		transport.Proxy = http.ProxyURL(via)
		transport.DialContext = dialer.DialContext
		if p.PinProxy {
			pinned := *u
			pinned.Host = net.JoinHostPort(ips[0].String(), strconv.Itoa(port))
			if u.Scheme == "http" {
				// The request line a proxy reads is built from the Host
				// header unless the address is given whole (the query is
				// added to it when the line is written).
				path := u.EscapedPath()
				if path == "" {
					path = "/"
				}
				pinned.Opaque = "http://" + pinned.Host + path
			}
			req.URL, req.Host = &pinned, u.Host
			transport.TLSClientConfig = &tls.Config{ServerName: host}
		}
	}
	client := &http.Client{
		Transport:     transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	resp, err := client.Do(req)
	if err != nil {
		transport.CloseIdleConnections()
		// The caller names the address; the client's own wording of it is
		// the pinned form when there is one, and the whole address when not.
		var failed *url.Error
		if errors.As(err, &failed) {
			err = failed.Err
		}
		return nil, err
	}
	return resp, nil
}
