// Package webegress is what the host, the runner and the egress gateway agree
// on about a Web service reaching outside: how an allowlist is written, where
// an address is, and what the gateway is told and tells back
// (docs/design/web-services-egress.md).
package webegress

import (
	"fmt"
	"net/netip"
	"strconv"
	"strings"

	"golang.org/x/net/idna"
)

const (
	// MaxEntries is as many as a manifest may ask for (network.egress).
	MaxEntries     = 64
	MaxEntryLength = 300
	// minBits keeps a range from standing in for "anywhere": that is what
	// ModeOpen is for.
	minBits = 8
)

// Entry is one line of an allowlist: a name, a name and every name under it,
// an IPv4 address or range, each with a port, a range of ports, or any port.
type Entry struct {
	// Text is the entry as it is kept and shown, the same for every way of
	// writing it.
	Text string
	// Host is a name in lower case without a final dot, for a name; empty for
	// an address.
	Host string
	// Suffix: the name and every name under it ("*.example.com").
	Suffix bool
	// Prefix is the address or range, for an address; invalid for a name.
	Prefix netip.Prefix
	// Low and High are the ports, both zero for any port.
	Low, High uint16
}

// Problem is what is wrong with one line of an allowlist.
type Problem struct {
	Line int    `json:"line"` // from 1; 0 for the list as a whole
	Text string `json:"text,omitempty"`
	Code string `json:"code"`
	// Message is English, for logs and tools; a page says it in its own words
	// by the code.
	Message string `json:"message"`
	// Suggestion is the way to write it, where there is one.
	Suggestion string `json:"suggestion,omitempty"`
	// Field is FieldHostPorts for a line of the ports of this machine; empty
	// for one of the list, and for the whole.
	Field string `json:"field,omitempty"`
}

// Problem codes.
const (
	ProblemInvalid      = "ENTRY_INVALID"
	ProblemTooLong      = "ENTRY_TOO_LONG"
	ProblemScheme       = "ENTRY_SCHEME"        // "https://…": the name alone, and the port
	ProblemIPv6         = "ENTRY_IPV6"          // IPv4 only
	ProblemNotCanonical = "ENTRY_NOT_CANONICAL" // a range with host bits set
	ProblemTooBroad     = "ENTRY_TOO_BROAD"     // a range wider than /8
	ProblemNowhere      = "ENTRY_NOWHERE"       // never reached: loopback, link-local, metadata…
	ProblemPort         = "ENTRY_PORT"
	ProblemWildcard     = "ENTRY_WILDCARD" // "*" anywhere but in front
	ProblemTooMany      = "TOO_MANY_ENTRIES"
	ProblemEmpty        = "LIST_EMPTY"
	ProblemMode         = "MODE_INVALID"

	// Of the ports of this machine (host.go).
	ProblemHostName      = "ENTRY_HOST_NAME"        // HostName on the list: its ports have a field of their own
	ProblemHostPort      = "HOST_PORT_INVALID"      // not a port number
	ProblemHostPortRange = "HOST_PORT_RANGE"        // a range: one at a time
	ProblemHostPortBound = "HOST_PORT_OUT_OF_RANGE" // not from 1 to 65535
	ProblemPlatformPort  = "HOST_PORT_PLATFORM"     // one of PlatformPorts
	ProblemTooManyPorts  = "TOO_MANY_HOST_PORTS"
)

// EntryError is a line that cannot be read.
type EntryError struct{ Problem }

func (e *EntryError) Error() string { return e.Message }

func refuse(code, message, suggestion string) error {
	return &EntryError{Problem{Code: code, Message: message, Suggestion: suggestion}}
}

// ParseEntry reads one line. Names are taken in any case and in Unicode, and
// kept in their ASCII form.
func ParseEntry(text string) (Entry, error) {
	text = strings.TrimSpace(text)
	if len(text) > MaxEntryLength {
		return Entry{}, refuse(ProblemTooLong, fmt.Sprintf("an entry has at most %d characters", MaxEntryLength), "")
	}
	if text == "" || strings.ContainsAny(text, " \t\r\n\x00,;") {
		return Entry{}, refuse(ProblemInvalid, "an entry is a name, an IPv4 address or range, with or without :port", "")
	}
	if scheme, rest, found := strings.Cut(text, "://"); found {
		host, _, _ := strings.Cut(rest, "/")
		hint := host
		if hint != "" && !strings.Contains(hint, ":") {
			if port, known := map[string]string{"https": ":443", "http": ":80", "wss": ":443", "ws": ":80"}[strings.ToLower(scheme)]; known {
				hint += port
			}
		}
		return Entry{}, refuse(ProblemScheme, "write the name and the port, without the scheme or a path", hint)
	}
	if strings.HasPrefix(text, "[") || strings.Count(text, ":") > 1 {
		return Entry{}, refuse(ProblemIPv6, "IPv6 addresses are not supported; services reach outside over IPv4", "")
	}
	host, ports, hasPort := strings.Cut(text, ":")
	var e Entry
	if hasPort {
		low, high, err := parsePorts(ports)
		if err != nil {
			return Entry{}, err
		}
		e.Low, e.High = low, high
	}
	if err := e.parseHost(host); err != nil {
		return Entry{}, err
	}
	e.Text = e.spell()
	return e, nil
}

func parsePorts(text string) (uint16, uint16, error) {
	bad := refuse(ProblemPort, "a port is a number from 1 to 65535, or two of them for a range (8000-8100)", "")
	lowText, highText, isRange := strings.Cut(text, "-")
	number := func(s string) (uint16, bool) {
		if s == "" || len(s) > 5 || strings.TrimLeft(s, "0123456789") != "" {
			return 0, false
		}
		n, err := strconv.Atoi(s)
		return uint16(n), err == nil && n >= 1 && n <= 65535
	}
	low, ok := number(lowText)
	if !ok {
		return 0, 0, bad
	}
	high := low
	if isRange {
		if high, ok = number(highText); !ok || high < low {
			return 0, 0, bad
		}
	}
	return low, high, nil
}

func (e *Entry) parseHost(host string) error {
	if host == "" {
		return refuse(ProblemInvalid, "an entry needs a name or an address", "")
	}
	if address, bits, isRange := strings.Cut(host, "/"); isRange || looksLikeAddress(host) {
		a, err := netip.ParseAddr(address)
		if err != nil || !a.Is4() {
			if err == nil {
				return refuse(ProblemIPv6, "IPv6 addresses are not supported; services reach outside over IPv4", "")
			}
			return refuse(ProblemInvalid, "this is not an IPv4 address", "")
		}
		size := 32
		if isRange {
			if size, err = strconv.Atoi(bits); err != nil || bits != strconv.Itoa(size) || size < 0 || size > 32 {
				return refuse(ProblemInvalid, "a range is written as an address and a size from 8 to 32, such as 10.20.0.0/16", "")
			}
		}
		prefix := netip.PrefixFrom(a, size)
		if size < minBits {
			return refuse(ProblemTooBroad, "a range may be at most a /8; to reach any address, allow the service the internet and local networks instead", "")
		}
		if masked := prefix.Masked(); masked != prefix {
			return refuse(ProblemNotCanonical, "a range starts at its first address", e.withPorts(spellPrefix(masked)))
		}
		if nowhereWhole(prefix) {
			return refuse(ProblemNowhere, "nothing there may be reached: it is this machine, link-local, a cloud's metadata or a reserved range", "")
		}
		e.Prefix = prefix
		return nil
	}
	name, suffix := strings.CutPrefix(host, "*.")
	if strings.Contains(name, "*") {
		return refuse(ProblemWildcard, "a * stands only in front, for a name and every name under it, such as *.example.com", "")
	}
	name = strings.TrimSuffix(name, ".")
	// Lookup's rules refuse "_", which names on a local network have.
	ascii, err := strings.ToLower(name), error(nil)
	if strings.IndexFunc(name, func(r rune) bool { return r >= 0x80 }) >= 0 {
		ascii, err = idna.Lookup.ToASCII(name)
	}
	if err != nil || !validName(ascii) {
		return refuse(ProblemInvalid, "this is not a host name", "")
	}
	e.Host, e.Suffix = ascii, suffix
	return nil
}

// looksLikeAddress is a host of digits and dots only: never a name here, and
// so not taken for one when it is not a good address.
func looksLikeAddress(host string) bool {
	return strings.Trim(host, "0123456789.") == ""
}

func validName(name string) bool {
	if name == "" || len(name) > 253 {
		return false
	}
	for _, label := range strings.Split(name, ".") {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, c := range []byte(label) {
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
				return false
			}
		}
	}
	return true
}

func spellPrefix(p netip.Prefix) string {
	if p.Bits() == 32 {
		return p.Addr().String()
	}
	return p.String()
}

func (e Entry) withPorts(host string) string {
	switch {
	case e.Low == 0:
		return host
	case e.Low == e.High:
		return host + ":" + strconv.Itoa(int(e.Low))
	default:
		return host + ":" + strconv.Itoa(int(e.Low)) + "-" + strconv.Itoa(int(e.High))
	}
}

func (e Entry) spell() string {
	if e.IsName() {
		if e.Suffix {
			return e.withPorts("*." + e.Host)
		}
		return e.withPorts(e.Host)
	}
	return e.withPorts(spellPrefix(e.Prefix))
}

// IsName reports an entry of a name rather than of an address.
func (e Entry) IsName() bool { return e.Host != "" }

// MatchesName reports a name this entry allows: lower case, without a final
// dot. An entry of HostName allows no name: it is a port of this machine.
func (e Entry) MatchesName(name string) bool {
	return e.IsName() && !e.OfHostName() && (name == e.Host || e.Suffix && strings.HasSuffix(name, "."+e.Host))
}

// MatchesAddr reports an address this entry allows.
func (e Entry) MatchesAddr(a netip.Addr) bool {
	return !e.IsName() && e.Prefix.Contains(a.Unmap())
}

// MatchesPort reports a port this entry allows.
func (e Entry) MatchesPort(port uint16) bool {
	return e.Low == 0 || port >= e.Low && port <= e.High
}

// covers reports whether everything other allows, this entry allows too.
func (e Entry) covers(other Entry) bool {
	if e.Low != 0 && (other.Low == 0 || other.Low < e.Low || other.High > e.High) {
		return false
	}
	if other.IsName() {
		return e.IsName() && (e.Host == other.Host && (e.Suffix || !other.Suffix) || e.Suffix && strings.HasSuffix(other.Host, "."+e.Host))
	}
	return !e.IsName() && e.Prefix.Bits() <= other.Prefix.Bits() && e.Prefix.Contains(other.Prefix.Addr())
}
