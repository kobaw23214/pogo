package webdeps

import (
	"archive/tar"
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	api "github.com/yosukeno/pogo/webdeps"
)

// An exported cache is a tar stream:
//
//	pogo-web-deps.json   what it is
//	blobs/<sha256>       content, each once
//	entries.jsonl        the entries, one in a line; it comes last, so that a
//	                     stream that was cut off has none
//
// An entry says nothing about the repository it came from, and one that an
// importing proxy has is asked whether things are current before they are given
// out. But what a repository said is as it said it, with the places of files.

const (
	exportManifest = "pogo-web-deps.json"
	exportEntries  = "entries.jsonl"
	exportBlobs    = "blobs/"
	exportFormat   = "pogo-web-deps-cache"
	exportVersion  = 1

	maxEntriesFile = 1 << 30
)

type manifest struct {
	Format  string     `json:"format"`
	Version int        `json:"version"`
	Kinds   []api.Kind `json:"kinds"`
	Blobs   int        `json:"blobs"`
	Bytes   int64      `json:"bytes"` // of all blobs
	Created time.Time  `json:"created"`
}

func invalidArchive(format string, args ...any) *api.Error {
	return &api.Error{Code: api.CodeInvalidArchive, Message: fmt.Sprintf(format, args...)}
}

// exportPlan is what an export has. What is removed meanwhile is missing in it.
type exportPlan struct {
	names []string
	about manifest
}

func (c *cache) planExport(ctx context.Context, kinds []api.Kind, scope string) (exportPlan, error) {
	select {
	case <-c.counted:
	case <-ctx.Done():
		return exportPlan{}, ctx.Err()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	plan := exportPlan{about: manifest{Format: exportFormat, Version: exportVersion, Kinds: kinds, Created: c.now().UTC()}}
	seen := map[string]bool{}
	for name, h := range c.entries {
		if !slices.Contains(kinds, h.kind) || scope != "" && !inScope(h.base, scope) {
			continue
		}
		plan.names = append(plan.names, name)
		if !seen[h.digest] {
			seen[h.digest] = true
			plan.about.Blobs++
			plan.about.Bytes += h.size
		}
	}
	slices.Sort(plan.names)
	return plan, nil
}

// planNames is an export of these entries, of those that are there.
func (c *cache) planNames(ctx context.Context, names []string) (exportPlan, error) {
	select {
	case <-c.counted:
	case <-ctx.Done():
		return exportPlan{}, ctx.Err()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	plan := exportPlan{about: manifest{Format: exportFormat, Version: exportVersion, Kinds: api.Kinds, Created: c.now().UTC()}}
	seen := map[string]bool{}
	for _, name := range names {
		h := c.entries[name]
		if h == nil {
			continue
		}
		plan.names = append(plan.names, name)
		if !seen[h.digest] {
			seen[h.digest] = true
			plan.about.Blobs++
			plan.about.Bytes += h.size
		}
	}
	slices.Sort(plan.names)
	return plan, nil
}

// export writes what a plan has. After an error the stream is of no use.
func (c *cache) export(ctx context.Context, w io.Writer, plan exportPlan) error {
	list, err := os.CreateTemp(c.dir+"/new", "export-*")
	if err != nil {
		return err
	}
	defer os.Remove(list.Name())
	defer list.Close()
	lines := bufio.NewWriter(list)
	out := tar.NewWriter(w)
	about, _ := json.Marshal(plan.about)
	if err := writeMember(out, exportManifest, int64(len(about)), strings.NewReader(string(about))); err != nil {
		return err
	}
	written := map[string]bool{} // whether there is such content
	for _, name := range plan.names {
		if err := ctx.Err(); err != nil {
			return err
		}
		e, _, err := c.readEntry(name)
		if err != nil {
			continue
		}
		has, known := written[e.Digest]
		if !known {
			if has, err = c.exportBlob(out, e); err != nil {
				return err
			}
			written[e.Digest] = has
		}
		if !has {
			continue
		}
		e.Origin, e.ETag, e.Modified, e.Base = "", "", "", false
		line, _ := json.Marshal(e)
		if _, err := lines.Write(append(line, '\n')); err != nil {
			return err
		}
	}
	if err := lines.Flush(); err != nil {
		return err
	}
	size, err := list.Seek(0, io.SeekCurrent)
	if err != nil {
		return err
	}
	if _, err := list.Seek(0, io.SeekStart); err != nil {
		return err
	}
	if err := writeMember(out, exportEntries, size, list); err != nil {
		return err
	}
	return out.Close()
}

func writeMember(out *tar.Writer, name string, size int64, content io.Reader) error {
	if err := out.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: name, Size: size, Mode: 0o600, Format: tar.FormatPAX}); err != nil {
		return err
	}
	_, err := io.Copy(out, content)
	return err
}

// exportBlob looks at what it writes: content that is damaged is not passed on.
func (c *cache) exportBlob(out *tar.Writer, e entry) (bool, error) {
	f, err := os.Open(c.blobPath(e.Digest))
	if err != nil {
		return false, nil
	}
	defer f.Close()
	if info, err := f.Stat(); err != nil || info.Size() != e.Size {
		return false, nil
	}
	h := sha256.New()
	if err := writeMember(out, exportBlobs+e.Digest, e.Size, io.TeeReader(f, h)); err != nil {
		return false, err
	}
	if hex.EncodeToString(h.Sum(nil)) != e.Digest {
		c.discard(e.Digest)
		return false, errors.New("something in the cache was damaged, and has been removed: export again")
	}
	return true, nil
}

// An arrival is an archive that has been read and found sound. Its content is
// held, and its entries are in a file, until it is let go.
type arrival struct {
	about   manifest
	brought map[string]int64 // content, by digest
	list    *os.File         // of entries
	base    bool             // its content is held as the base library's
	// local: it is a local repository, of which this was made (local.go). Its
	// lists of versions have only what it has, and are merged with those here.
	local *api.LocalSummary
}

// takeIn adds what an export, or a local repository, has, if all of it is
// sound; or, if the options say so, keeps it until an administrator has chosen
// what to take of it.
func (c *cache) takeIn(ctx context.Context, r io.Reader, options api.ImportOptions) (result api.ImportResult, err error) {
	if !c.importing.TryLock() {
		return result, &api.Error{Code: api.CodeBusy, Message: "another import is under way"}
	}
	defer c.importing.Unlock()
	if c.waiting() != nil {
		return result, &api.Error{Code: api.CodeReviewWaiting, Message: "an import waits to be reviewed: commit or discard it first"}
	}
	select {
	case <-c.counted:
	case <-ctx.Done():
		return result, ctx.Err()
	}
	c.mu.Lock()
	before := c.bytes
	c.mu.Unlock()
	in, first, err := openArchive(ctx, r)
	if err != nil {
		return result, err
	}
	// An export begins with what it is; anything else may be a local repository.
	var a *arrival
	if first.Name == exportManifest {
		a, err = c.receive(ctx, in, first, options)
	} else {
		a, err = c.receiveLocal(ctx, in, first, options)
	}
	if err != nil {
		return result, err
	}
	if options.Conflicts == api.ConflictsReview || options.Summary {
		review, err := c.stage(a, options)
		if err != nil {
			c.release(a)
			return result, err
		}
		result.Review, result.Local = &review, review.Local
		return result, nil
	}
	defer func() {
		c.release(a)
		c.mu.Lock()
		result.Bytes = max(0, c.bytes-before)
		c.mu.Unlock()
	}()
	take := options.Conflicts == api.ConflictsTake
	// Once all of it has been read it is put in place, also if who sent it has
	// gone meanwhile: half of it would be of no use.
	result, err = c.settle(c.ctx, a, func(string) bool { return take })
	result.Local = a.local
	return result, err
}

// receive reads an export, and holds what it has if all of it is sound.
// Nothing in it is taken for a path: content goes where its own hash says, and
// an entry where the hash of its name says, if it is a name that a request could
// have made.
func (c *cache) receive(ctx context.Context, in archive, first *tar.Header, options api.ImportOptions) (_ *arrival, err error) {
	about, err := c.readManifest(in.Reader, first)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		return nil, err
	}
	// Held as the base library's: what goes into it, and what waits for a
	// summary, which says where it fits once it is read (stage).
	base := options.Base || options.Summary
	// The base library is not within the limit of bytes. Entries of both are
	// within one number, which keeps what is in memory within what it was made
	// for.
	if about.Bytes > c.limit && !base {
		return nil, &api.Error{
			Code:    api.CodeCacheLimit,
			Message: fmt.Sprintf("the archive has %d MiB, and the cache takes %d MiB", about.Bytes>>20, c.limit>>20),
			Details: map[string]string{"archive_bytes": fmt.Sprint(about.Bytes), "limit_bytes": fmt.Sprint(c.limit)},
		}
	}
	c.mu.Lock()
	bases := c.baseEntries
	c.mu.Unlock()
	if about.Blobs > c.most || options.Base && !options.Summary && bases+about.Blobs > c.most {
		return nil, &api.Error{
			Code:    api.CodeCacheLimit,
			Message: fmt.Sprintf("the archive has %d things, and the cache takes %d, of which the base library has %d", about.Blobs, c.most, bases),
			Details: map[string]string{"archive_blobs": fmt.Sprint(about.Blobs), "most_entries": fmt.Sprint(c.most), "base_entries": fmt.Sprint(bases)},
		}
	}
	if !c.room(about.Bytes) {
		return nil, &api.Error{Code: api.CodeCacheLimit, Message: "there is not enough room on the disk"}
	}
	// Content stays, although nothing refers to it yet, until it is let go.
	a := &arrival{about: about, brought: map[string]int64{}, base: base}
	defer func() {
		if err != nil {
			c.release(a)
		}
	}()
	var sum int64
	for a.list == nil {
		header, err := in.Next()
		if err != nil {
			return nil, unreadable(ctx, err)
		}
		if header.Typeflag != tar.TypeReg {
			return nil, invalidArchive("there is something else than files in the archive")
		}
		if header.Name == exportEntries {
			if a.list, err = c.readList(in, header.Size); err != nil {
				return nil, unreadable(ctx, err)
			}
			break
		}
		digest, ok := strings.CutPrefix(header.Name, exportBlobs)
		if !ok || !digestName.MatchString(digest) {
			return nil, invalidArchive("there is something in the archive that does not belong there")
		}
		if _, twice := a.brought[digest]; twice {
			return nil, invalidArchive("there is something in the archive twice")
		}
		// An export leaves out what was removed meanwhile, but brings no more.
		if len(a.brought) >= about.Blobs {
			return nil, invalidArchive("there is more in the archive than it says")
		}
		if sum += header.Size; sum > about.Bytes || header.Size < 0 {
			return nil, invalidArchive("there is more in the archive than it says")
		}
		if err := c.takeBlob(in, digest, header.Size, base); err != nil {
			return nil, unreadable(ctx, err)
		}
		a.brought[digest] = header.Size
	}
	if _, err := in.Next(); err != io.EOF {
		return nil, invalidArchive("there is more in the archive than there should be")
	}
	if err := in.end(); err != nil {
		return nil, unreadable(ctx, err)
	}
	// All of them before any is put in its place.
	if err := a.entries(func(entry) error { return ctx.Err() }); err != nil {
		return nil, unreadable(ctx, err)
	}
	if c.durable {
		syncDisks()
	}
	return a, nil
}

// entries visits an arrival's entries.
func (a *arrival) entries(visit func(entry) error) error {
	if _, err := a.list.Seek(0, io.SeekStart); err != nil {
		return err
	}
	lines := bufio.NewReaderSize(a.list, 64<<10)
	for {
		line, err := lines.ReadSlice('\n')
		if err == io.EOF && len(line) == 0 {
			return nil
		}
		if err != nil {
			return invalidArchive("an entry of the archive cannot be read")
		}
		e, err := checkedEntry(line, a.brought)
		if err != nil {
			return err
		}
		if err := visit(e); err != nil {
			return err
		}
	}
}

// release lets go of what an arrival holds: what no entry has is removed.
func (c *cache) release(a *arrival) {
	c.mu.Lock()
	for digest := range a.brought {
		c.unuseLocked(digest, a.base)
	}
	c.mu.Unlock()
	if a.list != nil {
		a.list.Close()
		_ = os.Remove(a.list.Name())
	}
}

// settle puts an arrival's entries in their places: the files first, so that
// the lists of versions that are merged afterwards know which file of each
// version is here. Of a file that is here with other content, take says
// whether the import's is taken.
func (c *cache) settle(ctx context.Context, a *arrival, take func(key string) bool) (api.ImportResult, error) {
	var result api.ImportResult
	now := c.now().UTC()
	s := settling{arrival: a, take: take, sides: map[string][2]string{}}
	for _, files := range []bool{true, false} {
		err := a.entries(func(e entry) error {
			if e.Fixed != files {
				return nil
			}
			if e.Fetched.After(now) {
				e.Fetched = now
			}
			return c.takeEntry(ctx, e, &result, &s)
		})
		if err != nil {
			return result, unreadable(ctx, err)
		}
	}
	if c.durable {
		syncDisks()
	}
	return result, nil
}

// settling is what an arrival's entries are put in place with.
type settling struct {
	*arrival
	take func(key string) bool
	// sides are, of the files of npm and PyPI that the import has, its content
	// and the content that was here before.
	sides map[string][2]string
}

// theirs says whether a version that a list of the import has, and that is not
// the same in the one here, is the one to keep: whether the file that it
// stands for is the import's.
func (c *cache) theirs(s *settling, fileKey string, broughtNewer bool) bool {
	now := c.digestOf(fileKey)
	sides, brought := s.sides[fileKey]
	switch {
	case now == "" || brought && sides[0] == sides[1]:
		return broughtNewer
	case brought:
		return now == sides[0]
	}
	return false
}

// digestOf is the content of an entry that is here, or "".
func (c *cache) digestOf(key string) string {
	e, _, err := c.readEntry(entryName(key))
	if err != nil {
		return ""
	}
	if _, err := os.Stat(c.blobPath(e.Digest)); err != nil {
		return ""
	}
	return e.Digest
}

// unreadable is what an error means that came up while reading an archive.
func unreadable(ctx context.Context, err error) error {
	var known *api.Error
	switch {
	case errors.As(err, &known):
		return err
	case ctx.Err() != nil:
		return ctx.Err()
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		return invalidArchive("the archive has been cut off")
	case errors.Is(err, tar.ErrHeader), errors.Is(err, tar.ErrFieldTooLong), errors.Is(err, tar.ErrInsecurePath):
		return invalidArchive("this is not an exported cache")
	case damagedStream(err):
		return invalidArchive("the archive has been damaged")
	case full(err):
		return &api.Error{Code: api.CodeCacheLimit, Message: "there is not enough room on the disk"}
	}
	return err
}

func (c *cache) readManifest(in *tar.Reader, header *tar.Header) (manifest, error) {
	var about manifest
	if header.Typeflag != tar.TypeReg || header.Name != exportManifest || header.Size > 64<<10 {
		return about, invalidArchive("this is not an exported cache")
	}
	if json.NewDecoder(in).Decode(&about) != nil || about.Format != exportFormat || about.Blobs < 0 || about.Bytes < 0 {
		return about, invalidArchive("this is not an exported cache")
	}
	if about.Version != exportVersion {
		return about, invalidArchive("the archive is of version %d, and this reads version %d", about.Version, exportVersion)
	}
	return about, nil
}

func (c *cache) readList(in io.Reader, size int64) (*os.File, error) {
	if size > maxEntriesFile {
		return nil, invalidArchive("the archive has too many entries")
	}
	list, err := os.CreateTemp(c.dir+"/new", "import-*")
	if err != nil {
		return nil, err
	}
	if _, err := io.Copy(list, in); err != nil {
		list.Close()
		_ = os.Remove(list.Name())
		return nil, err
	}
	return list, nil
}

// takeBlob makes a member a blob if it is what its name says, and holds it.
func (c *cache) takeBlob(in io.Reader, digest string, size int64, base bool) error {
	part, err := c.create()
	if err != nil {
		return err
	}
	defer part.drop()
	if _, err := io.Copy(part, in); err != nil {
		return err
	}
	if part.size != size || part.digest() != digest {
		return invalidArchive("something in the archive is not what it should be: it has been damaged or changed")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.adoptLocked(part); err != nil {
		return err
	}
	c.useLocked(digest, size, base)
	return nil
}

// checkedEntry is an entry that a request could have made, of content that the
// archive has.
func checkedEntry(line []byte, brought map[string]int64) (entry, error) {
	var e entry
	decoder := json.NewDecoder(strings.NewReader(string(line)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&e); err != nil {
		return e, invalidArchive("an entry of the archive cannot be read")
	}
	kind, name, _ := strings.Cut(e.Key, "/")
	repository, known := repositories[api.Kind(kind)]
	size, has := brought[e.Digest]
	if !known || len(e.Key) > maxPath || !repository.valid(name, e) || !has || size != e.Size || e.Origin != "" || e.ETag != "" || e.Modified != "" {
		return e, invalidArchive("there is an entry in the archive that does not belong there")
	}
	return e, nil
}

// takeEntry puts an entry in its place, unless what is here is better. Of a
// file that is here with other content the one here stays, unless the
// settling's take says otherwise. An entry of the base library stays there, and
// a list of versions of it gets those of both, as does one that a local
// repository's list is of: that has only what the repository has.
func (c *cache) takeEntry(ctx context.Context, e entry, result *api.ImportResult, s *settling) error {
	old, _, err := c.readEntry(entryName(e.Key))
	if err == nil {
		_, err = os.Stat(c.blobPath(old.Digest))
	}
	e.Base = s.base || err == nil && old.Base
	if e.Base {
		result.Base++
	}
	if e.Fixed && (strings.HasPrefix(e.Key, "npm/file/") || strings.HasPrefix(e.Key, "pypi/file/")) {
		here := ""
		if err == nil {
			here = old.Digest
		}
		s.sides[e.Key] = [2]string{e.Digest, here}
	}
	switch {
	case err != nil:
		result.Added++
		return c.place(e)
	case old.Digest == e.Digest:
		result.Present++
		return c.promote(old, e.Base)
	case e.Fixed:
		if s.take(e.Key) {
			result.Took++
			return c.place(e)
		}
		// It should be the same. Who brought the archive may want to know.
		result.Kept++
		return c.promote(old, e.Base)
	case e.Base || s.local != nil:
		return c.merge(ctx, old, e, result, s)
	case !old.Fetched.Before(e.Fetched):
		result.Present++
		return nil
	}
	result.Added++
	return c.place(e)
}

// place puts an entry in its place. Its content is there, and held.
func (c *cache) place(e entry) error {
	written, err := c.write(e, false)
	if err != nil {
		return err
	}
	defer os.Remove(written)
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.placeLocked(written, e)
}

// promote puts an entry that is here in the base library, if it is to be there.
func (c *cache) promote(old entry, base bool) error {
	if !base || old.Base {
		return nil
	}
	old.Base = true
	written, err := c.write(old, false)
	if err != nil {
		return err
	}
	defer os.Remove(written)
	c.mu.Lock()
	defer c.mu.Unlock()
	if now, _, err := c.readEntry(entryName(old.Key)); err != nil || now.Digest != old.Digest {
		return nil // it has changed meanwhile
	}
	return c.placeLocked(written, old)
}

// merge makes a document what both have: of a list of versions, the versions of
// both; of another document, the newer one. A local repository's lists were
// made here of what it has: where both say something of the same file, what
// is said here stays, unless the file is the import's now.
func (c *cache) merge(ctx context.Context, old, e entry, result *api.ImportResult, s *settling) error {
	broughtNewer := e.Fetched.After(old.Fetched) && s.local == nil
	doc, outcome, err := c.mergeContent(ctx, old, e, func(fileKey string) bool { return c.theirs(s, fileKey, broughtNewer) })
	if err != nil {
		return err
	}
	if outcome == notMerged {
		outcome = asImport
		if !broughtNewer {
			outcome = asHere
		}
	}
	switch outcome {
	case asHere:
		result.Present++
		return c.promote(old, e.Base)
	case asImport:
		result.Added++
		e.Fetched = later(old.Fetched, e.Fetched)
		return c.place(e)
	}
	p, err := c.create()
	if err != nil {
		return err
	}
	defer p.drop()
	if _, err := p.Write(doc); err != nil {
		return err
	}
	media := old.Media
	if broughtNewer {
		media = e.Media
	}
	// Of nothing that a repository said as it is: it is asked again when it can be.
	if _, err := c.keep(p, entry{Key: e.Key, Media: media, Fetched: later(old.Fetched, e.Fetched), Base: e.Base}); err != nil {
		return err
	}
	result.Merged++
	return nil
}

// mergeContent reads both documents, if they are small enough to be merged in
// memory, and merges them.
func (c *cache) mergeContent(ctx context.Context, old, e entry, theirs func(string) bool) ([]byte, mergeOutcome, error) {
	if old.Size > maxMerged || e.Size > maxMerged {
		return nil, notMerged, nil
	}
	if c.memory != nil {
		release, err := c.memory.take(ctx, mergeMemory(old.Size+e.Size))
		if errors.Is(err, errTooLarge) {
			return nil, notMerged, nil
		}
		if err != nil {
			return nil, notMerged, err
		}
		defer release()
	}
	have, err := os.ReadFile(c.blobPath(old.Digest))
	if err != nil {
		return nil, notMerged, nil
	}
	brought, err := os.ReadFile(c.blobPath(e.Digest))
	if err != nil {
		return nil, notMerged, err
	}
	doc, outcome := mergeDocuments(e.Key, have, brought, e.Fetched.After(old.Fetched), theirs)
	return doc, outcome, nil
}

func later(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

// ctxReader ends with its context.
type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (r ctxReader) Read(data []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(data)
}
