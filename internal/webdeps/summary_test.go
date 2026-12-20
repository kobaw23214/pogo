package webdeps

import (
	"testing"

	api "github.com/yosukeno/pogo/webdeps"
)

// An export that asks for a summary waits as a local repository does: held
// as the base library's, nothing taken, and where it fits said.
func TestExportWaitsForItsSummary(t *testing.T) {
	from := newCacheRig(t, t.TempDir(), 1<<20)
	from.add("maven/org/x/a/1.0/a-1.0.jar", "theirs", true)
	from.add("maven/org/x/b/1.0/b-1.0.jar", "new", true)
	from.add("go/example.com/m/@v/list", "v1.1.0\n", false)
	data := from.exported()

	to := newCacheRig(t, t.TempDir(), 1<<20)
	to.add("maven/org/x/a/1.0/a-1.0.jar", "ours", true)
	to.add("go/example.com/m/@v/list", "v1.0.0\n", false)
	result, err := to.importWith(data, api.ImportOptions{Summary: true})
	if err != nil || result.Review == nil || result.Added+result.Present+result.Kept != 0 {
		t.Fatalf("%+v %v", result, err)
	}
	review := result.Review
	if review.Base || review.Local != nil || review.Fits == nil || !review.Fits.Base || !review.Fits.Cache || review.New != 1 || review.Conflicts != 1 || review.Documents != 1 {
		t.Fatalf("%+v %+v", review, review.Fits)
	}
	to.wantNone("maven/org/x/b/1.0/b-1.0.jar")
	// Held as the base library's meanwhile, so that nothing goes to make room
	// for it; the state says nothing of it until it is taken.
	to.mu.Lock()
	held := to.baseBytes
	to.mu.Unlock()
	if u := to.usage(); held != int64(len("theirs")+len("new")+len("v1.1.0\n")) || u.BaseBytes != 0 || u.BaseEntries != 0 || u.Bytes != int64(len("ours")+len("v1.0.0\n")) || u.LimitEntries != to.most {
		t.Errorf("%d %+v", held, u)
	}
	// Into the cache, as it asked, and the lists of both merged in it.
	result, err = to.commit(api.ReviewChoices{ID: review.ID, Default: api.ConflictsTake})
	if err != nil || result.Added != 1 || result.Took != 1 || result.Base != 0 {
		t.Fatalf("%+v %v", result, err)
	}
	to.want("maven/org/x/a/1.0/a-1.0.jar", "theirs")
	to.want("maven/org/x/b/1.0/b-1.0.jar", "new")
	to.wantBase(0, 0)
}

// What fits only into the base library says so, and a commit into the cache
// is refused while it goes on waiting; what fits neither way does not wait.
func TestExportSummaryFitsOneWay(t *testing.T) {
	from := newCacheRig(t, t.TempDir(), 1<<20)
	from.add("maven/org/x/a/1.0/a-1.0.jar", "a large jar of forty bytes, give or take", true)
	from.add("maven/org/x/b/1.0/b-1.0.jar", "new", true)
	data := from.exported()

	to := newCacheRig(t, t.TempDir(), 40)
	result, err := to.importWith(data, api.ImportOptions{Summary: true})
	if err != nil || result.Review == nil || result.Review.Fits == nil || !result.Review.Fits.Base || result.Review.Fits.Cache {
		t.Fatalf("%+v %v", result, err)
	}
	id := result.Review.ID
	no, yes := false, true
	if _, err := to.commit(api.ReviewChoices{ID: id, Default: api.ConflictsKeep, Base: &no}); errorCode(err) != api.CodeCacheLimit {
		t.Fatalf("into the cache: %v", err)
	}
	if to.waiting() == nil {
		t.Fatal("it does not wait any more")
	}
	result, err = to.commit(api.ReviewChoices{ID: id, Default: api.ConflictsKeep, Base: &yes})
	if err != nil || result.Added != 2 || result.Base != 2 {
		t.Fatalf("%+v %v", result, err)
	}
	to.wantBase(2, int64(len("a large jar of forty bytes, give or take")+len("new")))

	// Room for one entry beside the base library, and too many bytes for the cache.
	other := newCacheRig(t, t.TempDir(), 40)
	other.setMost(3)
	other.addBase("maven/org/y/c/1.0/c-1.0.jar", "c", true)
	other.addBase("maven/org/y/d/1.0/d-1.0.jar", "d", true)
	if _, err := other.importWith(data, api.ImportOptions{Summary: true}); errorCode(err) != api.CodeCacheLimit {
		t.Fatalf("it fits neither way: %v", err)
	}
	if other.waiting() != nil {
		t.Error("what fits nowhere waits")
	}
	other.wantSize(2, 2)
}
