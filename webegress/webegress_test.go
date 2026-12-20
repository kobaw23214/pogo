package webegress

import (
	"net/netip"
	"strings"
	"testing"
)

func TestParseEntrySpellsEachOneWay(t *testing.T) {
	for _, c := range []struct{ in, text string }{
		{"api.example.com:443", "api.example.com:443"},
		{"API.Example.COM.:443", "api.example.com:443"},
		{"*.example.com", "*.example.com"},
		{"pay.example.com", "pay.example.com"},
		{"93.184.215.14:8443", "93.184.215.14:8443"},
		{"*.corp:3306", "*.corp:3306"},
		{"8.8.8.8/32", "8.8.8.8"},
		{"10.20.0.0/16:5432", "10.20.0.0/16:5432"},
		{"10.20.1.5:6000-6010", "10.20.1.5:6000-6010"},
		{"10.20.1.5:443-443", "10.20.1.5:443"},
		{"db_1.corp:3306", "db_1.corp:3306"},
		{"mysql:3306", "mysql:3306"},
		{"bücher.example:443", "xn--bcher-kva.example:443"},
		{" 1.2.3.0/24 ", "1.2.3.0/24"},
	} {
		e, err := ParseEntry(c.in)
		if err != nil {
			t.Fatalf("%q: %v", c.in, err)
		}
		if e.Text != c.text {
			t.Errorf("%q is %q, want %q", c.in, e.Text, c.text)
		}
		again, err := ParseEntry(e.Text)
		if err != nil || again.Text != e.Text {
			t.Errorf("%q does not read back: %v %q", e.Text, err, again.Text)
		}
	}
}

func TestParseEntryRefusesWithAReason(t *testing.T) {
	for _, c := range []struct{ in, code, suggestion string }{
		{"", ProblemInvalid, ""},
		{"a b", ProblemInvalid, ""},
		{"a,b", ProblemInvalid, ""},
		{"https://api.example.com/v1", ProblemScheme, "api.example.com:443"},
		{"http://x.example:8080/", ProblemScheme, "x.example:8080"},
		{"[::1]:443", ProblemIPv6, ""},
		{"2001:4860::8888", ProblemIPv6, ""},
		{"::ffff:1.2.3.4/128", ProblemIPv6, ""},
		{"10.1.2.3/24", ProblemNotCanonical, "10.1.2.0/24"},
		{"10.1.2.3/24:5432", ProblemNotCanonical, "10.1.2.0/24:5432"},
		{"0.0.0.0/0", ProblemTooBroad, ""},
		{"64.0.0.0/2", ProblemTooBroad, ""},
		{"127.0.0.1:80", ProblemNowhere, ""},
		{"169.254.169.254", ProblemNowhere, ""},
		{"100.100.100.200:80", ProblemNowhere, ""},
		{"224.0.0.0/8", ProblemNowhere, ""},
		{"api.example.com:0", ProblemPort, ""},
		{"api.example.com:70000", ProblemPort, ""},
		{"api.example.com:443-80", ProblemPort, ""},
		{"api.example.com:", ProblemPort, ""},
		{"api.example.com:+443", ProblemPort, ""},
		{"203.0.113.7:8443", ProblemNowhere, ""},
		{"a.*.example.com", ProblemWildcard, ""},
		{"*", ProblemWildcard, ""},
		{"-bad.example.com", ProblemInvalid, ""},
		{"1.2.3", ProblemInvalid, ""},
		{"10.0.0.0/33", ProblemInvalid, ""},
		{"10.0.0.0/08", ProblemInvalid, ""},
		{strings.Repeat("a", 301), ProblemTooLong, ""},
	} {
		_, err := ParseEntry(c.in)
		problem, ok := err.(*EntryError)
		if !ok {
			t.Errorf("%q: %v, want %s", c.in, err, c.code)
			continue
		}
		if problem.Code != c.code || problem.Suggestion != c.suggestion {
			t.Errorf("%q: %s %q, want %s %q", c.in, problem.Code, problem.Suggestion, c.code, c.suggestion)
		}
	}
}

func TestEntryMatches(t *testing.T) {
	name, _ := ParseEntry("*.example.com:443")
	if !name.MatchesName("example.com") || !name.MatchesName("a.b.example.com") || name.MatchesName("badexample.com") || name.MatchesName("example.com.evil") {
		t.Fatal("suffix matching")
	}
	exact, _ := ParseEntry("api.example.com")
	if !exact.MatchesName("api.example.com") || exact.MatchesName("x.api.example.com") || !exact.MatchesPort(1) || !exact.MatchesPort(65535) {
		t.Fatal("exact matching")
	}
	if !name.MatchesPort(443) || name.MatchesPort(80) {
		t.Fatal("port matching")
	}
	rng, _ := ParseEntry("10.20.0.0/16:6000-6010")
	if !rng.MatchesAddr(netip.MustParseAddr("10.20.255.1")) || rng.MatchesAddr(netip.MustParseAddr("10.21.0.1")) || !rng.MatchesPort(6005) || rng.MatchesPort(6011) || rng.MatchesName("10.20.0.1") {
		t.Fatal("range matching")
	}
	if !rng.MatchesAddr(netip.MustParseAddr("::ffff:10.20.0.1")) {
		t.Fatal("a mapped address is its IPv4 address")
	}
}

func TestPolicyIsTheSameForTheSameList(t *testing.T) {
	a, problems := NewPolicy(ModeList, []string{"b.example.com:443", "", "A.example.com:443", "b.example.com:443", "10.0.0.0/8"})
	if len(problems) != 0 {
		t.Fatal(problems)
	}
	if got := a.String(); got != "list 10.0.0.0/8 a.example.com:443 b.example.com:443" {
		t.Fatal(got)
	}
	back, err := ParsePolicy(a.String())
	if err != nil || back.String() != a.String() {
		t.Fatal(err, back.String())
	}
	if open, problems := NewPolicy(ModeOpen, nil); len(problems) != 0 || open.String() != "open" {
		t.Fatal(open.String(), problems)
	}
	// An open policy from before 2026-12-12 may have entries: it still reads.
	if old, err := ParsePolicy("open 10.1.0.0/16:3306 db.corp:3306"); err != nil || old.Mode != ModeOpen || len(old.Entries) != 2 {
		t.Fatal(old, err)
	}
	for _, bad := range []string{"", "off", "list", "list b.example.com a.example.com", "list a.example.com a.example.com", "list 10.1.2.3/24", "open nonsense:0"} {
		if _, err := ParsePolicy(bad); err == nil {
			t.Errorf("%q was read", bad)
		}
	}
}

func TestNewPolicySaysWhichLines(t *testing.T) {
	_, problems := NewPolicy(ModeList, []string{"ok.example.com", "", "10.1.2.3/24", "https://x.example"})
	if len(problems) != 2 || problems[0].Line != 3 || problems[0].Text != "10.1.2.3/24" || problems[1].Line != 4 || problems[1].Suggestion != "x.example:443" {
		t.Fatalf("%+v", problems)
	}
	_, problems = NewPolicy("everything", []string{"ok.example.com"})
	if len(problems) != 1 || problems[0].Code != ProblemMode {
		t.Fatalf("%+v", problems)
	}
	_, problems = NewPolicy(ModeList, nil)
	if len(problems) != 1 || problems[0].Code != ProblemEmpty {
		t.Fatalf("%+v", problems)
	}
	many := make([]string, MaxEntries+1)
	for i := range many {
		many[i] = "h" + strings.Repeat("x", i%7) + ".example.com:" + string(rune('1'+i%9))
	}
	_, problems = NewPolicy(ModeList, many)
	if len(problems) != 1 || problems[0].Code != ProblemTooMany {
		t.Fatalf("%+v", problems)
	}
}

// Open covers what is asked for on a local network as on the internet
// (2026-12-12); the entries of an open policy from before add nothing to it.
func TestPolicyCoversARequest(t *testing.T) {
	list, _ := NewPolicy(ModeList, []string{"*.example.com:443", "db.corp:3306", "10.20.0.0/16:5432", "93.184.215.0/24"})
	open, _ := NewPolicy(ModeOpen, []string{"10.1.0.0/16:3306"})
	plain, _ := NewPolicy(ModeOpen, nil)
	for _, c := range []struct {
		request    string
		list, open bool
	}{
		{"api.example.com:443", true, true},
		{"example.com:443", true, true},
		{"*.example.com:443", true, true},
		{"api.example.com:80", false, true},
		{"api.example.com", false, true},
		{"db.corp:3306", true, true},
		{"*.corp:3306", false, true},
		{"10.20.3.4:5432", true, true},
		{"10.20.0.0/24:5432", true, true},
		{"10.0.0.0/8:5432", false, true},
		{"10.1.2.3:3306", false, true},
		{"192.168.75.254:9100", false, true},
		{"192.168.75.0/24", false, true},
		{"100.64.0.0/10", false, true}, // a cloud's metadata is in it, which the fence keeps out under both
		{"93.184.215.9:22", true, true},
		{"198.51.100.0/24", false, false},
		{"8.8.8.8:53", false, true},
		{"8.0.0.0/8", false, true},
		{"172.0.0.0/8", false, true},
	} {
		e, err := ParseEntry(c.request)
		if err != nil {
			if c.request == "198.51.100.0/24" {
				continue // documentation range: never reached, so never requested
			}
			t.Fatalf("%q: %v", c.request, err)
		}
		if got := list.Covers(e); got != c.list {
			t.Errorf("list covers %q: %v", c.request, got)
		}
		if got := open.Covers(e); got != c.open {
			t.Errorf("open covers %q: %v", c.request, got)
		}
		if got := plain.Covers(e); got != c.open {
			t.Errorf("plain open covers %q: %v", c.request, got)
		}
	}
	// What lies wholly where nothing is reached is never covered: no entry
	// reads so, and one made by hand is not covered by open either.
	nowhere := Entry{Text: "169.254.0.0/16", Prefix: netip.MustParsePrefix("169.254.0.0/16")}
	if plain.Covers(nowhere) || open.Covers(nowhere) {
		t.Error("open covers what is never reached")
	}
}

func TestPlaceOf(t *testing.T) {
	for _, c := range []struct {
		addr string
		want Place
	}{
		{"8.8.8.8", PlacePublic},
		{"104.20.23.154", PlacePublic},
		{"10.1.2.3", PlaceInside},
		{"172.16.0.1", PlaceInside},
		{"172.32.0.1", PlacePublic},
		{"192.168.75.249", PlaceInside},
		{"100.64.0.1", PlaceInside},
		{"100.100.100.200", PlaceNowhere},
		{"127.0.0.1", PlaceNowhere},
		{"169.254.169.254", PlaceNowhere},
		{"168.63.129.16", PlaceNowhere},
		{"0.0.0.0", PlaceNowhere},
		{"255.255.255.255", PlaceNowhere},
		{"::ffff:10.0.0.1", PlaceInside},
		{"64:ff9b::a9fe:a9fe", PlaceNowhere},
		{"2002:0808:0808::1", PlacePublic},
		{"fe80::1", PlaceNowhere},
	} {
		if got := PlaceOf(netip.MustParseAddr(c.addr)); got != c.want {
			t.Errorf("%s: %v, want %v", c.addr, got, c.want)
		}
	}
}
