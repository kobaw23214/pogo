package web

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// The memory page lists the caller's Agents, never another account's.
//
// Every account keeps its own Agents, and a published one is reached by its
// link and is "in nobody else's list" (studio_owners.go). The memory page was
// such a list: its scopes were built from every Agent on the server, so
// GET /api/memory/catalog and GET /api/memory/overview gave any account the id
// and the name of every other account's published Agents — and an
// administrator their drafts as well. The id is the link: with it the Agent's
// description, model, tools, skills and MCP servers can be read
// (GET /api/apps/{id}) and a conversation opened with it, from which its
// instructions can be asked for.
//
// The Agents listed are now the caller's own, and those of other accounts the
// caller already has a conversation with — reached by their link, so nothing
// the caller did not hold. Only existing Agent definitions have memory scopes.
func TestMemoryPageListsOnlyTheCallersAgents(t *testing.T) {
	h := newMultiuserHarness(t, scriptedTurns(textTurn("ok")))
	admin, alice, bob := h.token, h.alice(t), h.bob(t)

	create := func(bearer, name, status string) studioAgent {
		t.Helper()
		resp := h.doAs(bearer, http.MethodPost, "/api/manage/agents", studioBody(studioAgentBody(name, "persona of "+name, status)))
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusCreated {
			msg, _ := io.ReadAll(resp.Body)
			t.Fatalf("create %s: %d (%s)", name, resp.StatusCode, msg)
		}
		var a studioAgent
		if err := json.NewDecoder(resp.Body).Decode(&a); err != nil {
			t.Fatal(err)
		}
		return a
	}
	// An Agent from before ownership is the operators'.
	legacy, err := h.mgr.studio.put("", studioInputFor(t, "Legacy Ledger Bot"), 0)
	if err != nil {
		t.Fatal(err)
	}
	adminBot := create(admin, "Admin Payroll Bot", "ready")
	aliceBot := create(alice, "Alice Merger Bot", "ready")
	aliceDraft := create(alice, "Alice Draft Bot", "draft")

	page := func(bearer, path string) string {
		t.Helper()
		resp := h.doAs(bearer, http.MethodGet, path, "")
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s: %d (%s)", path, resp.StatusCode, body)
		}
		return string(body)
	}
	shows := func(body string, a studioAgent) bool {
		return strings.Contains(body, a.ID) || strings.Contains(body, a.Name)
	}
	for _, path := range []string{"/api/memory/catalog", "/api/memory/overview"} {
		// Bob has no Agent and no conversation: nothing of anyone's is his to see.
		body := page(bob, path)
		for _, a := range []studioAgent{adminBot, aliceBot, aliceDraft, legacy} {
			if shows(body, a) {
				t.Errorf("%s gave bob %q, an Agent that is not his", path, a.Name)
			}
		}
		// Alice sees her published Agent by its name, and nobody else's.
		body = page(alice, path)
		if !strings.Contains(body, aliceBot.ID) || !strings.Contains(body, aliceBot.Name) {
			t.Errorf("%s lacks alice's own Agent: %s", path, body)
		}
		for _, a := range []studioAgent{adminBot, legacy} {
			if shows(body, a) {
				t.Errorf("%s gave alice %q, an Agent that is not hers", path, a.Name)
			}
		}
		// An administrator sees their own and the operators' older ones, and
		// no other account's — a draft least of all.
		body = page(admin, path)
		for _, a := range []studioAgent{adminBot, legacy} {
			if !strings.Contains(body, a.ID) {
				t.Errorf("%s lacks the administrator's Agent %q", path, a.Name)
			}
		}
		for _, a := range []studioAgent{aliceBot, aliceDraft} {
			if shows(body, a) {
				t.Errorf("%s gave the administrator %q, another account's Agent", path, a.Name)
			}
		}
	}

	// The scope is not there to be written to either: a memory of an Agent the
	// caller neither owns nor uses is "not found", whatever id is sent.
	note := `{"path":"fact.md","type":"user","content":"kept by bob"}`
	scope := "/api/memory/notes?scope_id=" + url.QueryEscape("agent:"+aliceBot.ID)
	resp := h.doAs(bob, http.MethodPut, scope, note)
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("bob saving a note under an Agent he does not use: %d, want 404", resp.StatusCode)
	}

	// An Agent reached by its link and used is one of the caller's memories,
	// by its name: bob holds the link, and a conversation of his is with it.
	resp = h.doAs(bob, http.MethodPost, "/api/apps/"+aliceBot.ID+"/sessions", "{}")
	resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("bob opening a conversation with alice's published Agent: %d", resp.StatusCode)
	}
	for _, path := range []string{"/api/memory/catalog", "/api/memory/overview"} {
		body := page(bob, path)
		if !strings.Contains(body, aliceBot.ID) || !strings.Contains(body, aliceBot.Name) {
			t.Errorf("%s lacks the Agent bob has a conversation with: %s", path, body)
		}
		for _, a := range []studioAgent{adminBot, aliceDraft, legacy} {
			if shows(body, a) {
				t.Errorf("%s gave bob %q after he used another Agent", path, a.Name)
			}
		}
	}
	resp = h.doAs(bob, http.MethodPut, scope, note)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("bob saving a note under the Agent he uses: %d", resp.StatusCode)
	}
}
