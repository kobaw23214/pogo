package webegress

import (
	"errors"
	"fmt"
	"net/netip"
	"os"
	"slices"
	"strings"

	api "github.com/yosukeno/pogo/webegress"
)

// fence is what no service reaches, whatever its policy says, but for the
// ports of this machine that a policy names (host).
type fence struct {
	// pool has every service's networks, and the gateway on them.
	pool netip.Prefix
	// forbid is the installation's networks and the host's addresses, each of
	// those a /32.
	forbid []netip.Prefix
	// own is the networks of the gateway's own interfaces: its way out among
	// them, at whose other end the host is.
	own []netip.Prefix
	// hosts are what Docker Desktop's names for the host meant.
	hosts []netip.Addr
}

// never reports an address that no service reaches, but on a port of this
// machine that its policy names (host).
func (f fence) never(a netip.Addr) bool {
	a = a.Unmap().WithZone("")
	if !a.Is4() || api.PlaceOf(a) == api.PlaceNowhere || f.pool.Contains(a) || slices.Contains(f.hosts, a) {
		return true
	}
	in := func(n netip.Prefix) bool { return n.Contains(a) }
	return slices.ContainsFunc(f.forbid, in) || slices.ContainsFunc(f.own, in)
}

// host reports one of this machine's own addresses (a /32 of forbid) that
// nothing else of the fence holds: not on a network of the installation (a
// wider network of forbid), not one of Docker Desktop's names for the host,
// not on the gateway's own networks or in the pool, and not where nothing is
// reached. A policy may name its ports (webegress/host.go); every other
// address of never stays out of reach.
func (f fence) host(a netip.Addr) bool {
	a = a.Unmap().WithZone("")
	in := func(n netip.Prefix) bool { return n.Contains(a) }
	if !a.Is4() || api.PlaceOf(a) == api.PlaceNowhere || f.pool.Contains(a) || slices.Contains(f.hosts, a) || slices.ContainsFunc(f.own, in) {
		return false
	}
	single := false
	for _, n := range f.forbid {
		if !n.Contains(a) {
			continue
		}
		if n.Bits() != 32 {
			return false
		}
		single = true
	}
	return single
}

// verdict is what becomes of a connection.
type verdict struct {
	allowed bool
	reason  string // why not
	// name is the one whose answer let it through.
	name string
	// mustSay: allowed for name only, so that TLS must be for a name that is
	// allowed on the port (§3.1, 5).
	mustSay bool
}

// decide judges a connection to an address and port, in the order of
// docs/design/web-services-egress.md §3.1. names are those that the gateway
// answered with the address for this service, and still lets it connect for.
func decide(p api.Policy, f fence, names []string, to netip.AddrPort) verdict {
	a, port := to.Addr().Unmap(), to.Port()
	switch {
	case f.host(a):
		// This machine, at its own address: a port the policy names, and never
		// one of the platform's (the user's request of 2026-12-12). By its
		// address only: no answer ever gives one, so there is no name to say.
		switch {
		case api.IsPlatformPort(port):
			return verdict{reason: api.ReasonPlatformPort}
		case p.HostPortAllows(port):
			return verdict{allowed: true}
		}
		return verdict{reason: api.ReasonHostPort}
	case f.never(a):
		return verdict{reason: api.ReasonNowhere}
	case p.AddrAllows(a, port):
		return verdict{allowed: true}
	case p.Mode == api.ModeOpen:
		// Anywhere the fence leaves: the internet, and local networks too
		// (the user's decision of 2026-12-12).
		return verdict{allowed: true}
	case api.PlaceOf(a) == api.PlaceInside:
		// Under a list, a name never leads inside: a name's answer could
		// otherwise be made to point at what is next to the host.
		return verdict{reason: api.ReasonInside}
	}
	for _, name := range names {
		if p.NameAllowsPort(name, port) {
			return verdict{allowed: true, name: name, mustSay: true}
		}
	}
	return verdict{reason: api.ReasonNotListed}
}

// mayGive reports an address that a service may be given in an answer: not
// one it never reaches; and under a list, inside only where an address entry
// names it.
func mayGive(p api.Policy, f fence, a netip.Addr) bool {
	a = a.Unmap()
	if f.never(a) {
		return false
	}
	return p.Mode == api.ModeOpen || api.PlaceOf(a) != api.PlaceInside || p.AddrListed(a)
}

// privateRanges are where a website pool may be, as the runner has them.
var privateRanges = []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8"), netip.MustParsePrefix("172.16.0.0/12"), netip.MustParsePrefix("192.168.0.0/16")}

// CheckPool says what is wrong with a website pool: the runner's rule, a
// private IPv4 range of /29 or larger, in its usual form.
func CheckPool(p netip.Prefix) error {
	if p.IsValid() && p.Addr().Is4() && p.Masked() == p && p.Bits() <= 29 {
		for _, private := range privateRanges {
			if p.Bits() >= private.Bits() && private.Contains(p.Addr()) {
				return nil
			}
		}
	}
	return errors.New("the website pool must be a private IPv4 range of /29 or larger, such as 10.213.0.0/16")
}

// ParsePool reads -website-pool.
func ParsePool(text string) (netip.Prefix, error) {
	p, err := netip.ParsePrefix(text)
	if err != nil || p.String() != text {
		return netip.Prefix{}, CheckPool(netip.Prefix{})
	}
	return p, CheckPool(p)
}

// ParseNetworks reads -forbid: networks in their usual form, separated by
// commas. An empty item is skipped, so that a list may end in a comma.
func ParseNetworks(list string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	for _, text := range strings.Split(list, ",") {
		if text = strings.TrimSpace(text); text == "" {
			continue
		}
		network, err := netip.ParsePrefix(text)
		if err != nil || network.Masked() != network || network.String() != text {
			return nil, fmt.Errorf("%q is not a network in its usual form, such as 172.18.0.0/16 or 192.168.1.20/32", text)
		}
		out = append(out, network)
	}
	return out, nil
}

// ParseServer reads -dns: an address and port, or an address on port 53.
func ParseServer(text string) (netip.AddrPort, error) {
	if ap, err := netip.ParseAddrPort(text); err == nil && ap.Port() != 0 {
		return netip.AddrPortFrom(ap.Addr().Unmap(), ap.Port()), nil
	}
	if a, err := netip.ParseAddr(text); err == nil {
		return netip.AddrPortFrom(a.Unmap(), 53), nil
	}
	return netip.AddrPort{}, fmt.Errorf("%q is not an address and port of a DNS server", text)
}

// ResolvConfServer is the first nameserver of a resolv.conf, on port 53: in a
// container, Docker's, which asks the host's.
func ResolvConfServer(path string) (netip.AddrPort, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return netip.AddrPort{}, err
	}
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 && fields[0] == "nameserver" {
			if a, err := netip.ParseAddr(fields[1]); err == nil {
				return netip.AddrPortFrom(a.Unmap(), 53), nil
			}
		}
	}
	return netip.AddrPort{}, fmt.Errorf("%s names no DNS server", path)
}
