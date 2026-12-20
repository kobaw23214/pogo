package web

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"
)

// studioListDelegated is the Agent's session list as the sidebar reads it:
// each conversation listed, and who opened it to hand it work.
func studioListDelegated(t *testing.T, h *harness, agentID string) map[string]string {
	t.Helper()
	resp := h.do(http.MethodGet, "/api/apps/"+agentID+"/sessions", "")
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("session list: %d", resp.StatusCode)
	}
	var out struct {
		Sessions []struct {
			ID          string `json:"id"`
			DelegatedBy string `json:"delegated_by"`
		} `json:"sessions"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	rows := map[string]string{}
	for _, s := range out.Sessions {
		rows[s.ID] = s.DelegatedBy
	}
	return rows
}

// The session list says which conversations an assistant opened to hand them
// work (walkthrough of 2026-11-15, row 32: three rows named alike by the
// assistant could not be told apart). One the user opened stays theirs, also
// when the assistant later carries work on in it, and the conversation takes
// no role from it.
func TestTheSessionListSaysWhichConversationsTheAssistantOpened(t *testing.T) {
	noCatalogCache(t)
	h, _ := newAssistantHarness(t)
	a := createStudioAgent(t, h, "Assistant", "", "ready")
	earlier := createStudioConversationBody(t, h, a.ID, `{}`).ID
	studioAsk(t, h, earlier, "做一个天坛网页")
	router := ensureRouter(t, h, a.ID)

	studioAsk(t, h, router, "帮我写 notes/a.md")
	waitAssistant(t, h, a.ID, func(items []workStatus) bool { return len(items) == 1 && items[0].State == "done" })
	studioAsk(t, h, router, "接着原会话 "+earlier+" 做一个天坛网页 重启网站")
	items := waitAssistant(t, h, a.ID, func(items []workStatus) bool {
		return len(items) == 2 && items[0].LastReport != nil && items[1].LastReport != nil
	})
	opened := ""
	for _, it := range items {
		if !it.Adopted {
			opened = it.WorkerSessionID
		}
	}
	if opened == "" || opened == earlier {
		t.Fatalf("items = %+v, want one in a new conversation", items)
	}

	rows := studioListDelegated(t, h, a.ID)
	if by, listed := rows[opened]; !listed || by != delegatedByAssistant {
		t.Errorf("the conversation the assistant opened: listed %v, delegated_by %q", listed, by)
	}
	if by, listed := rows[earlier]; !listed || by != "" {
		t.Errorf("the user's own conversation, given work later: listed %v, delegated_by %q", listed, by)
	}
	if by := rows[router]; by != "" {
		t.Errorf("the assistant's own conversation says %q", by)
	}
	if b, _ := h.mgr.studio.binding(opened); b.Assistant != nil {
		t.Fatalf("the conversation took a role: %+v", b.Assistant)
	}
}

// What the account's assistant opens in another Agent says so in that
// Agent's list.
func TestTheSessionListSaysWhichConversationsTheAccountsAssistantOpened(t *testing.T) {
	ttl := assistantCatalogTTL
	assistantCatalogTTL = 0
	t.Cleanup(func() { assistantCatalogTTL = ttl })
	h, _ := newSuperHarness(t)
	writer := createStudioAgent(t, h, "写作", "write things", "ready")
	mine := createStudioConversationBody(t, h, writer.ID, `{}`).ID
	got := ensureSuper(t, h)
	studioAsk(t, h, got.SessionID, "把周报交给写作")
	var worker string
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) && worker == "" {
		if items := superStatus(t, h).Items; len(items) == 1 && items[0].WorkerSessionID != "" {
			worker = items[0].WorkerSessionID
		}
		time.Sleep(30 * time.Millisecond)
	}
	if worker == "" {
		t.Fatal("no work item started")
	}
	rows := studioListDelegated(t, h, writer.ID)
	if by := rows[worker]; by != delegatedByAccount {
		t.Errorf("the conversation the account's assistant opened says %q", by)
	}
	if by, listed := rows[mine]; !listed || by != "" {
		t.Errorf("the user's own conversation: listed %v, delegated_by %q", listed, by)
	}
}
