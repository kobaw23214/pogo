package web

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/yosukeno/pogo/identity"
	"github.com/yosukeno/pogo/session"
	"github.com/yosukeno/pogo/tools"
)

// conversationLeftovers makes, for one conversation, what deleting it used
// to leave: its structured answers, its subagents (a retained one in the
// registry and a delegated one its results name), its Skill package data and
// its sentinel receipts. It returns the files.
func (p *agentPurgeHarness) conversationLeftovers(token, sid string, owner identity.Scope) []string {
	p.t.Helper()
	t, m := p.t, p.mgr
	tp := m.transcriptPath(sid)
	cwd := p.session(sid).cwd
	files := []string{writePurgeFixture(t, userInputStorePath(tp), `{"version":1,"records":[]}`)}
	key := sha256.Sum256([]byte(sid))
	for _, base := range []string{"session-files", "session-artifacts"} {
		files = append(files, writePurgeFixture(t, filepath.Join(p.skills.Root, base, hex.EncodeToString(key[:]), "data.txt"), "skill data"))
	}
	files = append(files, writePurgeFixture(t, filepath.Join(m.cfg.SessionDir, "sentinels", "receipts", sid, "wake.json"), `{}`))
	children := filepath.Join(m.cfg.SessionDir, session.SubagentDirName)
	retained, err := session.CreateMultiOwner(children, cwd, "k3")
	if err != nil {
		t.Fatal(err)
	}
	delegated, err := session.CreateMultiOwner(children, cwd, "k3")
	if err != nil {
		t.Fatal(err)
	}
	files = append(files, retained.Path(), delegated.Path(), writePurgeFixture(t, delegated.Path()+".waiting.json", `{}`))
	registry := filepath.Join(m.cfg.SessionDir, subagentRegistryDir(&owner, sid))
	files = append(files, writePurgeFixture(t, filepath.Join(registry, "agent_00000000000000000000000000000002.json"),
		`{"agent_id":"agent_00000000000000000000000000000002","session":"`+retained.Path()+`","version":1,"parent_session_id":"`+sid+`"}`))
	appendPurgeFixture(t, tp, `{"id":"fixture0000000002","type":"message","time":1,"message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"call_sub","text":"done","details":{"id":"sub","mode":"explore","session":"`+delegated.Path()+`","turns":1,"exit_code":0}}]}}`+"\n")
	return files
}

func indexedSessions(t *testing.T, dir string) []string {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+filepath.Join(dir, session.IndexName)+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rows, err := db.Query(`SELECT sid FROM sessions`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var sid string
		if rows.Scan(&sid) == nil {
			out = append(out, sid)
		}
	}
	return out
}

func TestDeletingAConversationRemovesWhatItKeptElsewhere(t *testing.T) {
	p := newAgentPurgeHarness(t)
	m := p.mgr
	alice := identity.LocalScope("alice")
	a := p.agentOf(aliceToken, "交给它做事的助手")
	sid := p.studioConversationAs(aliceToken, a.ID)
	p.askedAndAnswered(aliceToken, sid, "第一次问", nil)
	keep := p.studioConversationAs(aliceToken, a.ID)
	p.askedAndAnswered(aliceToken, keep, "另一段对话", nil)
	p.expect(aliceToken, http.MethodPatch, "/api/sessions/"+sid, `{"title":"有名字的对话"}`, http.StatusNoContent)
	gone := p.conversationLeftovers(aliceToken, sid, alice)
	kept := p.conversationLeftovers(aliceToken, keep, alice)
	records := transcriptRecordIDs(t, m.transcriptPath(sid))
	keptRecords := transcriptRecordIDs(t, m.transcriptPath(keep))
	root := m.UserRoot(alice)

	// Work items it carries in the assistant mode's ledger and the account
	// assistant's, open and finished, and one another conversation carries.
	now := assistantNow()
	ledger := assistantLedger{Version: assistantLedgerVersion, AgentID: a.ID, NextSeq: 4, Items: []workItem{
		{ID: "w1", Title: "交给它的事", WorkerSessionID: sid, State: "open", CreatedAt: now, UpdatedAt: now},
		{ID: "w2", Title: "另一件事", WorkerSessionID: keep, State: "open", CreatedAt: now, UpdatedAt: now},
		{ID: "w3", Title: "做完的事", WorkerSessionID: sid, State: "done", Outcome: "done", CreatedAt: now, UpdatedAt: now, ClosedAt: now},
	}}
	raw, _ := json.Marshal(ledger)
	ledgerPath, _ := m.assistantLedgerPath(&alice, a.ID)
	writePurgeFixture(t, ledgerPath, string(raw))
	super := superLedger{Version: superLedgerVersion, NextSeq: 2, Items: []superItem{
		{ID: "s1", AgentID: a.ID, AgentName: a.Name, Title: "总助理派的事", WorkerSessionID: sid, State: "open", CreatedAt: now, UpdatedAt: now},
	}}
	raw, _ = json.Marshal(super)
	writePurgeFixture(t, m.superLedgerPath(&alice), string(raw))

	// The checks see what is to go before it goes.
	for _, path := range append(slices.Clone(gone), kept...) {
		if !awExists(path) {
			t.Fatalf("fixture is missing %s", path)
		}
	}
	refs := checkpointRefs(t, m.cfg.SessionDir, root)
	if !slices.ContainsFunc(refs, func(ref string) bool { return slices.Contains(records, ref) }) || !slices.ContainsFunc(refs, func(ref string) bool { return slices.Contains(keptRecords, ref) }) {
		t.Fatalf("no restore points to tell apart: %v", refs)
	}
	if indexed := indexedSessions(t, m.cfg.SessionDir); !slices.Contains(indexed, sid) || !slices.Contains(indexed, keep) {
		t.Fatalf("index: %v", indexed)
	}
	journal := tools.NewDirJournal(filepath.Join(m.cfg.SessionDir, "journal", journalDirKey(root)), root)
	touched := func(id string) bool {
		return slices.ContainsFunc(journal.List(), func(e tools.JournalEntry) bool { return e.Sid == id })
	}
	if !touched(sid) {
		t.Fatalf("the journal has no file first touched by %s: %+v", sid, journal.List())
	}
	if rec, err := m.cfg.Catalog.OwnerOf(context.Background(), sid); err != nil || rec.Title == "" {
		t.Fatalf("catalog row has no title to clear: %+v %v", rec, err)
	}

	p.expect(aliceToken, http.MethodDelete, "/api/sessions/"+sid, "", http.StatusNoContent)

	for _, path := range gone {
		if awExists(path) {
			t.Errorf("deleting the conversation left %s", path)
		}
	}
	for _, path := range kept {
		if !awExists(path) {
			t.Errorf("deleting one conversation removed another's %s", path)
		}
	}
	if awExists(filepath.Join(m.cfg.SessionDir, subagentRegistryDir(&alice, sid))) {
		t.Error("the subagent registry is still there")
	}
	left := checkpointRefs(t, m.cfg.SessionDir, root)
	for _, ref := range left {
		if slices.Contains(records, ref) {
			t.Errorf("restore point %s is still there", ref)
		}
	}
	if !slices.ContainsFunc(left, func(ref string) bool { return slices.Contains(keptRecords, ref) }) {
		t.Error("the other conversation's restore points went")
	}
	if indexed := indexedSessions(t, m.cfg.SessionDir); slices.Contains(indexed, sid) || !slices.Contains(indexed, keep) {
		t.Errorf("index after: %v", indexed)
	}
	journal = tools.NewDirJournal(filepath.Join(m.cfg.SessionDir, "journal", journalDirKey(root)), root)
	if touched(sid) || len(journal.List()) == 0 {
		t.Errorf("journal after: %+v", journal.List())
	}
	if rec, err := m.cfg.Catalog.OwnerOf(context.Background(), sid); err != nil || rec.Title != "" || rec.State != "deleted" {
		t.Errorf("catalog row after: %+v %v", rec, err)
	}
	// The work it carried is dropped, with why; the rest is as it was.
	m.assistant.mu.Lock()
	after, err := m.loadLedgerLocked(&alice, a.ID)
	m.assistant.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][2]string{"w1": {"dropped", deletedWorkNote}, "w2": {"open", ""}, "w3": {"done", ""}}
	for _, it := range after.Items {
		if w, ok := want[it.ID]; ok && (it.State != w[0] || it.Note != w[1]) {
			t.Errorf("item %s: %s %q, want %s %q", it.ID, it.State, it.Note, w[0], w[1])
		}
	}
	superLedgerMu.Lock()
	afterSuper, err := m.loadSuperLedgerLocked(&alice)
	superLedgerMu.Unlock()
	if err != nil || len(afterSuper.Items) != 1 || afterSuper.Items[0].State != "dropped" || afterSuper.Items[0].Note != deletedWorkNote {
		t.Errorf("account assistant's ledger: %+v %v", afterSuper, err)
	}
	if _, err := os.Stat(m.transcriptPath(keep)); err != nil {
		t.Errorf("the other conversation went: %v", err)
	}
}
