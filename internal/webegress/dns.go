package webegress

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"math/rand/v2"
	"net"
	"net/netip"
	"time"

	"golang.org/x/net/dns/dnsmessage"

	api "github.com/yosukeno/pogo/webegress"
)

const (
	// How long the DNS server is waited for, over UDP; over TCP a little
	// longer, as it has a connection to make first.
	dnsTimeout = 3 * time.Second
	// Questions passed on at a time, of all services and of one.
	maxAsking     = 1024
	maxAskingEach = 64
	// DNS connections over TCP at a time, and how long one may be silent.
	maxStreams     = 256
	maxStreamsEach = 16
	streamIdle     = 10 * time.Second
	// The UDP size that the gateway says it takes (DNS Flag Day 2020), and the
	// most it sends to an asker that says it takes more.
	ourPayload = 1232
	maxPayload = 4096
)

// ServeDNS answers the questions that the setup's rules bring over UDP, until
// the connection or the gateway is closed.
func (g *Gateway) ServeDNS(pc net.PacketConn) error {
	if !g.serving(pc) {
		return net.ErrClosed
	}
	defer g.served(pc)
	buf := make([]byte, 64<<10)
	for {
		n, from, err := pc.ReadFrom(buf)
		if err != nil {
			if g.ctx.Err() != nil {
				return nil
			}
			if errors.Is(err, net.ErrClosed) {
				return err
			}
			g.oops("dns read", "a DNS question could not be read: %v", err)
			select {
			case <-time.After(10 * time.Millisecond):
			case <-g.ctx.Done():
				return nil
			}
			continue
		}
		reply, ask := g.question(bytes.Clone(buf[:n]), addrOf(from), true)
		if ask == nil {
			if reply != nil {
				_, _ = pc.WriteTo(reply, from)
			}
			continue
		}
		g.running.Go(func() {
			if reply := ask(); reply != nil {
				_, _ = pc.WriteTo(reply, from)
			}
		})
	}
}

// ServeDNSStream answers DNS over TCP, a question after another on each
// connection.
func (g *Gateway) ServeDNSStream(l net.Listener) error {
	return g.accept(l, g.stream)
}

func (g *Gateway) stream(c net.Conn) {
	from := peer(c)
	now := g.opts.now()
	g.mu.Lock()
	closed := g.closed
	s := g.services[from]
	ok := !closed && s != nil && g.streams < maxStreams && s.streams < maxStreamsEach
	if ok {
		g.streams++
		s.streams++
	}
	g.mu.Unlock()
	if !ok {
		reset(c)
		switch {
		case closed:
		case s == nil:
			g.log.unknownSender(entryKey{kind: api.KindDNS, reason: api.ReasonUnknown}, from, now)
		default:
			g.log.add(entryKey{service: s.ServiceID, generation: s.Generation, kind: api.KindDNS, reason: api.ReasonLimit}, now)
		}
		return
	}
	defer func() {
		g.mu.Lock()
		g.streams--
		s.streams--
		g.mu.Unlock()
	}()
	if !g.hold(c) {
		reset(c)
		return
	}
	defer g.letGo(c)
	defer c.Close()
	for {
		_ = c.SetDeadline(time.Now().Add(streamIdle))
		var size [2]byte
		if _, err := io.ReadFull(c, size[:]); err != nil {
			return
		}
		msg := make([]byte, binary.BigEndian.Uint16(size[:]))
		if _, err := io.ReadFull(c, msg); err != nil {
			return
		}
		reply, ask := g.question(msg, from, false)
		if ask != nil {
			reply = ask()
		}
		if reply == nil {
			return
		}
		_ = c.SetWriteDeadline(time.Now().Add(streamIdle))
		if _, err := c.Write(append(binary.BigEndian.AppendUint16(nil, uint16(len(reply))), reply...)); err != nil {
			return
		}
	}
}

// query is a question that a service asked.
type query struct {
	header   dnsmessage.Header
	question dnsmessage.Question
	has      bool   // the question could be read
	name     string // as names are matched: lower case, without a final dot
	edns     bool   // the asker said it knows EDNS
	payload  int    // the most it takes over UDP
	dnssecOK bool
	udp      bool
}

// readQuery reads a question. It is false for what is not to be answered at
// all; otherwise a code other than success is the answer.
func readQuery(msg []byte, udp bool) (query, dnsmessage.RCode, bool) {
	var p dnsmessage.Parser
	h, err := p.Start(msg)
	if err != nil || h.Response {
		return query{}, 0, false
	}
	q := query{header: h, udp: udp, payload: 512}
	question, err := p.Question()
	if err != nil {
		return q, dnsmessage.RCodeFormatError, true
	}
	q.question, q.has, q.name = question, true, nameOf(question.Name)
	if _, err := p.Question(); err != dnsmessage.ErrSectionDone {
		return q, dnsmessage.RCodeFormatError, true
	}
	if p.SkipAllAnswers() != nil || p.SkipAllAuthorities() != nil {
		return q, dnsmessage.RCodeFormatError, true
	}
	for {
		rh, err := p.AdditionalHeader()
		if err == dnsmessage.ErrSectionDone {
			break
		}
		if err != nil {
			return q, dnsmessage.RCodeFormatError, true
		}
		if rh.Type == dnsmessage.TypeOPT {
			if q.edns {
				return q, dnsmessage.RCodeFormatError, true
			}
			q.edns, q.payload, q.dnssecOK = true, min(max(int(rh.Class), 512), maxPayload), rh.DNSSECAllowed()
		}
		if p.SkipAdditional() != nil {
			return q, dnsmessage.RCodeFormatError, true
		}
	}
	if h.OpCode != 0 {
		return q, dnsmessage.RCodeNotImplemented, true
	}
	if question.Class != dnsmessage.ClassINET {
		return q, dnsmessage.RCodeRefused, true
	}
	return q, dnsmessage.RCodeSuccess, true
}

// reply is an answer of the gateway's own, with nothing in it.
func (q query) reply(rcode dnsmessage.RCode, truncated bool) []byte {
	b := dnsmessage.NewBuilder(nil, dnsmessage.Header{
		ID: q.header.ID, Response: true, OpCode: q.header.OpCode, Truncated: truncated, RCode: rcode,
		RecursionDesired: q.header.RecursionDesired, RecursionAvailable: true, CheckingDisabled: q.header.CheckingDisabled,
	})
	b.EnableCompression()
	if q.has {
		if b.StartQuestions() != nil || b.Question(q.question) != nil {
			return nil
		}
	}
	if q.edns {
		var h dnsmessage.ResourceHeader
		_ = h.SetEDNS0(ourPayload, rcode, q.dnssecOK)
		if b.StartAdditionals() != nil || b.OPTResource(h, dnsmessage.OPTResource{}) != nil {
			return nil
		}
	}
	out, err := b.Finish()
	if err != nil {
		return nil
	}
	return out
}

// question answers what it can at once; a question that the DNS server is
// to be asked is returned as a function that does so.
func (g *Gateway) question(msg []byte, from netip.Addr, udp bool) ([]byte, func() []byte) {
	q, rcode, ok := readQuery(msg, udp)
	if !ok {
		return nil, nil
	}
	now := g.opts.now()
	g.mu.Lock()
	s := g.services[from]
	if s == nil || g.closed {
		g.mu.Unlock()
		if s == nil {
			g.log.unknownSender(entryKey{kind: api.KindDNS, name: q.name, reason: api.ReasonUnknown}, from, now)
		}
		return q.reply(dnsmessage.RCodeRefused, false), nil
	}
	k := entryKey{service: s.ServiceID, generation: s.Generation, kind: api.KindDNS, name: q.name}
	t := q.question.Type
	switch {
	case rcode != dnsmessage.RCodeSuccess:
		g.mu.Unlock()
		return q.reply(rcode, false), nil
	case t == dnsmessage.TypePTR:
		// Which name an address has is nothing a service needs from here,
		// and an answer would tell it about the networks around it.
		g.mu.Unlock()
		return q.reply(dnsmessage.RCodeNameError, false), nil
	case !s.policy.AllowsName(q.name):
		g.mu.Unlock()
		k.reason = api.ReasonName
		g.log.add(k, now)
		return q.reply(dnsmessage.RCodeNameError, false), nil
	case t == dnsmessage.TypeAAAA || t == dnsmessage.TypeHTTPS || t == dnsmessage.TypeSVCB:
		// Services go out over IPv4 only; and an address must come in an A
		// record for the gateway to know that it was given.
		g.mu.Unlock()
		return q.reply(dnsmessage.RCodeSuccess, false), nil
	}
	if g.asking >= maxAsking || s.asking >= maxAskingEach {
		g.mu.Unlock()
		k.reason = api.ReasonLimit
		g.log.add(k, now)
		return q.reply(dnsmessage.RCodeServerFailure, false), nil
	}
	g.asking++
	s.asking++
	policy := s.policy
	g.mu.Unlock()
	return nil, func() []byte {
		defer func() {
			g.mu.Lock()
			g.asking--
			s.asking--
			g.mu.Unlock()
		}()
		return g.pass(s, policy, q, k)
	}
}

// pass asks the DNS server, and gives the service what it may have of the
// answer.
func (g *Gateway) pass(s *service, p api.Policy, q query, k entryKey) []byte {
	m, err := g.ask(q)
	now := g.opts.now()
	if err != nil {
		k.allowed, k.reason = true, api.ReasonResolve
		g.log.add(k, now)
		return q.reply(dnsmessage.RCodeServerFailure, false)
	}
	if m.RCode == dnsmessage.RCodeServerFailure || m.RCode == dnsmessage.RCodeRefused {
		k.allowed, k.reason = true, api.ReasonResolve
		g.log.add(k, now)
	}
	g.mu.Lock()
	f := g.fence()
	g.mu.Unlock()
	reply, kept, dropped := sift(q, m, p, f)
	if q.question.Type == dnsmessage.TypeA {
		g.mu.Lock()
		if !s.gone {
			for _, rr := range kept {
				s.remember(netip.AddrFrom4(rr.Body.(*dnsmessage.AResource).A), q.name, now.Add(rememberFor(rr.Header.TTL)), now)
			}
			// Only a list asks what was answered; anywhere is kept for the log.
			if len(kept) > 0 && p.Mode == api.ModeList {
				g.answersChanged = true
			}
		}
		g.mu.Unlock()
		if len(kept) == 0 && dropped > 0 {
			k.allowed, k.reason = false, api.ReasonNoAddress
			g.log.add(k, now)
		}
	}
	out, err := reply.Pack()
	if err != nil {
		g.oops("dns pack", "an answer for %q could not be put together: %v", q.name, err)
		return q.reply(dnsmessage.RCodeServerFailure, false)
	}
	if q.udp && len(out) > q.payload {
		// The asker is to ask again over TCP.
		return q.reply(reply.RCode, true)
	}
	return out
}

// sift is the answer that a service gets: the DNS server's, with the asker's
// ID and question, without an address that the service may not be given, and
// without IPv6 addresses. kept are the A records that answer the question, no
// more than maxAnswerAddresses of them; dropped counts those taken out of the
// answer as not to be given.
func sift(q query, m *dnsmessage.Message, p api.Policy, f fence) (out dnsmessage.Message, kept []dnsmessage.Resource, dropped int) {
	out.Header = dnsmessage.Header{
		ID: q.header.ID, Response: true, OpCode: q.header.OpCode, RCode: m.RCode,
		Authoritative: m.Authoritative, RecursionDesired: q.header.RecursionDesired, RecursionAvailable: m.RecursionAvailable,
		AuthenticData: m.AuthenticData, CheckingDisabled: q.header.CheckingDisabled,
	}
	out.Questions = []dnsmessage.Question{q.question}
	isA := q.question.Type == dnsmessage.TypeA
	// The names that the question leads to: an A record of another name is
	// none of the asker's business.
	chain := map[string]bool{q.name: true}
	for grew := isA; grew; {
		grew = false
		for _, rr := range m.Answers {
			if cname, ok := rr.Body.(*dnsmessage.CNAMEResource); ok && chain[nameOf(rr.Header.Name)] && !chain[nameOf(cname.CNAME)] {
				chain[nameOf(cname.CNAME)] = true
				grew = true
			}
		}
	}
	for _, rr := range m.Answers {
		switch body := rr.Body.(type) {
		case *dnsmessage.AAAAResource:
			continue
		case *dnsmessage.AResource:
			if isA && !chain[nameOf(rr.Header.Name)] {
				continue
			}
			if !mayGive(p, f, netip.AddrFrom4(body.A)) {
				dropped++
				continue
			}
			if isA {
				if len(kept) == maxAnswerAddresses {
					continue
				}
				kept = append(kept, rr)
			}
		}
		out.Answers = append(out.Answers, rr)
	}
	for _, rr := range m.Authorities {
		if t := rr.Header.Type; t != dnsmessage.TypeA && t != dnsmessage.TypeAAAA {
			out.Authorities = append(out.Authorities, rr)
		}
	}
	// Addresses that come along are hints a program can do without: it asks
	// for them, and is answered as above.
	hasOPT := false
	for _, rr := range m.Additionals {
		switch rr.Header.Type {
		case dnsmessage.TypeA, dnsmessage.TypeAAAA:
			continue
		case dnsmessage.TypeOPT:
			if !q.edns || hasOPT {
				continue
			}
			hasOPT = true
		}
		out.Additionals = append(out.Additionals, rr)
	}
	if q.edns && !hasOPT {
		var h dnsmessage.ResourceHeader
		_ = h.SetEDNS0(ourPayload, m.RCode, q.dnssecOK)
		out.Additionals = append(out.Additionals, dnsmessage.Resource{Header: h, Body: &dnsmessage.OPTResource{}})
	}
	return out, kept, dropped
}

// ask passes a question on to the DNS server: over UDP, over TCP if the
// answer did not fit, and once more if that failed.
func (g *Gateway) ask(q query) (*dnsmessage.Message, error) {
	var last error
	for range 2 {
		id := uint16(rand.Uint32())
		msg, err := q.upstream(id)
		if err != nil {
			return nil, err
		}
		m, truncated, err := g.exchange("udp", msg, id, q)
		if err == nil && truncated {
			m, _, err = g.exchange("tcp", msg, id, q)
		}
		if err == nil {
			return m, nil
		}
		if last = err; g.ctx.Err() != nil {
			break
		}
	}
	return nil, last
}

// upstream is the question as the DNS server is asked it: the asker's, with an
// ID of the gateway's and nothing else of the asker's.
func (q query) upstream(id uint16) ([]byte, error) {
	b := dnsmessage.NewBuilder(nil, dnsmessage.Header{ID: id, RecursionDesired: q.header.RecursionDesired, CheckingDisabled: q.header.CheckingDisabled, AuthenticData: q.header.AuthenticData})
	b.EnableCompression()
	if err := b.StartQuestions(); err != nil {
		return nil, err
	}
	if err := b.Question(q.question); err != nil {
		return nil, err
	}
	if q.edns {
		var h dnsmessage.ResourceHeader
		_ = h.SetEDNS0(max(q.payload, ourPayload), dnsmessage.RCodeSuccess, q.dnssecOK)
		if err := b.StartAdditionals(); err != nil {
			return nil, err
		}
		if err := b.OPTResource(h, dnsmessage.OPTResource{}); err != nil {
			return nil, err
		}
	}
	return b.Finish()
}

var errNoAnswer = errors.New("the DNS server answered something else")

// exchange asks the DNS server once. Over UDP, what does not answer the
// question is ignored: it may be somebody's guess.
func (g *Gateway) exchange(network string, msg []byte, id uint16, q query) (*dnsmessage.Message, bool, error) {
	timeout := g.opts.dnsTimeout
	if network == "tcp" {
		timeout += timeout / 2
	}
	ctx, cancel := context.WithTimeout(g.ctx, timeout)
	defer cancel()
	c, err := (&net.Dialer{}).DialContext(ctx, network, g.opts.Upstream.String())
	if err != nil {
		return nil, false, err
	}
	defer c.Close()
	deadline, _ := ctx.Deadline()
	_ = c.SetDeadline(deadline)
	stop := context.AfterFunc(ctx, func() { _ = c.SetDeadline(time.Now()) })
	defer stop()
	if network == "udp" {
		if _, err := c.Write(msg); err != nil {
			return nil, false, err
		}
		buf := make([]byte, 64<<10)
		for {
			n, err := c.Read(buf)
			if err != nil {
				return nil, false, err
			}
			if m, truncated, ok := answerTo(buf[:n], id, q); ok {
				return m, truncated, nil
			}
		}
	}
	if _, err := c.Write(append(binary.BigEndian.AppendUint16(nil, uint16(len(msg))), msg...)); err != nil {
		return nil, false, err
	}
	var size [2]byte
	if _, err := io.ReadFull(c, size[:]); err != nil {
		return nil, false, err
	}
	buf := make([]byte, binary.BigEndian.Uint16(size[:]))
	if _, err := io.ReadFull(c, buf); err != nil {
		return nil, false, err
	}
	m, truncated, ok := answerTo(buf, id, q)
	if !ok || truncated {
		return nil, false, errNoAnswer
	}
	return m, false, nil
}

// answerTo reads an answer to the question that was asked with an ID. One
// that did not fit (truncated) need not be read any further.
func answerTo(data []byte, id uint16, q query) (*dnsmessage.Message, bool, bool) {
	var p dnsmessage.Parser
	h, err := p.Start(data)
	if err != nil || !h.Response || h.ID != id {
		return nil, false, false
	}
	var m dnsmessage.Message
	if err := m.Unpack(data); err != nil {
		return nil, h.Truncated, h.Truncated
	}
	switch len(m.Questions) {
	case 0:
		// Some servers leave the question out of a refusal.
		if m.RCode == dnsmessage.RCodeSuccess {
			return nil, false, false
		}
	case 1:
		asked := m.Questions[0]
		if asked.Type != q.question.Type || asked.Class != q.question.Class || nameOf(asked.Name) != q.name {
			return nil, false, false
		}
	default:
		return nil, false, false
	}
	return &m, m.Truncated, true
}

// nameOf is a name as names are matched: lower case, without a final dot.
func nameOf(n dnsmessage.Name) string {
	return hostName([]byte(n.String()))
}

func addrOf(a net.Addr) netip.Addr {
	if u, ok := a.(*net.UDPAddr); ok {
		return u.AddrPort().Addr().Unmap()
	}
	ap, _ := netip.ParseAddrPort(a.String())
	return ap.Addr().Unmap()
}
