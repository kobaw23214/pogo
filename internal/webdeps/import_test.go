package webdeps

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	api "github.com/yosukeno/pogo/webdeps"
)

func (g *cacheRig) importWith(data []byte, options api.ImportOptions) (api.ImportResult, error) {
	return g.takeIn(context.Background(), bytes.NewReader(data), options)
}

// addDoc adds a document with its media type, as a repository gives it.
func (g *cacheRig) addDoc(key, content, media string, base bool) {
	g.t.Helper()
	p, err := g.create()
	must(g.t, err)
	defer p.drop()
	_, err = p.Write([]byte(content))
	must(g.t, err)
	_, err = g.keep(p, entry{Key: key, Media: media, Fetched: g.clock.now(), Base: base})
	must(g.t, err)
}

func (g *cacheRig) isBase(key string) bool {
	g.t.Helper()
	e, _, err := g.readEntry(entryName(key))
	return err == nil && e.Base
}

func errorCode(err error) string {
	var known *api.Error
	if errors.As(err, &known) {
		return known.Code
	}
	return ""
}

// An import into the base library is not within the limit of bytes, and all of
// it is in the base library afterwards: also what was here already.
func TestImportIntoTheBaseLibrary(t *testing.T) {
	from := newCacheRig(t, t.TempDir(), 1<<20)
	from.add("maven/org/x/a/1.0/a-1.0.jar", strings.Repeat("a", 300), true)
	from.add("npm/file/b/b-1.0.0.tgz", strings.Repeat("b", 300), true)
	from.add("pypi/file/c/c-1.0.whl", "same", true)
	data := from.exported()

	to := newCacheRig(t, t.TempDir(), 500)
	to.add("pypi/file/c/c-1.0.whl", "same", true)
	if _, err := to.imported(data); errorCode(err) != api.CodeCacheLimit {
		t.Fatalf("more than the cache takes: %v", err)
	}
	result, err := to.importWith(data, api.ImportOptions{Base: true})
	if err != nil || result != (api.ImportResult{Added: 2, Present: 1, Base: 3, Bytes: 600}) {
		t.Fatalf("%+v %v", result, err)
	}
	to.wantSize(3, 604)
	to.wantBase(3, 604)
	for _, key := range []string{"maven/org/x/a/1.0/a-1.0.jar", "npm/file/b/b-1.0.0.tgz", "pypi/file/c/c-1.0.whl"} {
		if !to.isBase(key) {
			t.Errorf("%s is not in the base library", key)
		}
	}
	// Room is made of what else there is.
	to.add("maven/org/x/d/1.0/d-1.0.jar", strings.Repeat("d", 400), true)
	to.add("maven/org/x/e/1.0/e-1.0.jar", strings.Repeat("e", 400), true)
	eventually(t, "the cache makes room", func() bool { return to.usage().Bytes-to.usage().BaseBytes <= 500 })
	to.want("maven/org/x/a/1.0/a-1.0.jar", strings.Repeat("a", 300))
	// Entries of both are within one number.
	to.most = 4
	if _, err := to.importWith(data, api.ImportOptions{Base: true}); errorCode(err) != api.CodeCacheLimit {
		t.Errorf("more entries than there may be: %v", err)
	}
}

// Of a file that is here with other content, the one here stays unless the
// import's is to be taken.
func TestImportKeepsOrTakesFiles(t *testing.T) {
	from := newCacheRig(t, t.TempDir(), 1<<20)
	from.add("maven/org/x/a/1.0/a-1.0.jar", "theirs", true)
	data := from.exported()
	to := newCacheRig(t, t.TempDir(), 1<<20)
	to.add("maven/org/x/a/1.0/a-1.0.jar", "ours", true)
	result, err := to.importWith(data, api.ImportOptions{})
	if err != nil || result != (api.ImportResult{Kept: 1}) {
		t.Fatalf("%+v %v", result, err)
	}
	to.want("maven/org/x/a/1.0/a-1.0.jar", "ours")
	result, err = to.importWith(data, api.ImportOptions{Conflicts: api.ConflictsKeep})
	if err != nil || result != (api.ImportResult{Kept: 1}) {
		t.Fatalf("%+v %v", result, err)
	}
	result, err = to.importWith(data, api.ImportOptions{Conflicts: api.ConflictsTake, Base: true})
	if err != nil || result != (api.ImportResult{Took: 1, Base: 1, Bytes: 2}) {
		t.Fatalf("%+v %v", result, err)
	}
	to.want("maven/org/x/a/1.0/a-1.0.jar", "theirs")
	to.wantSize(1, 6)
	to.wantBase(1, 6)
}

// A list of versions of the base library gets the versions of both; other
// documents, and lists that are not of the base library, are the newer one.
func TestListsOfTheBaseLibraryGetTheVersionsOfBoth(t *testing.T) {
	from := newCacheRig(t, t.TempDir(), 1<<20)
	from.clock.advance(time.Hour)
	from.add("go/example.com/m/@v/list", "v1.1.0\nv1.2.0\n", false)
	from.add("go/example.com/n/@v/list", "v2.0.0\n", false)
	from.add("maven/org/x/a/maven-metadata.xml", "<theirs/>", false)
	data := from.exported()

	to := newCacheRig(t, t.TempDir(), 1<<20)
	to.addBase("go/example.com/m/@v/list", "v1.0.0\nv1.1.0\n", false)
	to.add("go/example.com/n/@v/list", "v1.0.0\n", false)
	to.addBase("maven/org/x/a/maven-metadata.xml", "<ours/>", false)
	// What was fetched later than now is taken as of now.
	to.clock.advance(2 * time.Hour)
	result, err := to.importWith(data, api.ImportOptions{})
	if err != nil || result.Merged != 1 || result.Added != 2 || result.Base != 2 {
		t.Fatalf("%+v %v", result, err)
	}
	to.want("go/example.com/m/@v/list", "v1.0.0\nv1.1.0\nv1.2.0\n")
	to.want("go/example.com/n/@v/list", "v2.0.0\n") // of the cache: the newer
	to.want("maven/org/x/a/maven-metadata.xml", "<theirs/>")
	if !to.isBase("go/example.com/m/@v/list") || !to.isBase("maven/org/x/a/maven-metadata.xml") || to.isBase("go/example.com/n/@v/list") {
		t.Error("an entry left the base library, or one came into it")
	}
	e, _, err := to.readEntry(entryName("go/example.com/m/@v/list"))
	if err != nil || e.Origin != "" || !e.Fetched.Equal(from.clock.now()) {
		t.Errorf("%+v %v", e, err)
	}
	// Again: there is nothing new.
	result, err = to.importWith(data, api.ImportOptions{Base: true})
	if err != nil || result.Merged != 0 || result.Present != 3 {
		t.Fatalf("%+v %v", result, err)
	}
	to.want("go/example.com/m/@v/list", "v1.0.0\nv1.1.0\nv1.2.0\n")
	to.wantSize(3, int64(len("v1.0.0\nv1.1.0\nv1.2.0\n")+len("v2.0.0\n")+len("<theirs/>")))
}

// What a list of npm or PyPI says of a version is true of the file that is
// here after the import.
func TestMergedListsAgreeWithTheFiles(t *testing.T) {
	doc := func(integrity map[string]string) string {
		versions := map[string]any{}
		for v, i := range integrity {
			versions[v] = map[string]any{"version": v, "dist": map[string]string{"tarball": "https://r/pkg/-/pkg-" + v + ".tgz", "integrity": i}}
		}
		data, _ := json.Marshal(map[string]any{"name": "pkg", "versions": versions})
		return string(data)
	}
	from := newCacheRig(t, t.TempDir(), 1<<20)
	from.addDoc("npm/full/pkg", doc(map[string]string{"1.0.0": "theirs", "1.1.0": "x", "3.0.0": "y"}), npmFull, false)
	from.add("npm/file/pkg/pkg-1.0.0.tgz", "theirs", true)
	from.add("npm/file/pkg/pkg-1.1.0.tgz", "x", true)
	data := from.exported()
	for _, take := range []bool{false, true} {
		to := newCacheRig(t, t.TempDir(), 1<<20)
		to.addDoc("npm/full/pkg", doc(map[string]string{"1.0.0": "ours", "1.1.0": "x-here", "2.0.0": "z"}), npmFull, true)
		to.addBase("npm/file/pkg/pkg-1.0.0.tgz", "ours", true)
		conflicts := api.ConflictsKeep
		if take {
			conflicts = api.ConflictsTake
		}
		result, err := to.importWith(data, api.ImportOptions{Base: true, Conflicts: conflicts})
		if err != nil || result.Merged != 1 {
			t.Fatalf("%+v %v", result, err)
		}
		content, _ := to.read("npm/full/pkg")
		var got struct {
			Versions map[string]struct {
				Dist struct{ Integrity string } `json:"dist"`
			} `json:"versions"`
		}
		must(t, json.Unmarshal([]byte(content), &got))
		file, _ := to.read("npm/file/pkg/pkg-1.0.0.tgz")
		if got.Versions["1.0.0"].Dist.Integrity != file {
			t.Errorf("take %v: the list says %q of a file that is %q", take, got.Versions["1.0.0"].Dist.Integrity, file)
		}
		// Only the import has the file of 1.1.0: its version.
		if got.Versions["1.1.0"].Dist.Integrity != "x" || len(got.Versions) != 4 {
			t.Errorf("take %v: %+v", take, got.Versions)
		}
	}
}

// An import with ConflictsReview waits, and nothing of it is taken until an
// administrator has chosen.
func TestImportWaitsForAReview(t *testing.T) {
	from := newCacheRig(t, t.TempDir(), 1<<20)
	from.add("maven/org/x/a/1.0/a-1.0.pom", "<project>\n<version>theirs</version>\n</project>\n", true)
	from.add("maven/org/x/a/1.0/a-1.0.jar", "theirs", true)
	from.add("maven/org/x/b/1.0/b-1.0.jar", "new", true)
	from.add("maven/org/x/c/1.0/c-1.0.jar", "same", true)
	from.add("go/example.com/m/@v/list", "v1.1.0\n", false)
	data := from.exported()

	to := newCacheRig(t, t.TempDir(), 1<<20)
	to.add("maven/org/x/a/1.0/a-1.0.pom", "<project>\n<version>ours</version>\n</project>\n", true)
	to.add("maven/org/x/a/1.0/a-1.0.jar", "ours", true)
	to.add("maven/org/x/c/1.0/c-1.0.jar", "same", true)
	to.add("go/example.com/m/@v/list", "v1.0.0\n", false)
	before := to.usage()
	result, err := to.importWith(data, api.ImportOptions{Base: true, Conflicts: api.ConflictsReview})
	if err != nil || result.Review == nil || result.Added+result.Present+result.Kept != 0 {
		t.Fatalf("%+v %v", result, err)
	}
	review := result.Review
	if review.Entries != 5 || review.New != 1 || review.Same != 1 || review.Documents != 1 || review.Conflicts != 2 || !review.Base || len(review.Files) != 2 {
		t.Fatalf("%+v", review)
	}
	jar, pom := review.Files[0], review.Files[1]
	if jar.Key != "maven/org/x/a/1.0/a-1.0.jar" || jar.Text || jar.Here.SHA256 != sha("ours") || jar.Import.SHA256 != sha("theirs") || jar.Kind != api.Maven {
		t.Errorf("%+v", jar)
	}
	if pom.Key != "maven/org/x/a/1.0/a-1.0.pom" || !pom.Text {
		t.Errorf("%+v", pom)
	}
	to.wantNone("maven/org/x/b/1.0/b-1.0.jar")
	to.want("go/example.com/m/@v/list", "v1.0.0\n")
	if summary := to.reviewSummary(); summary == nil || summary.ID != review.ID || summary.Files != nil {
		t.Errorf("%+v", summary)
	}
	// No other import meanwhile.
	if _, err := to.imported(data); errorCode(err) != api.CodeReviewWaiting {
		t.Errorf("another import: %v", err)
	}
	texts, err := to.reviewTexts(review.ID, pom.Key)
	if err != nil || !strings.Contains(texts.Here, "ours") || !strings.Contains(texts.Import, "theirs") {
		t.Errorf("%+v %v", texts, err)
	}
	if _, err := to.reviewTexts(review.ID, jar.Key); errorCode(err) != api.CodeNotText {
		t.Errorf("a jar as text: %v", err)
	}
	if _, err := to.reviewTexts("other", pom.Key); errorCode(err) != api.CodeNoReview {
		t.Errorf("another review: %v", err)
	}
	if _, err := to.commit(api.ReviewChoices{ID: "other", Default: api.ConflictsKeep}); errorCode(err) != api.CodeNoReview {
		t.Errorf("another review: %v", err)
	}
	if _, err := to.commit(api.ReviewChoices{ID: review.ID, Default: "maybe"}); errorCode(err) != api.CodeInvalidRequest {
		t.Errorf("%v", err)
	}
	result, err = to.commit(api.ReviewChoices{ID: review.ID, Default: api.ConflictsKeep, Take: []string{pom.Key}})
	// What the cache grew by, although it was held since it came.
	if err != nil || result.Added != 1 || result.Took != 1 || result.Kept != 1 || result.Present != 1 || result.Merged != 1 || result.Base != 5 || result.Bytes != int64(len("new")+len("\nv1.1.0")+len("theirs")-len("ours")) {
		t.Fatalf("%+v %v", result, err)
	}
	to.want("maven/org/x/a/1.0/a-1.0.pom", "<project>\n<version>theirs</version>\n</project>\n")
	to.want("maven/org/x/a/1.0/a-1.0.jar", "ours")
	to.want("maven/org/x/b/1.0/b-1.0.jar", "new")
	to.want("go/example.com/m/@v/list", "v1.0.0\nv1.1.0\n")
	if to.waiting() != nil {
		t.Error("it waits still")
	}
	if _, err := to.commit(api.ReviewChoices{ID: review.ID, Default: api.ConflictsKeep}); errorCode(err) != api.CodeNoReview {
		t.Errorf("twice: %v", err)
	}
	to.wantSize(5, before.Bytes+int64(len("new")+len("\nv1.1.0")+len("theirs")-len("ours")))
}

// What waits is let go when it is discarded, and when it has expired.
func TestReviewIsDiscardedOrExpires(t *testing.T) {
	from := newCacheRig(t, t.TempDir(), 1<<20)
	from.add("maven/org/x/a/1.0/a-1.0.jar", "theirs", true)
	from.add("maven/org/x/b/1.0/b-1.0.jar", "new", true)
	data := from.exported()
	to := newCacheRig(t, t.TempDir(), 1<<20)
	to.add("maven/org/x/a/1.0/a-1.0.jar", "ours", true)
	for _, base := range []bool{false, true} {
		result, err := to.importWith(data, api.ImportOptions{Base: base, Conflicts: api.ConflictsReview})
		if err != nil || result.Review == nil || result.Review.Conflicts != 1 {
			t.Fatalf("%+v %v", result, err)
		}
		// What waits is held, though it is not said to be here.
		to.mu.Lock()
		held := to.bytes
		to.mu.Unlock()
		if u := to.usage(); held != 4+6+3 || u.Bytes != 4 || u.BaseBytes != 0 {
			t.Errorf("what waits is not held, or is said to be here: %d %+v", held, u)
		}
		if err := to.dropReview("other"); errorCode(err) != api.CodeNoReview {
			t.Errorf("%v", err)
		}
		must(t, to.dropReview(result.Review.ID))
		to.wantSize(1, 4)
		to.wantBase(0, 0)
		if !slices.Contains(strings.Split(to.log.String(), "\n"), "cache: the import that waited to be reviewed has been discarded") {
			t.Error(to.log.String())
		}
	}
	result, err := to.importWith(data, api.ImportOptions{Conflicts: api.ConflictsReview})
	if err != nil || result.Review == nil {
		t.Fatalf("%+v %v", result, err)
	}
	to.clock.advance(api.ReviewFor)
	if to.reviewSummary() != nil {
		t.Error("it waits after it has expired")
	}
	to.wantSize(1, 4)
	if _, err := to.commit(api.ReviewChoices{ID: result.Review.ID, Default: api.ConflictsTake}); errorCode(err) != api.CodeNoReview {
		t.Errorf("%v", err)
	}
	// And then another import is taken.
	if result, err := to.importWith(data, api.ImportOptions{Conflicts: api.ConflictsTake}); err != nil || result.Took != 1 || result.Added != 1 {
		t.Errorf("%+v %v", result, err)
	}
}
