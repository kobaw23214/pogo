package webegress

import (
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"

	api "github.com/yosukeno/pogo/webegress"
)

// What a pump moves at a time: the bytes of a connection are counted that
// often, which lets the kernel splice the rest on Linux.
const pumpChunk = 64 << 10

// TCP keep-alive of both sides. A connection to a database may say nothing for
// hours, so there is no time limit on silence; a side that is gone is found by
// its keep-alive instead.
var keepAliveConfig = net.KeepAliveConfig{Enable: true, Idle: time.Minute, Interval: 15 * time.Second, Count: 4}

// ServeProxy takes the connections that the setup's rules bring to the
// gateway, until the listener or the gateway is closed.
func (g *Gateway) ServeProxy(l net.Listener) error {
	return g.accept(l, g.proxy)
}

func (g *Gateway) accept(l net.Listener, handle func(net.Conn)) error {
	if !g.serving(l) {
		return net.ErrClosed
	}
	defer g.served(l)
	var delay time.Duration
	for {
		c, err := l.Accept()
		if err != nil {
			if g.ctx.Err() != nil {
				return nil
			}
			if errors.Is(err, net.ErrClosed) {
				return err
			}
			// Out of descriptors, or the like: wait rather than spin.
			g.oops("accept", "a connection could not be taken: %v", err)
			delay = min(max(2*delay, 5*time.Millisecond), time.Second)
			select {
			case <-time.After(delay):
			case <-g.ctx.Done():
				return nil
			}
			continue
		}
		delay = 0
		g.running.Go(func() { handle(c) })
	}
}

// conn is a connection out, which ends when its service goes.
type conn struct {
	client net.Conn
	cancel context.CancelFunc

	mu    sync.Mutex
	up    net.Conn
	ended bool
}

// attach gives the connection its other side, unless it has ended meanwhile.
func (c *conn) attach(up net.Conn) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.ended {
		return false
	}
	c.up = up
	return true
}

// end breaks both sides off: the service is gone, or the gateway.
func (c *conn) end() {
	c.cancel()
	c.mu.Lock()
	c.ended = true
	up := c.up
	c.mu.Unlock()
	reset(c.client)
	if up != nil {
		reset(up)
	}
}

// proxy judges a connection that a service made, and carries it out if it is
// allowed. One that is not is reset: the program sees its connection refused
// at once, rather than waiting for one that never comes.
func (g *Gateway) proxy(client net.Conn) {
	from := peer(client)
	to, err := g.opts.originalDst(client)
	now := g.opts.now()
	g.mu.Lock()
	if g.closed {
		g.mu.Unlock()
		reset(client)
		return
	}
	s := g.services[from]
	if s == nil {
		g.mu.Unlock()
		reset(client)
		k := entryKey{kind: api.KindTCP, reason: api.ReasonUnknown}
		if err == nil {
			k.address, k.port = to.Addr().Unmap().String(), int(to.Port())
		}
		g.log.unknownSender(k, from, now)
		return
	}
	if err != nil {
		g.mu.Unlock()
		reset(client)
		g.oops("destination", "where a connection from %s was going cannot be read: %v", from, err)
		return
	}
	to = netip.AddrPortFrom(to.Addr().Unmap(), to.Port())
	names := s.names(to.Addr(), now)
	v := decide(s.policy, g.fence(), names, to)
	k := entryKey{service: s.ServiceID, generation: s.Generation, kind: api.KindTCP, name: v.name, address: to.Addr().String(), port: int(to.Port()), allowed: v.allowed, reason: v.reason}
	if k.name == "" && len(names) > 0 {
		k.name = names[0]
	}
	if v.allowed && (g.open >= g.opts.MaxConnections || s.open >= g.opts.MaxPerService) {
		k.allowed, k.reason = false, api.ReasonLimit
	}
	if !k.allowed {
		g.mu.Unlock()
		reset(client)
		g.log.add(k, now)
		return
	}
	ctx, cancel := context.WithCancel(g.ctx)
	c := &conn{client: client, cancel: cancel}
	g.open++
	s.open++
	s.conns[c] = struct{}{}
	policy := s.policy
	g.mu.Unlock()
	defer func() {
		cancel()
		g.mu.Lock()
		g.open--
		s.open--
		delete(s.conns, c)
		g.mu.Unlock()
	}()
	g.relay(ctx, c, policy, v.mustSay, k, to)
}

// relay connects to where the service was going, and joins the two.
func (g *Gateway) relay(ctx context.Context, c *conn, p api.Policy, mustSay bool, k entryKey, to netip.AddrPort) {
	client := c.client
	keepAlive(client)
	up, err := g.opts.dial(ctx, to)
	if err != nil {
		reset(client)
		k.reason = api.ReasonUnreachable
		g.log.add(k, g.opts.now())
		return
	}
	if !c.attach(up) {
		reset(up)
		return
	}
	keepAlive(up)
	var once sync.Once
	abort := func() {
		once.Do(func() {
			reset(client)
			reset(up)
		})
	}
	f := &flow{}
	// The connection is logged with the server name that the client says, if
	// it says one; a client that says nothing for a while is logged without.
	// One that has begun to say something is logged once it is known what.
	var opened sync.Once
	open := func(k entryKey) { opened.Do(func() { g.log.open(f, k, g.opts.now()) }) }
	early := k
	silent := time.AfterFunc(g.opts.helloWait, func() { open(early) })
	defer func() {
		// Once this is done, a late timer opens nothing.
		silent.Stop()
		opened.Do(func() {})
		g.log.close(f, g.opts.now())
	}()
	// What comes back is passed on from the start: in some protocols the
	// server speaks first, and the client says nothing until it has.
	back := make(chan struct{})
	go func() {
		defer close(back)
		if pump(client, up, &f.in) != nil {
			abort()
		}
	}()
	first, h, err := sniff(client, g.opts.helloWait, &g.helloRoom, func() { silent.Stop() })
	if h.name != "" {
		k.name = h.name
	}
	if mustSay && h.tls && (h.name == "" || !p.NameAllowsPort(h.name, to.Port())) {
		// An address that a listed name had: anything else that is served
		// there is not on the list (a CDN has many). So TLS there must say a
		// name that is allowed on the port; a ClientHello that says none, or
		// that cannot be read, is no better than one that says another. It
		// is logged with the name it said, and with none if none was read.
		abort()
		<-back
		k.name = h.name
		k.allowed, k.reason = false, api.ReasonSNI
		g.log.add(k, g.opts.now())
		return
	}
	open(k)
	if len(first) > 0 {
		n, werr := up.Write(first)
		f.out.Add(int64(n))
		if werr != nil {
			err = werr
		}
	}
	switch {
	case err == io.EOF:
		if closeWrite(up) != nil {
			abort()
		}
	case err != nil:
		abort()
	default:
		if pump(up, client, &f.out) != nil {
			abort()
		}
	}
	<-back
	_ = client.Close()
	_ = up.Close()
}

// pump moves what src sends to dst until src ends, and then ends dst's side
// too: a side that has closed its half still reads what the other sends.
func pump(dst, src net.Conn, count *atomic.Int64) error {
	for {
		n, err := io.Copy(dst, &io.LimitedReader{R: src, N: pumpChunk})
		count.Add(n)
		if err != nil {
			return err
		}
		if n < pumpChunk {
			return closeWrite(dst)
		}
	}
}

func (g *Gateway) dialOut(ctx context.Context, to netip.AddrPort) (net.Conn, error) {
	d := net.Dialer{Timeout: g.opts.DialTimeout, KeepAliveConfig: keepAliveConfig}
	return d.DialContext(ctx, "tcp4", to.String())
}

func keepAlive(c net.Conn) {
	if tcp, ok := c.(*net.TCPConn); ok {
		_ = tcp.SetKeepAliveConfig(keepAliveConfig)
	}
}

func closeWrite(c net.Conn) error {
	if half, ok := c.(interface{ CloseWrite() error }); ok {
		return half.CloseWrite()
	}
	return c.Close()
}

// reset closes a connection so that its other end is told at once.
func reset(c net.Conn) {
	if tcp, ok := c.(*net.TCPConn); ok {
		_ = tcp.SetLinger(0)
	}
	_ = c.Close()
}

// peer is the address a connection comes from.
func peer(c net.Conn) netip.Addr {
	switch a := c.RemoteAddr().(type) {
	case *net.TCPAddr:
		return a.AddrPort().Addr().Unmap()
	case *net.UDPAddr:
		return a.AddrPort().Addr().Unmap()
	}
	ap, _ := netip.ParseAddrPort(c.RemoteAddr().String())
	return ap.Addr().Unmap()
}
