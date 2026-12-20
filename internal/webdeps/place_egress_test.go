package webdeps

import (
	"math/rand/v2"
	"net/netip"
	"testing"

	"github.com/yosukeno/pogo/webegress"
)

// The egress gateway keeps its own copy of where an address is
// (webegress.PlaceOf), so that the proxy is not rebuilt for it. The two must
// not drift apart: what one never reaches, the other must not either.
func TestPlaceOfIsTheEgressGatewaysToo(t *testing.T) {
	want := map[place]webegress.Place{placeNowhere: webegress.PlaceNowhere, placeInside: webegress.PlaceInside, placePublic: webegress.PlacePublic}
	probe := func(a netip.Addr) {
		t.Helper()
		if got := webegress.PlaceOf(a); got != want[placeOf(a)] {
			t.Fatalf("%s: the proxy says %v, the egress gateway %v", a, placeOf(a), got)
		}
	}
	for _, list := range [][]netip.Prefix{insideNetworks, nowhereNetworks} {
		for _, n := range list {
			probe(n.Addr())
			last := n.Addr().As16()
			if n.Addr().Is4() {
				four := n.Addr().As4()
				for i := n.Bits(); i < 32; i++ {
					four[i/8] |= 1 << (7 - i%8)
				}
				probe(netip.AddrFrom4(four))
				probe(netip.AddrFrom4(four).Next())
				probe(n.Addr().Prev())
				continue
			}
			for i := n.Bits(); i < 128; i++ {
				last[i/8] |= 1 << (7 - i%8)
			}
			probe(netip.AddrFrom16(last))
		}
	}
	random := rand.New(rand.NewPCG(1, 2))
	for range 200000 {
		var four [4]byte
		for i := range four {
			four[i] = byte(random.UintN(256))
		}
		probe(netip.AddrFrom4(four))
		var sixteen [16]byte
		for i := range sixteen {
			sixteen[i] = byte(random.UintN(256))
		}
		probe(netip.AddrFrom16(sixteen))
	}
}
