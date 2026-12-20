package webdeps

import (
	"archive/tar"
	"bytes"
	"context"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	api "github.com/yosukeno/pogo/webdeps"
)

func (g *cacheRig) addBase(key, content string, fixed bool) entry {
	g.t.Helper()
	p, err := g.create()
	if err != nil {
		g.t.Fatal(err)
	}
	defer p.drop()
	if _, err := io.WriteString(p, content); err != nil {
		g.t.Fatal(err)
	}
	e, err := g.keep(p, entry{Key: key, Fixed: fixed, Fetched: g.clock.now(), Base: true})
	if err != nil {
		g.t.Fatal(err)
	}
	return e
}

func (g *cacheRig) wantBase(entries int, bytes int64) {
	g.t.Helper()
	if u := g.usage(); u.BaseEntries != entries || u.BaseBytes != bytes {
		g.t.Errorf("base library: %d entries, %d bytes, want %d and %d", u.BaseEntries, u.BaseBytes, entries, bytes)
	}
}

// Nothing of the base library is removed to make room, and the limit is of
// what else there is.
func TestBaseLibraryIsNotRemovedToMakeRoom(t *testing.T) {
	g := newCacheRig(t, t.TempDir(), 1000)
	content := func(i int) string { return fmt.Sprintf("%0100d", i) }
	for i := range 5 {
		g.addBase(fmt.Sprint("maven/base/", i), content(i), true)
		g.clock.advance(time.Hour)
	}
	for i := range 10 {
		g.add(fmt.Sprint("maven/cache/", i), content(100+i), true)
		g.clock.advance(time.Hour)
	}
	g.wantSize(15, 1500)
	g.wantBase(5, 500)
	g.add("maven/cache/10", content(110), true)
	eventually(t, "there is room again", func() bool { return g.usage().Bytes-g.usage().BaseBytes <= 900 })
	for i := range 5 {
		g.want(fmt.Sprint("maven/base/", i), content(i))
	}
	g.wantNone("maven/cache/0")
	g.wantBase(5, 500)
	// A base library larger than the limit stays whole; what else there is goes.
	for i := 5; i < 15; i++ {
		g.addBase(fmt.Sprint("maven/base/", i), content(i), true)
	}
	g.wantBase(15, 1500)
	g.add("maven/cache/11", content(111), true)
	eventually(t, "the cache makes room", func() bool { return g.usage().Bytes-g.usage().BaseBytes <= 1000 })
	for i := range 15 {
		g.want(fmt.Sprint("maven/base/", i), content(i))
	}
	// Known after a restart, too.
	g.reopen()
	g.wantBase(15, 1500)
	// On a disk that is nearly full, room is made of the cache only.
	g.free = func(string) (int64, bool) { return 0, true }
	g.minFree = 1 << 20
	if g.room(1) {
		t.Error("room was made of the base library")
	}
	g.wantBase(15, 1500)
}

// Content that is in the base library under one name and in the cache under
// another counts once, and stays when the cache's name goes.
func TestBaseLibrarySharesContent(t *testing.T) {
	g := newCacheRig(t, t.TempDir(), 1000)
	g.addBase("maven/a", "same", true)
	g.add("maven/b", "same", true)
	g.wantSize(2, 4)
	g.wantBase(1, 4)
	if r, err := g.clean(context.Background(), nil, 0, ""); err != nil || r.Entries != 1 {
		t.Fatalf("%+v %v", r, err)
	}
	g.want("maven/a", "same")
	g.wantSize(1, 4)
	g.wantBase(1, 4)
}

// Cleaning is of the cache unless the base library is asked for.
func TestBaseLibraryIsCleanedOnlyWhenAsked(t *testing.T) {
	g := newCacheRig(t, t.TempDir(), 1000)
	g.addBase("npm/file/a/a-1.tgz", "aaa", true)
	g.addBase("pypi/file/b/b-1.whl", "bb", true)
	g.add("npm/file/c/c-1.tgz", "c", true)
	g.add("go/d/@v/list", "dddd", false)
	if r, err := g.clean(context.Background(), nil, 0, ""); err != nil || r != (api.CleanResult{Entries: 2, Bytes: 5}) {
		t.Fatalf("the cache: %+v %v", r, err)
	}
	g.wantSize(2, 5)
	if r, err := g.clean(context.Background(), []api.Kind{api.NPM}, 0, api.ScopeBase); err != nil || r != (api.CleanResult{Entries: 1, Bytes: 3}) {
		t.Fatalf("npm of the base library: %+v %v", r, err)
	}
	g.want("pypi/file/b/b-1.whl", "bb")
	g.add("go/d/@v/list", "dddd", false)
	if r, err := g.clean(context.Background(), nil, 0, api.ScopeAll); err != nil || r.Entries != 2 {
		t.Fatalf("all: %+v %v", r, err)
	}
	g.wantSize(0, 0)
	g.wantBase(0, 0)
}

// What a repository gives again for an entry of the base library stays in it.
func TestRefreshedEntryStaysInBaseLibrary(t *testing.T) {
	g := newCacheRig(t, t.TempDir(), 1000)
	g.addBase("go/m/@v/list", "v1.0.0\n", false)
	g.clock.advance(time.Hour)
	g.add("go/m/@v/list", "v1.0.0\nv1.1.0\n", false)
	g.want("go/m/@v/list", "v1.0.0\nv1.1.0\n")
	g.wantBase(1, 14)
	e, _, err := g.readEntry(entryName("go/m/@v/list"))
	if err != nil || !e.Base {
		t.Fatalf("%+v %v", e, err)
	}
	g.reopen()
	g.wantBase(1, 14)
}

// The base library can be exported alone, and no export says what was in it:
// who imports chooses.
func TestExportOfTheBaseLibrary(t *testing.T) {
	g := newCacheRig(t, t.TempDir(), 1000)
	g.addBase("maven/a", "aa", true)
	g.add("maven/b", "b", true)
	for scope, want := range map[string][]string{api.ScopeBase: {"maven/a"}, api.ScopeCache: {"maven/b"}, "": {"maven/a", "maven/b"}, api.ScopeAll: {"maven/a", "maven/b"}} {
		plan, err := g.planExport(context.Background(), api.Kinds, scope)
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		if err := g.export(context.Background(), &out, plan); err != nil {
			t.Fatal(err)
		}
		var keys []string
		in := tar.NewReader(&out)
		for {
			header, err := in.Next()
			if err == io.EOF {
				break
			}
			if err != nil {
				t.Fatal(err)
			}
			if header.Name != exportEntries {
				continue
			}
			data, _ := io.ReadAll(in)
			if strings.Contains(string(data), `"base"`) {
				t.Errorf("%q: an export says what was in the base library: %s", scope, data)
			}
			for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
				keys = append(keys, strings.SplitN(strings.SplitN(line, `"key":"`, 2)[1], `"`, 2)[0])
			}
		}
		slices.Sort(keys)
		if fmt.Sprint(keys) != fmt.Sprint(want) {
			t.Errorf("scope %q exports %v, want %v", scope, keys, want)
		}
	}
}
