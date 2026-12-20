package web

import (
	"archive/tar"
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	proxy "github.com/yosukeno/pogo/internal/webdeps"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/webdeps"
	"github.com/yosukeno/pogo/webservice"
)

const dependencies = "/api/web-services/dependencies"

// dependencyHarness has a real proxy, which has no network to go to.
func dependencyHarness(t *testing.T, client *webdeps.Client) *muHarness {
	t.Helper()
	h := newMultiuserHarness(t, func(int) (llm.Response, error) {
		t.Error("dependency settings contacted the model")
		return llm.Response{}, nil
	}, func(c *Config) { c.WebDependencies = client })
	h.psrv.auth.mu.Lock()
	h.psrv.auth.users["settings-admin"] = userRecord{Username: "settings-admin", Admin: true, Token: websiteSettingsAdminToken}
	h.psrv.auth.mu.Unlock()
	return h
}

func dependencyProxy(t *testing.T) (*webdeps.Client, func()) {
	t.Helper()
	client, _, stop := startDependencyProxy(t)
	return client, stop
}

// startDependencyProxy also returns the proxy, whose listener for builds is
// not started.
func startDependencyProxy(t *testing.T) (*webdeps.Client, *proxy.Proxy, func()) {
	t.Helper()
	dir, err := os.MkdirTemp("", "d") // a socket's path must be short
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	tokenFile, socket := filepath.Join(dir, "token"), filepath.Join(dir, "s")
	token, err := proxy.ReadOrCreateToken(tokenFile)
	if err != nil {
		t.Fatal(err)
	}
	p, err := proxy.New(proxy.Options{StateDir: filepath.Join(dir, "state"), Logf: t.Logf})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { p.Close() })
	handler, err := p.Admin(token)
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewUnstartedServer(handler)
	server.Listener.Close()
	server.Listener = listener
	server.Start()
	t.Cleanup(server.Close)
	client, err := webdeps.NewClient("unix:"+socket, tokenFile)
	if err != nil {
		t.Fatal(err)
	}
	return client, p, server.Close
}

func (h *muHarness) dependency(token, method, path, media string, body io.Reader, want int) (string, http.Header) {
	h.t.Helper()
	req, err := http.NewRequest(method, h.srv.URL+dependencies+path, body)
	if err != nil {
		h.t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if media != "" {
		req.Header.Set("Content-Type", media)
	}
	res, err := h.srv.Client().Do(req)
	if err != nil {
		h.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer res.Body.Close()
	data, err := io.ReadAll(res.Body)
	if err != nil || res.StatusCode != want {
		h.t.Fatalf("%s %s: %v %s %s, want %d", method, path, err, res.Status, data, want)
	}
	return string(data), res.Header
}

var dependencyRoutes = []struct{ method, path, media string }{
	{"GET", "", ""}, {"PUT", "/repositories/maven", "application/json"}, {"POST", "/repositories/maven/test", "application/json"}, {"GET", "/problems", ""},
	{"GET", "/cache/export", ""}, {"POST", "/cache/import", "application/x-tar"}, {"POST", "/cache/clean", "application/json"},
	{"GET", "/problems/missing", ""}, {"GET", "/cache/review", ""}, {"GET", "/cache/review/diff", ""},
	{"POST", "/cache/review/commit", "application/json"}, {"DELETE", "/cache/review", ""},
	{"POST", "/fill/plan", "application/json"}, {"POST", "/fill", "application/json"}, {"GET", "/fill", ""}, {"POST", "/fill/stop", "application/json"}, {"GET", "/fill/export", ""},
}

func TestWebDependenciesAreForAdministrators(t *testing.T) {
	client, _ := dependencyProxy(t)
	for _, h := range []*muHarness{dependencyHarness(t, client), dependencyHarness(t, nil)} {
		for _, route := range dependencyRoutes {
			h.dependency(aliceToken, route.method, route.path, route.media, strings.NewReader("{}"), http.StatusForbidden)
			h.dependency("nobody", route.method, route.path, route.media, strings.NewReader("{}"), http.StatusUnauthorized)
		}
	}
}

func TestWebDependenciesThatAreNotConfigured(t *testing.T) {
	h := dependencyHarness(t, nil)
	for _, route := range dependencyRoutes {
		body, header := h.dependency(websiteSettingsAdminToken, route.method, route.path, route.media, strings.NewReader("{}"), http.StatusServiceUnavailable)
		if !strings.Contains(body, `"code":"FEATURE_DISABLED"`) || header.Get("Cache-Control") != "no-store" {
			t.Errorf("%s %s: %s %v", route.method, route.path, body, header)
		}
	}
}

func TestWebDependenciesThatDoNotAnswer(t *testing.T) {
	client, stop := dependencyProxy(t)
	h := dependencyHarness(t, client)
	h.dependency(websiteSettingsAdminToken, "GET", "", "", nil, http.StatusOK)
	stop()
	for _, route := range dependencyRoutes {
		body, _ := h.dependency(websiteSettingsAdminToken, route.method, route.path, route.media, strings.NewReader("{}"), http.StatusServiceUnavailable)
		if !strings.Contains(body, `"code":"DEPENDENCIES_UNAVAILABLE"`) {
			t.Errorf("%s %s: %s", route.method, route.path, body)
		}
	}
}

func TestWebDependencySettings(t *testing.T) {
	client, _ := dependencyProxy(t)
	h := dependencyHarness(t, client)
	var audit bytes.Buffer
	h.psrv.opts.Logger = log.New(&audit, "", 0)
	admin := func(method, path, body string, want int) string {
		t.Helper()
		answer, header := h.dependency(websiteSettingsAdminToken, method, path, "application/json", strings.NewReader(body), want)
		if header.Get("Cache-Control") != "no-store" || strings.Contains(answer, "very-secret") || strings.Contains(answer, "someone") {
			t.Errorf("%s %s: %v %s", method, path, header, answer)
		}
		return answer
	}
	var repository webdeps.Repository
	answer := admin("PUT", "/repositories/pypi", `{"url":"https://pypi.example.com/simple/","file_hosts":["files.example.com"],"account":{"type":"basic","username":"someone","secret":"very-secret"}}`, http.StatusOK)
	if err := json.Unmarshal([]byte(answer), &repository); err != nil || repository.URL != "https://pypi.example.com/simple" || !repository.Account.Saved {
		t.Errorf("%v %s", err, answer)
	}
	var state webdeps.State
	answer = admin("GET", "", "", http.StatusOK)
	if err := json.Unmarshal([]byte(answer), &state); err != nil || len(state.Repositories) != 4 || state.Repositories[2].URL != "https://pypi.example.com/simple" || state.Cache.LimitBytes == 0 {
		t.Errorf("%v %s", err, answer)
	}
	// Who can change settings cannot have the account sent elsewhere with them.
	if answer = admin("PUT", "/repositories/pypi", `{"url":"https://evil.example.com"}`, http.StatusConflict); !strings.Contains(answer, webdeps.CodeAccountElsewhere) || !strings.Contains(answer, `"field":"account"`) {
		t.Error(answer)
	}
	if answer = admin("POST", "/repositories/pypi/test", `{"settings":{"url":"https://evil.example.com"}}`, http.StatusConflict); !strings.Contains(answer, webdeps.CodeAccountElsewhere) {
		t.Error(answer)
	}
	var check webdeps.Check
	answer = admin("POST", "/repositories/maven/test", `{"settings":{"url":"http://127.0.0.1:1/maven","allow_private":true}}`, http.StatusOK)
	if err := json.Unmarshal([]byte(answer), &check); err != nil || check.OK || check.Code != webdeps.CheckAddress {
		t.Errorf("%v %s", err, answer)
	}
	for path, body := range map[string]string{
		"/repositories/rust":  `{}`,
		"/repositories/maven": `{"url":"https://u:very-secret@repo.example.com"}`,
		"/repositories/npm":   `{"url":"https://repo.example.com","account":{"type":"basic","username":"someone","secret":"very-secret","more":1}}`,
		"/repositories/go":    `{"account":"very-secret"}`,
	} {
		if answer = admin("PUT", path, body, http.StatusBadRequest); !strings.Contains(answer, `"code":"INVALID_`) {
			t.Error(answer)
		}
	}
	admin("PUT", "/repositories/maven", `{} {}`, http.StatusBadRequest)
	admin("PUT", "/repositories/maven", strings.Repeat(" ", maxDependencySettings)+`{}`, http.StatusBadRequest)
	if answer = admin("GET", "/problems", "", http.StatusOK); answer != "{\"problems\":[]}\n" {
		t.Errorf("%q", answer)
	}
	if answer = admin("POST", "/cache/clean", `{"kinds":["maven"],"unused_seconds":60}`, http.StatusOK); answer != "{\"entries\":0,\"bytes\":0}\n" {
		t.Errorf("%q", answer)
	}
	admin("POST", "/cache/clean", `{"kinds":["rust"]}`, http.StatusBadRequest)
	if len(h.rec.systems()) != 0 {
		t.Error("a model was asked")
	}
	// Who has changed what is kept, and nothing of what was entered.
	admin("PUT", "/repositories/pypi", `{"url":"https://pypi.example.com/other"}`, http.StatusOK)
	admin("PUT", "/repositories/pypi", `{}`, http.StatusOK)
	want := `web dependencies: settings-admin set the pypi repository, entered an account
web dependencies: settings-admin cleaned the cache, 0 entries
web dependencies: settings-admin set the pypi repository, kept its account
web dependencies: settings-admin set the pypi repository, it has no account
`
	if audit.String() != want {
		t.Errorf("%s", audit.String())
	}
}

// dependencyArchive is an exported cache with one thing in it.
func dependencyArchive(t *testing.T, content string) []byte {
	t.Helper()
	return dependencyArchiveOf(t, "maven/org/x/a/1.0/a-1.0.jar", content)
}

func dependencyArchiveOf(t *testing.T, key, content string) []byte {
	t.Helper()
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(content)))
	var b bytes.Buffer
	w := tar.NewWriter(&b)
	for _, file := range [][2]string{
		{"pogo-web-deps.json", fmt.Sprintf(`{"format":"pogo-web-deps-cache","version":1,"blobs":1,"bytes":%d}`, len(content))},
		{"blobs/" + digest, content},
		{"entries.jsonl", fmt.Sprintf(`{"key":%q,"sha256":%q,"size":%d,"fixed":true,"fetched":"2026-11-25T10:00:00Z"}`+"\n", key, digest, len(content))},
	} {
		if err := w.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: file[0], Size: int64(len(file[1])), Mode: 0o600}); err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(w, file[1]); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestWebDependencyCacheGoesOutAndComesIn(t *testing.T) {
	client, _ := dependencyProxy(t)
	h := dependencyHarness(t, client)
	content := strings.Repeat("0123456789", 300_000)
	archive := dependencyArchive(t, content)
	answer, _ := h.dependency(websiteSettingsAdminToken, "POST", "/cache/import", "application/x-tar", bytes.NewReader(archive), http.StatusOK)
	var result webdeps.ImportResult
	if err := json.Unmarshal([]byte(answer), &result); err != nil || result != (webdeps.ImportResult{Added: 1, Bytes: int64(len(content))}) {
		t.Errorf("%v %s", err, answer)
	}
	exported, header := h.dependency(websiteSettingsAdminToken, "GET", "/cache/export?kind=maven", "", nil, http.StatusOK)
	if header.Get("Content-Type") != "application/x-tar" || !strings.HasPrefix(header.Get("Content-Disposition"), `attachment; filename="pogo-web-deps-`) || !strings.Contains(exported, content) {
		t.Errorf("%v, %d bytes", header, len(exported))
	}
	if again, _ := h.dependency(websiteSettingsAdminToken, "POST", "/cache/import", "application/x-tar", strings.NewReader(exported), http.StatusOK); !strings.Contains(again, `"present":1`) {
		t.Error(again)
	}
	h.dependency(websiteSettingsAdminToken, "GET", "/cache/export?kind=rust", "", nil, http.StatusBadRequest)
	// Who sends something else gets to know why, however much of it there is.
	for _, body := range [][]byte{bytes.Repeat([]byte("no archive"), 2_000_000), append(archive[:2000:2000], make([]byte, 20<<20)...)} {
		if answer, _ = h.dependency(websiteSettingsAdminToken, "POST", "/cache/import", "application/x-tar", bytes.NewReader(body), http.StatusBadRequest); !strings.Contains(answer, webdeps.CodeInvalidArchive) {
			t.Error(answer)
		}
	}
	if answer, _ = h.dependency(websiteSettingsAdminToken, "POST", "/cache/import", "application/json", strings.NewReader("{}"), http.StatusBadRequest); !strings.Contains(answer, webdeps.CodeInvalidRequest) {
		t.Error(answer)
	}
	// As a browser does it: it sends all it has, and then reads.
	const size = 64 << 20
	conn, err := net.Dial("tcp", h.srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	fmt.Fprintf(conn, "POST %s/cache/import HTTP/1.1\r\nHost: %s\r\nAuthorization: Bearer %s\r\nContent-Type: application/x-tar\r\nContent-Length: %d\r\n\r\n", dependencies, h.srv.Listener.Addr(), websiteSettingsAdminToken, size)
	for sent := 0; sent < size; sent += 1 << 20 {
		if _, err := conn.Write(make([]byte, 1<<20)); err != nil {
			t.Fatalf("after %d MiB: %v", sent>>20, err)
		}
	}
	res, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatal(err)
	}
	if data, _ := io.ReadAll(res.Body); res.StatusCode != http.StatusBadRequest || !strings.Contains(string(data), webdeps.CodeInvalidArchive) {
		t.Errorf("%s %s", res.Status, data)
	}
	if answer, _ = h.dependency(websiteSettingsAdminToken, "POST", "/cache/clean", "application/json", strings.NewReader("{}"), http.StatusOK); !strings.Contains(answer, `"entries":1`) {
		t.Error(answer)
	}
}

// What is imported can go into the base library, and an import can wait until
// an administrator has compared and chosen. What builds did not get can be
// taken away as a list.
func TestWebDependencyBaseLibraryAndReview(t *testing.T) {
	client, p, _ := startDependencyProxy(t)
	h := dependencyHarness(t, client)
	var audit bytes.Buffer
	h.psrv.opts.Logger = log.New(&audit, "", 0)
	admin := websiteSettingsAdminToken
	const pom = "maven/org/x/a/1.0/a-1.0.pom"
	ours, theirs := "<project>\n  <version>1.0</version>\n  <name>ours</name>\n</project>\n", "<project>\n  <version>1.0</version>\n  <name>theirs</name>\n</project>\n"
	h.dependency(admin, "POST", "/cache/import", "application/x-tar", bytes.NewReader(dependencyArchiveOf(t, pom, ours)), http.StatusOK)
	var state webdeps.State
	answer, _ := h.dependency(admin, "GET", "", "", nil, http.StatusOK)
	if err := json.Unmarshal([]byte(answer), &state); err != nil || !slices.Contains(state.Features, webdeps.FeatureBaseLibrary) || !slices.Contains(state.Features, webdeps.FeatureImportReview) || state.Review != nil || state.Cache.BaseEntries != 0 {
		t.Fatalf("%v %s", err, answer)
	}
	h.dependency(admin, "POST", "/cache/import?base=1&conflicts=maybe", "application/x-tar", bytes.NewReader(dependencyArchiveOf(t, pom, theirs)), http.StatusBadRequest)
	answer, _ = h.dependency(admin, "POST", "/cache/import?base=1&conflicts=review", "application/x-tar", bytes.NewReader(dependencyArchiveOf(t, pom, theirs)), http.StatusOK)
	var result webdeps.ImportResult
	if err := json.Unmarshal([]byte(answer), &result); err != nil || result.Review == nil || result.Review.Conflicts != 1 || !result.Review.Base {
		t.Fatalf("%v %s", err, answer)
	}
	id := result.Review.ID
	answer, _ = h.dependency(admin, "GET", "", "", nil, http.StatusOK)
	if !strings.Contains(answer, `"review":{"id":"`+id) {
		t.Errorf("the state does not say that an import waits: %s", answer)
	}
	answer, _ = h.dependency(admin, "GET", "/cache/review", "", nil, http.StatusOK)
	var review webdeps.Review
	if err := json.Unmarshal([]byte(answer), &review); err != nil || len(review.Files) != 1 || review.Files[0].Key != pom || !review.Files[0].Text {
		t.Fatalf("%v %s", err, answer)
	}
	answer, _ = h.dependency(admin, "GET", "/cache/review/diff?id="+id+"&key="+pom, "", nil, http.StatusOK)
	var shown struct {
		Key, Diff      string
		Added, Removed int
	}
	if err := json.Unmarshal([]byte(answer), &shown); err != nil || shown.Key != pom || shown.Added != 1 || shown.Removed != 1 || !strings.Contains(shown.Diff, "-") || !strings.Contains(shown.Diff, "theirs") {
		t.Errorf("%v %s", err, answer)
	}
	h.dependency(admin, "GET", "/cache/review/diff?id=other&key="+pom, "", nil, http.StatusNotFound)
	if answer, _ = h.dependency(admin, "POST", "/cache/import", "application/x-tar", bytes.NewReader(dependencyArchive(t, "jar")), http.StatusConflict); !strings.Contains(answer, webdeps.CodeReviewWaiting) {
		t.Error(answer)
	}
	answer, _ = h.dependency(admin, "POST", "/cache/review/commit", "application/json", strings.NewReader(`{"id":"`+id+`","default":"take"}`), http.StatusOK)
	result = webdeps.ImportResult{}
	if err := json.Unmarshal([]byte(answer), &result); err != nil || result.Took != 1 || result.Base != 1 || result.Review != nil {
		t.Fatalf("%v %s", err, answer)
	}
	h.dependency(admin, "POST", "/cache/review/commit", "application/json", strings.NewReader(`{"id":"`+id+`","default":"take"}`), http.StatusNotFound)
	// Into the cache, and out of the base library alone.
	h.dependency(admin, "POST", "/cache/import", "application/x-tar", bytes.NewReader(dependencyArchive(t, "jar")), http.StatusOK)
	answer, _ = h.dependency(admin, "GET", "", "", nil, http.StatusOK)
	state = webdeps.State{}
	if err := json.Unmarshal([]byte(answer), &state); err != nil || state.Cache.BaseEntries != 1 || state.Cache.Entries != 2 || state.Review != nil {
		t.Fatalf("%v %s", err, answer)
	}
	exported, header := h.dependency(admin, "GET", "/cache/export?scope=base", "", nil, http.StatusOK)
	if !strings.Contains(exported, "theirs") || strings.Contains(exported, "a-1.0.jar") || !strings.HasPrefix(header.Get("Content-Disposition"), `attachment; filename="pogo-web-deps-base-`) {
		t.Errorf("%v %q", header, exported)
	}
	h.dependency(admin, "GET", "/cache/export?scope=some", "", nil, http.StatusBadRequest)
	// An import that is discarded leaves nothing.
	answer, _ = h.dependency(admin, "POST", "/cache/import?conflicts=review", "application/x-tar", bytes.NewReader(dependencyArchiveOf(t, pom, ours)), http.StatusOK)
	result = webdeps.ImportResult{}
	if err := json.Unmarshal([]byte(answer), &result); err != nil || result.Review == nil {
		t.Fatalf("%v %s", err, answer)
	}
	h.dependency(admin, "DELETE", "/cache/review?id="+result.Review.ID, "", nil, http.StatusOK)
	h.dependency(admin, "DELETE", "/cache/review?id="+result.Review.ID, "", nil, http.StatusNotFound)
	if answer, _ = h.dependency(admin, "POST", "/cache/clean", "application/json", strings.NewReader(`{"scope":"base"}`), http.StatusOK); !strings.Contains(answer, `"entries":1`) {
		t.Error(answer)
	}
	if answer, _ = h.dependency(admin, "POST", "/cache/clean", "application/json", strings.NewReader(`{"scope":"all"}`), http.StatusOK); !strings.Contains(answer, `"entries":1`) {
		t.Error(answer)
	}
	// A build asks for what is not there.
	for range 2 {
		req := httptest.NewRequest("GET", "/maven/org/x/missing/1.0/missing-1.0.jar", nil)
		p.Builds().ServeHTTP(httptest.NewRecorder(), req)
	}
	missing, header := h.dependency(admin, "GET", "/problems/missing", "", nil, http.StatusOK)
	if header.Get("Content-Type") != "text/plain; charset=utf-8" || !strings.HasPrefix(header.Get("Content-Disposition"), `attachment; filename="pogo-web-deps-missing-`) || !strings.Contains(missing, "maven\t/maven/org/x/missing/1.0/missing-1.0.jar\tnot-configured\t2\t") {
		t.Errorf("%v %q", header, missing)
	}
	for _, line := range []string{
		"settings-admin imported a cache to be reviewed, 1 files are here with other content",
		"settings-admin committed a reviewed import, 0 entries added, 1 files taken in place of those here, 0 kept",
		"settings-admin exports the base library",
		"settings-admin discarded an import that waited to be reviewed",
		"settings-admin cleaned the base library, 1 entries",
		"settings-admin cleaned the cache and the base library, 1 entries",
	} {
		if !strings.Contains(audit.String(), "web dependencies: "+line+"\n") {
			t.Errorf("not in the log: %s\n%s", line, audit.String())
		}
	}
}

// A fill gets what lock files and lists of misses name, and its result is a
// file to take to where it is missing. This proxy has no repository: it says
// so before anything begins, and what it could not get is said with why.
func TestWebDependencyFill(t *testing.T) {
	client, p, _ := startDependencyProxy(t)
	h := dependencyHarness(t, client)
	var audit bytes.Buffer
	h.psrv.opts.Logger = log.New(&audit, "", 0)
	admin := websiteSettingsAdminToken
	if answer, _ := h.dependency(admin, "GET", "/fill", "", nil, http.StatusNotFound); !strings.Contains(answer, webdeps.CodeNoFill) {
		t.Error(answer)
	}
	request := func(files ...webdeps.FillFile) io.Reader {
		data, _ := json.Marshal(webdeps.FillRequest{Files: files, Target: webdeps.Target{OS: "linux", Arch: "amd64"}})
		return bytes.NewReader(data)
	}
	sum := webdeps.FillFile{Name: "go.sum", Content: "example.com/m v1.0.0 h1:x=\n"}
	answer, _ := h.dependency(admin, "POST", "/fill/plan", "application/json", request(sum, webdeps.FillFile{Name: "notes.md", Content: "hi"}), http.StatusOK)
	var plan webdeps.FillPlan
	if err := json.Unmarshal([]byte(answer), &plan); err != nil || len(plan.Sources) != 2 || plan.Sources[0].Things != 3 || plan.Sources[1].Form != webdeps.FormUnknown || fmt.Sprint(plan.Unreachable) != "[go]" {
		t.Fatalf("%v %s", err, answer)
	}
	if answer, _ = h.dependency(admin, "POST", "/fill", "application/json", request(webdeps.FillFile{Name: "notes.md", Content: "hi"}), http.StatusBadRequest); !strings.Contains(answer, webdeps.CodeNothingToFill) {
		t.Error(answer)
	}
	h.dependency(admin, "POST", "/fill", "application/json", request(sum), http.StatusOK)
	var fill webdeps.Fill
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		answer, _ = h.dependency(admin, "GET", "/fill", "", nil, http.StatusOK)
		fill = webdeps.Fill{}
		if err := json.Unmarshal([]byte(answer), &fill); err != nil {
			t.Fatal(err)
		}
		if fill.State != webdeps.FillRunning || time.Now().After(deadline) {
			break
		}
	}
	if fill.State != webdeps.FillDone || fill.Failed != 3 || fill.Failures[0].Code != webdeps.ProblemNotConfigured || fill.Failures[0].Kind != webdeps.Go {
		t.Fatalf("%+v", fill)
	}
	exported, header := h.dependency(admin, "GET", "/fill/export", "", nil, http.StatusOK)
	if header.Get("Content-Type") != "application/x-tar" || !strings.HasPrefix(header.Get("Content-Disposition"), `attachment; filename="pogo-web-deps-fill-`) || !strings.Contains(exported, "pogo-web-deps.json") {
		t.Errorf("%v %q", header, exported[:min(len(exported), 200)])
	}
	// The page says the name of the file before it is downloaded.
	var named struct {
		ExportName string `json:"export_name"`
	}
	answer, _ = h.dependency(admin, "GET", "/fill", "", nil, http.StatusOK)
	if err := json.Unmarshal([]byte(answer), &named); err != nil || named.ExportName != fillExportName(fill) || header.Get("Content-Disposition") != `attachment; filename="`+named.ExportName+`"` {
		t.Errorf("%v %s %q", err, answer, header.Get("Content-Disposition"))
	}
	if answer, _ = h.dependency(admin, "POST", "/fill/stop", "application/json", strings.NewReader("{}"), http.StatusOK); !strings.Contains(answer, `"state":"done"`) {
		t.Error(answer)
	}
	// What builds missed and what is there by now.
	p.Builds().ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/maven/org/x/a/1.0/a-1.0.jar", nil))
	if missing, _ := h.dependency(admin, "GET", "/problems/missing", "", nil, http.StatusOK); !strings.Contains(missing, "/maven/org/x/a/1.0/a-1.0.jar") {
		t.Error(missing)
	}
	h.dependency(admin, "POST", "/cache/import", "application/x-tar", bytes.NewReader(dependencyArchive(t, "jar")), http.StatusOK)
	missing, _ := h.dependency(admin, "GET", "/problems/missing", "", nil, http.StatusOK)
	if strings.Contains(missing, "a-1.0.jar") {
		t.Errorf("what is there now is still missing: %s", missing)
	}
	// The list says what machine it is of, which a fill elsewhere reads.
	if !strings.Contains(missing, "\n# platform: linux/"+runtime.GOARCH+"\n") || strings.Contains(missing, "# python:") {
		t.Errorf("%q", missing)
	}
	// What is there by now is listed until a build begins after it was missed.
	filled := func() bool {
		answer, _ := h.dependency(admin, "GET", "/problems", "", nil, http.StatusOK)
		return strings.Contains(answer, `"path":"/maven/org/x/a/1.0/a-1.0.jar"`) && strings.Contains(answer, `"present":true`)
	}
	if !filled() {
		t.Error("what was filled in is not listed")
	}
	h.psrv.mgr.noteBuild(time.Now().Add(-time.Hour))
	if !filled() {
		t.Error("a build that began before the miss took it off the list")
	}
	h.psrv.mgr.noteBuild(time.Now())
	if filled() {
		t.Error("what a build has had since is listed still")
	}
	for _, line := range []string{"settings-admin began a fill of 1 files for linux/amd64", "settings-admin exports what a fill got", "settings-admin stopped a fill"} {
		if !strings.Contains(audit.String(), "web dependencies: "+line+"\n") {
			t.Errorf("not in the log: %s\n%s", line, audit.String())
		}
	}
}

// The machine that a list of misses is of: the platform of the runner's
// images, and their Pythons.
func TestMissingListSaysItsMachine(t *testing.T) {
	profiles := []webservice.ProfileInfo{{Profile: "python-web", Version: "3.11", Arch: "arm64"}, {Profile: "node-web", Version: "24", Arch: "arm64"}}
	if platform, pythons := machineOf(profiles); platform != "linux/arm64" || fmt.Sprint(pythons) != "[3.11]" {
		t.Errorf("%s %v", platform, pythons)
	}
	profiles = append(profiles, webservice.ProfileInfo{Profile: "python-web", Version: "3.12.4"}, webservice.ProfileInfo{Profile: "python-web", Version: "3.11.9", Arch: "arm64"})
	if platform, pythons := machineOf(profiles); platform != "linux/arm64" || fmt.Sprint(pythons) != "[3.11 3.12]" {
		t.Errorf("%s %v", platform, pythons)
	}
	// Images of two platforms: this process's.
	profiles = append(profiles, webservice.ProfileInfo{Profile: "java-web", Version: "21", Arch: "amd64"})
	if platform, _ := machineOf(profiles); platform != "linux/"+runtime.GOARCH {
		t.Error(platform)
	}
	if platform, pythons := machineOf(nil); platform != "linux/"+runtime.GOARCH || pythons != nil {
		t.Errorf("%s %v", platform, pythons)
	}
}

// A local repository waits for a look at what was made of it, and goes where
// the administrator chooses then; a proxy that cannot do that is not asked to.
func TestWebDependencyLocalRepository(t *testing.T) {
	client, _, _ := startDependencyProxy(t)
	h := dependencyHarness(t, client)
	var audit bytes.Buffer
	h.psrv.opts.Logger = log.New(&audit, "", 0)
	admin := websiteSettingsAdminToken
	var b bytes.Buffer
	w := tar.NewWriter(&b)
	for _, file := range [][2]string{
		{"repository/org/x/a/1.0/a-1.0.pom", "<project><groupId>org.x</groupId><artifactId>a</artifactId><version>1.0</version></project>"},
		{"repository/org/x/a/1.0/a-1.0.jar", "jar"},
		{"repository/org/x/a/1.0/_remote.repositories", "a-1.0.jar>central="},
	} {
		if err := w.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: file[0], Size: int64(len(file[1])), Mode: 0o644}); err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(w, file[1]); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	answer, _ := h.dependency(admin, "POST", "/cache/import?summary=1", "application/x-tar", bytes.NewReader(b.Bytes()), http.StatusOK)
	var result webdeps.ImportResult
	if err := json.Unmarshal([]byte(answer), &result); err != nil || result.Review == nil || result.Review.Local == nil || result.Review.Base {
		t.Fatalf("%v %s", err, answer)
	}
	local := result.Review.Local
	if len(local.Forms) != 1 || local.Forms[0].Form != webdeps.LocalMaven || local.Forms[0].Files != 2 || local.Forms[0].Root != "repository" || len(local.Skipped) != 1 || local.Skipped[0].Why != webdeps.LocalSkipRecords || result.Review.Fits == nil || !result.Review.Fits.Base || !result.Review.Fits.Cache {
		t.Fatalf("%s", answer)
	}
	var state webdeps.State
	answer, _ = h.dependency(admin, "GET", "", "", nil, http.StatusOK)
	if err := json.Unmarshal([]byte(answer), &state); err != nil || !slices.Contains(state.Features, webdeps.FeatureLocalRepositories) || state.Review == nil || state.Review.Local == nil {
		t.Fatalf("%v %s", err, answer)
	}
	answer, _ = h.dependency(admin, "POST", "/cache/review/commit", "application/json", strings.NewReader(`{"id":"`+result.Review.ID+`","default":"keep","base":true}`), http.StatusOK)
	result = webdeps.ImportResult{}
	if err := json.Unmarshal([]byte(answer), &result); err != nil || result.Added != 2 || result.Base != 2 || result.Local == nil {
		t.Fatalf("%v %s", err, answer)
	}
	// Not one at all.
	if answer, _ = h.dependency(admin, "POST", "/cache/import?summary=1", "application/x-tar", bytes.NewReader(dependencyTar(t, "notes.txt", "x")), http.StatusBadRequest); !strings.Contains(answer, `"why":"unknown"`) {
		t.Error(answer)
	}
	for _, line := range []string{
		"settings-admin imported a local repository (maven-repository: 2 files) to be reviewed, 0 files are here with other content",
		"settings-admin committed a reviewed import into the base library, 2 entries added, 0 files taken in place of those here, 0 kept",
	} {
		if !strings.Contains(audit.String(), "web dependencies: "+line+"\n") {
			t.Errorf("not in the log: %s\n%s", line, audit.String())
		}
	}

	// A proxy of before would not read a choice of where it goes.
	dir := t.TempDir()
	tokenFile := filepath.Join(dir, "token")
	if err := os.WriteFile(tokenFile, []byte(strings.Repeat("t", 40)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	committed := 0
	old := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/state":
			_ = json.NewEncoder(w).Encode(webdeps.State{Features: []string{webdeps.FeatureBaseLibrary, webdeps.FeatureImportReview}})
		case "/v1/cache/review/commit":
			committed++
			_ = json.NewEncoder(w).Encode(webdeps.ImportResult{Added: 1})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(old.Close)
	oldClient, err := webdeps.NewClient(old.URL, tokenFile)
	if err != nil {
		t.Fatal(err)
	}
	h2 := dependencyHarness(t, oldClient)
	if answer, _ = h2.dependency(admin, "POST", "/cache/review/commit", "application/json", strings.NewReader(`{"id":"r","default":"keep","base":false}`), http.StatusConflict); !strings.Contains(answer, "PROXY_TOO_OLD") || committed != 0 {
		t.Errorf("%d %s", committed, answer)
	}
	h2.dependency(admin, "POST", "/cache/review/commit", "application/json", strings.NewReader(`{"id":"r","default":"keep"}`), http.StatusOK)
	if committed != 1 {
		t.Errorf("%d", committed)
	}
}

func dependencyTar(t *testing.T, name, content string) []byte {
	t.Helper()
	var b bytes.Buffer
	w := tar.NewWriter(&b)
	if err := w.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: name, Size: int64(len(content)), Mode: 0o644}); err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(w, content); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}
