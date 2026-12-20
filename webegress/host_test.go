package webegress

import (
	"fmt"
	"net/netip"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// olderReads restates what webegress.ParsePolicy of r105 (77e8fe02, the
// runner) and r106 (320bc4f5, the gateway) take: a mode of list or open; at
// most 64 entries, a list at least one; each entry one that ParseEntry reads,
// as ParseEntry spells it (its grammar is theirs: this change leaves it as it
// was); in the order of their text, each once. On 2026-12-12 the strings of
// TestHostPortsTravelAsNamesThatOlderPartsRead were fed to those two programs
// themselves, built from git archives of the two commits, and both read every
// one and gave it back the same (pogo/docs/design/web-services-egress.md §3.4).
func olderReads(text string) error {
	fields := strings.Fields(text)
	if len(fields) == 0 || fields[0] != ModeList && fields[0] != ModeOpen {
		return fmt.Errorf("mode")
	}
	entries := fields[1:]
	if len(entries) > 64 || fields[0] == ModeList && len(entries) == 0 {
		return fmt.Errorf("%d entries", len(entries))
	}
	for i, field := range entries {
		e, err := ParseEntry(field)
		if err != nil || e.Text != field {
			return fmt.Errorf("%q: %v", field, err)
		}
		if i > 0 && strings.Compare(entries[i-1], field) >= 0 {
			return fmt.Errorf("%q is out of order", field)
		}
	}
	if strings.Join(fields, " ") != text {
		return fmt.Errorf("spacing")
	}
	return nil
}

// A port of this machine travels as an entry of a name that never resolves, so
// that a runner or a gateway from before reads the policy, and the port adds
// nothing there. Both modes keep the ports; the strings are pinned: a change of
// them is a change of what older parts are sent.
func TestHostPortsTravelAsNamesThatOlderPartsRead(t *testing.T) {
	many := make([]string, 0, MaxEntries-MaxHostPorts)
	for i := range MaxEntries - MaxHostPorts {
		many = append(many, "h"+strconv.Itoa(i)+".example.com:443")
	}
	sixteen := strings.Fields("1 22 80 443 1000 3306 5432 6379 8080 9000 9100 9200 10000 27017 50000 65535")
	for _, c := range []struct {
		mode         string
		lines, ports []string
		want         string
		hostPorts    []uint16
	}{
		{ModeList, []string{"api.example.com:443", "10.20.1.5:5432"}, []string{"9200", "9100"}, "list 10.20.1.5:5432 api.example.com:443 pogo-host.invalid:9100 pogo-host.invalid:9200", []uint16{9100, 9200}},
		{ModeList, nil, []string{"9100"}, "list pogo-host.invalid:9100", []uint16{9100}},
		{ModeOpen, nil, []string{"9100", "9200"}, "open pogo-host.invalid:9100 pogo-host.invalid:9200", []uint16{9100, 9200}},
		// Open keeps no list (2026-12-12), and keeps the ports.
		{ModeOpen, []string{"10.1.0.0/16"}, []string{"5432", "9100", "9200"}, "open pogo-host.invalid:5432 pogo-host.invalid:9100 pogo-host.invalid:9200", []uint16{5432, 9100, 9200}},
		// In the order of the text, as before: "1" < "22" < "65535" < "pogo.…".
		{ModeList, []string{"zzz.example.com", "aaa.example.com", "pogo.example.com:80"}, []string{"65535", "1", "22", "022"}, "list aaa.example.com pogo-host.invalid:1 pogo-host.invalid:22 pogo-host.invalid:65535 pogo.example.com:80 zzz.example.com", []uint16{1, 22, 65535}},
		{ModeOpen, nil, nil, "open", []uint16{}},
		{ModeList, many, sixteen, "", []uint16{1, 22, 80, 443, 1000, 3306, 5432, 6379, 8080, 9000, 9100, 9200, 10000, 27017, 50000, 65535}},
	} {
		p, problems := NewApproval(c.mode, c.lines, c.ports)
		if len(problems) > 0 {
			t.Fatalf("%v: %+v", c.ports, problems)
		}
		text := p.String()
		if c.want != "" && text != c.want {
			t.Errorf("%q, want %q", text, c.want)
		}
		if err := olderReads(text); err != nil {
			t.Errorf("%q would not be read by a runner or gateway from before: %v", text, err)
		}
		for _, field := range strings.Fields(text)[1:] {
			if e, _ := ParseEntry(field); strings.HasPrefix(field, HostName) && !(e.IsName() && e.Host == HostName && !e.Suffix && e.Low == e.High) {
				t.Errorf("%q is not a plain name entry", field)
			}
		}
		back, err := ParsePolicy(text)
		if err != nil || back.String() != text || !slices.Equal(back.HostPorts(), c.hostPorts) || !slices.Equal(p.HostPorts(), c.hostPorts) {
			t.Errorf("%q: %v, ports %v %v, want %v", text, err, back.HostPorts(), p.HostPorts(), c.hostPorts)
		}
		for _, line := range back.Lines() {
			if strings.Contains(line, HostName) {
				t.Errorf("%q is said as a line of the list", line)
			}
		}
	}
	if HostPortEntry(9100).Text != "pogo-host.invalid:9100" || !strings.HasSuffix(HostName, ".invalid") {
		t.Error("the name that never resolves")
	}
}

func TestNewApprovalSaysWhatIsWrongWithAPort(t *testing.T) {
	problem := func(code string, line int, text string) Problem {
		return Problem{Line: line, Text: text, Code: code, Field: FieldHostPorts}
	}
	strip := func(problems []Problem) []Problem {
		out := slices.Clone(problems)
		for i := range out {
			out[i].Message = ""
		}
		return out
	}
	for _, c := range []struct {
		ports []string
		want  []Problem
	}{
		{[]string{"9100", "", "nine", "9100-9200", " 9100 - 9200 ", "0", "65536", "123456", "19770"}, []Problem{
			problem(ProblemHostPort, 3, "nine"), problem(ProblemHostPortRange, 4, "9100-9200"), problem(ProblemHostPortRange, 5, "9100 - 9200"),
			problem(ProblemHostPortBound, 6, "0"), problem(ProblemHostPortBound, 7, "65536"), problem(ProblemHostPortBound, 8, "123456"), problem(ProblemPlatformPort, 9, "19770"),
		}},
		{[]string{"19771", "2375", "2376", "9100/tcp", "9100,9200", "-1", ":9100", "９１００"}, []Problem{
			problem(ProblemPlatformPort, 1, "19771"), problem(ProblemPlatformPort, 2, "2375"), problem(ProblemPlatformPort, 3, "2376"),
			problem(ProblemHostPort, 4, "9100/tcp"), problem(ProblemHostPort, 5, "9100,9200"), problem(ProblemHostPort, 6, "-1"), problem(ProblemHostPort, 7, ":9100"), problem(ProblemHostPort, 8, "９１００"),
		}},
	} {
		if _, problems := NewApproval(ModeList, []string{"api.example.com:443"}, c.ports); !slices.Equal(strip(problems), c.want) {
			t.Errorf("%q:\n%+v\nwant\n%+v", c.ports, strip(problems), c.want)
		}
	}
	// The platform's ports are named in what is said of them.
	if _, problems := NewApproval(ModeList, nil, []string{"19770"}); len(problems) != 1 || !strings.Contains(problems[0].Message, "19770") {
		t.Errorf("%+v", problems)
	}
	// Each once, whatever way it is written; at most sixteen, with a list of
	// at most 64 entries, the ports among them.
	p, problems := NewApproval(ModeList, nil, []string{"9100", "09100", " 9100 ", "000009100"})
	if len(problems) != 0 || p.String() != "list pogo-host.invalid:9100" {
		t.Errorf("%q %+v", p, problems)
	}
	seventeen := make([]string, MaxHostPorts+1)
	for i := range seventeen {
		seventeen[i] = strconv.Itoa(9100 + i)
	}
	if _, problems := NewApproval(ModeOpen, nil, seventeen); len(problems) != 1 || problems[0].Code != ProblemTooManyPorts || problems[0].Field != FieldHostPorts || problems[0].Line != 0 {
		t.Errorf("%+v", problems)
	}
	if _, problems := NewApproval(ModeOpen, nil, append(seventeen[:MaxHostPorts], "9100")); len(problems) != 0 {
		t.Errorf("sixteen and one again: %+v", problems)
	}
	list := make([]string, MaxEntries-2)
	for i := range list {
		list[i] = "h" + strconv.Itoa(i) + ".example.com"
	}
	if _, problems := NewApproval(ModeList, list, []string{"9100", "9200"}); len(problems) != 0 {
		t.Errorf("64 with the ports: %+v", problems)
	}
	if _, problems := NewApproval(ModeList, list, []string{"9100", "9200", "9300"}); len(problems) != 1 || problems[0].Code != ProblemTooMany || problems[0].Field != "" {
		t.Errorf("65 with the ports: %+v", problems)
	}
}

// The list never names the machine itself: its ports have their own field. A
// list may be no more than ports of this machine; one with neither is empty.
func TestNewApprovalKeepsTheListAndThePortsApart(t *testing.T) {
	for _, line := range []string{"pogo-host.invalid:9100", "POGO-HOST.INVALID.:9100", "pogo-host.invalid", "*.pogo-host.invalid:9100", "pogo-host.invalid:9100-9200"} {
		_, problems := NewApproval(ModeList, []string{"api.example.com:443", line}, nil)
		if len(problems) != 1 || problems[0].Code != ProblemHostName || problems[0].Line != 2 || problems[0].Field != "" {
			t.Errorf("%q: %+v", line, problems)
		}
	}
	if p, problems := NewApproval(ModeList, nil, []string{"", "9100"}); len(problems) != 0 || p.String() != "list pogo-host.invalid:9100" || len(p.Lines()) != 0 {
		t.Errorf("%q %+v", p, problems)
	}
	for _, ports := range [][]string{nil, {"", "  "}} {
		if _, problems := NewApproval(ModeList, []string{" "}, ports); len(problems) != 1 || problems[0].Code != ProblemEmpty {
			t.Errorf("%q: %+v", ports, problems)
		}
	}
	if _, problems := NewApproval("off", nil, []string{"9100"}); len(problems) != 1 || problems[0].Code != ProblemMode {
		t.Errorf("%+v", problems)
	}
	// Open needs no list, and a list there is not read.
	if p, problems := NewApproval(ModeOpen, []string{"nonsense:0"}, nil); len(problems) != 0 || p.String() != "open" {
		t.Errorf("%q %+v", p, problems)
	}
}

// An entry of the name is a port of this machine and nothing else: it gives no
// name to look up or to connect for, and is no line of the list. What a
// manifest asks for of it is covered by that port alone, under either mode.
func TestHostEntriesAreNoNames(t *testing.T) {
	list, _ := ParsePolicy("list *.invalid:9100 api.example.com:443 pogo-host.invalid:9100")
	open, _ := ParsePolicy("open pogo-host.invalid:9100")
	only, _ := ParsePolicy("list pogo-host.invalid:9100")
	for _, p := range []Policy{only, open} {
		if p.NameAllowsPort(HostName, 9100) || !p.HostPortAllows(9100) || p.HostPortAllows(9200) || p.AddrAllows(netip.MustParseAddr("192.168.75.249"), 9100) {
			t.Errorf("%s", p)
		}
		for _, e := range p.Entries {
			if e.IsHostPort() && e.MatchesName(HostName) {
				t.Errorf("%s: %q matches its name", p, e.Text)
			}
		}
	}
	if !list.AllowsName("x.invalid") || !list.AllowsName(HostName) || list.NameAllowsPort("pogo-host.invalid", 443) {
		t.Error("a suffix the administrator wrote is a name as any other")
	}
	if only.AllowsName(HostName) || only.AllowsName("api.example.com") {
		t.Error("a list of ports answers for no name")
	}
	if !slices.Equal(list.Lines(), []string{"*.invalid:9100", "api.example.com:443"}) || !slices.Equal(list.HostPorts(), []uint16{9100}) || len(open.Lines()) != 0 {
		t.Errorf("%q %v %q", list.Lines(), list.HostPorts(), open.Lines())
	}
	plain, _ := ParsePolicy("open")
	for _, c := range []struct {
		request          string
		list, open, none bool
	}{
		{"pogo-host.invalid:9100", true, true, false},
		{"pogo-host.invalid:9200", false, false, false},
		{"pogo-host.invalid", false, false, false},
		{"*.pogo-host.invalid:9100", false, false, false},
		{"api.example.com:443", true, true, true},
	} {
		e, err := ParseEntry(c.request)
		if err != nil {
			t.Fatal(err)
		}
		if list.Covers(e) != c.list || open.Covers(e) != c.open || plain.Covers(e) != c.none {
			t.Errorf("%q: %v %v %v", c.request, list.Covers(e), open.Covers(e), plain.Covers(e))
		}
	}
	if !IsPlatformPort(19770) || !IsPlatformPort(19771) || !IsPlatformPort(2375) || !IsPlatformPort(2376) || IsPlatformPort(9100) || IsPlatformPort(0) {
		t.Error("the platform's ports")
	}
	ports := PlatformPorts()
	ports[0] = 9100
	if IsPlatformPort(9100) {
		t.Error("PlatformPorts gives its own")
	}
	// The pages name them too (the dialog's hint and what it says of one); the
	// preflight of w_deploy holds its own list to this one.
	if page, err := os.ReadFile("../web/ui/src/components/web-services/egress.ts"); err == nil && !strings.Contains(string(page), "PLATFORM_PORTS = [19770, 19771, 2375, 2376] as const") {
		t.Error("the pages name other ports of the platform")
	}
}
