package webegress

import (
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"

	api "github.com/yosukeno/pogo/webegress"
)

func testFence() fence {
	return fence{pool: testPool, forbid: testForbid, own: testOwn, hosts: []netip.Addr{netip.MustParseAddr("192.168.65.254")}}
}

func policy(t *testing.T, text string) api.Policy {
	t.Helper()
	p, err := api.ParsePolicy(text)
	if err != nil {
		t.Fatalf("%q: %v", text, err)
	}
	return p
}

// The order of §3.1: what is never reached comes first, whatever the list or
// the mode says; then an address entry; then "anywhere", which since
// 2026-12-12 has local networks in it too; under a list, a local network only
// by an address entry; a name only at what was answered for it.
func TestDecideInOrder(t *testing.T) {
	list := policy(t, "list *.example.com:443 10.20.0.0/16:5432 172.18.5.0/24 192.168.65.0/24 93.184.215.0/24:8000-8100 db.corp:3306")
	// One from before 2026-12-12 may still have entries; they add nothing now.
	open := policy(t, "open 10.1.0.0/16:3306")
	plain := policy(t, "open")
	f := testFence()
	for _, c := range []struct {
		name   string
		p      api.Policy
		names  []string
		to     string
		want   verdict
		reason string
	}{
		// Never, whatever the list says.
		{"loopback", open, nil, "127.0.0.1:80", verdict{reason: api.ReasonNowhere}, ""},
		{"this network", open, nil, "0.0.0.0:80", verdict{reason: api.ReasonNowhere}, ""},
		{"link-local metadata", open, nil, "169.254.169.254:80", verdict{reason: api.ReasonNowhere}, ""},
		{"alibaba metadata", open, nil, "100.100.100.200:80", verdict{reason: api.ReasonNowhere}, ""},
		{"azure wire server", open, nil, "168.63.129.16:80", verdict{reason: api.ReasonNowhere}, ""},
		{"multicast", open, nil, "224.0.0.251:5353", verdict{reason: api.ReasonNowhere}, ""},
		{"broadcast", open, nil, "255.255.255.255:9", verdict{reason: api.ReasonNowhere}, ""},
		{"documentation", open, nil, "203.0.113.7:443", verdict{reason: api.ReasonNowhere}, ""},
		{"forbidden network although listed", list, nil, "172.18.5.9:80", verdict{reason: api.ReasonNowhere}, ""},
		// This machine at its own address: a port the policy names alone
		// (TestDecideOnThisMachinesPorts), and so said apart.
		{"host address", open, nil, "192.168.1.20:22", verdict{reason: api.ReasonHostPort}, ""},
		{"website pool", open, nil, "10.213.0.1:80", verdict{reason: api.ReasonNowhere}, ""},
		{"another service", list, []string{"api.example.com"}, "10.213.0.10:443", verdict{reason: api.ReasonNowhere}, ""},
		{"the gateway's own way out", open, nil, "172.30.0.1:19770", verdict{reason: api.ReasonNowhere}, ""},
		{"docker desktop's host although listed", list, nil, "192.168.65.254:80", verdict{reason: api.ReasonNowhere}, ""},
		// Open has local networks in it, and still not the fence.
		{"the installation's network under open", plain, nil, "172.18.0.5:5432", verdict{reason: api.ReasonNowhere}, ""},
		{"host address under plain open", plain, nil, "192.168.1.20:9100", verdict{reason: api.ReasonHostPort}, ""},
		{"docker desktop's host under open", plain, nil, "192.168.65.254:80", verdict{reason: api.ReasonNowhere}, ""},
		{"website pool under plain open", plain, nil, "10.213.0.9:80", verdict{reason: api.ReasonNowhere}, ""},
		{"metadata under plain open", plain, nil, "169.254.169.254:80", verdict{reason: api.ReasonNowhere}, ""},
		// An address entry, with its ports.
		{"listed range", list, nil, "10.20.1.5:5432", verdict{allowed: true}, ""},
		{"listed range, other port", list, nil, "10.20.1.5:5433", verdict{reason: api.ReasonInside}, ""},
		{"listed public range, port range", list, nil, "93.184.215.14:8050", verdict{allowed: true}, ""},
		{"listed public range, out of the ports", list, nil, "93.184.215.14:8101", verdict{reason: api.ReasonNotListed}, ""},
		{"listed range under open", open, nil, "10.1.2.3:3306", verdict{allowed: true}, ""},
		{"listed docker desktop range, but not its host", list, nil, "192.168.65.3:80", verdict{allowed: true}, ""},
		// Inside, without an address entry: under open, as anywhere else; under
		// a list, not by a name.
		{"inside under open", open, nil, "10.1.2.3:22", verdict{allowed: true}, ""},
		{"inside under plain open", plain, nil, "192.168.75.254:9100", verdict{allowed: true}, ""},
		{"inside under open, any port", plain, nil, "172.16.4.2:5432", verdict{allowed: true}, ""},
		{"inside under open, answered for a name", plain, []string{"db.corp"}, "10.9.9.9:3306", verdict{allowed: true}, ""},
		{"carrier range under open", plain, nil, "100.64.0.1:443", verdict{allowed: true}, ""},
		{"a vpn's range under open", plain, nil, "198.18.0.7:443", verdict{allowed: true}, ""},
		{"inside under a list", list, nil, "192.168.75.254:9100", verdict{reason: api.ReasonInside}, ""},
		{"inside by a name", list, []string{"db.corp"}, "10.9.9.9:3306", verdict{reason: api.ReasonInside}, ""},
		{"carrier range under a list", list, nil, "100.64.0.1:443", verdict{reason: api.ReasonInside}, ""},
		// Anywhere public.
		{"public under open", open, nil, "1.1.1.1:443", verdict{allowed: true}, ""},
		{"public under open, any port", open, nil, "8.8.8.8:25", verdict{allowed: true}, ""},
		{"public under plain open", plain, nil, "93.184.215.14:8443", verdict{allowed: true}, ""},
		// A name, at what was answered for it, and on its port.
		{"answered name", list, []string{"api.example.com"}, "104.18.0.7:443", verdict{allowed: true, name: "api.example.com", mustSay: true}, ""},
		{"answered name, other port", list, []string{"api.example.com"}, "104.18.0.7:80", verdict{reason: api.ReasonNotListed}, ""},
		{"answered for a name of which one fits", list, []string{"other.test", "www.example.com"}, "104.18.0.7:443", verdict{allowed: true, name: "www.example.com", mustSay: true}, ""},
		{"not answered", list, nil, "104.18.0.7:443", verdict{reason: api.ReasonNotListed}, ""},
		{"answered for a name no longer listed", list, []string{"gone.test"}, "104.18.0.7:443", verdict{reason: api.ReasonNotListed}, ""},
		{"mapped address", list, []string{"api.example.com"}, "[::ffff:104.18.0.7]:443", verdict{allowed: true, name: "api.example.com", mustSay: true}, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := decide(c.p, f, c.names, netip.MustParseAddrPort(c.to))
			if !reflect.DeepEqual(got, c.want) {
				t.Errorf("%+v, want %+v", got, c.want)
			}
		})
	}
}

func TestMayGive(t *testing.T) {
	p := policy(t, "list 10.20.0.0/16:5432 api.example.com")
	open := policy(t, "open")
	f := testFence()
	for _, c := range []struct {
		p    api.Policy
		a    string
		want bool
	}{
		{p, "8.8.8.8", true}, {open, "8.8.8.8", true},
		{p, "10.20.1.5", true}, // on any port: the connection is judged by its own
		{p, "10.21.1.5", false}, {p, "192.168.75.254", false}, {p, "100.64.0.1", false},
		// Open: a local network as the internet; the fence as under a list.
		{open, "10.20.1.5", true}, {open, "192.168.75.254", true}, {open, "100.64.0.1", true},
		{p, "127.0.0.1", false}, {p, "169.254.169.254", false}, {p, "10.213.0.9", false},
		{p, "172.18.0.5", false}, {p, "172.30.0.9", false}, {p, "192.168.65.254", false},
		{open, "127.0.0.1", false}, {open, "169.254.169.254", false}, {open, "10.213.0.9", false}, {open, "192.168.1.20", false},
		{open, "172.18.0.5", false}, {open, "172.30.0.9", false}, {open, "192.168.65.254", false}, {open, "100.100.100.200", false},
	} {
		if got := mayGive(c.p, f, netip.MustParseAddr(c.a)); got != c.want {
			t.Errorf("%s under %q: %v", c.a, c.p, got)
		}
	}
}

// What brought the change of 2026-12-12: a service that may go anywhere
// reaches another machine on the local network, and still not the machine
// Pogo runs on, whose address the deployment forbids; a list reaches a local
// address only where it names it.
func TestOpenReachesTheLocalNetworkButNotThisMachine(t *testing.T) {
	f := testFence()
	f.forbid = append(slices.Clone(f.forbid), netip.MustParsePrefix("192.168.75.249/32"))
	other, this := netip.MustParseAddrPort("192.168.75.254:9100"), netip.MustParseAddrPort("192.168.75.249:9100")
	for _, text := range []string{"open", "open 10.1.0.0/16:3306"} {
		p := policy(t, text)
		if v := decide(p, f, nil, other); !reflect.DeepEqual(v, verdict{allowed: true}) {
			t.Errorf("%q, another machine: %+v", text, v)
		}
		if v := decide(p, f, nil, this); !reflect.DeepEqual(v, verdict{reason: api.ReasonHostPort}) {
			t.Errorf("%q, this machine: %+v", text, v)
		}
		if !mayGive(p, f, other.Addr()) || mayGive(p, f, this.Addr()) {
			t.Errorf("%q: what an answer may give", text)
		}
	}
	for _, c := range []struct {
		policy string
		to     netip.AddrPort
		want   verdict
	}{
		{"list api.example.com:443", other, verdict{reason: api.ReasonInside}},
		{"list 192.168.75.254:9100", other, verdict{allowed: true}},
		{"list 192.168.75.254:9100", netip.MustParseAddrPort("192.168.75.254:22"), verdict{reason: api.ReasonInside}},
		{"list 192.168.75.0/24", this, verdict{reason: api.ReasonHostPort}},
	} {
		if v := decide(policy(t, c.policy), f, nil, c.to); !reflect.DeepEqual(v, c.want) {
			t.Errorf("%q to %s: %+v, want %+v", c.policy, c.to, v, c.want)
		}
	}
}

// The ports of this machine (the user's request of 2026-12-12): at this
// machine's own addresses, the /32 networks of -forbid, a port that the policy
// names is reached, under a list or open, and nothing else of the fence is:
// not a platform port though it be named, not Docker Desktop's names for the
// host (through them a container reaches the host's loopback), not the
// installation's networks, the gateway's own, the pool or what is never
// reached; and a port of this machine opens no address on the local network.
func TestDecideOnThisMachinesPorts(t *testing.T) {
	f := testFence()
	// As the preflight writes it on Docker Desktop: the host's addresses as
	// /32, Docker Desktop's network and what host.docker.internal means.
	f.forbid = append(slices.Clone(f.forbid), netip.MustParsePrefix("192.168.75.249/32"), netip.MustParsePrefix("192.168.65.0/24"), netip.MustParsePrefix("192.168.65.254/32"),
		netip.MustParsePrefix("172.18.0.1/32"), netip.MustParsePrefix("172.30.0.1/32"), netip.MustParsePrefix("169.254.169.254/32"), netip.MustParsePrefix("10.213.0.1/32"))
	list := policy(t, "list 10.20.0.0/16:5432 api.example.com:443 pogo-host.invalid:9100 pogo-host.invalid:9200")
	open := policy(t, "open pogo-host.invalid:9100 pogo-host.invalid:9200")
	only := policy(t, "list pogo-host.invalid:9100")
	plain := policy(t, "open")
	none := policy(t, "list 192.168.75.0/24 api.example.com")
	// What no administrator can write: the gateway turns them away all the same.
	crafted := policy(t, "list pogo-host.invalid:19770 pogo-host.invalid:19771 pogo-host.invalid:2375 pogo-host.invalid:2376")
	allowed, hostPort, platform, nowhere := verdict{allowed: true}, verdict{reason: api.ReasonHostPort}, verdict{reason: api.ReasonPlatformPort}, verdict{reason: api.ReasonNowhere}
	for _, c := range []struct {
		name  string
		p     api.Policy
		names []string
		to    string
		want  verdict
	}{
		{"a named port, under a list", list, nil, "192.168.75.249:9100", allowed},
		{"another named port", list, nil, "192.168.75.249:9200", allowed},
		{"a named port, under open", open, nil, "192.168.75.249:9100", allowed},
		{"a named port of a list of ports alone", only, nil, "192.168.75.249:9100", allowed},
		{"at each of the host's addresses", list, nil, "192.168.1.20:9200", allowed},
		{"a mapped address", list, nil, "[::ffff:192.168.75.249]:9100", allowed},
		// By the address, whatever names were answered for it: no TLS name is asked.
		{"with a name", list, []string{"api.example.com"}, "192.168.75.249:9100", allowed},
		{"a port not named", list, nil, "192.168.75.249:22", hostPort},
		{"a port not named, under open", open, nil, "192.168.75.249:5432", hostPort},
		{"no port named, under plain open", plain, nil, "192.168.75.249:9100", hostPort},
		{"a list that names the host's network", none, nil, "192.168.75.249:9100", hostPort},
		{"the platform, named", crafted, nil, "192.168.75.249:19770", platform},
		{"its preview, named", crafted, nil, "192.168.75.249:19771", platform},
		{"docker's api, named", crafted, nil, "192.168.75.249:2375", platform},
		{"docker's api over tls, named", crafted, nil, "192.168.1.20:2376", platform},
		{"the platform, not named", list, nil, "192.168.75.249:19770", platform},
		{"the platform, under plain open", plain, nil, "192.168.1.20:19770", platform},
		// The rest of the fence, though the port is named.
		{"docker desktop's name for the host", list, nil, "192.168.65.254:9100", nowhere},
		{"docker desktop's network", open, nil, "192.168.65.1:9100", nowhere},
		{"the host on a network of the installation", list, nil, "172.18.0.1:9100", nowhere},
		{"a network of the installation", open, nil, "172.18.0.5:9100", nowhere},
		{"the gateway's own way out", list, nil, "172.30.0.1:9100", nowhere},
		{"the website pool", list, nil, "10.213.0.1:9100", nowhere},
		{"metadata", open, nil, "169.254.169.254:9100", nowhere},
		{"loopback", open, nil, "127.0.0.1:9100", nowhere},
		{"docker desktop's name, the platform", crafted, nil, "192.168.65.254:19770", nowhere},
		// A port of this machine opens no other machine.
		{"another machine under a list", list, nil, "192.168.75.254:9100", verdict{reason: api.ReasonInside}},
		{"another machine under a list of ports alone", only, nil, "192.168.75.254:9100", verdict{reason: api.ReasonInside}},
		{"the internet under a list of ports alone", only, nil, "93.184.215.14:9100", verdict{reason: api.ReasonNotListed}},
		{"another machine under open", open, nil, "192.168.75.254:9300", allowed},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := decide(c.p, f, c.names, netip.MustParseAddrPort(c.to)); !reflect.DeepEqual(got, c.want) {
				t.Errorf("%+v, want %+v", got, c.want)
			}
		})
	}
	// No answer gives an address of this machine: a service reaches it by its
	// address alone.
	for _, p := range []api.Policy{list, open, only} {
		for _, a := range []string{"192.168.75.249", "192.168.1.20", "192.168.65.254", "172.30.0.1"} {
			if mayGive(p, f, netip.MustParseAddr(a)) {
				t.Errorf("%s may be given %s", p, a)
			}
		}
	}
	// What the gateway tells of itself is not this machine, nor what it ever
	// meant by Docker Desktop's names, though they be on -forbid as /32.
	f.hosts = append(f.hosts, netip.MustParseAddr("192.168.75.249"))
	if got := decide(list, f, nil, netip.MustParseAddrPort("192.168.75.249:9100")); got != nowhere {
		t.Errorf("one of the names for the host: %+v", got)
	}
	f.own = append(f.own, netip.MustParsePrefix("192.168.1.0/24"))
	if got := decide(list, f, nil, netip.MustParseAddrPort("192.168.1.20:9100")); got != nowhere {
		t.Errorf("on the gateway's own network: %+v", got)
	}
}

// What a service was given for a name lasts its time to live, at least an
// hour, at most a week; the same answer again makes it last longer, never
// shorter; and a service cannot have it remember without end.
func TestRememberedAnswers(t *testing.T) {
	now := time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)
	s := newService(api.Service{}, loopback, api.Policy{})
	a := netip.MustParseAddr("104.18.0.7")
	s.remember(a, "api.example.com", now.Add(rememberFor(30)), now)
	if got := s.names(a, now.Add(59*time.Minute)); !reflect.DeepEqual(got, []string{"api.example.com"}) {
		t.Fatal(got)
	}
	if got := s.names(a, now.Add(time.Hour)); got != nil {
		t.Fatalf("still %v after its time", got)
	}
	s.remember(a, "api.example.com", now.Add(rememberFor(7200)), now)
	s.remember(a, "api.example.com", now.Add(rememberFor(30)), now)
	s.remember(a, "www.example.com", now.Add(rememberFor(30)), now)
	if got := s.names(a, now.Add(90*time.Minute)); !reflect.DeepEqual(got, []string{"api.example.com"}) {
		t.Fatal(got)
	}
	if got := s.names(a, now.Add(30*time.Minute)); !reflect.DeepEqual(got, []string{"api.example.com", "www.example.com"}) {
		t.Fatal(got)
	}
	if rememberFor(1<<31) != rememberAtMost || rememberFor(0) != rememberAtLeast {
		t.Error("its bounds")
	}
	if !s.forget(now.Add(time.Hour)) || s.count != 1 || s.forget(now.Add(time.Hour)) {
		t.Errorf("%d left", s.count)
	}
}

// A service that is given more addresses than it remembers forgets those that
// would go soonest, an eighth at a time: what is full is looked through now
// and then, not with each address (a review found an answer of 4000 holding
// the gateway for most of a second, 2026-12-11). One that may go anywhere
// keeps only a few, for its log.
func TestRememberedAnswersAreBounded(t *testing.T) {
	now := time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)
	list, _ := api.ParsePolicy("list *.example.com:443")
	open, _ := api.ParsePolicy("open")
	for _, c := range []struct {
		policy api.Policy
		most   int
	}{{list, maxAnswers}, {open, maxOpenAnswers}} {
		s := newService(api.Service{}, loopback, c.policy)
		address := func(i int) netip.Addr { return netip.AddrFrom4([4]byte{1, byte(i >> 16), byte(i >> 8), byte(i)}) }
		given := 10 * c.most
		for i := range given {
			s.remember(address(i), "x.example.com", now.Add(2*time.Hour+time.Duration(i)*time.Second), now)
		}
		if s.count > c.most || s.count < c.most-c.most/8 {
			t.Errorf("%s: %d remembered", c.policy, s.count)
		}
		if len(s.names(address(0), now)) != 0 || len(s.names(address(given-c.most/2), now)) != 1 || len(s.names(address(given-1), now)) != 1 {
			t.Errorf("%s: the soonest to go should have gone, and only they", c.policy)
		}
		if most := given/(c.most/8) + 1; s.full > most {
			t.Errorf("%s: it was full %d times for %d addresses", c.policy, s.full, given)
		}
		// What has gone by is forgotten first.
		s.forget(now.Add(3 * time.Hour))
		for i := range c.most {
			s.remember(address(given+i), "x.example.com", now.Add(time.Duration(i)*time.Second), now)
		}
		left := s.count
		s.remember(address(2*given), "x.example.com", now.Add(5*time.Hour), now.Add(time.Hour))
		if s.count > left || len(s.names(address(2*given), now.Add(time.Hour))) != 1 {
			t.Errorf("%s: %d remembered, %d before", c.policy, s.count, left)
		}
	}
}

func TestParsing(t *testing.T) {
	if p, err := ParsePool("10.213.0.0/16"); err != nil || p != testPool {
		t.Error(p, err)
	}
	for _, bad := range []string{"", "10.213.0.0/30", "10.213.0.1/16", "8.8.0.0/16", "fd00::/8", "10.213.0.0/016", "nonsense", "10.0.0.0/7"} {
		if _, err := ParsePool(bad); err == nil {
			t.Errorf("pool %q", bad)
		}
	}
	list, err := ParseNetworks(" 172.18.0.0/16,, 192.168.1.20/32,fd00::/8,")
	want := []netip.Prefix{netip.MustParsePrefix("172.18.0.0/16"), netip.MustParsePrefix("192.168.1.20/32"), netip.MustParsePrefix("fd00::/8")}
	if err != nil || !reflect.DeepEqual(list, want) {
		t.Error(list, err)
	}
	if list, err := ParseNetworks(""); err != nil || list != nil {
		t.Error(list, err)
	}
	for _, bad := range []string{"10.0.0.1/8", "192.168.1.20", "everything", "10.0.0.0/8;", "10.0.0.0/33"} {
		if _, err := ParseNetworks(bad); err == nil {
			t.Errorf("forbid %q", bad)
		}
	}
	for text, want := range map[string]string{"10.0.0.2:5353": "10.0.0.2:5353", "10.0.0.2": "10.0.0.2:53", "[::1]:53": "[::1]:53", "::1": "[::1]:53"} {
		if got, err := ParseServer(text); err != nil || got.String() != want {
			t.Errorf("%q: %v %v", text, got, err)
		}
	}
	for _, bad := range []string{"", "10.0.0.2:0", "dns.example:53", "10.0.0.2:x"} {
		if _, err := ParseServer(bad); err == nil {
			t.Errorf("server %q", bad)
		}
	}
	dir := t.TempDir()
	conf := filepath.Join(dir, "resolv.conf")
	os.WriteFile(conf, []byte("# Docker\nsearch corp.example\nnameserver nonsense\nnameserver 127.0.0.11\nnameserver 10.0.0.2\noptions ndots:0\n"), 0o600)
	if got, err := ResolvConfServer(conf); err != nil || got.String() != "127.0.0.11:53" {
		t.Error(got, err)
	}
	os.WriteFile(conf, []byte("search corp.example\n"), 0o600)
	if _, err := ResolvConfServer(conf); err == nil {
		t.Error("no server")
	}
}

func TestRouteGateway(t *testing.T) {
	// The kernel's numbers are in the machine's order; those of the test are
	// written for one of little endian, as amd64 and arm64 are.
	table := "Iface\tDestination\tGateway \tFlags\tRefCnt\tUse\tMetric\tMask\t\tMTU\tWindow\tIRTT\n" +
		"eth1\t0000D50A\t00000000\t0001\t0\t0\t0\t00F8FFFF\t0\t0\t0\n" +
		"eth1\t00000000\t0100D50A\t0003\t0\t0\t10\t00000000\t0\t0\t0\n" +
		"eth0\t00000000\t01001EAC\t0003\t0\t0\t0\t00000000\t0\t0\t0\n" +
		"eth2\t00000000\t01001FAC\t0001\t0\t0\t0\t00000000\t0\t0\t0\n"
	if got := routeGateway(table); got != "172.30.0.1" {
		t.Errorf("%q", got)
	}
	if got := routeGateway("Iface\tDestination\n"); got != "" {
		t.Errorf("%q", got)
	}
}
