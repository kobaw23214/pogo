package web

import (
	"encoding/json"
	"io"
	"net/http"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/yosukeno/pogo/identity"
	"github.com/yosukeno/pogo/llm"
)

// Every account keeps its own Agents: the Agents page lists only the
// caller's (drafts and instructions included), only the owner may edit or
// delete one, Agents from before ownership stay the operators', and a
// published Agent stays reachable by others through its link — with its
// public face only — which is what rooms and shared links rely on.
func TestStudioAgentsArePerAccount(t *testing.T) {
	h := newMultiuserHarness(t, scriptedTurns(textTurn("ok")))
	admin, alice, bob := h.token, h.alice(t), h.bob(t)

	create := func(bearer, name, instructions, status string) studioAgent {
		t.Helper()
		resp := h.doAs(bearer, http.MethodPost, "/api/manage/agents", studioBody(studioAgentBody(name, instructions, status)))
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
	type listed struct {
		Agents []struct {
			ID           string `json:"id"`
			Instructions string `json:"instructions"`
			Status       string `json:"status"`
		} `json:"agents"`
		CanManage bool `json:"can_manage"`
		Admin     bool `json:"admin"`
	}
	list := func(bearer string) listed {
		t.Helper()
		resp := h.doAs(bearer, http.MethodGet, "/api/manage/agents", "")
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("list: %d", resp.StatusCode)
		}
		var out listed
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	ids := func(l listed) map[string]bool {
		out := map[string]bool{}
		for _, a := range l.Agents {
			out[a.ID] = true
		}
		return out
	}
	status := func(bearer, method, path, body string) int {
		t.Helper()
		resp := h.doAs(bearer, method, path, body)
		resp.Body.Close()
		return resp.StatusCode
	}

	// An Agent written before ownership (no entry) stays the operators'.
	legacy, err := h.mgr.studio.put("", studioInputFor(t, "Legacy Bot"), 0)
	if err != nil {
		t.Fatal(err)
	}
	adminBot := create(admin, "Admin Bot", "ADMIN persona.", "ready")
	aliceDraft := create(alice, "Alice Draft", "ALICE draft persona.", "draft")
	aliceBot := create(alice, "Alice Bot", "ALICE persona.", "ready")

	// Lists: each account sees its own, drafts and instructions included.
	if got := ids(list(alice)); len(got) != 2 || !got[aliceDraft.ID] || !got[aliceBot.ID] {
		t.Fatalf("alice's Agents = %v, want her draft and her ready Agent only", got)
	}
	for _, a := range list(alice).Agents {
		if a.Instructions == "" {
			t.Fatalf("alice's own Agent %s lacks its instructions", a.ID)
		}
	}
	if got := ids(list(admin)); len(got) != 2 || !got[adminBot.ID] || !got[legacy.ID] {
		t.Fatalf("admin's Agents = %v, want Admin Bot and the legacy Agent", got)
	}
	if got := list(bob); len(got.Agents) != 0 || !got.CanManage || got.Admin {
		t.Fatalf("bob = %+v, want no Agents, can_manage true, admin false", got)
	}
	if got := list(admin); !got.CanManage || !got.Admin {
		t.Fatalf("admin flags = %+v, want can_manage and admin", got)
	}

	// Only the owner edits or deletes; anyone else gets "not found".
	edit := studioBody(map[string]any{"name": "Renamed", "description": "x", "instructions": "y", "model": "k3",
		"status": "ready", "color": "indigo", "icon": "spark", "category": "general", "starters": []string{}, "revision": 1})
	for _, check := range []struct {
		bearer, method, path string
	}{
		{alice, http.MethodPatch, "/api/manage/agents/" + adminBot.ID},
		{alice, http.MethodDelete, "/api/manage/agents/" + adminBot.ID},
		{alice, http.MethodPatch, "/api/manage/agents/" + legacy.ID},
		{bob, http.MethodPatch, "/api/manage/agents/" + aliceBot.ID},
		{bob, http.MethodDelete, "/api/manage/agents/" + aliceBot.ID},
		{admin, http.MethodPatch, "/api/manage/agents/" + aliceBot.ID},
		{admin, http.MethodDelete, "/api/manage/agents/" + aliceBot.ID},
	} {
		body := ""
		if check.method == http.MethodPatch {
			body = edit
		}
		if code := status(check.bearer, check.method, check.path, body); code != http.StatusNotFound {
			t.Fatalf("%s %s by a non-owner: %d, want 404", check.method, check.path, code)
		}
	}
	if code := status(alice, http.MethodPatch, "/api/manage/agents/"+aliceBot.ID, edit); code != http.StatusOK {
		t.Fatalf("alice edits her own Agent: %d, want 200", code)
	}
	if code := status(alice, http.MethodDelete, "/api/manage/agents/"+aliceDraft.ID, studioDeleteCredentialBody(testAgentDeleteKey)); code != http.StatusNoContent {
		t.Fatalf("alice deletes her own draft: %d, want 204", code)
	}

	// A published Agent is reachable by others through its link, public face
	// only; the owner reads the definition and may edit it.
	app := func(bearer, id string) (int, map[string]any) {
		t.Helper()
		resp := h.doAs(bearer, http.MethodGet, "/api/apps/"+id, "")
		defer resp.Body.Close()
		var out map[string]any
		json.NewDecoder(resp.Body).Decode(&out)
		return resp.StatusCode, out
	}
	if code, out := app(alice, adminBot.ID); code != http.StatusOK || out["instructions"] != "" || out["can_edit"] != false {
		t.Fatalf("alice opens Admin Bot: %d instructions=%v can_edit=%v, want 200, hidden, false", code, out["instructions"], out["can_edit"])
	}
	if code, out := app(admin, adminBot.ID); code != http.StatusOK || out["instructions"] != "ADMIN persona." || out["can_edit"] != true {
		t.Fatalf("admin opens Admin Bot: %d instructions=%v can_edit=%v", code, out["instructions"], out["can_edit"])
	}
	if code, out := app(admin, aliceBot.ID); code != http.StatusOK || out["can_edit"] != false || out["instructions"] != "" {
		t.Fatalf("admin opens Alice Bot: %d can_edit=%v instructions=%v, want 200, false, hidden", code, out["can_edit"], out["instructions"])
	}
	adminConversation := h.studioConversationAs(alice, adminBot.ID)
	ownConversation := h.studioConversationAs(alice, aliceBot.ID)

	// Starter cards of an Agent conversation are the Agent's: only its owner
	// saves their assets (an empty body is the handler's 400, past the gate).
	if code := status(alice, http.MethodPost, "/api/sessions/"+adminConversation+"/starter-assets", "{}"); code != http.StatusForbidden {
		t.Fatalf("alice saves starter assets for Admin Bot: %d, want 403", code)
	}
	if code := status(alice, http.MethodPost, "/api/sessions/"+ownConversation+"/starter-assets", "{}"); code == http.StatusForbidden {
		t.Fatalf("alice saves starter assets for her own Agent: still 403")
	}

	// Authoring surfaces are open to accounts; curating templates is not.
	for _, path := range []string{"/api/manage/capabilities", "/api/manage/templates"} {
		if code := status(bob, http.MethodGet, path, ""); code != http.StatusOK {
			t.Fatalf("bob GET %s: %d, want 200", path, code)
		}
	}
	if code := status(bob, http.MethodPost, "/api/manage/templates", `{"name":"Mine"}`); code != http.StatusForbidden {
		t.Fatalf("bob saves a template: %d, want 403", code)
	}

	// Ownership survives a restart, in its own file beside the registry.
	reopened, err := openStudioStore(filepath.Dir(h.mgr.studio.path))
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := reopened.ownerOf(aliceBot.ID); !ok || got != identity.LocalScope("alice") {
		t.Fatalf("alice's Agent after reopening belongs to %+v (%v)", got, ok)
	}
	if got, ok := reopened.ownerOf(legacy.ID); ok {
		t.Fatalf("the legacy Agent gained an owner after reopening: %+v", got)
	}

	// Another account with the admin grant manages the operators' older
	// Agents too, as every admin did before ownership — not alice's.
	h.armUsers(map[string]userRecord{
		"alice": {Username: "alice", Token: aliceToken},
		"bob":   {Username: "bob", Token: bobToken, Admin: true},
	})
	if got := ids(list(bob)); len(got) != 1 || !got[legacy.ID] {
		t.Fatalf("admin-flagged bob's Agents = %v, want only the legacy Agent", got)
	}
	if code := status(bob, http.MethodPatch, "/api/manage/agents/"+legacy.ID, studioBody(map[string]any{"name": "Legacy Renamed", "description": "x",
		"instructions": "y", "model": "k3", "status": "ready", "color": "indigo", "icon": "spark", "category": "general",
		"starters": []string{}, "revision": legacy.Revision})); code != http.StatusOK {
		t.Fatalf("admin-flagged bob edits the legacy Agent: %d, want 200", code)
	}
	if code := status(bob, http.MethodPatch, "/api/manage/agents/"+aliceBot.ID, edit); code != http.StatusNotFound {
		t.Fatalf("admin-flagged bob edits alice's Agent: %d, want 404", code)
	}
}

// The conversation count on an account's Agents is the account's own
// conversations with each. The list counted every conversation with the
// Agent, other accounts' with a published one included. The Agents page
// recounts what the caller owns over it (handleStudioList), so the page says
// the same before and after; the list no longer carries anyone else's number.
func TestAgentConversationCountIsTheViewersOwn(t *testing.T) {
	h := newMultiuserHarness(t, scriptedTurns(textTurn("ok")))
	var bot struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(h.expect(aliceToken, http.MethodPost, "/api/manage/agents", studioBody(studioAgentBody("Alice Bot", "helps.", "ready")), http.StatusCreated), &bot); err != nil {
		t.Fatal(err)
	}
	open := func(bearer string) {
		t.Helper()
		var out struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(h.expect(bearer, http.MethodPost, "/api/apps/"+bot.ID+"/sessions", "", http.StatusCreated), &out); err != nil {
			t.Fatal(err)
		}
		if err := h.session(out.ID).store.AppendAll([]llm.Message{
			llm.UserText("hello"),
			{Role: llm.RoleAssistant, Content: []llm.Block{{Type: llm.BlockText, Text: "hi"}}},
		}); err != nil {
			t.Fatal(err)
		}
	}
	open(aliceToken)
	open(bobToken)
	open(bobToken)

	count := -1
	for _, a := range h.mgr.studio.listOwned(identity.LocalScope("alice"), false) {
		if a.ID == bot.ID {
			count = a.ConversationCount
		}
	}
	if count != 1 {
		t.Errorf("alice's Agents list %d conversations with her Agent, want her own 1 (bob has 2 more)", count)
	}
	var page struct {
		Agents []struct {
			ID                string `json:"id"`
			ConversationCount int    `json:"conversation_count"`
		} `json:"agents"`
	}
	if err := json.Unmarshal(h.expect(aliceToken, http.MethodGet, "/api/manage/agents", "", http.StatusOK), &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Agents) != 1 || page.Agents[0].ID != bot.ID || page.Agents[0].ConversationCount != 1 {
		t.Errorf("alice's Agents page: %+v, want her Agent with her own 1 conversation", page.Agents)
	}
}

// The Agents page and an Agent's own conversation list ask the catalog once
// whose conversations these are, however many there are, and answer as they
// did when every conversation was asked about on its own: the caller's own
// conversations, and the group conversations of the rooms they are in.
func TestAgentListsReadOwnershipOnceAndCountAsBefore(t *testing.T) {
	h, _ := newRoomHarness(t, scriptedTurns(textTurn("ok")))
	var bot struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(h.expect(aliceToken, http.MethodPost, "/api/manage/agents", studioBody(studioAgentBody("Alice Bot", "helps.", "ready")), http.StatusCreated), &bot); err != nil {
		t.Fatal(err)
	}
	say := func(sid string, times int) {
		t.Helper()
		for i := 0; i < times; i++ {
			if err := h.session(sid).store.AppendAll([]llm.Message{
				llm.UserText("hello"),
				{Role: llm.RoleAssistant, Content: []llm.Block{{Type: llm.BlockText, Text: "hi"}}},
			}); err != nil {
				t.Fatal(err)
			}
		}
	}
	// alice: three conversations of her own, four things said in them.
	mine := map[string]bool{}
	for _, times := range []int{1, 2, 1} {
		sid := h.studioConversationAs(aliceToken, bot.ID)
		say(sid, times)
		mine[sid] = true
	}
	// bob: two of his own with the same Agent.
	bobs := map[string]bool{}
	for i := 0; i < 2; i++ {
		sid := h.studioConversationAs(bobToken, bot.ID)
		say(sid, 1)
		bobs[sid] = true
	}
	// And a room around the Agent that both are in: its conversation is
	// neither's own, and both reach it.
	_, roomSID := h.createRoom(aliceToken, bot.ID, "launch", "bob")
	say(roomSID, 1)

	reads := func(do func()) int64 {
		t.Helper()
		before := h.mgr.cfg.Catalog.Reads()
		do()
		return h.mgr.cfg.Catalog.Reads() - before
	}

	var page struct {
		Agents []struct {
			ID                 string `json:"id"`
			ConversationCount  int    `json:"conversation_count"`
			UserMessageCount   int    `json:"user_message_count"`
			LastConversationAt string `json:"last_conversation_at"`
		} `json:"agents"`
	}
	if n := reads(func() {
		if err := json.Unmarshal(h.expect(aliceToken, http.MethodGet, "/api/manage/agents", "", http.StatusOK), &page); err != nil {
			t.Fatal(err)
		}
	}); n != 1 {
		t.Errorf("the Agents page read the catalog %d times, want once for all six conversations with the Agent", n)
	}
	if len(page.Agents) != 1 || page.Agents[0].ID != bot.ID {
		t.Fatalf("alice's Agents page: %+v, want her one Agent", page.Agents)
	}
	if got := page.Agents[0]; got.ConversationCount != 4 || got.UserMessageCount != 5 || got.LastConversationAt == "" {
		t.Errorf("alice's Agent: %d conversations, %d messages, last %q; want her 3 and the room's 1, 5 messages, and a time (bob's 2 are not hers)",
			got.ConversationCount, got.UserMessageCount, got.LastConversationAt)
	}

	list := func(bearer string) (map[string]bool, int64) {
		t.Helper()
		var out struct {
			Sessions []struct {
				ID string `json:"id"`
			} `json:"sessions"`
		}
		n := reads(func() {
			if err := json.Unmarshal(h.expect(bearer, http.MethodGet, "/api/apps/"+bot.ID+"/sessions", "", http.StatusOK), &out); err != nil {
				t.Fatal(err)
			}
		})
		ids := map[string]bool{}
		for _, row := range out.Sessions {
			ids[row.ID] = true
		}
		return ids, n
	}
	want := func(own map[string]bool) map[string]bool {
		all := map[string]bool{roomSID: true}
		for id := range own {
			all[id] = true
		}
		return all
	}
	for _, c := range []struct {
		who    string
		bearer string
		own    map[string]bool
	}{{"alice", aliceToken, mine}, {"bob", bobToken, bobs}} {
		ids, n := list(c.bearer)
		if !reflect.DeepEqual(ids, want(c.own)) {
			t.Errorf("%s's conversations with the Agent: %v, want their own and the room's: %v", c.who, ids, want(c.own))
		}
		if n != 1 {
			t.Errorf("%s's conversation list read the catalog %d times, want once", c.who, n)
		}
	}
	// carol is in no room and has no conversation with the Agent.
	if ids, _ := list(carolToken); len(ids) != 0 {
		t.Errorf("carol's conversations with the Agent: %v, want none", ids)
	}
}

// studioInputFor is a minimal valid definition for writing to the store
// directly, the way Agents were written before per-account ownership.
func studioInputFor(t *testing.T, name string) studioInput {
	t.Helper()
	var in studioInput
	if err := json.Unmarshal([]byte(studioBody(studioAgentBody(name, "legacy persona.", "ready"))), &in); err != nil {
		t.Fatal(err)
	}
	return in
}
