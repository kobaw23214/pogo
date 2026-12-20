package taskqueue

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"testing"

	af "github.com/yosukeno/pogo/agentworkflow"
)

func eventString(s string) *string { return &s }
func eventSetup(t *testing.T, s *Store) (MCPEventSubscription, af.Definition) {
	t.Helper()
	d := awFixtureMode(t, s, "alice", "research", af.StartDataflow)
	d, e := s.AWEnable(d.OwnerID, d.AgentID, d.ID, d.Revision, d.DefinitionHash, true)
	if e != nil {
		t.Fatal(e)
	}
	set, e := s.MCPEventSettings()
	if e != nil || set.Enabled {
		t.Fatalf("default %+v %v", set, e)
	}
	g, e := s.MCPCreateEventGrant(MCPEventGrant{OwnerID: d.OwnerID, AccountID: "alice-incarnation", SourceName: "incidents", SourceFingerprint: "source-1", IdentityMode: "personal", Label: "alice"}, "admin")
	if e != nil {
		t.Fatal(e)
	}
	request := MCPEventSubscription{OwnerID: d.OwnerID, AccountID: g.AccountID, GrantID: g.ID, AgentID: d.AgentID, WorkflowID: d.ID, VersionID: d.DefinitionHash, EventName: "issue.created", Mapping: map[string]string{"topic": "/data/title"}, Arguments: json.RawMessage(`{"team":"finance","priority":2}`)}
	sub, e := s.MCPCreateSubscription(request, "first-binding")
	if e != nil {
		t.Fatal(e)
	}
	request.Arguments = json.RawMessage(`{"priority":2, "team":"finance"}`)
	replay, e := s.MCPCreateSubscription(request, "first-binding")
	if e != nil || replay.ID != sub.ID {
		t.Fatalf("creation replay %+v %v", replay, e)
	}
	request.EventName = "different"
	if _, e = s.MCPCreateSubscription(request, "first-binding"); !errors.Is(e, ErrConflict) {
		t.Fatal(e)
	}
	if _, e = s.MCPControlSubscription(sub.OwnerID, sub.AccountID, sub.ID, "enable", sub.Revision); !errors.Is(e, ErrConflict) {
		t.Fatalf("disabled enable: %v", e)
	}
	if _, e = s.MCPSetEventEnabled(true, "admin"); e != nil {
		t.Fatal(e)
	}
	sub, e = s.MCPControlSubscription(sub.OwnerID, sub.AccountID, sub.ID, "enable", sub.Revision)
	if e != nil {
		t.Fatal(e)
	}
	sub, e = s.MCPBeginEventReader(sub.ID)
	if e != nil {
		t.Fatal(e)
	}
	sub, e = s.MCPEventCheckpoint(sub, eventString(""), "active", false)
	if e != nil {
		t.Fatal(e)
	}
	if sub.Cursor == nil || *sub.Cursor != "" {
		t.Fatal("empty string cursor was lost")
	}
	return sub, d
}
func eventRun(d af.Definition, id string) af.Run {
	r := awRunFixture(d, id)
	r.Trial = false
	r.SourceSessionID = ""
	return r
}

func TestMCPEventAtomicCursorReplayAndHistory(t *testing.T) {
	s, _ := testStore(t)
	sub, d := eventSetup(t, s)
	r := eventRun(d, "event-run-A")
	if e := s.MCPStageEventRun(sub, r.ID, r.Workspace); e != nil {
		t.Fatal(e)
	}
	if _, e := s.db.Exec(`CREATE TRIGGER reject_event_checkpoint BEFORE UPDATE OF checkpoint_revision ON mcp_event_subscriptions BEGIN SELECT RAISE(ABORT,'checkpoint failure'); END`); e != nil {
		t.Fatal(e)
	}
	if _, _, _, e := s.AWAdmitMCPEvent(sub, "A", eventString("p0"), &r); e == nil {
		t.Fatal("expected injected rollback")
	}
	if _, e := s.MCPEventReceipt(sub.ID, "A"); !errors.Is(e, ErrNotFound) {
		t.Fatal(e)
	}
	if _, e := s.AWRun(sub.OwnerID, sub.AgentID, sub.WorkflowID, r.ID); !errors.Is(e, ErrNotFound) {
		t.Fatal(e)
	}
	staged, e := s.MCPEventStages()
	if e != nil || len(staged) != 1 {
		t.Fatalf("staging after rollback %+v: %v", staged, e)
	}
	if _, e = s.db.Exec("DROP TRIGGER reject_event_checkpoint"); e != nil {
		t.Fatal(e)
	}
	last := sub
	sub, first, reused, e := s.AWAdmitMCPEvent(sub, "A", eventString("p0"), &r)
	if e != nil || reused || first.RunID != r.ID || *sub.Cursor != "p0" {
		t.Fatalf("admission %+v %+v %v", sub, first, e)
	}
	staged, e = s.MCPEventStages()
	if e != nil || len(staged) != 0 {
		t.Fatalf("staging after commit %+v %v", staged, e)
	}
	if _, _, _, e = s.AWAdmitMCPEvent(last, "A", eventString("older"), nil); !errors.Is(e, ErrConflict) {
		t.Fatal("unfenced write", e)
	}
	for range 100 {
		var dup MCPEventReceipt
		sub, dup, reused, e = s.AWAdmitMCPEvent(sub, "A", eventString("p0"), nil)
		if e != nil || !reused || dup.RunID != first.RunID || dup.ExecutionID != first.ExecutionID {
			t.Fatalf("replay %+v %v", dup, e)
		}
	}
	next := eventRun(d, "event-run-B")
	sub, b, reused, e := s.AWAdmitMCPEvent(sub, "B", eventString("p0"), &next)
	if e != nil || reused || b.RunID == first.RunID {
		t.Fatal("different event lost to same cursor", e)
	}
	if e = s.MCPEventReaderState(sub, "stream_error", "upstream_error", "", "", false); e != nil {
		t.Fatal(e)
	}
	sub, e = s.MCPEventCheckpoint(sub, eventString("p2"), "heartbeat", false)
	if e != nil {
		t.Fatal(e)
	}
	sub, e = s.MCPEventCheckpoint(sub, eventString("p3"), "active", true)
	if e != nil {
		t.Fatal(e)
	}
	q, e := s.Get(first.ExecutionID)
	if e != nil || q.Source != "agent_workflow" || q.Trigger != "mcp_event" {
		t.Fatalf("queue %+v %v", q, e)
	}
	origin, e := s.MCPEventRunOrigin(r.ID)
	if e != nil || origin.SubscriptionID != sub.ID || origin.AccountID != sub.AccountID {
		t.Fatalf("origin %+v %v", origin, e)
	}
	h, e := s.MCPEventHistory(sub.OwnerID, sub.AccountID, sub.ID, 0, 100)
	if e != nil {
		t.Fatal(e)
	}
	var seenA, gap bool
	for _, entry := range h {
		if entry.EventID == "A" && entry.Kind == "admitted" && entry.RunID == r.ID && entry.Duplicates == 100 && entry.RunStatus == "queued" {
			seenA = true
		}
		if entry.Reason == "truncated" {
			gap = true
		}
	}
	if !seenA || !gap {
		t.Fatalf("missing evidence: %+v", h)
	}
	if _, e = s.MCPEventHistory(sub.OwnerID, "recreated-alice", sub.ID, 0, 100); !errors.Is(e, ErrNotFound) {
		t.Fatal(e)
	}
	if _, e = s.AWCancel(r.OwnerID, r.AgentID, r.WorkflowID, r.ID); e != nil {
		t.Fatal(e)
	}
	retry := r
	retry.ID = "retry-event-A"
	retry.RetryOf = r.ID
	_, _, _, e = s.AWAdmit(retry, "retry-event-A")
	if e != nil {
		t.Fatal(e)
	}
	o, e := s.MCPEventRunOrigin(retry.ID)
	if e != nil || o.RootRunID != r.ID || o.SubscriptionID != sub.ID {
		t.Fatalf("retry origin %+v %v", o, e)
	}
}

func TestMCPEventFencingAndRecoveryStates(t *testing.T) {
	s, _ := testStore(t)
	sub, d := eventSetup(t, s)
	old := sub
	sub, e := s.MCPBeginEventReader(sub.ID)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = s.MCPEventCheckpoint(old, eventString("wrong"), "active", false); !errors.Is(e, ErrConflict) {
		t.Fatal(e)
	}
	sub, e = s.MCPEventCheckpoint(sub, eventString("from-persisted-position"), "active", false)
	if e != nil {
		t.Fatal(e)
	}
	rev := sub.Revision
	sub, e = s.MCPEventCheckpoint(sub, eventString("after-idle"), "heartbeat", false)
	if e != nil || sub.Revision != rev {
		t.Fatal("checkpoint collided with configuration CAS", e)
	}
	old = sub
	sub.Mapping = map[string]string{"topic": "/name"}
	sub, e = s.MCPUpdateSubscription(sub, rev)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = s.MCPUpdateSubscription(sub, rev); !errors.Is(e, ErrConflict) {
		t.Fatalf("outdated edit %v", e)
	}
	if _, e = s.MCPEventCheckpoint(old, eventString("stale"), "active", false); !errors.Is(e, ErrConflict) {
		t.Fatal(e)
	}
	sub, e = s.MCPBeginEventReader(sub.ID)
	if e != nil {
		t.Fatal(e)
	}
	sub, e = s.MCPEventCheckpoint(sub, eventString("active-anchor"), "active", false)
	if e != nil {
		t.Fatal(e)
	}
	next := eventRun(d, "before-replay-loss")
	sub, got, _, e := s.AWAdmitMCPEvent(sub, "loss", nil, &next)
	if e != nil || got.RunID != next.ID || sub.Enabled || sub.Cursor == nil || *sub.Cursor != "active-anchor" || sub.State != "replay_unavailable" {
		t.Fatalf("replay degradation %+v %v", sub, e)
	}
	sub, e = s.MCPControlSubscription(sub.OwnerID, sub.AccountID, sub.ID, "resume", sub.Revision)
	if e != nil {
		t.Fatal(e)
	}
	sub, e = s.MCPBeginEventReader(sub.ID)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = s.MCPSetEventEnabled(false, "admin"); e != nil {
		t.Fatal(e)
	}
	if _, e = s.MCPEventCheckpoint(sub, eventString("late"), "active", false); !errors.Is(e, ErrConflict) {
		t.Fatal(e)
	}
	if e = s.MCPRevokeEventAccount(sub.OwnerID, sub.AccountID, "admin"); e != nil {
		t.Fatal(e)
	}
	check, e := s.MCPEventSubscription(sub.OwnerID, sub.AccountID, sub.ID)
	if e != nil || check.Enabled || check.State != "revoked" {
		t.Fatalf("revocation %+v %v", check, e)
	}
}

func TestMCPEventProcessRestartReplaysAtCommittedPosition(t *testing.T) {
	const key = "POGO_TEST_MCP_EVENT_CRASH_DB"
	if path := os.Getenv(key); path != "" {
		s, e := Open(path)
		if e != nil {
			t.Fatal(e)
		}
		sub, d := eventSetup(t, s)
		r := eventRun(d, "committed-before-exit")
		if _, _, _, e = s.AWAdmitMCPEvent(sub, "offline-A", eventString("offset-A"), &r); e != nil {
			t.Fatal(e)
		}
		os.Exit(19) // deliberately exit before Close or dispatcher wake
	}
	path := t.TempDir() + "/runs.db"
	cmd := exec.Command(os.Args[0], "-test.run=^TestMCPEventProcessRestartReplaysAtCommittedPosition$")
	cmd.Env = append(os.Environ(), key+"="+path)
	out, e := cmd.CombinedOutput()
	var exited *exec.ExitError
	if !errors.As(e, &exited) || exited.ExitCode() != 19 {
		t.Fatalf("helper: %v, %s", e, out)
	}
	s, e := Open(path)
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	if e = s.Recover(); e != nil {
		t.Fatal(e)
	}
	if e = s.AWRecover(); e != nil {
		t.Fatal(e)
	}
	rows, e := s.MCPEventRunnable()
	if e != nil || len(rows) != 1 {
		t.Fatalf("resume %+v %v", rows, e)
	}
	sub, e := s.MCPBeginEventReader(rows[0].ID)
	if e != nil || sub.Cursor == nil || *sub.Cursor != "offset-A" {
		t.Fatalf("cursor %+v %v", sub, e)
	}
	sub, e = s.MCPEventCheckpoint(sub, sub.Cursor, "active", false)
	if e != nil {
		t.Fatal(e)
	}
	d, e := s.AWVersion(sub.OwnerID, sub.AgentID, sub.WorkflowID, sub.VersionID)
	if e != nil {
		t.Fatal(e)
	}
	for _, id := range []string{"offline-A", "offline-B", "offline-C"} {
		r := eventRun(d, "new-"+id)
		var reused bool
		sub, _, reused, e = s.AWAdmitMCPEvent(sub, id, eventString("pos-"+id), &r)
		if e != nil || reused != (id == "offline-A") {
			t.Fatalf("redelivery %s reused=%v err=%v", id, reused, e)
		}
	}
	runs, e := s.AWRuns(sub.OwnerID, sub.AgentID, sub.WorkflowID)
	if e != nil || len(runs) != 3 {
		t.Fatalf("committed runs: %d %v", len(runs), e)
	}
}

func TestMCPEventConcurrentAdmissionsAndVersionSwitch(t *testing.T) {
	s, path := testStore(t)
	first, d := eventSetup(t, s)
	second, e := s.MCPCreateSubscription(first, "also-trigger-this-workflow")
	if e != nil || second.ID == first.ID {
		t.Fatalf("second subscription: %+v %v", second, e)
	}
	second, e = s.MCPControlSubscription(second.OwnerID, second.AccountID, second.ID, "enable", second.Revision)
	if e != nil {
		t.Fatal(e)
	}
	second, e = s.MCPBeginEventReader(second.ID)
	if e != nil {
		t.Fatal(e)
	}
	second, e = s.MCPEventCheckpoint(second, eventString("0"), "active", false)
	if e != nil {
		t.Fatal(e)
	}
	other, e := Open(path)
	if e != nil {
		t.Fatal(e)
	}
	defer other.Close()
	released := make(chan struct{})
	type result struct {
		sub     MCPEventSubscription
		receipt MCPEventReceipt
		err     error
	}
	results := make(chan result, 2)
	for i, store := range []*Store{s, other} {
		go func() {
			<-released
			r := eventRun(d, fmt.Sprintf("competing-%d", i))
			sub, rec, _, err := store.AWAdmitMCPEvent(first, "shared-event-id", eventString("1"), &r)
			results <- result{sub, rec, err}
		}()
	}
	close(released)
	winner := <-results
	loser := <-results
	if winner.err != nil {
		winner, loser = loser, winner
	}
	if winner.err != nil || !errors.Is(loser.err, ErrConflict) {
		t.Fatalf("competing writers: %v %v", winner.err, loser.err)
	}
	r := eventRun(d, "independent-sub")
	_, receipt, _, e := s.AWAdmitMCPEvent(second, "shared-event-id", eventString("1"), &r)
	if e != nil || winner.receipt.RunID == receipt.RunID {
		t.Fatalf("separate subscription dedup collision %+v %v", receipt, e)
	}
	title := "a different saved draft"
	d, _, e = s.AWEdit(d.OwnerID, d.AgentID, af.EditRequest{WorkflowID: d.ID, RequestID: "draft", Action: "patch", ExpectedRevision: d.Revision, Operations: []af.Operation{{Op: "set_metadata", Name: &title}}})
	if e != nil {
		t.Fatal(e)
	}
	active, e := s.MCPEventRunnable()
	if e != nil || len(active) != 2 {
		t.Fatal("draft changed listener", e, len(active))
	}
	if _, e = s.AWEnable(d.OwnerID, d.AgentID, d.ID, d.Revision, d.DefinitionHash, true); e != nil {
		t.Fatal(e)
	}
	active, e = s.MCPEventRunnable()
	if e != nil || len(active) != 0 {
		t.Fatal("obsolete listener", e, len(active))
	}
	sub, e := s.MCPEventSubscription(first.OwnerID, first.AccountID, first.ID)
	if e != nil || sub.State != "paused_version" {
		t.Fatal(sub, e)
	}
	q, e := s.Get(winner.receipt.ExecutionID)
	if e != nil || q.Status != Queued {
		t.Fatal("version switch disturbed old run", q, e)
	}
}

func TestMCPEventOpaqueIdentities(t *testing.T) {
	s, _ := testStore(t)
	sub, d := eventSetup(t, s)
	ids := []string{"", "A", "a", "a\x00b", "a\x00c"}
	for i, id := range ids {
		r := eventRun(d, fmt.Sprintf("opaque-%d", i))
		var receipt MCPEventReceipt
		var reused bool
		var e error
		sub, receipt, reused, e = s.AWAdmitMCPEvent(sub, id, eventString(""), &r)
		if e != nil || reused || receipt.EventID != id || receipt.RunID != r.ID {
			t.Fatalf("event ID %q: %+v, reused=%v, err=%v", id, receipt, reused, e)
		}
	}
	for i, id := range ids {
		var receipt MCPEventReceipt
		var reused bool
		var e error
		sub, receipt, reused, e = s.AWAdmitMCPEvent(sub, id, eventString(""), nil)
		if e != nil || !reused || receipt.RunID != fmt.Sprintf("opaque-%d", i) {
			t.Fatalf("replay %q: %+v, reused=%v, err=%v", id, receipt, reused, e)
		}
	}
}

func TestMCPEventEnableReservesSourceCapacityAcrossGrants(t *testing.T) {
	s, _ := testStore(t)
	first, _ := eventSetup(t, s)
	g, e := s.MCPEventGrant(first.GrantID)
	if e != nil {
		t.Fatal(e)
	}
	g.IdentityMode = "operator"
	g, e = s.MCPCreateEventGrant(g, "admin")
	if e != nil {
		t.Fatal(e)
	}
	for i := 1; i < MCPEventMaxSourceReaders; i++ {
		row := first
		if i%2 != 0 {
			row.GrantID = g.ID
		}
		row, e = s.MCPCreateSubscription(row, fmt.Sprintf("slot-%d", i))
		if e != nil {
			t.Fatal(e)
		}
		if _, e = s.MCPControlSubscription(row.OwnerID, row.AccountID, row.ID, "enable", row.Revision); e != nil {
			t.Fatal(e)
		}
	}
	extra, e := s.MCPCreateSubscription(first, "above-limit")
	if e != nil {
		t.Fatal(e)
	}
	if _, e = s.MCPControlSubscription(extra.OwnerID, extra.AccountID, extra.ID, "enable", extra.Revision); !errors.Is(e, ErrMCPEventCapacity) {
		t.Fatal("no quota rejection", e)
	}
	if _, e = s.MCPControlSubscription(first.OwnerID, first.AccountID, first.ID, "pause", first.Revision); e != nil {
		t.Fatal(e)
	}
	if _, e = s.MCPControlSubscription(extra.OwnerID, extra.AccountID, extra.ID, "enable", extra.Revision); e != nil {
		t.Fatal("pause did not release capacity", e)
	}
}
