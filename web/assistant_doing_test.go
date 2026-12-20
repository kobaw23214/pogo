package web

import (
	"encoding/json"
	"strings"
	"testing"
)

// The assistant's card names the step a Worker is on from its calls in
// flight: their names and, when short, their arguments; never their output.
func TestDoingOfNamesCallsInFlight(t *testing.T) {
	if got := doingOf(nil); got != nil {
		t.Fatalf("no calls: %v", got)
	}
	long := json.RawMessage(`{"path":"a.md","content":"` + strings.Repeat("x", doingMaxArgs) + `"}`)
	got := doingOf([]PendingTool{
		{CallID: "c1", Name: "read", Args: json.RawMessage(`{"path":"src/app.py"}`), Output: "lines…"},
		{CallID: "c2", Name: "write", Args: long},
	})
	if len(got) != 2 || got[0].Name != "read" || string(got[0].Args) != `{"path":"src/app.py"}` {
		t.Fatalf("first call: %+v", got)
	}
	if got[1].Name != "write" || got[1].Args != nil {
		t.Fatalf("a call with long arguments is named by its tool alone: %+v", got[1])
	}
	b, _ := json.Marshal(workStatus{Doing: got})
	if strings.Contains(string(b), "lines…") || !strings.Contains(string(b), `"doing":[{"name":"read"`) {
		t.Fatalf("wire form: %s", b)
	}
}
