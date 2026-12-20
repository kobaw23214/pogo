package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/yosukeno/pogo/llm"
)

func sessionRuns(t *testing.T, h *harness, ids ...string) map[string]runBrief {
	t.Helper()
	resp := h.do(http.MethodGet, "/api/sessions/runs?ids="+strings.Join(ids, ","), "")
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/sessions/runs: %d", resp.StatusCode)
	}
	var out struct {
		Runs map[string]runBrief `json:"runs"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	return out.Runs
}

// A hidden page asks after the runs it saw going: what waits on the user while
// one runs, and how it ended with the start of its answer.
func TestSessionRunsTellsAHiddenPageWhatHappened(t *testing.T) {
	h := newHarness(t, scriptedTurns(
		toolTurn("bash", `{"command":"echo   approved |\n tee /dev/null"}`),
		textTurn("## 结论\n\n改了 4 个文件，测试全部通过。"),
	))
	sid := h.createSession()
	s := h.start(sid, "run it")
	defer s.close()
	gate := s.wait(t, EvGateRequest)

	if resp := h.get("/api/sessions/runs?ids=" + sid); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("without a key: %d", resp.StatusCode)
	} else {
		resp.Body.Close()
	}
	runs := sessionRuns(t, h, sid, "nobody", "")
	got, ok := runs[sid]
	if !ok || len(runs) != 1 {
		t.Fatalf("runs = %+v, want only the loaded conversation", runs)
	}
	if !got.Active || got.RunID == "" || got.Answer != "" || len(got.Gates) != 1 ||
		got.Gates[0].GateID != gate.GateID || got.Gates[0].Tool != "bash" || got.Gates[0].Subject != "echo approved | tee /dev/null" {
		t.Fatalf("while it waits = %+v", got)
	}

	h.post("/api/sessions/"+sid+"/control",
		fmt.Sprintf(`{"action":"gate_decide","gate_id":%q,"allow":true}`, gate.GateID), http.StatusOK)
	s.wait(t, EvRunEnd)
	ended := sessionRuns(t, h, sid)[sid]
	if ended.Active || ended.EndReason != "completed" || ended.Error != "" || len(ended.Gates) != 0 || ended.TookMS < 0 ||
		ended.Answer != "## 结论\n\n改了 4 个文件，测试全部通过。" {
		t.Fatalf("after the run = %+v", ended)
	}
}

func TestLastRunIsOnlyThisRunsAndItsSubjectIsOneLine(t *testing.T) {
	say := func(role, s string, ts int64) Message {
		return Message{Role: role, TS: ts, Content: []llm.Block{{Type: llm.BlockText, Text: s}}}
	}
	if got, took := lastRun([]Message{say("user", "q1", 1), say("assistant", "old answer", 2), say("user", "q2", 3), {Role: "assistant", TS: 9}}); got != "" || took != 6 {
		t.Fatalf("a run that said nothing borrowed %q (took %d)", got, took)
	}
	if got, took := lastRun([]Message{say("user", "q", 1_000), say("assistant", strings.Repeat("长", 500), 46_000)}); len([]rune(got)) != 401 || took != 45_000 {
		t.Fatalf("answer not clipped (%d runes) or length wrong (%d)", len([]rune(got)), took)
	}
	if _, took := lastRun([]Message{say("user", "q", 0), say("assistant", "a", 0)}); took != 0 {
		t.Fatalf("a transcript without times told a length: %d", took)
	}
	if got := gateSubject(json.RawMessage(`{"path":"src/a.go","content":"x"}`)); got != "src/a.go" {
		t.Fatalf("subject = %q", got)
	}
	if got := gateSubject(json.RawMessage(`{"content":"x"}`)); got != "" {
		t.Fatalf("subject without a known key = %q", got)
	}
}
