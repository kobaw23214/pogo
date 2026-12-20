package webunit

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"path/filepath"
	"time"

	"github.com/yosukeno/pogo/webservice"
)

const previewLease = 30 * time.Minute

// PreviewView describes a sandbox attached to a working copy. Ready remains
// true when a replacement fails but its predecessor still answers.
type PreviewView struct {
	PreviewID        string            `json:"preview_id,omitempty"`
	State            string            `json:"state"`
	Ready            bool              `json:"ready"`
	ExpiresAt        *time.Time        `json:"expires_at,omitempty"`
	BuildID          string            `json:"build_id,omitempty"`
	Generation       int               `json:"generation,omitempty"`
	Error            *webservice.Error `json:"error,omitempty"`
	CurrentServiceID string            `json:"-"`
}

type previewRuntime interface {
	ReserveWorkspacePreview(context.Context, string, string, time.Time) error
	BuildWorkspacePreview(context.Context, webservice.Scope, string, webservice.Spec, string) (webservice.BuildRun, error)
	StopWorkspacePreview(context.Context, string, string) error
	WorkspacePreviewRuntime(string, string) (webservice.PreviewRuntimeStatus, error)
}

func (h *Host) previewsSupported() bool {
	_, ok := h.services.(previewRuntime)
	return ok && h.services.Capabilities().Has(webservice.FeatureWorkspacePreview)
}

type previewRecord struct {
	id, unit, workspace, folder, owner, account string
	state, digest, operation, buildID, failure  string
	epoch, generation                           int
	expires                                     int64
}

const previewColumns = "id,unit,workspace,folder,owner,account,state,epoch,expires,digest,operation,generation,build_id,failure"

func scanPreview(r scanner) (p previewRecord, err error) {
	err = r.Scan(&p.id, &p.unit, &p.workspace, &p.folder, &p.owner, &p.account, &p.state, &p.epoch, &p.expires, &p.digest, &p.operation, &p.generation, &p.buildID, &p.failure)
	return
}

func (h *Host) previewByID(ctx context.Context, id string) (previewRecord, error) {
	return scanPreview(h.db.QueryRowContext(ctx, "SELECT "+previewColumns+" FROM workspace_previews WHERE id=?", id))
}

func (p previewRecord) stopped() bool {
	return p.id == "" || p.state == "inactive" || p.state == "stopping"
}

func (h *Host) previewView(ctx context.Context, p previewRecord, diagnostics bool) PreviewView {
	if p.stopped() || p.expires <= stamp(h.now()) {
		return PreviewView{State: "inactive"}
	}
	end := unstamp(p.expires)
	v := PreviewView{PreviewID: p.id, State: p.state, ExpiresAt: &end, BuildID: p.buildID, Generation: p.generation}
	if p.failure != "" {
		var e webservice.Error
		if json.Unmarshal([]byte(p.failure), &e) == nil {
			if text, ok := e.Details["excerpt"].(string); ok {
				e.Details = nil
				if diagnostics {
					if safe := h.previewExcerpt(ctx, p.unit, text); safe != "" {
						e.Details = map[string]any{"excerpt": safe}
					}
				}
			}
			v.Error = &e
		}
	}
	if platform, ok := h.services.(previewRuntime); ok {
		if status, err := platform.WorkspacePreviewRuntime(p.owner, p.id); err == nil {
			v.CurrentServiceID = status.CurrentServiceID
			v.Ready = status.CurrentServiceID != ""
			if p.state == "building" && status.BuildID != "" {
				v.BuildID = status.BuildID
			}
		}
	}
	return v
}

func (h *Host) previewBinding(ctx context.Context, p previewRecord) error {
	var b copyBinding
	err := h.db.QueryRowContext(ctx, `SELECT folder, base, digest, previous_base, previous_digest FROM workspace_copies WHERE workspace=? AND unit=?`, p.workspace, p.unit).
		Scan(&b.folder, &b.base, &b.digest, &b.previousBase, &b.previousDigest)
	if errors.Is(err, sql.ErrNoRows) || err == nil && b.folder != p.folder {
		return notFound()
	}
	if err != nil {
		return err
	}
	// A working copy's own code is editable. Its marker must still match
	// one of the two bases registered by the store around an atomic save.
	m, err := markAt(p.workspace, p.folder)
	if err != nil || !(sameBase(m, p.unit, b.base, b.digest) || b.previousBase > 0 && sameBase(m, p.unit, b.previousBase, b.previousDigest)) {
		return notFound()
	}
	return nil
}

func (h *Host) previewCopy(ctx context.Context, w Work, unit, folder string) (previewRecord, error) {
	p := previewRecord{unit: unit, workspace: filepath.Clean(w.Workspace), owner: w.Owner, account: editorAccount(ctx, w.Owner)}
	var err error
	if _, err = h.EditableUnit(ctx, w.Owner, unit); err != nil {
		return p, err
	}
	if !h.previewsSupported() {
		return p, webservice.Fail("FEATURE_UNAVAILABLE", "the runner and gateway must both support private workspace previews")
	}
	if p.folder, err = copyFolder(folder); err != nil {
		return p, err
	}
	if err = h.previewBinding(ctx, p); err != nil {
		return p, err
	}
	old, err := scanPreview(h.db.QueryRowContext(ctx, "SELECT "+previewColumns+" FROM workspace_previews WHERE workspace=? AND unit=?", p.workspace, p.unit))
	if errors.Is(err, sql.ErrNoRows) {
		return p, nil
	}
	if err == nil && (old.owner != p.owner || old.account != p.account) {
		return p, notFound()
	}
	if err == nil {
		old.folder = p.folder
	}
	return old, err
}

func (h *Host) WorkspacePreview(ctx context.Context, w Work, unit, folder string) (PreviewView, error) {
	p, err := h.previewCopy(ctx, w, unit, folder)
	if err != nil {
		return PreviewView{}, err
	}
	return h.previewView(ctx, p, true), nil
}

// previewOp validates idempotence under the same locks used for authorization
// and preview admission. Session and workspace are supplied by the host.
func (h *Host) previewOp(ctx context.Context, w Work, unit, folder, verb string) (p previewRecord, digest string, replay bool, unlock func(), err error) {
	if w.Operation == "" || w.Session == "" {
		err = fail(CodeInvalidArgument, "give a session and an operation ID")
		return
	}
	releaseOrder, err := h.ordering(ctx, w)
	if err != nil {
		return
	}
	releaseCopy, err := h.previewLocks.lock(ctx, filepath.Clean(w.Workspace)+"\x00"+unit)
	if err != nil {
		releaseOrder()
		return
	}
	unlock = func() { releaseCopy(); releaseOrder() }
	if p, err = h.previewCopy(ctx, w, unit, folder); err != nil {
		unlock()
		return
	}
	digest = orderDigest("workspace-preview-"+verb, unit, p.workspace, p.folder)
	prior, err := h.findAction(ctx, w.Owner, w.Session, w.Operation, digest)
	if err != nil {
		unlock()
		return
	}
	return p, digest, prior != nil, unlock, nil
}

func (h *Host) OpenWorkspacePreview(ctx context.Context, w Work, unit, folder string) (PreviewView, error) {
	p, digest, replay, unlock, err := h.previewOp(ctx, w, unit, folder, "open")
	if err != nil {
		return PreviewView{}, err
	}
	defer unlock()
	if replay {
		return h.previewView(ctx, p, true), nil
	}
	if p.id == "" {
		var id [16]byte
		if _, err = rand.Read(id[:]); err != nil {
			return PreviewView{}, err
		}
		p.id = "wp_" + hex.EncodeToString(id[:])
		p.state = "inactive"
		if _, err = h.db.ExecContext(ctx, `INSERT INTO workspace_previews(id,unit,workspace,folder,owner,account,state) VALUES(?,?,?,?,?,?,'inactive')`, p.id, p.unit, p.workspace, p.folder, p.owner, p.account); err != nil {
			return PreviewView{}, err
		}
	}
	if p.state == "stopping" || !p.stopped() && p.expires <= stamp(h.now()) {
		if err = h.retirePreview(ctx, &p); err != nil {
			return PreviewView{}, err
		}
	}
	starting := p.stopped()
	platform := h.services.(previewRuntime)
	end := h.now().Add(previewLease)
	if err = platform.ReserveWorkspacePreview(ctx, p.owner, p.id, end); err != nil {
		return PreviewView{}, err
	}
	p.expires = stamp(end)
	if starting {
		p.epoch++
		p.state = "queued"
		p.digest = ""
		p.operation = ""
		p.failure = ""
		p.buildID = ""
		p.generation = 0
	}
	err = h.tx(ctx, func(tx *sql.Tx) error {
		if err := h.requireWorkspaceEditTx(ctx, tx, w.Owner, unit); err != nil {
			return err
		}
		if starting {
			_, err = tx.ExecContext(ctx, `UPDATE workspace_previews SET state='queued',folder=?,expires=?,epoch=?,digest='',operation='',failure='',build_id='',generation=0 WHERE id=?`, p.folder, p.expires, p.epoch, p.id)
		} else {
			_, err = tx.ExecContext(ctx, `UPDATE workspace_previews SET folder=?,expires=max(expires,?) WHERE id=?`, p.folder, p.expires, p.id)
		}
		if err != nil {
			return err
		}
		return putAction(tx, w.Owner, w.Session, w.Operation, action{digest: digest, unit: unit, ref: p.id}, h.now())
	})
	if err != nil {
		if starting {
			_ = platform.StopWorkspacePreview(context.WithoutCancel(ctx), p.owner, p.id)
		}
		return PreviewView{}, err
	}
	wakeUp(h.previewWake)
	return h.previewView(ctx, p, true), nil
}

func (h *Host) StopWorkspacePreview(ctx context.Context, w Work, unit, folder string) (PreviewView, error) {
	p, digest, replay, unlock, err := h.previewOp(ctx, w, unit, folder, "stop")
	if err != nil {
		return PreviewView{}, err
	}
	defer unlock()
	if replay {
		if p.state == "stopping" {
			if err = h.retirePreview(ctx, &p); err != nil {
				return PreviewView{}, err
			}
		}
		return h.previewView(ctx, p, true), nil
	}
	err = h.tx(ctx, func(tx *sql.Tx) error {
		if err := h.requireWorkspaceEditTx(ctx, tx, w.Owner, unit); err != nil {
			return err
		}
		if p.id != "" && p.state != "inactive" {
			if _, err := tx.ExecContext(ctx, "UPDATE workspace_previews SET state='stopping',epoch=epoch+1 WHERE id=?", p.id); err != nil {
				return err
			}
			p.state = "stopping"
			p.epoch++
		}
		return putAction(tx, w.Owner, w.Session, w.Operation, action{digest: digest, unit: unit, ref: p.id}, h.now())
	})
	if err != nil {
		return PreviewView{}, err
	}
	if p.state == "stopping" {
		wakeUp(h.previewWake)
		if err = h.retirePreview(ctx, &p); err != nil {
			return PreviewView{}, err
		}
	}
	return PreviewView{State: "inactive"}, nil
}

// retirePreview is called with this copy's lifecycle lock held. Keep the row
// until the runtime has acknowledged cleanup so a restart can finish it.
func (h *Host) retirePreview(ctx context.Context, p *previewRecord) error {
	if p.state != "stopping" {
		if _, err := h.db.ExecContext(ctx, "UPDATE workspace_previews SET state='stopping',epoch=epoch+1 WHERE id=?", p.id); err != nil {
			return err
		}
		p.state = "stopping"
		p.epoch++
	}
	platform, ok := h.services.(previewRuntime)
	if !ok {
		return webservice.Fail("FEATURE_UNAVAILABLE", "workspace preview cleanup is unavailable")
	}
	if err := platform.StopWorkspacePreview(ctx, p.owner, p.id); err != nil {
		return err
	}
	_, err := h.db.ExecContext(ctx, "UPDATE workspace_previews SET state='inactive',expires=0,digest='',operation='',failure='',generation=0,build_id='' WHERE id=?", p.id)
	if err == nil {
		p.state = "inactive"
	}
	return err
}

// AuthorizeWorkspacePreview is also used to revalidate open streams. The
// address never confers a grant. Check both the viewer and the account whose
// own working tree is currently being served.
func (h *Host) AuthorizeWorkspacePreview(ctx context.Context, actor, id string, touch bool) (PreviewView, error) {
	p, err := h.previewByID(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return PreviewView{}, notFound()
	}
	if err != nil {
		return PreviewView{}, err
	}
	unlock, err := h.previewLocks.lock(ctx, p.workspace+"\x00"+p.unit)
	if err != nil {
		return PreviewView{}, err
	}
	defer unlock()
	p, err = h.previewByID(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return PreviewView{}, notFound()
	}
	if err != nil {
		return PreviewView{}, err
	}
	if p.stopped() || p.expires <= stamp(h.now()) || !h.previewsSupported() {
		return PreviewView{}, notFound()
	}
	if actor == "" {
		return PreviewView{}, notFound()
	}
	// Only existence and the two grants are needed for each HTTP asset.
	var allowed int
	err = h.db.QueryRowContext(ctx, `SELECT 1 FROM units u WHERE u.id=? AND u.state='active'
	 AND (u.owner=? OR EXISTS(SELECT 1 FROM unit_editors e WHERE e.unit=u.id AND e.account=?))
	 AND (u.owner=? OR EXISTS(SELECT 1 FROM unit_editors e WHERE e.unit=u.id AND e.account=?))`,
		p.unit, actor, editorAccount(ctx, actor), p.owner, p.account).Scan(&allowed)
	if errors.Is(err, sql.ErrNoRows) {
		return PreviewView{}, notFound()
	}
	if err != nil {
		return PreviewView{}, err
	}
	if err = h.previewBinding(ctx, p); err != nil {
		return PreviewView{}, err
	}
	v := h.previewView(ctx, p, false)
	if !v.Ready {
		return PreviewView{}, notFound()
	}
	if touch {
		if err = h.renewPreview(ctx, &p); err != nil {
			return PreviewView{}, err
		}
		end := unstamp(p.expires)
		v.ExpiresAt = &end
	}
	return v, nil
}

// Throttle writes for pages with many assets. Status polling and repeated ACL
// checks on an existing stream never extend the lease.
func (h *Host) renewPreview(ctx context.Context, p *previewRecord) error {
	end := h.now().Add(previewLease)
	if stamp(end)-p.expires < 15000 {
		return nil
	}
	platform, ok := h.services.(previewRuntime)
	if !ok {
		return notFound()
	}
	if err := platform.ReserveWorkspacePreview(ctx, p.owner, p.id, end); err != nil {
		return err
	}
	_, err := h.db.ExecContext(ctx, "UPDATE workspace_previews SET expires=? WHERE id=? AND epoch=?", stamp(end), p.id, p.epoch)
	if err == nil {
		p.expires = stamp(end)
	}
	return err
}
