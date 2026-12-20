package webdeps

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	api "github.com/yosukeno/pogo/webdeps"
)

const testToken = "0123456789abcdef0123456789abcdef"

// clock is a time that tests move.
type clock struct{ atomic.Int64 }

func newClock() *clock {
	c := &clock{}
	c.Store(time.Date(2026, 11, 25, 12, 0, 0, 0, time.UTC).UnixNano())
	return c
}

func (c *clock) now() time.Time          { return time.Unix(0, c.Load()).UTC() }
func (c *clock) advance(d time.Duration) { c.Add(int64(d)) }

// rig is a proxy with its two listeners.
type rig struct {
	t      *testing.T
	p      *Proxy
	opts   Options
	clock  *clock
	builds *httptest.Server
	admin  *httptest.Server
	log    *syncBuffer
	names  map[string]string // of hosts, and their addresses; nothing else resolves
}

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *syncBuffer) Printf(format string, args ...any) {
	b.mu.Lock()
	defer b.mu.Unlock()
	fmt.Fprintf(&b.b, format+"\n", args...)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

func quickLimits() *limits {
	l := defaultLimits
	l.connect, l.answer, l.patience, l.stall = 5*time.Second, 10*time.Second, 5*time.Second, 5*time.Second
	l.retry, l.test, l.abandon, l.minFree, l.outage = time.Millisecond, 5*time.Second, 200*time.Millisecond, 0, 100*time.Millisecond
	return &l
}

// newRig takes changes to the options. Names that end in .test are at loopback,
// which this proxy may connect to.
func newRig(t *testing.T, change ...func(*Options)) *rig {
	t.Helper()
	g := &rig{t: t, clock: newClock(), log: &syncBuffer{}, names: map[string]string{}}
	g.opts = Options{
		StateDir: filepath.Join(t.TempDir(), "state"), Logf: g.log.Printf, now: g.clock.now, limits: quickLimits(), volatile: true,
		resolve: func(_ context.Context, host string) ([]netip.Addr, error) {
			if strings.HasSuffix(host, ".test") {
				return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
			}
			if address, ok := g.names[host]; ok {
				return []netip.Addr{netip.MustParseAddr(address)}, nil
			}
			return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
		},
		reach: func(a netip.Addr) bool { return a == netip.MustParseAddr("127.0.0.1") },
	}
	for _, f := range change {
		f(&g.opts)
	}
	g.open()
	t.Cleanup(func() {
		g.close()
		if t.Failed() {
			t.Logf("log of the proxy:\n%s", g.log)
		}
	})
	return g
}

func (g *rig) open() {
	g.t.Helper()
	var err error
	if g.p, err = New(g.opts); err != nil {
		g.t.Fatal(err)
	}
	admin, err := g.p.Admin(testToken)
	if err != nil {
		g.t.Fatal(err)
	}
	g.builds, g.admin = httptest.NewUnstartedServer(g.p.Builds()), httptest.NewServer(admin)
	g.builds.Start()
}

func (g *rig) close() {
	if g.p == nil {
		return
	}
	g.builds.CloseClientConnections()
	g.builds.Close()
	g.admin.Close()
	if err := g.p.Close(); err != nil {
		g.t.Error(err)
	}
	// Whatever happened, nothing that there is a limited number of is lost. A
	// handler that took over its connection may still be on its way out.
	lost := g.lost()
	for deadline := time.Now().Add(10 * time.Second); lost != "" && time.Now().Before(deadline); lost = g.lost() {
		time.Sleep(5 * time.Millisecond)
	}
	if lost != "" {
		g.t.Errorf("after the end: %s", lost)
	}
	g.p = nil
}

// lost says what is still taken.
func (g *rig) lost() string {
	g.p.mu.Lock()
	fetches := len(g.p.fetches)
	g.p.mu.Unlock()
	g.p.builds.mu.Lock()
	g.p.reading.mu.Lock()
	clients := len(g.p.builds.clients) + len(g.p.reading.clients)
	g.p.reading.mu.Unlock()
	g.p.builds.mu.Unlock()
	var memory int64
	var waiting int
	for _, b := range []*budget{g.p.memory, g.p.small} {
		b.mu.Lock()
		memory += b.size - b.free
		waiting += len(b.waiting)
		b.mu.Unlock()
	}
	left := g.p.left.Load()
	if fetches+clients+len(g.p.slots)+int(memory)+waiting+int(left) == 0 {
		return ""
	}
	return fmt.Sprintf("%d fetches, %d left, %d clients, %d slots, %d bytes of memory, %d who wait for some", fetches, left, clients, len(g.p.slots), memory, waiting)
}

// reopen is what a restart is.
func (g *rig) reopen() {
	g.t.Helper()
	g.close()
	g.open()
}

// counted waits until the cache is.
func (g *rig) counted() {
	g.t.Helper()
	select {
	case <-g.p.cache.counted:
	case <-time.After(10 * time.Second):
		g.t.Fatal("the cache was not counted")
	}
}

// answered is an answer to a build.
type answered struct {
	status int
	reason string
	header http.Header
	body   string
}

var plainClient = &http.Client{
	Transport:     &http.Transport{Proxy: nil, DisableCompression: true},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	Timeout:       30 * time.Second,
}

func (g *rig) do(method, path string, header http.Header) (answered, error) {
	req, err := http.NewRequest(method, g.builds.URL, nil)
	if err != nil {
		return answered{}, err
	}
	// As it is, without anything made of it.
	req.URL.Opaque = path
	if strings.HasPrefix(path, "//") {
		req.URL.Opaque = ""
		req.URL.Path = path
	}
	if header != nil {
		req.Header = header
		if host := header.Get("Host"); host != "" {
			req.Host = host
		}
	}
	res, err := plainClient.Do(req)
	if err != nil {
		return answered{}, err
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	reason := strings.TrimPrefix(res.Status, fmt.Sprint(res.StatusCode, " "))
	return answered{res.StatusCode, reason, res.Header, string(body)}, err
}

func (g *rig) get(path string, header ...string) answered {
	g.t.Helper()
	h := http.Header{}
	for i := 0; i+1 < len(header); i += 2 {
		h.Set(header[i], header[i+1])
	}
	a, err := g.do(http.MethodGet, path, h)
	if err != nil {
		g.t.Fatalf("GET %s: %v", path, err)
	}
	return a
}

// want gets something and looks at status and body.
func (g *rig) want(path, body string) answered {
	g.t.Helper()
	a := g.get(path)
	if a.status != http.StatusOK || a.body != body {
		g.t.Fatalf("GET %s: %d %s: %q, want %q", path, a.status, a.reason, shortened(a.body), shortened(body))
	}
	return a
}

func shortened(s string) string {
	if len(s) > 300 {
		return s[:300] + "..."
	}
	return s
}

// refuse gets something that is refused.
func (g *rig) refuse(path string, status int, text string) answered {
	g.t.Helper()
	a := g.get(path)
	if a.status != status || !strings.Contains(a.body, text) {
		g.t.Fatalf("GET %s: %d %s: %q, want %d with %q", path, a.status, a.reason, shortened(a.body), status, text)
	}
	return a
}

// withhold gets something that turns out to be wrong while it comes: either the
// answer breaks off, or it is a refusal. Nobody gets all of it.
func (g *rig) withhold(path, content string) {
	g.t.Helper()
	a, err := g.do(http.MethodGet, path, nil)
	if a.status == http.StatusOK && (err == nil || strings.Contains(a.body, content)) {
		g.t.Errorf("GET %s: given out: %v %s", path, err, shortened(a.body))
	}
}

// call asks the management interface.
func (g *rig) call(method, path string, in, out any) *api.Error {
	g.t.Helper()
	var body io.Reader
	if in != nil {
		data, err := json.Marshal(in)
		if err != nil {
			g.t.Fatal(err)
		}
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequest(method, g.admin.URL+path, body)
	if err != nil {
		g.t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+testToken)
	res, err := plainClient.Do(req)
	if err != nil {
		g.t.Fatal(err)
	}
	defer res.Body.Close()
	data, err := io.ReadAll(res.Body)
	if err != nil {
		g.t.Fatal(err)
	}
	if res.StatusCode != http.StatusOK {
		var refusal struct {
			Error *api.Error `json:"error"`
		}
		if json.Unmarshal(data, &refusal) != nil || refusal.Error == nil {
			g.t.Fatalf("%s %s: %s: %s", method, path, res.Status, data)
		}
		return refusal.Error
	}
	if out != nil {
		if err := json.Unmarshal(data, out); err != nil {
			g.t.Fatalf("%s %s: %v: %s", method, path, err, data)
		}
	}
	return nil
}

// set configures a repository.
func (g *rig) set(kind api.Kind, s api.RepositorySettings) api.Repository {
	g.t.Helper()
	var v api.Repository
	if err := g.call(http.MethodPut, "/v1/repositories/"+string(kind), s, &v); err != nil {
		g.t.Fatalf("setting %s: %+v", kind, err)
	}
	return v
}

func (g *rig) unset(kind api.Kind) { g.t.Helper(); g.set(kind, api.RepositorySettings{}) }

func (g *rig) state() api.State {
	g.t.Helper()
	var v api.State
	if err := g.call(http.MethodGet, "/v1/state", nil, &v); err != nil {
		g.t.Fatal(err)
	}
	return v
}

func (g *rig) problemList() []api.Problem {
	g.t.Helper()
	var v []api.Problem
	if err := g.call(http.MethodGet, "/v1/problems", nil, &v); err != nil {
		g.t.Fatal(err)
	}
	return v
}

// lastProblem is the one that has just come up.
func (g *rig) lastProblem(code string) api.Problem {
	g.t.Helper()
	list := g.problemList()
	if len(list) == 0 || list[0].Code != code {
		g.t.Fatalf("want a problem %q, have %+v", code, list)
	}
	return list[0]
}

// repo is a repository that remembers what it was asked for.
type repo struct {
	*httptest.Server
	t *testing.T

	mu       sync.Mutex
	files    map[string]any // by path: a string, or an http.HandlerFunc
	requests []*http.Request
}

func newRepo(t *testing.T, files map[string]any) *repo {
	t.Helper()
	r := &repo{t: t, files: files}
	r.Server = httptest.NewServer(http.HandlerFunc(r.serve))
	t.Cleanup(r.Close)
	return r
}

// newSecureRepo has a certificate for example.com.
func newSecureRepo(t *testing.T, files map[string]any) *repo {
	t.Helper()
	r := &repo{t: t, files: files}
	r.Server = httptest.NewUnstartedServer(http.HandlerFunc(r.serve))
	r.Server.EnableHTTP2 = true
	r.Server.Config.ErrorLog = log.New(io.Discard, "", 0) // of handshakes that a test wants to fail
	r.StartTLS()
	t.Cleanup(r.Close)
	return r
}

func (r *repo) serve(w http.ResponseWriter, req *http.Request) {
	r.mu.Lock()
	r.requests = append(r.requests, req.Clone(context.Background()))
	file, ok := r.files[req.URL.EscapedPath()]
	r.mu.Unlock()
	if !ok {
		http.NotFound(w, req)
		return
	}
	switch file := file.(type) {
	case string:
		if w.Header().Get("Content-Type") == "" {
			w.Header().Set("Content-Type", "application/octet-stream")
		}
		_, _ = io.WriteString(w, file)
	case func(http.ResponseWriter, *http.Request):
		file(w, req)
	default:
		r.t.Errorf("a repository cannot serve a %T", file)
	}
}

func (r *repo) put(path string, file any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.files[path] = file
}

func (r *repo) remove(path string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.files, path)
}

// asked are the paths that were asked for, and forgets them.
func (r *repo) asked() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	paths := []string{}
	for _, req := range r.requests {
		paths = append(paths, req.URL.EscapedPath())
	}
	r.requests = nil
	return paths
}

// taken are the requests, and forgets them.
func (r *repo) taken() []*http.Request {
	r.mu.Lock()
	defer r.mu.Unlock()
	list := r.requests
	r.requests = nil
	return list
}

// at is the repository's address under a name of its own.
func (r *repo) at(host string) string {
	u, err := url.Parse(r.URL)
	if err != nil {
		r.t.Fatal(err)
	}
	return u.Scheme + "://" + host + ":" + u.Port()
}

func (r *repo) host(name string) string {
	u, _ := url.Parse(r.URL)
	return name + ":" + u.Port()
}

func (r *repo) inside(path string) api.RepositorySettings {
	return api.RepositorySettings{URL: r.at("repo.test") + path, AllowPrivate: true}
}

// eventually waits for something that happens by itself.
func eventually(t *testing.T, what string, is func() bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if is() {
			return
		}
	}
	t.Fatalf("it did not come to this: %s", what)
}

// filesUnder are the names of all files below a directory.
func filesUnder(t *testing.T, dir string) []string {
	t.Helper()
	var names []string
	err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			name, _ := filepath.Rel(dir, path)
			names = append(names, filepath.ToSlash(name))
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return names
}
