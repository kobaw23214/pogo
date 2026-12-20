package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/yosukeno/pogo/config"
)

// limitProvider is a fake model service that refuses its first requests the
// way a provider whose usage limit is used up does, then answers.
type limitProvider struct {
	mu       sync.Mutex
	requests int
	refuse   int    // how many requests to refuse
	status   int    // 429 unless set
	after    string // Retry-After of a refusal, "" for none
	body     string
}

func (p *limitProvider) count() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.requests
}

func (p *limitProvider) server(t *testing.T) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p.mu.Lock()
		p.requests++
		refuse := p.requests <= p.refuse
		p.mu.Unlock()
		if refuse {
			if p.after != "" {
				w.Header().Set("Retry-After", p.after)
			}
			status := p.status
			if status == 0 {
				status = http.StatusTooManyRequests
			}
			w.WriteHeader(status)
			fmt.Fprint(w, p.body)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"接着做完了。\"},\"finish_reason\":null}]}\n\n"+
			"data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":7,\"completion_tokens\":2}}\n\n"+
			"data: [DONE]\n\n")
	}))
	t.Cleanup(srv.Close)
	return srv
}

const kimiCodeFiveHours = `{"error":{"message":"You've reached your 5-hour usage limit. Your quota will reset when the current 5-hour window ends.","type":"rate_limit_reached_error"}}`

// limitHarness is the web layer with its own model client against srv, its
// transcripts in dir so that a second one can stand for the restart.
func limitHarness(t *testing.T, srv *httptest.Server, dir string, tweaks ...func(*Config)) *harness {
	return newHarness(t, scriptedTurns(textTurn("unused")), append([]func(*Config){func(c *Config) {
		var err error
		if c.Cwd, err = filepath.EvalSymlinks(c.Cwd); err != nil {
			t.Fatal(err)
		}
		if c.SessionDir, err = filepath.EvalSymlinks(dir); err != nil {
			t.Fatal(err)
		}
		config.SetProvidersForTest(map[string]config.Provider{
			"kimi": {Name: "kimi", BaseURL: srv.URL, KeyEnv: "KIMI_API_KEY"},
		})
		c.NewClient = nil
	}}, tweaks...)...)
}

// The provider says the usage limit is used up and when it resets: the run
// ends saying so, the conversation is to go on at that time, and at that time
// it does — "继续", as the person's retry would.
func TestAUsageLimitWithAResetTimeGoesOnAtThatTime(t *testing.T) {
	p := &limitProvider{refuse: 1, after: "1", body: kimiCodeFiveHours}
	h := limitHarness(t, p.server(t), t.TempDir())
	sid := h.createSession()
	s := h.start(sid, "把报告写完")
	defer s.close()

	end := s.wait(t, EvRunEnd)
	if end.EndReason != "transport_error" || end.Limit == nil || end.Limit.Kind != "usage" || end.Limit.ResumeAt == 0 {
		t.Fatalf("run_end = reason %q, limit %+v; want the usage limit with its reset time", end.EndReason, end.Limit)
	}
	planned := s.wait(t, EvResumeChanged)
	if planned.ResumeReason != "scheduled" || planned.Resume == nil || planned.Resume.At != end.Limit.ResumeAt {
		t.Fatalf("resume_changed = %+v; want it planned for the reset time", planned)
	}
	if run := h.session(sid).Hub().Snapshot().Run; run.Resume == nil || run.Limit == nil {
		t.Errorf("snapshot run = %+v; want the plan and the limit on it", run)
	}
	if p.count() != 1 {
		t.Errorf("requests = %d; a used-up limit is not retried", p.count())
	}
	// The sidebar's two sources say when it goes on.
	var activity struct {
		Resuming map[string]int64 `json:"resuming"`
	}
	resp := h.do(http.MethodGet, "/api/sessions/activity", "")
	if err := json.NewDecoder(resp.Body).Decode(&activity); err != nil || activity.Resuming[sid] != planned.Resume.At {
		t.Errorf("activity = %+v, %v; want %s resuming at %d", activity, err, sid, planned.Resume.At)
	}
	resp.Body.Close()
	var list struct {
		Sessions []sessionSummary `json:"sessions"`
	}
	resp = h.do(http.MethodGet, "/api/sessions", "")
	if err := json.NewDecoder(resp.Body).Decode(&list); err != nil || len(list.Sessions) != 1 || list.Sessions[0].ResumeAt != planned.Resume.At {
		t.Errorf("list = %+v, %v; want the row's resume_at", list.Sessions, err)
	}
	resp.Body.Close()

	if started := s.wait(t, EvResumeChanged); started.ResumeReason != "started" {
		t.Fatalf("resume_changed = %+v; want it started at its time", started)
	}
	msg := s.wait(t, EvUserMessage)
	if msg.Text != resumePrompt || !msg.Retry {
		t.Errorf("the message = %q (retry %v); want %q as a retry", msg.Text, msg.Retry, resumePrompt)
	}
	if end := s.wait(t, EvRunEnd); end.EndReason != "completed" {
		t.Errorf("the run that went on ended %q", end.EndReason)
	}
	waitIdle(t, h, sid)
	if run := h.session(sid).Hub().Snapshot().Run; run.Resume != nil || run.Limit != nil {
		t.Errorf("after it went on, run = %+v; want no plan and no limit", run)
	}
}

// A person cancels the plan: the conversation stays stopped where the limit
// left it.
func TestCancellingTheResumeLeavesTheConversationStopped(t *testing.T) {
	p := &limitProvider{refuse: 1, after: "1", body: kimiCodeFiveHours}
	h := limitHarness(t, p.server(t), t.TempDir())
	sid := h.createSession()
	s := h.start(sid, "把报告写完")
	defer s.close()
	s.wait(t, EvRunEnd)
	s.wait(t, EvResumeChanged)
	h.post("/api/sessions/"+sid+"/control", `{"action":"cancel_resume"}`, http.StatusOK)
	if cancelled := s.wait(t, EvResumeChanged); cancelled.ResumeReason != "cancelled" {
		t.Fatalf("resume_changed = %+v; want cancelled", cancelled)
	}
	time.Sleep(1500 * time.Millisecond)
	if p.count() != 1 || h.session(sid).Active() {
		t.Errorf("requests = %d, active = %v; a cancelled plan does not go on", p.count(), h.session(sid).Active())
	}
	if run := h.session(sid).Hub().Snapshot().Run; run.Resume != nil {
		t.Errorf("run = %+v; want no plan", run)
	}
}

// A run the person starts before the time takes the plan's place.
func TestARunBeforeTheTimeTakesThePlansPlace(t *testing.T) {
	p := &limitProvider{refuse: 1, after: "2", body: kimiCodeFiveHours}
	h := limitHarness(t, p.server(t), t.TempDir())
	sid := h.createSession()
	s := h.start(sid, "把报告写完")
	defer s.close()
	s.wait(t, EvRunEnd)
	s.wait(t, EvResumeChanged)
	waitIdle(t, h, sid)
	h.post("/api/sessions/"+sid+"/messages", `{"prompt":"换个思路接着做"}`, http.StatusAccepted)
	if superseded := s.wait(t, EvResumeChanged); superseded.ResumeReason != "superseded" {
		t.Fatalf("resume_changed = %+v; want superseded", superseded)
	}
	s.wait(t, EvRunEnd)
	time.Sleep(2500 * time.Millisecond)
	if p.count() != 2 {
		t.Errorf("requests = %d; want the person's run and nothing at the plan's time", p.count())
	}
}

// The plan outlives a restart: the conversation shows it, and goes on at its
// time.
func TestAPlanToGoOnSurvivesARestart(t *testing.T) {
	dir := t.TempDir()
	p := &limitProvider{refuse: 1, after: "2", body: kimiCodeFiveHours}
	srv := p.server(t)
	h := limitHarness(t, srv, dir)
	sid := h.createSession()
	s := h.start(sid, "把报告写完")
	s.wait(t, EvRunEnd)
	planned := s.wait(t, EvResumeChanged)
	h.mgr.Close()
	s.close()

	h2 := limitHarness(t, srv, dir, func(c *Config) { c.ResumeGrace = 100 * time.Millisecond })
	run := h2.session(sid).Hub().Snapshot().Run
	if run.Resume == nil || run.Resume.At != planned.Resume.At || run.Limit == nil || run.Limit.Kind != "usage" {
		t.Fatalf("after the restart, run = %+v; want the plan and its limit", run)
	}
	s2 := h2.stream(sid, "")
	defer s2.close()
	if end := s2.wait(t, EvRunEnd); end.EndReason != "completed" {
		t.Errorf("the run that went on after the restart ended %q", end.EndReason)
	}
	if p.count() != 2 {
		t.Errorf("requests = %d; want one refused and the one that went on", p.count())
	}
}

// Without a time to go on at, or for a balance that has run out, nothing is
// planned: the run says which limit it was, and the page offers another
// model. Neither is retried.
func TestNoPlanWithoutAResetTimeOrForABalance(t *testing.T) {
	for _, tc := range []struct {
		name   string
		p      *limitProvider
		kind   string
		status int
	}{
		{"a usage limit that does not say when", &limitProvider{refuse: 1, body: kimiCodeFiveHours}, "usage", 429},
		{"a balance that has run out", &limitProvider{refuse: 1, status: http.StatusPaymentRequired, body: `{"error":{"message":"Insufficient Balance","type":"unknown_error","param":null,"code":"invalid_request_error"}}`}, "balance", 402},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := limitHarness(t, tc.p.server(t), t.TempDir())
			sid := h.createSession()
			s := h.start(sid, "把报告写完")
			defer s.close()
			end := s.wait(t, EvRunEnd)
			if end.Limit == nil || end.Limit.Kind != tc.kind || end.Limit.ResumeAt != 0 || end.HTTPStatus != tc.status {
				t.Fatalf("run_end = limit %+v, status %d; want %s with no time", end.Limit, end.HTTPStatus, tc.kind)
			}
			waitIdle(t, h, sid)
			if run := h.session(sid).Hub().Snapshot().Run; run.Resume != nil || run.Limit == nil {
				t.Errorf("run = %+v; want the limit and no plan", run)
			}
			if tc.p.count() != 1 {
				t.Errorf("requests = %d; want one", tc.p.count())
			}
		})
	}
}

// A run nobody is in does not go on by itself.
func TestAnUnattendedRunGetsNoPlan(t *testing.T) {
	p := &limitProvider{refuse: 1, after: "1", body: kimiCodeFiveHours}
	h := limitHarness(t, p.server(t), t.TempDir(), func(c *Config) { c.Unattended = true })
	sid := h.createSession()
	s := h.start(sid, "把报告写完")
	defer s.close()
	if end := s.wait(t, EvRunEnd); end.Limit == nil || end.Limit.ResumeAt == 0 {
		t.Fatalf("run_end = %+v; want the limit with its time", end)
	}
	time.Sleep(1500 * time.Millisecond)
	if run := h.session(sid).Hub().Snapshot().Run; run.Resume != nil || p.count() != 1 {
		t.Errorf("run = %+v, requests = %d; want no plan and nothing more", run, p.count())
	}
}
