package web

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
	"github.com/yosukeno/pogo/webservice"
	"github.com/yosukeno/pogo/webunit"
)

// A runner and a gateway that both support Web services.
type webUnitRunner struct {
	*webServiceHostRunner
	old      bool
	stuck    bool // what runs cannot be stopped
	launches []webservice.Launch
}

func (r *webUnitRunner) Stop(ctx context.Context, rec webservice.Record) error {
	r.mu.Lock()
	stuck := r.stuck
	r.mu.Unlock()
	if stuck {
		return errors.New("fixture runner unavailable")
	}
	return r.webServiceHostRunner.Stop(ctx, rec)
}

func (r *webUnitRunner) Start(ctx context.Context, l webservice.Launch) (webservice.Instance, error) {
	r.mu.Lock()
	r.launches = append(r.launches, l)
	r.mu.Unlock()
	return r.webServiceHostRunner.Start(ctx, l)
}

func (r *webUnitRunner) Capabilities(context.Context) (webservice.Capabilities, error) {
	if r.old {
		return webservice.Capabilities{}, webservice.Fail("NOT_FOUND", "unknown action")
	}
	return webservice.Capabilities{Profiles: []webservice.ProfileInfo{{Profile: "python-web", Version: "3.11", Run: true}, {Profile: "go-web", Version: "1.26", Run: true}}, Features: []string{webservice.FeatureSecretsFile, webservice.FeatureRestartLoop}}, nil
}

type webUnitGateway struct{ webServiceHostGateway }

func (webUnitGateway) Capabilities(context.Context) (webservice.GatewayCapabilities, error) {
	return webservice.GatewayCapabilities{WebsitePool: "10.213.0.0/16", DropsWebsitePeers: true}, nil
}

type webUnitHarness struct {
	*muHarness
	runner  *webUnitRunner
	managed *webservice.Manager
	dir     string
	agent   string
}

func newWebUnitHarness(t *testing.T, change ...func(*webUnitRunner)) *webUnitHarness {
	t.Helper()
	runner := &webUnitRunner{webServiceHostRunner: &webServiceHostRunner{running: map[string]bool{}}}
	for _, c := range change {
		c(runner)
	}
	w := newWebUnitHarnessOn(t, runner)
	w.runner = runner
	return w
}

func newWebUnitHarnessOn(t *testing.T, runner webservice.Runner) *webUnitHarness {
	t.Helper()
	w := &webUnitHarness{}
	var err error
	if w.dir, err = filepath.EvalSymlinks(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	store, err := webunit.Open(webunit.Options{Dir: filepath.Join(w.dir, "units"), KeyFile: filepath.Join(w.dir, "private", "unit-secrets.key"), Limits: webunit.Limits{PackageBytes: 1 << 20}})
	if err != nil {
		t.Fatal(err)
	}
	w.managed, err = webservice.NewManager(webservice.Options{Root: filepath.Join(w.dir, "private"), Installation: "unit-http", Runner: runner, Gateway: webUnitGateway{}, Secrets: store, PollInterval: 10 * time.Millisecond, HealthInterval: 20 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	host := webunit.Serve(w.managed, store)
	t.Cleanup(func() { _ = w.managed.Close(); _ = host.Close() })
	w.muHarness, w.agent = newRoomHarness(t, func(int) (llm.Response, error) {
		t.Error("service management contacted the model")
		return llm.Response{}, nil
	}, func(c *Config) { c.WebServices = w.managed })
	return w
}

const webUnitManifest = `{"schema":1,"name":"demo","profile":"python-web","version":"3.11","start":["python3","app.py"],"health":"/health","env":[{"name":"APP_MODE","value":"demo"},{"name":"API_TOKEN","secret":true}]}`

func webUnitZip(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var out bytes.Buffer
	w := zip.NewWriter(&out)
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		entry, err := w.Create(name)
		if err == nil {
			_, err = io.WriteString(entry, files[name])
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func webUnitProject() map[string]string {
	return map[string]string{"pogo-web.json": webUnitManifest, "app.py": "print('hello')\n"}
}

// send issues a request with a body of any kind.
func (w *webUnitHarness) send(bearer, method, path, kind string, body []byte) (int, []byte, http.Header) {
	w.t.Helper()
	req, err := http.NewRequest(method, w.srv.URL+path, bytes.NewReader(body))
	if err != nil {
		w.t.Fatal(err)
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	if kind != "" {
		req.Header.Set("Content-Type", kind)
	}
	resp, err := w.srv.Client().Do(req)
	if err != nil {
		w.t.Fatal(err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		w.t.Fatal(err)
	}
	return resp.StatusCode, data, resp.Header
}

// call is a JSON request that must succeed.
func (w *webUnitHarness) call(bearer, method, path string, body any, want int) map[string]any {
	w.t.Helper()
	text := ""
	if body != nil {
		text = studioBody(body.(map[string]any))
	}
	data := w.expect(bearer, method, path, text, want)
	answer := map[string]any{}
	if len(data) > 0 {
		if err := json.Unmarshal(data, &answer); err != nil {
			w.t.Fatalf("%s %s: %s %v", method, path, data, err)
		}
	}
	return answer
}

// refused is a JSON request that must be refused with a code.
func (w *webUnitHarness) refused(bearer, method, path, body, code string, want int) map[string]any {
	w.t.Helper()
	answer := map[string]any{}
	data := w.expect(bearer, method, path, body, want)
	if err := json.Unmarshal(data, &answer); err != nil || answer["code"] != code {
		w.t.Fatalf("%s %s: want %s, got %s", method, path, code, data)
	}
	return answer
}

func (w *webUnitHarness) imported(bearer string, files map[string]string, start bool) map[string]any {
	w.t.Helper()
	status, data, _ := w.send(bearer, http.MethodPost, "/api/web-units/import?agent="+w.agent, "application/zip", webUnitZip(w.t, files))
	var checked map[string]any
	if err := json.Unmarshal(data, &checked); err != nil || status != http.StatusOK {
		w.t.Fatalf("%d %s", status, data)
	}
	return w.call(bearer, http.MethodPost, "/api/web-units/import/"+checked["token"].(string)+"/confirm", map[string]any{"mode": "new", "name": "演示", "start": start, "health": "/health"}, http.StatusCreated)
}

func (w *webUnitHarness) ready(bearer, id string) map[string]any {
	w.t.Helper()
	var unit map[string]any
	waitFor(w.t, 10*time.Second, func() bool {
		unit = w.call(bearer, http.MethodGet, "/api/web-units/"+id, nil, http.StatusOK)
		return unit["state"] == "ready" && unit["activation"] == nil
	})
	return unit
}

func TestWebUnitsBelongToTheAccountThatIsSignedIn(t *testing.T) {
	w := newWebUnitHarness(t)
	id := w.imported(aliceToken, webUnitProject(), true)["id"].(string)
	w.ready(aliceToken, id)
	w.call(aliceToken, http.MethodPut, "/api/web-units/"+id+"/secrets/API_TOKEN", map[string]any{"value": "a-value-of-alices"}, http.StatusOK)
	unit := "/api/web-units/" + id
	requests := []struct{ method, path, body string }{
		{"GET", unit, ""}, {"GET", unit + "/export", ""}, {"POST", unit + "/start", "{}"}, {"POST", unit + "/stop", "{}"}, {"POST", unit + "/restart", "{}"},
		{"POST", unit + "/open", "{}"}, {"GET", unit + "/config", ""}, {"PATCH", unit + "/config", `{"env":{"A":"b"}}`}, {"PUT", unit + "/secrets/API_TOKEN", `{"value":"x"}`},
		{"DELETE", unit + "/secrets/API_TOKEN", ""}, {"GET", unit + "/versions", ""}, {"GET", unit + "/versions/1", ""}, {"GET", unit + "/versions/1/files", ""},
		{"GET", unit + "/versions/1/files?path=app.py", ""}, {"GET", unit + "/versions/1/diff", ""}, {"POST", unit + "/versions", `{"base":1,"files":[{"path":"app.py","content":"x"}]}`},
		{"POST", unit + "/versions/1/activate", "{}"}, {"GET", unit + "/logs", ""}, {"GET", unit + "/usage", ""}, {"GET", unit + "/usage/history", ""}, {"GET", unit + "/usage/history?since=1", ""}, {"DELETE", unit, ""},
		{"PATCH", unit, `{"agent":"` + w.agent + `"}`}, {"GET", unit + "/builds", ""}, {"GET", unit + "/builds/bld_00000000000000000000000000000000", ""},
		{"GET", unit + "/builds/bld_00000000000000000000000000000000/logs?step=1", ""}, {"POST", unit + "/builds/bld_00000000000000000000000000000000/cancel", "{}"},
		{"GET", unit + "/builds/bld_00000000000000000000000000000000/missing", ""},
		{"GET", unit + "/requests", ""}, {"GET", unit + "/requests?state=pending", ""}, {"POST", unit + "/requests/wr_000000000000000000000000/accept", "{}"}, {"POST", unit + "/requests/wr_000000000000000000000000/decline", `{"reason":"x"}`},
	}
	for _, q := range requests {
		// Another account, and the administrator with the deployment's own
		// token, gets the same answer as for a unit that does not exist.
		for _, bearer := range []string{bobToken, w.token} {
			data := w.expect(bearer, q.method, q.path, q.body, http.StatusNotFound)
			missing := w.expect(bearer, q.method, strings.Replace(q.path, id, "wu_000000000000000000000000", 1), q.body, http.StatusNotFound)
			if !bytes.Equal(data, missing) || strings.Contains(string(data), id) {
				t.Errorf("%s %s tells units apart: %s / %s", q.method, q.path, data, missing)
			}
		}
		if status, data, _ := w.send("", q.method, q.path, "application/json", []byte(q.body)); status != http.StatusUnauthorized {
			t.Errorf("%s %s without signing in: %d %s", q.method, q.path, status, data)
		}
	}
	for _, bearer := range []string{bobToken, w.token} {
		if list := w.call(bearer, http.MethodGet, "/api/web-units", nil, http.StatusOK); len(list["units"].([]any)) != 0 {
			t.Errorf("another account lists %v", list["units"])
		}
	}
	mine := w.call(aliceToken, http.MethodGet, "/api/web-units?agent="+w.agent, nil, http.StatusOK)
	if units := mine["units"].([]any); len(units) != 1 || units[0].(map[string]any)["id"] != id || units[0].(map[string]any)["agent"] != w.agent {
		t.Fatalf("%v", mine)
	}
	if other := w.call(aliceToken, http.MethodGet, "/api/web-units?agent=another", nil, http.StatusOK); len(other["units"].([]any)) != 0 {
		t.Fatalf("%v", other)
	}
	if quota := mine["quota"].(map[string]any); quota["current"] != 1.0 || quota["limit"] != 10.0 {
		t.Fatalf("%v", quota)
	}
	platform := mine["platform"].(map[string]any)
	if platform["ready"] != true || len(platform["profiles"].([]any)) != 2 {
		t.Fatalf("%v", platform)
	}
	// What was tried changed nothing.
	if v := w.call(aliceToken, http.MethodGet, unit, nil, http.StatusOK); v["state"] != "ready" || v["latest_version"] != 1.0 || v["generation"] != 1.0 {
		t.Fatalf("%v", v)
	}
}

func TestWebUnitsAreNotThereWithoutTheFeature(t *testing.T) {
	h := newMultiuserHarness(t, func(int) (llm.Response, error) { return llm.Response{}, nil })
	for _, q := range []struct{ method, path string }{{"GET", "/api/web-units"}, {"POST", "/api/web-units"}, {"POST", "/api/web-units/import"}, {"GET", "/api/web-units/wu_x"}} {
		if data := h.expect(aliceToken, q.method, q.path, "", http.StatusServiceUnavailable); !strings.Contains(string(data), "FEATURE_DISABLED") {
			t.Errorf("%s %s: %s", q.method, q.path, data)
		}
	}
	// A store that could not be opened takes its own routes with it, only.
	managed := newWebServiceHostManager(t)
	h = newMultiuserHarness(t, func(int) (llm.Response, error) { return llm.Response{}, nil }, func(c *Config) { c.WebServices = managed })
	if data := h.expect(aliceToken, "GET", "/api/web-units", "", http.StatusServiceUnavailable); !strings.Contains(string(data), webunit.CodeUnitsUnavailable) {
		t.Errorf("%s", data)
	}
	sid := h.createAs(aliceToken)
	h.expect(aliceToken, "GET", "/api/sessions/"+sid+"/web-services", "", http.StatusOK)
}

func TestWebUnitPackagesComeInAndGoOut(t *testing.T) {
	w := newWebUnitHarness(t)
	project := webUnitProject()
	data := webUnitZip(t, project)
	// As the whole body, and as a form.
	var form bytes.Buffer
	writer := multipart.NewWriter(&form)
	_ = writer.WriteField("comment", "not the file")
	part, err := writer.CreateFormFile("file", "package.zip")
	if err == nil {
		_, err = part.Write(data)
	}
	if err != nil || writer.Close() != nil {
		t.Fatal(err)
	}
	var tokens []string
	for kind, body := range map[string][]byte{"application/zip": data, "": data, writer.FormDataContentType(): form.Bytes()} {
		status, answer, _ := w.send(aliceToken, http.MethodPost, "/api/web-units/import?agent="+w.agent, kind, body)
		var checked map[string]any
		if err := json.Unmarshal(answer, &checked); err != nil || status != http.StatusOK {
			t.Fatalf("%s: %d %s", kind, status, answer)
		}
		if checked["mode"] != "new" || checked["profile"] != "python-web" || checked["guessed"] != false || checked["name"] != "demo" || checked["health"] != "/health" || checked["files"] != 2.0 || checked["runnable"] != true || fmt.Sprint(checked["secrets"]) != "[API_TOKEN]" {
			t.Fatalf("%s: %s", kind, answer)
		}
		tokens = append(tokens, checked["token"].(string))
	}
	w.expect(bobToken, http.MethodDelete, "/api/web-units/import/"+tokens[0], "", http.StatusGone)
	w.expect(aliceToken, http.MethodDelete, "/api/web-units/import/"+tokens[0], "", http.StatusNoContent)
	w.refused(aliceToken, http.MethodPost, "/api/web-units/import/"+tokens[0]+"/confirm", `{"mode":"new"}`, webunit.CodeImportExpired, http.StatusGone)
	w.refused(bobToken, http.MethodPost, "/api/web-units/import/"+tokens[1]+"/confirm", `{"mode":"new"}`, webunit.CodeImportExpired, http.StatusGone)
	w.refused(aliceToken, http.MethodPost, "/api/web-units/import/"+tokens[1]+"/confirm", `{"mode":"update"}`, webunit.CodeNotAnUpdate, http.StatusBadRequest)
	made := w.call(aliceToken, http.MethodPost, "/api/web-units/import/"+tokens[1]+"/confirm", map[string]any{"mode": "new", "name": "演示", "start": false}, http.StatusCreated)
	id := made["id"].(string)
	if made["name"] != "演示" || made["created"] != true || made["version"] != 1.0 || made["unchanged"] != false || made["state"] != "stopped" || made["agent"] != w.agent || made["created_by"] != "alice" {
		t.Fatalf("%v", made)
	}
	status, packed, header := w.send(aliceToken, http.MethodGet, "/api/web-units/"+id+"/export?kind=source&version=1", "", nil)
	if status != http.StatusOK || header.Get("Content-Type") != "application/zip" || !strings.Contains(header.Get("Content-Disposition"), `attachment; filename="demo-`+labelToday(1)+`-source.zip"`) || header.Get("Cache-Control") != "no-store" || header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("%d %v", status, header)
	}
	archive, err := zip.NewReader(bytes.NewReader(packed), int64(len(packed)))
	if err != nil {
		t.Fatal(err)
	}
	outside := map[string]string{}
	for _, f := range archive.File {
		in, _ := f.Open()
		content, _ := io.ReadAll(in)
		outside[f.Name] = string(content)
	}
	outside["app.py"] = "print('edited outside')\n"
	status, answer, _ := w.send(aliceToken, http.MethodPost, "/api/web-units/import", "application/zip", webUnitZip(t, outside))
	var update map[string]any
	if err = json.Unmarshal(answer, &update); err != nil || status != http.StatusOK {
		t.Fatalf("%d %s", status, answer)
	}
	if update["mode"] != "update" || update["unit"].(map[string]any)["id"] != id || update["base"] != 1.0 || update["latest"] != 1.0 || update["unchanged"] != false || fmt.Sprint(update["behind"], update["conflicts"]) != "[] []" {
		t.Fatalf("%s", answer)
	}
	if changes := update["changes"].([]any); len(changes) != 1 || changes[0].(map[string]any)["path"] != "app.py" || changes[0].(map[string]any)["status"] != "modified" {
		t.Fatalf("%s", answer)
	}
	stored := w.call(aliceToken, http.MethodPost, "/api/web-units/import/"+update["token"].(string)+"/confirm", map[string]any{"mode": "update", "name": "演示", "start": false}, http.StatusOK)
	if stored["id"] != id || stored["version"] != 2.0 || stored["created"] != false || stored["latest_version"] != 2.0 || stored["current_version"] != 1.0 {
		t.Fatalf("%v", stored)
	}
	// Sent for a service, without the mark that says where it is from.
	delete(outside, ".pogo/origin.json")
	status, answer, _ = w.send(aliceToken, http.MethodPost, "/api/web-units/import?unit="+id, "application/zip", webUnitZip(t, outside))
	if err = json.Unmarshal(answer, &update); err != nil || status != http.StatusOK || update["mode"] != "update" || update["unit"].(map[string]any)["id"] != id || update["base"] != 0.0 || update["unchanged"] != true {
		t.Fatalf("%d %s", status, answer)
	}
	if status, answer, _ = w.send(bobToken, http.MethodPost, "/api/web-units/import?unit="+id, "application/zip", webUnitZip(t, outside)); status != http.StatusNotFound {
		t.Fatalf("%d %s", status, answer)
	}
	w.refused(aliceToken, http.MethodGet, "/api/web-units/"+id+"/export?version=x", "", webunit.CodeInvalidArgument, http.StatusBadRequest)
	w.refused(aliceToken, http.MethodGet, "/api/web-units/"+id+"/export?version=9", "", "NOT_FOUND", http.StatusNotFound)
}

func TestWebUnitPackagesAreRefusedWithReasons(t *testing.T) {
	w := newWebUnitHarness(t)
	status, answer, _ := w.send(aliceToken, http.MethodPost, "/api/web-units/import", "application/zip", webUnitZip(t, map[string]string{"app.py": "x", "../outside.txt": "x", "/etc/absolute.txt": "x"}))
	var refusal struct {
		Error   string `json:"error"`
		Code    string `json:"code"`
		Details struct {
			Problems []webunit.Problem `json:"problems"`
		} `json:"details"`
	}
	if err := json.Unmarshal(answer, &refusal); err != nil || status != http.StatusUnprocessableEntity || refusal.Code != webunit.CodePackageRejected || len(refusal.Details.Problems) != 2 || refusal.Details.Problems[0].File != "../outside.txt" || !strings.Contains(refusal.Error, "nothing was changed") {
		t.Fatalf("%d %s", status, answer)
	}
	status, answer, _ = w.send(aliceToken, http.MethodPost, "/api/web-units/import", "application/zip", make([]byte, 1<<20+1))
	if status != http.StatusRequestEntityTooLarge || !strings.Contains(string(answer), webunit.CodePackageTooLarge) {
		t.Fatalf("%d %s", status, answer)
	}
	// Said by its length, it is not read at all.
	status, answer, _ = w.send(aliceToken, http.MethodPost, "/api/web-units/import", "application/zip", make([]byte, 3<<20))
	if status != http.StatusRequestEntityTooLarge || !strings.Contains(string(answer), webunit.CodePackageTooLarge) {
		t.Fatalf("%d %s", status, answer)
	}
	for kind, body := range map[string]string{"application/zip": "this is not a zip", "application/json": `{"not":"a zip"}`, "": ""} {
		if status, answer, _ = w.send(aliceToken, http.MethodPost, "/api/web-units/import", kind, []byte(body)); status != http.StatusUnprocessableEntity {
			t.Errorf("%q: %d %s", kind, status, answer)
		}
	}
	for kind, body := range map[string]string{"multipart/form-data": "x", "multipart/form-data; boundary=b": "--b--\r\n"} {
		if status, answer, _ = w.send(aliceToken, http.MethodPost, "/api/web-units/import", kind, []byte(body)); status != http.StatusBadRequest {
			t.Errorf("%q: %d %s", kind, status, answer)
		}
	}
	// An upload that breaks off.
	req, _ := http.NewRequest(http.MethodPost, w.srv.URL+"/api/web-units/import", io.MultiReader(bytes.NewReader([]byte("PK")), brokenReader{}))
	req.Header.Set("Authorization", "Bearer "+aliceToken)
	if resp, err := w.srv.Client().Do(req); err == nil {
		resp.Body.Close()
		t.Error("a broken upload was answered")
	}
	// An Agent that is not the caller's to put something on.
	w.expect(aliceToken, http.MethodPost, "/api/web-units/import?agent=nobodys", "", http.StatusNotFound)
	w.expect(aliceToken, http.MethodPost, "/api/web-units", `{"name":"x","profile":"python-web","agent":"../x"}`, http.StatusNotFound)
	if list := w.call(aliceToken, http.MethodGet, "/api/web-units", nil, http.StatusOK); len(list["units"].([]any)) != 0 {
		t.Fatalf("%v", list)
	}
}

type brokenReader struct{}

func (brokenReader) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }

func TestWebUnitIsMadeRunChangedAndDeleted(t *testing.T) {
	w := newWebUnitHarness(t)
	w.refused(aliceToken, http.MethodPost, "/api/web-units", `{"name":"x","profile":"java-web","agent":"`+w.agent+`"}`, "PROFILE_UNAVAILABLE", http.StatusConflict)
	w.refused(aliceToken, http.MethodPost, "/api/web-units", `{"name":" ","profile":"python-web"}`, "INVALID_ARGUMENT", http.StatusBadRequest)
	w.expect(aliceToken, http.MethodPost, "/api/web-units", `{"name":"x","profile":"python-web","owner":"bob"}`, http.StatusBadRequest)
	made := w.call(aliceToken, http.MethodPost, "/api/web-units", map[string]any{"name": "新的", "profile": "python-web", "version": "3.11", "agent": w.agent}, http.StatusCreated)
	id := made["id"].(string)
	unit := "/api/web-units/" + id
	if made["origin"] != "new" || made["profile"] != "python-web" || made["profile_version"] != "3.11" || made["service_id"] != "" || made["state"] != "stopped" {
		t.Fatalf("%v", made)
	}
	if page := w.call(aliceToken, http.MethodGet, unit+"/logs?start=current&cursor=", nil, http.StatusOK); page["text"] != "" || page["eof"] != true {
		t.Fatalf("%v", page)
	}
	w.refused(aliceToken, http.MethodPost, unit+"/open", "{}", "SERVICE_NOT_READY", http.StatusConflict)
	w.call(aliceToken, http.MethodPost, unit+"/start", map[string]any{}, http.StatusOK)
	v := w.ready(aliceToken, id)
	if v["service_id"] == "" || v["running"] != true || v["current_version"] != 1.0 {
		t.Fatalf("%v", v)
	}
	for _, forbidden := range []string{`"owner"`, `"session"`, `"workspace"`, `"instance"`, "runtime:8080", w.dir} {
		for _, path := range []string{unit, unit + "/config", unit + "/versions", unit + "/versions/1", unit + "/usage", unit + "/usage/history", unit + "/versions/1/files", "/api/web-units"} {
			if data := w.expect(aliceToken, http.MethodGet, path, "", http.StatusOK); strings.Contains(string(data), forbidden) {
				t.Errorf("%s tells %s: %s", path, forbidden, data)
			}
		}
	}
	grant := w.call(aliceToken, http.MethodPost, unit+"/open", map[string]any{}, http.StatusOK)
	if grant["preview_url"] != "https://temporary.preview.test:19770/" {
		t.Fatalf("%v", grant)
	}
	if page := w.call(aliceToken, http.MethodGet, unit+"/logs", nil, http.StatusOK); page["text"] != "owned-service-output" {
		t.Fatalf("%v", page)
	}
	w.refused(aliceToken, http.MethodGet, unit+"/logs?start=sideways", "", "INVALID_ARGUMENT", http.StatusBadRequest)
	w.refused(aliceToken, http.MethodGet, unit+"/logs?limit_bytes=-1", "", "INVALID_ARGUMENT", http.StatusBadRequest)
	if usage := w.call(aliceToken, http.MethodGet, unit+"/usage", nil, http.StatusOK); usage["state"] != "ready" || usage["resources"].(map[string]any)["memory_mib"] != 512.0 {
		t.Fatalf("%v", usage)
	}
	// The usage curves: the readings of the health rounds, and only the newer ones after since.
	history := w.call(aliceToken, http.MethodGet, unit+"/usage/history", nil, http.StatusOK)
	if history["service_id"] != v["service_id"] || history["keep_seconds"] != 3600.0 || history["points"] == nil {
		t.Fatalf("%v", history)
	}
	if later := w.call(aliceToken, http.MethodGet, unit+"/usage/history?since=99999999999999", nil, http.StatusOK); len(later["points"].([]any)) != 0 {
		t.Fatalf("points after the last one: %v", later)
	}
	w.refused(aliceToken, http.MethodGet, unit+"/usage/history?since=yesterday", "", "INVALID_ARGUMENT", http.StatusBadRequest)
	w.refused(aliceToken, http.MethodGet, unit+"/usage/history?since=-5", "", "INVALID_ARGUMENT", http.StatusBadRequest)
	// Files, a changed version, what is different, and putting it into use.
	files := w.call(aliceToken, http.MethodGet, unit+"/versions/1/files", nil, http.StatusOK)
	if len(files["files"].([]any)) != 4 {
		t.Fatalf("%v", files)
	}
	file := w.call(aliceToken, http.MethodGet, unit+"/versions/1/files?path=app.py", nil, http.StatusOK)
	if !strings.Contains(file["content"].(string), "ThreadingHTTPServer") || file["binary"] != false || file["executable"] != false {
		t.Fatalf("%v", file)
	}
	for _, path := range []string{"", "../private/registry.json", "/etc/passwd"} {
		w.refused(aliceToken, http.MethodGet, unit+"/versions/1/files?path="+url.QueryEscape(path), "", "NOT_FOUND", http.StatusNotFound)
	}
	edited := w.call(aliceToken, http.MethodPost, unit+"/versions", map[string]any{"base": 1, "note": "改页面", "files": []map[string]any{{"path": "app.py", "content": "print('two')\n"}, {"path": "logo.bin", "content": "AAEC", "encoding": "base64"}}, "deleted": []string{".env.example"}}, http.StatusCreated)
	if edited["number"] != 2.0 || edited["base"] != 1.0 || edited["note"] != "改页面" || edited["current"] != false || edited["created_by"] != "alice" || fmt.Sprint(edited["added"], edited["modified"], edited["deleted"]) != "1 1 1" {
		t.Fatalf("%v", edited)
	}
	stale := w.refused(aliceToken, http.MethodPost, unit+"/versions", `{"base":1,"files":[{"path":"app.py","content":"x"}]}`, webunit.CodeVersionStale, http.StatusConflict)
	if details := stale["details"].(map[string]any); details["latest"] != 2.0 || len(details["changed"].([]any)) != 3 {
		t.Fatalf("%v", stale)
	}
	for body, code := range map[string]string{
		`{"base":2,"files":[{"path":"../x","content":"x"}]}`:                   "INVALID_ARGUMENT",
		`{"base":2,"files":[{"path":"x","content":"!!","encoding":"base64"}]}`: "INVALID_ARGUMENT",
		`{"base":2,"files":[{"path":"x","content":"x","encoding":"gzip"}]}`:    "INVALID_ARGUMENT",
		`{"base":2,"files":[{"path":"pogo-web.json","content":"{}"}]}`:         "INVALID_ARGUMENT",
		`{"base":2}`: "INVALID_ARGUMENT",
	} {
		w.refused(aliceToken, http.MethodPost, unit+"/versions", body, code, http.StatusBadRequest)
	}
	w.refused(aliceToken, http.MethodPost, unit+"/versions", `{"base":2,"files":[{"path":"app.py","content":"print('two')\n"}]}`, webunit.CodeNoChanges, http.StatusConflict)
	w.expect(aliceToken, http.MethodPost, unit+"/versions", `{"base":2,"nonsense":1}`, http.StatusBadRequest)
	diff := w.call(aliceToken, http.MethodGet, unit+"/versions/2/diff?base=1", nil, http.StatusOK)
	if len(diff["changes"].([]any)) != 3 || diff["base"] != 1.0 {
		t.Fatalf("%v", diff)
	}
	diff = w.call(aliceToken, http.MethodGet, unit+"/versions/2/diff?base=1&path=app.py", nil, http.StatusOK)
	if !strings.Contains(diff["patch"].(string), "+print('two')") || diff["added"] != 1.0 {
		t.Fatalf("%v", diff)
	}
	w.refused(aliceToken, http.MethodGet, unit+"/versions/2/diff?base=x", "", "INVALID_ARGUMENT", http.StatusBadRequest)
	for _, n := range []string{"0", "9", "x", "-1"} {
		w.refused(aliceToken, http.MethodGet, unit+"/versions/"+n, "", "NOT_FOUND", http.StatusNotFound)
		w.refused(aliceToken, http.MethodPost, unit+"/versions/"+n+"/activate", "{}", "NOT_FOUND", http.StatusNotFound)
	}
	w.call(aliceToken, http.MethodPost, unit+"/versions/2/activate", map[string]any{}, http.StatusOK)
	waitFor(t, 10*time.Second, func() bool { return w.ready(aliceToken, id)["current_version"] == 2.0 })
	versions := w.call(aliceToken, http.MethodGet, unit+"/versions", nil, http.StatusOK)
	if rows := versions["versions"].([]any); len(rows) != 2 || rows[0].(map[string]any)["current"] != true || rows[1].(map[string]any)["current"] != false || rows[0].(map[string]any)["outcome"].(map[string]any)["state"] != "ready" {
		t.Fatalf("%v", versions)
	}
	detail := w.call(aliceToken, http.MethodGet, unit+"/versions/2", nil, http.StatusOK)
	if detail["manifest"].(map[string]any)["profile"] != "python-web" || len(detail["changes"].([]any)) != 3 {
		t.Fatalf("%v", detail)
	}
	// Settings: one restart, and the same service.
	config := w.call(aliceToken, http.MethodPatch, unit+"/config", map[string]any{"name": "改了名字", "env": map[string]any{"MODE": "x"}, "resources": map[string]any{"memory_mib": 320}}, http.StatusOK)
	if config["restarted"] != true || config["name"] != "改了名字" || config["resources"].(map[string]any)["own"].(map[string]any)["memory_mib"] != 320.0 {
		t.Fatalf("%v", config)
	}
	after := w.ready(aliceToken, id)
	if after["service_id"] != v["service_id"] || after["generation"] != 3.0 || after["name"] != "改了名字" {
		t.Fatalf("%v", after)
	}
	w.runner.mu.Lock()
	last := w.runner.launches[len(w.runner.launches)-1]
	w.runner.mu.Unlock()
	if last.Record.Runtime.MemoryMiB != 320 || fmt.Sprint(last.Record.Spec.Env) != "[{MODE x}]" {
		t.Fatalf("%+v", last.Record)
	}
	over := w.refused(aliceToken, http.MethodPatch, unit+"/config", `{"resources":{"memory_mib":1048576}}`, "INVALID_SETTINGS", http.StatusBadRequest)
	if details := over["details"].(map[string]any); details["field"] != "memory_mib" || details["limit"] != 2048.0 {
		t.Fatalf("%v", over)
	}
	w.refused(aliceToken, http.MethodPatch, unit+"/config", `{"env":{"PORT":"1"}}`, "INVALID_ARGUMENT", http.StatusBadRequest)
	w.expect(aliceToken, http.MethodPatch, unit+"/config", `{"owner":"bob"}`, http.StatusBadRequest)
	w.call(aliceToken, http.MethodPost, unit+"/stop", map[string]any{}, http.StatusOK)
	waitFor(t, 10*time.Second, func() bool {
		return w.call(aliceToken, http.MethodGet, unit, nil, http.StatusOK)["state"] == "stopped"
	})
	w.expect(aliceToken, http.MethodDelete, unit, "", http.StatusNoContent)
	w.expect(aliceToken, http.MethodGet, unit, "", http.StatusNotFound)
	w.expect(aliceToken, http.MethodDelete, unit, "", http.StatusNotFound)
}

// What the platform cannot do is said as it is.
func TestWebUnitPassesThePlatformsRefusalsOn(t *testing.T) {
	w := newWebUnitHarness(t, func(r *webUnitRunner) { r.old = true })
	id := w.imported(aliceToken, webUnitProject(), true)
	if problem := id["start_error"].(map[string]any); problem["code"] != "FEATURE_UNAVAILABLE" || id["last_error"].(map[string]any)["code"] != "FEATURE_UNAVAILABLE" {
		t.Fatalf("%v", id)
	}
	unit := "/api/web-units/" + id["id"].(string)
	for _, path := range []string{"/start", "/restart", "/versions/1/activate"} {
		w.refused(aliceToken, http.MethodPost, unit+path, "{}", "FEATURE_UNAVAILABLE", http.StatusConflict)
	}
	list := w.call(aliceToken, http.MethodGet, "/api/web-units", nil, http.StatusOK)
	if platform := list["platform"].(map[string]any); platform["ready"] != false || platform["reason"] != "FEATURE_UNAVAILABLE" {
		t.Fatalf("%v", platform)
	}
	w.expect(aliceToken, http.MethodGet, unit+"/export", "", http.StatusOK)

	w = newWebUnitHarness(t)
	built := w.imported(aliceToken, map[string]string{"go.mod": "module demo\n", "main.go": "package main\n"}, true)
	if built["start_error"].(map[string]any)["code"] != "BUILD_UNAVAILABLE" || built["builds"] != true || built["profile"] != "go-web" {
		t.Fatalf("%v", built)
	}
	detail := w.call(aliceToken, http.MethodGet, "/api/web-units/"+built["id"].(string)+"/versions/1", nil, http.StatusOK)
	if detail["run_problem"].(map[string]any)["code"] != "BUILD_UNAVAILABLE" {
		t.Fatalf("%v", detail)
	}
	// What is stored is told at once that it cannot be started, and stored.
	edited := w.call(aliceToken, http.MethodPost, "/api/web-units/"+built["id"].(string)+"/versions", map[string]any{"base": 1, "files": []any{map[string]any{"path": "main.go", "content": "package main // two\n"}}}, http.StatusCreated)
	if edited["number"] != 2.0 || edited["run_problem"].(map[string]any)["code"] != "BUILD_UNAVAILABLE" {
		t.Fatalf("%v", edited)
	}
	plain := w.imported(aliceToken, webUnitProject(), false)["id"].(string)
	if edited = w.call(aliceToken, http.MethodPost, "/api/web-units/"+plain+"/versions", map[string]any{"base": 1, "files": []any{map[string]any{"path": "app.py", "content": "print(2)\n"}}}, http.StatusCreated); edited["run_problem"] != nil {
		t.Fatalf("%v", edited)
	}
}

const webUnitSecret = "tok-5e8b1f27c94d4a06-密钥的值"

// The value of a secret goes in and reaches the runner. It is in no answer, no
// event, no package, no file, and no error.
func TestWebUnitSecretsAreWriteOnly(t *testing.T) {
	w := newWebUnitHarness(t)
	sid := w.studioConversationAs(aliceToken, w.agent)
	var mu sync.Mutex
	var published bytes.Buffer
	w.session(sid).Hub().Observe(func(e Event) {
		data, _ := json.Marshal(e)
		mu.Lock()
		published.Write(data)
		mu.Unlock()
	})
	id := w.imported(aliceToken, webUnitProject(), false)["id"].(string)
	unit := "/api/web-units/" + id
	var answers bytes.Buffer
	keep := func(status int, data []byte, _ http.Header) []byte {
		answers.Write(data)
		return data
	}
	body := func(value string) []byte { data, _ := json.Marshal(map[string]string{"value": value}); return data }
	set := keep(w.send(aliceToken, http.MethodPut, unit+"/secrets/API_TOKEN", "application/json", body(webUnitSecret)))
	var update map[string]any
	if err := json.Unmarshal(set, &update); err != nil || update["set"] != true || update["declared"] != true || update["name"] != "API_TOKEN" || update["updated_by"] != "alice" {
		t.Fatalf("%s", set)
	}
	keep(w.send(aliceToken, http.MethodPut, unit+"/secrets/PATH", "application/json", body(webUnitSecret)))
	keep(w.send(aliceToken, http.MethodPut, unit+"/secrets/"+url.PathEscape("a b"), "application/json", body(webUnitSecret)))
	keep(w.send(aliceToken, http.MethodPut, unit+"/secrets/LONG", "application/json", body(webUnitSecret+strings.Repeat("x", 70<<10))))
	keep(w.send(aliceToken, http.MethodPut, unit+"/secrets/EMPTY", "application/json", body("")))
	keep(w.send(aliceToken, http.MethodPut, unit+"/secrets/BROKEN", "application/json", []byte(`{"value":"`+webUnitSecret)))
	keep(w.send(aliceToken, http.MethodPut, unit+"/secrets/OTHER", "application/json", []byte(`{"`+webUnitSecret+`":1}`)))
	keep(w.send(aliceToken, http.MethodPut, unit+"/secrets/NUMBER", "application/json", []byte(`{"value":1}`)))
	keep(w.send(bobToken, http.MethodPut, unit+"/secrets/API_TOKEN", "application/json", body(webUnitSecret)))
	keep(w.send(aliceToken, http.MethodPost, unit+"/start", "application/json", []byte("{}")))
	w.ready(aliceToken, id)
	keep(w.send(aliceToken, http.MethodPatch, unit+"/config", "application/json", []byte(`{"env":{"MODE":"x"}}`)))
	w.ready(aliceToken, id)
	keep(w.send(aliceToken, http.MethodPost, unit+"/open", "application/json", []byte("{}")))
	for _, path := range []string{"/api/web-units", unit, unit + "/config", unit + "/versions", unit + "/versions/1", unit + "/versions/1/files", unit + "/versions/1/files?path=pogo-web.json", unit + "/usage", unit + "/logs", unit + "/export"} {
		status, data, _ := w.send(aliceToken, http.MethodGet, path, "", nil)
		if status != http.StatusOK {
			t.Fatalf("%s: %d %s", path, status, data)
		}
		keep(status, data, nil)
	}
	keep(w.send(aliceToken, http.MethodGet, unit+"/secrets/API_TOKEN", "", nil)) // there is no such route
	status, missing, _ := w.send(aliceToken, http.MethodGet, unit+"/secrets/API_TOKEN", "", nil)
	if status == http.StatusOK {
		t.Fatalf("a secret can be read: %s", missing)
	}
	w.runner.mu.Lock()
	for i, launch := range w.runner.launches {
		if launch.Secrets["API_TOKEN"] != webUnitSecret || len(launch.Secrets) != 1 {
			t.Errorf("launch %d got %d secrets", i, len(launch.Secrets))
		}
		launch.Secrets = nil
		data, _ := json.Marshal(launch)
		if bytes.Contains(data, []byte(webUnitSecret)) {
			t.Error("a record or a source holds the value")
		}
	}
	w.runner.mu.Unlock()
	if strings.Contains(answers.String(), webUnitSecret) || strings.Contains(answers.String(), "5e8b1f27") {
		t.Error("an answer holds the value")
	}
	mu.Lock()
	if published.Len() == 0 || strings.Contains(published.String(), "5e8b1f27") {
		t.Errorf("%d bytes of events, or the value in them", published.Len())
	}
	mu.Unlock()
	err := filepath.WalkDir(w.dir, func(name string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if data, err := os.ReadFile(name); err == nil && bytes.Contains(data, []byte("5e8b1f27")) {
			t.Errorf("%s holds the value", name)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	config := w.call(aliceToken, http.MethodGet, unit+"/config", nil, http.StatusOK)
	if secrets := config["secrets"].([]any); len(secrets) != 1 || secrets[0].(map[string]any)["set"] != true {
		t.Fatalf("%v", config["secrets"])
	}
	gone := w.call(aliceToken, http.MethodDelete, unit+"/secrets/API_TOKEN", nil, http.StatusOK)
	if gone["set"] != false || gone["restart_required"] != true {
		t.Fatalf("%v", gone)
	}
	w.refused(aliceToken, http.MethodDelete, unit+"/secrets/API_TOKEN", "", "NOT_FOUND", http.StatusNotFound)
}

// startedWebsite starts a website in a conversation the way an Agent does.
func (w *webUnitHarness) startedWebsite(sid string) string {
	w.t.Helper()
	sess := w.session(sid)
	project := filepath.Join(sess.cwd, "site")
	if err := os.MkdirAll(project, 0o700); err != nil {
		w.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, "app.py"), []byte("print('site')\n"), 0o600); err != nil {
		w.t.Fatal(err)
	}
	data, err := w.mgr.webServiceBackend(sess).Execute(context.Background(), webservice.Request{Action: "start", OperationID: "start-" + sid, Spec: webservice.Spec{Name: "site", ProjectRoot: "site", Profile: "python-web", StartArgv: []string{"python3", "app.py"}}})
	if err != nil {
		w.t.Fatal(err)
	}
	var record struct {
		ID    string `json:"service_id"`
		State string `json:"state"`
	}
	waitFor(w.t, 10*time.Second, func() bool {
		if err = json.Unmarshal(data, &record); err != nil {
			w.t.Fatal(err)
		}
		if record.State == "ready" {
			return true
		}
		data, err = w.mgr.webServiceBackend(sess).Execute(context.Background(), webservice.Request{Action: "status", ServiceID: record.ID})
		if err != nil {
			w.t.Fatal(err)
		}
		return false
	})
	return record.ID
}

func TestWebUnitIsKeptFromAConversation(t *testing.T) {
	w := newWebUnitHarness(t)
	sid := w.studioConversationAs(aliceToken, w.agent)
	service := w.startedWebsite(sid)
	keep := "/api/sessions/" + sid + "/web-services/" + service + "/keep"
	w.expect(bobToken, http.MethodPost, keep, "{}", http.StatusNotFound)
	w.refused(aliceToken, http.MethodPost, "/api/sessions/"+sid+"/web-services/ws_nothing/keep", "{}", "NOT_FOUND", http.StatusNotFound)
	w.runner.mu.Lock()
	launches := len(w.runner.launches)
	w.runner.mu.Unlock()
	kept := w.call(aliceToken, http.MethodPost, keep, map[string]any{}, http.StatusCreated)
	id := kept["id"].(string)
	if kept["service_id"] != service || kept["agent"] != w.agent || kept["origin"] != "keep" || kept["state"] != "ready" || kept["current_version"] != 1.0 || len(kept["warnings"].([]any)) != 0 {
		t.Fatalf("%v", kept)
	}
	w.refused(aliceToken, http.MethodPost, keep, "{}", "NOT_FOUND", http.StatusNotFound)
	// The conversation has it no more, and deleting it leaves it alone.
	w.expect(aliceToken, http.MethodGet, "/api/sessions/"+sid+"/web-services/"+service, "", http.StatusNotFound)
	w.expect(aliceToken, http.MethodDelete, "/api/sessions/"+sid, "", http.StatusNoContent)
	if v := w.ready(aliceToken, id); v["service_id"] != service || v["generation"] != 1.0 {
		t.Fatalf("%v", v)
	}
	w.runner.mu.Lock()
	if len(w.runner.launches) != launches {
		t.Error("keeping a website restarted it")
	}
	w.runner.mu.Unlock()
	w.call(aliceToken, http.MethodPost, "/api/web-units/"+id+"/restart", map[string]any{}, http.StatusOK)
	waitFor(t, 10*time.Second, func() bool { return w.ready(aliceToken, id)["generation"] == 2.0 })
	if list := w.call(aliceToken, http.MethodGet, "/api/web-units?agent="+w.agent, nil, http.StatusOK); len(list["units"].([]any)) != 1 {
		t.Fatalf("%v", list)
	}
}

// A group conversation's website belongs to the group.
func TestWebUnitIsNotKeptFromAGroupConversation(t *testing.T) {
	w := newWebUnitHarness(t)
	_, sid := w.createRoom(aliceToken, w.agent, "一起做", "bob")
	service := w.startedWebsite(sid)
	for _, bearer := range []string{aliceToken, bobToken} {
		w.refused(bearer, http.MethodPost, "/api/sessions/"+sid+"/web-services/"+service+"/keep", "{}", "ROOM_SERVICE", http.StatusConflict)
	}
	w.expect(carolToken, http.MethodPost, "/api/sessions/"+sid+"/web-services/"+service+"/keep", "{}", http.StatusNotFound)
	w.expect(aliceToken, http.MethodGet, "/api/sessions/"+sid+"/web-services/"+service, "", http.StatusOK)
}

// The account's open conversations with the Agent hear of a unit's record, and
// its pages are nudged. Nobody else hears anything, and a health round that
// changed nothing is not told.
func TestWebUnitChangesReachTheAccountsPages(t *testing.T) {
	w := newWebUnitHarness(t)
	other := w.anotherAgent("Other Bot")
	watch := func(sid string) func() []map[string]any {
		var mu sync.Mutex
		var events []map[string]any
		w.session(sid).Hub().Observe(func(e Event) {
			if e.Type != EvWebServiceChanged {
				return
			}
			var record map[string]any
			_ = json.Unmarshal(e.WebService, &record)
			mu.Lock()
			events = append(events, record)
			mu.Unlock()
		})
		return func() []map[string]any { mu.Lock(); defer mu.Unlock(); return slices.Clone(events) }
	}
	mine := watch(w.studioConversationAs(aliceToken, w.agent))
	elsewhere := watch(w.studioConversationAs(aliceToken, other))
	plain := watch(w.createAs(aliceToken))
	theirs := watch(w.studioConversationAs(bobToken, w.agent))
	nudges, others := w.nudgesFor(aliceToken), w.nudgesFor(bobToken)
	id := w.imported(aliceToken, webUnitProject(), true)["id"].(string)
	w.ready(aliceToken, id)
	waitFor(t, 5*time.Second, func() bool {
		events := mine()
		return len(events) > 0 && events[len(events)-1]["state"] == "ready"
	})
	for _, record := range mine() {
		if record["unit"] != id {
			t.Fatalf("%v", record)
		}
		for _, private := range []string{"owner", "session", "instance", "workspace", "control_id", "installation"} {
			if record[private] != nil {
				t.Fatalf("an event tells %s", private)
			}
		}
	}
	told := len(mine())
	time.Sleep(300 * time.Millisecond) // a dozen health rounds
	if now := len(mine()); now != told {
		t.Fatalf("health rounds that changed nothing were told: %d, then %d", told, now)
	}
	if len(elsewhere())+len(plain())+len(theirs()) != 0 {
		t.Fatal("another conversation or account heard of it")
	}
	deadline := time.After(5 * time.Second)
	for heard := false; !heard; {
		select {
		case n := <-nudges:
			heard = n.Kind == nudgeWebUnit
			if heard && (n.SessionID != "" || n.RoomID != "") {
				t.Fatalf("%+v", n)
			}
		case <-deadline:
			t.Fatal("the account's pages were not nudged")
		}
	}
	select {
	case n := <-others:
		if n.Kind == nudgeWebUnit {
			t.Fatal("another account was nudged")
		}
	case <-time.After(100 * time.Millisecond):
	}
}

// The builds of a standing service are told like those of a conversation's
// website, with the unit's ID beside the service's.
func TestWebUnitBuildsReachTheAccountsPages(t *testing.T) {
	runner := &webServiceBuildRunner{webServiceHostRunner: &webServiceHostRunner{running: map[string]bool{}}, builds: map[string]*webservice.Build{}, requests: map[string]webservice.BuildRequest{}, output: map[string]string{}}
	w := newWebUnitHarnessOn(t, runner)
	other := w.anotherAgent("Other Bot")
	type notice struct {
		ServiceID string              `json:"service_id"`
		Unit      string              `json:"unit"`
		Build     webservice.BuildRun `json:"build"`
	}
	watch := func(sid string) func() []notice {
		var mu sync.Mutex
		var notices []notice
		w.session(sid).Hub().Observe(func(e Event) {
			if e.Type != EvWebServiceBuildChanged {
				return
			}
			var n notice
			if err := json.Unmarshal(e.WebService, &n); err != nil {
				t.Error(err)
			}
			for _, private := range []string{`"owner"`, `"workspace"`, `"session"`, `"key"`, `"order"`} {
				if strings.Contains(string(e.WebService), private) {
					t.Errorf("a notice tells %s", private)
				}
			}
			mu.Lock()
			notices = append(notices, n)
			mu.Unlock()
		})
		return func() []notice { mu.Lock(); defer mu.Unlock(); return slices.Clone(notices) }
	}
	mine := watch(w.studioConversationAs(aliceToken, w.agent))
	elsewhere := watch(w.studioConversationAs(aliceToken, other))
	plain := watch(w.createAs(aliceToken))
	theirs := watch(w.studioConversationAs(bobToken, w.agent))
	runner.holding(true)
	id := w.imported(aliceToken, map[string]string{
		"pogo-web.json": `{"schema":1,"name":"built","profile":"go-web","version":"1.26","build":[{"toolchain":"go","argv":["go","build","-o","app","."]}],"artifact":{"include":["app"],"entry":"app"},"start":["{{ARTIFACT}}"],"health":"/health"}`,
		"go.mod":        "module built\n\ngo 1.26\n", "main.go": "package main\n\nfunc main() {}\n",
	}, true)["id"].(string)
	state := func() string {
		notices := mine()
		if len(notices) == 0 {
			return ""
		}
		return notices[len(notices)-1].Build.State
	}
	waitFor(t, 5*time.Second, func() bool { return state() == webservice.RunBuilding })
	view := w.call(aliceToken, http.MethodGet, "/api/web-units/"+id, nil, http.StatusOK)
	activation, _ := view["activation"].(map[string]any)
	build, _ := activation["build"].(map[string]any)
	if view["busy"] != true || activation["state"] != "building" || build["build_id"] != mine()[0].Build.ID {
		t.Fatalf("%v", view)
	}
	told := len(mine())
	time.Sleep(200 * time.Millisecond) // the step prints all the while
	if now := len(mine()); now != told {
		t.Fatalf("output that grows was told: %d, then %d", told, now)
	}
	// What a page reads of them, as of a conversation's.
	builds := "/api/web-units/" + id + "/builds"
	one := builds + "/" + mine()[0].Build.ID
	list := w.call(aliceToken, http.MethodGet, builds, nil, http.StatusOK)["builds"].([]any)
	if len(list) != 1 || list[0].(map[string]any)["build_id"] != mine()[0].Build.ID || list[0].(map[string]any)["service_version"] != 1.0 {
		t.Fatalf("%v", list)
	}
	if run := w.call(aliceToken, http.MethodGet, one, nil, http.StatusOK); run["state"] != webservice.RunBuilding || run["service_version"] != 1.0 || len(run["steps"].([]any)) != 3 {
		t.Fatalf("%v", run)
	}
	if page := w.call(aliceToken, http.MethodGet, one+"/logs?step=1&limit_bytes=16", nil, http.StatusOK); !strings.HasPrefix(page["text"].(string), "compiling") || page["eof"] != false || page["next_cursor"] != "16" {
		t.Fatalf("%v", page)
	}
	for _, q := range []struct {
		method, path, code string
		status             int
	}{
		{"GET", one + "/logs", "INVALID_ARGUMENT", 400}, {"GET", one + "/logs?step=x", "INVALID_ARGUMENT", 400}, {"GET", one + "/logs?step=0", "INVALID_ARGUMENT", 400},
		{"GET", one + "/logs?step=1&limit_bytes=-1", "INVALID_ARGUMENT", 400}, {"GET", one + "/logs?step=1&cursor=x", "INVALID_LOG_CURSOR", 400},
		{"GET", builds + "/bld_00000000000000000000000000000000", webservice.CodeBuildNotFound, 404}, {"POST", builds + "/nonsense/cancel", webservice.CodeBuildNotFound, 404},
	} {
		w.refused(aliceToken, q.method, q.path, "", q.code, q.status)
	}
	// What it did not get, as a file for "补齐…": the owner's, like the build.
	if status, data, header := w.send(aliceToken, http.MethodGet, one+"/missing", "", nil); status != http.StatusOK ||
		!strings.HasPrefix(string(data), "# pogo-web-deps missing list: what build "+mine()[0].Build.ID+" ("+labelToday(1)+" of ") ||
		!strings.Contains(string(data), "\n# platform: linux/"+runtime.GOARCH+"\n") || strings.Contains(string(data), "# python:") || !strings.Contains(string(data), ", 0 lines\n") ||
		!strings.HasPrefix(header.Get("Content-Type"), "text/tab-separated-values") || !strings.Contains(header.Get("Content-Disposition"), "pogo-web-deps-missing-") {
		t.Fatalf("%d %s %v", status, data, header)
	}
	w.refused(aliceToken, http.MethodGet, builds+"/bld_00000000000000000000000000000000/missing", "", webservice.CodeBuildNotFound, 404)
	for _, path := range []string{builds, one, one + "/logs?step=1", one + "/missing"} {
		w.refused(bobToken, http.MethodGet, path, "", "NOT_FOUND", 404)
	}
	w.refused(bobToken, http.MethodPost, one+"/cancel", "", "NOT_FOUND", 404)
	if cancelled := w.call(aliceToken, http.MethodPost, one+"/cancel", nil, http.StatusOK); cancelled["build_id"] != mine()[0].Build.ID {
		t.Fatalf("%v", cancelled)
	}
	waitFor(t, 5*time.Second, func() bool { return state() == webservice.RunCancelled })
	if cancelled := w.call(aliceToken, http.MethodPost, one+"/cancel", nil, http.StatusOK); cancelled["state"] != webservice.RunCancelled {
		t.Fatalf("%v", cancelled)
	}
	waitFor(t, 5*time.Second, func() bool {
		v := w.call(aliceToken, http.MethodGet, "/api/web-units/"+id, nil, http.StatusOK)
		return v["state"] == "stopped" && v["busy"] == false
	})
	w.call(aliceToken, http.MethodPost, "/api/web-units/"+id+"/start", nil, http.StatusOK)
	runner.holding(false)
	ready := w.ready(aliceToken, id)
	waitFor(t, 5*time.Second, func() bool { return state() == webservice.RunSucceeded })
	for _, n := range mine() {
		if n.Unit != id || n.ServiceID != ready["service_id"] || n.Build.ServiceID != n.ServiceID || !n.Build.Activate {
			t.Fatalf("%+v", n)
		}
	}
	if len(elsewhere())+len(plain())+len(theirs()) != 0 {
		t.Fatal("another conversation or account heard of it")
	}
	version := w.call(aliceToken, http.MethodGet, "/api/web-units/"+id+"/versions/1", nil, http.StatusOK)
	if result, _ := version["result"].(map[string]any); result["digest"] == nil || version["outcome"].(map[string]any)["state"] != "ready" || version["build_id"] != mine()[len(mine())-1].Build.ID {
		t.Fatalf("%v", version)
	}
}

// A service outlives the Agent it was made with. It is found where no Agent
// shows it, and put on another.
func TestWebUnitsOutliveTheirAgent(t *testing.T) {
	w := newWebUnitHarness(t)
	other := w.anotherAgent("Other Bot")
	id := w.imported(aliceToken, webUnitProject(), true)["id"].(string)
	w.ready(aliceToken, id)
	list := func(bearer, query string) []any {
		t.Helper()
		return w.call(bearer, http.MethodGet, "/api/web-units"+query, nil, http.StatusOK)["units"].([]any)
	}
	if units := list(aliceToken, ""); len(units) != 1 || units[0].(map[string]any)["detached"] != false {
		t.Fatalf("%v", units)
	}
	if units := list(aliceToken, "?detached=1"); len(units) != 0 {
		t.Fatalf("%v", units)
	}
	w.refused(aliceToken, http.MethodGet, "/api/web-units?detached=perhaps", "", "INVALID_ARGUMENT", 400)
	if err := w.mgr.studio.remove(w.agent); err != nil {
		t.Fatal(err)
	}
	v := w.call(aliceToken, http.MethodGet, "/api/web-units/"+id, nil, http.StatusOK)
	if v["detached"] != true || v["agent"] != w.agent || v["state"] != "ready" {
		t.Fatalf("%v", v)
	}
	if units := list(aliceToken, "?detached=1"); len(units) != 1 || units[0].(map[string]any)["id"] != id {
		t.Fatalf("%v", units)
	}
	if units := list(bobToken, "?detached=1"); len(units) != 0 {
		t.Fatalf("%v", units)
	}
	// It goes on as it was: an action needs no Agent.
	w.call(aliceToken, http.MethodPost, "/api/web-units/"+id+"/restart", nil, http.StatusOK)
	w.ready(aliceToken, id)
	for _, agent := range []string{w.agent, "ag_00000000000000000000000000000000", "../" + other} {
		w.expect(aliceToken, http.MethodPatch, "/api/web-units/"+id, `{"agent":"`+agent+`"}`, http.StatusNotFound)
	}
	w.refused(aliceToken, http.MethodPatch, "/api/web-units/"+id, `{}`, "INVALID_ARGUMENT", 400)
	w.expect(aliceToken, http.MethodPatch, "/api/web-units/"+id, `{"agent":"`+other+`","owner":"x"}`, http.StatusBadRequest)
	w.refused(bobToken, http.MethodPatch, "/api/web-units/"+id, `{"agent":"`+other+`"}`, "NOT_FOUND", 404)
	generation := w.call(aliceToken, http.MethodGet, "/api/web-units/"+id, nil, http.StatusOK)["generation"]
	nudges := w.nudgesFor(aliceToken)
	v = w.call(aliceToken, http.MethodPatch, "/api/web-units/"+id, map[string]any{"agent": other}, http.StatusOK)
	if v["agent"] != other || v["detached"] != false || v["generation"] != generation {
		t.Fatalf("%v", v)
	}
	if units := list(aliceToken, "?agent="+other); len(units) != 1 {
		t.Fatalf("%v", units)
	}
	if units := list(aliceToken, "?detached=true&agent="+other); len(units) != 0 {
		t.Fatalf("%v", units)
	}
	select {
	case n := <-nudges:
		if n.Kind != nudgeWebUnit {
			t.Fatalf("%+v", n)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the account's pages were not nudged")
	}
}

// A deleted account's services go with it: what runs, and then their source
// and secrets. While what runs cannot be stopped, all of it stays.
func TestWebUnitsGoWithTheirAccount(t *testing.T) {
	w := newWebUnitHarness(t)
	const secret = "a-value-that-goes-with-the-account"
	id := w.imported(aliceToken, webUnitProjectWith("notes.txt", "only alice has this file"), true)["id"].(string)
	w.ready(aliceToken, id)
	w.call(aliceToken, http.MethodPut, "/api/web-units/"+id+"/secrets/API_TOKEN", map[string]any{"value": secret}, http.StatusOK)
	if status, data, _ := w.send(aliceToken, http.MethodPost, "/api/web-units/import", "application/zip", webUnitZip(t, webUnitProjectWith("waiting.txt", "a package that waits to be confirmed"))); status != http.StatusOK {
		t.Fatalf("%d %s", status, data)
	}
	theirs := w.imported(bobToken, webUnitProjectWith("notes.txt", "only bob has this file"), false)["id"].(string)
	const adminToken = "unit-account-admin-token-32-characters"
	w.psrv.auth.mu.Lock()
	w.psrv.auth.users["admin"] = userRecord{Username: "admin", Admin: true, Token: adminToken}
	w.psrv.auth.path = filepath.Join(t.TempDir(), "users.json")
	err := w.psrv.auth.save()
	w.psrv.auth.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	found := func(text string) bool {
		found := false
		_ = filepath.WalkDir(filepath.Join(w.dir, "units"), func(name string, d os.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				data, _ := os.ReadFile(name)
				found = found || bytes.Contains(data, []byte(text))
			}
			return nil
		})
		return found
	}
	host := webunit.Of(w.managed)
	owner := sessionResultOwnerKey(w.session(w.createAs(aliceToken)).owner)
	w.runner.mu.Lock()
	w.runner.stuck = true
	w.runner.mu.Unlock()
	w.expect(adminToken, http.MethodDelete, "/api/accounts/alice", "", http.StatusServiceUnavailable)
	if units, err := host.Units(context.Background(), owner, nil); err != nil || len(units) != 1 || !found("only alice has this file") {
		t.Fatalf("%v %v", units, err)
	}
	w.runner.mu.Lock()
	w.runner.stuck = false
	w.runner.mu.Unlock()
	w.expect(adminToken, http.MethodDelete, "/api/accounts/alice", "", http.StatusOK)
	if units, err := host.Units(context.Background(), owner, nil); err != nil || len(units) != 0 {
		t.Fatalf("%v %v", units, err)
	}
	for _, text := range []string{"only alice has this file", "a package that waits to be confirmed"} {
		waitFor(t, 5*time.Second, func() bool { return !found(text) })
	}
	if !found("only bob has this file") {
		t.Fatal("another account's source went with it")
	}
	w.call(bobToken, http.MethodGet, "/api/web-units/"+theirs, nil, http.StatusOK)
}

// While the store of services cannot be opened, an account is not deleted: its
// source would be left for the next account of that name. Nothing of it is
// touched, and it is deleted when the store is there again.
func TestAnAccountIsKeptWhileItsServicesCannotBeReached(t *testing.T) {
	w := newWebUnitHarness(t)
	id := w.imported(aliceToken, webUnitProjectWith("notes.txt", "only alice has this file"), true)["id"].(string)
	service := w.ready(aliceToken, id)["service_id"].(string)
	const adminToken = "unit-account-admin-token-32-characters"
	w.psrv.auth.mu.Lock()
	w.psrv.auth.users["admin"] = userRecord{Username: "admin", Admin: true, Token: adminToken}
	w.psrv.auth.path = filepath.Join(t.TempDir(), "users.json")
	err := w.psrv.auth.save()
	w.psrv.auth.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	owner := sessionResultOwnerKey(w.session(w.createAs(aliceToken)).owner)
	running := func() bool {
		w.runner.mu.Lock()
		defer w.runner.mu.Unlock()
		return w.runner.running[service]
	}
	host := webunit.Of(w.managed)
	webunit.Unserved(w.managed)
	if webunit.Of(w.managed) != nil || !webunit.Missing(w.managed) {
		t.Fatal("the store is said to be there")
	}
	for range 2 {
		if data := w.expect(adminToken, http.MethodDelete, "/api/accounts/alice", "", http.StatusServiceUnavailable); !strings.Contains(string(data), "credentials retained") {
			t.Fatalf("%s", data)
		}
	}
	w.refused(aliceToken, http.MethodGet, "/api/web-units", "", webunit.CodeUnitsUnavailable, http.StatusServiceUnavailable)
	w.expect(aliceToken, http.MethodGet, "/api/sessions", "", http.StatusOK)
	if !running() {
		t.Fatal("what runs was touched")
	}
	// It is there again.
	_ = host.Close()
	store, err := webunit.Open(webunit.Options{Dir: filepath.Join(w.dir, "units"), KeyFile: filepath.Join(w.dir, "private", "unit-secrets.key")})
	if err != nil {
		t.Fatal(err)
	}
	again := webunit.Serve(w.managed, store)
	t.Cleanup(func() { _ = again.Close() })
	if webunit.Missing(w.managed) {
		t.Fatal("the store is said to be missing")
	}
	if units, err := again.Units(context.Background(), owner, nil); err != nil || len(units) != 1 || units[0].State != "ready" {
		t.Fatalf("%+v %v", units, err)
	}
	w.expect(adminToken, http.MethodDelete, "/api/accounts/alice", "", http.StatusOK)
	if units, err := again.Units(context.Background(), owner, nil); err != nil || len(units) != 0 || running() {
		t.Fatalf("%+v %v, running %v", units, err, running())
	}
	// A deployment that has no such store deletes accounts as it did.
	managed := newWebServiceHostManager(t)
	if webunit.Missing(managed) || webunit.Missing(nil) {
		t.Fatal("a store that nobody asked for is said to be missing")
	}
}

// webUnitProjectWith is the project with one file more.
func webUnitProjectWith(name, content string) map[string]string {
	out := webUnitProject()
	out[name] = content
	return out
}

// The Agent's tool has no way to a unit: not by its service's ID either.
func TestWebUnitsAreOutOfAnAgentsReach(t *testing.T) {
	w := newWebUnitHarness(t)
	id := w.imported(aliceToken, webUnitProject(), true)["id"].(string)
	service := w.ready(aliceToken, id)["service_id"].(string)
	backend := w.mgr.webServiceBackend(w.session(w.studioConversationAs(aliceToken, w.agent)))
	for _, action := range []string{"status", "stop", "restart", "open", "logs"} {
		if _, err := backend.Execute(context.Background(), webservice.Request{Action: action, ServiceID: service, OperationID: "agent-" + action}); err == nil {
			t.Errorf("an Agent's %s reached a unit", action)
		}
	}
	data, err := backend.Execute(context.Background(), webservice.Request{Action: "list"})
	if err != nil || strings.Contains(string(data), service) {
		t.Fatalf("%s %v", data, err)
	}
	if err := (&tools.WebService{}).ValidateArgs(json.RawMessage(`{"action":"status","service_id":"` + service + `","unit":"` + id + `"}`)); err == nil {
		t.Fatal("the tool takes a unit")
	}
}
