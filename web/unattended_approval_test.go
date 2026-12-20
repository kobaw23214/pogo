package web

import (
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/mcpobserve"
	"github.com/yosukeno/pogo/session"
)

// unattendedRig is an Agent conversation whose model asks to run a command
// that needs confirmation, with a short gate timeout and the account's
// webhook recorded.
type unattendedRig struct {
	h   *harness
	sid string

	mu   sync.Mutex
	told []webhookEvent
}

func newUnattendedRig(t *testing.T, background bool) *unattendedRig {
	t.Helper()
	h := newHarness(t, scriptedTurns(
		toolTurn("bash", `{"command":"touch price.txt"}`),
		textTurn("没有人确认，这一步没有做。"),
	), func(c *Config) { c.GateTimeout = 300 * time.Millisecond })
	r := &unattendedRig{h: h}
	h.mgr.sessionWebhook = func(key string, ev webhookEvent) {
		r.mu.Lock()
		r.told = append(r.told, ev)
		r.mu.Unlock()
	}
	a := createStudioAgent(t, h, "金价助手", "", "ready")
	meta := &session.Meta{Cwd: h.mgr.cfg.Cwd, Model: "fake", Runtime: studioWebRuntime}
	if background {
		meta.BackgroundTask = &session.BackgroundTaskIdentity{Source: "schedule", TaskID: "schedule:gold", SourceID: "gold", AgentID: a.ID}
	}
	r.sid = importConversation(t, h, meta, time.Now().Add(-time.Hour), time.Minute)
	bindConversation(t, h, r.sid, a.ID, nil)
	return r
}

func (r *unattendedRig) waits() []webhookEvent {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []webhookEvent
	for _, ev := range r.told {
		if ev.Kind == "waiting" {
			out = append(out, ev)
		}
	}
	return out
}

// run starts a run the way its source would, and reads the card it raises
// and how the card ended.
func (r *unattendedRig) run(t *testing.T, observed mcpobserve.Metadata) (request, resolved Event) {
	t.Helper()
	s := r.h.session(r.sid)
	st := r.h.stream(r.sid, "")
	defer st.close()
	if _, err := s.StartObserved("现在看一下金价，写进 price.txt", nil, "", observed); err != nil {
		t.Fatal(err)
	}
	request = st.wait(t, EvGateRequest)
	if request.Deadline == 0 {
		// An attended card waits for its person: answer it here, so the run ends.
		if err := s.Gate().Decide(request.GateID, Verdict{Allow: false}); err != nil {
			t.Fatal(err)
		}
	}
	resolved = st.wait(t, EvGateResolved)
	waitIdle(t, r.h, r.sid)
	return request, resolved
}

func lastToolResult(s *Session) string {
	text := ""
	for _, m := range s.store.Messages("") {
		for _, b := range m.Content {
			if b.Type == llm.BlockToolResult {
				text = b.Text
			}
		}
	}
	return text
}

// A scheduled run's step that waits for confirmation is told to the account
// at once, and refused at the deadline with the reason in the run's record.
func TestAScheduledRunsWaitingStepIsToldAndRefusedAtItsDeadline(t *testing.T) {
	r := newUnattendedRig(t, true)
	request, resolved := r.run(t, mcpobserve.Metadata{})
	if request.Deadline == 0 {
		t.Fatal("the scheduled run's card has no deadline")
	}
	if resolved.Allow || resolved.By != "timeout" {
		t.Fatalf("resolved = %+v; want refused at the deadline", resolved)
	}
	if got := lastToolResult(r.h.session(r.sid)); !strings.Contains(got, "Nobody was there to confirm this call") {
		t.Errorf("the run's record says %q; want the reason", got)
	}
	if waits := r.waits(); len(waits) != 1 || waits[0].What != "approval" || waits[0].Session != r.sid {
		t.Errorf("told %+v; want the account told the step waits", r.told)
	}
}

// In a conversation a person is in, a run a background command's result
// started has nobody in it: its card expires and the account is told. A run
// the person started keeps a card that waits for them, as before.
func TestARunABackgroundResultStartedDoesNotWaitForever(t *testing.T) {
	r := newUnattendedRig(t, false)
	request, resolved := r.run(t, mcpobserve.Metadata{Entrypoint: backgroundNotificationEntrypoint})
	if request.Deadline == 0 || resolved.By != "timeout" || resolved.Allow {
		t.Fatalf("card %+v, resolved %+v; want a deadline and a refusal at it", request, resolved)
	}
	if got := lastToolResult(r.h.session(r.sid)); !strings.Contains(got, "Nobody was there to confirm this call") {
		t.Errorf("the run's record says %q", got)
	}
	if waits := r.waits(); len(waits) != 1 || waits[0].What != "approval" {
		t.Errorf("told %+v; want the account told", r.told)
	}

	person := newUnattendedRig(t, false)
	request, resolved = person.run(t, mcpobserve.Metadata{})
	if request.Deadline != 0 || resolved.By != "user" {
		t.Errorf("a person's run: card %+v, resolved %+v; want a card that waits for them", request, resolved)
	}
}
