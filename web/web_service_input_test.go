package web

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/mcpobserve"
	"github.com/yosukeno/pogo/tools"
)

// Each model call pauses so the test controls exactly when a queued or
// steering message reaches the loop.
type serviceInputProbe struct {
	requests chan []llm.Message
	replies  chan struct{}
}

func (*serviceInputProbe) Model() string { return "k3" }

func (p *serviceInputProbe) Stream(ctx context.Context, _ string, history []llm.Message, _ []llm.ToolSchema, _ func(llm.Delta)) (llm.Response, error) {
	select {
	case p.requests <- history:
	case <-ctx.Done():
		return llm.Response{}, ctx.Err()
	}
	select {
	case <-p.replies:
		return textTurn("done"), nil
	case <-ctx.Done():
		return llm.Response{}, ctx.Err()
	}
}

func TestWebUnitReferencesAtActualInputDelivery(t *testing.T) {
	w := newWebUnitHarness(t)
	otherAgent := w.agent
	def := studioAgentCapsBody("Editor", "ready", map[string]any{"tools": []string{tools.WebServiceName}})
	w.agent = w.call(w.token, http.MethodPost, "/api/manage/agents", def, http.StatusCreated)["id"].(string)
	sid := w.studioConversationAs(aliceToken, w.agent)
	s := w.session(sid)
	probe := &serviceInputProbe{requests: make(chan []llm.Message, 1), replies: make(chan struct{}, 1)}
	s.agent.SetClient(probe)
	defer s.Cancel()
	send := func(prompt string, retry bool) {
		w.call(aliceToken, http.MethodPost, "/api/sessions/"+sid+"/messages", map[string]any{"prompt": prompt, "retry": retry}, http.StatusAccepted)
	}
	inbox := func(id, prompt, mode string) {
		w.call(aliceToken, http.MethodPost, "/api/sessions/"+sid+"/control", map[string]any{"action": "inbox_send", "id": id, "prompt": prompt, "mode": mode}, http.StatusOK)
	}
	expect := func(text string, hasRef bool) {
		t.Helper()
		select {
		case req := <-probe.requests:
			if last := req[len(req)-1].Text(); last != text {
				t.Fatalf("model received %q, want %q", last, text)
			}
			if !hasRef {
				for _, m := range req {
					if strings.Contains(m.Text(), "\nservice_id:") {
						t.Fatalf("reference remained in this request: %s", m.Text())
					}
				}
			}
		case <-time.After(10 * time.Second):
			t.Fatal("no model request")
		}
	}
	answer := func() { probe.replies <- struct{}{} }
	send("开场", false)
	expect("开场", false)
	inbox("q1", "看看日报", "queued")
	id := w.call(aliceToken, http.MethodPost, "/api/web-units", map[string]any{"agent": w.agent, "name": "日报", "profile": "python-web"}, http.StatusCreated)["id"].(string)
	answer()
	expect("看看日报\nservice_id: "+id, true)
	inbox("q2", "接着看日报", "steer")
	w.call(aliceToken, http.MethodPatch, "/api/web-units/"+id, map[string]any{"agent": otherAgent}, http.StatusOK)
	answer()
	expect("接着看日报", false)
	answer()
	waitRunDone(t, s)

	w.call(aliceToken, http.MethodPatch, "/api/web-units/"+id, map[string]any{"agent": w.agent}, http.StatusOK)
	send("重试日报", true)
	expect("重试日报\nservice_id: "+id, true)
	answer()
	waitRunDone(t, s)
	send("继续", true)
	expect("继续", false)
	answer()
	waitRunDone(t, s)

	// An older receipt lacking origin and a host-generated receipt both
	// have FromPage=false, independent of the submitted ID or its wording.
	if _, err := s.ReceiveInput("inbox-old", "内部消息提到日报", "queued", ""); err != nil {
		t.Fatal(err)
	}
	expect("内部消息提到日报", false)
	answer()
	waitRunDone(t, s)
	if _, err := s.StartObserved("外部任务提到日报", nil, "", mcpobserve.Metadata{Entrypoint: "mcp", TaskID: "external"}); err != nil {
		t.Fatal(err)
	}
	expect("外部任务提到日报", false)
	answer()
	waitRunDone(t, s)
}

func TestWebServiceInputTextUsesOnlyTypedProse(t *testing.T) {
	parts := []MessageInputPart{
		{Type: "text", Text: "看看日报"}, {Type: "element", Text: "报表导出"},
		{Type: "shortcut", Parts: []MessageInputPart{{Type: "text", Text: "报表导出"}}},
		{Type: "file", Path: "报表导出"}, {Type: "text", Text: "谢谢"},
	}
	if got := webServiceInputText("normalized with attachments", parts); got != "看看日报\n谢谢" {
		t.Fatal(got)
	}
	for _, split := range [][2]string{{"报表", "导出"}, {"re", "porting"}} {
		parts := []MessageInputPart{{Type: "text", Text: split[0]}, {Type: "text", Text: split[1]}}
		if got := webServiceInputText("", parts); got != split[0]+split[1] {
			t.Fatalf("adjacent text %q and %q became %q", split[0], split[1], got)
		}
	}
}
