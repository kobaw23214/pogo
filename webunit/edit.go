package webunit

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/yosukeno/pogo/diff"
	"github.com/yosukeno/pogo/webservice"
)

// Edit is what a person changed in the panel: files put in, files taken out.
type Edit struct {
	// Base is the version the person was looking at. It must still be the
	// newest one.
	Base   int
	Note   string
	Put    []EditedFile
	Delete []string
	// Label is what the new version is called, empty for the next one of the day.
	Label string
	By    string
}

// EditedFile is a file as it is to be. Exec nil keeps whether it is
// executable.
type EditedFile struct {
	Path    string
	Content []byte
	Exec    *bool
}

const (
	maxEditFiles = 500
	// MaxEditBytes is how much one edit may hold.
	MaxEditBytes = 8 << 20
)

// Edit stores a changed version. The one in use stays in use.
func (s *Store) Edit(ctx context.Context, owner, id string, e Edit) (Version, error) {
	u, err := s.unit(ctx, owner, id)
	if err != nil {
		return Version{}, err
	}
	note, err := cleanNote(e.Note)
	if err != nil {
		return Version{}, err
	}
	if u.Last == 0 {
		return Version{}, fail(CodeNoSource, "no source of this service is stored; import a package first")
	}
	if e.Base != u.Last {
		return Version{}, s.stale(ctx, u, e.Base)
	}
	release, now, newest, err := s.holdNewest(ctx, u.ID, e.Base)
	if err != nil {
		return Version{}, err
	}
	if !newest {
		return Version{}, s.stale(ctx, now, e.Base)
	}
	defer release()
	if n := len(e.Put) + len(e.Delete); n == 0 || n > maxEditFiles {
		return Version{}, fail(CodeInvalidArgument, "change at least one file, and at most "+strconv.Itoa(maxEditFiles)+" at a time")
	}
	base, err := s.version(ctx, u.ID, e.Base)
	if err != nil {
		return Version{}, err
	}
	old, err := s.tree(ctx, base)
	if err != nil {
		return Version{}, err
	}
	files, err := s.objects.stage()
	if err != nil {
		return Version{}, err
	}
	defer files.close()
	put, remove, seen, total := []File{}, []string{}, map[string]bool{}, 0
	for _, f := range e.Put {
		path, err := editedPath(f.Path)
		if err != nil {
			return Version{}, err
		}
		if seen[path] {
			return Version{}, fail(CodeInvalidArgument, path+" is changed twice")
		}
		seen[path] = true
		if total += len(f.Content); total > MaxEditBytes {
			return Version{}, failWith(CodeInvalidArgument, "the changed files are larger than "+size(MaxEditBytes)+" together", map[string]any{"limit": MaxEditBytes})
		}
		file, err := files.put(ctx, path, f.Content, s.now())
		if err != nil {
			return Version{}, err
		}
		was, existed := old.Find(path)
		switch {
		case f.Exec != nil:
			file.Exec = *f.Exec
		case existed:
			file.Exec = was.Exec
		default:
			file.Exec = bytes.HasPrefix(f.Content, []byte("#!"))
		}
		if existed && was.Hash == file.Hash && was.Exec == file.Exec {
			continue // saved as it was; its time stays
		}
		put = append(put, file)
	}
	for _, name := range e.Delete {
		path, err := editedPath(name)
		if err != nil {
			return Version{}, err
		}
		if _, existed := old.Find(path); !existed || seen[path] {
			return Version{}, fail(CodeInvalidArgument, path+" is not a file of "+base.Label)
		}
		seen[path] = true
		remove = append(remove, path)
	}
	tree := old.With(put, remove...)
	if len(Compare(old, tree)) == 0 {
		return Version{}, fail(CodeNoChanges, "nothing was changed")
	}
	if err = s.checkTree(tree); err != nil {
		return Version{}, err
	}
	m, err := s.manifestOf(tree, files)
	if err != nil {
		return Version{}, err
	}
	number, err := s.addVersion(ctx, owner, id, e.Base, newVersion{tree: tree, manifest: m, base: e.Base, source: SourceEdit, note: note, label: e.Label, by: e.By, against: old, held: []func(){release}}, files, nil)
	var refused *webservice.Error
	if errors.As(err, &refused) && refused.Code == CodeVersionStale {
		if u, err = s.unit(ctx, owner, id); err != nil {
			return Version{}, err
		}
		return Version{}, s.stale(ctx, u, e.Base)
	}
	if err != nil {
		return Version{}, err
	}
	return s.version(ctx, u.ID, number)
}

// Copy is an earlier version to be stored again as the newest one.
type Copy struct {
	// Base is the newest version the person was looking at; zero takes any.
	Base int
	// Note is what the new version says of itself; nil says which version it is
	// a copy of.
	Note *string
	// Label is what the new version is called, empty for the next one of the day.
	Label string
	By    string
}

// Copy stores what a version holds as the newest version, to go on from. It is
// not put into use. What was built of it comes along, as long as it is kept.
func (s *Store) Copy(ctx context.Context, owner, id string, number int, c Copy) (Version, error) {
	u, err := s.unit(ctx, owner, id)
	if err != nil {
		return Version{}, err
	}
	if c.Base != 0 && c.Base != u.Last {
		return Version{}, s.stale(ctx, u, c.Base)
	}
	// Whole until the copy is stored, which has its files then, and so is the
	// newest it is compared with.
	unpin, err := s.pin(ctx, u.ID, number)
	if err != nil {
		return Version{}, err
	}
	defer unpin()
	release, now, newest, err := s.holdNewest(ctx, u.ID, u.Last)
	if err != nil {
		return Version{}, err
	}
	if !newest {
		return Version{}, s.stale(ctx, now, u.Last)
	}
	defer release()
	v, err := s.whole(ctx, u, number)
	if err != nil {
		return Version{}, err
	}
	note := fmt.Sprintf("以 %s 为准", v.Label)
	if c.Note != nil {
		if note, err = cleanNote(*c.Note); err != nil {
			return Version{}, err
		}
	}
	latest, err := s.version(ctx, u.ID, u.Last)
	if err != nil {
		return Version{}, err
	}
	if v.Digest == latest.Digest {
		return Version{}, failWith(CodeNoChanges, fmt.Sprintf("%s holds what the newest version, %s, holds", v.Label, latest.Label), map[string]any{"version_label": v.Label, "latest_label": latest.Label})
	}
	tree, err := s.tree(ctx, v)
	if err != nil {
		return Version{}, err
	}
	old, err := s.tree(ctx, latest)
	if err != nil {
		return Version{}, err
	}
	result := v.Result
	copied, err := s.addVersion(ctx, owner, id, u.Last, newVersion{tree: tree, manifest: v.Manifest, base: u.Last, source: SourceCopy, note: note, label: c.Label, by: c.By, against: old, held: []func(){unpin, release}}, nil, func(tx *sql.Tx, copied int, _ time.Time) error {
		if result == nil {
			return nil
		}
		_, err := tx.Exec("UPDATE versions SET build_id=?, result_digest=?, result_entry=? WHERE unit=? AND number=?", result.BuildID, result.Digest, result.Entry, u.ID, copied)
		return err
	})
	if codeOf(err) == CodeVersionStale {
		if u, err = s.unit(ctx, owner, id); err != nil {
			return Version{}, err
		}
		return Version{}, s.stale(ctx, u, c.Base)
	}
	if err != nil {
		return Version{}, err
	}
	return s.version(ctx, u.ID, copied)
}

// editedPath is a path a person may put a file at: one a package could have it
// at as well, and that is not left out of versions.
func editedPath(name string) (string, error) {
	path, problem := checkPath(name)
	if problem != nil {
		return "", failWith(CodeInvalidArgument, problem.File+": "+problem.Message, map[string]any{"file": problem.File, "reason": problem.Code})
	}
	if path == "." || strings.HasSuffix(name, "/") {
		return "", fail(CodeInvalidArgument, "name a file, not a directory")
	}
	if part, why := skipPath(path, false); why != "" {
		return "", failWith(CodeInvalidArgument, part+" is never part of a version ("+why+")", map[string]any{"file": part, "reason": why})
	}
	return path, nil
}

// stale says what happened since the version an edit was made from.
func (s *Store) stale(ctx context.Context, u Unit, base int) error {
	details, err := s.changedSince(ctx, u, base)
	if err != nil {
		return err
	}
	labels, err := s.labels(ctx, u.ID)
	if err != nil {
		return err
	}
	return staleVersion(labels, base, u.Last, details)
}

// changedSince is which files were changed since the version an edit was made
// from, as the details of its refusal have them. Of one that keeps only its
// record, or only its name, no files are known: changed is empty then, and
// base_kept says why (records.go), so that it is not read as "nothing that was
// changed here".
func (s *Store) changedSince(ctx context.Context, u Unit, base int) (map[string]any, error) {
	details := map[string]any{}
	changed := []string{}
	from, err := s.version(ctx, u.ID, base)
	switch {
	case err == nil:
		to, err := s.version(ctx, u.ID, u.Last)
		if err != nil {
			return nil, err
		}
		changes, err := s.changes(ctx, from, to)
		if err != nil {
			return nil, err
		}
		for _, change := range changes {
			changed = append(changed, change.Path)
		}
	case codeOf(err) == CodeNotFound:
		if e, err := s.entry(ctx, u, base); err == nil && e.Keeps != KeepsFiles {
			details["base_kept"] = e.Keeps
		}
	}
	details["changed"] = changed
	return details, nil
}

// staleVersion refuses what was made from a version that is not the newest
// any more. Its message says what changed since cannot be told where
// base_kept is among the details.
func staleVersion(labels Labels, base, latest int, details map[string]any) error {
	details["base"], details["latest"], details["base_label"], details["latest_label"] = base, latest, labels.Of(base), labels.Of(latest)
	message := fmt.Sprintf("%s is not the newest version any more: there is %s. Start from that one", labels.Of(base), labels.Of(latest))
	switch details["base_kept"] {
	case KeepsRecord:
		message += fmt.Sprintf(". Only the record of %s is kept: which files were changed since cannot be told", labels.Of(base))
	case KeepsName:
		message += fmt.Sprintf(". %s was dropped before records were kept: which files were changed since cannot be told", labels.Of(base))
	}
	return failWith(CodeVersionStale, message, details)
}

// checkTree holds a version to what a package is held to.
func (s *Store) checkTree(tree Tree) error {
	if len(tree) > s.limits.Files {
		return failWith(CodeInvalidArgument, fmt.Sprintf("a version can have at most %d files", s.limits.Files), map[string]any{"limit": s.limits.Files})
	}
	if total := tree.Bytes(); total > s.limits.UnpackedBytes {
		return failWith(CodeInvalidArgument, "a version can hold at most "+size(s.limits.UnpackedBytes), map[string]any{"limit": s.limits.UnpackedBytes})
	}
	// A file where another file's directory is. In order of path the two are
	// not next to each other: "a-b" comes between "a" and "a/b".
	files := map[string]bool{}
	for _, f := range tree {
		files[f.Path] = true
	}
	for _, f := range tree {
		for i, c := range f.Path {
			if c == '/' && files[f.Path[:i]] {
				return failWith(CodeInvalidArgument, f.Path[:i]+" is a file, so there can be no "+f.Path, map[string]any{"file": f.Path})
			}
		}
	}
	return nil
}

// manifestOf reads the manifest of a tree whose files are in the store or on
// their way there.
func (s *Store) manifestOf(tree Tree, from *staged) (Manifest, error) {
	f, ok := tree.Find(ManifestFile)
	if !ok {
		return Manifest{}, fail(CodeInvalidArgument, ManifestFile+" is missing: a service needs its manifest")
	}
	var data []byte
	var err error
	if from != nil && from.holds(f.Hash) {
		data, err = from.read(f.Hash, manifestBytes)
	} else {
		data, err = s.objects.read(f, manifestBytes)
	}
	if errors.Is(err, errTooMuch) {
		return Manifest{}, fail(CodeInvalidArgument, ManifestFile+" is larger than "+size(manifestBytes))
	}
	if err != nil {
		return Manifest{}, err
	}
	m, problems, _ := readManifest(data)
	if len(problems) > 0 {
		return Manifest{}, failWith(CodeInvalidArgument, ManifestFile+": "+problems[0].Message, map[string]any{"problems": problems})
	}
	return m, nil
}

// ---- reading versions ----

func (s *Store) changes(ctx context.Context, from, to Version) ([]Change, error) {
	base, err := s.tree(ctx, from)
	if err != nil {
		return nil, err
	}
	next, err := s.tree(ctx, to)
	if err != nil {
		return nil, err
	}
	return Compare(base, next), nil
}

const (
	// shownFile is how large a file can be to be shown, shownPatch how many
	// lines of a difference are.
	shownFile  = 1 << 20
	shownPatch = 5000
)

// FileContent is a file of a version, as far as it can be shown.
type FileContent struct {
	File    File
	Label   string // what the version is called
	Content string
	// Binary is set for a file that is not text, TooBig for one that is not
	// shown for its size. Neither has Content.
	Binary bool
	TooBig bool
}

// File reads one file of a version.
func (s *Store) File(ctx context.Context, owner, id string, number int, path string) (FileContent, error) {
	u, err := s.unit(ctx, owner, id)
	if err != nil {
		return FileContent{}, err
	}
	v, err := s.whole(ctx, u, number)
	if err != nil {
		return FileContent{}, err
	}
	tree, err := s.tree(ctx, v)
	if err != nil {
		return FileContent{}, err
	}
	f, ok := tree.Find(path)
	if !ok {
		return FileContent{}, fail(CodeNotFound, "this version has no such file")
	}
	text, binary, big, err := s.text(&f)
	return FileContent{File: f, Label: v.Label, Content: text, Binary: binary, TooBig: big}, err
}

func (s *Store) text(f *File) (text string, binary, big bool, err error) {
	switch {
	case f == nil:
		return "", false, false, nil
	case !f.Text:
		return "", true, false, nil
	case f.Size > shownFile:
		return "", false, true, nil
	}
	data, err := s.objects.read(*f, shownFile)
	if err != nil {
		return "", false, false, err
	}
	if !utf8.Valid(data) {
		return "", true, false, nil
	}
	return string(data), false, false, nil
}

// Files lists the files of a version.
func (s *Store) Files(ctx context.Context, owner, id string, number int) (Version, Tree, error) {
	u, err := s.unit(ctx, owner, id)
	if err != nil {
		return Version{}, nil, err
	}
	v, err := s.whole(ctx, u, number)
	if err != nil {
		return Version{}, nil, err
	}
	tree, err := s.tree(ctx, v)
	return v, tree, err
}

// Difference is what two versions have different, and with one path, how.
type Difference struct {
	Base    int
	Version int
	// What the two are called (label.go).
	BaseLabel, VersionLabel string
	Changes                 []Change
	// Patch is the unified difference of the one file that was asked for.
	Patch   string
	Added   int
	Removed int
	Binary  bool
	TooBig  bool
}

// Diff compares two versions. Base zero is the one the version was made from,
// or the one before it. With a path it also says what is different in that
// file.
func (s *Store) Diff(ctx context.Context, owner, id string, number, base int, path string) (Difference, error) {
	u, err := s.unit(ctx, owner, id)
	if err != nil {
		return Difference{}, err
	}
	v, err := s.whole(ctx, u, number)
	if err != nil {
		return Difference{}, err
	}
	if base == 0 {
		if base = v.Base; base == 0 {
			base = number - 1
		}
	}
	old := Tree{}
	if base > 0 {
		from, err := s.whole(ctx, u, base)
		if err != nil {
			return Difference{}, err
		}
		if old, err = s.tree(ctx, from); err != nil {
			return Difference{}, err
		}
	}
	next, err := s.tree(ctx, v)
	if err != nil {
		return Difference{}, err
	}
	labels, err := s.labels(ctx, u.ID)
	if err != nil {
		return Difference{}, err
	}
	d := Difference{Base: max(base, 0), Version: number, BaseLabel: labels.Of(base), VersionLabel: v.Label, Changes: Compare(old, next)}
	if path == "" {
		return d, nil
	}
	for _, change := range d.Changes {
		if change.Path != path {
			continue
		}
		d.Changes = []Change{change}
		before, binary, big, err := s.text(change.Old)
		if err != nil {
			return Difference{}, err
		}
		after, binaryNow, bigNow, err := s.text(change.New)
		if err != nil {
			return Difference{}, err
		}
		d.Binary, d.TooBig = binary || binaryNow, big || bigNow
		if d.Binary || d.TooBig {
			return d, nil
		}
		d.Added, d.Removed = diff.Stat(before, after)
		if d.Patch = diff.Unified(path, before, after, diff.DefaultContext); strings.Count(d.Patch, "\n") > shownPatch {
			d.Patch, d.TooBig = "", true
		}
		return d, nil
	}
	return Difference{}, fail(CodeNotFound, "this file is the same in both versions")
}
