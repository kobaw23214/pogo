package web

import (
	"encoding/json"
	"io"
	"net/http"
	"testing"
)

func choosePolicy(t *testing.T, h *harness, sid, mode string) {
	t.Helper()
	resp := h.do(http.MethodPost, "/api/sessions/"+sid+"/control", `{"action":"set_policy","mode":"`+mode+`"}`)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(resp.Body)
		t.Fatalf("set_policy %s on %s: %d %s", mode, sid, resp.StatusCode, raw)
	}
}

func policyModeOf(h *harness, sid string) string {
	s := h.session(sid)
	return s.policy.State().Mode
}

func snapshotMode(h *harness, sid string) string {
	return h.session(sid).Hub().Snapshot().Policy.Mode
}

// A mode picked for a conversation outlives an idle eviction: it used to live
// on the in-memory Policy alone and came back as Approve for Me.
func TestAnApprovalModeOutlivesAnEviction(t *testing.T) {
	h := newHarness(t, scriptedTurns(textTurn("unused")))
	a := createStudioAgent(t, h, "Writer", "", "ready")
	sid := startStudioConversation(t, h, a.ID)
	choosePolicy(t, h, sid, "auto")
	h.mgr.evictAll()
	if got := policyModeOf(h, sid); got != "auto" {
		t.Fatalf("after an eviction the mode is %q", got)
	}
	if got := snapshotMode(h, sid); got != "auto" {
		t.Fatalf("the snapshot says %q", got)
	}
	choosePolicy(t, h, sid, "standard")
	h.mgr.evictAll()
	if got := policyModeOf(h, sid); got != "standard" {
		t.Fatalf("a later choice did not stick: %q", got)
	}
}

// The mode last chosen in any conversation of an Agent is where a new one
// starts, and the assistant's status names it for the composer's draft.
func TestTheLastChoiceStartsNewConversations(t *testing.T) {
	h := newHarness(t, scriptedTurns(textTurn("unused")))
	a := createStudioAgent(t, h, "Writer", "", "ready")
	first := startStudioConversation(t, h, a.ID)
	if got := policyModeOf(h, first); got != "standard" {
		t.Fatalf("a first conversation starts at %q", got)
	}
	choosePolicy(t, h, first, "auto")
	second := startStudioConversation(t, h, a.ID)
	if got := policyModeOf(h, second); got != "auto" {
		t.Fatalf("a new conversation starts at %q", got)
	}
	resp := h.do(http.MethodGet, "/api/apps/"+a.ID+"/assistant", "")
	defer resp.Body.Close()
	var status struct {
		ApprovalMode string `json:"approval_mode"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&status); err != nil || status.ApprovalMode != "auto" {
		t.Fatalf("status approval_mode = %q (%v)", status.ApprovalMode, err)
	}
	// Another Agent is untouched.
	b := createStudioAgent(t, h, "Other", "", "ready")
	if got := policyModeOf(h, startStudioConversation(t, h, b.ID)); got != "standard" {
		t.Fatalf("another Agent's conversation starts at %q", got)
	}
}

// A mode picked on a draft — before the conversation exists — is remembered
// at once. It used to be kept by the page alone, so leaving before the first
// message lost it and the next draft opened on the old mode.
func TestAModeChosenOnADraftStartsTheNextConversation(t *testing.T) {
	h := newHarness(t, scriptedTurns(textTurn("unused")))
	a := createStudioAgent(t, h, "Writer", "", "ready")
	existing := startStudioConversation(t, h, a.ID)

	put := func(agent, body string) int {
		resp := h.do(http.MethodPut, "/api/apps/"+agent+"/assistant/approval-mode", body)
		defer resp.Body.Close()
		return resp.StatusCode
	}
	if code := put(a.ID, `{"mode":"strict"}`); code != http.StatusOK {
		t.Fatalf("remembering a draft's mode: %d", code)
	}
	resp := h.do(http.MethodGet, "/api/apps/"+a.ID+"/assistant", "")
	var status struct {
		ApprovalMode string `json:"approval_mode"`
	}
	err := json.NewDecoder(resp.Body).Decode(&status)
	resp.Body.Close()
	if err != nil || status.ApprovalMode != "strict" {
		t.Fatalf("the next draft would open on %q (%v)", status.ApprovalMode, err)
	}
	if got := policyModeOf(h, startStudioConversation(t, h, a.ID)); got != "strict" {
		t.Fatalf("a new conversation starts at %q", got)
	}
	// It moves the default only: a conversation that already exists keeps its mode.
	if got := policyModeOf(h, existing); got != "standard" {
		t.Fatalf("an existing conversation was switched to %q", got)
	}
	// Not a mode: refused, and nothing is remembered in its place.
	for _, body := range []string{`{"mode":"everything"}`, `{"mode":""}`, `{}`} {
		if code := put(a.ID, body); code != http.StatusBadRequest {
			t.Fatalf("%s was answered %d", body, code)
		}
	}
	if got := h.mgr.agentApprovalOf(nil, a.ID).Default; got != "strict" {
		t.Fatalf("a refused mode replaced the remembered one: %q", got)
	}
	// Another Agent is untouched.
	b := createStudioAgent(t, h, "Other", "", "ready")
	if got := policyModeOf(h, startStudioConversation(t, h, b.ID)); got != "standard" {
		t.Fatalf("another Agent's conversation starts at %q", got)
	}
}

// Where the user chose to work with an Agent, its assistant or its
// conversations, is remembered for them and told to the page, which opens
// there next time. Nothing on record means the assistant, as before.
func TestTheViewChosenForAnAgentIsRemembered(t *testing.T) {
	h := newHarness(t, scriptedTurns(textTurn("unused")))
	a := createStudioAgent(t, h, "Writer", "", "ready")
	view := func(agent string) string {
		resp := h.do(http.MethodGet, "/api/apps/"+agent+"/assistant", "")
		defer resp.Body.Close()
		var status struct {
			View string `json:"view"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&status); err != nil {
			t.Fatalf("status: %v", err)
		}
		return status.View
	}
	put := func(agent, body string) int {
		resp := h.do(http.MethodPut, "/api/apps/"+agent+"/assistant/view", body)
		defer resp.Body.Close()
		return resp.StatusCode
	}
	if got := view(a.ID); got != "" {
		t.Fatalf("an Agent nobody chose a view for reports %q", got)
	}
	if code := put(a.ID, `{"view":"session"}`); code != http.StatusOK {
		t.Fatalf("remembering the view: %d", code)
	}
	if got := view(a.ID); got != "session" {
		t.Fatalf("the page would open on %q", got)
	}
	// Not one of the two: refused, and what was remembered stays.
	for _, body := range []string{`{"view":"sessions"}`, `{"view":""}`, `{}`} {
		if code := put(a.ID, body); code != http.StatusBadRequest {
			t.Fatalf("%s was answered %d", body, code)
		}
	}
	if got := view(a.ID); got != "session" {
		t.Fatalf("a refused view replaced the remembered one: %q", got)
	}
	// It is not an approval mode and does not touch one.
	if code := put(a.ID, `{"view":"assistant"}`); code != http.StatusOK || view(a.ID) != "assistant" {
		t.Fatalf("switching back: %d, %q", code, view(a.ID))
	}
	if got := h.mgr.agentApprovalOf(nil, a.ID).Default; got != "" {
		t.Fatalf("choosing a view set an approval mode: %q", got)
	}
	// Another Agent is untouched.
	b := createStudioAgent(t, h, "Other", "", "ready")
	if got := view(b.ID); got != "" {
		t.Fatalf("another Agent reports %q", got)
	}
}

// A mode chosen in the assistant conversation reaches every conversation of
// the Agent at once: loaded ones switch now, unloaded ones when they load.
// A conversation can still choose on its own afterwards, and keeps it until
// the assistant chooses again.
func TestTheAssistantsModeReachesEveryConversation(t *testing.T) {
	h := newHarness(t, scriptedTurns(textTurn("unused")))
	a := createStudioAgent(t, h, "Writer", "", "ready")
	cold := startStudioConversation(t, h, a.ID)
	choosePolicy(t, h, cold, "strict")
	h.mgr.evictAll()
	warm := startStudioConversation(t, h, a.ID) // loaded, starts strict (the default)
	router := ensureRouter(t, h, a.ID)

	choosePolicy(t, h, router, "auto")
	if got := snapshotMode(h, warm); got != "auto" {
		t.Fatalf("a loaded conversation shows %q", got)
	}
	if got := policyModeOf(h, cold); got != "auto" {
		t.Fatalf("a conversation loaded after the sync is %q", got)
	}
	// Its own later choice wins over the sync, across an eviction too.
	choosePolicy(t, h, cold, "strict")
	h.mgr.evictAll()
	if got := policyModeOf(h, cold); got != "strict" {
		t.Fatalf("a choice after the sync gave way: %q", got)
	}
	if got := policyModeOf(h, warm); got != "auto" {
		t.Fatalf("the synced conversation reloaded at %q", got)
	}
	// The assistant chooses again: all follow.
	choosePolicy(t, h, router, "standard")
	if got := policyModeOf(h, cold); got != "standard" {
		t.Fatalf("after the second sync: %q", got)
	}
	if got := policyModeOf(h, router); got != "standard" {
		t.Fatalf("the assistant itself: %q", got)
	}
}
