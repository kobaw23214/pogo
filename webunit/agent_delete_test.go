package webunit

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// dumpRows is every row a query answers, each column as it is stored, so
// that two dumps are equal only when the rows are byte for byte the same.
func dumpRows(t *testing.T, f *fixture, query string, args ...any) []string {
	t.Helper()
	rows, err := f.store.db.Query(query, args...)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		t.Fatal(err)
	}
	out := []string{}
	for rows.Next() {
		values := make([]any, len(columns))
		pointers := make([]any, len(columns))
		for i := range values {
			pointers[i] = &values[i]
		}
		if err = rows.Scan(pointers...); err != nil {
			t.Fatal(err)
		}
		cells := make([]string, len(values))
		for i, v := range values {
			cells[i] = fmt.Sprintf("%s=%q", columns[i], fmt.Sprint(v))
		}
		out = append(out, strings.Join(cells, " "))
	}
	if err = rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// Deleting an Agent deletes its services (the caller does, as
// web/agent_purge.go does with OnAgent and Delete); ForgetAgent then takes
// what is left of the Agent off the services that live on: one moved away
// from it keeps what its owner decided and what was done, without the
// Agent's or its conversations' ids, their titles or what the Agent wrote.
// Another Agent's rows are not touched — not those made outside any
// conversation when an empty id comes in the list, not a move onto an Agent
// whose id begins with this one's — and doing it again changes nothing.
func TestForgettingAnAgentScrubsTheServicesThatLiveOn(t *testing.T) {
	f := newFixture(t)
	const (
		dead  = "agent-1" // the Agent deleted; imports are made on it
		other = "agent-2"
	)
	gone := f.imported(alice, plainProject(), false).Unit.ID
	// One that was on the Agent, went away, came back and went away for
	// good: the move onto the Agent names it in the audit trail.
	moved := f.imported(alice, plainProject(), false).Unit.ID
	for _, to := range []string{other, dead, "agent-3"} {
		if _, err := f.host.Move(ctx(), alice, moved, to, "alice"); err != nil {
			t.Fatal(err)
		}
	}
	theirs := f.imported(bob, plainProject(), false).Unit.ID
	// Moved last onto an Agent whose id begins with the deleted one's.
	for _, to := range []string{other, "agent-12"} {
		if _, err := f.host.Move(ctx(), bob, theirs, to, "bob"); err != nil {
			t.Fatal(err)
		}
	}

	request := func(id, unit, state, agent, session, message string) {
		t.Helper()
		decidedAt, decidedBy, reason := 0, "", ""
		if state != RequestPending {
			decidedAt, decidedBy, reason = 1700000500, "alice", "不要这个"
		}
		place := ""
		if session != "" {
			place = "会话 " + session
		}
		if _, err := f.store.db.Exec(`INSERT INTO requests(id,unit,version,base,current,added,modified,deleted,changes,state,agent,session,message,tests,reason,run,created_at,created_by,decided_at,decided_by,automatic,away,place)
			VALUES(?,?,2,1,1,1,0,0,'[]',?,?,?,?,'',?,'',1700000000,'alice',?,?,0,0,?)`, id, unit, state, agent, session, message, reason, decidedAt, decidedBy, place); err != nil {
			t.Fatal(err)
		}
	}
	// The dead Agent's and its conversations' (c1, c2) on the service that
	// lives on, and on the one deleted with it.
	request("wr_pending_agent", moved, RequestPending, dead, "c1", "第一版")
	request("wr_pending_session", moved, RequestPending, "agent-old", "c2", "会话里提的")
	request("wr_declined_agent", moved, RequestDeclined, dead, "c1", "第二版")
	request("wr_accepted_session", moved, RequestAccepted, "agent-old", "c2", "第三版")
	request("wr_superseded_agent", moved, RequestSuperseded, dead, "c9x", "第四版")
	request("wr_on_gone", gone, RequestDeclined, dead, "c1", "跟着删")
	// Another Agent's, on the same service and on another owner's.
	request("wr_other_pending", moved, RequestPending, other, "c9", "别人的")
	request("wr_other_declined", moved, RequestDeclined, other, "c9", "别人的旧版")
	request("wr_other_theirs", theirs, RequestAccepted, other, "c8", "bob 的")
	request("wr_other_nosession", moved, RequestAccepted, other, "", "不在会话里提的")

	ask := func(id, unit, agent, session string) {
		t.Helper()
		if _, err := f.store.db.Exec(`INSERT INTO asks(id,owner,agent,unit,kind,ask,card,basis,state,reason,failure,session,workspace,place,created_at,decided_at,decided_by)
			VALUES(?,?,?,?,'delete','{}','{}','{}','accepted','','',?,'w','',1700000000,1700000100,'alice')`, id, alice, agent, unit, session); err != nil {
			t.Fatal(err)
		}
	}
	ask("wa_agent", moved, dead, "c9x")
	ask("wa_session", moved, "agent-old", "c2")
	ask("wa_other", moved, other, "c9")
	ask("wa_other_nosession", moved, other, "")

	action := func(session, operation, unit string) {
		t.Helper()
		if _, err := f.store.db.Exec(`INSERT INTO actions(owner,session,operation,digest,unit,ref,folder,version,at) VALUES(?,?,?,'d',?,'','',1,1700000000)`, alice, session, operation, unit); err != nil {
			t.Fatal(err)
		}
	}
	action("c1", "op-1", moved)
	action("c2", "op-2", moved)
	action("c9", "op-9", moved)
	action("", "op-none", moved)

	trail := func(unit, actor, action, detail string) {
		t.Helper()
		if _, err := f.store.db.Exec(`INSERT INTO audit(at,owner,unit,actor,action,detail) VALUES(1700000000,?,?,?,?,?)`, alice, unit, actor, action, detail); err != nil {
			t.Fatal(err)
		}
	}
	trail(moved, dead, "ask-kept", "delete wa_agent")
	trail(moved, "alice", "propose", "2 c1")
	trail(moved, "alice", "agent-"+AskDelete, "c2")
	trail(moved, other, "ask-kept", "delete wa_other")
	trail(moved, "alice", "propose", "3 c9")

	// The caller deletes the Agent's services first.
	on, err := f.host.OnAgent(ctx(), dead)
	if err != nil || len(on) != 1 || on[0].View.ID != gone {
		t.Fatalf("%+v %v", on, err)
	}
	if done, err := f.host.Delete(ctx(), alice, gone, "alice"); err != nil || !done {
		t.Fatal(done, err)
	}

	othersRequests := `SELECT * FROM requests WHERE agent=? ORDER BY id`
	othersAsks := `SELECT * FROM asks WHERE agent=? ORDER BY id`
	othersActions := `SELECT * FROM actions WHERE session IN ('c9','') ORDER BY operation`
	othersAudit := `SELECT * FROM audit WHERE actor=? OR detail IN ('3 c9', ?, 'agent-12') ORDER BY id`
	before := slices.Concat(dumpRows(t, f, othersRequests, other), dumpRows(t, f, othersAsks, other), dumpRows(t, f, othersActions), dumpRows(t, f, othersAudit, other, other))
	if len(before) != 4+2+2+5 {
		t.Fatalf("%d rows of the other Agent: %q", len(before), before)
	}
	auditRows := len(dumpRows(t, f, `SELECT id FROM audit`))

	everything := func() []string {
		return slices.Concat(dumpRows(t, f, `SELECT * FROM requests ORDER BY id`), dumpRows(t, f, `SELECT * FROM asks ORDER BY id`), dumpRows(t, f, `SELECT * FROM actions ORDER BY session, operation`), dumpRows(t, f, `SELECT * FROM audit ORDER BY id`))
	}
	sessions := []string{"c1", "c2", "c9x"}
	// As the caller may hand it: with an empty id among its conversations.
	given := append([]string{""}, sessions...)
	if err = f.host.ForgetAgent(ctx(), dead, given); err != nil {
		t.Fatal(err)
	}
	once := everything()

	// Gone: the requests nobody decided on, the asks, the orders.
	ids := dumpRows(t, f, `SELECT id FROM requests ORDER BY id`)
	want := []string{`id="wr_accepted_session"`, `id="wr_declined_agent"`, `id="wr_other_declined"`, `id="wr_other_nosession"`, `id="wr_other_pending"`, `id="wr_other_theirs"`, `id="wr_superseded_agent"`}
	if !slices.Equal(ids, want) {
		t.Fatalf("requests left: %q", ids)
	}
	if got := dumpRows(t, f, `SELECT id FROM asks ORDER BY id`); !slices.Equal(got, []string{`id="wa_other"`, `id="wa_other_nosession"`}) {
		t.Fatalf("asks left: %q", got)
	}
	if got := dumpRows(t, f, `SELECT session FROM actions ORDER BY session`); !slices.Equal(got, []string{`session=""`, `session="c9"`}) {
		t.Fatalf("actions left: %q", got)
	}
	// Scrubbed: who proposed a decided version, in which conversation and
	// what it said; the decision stays.
	for _, id := range []string{"wr_declined_agent", "wr_accepted_session", "wr_superseded_agent"} {
		var agent, session, message, place, state, decidedBy, reason, createdBy string
		var decidedAt, createdAt int64
		if err = f.store.db.QueryRow(`SELECT agent,session,message,place,state,decided_by,decided_at,reason,created_by,created_at FROM requests WHERE id=?`, id).Scan(&agent, &session, &message, &place, &state, &decidedBy, &decidedAt, &reason, &createdBy, &createdAt); err != nil {
			t.Fatal(err)
		}
		if agent != "" || session != "" || message != "" || place != "" {
			t.Errorf("%s still says %q %q %q %q", id, agent, session, message, place)
		}
		if state == RequestPending || decidedBy != "alice" || decidedAt != 1700000500 || reason != "不要这个" || createdBy != "alice" || createdAt != 1700000000 {
			t.Errorf("%s lost its decision: %s %s %d %q %s %d", id, state, decidedBy, decidedAt, reason, createdBy, createdAt)
		}
	}
	// The owner still reads them, as decided.
	if listed, err := f.store.requests(ctx(), moved, RequestDeclined); err != nil || len(listed) != 2 {
		t.Fatalf("%+v %v", listed, err)
	}
	// The audit trail keeps every line, none naming the Agent or its
	// conversations; the move onto the Agent says only that it was moved.
	if got := len(dumpRows(t, f, `SELECT id FROM audit`)); got != auditRows {
		t.Fatalf("%d audit rows, were %d", got, auditRows)
	}
	if left := dumpRows(t, f, `SELECT * FROM audit WHERE actor=? OR (action='agent' AND detail=?)`, dead, dead); len(left) > 0 {
		t.Errorf("%s is still in the audit trail: %q", dead, left)
	}
	for _, name := range sessions {
		if left := dumpRows(t, f, `SELECT * FROM audit WHERE actor=? OR instr(detail,?)>0`, name, name); len(left) > 0 {
			t.Errorf("%s is still in the audit trail: %q", name, left)
		}
	}
	// A service that was never on it keeps where it went, though the id it
	// went to begins with the deleted Agent's.
	if got := dumpRows(t, f, `SELECT detail FROM audit WHERE action='agent' AND unit=? ORDER BY id`, theirs); !slices.Equal(got, []string{`detail="agent-2"`, `detail="agent-12"`}) {
		t.Fatalf("moves of a service never on the Agent: %q", got)
	}
	trailOf, err := f.store.Audit(ctx(), alice, moved)
	if err != nil {
		t.Fatal(err)
	}
	var moves []string
	for _, e := range trailOf {
		if e.Action == "agent" {
			moves = append(moves, e.Actor+":"+e.Detail)
		}
	}
	if !slices.Equal(moves, []string{"alice:" + other, "alice:", "alice:agent-3"}) {
		t.Fatalf("moves: %q", moves)
	}
	if got := dumpRows(t, f, `SELECT actor,detail FROM audit WHERE action IN ('propose','ask-kept','agent-delete') ORDER BY id`); !slices.Equal(got, []string{
		`actor="" detail="delete wa_agent"`, `actor="alice" detail="2 "`, `actor="alice" detail=""`, `actor="agent-2" detail="delete wa_other"`, `actor="alice" detail="3 c9"`,
	}) {
		t.Fatalf("trail: %q", got)
	}

	// The other Agent's rows are as they were, and doing it again changes
	// nothing.
	after := slices.Concat(dumpRows(t, f, othersRequests, other), dumpRows(t, f, othersAsks, other), dumpRows(t, f, othersActions), dumpRows(t, f, othersAudit, other, other))
	if !slices.Equal(before, after) {
		t.Fatalf("the other Agent's rows changed:\n%q\n%q", before, after)
	}
	if err = f.host.ForgetAgent(ctx(), dead, given); err != nil {
		t.Fatal(err)
	}
	if twice := everything(); !slices.Equal(once, twice) {
		t.Fatalf("a second time changed:\n%q\n%q", once, twice)
	}
}

// A deleted Agent's folders go, and with them the working copies opened
// there and in the folders below; ForgetWorkspaces then forgets the records
// of those copies, of whatever service, and of the previews there that are
// not running. A running one is set to stop (retire_workspace_previews), for
// the watcher to stop and remove. Other folders' copies and previews are as
// they were, even a sibling's whose name begins with the folder's name, and
// doing it again changes nothing.
func TestForgettingWorkspacesForgetsTheCopiesRecordedThere(t *testing.T) {
	f := newFixture(t)
	u := f.imported(alice, plainProject(), false).Unit
	v := f.imported(alice, plainProject(), false).Unit
	going, stays := f.desk("agent-folder"), f.desk("other-folder")
	// A conversation that works in a folder inside the one that goes, and
	// one in a sibling of it whose name begins with its name.
	below, sibling := f.desk(filepath.Join("agent-folder", "sub")), f.desk("agent-folder2")
	going.checkout(u.ID, "", 0)
	going.checkout(v.ID, "", 0)
	below.checkout(u.ID, "", 0)
	stays.checkout(u.ID, "", 0)
	sibling.checkout(v.ID, "", 0)
	preview := func(id, unit, workspace, state string) {
		t.Helper()
		if _, err := f.store.db.Exec(`INSERT INTO workspace_previews(id,unit,workspace,folder,owner,account,state) VALUES(?,?,?,'site',?,'',?)`, id, unit, workspace, alice, state); err != nil {
			t.Fatal(err)
		}
	}
	// In the folder that goes and in the one inside it, a running preview of
	// a copy there and a stopped one of a service with no copy there; in the
	// other, one of each; in the sibling, a stopped one of a service with no
	// copy there.
	preview("wp_going_running", u.ID, going.work.Workspace, "ready")
	preview("wp_going_stopped", "wu_without_copy", going.work.Workspace, "inactive")
	preview("wp_below_running", u.ID, below.work.Workspace, "ready")
	preview("wp_below_stopped", v.ID, below.work.Workspace, "inactive")
	preview("wp_stays_running", u.ID, stays.work.Workspace, "ready")
	preview("wp_stays_stopped", v.ID, stays.work.Workspace, "inactive")
	preview("wp_sibling_stopped", u.ID, sibling.work.Workspace, "inactive")
	copies := func() []string {
		return dumpRows(t, f, `SELECT workspace, unit FROM workspace_copies ORDER BY workspace, unit`)
	}
	previews := func() []string {
		return dumpRows(t, f, `SELECT id, workspace, state FROM workspace_previews ORDER BY id`)
	}
	others := []string{
		fmt.Sprintf(`workspace=%q unit=%q`, sibling.work.Workspace, v.ID),
		fmt.Sprintf(`workspace=%q unit=%q`, stays.work.Workspace, u.ID),
	}
	if got := copies(); len(got) != 5 || !slices.Contains(got, others[0]) || !slices.Contains(got, others[1]) {
		t.Fatalf("copies: %q", got)
	}

	// A folder that is not absolute is no conversation's, and nothing is done.
	if err := f.host.ForgetWorkspaces(ctx(), []string{"desks/agent-folder"}); err == nil || len(copies()) != 5 {
		t.Fatalf("a relative folder: %v %q", err, copies())
	}
	// As a caller may hand them: not cleaned, and one with nothing in it.
	folders := []string{going.work.Workspace + string(filepath.Separator) + ".", filepath.Join(f.dir, "nowhere")}
	if err := f.host.ForgetWorkspaces(ctx(), folders); err != nil {
		t.Fatal(err)
	}
	once := slices.Concat(copies(), previews())
	if got := copies(); !slices.Equal(got, others) {
		t.Fatalf("copies left: %q, want %q", got, others)
	}
	want := []string{
		fmt.Sprintf(`id="wp_below_running" workspace=%q state="stopping"`, below.work.Workspace),
		fmt.Sprintf(`id="wp_going_running" workspace=%q state="stopping"`, going.work.Workspace),
		fmt.Sprintf(`id="wp_sibling_stopped" workspace=%q state="inactive"`, sibling.work.Workspace),
		fmt.Sprintf(`id="wp_stays_running" workspace=%q state="ready"`, stays.work.Workspace),
		fmt.Sprintf(`id="wp_stays_stopped" workspace=%q state="inactive"`, stays.work.Workspace),
	}
	if got := previews(); !slices.Equal(got, want) {
		t.Fatalf("previews:\n%q\nwant\n%q", got, want)
	}
	if err := f.host.ForgetWorkspaces(ctx(), folders); err != nil {
		t.Fatal(err)
	}
	if twice := slices.Concat(copies(), previews()); !slices.Equal(once, twice) {
		t.Fatalf("a second time changed:\n%q\n%q", once, twice)
	}
}
