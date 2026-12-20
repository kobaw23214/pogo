package webunit

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// The origin file is editable. Remember the chosen folder and its real base
// on the host. The file index contains no source bytes and permits an exact
// three-way path comparison after retention has removed the base version.
type copyBinding struct {
	folder, digest     string
	base, previousBase int
	previousDigest     string
	files              Tree
}

func (h *Host) lockWorkspace(ctx context.Context, workspace string) (func(), error) {
	if !filepath.IsAbs(workspace) {
		return nil, fail("INVALID_PROJECT_ROOT", "the workspace cannot be opened")
	}
	return h.copies.lock(ctx, filepath.Clean(workspace))
}

func (h *Host) binding(ctx context.Context, workspace, unit string) (*copyBinding, error) {
	var b copyBinding
	var files []byte
	err := h.db.QueryRowContext(ctx, "SELECT folder,base,digest,files,previous_base,previous_digest FROM workspace_copies WHERE workspace=? AND unit=?", filepath.Clean(workspace), unit).Scan(&b.folder, &b.base, &b.digest, &files, &b.previousBase, &b.previousDigest)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if json.Unmarshal(files, &b.files) != nil || "sha256:"+b.files.Digest() != b.digest {
		return nil, fail(CodeStoreDamaged, "the recorded working copy base is damaged")
	}
	return &b, nil
}

func markAt(workspace, folder string) (*Origin, error) {
	p, err := openProject(workspace, folder)
	if err != nil {
		return nil, err
	}
	defer p.Close()
	return readMark(p.dir)
}

func sameBase(mark *Origin, unit string, base int, digest string) bool {
	return mark != nil && mark.Unit == unit && mark.Version == base && mark.Digest == digest
}

func sharedFolderError(folder string) error {
	return checkoutConflict(folder, "shared-copy", "this service already has a working copy in "+folder+"; use that folder, or inspect another version in the service's version history", 0, nil)
}

// syncBinding validates the mark against its private record. A version commit
// can succeed just before a crash. Only its exact predecessor may be repaired.
func (h *Host) syncBinding(workspace string, u Unit, b *copyBinding) error {
	p, err := openProject(workspace, b.folder)
	if err != nil {
		return checkoutConflict(b.folder, "not-a-copy", "the recorded working copy is not an accessible folder", b.base, nil)
	}
	defer p.Close()
	mark, err := readMark(p.dir)
	if err != nil {
		return err
	}
	if sameBase(mark, u.ID, b.base, b.digest) {
		return nil
	}
	if b.previousBase > 0 && sameBase(mark, u.ID, b.previousBase, b.previousDigest) {
		return writeMark(p.dir, ".", h.mark(u, b.base, strings.TrimPrefix(b.digest, "sha256:")))
	}
	return checkoutConflict(b.folder, "origin-changed", "the origin file does not match the recorded working copy", b.base, nil)
}

// discoverCopies is needed only for a new binding or after a user moved its
// folder. Skip dependency and platform directories and never follow links.
func discoverCopies(ctx context.Context, workspace, unit string) (map[string]Origin, error) {
	root, err := openWorkspace(workspace)
	if err != nil {
		return nil, fail("INVALID_PROJECT_ROOT", "the workspace cannot be opened")
	}
	defer root.Close()
	found := map[string]Origin{}
	err = fs.WalkDir(root.FS(), ".", func(name string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if !d.IsDir() || name == "." {
			return nil
		}
		if d.Name() == path.Dir(OriginFile) {
			folder := path.Dir(name)
			if _, bad := copyFolder(folder); bad != nil {
				return fs.SkipDir
			}
			m, err := markAt(workspace, folder)
			if err != nil {
				return err
			}
			if m != nil && m.Unit == unit {
				found[folder] = *m
			}
			return fs.SkipDir
		}
		if _, why := skipPath(name, true); hiddenFromRun(d.Name()) || why != "" {
			return fs.SkipDir
		}
		return nil
	})
	return found, err
}

func (h *Host) registerCopy(ctx context.Context, workspace string, u Unit, folder string, mark Origin, tree Tree) (*copyBinding, error) {
	if mark.Unit != u.ID || mark.Digest != "sha256:"+tree.Digest() {
		return nil, checkoutConflict(folder, "origin-changed", "the working copy's base does not match the stored version", mark.Version, nil)
	}
	files, err := json.Marshal(tree)
	if err != nil {
		return nil, err
	}
	_, err = h.db.ExecContext(ctx, "INSERT INTO workspace_copies(workspace,unit,folder,base,digest,files) VALUES(?,?,?,?,?,?)", filepath.Clean(workspace), u.ID, folder, mark.Version, mark.Digest, files)
	if err != nil {
		return nil, err
	}
	return &copyBinding{folder: folder, base: mark.Version, digest: mark.Digest, files: tree}, nil
}

// findCopy discovers old marked folders, and adopts a uniquely identified
// one only after checking its version/digest. Multiple old folders require an
// explicit choice. Removed copies can be recreated without overwriting a file.
func (h *Host) findCopy(ctx context.Context, workspace string, u Unit, preferred string) (*copyBinding, error) {
	key := filepath.Clean(workspace)
	b, err := h.binding(ctx, key, u.ID)
	if err != nil {
		return nil, err
	}
	var missingMark bool
	if b != nil {
		root, err := openWorkspace(workspace)
		if err != nil {
			return nil, fail("INVALID_PROJECT_ROOT", "the workspace cannot be opened")
		}
		_, err = root.Lstat(filepath.FromSlash(b.folder))
		root.Close()
		if err == nil {
			m, readErr := markAt(workspace, b.folder)
			if sameBase(m, u.ID, b.base, b.digest) {
				return b, nil
			}
			if readErr != nil || (m != nil && m.Unit == u.ID) {
				return b, h.syncBinding(workspace, u, b)
			}
			missingMark = m == nil
			// Another service now occupies this path. A moved copy may
			// still be found elsewhere and retain its private base index.
			err = os.ErrNotExist
		}
		if !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
	}
	marks, err := discoverCopies(ctx, workspace, u.ID)
	if err != nil {
		return nil, err
	}
	var folder string
	if len(marks) > 1 {
		if _, ok := marks[preferred]; !ok {
			names := make([]string, 0, len(marks))
			for p := range marks {
				names = append(names, p)
			}
			slices.Sort(names)
			return nil, failWith(CodeCheckoutConflict, "several older working copies exist; choose the folder to keep using", map[string]any{"reason": "multiple-copies", "project_roots": names})
		}
		folder = preferred
	} else {
		for p := range marks {
			folder = p
		}
	}
	if b != nil {
		if folder != "" {
			// A rename preserves the remembered base even if it was pruned.
			oldFolder := b.folder
			b.folder = folder
			if err = h.syncBinding(workspace, u, b); err != nil {
				return nil, err
			}
			_, err = h.db.ExecContext(ctx, "UPDATE workspace_copies SET folder=? WHERE workspace=? AND unit=? AND folder=?", folder, key, u.ID, oldFolder)
			return b, err
		}
		if missingMark {
			return nil, checkoutConflict(b.folder, "origin-changed", "the recorded working copy lost its origin file; its files have been preserved", b.base, nil)
		}
		_, err = h.db.ExecContext(ctx, "DELETE FROM workspace_copies WHERE workspace=? AND unit=?", key, u.ID)
		return nil, err
	}
	if folder == "" {
		return nil, nil
	}
	mark := marks[folder]
	v, err := h.version(ctx, u.ID, mark.Version)
	if codeOf(err) == CodeNotFound {
		return nil, checkoutConflict(folder, "base-unavailable", "the original version of this older copy is no longer stored; its files have been left where they are", mark.Version, nil)
	}
	if err != nil {
		return nil, err
	}
	tree, err := h.tree(ctx, v)
	if err != nil {
		return nil, err
	}
	return h.registerCopy(ctx, key, u, folder, mark, tree)
}

// Update the private base in the same transaction as the saved version.
// The old mark remains valid only as the known predecessor of this transition.
func (h *Host) recordWorkspaceBaseTx(ctx context.Context, tx *sql.Tx, w Work, folder string, from, to Origin) error {
	if to.Unit != from.Unit {
		return notFound()
	}
	v, err := scanVersion(tx.QueryRowContext(ctx, "SELECT "+versionColumns+" FROM versions WHERE unit=? AND number=?", to.Unit, to.Version))
	if err != nil {
		return err
	}
	if to.Digest != "sha256:"+v.Digest {
		return fail(CodeStoreDamaged, "version digest differs from working copy base")
	}
	tree, err := readVersionTree(ctx, tx, v)
	if err != nil {
		return err
	}
	data, err := json.Marshal(tree)
	if err != nil {
		return err
	}
	result, err := tx.ExecContext(ctx, "UPDATE workspace_copies SET previous_base=base, previous_digest=digest, previous_files=files, base=?,digest=?,files=? WHERE workspace=? AND unit=? AND folder=? AND base=? AND digest=?", to.Version, to.Digest, data, filepath.Clean(w.Workspace), from.Unit, folder, from.Version, from.Digest)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err == nil && n != 1 {
		return checkoutConflict(folder, "origin-changed", "the working copy base changed", from.Version, nil)
	}
	return err
}

func (h *Host) revertWorkspaceBaseTx(ctx context.Context, tx *sql.Tx, w Work, folder string, from, to Origin) error {
	if from.Unit != to.Unit {
		return notFound()
	}
	_, err := tx.ExecContext(ctx, `UPDATE workspace_copies
		SET base=previous_base, digest=previous_digest, files=previous_files,
		    previous_base=base, previous_digest=digest, previous_files=files
		WHERE workspace=? AND unit=? AND folder=? AND base=? AND digest=?
		  AND previous_base=? AND previous_digest=? AND previous_files IS NOT NULL`,
		filepath.Clean(w.Workspace), from.Unit, folder, from.Version, from.Digest, to.Version, to.Digest)
	return err
}

func (h *Host) advanceWorkspaceCopy(ctx context.Context, w Work, u Unit, folder string, from, to Origin) error {
	b, err := h.binding(ctx, w.Workspace, u.ID)
	if err != nil || b == nil {
		return err
	}
	if b.folder != folder || b.base != to.Version || b.digest != to.Digest {
		return nil
	}
	return h.syncBinding(w.Workspace, u, b)
}

// workspaceCopyBase checks both physical ownership of the selected workspace
// folder and the host's trusted base before any source mutation or build.
func (h *Host) workspaceCopyBase(ctx context.Context, w Work, u Unit, folder string) (workingCopy, error) {
	folder, err := copyFolder(folder)
	if err != nil {
		return workingCopy{}, err
	}
	b, err := h.findCopy(ctx, w.Workspace, u, folder)
	if err != nil {
		return workingCopy{}, err
	}
	if b == nil {
		return workingCopy{}, fail(CodeInvalidArgument, "check the service out first")
	}
	if folder != b.folder {
		return workingCopy{}, sharedFolderError(b.folder)
	}
	c, err := h.readCopy(w.Workspace, folder, u.ID)
	if err == nil && !sameBase(&c.mark, u.ID, b.base, b.digest) {
		err = checkoutConflict(folder, "origin-changed", "the origin file changed", b.base, nil)
	}
	return c, err
}
