package web

// The login lockout (auth.go) counts failures per client address. Behind a
// reverse proxy every connection comes from the proxy, so without more every
// client shares one count: five failures from anyone lock everyone out for
// the lockout's length. ServerOptions.TrustedProxies (POGO_TRUSTED_PROXIES)
// names the proxies whose X-Forwarded-For is believed. Only when the
// connection comes from one of them is the header read, and then the client
// is the rightmost address in it that is not one of them: whatever the client
// wrote into the header itself sits to the left of what the proxy appended,
// and is not taken. Empty, the default, keeps the connection's own address.

import (
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"strings"
)

// ParseTrustedProxies reads the trusted-proxy setting: addresses and address
// ranges (CIDR), separated by commas or spaces. A bare address is a range of
// one. Anything else is an error: a typo here must stop the server rather
// than leave every client behind the proxy sharing one count.
func ParseTrustedProxies(s string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	for _, field := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' || r == '\n' }) {
		if strings.Contains(field, "/") {
			p, err := netip.ParsePrefix(field)
			if err != nil {
				return nil, fmt.Errorf("trusted proxy %q: %w", field, err)
			}
			out = append(out, p.Masked())
			continue
		}
		a, err := netip.ParseAddr(field)
		if err != nil {
			return nil, fmt.Errorf("trusted proxy %q: want an address or a CIDR range", field)
		}
		a = a.WithZone("").Unmap()
		out = append(out, netip.PrefixFrom(a, a.BitLen()))
	}
	return out, nil
}

func (s *Server) trustedProxy(a netip.Addr) bool {
	a = a.WithZone("").Unmap()
	for _, p := range s.opts.TrustedProxies {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

// forwardedAddr reads one X-Forwarded-For entry: an address, with or without
// a port.
func forwardedAddr(entry string) (netip.Addr, bool) {
	entry = strings.TrimSpace(entry)
	if a, err := netip.ParseAddr(entry); err == nil {
		return a.WithZone("").Unmap(), true
	}
	if ap, err := netip.ParseAddrPort(entry); err == nil {
		return ap.Addr().WithZone("").Unmap(), true
	}
	return netip.Addr{}, false
}

// clientIP is the address the login lockout counts: the connection's own,
// or behind a trusted proxy the client that proxy saw.
func (s *Server) clientIP(r *http.Request) string {
	peer := r.RemoteAddr
	if host, _, err := net.SplitHostPort(peer); err == nil {
		peer = host
	}
	if len(s.opts.TrustedProxies) == 0 {
		return peer
	}
	if a, err := netip.ParseAddr(peer); err != nil || !s.trustedProxy(a) {
		return peer
	}
	var hops []string
	for _, line := range r.Header.Values("X-Forwarded-For") {
		hops = append(hops, strings.Split(line, ",")...)
	}
	for i := len(hops) - 1; i >= 0; i-- {
		a, ok := forwardedAddr(hops[i])
		if !ok {
			// Not an address: the header cannot be read past here, and the
			// proxy's own address is the one count that is certain.
			return peer
		}
		if !s.trustedProxy(a) || i == 0 {
			return a.String()
		}
	}
	return peer
}
