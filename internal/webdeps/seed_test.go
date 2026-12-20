package webdeps

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	api "github.com/yosukeno/pogo/webdeps"
)

func (g *rig) seedsDone(names ...string) []api.Seed {
	g.t.Helper()
	var seeds []api.Seed
	eventually(g.t, "the seeds are imported", func() bool {
		seeds = g.state().Seeds
		for _, name := range names {
			found := false
			for _, s := range seeds {
				found = found || s.Name == name && (s.State == api.SeedDone || s.State == api.SeedFailed)
			}
			if !found {
				return false
			}
		}
		return true
	})
	return seeds
}

func seedNamed(seeds []api.Seed, name string) api.Seed {
	for _, s := range seeds {
		if s.Name == name {
			return s
		}
	}
	return api.Seed{}
}

// What an installation came with goes into the base library when the proxy
// starts, once; builds get it without a repository.
func TestSeedsGoIntoTheBaseLibraryOnce(t *testing.T) {
	from := newCacheRig(t, t.TempDir(), 1<<20)
	from.add("maven/org/x/a/1.0/a-1.0.jar", "jar", true)
	from.add("go/example.com/m/@v/list", "v1.0.0\n", false)
	dir := t.TempDir()
	write(t, filepath.Join(dir, "base-library-1.tar"), string(from.exported()))
	write(t, filepath.Join(dir, "README.md"), "not an export")
	g := newRig(t, func(o *Options) { o.SeedDir = dir })
	seeds := g.seedsDone("base-library-1.tar")
	seed := seedNamed(seeds, "base-library-1.tar")
	if len(seeds) != 1 || seed.State != api.SeedDone || seed.Result == nil || seed.Result.Added != 2 || seed.Result.Base != 2 || len(seed.SHA256) != 64 || seed.At.IsZero() {
		t.Fatalf("%+v", seeds)
	}
	if u := g.state().Cache; u.BaseEntries != 2 {
		t.Errorf("%+v", u)
	}
	g.want("/maven/org/x/a/1.0/a-1.0.jar", "jar")
	if !strings.Contains(g.log.String(), "seed: base-library-1.tar is in the base library: 2 entries added") {
		t.Error(g.log.String())
	}

	// Not again after a restart.
	g.reopen()
	again := seedNamed(g.seedsDone("base-library-1.tar"), "base-library-1.tar")
	if !again.At.Equal(seed.At) || again.Result.Added != 2 {
		t.Errorf("imported again: %+v", again)
	}

	// A file that changes is imported again and adds to the base library; one
	// that is no export says why.
	from.add("npm/file/b/b-1.0.0.tgz", "tgz", true)
	write(t, filepath.Join(dir, "base-library-1.tar"), string(from.exported()))
	write(t, filepath.Join(dir, "broken.tar"), "not an export")
	g.clock.advance(time.Hour)
	g.reopen()
	seeds = g.seedsDone("base-library-1.tar", "broken.tar")
	changed, broken := seedNamed(seeds, "base-library-1.tar"), seedNamed(seeds, "broken.tar")
	if changed.State != api.SeedDone || changed.Result.Added != 1 || changed.Result.Present != 2 || changed.At.Equal(seed.At) {
		t.Errorf("%+v", changed)
	}
	if broken.State != api.SeedFailed || broken.Error == "" || broken.Code != api.CodeInvalidArchive || broken.Result != nil {
		t.Errorf("%+v", broken)
	}
	if u := g.state().Cache; u.BaseEntries != 3 {
		t.Errorf("%+v", u)
	}

	// What comes while it runs waits for a start; what is gone stays.
	write(t, filepath.Join(dir, "later.tar"), string(from.exported()))
	if later := seedNamed(g.state().Seeds, "later.tar"); later.State != api.SeedNew {
		t.Errorf("%+v", later)
	}
	if err := os.Remove(filepath.Join(dir, "base-library-1.tar")); err != nil {
		t.Fatal(err)
	}
	if gone := seedNamed(g.state().Seeds, "base-library-1.tar"); !gone.Gone || gone.State != api.SeedDone {
		t.Errorf("%+v", gone)
	}
	if u := g.state().Cache; u.BaseEntries != 3 {
		t.Errorf("what it brought went with it: %+v", u)
	}
}

// Without a seed directory the state says nothing of seeds; one that is not
// absolute is refused.
func TestSeedDirectory(t *testing.T) {
	g := newRig(t)
	if seeds := g.state().Seeds; seeds != nil {
		t.Errorf("%+v", seeds)
	}
	if _, err := New(Options{StateDir: filepath.Join(t.TempDir(), "s"), SeedDir: "relative/dir"}); err == nil {
		t.Error("a relative seed directory")
	}
	// One that is not there yet is no seed at all.
	missing := newRig(t, func(o *Options) { o.SeedDir = filepath.Join(t.TempDir(), "not-there") })
	if seeds := missing.state().Seeds; len(seeds) != 0 {
		t.Errorf("%+v", seeds)
	}
}
