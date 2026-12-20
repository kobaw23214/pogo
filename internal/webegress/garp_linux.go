//go:build linux

package webegress

import (
	"encoding/binary"
	"fmt"
	"net"
	"net/netip"
	"syscall"
	"time"
)

// announceARP tells everyone on an interface's network that an address is at
// the interface's hardware address: a gratuitous ARP request, twice. A service
// keeps the gateway's hardware address in its neighbour table, and Docker gives
// the gateway another one each time it starts it; without this the service
// would go on sending to the old one until that entry expires. Linux takes such
// a request as an update of an entry it has (arp_accept only stops it from
// making new ones). It needs NET_RAW, which the setup has.
func announceARP(name string, address netip.Addr) error {
	ifi, err := net.InterfaceByName(name)
	if err != nil {
		return err
	}
	if len(ifi.HardwareAddr) != 6 || !address.Is4() {
		return fmt.Errorf("%s has no Ethernet address", name)
	}
	protocol := htons(syscall.ETH_P_ARP)
	fd, err := syscall.Socket(syscall.AF_PACKET, syscall.SOCK_RAW, int(protocol))
	if err != nil {
		return err
	}
	defer syscall.Close(fd)
	frame := make([]byte, 42)
	broadcast := []byte{0xff, 0xff, 0xff, 0xff, 0xff, 0xff}
	ip := address.As4()
	copy(frame[0:6], broadcast)
	copy(frame[6:12], ifi.HardwareAddr)
	binary.BigEndian.PutUint16(frame[12:14], syscall.ETH_P_ARP)
	binary.BigEndian.PutUint16(frame[14:16], 1)      // Ethernet
	binary.BigEndian.PutUint16(frame[16:18], 0x0800) // IPv4
	frame[18], frame[19] = 6, 4
	binary.BigEndian.PutUint16(frame[20:22], 1) // request
	copy(frame[22:28], ifi.HardwareAddr)
	copy(frame[28:32], ip[:])
	copy(frame[38:42], ip[:]) // asking for itself: gratuitous
	to := &syscall.SockaddrLinklayer{Protocol: protocol, Ifindex: ifi.Index, Halen: 6}
	copy(to.Addr[:], broadcast)
	for i := range 2 {
		if i > 0 {
			time.Sleep(50 * time.Millisecond)
		}
		if err := syscall.Sendto(fd, frame, 0, to); err != nil {
			return err
		}
	}
	return nil
}

func htons(v uint16) uint16 { return v<<8 | v>>8 }
