package webegress

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

// commands stands in for the programs a setup runs: it keeps what was run,
// and fails what a test says.
type commands struct {
	ran  []string
	fail map[string]string // a command, or the beginning of one, and what it says when it fails
}

func (c *commands) run(_ context.Context, name string, args ...string) ([]byte, error) {
	line := name + " " + strings.Join(args, " ")
	c.ran = append(c.ran, line)
	if said, failing := c.fail["announce"]; failing && name == "announce" {
		return nil, errors.New(said)
	}
	for prefix, said := range c.fail {
		if strings.HasPrefix(line, prefix) {
			if said == "not found" {
				return nil, &exec.Error{Name: name, Err: exec.ErrNotFound}
			}
			return []byte(said), errors.New("exit status 1")
		}
	}
	return nil, nil
}

func setupWith(c *commands, interfaces []setupInterface, out string) SetupOptions {
	o := SetupOptions{Pool: testPool, run: c.run, interfaces: func() ([]setupInterface, error) { return interfaces, nil }}
	// What is announced is kept with what was run, as "announce <address> <interface>".
	o.announce = func(name string, address netip.Addr) error {
		_, err := c.run(context.Background(), "announce", address.String(), name)
		return err
	}
	if out != "" {
		o.OutGateway = netip.MustParseAddr(out)
	}
	return o
}

func prefixes(list ...string) []netip.Prefix {
	out := make([]netip.Prefix, len(list))
	for i, text := range list {
		out[i] = netip.MustParsePrefix(text)
	}
	return out
}

var gatewayInterfaces = []setupInterface{
	{name: "lo", addresses: prefixes("127.0.0.1/8")},
	{name: "eth0", addresses: prefixes("172.30.0.2/16")},
	{name: "eth1", addresses: prefixes("10.213.0.11/29")},
	{name: "eth2", addresses: prefixes("10.213.0.3/29", "10.213.0.1/29")},
	{name: "eth3", addresses: prefixes("10.99.0.3/29")},
}

func rules(tool string) []string {
	// What every setup runs first, the hook into PREROUTING last.
	return []string{
		tool + " -w -t nat -S PREROUTING",
		tool + " -w -t nat -N POGO-EGRESS",
		tool + " -w -t nat -F POGO-EGRESS",
		tool + " -w -t nat -A POGO-EGRESS -s 10.213.0.0/16 -p udp --dport 53 -j REDIRECT --to-ports 15053",
		tool + " -w -t nat -A POGO-EGRESS -s 10.213.0.0/16 -p tcp --dport 53 -j REDIRECT --to-ports 15053",
		tool + " -w -t nat -A POGO-EGRESS -s 10.213.0.0/16 -p tcp -j REDIRECT --to-ports 15001",
		tool + " -w -t nat -C PREROUTING -j POGO-EGRESS",
	}
}

func TestSetupDoesWhatIsMissing(t *testing.T) {
	c := &commands{fail: map[string]string{"iptables -w -t nat -C PREROUTING": "iptables: Bad rule (does a matching rule exist in that chain?)."}}
	report, err := Setup(context.Background(), setupWith(c, gatewayInterfaces, "172.30.0.1"))
	if err != nil {
		t.Fatal(err)
	}
	want := append(rules("iptables"),
		"iptables -w -t nat -I PREROUTING 1 -j POGO-EGRESS",
		"ip -4 addr add 10.213.0.9/29 dev eth1",
		"announce 10.213.0.9 eth1",
		"announce 10.213.0.1 eth2",
		"ip -4 route replace default via 172.30.0.1 dev eth0",
	)
	if !slices.Equal(c.ran, want) {
		t.Fatalf("%s", strings.Join(c.ran, "\n"))
	}
	text := fmt.Sprintf("%+v", report)
	if report.Iptables != "iptables" || !report.Hooked || len(report.Rules) != 3 || report.Route == nil || report.Route.Interface != "eth0" || report.Announced != 2 ||
		!slices.Equal(report.Addresses, []SetupAddress{{"eth1", "10.213.0.9/29", true}, {"eth2", "10.213.0.1/29", false}}) {
		t.Error(text)
	}
}

// Again is the same: what is there is left as it is.
func TestSetupAgain(t *testing.T) {
	c := &commands{fail: map[string]string{"iptables -w -t nat -N": "iptables: Chain already exists."}}
	report, err := Setup(context.Background(), setupWith(c, gatewayInterfaces[:3], ""))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"iptables -w -t nat -S PREROUTING",
		"iptables -w -t nat -N POGO-EGRESS",
		"iptables -w -t nat -S POGO-EGRESS",
		"iptables -w -t nat -F POGO-EGRESS",
		"iptables -w -t nat -A POGO-EGRESS -s 10.213.0.0/16 -p udp --dport 53 -j REDIRECT --to-ports 15053",
		"iptables -w -t nat -A POGO-EGRESS -s 10.213.0.0/16 -p tcp --dport 53 -j REDIRECT --to-ports 15053",
		"iptables -w -t nat -A POGO-EGRESS -s 10.213.0.0/16 -p tcp -j REDIRECT --to-ports 15001",
		"iptables -w -t nat -C PREROUTING -j POGO-EGRESS",
		"ip -4 addr add 10.213.0.9/29 dev eth1",
		"announce 10.213.0.9 eth1",
	}
	if !slices.Equal(c.ran, want) || report.Hooked || report.Route != nil {
		t.Fatalf("%+v\n%s", report, strings.Join(c.ran, "\n"))
	}
	// A chain that cannot be made, and is not there either.
	c = &commands{fail: map[string]string{"iptables -w -t nat -N": "iptables: Memory allocation problem.", "iptables -w -t nat -S POGO-EGRESS": "No chain"}}
	if _, err := Setup(context.Background(), setupWith(c, nil, "")); err == nil || !strings.Contains(err.Error(), "-N POGO-EGRESS") {
		t.Errorf("%v", err)
	}
}

// Where the kernel has no nf_tables, the rules are put in with the other
// kind of tables.
func TestSetupFallsBackToLegacy(t *testing.T) {
	for what, fail := range map[string]map[string]string{
		"nothing can be read": {"iptables -w -t nat -S PREROUTING": "iptables v1.8.9 (nf_tables): Could not fetch rule set generation id: Invalid argument"},
		"not there at all":    {"iptables ": "not found"},
		"no nat in nf_tables": {"iptables -w -t nat -A": "iptables v1.8.9 (nf_tables): RULE_APPEND failed (Protocol not supported): rule in chain POGO-EGRESS"},
	} {
		c := &commands{fail: fail}
		report, err := Setup(context.Background(), setupWith(c, nil, ""))
		if err != nil || report.Iptables != "iptables-legacy" || !slices.Contains(c.ran, "iptables-legacy -w -t nat -A POGO-EGRESS -s 10.213.0.0/16 -p tcp -j REDIRECT --to-ports 15001") {
			t.Errorf("%s: %v %+v\n%s", what, err, report, strings.Join(c.ran, "\n"))
		}
	}
	// One that fails for another reason is not tried again with the other.
	c := &commands{fail: map[string]string{"iptables -w -t nat -A": "iptables: Permission denied (you must be root)."}}
	_, err := Setup(context.Background(), setupWith(c, nil, ""))
	if err == nil || !strings.Contains(err.Error(), "iptables -t nat -A POGO-EGRESS -s 10.213.0.0/16 -p udp --dport 53 -j REDIRECT --to-ports 15053: exit status 1: iptables: Permission denied") || strings.Contains(strings.Join(c.ran, "\n"), "legacy") {
		t.Errorf("%v\n%s", err, strings.Join(c.ran, "\n"))
	}
	// And when neither can, both say why.
	c = &commands{fail: map[string]string{"iptables": "not found"}}
	if _, err := Setup(context.Background(), setupWith(c, nil, "")); err == nil || !strings.Contains(err.Error(), "and with iptables-legacy") {
		t.Errorf("%v", err)
	}
}

func TestSetupSaysWhichStepFailed(t *testing.T) {
	c := &commands{fail: map[string]string{"ip -4 addr add": "RTNETLINK answers: Operation not permitted"}}
	_, err := Setup(context.Background(), setupWith(c, gatewayInterfaces, ""))
	if err == nil || !strings.Contains(err.Error(), "ip -4 addr add 10.213.0.9/29 dev eth1: exit status 1: RTNETLINK answers: Operation not permitted") {
		t.Errorf("%v", err)
	}
	// An address that is there by now is no failure.
	c = &commands{fail: map[string]string{"ip -4 addr add": "RTNETLINK answers: File exists"}}
	if _, err := Setup(context.Background(), setupWith(c, gatewayInterfaces, "")); err != nil {
		t.Error(err)
	}
	c = &commands{fail: map[string]string{"ip -4 route": "Error: Nexthop has invalid gateway."}}
	if _, err := Setup(context.Background(), setupWith(c, gatewayInterfaces, "172.30.0.1")); err == nil || !strings.Contains(err.Error(), "ip -4 route replace default via 172.30.0.1 dev eth0") {
		t.Errorf("%v", err)
	}
	// A way out on no network of the gateway's.
	c = &commands{}
	if _, err := Setup(context.Background(), setupWith(c, gatewayInterfaces, "172.31.0.1")); err == nil || !strings.Contains(err.Error(), "no interface") {
		t.Errorf("%v", err)
	}
}

func TestSetupRefusesWhatCannotBe(t *testing.T) {
	for _, o := range []SetupOptions{
		{Pool: netip.MustParsePrefix("8.8.0.0/16")},
		{Pool: netip.MustParsePrefix("10.213.0.0/30")},
		{Pool: testPool, OutGateway: netip.MustParseAddr("10.213.0.1")},
		{Pool: testPool, OutGateway: netip.MustParseAddr("fd00::1")},
		{Pool: testPool, OutGateway: netip.MustParseAddr("127.0.0.1")},
	} {
		c := &commands{}
		o.run = c.run
		if _, err := Setup(context.Background(), o); err == nil || len(c.ran) != 0 {
			t.Errorf("%+v: %v %v", o, err, c.ran)
		}
	}
}

// An address that cannot be announced fails the setup: services would go on
// sending to where the gateway was before.
func TestSetupSaysWhenItCannotAnnounce(t *testing.T) {
	c := &commands{fail: map[string]string{"announce": "operation not permitted"}}
	_, err := Setup(context.Background(), setupWith(c, gatewayInterfaces[:3], ""))
	var step *StepError
	if !errors.As(err, &step) || !strings.Contains(err.Error(), "announce 10.213.0.9 on eth1") || !strings.Contains(err.Error(), "operation not permitted") {
		t.Fatal(err)
	}
}
