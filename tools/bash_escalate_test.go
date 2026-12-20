package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

// escalate is declared only inside a boundary that allows it, and the
// description says what the boundary holds.
func TestBashEscalateIsDeclaredOnlyWhereItExists(t *testing.T) {
	plain := &Bash{Cwd: "/w"}
	room := &Bash{Cwd: "/w", Scope: &CommandScope{Cwd: "/w", Network: true}}
	session := &Bash{Cwd: "/w", Scope: &CommandScope{Cwd: "/w", Network: true, CanEscalate: true}}
	offline := &Bash{Cwd: "/w", Scope: &CommandScope{Cwd: "/w", CanEscalate: true}}
	for name, b := range map[string]*Bash{"plain": plain, "room": room} {
		if _, ok := b.InputSchema()["properties"].(map[string]any)["escalate"]; ok {
			t.Errorf("%s: escalate declared", name)
		}
		if _, ok := b.Schema()["properties"].(map[string]any)["escalate"]; ok {
			t.Errorf("%s: escalate in the reflected schema", name)
		}
		if strings.Contains(b.Description(), "escalate") {
			t.Errorf("%s: description mentions escalate", name)
		}
	}
	for name, b := range map[string]*Bash{"session": session, "offline": offline} {
		if _, ok := b.InputSchema()["properties"].(map[string]any)["escalate"]; !ok {
			t.Errorf("%s: escalate not declared", name)
		}
		if _, ok := b.Schema()["properties"].(map[string]any)["escalate"]; !ok {
			t.Errorf("%s: escalate missing from the reflected schema", name)
		}
	}
	// Only a boundary without the network lets commands run without asking
	// (web/policy.go), so only its description says so.
	if d := session.Description(); !strings.Contains(d, "with the network") || strings.Contains(d, "or the network") ||
		strings.Contains(d, "without asking") || !strings.Contains(d, "approval rules decide whether confirmation is needed") {
		t.Errorf("online description: %s", d)
	}
	if d := offline.Description(); !strings.Contains(d, "without the network") || !strings.Contains(d, "or the network") ||
		!strings.Contains(d, "Inside it they run without asking.") {
		t.Errorf("offline description: %s", d)
	}
	// Behind the egress proxy: the allowed hosts only, a 403 for the rest,
	// no card, and escalate for another host.
	behind := &Bash{Cwd: "/w", Scope: &CommandScope{Cwd: "/w", Egress: "/tmp/pogo-egress-1/proxy.sock", CanEscalate: true}}
	if d := behind.Description(); !strings.Contains(d, "only to the hosts this instance allows") || !strings.Contains(d, "403") ||
		!strings.Contains(d, "Inside it they run without asking.") || !strings.Contains(d, "or another host") {
		t.Errorf("description behind the egress proxy: %s", d)
	}
}

func TestBashDescriptionUsesTheScopedEnvironmentWithoutEscalation(t *testing.T) {
	scope := &CommandScope{Cwd: "/work/project", Home: "/account/home", Tmp: "/host/private/tmp"}
	desc := (&Bash{Cwd: scope.Cwd, Scope: scope}).Description()
	for _, want := range []string{scope.Cwd, `HOME="/account/home"`, "TMPDIR=/tmp"} {
		if !strings.Contains(desc, want) {
			t.Errorf("scoped description omitted %q: %s", want, desc)
		}
	}
	if strings.Contains(desc, scope.Tmp) {
		t.Errorf("scoped description exposed the host source of /tmp: %s", desc)
	}

	room := &CommandScope{Cwd: "/work/room", Network: true}
	if desc := (&Bash{Cwd: room.Cwd, Scope: room}).Description(); !strings.Contains(desc, `HOME="/work/room"`) {
		t.Errorf("room description omitted the workspace used as HOME: %s", desc)
	}
}

// Where there is no boundary to leave, asking to escalate is an error, not a
// command run some other way.
func TestBashEscalateWithoutABoundaryIsRefused(t *testing.T) {
	args, _ := json.Marshal(map[string]any{"command": "echo hi", "escalate": "because"})
	for _, b := range []*Bash{{Cwd: t.TempDir()}, {Cwd: t.TempDir(), Scope: &CommandScope{Cwd: t.TempDir(), Network: true}}} {
		if _, err := b.Execute(context.Background(), args); err == nil || !strings.Contains(err.Error(), "escalate is not available") {
			t.Errorf("escalate without a boundary: %v", err)
		}
	}
}
