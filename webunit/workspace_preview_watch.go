package webunit

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"sync"
	"time"

	"github.com/yosukeno/pogo/webservice"
)

const (
	previewPoll  = 350 * time.Millisecond
	previewQuiet = 500 * time.Millisecond
)

// A process may end after writing the intent to start or stop a sandbox.
// Recover these independently of any browser tab or initiating conversation.
func (h *Host) watchPreviews() {
	defer h.wg.Done()
	var wg sync.WaitGroup
	defer wg.Wait()
	active := map[string]bool{}
	finished := make(chan string)
	refresh := func() {
		rows, err := h.db.QueryContext(h.ctx, "SELECT id FROM workspace_previews WHERE state<>'inactive'")
		if err != nil {
			return
		}
		defer rows.Close()
		for rows.Next() {
			var id string
			if rows.Scan(&id) != nil || active[id] {
				continue
			}
			active[id] = true
			wg.Add(1)
			go func() {
				defer wg.Done()
				h.watchPreview(id)
				select {
				case <-h.ctx.Done():
					return
				case <-time.After(previewPoll):
				}
				select {
				case finished <- id:
				case <-h.ctx.Done():
				}
			}()
		}
	}
	refresh()
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		// A host with no active preview sleeps until the next explicit open.
		var tick <-chan time.Time
		if len(active) > 0 {
			tick = ticker.C
		}
		select {
		case <-h.ctx.Done():
			return
		case <-h.previewWake:
		case <-tick:
		case id := <-finished:
			delete(active, id)
		}
		refresh()
	}
}

// The metadata pass keeps idle previews from hashing their entire tree several
// times per second. A periodic content check also catches timestamp-preserving
// writers. Runtime build snapshots have their own digest of the actual bytes.
type previewSource struct {
	meta, digest string
	checked      time.Time
}

func (w *previewSource) read(ctx context.Context, h *Host, p previewRecord) (string, error) {
	root, err := openProject(p.workspace, p.folder)
	if err != nil {
		return "", err
	}
	defer root.Close()
	sum := sha256.New()
	err = fs.WalkDir(root.dir.FS(), ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err = ctx.Err(); err != nil || path == "." {
			return err
		}
		_, why := skipPath(path, entry.IsDir())
		if why != "" || hiddenFromRun(entry.Name()) {
			if entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if entry.IsDir() {
			return nil
		}
		info, err := entry.Info()
		if err == nil {
			fmt.Fprintf(sum, "%s\x00%d\x00%d\x00%d\n", path, info.Mode(), info.Size(), info.ModTime().UnixNano())
		}
		return err
	})
	if err != nil {
		return "", err
	}
	meta := hex.EncodeToString(sum.Sum(nil))
	if w.meta == meta && time.Since(w.checked) < 30*time.Second {
		return w.digest, nil
	}
	src, err := h.collectProject(ctx, p.workspace, p.folder, nil)
	if err != nil {
		return "", err
	}
	digest := src.tree.Digest()
	if len(src.warnings) > 0 {
		// Include new links/special files in the observation so a failed
		// source can recover as soon as the offending path is removed.
		digest = orderDigest(digest, column(src.warnings))
	}
	w.meta, w.digest, w.checked = meta, digest, time.Now()
	return digest, nil
}

type previewBuildResult struct {
	run       webservice.BuildRun
	err       error
	epoch     int
	operation string
}

func (h *Host) watchPreview(id string) {
	p, err := h.previewByID(h.ctx, id)
	if err != nil {
		return
	}
	ctx, cancel := context.WithCancel(h.ctx)
	var builds sync.WaitGroup
	defer func() { cancel(); builds.Wait() }()
	ticker := time.NewTicker(previewPoll)
	defer ticker.Stop()
	completed := make(chan previewBuildResult, 1)
	busy := false
	var source previewSource
	var observed string
	var stable time.Time
	recovering := true
	checkedRuntime := false
	epoch := p.epoch
	for {
		p, err = h.previewByID(ctx, id)
		if err != nil || epoch != p.epoch && p.state != "stopping" {
			return
		}
		if !h.previewLive(ctx, &p) {
			return
		}
		if h.previewsSupported() {
			if !checkedRuntime {
				checkedRuntime = h.resumePreviewRuntime(ctx, p)
				if !checkedRuntime {
					select {
					case <-ctx.Done():
						return
					case <-ticker.C:
					}
					continue
				}
			}
			scanStart := time.Now()
			digest, sourceErr := source.read(ctx, h, p)
			// Bound background CPU for an unusually large tree or slow disk.
			ticker.Reset(max(previewPoll, min(2*time.Second, 3*time.Since(scanStart))))
			if sourceErr != nil {
				// Read errors are retried, including a file being renamed
				// in the middle of a scan. Return messages never carry paths.
				digest = "unreadable:" + codeOf(sourceErr)
			}
			if digest != observed {
				if observed != "" || p.digest != "" && p.digest != digest {
					h.touchPreviewSource(ctx, p)
				}
				observed, stable = digest, time.Now()
			}
			changed := p.digest != digest
			interrupted := recovering && p.state == "building"
			if !busy && (changed || interrupted || p.state == "queued") && time.Since(stable) >= previewQuiet {
				operation := randomID("preview-build-")
				if interrupted && !changed && p.operation != "" {
					operation = p.operation
				}
				if h.beginPreviewBuild(ctx, p, digest, operation) {
					busy = true
					recovering = false
					builds.Add(1)
					go func(p previewRecord, op string, sourceErr error) {
						defer builds.Done()
						r := previewBuildResult{epoch: p.epoch, operation: op, err: sourceErr}
						if r.err == nil {
							r.run, r.err = h.buildPreview(ctx, p, op)
						}
						completed <- r
					}(p, operation, sourceErr)
				}
			}
		}
		select {
		case <-ctx.Done():
			return
		case r := <-completed:
			busy = false
			h.finishPreviewBuild(ctx, p, r)
		case <-ticker.C:
		}
	}
}

// The worker abandons a deleted or unauthorized copy even while a build is
// running. Actual disposal is retried after an interrupted stop.
func (h *Host) previewLive(ctx context.Context, p *previewRecord) bool {
	unlock, err := h.previewLocks.lock(ctx, p.workspace+"\x00"+p.unit)
	if err != nil {
		return false
	}
	defer unlock()
	record, err := h.previewByID(ctx, p.id)
	if err != nil {
		return false
	}
	if record.epoch != p.epoch && record.state != "stopping" {
		return false
	}
	*p = record
	if p.state == "inactive" {
		return false
	}
	userCtx := WithWorkspaceAccount(ctx, p.owner, p.account)
	u, access := h.EditableUnit(userCtx, p.owner, p.unit)
	binding := h.previewBinding(ctx, *p)
	if codeOf(binding) == CodeNotFound && access == nil && !p.stopped() {
		// Renaming the actual copy preserves its identity. Discover only on
		// disappearance, under the same workspace lock as checkout.
		unlockCopy, lockErr := h.lockWorkspace(ctx, p.workspace)
		if lockErr != nil {
			return false
		}
		b, findErr := h.findCopy(ctx, p.workspace, u, "")
		if findErr == nil && b != nil && b.folder != p.folder {
			if _, findErr = h.db.ExecContext(ctx, "UPDATE workspace_previews SET folder=? WHERE id=? AND epoch=?", b.folder, p.id, p.epoch); findErr == nil {
				p.folder = b.folder
				binding = h.previewBinding(ctx, *p)
			}
		}
		unlockCopy()
	}
	orphaned := codeOf(access) == CodeNotFound || codeOf(binding) == CodeNotFound
	if p.state == "stopping" || p.expires <= stamp(h.now()) || orphaned {
		if err = h.retirePreview(ctx, p); err == nil && orphaned {
			_, _ = h.db.ExecContext(ctx, "DELETE FROM workspace_previews WHERE id=? AND state='inactive'", p.id)
		}
		// a failure leaves a durable stopping row
		return false
	}
	return access == nil && binding == nil
}

// Reconcile the two durable stores after a process restart. A valid lease can
// rebuild an interrupted candidate, including when no runtime survived startup.
func (h *Host) resumePreviewRuntime(ctx context.Context, p previewRecord) bool {
	unlock, err := h.previewLocks.lock(ctx, p.workspace+"\x00"+p.unit)
	if err != nil {
		return false
	}
	defer unlock()
	current, err := h.previewByID(ctx, p.id)
	if err != nil || current.epoch != p.epoch || current.stopped() || current.expires <= stamp(h.now()) {
		return false
	}
	runtime := h.services.(previewRuntime)
	status, err := runtime.WorkspacePreviewRuntime(p.owner, p.id)
	if err != nil {
		if codeOf(err) != CodeNotFound {
			return false
		}
		if err = runtime.ReserveWorkspacePreview(ctx, p.owner, p.id, unstamp(current.expires)); err != nil {
			return false
		}
	}
	if current.state == "ready" && status.CurrentServiceID == "" {
		_, err = h.db.ExecContext(ctx, "UPDATE workspace_previews SET state='queued' WHERE id=? AND epoch=?", p.id, p.epoch)
	}
	return err == nil
}

func (h *Host) touchPreviewSource(ctx context.Context, p previewRecord) {
	unlock, err := h.previewLocks.lock(ctx, p.workspace+"\x00"+p.unit)
	if err != nil {
		return
	}
	defer unlock()
	current, err := h.previewByID(ctx, p.id)
	if err == nil && current.epoch == p.epoch && !current.stopped() && current.expires > stamp(h.now()) {
		_ = h.renewPreview(ctx, &current)
	}
}

func (h *Host) beginPreviewBuild(ctx context.Context, p previewRecord, digest, operation string) bool {
	rows, err := h.db.ExecContext(ctx, `UPDATE workspace_previews SET state='building',digest=?,operation=?,failure='',build_id='' WHERE id=? AND epoch=? AND state NOT IN ('stopping','inactive') AND expires>?`,
		digest, operation, p.id, p.epoch, stamp(h.now()))
	if err != nil {
		return false
	}
	n, err := rows.RowsAffected()
	return err == nil && n == 1
}

func (h *Host) buildPreview(ctx context.Context, p previewRecord, op string) (webservice.BuildRun, error) {
	userCtx := WithWorkspaceAccount(ctx, p.owner, p.account)
	u, err := h.EditableUnit(userCtx, p.owner, p.unit)
	if err != nil {
		return webservice.BuildRun{}, err
	}
	if err = h.previewBinding(ctx, p); err != nil {
		return webservice.BuildRun{}, err
	}
	c, err := h.readCopy(p.workspace, p.folder, p.unit)
	if err != nil {
		return webservice.BuildRun{}, err
	}
	if err = runnable(c.manifest, h.services.Capabilities()); err != nil {
		return webservice.BuildRun{}, err
	}
	spec := h.sourceSpec(u, c.manifest, false)
	spec.ProjectRoot, spec.Test = c.folder, nil
	// Manifest defaults are source. Never import configured variables, secret
	// names, secret values, or the running service's data into a preview.
	for _, v := range h.variables(Unit{}, c.manifest, c.manifest.secretNames()) {
		spec.Env = append(spec.Env, webservice.EnvVar{Name: v.Name, Value: v.Value})
	}
	scope := webservice.Scope{Owner: p.owner, Session: p.id, Workspace: p.workspace}
	return h.services.(previewRuntime).BuildWorkspacePreview(ctx, scope, p.id, spec, op)
}

func (h *Host) finishPreviewBuild(ctx context.Context, p previewRecord, r previewBuildResult) {
	state, failure, inc := "ready", "", 1
	if r.err != nil || r.run.State != webservice.RunSucceeded {
		state, inc = "failed", 0
		e := r.run.Error
		if r.err != nil {
			e = asError(r.err)
		}
		if e == nil {
			e = &webservice.Error{Code: webservice.CodeBuildFailed}
		}
		// Compiler output may contain source text; only the failure category
		// and numeric build step are part of this shared status.
		public := webservice.Error{Code: e.Code, Retryable: e.Retryable, Message: "the replacement preview could not be built or started"}
		switch e.Code {
		case CodeManifestInvalid:
			public.Message = "check the workspace pogo-web.json manifest"
		case webservice.CodeBuildFailed:
			public.Message = "a preview build step failed"
			for i, step := range r.run.Steps {
				if step.State == webservice.RunFailed {
					public.Message = fmt.Sprintf("preview build step %d failed (exit %d)", i+1, step.ExitCode)
					break
				}
			}
		case "HEALTH_CHECK_FAILED":
			public.Message = "the replacement preview failed its health check"
		}
		if excerpt := h.previewExcerpt(ctx, p.unit, previewFailureText(r)); excerpt != "" {
			public.Details = map[string]any{"excerpt": excerpt}
		}
		failure = column(public)
	}
	_, _ = h.db.ExecContext(ctx, `UPDATE workspace_previews SET state=?,generation=generation+?,build_id=?,failure=? WHERE id=? AND epoch=? AND operation=? AND state='building'`, state, inc, r.run.ID, failure, p.id, r.epoch, r.operation)
}
