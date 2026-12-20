package webegress

import (
	"encoding/binary"
	"io"
	"net"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"

	api "github.com/yosukeno/pogo/webegress"
)

// fakeDNS is a DNS server of the test, on one port over UDP and TCP.
type fakeDNS struct {
	address netip.AddrPort
	asked   atomic.Int32
	mu      sync.Mutex
	// answers says what a question is answered with: records, and an RCode.
	answers map[string]func(tcp bool) ([]dnsmessage.Resource, dnsmessage.RCode, bool)
	opts    []dnsmessage.Resource // what it sees in the additional section
}

func name(text string) dnsmessage.Name { return dnsmessage.MustNewName(text) }

func a(owner, address string, ttl uint32) dnsmessage.Resource {
	return dnsmessage.Resource{Header: dnsmessage.ResourceHeader{Name: name(owner), Class: dnsmessage.ClassINET, TTL: ttl}, Body: &dnsmessage.AResource{A: netip.MustParseAddr(address).As4()}}
}

func cname(owner, target string) dnsmessage.Resource {
	return dnsmessage.Resource{Header: dnsmessage.ResourceHeader{Name: name(owner), Class: dnsmessage.ClassINET, TTL: 60}, Body: &dnsmessage.CNAMEResource{CNAME: name(target)}}
}

func newFakeDNS(t *testing.T) *fakeDNS {
	t.Helper()
	f := &fakeDNS{answers: map[string]func(bool) ([]dnsmessage.Resource, dnsmessage.RCode, bool){}}
	var pc net.PacketConn
	var l net.Listener
	for range 20 {
		var err error
		if pc, err = net.ListenPacket("udp4", "127.0.0.1:0"); err != nil {
			t.Fatal(err)
		}
		if l, err = net.Listen("tcp4", pc.LocalAddr().String()); err == nil {
			break
		}
		pc.Close()
	}
	if l == nil {
		t.Fatal("no port for both")
	}
	t.Cleanup(func() { pc.Close(); l.Close() })
	f.address = netip.MustParseAddrPort(pc.LocalAddr().String())
	go func() {
		buf := make([]byte, 64<<10)
		for {
			n, from, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}
			if out := f.answer(buf[:n], false); out != nil {
				pc.WriteTo(out, from)
			}
		}
	}()
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				var size [2]byte
				if _, err := io.ReadFull(c, size[:]); err != nil {
					return
				}
				msg := make([]byte, binary.BigEndian.Uint16(size[:]))
				if _, err := io.ReadFull(c, msg); err != nil {
					return
				}
				if out := f.answer(msg, true); out != nil {
					c.Write(append(binary.BigEndian.AppendUint16(nil, uint16(len(out))), out...))
				}
			}()
		}
	}()
	return f
}

func (f *fakeDNS) on(question string, answer func(tcp bool) ([]dnsmessage.Resource, dnsmessage.RCode, bool)) {
	f.mu.Lock()
	f.answers[question] = answer
	f.mu.Unlock()
}

func (f *fakeDNS) answer(msg []byte, tcp bool) []byte {
	var m dnsmessage.Message
	if m.Unpack(msg) != nil || len(m.Questions) != 1 {
		return nil
	}
	f.asked.Add(1)
	q := m.Questions[0]
	f.mu.Lock()
	answer := f.answers[q.Name.String()+" "+q.Type.String()]
	f.opts = append(f.opts, m.Additionals...)
	f.mu.Unlock()
	if answer == nil {
		answer = func(bool) ([]dnsmessage.Resource, dnsmessage.RCode, bool) {
			return nil, dnsmessage.RCodeNameError, false
		}
	}
	records, rcode, silent := answer(tcp)
	if silent {
		return nil
	}
	reply := dnsmessage.Message{Header: dnsmessage.Header{ID: m.ID, Response: true, RecursionDesired: m.RecursionDesired, RecursionAvailable: true, RCode: rcode}, Questions: m.Questions, Answers: records}
	// It answers in the case that it was asked in, as servers do.
	for _, rr := range m.Additionals {
		if rr.Header.Type == dnsmessage.TypeOPT {
			var h dnsmessage.ResourceHeader
			h.SetEDNS0(1232, rcode, false)
			reply.Additionals = append(reply.Additionals, dnsmessage.Resource{Header: h, Body: &dnsmessage.OPTResource{Options: []dnsmessage.Option{{Code: 10, Data: []byte("cookie12")}}}})
		}
	}
	out, err := reply.Pack()
	if err != nil {
		panic(err)
	}
	if !tcp && len(out) > 512 && len(reply.Additionals) == 0 {
		reply.Answers, reply.Truncated = nil, true
		out, _ = reply.Pack()
	}
	return out
}

// dnsRig is a gateway that answers DNS on loopback, asking a fake server.
type dnsRig struct {
	*rig
	upstream  *fakeDNS
	udp       net.PacketConn
	tcp       net.Listener
	clientUDP net.Conn
}

func newDNSRig(t *testing.T) *dnsRig {
	t.Helper()
	up := newFakeDNS(t)
	r := newRig(t, func(o *Options) { o.Upstream = up.address })
	d := &dnsRig{rig: r, upstream: up}
	var err error
	if d.udp, err = net.ListenPacket("udp4", "127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	if d.tcp, err = net.Listen("tcp4", "127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	go r.ServeDNS(d.udp)
	go r.ServeDNSStream(d.tcp)
	return d
}

type question struct {
	name  string
	kind  dnsmessage.Type
	edns  bool
	tcp   bool
	class dnsmessage.Class
	id    uint16
	twice bool
}

func (q question) pack(t *testing.T) []byte {
	t.Helper()
	class := q.class
	if class == 0 {
		class = dnsmessage.ClassINET
	}
	b := dnsmessage.NewBuilder(nil, dnsmessage.Header{ID: q.id, RecursionDesired: true})
	b.StartQuestions()
	b.Question(dnsmessage.Question{Name: name(q.name), Type: q.kind, Class: class})
	if q.twice {
		b.Question(dnsmessage.Question{Name: name(q.name), Type: q.kind, Class: class})
	}
	if q.edns {
		var h dnsmessage.ResourceHeader
		h.SetEDNS0(4096, dnsmessage.RCodeSuccess, true)
		b.StartAdditionals()
		b.OPTResource(h, dnsmessage.OPTResource{Options: []dnsmessage.Option{{Code: 10, Data: []byte("client12")}}})
	}
	msg, err := b.Finish()
	if err != nil {
		t.Fatal(err)
	}
	return msg
}

// ask asks the gateway a question, as the service at 127.0.0.1 would.
func (d *dnsRig) ask(t *testing.T, q question) dnsmessage.Message {
	t.Helper()
	if q.id == 0 {
		q.id = 0x4242
	}
	msg := q.pack(t)
	var reply []byte
	if q.tcp {
		c, err := net.Dial("tcp4", d.tcp.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		c.SetDeadline(time.Now().Add(10 * time.Second))
		c.Write(append(binary.BigEndian.AppendUint16(nil, uint16(len(msg))), msg...))
		var size [2]byte
		if _, err := io.ReadFull(c, size[:]); err != nil {
			t.Fatal(err)
		}
		reply = make([]byte, binary.BigEndian.Uint16(size[:]))
		if _, err := io.ReadFull(c, reply); err != nil {
			t.Fatal(err)
		}
	} else {
		c, err := net.Dial("udp4", d.udp.LocalAddr().String())
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		c.SetDeadline(time.Now().Add(10 * time.Second))
		c.Write(msg)
		buf := make([]byte, 64<<10)
		n, err := c.Read(buf)
		if err != nil {
			t.Fatal(err)
		}
		reply = buf[:n]
	}
	var m dnsmessage.Message
	if err := m.Unpack(reply); err != nil {
		t.Fatal(err)
	}
	if m.ID != q.id || !m.Response || (len(m.Questions) > 0 && (m.Questions[0].Name.String() != q.name || m.Questions[0].Type != q.kind)) {
		t.Fatalf("not the answer to its question: %+v", m)
	}
	return m
}

func addresses(m dnsmessage.Message) []string {
	var out []string
	for _, rr := range m.Answers {
		if body, ok := rr.Body.(*dnsmessage.AResource); ok {
			out = append(out, netip.AddrFrom4(body.A).String())
		}
	}
	return out
}

func TestNamesNotListedDoNotExist(t *testing.T) {
	d := newDNSRig(t)
	d.serve("127.0.0.1", "svc_one", 1, "list *.example.com:443")
	for _, q := range []question{{name: "evil.example.net.", kind: dnsmessage.TypeA}, {name: "evil.example.net.", kind: dnsmessage.TypeTXT, tcp: true}, {name: "example.com.evil.", kind: dnsmessage.TypeA, edns: true}} {
		m := d.ask(t, q)
		if m.RCode != dnsmessage.RCodeNameError || len(m.Answers) != 0 {
			t.Errorf("%+v", m)
		}
		if q.edns != slices.ContainsFunc(m.Additionals, func(rr dnsmessage.Resource) bool { return rr.Header.Type == dnsmessage.TypeOPT }) {
			t.Errorf("EDNS: %+v", m.Additionals)
		}
	}
	if d.upstream.asked.Load() != 0 {
		t.Error("the DNS server was asked")
	}
	e := d.waitFor("svc_one", func(e api.LogEntry) bool { return e.Name == "evil.example.net" })
	if e.Kind != api.KindDNS || e.Allowed || e.Reason != api.ReasonName || e.Count != 2 || e.Address != "" {
		t.Errorf("%+v", e)
	}
}

func TestQuestionsAnsweredWithNothing(t *testing.T) {
	d := newDNSRig(t)
	d.serve("127.0.0.1", "svc_one", 1, "open")
	for _, q := range []question{
		{name: "9.0.20.10.in-addr.arpa.", kind: dnsmessage.TypePTR},
		{name: "api.example.com.", kind: dnsmessage.TypeAAAA},
		{name: "api.example.com.", kind: dnsmessage.TypeHTTPS, edns: true},
		{name: "_dns.example.com.", kind: dnsmessage.TypeSVCB, tcp: true},
	} {
		m := d.ask(t, q)
		want := dnsmessage.RCodeSuccess
		if q.kind == dnsmessage.TypePTR {
			want = dnsmessage.RCodeNameError
		}
		if m.RCode != want || len(m.Answers) != 0 || !m.RecursionAvailable {
			t.Errorf("%v: %+v", q.kind, m)
		}
	}
	if d.upstream.asked.Load() != 0 || len(d.entries("svc_one")) != 0 {
		t.Errorf("asked %d times, logged %+v", d.upstream.asked.Load(), d.entries("svc_one"))
	}
}

// What is never reached, and what is inside without an address entry, is
// taken out of an answer; what is left is what the service may connect to,
// for that name.
func TestAnswersAreSifted(t *testing.T) {
	d := newDNSRig(t)
	s := d.serve("127.0.0.1", "svc_one", 1, "list 10.20.0.0/16:5432 api.example.com:443")
	d.upstream.on("API.Example.com. TypeA", func(bool) ([]dnsmessage.Resource, dnsmessage.RCode, bool) {
		return []dnsmessage.Resource{
			cname("api.example.com.", "edge.cdn.test."),
			a("edge.cdn.test.", "104.18.0.7", 30),
			a("edge.cdn.test.", "10.1.2.3", 30),        // inside
			a("edge.cdn.test.", "127.0.0.1", 30),       // nowhere
			a("edge.cdn.test.", "172.30.0.9", 30),      // the gateway's own way out
			a("edge.cdn.test.", "10.213.0.10", 30),     // another service
			a("edge.cdn.test.", "172.18.0.5", 30),      // forbidden
			a("edge.cdn.test.", "10.20.1.5", 7200),     // inside, but listed
			a("unrelated.test.", "93.184.215.14", 300), // not what was asked
		}, dnsmessage.RCodeSuccess, false
	})
	m := d.ask(t, question{name: "API.Example.com.", kind: dnsmessage.TypeA, edns: true})
	if got := addresses(m); !slices.Equal(got, []string{"104.18.0.7", "10.20.1.5"}) || m.RCode != dnsmessage.RCodeSuccess {
		t.Fatalf("%v %v", got, m.RCode)
	}
	if _, ok := m.Answers[0].Body.(*dnsmessage.CNAMEResource); !ok {
		t.Errorf("the CNAME is gone: %+v", m.Answers)
	}
	// The asker's EDNS options are not passed on; the server's OPT is passed back.
	d.upstream.mu.Lock()
	for _, rr := range d.upstream.opts {
		if opt, ok := rr.Body.(*dnsmessage.OPTResource); ok && len(opt.Options) > 0 {
			t.Errorf("passed on: %+v", opt.Options)
		}
	}
	d.upstream.mu.Unlock()
	if i := slices.IndexFunc(m.Additionals, func(rr dnsmessage.Resource) bool { return rr.Header.Type == dnsmessage.TypeOPT }); i < 0 || len(m.Additionals[i].Body.(*dnsmessage.OPTResource).Options) != 1 {
		t.Errorf("%+v", m.Additionals)
	}
	now := d.opts.now()
	d.Gateway.mu.Lock()
	public, inside, other := s.names(netip.MustParseAddr("104.18.0.7"), now.Add(59*time.Minute)), s.names(netip.MustParseAddr("10.20.1.5"), now.Add(119*time.Minute)), s.names(netip.MustParseAddr("93.184.215.14"), now)
	d.Gateway.mu.Unlock()
	if !slices.Equal(public, []string{"api.example.com"}) || !slices.Equal(inside, []string{"api.example.com"}) || other != nil {
		t.Errorf("%v %v %v", public, inside, other)
	}
	// Which the proxy then lets it connect to, on the name's port.
	f := d.fence()
	if v := decide(s.policy, f, public, netip.MustParseAddrPort("104.18.0.7:443")); !v.allowed || !v.mustSay {
		t.Errorf("%+v", v)
	}
	if len(d.entries("svc_one")) != 0 {
		t.Errorf("an answer that was given is logged: %+v", d.entries("svc_one"))
	}
}

// A name that leads only to what is never reached gets an answer without an
// address, and that is logged: even a service that may go anywhere is not
// led to the host (here 192.168.1.20, which the deployment forbids) or to
// metadata by a name.
func TestAnswerWithNothingLeft(t *testing.T) {
	d := newDNSRig(t)
	d.serve("127.0.0.1", "svc_one", 1, "open")
	d.upstream.on("rebind.example.com. TypeA", func(bool) ([]dnsmessage.Resource, dnsmessage.RCode, bool) {
		return []dnsmessage.Resource{cname("rebind.example.com.", "inside.example.com."), a("inside.example.com.", "192.168.1.20", 30), a("inside.example.com.", "169.254.169.254", 30)}, dnsmessage.RCodeSuccess, false
	})
	m := d.ask(t, question{name: "rebind.example.com.", kind: dnsmessage.TypeA})
	if m.RCode != dnsmessage.RCodeSuccess || len(m.Answers) != 1 || len(addresses(m)) != 0 {
		t.Fatalf("%+v", m)
	}
	e := d.waitFor("svc_one", func(e api.LogEntry) bool { return e.Name == "rebind.example.com" })
	if e.Allowed || e.Reason != api.ReasonNoAddress || e.Kind != api.KindDNS {
		t.Errorf("%+v", e)
	}
}

// A service that may go anywhere is given an address on a local network, as
// one on the internet, and connects to it; a list's service is given it only
// where an address entry names it (2026-12-12). What is never reached is taken
// out under both.
func TestOpenIsGivenLocalAddresses(t *testing.T) {
	d := newDNSRig(t)
	d.upstream.on("nas.corp. TypeA", func(bool) ([]dnsmessage.Resource, dnsmessage.RCode, bool) {
		return []dnsmessage.Resource{
			a("nas.corp.", "192.168.75.254", 300),
			a("nas.corp.", "192.168.1.20", 300),    // the host
			a("nas.corp.", "169.254.169.254", 300), // metadata
			a("nas.corp.", "10.213.0.10", 300),     // another service
		}, dnsmessage.RCodeSuccess, false
	})
	for _, c := range []struct {
		policy string
		want   []string
	}{
		{"open", []string{"192.168.75.254"}},
		{"list nas.corp:9100", nil},
		{"list 192.168.75.254 nas.corp:9100", []string{"192.168.75.254"}},
	} {
		s := d.serve("127.0.0.1", "svc_one", 1, c.policy)
		m := d.ask(t, question{name: "nas.corp.", kind: dnsmessage.TypeA})
		if got := addresses(m); !slices.Equal(got, c.want) || m.RCode != dnsmessage.RCodeSuccess {
			t.Errorf("%q: %v %v", c.policy, got, m.RCode)
		}
		if c.policy == "open" {
			now := d.opts.now()
			d.Gateway.mu.Lock()
			names := s.names(netip.MustParseAddr("192.168.75.254"), now)
			d.Gateway.mu.Unlock()
			if v := decide(s.policy, d.fence(), names, netip.MustParseAddrPort("192.168.75.254:9100")); !v.allowed || v.mustSay {
				t.Errorf("open: %+v", v)
			}
		}
	}
}

// A port of this machine is reached at the machine's address alone: no answer
// gives that address, though the policy names ports of it, and the name that
// stands for it in a policy is never looked up for a service.
func TestThisMachineIsNoAnswer(t *testing.T) {
	d := newDNSRig(t)
	d.upstream.on("mymac.corp. TypeA", func(bool) ([]dnsmessage.Resource, dnsmessage.RCode, bool) {
		return []dnsmessage.Resource{a("mymac.corp.", "192.168.1.20", 300)}, dnsmessage.RCodeSuccess, false
	})
	d.upstream.on("pogo-host.invalid. TypeA", func(bool) ([]dnsmessage.Resource, dnsmessage.RCode, bool) {
		return []dnsmessage.Resource{a("pogo-host.invalid.", "93.184.215.14", 300)}, dnsmessage.RCodeSuccess, false
	})
	for _, policy := range []string{"open pogo-host.invalid:9100", "list mymac.corp:9100 pogo-host.invalid:9100"} {
		d.serve("127.0.0.1", "svc_one", 1, policy)
		if m := d.ask(t, question{name: "mymac.corp.", kind: dnsmessage.TypeA}); len(addresses(m)) != 0 || m.RCode != dnsmessage.RCodeSuccess {
			t.Errorf("%q: %v %v", policy, addresses(m), m.RCode)
		}
	}
	d.serve("127.0.0.1", "svc_one", 1, "list pogo-host.invalid:9100")
	asked := d.upstream.asked.Load()
	if m := d.ask(t, question{name: "pogo-host.invalid.", kind: dnsmessage.TypeA}); m.RCode != dnsmessage.RCodeNameError || len(m.Answers) != 0 {
		t.Errorf("%+v", m)
	}
	if d.upstream.asked.Load() != asked {
		t.Error("the name was looked up")
	}
}

func TestServerThatDoesNotAnswer(t *testing.T) {
	d := newDNSRig(t)
	d.serve("127.0.0.1", "svc_one", 1, "list api.example.com:443")
	d.upstream.on("api.example.com. TypeA", func(bool) ([]dnsmessage.Resource, dnsmessage.RCode, bool) { return nil, 0, true })
	start := time.Now()
	m := d.ask(t, question{name: "api.example.com.", kind: dnsmessage.TypeA})
	if m.RCode != dnsmessage.RCodeServerFailure || d.upstream.asked.Load() != 2 || time.Since(start) < 2*d.opts.dnsTimeout {
		t.Errorf("%v, asked %d times in %v", m.RCode, d.upstream.asked.Load(), time.Since(start))
	}
	e := d.waitFor("svc_one", func(e api.LogEntry) bool { return e.Name == "api.example.com" })
	if !e.Allowed || e.Reason != api.ReasonResolve {
		t.Errorf("%+v", e)
	}
	// An answer that it did not like is passed on, and logged as well.
	d.upstream.on("api.example.com. TypeA", func(bool) ([]dnsmessage.Resource, dnsmessage.RCode, bool) {
		return nil, dnsmessage.RCodeServerFailure, false
	})
	if m := d.ask(t, question{name: "api.example.com.", kind: dnsmessage.TypeA}); m.RCode != dnsmessage.RCodeServerFailure {
		t.Errorf("%v", m.RCode)
	}
	d.waitFor("svc_one", func(e api.LogEntry) bool { return e.Reason == api.ReasonResolve && e.Count == 2 })
}

// An answer that does not fit into UDP is fetched over TCP, and given over
// TCP to who asks so. Of its addresses, a service is given and remembers the
// first maxAnswerAddresses, however many there are.
func TestLargeAnswers(t *testing.T) {
	d := newDNSRig(t)
	s := d.serve("127.0.0.1", "svc_one", 1, "list many.example.com:443 more.example.com:443")
	answer := func(name string, n int) {
		d.upstream.on(name+" TypeA", func(tcp bool) ([]dnsmessage.Resource, dnsmessage.RCode, bool) {
			var records []dnsmessage.Resource
			for i := range n {
				records = append(records, a(name, netip.AddrFrom4([4]byte{93, 184, byte(i >> 8), byte(i)}).String(), 60))
			}
			return records, dnsmessage.RCodeSuccess, false
		})
	}
	answer("many.example.com.", 60)
	m := d.ask(t, question{name: "many.example.com.", kind: dnsmessage.TypeA})
	if !m.Truncated || len(m.Answers) != 0 {
		t.Fatalf("%+v", m.Header)
	}
	m = d.ask(t, question{name: "many.example.com.", kind: dnsmessage.TypeA, tcp: true})
	if got := addresses(m); m.Truncated || len(got) != maxAnswerAddresses || got[0] != "93.184.0.0" || got[maxAnswerAddresses-1] != "93.184.0.31" {
		t.Fatalf("%v %v", m.Truncated, got)
	}
	// It fits for who takes more.
	if m := d.ask(t, question{name: "many.example.com.", kind: dnsmessage.TypeA, edns: true}); m.Truncated || len(addresses(m)) != maxAnswerAddresses {
		t.Fatalf("%v %d", m.Truncated, len(addresses(m)))
	}
	// An answer of 4000 is no more.
	answer("more.example.com.", 4000)
	if m := d.ask(t, question{name: "more.example.com.", kind: dnsmessage.TypeA, tcp: true}); len(addresses(m)) != maxAnswerAddresses {
		t.Fatalf("%d", len(addresses(m)))
	}
	d.Gateway.mu.Lock()
	defer d.Gateway.mu.Unlock()
	if s.count != 2*maxAnswerAddresses || len(s.names(netip.MustParseAddr("93.184.0.31"), d.opts.now())) != 2 || len(s.names(netip.MustParseAddr("93.184.0.32"), d.opts.now())) != 0 {
		t.Errorf("%d remembered", s.count)
	}
}

func TestOtherQuestionsArePassedOn(t *testing.T) {
	d := newDNSRig(t)
	d.serve("127.0.0.1", "svc_one", 1, "list example.com")
	d.upstream.on("example.com. TypeTXT", func(bool) ([]dnsmessage.Resource, dnsmessage.RCode, bool) {
		return []dnsmessage.Resource{
			{Header: dnsmessage.ResourceHeader{Name: name("example.com."), Class: dnsmessage.ClassINET, TTL: 60}, Body: &dnsmessage.TXTResource{TXT: []string{"v=spf1 -all"}}},
		}, dnsmessage.RCodeSuccess, false
	})
	m := d.ask(t, question{name: "example.com.", kind: dnsmessage.TypeTXT, tcp: true})
	if len(m.Answers) != 1 || m.Answers[0].Body.(*dnsmessage.TXTResource).TXT[0] != "v=spf1 -all" {
		t.Fatalf("%+v", m)
	}
	if m := d.ask(t, question{name: "example.com.", kind: dnsmessage.TypeMX}); m.RCode != dnsmessage.RCodeNameError {
		t.Errorf("%v", m.RCode)
	}
}

func TestQuestionsThatAreNotAnswered(t *testing.T) {
	d := newDNSRig(t)
	// Nobody it was told about.
	if m := d.ask(t, question{name: "api.example.com.", kind: dnsmessage.TypeA}); m.RCode != dnsmessage.RCodeRefused {
		t.Errorf("%v", m.RCode)
	}
	d.serve("127.0.0.1", "svc_one", 1, "open")
	if m := d.ask(t, question{name: "api.example.com.", kind: dnsmessage.TypeA, twice: true}); m.RCode != dnsmessage.RCodeFormatError {
		t.Errorf("%v", m.RCode)
	}
	if m := d.ask(t, question{name: "version.bind.", kind: dnsmessage.TypeTXT, class: dnsmessage.ClassCHAOS}); m.RCode != dnsmessage.RCodeRefused {
		t.Errorf("%v", m.RCode)
	}
	if d.upstream.asked.Load() != 0 {
		t.Error("the DNS server was asked")
	}
	d.log.flush(d.opts.now().Add(time.Minute), false)
	if text := d.minutes.String(); !strings.Contains(text, "from addresses it was not told about: 127.0.0.1") {
		t.Errorf("%q", text)
	}
}
