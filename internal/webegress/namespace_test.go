package webegress

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The gateway serves only in a network namespace that forwards nothing, and
// with no capability (a review found nothing checked either, 2026-12-11).
func TestTheNamespaceIsChecked(t *testing.T) {
	dir := t.TempDir()
	file := func(name, text string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	for text, ok := range map[string]bool{"0\n": true, "0": true, "1\n": false, "2\n": false, "": false} {
		if err := CheckForwarding(file("ip_forward", text)); (err == nil) != ok {
			t.Errorf("%q: %v", text, err)
		}
	}
	if err := CheckForwarding(filepath.Join(dir, "none")); err == nil {
		t.Error("a file that is not there says nothing forwards")
	}
	none := "Name:\tpogo-web-egress\nUid:\t1000\t1000\t1000\t1000\nCapInh:\t0000000000000000\nCapPrm:\t0000000000000000\nCapEff:\t0000000000000000\nCapBnd:\t00000000a80425fb\nCapAmb:\t0000000000000000\n"
	if err := CheckNoCapabilities(file("status", none)); err != nil {
		t.Error(err)
	}
	for what, text := range map[string]string{
		"root":             strings.ReplaceAll(none, "CapPrm:\t0000000000000000\nCapEff:\t0000000000000000", "CapPrm:\t00000000a80425fb\nCapEff:\t00000000a80425fb"),
		"permitted only":   strings.Replace(none, "CapPrm:\t0000000000000000", "CapPrm:\t0000000000001000", 1),
		"no line of them":  "Name:\tx\n",
		"one line of them": "CapEff:\t0000000000000000\n",
		"not a number":     strings.Replace(none, "CapEff:\t0000000000000000", "CapEff:\tnothing", 1),
	} {
		if err := CheckNoCapabilities(file("status", text)); err == nil {
			t.Errorf("%s: no complaint", what)
		}
	}
}
