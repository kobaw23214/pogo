package webegress

import (
	"net/netip"
	"slices"
)

// Place is where an address is, as far as reaching it from a service goes.
// The table is the dependency proxy's (internal/webdeps/upstream.go, placeOf);
// a test there holds the two to the same answers.
type Place int

const (
	// PlaceNowhere is never reached, whatever a list says: this machine,
	// link-local addresses (and with them the clouds' metadata), multicast,
	// reserved and documentation ranges.
	PlaceNowhere Place = iota
	// PlaceInside is on a local network: under a list, reached only by an
	// address entry that names it; under ModeOpen, as a public address is.
	PlaceInside
	PlacePublic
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

// PlaceOf says where an address is.
func PlaceOf(a netip.Addr) Place {
	a = a.Unmap().WithZone("")
	if !a.IsValid() {
		return PlaceNowhere
	}
	contains := func(n netip.Prefix) bool { return n.Contains(a) }
	if slices.ContainsFunc(nowhereNetworks, contains) {
		return PlaceNowhere
	}
	if a.Is6() {
		// These carry an IPv4 address, which is the one that is meant.
		bytes := a.As16()
		if nat64.Contains(a) {
			return PlaceOf(netip.AddrFrom4([4]byte(bytes[12:16])))
		}
		if sixTo.Contains(a) {
			return PlaceOf(netip.AddrFrom4([4]byte(bytes[2:6])))
		}
	}
	if slices.ContainsFunc(insideNetworks, contains) {
		return PlaceInside
	}
	return PlacePublic
}

// nowhereWhole reports a range that lies wholly where nothing is reached.
func nowhereWhole(p netip.Prefix) bool {
	return slices.ContainsFunc(nowhereNetworks, func(n netip.Prefix) bool { return n.Bits() <= p.Bits() && n.Contains(p.Addr()) })
}
