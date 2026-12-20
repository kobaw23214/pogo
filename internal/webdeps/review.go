package webdeps

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	api "github.com/yosukeno/pogo/webdeps"
)

// An import with ConflictsReview is read and held as any other, but nothing of
// it is put in place: it waits until an administrator has chosen, of each file
// that is here with other content, which stays (commit), or lets go of it
// (discard). One waits at a time, and no other import is taken meanwhile. It
// is held in memory only: when the proxy restarts, what it held is removed as
// anything else that nothing refers to.

// A staged import waits for an administrator's choices.
type staged struct {
	arrival *arrival
	review  api.Review // without files
	files   []api.Conflict
	byKey   map[string]api.Conflict // of files
	timer   *time.Timer
	// promoted: of its entries, how many are here and not in the base library,
	// where they would be if it went there.
	promoted int
}

// stage keeps an arrival until an administrator has chosen, and says what there
// is to choose. What a local repository was made into says where it can go,
// and it is refused if it can go nowhere.
func (c *cache) stage(a *arrival, options api.ImportOptions) (api.Review, error) {
	now := c.now().UTC()
	review := api.Review{ID: reviewID(), Created: now, Expires: now.Add(api.ReviewFor), Base: options.Base, Bytes: a.about.Bytes, Default: api.ConflictsKeep}
	if options.Conflicts == api.ConflictsTake {
		review.Default = api.ConflictsTake
	}
	var files []api.Conflict
	promoted := 0
	err := a.entries(func(e entry) error {
		review.Entries++
		if e.Fetched.After(now) {
			e.Fetched = now
		}
		old, _, err := c.readEntry(entryName(e.Key))
		if err == nil {
			_, err = os.Stat(c.blobPath(old.Digest))
		}
		if err == nil && !old.Base {
			promoted++
		}
		switch {
		case err != nil:
			review.New++
		case old.Digest == e.Digest:
			review.Same++
		case !e.Fixed:
			review.Documents++
		default:
			review.Conflicts++
			files = append(files, api.Conflict{
				Key: e.Key, Kind: e.kind(),
				Here:   api.FileVersion{SHA256: old.Digest, Size: old.Size, Fetched: old.Fetched, Base: old.Base},
				Import: api.FileVersion{SHA256: e.Digest, Size: e.Size, Fetched: e.Fetched},
				Text:   textual(e.Key) && old.Size <= api.MaxReviewText && e.Size <= api.MaxReviewText,
			})
		}
		return nil
	})
	if err != nil {
		return review, err
	}
	// Where it fits is known before anything is chosen: what fits neither way
	// does not wait.
	if options.Summary {
		var fits api.Fits
		if fits.Base, fits.Cache = c.fitsOf(review, promoted); !fits.Base && !fits.Cache {
			return review, c.refusedFor(review, options.Base)
		}
		review.Fits = &fits
	}
	what := "an import"
	if a.local != nil {
		local := *a.local
		review.Local = &local
		what = "a local repository (" + localForms(&local) + ")"
	}
	slices.SortFunc(files, func(x, y api.Conflict) int { return strings.Compare(x.Key, y.Key) })
	files = slices.Clip(files[:min(len(files), api.MaxReviewFiles)])
	s := &staged{arrival: a, review: review, files: files, byKey: make(map[string]api.Conflict, len(files)), promoted: promoted}
	for _, f := range files {
		s.byKey[f.Key] = f
	}
	c.reviewMu.Lock()
	c.review = s
	s.timer = time.AfterFunc(api.ReviewFor, func() { _ = c.dropReview(review.ID) })
	c.reviewMu.Unlock()
	c.logf("cache: %s waits to be reviewed: %d entries, %d new, %d files here with other content", what, review.Entries, review.New, review.Conflicts)
	review.Files = files
	return review, nil
}

// localForms names what a local repository was found to be, for the log.
func localForms(local *api.LocalSummary) string {
	var forms []string
	for _, form := range local.Forms {
		forms = append(forms, fmt.Sprintf("%s: %d files", form.Form, form.Files))
	}
	skipped := 0
	for _, s := range local.Skipped {
		skipped += s.Count
	}
	return strings.Join(forms, ", ") + fmt.Sprintf(", %d left out", skipped)
}

func reviewID() string {
	random := make([]byte, 12)
	_, _ = rand.Read(random)
	return hex.EncodeToString(random)
}

// waiting is the import that waits, unless it has expired meanwhile.
func (c *cache) waiting() *staged {
	c.reviewMu.Lock()
	s := c.review
	if s != nil && !c.now().Before(s.review.Expires) {
		c.review = nil
		s.timer.Stop()
	} else {
		s = nil
	}
	c.reviewMu.Unlock()
	if s != nil {
		c.release(s.arrival)
		c.logf("cache: the import that waited to be reviewed has expired")
		return nil
	}
	c.reviewMu.Lock()
	defer c.reviewMu.Unlock()
	return c.review
}

// claim takes the import that waits away, so that only who claimed it uses it.
func (c *cache) claim(id string) *staged {
	if c.waiting() == nil {
		return nil
	}
	c.reviewMu.Lock()
	defer c.reviewMu.Unlock()
	s := c.review
	if s == nil || s.review.ID != id {
		return nil
	}
	c.review = nil
	s.timer.Stop()
	return s
}

func noReview() *api.Error {
	return &api.Error{Code: api.CodeNoReview, Message: "no such import waits to be reviewed"}
}

// reviewSummary is the import that waits, without its files.
func (c *cache) reviewSummary() *api.Review {
	s := c.waiting()
	if s == nil {
		return nil
	}
	review := s.review
	return &review
}

// reviewOf is the import that waits, with the first of its files.
func (c *cache) reviewOf() (api.Review, error) {
	s := c.waiting()
	if s == nil {
		return api.Review{}, noReview()
	}
	review := s.review
	review.Files = s.files
	return review, nil
}

// commit takes the import that waits, as the choices say.
func (c *cache) commit(choices api.ReviewChoices) (result api.ImportResult, err error) {
	if choices.Default != api.ConflictsKeep && choices.Default != api.ConflictsTake {
		return result, invalidRequest("default is keep or take")
	}
	take, keep := map[string]bool{}, map[string]bool{}
	for _, key := range choices.Take {
		take[key] = true
	}
	for _, key := range choices.Keep {
		if take[key] {
			return result, invalidRequest("a file is both taken and kept")
		}
		keep[key] = true
	}
	if !c.importing.TryLock() {
		return result, &api.Error{Code: api.CodeBusy, Message: "another import is under way"}
	}
	defer c.importing.Unlock()
	// Where it goes may be other than the import asked for. Whether it fits there
	// is known before it is claimed: if it does not, it waits as it did.
	waiting := c.waiting()
	if waiting == nil || waiting.review.ID != choices.ID {
		return result, noReview()
	}
	base := waiting.review.Base
	if choices.Base != nil {
		base = *choices.Base
	}
	// What waited for a summary was held as the base library's, wherever it goes.
	if waiting.review.Fits != nil || base != waiting.review.Base {
		if fitsBase, fitsCache := c.fitsOf(waiting.review, waiting.promoted); base && !fitsBase || !base && !fitsCache {
			return result, c.refusedFor(waiting.review, base)
		}
	}
	s := c.claim(choices.ID)
	if s == nil {
		return result, noReview()
	}
	c.holdAs(s.arrival, base)
	// What it holds that nothing else has is what the cache grows by: it was
	// counted when it came, but would be gone without it.
	c.mu.Lock()
	before := c.bytes
	for digest, size := range s.arrival.brought {
		if b := c.blobs[digest]; b != nil && b.users == 1 {
			before -= size
		}
	}
	c.mu.Unlock()
	defer func() {
		c.release(s.arrival)
		c.mu.Lock()
		result.Bytes = max(0, c.bytes-before)
		c.mu.Unlock()
	}()
	all := choices.Default == api.ConflictsTake
	// It goes on if who asked goes away: half of it would be of no use.
	result, err = c.settle(c.ctx, s.arrival, func(key string) bool { return take[key] || all && !keep[key] })
	result.Local = s.review.Local
	return result, err
}

// dropReview lets go of the import that waits.
func (c *cache) dropReview(id string) error {
	s := c.claim(id)
	if s == nil {
		return noReview()
	}
	c.release(s.arrival)
	c.logf("cache: the import that waited to be reviewed has been discarded")
	return nil
}

// reviewTexts are both files of a conflict, if they are text.
func (c *cache) reviewTexts(id, key string) (api.ReviewTexts, error) {
	s := c.waiting()
	if s == nil || s.review.ID != id {
		return api.ReviewTexts{}, noReview()
	}
	f, ok := s.byKey[key]
	if !ok {
		return api.ReviewTexts{}, invalidRequest("the import has no such file that is here with other content")
	}
	notText := &api.Error{Code: api.CodeNotText, Message: "the files cannot be compared as text"}
	if !f.Text {
		return api.ReviewTexts{}, notText
	}
	read := func(v api.FileVersion) (string, bool) {
		data, err := os.ReadFile(c.blobPath(v.SHA256))
		if err != nil || int64(len(data)) != v.Size || !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
			return "", false
		}
		return string(data), true
	}
	here, ok := read(f.Here)
	if !ok {
		return api.ReviewTexts{}, notText
	}
	brought, ok := read(f.Import)
	if !ok {
		return api.ReviewTexts{}, notText
	}
	return api.ReviewTexts{Key: key, Here: here, Import: brought}, nil
}

// textual: files of this kind are usually text.
func textual(key string) bool {
	lower := strings.ToLower(key)
	for _, end := range []string{".pom", ".mod", ".info", ".xml", ".json", ".module", ".metadata", ".txt", ".md", ".properties", ".sha1", ".sha256", ".sha512", ".md5", ".asc", ".toml", ".cfg"} {
		if strings.HasSuffix(lower, end) {
			return true
		}
	}
	return false
}
