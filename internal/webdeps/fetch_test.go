package webdeps

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	api "github.com/yosukeno/pogo/webdeps"
)

// slow serves a file in two halves, the second one when it is told to.
type slow struct {
	content string
	started chan struct{}
	finish  chan struct{}
	gone    chan struct{} // closed when nobody wants it any more
	asked   atomic.Int32
	length  bool
}

func newSlow(content string, length bool) *slow {
	return &slow{content: content, started: make(chan struct{}, 100), finish: make(chan struct{}), gone: make(chan struct{}), length: length}
}

func (s *slow) serve(w http.ResponseWriter, r *http.Request) {
	s.asked.Add(1)
	w.Header().Set("Content-Type", "application/octet-stream")
	if s.length {
		w.Header().Set("Content-Length", strconv.Itoa(len(s.content)))
	}
	half := len(s.content) / 2
	_, _ = io.WriteString(w, s.content[:half])
	_ = http.NewResponseController(w).Flush()
	s.started <- struct{}{}
	select {
	case <-s.finish:
		_, _ = io.WriteString(w, s.content[half:])
	case <-r.Context().Done():
		close(s.gone)
	}
}

const slowPath = "/maven/org/x/a/1.0/a-1.0.jar"

func slowRig(t *testing.T, content string, length bool, change ...func(*Options)) (*rig, *slow) {
	g := newRig(t, change...)
	s := newSlow(content, length)
	r := newRepo(t, map[string]any{"/org/x/a/1.0/a-1.0.jar": s.serve})
	g.set(api.Maven, r.inside(""))
	return g, s
}

// begin asks for a file and reads the first part of it.
func (g *rig) begin(ctx context.Context, path string, first int) (*http.Response, string) {
	g.t.Helper()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, g.builds.URL+path, nil)
	if err != nil {
		g.t.Fatal(err)
	}
	res, err := plainClient.Do(req)
	if err != nil {
		g.t.Fatal(err)
	}
	head := make([]byte, first)
	if _, err := io.ReadFull(res.Body, head); err != nil {
		g.t.Fatal(err)
	}
	return res, string(head)
}

// A tool that waits for the first byte of a large file gives up after a while,
// so that files are passed on as they come.
func TestFilesArePassedOnAsTheyCome(t *testing.T) {
	for _, length := range []bool{true, false} {
		t.Run(fmt.Sprintf("length=%v", length), func(t *testing.T) {
			content := strings.Repeat("0123456789", 30000)
			g, s := slowRig(t, content, length)
			res, head := g.begin(context.Background(), slowPath, len(content)/2-1) // all but the last byte of what has come
			if head != content[:len(head)] {
				t.Fatal("the beginning is not that of the file")
			}
			if length && res.ContentLength != int64(len(content)) {
				t.Errorf("its length is %d", res.ContentLength)
			}
			// Others who ask meanwhile get the same one.
			var wait sync.WaitGroup
			for range 20 {
				wait.Go(func() {
					a, err := g.do(http.MethodGet, slowPath, nil)
					if err != nil || a.body != content {
						t.Errorf("somebody else: %v, %d bytes", err, len(a.body))
					}
				})
			}
			eventually(t, "they all wait", func() bool { return g.users(slowPath) == 21 })
			close(s.finish)
			rest, err := io.ReadAll(res.Body)
			res.Body.Close()
			if err != nil || head+string(rest) != content {
				t.Errorf("the rest: %v, %d bytes", err, len(rest))
			}
			wait.Wait()
			g.want(slowPath, content)
			if n := s.asked.Load(); n != 1 {
				t.Errorf("the repository was asked %d times", n)
			}
		})
	}
}

// users is how many wait for something.
func (g *rig) users(path string) int {
	g.p.mu.Lock()
	defer g.p.mu.Unlock()
	f := g.p.fetches[strings.TrimPrefix(path, "/")]
	if f == nil {
		return 0
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.users
}

func TestDocumentsAreFetchedOnceForAllWhoAsk(t *testing.T) {
	g := newRig(t)
	var asked atomic.Int32
	finish := make(chan struct{})
	r := newRepo(t, map[string]any{"/example.com/a/@v/list": func(w http.ResponseWriter, _ *http.Request) {
		asked.Add(1)
		<-finish
		fmt.Fprintln(w, "v1.0.0")
	}})
	g.set(api.Go, r.inside(""))
	var wait sync.WaitGroup
	for range 30 {
		wait.Go(func() {
			a, err := g.do(http.MethodGet, "/go/example.com/a/@v/list", nil)
			if err != nil || a.body != "v1.0.0\n" {
				t.Errorf("%v %d %q", err, a.status, a.body)
			}
		})
	}
	eventually(t, "they all wait", func() bool { return g.users("go/example.com/a/@v/list") == 30 })
	close(finish)
	wait.Wait()
	if n := asked.Load(); n != 1 {
		t.Errorf("the repository was asked %d times", n)
	}
}

// Nobody gets all of a file that is not whole, whether its length is known or
// not.
func TestFilesThatBreakOffAreNotGivenOut(t *testing.T) {
	for _, length := range []bool{true, false} {
		g := newRig(t)
		r := newRepo(t, map[string]any{"/org/x/a/1.0/a-1.0.jar": func(w http.ResponseWriter, _ *http.Request) {
			conn, out, err := http.NewResponseController(w).Hijack()
			if err != nil {
				t.Error(err)
				return
			}
			defer conn.Close()
			if length {
				fmt.Fprint(out, "HTTP/1.1 200 OK\r\nContent-Length: 10\r\n\r\n01234")
			} else {
				fmt.Fprint(out, "HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n5\r\n01234\r\n")
			}
			_ = out.Flush()
		}})
		g.set(api.Maven, r.inside(""))
		g.withhold(slowPath, "0123456789")
		g.lastProblem(api.ProblemUnreachable)
		eventually(t, "nothing is left of it", func() bool { return len(filesUnder(t, g.opts.StateDir+"/cache")) == 0 })
		r.put("/org/x/a/1.0/a-1.0.jar", "whole")
		g.want(slowPath, "whole")
	}
}

func TestAFetchEndsWhenNobodyWaitsForIt(t *testing.T) {
	content := strings.Repeat("x", 100000)
	g, s := slowRig(t, content, true, func(o *Options) { o.limits.stall = time.Minute })
	ctx, cancel := context.WithCancel(context.Background())
	g.begin(ctx, slowPath, 10)
	cancel()
	// It goes on for a while: whoever has gone may come back.
	other, head := g.begin(context.Background(), slowPath, 10)
	time.Sleep(2 * g.p.limits.abandon)
	if n := s.asked.Load(); n != 1 {
		t.Errorf("the repository was asked %d times", n)
	}
	select {
	case <-s.gone:
		t.Fatal("it ended although somebody waited for it")
	default:
	}
	_ = head
	other.Body.Close()
	select {
	case <-s.gone:
	case <-time.After(10 * time.Second):
		t.Fatal("it goes on although nobody waits for it")
	}
	eventually(t, "nothing is left of it", func() bool { return len(filesUnder(t, g.opts.StateDir+"/cache")) == 0 })
}

func TestAFetchThatIsEndingIsNotJoined(t *testing.T) {
	g := newRig(t)
	end := make(chan struct{})
	t.Cleanup(func() { close(end) })
	bring := func(context.Context, *fetch) (entry, *failure) {
		<-end
		return entry{}, goneAway()
	}
	first, leave := g.p.join("maven/a", time.Minute, bring)
	leave()
	eventually(t, "it is given up", func() bool {
		g.p.mu.Lock()
		defer g.p.mu.Unlock()
		return g.p.fetches["maven/a"] == nil
	})
	second, leave := g.p.join("maven/a", time.Minute, bring)
	if second == first {
		t.Error("it was joined")
	}
	leave()
}

// A build can leave as many fetches as it likes.
func TestFewFetchesGoOnThatNobodyWaitsFor(t *testing.T) {
	g := newRig(t, func(o *Options) { o.limits.abandon = time.Minute })
	join := func(key any) func() {
		_, leave := g.p.join(fmt.Sprint("maven/", key), time.Minute, func(ctx context.Context, _ *fetch) (entry, *failure) {
			<-ctx.Done()
			return entry{}, goneAway()
		})
		return leave
	}
	count := func() int {
		g.p.mu.Lock()
		defer g.p.mu.Unlock()
		return len(g.p.fetches)
	}
	for i := range maxLeft + 10 {
		join(i)()
	}
	eventually(t, "those that are too many end", func() bool { return count() == maxLeft && g.p.left.Load() == maxLeft })
	// One that is waited for again leaves room for another one.
	leave := join(0)
	join("other")()
	time.Sleep(50 * time.Millisecond)
	if n := count(); n != maxLeft+1 {
		t.Errorf("there are %d", n)
	}
	leave()
	eventually(t, "that is too many again", func() bool { return count() == maxLeft })
}

func TestTheRepositoryIsAskedAgainOnceIfThatMayHelp(t *testing.T) {
	for _, status := range []int{500, 502, 503, 504} {
		g := newRig(t)
		var asked atomic.Int32
		r := newRepo(t, map[string]any{"/org/x/a/1.0/a-1.0.jar": func(w http.ResponseWriter, _ *http.Request) {
			if asked.Add(1) == 1 {
				w.WriteHeader(status)
				return
			}
			fmt.Fprint(w, "jar")
		}})
		g.set(api.Maven, r.inside(""))
		g.want(slowPath, "jar")
	}
	for status, want := range map[int]struct {
		status, asked int
		code          string
	}{
		500: {502, 2, api.ProblemError}, 403: {424, 1, api.ProblemUnauthorized}, 401: {424, 1, api.ProblemUnauthorized}, 407: {424, 1, api.ProblemUnauthorized}, 400: {424, 1, api.ProblemError},
		451: {424, 1, api.ProblemError}, 429: {429, 1, api.ProblemBusy}, 404: {404, 1, ""}, 410: {404, 1, ""}, 206: {502, 1, api.ProblemBadAnswer}, 304: {502, 1, api.ProblemBadAnswer}, 204: {502, 1, api.ProblemBadAnswer},
	} {
		g := newRig(t)
		r := newRepo(t, map[string]any{"/org/x/a/1.0/a-1.0.jar": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Retry-After", "7")
			w.WriteHeader(status)
		}})
		g.set(api.Maven, r.inside(""))
		a := g.get(slowPath)
		if n := len(r.asked()); a.status != want.status || n != want.asked {
			t.Errorf("%d: answered %d, asked %d times", status, a.status, n)
		}
		if (a.header.Get("Retry-After") == "7") != (status == 429) {
			t.Errorf("%d: %v", status, a.header)
		}
		if want.code != "" {
			g.lastProblem(want.code)
		} else if list := g.problemList(); len(list) != 0 {
			t.Errorf("%d: %+v", status, list)
		}
	}
}

func TestLimitsOfWhatARepositorySends(t *testing.T) {
	change := func(o *Options) {
		o.MaxFile = 1000
		o.limits.pageSize = 500
		o.limits.stall = time.Second
		o.limits.answer = time.Second
		o.limits.patience = time.Second
	}
	g := newRig(t, change)
	hang := make(chan struct{})
	t.Cleanup(func() { close(hang) })
	long := func(announce bool, n int) func(http.ResponseWriter, *http.Request) {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/octet-stream")
			if announce {
				w.Header().Set("Content-Length", strconv.Itoa(n))
			} else {
				_ = http.NewResponseController(w).Flush()
			}
			_, _ = w.Write(bytes.Repeat([]byte("x"), n))
		}
	}
	stall := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = io.WriteString(w, "some")
		_ = http.NewResponseController(w).Flush()
		select {
		case <-hang:
		case <-r.Context().Done():
		}
	}
	silent := func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-hang:
		case <-r.Context().Done():
		}
	}
	r := newRepo(t, map[string]any{
		"/org/x/a/1.0/a-1.0.jar": long(true, 1001), "/org/x/b/1.0/b-1.0.jar": long(false, 1001), "/org/x/c/1.0/c-1.0.jar": long(true, 1000), "/org/x/d/1.0/d-1.0.jar": stall, "/org/x/e/1.0/e-1.0.jar": silent,
		"/org/x/a/maven-metadata.xml": long(true, 501), "/org/x/b/maven-metadata.xml": long(false, 501), "/org/x/d/maven-metadata.xml": stall, "/org/x/e/maven-metadata.xml": silent,
	})
	g.set(api.Maven, r.inside(""))
	g.refuse("/maven/org/x/a/1.0/a-1.0.jar", http.StatusFailedDependency, "larger than")
	g.withhold("/maven/org/x/b/1.0/b-1.0.jar", strings.Repeat("x", 1001))
	g.lastProblem(api.ProblemTooLarge)
	if a := g.get("/maven/org/x/c/1.0/c-1.0.jar"); a.status != http.StatusOK || len(a.body) != 1000 {
		t.Errorf("a file that just fits: %d, %d bytes", a.status, len(a.body))
	}
	g.withhold("/maven/org/x/d/1.0/d-1.0.jar", "some")
	g.lastProblem(api.ProblemTimeout)
	g.refuse("/maven/org/x/e/1.0/e-1.0.jar", http.StatusGatewayTimeout, "did not answer in time")
	g.refuse("/maven/org/x/a/maven-metadata.xml", http.StatusFailedDependency, "larger than")
	g.refuse("/maven/org/x/b/maven-metadata.xml", http.StatusFailedDependency, "larger than")
	g.refuse("/maven/org/x/d/maven-metadata.xml", http.StatusGatewayTimeout, "did not answer in time")
	g.refuse("/maven/org/x/e/maven-metadata.xml", http.StatusGatewayTimeout, "did not answer in time")
}

// What would take most of the cache with it is not kept.
func TestAFileIsNotMostOfTheCache(t *testing.T) {
	g := newRig(t, func(o *Options) { o.CacheBytes = 2000 })
	r := newRepo(t, map[string]any{"/org/x/a/1.0/a-1.0.jar": strings.Repeat("x", 1001), "/org/x/b/1.0/b-1.0.jar": strings.Repeat("x", 1000)})
	g.set(api.Maven, r.inside(""))
	g.refuse(slowPath, http.StatusFailedDependency, "larger than")
	g.want("/maven/org/x/b/1.0/b-1.0.jar", strings.Repeat("x", 1000))
}

// All that one file may take, however steadily it comes.
func TestAFileThatTakesTooLongIsGivenUp(t *testing.T) {
	g := newRig(t, func(o *Options) { o.limits.file = time.Second })
	r := newRepo(t, map[string]any{"/org/x/a/1.0/a-1.0.jar": func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		for r.Context().Err() == nil {
			_, _ = io.WriteString(w, "x")
			_ = http.NewResponseController(w).Flush()
			time.Sleep(10 * time.Millisecond)
		}
	}})
	g.set(api.Maven, r.inside(""))
	started := time.Now()
	g.withhold(slowPath, strings.Repeat("x", 1000))
	if took := time.Since(started); took > 15*time.Second {
		t.Errorf("it took %v", took)
	}
	g.lastProblem(api.ProblemTimeout)
}

func TestNoMoreRequestsThanThereAreTurns(t *testing.T) {
	g := newRig(t)
	g.p.builds.each = 2
	finish := make(chan struct{})
	var now, most atomic.Int32
	r := newRepo(t, map[string]any{})
	for i := range 6 {
		r.put(fmt.Sprintf("/org/x/a/%d/a-%d.jar", i, i), func(w http.ResponseWriter, _ *http.Request) {
			most.Store(max(most.Load(), now.Add(1)))
			<-finish
			now.Add(-1)
			w.Header().Set("Content-Type", "application/octet-stream")
			fmt.Fprint(w, i)
		})
	}
	g.set(api.Maven, r.inside(""))
	var wait sync.WaitGroup
	for i := range 6 {
		wait.Go(func() {
			a, err := g.do(http.MethodGet, fmt.Sprintf("/maven/org/x/a/%d/a-%d.jar", i, i), nil)
			if err != nil || a.body != fmt.Sprint(i) {
				t.Errorf("%d: %v %q", i, err, a.body)
			}
		})
	}
	eventually(t, "two are under way", func() bool { return now.Load() == 2 })
	time.Sleep(100 * time.Millisecond)
	if n := most.Load(); n != 2 {
		t.Errorf("%d at a time", n)
	}
	// One that does not wait for its turn.
	if a, err := (&http.Client{Timeout: 50 * time.Millisecond}).Get(g.builds.URL + slowPath); err == nil {
		a.Body.Close()
		t.Errorf("it got %d", a.StatusCode)
	}
	close(finish)
	wait.Wait()
	eventually(t, "no client is kept", func() bool {
		g.p.builds.mu.Lock()
		defer g.p.builds.mu.Unlock()
		return len(g.p.builds.clients) == 0
	})
}

func TestBudgetGivesInOrder(t *testing.T) {
	b := newBudget(10)
	if _, err := b.take(context.Background(), 11); err != errTooLarge {
		t.Error("more than there is:", err)
	}
	first, err := b.take(context.Background(), 6)
	if err != nil {
		t.Fatal(err)
	}
	order := make(chan int, 2)
	ctx, cancel := context.WithCancel(context.Background())
	gaveUp := make(chan error)
	go func() { _, err := b.take(ctx, 10); gaveUp <- err }()
	eventually(t, "one waits", func() bool { b.mu.Lock(); defer b.mu.Unlock(); return len(b.waiting) == 1 })
	go func() {
		give, err := b.take(context.Background(), 4) // would fit, but is not the first
		if err != nil {
			t.Error(err)
		}
		order <- 4
		give()
	}()
	eventually(t, "two wait", func() bool { b.mu.Lock(); defer b.mu.Unlock(); return len(b.waiting) == 2 })
	select {
	case <-order:
		t.Error("the second one came first")
	case <-time.After(50 * time.Millisecond):
	}
	cancel()
	if err := <-gaveUp; err == nil {
		t.Error("it got what it had given up")
	}
	<-order
	first()
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.free != 10 || len(b.waiting) != 0 {
		t.Errorf("%d are free, %d wait", b.free, len(b.waiting))
	}
}

func TestBudgetUnderLoad(t *testing.T) {
	b := newBudget(100)
	var used, most atomic.Int64
	var wait sync.WaitGroup
	for i := range 50 {
		wait.Go(func() {
			for j := range 50 {
				size := int64((i*7+j*13)%60 + 1)
				ctx, cancel := context.WithTimeout(context.Background(), time.Duration(j%5)*time.Millisecond+time.Microsecond)
				give, err := b.take(ctx, size)
				cancel()
				if err != nil {
					continue
				}
				most.Store(max(most.Load(), used.Add(size)))
				used.Add(-size)
				give()
			}
		})
	}
	wait.Wait()
	if most.Load() > 100 || b.free != 100 || len(b.waiting) != 0 {
		t.Errorf("at most %d, %d are free, %d wait", most.Load(), b.free, len(b.waiting))
	}
}

// What a repository sends is read by programs of this package. A mistake in one
// of them shall not end the proxy.
func TestAMistakeDoesNotEndTheProxy(t *testing.T) {
	var broken atomic.Bool
	g := newRig(t, func(o *Options) {
		now := o.now
		o.now = func() time.Time {
			if broken.Load() {
				panic("a mistake")
			}
			return now()
		}
	})
	f, leave := g.p.join("maven/x", time.Minute, func(context.Context, *fetch) (entry, *failure) { panic("one in fetching") })
	defer leave()
	if _, fail := f.wait(context.Background()); fail == nil || fail.status != http.StatusInternalServerError {
		t.Errorf("%+v", fail)
	}
	r := newRepo(t, map[string]any{"/a": jsonType(`{"versions":{}}`)})
	g.set(api.NPM, r.inside(""))
	g.want("/npm/a", `{"versions":{}}`)
	broken.Store(true)
	if a, err := g.do(http.MethodGet, "/npm/a", nil); err == nil {
		t.Errorf("%+v", a)
	}
	broken.Store(false)
	g.want("/npm/a", `{"versions":{}}`)
	for _, text := range []string{"a fetch failed: one in fetching", "a request failed: a mistake"} {
		if !strings.Contains(g.log.String(), text) {
			t.Errorf("the log does not say %q", text)
		}
	}
	// Nor fill the log.
	broken.Store(true)
	for range 2 * logBurst {
		if a, err := g.do(http.MethodGet, "/npm/a", nil); err == nil {
			t.Errorf("%+v", a)
		}
		g.p.diskFailure(errors.New("the disk"))
	}
	broken.Store(false)
	if n := strings.Count(g.log.String(), "a mistake") + strings.Count(g.log.String(), "the disk"); n > logBurst+10 {
		t.Errorf("%d lines in the log", n)
	}
}

// A fetch that has ended leaves nothing behind, and after the proxy's end none
// begins.
func TestFetchesEndWithTheProxy(t *testing.T) {
	content := strings.Repeat("x", 100000)
	g, s := slowRig(t, content, true)
	g.begin(context.Background(), slowPath, 10)
	closed := make(chan struct{})
	p := g.p
	go func() { p.Close(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(10 * time.Second):
		t.Fatal("the proxy does not end while something comes")
	}
	select {
	case <-s.gone:
	case <-time.After(10 * time.Second):
		t.Error("the repository still sends")
	}
	f, leave := p.join("maven/x", time.Minute, func(context.Context, *fetch) (entry, *failure) {
		t.Error("a fetch begins after the end")
		return entry{}, nil
	})
	defer leave()
	if _, fail := f.wait(context.Background()); fail == nil {
		t.Error("it has something")
	}
	g.builds.CloseClientConnections()
	g.builds.Close()
	g.admin.Close()
	g.p = nil
}

// Whoever comes when a file has broken off, but not all who wait for it have
// noticed, is told why instead of being given the beginning of it.
func TestAFetchThatHasFailedIsNotPassedOn(t *testing.T) {
	g, s := slowRig(t, strings.Repeat("x", 100000), true)
	res, _ := g.begin(context.Background(), slowPath, 10)
	defer res.Body.Close()
	g.p.mu.Lock()
	f := g.p.fetches["maven/org/x/a/1.0/a-1.0.jar"]
	g.p.mu.Unlock()
	// Once nothing more comes, the one who reads it does not see it fail.
	eventually(t, "the first half is there", func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		return f.readable == 100000/2-1
	})
	f.mu.Lock()
	f.fail, f.over = &failure{status: http.StatusBadGateway, code: api.ProblemUnreachable, text: "it broke off"}, true
	f.mu.Unlock()
	g.refuse(slowPath, http.StatusBadGateway, "it broke off")
	f.mu.Lock()
	f.fail, f.over = nil, false
	f.mu.Unlock()
	close(s.finish)
}

func TestHeadSendsNoBody(t *testing.T) {
	g := newRig(t)
	r := newRepo(t, map[string]any{"/org/x/a/1.0/a-1.0.jar": "jar", "/org/x/a/maven-metadata.xml": metadataXML})
	g.set(api.Maven, r.inside(""))
	for range 2 {
		for path, size := range map[string]string{slowPath: "3", "/maven/org/x/a/maven-metadata.xml": strconv.Itoa(len(metadataXML))} {
			a, err := g.do(http.MethodHead, path, nil)
			if err != nil || a.status != http.StatusOK || a.header.Get("Content-Length") != size || a.body != "" {
				t.Errorf("%s: %v %+v", path, err, a)
			}
		}
		g.want(slowPath, "jar")
	}
	for _, path := range []string{"/pypi/simple/a/", "/npm/a", "/maven/..", slowPath} {
		if answer := g.raw("HEAD " + path + " HTTP/1.1\r\nHost: x\r\n\r\n"); !strings.HasSuffix(answer, "\r\n\r\n") || strings.HasPrefix(answer, "HTTP/1.1 200") != (path == slowPath) {
			t.Errorf("%s: %q", path, answer)
		}
	}
}

// An answer that nobody reads takes no memory from others, and ends: at once if
// whoever asked has gone, otherwise at some time.
func TestAnAnswerThatIsNotRead(t *testing.T) {
	long := strings.Repeat("x", 24<<20)
	for _, c := range []struct {
		kind       api.Kind
		path, at   string
		repository func(http.ResponseWriter, *http.Request)
	}{
		{api.NPM, "/npm/a", "/a", jsonType(`{"versions":{},"readme":"` + long + `"}`)},
		{api.PyPI, "/pypi/simple/a/", "/a/", typed(simpleJSON, `{"meta":{"api-version":"1.0"},"files":[{"url":"https://files.test/a.whl","requires-python":"`+long+`"}]}`)},
		{api.Maven, "/maven/a/maven-metadata.xml", "/a/maven-metadata.xml", typed("text/xml", "<metadata><!--"+long+"--></metadata>")},
		{api.Maven, "/maven/a/a/1/a-1.jar", "/a/a/1/a-1.jar", typed("application/java-archive", long)},
		{api.Maven, "/maven/a/a/2/a-2.jar", "/a/a/2/a-2.jar", nil}, // which is still coming
	} {
		for _, gone := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, gone=%v", c.path, gone), func(t *testing.T) {
				t.Parallel()
				g := newRig(t, func(o *Options) {
					o.limits.stall = time.Minute
					if !gone {
						o.limits.write, o.limits.slowest = 3*time.Second, 1<<40
					}
				})
				serve := c.repository
				if serve == nil {
					serve = newSlow(long+long, true).serve
				}
				r := newRepo(t, map[string]any{c.at: serve})
				g.set(c.kind, r.inside(""))
				if c.repository != nil {
					g.get(c.path)
					eventually(t, "it is kept", func() bool { return g.state().Cache.Entries == 1 })
				}
				conn, err := net.Dial("tcp", g.builds.Listener.Addr().String())
				must(t, err)
				defer conn.Close()
				fmt.Fprintf(conn, "GET %s HTTP/1.1\r\nHost: x\r\n\r\n", c.path)
				if first, err := bufio.NewReaderSize(conn, 16).ReadString('\n'); err != nil || !strings.Contains(first, "200") {
					t.Fatal(first, err)
				}
				clients := func() int {
					g.p.builds.mu.Lock()
					defer g.p.builds.mu.Unlock()
					return len(g.p.builds.clients)
				}
				g.p.memory.mu.Lock()
				taken := g.p.memory.size - g.p.memory.free
				g.p.memory.mu.Unlock()
				if taken != 0 || clients() != 1 {
					t.Errorf("%d bytes of memory are taken, by %d clients", taken, clients())
				}
				if gone {
					time.Sleep(50 * time.Millisecond) // it has filled the connection
					must(t, conn.(*net.TCPConn).CloseWrite())
				}
				eventually(t, "it ends", func() bool { return clients() == 0 })
				eventually(t, "nothing is left over", func() bool { return len(filesUnder(t, g.opts.StateDir+"/cache/new")) == 0 })
			})
		}
	}
}

// Nor does one that is read a little at a time go on for ever, unless it is so
// large that this takes as long.
func TestAFileThatIsReadTooSlowlyIsCutOff(t *testing.T) {
	content := strings.Repeat("x", 32<<20)
	slowly := func(t *testing.T, address string) (size int) {
		res, err := plainClient.Get(address)
		must(t, err)
		defer res.Body.Close()
		for {
			n, err := io.CopyN(io.Discard, res.Body, 64<<10)
			if size += int(n); err != nil {
				return size
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	for slowest, whole := range map[int64]bool{1 << 40: false, 1 << 20: true} {
		rig := func(t *testing.T) *rig {
			t.Parallel()
			return newRig(t, func(o *Options) { o.limits.write, o.limits.slowest = 500*time.Millisecond, slowest })
		}
		check := func(t *testing.T, size int) {
			if whole && size != len(content) || !whole && size > len(content)/2 {
				t.Errorf("it got %d bytes", size)
			}
		}
		t.Run(fmt.Sprintf("in the cache, whole=%v", whole), func(t *testing.T) {
			g := rig(t)
			p, err := g.p.cache.create()
			must(t, err)
			_, err = io.WriteString(p, content)
			must(t, err)
			_, err = g.p.cache.keep(p, entry{Key: "maven/org/x/a/1.0/a-1.0.jar", Fixed: true, Fetched: g.clock.now()})
			must(t, err)
			p.drop()
			check(t, slowly(t, g.builds.URL+slowPath))
		})
		t.Run(fmt.Sprintf("just come, whole=%v", whole), func(t *testing.T) {
			g := rig(t)
			f := &fetch{p: g.p, wake: make(chan struct{}), readable: int64(len(content)), complete: true}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if f.stream(w, r, strings.NewReader(content), -1, "text/plain") != nil {
					panic(http.ErrAbortHandler)
				}
			}))
			t.Cleanup(server.Close)
			check(t, slowly(t, server.URL))
		})
	}
}

// Answers do not need the disk.
func TestALargeAnswerOnAFullDisk(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root writes everywhere")
	}
	g := newRig(t)
	doc := `{"versions":{},"readme":"` + strings.Repeat("x", 4*atOnce) + `"}`
	r := newRepo(t, map[string]any{"/a": jsonType(doc)})
	g.set(api.NPM, r.inside(""))
	g.want("/npm/a", doc)
	must(t, os.Chmod(g.opts.StateDir+"/cache/new", 0o500))
	g.want("/npm/a", doc)
	must(t, os.Chmod(g.opts.StateDir+"/cache/new", 0o700))
}

// The time that a reader has for one answer is not that of the next one on the
// same connection.
func TestDeadlinesAreOfOneAnswer(t *testing.T) {
	g := newRig(t, func(o *Options) { o.limits.write = 200 * time.Millisecond })
	r := newRepo(t, map[string]any{"/org/x/a/1.0/a-1.0.jar": "jar"})
	g.set(api.Maven, r.inside(""))
	g.want(slowPath, "jar")
	conn, err := net.Dial("tcp", g.builds.Listener.Addr().String())
	must(t, err)
	defer conn.Close()
	in := bufio.NewReader(conn)
	for _, path := range []string{slowPath, slowPath, "/", slowPath, "/nothing", slowPath, "/maven/..", slowPath} {
		fmt.Fprintf(conn, "GET %s HTTP/1.1\r\nHost: x\r\n\r\n", path)
		res, err := http.ReadResponse(in, nil)
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		_, _ = io.Copy(io.Discard, res.Body)
		time.Sleep(300 * time.Millisecond)
	}
}

// After an answer that is written by hand, the connection is not used again;
// after one that is not, it is.
func TestConnectionsAreKept(t *testing.T) {
	g := newRig(t)
	r := newRepo(t, map[string]any{"/org/x/a/1.0/a-1.0.jar": "jar"})
	g.set(api.Maven, r.inside(""))
	conn, err := net.Dial("tcp", g.builds.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	in := bufio.NewReader(conn)
	for _, want := range []int{200, 404, 200} {
		path := slowPath
		if want == 404 {
			path = "/maven/org/x/b/1.0/b-1.0.jar"
		}
		fmt.Fprintf(conn, "GET %s HTTP/1.1\r\nHost: x\r\n\r\n", path)
		res, err := http.ReadResponse(in, nil)
		if err != nil || res.StatusCode != want {
			t.Fatalf("%v %v", res, err)
		}
		_, _ = io.Copy(io.Discard, res.Body)
	}
	fmt.Fprintf(conn, "GET /go/example.com/@v/list HTTP/1.1\r\nHost: x\r\n\r\n")
	res, err := http.ReadResponse(in, nil)
	if err != nil || res.Status != "424 no Go repository is configured, and this is not in the cache" || !res.Close {
		t.Fatalf("%+v %v", res, err)
	}
	_, _ = io.Copy(io.Discard, res.Body)
	if _, err := in.ReadByte(); err != io.EOF {
		t.Errorf("the connection goes on: %v", err)
	}
}
