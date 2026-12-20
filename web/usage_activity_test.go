package web

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/yosukeno/pogo/identity"
	"github.com/yosukeno/pogo/session"
)

// What each account did, for an administrator only, and only as numbers: an
// account's conversation counts under it, and nothing it wrote leaves the
// server.
func TestUsageActivityIsNumbersByAccountForAdministrators(t *testing.T) {
	h := newMultiuserHarness(t, scriptedTurns(textTurn("unused")))
	h.armUsers(map[string]userRecord{"alice": {Username: "alice", Token: aliceToken}, "bob": {Username: "bob", Token: bobToken, Admin: true}})
	a := scheduleSafetyAgent(t, h, "写作")
	sid := h.studioConversationAs(aliceToken, a.ID)
	h.expect(aliceToken, http.MethodPost, "/api/sessions/"+sid+"/messages", studioBody(map[string]any{"prompt": "写一份机密项目的周报草稿"}), http.StatusAccepted)
	deadline := time.Now().Add(10 * time.Second)
	for {
		infos, _ := session.List(h.mgr.cfg.SessionDir)
		var found *session.Info
		for i := range infos {
			if infos[i].ID == sid {
				found = &infos[i]
			}
		}
		active := h.session(sid) != nil && h.session(sid).Active()
		if found != nil && found.Messages >= 1 && !active {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the conversation did not settle: %+v active %v (%d infos)", found, active, len(infos))
		}
		time.Sleep(50 * time.Millisecond)
	}

	// Two calls of alice's, counted as the usage page counts them.
	if h.mgr.usage == nil {
		t.Fatal("the harness keeps no usage")
	}
	cost := 0.25
	for range 2 {
		h.mgr.usage.record(usageRecord{At: time.Now().UnixMilli(), Account: identity.LocalSubject("alice"), Agent: a.ID, Session: sid, Line: "kimi", Model: "k3", Calls: 1, Input: 100, Output: 20, Cost: &cost})
	}

	if got := h.statusOf(aliceToken, http.MethodGet, "/api/usage/activity", ""); got != http.StatusForbidden {
		t.Fatalf("an account that is not an administrator: %d", got)
	}
	raw := h.expect(bobToken, http.MethodGet, "/api/usage/activity", "", http.StatusOK)
	if strings.Contains(string(raw), "机密") || strings.Contains(string(raw), "周报") || strings.Contains(string(raw), sid) {
		t.Fatalf("words or ids of a conversation left the server: %s", raw)
	}
	var reply struct {
		From, To        string
		AccountsEnabled bool               `json:"accounts_enabled"`
		Rows            []usageActivityRow `json:"rows"`
	}
	if err := json.Unmarshal(raw, &reply); err != nil {
		t.Fatal(err)
	}
	today := time.Now().Format("2006-01-02")
	if reply.To != today || reply.From != time.Now().AddDate(0, 0, -6).Format("2006-01-02") || !reply.AccountsEnabled {
		t.Errorf("period %s..%s, accounts %v", reply.From, reply.To, reply.AccountsEnabled)
	}
	rows := map[string]usageActivityRow{}
	for _, r := range reply.Rows {
		rows[r.Name] = r
	}
	alice, bob := rows["alice"], rows["bob"]
	if alice.Account != identity.LocalSubject("alice") || alice.Conversations != 1 || alice.Started != 1 || alice.Agents != 1 {
		t.Errorf("alice = %+v", alice)
	}
	// The run's own call that the harness's model did not answer counts too.
	if alice.Calls < 2 || alice.Tokens != 240 || alice.Cost != 0.5 || alice.PricedCalls != 2 {
		t.Errorf("alice's model calls: %+v", alice)
	}
	if bob.Account != identity.LocalSubject("bob") || bob.Conversations != 0 || bob.Calls != 0 {
		t.Errorf("bob = %+v", bob)
	}
	// A period before any of it, and one the page could not ask for.
	old := time.Now().AddDate(0, 0, -20).Format("2006-01-02")
	var before struct {
		Rows []usageActivityRow `json:"rows"`
	}
	if err := json.Unmarshal(h.expect(bobToken, http.MethodGet, "/api/usage/activity?from="+old+"&to="+old, "", http.StatusOK), &before); err != nil {
		t.Fatal(err)
	}
	for _, r := range before.Rows {
		if r.Conversations+r.TaskRuns+r.WebVersions != 0 || r.Calls != 0 {
			t.Errorf("a day before any work: %+v", r)
		}
	}
	if got := h.statusOf(bobToken, http.MethodGet, "/api/usage/activity?from=2026-01-01&to=2026-12-01", ""); got != http.StatusBadRequest {
		t.Errorf("a period longer than the page reads: %d", got)
	}
}
