package webdeps

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	api "github.com/yosukeno/pogo/webdeps"
)

// cacheRig is a cache by itself.
type cacheRig struct {
	*cache
	t     *testing.T
	clock *clock
	stop  context.CancelFunc
	log   *syncBuffer
}

func newCacheRig(t *testing.T, dir string, limit int64) *cacheRig {
	t.Helper()
	g := &cacheRig{t: t, clock: newClock(), log: &syncBuffer{}}
	g.openAt(dir, limit)
	t.Cleanup(func() { g.stop(); g.close() })
	return g
}

func (g *cacheRig) openAt(dir string, limit int64) {
	g.t.Helper()
	ctx, stop := context.WithCancel(context.Background())
	c, err := newCache(ctx, dir, limit, 0, false, g.clock.now, g.log.Printf)
	if err != nil {
		g.t.Fatal(err)
	}
	g.cache, g.stop = c, stop
	select {
	case <-c.counted:
	case <-time.After(10 * time.Second):
		g.t.Fatal("it was not counted")
	}
}

func (g *cacheRig) reopen() {
	g.t.Helper()
	g.stop()
	g.close()
	g.openAt(g.dir, g.limit)
}

func (g *cacheRig) add(key, content string, fixed bool) entry {
	g.t.Helper()
	p, err := g.create()
	if err != nil {
		g.t.Fatal(err)
	}
	defer p.drop()
	if _, err := io.WriteString(p, content); err != nil {
		g.t.Fatal(err)
	}
	e, err := g.keep(p, entry{Key: key, Fixed: fixed, Fetched: g.clock.now()})
	if err != nil {
		g.t.Fatal(err)
	}
	return e
}

func (g *cacheRig) read(key string) (string, bool) {
	g.t.Helper()
	f, _, ok := g.open(key)
	if !ok {
		return "", false
	}
	defer f.Close()
	data, err := io.ReadAll(f)
	if err != nil {
		g.t.Fatal(err)
	}
	return string(data), true
}

func (g *cacheRig) want(key, content string) {
	g.t.Helper()
	if got, ok := g.read(key); !ok || got != content {
		g.t.Errorf("%s: %q %v, want %q", key, got, ok, content)
	}
}

func (g *cacheRig) wantNone(key string) {
	g.t.Helper()
	if got, ok := g.read(key); ok {
		g.t.Errorf("%s: %q", key, got)
	}
}

func (g *cacheRig) wantSize(entries int, bytes int64) {
	g.t.Helper()
	if u := g.usage(); u.Entries != entries || u.Bytes != bytes {
		g.t.Errorf("%d entries, %d bytes, want %d and %d", u.Entries, u.Bytes, entries, bytes)
	}
	// What is counted is what is there.
	var blobs int64
	for _, name := range filesUnder(g.t, filepath.Join(g.dir, "blobs")) {
		info, err := os.Stat(filepath.Join(g.dir, "blobs", name))
		if err != nil {
			g.t.Fatal(err)
		}
		blobs += info.Size()
	}
	if n := len(filesUnder(g.t, filepath.Join(g.dir, "entries"))); n != entries || blobs != bytes {
		g.t.Errorf("on the disk: %d entries, %d bytes, want %d and %d", n, blobs, entries, bytes)
	}
	if left := filesUnder(g.t, filepath.Join(g.dir, "new")); len(left) != 0 {
		g.t.Errorf("left over: %v", left)
	}
}

func TestCacheKeepsContentOnce(t *testing.T) {
	g := newCacheRig(t, t.TempDir(), 1<<20)
	g.add("maven/a", "same", true)
	g.add("maven/b", "same", true)
	g.add("npm/a", "other", true)
	g.wantSize(3, 9)
	g.want("maven/a", "same")
	g.want("maven/b", "same")
	g.want("npm/a", "other")
	g.wantNone("npm/b")
	u := g.usage()
	if u.LimitBytes != 1<<20 || u.Counting || len(u.Kinds) != 4 || u.Kinds[0] != (api.KindUsage{Kind: api.Maven, Bytes: 8, Entries: 2}) || u.Kinds[3] != (api.KindUsage{Kind: api.NPM, Bytes: 5, Entries: 1}) {
		t.Errorf("%+v", u)
	}
	// Another content under the same name, and the first one again.
	g.add("maven/a", "newer", false)
	g.wantSize(3, 14)
	g.add("maven/b", "newer", false)
	g.wantSize(3, 10)
	g.add("maven/b", "newer", false)
	g.wantSize(3, 10)
	g.reopen()
	g.wantSize(3, 10)
	g.want("maven/a", "newer")
	if info, err := os.Stat(filepath.Join(g.dir, "blobs")); err != nil || info.Mode().Perm() != 0o700 {
		t.Errorf("%v %v", info.Mode(), err)
	}
	for _, name := range filesUnder(t, g.dir) {
		if info, err := os.Stat(filepath.Join(g.dir, name)); err != nil || info.Mode().Perm() != 0o600 {
			t.Errorf("%s: %v %v", name, info.Mode(), err)
		}
	}
	// What comes again is right, even if what there was is not any more.
	write(t, g.blobPath(sha("newer")), "nEwEr")
	g.add("maven/c", "newer", true)
	g.want("maven/a", "newer")
}

func TestCacheStaysWithinItsLimit(t *testing.T) {
	g := newCacheRig(t, t.TempDir(), 1000)
	content := func(i int) string { return fmt.Sprintf("%0100d", i) }
	for i := range 10 {
		g.add(fmt.Sprint("maven/", i), content(i), true)
		g.clock.advance(time.Hour)
	}
	g.wantSize(10, 1000)
	// The oldest ones have been used since.
	g.want("maven/0", content(0))
	g.want("maven/1", content(1))
	g.clock.advance(time.Hour)
	g.add("maven/10", content(10), true)
	eventually(t, "there is room again", func() bool { return g.usage().Bytes <= 900 })
	g.wantSize(9, 900)
	for i, there := range []bool{true, true, false, false, true, true, true, true, true, true, true} {
		if _, ok := g.read(fmt.Sprint("maven/", i)); ok != there {
			t.Errorf("%d: %v", i, ok)
		}
	}
	// When they were used is known after a restart, too.
	for _, i := range []int{5, 6, 7, 8, 9, 10, 0} {
		g.clock.advance(time.Hour)
		g.want(fmt.Sprint("maven/", i), content(i))
	}
	g.reopen()
	g.clock.advance(time.Hour)
	g.add("maven/11", content(11), true)
	g.add("maven/12", content(12), true)
	eventually(t, "there is room again", func() bool { return g.usage().Bytes <= 900 })
	g.wantNone("maven/1")
	g.wantNone("maven/4")
	g.want("maven/0", content(0))
	// A cache that is over its limit when it is opened.
	g.stop()
	g.close()
	g.openAt(g.dir, 300)
	eventually(t, "there is room again", func() bool { return g.usage().Bytes <= 300 })
}

// Content that two names have is gone when neither has it.
func TestCacheMakesRoomInBytes(t *testing.T) {
	g := newCacheRig(t, t.TempDir(), 1000)
	shared := strings.Repeat("s", 400)
	g.add("maven/a", shared, true)
	g.clock.advance(time.Hour)
	g.add("maven/b", strings.Repeat("b", 400), true)
	g.clock.advance(time.Hour)
	g.add("maven/c", shared, true)
	g.wantSize(3, 800)
	g.clock.advance(time.Hour)
	g.add("maven/d", strings.Repeat("d", 400), true)
	eventually(t, "there is room again", func() bool { return g.usage().Bytes <= 1000 })
	g.wantNone("maven/a")
	g.wantNone("maven/b")
	g.want("maven/c", shared)
	g.wantSize(2, 800)
}

// Small things take room as well.
func TestCacheHasNoMoreThanSoManyEntries(t *testing.T) {
	if g := newCacheRig(t, t.TempDir(), defaultCacheBytes); g.most < 200_000 || g.most > 250_000 {
		t.Errorf("%d", g.most)
	}
	g := newCacheRig(t, t.TempDir(), 1<<20)
	if g.most != fewEntries {
		t.Errorf("%d", g.most)
	}
	g.mu.Lock()
	g.most = 20
	g.mu.Unlock()
	for i := range 21 {
		g.add(fmt.Sprint("maven/", i), fmt.Sprint(i%10), true)
		g.clock.advance(time.Hour)
	}
	eventually(t, "there are fewer", func() bool { return g.usage().Entries <= 18 })
	g.wantSize(18, 10)
	for i := range 21 {
		if _, ok := g.read(fmt.Sprint("maven/", i)); ok != (i >= 3) {
			t.Errorf("%d: %v", i, ok)
		}
	}
}

func TestCacheIsCleaned(t *testing.T) {
	g := newCacheRig(t, t.TempDir(), 1<<20)
	fill := func() {
		g.add("maven/a", "shared", true)
		g.add("npm/a", "shared", true)
		g.add("npm/b", "npm", true)
		g.add("go/a", "go", true)
	}
	fill()
	ctx := context.Background()
	if r, err := g.clean(ctx, []api.Kind{api.NPM, api.PyPI}, 0, ""); err != nil || r != (api.CleanResult{Entries: 2, Bytes: 3}) {
		t.Errorf("%+v %v", r, err)
	}
	g.wantSize(2, 8)
	fill()
	g.clock.advance(48 * time.Hour)
	g.want("maven/a", "shared")
	if r, err := g.clean(ctx, nil, 24*time.Hour, ""); err != nil || r != (api.CleanResult{Entries: 3, Bytes: 5}) {
		t.Errorf("%+v %v", r, err)
	}
	g.wantSize(1, 6)
	if r, err := g.clean(ctx, nil, 0, ""); err != nil || r != (api.CleanResult{Entries: 1, Bytes: 6}) {
		t.Errorf("%+v %v", r, err)
	}
	g.wantSize(0, 0)
}

// Each of the states that the disk can be in after a power failure: what had
// been written before is there, and nothing that is not whole is given out.
func TestCacheAfterAPowerFailure(t *testing.T) {
	entryFile := func(g *cacheRig, key string) string { return g.entryPath(entryName(key)) }
	for name, c := range map[string]struct {
		spoil func(g *cacheRig, e entry)
		lost  bool // what it was about
	}{
		"a part that was being written":   {func(g *cacheRig, e entry) { write(g.t, filepath.Join(g.dir, "new", "part-1"), "half") }, false},
		"an entry that was being written": {func(g *cacheRig, e entry) { write(g.t, filepath.Join(g.dir, "new", "entry-1"), "{") }, false},
		"content without an entry": {func(g *cacheRig, e entry) {
			write(g.t, g.blobPath(sha("unknown")), "unknown")
			must(g.t, os.Remove(entryFile(g, "maven/b")))
		}, true},
		"an entry without content":  {func(g *cacheRig, e entry) { must(g.t, os.Remove(g.blobPath(e.Digest))) }, true},
		"content that is short":     {func(g *cacheRig, e entry) { must(g.t, os.Truncate(g.blobPath(e.Digest), 1)) }, true},
		"content that is empty":     {func(g *cacheRig, e entry) { must(g.t, os.Truncate(g.blobPath(e.Digest), 0)) }, true},
		"an entry that is empty":    {func(g *cacheRig, e entry) { must(g.t, os.Truncate(entryFile(g, "maven/b"), 0)) }, true},
		"an entry that is cut off":  {func(g *cacheRig, e entry) { must(g.t, os.Truncate(entryFile(g, "maven/b"), 20)) }, true},
		"an entry that is nonsense": {func(g *cacheRig, e entry) { write(g.t, entryFile(g, "maven/b"), strings.Repeat("\x00", 200)) }, true},
		"an entry of another name": {func(g *cacheRig, e entry) {
			write(g.t, entryFile(g, "maven/b"), `{"key":"maven/a","sha256":"`+e.Digest+`","size":5}`)
		}, true},
		"an entry that leads elsewhere": {func(g *cacheRig, e entry) {
			write(g.t, filepath.Join(g.dir, "..", "elsewhere"), "abc")
			write(g.t, entryFile(g, "maven/b"), `{"key":"maven/b","sha256":"../elsewhere","size":3}`)
		}, true},
	} {
		for _, restart := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s, restart=%v", name, restart), func(t *testing.T) {
				g := newCacheRig(t, t.TempDir(), 1<<20)
				g.add("maven/a", "one", true)
				e := g.add("maven/b", "other", true)
				if restart {
					g.stop()
					g.close()
				}
				c.spoil(g, e)
				if restart {
					g.openAt(g.dir, g.limit)
				}
				g.want("maven/a", "one")
				if c.lost {
					g.wantNone("maven/b")
				} else {
					g.want("maven/b", "other")
				}
				// And it can come again.
				g.add("maven/b", "other", true)
				g.want("maven/b", "other")
				if restart {
					g.wantSize(2, 8)
				} else {
					g.reopen()
					g.wantSize(2, 8)
				}
			})
		}
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func write(t *testing.T, file, content string) {
	t.Helper()
	must(t, os.MkdirAll(filepath.Dir(file), 0o700))
	must(t, os.WriteFile(file, []byte(content), 0o600))
}

func TestCacheIsUsedBeforeItIsCounted(t *testing.T) {
	dir := t.TempDir()
	g := newCacheRig(t, dir, 1<<20)
	for i := range 50 {
		g.add(fmt.Sprint("maven/", i), fmt.Sprint("content ", i), true)
	}
	g.stop()
	g.close()
	// One that cannot get to counting.
	c := &cache{dir: dir, limit: 1 << 20, most: fewEntries, free: freeBytes, now: g.clock.now, logf: g.log.Printf, entries: map[string]*held{}, blobs: map[string]*blob{}, ctx: context.Background(), counted: make(chan struct{}), crowded: make(chan struct{}, 1)}
	g.cache = c
	g.want("maven/7", "content 7")
	g.add("maven/8", "changed", true)
	g.add("maven/new", "new", true)
	if u := g.usage(); !u.Counting {
		t.Errorf("%+v", u)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err := g.clean(ctx, nil, 0, ""); err == nil {
		t.Error("it was cleaned before it was counted")
	}
	must(t, c.count())
	g.want("maven/7", "content 7")
	g.want("maven/8", "changed")
	var bytes int64
	for i := range 50 {
		if i != 8 {
			bytes += int64(len(fmt.Sprint("content ", i)))
		}
	}
	g.wantSize(51, bytes+int64(len("changed")+len("new")))
	// All of it goes again.
	close(c.counted)
	if r, err := g.clean(context.Background(), nil, 0, ""); err != nil || r.Entries != 51 {
		t.Errorf("%+v %v", r, err)
	}
	g.wantSize(0, 0)
}

func TestCacheUnderLoad(t *testing.T) {
	g := newCacheRig(t, t.TempDir(), 2000)
	var wait sync.WaitGroup
	for worker := range 8 {
		wait.Go(func() {
			for i := range 200 {
				key := fmt.Sprint("maven/", (worker*31+i*7)%40)
				switch i % 5 {
				case 0, 1:
					p, err := g.create()
					if err != nil {
						t.Error(err)
						return
					}
					_, _ = io.WriteString(p, strings.Repeat(key, 10))
					if _, err := g.keep(p, entry{Key: key, Fixed: true, Fetched: g.clock.now()}); err != nil {
						t.Error(err)
					}
					p.drop()
				case 4:
					_, _ = g.clean(context.Background(), []api.Kind{api.Maven}, time.Duration(i)*time.Second, "")
				default:
					if content, ok := g.read(key); ok && content != strings.Repeat(key, 10) {
						t.Errorf("%s: %q", key, content)
					}
				}
				g.clock.advance(time.Second)
			}
		})
	}
	wait.Wait()
	eventually(t, "it is within its limit", func() bool { return g.usage().Bytes <= g.limit })
	g.stop()
	g.close() // which waits until no more room is being made
	u := g.usage()
	g.wantSize(u.Entries, u.Bytes)
	g.openAt(g.dir, g.limit)
	g.wantSize(u.Entries, u.Bytes)
}

// Nothing that is asked for is part of a path on the disk.
func TestCacheNamesAreNoPaths(t *testing.T) {
	root := t.TempDir()
	g := newCacheRig(t, filepath.Join(root, "cache"), 1<<20)
	for _, key := range []string{"maven/../../../escape", "maven//etc/passwd", "maven/" + strings.Repeat("a/", 500), "maven/\x00", "maven/a\nb"} {
		g.add(key, key, true)
		g.want(key, key)
	}
	for _, name := range filesUnder(t, root) {
		if !strings.HasPrefix(name, "cache/blobs/") && !strings.HasPrefix(name, "cache/entries/maven/") {
			t.Errorf("a file at %s", name)
		}
	}
}

func TestOnlyOneProxyHasAStateDirectory(t *testing.T) {
	g := newRig(t)
	opts := g.opts
	if p, err := New(opts); err == nil {
		p.Close()
		t.Error("two proxies have it")
	} else if !strings.Contains(err.Error(), "another proxy") {
		t.Error(err)
	}
	g.reopen()
}

func TestDiskThatIsNearlyFull(t *testing.T) {
	g := newRig(t, func(o *Options) { o.limits.minFree = 1 << 60 })
	r := newRepo(t, map[string]any{"/org/x/a/1.0/a-1.0.jar": "jar", "/org/x/a/maven-metadata.xml": metadataXML})
	g.set(api.Maven, r.inside(""))
	g.counted()
	g.refuse(slowPath, http.StatusInsufficientStorage, "disk is full")
	g.lastProblem(api.ProblemDisk)
	g.refuse("/maven/org/x/a/maven-metadata.xml", http.StatusInsufficientStorage, "disk is full")
	if g.p.cache.room(-1) {
		t.Error("there is room on a disk that is full")
	}
	g.p.cache.minFree = 0
	g.want(slowPath, "jar")
	eventually(t, "it is kept", func() bool { return g.state().Cache.Entries == 1 })
	// If making room is enough, it is made; if not, nothing is lost.
	free, known := freeBytes(g.opts.StateDir)
	if !known {
		t.Skip("the disk does not say how much is free")
	}
	g.p.cache.minFree = free + 1<<40
	if g.p.cache.room(0) || g.state().Cache.Entries != 1 {
		t.Error("the cache was emptied although that is not enough")
	}
}

// What is being written is not in the cache yet, but on the disk.
func TestNoMoreIsWrittenAtATimeThanTheCacheHolds(t *testing.T) {
	g := newCacheRig(t, t.TempDir(), 1000)
	write := func(p *part, size int) error {
		_, err := p.Write(make([]byte, size))
		return err
	}
	coming := func(want int64) {
		t.Helper()
		g.mu.Lock()
		defer g.mu.Unlock()
		if g.coming != want {
			t.Errorf("%d bytes are coming, want %d", g.coming, want)
		}
	}
	one, err := g.create()
	must(t, err)
	two, err := g.create()
	must(t, err)
	must(t, write(one, 600))
	must(t, write(two, 400))
	if err := write(two, 1); !errors.Is(err, errNoRoom) {
		t.Errorf("%v", err)
	}
	coming(1001)
	two.drop()
	two.drop()
	coming(600)
	three, err := g.create()
	must(t, err)
	must(t, write(three, 300))
	must(t, write(three, 100))
	_, err = g.keep(three, entry{Key: "maven/a"})
	must(t, err)
	coming(600)
	three.drop()
	one.drop()
	coming(0)
	g.wantSize(1, 400)
}

func TestDownloadsThatFillTheDisk(t *testing.T) {
	g := newRig(t, func(o *Options) { o.CacheBytes = 2000 })
	finish := make(chan struct{})
	serve := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = io.WriteString(w, strings.Repeat("x", 899))
		_ = http.NewResponseController(w).Flush()
		select {
		case <-finish:
			_, _ = io.WriteString(w, "x")
		case <-r.Context().Done():
		}
	}
	path := func(name string) string { return "/maven/org/x/" + name + "/1.0/" + name + "-1.0.jar" }
	r := newRepo(t, map[string]any{})
	for _, name := range []string{"a", "b", "c"} {
		r.put(strings.TrimPrefix(path(name), "/maven"), serve)
	}
	g.set(api.Maven, r.inside(""))
	coming := func() int64 {
		g.p.cache.mu.Lock()
		defer g.p.cache.mu.Unlock()
		return g.p.cache.coming
	}
	var answers []*http.Response
	for _, name := range []string{"a", "b"} {
		res, _ := g.begin(context.Background(), path(name), 10)
		defer res.Body.Close()
		answers = append(answers, res)
	}
	eventually(t, "both are coming", func() bool { return coming() == 2*899 })
	g.withhold(path("c"), strings.Repeat("x", 900))
	if p := g.lastProblem(api.ProblemDisk); p.Path != path("c") || !strings.Contains(p.Message, "disk is full") {
		t.Errorf("%+v", p)
	}
	close(finish)
	for _, res := range answers {
		if n, err := io.Copy(io.Discard, res.Body); err != nil || n != 890 {
			t.Errorf("%d bytes, %v", n, err)
		}
	}
	eventually(t, "nothing is coming any more", func() bool { return coming() == 0 })
	g.want(path("c"), strings.Repeat("x", 900))
}

// The disk may become full while something large is coming.
func TestADiskThatBecomesFull(t *testing.T) {
	content := strings.Repeat("x", 4*lookEvery)
	g, s := slowRig(t, content, true, func(o *Options) { o.limits.minFree = 1000 })
	var free atomic.Int64
	free.Store(1 << 40)
	g.p.cache.free = func(string) (int64, bool) { return free.Load(), true }
	g.counted()
	res, _ := g.begin(context.Background(), slowPath, 10)
	defer res.Body.Close()
	free.Store(999)
	close(s.finish)
	if n, err := io.Copy(io.Discard, res.Body); err == nil {
		t.Errorf("it got all %d bytes", n)
	}
	g.lastProblem(api.ProblemDisk)
	free.Store(1 << 40)
	g.want(slowPath, content)
}

func TestEntriesSayNothingOfTheAccount(t *testing.T) {
	g := newRig(t)
	r := newRepo(t, map[string]any{"/org/x/a/1.0/a-1.0.jar": "jar"})
	s := r.inside("")
	s.Account = &api.Account{Type: api.AccountBasic, Username: "someone", Secret: "very-secret"}
	g.set(api.Maven, s)
	g.want(slowPath, "jar")
	eventually(t, "it is kept", func() bool { return g.state().Cache.Entries == 1 })
	for _, name := range filesUnder(t, g.opts.StateDir) {
		data, err := os.ReadFile(filepath.Join(g.opts.StateDir, name))
		must(t, err)
		if has := strings.Contains(string(data), "very-secret"); has != (name == "repositories.json") {
			t.Errorf("%s: %v", name, has)
		}
		if strings.HasPrefix(name, "cache/entries/") {
			var e entry
			must(t, json.Unmarshal(data, &e))
			if e.Origin != r.at("repo.test") || e.Key != "maven/org/x/a/1.0/a-1.0.jar" || !e.Fixed {
				t.Errorf("%+v", e)
			}
		}
	}
}

// As it is in use: what is kept has been written to the disk.
func TestCacheWaitsForTheDisk(t *testing.T) {
	ctx, stop := context.WithCancel(context.Background())
	clock := newClock()
	c, err := newCache(ctx, t.TempDir(), 1<<20, 0, true, clock.now, t.Logf)
	must(t, err)
	t.Cleanup(func() { stop(); c.close() })
	g := &cacheRig{cache: c, t: t, clock: clock}
	g.add("maven/a", "one", true)
	g.want("maven/a", "one")
	if result, err := g.imported(filledRig(t).exported()); err != nil || result.Added != 9 {
		t.Errorf("%+v %v", result, err)
	}
	g.want("maven/a", "one")
	g.want("go/example.com/a/@v/v1.0.0.zip", "zip")
}

// Documents are looked at when they come. Those of an import are not, and a
// disk may change them.
func TestDocumentsThatAreDamagedAreRemoved(t *testing.T) {
	g := newRig(t)
	g.counted()
	c := &cacheRig{cache: g.p.cache, t: t, clock: g.clock}
	add := func(key, media, content string) {
		t.Helper()
		p, err := c.create()
		must(t, err)
		_, _ = io.WriteString(p, content)
		_, err = c.keep(p, entry{Key: key, Media: media, Fetched: g.clock.now()})
		must(t, err)
		p.drop()
	}
	add("npm/full/a", npmFull, `{"versions":`)
	add("npm/short/b", npmShort, `nothing`)
	add("pypi/page/six", "", `[]`)
	c.add("npm/file/b/b-1.0.0.tgz", "tgz", true)
	for _, path := range []string{"/npm/a", "/npm/b", "/pypi/simple/six/"} {
		g.refuse(path, http.StatusBadGateway, "the dependency proxy failed")
		g.refuse(path, http.StatusFailedDependency, "not in the cache")
	}
	g.want("/npm/b/-/b-1.0.0.tgz", "tgz")
	if u := c.usage(); u.Entries != 1 {
		t.Errorf("%+v", u)
	}
	// With a repository they come again.
	add("npm/full/a", npmFull, `{"versions":`)
	r := newRepo(t, map[string]any{"/a": jsonType(`{"versions":{}}`)})
	g.set(api.NPM, r.inside(""))
	g.want("/npm/a", `{"versions":{}}`)
}

func TestDocumentsThatDoNotFitIntoMemory(t *testing.T) {
	g := newRig(t)
	g.p.small = newBudget(100)
	doc := func(size int) string { return `{"versions":{},"readme":"` + strings.Repeat("x", size-27) + `"}` }
	r := newRepo(t, map[string]any{
		"/a": jsonType(doc(51)), "/b": jsonType(doc(33)), "/c": jsonType(doc(34)),
		"/one/": typed("text/html", "<a href=x.whl>x</a>  "), "/two/": typed("text/html", "<a href=x.whl>x</a> "),
	})
	g.set(api.NPM, r.inside(""))
	g.set(api.PyPI, r.inside(""))
	// Those that are too large when they come are not kept.
	for path, kept := range map[string]int{"/npm/a": 0, "/pypi/simple/one/": 0, "/npm/c": 1, "/pypi/simple/two/": 1} {
		before := g.state().Cache.Entries
		g.refuse(path, http.StatusFailedDependency, "too large")
		g.lastProblem(api.ProblemTooLarge)
		if n := g.state().Cache.Entries - before; n != kept {
			t.Errorf("%s: %d are kept", path, n)
		}
	}
	g.want("/npm/b", doc(33))
	if g.p.small.free != 100 {
		t.Errorf("%d are free", g.p.small.free)
	}
	// Who waits for memory, and goes, leaves nothing behind.
	give, err := g.p.small.take(context.Background(), 100)
	must(t, err)
	client := &http.Client{Timeout: 100 * time.Millisecond}
	if _, err := client.Get(g.builds.URL + "/npm/b"); err == nil {
		t.Error("it was given out")
	}
	give()
	eventually(t, "nobody waits", func() bool {
		g.p.small.mu.Lock()
		defer g.p.small.mu.Unlock()
		return len(g.p.small.waiting) == 0 && g.p.small.free == 100
	})
	g.want("/npm/b", doc(33))
}

// A build that asks for many documents is not all that is waited for.
func TestABuildHasFewDocumentsInMemory(t *testing.T) {
	g := newRig(t)
	r := newRepo(t, map[string]any{"/a": jsonType(`{"versions":{}}`)})
	g.set(api.NPM, r.inside(""))
	g.want("/npm/a", `{"versions":{}}`)
	give, err := g.p.small.take(context.Background(), g.p.small.size)
	must(t, err)
	var wait sync.WaitGroup
	ask := func(client string) {
		wait.Go(func() {
			req, answer := httptest.NewRequest(http.MethodGet, "/npm/a", nil), httptest.NewRecorder()
			req.RemoteAddr = client + ":1"
			if g.p.Builds().ServeHTTP(answer, req); answer.Code != http.StatusOK {
				t.Errorf("%s: %d", client, answer.Code)
			}
		})
	}
	waiting := func() int {
		g.p.small.mu.Lock()
		defer g.p.small.mu.Unlock()
		return len(g.p.small.waiting)
	}
	for range 3 * readingPerBuild {
		ask("10.0.0.1")
	}
	eventually(t, "some of them wait", func() bool { return waiting() == readingPerBuild })
	ask("10.0.0.2")
	eventually(t, "another one waits", func() bool { return waiting() == readingPerBuild+1 })
	time.Sleep(50 * time.Millisecond)
	if n := waiting(); n != readingPerBuild+1 {
		t.Errorf("%d wait", n)
	}
	give()
	wait.Wait()
}

func TestSmallDocumentsDoNotWaitForLargeOnes(t *testing.T) {
	g := newRig(t)
	large := `{"versions":{},"readme":"` + strings.Repeat("x", smallBytes) + `"}`
	r := newRepo(t, map[string]any{"/a": jsonType(`{"versions":{}}`), "/b": jsonType(large)})
	g.set(api.NPM, r.inside(""))
	give, err := g.p.memory.take(context.Background(), g.p.memory.size)
	must(t, err)
	g.want("/npm/a", `{"versions":{}}`)
	client := &http.Client{Timeout: 200 * time.Millisecond}
	if _, err := client.Get(g.builds.URL + "/npm/b"); err == nil {
		t.Error("it was given out")
	}
	give()
	g.want("/npm/b", large)
}
