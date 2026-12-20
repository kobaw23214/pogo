package webunit

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yosukeno/pogo/webservice"
)

// readable is a manager whose results can be read.
type readable struct {
	*webservice.Manager
	mu    sync.Mutex
	read  func(n int, digest string) (io.ReadCloser, error)
	reads int
	scope webservice.Scope
	asked string
}

func (r *readable) ReadResult(_ context.Context, scope webservice.Scope, service, digest string) (io.ReadCloser, error) {
	r.mu.Lock()
	r.reads++
	n, read := r.reads, r.read
	r.scope, r.asked = scope, service+" "+digest
	r.mu.Unlock()
	return read(n, digest)
}

// resultsHere has the manager's results readable.
func resultsHere(f *fixture) {
	f.wrap = func(m *webservice.Manager) Services {
		f.readable = &readable{Manager: m}
		return f.readable
	}
}

type tarFile struct {
	name, data string
	exec       bool
	dir        bool
	kind       byte
}

func tarOf(t *testing.T, files ...tarFile) []byte {
	t.Helper()
	var out bytes.Buffer
	w := tar.NewWriter(&out)
	for _, f := range files {
		h := &tar.Header{Name: f.name, Typeflag: tar.TypeReg, Size: int64(len(f.data)), Mode: 0o644, ModTime: time.Unix(1_700_000_000, 0)}
		if f.exec {
			h.Mode = 0o755
		}
		if f.dir {
			h.Typeflag, h.Mode = tar.TypeDir, 0o755
		}
		if err := w.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(w, f.data); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

// results is what is read of a result from now on, whichever is asked for.
func (f *fixture) results(data []byte) *readable {
	return f.resultsBy(func(int, string) (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(data)), nil })
}

func (f *fixture) resultsBy(read func(n int, digest string) (io.ReadCloser, error)) *readable {
	f.readable.mu.Lock()
	defer f.readable.mu.Unlock()
	f.readable.reads, f.readable.read = 0, read
	return f.readable
}

func (f *fixture) deliver(id string, number int) (*Package, []byte, error) {
	f.t.Helper()
	p, err := f.host.Export(ctx(), alice, id, KindDelivery, number, "alice")
	if err != nil {
		return nil, nil, err
	}
	var out bytes.Buffer
	err = p.WriteTo(ctx(), &out)
	return p, out.Bytes(), err
}

// checkSums checks a package by its own list of checksums.
func checkSums(t *testing.T, files map[string]string) {
	t.Helper()
	listed := map[string]string{}
	last := ""
	for _, line := range strings.Split(strings.TrimSuffix(files[deliverySums], "\n"), "\n") {
		sum, name, ok := strings.Cut(line, "  ")
		if !ok || name <= last {
			t.Fatalf("%q", line)
		}
		listed[name], last = sum, name
	}
	for name, data := range files {
		name = strings.TrimSuffix(name, "!")
		sum := sha256.Sum256([]byte(data))
		if name != deliverySums && listed[name] != hex.EncodeToString(sum[:]) {
			t.Errorf("%s: %s", name, listed[name])
		}
	}
	if len(listed) != len(files)-1 {
		t.Errorf("%d are listed of %d", len(listed), len(files)-1)
	}
}

func TestADeliveryPackage(t *testing.T) {
	f := newFixture(t, buildsHere, resultsHere, func(f *fixture) {
		f.platform.profiles[2].Arch = "arm64"
		f.platform.profiles[2].DefaultEnv = map[string]string{"TOOL_OPTIONS": "-Dtmp=/data/.tmp -Dx=/data/.tmp/x -Ddata=/data"}
	})
	project := testedProject()
	project[ManifestFile] = strings.Replace(project[ManifestFile], `"health":"/health"`, `"health":"/health","env":[{"name":"APP_MODE","value":"demo \"quoted\" $HOME"},{"name":"API_TOKEN","secret":true}]`, 1)
	project["docs/read me.md"] = "with a space\n"
	project["README.md"] = "the project's own\n"
	id := f.imported(alice, project, true).Unit.ID
	running := f.ready(id)
	mod := &debug.BuildInfo{Path: "demo", Deps: []*debug.Module{{Path: "github.com/x/y", Version: "v1.2.3", Sum: "h1:aaa="}}}
	program := "\x7fELF" + strings.Repeat("\x00", 12) + goInfoBlob("go1.26.1", mod.String())
	r := f.results(tarOf(t, tarFile{name: "app", data: program, exec: true}, tarFile{name: "static", dir: true}, tarFile{name: "static/页面.html", data: "<p>hello</p>"}))
	p, data, err := f.deliver(id, 0)
	if err != nil {
		t.Fatal(err)
	}
	digest := f.lastLaunch().Record.Artifact.Digest
	if r.reads != 2 || r.asked != running.ServiceID+" "+digest || r.scope.Unit != id || r.scope.Owner != alice {
		t.Fatalf("%d reads of %s by %+v", r.reads, r.asked, r.scope)
	}
	slot := f.unit(id).Slot
	if p.FileName != slot+"-"+today(1)+"-delivery.zip" {
		t.Fatal(p.FileName)
	}
	files, exec := unzipped(t, data)
	want := []string{"MANIFEST.json", "Dockerfile", "README.md", "SHA256SUMS", "artifacts/app", "artifacts/static/页面.html"}
	for name := range project {
		want = append(want, deliverySource+strings.TrimSuffix(name, "!"))
	}
	for _, name := range want {
		if _, there := files[name]; !there {
			t.Errorf("%s is missing", name)
		}
	}
	if len(files) != len(want) || files["artifacts/app"] != program || !exec["artifacts/app"] || !exec["source/gen.sh"] || exec["source/main.go"] || files["source/README.md"] != "the project's own\n" {
		t.Fatalf("%d files, want %d", len(files), len(want))
	}
	checkSums(t, files)
	var m map[string]any
	if err = json.Unmarshal([]byte(files["MANIFEST.json"]), &m); err != nil {
		t.Fatal(err)
	}
	wantBuild := map[string]any{
		"steps": []any{map[string]any{"toolchain": "go", "argv": []any{"go", "build", "-o", "app", "."}}}, "include": []any{"app"},
		"toolchains": []any{map[string]any{"name": "go", "version": "1.26", "image_digest": "sha256:image-of-go"}},
	}
	if m["version"] != 1.0 || m["label"] != today(1) || m["name"] != "演示" || m["profile"] != "go-web" || m["runtime_version"] != "1.26" || m["arch"] != "arm64" || !reflect.DeepEqual(m["build"], wantBuild) ||
		!reflect.DeepEqual(m["dependencies"], []any{map[string]any{"ecosystem": "go", "name": "github.com/x/y", "version": "v1.2.3", "checksum": "h1:aaa="}}) {
		t.Fatalf("%s", files["MANIFEST.json"])
	}
	if run := m["run"].(map[string]any); run["health"] != "/health" || run["port"] != 8080.0 || fmt.Sprint(run["env"]) != `[map[name:APP_MODE value:demo "quoted" $HOME] map[name:API_TOKEN secret:true]]` {
		t.Fatalf("%v", run)
	}
	for _, line := range []string{
		"FROM debian:bookworm-slim AS runtime\n", "FROM golang:1.26-bookworm AS build1\n", `ENV CGO_ENABLED="0"`, "COPY source/ ./\n", `RUN ["go","build","-o","app","."]`, "FROM build1 AS collected\n", "FROM runtime AS from-source\n",
		`ENV APP_MODE="demo \"quoted\" \$HOME"`, `ENV PORT="8080"`, `ENV TOOL_OPTIONS="-Dtmp=/tmp -Dx=/tmp/x -Ddata=/data"`, "USER 1000:1000\n", `CMD ["/app/app"]`, "FROM runtime AS from-artifacts\nCOPY --chown=1000:1000 artifacts/ ./\nRUN [\"chmod\",\"0755\",\"/app/app\"]\n",
	} {
		if !strings.Contains(files["Dockerfile"], line) {
			t.Errorf("the Dockerfile lacks %q:\n%s", line, files["Dockerfile"])
		}
	}
	// The version is called what it is called, today's first, in the Dockerfile and the README alike.
	if !strings.Contains(files["Dockerfile"], "# 演示，"+today(1)+"。不需要 Pogo。") || !strings.Contains(files["README.md"], "\n\n"+today(1)+"，") {
		t.Errorf("the version is not named by its label:\n%s\n%s", files["Dockerfile"][:200], files["README.md"][:200])
	}
	for _, text := range []string{"8080", "/health", "POGO_DATA_DIR", "`API_TOKEN`：密钥", "-e API_TOKEN=…", "--target from-source", "linux/arm64", "sha256sum -c SHA256SUMS", "go build -o app ."} {
		if !strings.Contains(files["README.md"], text) {
			t.Errorf("the README lacks %q:\n%s", text, files["README.md"])
		}
	}
	// Nothing of this platform is in it.
	for name, data := range files {
		for _, private := range []string{id, running.ServiceID, alice, "unit:", "bld_", "preview.test", "agent-1"} {
			if strings.Contains(data, private) && name != "artifacts/app" {
				t.Errorf("%s holds %s", name, private)
			}
		}
	}
	entries, err := f.store.Audit(ctx(), alice, id)
	if last := entries[len(entries)-1]; err != nil || last.Action != "export" || last.Detail != "1 delivery" || last.Actor != "alice" {
		t.Fatalf("%+v %v", last, err)
	}
	// What it was built with is known when the build is not any more.
	if err := f.host.update0(id); err != nil {
		t.Fatal(err)
	}
	_, _, err = f.deliver(id, 2)
	wantCode(t, err, CodeNotFound)
	_, err = f.host.Export(ctx(), bob, id, KindDelivery, 0, "bob")
	wantCode(t, err, CodeNotFound)
	_, err = f.host.Export(ctx(), alice, id, "everything", 0, "alice")
	wantCode(t, err, CodeInvalidArgument)
	if source, _ := unzipped(t, f.export(alice, id, 1)); source[OriginFile] == "" || source["main.go"] != project["main.go"] {
		t.Fatal("the source package is another one")
	}
}

// update0 has nothing to do; the toolchains of a version are stored with it.
func (h *Host) update0(id string) error {
	u, err := h.byID(ctx(), id)
	if err != nil {
		return err
	}
	v, err := h.version(ctx(), id, 1)
	if err != nil {
		return err
	}
	images, err := h.runToolchains(ctx(), u.ID, v.BuildID)
	if err == nil && images["go"] != "sha256:image-of-go" {
		err = fmt.Errorf("%v", images)
	}
	return err
}

// What is not built runs from its source, and that is what is delivered.
func TestADeliveryOfWhatIsNotBuilt(t *testing.T) {
	f := newFixture(t)
	manifest := strings.Replace(plainManifest, `"health"`, `"artifact":{"include":["app.py","lib/**"],"entry":"app.py"},"health"`, 1)
	manifest = strings.Replace(manifest, `"app.py"]`, `"{{ARTIFACT}}"]`, 1)
	id := f.imported(alice, merged(plainProject(), map[string]string{ManifestFile: manifest}), false).Unit.ID
	_, data, err := f.deliver(id, 0)
	if err != nil {
		t.Fatal(err)
	}
	files, _ := unzipped(t, data)
	checkSums(t, files)
	if files["artifacts/app.py"] != plainProject()["app.py"] || files["artifacts/lib/util.py"] == "" || files["artifacts/run.sh"] != "" || files["source/run.sh"] == "" {
		t.Fatalf("%v", files)
	}
	for _, line := range []string{"FROM python:3.11-slim-bookworm AS runtime\n", `ENV PYTHONUNBUFFERED="1"`, `CMD ["python3","/app/app.py"]`, "FROM python:3.11-slim-bookworm AS build0\n"} {
		if !strings.Contains(files["Dockerfile"], line) {
			t.Errorf("the Dockerfile lacks %q:\n%s", line, files["Dockerfile"])
		}
	}
	// All of it, when the manifest says nothing of it.
	id = f.imported(alice, plainProject(), false).Unit.ID
	if _, data, err = f.deliver(id, 0); err != nil {
		t.Fatal(err)
	}
	files, exec := unzipped(t, data)
	if files["artifacts/run.sh"] == "" || !exec["artifacts/run.sh"] || files["artifacts/资料/说明.txt"] == "" {
		t.Fatalf("%v", files)
	}
	if !strings.Contains(files["Dockerfile"], `CMD ["python3","app.py"]`) {
		t.Fatal(files["Dockerfile"])
	}
}

// Without what was built there is nothing to deliver, and it is said why.
func TestADeliveryThatCannotBeMade(t *testing.T) {
	f := newFixture(t, buildsHere)
	id := f.imported(alice, testedProject(), true).Unit.ID
	f.ready(id)
	_, _, err := f.deliver(id, 0)
	wantCode(t, err, CodeDeliveryUnavailable) // a platform that does not hand it out
	f = newFixture(t, buildsHere, resultsHere)
	id = f.imported(alice, testedProject(), false).Unit.ID
	_, _, err = f.deliver(id, 0)
	wantCode(t, err, CodeNoResult) // never built
	if _, err = f.host.Start(ctx(), alice, id, "alice"); err != nil {
		t.Fatal(err)
	}
	f.ready(id)
	f.resultsBy(func(int, string) (io.ReadCloser, error) {
		return nil, webservice.Fail(webservice.CodeArtifactInvalid, "gone")
	})
	_, _, err = f.deliver(id, 0)
	wantCode(t, err, CodeNoResult)
	if details(err)["service_version"] != 1 {
		t.Fatalf("%v", details(err))
	}
	f.resultsBy(func(int, string) (io.ReadCloser, error) {
		return nil, &webservice.Error{Code: "RUNNER_CAPACITY", Message: "busy", Retryable: true}
	})
	_, _, err = f.deliver(id, 0)
	wantCode(t, err, "RUNNER_CAPACITY")
	for name, files := range map[string][]tarFile{
		"a name that leaves":        {{name: "../x", data: "x"}},
		"an absolute name":          {{name: "/x", data: "x"}},
		"a name of two lines":       {{name: "a\nb", data: "x"}},
		"a name that is no text":    {{name: "a\xffb", data: "x"}},
		"a name of Windows":         {{name: `a\b`, data: "x"}},
		"the same name twice":       {{name: "a", data: "x"}, {name: "./a", data: "y"}},
		"nothing but a directory's": {{name: ".", data: "x"}},
	} {
		f.results(tarOf(t, files...))
		_, _, err = f.deliver(id, 0)
		if code(err) != CodePackageRejected {
			t.Errorf("%s: %v", name, err)
		}
	}
	// One that ends before its end is none.
	whole := tarOf(t, tarFile{name: "app", data: strings.Repeat("x", 5000)})
	f.results(whole[:3000])
	if _, _, err = f.deliver(id, 0); err == nil || strings.Contains(err.Error(), f.dir) {
		t.Fatalf("%v", err)
	}
}

// A value that a build left somewhere does not leave with a package, nor does
// one in the source.
func TestADeliveryWithASecretInIt(t *testing.T) {
	f := newFixture(t, buildsHere, resultsHere)
	id := f.imported(alice, testedProject(), true).Unit.ID
	f.ready(id)
	const value = "sk-not-to-be-delivered-0123456789"
	if _, err := f.host.SetSecret(ctx(), alice, id, "API_TOKEN", value, "alice"); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string]string{"plain": "x" + value + "y", "over the edge of a block": strings.Repeat("z", 64<<10-10) + value} {
		r := f.results(tarOf(t, tarFile{name: "app", data: "fine"}, tarFile{name: "conf/settings.json", data: data}))
		_, _, err := f.deliver(id, 0)
		wantCode(t, err, CodeSecretInSource)
		if text := fmt.Sprintf("%v %v", err, details(err)); strings.Contains(text, value) || !strings.Contains(text, "conf/settings.json") || !strings.Contains(text, "API_TOKEN") || r.reads != 1 {
			t.Errorf("%s: %s, read %d times", name, text, r.reads)
		}
	}
	// Inside an archive it is found as well.
	jar := zipOf(t, zipFile{name: "application.properties", data: strings.Repeat("a=b\n", 1000) + "token=" + value, streamed: true})
	f.results(tarOf(t, tarFile{name: "app", data: "fine"}, tarFile{name: "app.jar", data: string(jar)}))
	_, _, err := f.deliver(id, 0)
	wantCode(t, err, CodeSecretInSource)
	if text := fmt.Sprint(details(err)); !strings.Contains(text, "app.jar!/application.properties") {
		t.Fatal(text)
	}
	boot := zipOf(t, zipFile{name: "BOOT-INF/lib/x-1.jar", data: string(jar), stored: true})
	f.results(tarOf(t, tarFile{name: "boot.jar", data: string(boot)}))
	_, _, err = f.deliver(id, 0)
	wantCode(t, err, CodeSecretInSource)
	f.results(tarOf(t, tarFile{name: "app", data: "fine"}))
	if _, _, err = f.deliver(id, 0); err != nil {
		t.Fatal(err)
	}
}

// An archive that unpacks to very much is not looked through to its end. Of its
// dependencies that is said; with a secret to look for there is no package.
func TestAnArchiveThatUnpacksToVeryMuch(t *testing.T) {
	old := inventoryUnpacked
	inventoryUnpacked = 1 << 20
	t.Cleanup(func() { inventoryUnpacked = old })
	f := newFixture(t, buildsHere, resultsHere)
	id := f.imported(alice, testedProject(), true).Unit.ID
	f.ready(id)
	pom := zipFile{name: "META-INF/maven/org.demo/b/pom.properties", data: "groupId=org.demo\nartifactId=b\nversion=1\n"}
	fits := zipOf(t, pom, zipFile{name: "zeros", data: strings.Repeat("\x00", 1<<19)})
	bomb := zipOf(t, zipFile{name: "zeros", data: strings.Repeat("\x00", 1<<20)}, pom)
	result := tarOf(t, tarFile{name: "app", data: "fine"}, tarFile{name: "lib/a-1.jar", data: string(fits)}, tarFile{name: "lib/b-1.jar", data: string(bomb)})
	f.results(result)
	_, data, err := f.deliver(id, 0)
	if err != nil {
		t.Fatal(err)
	}
	files, _ := unzipped(t, data)
	if about := files[deliveryManifest]; !strings.Contains(about, `"org.demo:b"`) || !strings.Contains(about, "lib/b-1.jar: "+errUnpacked.Error()) || strings.Contains(about, "lib/a-1.jar: ") || files["artifacts/lib/b-1.jar"] != string(bomb) {
		t.Fatal(about)
	}
	if _, err = f.host.SetSecret(ctx(), alice, id, "API_TOKEN", "a-value-to-look-for", "alice"); err != nil {
		t.Fatal(err)
	}
	if _, _, err = f.deliver(id, 0); code(err) != CodePackageRejected || len(problemsOf(err)) != 1 || problemsOf(err)[0].Code != "TOO_LARGE" || problemsOf(err)[0].Limit != 1<<20 || !strings.HasPrefix(asError(err).Message, "the package cannot be made: ") {
		t.Fatal(err)
	}
	f.results(tarOf(t, tarFile{name: "lib/a-1.jar", data: string(fits)}))
	if _, _, err = f.deliver(id, 0); err != nil {
		t.Fatal(err)
	}
}

// Steps that run elsewhere than in the project's own directory run there in
// the Dockerfile too, and the README says so.
func TestARecipeWithStepsInTheirOwnDirectories(t *testing.T) {
	m := Manifest{Profile: "go-web", Version: "1.26", Start: []string{"{{ARTIFACT}}"}, Artifact: &webservice.ArtifactSpec{Include: []string{"server/app"}, Entry: "server/app"},
		Build: []webservice.BuildStep{{Toolchain: "node", Argv: []string{"npm", "run", "build"}, Workdir: "web"}, {Toolchain: "go", Argv: []string{"go", "build", "-o", "app", "."}, Workdir: "server"}, {Toolchain: "go", Argv: []string{"go", "vet", "./..."}, Workdir: "."}}}
	a := about{Runtime: "1.26", Build: aboutBuild{Toolchains: []aboutToolchain{{Name: "node", Version: "24"}, {Name: "go", Version: "1.26"}}}}
	r := newRecipe(Unit{Name: "两个目录", Slot: "two"}, Version{Number: 3, Manifest: m}, "server/app", a, webservice.CapabilityView{})
	docker, readme := string(r.dockerfile()), string(r.readme())
	for _, line := range []string{
		"FROM node:24-bookworm-slim AS build1\n", "WORKDIR /src/web\nRUN [\"npm\",\"run\",\"build\"]\nWORKDIR /src\n",
		"FROM golang:1.26-bookworm AS build2\n", "COPY --from=build1 /src/ ./\n", "WORKDIR /src/server\nRUN [\"go\",\"build\",\"-o\",\"app\",\".\"]\nWORKDIR /src\n",
		"RUN [\"go\",\"vet\",\"./...\"]\n", "FROM build2 AS collected\n", `CMD ["/app/server/app"]`,
	} {
		if !strings.Contains(docker, line) {
			t.Errorf("the Dockerfile lacks %q:\n%s", line, docker)
		}
	}
	if strings.Contains(docker, "WORKDIR /src/.\n") {
		t.Errorf("%s", docker)
	}
	if !strings.Contains(readme, "(cd web && npm run build)\n(cd server && go build -o app .)\ngo vet ./...\n") {
		t.Errorf("%s", readme)
	}
}

// What a result says it was made of is kept as far as there is room.
func TestAResultThatSaysVeryMuch(t *testing.T) {
	old := inventoryRoom
	inventoryRoom = 64 << 10
	t.Cleanup(func() { inventoryRoom = old })
	f := newFixture(t, buildsHere, resultsHere)
	id := f.imported(alice, testedProject(), true).Unit.ID
	f.ready(id)
	entries := []zipFile{}
	for i := range 2000 {
		entries = append(entries, zipFile{name: fmt.Sprintf("META-INF/maven/org.demo/b%d/pom.properties", i), data: fmt.Sprintf("groupId=org.demo\nartifactId=b%d\nversion=1\n", i)})
	}
	mod := &debug.BuildInfo{Path: "demo"}
	for i := range 2000 {
		mod.Deps = append(mod.Deps, &debug.Module{Path: fmt.Sprintf("github.com/x/y%d", i), Version: "v1.2.3", Sum: "h1:aaa="})
	}
	program := "\x7fELF" + strings.Repeat("\x00", 12) + goInfoBlob("go1.26.1", mod.String())
	for name, files := range map[string][]tarFile{
		"a jar":     {{name: "app", data: "fine"}, {name: "app.jar", data: string(zipOf(t, entries...))}},
		"a program": {{name: "app", data: program, exec: true}},
	} {
		f.results(tarOf(t, files...))
		_, data, err := f.deliver(id, 0)
		if err != nil {
			t.Fatal(err)
		}
		opened, _ := unzipped(t, data)
		var m struct {
			Dependencies []Dependency `json:"dependencies"`
			Incomplete   []string     `json:"dependencies_incomplete"`
		}
		if err = json.Unmarshal([]byte(opened[deliveryManifest]), &m); err != nil || len(m.Dependencies) > 1000 || !slices.Contains(m.Incomplete, "there are more dependencies than are listed") || len(m.Incomplete) != 1 {
			t.Errorf("%s: %d dependencies, %v %v", name, len(m.Dependencies), m.Incomplete, err)
		}
	}
}

// What is sent is what was looked at, or what is sent does not open.
func TestAResultThatChangesWhileItIsSent(t *testing.T) {
	f := newFixture(t, buildsHere, resultsHere)
	id := f.imported(alice, testedProject(), true).Unit.ID
	f.ready(id)
	first := tarOf(t, tarFile{name: "app", data: "one", exec: true}, tarFile{name: "b", data: "two"})
	for name, second := range map[string]func() (io.ReadCloser, error){
		"another content": func() (io.ReadCloser, error) {
			return io.NopCloser(bytes.NewReader(tarOf(t, tarFile{name: "app", data: "0ne", exec: true}, tarFile{name: "b", data: "two"}))), nil
		},
		"another length": func() (io.ReadCloser, error) {
			return io.NopCloser(bytes.NewReader(tarOf(t, tarFile{name: "app", data: "one!", exec: true}, tarFile{name: "b", data: "two"}))), nil
		},
		"a file more": func() (io.ReadCloser, error) {
			return io.NopCloser(bytes.NewReader(tarOf(t, tarFile{name: "app", data: "one", exec: true}, tarFile{name: "b", data: "two"}, tarFile{name: "c", data: "x"}))), nil
		},
		"a file less": func() (io.ReadCloser, error) {
			return io.NopCloser(bytes.NewReader(tarOf(t, tarFile{name: "app", data: "one", exec: true}))), nil
		},
		"gone": func() (io.ReadCloser, error) { return nil, webservice.Fail(webservice.CodeArtifactInvalid, "gone") },
		"broken off": func() (io.ReadCloser, error) {
			return io.NopCloser(io.MultiReader(bytes.NewReader(first[:600]), failing{})), nil
		},
		"not what it should be, known at its end": func() (io.ReadCloser, error) {
			return io.NopCloser(io.MultiReader(bytes.NewReader(first), failing{})), nil
		},
	} {
		f.resultsBy(func(n int, _ string) (io.ReadCloser, error) {
			if n == 1 {
				return io.NopCloser(bytes.NewReader(first)), nil
			}
			return second()
		})
		p, data, err := f.deliver(id, 0)
		if p == nil || err == nil {
			t.Errorf("%s: %v", name, err)
		}
		if _, err = zip.NewReader(bytes.NewReader(data), int64(len(data))); err == nil {
			t.Errorf("%s: what was sent opens", name)
		}
	}
	f.resultsBy(func(int, string) (io.ReadCloser, error) {
		return io.NopCloser(io.MultiReader(bytes.NewReader(first), failing{})), nil
	})
	if p, data, err := f.deliver(id, 0); err == nil || p != nil || len(data) > 0 {
		t.Fatalf("one that is not sound was offered: %v", err)
	}
	// One that is not wanted any more stops.
	r := f.results(first)
	p, err := f.host.Export(ctx(), alice, id, KindDelivery, 0, "alice")
	if err != nil || r.reads != 1 {
		t.Fatal(err)
	}
	stopped, stop := context.WithCancel(ctx())
	stop()
	if err = p.WriteTo(stopped, io.Discard); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

type failing struct{}

func (failing) Read([]byte) (int, error) { return 0, errors.New("the runner is gone") }

// None of a result is kept in memory, however large it is.
func TestALargeResultIsNotKeptInMemory(t *testing.T) {
	f := newFixture(t, buildsHere, resultsHere)
	id := f.imported(alice, testedProject(), true).Unit.ID
	f.ready(id)
	if _, err := f.host.SetSecret(ctx(), alice, id, "API_TOKEN", "a-value-to-look-for", "alice"); err != nil {
		t.Fatal(err)
	}
	const size = 96 << 20
	most := uint64(0)
	f.resultsBy(func(int, string) (io.ReadCloser, error) {
		in, out := io.Pipe()
		go func() {
			w := tar.NewWriter(out)
			_ = w.WriteHeader(&tar.Header{Name: "app", Typeflag: tar.TypeReg, Size: size, Mode: 0o755})
			block := bytes.Repeat([]byte("0123456789abcdef"), 4096)
			for sent := 0; sent < size; sent += len(block) {
				if _, err := w.Write(block); err != nil {
					return
				}
				if sent%(16<<20) == 0 {
					var m runtime.MemStats
					runtime.GC()
					runtime.ReadMemStats(&m)
					most = max(most, m.HeapAlloc)
				}
			}
			_ = out.CloseWithError(w.Close())
		}()
		return in, nil
	})
	var m runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&m)
	before := m.HeapAlloc
	p, err := f.host.Export(ctx(), alice, id, KindDelivery, 0, "alice")
	if err == nil {
		err = p.WriteTo(ctx(), io.Discard)
	}
	if err != nil {
		t.Fatal(err)
	}
	if most > before+24<<20 {
		t.Fatalf("%d MiB were kept", (most-before)>>20)
	}
}

func TestWhichFilesAPatternTakesIn(t *testing.T) {
	for _, tc := range []struct {
		pattern, name string
		want          bool
	}{
		{"app", "app", true}, {"app", "apps", false}, {"app", "x/app", false}, {"dist", "dist/a/b.js", true}, {"dist/**", "dist/a/b.js", true}, {"dist/**", "dist", false}, {"dist/*", "dist/a.js", true},
		{"dist/*", "dist/a/b.js", true}, // a directory it matches is taken in with all it holds
		{"target/demo-*.jar", "target/demo-1.0.jar", true}, {"target/demo-*.jar", "target/x/demo-1.0.jar", false}, {"**/*.html", "a/b/c.html", true}, {"**/*.html", "c.html", true}, {"**/*.html", "c.htm", false},
		{"a/**/z", "a/z", true}, {"a/**/z", "a/b/c/z", true}, {"a/**/z", "a/b/c/y", false}, {".", "anything/at/all", true}, {"./app", "app", true}, {"[ab].txt", "a.txt", true}, {"**", "x/y", true},
	} {
		if got := includes(tc.pattern, tc.name); got != tc.want {
			t.Errorf("%s of %s: %v", tc.pattern, tc.name, got)
		}
	}
}
