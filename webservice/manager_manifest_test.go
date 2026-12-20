package webservice

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"
)

func javaRequest(op, name string) Request {
	return Request{Action: "start", OperationID: op, Spec: Spec{Name: name, ProjectRoot: "app", Profile: "java-web", Version: "17", StartArgv: []string{"java", "-jar", "app.jar", "--server.port={{PORT}}", "--data={{DATA_DIR}}/cache", "{{HOST}}"}}}
}

func TestManifestFieldsAreValidatedAndKept(t *testing.T) {
	m, s, runner, _ := contractFixture(t)
	q := javaRequest("start", "svc")
	q.Env = []EnvVar{{Name: "ZONE", Value: "cn"}, {Name: "APP_MODE", Value: "demo {{PORT}}"}}
	q.Secrets = []string{"SMTP_PASSWORD", "API_TOKEN"}
	q.StartTimeoutSeconds = 120
	r := startReady(t, m, s, q)
	want := Spec{Name: "svc", ProjectRoot: "app", Profile: "java-web", Version: "17", StartArgv: q.StartArgv, HealthPath: "/", LeaseSeconds: 7200,
		Env: []EnvVar{{Name: "APP_MODE", Value: "demo {{PORT}}"}, {Name: "ZONE", Value: "cn"}}, Secrets: []string{"API_TOKEN", "SMTP_PASSWORD"}, StartTimeoutSeconds: 120}
	if !reflect.DeepEqual(r.Spec, want) || r.SpecDigest != specDigest(want) {
		t.Fatalf("manifest fields were not kept in a stable order:\n%+v\n%+v", r.Spec, want)
	}
	if sent := runner.lastLaunch(t).Record; !reflect.DeepEqual(sent.Spec, want) || sent.SpecDigest != r.SpecDigest {
		t.Fatalf("the runner was sent a different specification: %+v", sent.Spec)
	}
	// The same settings in another order are the same service, not a conflict.
	again := javaRequest("again", "svc")
	again.Env = []EnvVar{{Name: "APP_MODE", Value: "demo {{PORT}}"}, {Name: "ZONE", Value: "cn"}}
	again.Secrets = []string{"API_TOKEN", "SMTP_PASSWORD"}
	again.StartTimeoutSeconds = 120
	b, err := m.Execute(context.Background(), s, again)
	if err != nil || decodeRecord(t, b).Generation != r.Generation {
		t.Fatalf("reordered settings were treated as a different service: %s %v", b, err)
	}
	// A replacement is complete: what it leaves out is gone.
	replacement := Spec{ProjectRoot: "app", Profile: "java-web", Version: "21", StartArgv: []string{"java", "-jar", "app.jar"}, Env: []EnvVar{{Name: "APP_MODE", Value: "live"}}}
	if _, err = m.Execute(context.Background(), s, Request{Action: "restart", OperationID: "replace", ServiceID: r.ServiceID, Replacement: &replacement}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	var current Record
	for time.Now().Before(deadline) {
		if current, _ = m.current(r.ServiceID); current.Generation == r.Generation+1 && current.State == "ready" {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if current.Spec.Version != "21" || !reflect.DeepEqual(current.Spec.Env, []EnvVar{{Name: "APP_MODE", Value: "live"}}) || len(current.Spec.Secrets) != 0 || current.Spec.StartTimeoutSeconds != 0 || current.Spec.Name != "svc" || current.Spec.LeaseSeconds != 7200 {
		t.Fatalf("replacement was not applied whole: %+v", current.Spec)
	}
	// Names and plain values are public to the owner; nothing else is added.
	status, err := m.Execute(context.Background(), s, Request{Action: "status", ServiceID: r.ServiceID})
	if err != nil || !strings.Contains(string(status), `"env":[{"name":"APP_MODE","value":"live"}]`) {
		t.Fatalf("status: %s %v", status, err)
	}
}

// A profile with several versions is pinned to one when the request names
// none: the first that can be used. A profile with a single version keeps the
// specification it always had.
func TestOmittedVersionIsPinnedWhereThereIsAChoice(t *testing.T) {
	m, s, runner, _ := contractFixture(t)
	q := javaRequest("java", "java")
	q.Version = ""
	java := startReady(t, m, s, q)
	if java.Spec.Version != "17" || runner.lastLaunch(t).Record.Spec.Version != "17" {
		t.Fatalf("java-web without a version was not pinned: %+v", java.Spec)
	}
	python := startReady(t, m, s, startRequest("python", "python"))
	if python.Spec.Version != "" || python.SpecDigest != specDigest(Spec{Name: "python", ProjectRoot: "app", Profile: "python-web", StartArgv: []string{"python3", "app.py"}, HealthPath: "/", LeaseSeconds: 7200}) {
		t.Fatalf("a profile with one version got a version: %+v", python.Spec)
	}
	// Asking again without a version is the same service, not a different one.
	again := javaRequest("java-again", "java")
	again.Version = ""
	b, err := m.Execute(context.Background(), s, again)
	if err != nil || decodeRecord(t, b).Generation != java.Generation {
		t.Fatalf("the pinned version made the same request a conflict: %s %v", b, err)
	}
	// When the first version cannot be used, the next one is taken.
	runner.set(func(r *capabilityRunner) {
		r.caps.Profiles[2].Run, r.caps.Profiles[2].Reason = false, "run image is missing"
	})
	if err = m.Preflight(context.Background()); err != nil {
		t.Fatal(err)
	}
	replacement := Spec{ProjectRoot: "app", Profile: "java-web", StartArgv: []string{"java", "-jar", "app.jar"}}
	if _, err = m.Execute(context.Background(), s, Request{Action: "restart", OperationID: "swap", ServiceID: java.ServiceID, Replacement: &replacement}); err != nil {
		t.Fatal(err)
	}
	if next := waitGeneration(t, m, java.ServiceID, java.Generation+1); next.Spec.Version != "21" {
		t.Fatalf("a replacement without a version: %+v", next.Spec)
	}
	strict := javaRequest("java-17", "other")
	_, err = m.Execute(context.Background(), s, strict)
	requireCode(t, err, "PROFILE_UNAVAILABLE")
}

func TestManifestFieldsAreRejectedWithAReason(t *testing.T) {
	m, s, _, _ := contractFixture(t)
	many := func(n int) []EnvVar {
		env := make([]EnvVar, n)
		for i := range env {
			env[i] = EnvVar{Name: "V" + strings.Repeat("X", i/26) + string(rune('A'+i%26)), Value: "1"}
		}
		return env
	}
	names := func(n int) []string {
		list := make([]string, n)
		for i := range list {
			list[i] = "S" + strings.Repeat("X", i/26) + string(rune('A'+i%26))
		}
		return list
	}
	for _, tc := range []struct {
		name   string
		change func(*Request)
		code   string
		says   string
	}{
		{"env name starts with a digit", func(q *Request) { q.Env = []EnvVar{{Name: "1A", Value: "x"}} }, "INVALID_ARGUMENT", "1A"},
		{"env name has a hyphen", func(q *Request) { q.Env = []EnvVar{{Name: "A-B", Value: "x"}} }, "INVALID_ARGUMENT", "A-B"},
		{"env name is empty", func(q *Request) { q.Env = []EnvVar{{Value: "x"}} }, "INVALID_ARGUMENT", "name"},
		{"env sets the port", func(q *Request) { q.Env = []EnvVar{{Name: "PORT", Value: "9"}} }, "INVALID_ARGUMENT", "PORT"},
		{"env sets the host", func(q *Request) { q.Env = []EnvVar{{Name: "HOST", Value: "::"}} }, "INVALID_ARGUMENT", "HOST"},
		{"env sets the data directory", func(q *Request) { q.Env = []EnvVar{{Name: "POGO_DATA_DIR", Value: "/"}} }, "INVALID_ARGUMENT", "POGO_DATA_DIR"},
		{"env sets a platform prefix", func(q *Request) { q.Env = []EnvVar{{Name: "POGO_ANYTHING", Value: "1"}} }, "INVALID_ARGUMENT", "POGO_ANYTHING"},
		{"env preloads a library", func(q *Request) { q.Env = []EnvVar{{Name: "LD_PRELOAD", Value: "/workspace/x.so"}} }, "INVALID_ARGUMENT", "LD_PRELOAD"},
		{"env sets the profile's port variable", func(q *Request) { q.Env = []EnvVar{{Name: "SERVER_PORT", Value: "9"}} }, "INVALID_ARGUMENT", "SERVER_PORT"},
		{"env name twice", func(q *Request) { q.Env = []EnvVar{{Name: "A", Value: "1"}, {Name: "A", Value: "2"}} }, "INVALID_ARGUMENT", "twice"},
		{"too many env", func(q *Request) { q.Env = many(65) }, "INVALID_ARGUMENT", "64"},
		{"env value too long", func(q *Request) { q.Env = []EnvVar{{Name: "A", Value: strings.Repeat("x", 8193)}} }, "INVALID_ARGUMENT", "8192"},
		{"env value with NUL", func(q *Request) { q.Env = []EnvVar{{Name: "A", Value: "a\x00b"}} }, "INVALID_ARGUMENT", "A"},
		{"env too large in total", func(q *Request) {
			q.Env = many(9)
			for i := range q.Env {
				q.Env[i].Value = strings.Repeat("x", 8000)
			}
		}, "INVALID_ARGUMENT", "65536"},
		{"secret name invalid", func(q *Request) { q.Secrets = []string{"api token"} }, "INVALID_ARGUMENT", "api token"},
		{"secret name reserved", func(q *Request) { q.Secrets = []string{"PATH"} }, "INVALID_ARGUMENT", "PATH"},
		{"secret name twice", func(q *Request) { q.Secrets = []string{"A", "A"} }, "INVALID_ARGUMENT", "twice"},
		{"secret is also plain", func(q *Request) { q.Env, q.Secrets = []EnvVar{{Name: "A", Value: "1"}}, []string{"A"} }, "INVALID_ARGUMENT", "A"},
		{"too many secrets", func(q *Request) { q.Secrets = names(33) }, "INVALID_ARGUMENT", "32"},
		{"negative start wait", func(q *Request) { q.StartTimeoutSeconds = -1 }, "INVALID_ARGUMENT", "300"},
		{"start wait above the ceiling", func(q *Request) { q.StartTimeoutSeconds = 301 }, "INVALID_ARGUMENT", "300"},
		{"unknown template", func(q *Request) { q.StartArgv = []string{"java", "{{HOME}}"} }, "INVALID_ARGUMENT", "{{HOST}}"},
		{"unclosed template", func(q *Request) { q.StartArgv = []string{"java", "--port={{PORT"} }, "INVALID_ARGUMENT", "{{HOST}}"},
		{"stray closing braces", func(q *Request) { q.StartArgv = []string{"java", "PORT}}"} }, "INVALID_ARGUMENT", "{{HOST}}"},
		{"nested template", func(q *Request) { q.StartArgv = []string{"java", "{{PO{{HOST}}RT}}"} }, "INVALID_ARGUMENT", "{{HOST}}"},
		{"artifact without a build result", func(q *Request) { q.StartArgv = []string{"java", "-jar", "{{ARTIFACT}}"} }, "INVALID_ARGUMENT", "build result"},
		{"malformed version", func(q *Request) { q.Version = "1 7" }, "INVALID_ARGUMENT", "version"},
		{"build steps", func(q *Request) {
			q.Build = []BuildStep{{Toolchain: "java", Argv: []string{"mvn", "-B", "package"}}}
		}, "BUILD_UNAVAILABLE", "source"},
		{"test steps", func(q *Request) { q.Test = []BuildStep{{Toolchain: "java", Argv: []string{"mvn", "test"}}} }, "BUILD_UNAVAILABLE", "source"},
		{"build result", func(q *Request) { q.Artifact = &ArtifactSpec{Include: []string{"target/*.jar"}} }, "BUILD_UNAVAILABLE", "source"},
	} {
		q := javaRequest("op-"+digest(tc.name)[:12], "svc")
		tc.change(&q)
		_, err := m.Execute(context.Background(), s, q)
		if err == nil {
			t.Errorf("%s: accepted", tc.name)
			continue
		}
		if e := asError(err); e.Code != tc.code || !strings.Contains(e.Message, tc.says) {
			t.Errorf("%s: %s %q, want %s mentioning %q", tc.name, e.Code, e.Message, tc.code, tc.says)
		}
	}
	// What is reserved depends on the profile: python-web has no SERVER_PORT.
	q := startRequest("python-port", "py")
	q.Env = []EnvVar{{Name: "SERVER_PORT", Value: "9"}}
	if _, err := m.Execute(context.Background(), s, q); err != nil {
		t.Fatalf("a name another profile reserves was refused: %v", err)
	}
	list, err := m.Execute(context.Background(), s, Request{Action: "list"})
	if err != nil {
		t.Fatal(err)
	}
	var listed struct {
		Services []json.RawMessage `json:"services"`
	}
	if err = json.Unmarshal(list, &listed); err != nil || len(listed.Services) != 1 {
		t.Fatalf("a rejected start left a service behind: %s %v", list, err)
	}
}

// The start wait is the service's own: a slow starter that asked for longer is
// not failed at the platform's default.
func TestManifestStartWaitIsUsed(t *testing.T) {
	m, s, _, gateway := contractFixture(t) // the platform default in this fixture is 100 ms
	gateway.mu.Lock()
	gateway.failProbe = true
	gateway.mu.Unlock()
	q := startRequest("slow", "slow")
	q.StartTimeoutSeconds = 3
	b, err := m.Execute(context.Background(), s, q)
	if err != nil {
		t.Fatal(err)
	}
	id := decodeRecord(t, b).ServiceID
	waitCurrent(t, m, id, func(r Record) bool { return r.State == "starting" })
	time.Sleep(400 * time.Millisecond) // four times the platform default
	if r, _ := m.current(id); r.State != "starting" {
		t.Fatalf("a service inside its own start wait is %s (%+v)", r.State, r.LastError)
	}
	gateway.mu.Lock()
	gateway.failProbe = false
	gateway.mu.Unlock()
	waitManager(t, m, s, id, "ready")
}
