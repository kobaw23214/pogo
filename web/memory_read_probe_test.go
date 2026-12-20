package web

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yosukeno/pogo/memory"
)

// The read-only disclosure reuses catalog, not a route that resolves an Agent
// id to a directory. Probe both pages, including requests carrying a foreign
// scope id: selecting that id from the returned catalog must yield no notes.
func TestMemoryReadProbeAccountBoundaries(t *testing.T) {
	h := newMultiuserHarness(t, scriptedTurns(textTurn("unused")))
	const adminCredential = "memory-probe-admin-account"
	h.armUsers(map[string]userRecord{
		"alice": {Username: "alice", Token: aliceToken},
		"bob":   {Username: "bob", Token: bobToken},
		"admin": {Username: "admin", Token: adminCredential, Admin: true},
	})
	type account struct {
		name, credential, content, dir string
		agent                          studioAgent
	}
	accounts := []account{
		{name: "alice", credential: aliceToken, content: "ALICE_MEMORY_PROBE"},
		{name: "bob", credential: bobToken, content: "BOB_MEMORY_PROBE"},
		{name: "admin", credential: adminCredential, content: "ADMIN_MEMORY_PROBE"},
	}
	for i := range accounts {
		a := &accounts[i]
		resp := h.doAs(a.credential, http.MethodPost, "/api/manage/agents", studioBody(studioAgentBody(a.name+" probe Agent", "", "ready")))
		if resp.StatusCode != http.StatusCreated {
			body, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			t.Fatalf("create %s Agent: %d %s", a.name, resp.StatusCode, body)
		}
		if err := json.NewDecoder(resp.Body).Decode(&a.agent); err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		owner := h.psrv.localIdentity(a.name).Scope
		a.dir = h.mgr.agentMemoryDir(&owner, a.agent.ID)
		writeMemoryReadProbeNote(t, a.dir, a.content)
	}
	type row struct {
		ID, Scope, Label string
		AgentID          string          `json:"agent_id"`
		Notes            json.RawMessage `json:"notes"`
	}
	fetch := func(t *testing.T, credential, path string, status int) ([]row, string) {
		t.Helper()
		resp := h.doAs(credential, http.MethodGet, path, "")
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != status {
			t.Fatalf("GET %s: %d, want %d: %s", path, resp.StatusCode, status, body)
		}
		if status != http.StatusOK {
			return nil, string(body)
		}
		if resp.Header.Get("Cache-Control") != "no-store" {
			t.Fatal("memory response may be cached")
		}
		var out struct{ Scopes []row }
		if err := json.Unmarshal(body, &out); err != nil {
			t.Fatal(err)
		}
		return out.Scopes, string(body)
	}
	for _, viewer := range accounts {
		for _, endpoint := range []string{"/api/memory/overview", "/api/memory/catalog"} {
			paths := []string{endpoint}
			for _, other := range accounts {
				if other.name != viewer.name {
					paths = append(paths, endpoint+"?scope_id="+url.QueryEscape("agent:"+other.agent.ID))
				}
			}
			for _, path := range paths {
				t.Run(viewer.name+"/"+path, func(t *testing.T) {
					rows, raw := fetch(t, viewer.credential, path, http.StatusOK)
					found := false
					for _, sc := range rows {
						if sc.Scope != memory.ScopeAgent {
							continue
						}
						if sc.ID != "agent:"+viewer.agent.ID || sc.AgentID != viewer.agent.ID || sc.Label != viewer.agent.Name {
							t.Fatalf("foreign or mislabelled scope: %+v", sc)
						}
						found = true
						if endpoint == "/api/memory/overview" {
							if string(sc.Notes) != "1" || strings.Contains(raw, viewer.content) {
								t.Fatalf("overview should count, not carry the note: %s", raw)
							}
						} else {
							var notes []memory.Note
							if err := json.Unmarshal(sc.Notes, &notes); err != nil || len(notes) != 1 || notes[0].Path != "probe.md" || notes[0].Content != viewer.content+"\nSecond line.\n" || notes[0].Description != "Probe summary" || notes[0].Modified.IsZero() {
								t.Fatalf("catalog detail: %s (%v)", sc.Notes, err)
							}
						}
					}
					if !found {
						t.Fatal("own Agent missing")
					}
					for _, other := range accounts {
						if other.name != viewer.name && (strings.Contains(raw, other.agent.ID) || strings.Contains(raw, other.agent.Name) || strings.Contains(raw, other.content)) {
							t.Fatalf("%s received %s's Agent or content: %s", viewer.name, other.name, raw)
						}
					}
				})
			}
		}
	}
	for _, endpoint := range []string{"/api/memory/overview", "/api/memory/catalog"} {
		for _, a := range accounts {
			path := endpoint + "?scope_id=" + url.QueryEscape("agent:"+a.agent.ID)
			t.Run("anonymous/"+path, func(t *testing.T) {
				_, raw := fetch(t, "", path, http.StatusUnauthorized)
				for _, a := range accounts {
					if strings.Contains(raw, a.agent.ID) || strings.Contains(raw, a.content) {
						t.Fatalf("unauthenticated memory leaked: %s", raw)
					}
				}
			})
		}
	}

	// Deleting the definition also removes all of its memory.
	alice := accounts[0]
	resp := h.doAs(alice.credential, http.MethodDelete, "/api/manage/agents/"+alice.agent.ID, studioDeleteCredentialBody(testAgentDeleteKey))
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete Agent: %d", resp.StatusCode)
	}
	for _, endpoint := range []string{"/api/memory/overview", "/api/memory/catalog"} {
		t.Run("deleted/"+endpoint, func(t *testing.T) {
			rows, raw := fetch(t, alice.credential, endpoint, http.StatusOK)
			for _, sc := range rows {
				if sc.AgentID == alice.agent.ID {
					t.Fatalf("deleted Agent is still listed: %s", raw)
				}
			}
		})
		for _, other := range accounts[1:] {
			t.Run("deleted/"+other.name+endpoint, func(t *testing.T) {
				_, raw := fetch(t, other.credential, endpoint+"?scope_id="+url.QueryEscape("agent:"+alice.agent.ID), http.StatusOK)
				if strings.Contains(raw, alice.agent.ID) || strings.Contains(raw, alice.content) {
					t.Fatalf("deleted Agent memory crossed account boundary: %s", raw)
				}
			})
		}
	}
	clearPath := "/api/memory/clear?scope_id=" + url.QueryEscape("agent:"+alice.agent.ID)
	for _, test := range []struct {
		name, credential string
		status           int
	}{
		{"bob cannot clear alice", accounts[1].credential, http.StatusNotFound},
		{"admin cannot clear alice", accounts[2].credential, http.StatusNotFound},
		{"anonymous cannot clear", "", http.StatusUnauthorized},
		{"deleted Agent is no longer a scope", alice.credential, http.StatusNotFound},
	} {
		t.Run(test.name, func(t *testing.T) {
			resp := h.doAs(test.credential, http.MethodPost, clearPath, "")
			defer resp.Body.Close()
			if resp.StatusCode != test.status {
				t.Fatalf("clear: %d, want %d", resp.StatusCode, test.status)
			}
		})
	}
	if notes, err := memory.ListNotes(alice.dir); err != nil || len(notes) != 0 {
		t.Fatalf("deleted Agent not cleared: %+v / %v", notes, err)
	}
	for _, endpoint := range []string{"/api/memory/overview", "/api/memory/catalog"} {
		_, raw := fetch(t, alice.credential, endpoint, http.StatusOK)
		if strings.Contains(raw, alice.agent.ID) || strings.Contains(raw, alice.content) {
			t.Fatalf("empty deleted Agent still listed: %s", raw)
		}
	}
	for _, a := range accounts[1:] {
		if notes, err := memory.ListNotes(a.dir); err != nil || len(notes) != 1 || !strings.Contains(notes[0].Content, a.content) {
			t.Fatalf("clear affected %s: %+v / %v", a.name, notes, err)
		}
	}
}

func writeMemoryReadProbeNote(t *testing.T, dir, content string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	// The same plain frontmatter and body a session writes, without invoking
	// a model or the management API to seed the probe.
	if err := os.WriteFile(filepath.Join(dir, "probe.md"), []byte("---\ntype: project\ndescription: Probe summary\n---\n\n"+content+"\nSecond line.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestMemoryReadProbeSingleUserWorkspace(t *testing.T) {
	h := newHarness(t, scriptedTurns(textTurn("unused")))
	a := createStudioAgent(t, h, "Workspace Agent", "", "ready")
	writeMemoryReadProbeNote(t, h.mgr.agentMemoryDir(nil, a.ID), "WORKSPACE_MEMORY_PROBE")
	catalog := decodeManagedMemoryCatalog(t, h.do(http.MethodGet, "/api/memory/catalog", ""))
	sc := managedMemoryScopeByID(t, catalog, "agent:"+a.ID)
	if sc.Label != a.Name || len(sc.Notes) != 1 || !strings.Contains(sc.Notes[0].Content, "WORKSPACE_MEMORY_PROBE") {
		t.Fatalf("single-user catalog: %+v", sc)
	}
	view := memoryCall(t, h, http.MethodGet, "/api/memory/overview", "", http.StatusOK)
	if row := overviewScope(t, view, sc.ID); row["notes"] != float64(1) || row["label"] != a.Name {
		t.Fatalf("single-user overview: %v", row)
	}
}
