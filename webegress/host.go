package webegress

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// The ports of this machine (the user's request of 2026-12-12): an
// administrator may let a service reach programs on the machine Pogo runs on,
// a port at a time, at this machine's own addresses: those of its interfaces,
// which the egress gateway is told as the /32 networks of its -forbid. All
// else that the gateway keeps from every service stays out of reach: the
// installation's networks, Docker Desktop's names for the host (through them a
// container reaches what listens on the host's loopback, which is more than
// its addresses), the gateway's own networks, the website pool, and what is
// never reached (PlaceOf). A platform port is never reached at all.
//
// Such a port travels in a policy as an entry of a name that never resolves:
// HostName and the port, "pogo-host.invalid:9100". A runner or a gateway from
// before reads it as one more name of a list, which it never reaches: the
// policy still reads there, and the port adds nothing (it fails closed).

// HostName stands for this machine's own addresses in a policy. The top level
// domain ".invalid" is reserved and never resolves (RFC 2606, RFC 6761).
const HostName = "pogo-host.invalid"

// MaxHostPorts is as many ports of this machine as a service may reach.
const MaxHostPorts = 16

// FieldHostPorts is the Field of a problem with the ports of this machine.
const FieldHostPorts = "host_ports"

// platformPorts are the ports of this machine that no service ever reaches,
// whatever its policy says: Pogo's gateway (19770) and its LAN preview
// (19771), and Docker's API (2375, 2376). The preflight of w_deploy/managed-web
// refuses an installation with the egress gateway that publishes any other
// port of this machine, so that a port of the platform is one of these.
var platformPorts = []uint16{2375, 2376, 19770, 19771}

// PlatformPorts are the ports of this machine that no service ever reaches.
func PlatformPorts() []uint16 { return slices.Clone(platformPorts) }

// IsPlatformPort reports one of them.
func IsPlatformPort(port uint16) bool { return slices.Contains(platformPorts, port) }

// HostPortEntry is the entry that carries a port of this machine.
func HostPortEntry(port uint16) Entry {
	e := Entry{Host: HostName, Low: port, High: port}
	e.Text = e.spell()
	return e
}

// IsHostPort reports an entry that carries a port of this machine: HostName
// and a single port.
func (e Entry) IsHostPort() bool {
	return e.Host == HostName && !e.Suffix && e.Low != 0 && e.Low == e.High
}

// OfHostName reports an entry of HostName in any form. It is never a name
// that a service may look up or reach by its name.
func (e Entry) OfHostName() bool { return e.Host == HostName }

// ParseHostPort reads one port of this machine as an administrator wrote it:
// a number from 1 to 65535 that is not one of PlatformPorts.
func ParseHostPort(text string) (uint16, error) {
	text = strings.TrimSpace(text)
	digits := func(s string) bool { return s != "" && strings.Trim(s, "0123456789") == "" }
	if low, high, isRange := strings.Cut(text, "-"); isRange && digits(strings.TrimSpace(low)) && digits(strings.TrimSpace(high)) {
		return 0, refuse(ProblemHostPortRange, "write the ports of this machine one at a time, a line each; a range is not taken", "")
	}
	if !digits(text) {
		return 0, refuse(ProblemHostPort, "a port of this machine is a number, such as 9100", "")
	}
	number := strings.TrimLeft(text, "0")
	n, err := strconv.Atoi(number)
	if err != nil || len(number) > 5 || n < 1 || n > 65535 {
		return 0, refuse(ProblemHostPortBound, "a port is a number from 1 to 65535", "")
	}
	if IsPlatformPort(uint16(n)) {
		return 0, refuse(ProblemPlatformPort, fmt.Sprintf("%d is a port of the platform, which no service ever reaches", n), "")
	}
	return uint16(n), nil
}

// NewApproval reads what an administrator approved: the mode; the list, a line
// an entry, of which none is kept under ModeOpen, as that reaches anywhere a
// list could name (2026-12-12); and the ports of this machine, a line a port,
// under either mode. The list may not name HostName: its ports have their own
// field. Every line that cannot be read is a problem, the ports' with
// FieldHostPorts; with any, the approval is not to be kept.
func NewApproval(mode string, lines, ports []string) (Policy, []Problem) {
	if mode == ModeOpen {
		lines = nil
	}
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
		if err == nil && e.OfHostName() {
			err = refuse(ProblemHostName, "this name stands for this machine: write its ports in their own field", "")
		}
		if err != nil {
			problem := err.(*EntryError).Problem
			problem.Line, problem.Text = i+1, line
			problems = append(problems, problem)
			continue
		}
		p.Entries = append(p.Entries, e)
	}
	given := map[uint16]bool{}
	for i, line := range ports {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		port, err := ParseHostPort(line)
		if err != nil {
			problem := err.(*EntryError).Problem
			problem.Line, problem.Text, problem.Field = i+1, line, FieldHostPorts
			problems = append(problems, problem)
			continue
		}
		if !given[port] {
			given[port] = true
			p.Entries = append(p.Entries, HostPortEntry(port))
		}
	}
	p.tidy()
	switch {
	case count > MaxEntries:
		problems = append(problems, Problem{Code: ProblemTooMany, Message: fmt.Sprintf("a service may have at most %d entries", MaxEntries)})
	case len(given) > MaxHostPorts:
		problems = append(problems, Problem{Code: ProblemTooManyPorts, Field: FieldHostPorts, Message: fmt.Sprintf("a service may reach at most %d ports of this machine", MaxHostPorts)})
	case len(p.Entries) > MaxEntries:
		// A runner reads a policy of so many entries at most, its ports among them.
		problems = append(problems, Problem{Code: ProblemTooMany, Message: fmt.Sprintf("a service may have at most %d entries, the ports of this machine among them", MaxEntries)})
	}
	if mode == ModeList && count == 0 && !hasText(ports) {
		problems = append(problems, Problem{Code: ProblemEmpty, Message: "a list needs at least one entry, or a port of this machine"})
	}
	return p, problems
}

// hasText reports a line with something on it.
func hasText(lines []string) bool {
	return slices.ContainsFunc(lines, func(line string) bool { return strings.TrimSpace(line) != "" })
}
