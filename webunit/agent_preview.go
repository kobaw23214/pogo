package webunit

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/yosukeno/pogo/webservice"
)

// An Agent looks at its working copy running before it proposes it. What it
// looks at is the copy's private preview, the one the owner starts from the
// conversation's service bar: one per copy, in a sandbox like the service's
// own, built again as the copy changes and stopped 30 minutes after it was last
// used. The Agent starts it, reads it and stops it in its owner's name, for the
// services it may build; the owner sees it run and can stop it.

// PreviewPrefix begins the ID of a preview.
const PreviewPrefix = "wp_"

// AgentPreview is a preview as the Agent that started it is told of it.
type AgentPreview struct {
	PreviewView
	Unit   string
	Folder string
	// Epoch is the start of the preview this is about: its address stops
	// working when the preview is stopped, even when it is started again.
	Epoch int
}

// agentStart is a preview an Agent started: in which conversation, and which
// start of it.
type agentStart struct {
	session, agent string
	epoch          int
}

func previewNotFound() *webservice.Error { return fail(CodeNotFound, "preview not found") }

// StartAgentPreview starts the preview of a working copy in the conversation's
// workspace, or keeps the one that runs, and waits up to wait for it to have
// been built from the copy as it is now. An empty unit is the copy's own.
func (h *Host) StartAgentPreview(ctx context.Context, w Work, unit, folder string, wait time.Duration) (AgentPreview, error) {
	target, err := buildMarkUnit(w.Workspace, folder, unit)
	if err != nil {
		return AgentPreview{}, err
	}
	release, err := h.HoldWorkspaceAccess(ctx, target)
	if err != nil {
		return AgentPreview{}, err
	}
	u, err := h.copyUnit(ctx, w, target, false)
	var view PreviewView
	if err == nil {
		view, err = h.OpenWorkspacePreview(ctx, w, target, folder)
	}
	release()
	if err != nil {
		return AgentPreview{}, err
	}
	p, err := h.previewByID(ctx, view.PreviewID)
	if err != nil {
		return AgentPreview{}, err
	}
	if !p.stopped() {
		h.mu.Lock()
		if h.agentStarts == nil {
			h.agentStarts = map[string]agentStart{}
		}
		h.agentStarts[p.id] = agentStart{session: w.Session, agent: w.Agent, epoch: p.epoch}
		h.mu.Unlock()
		h.changed(u)
	}
	if p, err = h.awaitPreview(ctx, p, wait); err != nil {
		return AgentPreview{}, err
	}
	return h.agentPreviewOf(ctx, p), nil
}

// awaitPreview waits for a preview to be built from its copy as it is when
// asked, or to stop; the wait ending first is no failure.
func (h *Host) awaitPreview(ctx context.Context, p previewRecord, wait time.Duration) (previewRecord, error) {
	var source previewSource
	want, err := source.read(ctx, h, p)
	if err != nil {
		// What the watcher builds from an unreadable copy is named the same.
		want = "unreadable:" + codeOf(err)
	}
	deadline := time.NewTimer(wait)
	defer deadline.Stop()
	tick := time.NewTicker(previewPoll)
	defer tick.Stop()
	for {
		if p.stopped() || p.expires <= stamp(h.now()) || p.digest == want && (p.state == "ready" || p.state == "failed") {
			return p, nil
		}
		select {
		case <-ctx.Done():
			return p, ctx.Err()
		case <-deadline.C:
			return p, nil
		case <-tick.C:
		}
		if p, err = h.previewByID(ctx, p.id); err != nil {
			return p, err
		}
	}
}

func (h *Host) agentPreviewOf(ctx context.Context, p previewRecord) AgentPreview {
	v := h.previewView(ctx, p, true)
	// A stopped preview is still known by its ID to whoever asks of it.
	v.PreviewID = p.id
	if v.Error != nil && v.State == "failed" && p.buildID != "" {
		// The Agent is told what the build of its own copy printed, as build
		// tells it: the shared status keeps four lines without a path, which
		// often leaves out the one that says what is wrong.
		if printed := h.agentPreviewExcerpt(ctx, p); printed != "" {
			v.Error.Details = map[string]any{"excerpt": printed}
		}
	}
	return AgentPreview{PreviewView: v, Unit: p.unit, Folder: p.folder, Epoch: p.epoch}
}

// agentPreviewExcerpt is the end of what a preview's failed build printed,
// without secret values or terminal controls; "" where it cannot be read.
func (h *Host) agentPreviewExcerpt(ctx context.Context, p previewRecord) string {
	platform, ok := h.services.(interface {
		WorkspacePreviewBuild(string, string, string) (webservice.BuildRun, error)
	})
	if !ok {
		return ""
	}
	run, err := platform.WorkspacePreviewBuild(p.owner, p.id, p.buildID)
	if err != nil || run.Excerpt == "" || !utf8.ValidString(run.Excerpt) {
		return ""
	}
	var owner string
	if h.db.QueryRowContext(ctx, "SELECT owner FROM units WHERE id=?", p.unit).Scan(&owner) != nil {
		return ""
	}
	secrets, err := h.values(ctx, owner, p.unit, nil)
	if err != nil {
		return "" // a lost key: nothing is safe to tell
	}
	values := make([]string, 0, len(secrets))
	for _, v := range secrets {
		values = append(values, v)
	}
	text := previewTerminalEscape.ReplaceAllString(webservice.RedactLogSecrets(run.Excerpt, values), "")
	text = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' || !unicode.IsControl(r) && !unicode.Is(unicode.Cf, r) {
			return r
		}
		return -1
	}, text)
	return strings.TrimSpace(lastOf(webservice.RedactLogSecrets(text, values), reportExcerpt))
}

// agentPreview is a preview the conversation's Agent may read and stop: of a
// copy in the conversation's workspace, run in the conversation's account, of
// a service the Agent may build.
func (h *Host) agentPreview(ctx context.Context, w Work, id string) (previewRecord, Unit, error) {
	p, err := h.previewByID(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return p, Unit{}, previewNotFound()
	}
	if err != nil {
		return p, Unit{}, err
	}
	if p.owner != w.Owner || p.account != editorAccount(ctx, w.Owner) || p.workspace != filepath.Clean(w.Workspace) {
		return p, Unit{}, previewNotFound()
	}
	u, err := h.copyUnit(ctx, w, p.unit, false)
	if err != nil {
		return p, Unit{}, previewNotFound()
	}
	return p, u, nil
}

// AgentPreviewStatus is how a preview does.
func (h *Host) AgentPreviewStatus(ctx context.Context, w Work, id string) (AgentPreview, error) {
	p, _, err := h.agentPreview(ctx, w, id)
	if err != nil {
		return AgentPreview{}, err
	}
	return h.agentPreviewOf(ctx, p), nil
}

// AgentPreviewLogs reads what the preview's running candidate printed.
func (h *Host) AgentPreviewLogs(ctx context.Context, w Work, id, cursor string, limit int) (webservice.LogPage, error) {
	p, _, err := h.agentPreview(ctx, w, id)
	if err != nil {
		return webservice.LogPage{}, err
	}
	platform, ok := h.services.(interface {
		WorkspacePreviewLogs(context.Context, string, string, string, int) (webservice.LogPage, error)
	})
	if !ok || !h.previewsSupported() {
		return webservice.LogPage{}, webservice.Fail("FEATURE_UNAVAILABLE", "the platform cannot read a preview's logs")
	}
	if p.stopped() || p.expires <= stamp(h.now()) {
		return webservice.LogPage{EOF: true}, nil
	}
	return platform.WorkspacePreviewLogs(ctx, p.owner, p.id, cursor, limit)
}

// StopAgentPreview stops a preview, as its owner does from the service bar.
func (h *Host) StopAgentPreview(ctx context.Context, w Work, id string) (AgentPreview, error) {
	p, u, err := h.agentPreview(ctx, w, id)
	if err != nil {
		return AgentPreview{}, err
	}
	release, err := h.HoldWorkspaceAccess(ctx, p.unit)
	if err != nil {
		return AgentPreview{}, err
	}
	defer release()
	view, err := h.StopWorkspacePreview(ctx, w, p.unit, p.folder)
	if err != nil {
		return AgentPreview{}, err
	}
	h.forgetAgentStart(p.id)
	h.changed(u)
	view.PreviewID = p.id
	return AgentPreview{PreviewView: view, Unit: p.unit, Folder: p.folder}, nil
}

func (h *Host) forgetAgentStart(id string) {
	h.mu.Lock()
	delete(h.agentStarts, id)
	h.mu.Unlock()
}

// UnitPreview is a preview that runs of one of a service's working copies, as
// the service's page lists it.
type UnitPreview struct {
	PreviewID string            `json:"preview_id"`
	Folder    string            `json:"project_root"`
	State     string            `json:"state"`
	Ready     bool              `json:"ready"`
	ExpiresAt *time.Time        `json:"expires_at,omitempty"`
	Error     *webservice.Error `json:"error,omitempty"`
	// Agent is set on one an Agent started, with the conversation it did, and
	// what that is called where whoever knows the conversations says.
	Agent        bool   `json:"agent,omitempty"`
	Session      string `json:"session_id,omitempty"`
	SessionTitle string `json:"session_title,omitempty"`
}

// UnitPreviews are the previews of a service's copies that run for an
// account: the ones it opens and stops from the service's page.
func (h *Host) UnitPreviews(ctx context.Context, actor, unit string) ([]UnitPreview, error) {
	if _, err := h.EditableUnit(ctx, actor, unit); err != nil {
		return nil, err
	}
	rows, err := h.db.QueryContext(ctx, "SELECT "+previewColumns+" FROM workspace_previews WHERE unit=? AND owner=? AND account=? AND state NOT IN ('inactive','stopping') AND expires>?",
		unit, actor, editorAccount(ctx, actor), stamp(h.now()))
	if err != nil {
		return nil, err
	}
	var found []previewRecord
	for rows.Next() {
		p, err := scanPreview(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		found = append(found, p)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return nil, err
	}
	out := []UnitPreview{}
	for _, p := range found {
		v := h.previewView(ctx, p, false)
		item := UnitPreview{PreviewID: p.id, Folder: p.folder, State: v.State, Ready: v.Ready, ExpiresAt: v.ExpiresAt, Error: v.Error}
		h.mu.Lock()
		if start, ok := h.agentStarts[p.id]; ok && start.epoch == p.epoch {
			item.Agent, item.Session = true, start.session
		}
		h.mu.Unlock()
		out = append(out, item)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Folder < out[j].Folder || out[i].Folder == out[j].Folder && out[i].PreviewID < out[j].PreviewID
	})
	return out, nil
}

// StopUnitPreview stops one of the previews a service's page lists. Stopping
// what is stopped already is nothing, so there is nothing to repeat.
func (h *Host) StopUnitPreview(ctx context.Context, actor, unit, id string) error {
	u, err := h.EditableUnit(ctx, actor, unit)
	if err != nil {
		return err
	}
	p, err := h.previewByID(ctx, id)
	if errors.Is(err, sql.ErrNoRows) || err == nil && (p.unit != unit || p.owner != actor || p.account != editorAccount(ctx, actor)) {
		return previewNotFound()
	}
	if err != nil {
		return err
	}
	unlock, err := h.previewLocks.lock(ctx, p.workspace+"\x00"+p.unit)
	if err != nil {
		return err
	}
	if p, err = h.previewByID(ctx, id); err == nil && p.state != "inactive" {
		err = h.retirePreview(ctx, &p)
	}
	unlock()
	if err != nil {
		return err
	}
	wakeUp(h.previewWake)
	h.forgetAgentStart(id)
	h.changed(u)
	return nil
}

// AuthorizeAgentPreview lets in the native browser an Agent was given a
// preview's address for: while that start of the preview runs, the service is
// still one the Agent works on, and the account that runs the preview may still
// edit it.
func (h *Host) AuthorizeAgentPreview(ctx context.Context, id string, epoch int, agent string, touch bool) (PreviewView, error) {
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
	if p, err = h.previewByID(ctx, id); err != nil {
		return PreviewView{}, notFound()
	}
	if agent == "" || p.epoch != epoch || p.stopped() || p.expires <= stamp(h.now()) || !h.previewsSupported() {
		return PreviewView{}, notFound()
	}
	u, err := h.EditableUnit(WithWorkspaceAccount(ctx, p.owner, p.account), p.owner, p.unit)
	if err != nil || u.Agent != agent {
		return PreviewView{}, notFound()
	}
	if err = h.previewBinding(ctx, p); err != nil {
		return PreviewView{}, notFound()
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
