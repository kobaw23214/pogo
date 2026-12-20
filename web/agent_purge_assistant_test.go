package web

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yosukeno/pogo/identity"
	"github.com/yosukeno/pogo/taskqueue"
	"github.com/yosukeno/pogo/tools"
)

// finishedAgentRun is a completed execution of the Agent's in the task
// center, owned by owner.
func finishedAgentRun(t *testing.T, m *Manager, owner *identity.Scope, aid, key string) string {
	t.Helper()
	db := taskRunsDB(t, m)
	// Keep the live pump from claiming it between Enqueue and Claim.
	m.taskRuns.mu.Lock()
	r, _, err := db.Enqueue(taskqueue.Request{TaskID: "test-purge:" + key, Source: "test-reservation", SourceID: "host-test", Trigger: "test", TriggerID: key, DefinitionHash: "fixture", OwnerID: sessionResultOwnerKey(owner), AgentID: aid, Title: "Purge fixture run"})
	if err == nil {
		r, err = db.Claim(r.ID, 10000)
	}
	m.taskRuns.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Finish(r.ID, r.Revision, taskqueue.Outcome{Status: taskqueue.Completed}); err != nil {
		t.Fatal(err)
	}
	return r.ID
}

func TestDeletingAnAgentTakesItOutOfTheAssistantFiles(t *testing.T) {
	p := newAgentPurgeHarness(t)
	m := p.mgr
	gone := p.agentOf(aliceToken, "Purged")
	other := p.agentOf(aliceToken, "Stays")
	aid := gone.ID
	alice, bob := identity.LocalScope("alice"), identity.LocalScope("bob")

	// Alice's account assistant delegated to both Agents, in every state.
	brief := func(text string) tools.WorkBrief {
		return tools.WorkBrief{Objective: text, Context: text + " (context)"}
	}
	item := func(id, agent, name, state, text string) superItem {
		return superItem{ID: id, AgentID: agent, AgentName: name, Title: text, Brief: brief(text), WorkerSessionID: "sess-" + id, Folder: "agents/" + agent, State: state, CreatedAt: "2026-12-01T00:00:00Z", UpdatedAt: "2026-12-01T00:00:00Z"}
	}
	goneText := map[string]string{"open": "整理退货单据-甲", "done": "核对上月报销-乙", "dropped": "联系供应商改期-丙"}
	ledger := &superLedger{Version: superLedgerVersion, AgentID: "assistant-of-alice", RouterSessionID: "router-alice", NextSeq: 8}
	for i, state := range []string{"open", "done", "dropped"} {
		ledger.Items = append(ledger.Items, item(fmt.Sprintf("s%d", 2*i+1), aid, gone.Name, state, goneText[state]))
		ledger.Items = append(ledger.Items, item(fmt.Sprintf("s%d", 2*i+2), other.ID, other.Name, state, "另一个 Agent 的事-"+state))
	}
	ledger.Items[0].NoticePending, ledger.Items[0].NoticeAt = "<task-notification>"+goneText["open"]+"</task-notification>", 1
	superLedgerMu.Lock()
	err := m.saveSuperLedgerLocked(&alice, ledger)
	superLedgerMu.Unlock()
	if err != nil {
		t.Fatal(err)
	}

	// Alice's task inbox, with a run of each Agent opened and one id the
	// task center does not know.
	goneRun := finishedAgentRun(t, m, &alice, aid, "gone")
	otherRun := finishedAgentRun(t, m, &alice, other.ID, "other")
	taskInboxMu.Lock()
	err = m.saveTaskInboxLocked(&alice, taskInbox{Created: 5, Seen: map[string]int64{aid: 10, other.ID: 20}, Opened: []string{goneRun, "unknown-run", otherRun}})
	taskInboxMu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	// And her standing choices for both.
	if err := m.rememberView(&alice, aid, agentViewSession); err != nil {
		t.Fatal(err)
	}
	if err := m.rememberView(&alice, other.ID, agentViewAssistant); err != nil {
		t.Fatal(err)
	}
	// Carol's choices are in her file and in no kept copy: nothing of hers
	// was read since the server started.
	carol := identity.LocalScope("carol")
	writeAssistantFixture(t, m.approvalPath(&carol), `{"version":1,"agents":{"`+aid+`":{"default":"auto","view":"session"},"`+other.ID+`":{"default":"strict","view":"assistant"}}}`)
	if _, kept := m.assistant.approval.Load(m.approvalPath(&carol)); kept {
		t.Fatal("carol's choices are kept before anything read them")
	}

	assistantFiles := []string{m.superLedgerPath(&alice), m.taskInboxPath(&alice), m.approvalPath(&alice)}
	ids := append([]string{aid, goneRun}, slices.Collect(func(yield func(string) bool) {
		for _, text := range goneText {
			if !yield(text) {
				return
			}
		}
	})...)
	before := purgeMentions(t, aid, ids, m.assistantDir(&alice))
	for _, path := range assistantFiles {
		if !slices.ContainsFunc(before, func(hit string) bool { return strings.HasPrefix(hit, path+":") }) {
			t.Fatalf("the check does not see the Agent in %s before the deletion:\n%s", path, strings.Join(before, "\n"))
		}
	}

	p.deleteAgentAs(aliceToken, aid, http.StatusNoContent)

	// The ledger keeps the other Agent's items, as they were, and the rest.
	raw, err := os.ReadFile(m.superLedgerPath(&alice))
	if err != nil {
		t.Fatal(err)
	}
	var after superLedger
	if err := json.Unmarshal(raw, &after); err != nil {
		t.Fatalf("ledger is not valid JSON: %v\n%s", err, raw)
	}
	var wantItems []superItem
	for _, it := range ledger.Items {
		if it.AgentID != aid {
			wantItems = append(wantItems, it)
		}
	}
	if purgeJSON(after.Items) != purgeJSON(wantItems) {
		t.Errorf("ledger items = %s\nwant %s", purgeJSON(after.Items), purgeJSON(wantItems))
	}
	if after.Version != superLedgerVersion || after.NextSeq != 8 || after.AgentID != "assistant-of-alice" || after.RouterSessionID != "router-alice" {
		t.Errorf("ledger header changed: %+v", after)
	}
	superLedgerMu.Lock()
	_, err = m.loadSuperLedgerLocked(&alice)
	superLedgerMu.Unlock()
	if err != nil {
		t.Errorf("ledger does not load: %v", err)
	}

	// The inbox keeps the other Agent's look and run, and the unknown id.
	raw, err = os.ReadFile(m.taskInboxPath(&alice))
	if err != nil {
		t.Fatal(err)
	}
	var inbox taskInbox
	if err := json.Unmarshal(raw, &inbox); err != nil {
		t.Fatal(err)
	}
	if inbox.Created != 5 || len(inbox.Seen) != 1 || inbox.Seen[other.ID] != 20 || !slices.Equal(inbox.Opened, []string{"unknown-run", otherRun}) {
		t.Errorf("inbox = %+v", inbox)
	}
	// The approval choices keep the other Agent's, in the file and the kept copy.
	if got := m.agentApprovalOf(&alice, other.ID); got.View != agentViewAssistant {
		t.Errorf("other Agent's view = %+v", got)
	}
	if got := m.agentApprovalOf(&alice, aid); got != (agentApproval{}) {
		t.Errorf("deleted Agent's approval is still kept: %+v", got)
	}
	raw, err = os.ReadFile(m.approvalPath(&alice))
	if err != nil {
		t.Fatal(err)
	}
	var approvals approvalFile
	if err := json.Unmarshal(raw, &approvals); err != nil || len(approvals.Agents) != 1 || approvals.Agents[other.ID].View != agentViewAssistant {
		t.Errorf("approval file = %s (%v)", raw, err)
	}
	// Carol's file was read and written back by the deletion without a
	// copy of it being kept; what reads it next reads the file.
	if _, kept := m.assistant.approval.Load(m.approvalPath(&carol)); kept {
		t.Error("the deletion kept a copy of carol's choices")
	}
	raw, err = os.ReadFile(m.approvalPath(&carol))
	if err != nil {
		t.Fatal(err)
	}
	approvals = approvalFile{}
	if err := json.Unmarshal(raw, &approvals); err != nil || approvals.Version != 1 || len(approvals.Agents) != 1 || approvals.Agents[other.ID] != (agentApproval{Default: "strict", View: agentViewAssistant}) {
		t.Errorf("carol's approval file = %s (%v)", raw, err)
	}
	if got := m.agentApprovalOf(&carol, other.ID); got != (agentApproval{Default: "strict", View: agentViewAssistant}) {
		t.Errorf("carol's choices for the other Agent = %+v", got)
	}

	// Nothing of the Agent or of what it was given to do is left.
	if left := purgeMentions(t, aid, ids, m.assistantDir(&alice)); len(left) > 0 {
		t.Errorf("left in the assistant files:\n%s", strings.Join(left, "\n"))
	}

	// An account without these files has none made.
	for _, path := range []string{m.superLedgerPath(&bob), m.taskInboxPath(&bob), m.approvalPath(&bob)} {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s was made: %v", path, err)
		}
	}

	// A second run changes nothing.
	type state struct {
		raw []byte
		mod time.Time
	}
	snapshot := func() map[string]state {
		out := map[string]state{}
		entries, err := os.ReadDir(m.assistantDir(&alice))
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			path := filepath.Join(m.assistantDir(&alice), e.Name())
			st, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			raw, _ := os.ReadFile(path)
			out[e.Name()] = state{raw, st.ModTime()}
		}
		return out
	}
	first := snapshot()
	time.Sleep(20 * time.Millisecond)
	if err := p.psrv.purgeAgentFromAssistantFiles(aid); err != nil {
		t.Fatal(err)
	}
	second := snapshot()
	if len(first) != len(second) {
		t.Errorf("files changed on a second run: %d then %d", len(first), len(second))
	}
	for name, a := range first {
		b, ok := second[name]
		if !ok || !bytes.Equal(a.raw, b.raw) || !a.mod.Equal(b.mod) {
			t.Errorf("%s changed on a second run", name)
		}
	}
	for _, path := range []string{m.superLedgerPath(&bob), m.taskInboxPath(&bob), m.approvalPath(&bob)} {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s was made on a second run: %v", path, err)
		}
	}
}

// writeAssistantFixture writes an assistant file as it is found, whatever it
// holds.
func writeAssistantFixture(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// A ledger that cannot be read and names the Agent stops the deletion at the
// files step, to be asked again once it can; so does an inbox that cannot be
// read and names one of its runs, at the workflows step, the first to read
// the inboxes.
func TestDeletingAnAgentStopsOnAnUnreadableAssistantLedger(t *testing.T) {
	p := newAgentPurgeHarness(t)
	m := p.mgr
	a := p.agentOf(aliceToken, "Purged")
	alice := identity.LocalScope("alice")
	path := m.superLedgerPath(&alice)
	// Cut short, as a write that did not finish leaves it.
	broken := `{"version":1,"next_seq":2,"items":[{"id":"s1","agent_id":"` + a.ID + `","agent_name":"` + a.Name + `","title":"核对上月报销"`
	writeAssistantFixture(t, path, broken)
	body := p.deleteAgentAs(aliceToken, a.ID, http.StatusInternalServerError)
	if !strings.Contains(string(body), "删除停在「删除 Agent 的文件夹和助理记录」："+purgeFailed) {
		t.Fatalf("stopped: %s", body)
	}
	if raw, _ := os.ReadFile(path); string(raw) != broken {
		t.Errorf("the unreadable ledger was rewritten: %s", raw)
	}
	l := &superLedger{Version: superLedgerVersion, NextSeq: 2, Items: []superItem{{ID: "s1", AgentID: a.ID, AgentName: a.Name, Title: "核对上月报销", State: "done"}}}
	superLedgerMu.Lock()
	err := m.saveSuperLedgerLocked(&alice, l)
	superLedgerMu.Unlock()
	if err != nil {
		t.Fatal(err)
	}

	// Her inbox, cut short, names one of the Agent's runs and not the Agent.
	run := finishedAgentRun(t, m, &alice, a.ID, "opened")
	inbox := m.taskInboxPath(&alice)
	brokenInbox := `{"created":5,"seen":{},"opened":["` + run + `"`
	writeAssistantFixture(t, inbox, brokenInbox)
	body = p.deleteAgentAs(aliceToken, a.ID, http.StatusInternalServerError)
	if !strings.Contains(string(body), "删除停在「删除工作流」："+purgeFailed) {
		t.Fatalf("stopped: %s", body)
	}
	if raw, _ := os.ReadFile(inbox); string(raw) != brokenInbox {
		t.Errorf("the unreadable inbox was rewritten: %s", raw)
	}
	writeAssistantFixture(t, inbox, `{"created":5,"seen":{},"opened":["`+run+`"]}`)

	p.deleteAgentAs(aliceToken, a.ID, http.StatusNoContent)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), a.ID) || strings.Contains(string(raw), "核对上月报销") {
		t.Errorf("ledger still has the Agent's item: %s", raw)
	}
	if raw, err = os.ReadFile(inbox); err != nil || strings.Contains(string(raw), run) {
		t.Errorf("inbox still has the Agent's run: %s (%v)", raw, err)
	}
}

// One account's assistant files that cannot be read do not stop every
// deletion: bob's (and carol's ledger) name neither alice's Agent nor any of
// its runs, keep nothing of it, and are left as they are while it is
// deleted. His choices file stops the deletion when it cannot be read at
// all, or when it names the Agent; what the deletion reads of it is not kept
// in place of the file (approval.go keeps one copy of each, which every
// reader goes by).
func TestDeletingAnAgentLeavesAnUnreadableAssistantFileThatDoesNotNameIt(t *testing.T) {
	p := newAgentPurgeHarness(t)
	m := p.mgr
	gone := p.agentOf(aliceToken, "Purged")
	other := p.agentOf(aliceToken, "Stays")
	bob, carol := identity.LocalScope("bob"), identity.LocalScope("carol")
	choices := m.approvalPath(&bob)
	readCopy := func() bool {
		_, ok := m.assistant.approval.Load(choices)
		return ok
	}
	stoppedAtFiles := func(body []byte) {
		t.Helper()
		if !strings.Contains(string(body), "删除停在「删除 Agent 的文件夹和助理记录」："+purgeFailed) {
			t.Fatalf("stopped: %s", body)
		}
	}

	// A ledger of a version this server does not know and an inbox cut
	// short, both of the other Agent only; and carol's ledger, cut short.
	files := map[string]string{
		m.superLedgerPath(&bob):   `{"version":2,"next_seq":2,"items":[{"id":"s1","agent_id":"` + other.ID + `","state":"open"}]}`,
		m.taskInboxPath(&bob):     `{"created":5,"seen":{"` + other.ID + `":7},"opened":["run-of-the-other"`,
		m.superLedgerPath(&carol): `{"version":1,"next_seq":2,"items":[{"id":"s1","agent_id":"` + other.ID + `"`,
	}
	for path, content := range files {
		writeAssistantFixture(t, path, content)
	}

	// His choices cannot be read at all.
	if err := os.MkdirAll(choices, 0o700); err != nil {
		t.Fatal(err)
	}
	stoppedAtFiles(p.deleteAgentAs(aliceToken, gone.ID, http.StatusInternalServerError))
	if readCopy() {
		t.Error("a choices file that could not be read is kept as an empty copy")
	}
	if err := os.Remove(choices); err != nil {
		t.Fatal(err)
	}
	// They cannot be read as choices, and name the Agent.
	naming := `{"version":1,"agents":{"` + gone.ID + `":{"view":"session"},"` + other.ID + `":{"view":"assistant"}`
	writeAssistantFixture(t, choices, naming)
	stoppedAtFiles(p.deleteAgentAs(aliceToken, gone.ID, http.StatusInternalServerError))
	if raw, _ := os.ReadFile(choices); string(raw) != naming || readCopy() {
		t.Errorf("choices that name the Agent were rewritten or kept: %s %v", raw, readCopy())
	}

	// They name the other Agent only: the deletion ends.
	files[choices] = `{"version":1,"agents":{"` + other.ID + `":{"view":"assistant"}`
	writeAssistantFixture(t, choices, files[choices])
	p.deleteAgentAs(aliceToken, gone.ID, http.StatusNoContent)
	for path, content := range files {
		if raw, err := os.ReadFile(path); err != nil || string(raw) != content {
			t.Errorf("%s changed: %s (%v)", path, raw, err)
		}
	}
	if readCopy() {
		t.Error("a choices file that could not be read is kept as an empty copy")
	}
	if a, ok := m.studio.agentRecord(gone.ID); !ok || !a.isShell() {
		t.Errorf("registry has %+v", a)
	}
}

// The choices file is read whether or not a copy of it is kept: what read
// bob's choices since the server started (a conversation of his opened)
// kept an empty copy of a file it could not read (loadApprovalLocked), which
// says nothing of what the file holds. Cut short and naming the Agent, the
// file stops the deletion and is not rewritten; cut short and naming the
// other Agent only, it is left and the deletion ends. The step alone: a file
// mended since its copy was kept loses the Agent's entry and keeps the rest,
// and a copy that names the Agent loses it when the file cannot be read or
// is not there, which is not made.
func TestDeletingAnAgentReadsTheChoicesFileWhenACopyOfItIsKept(t *testing.T) {
	p := newAgentPurgeHarness(t)
	m := p.mgr
	gone := p.agentOf(aliceToken, "Purged")
	other := p.agentOf(aliceToken, "Stays")
	keptCopy := func(path string) *approvalFile {
		t.Helper()
		v, ok := m.assistant.approval.Load(path)
		if !ok {
			t.Fatalf("no copy of %s is kept", path)
		}
		return v.(*approvalFile)
	}
	naming := `{"version":1,"agents":{"` + gone.ID + `":{"view":"session"},"` + other.ID + `":{"view":"assistant"}`

	bob := identity.LocalScope("bob")
	choices := m.approvalPath(&bob)
	writeAssistantFixture(t, choices, naming)
	if got := m.agentApprovalOf(&bob, other.ID); got != (agentApproval{}) {
		t.Fatalf("read from a file cut short: %+v", got)
	}
	empty := keptCopy(choices)
	if len(empty.Agents) != 0 {
		t.Fatalf("the copy kept of a file cut short: %+v", empty)
	}
	body := p.deleteAgentAs(aliceToken, gone.ID, http.StatusInternalServerError)
	if !strings.Contains(string(body), "删除停在「删除 Agent 的文件夹和助理记录」："+purgeFailed) {
		t.Fatalf("stopped: %s", body)
	}
	if raw, _ := os.ReadFile(choices); string(raw) != naming {
		t.Errorf("choices that name the Agent were rewritten: %s", raw)
	}
	if keptCopy(choices) != empty {
		t.Error("the copy of bob's choices was replaced")
	}

	notNaming := `{"version":1,"agents":{"` + other.ID + `":{"view":"assistant"}`
	writeAssistantFixture(t, choices, notNaming)
	p.deleteAgentAs(aliceToken, gone.ID, http.StatusNoContent)
	if raw, _ := os.ReadFile(choices); string(raw) != notNaming {
		t.Errorf("choices that do not name the Agent were rewritten: %s", raw)
	}
	if keptCopy(choices) != empty {
		t.Error("the copy of bob's choices was replaced")
	}
	if a, ok := m.studio.agentRecord(gone.ID); !ok || !a.isShell() {
		t.Errorf("registry has %+v", a)
	}

	// Carol's file was cut short when it was read, and mended by hand after.
	carol := identity.LocalScope("carol")
	mended := m.approvalPath(&carol)
	writeAssistantFixture(t, mended, naming)
	_ = m.agentApprovalOf(&carol, other.ID)
	stale := keptCopy(mended)
	writeAssistantFixture(t, mended, naming+"}}")
	if err := m.purgeAgentFromApprovals(&carol, gone.ID, nil); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(mended)
	var read approvalFile
	if err == nil {
		err = json.Unmarshal(raw, &read)
	}
	if err != nil || len(read.Agents) != 1 || read.Agents[other.ID] != (agentApproval{View: agentViewAssistant}) {
		t.Errorf("carol's mended choices after the step: %s (%v)", raw, err)
	}
	if f := keptCopy(mended); f != stale || len(f.Agents) != 0 {
		t.Errorf("the copy of carol's choices: %+v", f)
	}

	// Dave's and eve's files were written with the Agent in them, as their
	// copies were; since, dave's was cut short without it and eve's is gone.
	// The copies lose the Agent, dave's file is left and eve's is not made.
	chosen := func(owner *identity.Scope) string {
		t.Helper()
		for agent, view := range map[string]string{gone.ID: agentViewSession, other.ID: agentViewAssistant} {
			if err := m.rememberView(owner, agent, view); err != nil {
				t.Fatal(err)
			}
		}
		return m.approvalPath(owner)
	}
	dave, eve := identity.LocalScope("dave"), identity.LocalScope("eve")
	cut, removed := chosen(&dave), chosen(&eve)
	writeAssistantFixture(t, cut, notNaming)
	if err := os.Remove(removed); err != nil {
		t.Fatal(err)
	}
	for _, owner := range []*identity.Scope{&dave, &eve} {
		if err := m.purgeAgentFromApprovals(owner, gone.ID, nil); err != nil {
			t.Fatal(err)
		}
	}
	if raw, _ := os.ReadFile(cut); string(raw) != notNaming {
		t.Errorf("dave's choices that do not name the Agent were rewritten: %s", raw)
	}
	if _, err := os.Stat(removed); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("eve's choices file was made: %v", err)
	}
	for _, path := range []string{cut, removed} {
		if f := keptCopy(path); len(f.Agents) != 1 || f.Agents[other.ID] != (agentApproval{View: agentViewAssistant}) {
			t.Errorf("the copy of %s: %+v", path, f)
		}
	}
}

// The executions of the Agent's workflows go with each workflow, at the
// workflows step, and are no longer the Agent's in the task center after
// it: one an account opened is taken out of its task inbox before, with
// the rest of what the inbox kept of the Agent.
func TestDeletingAnAgentTakesItsWorkflowExecutionsOutOfTheTaskInbox(t *testing.T) {
	p := newAgentPurgeHarness(t)
	m := p.mgr
	a, _, run, _ := p.smallAgent("工作流执行的助手")
	other := p.agentOf(aliceToken, "Stays")
	alice := identity.LocalScope("alice")
	db := taskRunsDB(t, m)
	runs, err := db.List(taskqueue.Filter{AgentID: a.ID})
	if err != nil {
		t.Fatal(err)
	}
	var execution string
	for _, r := range runs {
		if r.WorkflowRunID == run.ID {
			execution = r.ID
		}
	}
	if execution == "" {
		t.Fatalf("the Run %s has no execution in the task center: %+v", run.ID, runs)
	}
	if ids, err := p.psrv.agentRunIDs(a.ID); err != nil || !ids[execution] {
		t.Fatalf("the Agent's runs %v do not have its workflow's execution %s (%v)", ids, execution, err)
	}
	kept := finishedAgentRun(t, m, &alice, other.ID, "kept")
	for _, id := range []string{execution, kept} {
		p.expect(aliceToken, http.MethodPost, "/api/tasks/inbox/opened", `{"run_id":"`+id+`"}`, http.StatusOK)
	}
	for _, agent := range []string{a.ID, other.ID} {
		p.expect(aliceToken, http.MethodPost, "/api/tasks/inbox/seen", `{"agent_id":"`+agent+`"}`, http.StatusOK)
	}

	p.deleteAgentAs(aliceToken, a.ID, http.StatusNoContent)
	if _, err := db.Get(execution); !errors.Is(err, taskqueue.ErrNotFound) {
		t.Fatalf("the execution is still in the task center: %v", err)
	}
	raw, err := os.ReadFile(m.taskInboxPath(&alice))
	if err != nil {
		t.Fatal(err)
	}
	var in taskInbox
	if err := json.Unmarshal(raw, &in); err != nil {
		t.Fatal(err)
	}
	if _, seen := in.Seen[a.ID]; seen || in.Seen[other.ID] == 0 || !slices.Equal(in.Opened, []string{kept}) {
		t.Errorf("inbox = %s", raw)
	}
}
