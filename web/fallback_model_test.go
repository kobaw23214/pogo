package web

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/yosukeno/pogo/config"
)

// modelProvider refuses every request for one model with a usage limit and
// answers the others, noting which model each request was for.
type modelProvider struct {
	mu      sync.Mutex
	models  []string
	limited string
}

func (p *modelProvider) seen() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.models...)
}

func (p *modelProvider) server(t *testing.T) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body struct {
			Model string `json:"model"`
		}
		_ = json.Unmarshal(raw, &body)
		p.mu.Lock()
		p.models = append(p.models, body.Model)
		p.mu.Unlock()
		if body.Model == p.limited {
			w.WriteHeader(http.StatusTooManyRequests)
			fmt.Fprint(w, kimiCodeFiveHours)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"用备用模型做完了。\"},\"finish_reason\":null}]}\n\n"+
			"data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":7,\"completion_tokens\":2}}\n\n"+
			"data: [DONE]\n\n")
	}))
	t.Cleanup(srv.Close)
	return srv
}

func fallbackHarness(t *testing.T, srv *httptest.Server) *harness {
	h := limitHarness(t, srv, t.TempDir())
	config.SetCatalogForTest([]config.Model{
		{ID: "k3", Provider: "kimi", ContextWindow: 200_000},
		{ID: "k3-backup", Provider: "kimi", ContextWindow: 200_000},
	})
	return h
}

// The Agent's owner chose a backup model: a run that stops at the default
// model's usage limit switches to it and goes on at once, and its end says
// so. Without one, the conversation stays on its model.
func TestAnAgentWithABackupModelGoesOnWithItAtALimit(t *testing.T) {
	p := &modelProvider{limited: "k3"}
	h := fallbackHarness(t, p.server(t))
	a := postStudioAgent(t, h, studioAgentCapsBody("Writer", "ready", map[string]any{
		"models": []string{"k3", "k3-backup"}, "fallback_model": "k3-backup",
	}), http.StatusCreated)
	if a.fallbackModel() != "k3-backup" {
		t.Fatalf("fallback_model = %q; want it saved", a.fallbackModel())
	}
	sid := startStudioConversation(t, h, a.ID)
	s := h.start(sid, "把报告写完")
	defer s.close()

	end := s.wait(t, EvRunEnd)
	if end.Limit == nil || end.Limit.Kind != "usage" || end.Limit.Fallback != "k3-backup" {
		t.Fatalf("run_end limit = %+v; want the usage limit, going on with k3-backup", end.Limit)
	}
	if changed := s.wait(t, EvModelChanged); changed.Model != "k3-backup" {
		t.Errorf("model_changed = %q; want k3-backup", changed.Model)
	}
	msg := s.wait(t, EvUserMessage)
	if msg.Text != resumePrompt || !msg.Retry {
		t.Errorf("the message = %q (retry %v); want %q as a retry", msg.Text, msg.Retry, resumePrompt)
	}
	if end := s.wait(t, EvRunEnd); end.EndReason != "completed" {
		t.Errorf("the run on the backup model ended %q", end.EndReason)
	}
	if got := p.seen(); len(got) != 2 || got[0] != "k3" || got[1] != "k3-backup" {
		t.Errorf("requests went to %v; want k3 once, then k3-backup", got)
	}
	if run := h.session(sid).Hub().Snapshot().Run; run.Resume != nil {
		t.Errorf("run = %+v; going on with the backup model leaves no plan", run)
	}
}

// The backup model is one of the models the Agent may switch to, and not its
// default; a save from the page, which does not send it, keeps it.
func TestABackupModelIsOneOfTheAgentsModels(t *testing.T) {
	p := &modelProvider{}
	h := fallbackHarness(t, p.server(t))
	for _, fields := range []map[string]any{
		{"models": []string{"k3"}, "fallback_model": "k3-backup"},
		{"models": []string{"k3", "k3-backup"}, "fallback_model": "k3"},
		{"fallback_model": "k3-backup"},
	} {
		postStudioAgent(t, h, studioAgentCapsBody("Writer", "ready", fields), http.StatusBadRequest)
	}
	a := postStudioAgent(t, h, studioAgentCapsBody("Writer", "ready", map[string]any{
		"models": []string{"k3", "k3-backup"}, "fallback_model": "k3-backup",
	}), http.StatusCreated)
	body := studioAgentCapsBody("Writer, renamed", "ready", map[string]any{"models": []string{"k3", "k3-backup"}})
	body["revision"] = a.Revision
	resp := h.do(http.MethodPatch, "/api/manage/agents/"+a.ID, studioBody(body))
	defer resp.Body.Close()
	var saved studioAgent
	if err := json.NewDecoder(resp.Body).Decode(&saved); err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("update: %d, %v", resp.StatusCode, err)
	}
	if saved.fallbackModel() != "k3-backup" {
		t.Errorf("after a save without it, fallback_model = %q; want it kept", saved.fallbackModel())
	}
}
