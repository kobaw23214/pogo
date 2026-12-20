package web

import (
	"strings"
	"testing"
)

// Every conversation's Agent carries the checks its host registers at the
// finish of a run: the reminder for an Office document a run changed and did
// not save, first, and the checks on an answer's evidence and citations, each
// once and in its place. The loop itself knows nothing of either.
func TestConversationsCarryTheDocumentReminder(t *testing.T) {
	h := newHarness(t, scriptedTurns(textTurn("ok")))
	want := "document tasks audit review coverage quote citation report"
	for _, id := range []string{h.createSession(), h.createSession()} {
		if names := strings.Join(h.session(id).agent.FinishCheckNames(), " "); names != want {
			t.Errorf("checks at the finish = %q, want %q", names, want)
		}
	}
}
