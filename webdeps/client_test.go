package webdeps_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	proxy "github.com/yosukeno/pogo/internal/webdeps"
	"github.com/yosukeno/pogo/webdeps"
)

// startProxy is a real proxy behind a socket.
func startProxy(t *testing.T) (*webdeps.Client, string) {
	t.Helper()
	// A socket's path must be short.
	dir, err := os.MkdirTemp("", "d")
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
	return client, dir
}

func code(err error) string {
	var refusal *webdeps.Error
	if errors.As(err, &refusal) {
		return refusal.Code
	}
	return ""
}

func TestClientManagesAProxy(t *testing.T) {
	client, dir := startProxy(t)
	ctx := context.Background()
	repository, err := client.SetRepository(ctx, webdeps.Maven, webdeps.RepositorySettings{
		URL: "http://127.0.0.1:9/maven", AllowPrivate: true, FileHosts: []string{"files.example.com"}, Account: &webdeps.Account{Type: webdeps.AccountBasic, Username: "someone", Secret: "very-secret"},
	})
	if err != nil || repository.URL != "http://127.0.0.1:9/maven" || !repository.Account.Saved || repository.UpdatedAt.IsZero() {
		t.Fatalf("%+v %v", repository, err)
	}
	check, err := client.TestRepository(ctx, webdeps.Maven, webdeps.TestRequest{})
	if err != nil || check.OK || check.Code != webdeps.CheckAddress {
		t.Errorf("%+v %v", check, err)
	}
	state, err := client.State(ctx)
	if err != nil || len(state.Repositories) != 4 || state.Repositories[0].Check == nil || state.Repositories[0].Check.Code != webdeps.CheckAddress {
		t.Errorf("%+v %v", state, err)
	}
	if _, err := client.SetRepository(ctx, webdeps.Maven, webdeps.RepositorySettings{URL: "https://other.example.com"}); code(err) != webdeps.CodeAccountElsewhere {
		t.Errorf("%v", err)
	}
	if _, err := client.SetRepository(ctx, "rust/../maven", webdeps.RepositorySettings{}); code(err) == "" {
		t.Errorf("%v", err)
	}
	if problems, err := client.Problems(ctx, "10.0.0.1", time.Now()); err != nil || len(problems) != 0 {
		t.Errorf("%+v %v", problems, err)
	}
	versions, err := client.Versions(ctx, webdeps.VersionsRequest{Packages: []webdeps.PackageQuery{{Kind: webdeps.Maven, Path: "/maven/org/x/a/1.0/a-1.0.pom"}, {Kind: webdeps.NPM, Name: "left-pad"}}})
	if err != nil || len(versions.Packages) != 2 || versions.Packages[0].Name != "org.x:a" || versions.Packages[0].Version != "1.0" || versions.Packages[0].Versions == nil || versions.Packages[1].Name != "left-pad" {
		t.Errorf("%+v %v", versions, err)
	}
	if _, err := client.Versions(ctx, webdeps.VersionsRequest{}); code(err) != webdeps.CodeInvalidRequest {
		t.Errorf("%v", err)
	}
	if result, err := client.Clean(ctx, webdeps.CleanRequest{Kinds: []webdeps.Kind{webdeps.Go}}); err != nil || result.Entries != 0 {
		t.Errorf("%+v %v", result, err)
	}
	export, err := client.Export(ctx, "", webdeps.Maven, webdeps.NPM)
	if err != nil {
		t.Fatal(err)
	}
	archive, err := io.ReadAll(export)
	export.Close()
	if err != nil || !bytes.Contains(archive, []byte("pogo-web-deps.json")) {
		t.Fatalf("%v %d bytes", err, len(archive))
	}
	if result, err := client.Import(ctx, bytes.NewReader(archive), webdeps.ImportOptions{}); err != nil || result.Added != 0 {
		t.Errorf("%+v %v", result, err)
	}
	if _, err := client.Export(ctx, "", "rust"); code(err) != webdeps.CodeInvalidRequest {
		t.Errorf("%v", err)
	}
	// A refusal comes through although there is more to send than anybody reads.
	if _, err := client.Import(ctx, io.MultiReader(strings.NewReader("no archive"), io.LimitReader(zeros{}, 64<<20)), webdeps.ImportOptions{}); code(err) != webdeps.CodeInvalidArchive {
		t.Errorf("%v", err)
	}
	// The token is read again each time.
	if err := os.WriteFile(filepath.Join(dir, "token"), []byte(strings.Repeat("x", 40)), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := client.State(ctx); code(err) != webdeps.CodeUnavailable || !strings.Contains(err.Error(), "token") {
		t.Errorf("%v", err)
	}
	if err := os.Remove(filepath.Join(dir, "token")); err != nil {
		t.Fatal(err)
	}
	if _, err := client.State(ctx); code(err) != webdeps.CodeUnavailable {
		t.Errorf("%v", err)
	}
}

type zeros struct{}

func (zeros) Read(p []byte) (int, error) { clear(p); return len(p), nil }

// A whole cache is sent only to who wants it.
func TestClientAsksBeforeItSendsACache(t *testing.T) {
	client, dir := startProxy(t)
	if err := os.WriteFile(filepath.Join(dir, "token"), []byte(strings.Repeat("x", 40)), 0o600); err != nil {
		t.Fatal(err)
	}
	var read atomic.Int64
	archive := io.LimitReader(counting{&read}, 1<<30)
	if _, err := client.Import(context.Background(), archive, webdeps.ImportOptions{}); code(err) != webdeps.CodeUnavailable {
		t.Errorf("%v", err)
	}
	if n := read.Load(); n > 64<<10 {
		t.Errorf("%d bytes were sent to who did not want them", n)
	}
}

type counting struct{ n *atomic.Int64 }

func (c counting) Read(p []byte) (int, error) { c.n.Add(int64(len(p))); clear(p); return len(p), nil }

func TestTokensThatCannotBe(t *testing.T) {
	file := filepath.Join(t.TempDir(), "token")
	if _, err := webdeps.ReadToken(file); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("%v", err)
	}
	for content, ok := range map[string]bool{
		"": false, "\n": false, strings.Repeat("x", 31): false, strings.Repeat("x", 32): true, strings.Repeat("x", 32) + "\n": true, strings.Repeat("x ", 32): false, strings.Repeat("x", 32) + "\n" + strings.Repeat("y", 32): false,
	} {
		if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if token, err := webdeps.ReadToken(file); (err == nil) != ok || ok && token != strings.TrimSpace(content) {
			t.Errorf("%q: %q %v", content, token, err)
		}
	}
}

func TestClientOfAProxyThatIsNotThere(t *testing.T) {
	dir := t.TempDir()
	tokenFile := filepath.Join(dir, "token")
	if err := os.WriteFile(tokenFile, []byte(strings.Repeat("x", 40)), 0o600); err != nil {
		t.Fatal(err)
	}
	client, err := webdeps.NewClient("unix:"+filepath.Join(dir, "none"), tokenFile)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := client.State(ctx); code(err) != webdeps.CodeUnavailable || strings.Contains(err.Error(), dir) {
		t.Errorf("%v", err)
	}
	if _, err := client.Export(ctx, ""); code(err) != webdeps.CodeUnavailable {
		t.Errorf("%v", err)
	}
	if _, err := client.Import(ctx, strings.NewReader(""), webdeps.ImportOptions{}); code(err) != webdeps.CodeUnavailable {
		t.Errorf("%v", err)
	}
	ended, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := client.State(ended); !errors.Is(err, context.Canceled) {
		t.Errorf("%v", err)
	}
}

func TestClientOfSomethingElse(t *testing.T) {
	tokenFile := filepath.Join(t.TempDir(), "token")
	token := strings.Repeat("x", 40)
	if err := os.WriteFile(tokenFile, []byte(token+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var answer atomic.Value
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+token {
			t.Errorf("%v", r.Header)
		}
		answer.Load().(func(http.ResponseWriter, *http.Request))(w, r)
	}))
	defer server.Close()
	client, err := webdeps.NewClient(server.URL+"/", tokenFile)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for name, f := range map[string]func(http.ResponseWriter, *http.Request){
		"a web page":              func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "<html>") },
		"an error that is none":   func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "x", 500) },
		"an error without a code": func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(400); io.WriteString(w, `{"error":{}}`) },
		"a redirect": func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/elsewhere" {
				io.WriteString(w, `{"repositories":[]}`) // where the token has no business
				return
			}
			http.Redirect(w, r, "/elsewhere", http.StatusFound)
		},
		"nothing": func(w http.ResponseWriter, _ *http.Request) { panic(http.ErrAbortHandler) },
	} {
		answer.Store(f)
		if _, err := client.State(ctx); code(err) != webdeps.CodeUnavailable {
			t.Errorf("%s: %v", name, err)
		}
	}
	// What an archive that cannot be read says is passed on.
	answer.Store(func(w http.ResponseWriter, r *http.Request) { _, _ = io.Copy(io.Discard, r.Body) })
	broken := errors.New("the sender has gone")
	if _, err := client.Import(ctx, io.MultiReader(strings.NewReader("x"), failing{broken}), webdeps.ImportOptions{}); !errors.Is(err, broken) {
		t.Errorf("%v", err)
	}
}

type failing struct{ err error }

func (f failing) Read([]byte) (int, error) { return 0, f.err }

func TestClientAddresses(t *testing.T) {
	for address, ok := range map[string]bool{
		"unix:/run/x/admin.sock": true, "unix:///run/x/admin.sock": true, "http://web-deps:9092": true, "http://web-deps:9092/": true, "https://web-deps": true,
		"": false, "unix:": false, "unix:admin.sock": false, "web-deps:9092": false, "ftp://web-deps": false, "http://": false, "http://u:p@web-deps": false, "http://web-deps/path": false, "http://web-deps?x": false, "http://web-deps#x": false,
	} {
		if _, err := webdeps.NewClient(address, "/run/x/token"); (err == nil) != ok {
			t.Errorf("%q: %v", address, err)
		}
	}
	if _, err := webdeps.NewClient("unix:/run/x/admin.sock", "token"); err == nil {
		t.Error("a relative token file")
	}
}

func TestFillThroughTheClient(t *testing.T) {
	client, _ := startProxy(t)
	ctx := context.Background()
	if _, err := client.Fill(ctx); code(err) != webdeps.CodeNoFill {
		t.Errorf("%v", err)
	}
	request := webdeps.FillRequest{Files: []webdeps.FillFile{{Name: "go.sum", Content: "example.com/m v1.0.0/go.mod h1:x=\n"}}, Target: webdeps.Target{OS: "linux", Arch: "amd64"}}
	plan, err := client.PlanFill(ctx, request)
	if err != nil || len(plan.Things) != 1 || plan.Things[0] != (webdeps.KindCount{Kind: webdeps.Go, Count: 1}) || len(plan.Unreachable) != 1 {
		t.Fatalf("%+v %v", plan, err)
	}
	if started, err := client.StartFill(ctx, request); err != nil || started.Found != 1 {
		t.Fatalf("%+v %v", started, err)
	}
	if stopped, err := client.StopFill(ctx); err != nil || stopped.State == webdeps.FillRunning {
		t.Errorf("%+v %v", stopped, err)
	}
	export, err := client.ExportFill(ctx)
	if err != nil {
		t.Fatal(err)
	}
	archive, err := io.ReadAll(export)
	export.Close()
	if err != nil || !bytes.Contains(archive, []byte("pogo-web-deps.json")) {
		t.Errorf("%v %d bytes", err, len(archive))
	}
	if state, err := client.State(ctx); err != nil || !slices.Contains(state.Features, webdeps.FeatureFill) {
		t.Errorf("%+v %v", state.Features, err)
	}
}
