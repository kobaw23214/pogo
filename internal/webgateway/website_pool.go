package webgateway

import (
	"errors"
	"net"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// A website can knock as often as it likes; it must not be able to fill the log.
	websiteDropInterval = time.Minute
	websiteDropPeers    = 8
)

var privateIPv4 = []netip.Prefix{
	netip.MustParsePrefix("10.0.0.0/8"),
	netip.MustParsePrefix("172.16.0.0/12"),
	netip.MustParsePrefix("192.168.0.0/16"),
}

// WebsitePool is the private range the runner cuts website networks from. Each
// of those networks holds one website and this gateway, so a website that may
// open connections can reach the gateway's public listeners and, behind them,
// the main site. Guard closes that way in. A nil pool is the feature switched
// off: it contains no address and leaves a listener as it is.
type WebsitePool struct {
	prefix  netip.Prefix
	guarded atomic.Bool
	drops   dropLog
}

// ParseWebsitePool reads the administrator's pool; an empty string means none.
// The whole range must be private, not just its first address, and it must be
// written as a network: a host address would widen to more than was meant.
// logf, when given, receives at most one line per minute about refused peers.
func ParseWebsitePool(raw string, logf func(format string, args ...any)) (*WebsitePool, error) {
	if raw == "" {
		return nil, nil
	}
	if prefix, err := netip.ParsePrefix(raw); err == nil && prefix == prefix.Masked() {
		for _, block := range privateIPv4 {
			if prefix.Bits() >= block.Bits() && block.Contains(prefix.Addr()) {
				return &WebsitePool{prefix: prefix, drops: dropLog{logf: logf, now: time.Now}}, nil
			}
		}
	}
	return nil, errors.New("gateway: website pool must be one private IPv4 network, for example 10.213.0.0/16")
}

// String is the canonical network, or empty without a pool.
func (p *WebsitePool) String() string {
	if p == nil {
		return ""
	}
	return p.prefix.String()
}

// Contains reports whether an address belongs to a website network. A
// dual-stack socket reports an IPv4 peer as ::ffff:a.b.c.d, which no IPv4
// prefix contains, so that form is unwrapped first.
func (p *WebsitePool) Contains(address netip.Addr) bool {
	return p != nil && p.prefix.Contains(address.Unmap())
}

// Guard refuses website peers on a public listener. It must be the innermost
// wrapper, around the socket itself: a refused peer is closed as soon as it is
// accepted, before TLS, protocol probing and connection limits, so nothing it
// sent is read, no byte is sent to it and it occupies no slot.
func (p *WebsitePool) Guard(listener net.Listener) net.Listener {
	if p == nil || listener == nil {
		return listener
	}
	p.guarded.Store(true)
	return &guardedListener{Listener: listener, pool: p}
}

func (p *WebsitePool) refusesPeers() bool { return p != nil && p.guarded.Load() }

type guardedListener struct {
	net.Listener
	pool *WebsitePool
}

func (l *guardedListener) Accept() (net.Conn, error) {
	for {
		conn, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		peer, known := tcpPeer(conn)
		if known && !l.pool.Contains(peer) {
			return conn, nil
		}
		// Reset instead of closing in order. An orderly close would leave a
		// TIME_WAIT entry on the shared gateway for every attempt.
		if tcp, ok := conn.(interface{ SetLinger(int) error }); ok {
			_ = tcp.SetLinger(0)
		}
		_ = conn.Close()
		l.pool.drops.add(peer)
	}
}

// tcpPeer reports false for a peer it cannot identify, which Guard refuses.
func tcpPeer(conn net.Conn) (netip.Addr, bool) {
	tcp, ok := conn.RemoteAddr().(*net.TCPAddr)
	if !ok {
		return netip.Addr{}, false
	}
	address, ok := netip.AddrFromSlice(tcp.IP)
	return address.Unmap(), ok
}

// dropLog tells the operator which websites tried to connect. The first refusal
// is written at once; those that follow are counted into the next line, at most
// one per interval. Only addresses and a count are ever written.
type dropLog struct {
	logf  func(format string, args ...any)
	now   func() time.Time
	mu    sync.Mutex
	next  time.Time
	count int
	peers []netip.Addr
	more  bool
}

func (d *dropLog) add(peer netip.Addr) {
	if d.logf == nil {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.count++
	if !slices.Contains(d.peers, peer) {
		if len(d.peers) < websiteDropPeers {
			d.peers = append(d.peers, peer)
		} else {
			d.more = true
		}
	}
	now := d.now()
	if now.Before(d.next) {
		return
	}
	names := make([]string, len(d.peers))
	for i, seen := range d.peers {
		names[i] = seen.String()
	}
	list := strings.Join(names, ", ")
	if d.more {
		list += " and others"
	}
	d.logf("closed %d connection(s) from website addresses: %s", d.count, list)
	d.next, d.count, d.peers, d.more = now.Add(websiteDropInterval), 0, d.peers[:0], false
}
