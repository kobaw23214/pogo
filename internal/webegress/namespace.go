package webegress

import (
	"bufio"
	"bytes"
	"fmt"
	"os"
	"strconv"
	"strings"
)

// Where Linux says what the gateway runs in.
const (
	// ForwardingFile says whether the network namespace forwards IPv4.
	ForwardingFile = "/proc/sys/net/ipv4/ip_forward"
	// StatusFile has the capabilities of the process.
	StatusFile = "/proc/self/status"
)

// CheckForwarding says what is wrong if the network namespace that the file
// is of forwards IPv4 packets. The gateway's must not: a packet of a service
// that the setup's rules do not bring to the gateway (UDP other than DNS,
// ICMP) would then be routed on, past it.
func CheckForwarding(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("whether this network namespace forwards packets cannot be read: %w", err)
	}
	if value := strings.TrimSpace(string(data)); value != "0" {
		return fmt.Errorf("this network namespace forwards packets (%s is %q): the gateway's container must have the sysctl net.ipv4.ip_forward=0", path, value)
	}
	return nil
}

// CheckNoCapabilities says what is wrong if the process whose status the
// file is has a capability, or may take one: the gateway serves without any,
// so that whatever a service makes of it cannot change its rules.
func CheckNoCapabilities(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("the process's capabilities cannot be read: %w", err)
	}
	seen := 0
	lines := bufio.NewScanner(bytes.NewReader(data))
	for lines.Scan() {
		name, value, ok := strings.Cut(lines.Text(), ":")
		if !ok || name != "CapPrm" && name != "CapEff" {
			continue
		}
		seen++
		set, err := strconv.ParseUint(strings.TrimSpace(value), 16, 64)
		if err != nil {
			return fmt.Errorf("the process's capabilities cannot be read: %s is %q", name, strings.TrimSpace(value))
		}
		if set != 0 {
			return fmt.Errorf("the process has capabilities (%s %016x): the gateway runs with none, as a user other than root", name, set)
		}
	}
	if seen != 2 {
		return fmt.Errorf("the process's capabilities cannot be read from %s", path)
	}
	return nil
}
