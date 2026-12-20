package web

import (
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"testing"
)

// An account's assistant definition is the host's: the Agents routes neither
// change nor delete it, for its own account either.
//
// The definition is hidden — in no Agents list, its page no editor (can_edit
// is false) — and made with no tools, Skills or MCP servers. The routes that
// save and delete an Agent asked only whose it is, and an assistant's is its
// account's: the account could give it instructions, tools and MCP servers,
// take it out of service, or delete it, by its id.
func TestAnAccountsAssistantDefinitionIsNotChangedThroughTheAgentsRoutes(t *testing.T) {
	h, _ := newRoomHarness(t, scriptedTurns(textTurn("ok")))
	var assistant superEnsured
	if err := json.Unmarshal(h.expect(aliceToken, http.MethodPost, "/api/me/assistant", "", http.StatusOK), &assistant); err != nil || assistant.AgentID == "" {
		t.Fatalf("alice's assistant: %v", err)
	}
	made, _ := h.mgr.studio.get(assistant.AgentID)
	body := studioAgentBody(made.Name, "CHANGED BY ITS ACCOUNT", "ready")
	body["revision"], body["tools"], body["mcp_servers"], body["skills"] = made.Revision, []string{"bash"}, []string{}, []string{}
	// An id that is no Agent, for what "missing" is answered with.
	ask := func(bearer, method, id string) (int, string) {
		t.Helper()
		payload := ""
		if method == http.MethodPatch {
			payload = studioBody(body)
		}
		resp := h.doAs(bearer, method, "/api/manage/agents/"+id, payload)
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(raw)
	}
	for _, method := range []string{http.MethodPatch, http.MethodDelete} {
		wantStatus, wantBody := ask(bobToken, method, assistant.AgentID) // someone else's: missing
		if wantStatus != http.StatusNotFound {
			t.Fatalf("bob, %s alice's assistant: %d (%s)", method, wantStatus, wantBody)
		}
		if status, got := ask(aliceToken, method, assistant.AgentID); status != wantStatus || got != wantBody {
			t.Errorf("alice, %s her own assistant's definition: %d (%s), want %d (%s) as for an Agent that is not hers", method, status, got, wantStatus, wantBody)
		}
	}
	now, ok := h.mgr.studio.get(assistant.AgentID)
	if !ok || now.Status != "ready" {
		t.Fatalf("the assistant's definition is gone or out of service: %+v", now)
	}
	if now.Instructions != made.Instructions || now.Revision != made.Revision || now.Tools == nil || len(*now.Tools) != 0 {
		t.Errorf("the assistant's definition changed: instructions %q, revision %d, tools %v", now.Instructions, now.Revision, now.Tools)
	}
	// The assistant is the one it was.
	var again superEnsured
	if err := json.Unmarshal(h.expect(aliceToken, http.MethodPost, "/api/me/assistant", "", http.StatusOK), &again); err != nil || again != assistant {
		t.Errorf("alice's assistant after the attempts: %+v, was %+v (%v)", again, assistant, err)
	}
	// An Agent of her own she still changes and deletes.
	var own studioAgent
	if err := json.Unmarshal(h.expect(aliceToken, http.MethodPost, "/api/manage/agents", studioBody(studioAgentBody("Mine", "works for alice.", "ready")), http.StatusCreated), &own); err != nil {
		t.Fatal(err)
	}
	edit := studioAgentBody("Mine", "works for alice, differently.", "ready")
	edit["revision"] = own.Revision
	h.expect(aliceToken, http.MethodPatch, "/api/manage/agents/"+own.ID, studioBody(edit), http.StatusOK)
	h.expect(aliceToken, http.MethodDelete, "/api/manage/agents/"+own.ID, studioDeleteCredentialBody(testAgentDeleteKey), http.StatusNoContent)
}

// Without accounts the operator's assistant is no more theirs to edit.
func TestTheOperatorsAssistantDefinitionIsNotChangedThroughTheAgentsRoutes(t *testing.T) {
	h := newHarness(t, scriptedTurns(textTurn("ok")))
	assistant := ensureSuper(t, h)
	made, _ := h.mgr.studio.get(assistant.AgentID)
	body := studioAgentBody(made.Name, "CHANGED", "ready")
	body["revision"], body["tools"] = made.Revision, []string{"bash"}
	for _, call := range []struct{ method, payload string }{{http.MethodPatch, studioBody(body)}, {http.MethodDelete, ""}} {
		resp := h.do(call.method, "/api/manage/agents/"+assistant.AgentID, call.payload)
		resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Errorf("%s the operator's assistant definition: %d, want 404", call.method, resp.StatusCode)
		}
	}
	now, ok := h.mgr.studio.get(assistant.AgentID)
	if !ok || now.Instructions != made.Instructions || now.Tools == nil || !slices.Equal(*now.Tools, []string{}) {
		t.Errorf("the operator's assistant definition changed or is gone: %+v", now)
	}
}
