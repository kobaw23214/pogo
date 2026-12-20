package webegress

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	api "github.com/yosukeno/pogo/webegress"
)

// Chain is the gateway's own chain in the nat table. It is emptied and filled
// again on every setup, so that a setup can be run any number of times.
const Chain = "POGO-EGRESS"

const setupStepTimeout = 10 * time.Second

// SetupOptions are what a setup is asked to do.
type SetupOptions struct {
	// Pool is the website pool: what comes from it is the services'.
	Pool netip.Prefix
	// OutGateway, if valid, is where the default route is to go: the gateway's
	// own way out, which Docker before 28 may have moved to a service's
	// network.
	OutGateway netip.Addr

	// For tests.
	run        func(ctx context.Context, name string, args ...string) ([]byte, error)
	interfaces func() ([]setupInterface, error)
	announce   func(name string, address netip.Addr) error
}

// setupInterface is an interface and the IPv4 addresses on it, with the
// lengths of their networks.
type setupInterface struct {
	name      string
	addresses []netip.Prefix
}

// SetupReport says what a setup did, for the runner and whoever reads its
// output.
type SetupReport struct {
	// Iptables is the command that the rules were put in place with.
	Iptables string   `json:"iptables"`
	Chain    string   `json:"chain"`
	Rules    []string `json:"rules"`
	// Hooked: the jump to Chain was put at the head of PREROUTING now; false if
	// it was there.
	Hooked    bool           `json:"hooked"`
	Addresses []SetupAddress `json:"addresses"`
	Route     *SetupRoute    `json:"route,omitempty"`
	// Announced counts the addresses told to their networks again (announceARP).
	Announced int `json:"announced"`
}

// SetupAddress is the first address of an egress network, which the
// gateway answers at in the services' stead.
type SetupAddress struct {
	Interface string `json:"interface"`
	Address   string `json:"address"`
	Added     bool   `json:"added"` // false if it was there
}

// SetupRoute is the default route that a setup put in place.
type SetupRoute struct {
	Via       string `json:"via"`
	Interface string `json:"interface"`
}

// StepError is a step of a setup that failed: the command, and what it said.
type StepError struct {
	Step   string
	Output string
	Err    error
	// probe: it was the first step, which changes nothing.
	probe bool
}

func (e *StepError) Error() string {
	text := e.Step + ": " + e.Err.Error()
	if out := strings.TrimSpace(e.Output); out != "" {
		text += ": " + strings.Join(strings.Fields(out), " ")
	}
	return text
}

func (e *StepError) Unwrap() error { return e.Err }

// backendMissing reports a failure that says the kind of tables that iptables
// writes is not there, or iptables itself is not: the other kind may be.
var backendMissing = regexp.MustCompile(`(?i)nf_tables|nftables|protocol not supported|could not fetch rule set|can't initialize|table does not exist|failed to initialize|not supported|address family not supported`)

func (e *StepError) otherBackend() bool {
	return e.probe || errors.Is(e.Err, exec.ErrNotFound) || backendMissing.MatchString(e.Output)
}

// Setup gives the gateway's network namespace what the gateway needs, and
// cannot do without NET_ADMIN: the rules that bring it what services send,
// the first address of each egress network it is on, and its default route.
// Each step leaves what is already as it should be, so it may be run again
// whenever the gateway may have lost any of it.
func Setup(ctx context.Context, o SetupOptions) (SetupReport, error) {
	if err := CheckPool(o.Pool); err != nil {
		return SetupReport{}, err
	}
	if o.OutGateway.IsValid() && (!o.OutGateway.Is4() || o.Pool.Contains(o.OutGateway) || api.PlaceOf(o.OutGateway) == api.PlaceNowhere) {
		return SetupReport{}, errors.New("-out-gateway must be an IPv4 address outside the website pool")
	}
	if o.run == nil {
		o.run = runCommand
	}
	if o.interfaces == nil {
		o.interfaces = setupInterfaces
	}
	if o.announce == nil {
		o.announce = announceARP
	}
	report := SetupReport{Chain: Chain, Addresses: []SetupAddress{}}
	for _, rule := range redirectRules(o.Pool) {
		report.Rules = append(report.Rules, strings.Join(rule, " "))
	}
	var err error
	if report.Iptables, report.Hooked, err = installRules(ctx, o.run, o.Pool); err != nil {
		return report, err
	}
	interfaces, err := o.interfaces()
	if err != nil {
		return report, fmt.Errorf("the interfaces cannot be read: %w", err)
	}
	for _, i := range interfaces {
		done := map[netip.Prefix]bool{}
		for _, p := range i.addresses {
			network := p.Masked()
			if !p.Addr().Is4() || !o.Pool.Contains(p.Addr()) || p.Bits() > 30 || done[network] {
				continue
			}
			done[network] = true
			first := network.Addr().Next()
			added := false
			if !slices.ContainsFunc(i.addresses, func(q netip.Prefix) bool { return q.Addr() == first }) {
				address := netip.PrefixFrom(first, p.Bits()).String()
				if out, err := o.run(ctx, "ip", "-4", "addr", "add", address, "dev", i.name); err != nil && !strings.Contains(string(out), "File exists") {
					return report, &StepError{Step: "ip -4 addr add " + address + " dev " + i.name, Output: string(out), Err: err}
				}
				added = true
			}
			report.Addresses = append(report.Addresses, SetupAddress{Interface: i.name, Address: netip.PrefixFrom(first, p.Bits()).String(), Added: added})
			// Every time: the gateway may have a new hardware address since it
			// last said where this address is.
			if err := o.announce(i.name, first); err != nil {
				return report, &StepError{Step: "announce " + first.String() + " on " + i.name, Err: err}
			}
			report.Announced++
		}
	}
	if o.OutGateway.IsValid() {
		at := slices.IndexFunc(interfaces, func(i setupInterface) bool {
			return slices.ContainsFunc(i.addresses, func(p netip.Prefix) bool {
				return p.Addr().Is4() && !o.Pool.Contains(p.Addr()) && p.Masked().Contains(o.OutGateway)
			})
		})
		if at < 0 {
			return report, fmt.Errorf("no interface is on the network of %s", o.OutGateway)
		}
		name := interfaces[at].name
		if out, err := o.run(ctx, "ip", "-4", "route", "replace", "default", "via", o.OutGateway.String(), "dev", name); err != nil {
			return report, &StepError{Step: "ip -4 route replace default via " + o.OutGateway.String() + " dev " + name, Output: string(out), Err: err}
		}
		report.Route = &SetupRoute{Via: o.OutGateway.String(), Interface: name}
	}
	return report, nil
}

// redirectRules are the rules of Chain: DNS, to whichever server, to the
// gateway's DNS port, and every other TCP connection to its proxy.
func redirectRules(pool netip.Prefix) [][]string {
	source, dns, proxy := pool.String(), strconv.Itoa(api.DNSPort), strconv.Itoa(api.ProxyPort)
	return [][]string{
		{"-s", source, "-p", "udp", "--dport", "53", "-j", "REDIRECT", "--to-ports", dns},
		{"-s", source, "-p", "tcp", "--dport", "53", "-j", "REDIRECT", "--to-ports", dns},
		{"-s", source, "-p", "tcp", "-j", "REDIRECT", "--to-ports", proxy},
	}
}

// installRules puts the rules in place with iptables, or with iptables-legacy
// where the kernel has no nf_tables.
func installRules(ctx context.Context, run func(context.Context, string, ...string) ([]byte, error), pool netip.Prefix) (string, bool, error) {
	hooked, err := rulesWith(ctx, run, "iptables", pool)
	if err == nil {
		return "iptables", hooked, nil
	}
	var step *StepError
	if !errors.As(err, &step) || !step.otherBackend() {
		return "", false, err
	}
	hooked, legacy := rulesWith(ctx, run, "iptables-legacy", pool)
	if legacy != nil {
		return "", false, fmt.Errorf("%w; and with iptables-legacy, %w", err, legacy)
	}
	return "iptables-legacy", hooked, nil
}

func rulesWith(ctx context.Context, run func(context.Context, string, ...string) ([]byte, error), tool string, pool netip.Prefix) (bool, error) {
	do := func(args ...string) ([]byte, error) {
		return run(ctx, tool, append([]string{"-w", "-t", "nat"}, args...)...)
	}
	fail := func(out []byte, err error, args ...string) error {
		return &StepError{Step: tool + " -t nat " + strings.Join(args, " "), Output: string(out), Err: err}
	}
	// First what changes nothing: whether this kind of tables is there at all.
	if out, err := do("-S", "PREROUTING"); err != nil {
		e := fail(out, err, "-S", "PREROUTING").(*StepError)
		e.probe = true
		return false, e
	}
	if out, err := do("-N", Chain); err != nil {
		if _, again := do("-S", Chain); again != nil {
			return false, fail(out, err, "-N", Chain)
		}
	}
	if out, err := do("-F", Chain); err != nil {
		return false, fail(out, err, "-F", Chain)
	}
	for _, rule := range redirectRules(pool) {
		args := append([]string{"-A", Chain}, rule...)
		if out, err := do(args...); err != nil {
			return false, fail(out, err, args...)
		}
	}
	if _, err := do("-C", "PREROUTING", "-j", Chain); err == nil {
		return false, nil
	}
	if out, err := do("-I", "PREROUTING", "1", "-j", Chain); err != nil {
		return false, fail(out, err, "-I", "PREROUTING", "1", "-j", Chain)
	}
	return true, nil
}

// runCommand runs a program with arguments made here, never through a
// shell.
func runCommand(ctx context.Context, name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, setupStepTimeout)
	defer cancel()
	return exec.CommandContext(ctx, name, args...).CombinedOutput()
}

func setupInterfaces() ([]setupInterface, error) {
	list, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	var out []setupInterface
	for _, i := range list {
		addresses, err := i.Addrs()
		if err != nil {
			return nil, err
		}
		si := setupInterface{name: i.Name}
		for _, a := range addresses {
			if p, err := netip.ParsePrefix(a.String()); err == nil && p.Addr().Unmap().Is4() {
				si.addresses = append(si.addresses, netip.PrefixFrom(p.Addr().Unmap(), p.Bits()-unmappedBits(p)))
			}
		}
		out = append(out, si)
	}
	return out, nil
}
