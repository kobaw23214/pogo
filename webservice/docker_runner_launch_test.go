package webservice

import (
	"archive/tar"
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"
)

// goEntry starts a program of the project itself; it runs in the Python image,
// which has nothing it needs but the supervisor's interpreter.
const goEntry = `{"profile":"go-web","version":"1.26","run_image":"` + runnerTestImage + `","supervisor_python":"/usr/bin/python3","run_commands":["{{ARTIFACT}}","./app"],"default_start":["{{ARTIFACT}}"]}`

func newServiceRunner(t *testing.T, entries ...string) (*DockerRunner, *fakeDocker) {
	t.Helper()
	r, f := newFakeDocker(t)
	f.mu.Lock()
	f.imageLabels = map[string]map[string]string{
		registryJavaImage: javaLabels(),
		runnerTestImage:   {"io.pogo.web.profile": "python-web", "io.pogo.web.python": "/usr/bin/python3"},
	}
	f.mu.Unlock()
	if len(entries) == 0 {
		entries = []string{registryExample, goEntry}
	}
	return useRegistry(t, r, entries...), f
}

func javaRecord() Record {
	rec := runnerRecord()
	rec.ServiceID = "service-java"
	rec.Spec = Spec{Name: "demo", Profile: "java-web", Version: "17", StartArgv: []string{"java", "-jar", "app.jar"}}
	return rec
}

func jarArchive(t *testing.T) []byte { return projectTar(t, "app.jar", "PK", tar.TypeReg) }

// controlJSON decodes what the runner put into the control volume.
func controlJSON(t *testing.T, r *DockerRunner, f *fakeDocker, rec Record, file string) map[string]any {
	t.Helper()
	name, _, _, _, _ := r.names(rec)
	f.mu.Lock()
	defer f.mu.Unlock()
	var v map[string]any
	if err := json.Unmarshal(f.containers[name].Files["/run/pogo-control"][file], &v); err != nil {
		t.Fatalf("%s: %v", file, err)
	}
	return v
}

func stringsOf(v any) []string {
	var out []string
	for _, x := range v.([]any) {
		out = append(out, x.(string))
	}
	return out
}

func TestStartRunsAServiceFromItsRegistryEntry(t *testing.T) {
	r, f := newServiceRunner(t)
	rec := javaRecord()
	rec.Spec.StartArgv = []string{"java", "-jar", "app.jar", "--server.port={{PORT}}", "--at={{HOST}}:{{PORT}}", "{{DATA_DIR}}/db", "{{PORT}}{{PORT}}"}
	rec.Runtime = RuntimeConfig{InternalPort: 9000, CPUs: 1, MemoryMiB: 768}
	if _, err := r.Start(context.Background(), Launch{Record: rec, Archive: jarArchive(t)}); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	body := f.lastCreate
	f.mu.Unlock()
	if body["Image"] != registryJavaImage {
		t.Fatal("wrong image", body["Image"])
	}
	entry := stringsOf(body["Entrypoint"])
	if entry[0] != "/usr/bin/python3" || entry[3] != pythonServiceSupervisor {
		t.Fatal("a service must run under the service supervisor and its entry's interpreter", entry[0])
	}
	host := body["HostConfig"].(map[string]any)
	if host["PidsLimit"] != float64(384) || host["Memory"] != float64(768<<20) || host["ReadonlyRootfs"] != true || host["RestartPolicy"] != nil {
		t.Fatalf("host configuration %v", host)
	}
	config := controlJSON(t, r, f, rec, "config.json")
	if got := strings.Join(stringsOf(config["argv"]), " "); got != "/opt/java/openjdk/bin/java -jar app.jar --server.port=9000 --at=0.0.0.0:9000 /data/db 90009000" {
		t.Fatal(got)
	}
	want := map[string]any{"SERVER_PORT": "9000", "JAVA_TOOL_OPTIONS": "-XX:MaxRAMPercentage=60 -Djava.io.tmpdir=/data/.tmp"}
	if !reflect.DeepEqual(config["env"], want) {
		t.Fatalf("environment %v", config["env"])
	}
	// The default Java options name a directory that has to exist.
	if config["temp"] != "/data/.tmp" || config["network"] != nil || config["restart"] != nil || config["secrets"] != nil {
		t.Fatalf("configuration %v", config)
	}
}

func TestStartAcceptsAProgramOfTheProject(t *testing.T) {
	r, f := newServiceRunner(t)
	rec := runnerRecord()
	rec.Spec = Spec{Name: "go", Profile: "go-web", Version: "1.26", StartArgv: []string{"./app", "-listen", "{{HOST}}:{{PORT}}"}}
	if _, err := r.Start(context.Background(), Launch{Record: rec, Archive: projectTar(t, "app", "ELF", tar.TypeReg)}); err != nil {
		t.Fatal(err)
	}
	config := controlJSON(t, r, f, rec, "config.json")
	if got := strings.Join(stringsOf(config["argv"]), " "); got != "./app -listen 0.0.0.0:8080" || config["env"] != nil || config["temp"] != nil {
		t.Fatalf("%v", config)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.lastCreate["Image"] != runnerTestImage || f.lastCreate["HostConfig"].(map[string]any)["PidsLimit"] != float64(128) {
		t.Fatalf("%v", f.lastCreate)
	}
}

// A service chooses its environment, so it must reach the application alone:
// LD_PRELOAD in the container's environment would be loaded by the root
// supervisor and by every administrator exec.
func TestStartGivesTheServicesEnvironmentToTheApplicationOnly(t *testing.T) {
	r, f := newServiceRunner(t)
	rec := javaRecord()
	rec.Spec.Env = []EnvVar{{"APP_MODE", "demo"}, {"LD_PRELOAD", "/workspace/evil.so"}, {"PATH", "/data/bin"}, {"HOME", "/data"}, {"JAVA_TOOL_OPTIONS", "-Xmx64m"}, {"EMPTY", ""}}
	if _, err := r.Start(context.Background(), Launch{Record: rec, Archive: jarArchive(t)}); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	env := strings.Join(stringsOf(f.lastCreate["Env"]), " ")
	initEnv := f.lastInitCreate["Env"]
	f.mu.Unlock()
	if env != "HOST=0.0.0.0 PORT=8080 HOME=/tmp PYTHONUNBUFFERED=1 POGO_DATA_DIR=/data PATH=/opt/venv/bin:/usr/local/bin:/usr/bin:/bin" || initEnv != nil {
		t.Fatalf("container environment: %s", env)
	}
	config := controlJSON(t, r, f, rec, "config.json")
	want := map[string]any{"SERVER_PORT": "8080", "APP_MODE": "demo", "LD_PRELOAD": "/workspace/evil.so", "PATH": "/data/bin", "HOME": "/data", "JAVA_TOOL_OPTIONS": "-Xmx64m", "EMPTY": ""}
	if !reflect.DeepEqual(config["env"], want) {
		t.Fatalf("application environment: %v", config["env"])
	}
	if config["temp"] != nil {
		t.Fatal("nothing names the temporary directory any more")
	}
}

func TestStartLimitsProcessesByTheRecordThenTheEntryThenTheDefault(t *testing.T) {
	for _, tc := range []struct {
		profile string
		limit   int
		want    float64
	}{{"java-web", 0, 384}, {"java-web", 200, 200}, {"go-web", 0, 128}, {"go-web", 1024, 1024}} {
		r, f := newServiceRunner(t)
		rec := javaRecord()
		archive := jarArchive(t)
		if tc.profile == "go-web" {
			rec.Spec = Spec{Name: "go", Profile: "go-web", Version: "1.26", StartArgv: []string{"./app"}}
			archive = projectTar(t, "app", "ELF", tar.TypeReg)
		}
		rec.Runtime = RuntimeConfig{InternalPort: 8080, CPUs: 1, MemoryMiB: 512, PidsLimit: tc.limit}
		if _, err := r.Start(context.Background(), Launch{Record: rec, Archive: archive}); err != nil {
			t.Fatal(err)
		}
		f.mu.Lock()
		got := f.lastCreate["HostConfig"].(map[string]any)["PidsLimit"]
		f.mu.Unlock()
		if got != tc.want {
			t.Errorf("%+v: limit %v", tc, got)
		}
	}
}

func TestStartRefusesWhatItCannotRun(t *testing.T) {
	runtime := func(change func(*RuntimeConfig)) func(*Launch) {
		return func(l *Launch) {
			l.Record.Runtime = DefaultPolicy().Runtime()
			change(&l.Record.Runtime)
		}
	}
	argv := func(argv ...string) func(*Launch) { return func(l *Launch) { l.Record.Spec.StartArgv = argv } }
	env := func(name, value string) func(*Launch) {
		return func(l *Launch) { l.Record.Spec.Env = []EnvVar{{name, value}} }
	}
	for name, tc := range map[string]struct {
		change func(*Launch)
		code   string
		text   string
	}{
		"unknown profile":        {func(l *Launch) { l.Record.Spec.Profile = "php-web" }, "PROFILE_UNAVAILABLE", "java-web 17"},
		"unknown version":        {func(l *Launch) { l.Record.Spec.Version = "8" }, "PROFILE_UNAVAILABLE", "java-web 17"},
		"image not present":      {func(l *Launch) { l.Record.Spec.Version = "21" }, "PROFILE_UNAVAILABLE", "not present"},
		"a command not listed":   {argv("sh", "-c", "java"), "PROFILE_UNAVAILABLE", "java"},
		"a path not listed":      {argv("/usr/bin/env", "java"), "PROFILE_UNAVAILABLE", "java"},
		"a build result":         {func(l *Launch) { l.Record.Artifact = &ArtifactRef{BuildID: "wb_1", Digest: "sha256:1"} }, "ARTIFACT_INVALID", "build result"},
		"build steps":            {func(l *Launch) { l.Record.Spec.Build = []BuildStep{{Toolchain: "java", Argv: []string{"mvn"}}} }, "PROFILE_UNAVAILABLE", "build"},
		"old build command":      {func(l *Launch) { l.Record.Spec.BuildArgv = []string{"mvn"} }, "PROFILE_UNAVAILABLE", "build"},
		"artifact without one":   {argv("java", "-jar", "{{ARTIFACT}}"), "START_FAILED", "{{ARTIFACT}}"},
		"unknown template":       {argv("java", "-jar", "app.jar", "{{OWNER}}"), "START_FAILED", "template"},
		"unfinished template":    {argv("java", "-jar", "app.jar", "x{{PORT"), "START_FAILED", "template"},
		"nested template":        {argv("java", "-jar", "app.jar", "{{{PORT}}}"), "START_FAILED", "template"},
		"no command":             {argv(), "START_FAILED", "start_argv"},
		"NUL":                    {argv("java", "a\x00b"), "START_FAILED", "argv"},
		"platform variable":      {env("PORT", "9000"), "INVALID_ARGUMENT", "PORT"},
		"data directory":         {env("POGO_DATA_DIR", "/workspace"), "INVALID_ARGUMENT", "POGO_DATA_DIR"},
		"the profile's port":     {env("SERVER_PORT", "9000"), "INVALID_ARGUMENT", "SERVER_PORT"},
		"variable name":          {env("A=B", "x"), "INVALID_ARGUMENT", "A=B"},
		"variable value":         {env("A", "x\x00y"), "INVALID_ARGUMENT", "A"},
		"too large a value":      {env("A", strings.Repeat("x", 64<<10+1)), "INVALID_ARGUMENT", "A"},
		"too few processes":      {runtime(func(c *RuntimeConfig) { c.PidsLimit = 4 }), "INVALID_RUNNER_CONFIG", "pids"},
		"too many processes":     {runtime(func(c *RuntimeConfig) { c.PidsLimit = 1 << 20 }), "INVALID_RUNNER_CONFIG", "pids"},
		"unknown network layout": {runtime(func(c *RuntimeConfig) { c.Network = "host" }), "INVALID_RUNNER_CONFIG", "network"},
		"unknown restart policy": {runtime(func(c *RuntimeConfig) { c.Restart = "always" }), "INVALID_RUNNER_CONFIG", "restart"},
	} {
		t.Run(name, func(t *testing.T) {
			other := strings.NewReplacer(`"version": "17"`, `"version": "21"`, registryJavaImage, registryJava21).Replace(registryExample)
			r, f := newServiceRunner(t, registryExample, other)
			f.mu.Lock()
			f.missingImages = map[string]bool{registryJava21: true}
			f.mu.Unlock()
			launch := Launch{Record: javaRecord(), Archive: jarArchive(t)}
			tc.change(&launch)
			_, err := r.Start(context.Background(), launch)
			requireCode(t, err, tc.code)
			if !strings.Contains(err.Error(), tc.text) {
				t.Errorf("the refusal does not say why: %v", err)
			}
			if strings.Contains(err.Error(), strings.Repeat("x", 100)) {
				t.Error("the refusal quotes a value")
			}
			f.mu.Lock()
			defer f.mu.Unlock()
			if f.creates != 0 || f.initCreates != 0 || len(f.networks) != 0 || len(f.volumes) != 0 {
				t.Error("a refused start left something behind")
			}
		})
	}
}

// Every field added to the contract makes a record a service's. The test fails
// when a field is added without deciding that here.
func TestServiceRecordCoversEveryFieldOfTheContract(t *testing.T) {
	legacy := runnerRecord()
	legacy.Runtime = DefaultPolicy().Runtime()
	legacy.Spec = Spec{Name: "n", DisplayName: "d", ProjectRoot: "p", Profile: "python-web", StartArgv: []string{"python"}, BuildArgv: []string{"x"}, HealthPath: "/", LeaseSeconds: 1}
	if serviceRecord(legacy) {
		t.Fatal("a website that uses nothing new must stay a website")
	}
	old := map[string]bool{}
	for _, name := range strings.Fields("Name DisplayName ProjectRoot Profile StartArgv BuildArgv HealthPath LeaseSeconds InternalPort CPUs MemoryMiB " +
		"SchemaVersion ServiceID Owner Session Installation Spec Workspace LeaseID Runtime SourceDigest SpecDigest Generation Revision State Phase CreatedAt UpdatedAt LeaseExpiresAt Instance LastError LastHealth TerminalTarget OperationID ControlID Storage StorageWarning") {
		old[name] = true
	}
	check := func(of string, pointer func(*Record) any) {
		kind := reflect.TypeOf(pointer(&legacy)).Elem()
		for i := 0; i < kind.NumField(); i++ {
			name := kind.Field(i).Name
			if old[name] {
				continue
			}
			rec := legacy
			field := reflect.ValueOf(pointer(&rec)).Elem().Field(i)
			switch field.Kind() {
			case reflect.String:
				field.SetString("x")
			case reflect.Int:
				field.SetInt(1)
			case reflect.Slice:
				field.Set(reflect.MakeSlice(field.Type(), 1, 1))
			case reflect.Pointer:
				field.Set(reflect.New(field.Type().Elem()))
			default:
				t.Fatalf("%s.%s: %s", of, name, field.Kind())
			}
			if !serviceRecord(rec) {
				t.Errorf("%s.%s does not make a record a service's", of, name)
			}
		}
	}
	check("Spec", func(r *Record) any { return &r.Spec })
	check("RuntimeConfig", func(r *Record) any { return &r.Runtime })
	check("Record", func(r *Record) any { return r })
}

// Renewing and measuring a running service use the interpreter it was started
// with, even after its entry has left the registry.
func TestRunningServiceDoesNotDependOnTheRegistry(t *testing.T) {
	r, f := newServiceRunner(t, strings.Replace(registryExample, `"/usr/bin/python3"`, `"/opt/supervisor/python3"`, 1), goEntry)
	f.mu.Lock()
	f.imageLabels[registryJavaImage]["io.pogo.web.python"] = "/opt/supervisor/python3"
	f.mu.Unlock()
	rec := javaRecord()
	instance, err := r.Start(context.Background(), Launch{Record: rec, Archive: jarArchive(t)})
	if err != nil {
		t.Fatal(err)
	}
	rec.Instance = instance
	r = useRegistry(t, r, goEntry)
	recorder := recordDocker(r)
	rec.LeaseExpiresAt = time.Now().Add(time.Hour)
	if err := r.Renew(context.Background(), rec); err != nil {
		t.Fatal(err)
	}
	if err := r.ReconcileStorage(context.Background()); err != nil {
		t.Fatal(err)
	}
	execs := 0
	for _, line := range recorder.take() {
		if strings.Contains(line, "/exec {") {
			execs++
			if !strings.Contains(line, `"Cmd":["/opt/supervisor/python3","-I","-c",`) {
				t.Errorf("exec with another interpreter: %.200s", line)
			}
		}
	}
	if execs < 2 {
		t.Fatalf("expected a renewal and a storage check, saw %d execs", execs)
	}
	status, err := r.Inspect(context.Background(), rec)
	if err != nil || !status.Running {
		t.Fatal(status, err)
	}
	if err := r.Stop(context.Background(), rec); err != nil {
		t.Fatal(err)
	}
}
