package webservice

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"
)

func unitScope(s Scope, unit string) Scope {
	s.Unit, s.Session = unit, "unit:"+unit
	return s
}

func listed(t *testing.T, m *Manager, s Scope) ([]Record, QuotaUsage, string) {
	t.Helper()
	b, err := m.Execute(context.Background(), s, Request{Action: "list"})
	if err != nil {
		t.Fatal(err)
	}
	var payload struct {
		Services []Record   `json:"services"`
		Quota    QuotaUsage `json:"quota"`
	}
	if err = json.Unmarshal(b, &payload); err != nil {
		t.Fatal(err)
	}
	return payload.Services, payload.Quota, string(b)
}

func waitCurrent(t *testing.T, m *Manager, id string, done func(Record) bool) Record {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	var r Record
	for time.Now().Before(deadline) {
		if r, _ = m.current(id); done(r) {
			return r
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("condition never held: %+v", r)
	return r
}

// A standing service belongs to a unit, not to a conversation: deleting the
// conversation it was started or kept from leaves it running, and deleting the
// account removes it.
func TestStandingServiceOutlivesItsConversation(t *testing.T) {
	m, s, runner, _ := contractFixture(t)
	ctx := context.Background()
	temporary := startReady(t, m, s, startRequest("tmp", "tmp"))
	created := unitScope(s, "wu_new")
	b, err := m.Execute(ctx, created, startRequest("create", "api"))
	if err != nil {
		t.Fatal(err)
	}
	standing := waitCurrent(t, m, decodeRecord(t, b).ServiceID, func(r Record) bool { return r.State == "ready" })
	if standing.Unit != "wu_new" || standing.Session != "unit:wu_new" || standing.Runtime.Restart != RestartOnFailure || time.Until(standing.LeaseExpiresAt) < 100*365*24*time.Hour {
		t.Fatalf("a standing service was not created as one: %+v", standing)
	}
	if !strings.Contains(string(b), `"unit":"wu_new"`) {
		t.Fatalf("the receipt does not name the unit: %s", b)
	}
	// A website that is kept keeps its identity: same service, same generation,
	// same lease ID (so the same address), nothing restarted.
	kept := startReady(t, m, s, startRequest("keep", "keep"))
	runner.mu.Lock()
	starts := runner.starts
	runner.mu.Unlock()
	receipt, err := m.AdoptService(ctx, s, kept.ServiceID, "wu_kept")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(receipt), `"unit":"wu_kept"`) {
		t.Fatalf("adoption receipt: %s", receipt)
	}
	adopted := waitCurrent(t, m, kept.ServiceID, func(r Record) bool { return time.Until(r.LeaseExpiresAt) > 100*365*24*time.Hour })
	if adopted.Unit != "wu_kept" || adopted.Session != s.Session || adopted.Generation != kept.Generation || adopted.LeaseID != kept.LeaseID || adopted.State != "ready" {
		t.Fatalf("keeping a website changed its identity: %+v", adopted)
	}
	runner.mu.Lock()
	if runner.starts != starts {
		t.Fatal("keeping a website restarted it")
	}
	runner.mu.Unlock()
	if _, err = m.AdoptService(ctx, s, kept.ServiceID, "wu_other"); err == nil {
		t.Fatal("a standing service was adopted a second time")
	}
	// The conversation now sees only what lives and dies with it.
	if rows, _, raw := listed(t, m, s); len(rows) != 1 || rows[0].ServiceID != temporary.ServiceID || strings.Contains(raw, `"services":{`) {
		t.Fatalf("conversation list: %s", raw)
	}
	keptScope := s
	keptScope.Unit = "wu_kept"
	if rows, _, _ := listed(t, m, keptScope); len(rows) != 1 || rows[0].ServiceID != kept.ServiceID {
		t.Fatalf("unit list: %+v", rows)
	}
	for _, q := range []Request{
		{Action: "status", ServiceID: kept.ServiceID},
		{Action: "stop", OperationID: "stop-from-chat", ServiceID: kept.ServiceID},
		{Action: "restart", OperationID: "restart-from-chat", ServiceID: kept.ServiceID},
		{Action: "status", ServiceID: standing.ServiceID},
	} {
		_, err = m.Execute(ctx, s, q)
		requireCode(t, err, "NOT_FOUND")
	}
	if err = m.DeleteService(ctx, s, kept.ServiceID); err == nil {
		t.Fatal("the conversation deleted a standing service")
	}
	// Another unit of the same account cannot reach it either.
	_, err = m.Execute(ctx, unitScope(s, "wu_new"), Request{Action: "status", ServiceID: kept.ServiceID})
	requireCode(t, err, "NOT_FOUND")

	if err = m.DeleteSession(ctx, s.Owner, s.Session); err != nil {
		t.Fatal(err)
	}
	if _, gone := m.current(temporary.ServiceID); gone {
		t.Fatal("the conversation's own website survived it")
	}
	time.Sleep(60 * time.Millisecond) // several maintenance rounds
	for _, id := range []string{standing.ServiceID, kept.ServiceID} {
		if r, ok := m.current(id); !ok || r.State != "ready" {
			t.Fatalf("a standing service went with a conversation: %+v", r)
		}
	}
	runner.mu.Lock()
	deleted := runner.deleted
	runner.mu.Unlock()
	if deleted != 1 {
		t.Fatalf("data cleanups=%d", deleted)
	}
	// The unit still controls the kept service although its conversation is gone.
	if _, err = m.Execute(ctx, keptScope, Request{Action: "restart", OperationID: "restart-kept", ServiceID: kept.ServiceID}); err != nil {
		t.Fatal(err)
	}
	restarted := waitGeneration(t, m, kept.ServiceID, kept.Generation+1)
	if restarted.Unit != "wu_kept" || restarted.Runtime.Restart != RestartOnFailure || restarted.LeaseID != kept.LeaseID {
		t.Fatalf("restart of a kept service: %+v", restarted)
	}
	_, err = m.Execute(ctx, s, startRequest("after", "after"))
	requireCode(t, err, "NOT_FOUND")

	if err = m.DeleteOwner(ctx, s.Owner); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{standing.ServiceID, kept.ServiceID} {
		if _, ok := m.current(id); ok {
			t.Fatal("a standing service survived its account")
		}
	}
	_, err = m.Execute(ctx, created, startRequest("after-owner", "api"))
	requireCode(t, err, "NOT_FOUND")
}

// Standing services have their own count per account. They take none of a
// conversation's places, and a conversation's websites take none of theirs.
// (The platform total, which they do share, has room here; see
// TestRunningStandingServicesCountTowardThePlatformTotal.)
func TestStandingServicesAreCountedOnTheirOwn(t *testing.T) {
	m, s, _, _ := contractFixture(t)
	ctx := context.Background()
	policy := DefaultPolicy()
	policy.MaxPerSession, policy.MaxPerUser, policy.MaxTotal, policy.MaxServicesPerUser = 1, 1, 8, 2
	if _, err := m.UpdateSettings(ctx, policy); err != nil {
		t.Fatal(err)
	}
	site := startReady(t, m, s, startRequest("site", "site"))
	ids := []string{}
	for _, unit := range []string{"wu_a", "wu_b"} {
		b, err := m.Execute(ctx, unitScope(s, unit), startRequest("start-"+unit, "api"))
		if err != nil {
			t.Fatalf("%s: a standing service was refused by the conversation limits: %v", unit, err)
		}
		ids = append(ids, waitCurrent(t, m, decodeRecord(t, b).ServiceID, func(r Record) bool { return r.State == "ready" }).ServiceID)
	}
	_, err := m.Execute(ctx, unitScope(s, "wu_c"), startRequest("start-c", "api"))
	requireCode(t, err, "QUOTA_EXCEEDED")
	if e := asError(err); e.Details["scope"] != "services" || e.Details["current"] != 2 || e.Details["limit"] != 2 {
		t.Fatalf("service quota details: %+v", e)
	}
	other := unitScope(s, "wu_x")
	other.Owner = "owner-b"
	if _, err = m.Execute(ctx, other, startRequest("other", "api")); err != nil {
		t.Fatalf("another account's services were counted: %v", err)
	}
	_, quota, raw := listed(t, m, unitScope(s, "wu_a"))
	if quota.Services == nil || *quota.Services != (QuotaCount{2, 2}) {
		t.Fatalf("unit quota: %s", raw)
	}
	_, quota, raw = listed(t, m, s)
	if quota.Services != nil || quota.Session != (QuotaCount{1, 1}) || quota.User != (QuotaCount{1, 1}) || quota.Total != (QuotaCount{4, 8}) || strings.Contains(raw, "services\":{") {
		t.Fatalf("conversation quota changed: %s", raw)
	}
	usage := m.Settings().Usage
	if usage.Total != 4 || usage.Users[s.Owner] != 1 || usage.Services[s.Owner] != 2 || usage.Services["owner-b"] != 1 {
		t.Fatalf("usage: %+v", usage)
	}
	// A service that exists may be stopped and started at the limit.
	a := unitScope(s, "wu_a")
	if _, err = m.Execute(ctx, a, Request{Action: "stop", OperationID: "stop-a", ServiceID: ids[0]}); err != nil {
		t.Fatal(err)
	}
	waitCurrent(t, m, ids[0], func(r Record) bool { return r.State == "stopped" })
	_, err = m.Execute(ctx, unitScope(s, "wu_c"), startRequest("start-c-again", "api"))
	requireCode(t, err, "QUOTA_EXCEEDED")
	if _, err = m.Execute(ctx, a, startRequest("start-a-again", "api")); err != nil {
		t.Fatalf("an existing service could not be started at the limit: %v", err)
	}
	waitGeneration(t, m, ids[0], 2)
	// The conversation's place is its own too.
	if _, err = m.Execute(ctx, s, Request{Action: "stop", OperationID: "stop-site", ServiceID: site.ServiceID}); err != nil {
		t.Fatal(err)
	}
	waitManager(t, m, s, site.ServiceID, "stopped")
	startReady(t, m, s, startRequest("site-2", "site-2"))
	// A change of the platform defaults reaches a standing service at its next
	// start; it is not restarted for it.
	policy.MemoryMiB = 768
	saved, err := m.UpdateSettings(ctx, policy)
	if err != nil {
		t.Fatal(err)
	}
	for _, restart := range saved.Restarted {
		if restart.ServiceID == ids[0] || restart.ServiceID == ids[1] {
			t.Fatalf("a standing service was restarted for a new default: %+v", saved.Restarted)
		}
	}
}

func TestStandingServiceLifetimeFollowsThePolicy(t *testing.T) {
	m, s, _, _ := contractFixture(t)
	ctx := context.Background()
	policy := DefaultPolicy()
	policy.MaxServiceLeaseSeconds = 3600
	if _, err := m.UpdateSettings(ctx, policy); err != nil {
		t.Fatal(err)
	}
	unit := unitScope(s, "wu_1")
	long := startRequest("long", "api")
	long.LeaseSeconds = 7200
	_, err := m.Execute(ctx, unit, long)
	requireCode(t, err, "INVALID_ARGUMENT")
	b, err := m.Execute(ctx, unit, startRequest("start", "api"))
	if err != nil {
		t.Fatal(err)
	}
	r := waitCurrent(t, m, decodeRecord(t, b).ServiceID, func(r Record) bool { return r.State == "ready" })
	if left := time.Until(r.LeaseExpiresAt); left < 59*time.Minute || left > time.Hour {
		t.Fatalf("lifetime under a one-hour ceiling: %s", left)
	}
	_, err = m.Execute(ctx, unit, Request{Action: "renew", OperationID: "renew-long", ServiceID: r.ServiceID, Spec: Spec{LeaseSeconds: 7200}})
	requireCode(t, err, "INVALID_ARGUMENT")
	if _, err = m.Execute(ctx, unit, Request{Action: "renew", OperationID: "renew", ServiceID: r.ServiceID, Spec: Spec{LeaseSeconds: 1800}}); err != nil {
		t.Fatal(err)
	}
	waitCurrent(t, m, r.ServiceID, func(r Record) bool { return time.Until(r.LeaseExpiresAt) < 31*time.Minute })
	// A conversation's website is not held to the standing ceiling.
	site := startRequest("site", "site")
	site.LeaseSeconds = 7200
	if _, err = m.Execute(ctx, s, site); err != nil {
		t.Fatal(err)
	}
}

func TestUnitScopeIsCheckedBeforeAnythingElse(t *testing.T) {
	m, s, _, _ := contractFixture(t)
	ctx := context.Background()
	pretend := s
	pretend.Session = "unit:wu_1"
	_, err := m.Execute(ctx, pretend, startRequest("forged", "api"))
	requireCode(t, err, "PERMISSION_DENIED")
	bad := unitScope(s, "wu 1")
	_, err = m.Execute(ctx, bad, startRequest("bad", "api"))
	requireCode(t, err, "PERMISSION_DENIED")
	// A new standing service starts in its unit's own scope, not in a
	// conversation's; only a kept website carries a conversation there.
	borrowed := s
	borrowed.Unit = "wu_1"
	_, err = m.Execute(ctx, borrowed, startRequest("borrowed", "api"))
	requireCode(t, err, "INVALID_ARGUMENT")
	implied := s
	implied.Unit, implied.Session = "wu_1", ""
	b, err := m.Execute(ctx, implied, startRequest("implied", "api"))
	if err != nil {
		t.Fatal(err)
	}
	if r := waitCurrent(t, m, decodeRecord(t, b).ServiceID, func(r Record) bool { return r.State == "ready" }); r.Session != "unit:wu_1" || r.Unit != "wu_1" {
		t.Fatalf("a unit scope without a session did not get the unit's own: %+v", r)
	}
	_, err = m.AdoptService(ctx, s, "ws_missing", "wu_2")
	requireCode(t, err, "NOT_FOUND")
	site := startReady(t, m, s, startRequest("site", "site"))
	_, err = m.AdoptService(ctx, s, site.ServiceID, "wu 2")
	requireCode(t, err, "INVALID_ARGUMENT")
	_, err = m.AdoptService(ctx, unitScope(s, "wu_1"), site.ServiceID, "wu_2")
	requireCode(t, err, "INVALID_ARGUMENT")
}

func TestKeepingAWebsiteNeedsTheContractAndAPlace(t *testing.T) {
	legacy, s, _, _ := managerFixture(t)
	site := startReady(t, legacy, s, startRequest("site", "site"))
	_, err := legacy.AdoptService(context.Background(), s, site.ServiceID, "wu_1")
	requireCode(t, err, "FEATURE_UNAVAILABLE")

	m, s, _, _ := contractFixture(t)
	policy := DefaultPolicy()
	policy.MaxServicesPerUser = 1
	if _, err = m.UpdateSettings(context.Background(), policy); err != nil {
		t.Fatal(err)
	}
	first := startReady(t, m, s, startRequest("one", "one"))
	second := startReady(t, m, s, startRequest("two", "two"))
	if _, err = m.AdoptService(context.Background(), s, first.ServiceID, "wu_1"); err != nil {
		t.Fatal(err)
	}
	_, err = m.AdoptService(context.Background(), s, second.ServiceID, "wu_2")
	requireCode(t, err, "QUOTA_EXCEEDED")
	if r, _ := m.current(second.ServiceID); r.Unit != "" {
		t.Fatal("a refused adoption marked the website")
	}
}

// Deletions an older host recorded while it could not see contract services
// are carried out when a newer host is back: a conversation's own website goes
// with its conversation, a standing service does not.
func TestOlderHostDeletionsReachContractServicesLater(t *testing.T) {
	m, s, runner, _ := contractFixture(t)
	ctx := context.Background()
	q := startRequest("env", "with-env")
	q.Env = []EnvVar{{Name: "APP_MODE", Value: "demo"}}
	temporary := startReady(t, m, s, q)
	kept := startReady(t, m, s, startRequest("keep", "keep"))
	if _, err := m.AdoptService(ctx, s, kept.ServiceID, "wu_kept"); err != nil {
		t.Fatal(err)
	}
	waitCurrent(t, m, kept.ServiceID, func(r Record) bool { return time.Until(r.LeaseExpiresAt) > 100*365*24*time.Hour })
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	r79Rewrite(t, m.Root(), func(d *r79Disk) {
		if len(d.Records) != 0 {
			t.Fatalf("the older host sees contract services: %+v", d.Records)
		}
		d.Deleted[scopeKey(Scope{Owner: s.Owner, Session: s.Session})] = true
	})
	next, err := NewManager(m.options)
	if err != nil {
		t.Fatal(err)
	}
	defer next.Close()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if _, exists := next.current(temporary.ServiceID); !exists {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if _, exists := next.current(temporary.ServiceID); exists {
		t.Fatal("a website of a conversation deleted under the older host was kept")
	}
	if r := waitCurrent(t, next, kept.ServiceID, func(r Record) bool { return r.State == "ready" }); r.Unit != "wu_kept" {
		t.Fatalf("the standing service was lost: %+v", r)
	}
	runner.mu.Lock()
	deleted := runner.deleted
	runner.mu.Unlock()
	if deleted != 1 {
		t.Fatalf("data cleanups=%d", deleted)
	}
}

func TestSubscribersFollowServicesNoConversationOwns(t *testing.T) {
	m, s, _, _ := contractFixture(t)
	var mu sync.Mutex
	seen := map[string]int{}
	cancel := m.Subscribe(func(r Record) {
		mu.Lock()
		defer mu.Unlock()
		seen[r.Unit]++
	})
	b, err := m.Execute(context.Background(), unitScope(s, "wu_1"), startRequest("start", "api"))
	if err != nil {
		t.Fatal(err)
	}
	id := decodeRecord(t, b).ServiceID
	waitCurrent(t, m, id, func(r Record) bool { return r.State == "ready" })
	mu.Lock()
	events := seen["wu_1"]
	mu.Unlock()
	if events == 0 {
		t.Fatal("a subscriber saw no change of a standing service")
	}
	cancel()
	// A change that was on its way when the subscriber was cancelled may still
	// arrive: wait until none has for a while.
	count := func() int {
		mu.Lock()
		defer mu.Unlock()
		return seen["wu_1"]
	}
	before := count()
	for quiet := 0; quiet < 20; quiet++ {
		time.Sleep(10 * time.Millisecond)
		if now := count(); now != before {
			before, quiet = now, -1
		}
	}
	if _, err = m.Execute(context.Background(), unitScope(s, "wu_1"), Request{Action: "stop", OperationID: "stop", ServiceID: id}); err != nil {
		t.Fatal(err)
	}
	waitCurrent(t, m, id, func(r Record) bool { return r.State == "stopped" })
	mu.Lock()
	defer mu.Unlock()
	if seen["wu_1"] != before {
		t.Fatal("a cancelled subscriber was still called")
	}
}

// A health round that read the record before it was kept saves afterwards. It
// must not hand the service back to its conversation.
func TestStaleObservationDoesNotUndoKeeping(t *testing.T) {
	m, s, _, _ := contractFixture(t)
	site := startReady(t, m, s, startRequest("site", "site"))
	observation, _ := m.current(site.ServiceID)
	if _, err := m.AdoptService(context.Background(), s, site.ServiceID, "wu_1"); err != nil {
		t.Fatal(err)
	}
	if err := m.saveRecord(observation); err != nil {
		t.Fatal(err)
	}
	if r, _ := m.current(site.ServiceID); r.Unit != "wu_1" {
		t.Fatalf("a stale observation undid the adoption: %+v", r)
	}
}

// Operations recorded before a website was kept carry its conversation's key.
// The unit's status must show the caller's own operation ID, not that key.
func TestStatusOfAKeptServiceShowsPlainOperationIDs(t *testing.T) {
	m, s, _, _ := contractFixture(t)
	site := startReady(t, m, s, startRequest("the-start", "site"))
	kept := s
	kept.Unit = "wu_1"
	if _, err := m.AdoptService(context.Background(), s, site.ServiceID, "wu_1"); err != nil {
		t.Fatal(err)
	}
	waitCurrent(t, m, site.ServiceID, func(r Record) bool { return time.Until(r.LeaseExpiresAt) > 100*365*24*time.Hour })
	m.mu.Lock()
	for key, op := range m.disk.Operations {
		if op.Action == "renew" {
			delete(m.disk.Operations, key) // leave the start as the latest operation
		}
	}
	m.mu.Unlock()
	b, err := m.Execute(context.Background(), kept, Request{Action: "status", ServiceID: site.ServiceID})
	if err != nil {
		t.Fatal(err)
	}
	var status struct {
		OperationID string `json:"operation_id"`
	}
	if err = json.Unmarshal(b, &status); err != nil || status.OperationID != "the-start" {
		t.Fatalf("status operation id = %q (%s)", status.OperationID, b)
	}
}

// What protects the machine is the platform total, so a standing service takes
// a place in it while it runs. It takes none of a conversation's or an
// account's website places, and keeping a website moves no count but those.
func TestRunningStandingServicesCountTowardThePlatformTotal(t *testing.T) {
	m, s, _, _ := contractFixture(t)
	ctx := context.Background()
	policy := DefaultPolicy()
	policy.MaxPerSession, policy.MaxPerUser, policy.MaxTotal, policy.MaxServicesPerUser = 2, 2, 3, 5
	if _, err := m.UpdateSettings(ctx, policy); err != nil {
		t.Fatal(err)
	}
	total := func(err error) {
		t.Helper()
		requireCode(t, err, "QUOTA_EXCEEDED")
		if e := asError(err); e.Details["scope"] != "total" || e.Details["current"] != 3 || e.Details["limit"] != 3 {
			t.Fatalf("the refusal does not name the platform total: %+v", e)
		}
	}
	site := startReady(t, m, s, startRequest("site", "site"))
	ids := map[string]string{}
	for _, unit := range []string{"wu_a", "wu_b"} {
		b, err := m.Execute(ctx, unitScope(s, unit), startRequest("start-"+unit, "api"))
		if err != nil {
			t.Fatal(err)
		}
		ids[unit] = waitCurrent(t, m, decodeRecord(t, b).ServiceID, func(r Record) bool { return r.State == "ready" }).ServiceID
	}
	// Three are running: the next start is refused whoever asks, and the reason
	// is the total although every other count has room.
	_, err := m.Execute(ctx, unitScope(s, "wu_c"), startRequest("start-c", "api"))
	total(err)
	_, err = m.Execute(ctx, s, startRequest("site-2", "site-2"))
	total(err)
	stranger := s
	stranger.Owner, stranger.Session = "owner-b", "session-b"
	_, err = m.Execute(ctx, stranger, startRequest("theirs", "theirs"))
	total(err)
	_, quota, raw := listed(t, m, unitScope(s, "wu_a"))
	if quota.Total != (QuotaCount{3, 3}) || quota.Services == nil || *quota.Services != (QuotaCount{2, 5}) {
		t.Fatalf("unit quota: %s", raw)
	}
	if _, quota, raw = listed(t, m, s); quota.Session != (QuotaCount{1, 2}) || quota.User != (QuotaCount{1, 2}) || quota.Total != (QuotaCount{3, 3}) {
		t.Fatalf("a standing service took one of the conversation's places: %s", raw)
	}
	if usage := m.Settings().Usage; usage.Total != 3 || usage.Users[s.Owner] != 1 || usage.Sessions[s.Session] != 1 || usage.Services[s.Owner] != 2 {
		t.Fatalf("usage: %+v", usage)
	}
	// A stopped one frees its place, and then needs one to start again.
	a := unitScope(s, "wu_a")
	if _, err = m.Execute(ctx, a, Request{Action: "stop", OperationID: "stop-a", ServiceID: ids["wu_a"]}); err != nil {
		t.Fatal(err)
	}
	waitCurrent(t, m, ids["wu_a"], func(r Record) bool { return r.State == "stopped" })
	if usage := m.Settings().Usage; usage.Total != 2 || usage.Services[s.Owner] != 2 {
		t.Fatalf("usage after a stop: %+v", usage)
	}
	b, err := m.Execute(ctx, unitScope(s, "wu_c"), startRequest("start-c-again", "api"))
	if err != nil {
		t.Fatalf("a freed place was not given out: %v", err)
	}
	waitCurrent(t, m, decodeRecord(t, b).ServiceID, func(r Record) bool { return r.State == "ready" })
	_, err = m.Execute(ctx, a, Request{Action: "restart", OperationID: "restart-a", ServiceID: ids["wu_a"]})
	total(err)
	_, err = m.Execute(ctx, a, startRequest("start-a-again", "api"))
	total(err)
	if r, _ := m.current(ids["wu_a"]); r.State != "stopped" || r.Generation != 1 {
		t.Fatalf("a refused start changed the service: %+v", r)
	}
	// Keeping a running website needs no new place: it already has one.
	if _, err = m.AdoptService(ctx, s, site.ServiceID, "wu_kept"); err != nil {
		t.Fatalf("keeping a running website at the total was refused: %v", err)
	}
	if usage := m.Settings().Usage; usage.Total != 3 || usage.Users[s.Owner] != 0 || usage.Services[s.Owner] != 4 {
		t.Fatalf("usage after keeping: %+v", usage)
	}
	_, err = m.Execute(ctx, s, startRequest("site-3", "site-3"))
	total(err)
}
