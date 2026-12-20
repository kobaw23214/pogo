package main

import (
	"strings"
	"testing"

	"github.com/yosukeno/pogo/agent"
)

// The browser server compacts automatically unless it is told not to; the
// command line does not unless it is told to. One flag, two defaults, and the
// difference is whether the flag was given — so an explicit "off" under -web
// has to survive, and so does every other explicit value.
func TestWebCompactSpecDefaultsToAutoOnlyWhenTheFlagWasNotGiven(t *testing.T) {
	for _, tc := range []struct {
		spec     string
		explicit bool
		want     string
	}{
		{"off", false, "auto"}, // the flag's own default, untouched: the browser arms it
		{"off", true, "off"},   // someone typed -compact off
		{"auto", true, "auto"},
		{"auto:80%", true, "auto:80%"},
		{"auto:120000", true, "auto:120000"},
		{"", true, ""}, // -compact "" is an explicit "off" too; ParseCompactSpec reads it so
	} {
		if got := webCompactSpec(tc.spec, tc.explicit); got != tc.want {
			t.Errorf("webCompactSpec(%q, explicit=%v) = %q, want %q", tc.spec, tc.explicit, got, tc.want)
		}
	}
	// What the default resolves to is a real threshold, on a model that declares
	// a window and on one that does not.
	for window, want := range map[int]int64{0: 180_000, 200_000: 180_000, 1_048_576: 983_040} {
		cfg, err := agent.ParseCompactSpec(webCompactSpec("off", false), window, 0)
		if err != nil || cfg.Threshold != want {
			t.Errorf("the browser default on a %d window resolves to %+v, %v; want %d", window, cfg, err, want)
		}
	}
	// And the command line's default is still manual.
	if cfg, err := agent.ParseCompactSpec("off", 200_000, 0); err != nil || cfg.Threshold != 0 {
		t.Errorf("-compact off resolves to %+v, %v; want manual", cfg, err)
	}
}

// A value that does not parse stops the server from starting. The Manager
// resolves both specs per session and has nobody to report an error to, so
// without this check a typo meant "off" for every session and said nothing.
func TestCheckContextSpecsRefusesWhatWouldSilentlyMeanOff(t *testing.T) {
	for _, ok := range [][2]string{
		{"auto", "auto"}, {"", ""}, {"off", "off"}, {"40000", "auto:80%"}, {"0", "auto:120000"},
	} {
		if err := checkContextSpecs(ok[0], ok[1]); err != nil {
			t.Errorf("checkContextSpecs(%q, %q) = %v, want it accepted", ok[0], ok[1], err)
		}
	}
	for _, bad := range []struct{ edit, compact, names string }{
		{"auto", "on", "-compact"},
		{"auto", "auto:150%", "-compact"},
		{"auto", "80%", "-compact"},
		{"half", "auto", "-context-edit"},
		{"100k", "off", "-context-edit"},
	} {
		err := checkContextSpecs(bad.edit, bad.compact)
		if err == nil {
			t.Errorf("checkContextSpecs(%q, %q) accepted a value the sessions would have read as off", bad.edit, bad.compact)
			continue
		}
		if !strings.Contains(err.Error(), bad.names) {
			t.Errorf("checkContextSpecs(%q, %q) = %v, want it to name %s", bad.edit, bad.compact, err, bad.names)
		}
	}
}
