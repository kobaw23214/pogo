package web

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/yosukeno/pogo/llm"
)

// A conversation its owner put in plan mode stays there when an MCP caller
// continues it. The channel's policy is the ceiling of the runs it drives
// (TestMCPContinueReappliesPolicy: a browser's auto is not carried into one),
// and it used to be applied by assignment, which also went the other way: a
// continued conversation was taken out of plan mode into the channel's mode,
// and the run changed files nobody had approved a plan for.
func TestMCPContinueKeepsPlanMode(t *testing.T) {
	turn := 0
	h := newHarness(t, func(int) (llm.Response, error) {
		turn++
		switch turn {
		case 1:
			return textTurn("first done"), nil
		case 2:
			return toolTurn("write", `{"path":"made.txt","content":"x"}`), nil
		}
		return textTurn("nothing was written"), nil
	})
	srv, err := NewServer(h.mgr, ServerOptions{Token: h.token, MCP: &MCPOptions{}})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	cs := connectStreamable(t, ts.URL, "test-token")

	id := submitTask(t, cs, map[string]any{"prompt": "first"})
	pollStatus(t, cs, id)
	sess, err := h.mgr.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	sess.SetPolicy(ModePlan, 0) // the owner turns plan mode on in the browser

	submitTask(t, cs, map[string]any{"prompt": "now write the file", "session_id": id})
	if sc := pollStatus(t, cs, id); sc["status"] != "completed" {
		t.Fatalf("the continued run: %v", sc)
	}
	if got := sess.policy.State().Mode; got != string(ModePlan) {
		t.Errorf("after an MCP caller continued it the conversation is in %q; its owner had it in plan mode", got)
	}
	if _, err := os.Stat(filepath.Join(sess.cwd, "made.txt")); err == nil {
		t.Error("the continued run wrote a file while the conversation was in plan mode")
	}
}
