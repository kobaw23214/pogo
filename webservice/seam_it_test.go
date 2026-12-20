//go:build dockerit

package webservice

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The host's manager, the runner's RPC client and the Docker runner itself on a
// real Docker: seam_test.go with nothing faked but the gateway's routing.

// seamGateway probes for real, from where the gateway stands.
type seamGateway struct{ *capabilityGateway }

func (g seamGateway) Probe(_ context.Context, r Record) (Health, error) {
	status, body := gatewayGet("http://" + r.Instance.Upstream + r.Spec.HealthPath)
	if status != 200 {
		return Health{}, errors.New("not ready: " + body)
	}
	return Health{Generation: r.Generation, CheckedAt: time.Now(), RelativePath: r.Spec.HealthPath, UpstreamStatus: status, GatewayStatus: status, Result: "passed"}, nil
}

const seamMain = `package main

import (
	"fmt"
	"net/http"
	"os"
)

const version = "VERSION"

func main() {
	START
	http.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, version) })
	fmt.Println("serving", version)
	panic(http.ListenAndServe("0.0.0.0:"+os.Getenv("PORT"), nil))
}

func Add(a, b int) int { return a + b }
`

const seamTest = `package main

import "testing"

func TestAdd(t *testing.T) {
	if Add(1, 2) != SUM {
		t.Fatalf("got %d", Add(1, 2))
	}
}
`

func TestDockerITSeam(t *testing.T) {
	d := &itBuilds{dockerIT: newDockerIT(t)}
	d.goImage = itImageID(t, "golang:1.26-bookworm")
	r := d.newRunner(t, nil)
	client, _, _ := buildRPC(t, r)
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	gate := seamGateway{&capabilityGateway{memoryGateway: &memoryGateway{routes: map[string]Record{}}, caps: GatewayCapabilities{WebsitePool: itPool, DropsWebsitePeers: true}}}
	m, err := NewManager(Options{Root: filepath.Join(base, "private"), Installation: itPrefix, Runner: client, Gateway: gate, PollInterval: 100 * time.Millisecond, HealthInterval: time.Second, StartTimeout: 20 * time.Second, ArtifactInterval: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Close() })
	ctx := context.Background()
	if err := m.Preflight(ctx); err != nil {
		t.Fatal(err)
	}
	t.Logf("%s", mustJSON(t, m.Capabilities()))
	scope := Scope{Owner: "owner-it", Session: "session-seam", Workspace: filepath.Join(base, "workspace")}
	write := func(version, start, sum string) {
		t.Helper()
		for name, content := range map[string]string{
			"svc/go.mod": "module svc\n\ngo 1.26\n", "svc/main.go": strings.NewReplacer("VERSION", version, "START", start).Replace(seamMain), "svc/main_test.go": strings.Replace(seamTest, "SUM", sum, 1),
			"svc/static/index.html": "<h1>" + version + "</h1>",
		} {
			p := filepath.Join(scope.Workspace, name)
			if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte(content), 0644); err != nil {
				t.Fatal(err)
			}
		}
	}
	spec := Spec{
		Name: "svc", ProjectRoot: "svc", Profile: "go-web", Version: "1.26", StartArgv: []string{"{{ARTIFACT}}"}, HealthPath: "/",
		Build:    []BuildStep{{Toolchain: "go", Argv: []string{"go", "vet", "."}}, {Toolchain: "go", Argv: []string{"go", "build", "-trimpath", "-o", "app", "."}}},
		Test:     []BuildStep{{Toolchain: "go", Argv: []string{"go", "test", "-json", "./..."}}},
		Artifact: &ArtifactSpec{Include: []string{"app", "static/**"}, Entry: "app"},
	}
	over := func(id string) BuildRun {
		t.Helper()
		for deadline := time.Now().Add(2 * time.Minute); ; time.Sleep(100 * time.Millisecond) {
			run, err := m.BuildRun(scope, id)
			if err != nil || time.Now().After(deadline) {
				t.Fatalf("%v: %s", err, mustJSON(t, run))
			}
			if run.Over() {
				steps := ""
				for _, s := range run.Steps {
					steps += fmt.Sprintf(" %s:%s(%s)", s.Kind, s.State, s.FinishedAt.Sub(s.StartedAt).Round(100*time.Millisecond))
				}
				t.Logf("%s reused=%t steps%s error=%s rollback=%s tests=%s\n%s", run.State, run.Reused, steps, mustJSON(t, run.Error), mustJSON(t, run.Rollback), mustJSON(t, run.Tests), run.Excerpt)
				return run
			}
		}
	}
	answer := func(id string) string {
		record, _ := m.current(id)
		_, body := gatewayGet("http://" + record.Instance.Upstream + "/")
		return body
	}
	write("one", "", "3")
	receipt, err := m.Execute(ctx, scope, Request{Action: "start", OperationID: "one", Spec: spec})
	if err != nil {
		t.Fatal(err)
	}
	record, build, _ := receiptOf(t, receipt)
	if run := over(build.ID); run.State != RunSucceeded {
		t.Fatal("not started")
	}
	id := record.ServiceID
	if got := answer(id); got != "one" {
		t.Fatalf("answers %q", got)
	}
	// The next version, with its tests.
	write("two", "", "3")
	run, err := m.Deploy(ctx, scope, DeployOrder{OperationID: "two", ServiceID: id, Spec: spec, Test: true})
	if err != nil {
		t.Fatal(err)
	}
	if run = over(run.ID); run.State != RunSucceeded || run.Tests == nil || run.Tests.Passed != 1 || answer(id) != "two" {
		t.Errorf("answers %q", answer(id))
	}
	// Does not compile.
	write("three", "var broken int = \"x\"", "3")
	if run, err = m.Deploy(ctx, scope, DeployOrder{OperationID: "three", ServiceID: id, Spec: spec}); err != nil {
		t.Fatal(err)
	}
	if run = over(run.ID); run.State != RunFailed || !strings.Contains(run.Excerpt, "main.go:12:") || answer(id) != "two" {
		t.Errorf("answers %q", answer(id))
	}
	// Its tests do not pass.
	write("four", "", "4")
	if run, err = m.Deploy(ctx, scope, DeployOrder{OperationID: "four", ServiceID: id, Spec: spec, Test: true}); err != nil {
		t.Fatal(err)
	}
	if run = over(run.ID); run.State != RunFailed || run.Tests == nil || run.Tests.Failed != 1 || answer(id) != "two" {
		t.Errorf("answers %q", answer(id))
	}
	// Ends as soon as it starts.
	write("five", "if len(os.Args) < 9 { os.Exit(3) }", "3")
	if run, err = m.Deploy(ctx, scope, DeployOrder{OperationID: "five", ServiceID: id, Spec: spec}); err != nil {
		t.Fatal(err)
	}
	if run = over(run.ID); run.State != RunFailed || run.Rollback == nil || answer(id) != "two" {
		t.Errorf("answers %q", answer(id))
	}
	// Back to what was there: built before.
	write("two", "", "3")
	if run, err = m.Deploy(ctx, scope, DeployOrder{OperationID: "six", ServiceID: id, Spec: spec}); err != nil {
		t.Fatal(err)
	}
	if run = over(run.ID); run.State != RunSucceeded || !run.Reused || answer(id) != "two" {
		t.Errorf("answers %q", answer(id))
	}
	// A build alone, cancelled.
	slow := spec
	slow.Build = []BuildStep{{Toolchain: "go", Argv: []string{"sh", "-c", "sleep 60"}}}
	if run, err = m.Build(ctx, scope, BuildOrder{OperationID: "seven", Spec: slow}); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		if now, _ := m.BuildRun(scope, run.ID); now.State == RunBuilding {
			break
		}
	}
	if _, err := m.CancelBuildRun(ctx, scope, run.ID); err != nil {
		t.Error(err)
	}
	if run = over(run.ID); run.State != RunCancelled {
		t.Errorf("not cancelled")
	}
	if _, err := m.Execute(ctx, scope, Request{Action: "stop", OperationID: "stop", ServiceID: id}); err != nil {
		t.Error(err)
	}
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		if record, _ := m.current(id); record.State == "stopped" {
			break
		}
	}
	t.Log(dockerDo(t, "volume", "ls", "--format", "{{.Name}}", "--filter", "name="+itPrefix))
	entries, _ := os.ReadDir(filepath.Join(d.state, "artifacts"))
	t.Logf("%d results kept", len(entries))
}
