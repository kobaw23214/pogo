package webunit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/yosukeno/pogo/webservice"
)

// A working copy is a version of a service in a folder of a conversation's
// workspace, for its Agent to change. Which version of which service it was is
// in its origin mark, as in a package's. The workspace is the Agent's to write,
// the mark in it as well: nothing is taken from a mark that the conversation
// could not do by naming the service, and no link in the workspace, or put
// there meanwhile, leads out of it.

// CodeCheckoutConflict: a checkout would overwrite something. Details:
// project_root, reason ("edited" or "not-a-copy"), based_on, changed, omitted.
const CodeCheckoutConflict = "CHECKOUT_CONFLICT"

// conflictFiles is how many changed files a conflict lists.
const conflictFiles = 50

// copyFolder is a folder of a workspace that can hold a working copy, as it is
// written: relative, and neither the workspace itself nor the platform's.
func copyFolder(name string) (string, error) {
	clean := path.Clean(strings.TrimSpace(name))
	if strings.TrimSpace(name) == "" || clean == "." || strings.ContainsAny(name, "\\\x00") || !fs.ValidPath(clean) || len(clean) > 512 {
		return "", webservice.Fail("INVALID_PROJECT_ROOT", "project_root must be a folder inside the workspace")
	}
	for _, part := range strings.Split(clean, "/") {
		if hiddenFromRun(part) {
			return "", webservice.Fail("INVALID_PROJECT_ROOT", "private directories cannot hold a working copy")
		}
	}
	return clean, nil
}

// CopyFolder is the folder a name of one comes to, as it is answered.
func CopyFolder(name string) string {
	clean, err := copyFolder(name)
	if err != nil {
		return name
	}
	return clean
}

// readMark reads the origin mark of a folder, nil when it has none.
func readMark(dir *os.Root) (*Origin, error) {
	if info, err := dir.Lstat(path.Dir(OriginFile)); err != nil || !info.IsDir() {
		return nil, nil
	}
	before, err := dir.Lstat(filepath.FromSlash(OriginFile))
	if errors.Is(err, os.ErrNotExist) || (err == nil && !before.Mode().IsRegular()) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	f, err := openPlain(dir, filepath.FromSlash(OriginFile))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if info, err := f.Stat(); err != nil || !info.Mode().IsRegular() || !os.SameFile(info, before) {
		return nil, err
	}
	data, err := io.ReadAll(io.LimitReader(f, originBytes+1))
	if err != nil || len(data) > originBytes {
		return nil, err
	}
	origin, err := parseOrigin(data)
	if err != nil {
		return nil, nil
	}
	return origin, nil
}

// layCopy writes a version's files beneath a folder of a workspace that is
// there for them.
func (s *Store) layCopy(ctx context.Context, root *os.Root, at string, tree Tree) error {
	return each(ctx, tree, func(f File) error { return s.layCopyFile(ctx, root, path.Join(at, f.Path), f) })
}

// layCopyFile writes one file, whole or not at all.
func (s *Store) layCopyFile(ctx context.Context, root *os.Root, name string, f File) error {
	if err := root.MkdirAll(filepath.FromSlash(path.Dir(name)), 0o755); err != nil {
		return err
	}
	mode := os.FileMode(0o644)
	if f.Exec {
		mode = 0o755
	}
	part := filepath.FromSlash(path.Join(path.Dir(name), copyPart+randomID("")))
	out, err := root.OpenFile(part, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	if err = s.objects.copyTo(ctx, out, f); err == nil {
		err = out.Chmod(mode)
	}
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = root.Chtimes(part, f.Time, f.Time)
	}
	if err == nil {
		err = root.Rename(part, filepath.FromSlash(name))
	}
	if err != nil {
		_ = root.Remove(part)
	}
	return err
}

// copyPart begins the names of what a checkout has not finished writing: names
// of the platform's own, which no listing shows and no version holds.
const copyPart = ".pogo-checkout-"

func writeMark(root *os.Root, at string, origin Origin) error {
	data, err := json.MarshalIndent(origin, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.FromSlash(path.Join(at, path.Dir(OriginFile)))
	if err = root.Mkdir(dir, 0o755); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	if info, err := root.Lstat(dir); err != nil || !info.IsDir() {
		return errors.Join(err, errNoProject)
	}
	part := filepath.Join(dir, copyPart+randomID(""))
	if err = root.WriteFile(part, append(data, '\n'), 0o644); err == nil {
		err = root.Rename(part, filepath.FromSlash(path.Join(at, OriginFile)))
	}
	if err != nil {
		_ = root.Remove(part)
	}
	return err
}

// remark has the mark of a working copy say that it is another version, where
// it still says what it did.
func remark(workspace, folder string, from, to Origin) error {
	opened, err := openProject(workspace, folder)
	if err != nil {
		return err
	}
	defer opened.Close()
	now, err := readMark(opened.dir)
	if err != nil || now == nil || now.Unit != from.Unit || now.Version != from.Version {
		return err
	}
	return writeMark(opened.dir, ".", to)
}

// mark is what a working copy of a version is marked with.
func (s *Store) mark(u Unit, number int, digest string) Origin {
	return Origin{Schema: 1, Unit: u.ID, Name: u.Name, Version: number, ExportedAt: s.now().UTC().Truncate(time.Second), Digest: "sha256:" + digest}
}

// checkedOut is what a checkout came to.
type checkedOut struct {
	folder  string
	version Version
	tree    Tree
}

func checkoutConflict(folder, reason, message string, basedOn int, changed []string) error {
	details := map[string]any{"project_root": folder, "reason": reason}
	if basedOn > 0 {
		details["based_on"] = basedOn
	}
	if len(changed) > 0 {
		details["changed"] = changed[:min(len(changed), conflictFiles)]
		if more := len(changed) - conflictFiles; more > 0 {
			details["omitted"] = more
		}
	}
	return failWith(CodeCheckoutConflict, message, details)
}

// checkout installs a new copy into an absent or empty directory. An existing
// copy is discovered and reused by the caller without rewriting its source.
func (s *Store) checkout(ctx context.Context, u Unit, workspace, folder string, number int) (checkedOut, error) {
	out := checkedOut{}
	var err error
	if out.folder, err = copyFolder(folder); err != nil {
		return out, err
	}
	if number == 0 {
		if number = u.Last; number == 0 {
			return out, fail(CodeNoSource, "no source of this service is stored; its owner has to import a package first")
		}
	}
	// Whole until its files are in the workspace.
	release, err := s.pin(ctx, u.ID, number)
	if err != nil {
		return out, err
	}
	defer release()
	if out.version, err = s.whole(ctx, u, number); err != nil {
		return out, err
	}
	if out.tree, err = s.tree(ctx, out.version); err != nil {
		return out, err
	}
	root, err := openWorkspace(workspace)
	if err != nil {
		return out, webservice.Fail("INVALID_PROJECT_ROOT", "the workspace cannot be opened")
	}
	defer root.Close()
	mark := s.mark(u, number, out.version.Digest)
	switch there, err := folderIs(root, out.folder); {
	case err != nil:
		return out, err
	case there == folderBlocked:
		return out, checkoutConflict(out.folder, "not-a-copy", "there is something else in the place of "+out.folder, 0, nil)
	case there == folderFree:
		return out, s.checkoutNew(ctx, root, out, mark)
	}
	return out, checkoutConflict(out.folder, "not-a-copy", out.folder+" already contains files; they have been left where they are", 0, nil)
}

// What a folder of a workspace is for a checkout.
const (
	folderFree    = iota // not there, or empty
	folderTaken          // a directory that is not empty
	folderBlocked        // not a directory, or beneath something that is not
)

func folderIs(root *os.Root, folder string) (int, error) {
	at := ""
	for _, part := range strings.Split(folder, "/") {
		at = path.Join(at, part)
		info, err := root.Lstat(filepath.FromSlash(at))
		if errors.Is(err, os.ErrNotExist) {
			return folderFree, nil
		}
		if err != nil {
			return 0, err
		}
		if !info.IsDir() {
			return folderBlocked, nil
		}
	}
	entries, err := fs.ReadDir(root.FS(), folder)
	if err != nil {
		return 0, err
	}
	if len(entries) > 0 {
		return folderTaken, nil
	}
	return folderFree, nil
}

// checkoutNew lays a version out beside the place it is for and moves it there
// when it is whole.
func (s *Store) checkoutNew(ctx context.Context, root *os.Root, out checkedOut, mark Origin) error {
	parent := path.Dir(out.folder)
	if err := root.MkdirAll(filepath.FromSlash(parent), 0o755); err != nil {
		return err
	}
	s.sweepCopies(root, parent)
	part := path.Join(parent, copyPart+randomID(""))
	if err := root.Mkdir(filepath.FromSlash(part), 0o755); err != nil {
		return err
	}
	err := s.layCopy(ctx, root, part, out.tree)
	if err == nil {
		err = writeMark(root, part, mark)
	}
	if err == nil {
		// Rename a directory directly: if a user creates a file or fills the
		// destination in the meantime, the filesystem refuses to replace it.
		err = installCopyDirectory(root, parent, path.Base(part), path.Base(out.folder))
	}
	if err != nil {
		_ = root.RemoveAll(filepath.FromSlash(part))
	}
	return err
}

// sweepCopies removes what a checkout that did not come to its end, as with the
// process, left in a directory.
func (s *Store) sweepCopies(root *os.Root, dir string) {
	entries, err := fs.ReadDir(root.FS(), dir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		info, err := entry.Info()
		if err == nil && strings.HasPrefix(entry.Name(), copyPart) && s.now().Sub(info.ModTime()) > copyTime {
			_ = root.RemoveAll(filepath.FromSlash(path.Join(dir, entry.Name())))
		}
	}
}

// copyTime is longer than any checkout takes.
const copyTime = 6 * time.Hour

// workingCopy is a working copy as it is read for a build or a proposal.
type workingCopy struct {
	folder   string
	mark     Origin
	manifest Manifest
}

// readCopy reads which service a folder is a working copy of, and its
// manifest. A service that is named as well must be that one.
func (s *Store) readCopy(workspace, folder, unit string) (workingCopy, error) {
	out := workingCopy{}
	var err error
	if out.folder, err = copyFolder(folder); err != nil {
		return out, err
	}
	opened, err := openProject(workspace, out.folder)
	if err != nil {
		return out, webservice.Fail("INVALID_PROJECT_ROOT", "there is no folder "+out.folder+" in the workspace")
	}
	defer opened.Close()
	dir := opened.dir
	mark, err := readMark(dir)
	if err != nil {
		return out, err
	}
	if mark == nil {
		return out, fail(CodeInvalidArgument, out.folder+" is not a working copy: check the service out first")
	}
	if unit != "" && unit != mark.Unit {
		return out, fail(CodeInvalidArgument, out.folder+" is a working copy of another service")
	}
	out.mark = *mark
	f, err := openPlain(dir, ManifestFile)
	if errors.Is(err, os.ErrNotExist) {
		return out, manifestInvalid([]Problem{{Code: "MANIFEST_INVALID", File: ManifestFile, Message: "the manifest is missing"}})
	}
	if err != nil {
		return out, err
	}
	defer f.Close()
	if info, err := f.Stat(); err != nil || !info.Mode().IsRegular() {
		return out, manifestInvalid([]Problem{{Code: "MANIFEST_INVALID", File: ManifestFile, Message: "the manifest is not a file"}})
	}
	data, err := io.ReadAll(io.LimitReader(f, manifestBytes+1))
	if err != nil {
		return out, err
	}
	m, problems, _ := readManifest(data)
	if len(problems) > 0 {
		return out, manifestInvalid(problems)
	}
	out.manifest = m
	return out, nil
}

// CodeManifestInvalid: Details["problems"] lists what is wrong with it.
const CodeManifestInvalid = "MANIFEST_INVALID"

func manifestInvalid(problems []Problem) error {
	return failWith(CodeManifestInvalid, fmt.Sprintf("%s: %s", ManifestFile, problems[0].Message), map[string]any{"problems": problems})
}
