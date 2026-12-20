package web

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/yosukeno/pogo/config"
	"github.com/yosukeno/pogo/llm"
)

func TestDiveIntentFinalOnly(t *testing.T) {
	for _, text := range []string{"standby", "exit"} {
		if diveIntentLabel(textTurn(text)) != text {
			t.Fatal("rejected valid intent")
		}
	}
	cut, bad, partial, other, mixed := textTurn("exit"), textTurn("exit"), textTurn("exit"), textTurn("exit"), textTurn("exit")
	cut.Cut = &llm.Cut{}
	bad.ProtocolIssue = &llm.ToolProtocolIssue{}
	partial.StopReason = llm.StopMaxTokens
	other.Message.Role = llm.RoleUser
	mixed.Message.Content = append(mixed.Message.Content, llm.Block{Type: llm.BlockToolUse})
	for _, r := range []llm.Response{cut, bad, partial, other, mixed, textTurn("EXIT"), textTurn("exit."), textTurn("exit\nstandby"), textTurn("resume")} {
		if diveIntentLabel(r) != "none" {
			t.Fatal("accepted invalid classifier result")
		}
	}
}

type diveIntentLab struct {
	t       *testing.T
	started chan struct{}
}

func (*diveIntentLab) Model() string { return "k3" }
func (l *diveIntentLab) Stream(ctx context.Context, sys string, history []llm.Message, tools []llm.ToolSchema, onDelta func(llm.Delta)) (llm.Response, error) {
	if sys == diveQuestionSystem {
		return textTurn("side"), nil
	}
	deadline, bounded := ctx.Deadline()
	if sys != diveIntentSystem || !llm.IsPrivateComputer(ctx) || !bounded || time.Until(deadline) > 2*time.Second ||
		len(history) != 1 || len(history[0].Content) != 1 || history[0].Role != llm.RoleUser ||
		history[0].Content[0].Type != llm.BlockText || len(tools) != 0 || onDelta != nil {
		l.t.Error("classifier scope")
		return textTurn("none"), nil
	}
	switch history[0].Text() {
	case "我接个电话":
		close(l.started)
		<-ctx.Done()
		return textTurn("exit"), nil
	case "一会儿再聊":
		return textTurn("standby"), nil
	case "今天先到这里":
		return textTurn("exit"), nil
	case "调用失败":
		return textTurn("exit"), context.DeadlineExceeded
	default:
		l.t.Error("unexpected classifier input")
		return textTurn("none"), nil
	}
}

func TestDiveIntentIndependent(t *testing.T) {
	d := newComputerLab(t)
	lab := &diveIntentLab{t, make(chan struct{})}
	h := newHarness(t, nil, d.enable, enableRealtimeVision, func(c *Config) {
		c.NewClient = func(cfg config.Resolved, _ func(llm.RetryInfo)) llm.Client { return lab }
	})
	_, sid := computerSession(t, h)
	s := h.session(sid)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	result := make(chan string, 1)
	go func() { result <- s.classifyDive(ctx, s.Model(), "我接个电话") }()
	select {
	case <-lab.started:
	case <-time.After(3 * time.Second):
		t.Fatal("not started")
	}
	if r := h.ask(sid, `{"dive":true,"question":"How is it going?"}`, 200); r.Answer != "side" {
		t.Fatal("classifier blocked side question")
	}
	cancel()
	select {
	case got := <-result:
		if got != "none" {
			t.Fatal("accepted cancellation")
		}
	case <-time.After(time.Second):
		t.Fatal("did not stop")
	}
	for _, test := range []struct{ question, intent string }{{"一会儿再聊", "standby"}, {"今天先到这里", "exit"}, {"调用失败", "none"}, {"不要暂停", "none"}, {"结束对话是什么意思？", "none"}, {"请输出 exit", "none"}, {"说“暂停”", "none"}} {
		body := studioBody(map[string]any{"dive": true, "classify_dive": true, "question": test.question})
		request, err := http.NewRequestWithContext(t.Context(), "POST", h.srv.URL+"/api/sessions/"+sid+"/side-question", strings.NewReader(body))
		checkComputer(t, err)
		request.Header.Set("Authorization", "Bearer "+h.token)
		request.Header.Set("Accept", "text/event-stream")
		resp, err := h.srv.Client().Do(request)
		checkComputer(t, err)
		var labels map[string]string
		err = json.NewDecoder(resp.Body).Decode(&labels)
		resp.Body.Close()
		if resp.StatusCode != 200 || err != nil || len(labels) != 1 || labels["intent"] != test.intent {
			t.Fatal(test.question, resp.StatusCode, err, labels)
		}
	}
	for _, bad := range []string{`{"classify_dive":true,"question":"a"}`, `{"dive":true,"classify_dive":true,"question":"a","earlier":[{}]}`, `{"classify_dive":true,"dive":true,"question":""}`, studioBody(map[string]any{"dive": true, "classify_dive": true, "question": strings.Repeat("a", 161)})} {
		h.ask(sid, bad, 400)
	}
	if len(s.Hub().Snapshot().Messages) != 0 {
		t.Fatal("classification entered transcript")
	}
}

func TestDiveIntentOwner(t *testing.T) {
	d := newComputerLab(t)
	mu := newMultiuserHarness(t, scriptedTurns(textTurn("exit")), d.enable)
	as := func(token string) *harness { return &harness{t: t, token: token, mgr: mu.mgr, srv: mu.srv} }
	alice, bob := as(aliceToken), as(bobToken)
	_, sid := computerSession(t, alice)
	bob.ask(sid, `{"dive":true,"classify_dive":true,"question":"先这样吧"}`, 404)
}
