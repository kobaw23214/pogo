package web

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yosukeno/pogo/webservice"
	"github.com/yosukeno/pogo/webunit"
)

// webUnitResultRunner is a runner that builds, and hands out what it built.
type webUnitResultRunner struct {
	*webServiceBuildRunner
	rmu    sync.Mutex
	refuse error
	breaks bool
	read   []string
}

type webUnitBroken struct{}

func (webUnitBroken) Read([]byte) (int, error) { return 0, errors.New("the runner is gone") }

func newWebUnitResultRunner() *webUnitResultRunner {
	return &webUnitResultRunner{webServiceBuildRunner: &webServiceBuildRunner{webServiceHostRunner: &webServiceHostRunner{running: map[string]bool{}}, builds: map[string]*webservice.Build{}, requests: map[string]webservice.BuildRequest{}, output: map[string]string{}}}
}

func (r *webUnitResultRunner) Capabilities(ctx context.Context) (webservice.Capabilities, error) {
	out, err := r.webServiceBuildRunner.Capabilities(ctx)
	out.Features = append(out.Features, webservice.FeatureArtifactContent, webservice.FeatureSecretsFile)
	return out, err
}

func (r *webUnitResultRunner) ReadArtifact(_ context.Context, owner, digest string) (io.ReadCloser, error) {
	r.rmu.Lock()
	defer r.rmu.Unlock()
	if r.refuse != nil {
		return nil, r.refuse
	}
	r.read = append(r.read, owner+" "+digest)
	var out bytes.Buffer
	w := tar.NewWriter(&out)
	_ = w.WriteHeader(&tar.Header{Name: "app", Typeflag: tar.TypeReg, Mode: 0o755, Size: 6, ModTime: time.Unix(1_700_000_000, 0)})
	_, _ = io.WriteString(w, "binary")
	_ = w.Close()
	if r.breaks && len(r.read)%2 == 0 {
		return io.NopCloser(io.MultiReader(io.LimitReader(&out, 515), webUnitBroken{})), nil
	}
	return io.NopCloser(&out), nil
}

// webUnitPackage is what a package holds.
func webUnitPackage(t *testing.T, data []byte) map[string]string {
	t.Helper()
	r, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{}
	for _, f := range r.File {
		in, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		content, err := io.ReadAll(in)
		if err != nil {
			t.Fatal(err)
		}
		files[f.Name] = string(content)
	}
	return files
}

const webUnitBuilt = `{"schema":1,"name":"shop","profile":"go-web","version":"1.26","build":[{"toolchain":"go","argv":["go","build","-o","app","."]}],"artifact":{"include":["app"],"entry":"app"},"start":["{{ARTIFACT}}"],"health":"/health","env":[{"name":"API_TOKEN","secret":true}]}`

func TestWebUnitDeliveryPackages(t *testing.T) {
	runner := newWebUnitResultRunner()
	w := newWebUnitHarnessOn(t, runner)
	id := w.imported(aliceToken, map[string]string{"pogo-web.json": webUnitBuilt, "main.go": "package main\n", "go.mod": "module shop\n"}, false)["id"].(string)
	path := "/api/web-units/" + id + "/export?kind=delivery"
	refused := w.refused(aliceToken, http.MethodGet, path, "", webunit.CodeNoResult, http.StatusConflict)
	if refused["details"].(map[string]any)["service_version"] != 1.0 {
		t.Fatal(refused)
	}
	w.call(aliceToken, http.MethodPost, "/api/web-units/"+id+"/start", map[string]any{}, http.StatusOK)
	w.ready(aliceToken, id)
	w.call(aliceToken, http.MethodPut, "/api/web-units/"+id+"/secrets/API_TOKEN", map[string]any{"value": "a-value-nobody-else-has"}, http.StatusOK)
	status, data, header := w.send(aliceToken, http.MethodGet, path+"&version=1", "", nil)
	if status != http.StatusOK || header.Get("Content-Type") != "application/zip" || !strings.Contains(header.Get("Content-Disposition"), `filename="shop-`+labelToday(1)+`-delivery.zip"`) || header.Get("Cache-Control") != "no-store" || header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("%d %v %.300s", status, header, data)
	}
	files := webUnitPackage(t, data)
	for _, name := range []string{"source/main.go", "source/pogo-web.json", "artifacts/app", "MANIFEST.json", "Dockerfile", "README.md", "SHA256SUMS"} {
		if files[name] == "" {
			t.Errorf("no %s", name)
		}
	}
	var about map[string]any
	if err := json.Unmarshal([]byte(files["MANIFEST.json"]), &about); err != nil || about["version"] != 1.0 || about["artifacts"].(map[string]any)["entry"] != "app" || !strings.Contains(files["README.md"], "API_TOKEN") {
		t.Fatalf("%v %v", about, err)
	}
	for name, content := range files {
		if strings.Contains(content, "a-value-nobody-else-has") || strings.Contains(content, "single-user") || name != "artifacts/app" && strings.Contains(content, "127.0.0.1:") && strings.Contains(content, "preview") {
			t.Errorf("%s says what it should not", name)
		}
	}
	runner.rmu.Lock()
	if len(runner.read) != 2 || runner.read[0] != runner.read[1] {
		t.Errorf("%v", runner.read)
	}
	// One that breaks off while it is sent does not end like one that is whole.
	runner.breaks = true
	runner.rmu.Unlock()
	req, err := http.NewRequest(http.MethodGet, w.srv.URL+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+aliceToken)
	resp, err := w.srv.Client().Do(req)
	if err == nil {
		_, err = io.ReadAll(resp.Body)
		resp.Body.Close()
	}
	if err == nil {
		t.Fatal("half a package was sent as a whole one")
	}
	runner.rmu.Lock()
	runner.breaks = false
	runner.refuse = &webservice.Error{Code: "RUNNER_CAPACITY", Message: "too much is being read", Retryable: true}
	runner.rmu.Unlock()
	w.refused(aliceToken, http.MethodGet, path, "", "RUNNER_CAPACITY", http.StatusTooManyRequests)
	w.refused(bobToken, http.MethodGet, path, "", "NOT_FOUND", http.StatusNotFound)
	w.refused(aliceToken, http.MethodGet, path+"&version=9", "", "NOT_FOUND", http.StatusNotFound)
	w.refused(aliceToken, http.MethodGet, "/api/web-units/"+id+"/export?kind=image", "", webunit.CodeInvalidArgument, http.StatusBadRequest)
	// What nothing is built of is delivered as it is, also by a platform that does
	// not hand out results; what is built is not.
	plain := newWebUnitHarness(t)
	id = plain.imported(aliceToken, webUnitProject(), false)["id"].(string)
	if status, data, _ = plain.send(aliceToken, http.MethodGet, "/api/web-units/"+id+"/export?kind=delivery", "", nil); status != http.StatusOK {
		t.Fatalf("%d %s", status, data)
	}
	if files = webUnitPackage(t, data); files["artifacts/app.py"] != files["source/app.py"] || files["source/app.py"] == "" {
		t.Fatalf("%v", files)
	}
	silent := newWebUnitHarnessOn(t, newWebUnitResultRunner().webServiceBuildRunner)
	id = silent.imported(aliceToken, map[string]string{"pogo-web.json": strings.Replace(webUnitBuilt, `,"env":[{"name":"API_TOKEN","secret":true}]`, "", 1), "main.go": "package main\n", "go.mod": "module shop\n"}, true)["id"].(string)
	silent.ready(aliceToken, id)
	silent.refused(aliceToken, http.MethodGet, "/api/web-units/"+id+"/export?kind=delivery", "", webunit.CodeDeliveryUnavailable, http.StatusNotImplemented)
}
