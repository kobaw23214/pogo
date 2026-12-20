package web

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/yosukeno/pogo/tools"
)

// Every conversation's bash tool takes its slots from the server's one
// scheduler for foreground commands, under its account and its own id, so
// that the account's limit counts all of that account's conversations.
func TestConversationsShareTheServersCommandSlots(t *testing.T) {
	t.Setenv(tools.EnvCommandAccountConcurrency, "1")
	h := newHarness(t, scriptedTurns(textTurn("ok")))
	first, second := h.session(h.createSession()), h.session(h.createSession())
	bash := func(s *Session) *tools.Bash {
		t.Helper()
		tool, ok := s.agent.Tool("bash")
		if !ok {
			t.Fatal("the conversation has no bash tool")
		}
		b, ok := tool.(*tools.Bash)
		if !ok || b.Slots == nil {
			t.Fatalf("the bash tool takes no slots: %#v", tool)
		}
		return b
	}
	a, b := bash(first), bash(second)
	if a.Slots.Scheduler != h.mgr.commandScheduler || b.Slots.Scheduler != h.mgr.commandScheduler || h.mgr.commandScheduler == nil {
		t.Fatal("the conversations do not share the server's scheduler")
	}
	if a.Slots.Owner != sessionResultOwnerKey(nil) || a.Slots.Owner != b.Slots.Owner || a.Slots.Session != first.ID || b.Slots.Session != second.ID {
		t.Fatalf("slots: %+v and %+v", a.Slots, b.Slots)
	}

	// And so one conversation's command waits for the other's.
	cwd := t.TempDir()
	a.Cwd, b.Cwd = cwd, cwd
	run := func(tool *tools.Bash, command string, onPartial func(tools.Partial)) (string, error) {
		raw, _ := json.Marshal(map[string]any{"command": command})
		res, err := tool.ExecuteStreaming(context.Background(), raw, onPartial)
		return res.Text, err
	}
	done := make(chan error, 1)
	go func() {
		_, err := run(a, "sleep 0.4", nil)
		done <- err
	}()
	time.Sleep(100 * time.Millisecond)
	var live []string
	out, err := run(b, "echo second", func(p tools.Partial) { live = append(live, p.Text) })
	if err != nil || strings.TrimSpace(out) != "second" || len(live) == 0 || !strings.Contains(live[0], "this account already has 1 commands running") {
		t.Fatalf("the second conversation's command: %v %q, live %q", err, out, live)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
