package webegress

import (
	"fmt"
	"net/netip"
	"slices"
	"strings"
)

// Modes of a service that reaches outside. A service that does not reach
// outside has no policy at all.
const (
	// ModeList: the entries, and nothing else; a local network only where an
	// address entry names it.
	ModeList = "list"
	// ModeOpen: any address, public or on a local network, on any port. The
	// gateway's fence is the same as ever: this machine, the installation's
	// own networks and PlaceNowhere stay out of reach. Its entries, which a
	// policy from before 2026-12-12 may have, add nothing now, but for the
	// ports of this machine (host.go), which either mode may have.
	ModeOpen = "open"
	// ModeOff is said by pages and the host for a service without a policy. It
	// is never part of one.
	ModeOff = "off"
)

// Policy is what a service may reach. Its entries are in the order of their
// text, each once; the ports of this machine are among them (HostPorts).
type Policy struct {
	Mode    string
	Entries []Entry
}

// NewPolicy reads a policy's entries, a line an entry; blank lines are
// skipped. Every line that cannot be read is a problem, and with any the
// policy is not to be kept. What an administrator approves is read by
// NewApproval, which keeps the ports of this machine apart from the list.
func NewPolicy(mode string, lines []string) (Policy, []Problem) {
	var problems []Problem
	if mode != ModeList && mode != ModeOpen {
		problems = append(problems, Problem{Code: ProblemMode, Message: "the mode is list or open"})
	}
	p := Policy{Mode: mode}
	count := 0
	for i, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		count++
		e, err := ParseEntry(line)
		if err != nil {
			problem := err.(*EntryError).Problem
			problem.Line, problem.Text = i+1, line
			problems = append(problems, problem)
			continue
		}
		p.Entries = append(p.Entries, e)
	}
	if count > MaxEntries {
		problems = append(problems, Problem{Code: ProblemTooMany, Message: fmt.Sprintf("a service may have at most %d entries", MaxEntries)})
	}
	if mode == ModeList && count == 0 {
		problems = append(problems, Problem{Code: ProblemEmpty, Message: "a list needs at least one entry"})
	}
	p.tidy()
	return p, problems
}

func (p *Policy) tidy() {
	slices.SortFunc(p.Entries, func(a, b Entry) int { return strings.Compare(a.Text, b.Text) })
	p.Entries = slices.CompactFunc(p.Entries, func(a, b Entry) bool { return a.Text == b.Text })
}

// String is the policy in one line, the same for every policy that allows the
// same: the mode, then the entries, the ports of this machine among them. It
// is how the host gives it to the runner and the runner to the gateway, and a
// runner or a gateway from before 2026-12-12 reads it too (host.go).
func (p Policy) String() string {
	if len(p.Entries) == 0 {
		return p.Mode
	}
	texts := make([]string, len(p.Entries))
	for i, e := range p.Entries {
		texts[i] = e.Text
	}
	return p.Mode + " " + strings.Join(texts, " ")
}

// Lines are the entries' texts as the list says them: the ports of this
// machine are said apart (HostPorts).
func (p Policy) Lines() []string {
	lines := []string{}
	for _, e := range p.Entries {
		if !e.IsHostPort() {
			lines = append(lines, e.Text)
		}
	}
	return lines
}

// HostPorts are the ports of this machine that the policy names, in order.
func (p Policy) HostPorts() []uint16 {
	ports := []uint16{}
	for _, e := range p.Entries {
		if e.IsHostPort() {
			ports = append(ports, e.Low)
		}
	}
	slices.Sort(ports)
	return ports
}

// HostPortAllows reports a port of this machine that the policy names. The
// gateway still never connects to one of PlatformPorts.
func (p Policy) HostPortAllows(port uint16) bool {
	return slices.ContainsFunc(p.Entries, func(e Entry) bool { return e.IsHostPort() && e.Low == port })
}

// ParsePolicy reads String's form. Anything amiss is an error: it is written by
// a program, never by hand.
func ParsePolicy(text string) (Policy, error) {
	fields := strings.Fields(text)
	if len(fields) == 0 {
		return Policy{}, fmt.Errorf("egress policy is empty")
	}
	p, problems := NewPolicy(fields[0], fields[1:])
	if len(problems) > 0 {
		return Policy{}, fmt.Errorf("egress policy: %s", problems[0].Message)
	}
	if p.String() != strings.Join(fields, " ") {
		return Policy{}, fmt.Errorf("egress policy is not in its usual form")
	}
	return p, nil
}

// Covers reports whether the policy lets through all that a requested entry
// asks for: a manifest's network.egress is a request, and a page says which of
// its entries are not allowed yet. ModeOpen covers a name, and an address or
// range anywhere, public or on a local network, that is not wholly where
// nothing is reached. Under either mode, what the fence keeps from every
// service is no part of what a policy says; a port of this machine is covered
// by that port only.
func (p Policy) Covers(requested Entry) bool {
	if requested.OfHostName() {
		return requested.IsHostPort() && p.HostPortAllows(requested.Low)
	}
	if p.Mode == ModeOpen && (requested.IsName() || !nowhereWhole(requested.Prefix)) {
		return true
	}
	return slices.ContainsFunc(p.Entries, func(e Entry) bool { return !e.OfHostName() && e.covers(requested) })
}

// AllowsName reports a name the gateway answers for: under ModeOpen any, and
// otherwise one that a name entry allows on some port.
func (p Policy) AllowsName(name string) bool {
	return p.Mode == ModeOpen || slices.ContainsFunc(p.Entries, func(e Entry) bool { return e.MatchesName(name) })
}

// NameAllowsPort reports a name that an entry allows on a port.
func (p Policy) NameAllowsPort(name string, port uint16) bool {
	return slices.ContainsFunc(p.Entries, func(e Entry) bool { return e.MatchesName(name) && e.MatchesPort(port) })
}

// AddrAllows reports an address and port that an address entry allows.
func (p Policy) AddrAllows(a netip.Addr, port uint16) bool {
	return slices.ContainsFunc(p.Entries, func(e Entry) bool { return e.MatchesAddr(a) && e.MatchesPort(port) })
}

// AddrListed reports an address that an address entry names, on any port: a
// local address the gateway may give in an answer under a list.
func (p Policy) AddrListed(a netip.Addr) bool {
	return slices.ContainsFunc(p.Entries, func(e Entry) bool { return e.MatchesAddr(a) })
}
