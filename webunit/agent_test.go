package webunit

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yosukeno/pogo/webservice"
)

// people answer the cards that come up.
type people struct {
	mu     sync.Mutex
	nobody error                              // nobody answers
	fail   error                              // the card cannot be shown
	say    func(context.Context, Card) Answer // nil says nothing
	cards  []Card
	ended  []error // how each card's context stood when it went away
	asked  int     // how often it was asked whether anybody answers
}

func (p *people) asking() Asking {
	return Asking{
		Answered: func() error {
			p.mu.Lock()
			defer p.mu.Unlock()
			p.asked++
			return p.nobody
		},
		Ask: func(ctx context.Context, card Card) (Answer, error) {
			p.mu.Lock()
			p.cards = append(p.cards, card)
			say, fail := p.say, p.fail
			p.mu.Unlock()
			if fail != nil {
				return Answer{}, fail
			}
			answer := Answer{}
			if say != nil {
				answer = say(ctx, card)
			}
			p.mu.Lock()
			p.ended = append(p.ended, ctx.Err())
			p.mu.Unlock()
			return answer, nil
		},
	}
}

func (p *people) seen() []Card {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.cards)
}

func accepts() *people {
	return &people{say: func(context.Context, Card) Answer { return Answer{Accepted: true} }}
}

func declines(reason string) *people {
	return &people{say: func(context.Context, Card) Answer { return Answer{Declined: true, Reason: reason} }}
}

// leaves waits until the card goes away by itself.
func leaves() *people {
	return &people{say: func(ctx context.Context, _ Card) Answer { <-ctx.Done(); return Answer{} }}
}

// testedProject is builtProject with a step that tests it.
func testedProject() map[string]string {
	return merged(builtProject(), map[string]string{
		ManifestFile: `{"schema":1,"name":"built","profile":"go-web","version":"1.26","build":[{"toolchain":"go","argv":["go","build","-o","app","."]}],"test":[{"toolchain":"go","argv":["go","test","./..."]}],"artifact":{"include":["app"],"entry":"app"},"start":["{{ARTIFACT}}"],"health":"/health"}`,
	})
}

// run has a copy built, or tested, and waits for it.
func (d *desk) run(folder, purpose string) webservice.BuildRun {
	d.f.t.Helper()
	u, run, err := d.f.host.BuildCopy(ctx(), d.next(), "", folder, purpose)
	if err == nil {
		run, err = d.f.host.WaitForBuild(ctx(), u, run.ID, time.Minute)
	}
	if err != nil || !run.Over() {
		d.f.t.Fatalf("%s: %+v %v", purpose, run, err)
	}
	return run
}

func (d *desk) propose(folder, message string, p *people) (Proposal, error) {
	return d.f.host.Propose(ctx(), d.next(), "", folder, message, "", p.asking())
}

func (d *desk) proposed(folder, message string, p *people) Proposal {
	d.f.t.Helper()
	out, err := d.propose(folder, message, p)
	if err != nil {
		d.f.t.Fatalf("propose: %v", err)
	}
	return out
}

// states are the requests of a unit, newest first.
func (f *fixture) states(id string) string {
	f.t.Helper()
	requests, err := f.host.Requests(ctx(), alice, id, "")
	if err != nil {
		f.t.Fatal(err)
	}
	out := []string{}
	for _, r := range requests {
		out = append(out, fmt.Sprintf("%d %s", r.Version, r.State))
	}
	return strings.Join(out, ", ")
}

func TestAnAgentBuildsAndTestsItsCopy(t *testing.T) {
	f := newFixture(t, buildsHere)
	id := f.imported(alice, testedProject(), true).Unit.ID
	running := f.ready(id)
	if _, err := f.host.SetSecret(ctx(), alice, id, "API_TOKEN", "value-not-to-be-seen", "alice"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.host.SetConfig(ctx(), alice, id, ConfigPatch{Env: map[string]*string{"MODE": ptr("a-value-of-its-own")}, Later: true}); err != nil {
		t.Fatal(err)
	}
	d := f.desk("c1")
	d.checkout(id, "copy", 0)
	d.write("copy", map[string]string{"main.go": "package main // two\n"})
	w := d.next()
	u, run, err := f.host.BuildCopy(ctx(), w, id, "./copy", webservice.PurposeArtifact)
	if err != nil || u.ID != id || run.Purpose != webservice.PurposeArtifact || run.Activate || run.ServiceID != running.ServiceID {
		t.Fatalf("%+v %v", run, err)
	}
	if run, err = f.host.WaitForBuild(ctx(), u, run.ID, time.Minute); err != nil || run.State != webservice.RunSucceeded || run.Result == nil || run.Tests != nil {
		t.Fatalf("%+v %v", run, err)
	}
	b := f.build("package main // two\n")
	if b.request.Scope != "unit:"+id || b.request.Owner != alice || b.request.ServiceID != running.ServiceID || len(b.request.Steps) != 1 || !b.exec["gen.sh"] || b.source[OriginFile] != "" {
		t.Fatalf("%+v", b)
	}
	// Ordered again it is the same one, whatever became of the copy.
	d.write("copy", map[string]string{"main.go": "package main // three\n"})
	f.reopen()
	if _, again, err := f.host.BuildCopy(ctx(), w, id, "./copy", webservice.PurposeArtifact); err != nil || again.ID != run.ID || again.State != webservice.RunSucceeded {
		t.Fatalf("%+v %v", again, err)
	}
	if f.buildCount() != 2 {
		t.Fatalf("%d builds", f.buildCount())
	}
	for name, order := range map[string]func() error{
		"tests": func() error {
			_, _, err := f.host.BuildCopy(ctx(), w, id, "./copy", webservice.PurposeTest)
			return err
		},
		"another folder": func() error {
			_, _, err := f.host.BuildCopy(ctx(), w, id, "copy", webservice.PurposeArtifact)
			return err
		},
		"a checkout": func() error {
			_, err := f.host.Checkout(ctx(), w, id, "x", webservice.VersionRef{Number: 1})
			return err
		},
	} {
		if err := order(); code(err) != CodeIdempotencyConflict {
			t.Errorf("%s: %v", name, err)
		}
	}
	// Two conversations that name an order the same are two orders.
	other := f.desk("c2")
	other.checkout(id, "copy", 0)
	ow := other.next()
	ow.Operation = w.Operation
	if _, theirs, err := f.host.BuildCopy(ctx(), ow, "", "copy", webservice.PurposeArtifact); err != nil || theirs.ID == run.ID {
		t.Fatalf("%+v %v", theirs, err)
	}
	tests := d.run("copy", webservice.PurposeTest)
	if tests.State != webservice.RunSucceeded || tests.Purpose != webservice.PurposeTest || tests.Tests == nil || tests.Tests.Passed != 2 || tests.Tests.Skipped != 1 || tests.Result != nil {
		t.Fatalf("%+v", tests)
	}
	// Neither is of any effect on what runs, nor on what is stored.
	if v := f.ready(id); v.Generation != running.Generation || v.LatestVersion != 1 || v.CurrentVersion != 1 {
		t.Fatalf("%+v", v)
	}
	if f.launchCount() != 1 {
		t.Fatal("something was started")
	}
	builds, err := f.host.AgentBuilds(ctx(), d.work, id)
	if err != nil || len(builds) < 3 || builds[0].ID != tests.ID {
		t.Fatalf("%+v %v", builds, err)
	}
	for _, b := range builds[:len(builds)-1] {
		if b.Version != 0 {
			t.Fatalf("a build of a copy counts as version %d's", b.Version)
		}
	}
	if u, got, err := f.host.AgentBuild(ctx(), d.work, tests.ID); err != nil || u.ID != id || got.ID != tests.ID {
		t.Fatalf("%+v %v", got, err)
	}
	step := slices.IndexFunc(tests.Steps, func(s webservice.BuildRunStep) bool { return s.Kind == webservice.StepTest })
	if page, err := f.host.ReadBuild(ctx(), u, tests.ID, step, "", 0); err != nil || page.Text == "" {
		t.Fatalf("%+v %v", page, err)
	}
	// Nothing of the service's own went there: no values, no secrets.
	if bytes.Contains(everything(t, filepath.Join(f.dir, "private")), []byte("a-value-of-its-own")) {
		t.Fatal("the manager keeps the service's values with the builds of its copies")
	}
	f.platform.mu.Lock()
	defer f.platform.mu.Unlock()
	for _, b := range f.platform.builds {
		if got := fmt.Sprintf("%+v %v", b.request, b.source); strings.Contains(got, "value-not") || strings.Contains(got, "MODE") {
			t.Fatal(got)
		}
	}
}

// Where the platform keeps the source of what has no build steps as a result,
// such a service is worked on and gone back to like any other.
func TestAServiceWithoutBuildStepsHasResults(t *testing.T) {
	f := newFixture(t, func(f *fixture) { f.platform.building, f.platform.collecting = true, true })
	project := merged(plainProject(), map[string]string{ManifestFile: strings.Replace(plainManifest, `"health"`, `"artifact":{"include":["app.py","lib"]},"health"`, 1)})
	id := f.imported(alice, project, true).Unit.ID
	one := f.ready(id)
	first := f.lastLaunch()
	if first.Record.Artifact == nil || len(first.Archive) != 0 {
		t.Fatalf("%+v", first.Record)
	}
	f.platform.mu.Lock()
	for _, b := range f.platform.builds {
		if len(b.request.Steps) != 0 || b.request.Artifact == nil || fmt.Sprint(b.request.Artifact.Include) != "[app.py lib]" || b.request.Profile != "python-web" {
			t.Errorf("%+v", b.request)
		}
	}
	f.platform.mu.Unlock()
	if _, v, err := f.host.VersionDetail(ctx(), alice, id, 1); err != nil || v.Result == nil || v.Result.Digest != first.Record.Artifact.Digest {
		t.Fatalf("%+v %v", v, err)
	}
	d := f.desk("c1")
	d.checkout(id, "copy", 0)
	d.write("copy", map[string]string{"app.py": "print('two')\n"})
	built := d.run("copy", webservice.PurposeArtifact)
	if built.State != webservice.RunSucceeded || built.Result == nil {
		t.Fatalf("%+v", built)
	}
	_, _, err := f.host.BuildCopy(ctx(), d.next(), "", "copy", webservice.PurposeTest)
	wantCode(t, err, CodeInvalidArgument)
	p := d.proposed("copy", "two", accepts())
	if p.Request.State != RequestAccepted || p.Run == nil {
		t.Fatalf("%+v", p)
	}
	f.wait(id, "version 2", func(v View) bool { return v.State == "ready" && v.CurrentVersion == 2 && v.Activation == nil })
	if run, err := f.host.Build(ctx(), alice, id, p.Run.ID); err != nil || !run.Reused || run.Result == nil || run.Result.Digest != built.Result.Digest || f.lastLaunch().Record.Artifact.Digest != built.Result.Digest {
		t.Fatalf("%+v %v", run, err)
	}
	builds := f.buildCount()
	if _, err = f.host.Activate(ctx(), alice, id, 1, "alice"); err != nil {
		t.Fatal(err)
	}
	back := f.wait(id, "version 1", func(v View) bool { return v.State == "ready" && v.CurrentVersion == 1 && v.Activation == nil })
	if back.ServiceID != one.ServiceID || f.buildCount() != builds || f.lastLaunch().Record.Artifact.Digest != first.Record.Artifact.Digest {
		t.Fatalf("%+v, %d builds", back, f.buildCount())
	}
	// One that does not keep them is not asked to: it is started from its source.
	f = newFixture(t, buildsHere)
	id = f.imported(alice, project, true).Unit.ID
	f.ready(id)
	if l := f.lastLaunch(); l.Record.Artifact != nil || l.Record.Spec.Artifact != nil || len(l.Archive) == 0 || f.buildCount() != 0 {
		t.Fatalf("%+v", l.Record)
	}
}

// An Agent is told how a service does, with names and reasons, and never what
// anything is set to.
func TestAnAgentLooksAtAService(t *testing.T) {
	f := newFixture(t, buildsHere)
	project := testedProject()
	project[ManifestFile] = strings.Replace(project[ManifestFile], `"health":"/health"`, `"health":"/health","resources":{"memory_mib":256},"env":[{"name":"LOG_LEVEL","value":"debug-of-the-manifest"},{"name":"DB_PASSWORD","secret":true},{"name":"API_TOKEN","secret":true}]`, 1)
	id := f.imported(alice, project, false).Unit.ID
	d := f.desk("c1")
	look := func() Report {
		t.Helper()
		r, err := f.host.AgentStatus(ctx(), d.next(), id)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	// Never started, it has nothing to show.
	r := look()
	if r.Service != id || r.Name != "演示" || r.Profile != "go-web" || r.Version != "1.26" || r.Latest != today(1) || r.State != "stopped" || r.Running || r.Busy || r.Generation != 0 || r.StartedAt != nil || r.Attempt != nil || r.Pending != nil || r.Activation != nil ||
		fmt.Sprint(r.Env) != "[LOG_LEVEL]" || fmt.Sprint(r.Missing) != "[API_TOKEN DB_PASSWORD]" || r.Resources.MemoryMiB != 256 {
		t.Fatalf("%+v", r)
	}
	if page, err := f.host.AgentLogs(ctx(), d.next(), id, 0, false, "", 0); err != nil || !page.EOF || page.Text != "" {
		t.Fatalf("%+v %v", page, err)
	}
	_, _, err := f.host.AgentOpen(ctx(), d.next(), id)
	wantCode(t, err, "SERVICE_NOT_READY")
	for _, name := range []string{"API_TOKEN", "DB_PASSWORD"} {
		if _, err = f.host.SetSecret(ctx(), alice, id, name, "value-not-to-be-seen-of-"+name, "alice"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = f.host.SetConfig(ctx(), alice, id, ConfigPatch{Env: map[string]*string{"OWN": ptr("value-not-to-be-seen")}, By: "alice"}); err != nil {
		t.Fatal(err)
	}
	// While it is built, and while it runs.
	f.set(func(p *fakePlatform) { p.holdBuild = true })
	if _, err = f.host.Start(ctx(), alice, id, "alice"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for r = look(); r.Activation == nil || r.Activation.Build == nil || r.Activation.Build.State != webservice.RunBuilding; r = look() {
		if time.Now().After(deadline) {
			t.Fatalf("%+v", r)
		}
		time.Sleep(5 * time.Millisecond)
	}
	if r.Activation.Version != today(1) || r.Activation.State != "building" || !r.Busy || fmt.Sprint(r.Missing) != "[]" || fmt.Sprint(r.Env) != "[LOG_LEVEL OWN]" {
		t.Fatalf("%+v", r)
	}
	f.set(func(p *fakePlatform) { p.holdBuild = false })
	f.ready(id)
	if r = look(); r.State != "ready" || !r.Running || r.Busy || r.Generation != 1 || r.Current != today(1) || r.StartedAt == nil || len(r.Health) == 0 || r.LastError != nil || r.Failure != nil || r.Attempt == nil || r.Attempt.State != "ready" || r.Attempt.Version != today(1) {
		t.Fatalf("%+v %+v", r, r.Attempt)
	}
	page, err := f.host.AgentLogs(ctx(), d.next(), id, 0, false, "", 0)
	if err != nil || page.Generation != 1 || page.Text == "" {
		t.Fatalf("%+v %v", page, err)
	}
	if page, err = f.host.AgentLogs(ctx(), d.next(), id, 1, false, "", 0); err != nil || page.Generation != 1 {
		t.Fatalf("%+v %v", page, err)
	}
	for _, generation := range []int{-1, 2} {
		_, err = f.host.AgentLogs(ctx(), d.next(), id, generation, false, "", 0)
		wantCode(t, err, CodeInvalidArgument)
	}
	w := d.next()
	grant, record, err := f.host.AgentOpen(ctx(), w, id)
	if err != nil || record != f.unit(id).Service || !bytes.Contains(grant, []byte("preview.test")) {
		t.Fatalf("%s %s %v", grant, record, err)
	}
	if again, _, err := f.host.AgentOpen(ctx(), w, id); err != nil || !bytes.Contains(again, []byte("preview.test")) {
		t.Fatalf("%s %v", again, err)
	}
	// A version that waits, and one that was not built.
	d.checkout(id, "copy", 0)
	d.write("copy", map[string]string{"main.go": "package main // does not compile\n"})
	p := d.proposed("copy", "two", &people{})
	if r = look(); r.Pending == nil || r.Pending.ID != p.Request.ID || r.Pending.Version != today(2) || r.Pending.At.IsZero() || r.Latest != today(2) || r.Current != today(1) {
		t.Fatalf("%+v %+v", r, r.Pending)
	}
	if _, _, err = f.host.Decide(ctx(), alice, id, p.Request.ID, true, "", "alice"); err != nil {
		t.Fatal(err)
	}
	f.wait(id, "the failure", func(v View) bool { return v.Activation == nil && v.Failure != nil })
	r = look()
	if r.Current != today(1) || r.State != "ready" || r.Pending != nil || r.Failure == nil || r.Failure.Code != webservice.CodeBuildFailed || r.Attempt == nil || r.Attempt.Version != today(2) || r.Attempt.State != "failed" || r.Attempt.Error == nil || r.Attempt.BuildID == "" || r.Attempt.Excerpt == "" {
		t.Fatalf("%+v %+v", r, r.Attempt)
	}
	data, err := json.Marshal(r)
	if err != nil || strings.Contains(string(data), "value-not") || strings.Contains(string(data), "debug-of") || strings.Contains(string(data), `"details"`) || strings.Contains(string(data), "owner-alice") || strings.Contains(string(data), "ws_") {
		t.Fatalf("%s %v", data, err)
	}
	for name, change := range map[string]func(*Work){
		"another Agent":   func(w *Work) { w.Agent = "agent-2" },
		"no Agent":        func(w *Work) { w.Agent = "" },
		"another account": func(w *Work) { w.Owner = bob },
	} {
		w := d.next()
		change(&w)
		_, status := f.host.AgentStatus(ctx(), w, id)
		_, logs := f.host.AgentLogs(ctx(), w, id, 0, false, "", 0)
		_, _, open := f.host.AgentOpen(ctx(), w, id)
		if code(status) != CodeNotFound || code(logs) != CodeNotFound || code(open) != CodeNotFound {
			t.Errorf("%s: %v, %v, %v", name, status, logs, open)
		}
	}
}

func TestTheEndOfAText(t *testing.T) {
	for _, tc := range []struct {
		text string
		most int
		want string
	}{{"abc", 3, "abc"}, {"abcd", 3, "bcd"}, {"长长", 4, "长"}, {"长长", 3, "长"}, {"长", 2, ""}, {"", 2, ""}} {
		if got := lastOf(tc.text, tc.most); got != tc.want {
			t.Errorf("%q, %d: %q", tc.text, tc.most, got)
		}
	}
}

// What is wrong with a copy is said before anything is built of it.
func TestACopyThatCannotBeBuilt(t *testing.T) {
	f := newFixture(t, buildsHere)
	id := f.imported(alice, testedProject(), false).Unit.ID
	other := f.imported(alice, testedProject(), false).Unit.ID
	plain := f.imported(alice, plainProject(), false).Unit.ID
	d := f.desk("c1")
	d.checkout(id, "copy", 0)
	both := func(t *testing.T, folder, unit, want string) error {
		t.Helper()
		_, _, err := f.host.BuildCopy(ctx(), d.next(), unit, folder, webservice.PurposeArtifact)
		wantCode(t, err, want)
		_, _, again := f.host.BuildCopy(ctx(), d.next(), unit, folder, webservice.PurposeTest)
		wantCode(t, again, want)
		return err
	}
	both(t, "nowhere", "", "INVALID_PROJECT_ROOT")
	both(t, "copy", other, CodeInvalidArgument)
	both(t, "copy", "wu_nothing", CodeInvalidArgument)
	d.write("plain", testedProject())
	both(t, "plain", "", CodeInvalidArgument)
	both(t, "plain", id, CodeInvalidArgument)
	for name, content := range map[string]string{
		"no json":                "{",
		"another schema":         `{"schema":9}`,
		"a relative health path": `{"schema":1,"name":"x","profile":"go-web","version":"1.26","start":["x"],"health":"health"}`,
		"two things at once":     `{"schema":1,"name":"x","profile":"no such","start":[],"health":"health"}`,
	} {
		d.write("copy", map[string]string{ManifestFile: content})
		err := both(t, "copy", "", CodeManifestInvalid)
		problems := problemsOf(err)
		if len(problems) == 0 || problems[0].File != ManifestFile || problems[0].Message == "" {
			t.Errorf("%s: %v", name, problems)
		}
		if _, err = d.propose("copy", "broken", &people{}); code(err) != CodeManifestInvalid || len(problemsOf(err)) == 0 {
			t.Errorf("%s, proposed: %v", name, err)
		}
	}
	d.write("copy", map[string]string{ManifestFile: ""})
	if problems := problemsOf(both(t, "copy", "", CodeManifestInvalid)); len(problems) != 1 || problems[0].File != ManifestFile {
		t.Fatalf("%v", problems)
	}
	_, err := d.propose("copy", "gone", &people{})
	wantCode(t, err, CodeManifestInvalid)
	// Without test steps there is nothing to test, and without build steps
	// nothing to build unless the platform collects the source.
	d.checkout(plain, "unbuilt", 0)
	_, _, err = f.host.BuildCopy(ctx(), d.next(), "", "unbuilt", webservice.PurposeTest)
	wantCode(t, err, CodeInvalidArgument)
	_, _, err = f.host.BuildCopy(ctx(), d.next(), "", "unbuilt", webservice.PurposeArtifact)
	wantCode(t, err, CodeInvalidArgument)
	if f.buildCount() != 0 || f.unit(id).Last != 1 {
		t.Fatal("something came of it")
	}
}

// A newer build of a copy takes the place of one that is not over, and either
// can be cancelled.
func TestBuildsOfCopiesReplaceEachOther(t *testing.T) {
	f := newFixture(t, buildsHere)
	id := f.imported(alice, testedProject(), false).Unit.ID
	d := f.desk("c1")
	d.checkout(id, "copy", 0)
	f.set(func(p *fakePlatform) { p.holdBuild = true })
	u, first, err := f.host.BuildCopy(ctx(), d.next(), "", "copy", webservice.PurposeArtifact)
	if err != nil {
		t.Fatal(err)
	}
	_, tests, err := f.host.BuildCopy(ctx(), d.next(), "", "copy", webservice.PurposeTest)
	if err != nil {
		t.Fatal(err)
	}
	// Waiting is for as long as it was said, and ends with whoever waits. The
	// build goes on.
	began := time.Now()
	if run, err := f.host.WaitForBuild(ctx(), u, first.ID, 50*time.Millisecond); err != nil || run.Over() || time.Since(began) > 5*time.Second {
		t.Fatalf("%+v %v", run, err)
	}
	gone, stop := context.WithCancel(ctx())
	stop()
	if _, err = f.host.WaitForBuild(gone, u, first.ID, time.Minute); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	_, second, err := f.host.BuildCopy(ctx(), d.next(), "", "copy", webservice.PurposeArtifact)
	if err != nil {
		t.Fatal(err)
	}
	if run, err := f.host.WaitForBuild(ctx(), u, first.ID, time.Minute); err != nil || run.State != webservice.RunCancelled {
		t.Fatalf("%+v %v", run, err)
	}
	if _, run, err := f.host.AgentBuild(ctx(), d.work, tests.ID); err != nil || run.Over() {
		t.Fatalf("tests make room for a build: %+v %v", run, err)
	}
	if _, run, err := f.host.StopBuild(ctx(), d.work, second.ID); err != nil || run.ID != second.ID {
		t.Fatalf("%+v %v", run, err)
	}
	run, err := f.host.WaitForBuild(ctx(), u, second.ID, time.Minute)
	if err != nil || run.State != webservice.RunCancelled {
		t.Fatalf("%+v %v", run, err)
	}
	// One that is over is what it came to.
	if _, again, err := f.host.StopBuild(ctx(), d.work, second.ID); err != nil || again.State != webservice.RunCancelled {
		t.Fatalf("%+v %v", again, err)
	}
	if entries, err := f.store.Audit(ctx(), alice, id); err != nil || entries[len(entries)-1].Action != "cancel" || entries[len(entries)-1].Detail != second.ID || entries[len(entries)-2].Action == "cancel" {
		t.Fatalf("%+v %v", entries, err)
	}
	f.set(func(p *fakePlatform) { p.holdBuild = false })
}

// B6: nothing an Agent did is put into use before the service's owner said so,
// and then it is.
func TestWhatAnAgentChangedIsPutIntoUseByTheOwner(t *testing.T) {
	f := newFixture(t, buildsHere)
	id := f.imported(alice, testedProject(), true).Unit.ID
	one := f.ready(id)
	d := f.desk("c1")
	d.checkout(id, "copy", 0)
	d.write("copy", map[string]string{"main.go": "package main // two\n", "docs/new.md": "new\n", "gen.sh": ""})
	built := d.run("copy", webservice.PurposeArtifact)
	if tested := d.run("copy", webservice.PurposeTest); tested.State != webservice.RunSucceeded {
		t.Fatalf("%+v", tested)
	}
	events := make(chan Event, 1000)
	defer f.host.Subscribe(func(e Event) { events <- e })()
	asked := leaves()
	asked.say = func(_ context.Context, card Card) Answer {
		// While the card is up the version is stored, and nothing else is done.
		v, err := f.host.View(ctx(), alice, id)
		if err != nil || v.LatestVersion != 2 || v.CurrentVersion != 1 || v.Activation != nil || v.Generation != one.Generation || v.PendingRequests != 1 || v.State != "ready" {
			t.Errorf("%+v %v", v, err)
		}
		return Answer{}
	}
	p := d.proposed("copy", " two instead of one ", asked)
	if p.Request.State != RequestPending || p.Run != nil || p.Failure != nil || p.Request.Version != 2 || p.Request.Base != 1 || p.Unit.ID != id {
		t.Fatalf("%+v", p)
	}
	cards := asked.seen()
	if len(cards) != 1 {
		t.Fatalf("%+v", cards)
	}
	card := cards[0]
	if card.Unit != id || card.Name != "演示" || card.Version != 2 || card.Current != 1 || card.Base != 1 || card.Request != p.Request.ID || card.Message != "two instead of one" || card.Session != "c1" ||
		card.Files != (Counts{Added: 1, Modified: 1, Deleted: 1}) || fmt.Sprint(card.Changes) != "[{docs/new.md added} {gen.sh deleted} {main.go modified}]" || card.Tests == nil || card.Tests.Passed != 2 || card.Tests.Failed != 0 || card.Tests.Skipped != 1 || card.Tests.State != webservice.RunSucceeded {
		t.Fatalf("%+v %+v", card, card.Tests)
	}
	if f.launchCount() != 1 || f.ready(id).Generation != one.Generation {
		t.Fatal("it was put into use without being accepted")
	}
	// The version is an Agent's, and can be looked at like any other.
	_, v, err := f.host.VersionDetail(ctx(), alice, id, 2)
	if err != nil || v.Source != SourceAgent || v.Note != "two instead of one" || v.Base != 1 || v.CreatedBy != "alice" || len(v.Changes) != 3 {
		t.Fatalf("%+v %v", v, err)
	}
	// Nobody decided then. The request stays, over a restart as well, and is
	// decided in the panel whenever its owner likes.
	f.reopen()
	requests, err := f.host.Requests(ctx(), alice, id, RequestPending)
	if err != nil || len(requests) != 1 {
		t.Fatalf("%+v %v", requests, err)
	}
	r := requests[0]
	if r.ID != p.Request.ID || r.Agent != "agent-1" || r.Session != "c1" || r.Message != "two instead of one" || r.Files != (Counts{1, 1, 1}) || fmt.Sprint(r.Changes) != "[{docs/new.md added} {gen.sh deleted} {main.go modified}]" || r.Current != 1 || r.Tests == nil || r.Tests.Passed != 2 || !r.DecidedAt.IsZero() || r.DecidedBy != "" || r.CreatedBy != "alice" || r.CreatedAt.IsZero() {
		t.Fatalf("%+v", r)
	}
	u, r, err := f.host.Decide(ctx(), alice, id, r.ID, true, "", "alice")
	if err != nil || r.State != RequestAccepted || r.BuildID == "" || r.DecidedBy != "alice" || r.DecidedAt.IsZero() || r.Automatic || u.Activation == nil || u.Activation.Version != 2 || u.Activation.By != "alice" {
		t.Fatalf("%+v %+v %v", u, r, err)
	}
	two := f.wait(id, "version 2", func(v View) bool { return v.State == "ready" && v.Activation == nil && v.CurrentVersion == 2 })
	if two.ServiceID != one.ServiceID || two.Generation != one.Generation+1 || two.PendingRequests != 0 {
		t.Fatalf("%+v", two)
	}
	// What the Agent had built is what runs: nothing is built twice.
	run, err := f.host.Build(ctx(), alice, id, r.BuildID)
	if err != nil || run.State != webservice.RunSucceeded || !run.Reused || run.Version != 2 {
		t.Fatalf("%+v %v", run, err)
	}
	if l := f.lastLaunch(); l.Record.Artifact == nil || l.Record.Artifact.Digest != built.Result.Digest {
		t.Fatalf("%+v", l.Record.Artifact)
	}
	// The order again is answered with what became of it.
	again, err := f.host.Propose(ctx(), func() Work { w := d.work; w.Operation = fmt.Sprintf("op-%d", d.n); return w }(), "", "copy", " two instead of one ", "", asked.asking())
	if err != nil || again.Request.State != RequestAccepted || again.Run == nil || again.Run.ID != r.BuildID || len(asked.seen()) != 1 {
		t.Fatalf("%+v %v", again, err)
	}
	actions := []string{}
	entries, err := f.store.Audit(ctx(), alice, id)
	for _, e := range entries {
		actions = append(actions, e.Action)
	}
	if got := strings.Join(actions, " "); err != nil || got != "create activate checkout build test version propose activate accept" {
		t.Fatalf("%s %v", got, err)
	}
	told := 0
	for len(events) > 0 {
		if e := <-events; e.Unit == id && e.Record == nil && e.Run == nil {
			told++
		}
	}
	if told == 0 {
		t.Error("nobody was told of the request")
	}
}

// On the card it is the same: accepted, the version is put into use; declined,
// it stays, with why.
func TestAProposalIsDecidedOnItsCard(t *testing.T) {
	f := newFixture(t)
	id := f.imported(alice, plainProject(), true).Unit.ID
	f.ready(id)
	d := f.desk("c1")
	d.checkout(id, "copy", 0)
	d.write("copy", map[string]string{"app.py": "print('two')\n"})
	p := d.proposed("copy", "two", declines("not like that"))
	if p.Request.State != RequestDeclined || p.Request.Reason != "not like that" || p.Run != nil || p.Request.DecidedBy != "alice" {
		t.Fatalf("%+v", p.Request)
	}
	if v := f.ready(id); v.CurrentVersion != 1 || v.Generation != 1 || v.LatestVersion != 2 || v.PendingRequests != 0 {
		t.Fatalf("%+v", v)
	}
	// The copy is that version now, declined or not: as it is there is nothing
	// to propose, and what is changed in it is a change of that.
	if o := d.mark("copy"); o.Version != 2 || o.Unit != id {
		t.Fatalf("%+v", o)
	}
	_, err := d.propose("copy", "the same once more", accepts())
	wantCode(t, err, CodeNoChanges)
	d.write("copy", map[string]string{"app.py": "print('three')\n", "more.py": "x = 1\n"})
	asked := accepts()
	p = d.proposed("copy", "three", asked)
	if p.Request.State != RequestAccepted || p.Request.Version != 3 || p.Request.Base != 2 || p.Run == nil || p.Run.ID != p.Request.BuildID {
		t.Fatalf("%+v %+v", p.Request, p.Run)
	}
	// What the card counts is against the version in use: what was declined does
	// not pass as if it had been there before.
	if card := asked.seen()[0]; card.Current != 1 || card.Base != 2 || card.Files != (Counts{Added: 1, Modified: 1}) || card.Tests != nil {
		t.Fatalf("%+v", card)
	}
	f.wait(id, "version 3", func(v View) bool { return v.State == "ready" && v.CurrentVersion == 3 && v.Activation == nil })
	if got := f.launched(1); got["app.py"] != "print('three')\n" || got["more.py"] != "x = 1\n" {
		t.Fatalf("%v", got)
	}
	if got := f.states(id); got != "3 accepted, 2 declined" {
		t.Fatal(got)
	}
	// What was decided is not decided again.
	requests, err := f.host.Requests(ctx(), alice, id, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range requests {
		for _, accept := range []bool{true, false} {
			_, _, err = f.host.Decide(ctx(), alice, id, r.ID, accept, "", "alice")
			wantCode(t, err, CodeRequestDecided)
			if details(err)["state"] != r.State {
				t.Fatalf("%v", details(err))
			}
		}
	}
	for _, state := range []string{RequestPending, RequestSuperseded} {
		if requests, err := f.host.Requests(ctx(), alice, id, state); err != nil || len(requests) != 0 {
			t.Fatalf("%s: %+v %v", state, requests, err)
		}
	}
	// A refusal is one however much is written with it.
	d.write("copy", map[string]string{"app.py": "print('four')\n"})
	p = d.proposed("copy", "four", declines(" no\x00: "+strings.Repeat("长", 3000)))
	if p.Request.State != RequestDeclined || p.Failure != nil || !strings.HasPrefix(p.Request.Reason, "no: 长") || len([]rune(p.Request.Reason)) != noteRunes {
		t.Fatalf("%+v %v", p.Request, p.Failure)
	}
	if f.launchCount() != 2 {
		t.Fatalf("%d launches", f.launchCount())
	}
}

// Where nobody would answer, nothing is stored, and the order is not used up.
func TestNothingIsStoredWhereNobodyAnswers(t *testing.T) {
	f := newFixture(t)
	id := f.imported(alice, plainProject(), true).Unit.ID
	f.ready(id)
	d := f.desk("c1")
	d.checkout(id, "copy", 0)
	d.write("copy", map[string]string{"app.py": "print('two')\n"})
	nobody := &people{nobody: webservice.Fail("CONFIRMATION_UNAVAILABLE", "nobody")}
	w := d.next()
	_, err := f.host.Propose(ctx(), w, "", "copy", "two", "", nobody.asking())
	wantCode(t, err, "CONFIRMATION_UNAVAILABLE")
	if f.numbers(id) != "[1]" || f.states(id) != "" || len(nobody.seen()) != 0 || d.mark("copy").Version != 1 {
		t.Fatalf("%s %s %+v", f.numbers(id), f.states(id), nobody.seen())
	}
	// Not even for a service whose owner lets tested versions through.
	if _, err = f.host.SetConfig(ctx(), alice, id, ConfigPatch{SwapWhenTested: ptr(true)}); err != nil {
		t.Fatal(err)
	}
	_, err = f.host.Propose(ctx(), w, "", "copy", "two", "", nobody.asking())
	wantCode(t, err, "CONFIRMATION_UNAVAILABLE")
	if f.numbers(id) != "[1]" || f.launchCount() != 1 {
		t.Fatal("something came of it")
	}
	// What is wrong with the copy is said first: whoever asks may put it right
	// before anybody is needed.
	_, err = f.host.Propose(ctx(), w, "", "nowhere", "two", "", nobody.asking())
	wantCode(t, err, "INVALID_PROJECT_ROOT")
	if p, err := f.host.Propose(ctx(), w, "", "copy", "two", "", accepts().asking()); err != nil || p.Request.State != RequestAccepted {
		t.Fatalf("%+v %v", p, err)
	}
}

// A proposal whose card cannot be shown after all is as if it had not been made.
func TestAProposalNobodyCouldBeAskedAboutIsTakenBack(t *testing.T) {
	f := newFixture(t)
	id := f.imported(alice, plainProject(), true).Unit.ID
	f.ready(id)
	before, err := f.host.Usage(ctx(), alice, id)
	if err != nil {
		t.Fatal(err)
	}
	d := f.desk("c1")
	d.checkout(id, "copy", 0)
	d.write("copy", map[string]string{"app.py": "print('two, taken back')\n"})
	refused := &people{fail: webservice.Fail("CONFIRMATION_UNAVAILABLE", "nobody")}
	w := d.next()
	_, err = f.host.Propose(ctx(), w, "", "copy", "two", "", refused.asking())
	wantCode(t, err, "CONFIRMATION_UNAVAILABLE")
	if len(refused.seen()) != 1 || f.numbers(id) != "[1]" || f.states(id) != "" || d.mark("copy").Version != 1 || f.unit(id).Last != 1 {
		t.Fatalf("%+v %s %s", refused.seen(), f.numbers(id), f.states(id))
	}
	if err = f.store.collect(ctx()); err != nil {
		t.Fatal(err)
	}
	if after, err := f.host.Usage(ctx(), alice, id); err != nil || after.Source != before.Source {
		t.Fatalf("%+v, was %+v %v", after.Source, before.Source, err)
	}
	if bytes.Contains(everything(t, filepath.Join(f.dir, "units", "objects")), []byte("taken back")) {
		t.Fatal("its content is still there")
	}
	// The name of the order is free, and so is the number.
	if p, err := f.host.Propose(ctx(), w, "", "copy", "two", "", declines("").asking()); err != nil || p.Request.Version != 2 || p.Request.State != RequestDeclined {
		t.Fatalf("%+v %v", p, err)
	}
	// A version that something was done with meanwhile stays.
	d.write("copy", map[string]string{"app.py": "print('three')\n"})
	meddled := &people{fail: webservice.Fail("CONFIRMATION_UNAVAILABLE", "nobody")}
	meddled.say = nil
	asking := meddled.asking()
	ask := asking.Ask
	asking.Ask = func(ctx context.Context, card Card) (Answer, error) {
		f.edited(id, 3, map[string]string{"app.py": "print('four')\n"})
		return ask(ctx, card)
	}
	_, err = f.host.Propose(ctx(), d.next(), "", "copy", "three", "", asking)
	wantCode(t, err, "CONFIRMATION_UNAVAILABLE")
	if f.numbers(id) != "[4 3 1]" || f.states(id) != "2 declined" || d.mark("copy").Version != 3 {
		t.Fatalf("%s %s %+v", f.numbers(id), f.states(id), d.mark("copy"))
	}
	// So does one that was decided on in a fresh workspace.
	d = f.desk("other-conversation")
	d.checkout(id, "other", 0)
	d.write("other", map[string]string{"app.py": "print('five')\n"})
	asking.Ask = func(_ context.Context, card Card) (Answer, error) {
		if _, _, err := f.host.Decide(context.Background(), alice, id, card.Request, false, "in the panel", "alice"); err != nil {
			t.Error(err)
		}
		return Answer{}, webservice.Fail("CONFIRMATION_UNAVAILABLE", "nobody")
	}
	p, err := f.host.Propose(ctx(), d.next(), "", "other", "five", "", asking)
	if err != nil || p.Request.State != RequestDeclined || p.Request.Reason != "in the panel" || f.numbers(id) != "[5 4 1]" || d.mark("other").Version != 5 {
		t.Fatalf("%+v %v %s", p, err, f.numbers(id))
	}
}

// The same order again is answered from what is stored, and nobody is asked a
// second time, whenever it comes.
func TestAProposalIsAskedAboutOnce(t *testing.T) {
	f := newFixture(t)
	id := f.imported(alice, plainProject(), true).Unit.ID
	f.ready(id)
	d := f.desk("c1")
	d.checkout(id, "copy", 0)
	d.write("copy", map[string]string{"app.py": "print('two')\n"})
	w := d.next()
	up, answer := make(chan Card, 10), make(chan Answer)
	asked := &people{say: func(_ context.Context, card Card) Answer { up <- card; return <-answer }}
	type outcome struct {
		p   Proposal
		err error
	}
	first := make(chan outcome, 1)
	go func() {
		p, err := f.host.Propose(ctx(), w, "", "copy", "two", "", asked.asking())
		first <- outcome{p, err}
	}()
	card := <-up
	// The first one's card is still up.
	again, err := f.host.Propose(ctx(), w, "", "copy", "two", "", asked.asking())
	if err != nil || again.Request.State != RequestPending || again.Request.ID != card.Request || again.Run != nil {
		t.Fatalf("%+v %v", again, err)
	}
	for name, order := range map[string]func() error{
		"another message": func() error { _, err := f.host.Propose(ctx(), w, "", "copy", "three", "", asked.asking()); return err },
		"another folder":  func() error { _, err := f.host.Propose(ctx(), w, "", "./copy", "two", "", asked.asking()); return err },
		"a service":       func() error { _, err := f.host.Propose(ctx(), w, id, "copy", "two", "", asked.asking()); return err },
		"a build":         func() error { _, _, err := f.host.BuildCopy(ctx(), w, "", "copy", webservice.PurposeTest); return err },
		"a checkout":      func() error { _, err := f.host.Checkout(ctx(), w, id, "copy", webservice.VersionRef{}); return err },
	} {
		if err := order(); code(err) != CodeIdempotencyConflict {
			t.Errorf("%s: %v", name, err)
		}
	}
	answer <- Answer{Declined: true, Reason: "later"}
	if got := <-first; got.err != nil || got.p.Request.State != RequestDeclined || got.p.Request.Reason != "later" {
		t.Fatalf("%+v", got)
	}
	for range 2 {
		if again, err = f.host.Propose(ctx(), w, "", "copy", "two", "", asked.asking()); err != nil || again.Request.State != RequestDeclined || again.Request.Reason != "later" {
			t.Fatalf("%+v %v", again, err)
		}
		f.reopen()
	}
	// Even where nobody would answer: there is nothing to ask.
	asked.nobody = errors.New("nobody")
	if again, err = f.host.Propose(ctx(), w, "", "copy", "two", "", asked.asking()); err != nil || again.Request.State != RequestDeclined {
		t.Fatalf("%+v %v", again, err)
	}
	if len(asked.seen()) != 1 || f.numbers(id) != "[2 1]" {
		t.Fatalf("%+v %s", asked.seen(), f.numbers(id))
	}
}

// However many times it is made at once.
func TestTheSameProposalAtTheSameTime(t *testing.T) {
	f := newFixture(t)
	id := f.imported(alice, plainProject(), true).Unit.ID
	f.ready(id)
	d := f.desk("c1")
	d.checkout(id, "copy", 0)
	d.write("copy", map[string]string{"app.py": "print('two')\n"})
	w, asked := d.next(), accepts()
	var wg sync.WaitGroup
	for range 12 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			p, err := f.host.Propose(ctx(), w, "", "copy", "two", "", asked.asking())
			if err != nil || p.Request.Version != 2 || p.Request.State != RequestPending && p.Request.State != RequestAccepted {
				t.Errorf("%+v %v", p.Request, err)
			}
		}()
	}
	wg.Wait()
	if len(asked.seen()) != 1 || f.numbers(id) != "[2 1]" || f.states(id) != "2 accepted" {
		t.Fatalf("%d cards, %s, %s", len(asked.seen()), f.numbers(id), f.states(id))
	}
	f.wait(id, "version 2", func(v View) bool { return v.State == "ready" && v.CurrentVersion == 2 })
	if f.launchCount() != 2 {
		t.Fatalf("%d launches", f.launchCount())
	}
	// Two orders at once: one of them is based on what is not the newest.
	other := f.desk("c2")
	other.checkout(id, "copy", 0)
	results := make(chan error, 2)
	for i, one := range []*desk{d, other} {
		one.write("copy", map[string]string{"app.py": fmt.Sprintf("print('by %d')\n", i)})
		work := one.next()
		go func() {
			_, err := f.host.Propose(ctx(), work, "", "copy", "at once", "", declines("").asking())
			results <- err
		}()
	}
	codes := []string{code(<-results), code(<-results)}
	slices.Sort(codes)
	if !slices.Equal(codes, []string{"", CodeVersionStale}) || f.numbers(id) != "[3 2 1]" {
		t.Fatalf("%v %s", codes, f.numbers(id))
	}
}

// Decided in the panel, the card goes away, and the conversation is told what
// the panel decided. One that was decided on the card is not decided again.
func TestThePanelDecidesFirst(t *testing.T) {
	for _, accept := range []bool{true, false} {
		t.Run(fmt.Sprint("accepted ", accept), func(t *testing.T) {
			f := newFixture(t)
			id := f.imported(alice, plainProject(), true).Unit.ID
			f.ready(id)
			d := f.desk("c1")
			d.checkout(id, "copy", 0)
			d.write("copy", map[string]string{"app.py": "print('two')\n"})
			asked := &people{say: func(ctx context.Context, card Card) Answer {
				if _, _, err := f.host.Decide(context.Background(), alice, id, card.Request, accept, "wait for Monday", "alice in the panel"); err != nil {
					t.Error(err)
				}
				select {
				case <-ctx.Done():
				case <-time.After(10 * time.Second):
					t.Error("the card is still up")
				}
				return Answer{}
			}}
			p := d.proposed("copy", "two", asked)
			state, reason := RequestAccepted, ""
			if !accept {
				state, reason = RequestDeclined, "wait for Monday"
			}
			if p.Request.State != state || p.Request.Reason != reason || p.Request.DecidedBy != "alice in the panel" || (p.Run != nil) != accept {
				t.Fatalf("%+v", p.Request)
			}
			// An answer that came at the same moment is too late.
			d.write("copy", map[string]string{"app.py": "print('three')\n"})
			late := &people{say: func(_ context.Context, card Card) Answer {
				if _, _, err := f.host.Decide(context.Background(), alice, id, card.Request, accept, "", "alice in the panel"); err != nil {
					t.Error(err)
				}
				return Answer{Accepted: !accept, Declined: accept, Reason: "late"}
			}}
			p = d.proposed("copy", "three", late)
			if p.Request.State != state || p.Request.Reason != "" || p.Failure != nil {
				t.Fatalf("%+v", p)
			}
			want := 1
			if accept {
				want = 3
			}
			if v := f.ready(id); v.CurrentVersion != want {
				t.Fatalf("%+v", v)
			}
		})
	}
}

// Everybody who decides at once: one of them does.
func TestOnlyOneDecides(t *testing.T) {
	f := newFixture(t)
	id := f.imported(alice, plainProject(), true).Unit.ID
	f.ready(id)
	d := f.desk("c1")
	d.checkout(id, "copy", 0)
	for round := range 5 {
		d.write("copy", map[string]string{"app.py": fmt.Sprintf("print('round %d')\n", round)})
		r := d.proposed("copy", "a round", &people{}).Request
		var wg sync.WaitGroup
		var mu sync.Mutex
		won := []string{}
		for i := range 8 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, got, err := f.host.Decide(ctx(), alice, id, r.ID, i%2 == 0, "", fmt.Sprint(i))
				if err == nil {
					mu.Lock()
					won = append(won, got.State)
					mu.Unlock()
				} else if code(err) != CodeRequestDecided {
					t.Error(err)
				}
			}()
		}
		wg.Wait()
		now, err := f.store.request(ctx(), id, r.ID)
		if err != nil || len(won) != 1 || now.State != won[0] {
			t.Fatalf("%v %+v %v", won, now, err)
		}
		v := f.ready(id)
		if accepted := now.State == RequestAccepted; accepted != (v.CurrentVersion == r.Version) {
			t.Fatalf("%s, and version %d is in use", now.State, v.CurrentVersion)
		}
	}
}

// Nobody has decided when the run was stopped while the card was up.
func TestAProposalNobodyDecidedIsDecidedLater(t *testing.T) {
	f := newFixture(t)
	id := f.imported(alice, plainProject(), true).Unit.ID
	f.ready(id)
	d := f.desk("c1")
	d.checkout(id, "copy", 0)
	d.write("copy", map[string]string{"app.py": "print('two')\n"})
	stopped, stop := context.WithCancel(ctx())
	asked := leaves()
	asking := asked.asking()
	ask := asking.Ask
	asking.Ask = func(ctx context.Context, card Card) (Answer, error) { stop(); return ask(ctx, card) }
	p, err := f.host.Propose(stopped, d.next(), "", "copy", "two", "", asking)
	if err != nil || p.Request.State != RequestPending || len(asked.seen()) != 1 {
		t.Fatalf("%+v %v", p, err)
	}
	if v := f.ready(id); v.CurrentVersion != 1 || v.PendingRequests != 1 {
		t.Fatalf("%+v", v)
	}
	// The conversation, its workspace and its copy may all be gone by then.
	if err = os.RemoveAll(d.work.Workspace); err != nil {
		t.Fatal(err)
	}
	if _, r, err := f.host.Decide(ctx(), alice, id, p.Request.ID, true, "", "alice"); err != nil || r.State != RequestAccepted {
		t.Fatalf("%+v %v", r, err)
	}
	f.wait(id, "version 2", func(v View) bool { return v.State == "ready" && v.CurrentVersion == 2 })
	if got := f.launched(1); got["app.py"] != "print('two')\n" {
		t.Fatalf("%v", got)
	}
	// A request is its owner's to decide, and there only once.
	_, _, err = f.host.Decide(ctx(), bob, id, p.Request.ID, true, "", "bob")
	wantCode(t, err, CodeNotFound)
	_, err = f.host.Requests(ctx(), bob, id, "")
	wantCode(t, err, CodeNotFound)
	_, _, err = f.host.Decide(ctx(), alice, id, "wr_nothing", true, "", "alice")
	wantCode(t, err, CodeNotFound)
	other := f.imported(alice, plainProject(), false).Unit.ID
	_, _, err = f.host.Decide(ctx(), alice, other, p.Request.ID, true, "", "alice")
	wantCode(t, err, CodeNotFound)
}

// B7: what did not pass can be seen with the request, for exactly the source
// that is proposed.
func TestTestsAreAttachedToWhatTheyTested(t *testing.T) {
	f := newFixture(t, buildsHere)
	id := f.imported(alice, testedProject(), true).Unit.ID
	f.ready(id)
	d := f.desk("c1")
	d.checkout(id, "copy", 0)
	d.write("copy", map[string]string{"main.go": "package main // fails its test\n"})
	if run := d.run("copy", webservice.PurposeTest); run.State != webservice.RunFailed || run.Tests == nil || run.Tests.Failed != 1 {
		t.Fatalf("%+v", run)
	}
	asked := declines("the test first")
	p := d.proposed("copy", "a test does not pass", asked)
	failing := []FailedTest{{Suite: "demo.AppTest", Name: "answers", Message: "expected 200, got 500"}}
	for what, got := range map[string]*Tests{"the card": asked.seen()[0].Tests, "the request": p.Request.Tests} {
		if got == nil || got.State != webservice.RunFailed || got.Passed != 1 || got.Failed != 1 || got.Skipped != 1 || got.BuildID == "" || !reflect.DeepEqual(got.Failures, failing) || got.Omitted != 0 || got.Pass() {
			t.Errorf("%s: %+v", what, got)
		}
	}
	// They stay with the request when the run is forgotten.
	f.reopen()
	if requests, err := f.host.Requests(ctx(), alice, id, ""); err != nil || len(requests) != 1 || !reflect.DeepEqual(requests[0].Tests, p.Request.Tests) {
		t.Fatalf("%+v %v", requests, err)
	}
	// Changed since it was tested, it is not tested.
	d.write("copy", map[string]string{"main.go": "package main // two\n"})
	if run := d.run("copy", webservice.PurposeTest); run.State != webservice.RunSucceeded {
		t.Fatalf("%+v", run)
	}
	d.write("copy", map[string]string{"main.go": "package main // three\n"})
	if p = d.proposed("copy", "changed since", declines("")); p.Request.Tests != nil {
		t.Fatalf("%+v", p.Request.Tests)
	}
	// As it was again, it is. The newest tests count.
	d.write("copy", map[string]string{"main.go": "package main // two\n"})
	if p = d.proposed("copy", "as it was", declines("")); p.Request.Tests == nil || !p.Request.Tests.Pass() || p.Request.Tests.Passed != 2 {
		t.Fatalf("%+v", p.Request.Tests)
	}
	// Tests that were cancelled, or that came to no test, say nothing.
	d.write("copy", map[string]string{"main.go": "package main // four\n"})
	d.run("copy", webservice.PurposeTest)
	f.set(func(p *fakePlatform) { p.holdBuild = true })
	u, run, err := f.host.BuildCopy(ctx(), d.next(), "", "copy", webservice.PurposeTest)
	if err == nil {
		_, _, err = f.host.StopBuild(ctx(), d.work, run.ID)
	}
	if err == nil {
		run, err = f.host.WaitForBuild(ctx(), u, run.ID, time.Minute)
	}
	f.set(func(p *fakePlatform) { p.holdBuild = false })
	if err != nil || run.State != webservice.RunCancelled {
		t.Fatalf("%+v %v", run, err)
	}
	if p = d.proposed("copy", "four", declines("")); p.Request.Tests == nil || !p.Request.Tests.Pass() {
		t.Fatalf("%+v", p.Request.Tests)
	}
	// Nor does a build that had none.
	d.write("copy", map[string]string{"main.go": "package main // five\n"})
	d.run("copy", webservice.PurposeArtifact)
	if p = d.proposed("copy", "five", declines("")); p.Request.Tests != nil {
		t.Fatalf("%+v", p.Request.Tests)
	}
	// Tests that did not compile were tests that did not pass.
	d.write("copy", map[string]string{"main.go": "package main // does not compile\n"})
	d.run("copy", webservice.PurposeTest)
	if p = d.proposed("copy", "six", declines("")); p.Request.Tests == nil || p.Request.Tests.State != webservice.RunFailed || p.Request.Tests.Pass() {
		t.Fatalf("%+v", p.Request.Tests)
	}
}

func TestWhichTestsAreOfASource(t *testing.T) {
	run := func(id, state, source string, steps ...string) Build {
		b := Build{BuildRun: webservice.BuildRun{ID: id, State: state, Source: &webservice.SourceReceipt{Digest: source}}}
		for _, step := range steps {
			kind, is, _ := strings.Cut(step, " ")
			b.Steps = append(b.Steps, webservice.BuildRunStep{Kind: kind, State: is})
		}
		return b
	}
	const ok, failed, skipped, cancelled, running = webservice.StepSucceeded, webservice.StepFailed, webservice.StepSkipped, webservice.StepCancelled, "running"
	test, build := webservice.StepTest+" ", webservice.StepBuild+" "
	good := run("good", webservice.RunSucceeded, "a", test+ok)
	for name, tc := range map[string]struct {
		builds []Build
		want   string
	}{
		"none":                         {nil, ""},
		"the newest":                   {[]Build{run("newer", webservice.RunFailed, "a", test+ok, test+failed), good}, "newer"},
		"another source":               {[]Build{run("other", webservice.RunSucceeded, "b", test+ok)}, ""},
		"not over":                     {[]Build{run("now", webservice.RunTesting, "a", test+ok, test+running), good}, "good"},
		"cancelled on the way":         {[]Build{run("cut", webservice.RunCancelled, "a", test+ok, test+cancelled), good}, "good"},
		"not built":                    {[]Build{run("broken", webservice.RunFailed, "a", build+failed, test+skipped), good}, "good"},
		"no tests in it":               {[]Build{run("built", webservice.RunSucceeded, "a", build+ok), good}, "good"},
		"built and tested":             {[]Build{run("both", webservice.RunSucceeded, "a", build+ok, test+ok), good}, "both"},
		"the source was not even sent": {[]Build{{BuildRun: webservice.BuildRun{ID: "x", State: webservice.RunFailed, Steps: []webservice.BuildRunStep{{Kind: webservice.StepTest, State: failed}}}}, good}, "good"},
		"too long":                     {[]Build{run("slow", webservice.RunTimedOut, "a", test+failed), good}, "slow"},
	} {
		got := ""
		if tests := newestTests(tc.builds, "a"); tests != nil {
			got = tests.BuildID
		}
		if got != tc.want {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
}

func TestARequestListsSoManyFailures(t *testing.T) {
	run := webservice.BuildRun{ID: "bld_x", State: webservice.RunFailed, Tests: &webservice.TestSummary{Failed: 40, FailuresOmitted: 10}}
	for i := range 30 {
		run.Tests.Failures = append(run.Tests.Failures, webservice.TestFailure{Name: fmt.Sprint(i), Detail: "long"})
	}
	if got := testsOf(run); len(got.Failures) != requestFailures || got.Omitted != 30 || got.Failed != 40 || got.Failures[9].Name != "9" {
		t.Fatalf("%+v", got)
	}
	if testsOf(webservice.BuildRun{State: webservice.RunSucceeded}).Pass() || testsOf(webservice.BuildRun{State: webservice.RunSucceeded, Tests: &webservice.TestSummary{Skipped: 3}}).Pass() {
		t.Error("no test that ran counts as all tests passed")
	}
	if !testsOf(webservice.BuildRun{State: webservice.RunSucceeded, Tests: &webservice.TestSummary{Passed: 1}}).Pass() || (*Tests)(nil).Pass() {
		t.Error("what passes")
	}
}

// B8: of two that began with the same version, the second is told what the
// first changed, and nothing is stored for it.
func TestAnotherChangeInBetweenIsRefused(t *testing.T) {
	f := newFixture(t)
	id := f.imported(alice, plainProject(), true).Unit.ID
	f.ready(id)
	first, second := f.desk("c1"), f.desk("c2")
	first.checkout(id, "copy", 0)
	second.checkout(id, "copy", 0)
	first.write("copy", map[string]string{"app.py": "print('first')\n", "lib/util.py": "", "new.py": "x = 1\n"})
	second.write("copy", map[string]string{"app.py": "print('second')\n"})
	if p := first.proposed("copy", "the first", accepts()); p.Request.State != RequestAccepted {
		t.Fatalf("%+v", p)
	}
	f.wait(id, "version 2", func(v View) bool { return v.State == "ready" && v.CurrentVersion == 2 })
	asked := accepts()
	w := second.next()
	_, err := f.host.Propose(ctx(), w, "", "copy", "the second", "", asked.asking())
	wantCode(t, err, CodeVersionStale)
	if got := details(err); got["based_on"] != 1 || got["latest"] != 2 || !slices.Equal(got["changed"].([]string), []string{"app.py", "lib/util.py", "new.py"}) || got["base"] != nil {
		t.Fatalf("%v", got)
	}
	if len(asked.seen()) != 0 || asked.asked != 0 || f.numbers(id) != "[2 1]" || second.mark("copy").Version != 1 || second.files("copy")["app.py"] != "print('second')\n" {
		t.Fatalf("%+v %s", asked.seen(), f.numbers(id))
	}
	// Whether the one before was put into use or not, and whoever made it.
	f.edited(id, 2, map[string]string{"app.py": "print('in the panel')\n"})
	_, err = first.propose("copy", "once more", asked)
	wantCode(t, err, CodeVersionStale)
	if got := details(err); got["based_on"] != 2 || got["latest"] != 3 || !slices.Equal(got["changed"].([]string), []string{"app.py"}) {
		t.Fatalf("%v", got)
	}
	// So many files are named, of however many there are.
	many := map[string]string{}
	for i := range conflictFiles + 3 {
		many[fmt.Sprintf("many/%02d.txt", i)] = "x"
	}
	f.edited(id, 3, many)
	_, err = second.propose("copy", "once more", asked)
	wantCode(t, err, CodeVersionStale)
	if got := details(err); got["latest"] != 4 || len(got["changed"].([]string)) != conflictFiles || got["omitted"] != 6 {
		t.Fatalf("%v", got)
	}
	for name := range many {
		many[name] = ""
	}
	f.edited(id, 4, many)
	// A different workspace can start from the newest without destroying the stale copy.
	second = f.desk("fresh-copy")
	out := second.checkout(id, "again", 0)
	if out.Version != 5 {
		t.Fatalf("%+v", out)
	}
	second.write("again", map[string]string{"app.py": "print('second, after all')\n"})
	if p := second.proposed("again", "the second", asked); p.Request.Version != 6 || p.Request.State != RequestAccepted {
		t.Fatalf("%+v", p)
	}
	f.wait(id, "version 6", func(v View) bool { return v.State == "ready" && v.CurrentVersion == 6 })
	// One that is based on a version which keeps only its record now is told
	// so as well: 2 was the one before 6, and is not once 7 is in use. What was
	// changed since is still named, from the copy's own list of the files of 2.
	f.edited(id, 6, map[string]string{"app.py": "print(7)\n"})
	if _, err = f.host.Activate(ctx(), alice, id, 7, "alice"); err != nil {
		t.Fatal(err)
	}
	f.wait(id, "version 7", func(v View) bool { return v.State == "ready" && v.CurrentVersion == 7 && v.Activation == nil })
	if got := f.numbers(id); got != "[7 6]" {
		t.Fatal(got)
	}
	_, err = first.propose("copy", "much later", asked)
	wantCode(t, err, CodeVersionStale)
	if got := details(err); got["based_on"] != 2 || got["latest"] != 7 || !slices.Equal(got["changed"].([]string), []string{"app.py"}) || got["based_on_kept"] != nil || strings.Contains(err.Error(), "cannot be told") {
		t.Fatalf("%v: %v", got, err)
	}
}

// The conversations of one Agent have one workspace, and may work in the same
// folder. Which version each of them began with counts for each of them.
func TestConversationsInOneFolder(t *testing.T) {
	f := newFixture(t)
	id := f.imported(alice, plainProject(), true).Unit.ID
	f.ready(id)
	first, second := f.desk("c1"), f.desk("c2")
	second.work.Workspace = first.work.Workspace
	first.checkout(id, "copy", 0)
	second.checkout(id, "./copy", 0) // there it is, and nothing was changed
	first.write("copy", map[string]string{"app.py": "print('first')\n"})
	if p := first.proposed("copy", "the first", accepts()); p.Request.State != RequestAccepted {
		t.Fatalf("%+v", p)
	}
	f.wait(id, "version 2", func(v View) bool { return v.State == "ready" && v.CurrentVersion == 2 && v.Activation == nil })
	second.write("copy", map[string]string{"lib/util.py": "VALUE = 2\n"})
	asked := accepts()
	_, err := second.propose("copy", "the second", asked)
	wantCode(t, err, CodeVersionStale)
	if got := details(err); got["based_on"] != 1 || got["latest"] != 2 || !slices.Equal(got["changed"].([]string), []string{"app.py"}) || len(asked.seen()) != 0 {
		t.Fatalf("%v", got)
	}
	// Also after a restart. A build of it is none of this.
	f.reopen()
	_, err = second.propose("copy", "the second", asked)
	wantCode(t, err, CodeVersionStale)
	// One that goes on with its own, or that comes new to the folder, is not
	// held up.
	first.write("copy", map[string]string{"more.py": "x = 1\n"})
	if p := first.proposed("copy", "more", declines("")); p.Request.Version != 3 {
		t.Fatalf("%+v", p)
	}
	third := f.desk("c3")
	third.work.Workspace = first.work.Workspace
	third.write("copy", map[string]string{"more.py": "x = 2\n"})
	if p := third.proposed("copy", "again more", declines("")); p.Request.Version != 4 || p.Request.Base != 3 {
		t.Fatalf("%+v", p)
	}
	// The second starts over, and then it has the newest.
	if out := second.checkout(id, "copy", 0); out.Version != 4 {
		t.Fatalf("%+v", out)
	}
	second.write("copy", map[string]string{"lib/util.py": "VALUE = 3\n"})
	if p := second.proposed("copy", "the second", declines("")); p.Request.Version != 5 {
		t.Fatalf("%+v", p)
	}
	// An explicit request for history or a second writable folder cannot
	// replace the shared copy. A separate workspace may start from history.
	_, err = f.host.Checkout(ctx(), third.next(), id, "copy", webservice.VersionRef{Number: 2})
	wantCode(t, err, CodeCheckoutConflict)
	_, err = f.host.Checkout(ctx(), second.next(), id, "oldest", webservice.VersionRef{Number: 1})
	wantCode(t, err, CodeCheckoutConflict)
	if second.mark("copy").Version != 5 {
		t.Fatal("shared base was replaced")
	}
	historical := f.desk("historical")
	historical.checkout(id, "old", 2)
	historical.write("old", map[string]string{"lib/util.py": "VALUE = 4\n"})
	_, err = historical.propose("old", "of the older", asked)
	wantCode(t, err, CodeVersionStale)
	if got := details(err); got["based_on"] != 2 || got["latest"] != 5 {
		t.Fatalf("%v", got)
	}
	second.write("copy", map[string]string{"lib/util.py": "VALUE = 5\n"})
	if p := second.proposed("copy", "of the newest", declines("")); p.Request.Version != 6 || p.Request.Base != 5 {
		t.Fatalf("%+v", p)
	}
}

// B9: going back is quick, and nothing is lost by it.
func TestGoingBackFromWhatAnAgentMade(t *testing.T) {
	f := newFixture(t, buildsHere)
	id := f.imported(alice, testedProject(), true).Unit.ID
	one := f.ready(id)
	first := f.lastLaunch().Record.Artifact.Digest
	d := f.desk("c1")
	d.checkout(id, "copy", 0)
	d.write("copy", map[string]string{"main.go": "package main // two\n"})
	d.proposed("copy", "two", accepts())
	f.wait(id, "version 2", func(v View) bool { return v.State == "ready" && v.CurrentVersion == 2 && v.Activation == nil })
	builds := f.buildCount()
	began := time.Now()
	if _, err := f.host.Activate(ctx(), alice, id, 1, "alice"); err != nil {
		t.Fatal(err)
	}
	back := f.wait(id, "version 1", func(v View) bool { return v.State == "ready" && v.CurrentVersion == 1 && v.Activation == nil })
	if took := time.Since(began); took > 30*time.Second {
		t.Fatalf("it took %s", took)
	}
	// The same service, with the same address and data, from what was built
	// the first time.
	if back.ServiceID != one.ServiceID || f.buildCount() != builds || f.lastLaunch().Record.Artifact.Digest != first {
		t.Fatalf("%+v, %d builds", back, f.buildCount())
	}
	f.platform.mu.Lock()
	deleted := slices.Clone(f.platform.deleted)
	f.platform.mu.Unlock()
	if len(deleted) != 0 {
		t.Fatalf("data was deleted: %v", deleted)
	}
	if got := f.states(id); got != "2 accepted" {
		t.Fatal(got)
	}
}

// A service whose owner decided so beforehand is not asked about when tests of
// exactly that source all passed, and otherwise it is.
func TestTestedVersionsArePutIntoUseByThemselves(t *testing.T) {
	f := newFixture(t, buildsHere)
	id := f.imported(alice, testedProject(), true).Unit.ID
	f.ready(id)
	if c, err := f.host.Config(ctx(), alice, id); err != nil || c.SwapWhenTested {
		t.Fatalf("it is on from the start: %+v %v", c, err)
	}
	d := f.desk("c1")
	d.checkout(id, "copy", 0)
	propose := func(content string, test bool) (Proposal, int) {
		t.Helper()
		d.write("copy", map[string]string{"main.go": content})
		if test {
			d.run("copy", webservice.PurposeTest)
		}
		asked := declines("asked")
		return d.proposed("copy", "a change", asked), len(asked.seen())
	}
	if p, cards := propose("package main // two\n", true); cards != 1 || p.Request.State != RequestDeclined {
		t.Fatalf("%d cards, %+v", cards, p.Request)
	}
	if _, err := f.host.SetConfig(ctx(), alice, id, ConfigPatch{SwapWhenTested: ptr(true), By: "alice"}); err != nil {
		t.Fatal(err)
	}
	if c, err := f.host.Config(ctx(), alice, id); err != nil || !c.SwapWhenTested {
		t.Fatalf("%+v %v", c, err)
	}
	if v := f.ready(id); v.Generation != 1 {
		t.Fatalf("setting it restarted the service: %+v", v)
	}
	for name, content := range map[string]string{"not tested": "package main // three\n", "fails": "package main // fails its test, four\n"} {
		if p, cards := propose(content, name == "fails"); cards != 1 || p.Request.State != RequestDeclined || p.Request.Automatic {
			t.Fatalf("%s: %d cards, %+v", name, cards, p.Request)
		}
	}
	p, cards := propose("package main // five\n", true)
	if cards != 0 || p.Request.State != RequestAccepted || !p.Request.Automatic || p.Request.DecidedBy != "alice" || p.Run == nil {
		t.Fatalf("%d cards, %+v", cards, p.Request)
	}
	f.wait(id, "version 5", func(v View) bool { return v.State == "ready" && v.CurrentVersion == 5 && v.Activation == nil })
	if requests, err := f.host.Requests(ctx(), alice, id, RequestAccepted); err != nil || len(requests) != 1 || !requests[0].Automatic {
		t.Fatalf("%+v %v", requests, err)
	}
	// Nobody who could be asked, and it is not done for all that.
	d.write("copy", map[string]string{"main.go": "package main // six\n"})
	d.run("copy", webservice.PurposeTest)
	_, err := d.propose("copy", "six", &people{nobody: webservice.Fail("CONFIRMATION_UNAVAILABLE", "nobody")})
	wantCode(t, err, "CONFIRMATION_UNAVAILABLE")
	if _, err = f.host.SetConfig(ctx(), alice, id, ConfigPatch{SwapWhenTested: ptr(false)}); err != nil {
		t.Fatal(err)
	}
	if p, cards = propose("package main // seven\n", true); cards != 1 || p.Request.State != RequestDeclined {
		t.Fatalf("%d cards, %+v", cards, p.Request)
	}
}

// What a service needs and how it is tested is not for an Agent to decide: with
// another manifest the owner is asked, whatever passed.
func TestAnotherManifestIsAskedAbout(t *testing.T) {
	f := newFixture(t, buildsHere)
	id := f.imported(alice, testedProject(), true).Unit.ID
	f.ready(id)
	if _, err := f.host.SetConfig(ctx(), alice, id, ConfigPatch{SwapWhenTested: ptr(true), By: "alice"}); err != nil {
		t.Fatal(err)
	}
	d := f.desk("c1")
	d.checkout(id, "copy", 0)
	manifest := testedProject()[ManifestFile]
	for name, other := range map[string]string{
		"more memory":   strings.Replace(manifest, `"health":"/health"`, `"health":"/health","resources":{"memory_mib":4096}`, 1),
		"another test":  strings.Replace(manifest, `["go","test","./..."]`, `["go","test","./nothing"]`, 1),
		"another start": strings.Replace(manifest, `["{{ARTIFACT}}"]`, `["{{ARTIFACT}}","-x"]`, 1),
	} {
		d.write("copy", map[string]string{ManifestFile: other, "main.go": "package main // " + name + "\n"})
		if run := d.run("copy", webservice.PurposeTest); run.State != webservice.RunSucceeded {
			t.Fatalf("%s: %+v", name, run)
		}
		asked := declines("no")
		if p := d.proposed("copy", name, asked); len(asked.seen()) != 1 || p.Request.State != RequestDeclined || !p.Request.Tests.Pass() {
			t.Errorf("%s: %d cards, %+v", name, len(asked.seen()), p.Request)
		}
	}
	// Tests that had more to go by than what is stored are not those of it.
	d.write("copy", map[string]string{ManifestFile: manifest, "target/stub.go": "package stub\n", "main.go": "package main // with a stub\n"})
	d.run("copy", webservice.PurposeTest)
	if asked := declines("no"); d.proposed("copy", "with a stub", asked).Request.State != RequestDeclined || len(asked.seen()) != 1 || !asked.seen()[0].Tests.Pass() {
		t.Errorf("%d cards", len(asked.seen()))
	}
	if err := os.RemoveAll(d.path("copy/target")); err != nil {
		t.Fatal(err)
	}
	// Nor is it let through with the next change, after it was declined.
	d.write("copy", map[string]string{ManifestFile: strings.Replace(manifest, `"health":"/health"`, `"health":"/other"`, 1), "main.go": "package main // before\n"})
	d.proposed("copy", "another health path", declines("no"))
	d.write("copy", map[string]string{"main.go": "package main // only this\n"})
	d.run("copy", webservice.PurposeTest)
	asked := declines("no")
	if p := d.proposed("copy", "only this", asked); len(asked.seen()) != 1 || p.Request.Files != (Counts{Modified: 2}) {
		t.Errorf("%d cards, %+v", len(asked.seen()), p.Request)
	}
	// With the one in use it is.
	d.write("copy", map[string]string{ManifestFile: manifest})
	d.run("copy", webservice.PurposeTest)
	asked = declines("no")
	if p := d.proposed("copy", "as it was", asked); len(asked.seen()) != 0 || !p.Request.Automatic {
		t.Errorf("%d cards, %+v", len(asked.seen()), p.Request)
	}
	f.wait(id, "the last one", func(v View) bool { return v.State == "ready" && v.CurrentVersion == 8 })
}

// What a request changes is against the version in use, also when that is
// another one by the time it is read.
func TestWhatARequestChanges(t *testing.T) {
	f := newFixture(t)
	id := f.imported(alice, plainProject(), true).Unit.ID
	f.ready(id)
	f.edited(id, 1, map[string]string{"app.py": "print('two')\n", "b.py": "b\n"})
	d := f.desk("c1")
	d.checkout(id, "copy", 0)
	d.write("copy", map[string]string{"c.py": "c\n"})
	p := d.proposed("copy", "three", &people{})
	if r := p.Request; r.Base != 2 || r.Current != 1 || r.Files != (Counts{Added: 2, Modified: 1}) || fmt.Sprint(r.Changes) != "[{app.py modified} {b.py added} {c.py added}]" {
		t.Fatalf("%+v", r)
	}
	if _, v, err := f.host.VersionDetail(ctx(), alice, id, 3); err != nil || v.Added != 1 || v.Modified != 0 {
		t.Fatalf("%+v %v", v, err)
	}
	if _, err := f.host.Activate(ctx(), alice, id, 2, "alice"); err != nil {
		t.Fatal(err)
	}
	f.wait(id, "version 2", func(v View) bool { return v.State == "ready" && v.CurrentVersion == 2 && v.Activation == nil })
	requests, err := f.host.Requests(ctx(), alice, id, RequestPending)
	if err != nil || len(requests) != 1 || requests[0].Current != 2 || requests[0].Files != (Counts{Added: 1}) || fmt.Sprint(requests[0].Changes) != "[{c.py added}]" {
		t.Fatalf("%+v %v", requests, err)
	}
	// So many are listed, of however many there are.
	many := map[string]string{}
	for i := range requestChanges + 5 {
		many[fmt.Sprintf("many/%03d.txt", i)] = "x"
	}
	other := f.desk("c2")
	other.checkout(id, "copy", 0)
	other.write("copy", many)
	asked := &people{}
	if r := other.proposed("copy", "many", asked).Request; len(r.Changes) != requestChanges || r.Files.Added != requestChanges+6 || len(asked.seen()[0].Changes) != cardChanges {
		t.Fatalf("%d %+v", len(r.Changes), r.Files)
	}
	// Decided, it is what was decided on.
	if _, r, err := f.host.Decide(ctx(), alice, id, p.Request.ID, false, "", "alice"); err != nil || r.Current != 1 || r.Files != (Counts{Added: 2, Modified: 1}) {
		t.Fatalf("%+v %v", r, err)
	}
}

// Only so many versions wait for their owner.
func TestSoManyRequestsWait(t *testing.T) {
	f := newFixture(t)
	id := f.imported(alice, plainProject(), true).Unit.ID
	f.ready(id)
	var last *desk
	for i := range requestsPending {
		last = f.desk(fmt.Sprintf("c%d", i))
		last.checkout(id, "copy", 0)
		last.write("copy", map[string]string{"app.py": fmt.Sprintf("print(%d)\n", i)})
		if p := last.proposed("copy", "one more", &people{}); p.Request.State != RequestPending {
			t.Fatalf("%+v", p)
		}
	}
	one := f.desk("one-too-many")
	one.checkout(id, "copy", 0)
	one.write("copy", map[string]string{"app.py": "print('too many')\n"})
	asked := &people{}
	_, err := one.propose("copy", "too many", asked)
	wantCode(t, err, CodeQuotaExceeded)
	if got := details(err); got["scope"] != "requests" || got["limit"] != requestsPending || len(asked.seen()) != 0 || f.unit(id).Last != requestsPending+1 || one.mark("copy").Version != requestsPending+1 {
		t.Fatalf("%v %+v", got, f.unit(id))
	}
	// The same conversation's next one takes the place of its last.
	last.write("copy", map[string]string{"app.py": "print('instead')\n"})
	if p := last.proposed("copy", "instead", &people{}); p.Request.State != RequestPending {
		t.Fatalf("%+v", p)
	}
}

// A version that was accepted and cannot be started all the same: the request
// waits on, and nothing is said to have been done.
func TestAnAcceptedVersionThatCannotBeStarted(t *testing.T) {
	f := newFixture(t)
	id := f.imported(alice, plainProject(), true).Unit.ID
	f.ready(id)
	d := f.desk("c1")
	d.checkout(id, "copy", 0)
	d.write("copy", map[string]string{"app.py": "print('two')\n"})
	p := d.proposed("copy", "two", &people{say: func(context.Context, Card) Answer {
		_ = f.manager.Close() // the platform is gone when the owner says yes
		return Answer{Accepted: true}
	}})
	if p.Request.State != RequestPending || p.Failure == nil || codeOf(p.Failure) != "FEATURE_DISABLED" || p.Run != nil {
		t.Fatalf("%+v %v", p.Request, p.Failure)
	}
	_, _, err := f.host.Decide(ctx(), alice, id, p.Request.ID, true, "", "alice")
	wantCode(t, err, "FEATURE_DISABLED")
	if f.states(id) != "2 pending" || f.unit(id).Current != 1 || f.launchCount() != 1 {
		t.Fatal(f.states(id))
	}
	// Once it is there again, it is accepted as it is.
	f.reopen()
	if v := f.ready(id); v.CurrentVersion != 1 || v.PendingRequests != 1 {
		t.Fatalf("%+v", v)
	}
	if _, r, err := f.host.Decide(ctx(), alice, id, p.Request.ID, true, "", "alice"); err != nil || r.State != RequestAccepted {
		t.Fatalf("%+v %v", r, err)
	}
	f.wait(id, "version 2", func(v View) bool { return v.State == "ready" && v.CurrentVersion == 2 })
}

// What this platform would not build or run is said at once: when a package is
// looked at, when a version of it is to be started, and to the Agent that has a
// copy of it.
func TestCommandsTheBuildEnvironmentDoesNotRun(t *testing.T) {
	f := newFixture(t, buildsHere, func(f *fixture) { f.platform.profiles[2].BuildCommands = []string{"go", "gofmt"} })
	manifest := testedProject()[ManifestFile]
	with := func(build, test string) map[string]string {
		changed := strings.Replace(strings.Replace(manifest, `["go","build","-o","app","."]`, build, 1), `["go","test","./..."]`, test, 1)
		return merged(testedProject(), map[string]string{ManifestFile: changed})
	}
	const build, test = `["go","build","-o","app","."]`, `["go","test","./..."]`
	imp := f.check(alice, zipped(t, with(`["mvn","package"]`, test)))
	why := f.host.Runnable(imp.Manifest)
	if why == nil || why.Code != CodeProfileUnavailable || why.Message != "step 1: the go toolchain runs one of: go, gofmt" || fmt.Sprintf("%v %v %v %v", why.Details["step"], why.Details["toolchain"], why.Details["command"], why.Details["allowed"]) != "1 go mvn [go gofmt]" {
		t.Fatalf("%+v", why)
	}
	// It is stored all the same, and refused before anything is built of it.
	out, err := f.host.Confirm(ctx(), alice, Confirmation{Token: imp.Token, Mode: imp.Mode, Name: "演示", By: "alice"}, true)
	if err != nil || out.StartError == nil || out.StartError.Code != CodeProfileUnavailable || out.StartError.Details["command"] != "mvn" || f.buildCount() != 0 {
		t.Fatalf("%+v %v", out.StartError, err)
	}
	for name, tc := range map[string]struct{ build, want string }{
		"the second step":            {build + `},{"toolchain":"go","argv":["make"]`, "2 go make [go gofmt]"},
		"another language's":         {`["npm","ci"]},{"toolchain":"node","argv":["npm","ci"]`, ""},
		"a language that is unknown": {build + `},{"toolchain":"rust","argv":["cargo","build"]`, ""},
	} {
		m, problems, _ := readManifest([]byte(strings.Replace(manifest, build, tc.build, 1)))
		if len(problems) > 0 {
			t.Fatalf("%s: %v", name, problems)
		}
		why := f.host.Runnable(m)
		if why == nil || why.Code != CodeProfileUnavailable {
			t.Errorf("%s: %+v", name, why)
		} else if got := fmt.Sprintf("%v %v %v %v", why.Details["step"], why.Details["toolchain"], why.Details["command"], why.Details["allowed"]); tc.want != "" && got != tc.want {
			t.Errorf("%s: %s", name, got)
		} else if strings.Contains(name, "unknown") && (why.Details["toolchain"] != "rust" || fmt.Sprint(why.Details["available"]) != "[go]") {
			t.Errorf("%s: %+v", name, why.Details)
		}
	}
	// An Agent is told before its copy is sent anywhere, and nothing is stored of
	// what it proposes.
	id := f.imported(alice, testedProject(), true).Unit.ID
	f.ready(id)
	builds := f.buildCount()
	d := f.desk("c1")
	d.checkout(id, "copy", 0)
	d.write("copy", map[string]string{ManifestFile: with(`["sh","-c","go build"]`, test)[ManifestFile]})
	_, _, err = f.host.BuildCopy(ctx(), d.next(), "", "copy", webservice.PurposeArtifact)
	wantCode(t, err, CodeProfileUnavailable)
	if details(err)["command"] != "sh" {
		t.Fatalf("%v", details(err))
	}
	if run := d.run("copy", webservice.PurposeTest); run.State != webservice.RunSucceeded {
		t.Fatalf("its tests are another matter: %+v", run)
	}
	asked := accepts()
	_, err = d.propose("copy", "another command", asked)
	wantCode(t, err, CodeProfileUnavailable)
	if len(asked.seen()) != 0 || f.numbers(id) != "[1]" || f.buildCount() != builds+1 {
		t.Fatalf("%d cards, %s, %d builds", len(asked.seen()), f.numbers(id), f.buildCount())
	}
	d.write("copy", map[string]string{ManifestFile: with(build, `["make","test"]`)[ManifestFile]})
	_, _, err = f.host.BuildCopy(ctx(), d.next(), "", "copy", webservice.PurposeTest)
	wantCode(t, err, CodeProfileUnavailable)
	if details(err)["command"] != "make" || details(err)["step"] != 1 {
		t.Fatalf("%v", details(err))
	}
	// Tests it cannot run do not keep a version from being put into use.
	if p := d.proposed("copy", "other tests", accepts()); p.Request.State != RequestAccepted {
		t.Fatalf("%+v %v", p.Request, p.Failure)
	}
	f.wait(id, "version 2", func(v View) bool { return v.State == "ready" && v.CurrentVersion == 2 })
	// A platform that does not say what its toolchains run is not held to it.
	f = newFixture(t, buildsHere)
	if why := f.host.Runnable(imp.Manifest); why != nil {
		t.Fatalf("%+v", why)
	}
	// Of its own kind it is the version that counts.
	f = newFixture(t, buildsHere, func(f *fixture) {
		f.platform.profiles[2].BuildCommands = []string{"go"}
		f.platform.profiles = append([]webservice.ProfileInfo{{Profile: "go-web", Version: "1.25", Run: true, Build: true, BuildCommands: []string{"make"}}}, f.platform.profiles...)
	})
	for argv, fine := range map[string]bool{build: true, `["make"]`: false} {
		m, _, _ := readManifest([]byte(strings.Replace(manifest, build, argv, 1)))
		if why := f.host.Runnable(m); (why == nil) != fine || !fine && fmt.Sprint(why.Details["allowed"]) != "[go]" {
			t.Errorf("%s: %+v", argv, why)
		}
	}
	// A step in another language is run where that can build.
	f = newFixture(t, buildsHere, func(f *fixture) {
		f.platform.profiles = append(f.platform.profiles, webservice.ProfileInfo{Profile: "node-web", Version: "22", Build: true, BuildCommands: []string{"npm"}})
	})
	for argv, fine := range map[string]bool{`["npm","ci"]`: true, `["yarn"]`: false} {
		m, _, _ := readManifest([]byte(strings.Replace(manifest, build, `["go","build"]},{"toolchain":"node","argv":`+argv, 1)))
		if why := f.host.Runnable(m); (why == nil) != fine {
			t.Errorf("%s: %+v", argv, why)
		}
	}
}

// A request that needs no decision any more is superseded: by the same
// conversation's next one, or by a later version being put into use.
func TestRequestsThatNeedNoDecision(t *testing.T) {
	f := newFixture(t)
	id := f.imported(alice, plainProject(), true).Unit.ID
	f.ready(id)
	d, other := f.desk("c1"), f.desk("c2")
	d.checkout(id, "copy", 0)
	change := func(d *desk, n int) {
		t.Helper()
		d.write("copy", map[string]string{"app.py": fmt.Sprintf("print(%d)\n", n)})
	}
	change(d, 2)
	d.proposed("copy", "two", &people{})
	change(d, 3)
	d.proposed("copy", "three", &people{})
	if got := f.states(id); got != "3 pending, 2 superseded" {
		t.Fatal(got)
	}
	// Another conversation's is not touched by it.
	other.checkout(id, "copy", 0)
	change(other, 4)
	other.proposed("copy", "four", &people{})
	if got := f.states(id); got != "4 pending, 3 pending, 2 superseded" {
		t.Fatal(got)
	}
	if v := f.ready(id); v.PendingRequests != 2 {
		t.Fatalf("%+v", v)
	}
	// Going back to an earlier version decides neither, putting a later one into
	// use both: it holds what they asked for.
	if _, err := f.host.Activate(ctx(), alice, id, 2, "alice"); err != nil {
		t.Fatal(err)
	}
	f.wait(id, "version 2", func(v View) bool { return v.State == "ready" && v.CurrentVersion == 2 && v.Activation == nil })
	if got := f.states(id); got != "4 pending, 3 pending, 2 superseded" {
		t.Fatal(got)
	}
	if _, err := f.host.Activate(ctx(), alice, id, 4, "alice"); err != nil {
		t.Fatal(err)
	}
	f.wait(id, "version 4", func(v View) bool { return v.State == "ready" && v.CurrentVersion == 4 && v.Activation == nil })
	requests, err := f.host.Requests(ctx(), alice, id, "")
	if err != nil || f.states(id) != "4 accepted, 3 superseded, 2 superseded" || requests[0].DecidedBy != "alice" || requests[0].BuildID == "" || requests[1].DecidedAt.IsZero() {
		t.Fatalf("%s %+v %v", f.states(id), requests, err)
	}
	// A card that is up goes away.
	for name, decide := range map[string]func(Card) error{
		"a later version is put into use": func(card Card) error {
			f.edited(id, card.Version, map[string]string{"app.py": fmt.Sprintf("print('after %d')\n", card.Version)})
			_, err := f.host.Activate(context.Background(), alice, id, card.Version+1, "alice")
			return err
		},
		"the version itself is": func(card Card) error {
			_, err := f.host.Activate(context.Background(), alice, id, card.Version, "alice")
			return err
		},
	} {
		d := f.desk("decision-" + name)
		d.checkout(id, "copy "+name, 0)
		d.write("copy "+name, map[string]string{"app.py": fmt.Sprintf("print(%q)\n", name)})
		p := d.proposed("copy "+name, name, &people{say: func(ctx context.Context, card Card) Answer {
			if err := decide(card); err != nil {
				t.Error(err)
			}
			select {
			case <-ctx.Done():
			case <-time.After(10 * time.Second):
				t.Error("the card is still up")
			}
			return Answer{}
		}})
		want := RequestSuperseded
		if name == "the version itself is" {
			want = RequestAccepted
		}
		if p.Request.State != want {
			t.Errorf("%s: %+v", name, p.Request)
		}
		f.ready(id)
	}
}

// What was putting a version into use when the process ended has accepted it.
func TestAnActivationThatWasNotWrittenDownAccepts(t *testing.T) {
	f := newFixture(t)
	id := f.imported(alice, plainProject(), true).Unit.ID
	f.ready(id)
	d := f.desk("c1")
	d.checkout(id, "copy", 0)
	d.write("copy", map[string]string{"app.py": "print('two')\n"})
	p := d.proposed("copy", "two", &people{})
	if _, err := f.host.Activate(ctx(), alice, id, 2, "alice"); err != nil {
		t.Fatal(err)
	}
	// As if it had been interrupted right after the order.
	if _, err := f.store.db.Exec("UPDATE requests SET state='pending', decided_at=0, decided_by='', run='' WHERE id=?", p.Request.ID); err != nil {
		t.Fatal(err)
	}
	u := f.unit(id)
	if u.Activation == nil {
		t.Skip("it was over too soon")
	}
	f.host.look(ctx(), id)
	if r, err := f.store.request(ctx(), id, p.Request.ID); err != nil || r.State != RequestAccepted || r.DecidedBy != "alice" {
		t.Fatalf("%+v %v", r, err)
	}
}

// A service that is deleted has nothing to be decided, and neither has its
// conversation.
func TestAServiceIsDeletedWhileItsCardIsUp(t *testing.T) {
	f := newFixture(t)
	id := f.imported(alice, plainProject(), true).Unit.ID
	f.ready(id)
	d := f.desk("c1")
	d.checkout(id, "copy", 0)
	d.write("copy", map[string]string{"app.py": "print('two')\n"})
	asked := &people{say: func(ctx context.Context, card Card) Answer {
		if _, err := f.host.Delete(context.Background(), alice, id, "alice"); err != nil {
			t.Error(err)
		}
		select {
		case <-ctx.Done():
		case <-time.After(10 * time.Second):
			t.Error("the card is still up")
		}
		return Answer{}
	}}
	_, err := d.propose("copy", "two", asked)
	if c := code(err); c != CodeNotFound && c != CodeUnitDeleting {
		t.Fatalf("%v", err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err = f.host.View(ctx(), alice, id); code(err) == CodeNotFound {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("it is still there")
		}
		time.Sleep(5 * time.Millisecond)
	}
	var left int
	if err = f.store.db.QueryRow("SELECT (SELECT count(*) FROM requests)+(SELECT count(*) FROM actions WHERE unit=?)", id).Scan(&left); err != nil || left != 0 {
		t.Fatalf("%d rows are left: %v", left, err)
	}
	// Answered all the same, it is of no effect.
	_, _, err = f.host.Decide(ctx(), alice, id, "wr_x", true, "", "alice")
	wantCode(t, err, CodeNotFound)
}

// A service moved to another Agent while a card is up is still its owner's to
// decide about. The conversation has no more part in it.
func TestAServiceIsMovedWhileItsCardIsUp(t *testing.T) {
	f := newFixture(t)
	id := f.imported(alice, plainProject(), true).Unit.ID
	f.ready(id)
	d := f.desk("c1")
	d.checkout(id, "copy", 0)
	d.write("copy", map[string]string{"app.py": "print('two')\n"})
	_, err := d.propose("copy", "two", &people{say: func(context.Context, Card) Answer {
		if _, err := f.host.Move(context.Background(), alice, id, "agent-2", "alice"); err != nil {
			t.Error(err)
		}
		return Answer{Accepted: true}
	}})
	wantCode(t, err, CodeNotFound)
	f.wait(id, "version 2", func(v View) bool { return v.State == "ready" && v.CurrentVersion == 2 })
	if got := f.states(id); got != "2 accepted" {
		t.Fatal(got)
	}
}

// What a person has to decide on is not forgotten before.
func TestAPendingVersionIsNotForgotten(t *testing.T) {
	f := newFixture(t)
	id := f.imported(alice, plainProject(), true).Unit.ID
	f.ready(id)
	d := f.desk("c1")
	d.checkout(id, "copy", 0)
	d.write("copy", map[string]string{"app.py": "print('two')\n"})
	p := d.proposed("copy", "two", &people{})
	for i := 2; i < 8; i++ {
		f.edited(id, i, map[string]string{"app.py": fmt.Sprintf("print(%d)\n", i+1)})
	}
	if got := f.numbers(id); got != "[8 2 1]" {
		t.Fatal(got)
	}
	if _, _, err := f.host.Decide(ctx(), alice, id, p.Request.ID, false, "", "alice"); err != nil {
		t.Fatal(err)
	}
	f.edited(id, 8, map[string]string{"app.py": "print(9)\n"})
	if got := f.numbers(id); got != "[9 1]" {
		t.Fatal(got)
	}
	if got := f.keepsOf(id); !strings.HasPrefix(got, "9:files 8:record 7:record") || !strings.HasSuffix(got, "2:record 1:files") {
		t.Fatal(got)
	}
	// The request is still known by what it was about.
	if requests, err := f.host.Requests(ctx(), alice, id, ""); err != nil || len(requests) != 1 || requests[0].Version != 2 || requests[0].Message != "two" {
		t.Fatalf("%+v %v", requests, err)
	}
}

func TestDecidedRequestsAreForgottenInTime(t *testing.T) {
	f := newFixture(t)
	id := f.imported(alice, plainProject(), false).Unit.ID
	u := f.unit(id)
	at := time.Now()
	put := func(n int, state string) {
		t.Helper()
		tx, err := f.store.db.Begin()
		if err != nil {
			t.Fatal(err)
		}
		if _, err = putRequest(tx, Request{ID: fmt.Sprintf("wr_%04d", n), Unit: u.ID, Version: n + 2, Base: 1, Session: fmt.Sprint(n), CreatedAt: at.Add(time.Duration(n) * time.Second)}); err != nil {
			t.Fatal(err)
		}
		if _, err = tx.Exec("UPDATE requests SET state=? WHERE id=?", state, fmt.Sprintf("wr_%04d", n)); err != nil {
			t.Fatal(err)
		}
		if err = tx.Commit(); err != nil {
			t.Fatal(err)
		}
	}
	put(0, RequestPending)
	for n := 1; n <= requestsKept+20; n++ {
		put(n, RequestDeclined)
	}
	requests, err := f.host.Requests(ctx(), alice, id, "")
	if err != nil || len(requests) != requestsKept+1 || requests[0].ID != fmt.Sprintf("wr_%04d", requestsKept+20) || requests[requestsKept].ID != "wr_0000" {
		t.Fatalf("%d %v", len(requests), err)
	}
}

// The value of a secret is not stored with a version an Agent made, nor told.
func TestAProposalWithASecretInIt(t *testing.T) {
	f := newFixture(t)
	id := f.imported(alice, plainProject(), true).Unit.ID
	f.ready(id)
	const value = "sk-not-to-be-seen-0123456789"
	if _, err := f.host.SetSecret(ctx(), alice, id, "API_TOKEN", value, "alice"); err != nil {
		t.Fatal(err)
	}
	f.ready(id)
	d := f.desk("c1")
	d.checkout(id, "copy", 0)
	for name, content := range map[string]string{"app.py": "TOKEN = '" + value + "'\n", "deep/in/config.json": `{"token":"` + value + `"}`} {
		d.write("copy", map[string]string{name: content})
		asked := accepts()
		_, err := d.propose("copy", "with a token", asked)
		wantCode(t, err, CodeSecretInSource)
		if text := fmt.Sprintf("%v %v", err, details(err)); strings.Contains(text, value) || !strings.Contains(text, name) || !strings.Contains(text, "API_TOKEN") {
			t.Errorf("%s", text)
		}
		if len(asked.seen()) != 0 || f.numbers(id) != "[1]" {
			t.Error("something was stored")
		}
		d.write("copy", map[string]string{name: "x\n"})
	}
	// Nothing of it was kept on the way there.
	if err := f.store.collect(ctx()); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(everything(t, filepath.Join(f.dir, "units")), []byte(value)) {
		t.Fatal("the value is in the store")
	}
	// In the message it has no place either.
	d.write("copy", map[string]string{"app.py": "print('two')\n"})
	_, err := d.propose("copy", "the token is "+value, accepts())
	wantCode(t, err, CodeSecretInSource)
	if strings.Contains(err.Error(), value) || f.numbers(id) != "[1]" {
		t.Fatalf("%v %s", err, f.numbers(id))
	}
}

// A version an Agent makes is held to what a package is held to.
func TestWhatCannotBeProposed(t *testing.T) {
	f := newFixture(t, func(f *fixture) { f.limits = Limits{Files: 12, UnpackedBytes: 4000} })
	id := f.imported(alice, plainProject(), false).Unit.ID
	d := f.desk("c1")
	d.checkout(id, "copy", 0)
	d.write("copy", map[string]string{"app.py": "print('two')\n"})
	for name, message := range map[string]string{"none": "", "blank": " \t ", "two lines": "one\ntwo", "a return": "one\rtwo", "too long": strings.Repeat("长", 501), "a control character": "a\x00b"} {
		if _, err := d.propose("copy", message, accepts()); code(err) != CodeInvalidArgument {
			t.Errorf("%s: %v", name, err)
		}
	}
	tooMuch := map[string]func(){
		"a file too large": func() { d.write("copy", map[string]string{"large.txt": strings.Repeat("x", 5000)}) },
		"too many files": func() {
			_ = os.Remove(d.path("copy/large.txt"))
			for i := range 12 {
				d.write("copy", map[string]string{fmt.Sprintf("f%d.txt", i): "x"})
			}
		},
	}
	for _, name := range []string{"a file too large", "too many files"} {
		tooMuch[name]()
		if _, err := d.propose("copy", "too much", accepts()); code(err) == "" {
			t.Errorf("%s: %v", name, err)
		}
	}
	for i := range 12 {
		_ = os.Remove(d.path(fmt.Sprintf("copy/f%d.txt", i)))
	}
	if err := os.Symlink("app.py", d.path("copy/link.py")); err != nil {
		t.Fatal(err)
	}
	_, err := d.propose("copy", "with a link", accepts())
	wantCode(t, err, "INVALID_PROJECT_ROOT")
	if !strings.Contains(err.Error(), "link.py") || f.numbers(id) != "[1]" {
		t.Fatalf("%v %s", err, f.numbers(id))
	}
	_ = os.Remove(d.path("copy/link.py"))
	if p := d.proposed("copy", strings.Repeat("长", 500), declines("")); p.Request.Version != 2 {
		t.Fatalf("%+v", p)
	}
}
