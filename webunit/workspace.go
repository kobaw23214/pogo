package webunit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/yosukeno/pogo/webservice"
)

// WorkspaceCopy describes a working copy in the caller's own file workspace.
// A path outside a copy (or a copy the caller cannot edit) has Found false.
type WorkspaceCopy struct {
	Found         bool   `json:"found"`
	ServiceID     string `json:"service_id,omitempty"`
	Name          string `json:"name,omitempty"`
	ProjectRoot   string `json:"project_root,omitempty"`
	BasedOn       int    `json:"based_on,omitempty"`
	LatestVersion int    `json:"latest_version,omitempty"`
	// What the two are called, and what a version saved of the copy is
	// called unless it is called otherwise (label.go).
	BasedOnLabel       string   `json:"based_on_label,omitempty"`
	LatestVersionLabel string   `json:"latest_version_label,omitempty"`
	NextVersionLabel   string   `json:"next_version_label,omitempty"`
	ChangedCount       int      `json:"changed_count"`
	SourceDigest       string   `json:"source_digest,omitempty"`
	Conflicts          []string `json:"conflicts,omitempty"`
	ConflictsOmitted   int      `json:"conflicts_omitted,omitempty"`
	CanActivate        bool     `json:"can_activate"`
	CanPreview         bool     `json:"can_preview,omitempty"`
	// Changes are the first files changed against the version it was made
	// from: what a version made of it holds, for its owner to see before
	// making it. A file that cannot be taken is counted, not listed.
	Changes        []CopyChange `json:"changes,omitempty"`
	ChangesOmitted int          `json:"changes_omitted,omitempty"`
}

// CopyChange is a file of a working copy that is not as it was in the version
// the copy was made from: added, modified or deleted.
type CopyChange struct {
	Path   string `json:"path"`
	Status string `json:"status"`
}

// copyChangesListed is how many of a copy's changed files are listed.
const copyChangesListed = 50

// OpenWorkspace returns the one selected working copy. Folder may select an
// existing copy when upgrading a workspace containing several legacy copies.
func (h *Host) OpenWorkspace(ctx context.Context, w Work, id, folder string) (WorkspaceCopy, error) {
	checked, err := h.checkoutFor(ctx, w, id, folder, webservice.VersionRef{}, true)
	if err != nil {
		return WorkspaceCopy{}, err
	}
	out, err := h.WorkspaceCopy(ctx, w, checked.Folder)
	if err == nil && (!out.Found || out.ServiceID != id) {
		return WorkspaceCopy{}, checkoutConflict(checked.Folder, "copy-moved", "the working copy has moved since it was opened; open it again", 0, nil)
	}
	return out, err
}

// WorkspaceCopy takes a session-relative folder or file and walks up to the
// nearest mark. Only the service's current ACL and the host's copy record
// authorize the result; a mark the user can edit grants nothing.
func (h *Host) WorkspaceCopy(ctx context.Context, w Work, rel string) (WorkspaceCopy, error) {
	if rel == "" || rel == "." {
		return WorkspaceCopy{}, nil
	}
	if !fs.ValidPath(rel) || strings.ContainsAny(rel, "\\\x00") {
		return WorkspaceCopy{}, fail("INVALID_PROJECT_ROOT", "path must be relative to the session workspace")
	}
	unlock, err := h.lockWorkspace(ctx, w.Workspace)
	if err != nil {
		return WorkspaceCopy{}, err
	}
	defer unlock()
	// Resolve the caller's actual file/directory before walking up. A link
	// nested inside a copy must not make an outside path look like its source.
	root, err := openWorkspace(w.Workspace)
	if err != nil {
		return WorkspaceCopy{}, fail("INVALID_PROJECT_ROOT", "the workspace cannot be opened")
	}
	defer root.Close()
	dir := "."
	for _, part := range strings.Split(rel, "/") {
		if hiddenFromRun(part) {
			return WorkspaceCopy{}, nil
		}
		at := path.Join(dir, part)
		info, err := root.Lstat(filepath.FromSlash(at))
		if errors.Is(err, os.ErrNotExist) {
			return WorkspaceCopy{}, nil
		}
		if err != nil {
			return WorkspaceCopy{}, err
		}
		if info.IsDir() {
			dir = at
			continue
		}
		if at != rel || !info.Mode().IsRegular() {
			return WorkspaceCopy{}, nil
		}
	}
	for at := dir; at != "."; at = path.Dir(at) {
		mark, err := markAt(w.Workspace, at)
		if errors.Is(err, errNoProject) {
			continue
		}
		if err != nil {
			return WorkspaceCopy{}, err
		}
		if mark == nil {
			continue
		}
		u, err := h.EditableUnit(ctx, w.Owner, mark.Unit)
		if codeOf(err) == CodeNotFound {
			return WorkspaceCopy{}, nil
		}
		if err != nil {
			return WorkspaceCopy{}, err
		}
		b, err := h.findCopy(ctx, w.Workspace, u, "")
		if err != nil {
			return WorkspaceCopy{}, err
		}
		if b == nil {
			return WorkspaceCopy{}, nil
		}
		if b.folder != at {
			return WorkspaceCopy{}, sharedFolderError(b.folder)
		}
		return h.describeCopy(ctx, w, u, b)
	}
	return WorkspaceCopy{}, nil
}

func (h *Host) describeCopy(ctx context.Context, w Work, u Unit, b *copyBinding) (WorkspaceCopy, error) {
	info := WorkspaceCopy{Found: true, ServiceID: u.ID, Name: u.Name, ProjectRoot: b.folder, BasedOn: b.base, LatestVersion: u.Last, CanActivate: w.Owner == u.Owner, CanPreview: h.previewsSupported()}
	labels, err := h.labels(ctx, u.ID)
	if err != nil {
		return WorkspaceCopy{}, err
	}
	info.BasedOnLabel, info.LatestVersionLabel, info.NextVersionLabel = labels.Of(b.base), labels.Of(u.Last), labels.Next(h.now())
	current, err := h.collectProject(ctx, w.Workspace, b.folder, nil)
	if err != nil {
		return WorkspaceCopy{}, err
	}
	info.SourceDigest = "sha256:" + current.tree.Digest()
	paths := map[string]bool{}
	for _, change := range Compare(b.files, current.tree) {
		paths[change.Path] = true
		if len(info.Changes) < copyChangesListed {
			info.Changes = append(info.Changes, CopyChange{Path: change.Path, Status: change.Status})
		} else {
			info.ChangesOmitted++
		}
	}
	for _, warning := range current.warnings {
		paths[warning.File] = true
	}
	info.ChangedCount = len(paths)
	if b.base != u.Last && info.ChangedCount > 0 {
		latest, err := h.treeOf(ctx, u, u.Last)
		if err != nil {
			return WorkspaceCopy{}, err
		}
		for _, change := range Compare(b.files, latest) {
			if paths[change.Path] {
				if len(info.Conflicts) < conflictFiles {
					info.Conflicts = append(info.Conflicts, change.Path)
				} else {
					info.ConflictsOmitted++
				}
			}
		}
	}
	return info, nil
}

// workspaceStale keeps the Agent's existing stale receipt and adds which
// paths changed on both sides when the working copy still has that base. The
// copy's binding holds the list of the files that base had
// (workspace_binding.go), so what was changed since is told from it where the
// base keeps only its record, or only its name, by now: only where the copy
// does not have that base any more is that said to be unknown. What the
// refusal says is made once that is known.
func (h *Host) workspaceStale(ctx context.Context, w Work, u Unit, folder string, base int) error {
	details, err := h.changedSince(ctx, u, base)
	if err != nil {
		return err
	}
	b, err := h.binding(ctx, w.Workspace, u.ID)
	if err != nil {
		return err
	}
	if b != nil && b.folder == folder && b.base == base {
		if _, kept := details["base_kept"]; kept {
			newest, err := h.treeOf(ctx, u, u.Last)
			if err != nil {
				return err
			}
			changed := []string{}
			for _, change := range Compare(b.files, newest) {
				changed = append(changed, change.Path)
			}
			details["changed"] = changed
			delete(details, "base_kept")
		}
		info, err := h.describeCopy(ctx, w, u, b)
		if err != nil {
			return err
		}
		details["conflicts"] = info.Conflicts
		if info.ConflictsOmitted > 0 {
			details["conflicts_omitted"] = info.ConflictsOmitted
		}
	}
	return h.staleCopy(ctx, u, base, details)
}

func (h *Host) checkoutFor(ctx context.Context, w Work, id, folder string, version webservice.VersionRef, panel bool) (CheckedOut, error) {
	done, err := h.ordering(ctx, w)
	if err != nil {
		return CheckedOut{}, err
	}
	defer done()
	unlock, err := h.lockWorkspace(ctx, w.Workspace)
	if err != nil {
		return CheckedOut{}, err
	}
	defer unlock()
	u, err := h.copyUnit(ctx, w, id, panel)
	if err != nil {
		return CheckedOut{}, err
	}
	number := 0
	if !version.IsZero() {
		v, err := h.findVersion(ctx, u, version)
		if err != nil {
			return CheckedOut{}, err
		}
		number = v.Number
	}
	if folder != "" {
		folder, err = copyFolder(folder)
		if err != nil {
			return CheckedOut{}, err
		}
	}
	actionName := "checkout"
	if panel {
		actionName = "workspace-open"
	}
	digest := orderDigest(actionName, id, folder, number)
	prior, err := h.findAction(ctx, w.Owner, w.Session, w.Operation, digest)
	if err != nil {
		return CheckedOut{}, err
	}
	out := CheckedOut{Unit: u}
	if prior != nil {
		if err = json.Unmarshal([]byte(prior.ref), &out); err != nil {
			return CheckedOut{}, fail("OPERATION_RESULT_EXPIRED", "the working copy receipt is unavailable")
		}
		return out, nil
	}
	b, err := h.findCopy(ctx, w.Workspace, u, folder)
	if err != nil {
		return CheckedOut{}, err
	}
	if b != nil {
		out.Reused, out.Latest = true, u.Last
		if folder != "" && folder != b.folder {
			return CheckedOut{}, sharedFolderError(b.folder)
		}
		if number != 0 && number != b.base {
			if _, err := h.version(ctx, u.ID, number); err != nil {
				return CheckedOut{}, err
			}
			return CheckedOut{}, checkoutConflict(b.folder, "different-version", "the shared copy is based on another version; inspect the requested version in the service's version history", b.base, nil)
		}
	} else {
		if folder == "" {
			root, err := openWorkspace(w.Workspace)
			if err != nil {
				return CheckedOut{}, fail("INVALID_PROJECT_ROOT", "the workspace cannot be opened")
			}
			defer root.Close()
			folder = u.Slot
			for n := 1; ; n++ {
				state, err := folderIs(root, folder)
				if err != nil {
					return CheckedOut{}, err
				}
				if state == folderFree {
					break
				}
				if err = ctx.Err(); err != nil {
					return CheckedOut{}, err
				}
				folder = u.Slot + "-" + u.ID
				if n > 1 {
					folder += fmt.Sprintf("-%d", n)
				}
			}
		} else if panel {
			// An explicit panel path selects a legacy copy; it is never a
			// client-chosen destination for writing fresh source.
			return CheckedOut{}, checkoutConflict(folder, "not-a-copy", "the selected working copy is no longer present", 0, nil)
		}
		copied, err := h.checkout(ctx, u, w.Workspace, folder, number)
		if err != nil {
			return CheckedOut{}, err
		}
		b, err = h.registerCopy(ctx, w.Workspace, u, copied.folder, h.mark(u, copied.version.Number, copied.version.Digest), copied.tree)
		if err != nil {
			return CheckedOut{}, err
		}
	}
	out.Name, out.Version, out.Folder, out.Files, out.Bytes = u.Name, b.base, b.folder, len(b.files), b.files.Bytes()
	ref, err := json.Marshal(out)
	if err != nil {
		return CheckedOut{}, err
	}
	return out, h.remember(context.WithoutCancel(ctx), w, u, action{digest: digest, unit: u.ID, ref: string(ref), folder: b.folder, version: b.base}, "checkout", fmt.Sprintf("%d %s", b.base, w.Session))
}

// A collaborator may use source/build tools from the bound Agent. Runtime
// tools and the proposal path retain their existing owner-only checks.
func (h *Host) copyUnit(ctx context.Context, w Work, id string, panel bool) (Unit, error) {
	u, err := h.EditableUnit(ctx, w.Owner, id)
	if err != nil {
		return Unit{}, err
	}
	if !panel && (w.Agent == "" || w.Agent != u.Agent) {
		return Unit{}, notFound()
	}
	return u, nil
}

func (h *Host) BuildWorkspace(ctx context.Context, w Work, id, folder, purpose string) (Unit, webservice.BuildRun, error) {
	if purpose != webservice.PurposeArtifact && purpose != webservice.PurposeTest {
		return Unit{}, webservice.BuildRun{}, fail(CodeInvalidArgument, "purpose must select a build or a test")
	}
	return h.buildCopy(ctx, w, id, folder, purpose, orderDigest("workspace-build", purpose, id, folder), true)
}
