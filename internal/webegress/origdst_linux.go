//go:build linux

package webegress

import (
	"encoding/binary"
	"errors"
	"net"
	"net/netip"
	"syscall"
)

// soOriginalDst is SO_ORIGINAL_DST of linux/netfilter_ipv4.h: where a
// connection was going before a REDIRECT rule brought it here.
const soOriginalDst = 80

// originalDst asks the kernel where a redirected connection was going.
func originalDst(c net.Conn) (netip.AddrPort, error) {
	tcp, ok := c.(*net.TCPConn)
	if !ok {
		return netip.AddrPort{}, errors.New("not a TCP connection")
	}
	raw, err := tcp.SyscallConn()
	if err != nil {
		return netip.AddrPort{}, err
	}
	// The answer is a sockaddr_in, which fits into the 20 bytes of an
	// ip6_mreq: the one getsockopt of the syscall package that takes a buffer
	// that large on every architecture.
	var mreq *syscall.IPv6Mreq
	var asked error
	if err := raw.Control(func(fd uintptr) {
		mreq, asked = syscall.GetsockoptIPv6Mreq(int(fd), syscall.SOL_IP, soOriginalDst)
	}); err != nil {
		return netip.AddrPort{}, err
	}
	if asked != nil {
		return netip.AddrPort{}, asked
	}
	// The family in the machine's order, then the port and the address in the
	// network's.
	b := mreq.Multiaddr
	if binary.NativeEndian.Uint16(b[0:2]) != syscall.AF_INET {
		return netip.AddrPort{}, errors.New("the original destination is not an IPv4 address")
	}
	return netip.AddrPortFrom(netip.AddrFrom4([4]byte(b[4:8])), binary.BigEndian.Uint16(b[2:4])), nil
}
