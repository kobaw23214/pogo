package webunit

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/yosukeno/pogo/webservice"
)

// What the fixture's preview printed: its running candidate, by name.
func (f *previewFixtureRuntime) WorkspacePreviewLogs(_ context.Context, owner, id, cursor string, limit int) (webservice.LogPage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	seat := f.leases[id]
	if seat == nil {
		return webservice.LogPage{}, notFound()
	}
	if seat.CurrentServiceID == "" {
		return webservice.LogPage{EOF: true}, nil
	}
	return webservice.LogPage{Text: "serving " + seat.CurrentServiceID + " for " + owner, FromCursor: cursor, NextCursor: "next"}, nil
}

// agentFailure is what the fixture's failed preview build printed, as the
// platform keeps it: a line with a path the shared status leaves out.
const agentFailure = "\x1b[31m/workspace/src/main.go:24:7: undefined: brokenName\x1b[0m\ncontext: " + syntheticPreviewSecret + "\nmain.go:5:2: package orders/util is not in std (/usr/local/go/src/orders/util)\n"

func (f *previewFixtureRuntime) WorkspacePreviewBuild(owner, id, build string) (webservice.BuildRun, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.leases[id] == nil {
		return webservice.BuildRun{}, notFound()
	}
	return webservice.BuildRun{ID: build, State: webservice.RunFailed, Excerpt: agentFailure}, nil
}

// startAgentPreview starts a preview the way a call does, and lets its build
// end as told; the call waits for that build.
func startAgentPreview(t *testing.T, f *fixture, rt *previewFixtureRuntime, w Work, unit, folder string, ok bool) AgentPreview {
	t.Helper()
	type started struct {
		p   AgentPreview
		err error
	}
	done := make(chan started, 1)
	go func() {
		p, err := f.host.StartAgentPreview(ctx(), w, unit, folder, 8*time.Second)
		done <- started{p, err}
	}()
	nextPreviewBuild(t, rt).result <- ok
	select {
	case s := <-done:
		if s.err != nil {
			t.Fatal(s.err)
		}
		return s.p
	case <-time.After(10 * time.Second):
		t.Fatal("the call did not come back after the build ended")
		return AgentPreview{}
	}
}

func TestAgentPreviewRunsTheCopyAndIsReadByItsID(t *testing.T) {
	f, rt := newPreviewFixture(t)
	u := f.imported(alice, plainProject(), false).Unit
	d := f.desk("talk")
	out, err := f.host.Checkout(ctx(), d.next(), u.ID, "", webservice.VersionRef{})
	if err != nil {
		t.Fatal(err)
	}
	// The copy names its service: the call need not.
	p := startAgentPreview(t, f, rt, d.next(), "", out.Folder, true)
	if !strings.HasPrefix(p.PreviewID, PreviewPrefix) || p.Unit != u.ID || p.Folder != out.Folder || p.State != "ready" || !p.Ready || p.Generation != 1 || p.Epoch < 1 || p.ExpiresAt == nil {
		t.Fatalf("%+v", p)
	}
	id := p.PreviewID
	read, err := f.host.AgentPreviewStatus(ctx(), d.next(), id)
	if err != nil || read.PreviewID != id || !read.Ready || read.Folder != out.Folder {
		t.Fatal(read, err)
	}
	page, err := f.host.AgentPreviewLogs(ctx(), d.next(), id, "c1", 100)
	if err != nil || !strings.HasPrefix(page.Text, "serving ws_") || page.FromCursor != "c1" {
		t.Fatal(page, err)
	}
	// Another conversation's workspace, another Agent, another account: none of
	// theirs.
	other := f.desk("other")
	stranger := d.next()
	stranger.Agent = "agent-2"
	foreign := d.next()
	foreign.Owner = "owner-mallory"
	for name, w := range map[string]Work{"workspace": other.next(), "agent": stranger, "account": foreign} {
		if _, err := f.host.AgentPreviewStatus(ctx(), w, id); codeOf(err) != CodeNotFound {
			t.Errorf("%s: %v", name, err)
		}
		if _, err := f.host.StopAgentPreview(ctx(), w, id); codeOf(err) != CodeNotFound {
			t.Errorf("%s stopped it: %v", name, err)
		}
	}
	if _, err := f.host.AgentPreviewStatus(ctx(), d.next(), "wp_00000000000000000000000000000000"); codeOf(err) != CodeNotFound {
		t.Fatal(err)
	}
	// A copy that changed is waited for: what comes back was built from it.
	d.write(out.Folder, map[string]string{"app.py": "changed"})
	again := startAgentPreview(t, f, rt, d.next(), u.ID, out.Folder, true)
	if again.PreviewID != id || again.Generation != 2 || again.Epoch != p.Epoch {
		t.Fatalf("%+v", again)
	}
	// The address works for that start of the preview, for that Agent.
	if v, err := f.host.AuthorizeAgentPreview(ctx(), id, p.Epoch, "agent-1", true); err != nil || !v.Ready {
		t.Fatal(v, err)
	}
	for name, try := range map[string]func() error{
		"epoch": func() error {
			_, err := f.host.AuthorizeAgentPreview(ctx(), id, p.Epoch+1, "agent-1", false)
			return err
		},
		"agent": func() error { _, err := f.host.AuthorizeAgentPreview(ctx(), id, p.Epoch, "agent-2", false); return err },
		"none":  func() error { _, err := f.host.AuthorizeAgentPreview(ctx(), id, p.Epoch, "", false); return err },
	} {
		if err := try(); codeOf(err) != CodeNotFound {
			t.Errorf("%s: %v", name, err)
		}
	}
	// The owner's page lists it as the Agent's, from that conversation.
	listed, err := f.host.UnitPreviews(ctx(), alice, u.ID)
	if err != nil || len(listed) != 1 || listed[0].PreviewID != id || !listed[0].Agent || listed[0].Session != "talk" || !listed[0].Ready || listed[0].Folder != out.Folder {
		t.Fatal(listed, err)
	}
	if mallory, err := f.host.UnitPreviews(ctx(), "owner-mallory", u.ID); codeOf(err) != CodeNotFound || len(mallory) != 0 {
		t.Fatal(mallory, err)
	}
	stopped, err := f.host.StopAgentPreview(ctx(), d.next(), id)
	if err != nil || stopped.State != "inactive" || stopped.PreviewID != id {
		t.Fatal(stopped, err)
	}
	if _, err := f.host.AuthorizeAgentPreview(ctx(), id, p.Epoch, "agent-1", false); codeOf(err) != CodeNotFound {
		t.Fatal("a stopped preview still let the browser in", err)
	}
	if listed, err = f.host.UnitPreviews(ctx(), alice, u.ID); err != nil || len(listed) != 0 {
		t.Fatal(listed, err)
	}
	if _, err := rt.WorkspacePreviewRuntime(alice, id); codeOf(err) != CodeNotFound {
		t.Fatal("the sandbox was left running", err)
	}
	// Started again, it is a new start: the old address does not let in.
	restarted := startAgentPreview(t, f, rt, d.next(), u.ID, out.Folder, true)
	if restarted.PreviewID != id || restarted.Epoch == p.Epoch {
		t.Fatalf("%+v", restarted)
	}
	if _, err := f.host.AuthorizeAgentPreview(ctx(), id, p.Epoch, "agent-1", false); codeOf(err) != CodeNotFound {
		t.Fatal("an address of an earlier start let the browser in", err)
	}
	if _, err := f.host.AuthorizeAgentPreview(ctx(), id, restarted.Epoch, "agent-1", false); err != nil {
		t.Fatal(err)
	}
}

func TestAgentPreviewTellsAFailedBuildAndStopsWaiting(t *testing.T) {
	f, rt := newPreviewFixture(t)
	u := f.imported(alice, plainProject(), false).Unit
	if _, err := f.host.SetSecret(ctx(), alice, u.ID, "API_TOKEN", syntheticPreviewSecret, "owner"); err != nil {
		t.Fatal("fixture could not set test value")
	}
	d := f.desk("talk")
	out, err := f.host.Checkout(ctx(), d.next(), u.ID, "", webservice.VersionRef{})
	if err != nil {
		t.Fatal(err)
	}
	failed := startAgentPreview(t, f, rt, d.next(), u.ID, out.Folder, false)
	if failed.State != "failed" || failed.Ready || failed.Error == nil || !strings.Contains(failed.Error.Message, "exit 26") {
		t.Fatalf("%+v", failed)
	}
	// The Agent reads what the build of its copy printed, as build would tell it;
	// the owner's shared status keeps its short form.
	excerpt, _ := failed.Error.Details["excerpt"].(string)
	if !strings.Contains(excerpt, "main.go:24:7: undefined: brokenName") || !strings.Contains(excerpt, "package orders/util is not in std") ||
		strings.Contains(excerpt, syntheticPreviewSecret) || strings.Contains(excerpt, "\x1b") {
		t.Fatalf("the Agent is not told what failed, or is told too much: %q", excerpt)
	}
	shared, err := f.host.WorkspacePreview(ctx(), d.work, u.ID, out.Folder)
	if err != nil || shared.Error == nil || strings.Contains(column(shared.Error), "orders/util") || strings.Contains(column(shared.Error), syntheticPreviewSecret) {
		t.Fatal("the shared status changed", shared, err)
	}
	if page, err := f.host.AgentPreviewLogs(ctx(), d.next(), failed.PreviewID, "", 0); err != nil || !page.EOF || page.Text != "" {
		t.Fatal("a preview that never ran has logs", page, err)
	}
	if _, err := f.host.AuthorizeAgentPreview(ctx(), failed.PreviewID, failed.Epoch, "agent-1", false); codeOf(err) != CodeNotFound {
		t.Fatal("a preview that never ran let the browser in", err)
	}
	// A wait that runs out is no failure: the call says where things are.
	d.write(out.Folder, map[string]string{"app.py": "fixed"})
	start := time.Now()
	waited, err := f.host.StartAgentPreview(ctx(), d.next(), u.ID, out.Folder, 300*time.Millisecond)
	if err != nil || waited.State == "ready" || time.Since(start) > 5*time.Second {
		t.Fatal(waited, err)
	}
	nextPreviewBuild(t, rt).result <- true
	awaitPreview(t, func() bool {
		v, err := f.host.AgentPreviewStatus(ctx(), d.next(), failed.PreviewID)
		return err == nil && v.State == "ready"
	})
}

func TestAgentPreviewFollowsWhatTheAgentMayBuild(t *testing.T) {
	f, rt := newPreviewFixture(t)
	u := f.imported(alice, plainProject(), false).Unit
	d := f.desk("talk")
	out, err := f.host.Checkout(ctx(), d.next(), u.ID, "", webservice.VersionRef{})
	if err != nil {
		t.Fatal(err)
	}
	// The service is on another Agent: this conversation's may not start it.
	w := d.next()
	w.Agent = "agent-2"
	if _, err := f.host.StartAgentPreview(ctx(), w, u.ID, out.Folder, time.Second); codeOf(err) != CodeNotFound {
		t.Fatal(err)
	}
	// A folder that is not a copy of the service named.
	if _, err := f.host.StartAgentPreview(ctx(), d.next(), "wu_other", out.Folder, time.Second); err == nil {
		t.Fatal("a copy of one service was previewed as another")
	}
	select {
	case <-rt.builds:
		t.Fatal("a refused preview was built")
	case <-time.After(2 * previewPoll):
	}
	// An editor's Agent may preview the copy it may build, in its own account.
	if _, err := f.host.SetEditors(ctx(), alice, u.ID, 0, []string{"bob-first"}, "alice"); err != nil {
		t.Fatal(err)
	}
	account := WithWorkspaceAccount(ctx(), bob, "bob-first")
	b := f.desk("bob-talk")
	b.work.Owner = bob
	theirs, err := f.host.Checkout(account, b.next(), u.ID, "", webservice.VersionRef{})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	var p AgentPreview
	go func() {
		var err error
		p, err = f.host.StartAgentPreview(account, b.next(), u.ID, theirs.Folder, 8*time.Second)
		done <- err
	}()
	nextPreviewBuild(t, rt).result <- true
	if err := <-done; err != nil || !p.Ready {
		t.Fatal(p, err)
	}
	if listed, err := f.host.UnitPreviews(account, bob, u.ID); err != nil || len(listed) != 1 || !listed[0].Agent {
		t.Fatal(listed, err)
	}
	if listed, err := f.host.UnitPreviews(ctx(), alice, u.ID); err != nil || len(listed) != 0 {
		t.Fatal("the owner's page lists an editor's preview as theirs", listed, err)
	}
	if err := f.host.StopUnitPreview(ctx(), alice, u.ID, p.PreviewID); codeOf(err) != CodeNotFound {
		t.Fatal("stopped another account's preview", err)
	}
	// Taken off the editors, the Agent's browser is let in no more.
	if _, err := f.host.SetEditors(ctx(), alice, u.ID, 1, nil, "alice"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.host.AuthorizeAgentPreview(ctx(), p.PreviewID, p.Epoch, "agent-1", false); codeOf(err) != CodeNotFound {
		t.Fatal(err)
	}
}

func TestServicePageStopsAPreview(t *testing.T) {
	f, rt := newPreviewFixture(t)
	u := f.imported(alice, plainProject(), false).Unit
	d := f.desk("talk")
	out, err := f.host.Checkout(ctx(), d.next(), u.ID, "", webservice.VersionRef{})
	if err != nil {
		t.Fatal(err)
	}
	p := startAgentPreview(t, f, rt, d.next(), u.ID, out.Folder, true)
	if err := f.host.StopUnitPreview(ctx(), alice, "wu_other", p.PreviewID); err == nil {
		t.Fatal("stopped through another service")
	}
	if err := f.host.StopUnitPreview(ctx(), alice, u.ID, p.PreviewID); err != nil {
		t.Fatal(err)
	}
	// Twice is once.
	if err := f.host.StopUnitPreview(ctx(), alice, u.ID, p.PreviewID); err != nil {
		t.Fatal(err)
	}
	if v, err := f.host.AgentPreviewStatus(ctx(), d.next(), p.PreviewID); err != nil || v.State != "inactive" || v.Ready {
		t.Fatal(v, err)
	}
	if _, err := rt.WorkspacePreviewRuntime(alice, p.PreviewID); codeOf(err) != CodeNotFound {
		t.Fatal("the sandbox was left running", err)
	}
	// What the Agent asks after the owner stopped it is what is so.
	again := startAgentPreview(t, f, rt, d.next(), u.ID, out.Folder, true)
	if listed, err := f.host.UnitPreviews(ctx(), alice, u.ID); err != nil || len(listed) != 1 || listed[0].PreviewID != again.PreviewID || !listed[0].Agent {
		t.Fatal(listed, err)
	}
}
