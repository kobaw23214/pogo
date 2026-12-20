//go:build !linux

package webegress

import (
	"errors"
	"net"
	"net/netip"
)

// originalDst is known only to Linux, whose rules redirect connections here.
// Elsewhere every connection is turned away.
func originalDst(net.Conn) (netip.AddrPort, error) {
	return netip.AddrPort{}, errors.New("where a connection was going is known only on Linux")
}
