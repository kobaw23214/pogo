package web

import (
	"strings"
	"testing"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/session"
)

// A model that makes the same call and gets the same result, round after round,
// through the web runtime. The check used to be pinned off here; now the model
// is told at StagnationThreshold identical rounds and the run ends at twice
// that (agent/stagnation.go).
func TestWebRunStopsRepeatingItself(t *testing.T) {
	h := newHarness(t, scriptedTurns(toolTurn("ls", `{"path":"."}`)),
		func(c *Config) { c.MaxTurns = 20; c.StagnationThreshold = 3 })
	sid := h.createSession()
	h.setPolicy(sid, ModeAuto, 0)
	s := h.start(sid, "看看目录里有什么")
	defer s.close()

	end := s.wait(t, EvRunEnd)
	if end.EndReason != "stagnation" || !strings.Contains(end.Error, "6 identical rounds") {
		t.Fatalf("run_end = %+v", end)
	}
	if n := h.calls(); n != 6 {
		t.Errorf("model calls = %d, want 6: the notice after three identical rounds, the end after six", n)
	}

	// The notice is in the conversation the model reads, once, as a loop notice:
	// the page hides those and nothing downstream takes them for the user's words.
	notices := 0
	for _, m := range h.session(sid).agent.Messages() {
		if m.Role == llm.RoleUser && strings.Contains(m.Text(), "Repeated round") {
			notices++
			if !session.IsHarnessNotice(m.Text()) {
				t.Errorf("the notice is not marked as a loop notice: %q", m.Text())
			}
		}
	}
	if notices != 1 {
		t.Errorf("notices in the conversation = %d, want 1", notices)
	}
}

// A model that heeds the notice finishes normally: the notice blocks nothing.
func TestWebRunGoesOnAfterTheRepeatNotice(t *testing.T) {
	same := toolTurn("ls", `{"path":"."}`)
	h := newHarness(t, scriptedTurns(same, same, same, textTurn("目录是空的。")),
		func(c *Config) { c.MaxTurns = 20; c.StagnationThreshold = 3 })
	sid := h.createSession()
	h.setPolicy(sid, ModeAuto, 0)
	s := h.start(sid, "看看目录里有什么")
	defer s.close()

	end := s.wait(t, EvRunEnd)
	if end.EndReason != "completed" {
		t.Fatalf("run_end = %+v", end)
	}
	if n := h.calls(); n != 4 {
		t.Errorf("model calls = %d, want 4", n)
	}
}
