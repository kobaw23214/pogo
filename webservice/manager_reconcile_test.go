package webservice

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// listingFixture is a platform that builds and whose runner lists its results,
// with rounds of reconciling as often as a test likes.
func listingFixture(t *testing.T, tweak ...func(*Options)) (*Manager, Scope, *buildingRunner) {
	t.Helper()
	m, s, runner, _ := buildingFixture(t, append([]func(*Options){func(o *Options) { o.ReconcileInterval = 10 * time.Millisecond }}, tweak...)...)
	runner.with(func(r *buildingRunner) { r.stored = map[string]time.Time{} })
	return m, s, runner
}

func listsResults(t *testing.T, m *Manager, runner *buildingRunner) {
	t.Helper()
	runner.set(func(r *capabilityRunner) { r.caps.Features = append(r.caps.Features, FeatureArtifactList) })
	if err := m.Preflight(context.Background()); err != nil {
		t.Fatal(err)
	}
}

// stray puts a result on the runner that no host knows of.
func stray(runner *buildingRunner, owner, name string, age time.Duration) string {
	digest := scriptedDigest(BuildRequest{SourceDigest: name})
	runner.with(func(r *buildingRunner) {
		if r.artifacts[owner] == nil {
			r.artifacts[owner] = map[string]bool{}
		}
		r.artifacts[owner][digest] = true
		r.stored[owner+" "+digest] = time.Now().Add(-age)
	})
	return digest
}

func waitRounds(t *testing.T, runner *buildingRunner, rounds int) {
	t.Helper()
	runner.bmu.Lock()
	before := runner.listed
	runner.bmu.Unlock()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		runner.bmu.Lock()
		now := runner.listed
		runner.bmu.Unlock()
		if now >= before+rounds {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatal("the runner was not asked for its results")
}

func knows(m *Manager, owner, digest string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, known := m.disk.Artifacts[owner][digest]
	return known
}

// A result the host does not know of is taken in once it is a day old, and
// goes by the rule for all of them: nothing refers to it, so it is deleted.
// Younger ones may belong to something that is still under way.
func TestResultsTheHostDoesNotKnowAreTakenIn(t *testing.T) {
	m, s, runner := listingFixture(t)
	service, first := deployed(t, m, s, "svc")
	old, young := stray(runner, s.Owner, "old", 25*time.Hour), stray(runner, s.Owner, "young", 23*time.Hour)
	// Also of an account the host has nothing of any more.
	foreign := stray(runner, "owner-gone", "old", 48*time.Hour)
	runner.with(func(r *buildingRunner) { r.pageSize = 1 }) // every result is a page of its own
	listsResults(t, m, runner)
	waitDeleted(t, runner, s.Owner, old)
	waitDeleted(t, runner, "owner-gone", foreign)
	waitRounds(t, runner, 8)
	waitHeld(t, runner, s.Owner, first.Result.Digest, young)
	if knows(m, s.Owner, young) {
		t.Fatal("a result less than a day old was taken in")
	}
	if r, _ := m.current(service.ServiceID); r.State != "ready" || r.Generation != 1 {
		t.Fatalf("the service: %+v", r)
	}
	// A day later it is.
	runner.with(func(r *buildingRunner) { r.stored[s.Owner+" "+young] = time.Now().Add(-25 * time.Hour) })
	waitDeleted(t, runner, s.Owner, young)
	waitHeld(t, runner, s.Owner, first.Result.Digest)
}

// The host's own account may be what is missing: restored from an older
// backup, it does not know the result its service runs. Such a result is taken
// in and, being referred to, kept.
func TestReferredResultTheHostForgotIsKept(t *testing.T) {
	m, s, runner := listingFixture(t)
	ctx := context.Background()
	service, first := deployed(t, m, s, "svc")
	second := nextVersion(t, m, s, service.ServiceID, "v2")
	runner.with(func(r *buildingRunner) {
		for _, digest := range []string{first.Result.Digest, second.Result.Digest} {
			r.stored[s.Owner+" "+digest] = time.Now().Add(-72 * time.Hour)
		}
	})
	m.mu.Lock()
	err := m.commitLocked(func(d *diskState) { d.Artifacts = nil })
	m.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = m.ActivateResult(ctx, s, ActivateOrder{OperationID: "before", ServiceID: service.ServiceID, Artifact: *first.Result}); err == nil {
		t.Fatal("a result the host does not know was started")
	}
	listsResults(t, m, runner)
	deadline := time.Now().Add(3 * time.Second)
	for !knows(m, s.Owner, first.Result.Digest) || !knows(m, s.Owner, second.Result.Digest) {
		if time.Now().After(deadline) {
			t.Fatal("the results were never taken in")
		}
		time.Sleep(2 * time.Millisecond)
	}
	time.Sleep(80 * time.Millisecond) // several rounds of the collector
	waitHeld(t, runner, s.Owner, first.Result.Digest, second.Result.Digest)
	back, err := m.ActivateResult(ctx, s, ActivateOrder{OperationID: "after", ServiceID: service.ServiceID, Artifact: *first.Result})
	if err != nil {
		t.Fatal(err)
	}
	if done := waitRun(t, m, s, back.ID, runOver); done.State != RunSucceeded {
		t.Fatalf("going back to a result that was taken in: %+v %+v", done, done.Error)
	}
}

// While an account has a build that is not over, or one the runner has not
// said the end of, none of its results is taken in: one of them may be that
// build's, not yet noted.
func TestResultsOfAnAccountThatBuildsAreLeftForLater(t *testing.T) {
	m, s, runner := listingFixture(t)
	ctx := context.Background()
	_, first := deployed(t, m, s, "svc")
	runner.with(func(r *buildingRunner) { r.hold = true })
	run := buildOf(t, m, s, "under-way", "other")
	old := stray(runner, s.Owner, "old", 25*time.Hour)
	listsResults(t, m, runner)
	waitRounds(t, runner, 4)
	if knows(m, s.Owner, old) {
		t.Fatal("a result of an account with a build under way was taken in")
	}
	// Given up without a word of its end: still not.
	runner.with(func(r *buildingRunner) { r.cancelSlow = true })
	if _, err := m.CancelBuildRun(ctx, s, run.ID); err != nil {
		t.Fatal(err)
	}
	waitAbandoned(t, m, 1)
	waitRounds(t, runner, 4)
	if knows(m, s.Owner, old) {
		t.Fatal("a result of an account with an unsettled build was taken in")
	}
	runner.with(func(r *buildingRunner) { r.cancelSlow = false })
	waitAbandoned(t, m, 0)
	waitDeleted(t, runner, s.Owner, old)
	waitHeld(t, runner, s.Owner, first.Result.Digest)
}

// A result the runner has lost (its volume was removed by hand) is no longer
// claimed: the host then says what can be gone back to as it is.
func TestResultsTheRunnerLostAreNoLongerClaimed(t *testing.T) {
	m, s, runner := listingFixture(t)
	ctx := context.Background()
	service, first := deployed(t, m, s, "svc")
	second := nextVersion(t, m, s, service.ServiceID, "v2")
	runner.with(func(r *buildingRunner) { delete(r.artifacts[s.Owner], first.Result.Digest) })
	if !knows(m, s.Owner, first.Result.Digest) {
		t.Fatal("the host forgot a result by itself")
	}
	listsResults(t, m, runner)
	deadline := time.Now().Add(3 * time.Second)
	for knows(m, s.Owner, first.Result.Digest) {
		if time.Now().After(deadline) {
			t.Fatal("a result the runner lost is still claimed")
		}
		time.Sleep(2 * time.Millisecond)
	}
	if !knows(m, s.Owner, second.Result.Digest) {
		t.Fatal("a result the runner holds is no longer claimed")
	}
	held, err := m.HoldResults(ctx, s, service.ServiceID, []string{first.Result.Digest, second.Result.Digest})
	if err != nil || !reflect.DeepEqual(held, []string{second.Result.Digest}) {
		t.Fatalf("what can be held: %v %v", held, err)
	}
	_, err = m.ActivateResult(ctx, s, ActivateOrder{OperationID: "back", ServiceID: service.ServiceID, Artifact: *first.Result})
	requireCode(t, err, CodeArtifactInvalid)
	// What came while the list was read is not in it, and stays.
	runner.bmu.Lock()
	lists := runner.listed
	runner.bmu.Unlock()
	fresh := scriptedDigest(BuildRequest{SourceDigest: "fresh"})
	seen := make(chan struct{})
	runner.with(func(r *buildingRunner) {
		r.beforePage = func(string) {
			r.bmu.Lock()
			first := r.listed == lists
			r.bmu.Unlock()
			if first {
				return
			}
			select {
			case <-seen:
			default:
				// The list has begun; the host notes a result only now, and
				// something refers to it.
				m.mu.Lock()
				_ = m.commitLocked(func(d *diskState) {
					d.Artifacts[s.Owner][fresh] = knownArtifact{BuildID: "bld_" + fresh[:32], At: m.now()}
					d.Held[service.ServiceID] = append(d.Held[service.ServiceID], fresh)
				})
				m.mu.Unlock()
				close(seen)
			}
		}
	})
	select {
	case <-seen:
	case <-time.After(3 * time.Second):
		t.Fatal("no further list was read")
	}
	runner.with(func(r *buildingRunner) { r.beforePage = nil })
	// Long enough for that round to be over; the next ones find it in the list.
	runner.with(func(r *buildingRunner) { r.artifacts[s.Owner][fresh] = true })
	waitRounds(t, runner, 3)
	if !knows(m, s.Owner, fresh) {
		t.Fatal("a result that was noted while the list was read is no longer claimed")
	}
}

// A build that the runner answers with a result it already has confirms that
// result: it is not dropped on the word of a list that is older.
func TestReusedResultIsConfirmed(t *testing.T) {
	m, s, runner := listingFixture(t)
	ctx := context.Background()
	runner.with(func(r *buildingRunner) { r.reuse = true })
	service, first := deployed(t, m, s, "svc")
	m.mu.Lock()
	before := m.disk.Artifacts[s.Owner][first.Result.Digest].At
	m.mu.Unlock()
	time.Sleep(5 * time.Millisecond)
	run, err := m.Deploy(ctx, s, DeployOrder{OperationID: "same", ServiceID: service.ServiceID, Spec: goSpec("svc")})
	if err != nil {
		t.Fatal(err)
	}
	if done := waitRun(t, m, s, run.ID, runOver); done.State != RunSucceeded || !done.Reused {
		t.Fatalf("the same source again: %+v %+v", done, done.Error)
	}
	m.mu.Lock()
	after := m.disk.Artifacts[s.Owner][first.Result.Digest]
	m.mu.Unlock()
	if !after.At.After(before) || after.BuildID != run.ID {
		t.Fatalf("the reused result: %+v, before %s", after, before)
	}
}

// A list that cannot be read to its end changes nothing, and is read again.
func TestUnfinishedListOfResultsChangesNothing(t *testing.T) {
	for name, trouble := range map[string]func(*buildingRunner){
		"an error on a later page": func(r *buildingRunner) {
			r.pageSize = 1
			r.beforePage = func(cursor string) {
				r.bmu.Lock()
				defer r.bmu.Unlock()
				r.listErr = nil
				if cursor != "" {
					r.listErr = &Error{Code: "RUNNER_UNAVAILABLE", Message: "no answer", Retryable: true}
				}
			}
		},
		"a list without an end": func(r *buildingRunner) { r.listLoops = true },
	} {
		t.Run(name, func(t *testing.T) {
			m, s, runner := listingFixture(t)
			service, first := deployed(t, m, s, "svc")
			second := nextVersion(t, m, s, service.ServiceID, "v2")
			old := stray(runner, s.Owner, "old", 25*time.Hour)
			runner.with(trouble)
			listsResults(t, m, runner)
			waitRounds(t, runner, 6)
			for _, digest := range []string{first.Result.Digest, second.Result.Digest} {
				if !knows(m, s.Owner, digest) {
					t.Fatalf("%s is no longer claimed", digest)
				}
			}
			// Taken in, it would have been deleted by now.
			runner.bmu.Lock()
			taken := slices.Contains(runner.deleted, s.Owner+" "+old)
			runner.bmu.Unlock()
			if taken || knows(m, s.Owner, old) {
				t.Fatal("a result was taken in from an unfinished list")
			}
			runner.with(func(r *buildingRunner) { r.beforePage, r.listErr, r.listLoops = nil, nil, false })
			waitDeleted(t, runner, s.Owner, old)
		})
	}
}

// Rounds are an hour apart unless the deployment says otherwise, the first one
// comes as soon as the platform is known to list its results, and a runner
// that does not is never asked.
func TestResultsAreReconciledAtIntervals(t *testing.T) {
	m, _, runner, _ := buildingFixture(t)
	if m.options.ReconcileInterval != time.Hour {
		t.Fatalf("interval: %s", m.options.ReconcileInterval)
	}
	time.Sleep(60 * time.Millisecond)
	runner.bmu.Lock()
	asked := runner.listed
	runner.bmu.Unlock()
	if asked != 0 {
		t.Fatalf("a runner that does not list its results was asked %d times", asked)
	}
	listsResults(t, m, runner)
	waitRounds(t, runner, 1)
	time.Sleep(60 * time.Millisecond)
	runner.bmu.Lock()
	asked = runner.listed
	runner.bmu.Unlock()
	if asked != 1 {
		t.Fatalf("asked %d times within an hour", asked)
	}
	// What it finds out is kept where the other results are, not in the file an
	// older host rewrites.
	registry, err := os.ReadFile(filepath.Join(m.Root(), hostRegistryFile))
	if err != nil || strings.Contains(string(registry), "artifacts") {
		t.Fatalf("registry.json: %v", err)
	}
}
