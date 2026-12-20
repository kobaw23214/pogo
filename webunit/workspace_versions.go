package webunit

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/yosukeno/pogo/webservice"
)

// WorkspaceVersionOrder saves the working tree the person is editing.
// ConfirmFailed acknowledges the previously returned warning for this same
// operation and immutable version.
type WorkspaceVersionOrder struct {
	ProjectRoot     string `json:"project_root"`
	BasedOn         int    `json:"based_on"`
	ResolvedAgainst int    `json:"resolved_against,omitempty"`
	Note            string `json:"note"`
	// Label is what the new version is called, empty for the next one of the day.
	Label         string `json:"label,omitempty"`
	Activate      bool   `json:"activate,omitempty"`
	ConfirmFailed bool   `json:"confirm_failed,omitempty"`
}

// WorkspaceVersionResult is what came of a save. The labels say what the
// versions are called; they are not kept in the receipt.
type WorkspaceVersionResult struct {
	Version             int               `json:"version"`
	VersionLabel        string            `json:"version_label,omitempty"`
	CurrentVersion      int               `json:"current_version"`
	CurrentVersionLabel string            `json:"current_version_label,omitempty"`
	AlreadyCurrent      bool              `json:"already_current,omitempty"`
	ActivationState     string            `json:"activation_state,omitempty"`
	FailedChecks        []string          `json:"failed_checks,omitempty"`
	ActivationError     *webservice.Error `json:"activation_error,omitempty"`
}

type workspaceSaveReceipt struct {
	WorkspaceVersionResult
	From Origin `json:"from"`
	To   Origin `json:"to"`
}

// prepareCopyVersion takes the actual bytes only once. Secret checking,
// manifest validation and the version store all use this same staged tree.
func (h *Host) prepareCopyVersion(ctx context.Context, w Work, u Unit, c workingCopy, parent int, note string, files *staged) (*collected, newVersion, error) {
	var next newVersion
	src, err := h.collectProject(ctx, w.Workspace, c.folder, files)
	if errors.Is(err, errNoProject) {
		err = webservice.Fail("INVALID_PROJECT_ROOT", "there is no folder "+c.folder+" in the workspace")
	}
	if err != nil {
		return nil, next, err
	}
	if len(src.warnings) != 0 {
		return nil, next, webservice.Fail("INVALID_PROJECT_ROOT", src.warnings[0].File+" is a link or a special file, which no version of a service can hold")
	}
	old, err := h.treeOf(ctx, u, parent)
	if err != nil {
		return nil, next, err
	}
	if len(Compare(old, src.tree)) == 0 {
		return src, next, fail(CodeNoChanges, "the working copy has no changes")
	}
	if err = h.checkTree(src.tree); err != nil {
		return nil, next, err
	}
	m, err := h.copyManifest(src.tree, files)
	if err != nil {
		return nil, next, err
	}
	if err = errors.Join(h.searchText(ctx, u, "the message", note), h.searchSecrets(ctx, u, src.tree, files)); err != nil {
		return nil, next, err
	}
	next = newVersion{tree: src.tree, manifest: m, base: parent, against: old, note: note}
	return src, next, nil
}

// SaveWorkspaceVersion checks the real caller before reading the copy or an
// old receipt. Editors may save a version even when the unit allows its own
// Agent's tested proposals to be automatically activated.
func (h *Host) SaveWorkspaceVersion(ctx context.Context, w Work, id string, req WorkspaceVersionOrder) (WorkspaceVersionResult, error) {
	var empty WorkspaceVersionResult
	u, err := h.EditableUnit(ctx, w.Owner, id)
	if err != nil {
		return empty, err
	}
	if req.Activate && w.Owner != u.Owner {
		return empty, fail("PERMISSION_DENIED", "only the owner may put a version into use")
	}
	if req.BasedOn < 1 || w.Operation == "" || w.Session == "" || req.ProjectRoot == "" || req.ConfirmFailed && !req.Activate {
		return empty, fail(CodeInvalidArgument, "give a working copy, its base version and an operation ID")
	}
	if req.ResolvedAgainst != 0 && (req.ResolvedAgainst <= req.BasedOn || req.Activate) {
		return empty, fail(CodeInvalidArgument, "save a manually reconciled copy as a candidate against the latest version")
	}
	if req.Note, err = cleanNote(req.Note); err != nil {
		return empty, err
	}
	if req.ProjectRoot, err = copyFolder(req.ProjectRoot); err != nil {
		return empty, err
	}
	parts := []any{"workspace-version", id, req.ProjectRoot, req.BasedOn, req.ResolvedAgainst, req.Note, req.Activate}
	if req.Label != "" {
		label, err := ParseLabel(req.Label)
		if err != nil {
			return empty, err
		}
		req.Label = label.String()
		parts = append(parts, req.Label)
	}
	done, err := h.ordering(ctx, w)
	if err != nil {
		return empty, err
	}
	defer done()
	digest := orderDigest(parts...)
	receipt, replay, err := h.saveWorkingTree(ctx, w, u, req, digest)
	if err != nil {
		return empty, err
	}
	result := receipt.WorkspaceVersionResult
	if req.Activate && (receipt.ActivationState != "needs_confirmation" || replay && req.ConfirmFailed) {
		if result, err = h.activateWorkspaceVersion(ctx, w, u, digest, receipt); err != nil {
			return result, err
		}
	}
	labels, err := h.labels(ctx, u.ID)
	if err != nil {
		return result, err
	}
	result.VersionLabel, result.CurrentVersionLabel = labels.Of(result.Version), labels.Of(result.CurrentVersion)
	return result, nil
}

func (h *Host) saveWorkingTree(ctx context.Context, w Work, u Unit, req WorkspaceVersionOrder, digest string) (workspaceSaveReceipt, bool, error) {
	var receipt workspaceSaveReceipt
	release, err := h.lockWorkspace(ctx, w.Workspace)
	if err != nil {
		return receipt, false, err
	}
	defer release()
	// Opening the workspace may have waited behind a save or a revoke.
	u, err = h.EditableUnit(ctx, w.Owner, u.ID)
	if err != nil {
		return receipt, false, err
	}
	prior, err := h.findAction(ctx, w.Owner, w.Session, w.Operation, digest)
	if err != nil {
		return receipt, false, err
	}
	if prior != nil {
		if err = json.Unmarshal([]byte(prior.ref), &receipt); err != nil || receipt.Version == 0 {
			return receipt, true, fail("OPERATION_RESULT_EXPIRED", "this saved version's receipt is unavailable")
		}
		receipt.CurrentVersion = u.Current
		// The save is durable even if the working directory has moved since.
		_ = h.advanceWorkspaceCopy(ctx, w, u, req.ProjectRoot, receipt.From, receipt.To)
		return receipt, true, nil
	}
	copy, err := h.workspaceCopyBase(ctx, w, u, req.ProjectRoot)
	if err != nil {
		return receipt, false, err
	}
	parent := req.BasedOn
	if req.ResolvedAgainst > 0 {
		parent = req.ResolvedAgainst
	}
	if req.BasedOn != copy.mark.Version || parent != u.Last {
		return receipt, false, h.workspaceStale(ctx, w, u, copy.folder, req.BasedOn)
	}
	release, now, newest, err := h.holdNewest(ctx, u.ID, parent)
	if err != nil {
		return receipt, false, err
	}
	if !newest {
		return receipt, false, h.workspaceStale(ctx, w, now, copy.folder, req.BasedOn)
	}
	defer release()
	files, err := h.objects.stage()
	if err != nil {
		return receipt, false, err
	}
	defer files.close()
	src, next, err := h.prepareCopyVersion(ctx, w, u, copy, parent, req.Note, files)
	matchesLatest := req.ResolvedAgainst > 0 && codeOf(err) == CodeNoChanges
	if err != nil && !matchesLatest {
		return receipt, false, err
	}
	if req.ResolvedAgainst > 0 && !matchesLatest {
		base, err := h.binding(ctx, w.Workspace, u.ID)
		if err != nil {
			return receipt, false, err
		}
		if base == nil || base.base != req.BasedOn {
			return receipt, false, h.workspaceStale(ctx, w, u, copy.folder, req.BasedOn)
		}
		// Acknowledging the merge must not silently revert upstream-only
		// files that are untouched locally (including additions and deletes).
		changed := make(map[string]bool)
		for _, change := range Compare(base.files, next.tree) {
			changed[change.Path] = true
		}
		var missing []string
		for _, upstream := range Compare(base.files, next.against) {
			if !changed[upstream.Path] {
				missing = append(missing, upstream.Path)
			}
		}
		if len(missing) != 0 {
			labels, err := h.labels(ctx, u.ID)
			if err != nil {
				return receipt, false, err
			}
			return receipt, false, failWith(CodeVersionStale, "apply the upstream changes in the working copy before saving the merge",
				map[string]any{"based_on": req.BasedOn, "latest": u.Last, "based_on_label": labels.Of(req.BasedOn), "latest_label": labels.Of(u.Last), "conflicts": missing[:min(len(missing), conflictFiles)], "omitted": max(0, len(missing)-conflictFiles)})
		}
	}
	if req.Activate {
		runs, err := h.Builds(ctx, u.Owner, u.ID)
		if err != nil {
			return receipt, false, err
		}
		receipt.FailedChecks = failedWorkspaceChecks(runs, src.source)
		if len(receipt.FailedChecks) != 0 {
			receipt.ActivationState = "needs_confirmation"
		}
	}
	record := func(tx *sql.Tx, version int, now time.Time) error {
		if err := h.requireWorkspaceEditTx(ctx, tx, w.Owner, u.ID); err != nil {
			return err
		}
		receipt.Version, receipt.CurrentVersion = version, u.Current
		receipt.From, receipt.To = copy.mark, h.mark(u, version, src.tree.Digest())
		if err := h.recordWorkspaceBaseTx(ctx, tx, w, copy.folder, receipt.From, receipt.To); err != nil {
			return err
		}
		return putAction(tx, w.Owner, w.Session, w.Operation, action{
			digest: digest, unit: u.ID, ref: column(receipt), folder: copy.folder, version: version,
		}, now)
	}
	if matchesLatest {
		// Both people arrived at the same bytes. Advance the private base
		// atomically, without creating an identical version or changing live.
		receipt.AlreadyCurrent = true
		err = h.tx(ctx, func(tx *sql.Tx) error {
			var latest int
			if err := tx.QueryRowContext(ctx, "SELECT last, current FROM units WHERE id=? AND owner=? AND state='active'", u.ID, u.Owner).Scan(&latest, &u.Current); err != nil {
				return err
			}
			if latest != parent {
				return fail(CodeVersionStale, "the latest version changed while synchronizing the copy")
			}
			return record(tx, latest, h.now())
		})
	} else {
		next.source, next.by, next.label = SourceEdit, w.By, req.Label
		next.held = append(next.held, release)
		_, err = h.addVersion(ctx, u.Owner, u.ID, parent, next, files, record)
	}
	if codeOf(err) == CodeVersionStale {
		if u, err = h.EditableUnit(ctx, w.Owner, u.ID); err != nil {
			return receipt, false, err
		}
		return receipt, false, h.workspaceStale(ctx, w, u, copy.folder, req.BasedOn)
	}
	if err != nil {
		return receipt, false, err
	}
	_ = h.advanceWorkspaceCopy(context.WithoutCancel(ctx), w, u, copy.folder, receipt.From, receipt.To)
	h.changed(u)
	return receipt, false, nil
}

// Runs are newest first. An earlier failure is cleared by a later successful
// check of the same kind and exact source; another source says nothing.
func failedWorkspaceChecks(runs []Build, source string) []string {
	var failed []string
	seen := map[string]bool{}
	for _, b := range runs {
		if source == "" || b.Source == nil || b.Source.Digest != source || b.Activate || seen[b.Purpose] {
			continue
		}
		switch b.State {
		case webservice.RunFailed, webservice.RunTimedOut:
			failed = append(failed, b.ID)
		case webservice.RunSucceeded:
		default:
			continue
		}
		seen[b.Purpose] = true
	}
	return failed
}

func (h *Host) activateWorkspaceVersion(ctx context.Context, w Work, u Unit, digest string, receipt workspaceSaveReceipt) (WorkspaceVersionResult, error) {
	result := &receipt.WorkspaceVersionResult
	u, release, err := h.turn(ctx, w.Owner, u.ID)
	if err != nil {
		return *result, err
	}
	defer release()
	result.CurrentVersion = u.Current
	// Replaced since, it may keep only its record (records.go): that says how
	// it went all the same, and it is not put into use below.
	v, err := h.entry(ctx, u, result.Version)
	if err != nil {
		return *result, err
	}
	stored, _ := v.Stored()
	// A replay after a switch (or a failure) reports what happened. An old
	// retry must never reactivate a version that somebody replaced later.
	switch o := stored.Outcome; {
	case result.ActivationError != nil:
		return *result, nil
	case u.Activation != nil && u.Activation.Version == v.Number:
		result.ActivationState = "starting"
		return *result, nil
	case o != nil && (o.State == "failed" || o.State == "rolled-back"):
		result.ActivationState, result.ActivationError = "failed", o.Error
		return *result, nil
	case u.Current == v.Number:
		result.ActivationState = "active"
		return *result, nil
	case result.ActivationState == "starting" || o != nil || u.Last != v.Number:
		result.ActivationState = "superseded"
		return *result, nil
	}
	// Use one manager operation ID even if the process stops between launch
	// and recording the receipt. The manager also deduplicates this operation.
	operation := "workspace-" + orderDigest(w.Owner, w.Session, w.Operation)[:40]
	u, err = h.beginOperation(ctx, u, v.Number, w.By, operation)
	if err == nil {
		err = h.decided(context.WithoutCancel(ctx), u)
	}
	if err != nil {
		result.ActivationState, result.ActivationError = "failed", asError(err)
	} else {
		result.ActivationState = "starting"
	}
	if u.ID != "" {
		result.CurrentVersion = u.Current
	}
	_, err = h.db.ExecContext(context.WithoutCancel(ctx), "UPDATE actions SET ref=? WHERE owner=? AND session=? AND operation=? AND digest=?",
		column(receipt), w.Owner, w.Session, w.Operation, digest)
	return *result, err
}
