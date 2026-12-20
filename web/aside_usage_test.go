package web

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yosukeno/pogo/config"
	"github.com/yosukeno/pogo/identity"
	"github.com/yosukeno/pogo/llm"
)

// asideUsageClient answers by what it is asked, each kind of call with a
// usage of its own, so that the ledger's lines can be told apart by their
// figures as well as by their kind.
type asideUsageClient struct{ model string }

func (c *asideUsageClient) Model() string { return c.model }

func (c *asideUsageClient) Stream(ctx context.Context, system string, history []llm.Message, _ []llm.ToolSchema, _ func(llm.Delta)) (llm.Response, error) {
	if err := ctx.Err(); err != nil {
		return llm.Response{StopReason: llm.StopAborted}, nil
	}
	switch {
	case system == recapSystemPrompt:
		return recapLine("改了登录校验，测试通过。")()
	case system == followupSystemPrompt:
		return spending(textTurn(`{"follow_ups": []}`), 30, 5), nil
	case len(history) > 0 && strings.HasPrefix(history[len(history)-1].Text(), sideQuestionOpening):
		return sideSays("改的是 web/auth.go。")()
	}
	return spending(textTurn("改好了，测试通过。"), 100, 20), nil
}

// The calls a conversation makes beside its runs are in the usage ledger
// like its runs' own: against the conversation's owner and its Agent, on the
// line and model they went to — and each marked with what it was for, which
// is how a recap is told from a side question and both from a turn.
func TestRecapAndSideQuestionAreInTheUsageLedger(t *testing.T) {
	setRecapAwayAfter(t, 0)
	h, agentID := newRoomHarness(t, nil, func(c *Config) {
		c.Followups = true
		c.NewClient = func(cfg config.Resolved, _ func(llm.RetryInfo)) llm.Client {
			return &asideUsageClient{model: cfg.Model}
		}
	})
	alice := identity.LocalSubject("alice")
	sid := h.studioConversationAs(aliceToken, agentID)
	s := h.session(sid)

	// A page was here, and left; the run ends with nobody watching.
	page := h.doAs(aliceToken, http.MethodGet, "/api/sessions/"+sid+"/stream", "")
	if page.StatusCode != http.StatusOK {
		t.Fatalf("stream: %d", page.StatusCode)
	}
	if _, err := bufio.NewReader(page.Body).ReadString('\n'); err != nil {
		t.Fatal(err)
	}
	page.Body.Close()
	waitFor(t, 5*time.Second, func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.idle.streams == 0 && !s.recap.leftAt.IsZero()
	})
	h.expect(aliceToken, http.MethodPost, "/api/sessions/"+sid+"/messages", studioBody(map[string]any{"prompt": "把登录校验改成大小写不敏感"}), http.StatusAccepted)
	waitRecap(t, s)
	h.expect(aliceToken, http.MethodPost, "/api/sessions/"+sid+"/side-question", `{"question":"改的是哪个文件？"}`, http.StatusOK)

	// The ledger's own lines: one per call.
	day := h.mgr.usage.todayDay()
	raw, err := os.ReadFile(filepath.Join(h.mgr.cfg.SessionDir, ".usage", "calls-"+day+".ndjson"))
	if err != nil {
		t.Fatal(err)
	}
	byKind := map[string][]usageRecord{}
	for _, line := range bytes.Split(bytes.TrimSpace(raw), []byte("\n")) {
		var r usageRecord
		if err := json.Unmarshal(line, &r); err != nil {
			t.Fatalf("%v: %s", err, line)
		}
		if r.Account != alice || r.Agent != agentID || r.Session != sid || r.Line != "kimi" || r.Model != "k3" || r.Calls != 1 {
			t.Errorf("a call is not written against the owner, the Agent and the conversation: %s", line)
		}
		byKind[r.Kind] = append(byKind[r.Kind], r)
	}
	if got := byKind["recap"]; len(got) != 1 || got[0].Input != 900 || got[0].Output != 40 {
		t.Errorf("the recap's lines = %+v; want one, of 900 in and 40 out", got)
	}
	if got := byKind["side_question"]; len(got) != 1 || got[0].Input != 5000 || got[0].CacheRead != 4800 || got[0].Output != 60 {
		t.Errorf("the side question's lines = %+v; want one, of 5000 in (4800 cached) and 60 out", got)
	}
	// The run's turn and the follow-up generator's call carry no kind.
	if got := byKind[""]; len(got) != 2 {
		t.Errorf("%d calls without a kind, want the turn and the follow-up generator's: %+v", len(got), got)
	}
	if len(byKind) != 3 {
		t.Errorf("kinds in the ledger: %v", byKind)
	}

	// What the usage page reads counts them, for the owner.
	mine := h.usageOf(aliceToken, "")
	if mine.Total.Calls != 4 || mine.Total.Input != 100+30+900+5000 || mine.Total.CacheRead != 4800 || mine.Total.Output != 20+5+40+60 {
		t.Errorf("alice's total = %+v; want the turn, the suggestions, the recap and the side question", mine.Total)
	}
	if len(mine.Rows) != 1 || mine.Rows[0].Agent != agentID || mine.Rows[0].Account != alice {
		t.Errorf("alice's rows = %+v; want one, for this Agent", mine.Rows)
	}
	// Nobody else is charged for them.
	if other := h.usageOf(bobToken, ""); other.Total.Calls != 0 {
		t.Errorf("bob's total = %+v", other.Total)
	}
	// The conversation's own totals have them as before.
	if usage, _ := savedUsage(s); usage.Input != 100+900+5000 || usage.Output != 20+40+60 {
		t.Errorf("the conversation's recorded usage = %+v", usage)
	}
}
