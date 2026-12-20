package webunit

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/yosukeno/pogo/webservice"
)

// An Agent works on the services that are on it, for the account its
// conversation belongs to: it takes a copy of one's source, builds and tests
// it, and asks for it to be put into use. It decides nothing about a service.

// Work is where an Agent's order comes from, as the host bound it. Operation
// names the order within its conversation. What an Agent does with a service it
// does in its owner's name.
type Work struct {
	Owner     string
	Agent     string
	Session   string
	Workspace string
	Operation string
	By        string // authenticated human actor, for workspace actions
}

// Standing reports whether there is a service on an Agent.
func (h *Host) Standing(ctx context.Context, owner, agent string) bool {
	if agent == "" {
		return false
	}
	var one int
	return h.db.QueryRowContext(ctx, "SELECT 1 FROM units WHERE owner=? AND agent=? AND state=? LIMIT 1", owner, agent, UnitActive).Scan(&one) == nil
}

// agentUnit reads a service for an Agent. One on another Agent is not there,
// and one that is shared with the account to edit is its owner's to read and
// run (editorRefusal).
func (h *Host) agentUnit(ctx context.Context, w Work, id string) (Unit, error) {
	u, err := h.ownAgentUnit(ctx, w, id)
	if codeOf(err) == CodeNotFound {
		if refused := h.editorRefusal(ctx, w, id, ""); refused != nil {
			return Unit{}, refused
		}
	}
	return u, err
}

// ownAgentUnit is one of the account's own services on the Agent.
func (h *Host) ownAgentUnit(ctx context.Context, w Work, id string) (Unit, error) {
	u, err := h.owned(ctx, w.Owner, id)
	if err == nil && (u.Agent != w.Agent || w.Agent == "" || u.State != UnitActive) {
		err = notFound()
	}
	if err != nil {
		return Unit{}, err
	}
	return u, nil
}

// editorRefusal is the refusal of what the owner of a service keeps for
// themselves, where the service is shared with the Agent's account to edit and
// is on the Agent: the account sees it listed, so it is told why, not that
// there is no such service. ask names a request of the owner (askWords); empty,
// it is about reading how the service runs, its versions and backups, or
// proposing a version. Nil for any other service: that one is not there.
func (h *Host) editorRefusal(ctx context.Context, w Work, id, ask string) error {
	if w.Agent == "" || id == "" {
		return nil
	}
	shared, err := h.EditableUnit(ctx, w.Owner, id)
	if err != nil || shared.Owner == w.Owner || shared.Agent != w.Agent {
		return nil
	}
	text := fmt.Sprintf("“%s” is shared with this account to edit: only its owner reads how it runs, its versions and backups, and proposes or puts a version into use. As an editor you can checkout, build, test and preview it and read its builds; the user saves a candidate version from the workspace service bar, for its owner to decide", shared.Name)
	if ask != "" {
		text = fmt.Sprintf("“%s” is shared with this account to edit: only its owner asks for a %s, in their own panel or conversation. As an editor you can checkout, build, test and preview it", shared.Name, ask)
	}
	return failWith("PERMISSION_DENIED", text, map[string]any{"service_id": id, "role": "editor"})
}

// AgentWebsiteUnit is the service of the account's on the Agent that runs as
// a website's record: one that was kept from a conversation, by the ID its
// website had there. A conversation's own website, and anything of another
// account's or on another Agent, is none.
func (h *Host) AgentWebsiteUnit(ctx context.Context, w Work, website string) (Unit, error) {
	if w.Agent == "" || website == "" {
		return Unit{}, notFound()
	}
	return scanUnit(h.db.QueryRowContext(ctx, "SELECT "+unitColumns+" FROM units WHERE owner=? AND agent=? AND service=? AND state=? LIMIT 1", w.Owner, w.Agent, website, UnitActive))
}

// ordering gives an order its turn: the same one made twice at once is carried
// out once.
func (h *Host) ordering(ctx context.Context, w Work) (done func(), err error) {
	return h.orders.lock(ctx, w.Owner+"\x00"+w.Session+"\x00"+w.Operation)
}

// operation is the name the manager knows an order by. Conversations choose
// theirs without knowing of each other.
func (w Work) operation() string {
	sum := sha256.Sum256([]byte(w.Session + "\x00" + w.Operation))
	return "agent-" + hex.EncodeToString(sum[:20])
}

// CheckedOut is a version that was put into a workspace.
type CheckedOut struct {
	Unit    Unit   `json:"-"`
	Reused  bool   `json:"reused,omitempty"`
	Latest  int    `json:"latest_version,omitempty"`
	Name    string `json:"name"`
	Version int    `json:"service_version"`
	Folder  string `json:"project_root"`
	Files   int    `json:"files"`
	Bytes   int64  `json:"bytes"`
}

// Checkout puts a version of a service into a folder of the workspace: the
// newest when version names none, a folder named like the service when it is
// empty.
func (h *Host) Checkout(ctx context.Context, w Work, unit, folder string, version webservice.VersionRef) (CheckedOut, error) {
	release, err := h.HoldWorkspaceAccess(ctx, unit)
	if err != nil {
		return CheckedOut{}, err
	}
	defer release()
	out, err := h.checkoutFor(ctx, w, unit, folder, version, false)
	if err != nil {
		return out, h.labelled(context.WithoutCancel(ctx), unit, err)
	}
	return out, nil
}

// remember records what an order came to.
func (h *Host) remember(ctx context.Context, w Work, u Unit, a action, what, detail string) error {
	return h.tx(ctx, func(tx *sql.Tx) error {
		now := h.now()
		if err := putAction(tx, w.Owner, w.Session, w.Operation, a, now); err != nil {
			return err
		}
		by := w.By
		if by == "" {
			by = w.Owner
			if w.Owner == u.Owner {
				by = u.CreatedBy
			}
		}
		return audit(tx, now, u.Owner, u.ID, by, what, detail)
	})
}

// copySpec is what a working copy's manifest says, as far as building or
// testing it goes: its values and secrets are for a service that runs.
func (h *Host) copySpec(ctx context.Context, u Unit, c workingCopy, purpose string) (webservice.Spec, error) {
	spec := h.sourceSpec(u, c.manifest, false)
	spec.ProjectRoot, spec.Test = c.folder, nil
	steps := c.manifest.Build
	if purpose == webservice.PurposeTest {
		if len(c.manifest.Test) == 0 {
			return spec, fail(CodeInvalidArgument, "the manifest of "+c.folder+" has no test steps")
		}
		spec.Test, steps = c.manifest.Test, c.manifest.Test
	}
	return spec, stepsRun(c.manifest, steps, h.services.Capabilities())
}

// BuildCopy has a working copy built, or tested. The run goes on whether or not
// anyone waits for it.
func (h *Host) BuildCopy(ctx context.Context, w Work, unit, folder, purpose string) (Unit, webservice.BuildRun, error) {
	// A repeated order may outlive its directory. Resolve its original
	// service before taking the ACL lock, and verify the same ID again on
	// admission. The grant, operation and workspace locks are always taken
	// in that order, including when a panel and an Agent run concurrently.
	digest := orderDigest(purpose, unit, folder)
	target := unit
	if target == "" {
		prior, err := h.findAction(ctx, w.Owner, w.Session, w.Operation, digest)
		if err != nil {
			return Unit{}, webservice.BuildRun{}, err
		}
		if prior != nil {
			target = prior.unit
		} else {
			target, err = buildMarkUnit(w.Workspace, folder, "")
			if err != nil {
				return Unit{}, webservice.BuildRun{}, err
			}
		}
	}
	release, err := h.HoldWorkspaceAccess(ctx, target)
	if err != nil {
		return Unit{}, webservice.BuildRun{}, err
	}
	defer release()
	return h.buildCopy(ctx, w, target, folder, purpose, digest, false)
}

func buildMarkUnit(workspace, folder, unit string) (string, error) {
	valid, err := copyFolder(folder)
	if err != nil {
		return "", err
	}
	mark, err := markAt(workspace, valid)
	if err != nil {
		return "", webservice.Fail("INVALID_PROJECT_ROOT", "there is no accessible working copy in "+valid)
	}
	if mark == nil || unit != "" && unit != mark.Unit {
		return "", fail(CodeInvalidArgument, "the folder is not a working copy of this service")
	}
	return mark.Unit, nil
}

func (h *Host) buildCopy(ctx context.Context, w Work, unit, folder, purpose, digest string, panel bool) (Unit, webservice.BuildRun, error) {
	none := webservice.BuildRun{}
	done, err := h.ordering(ctx, w)
	if err != nil {
		return Unit{}, none, err
	}
	defer done()
	unlock, err := h.lockWorkspace(ctx, w.Workspace)
	if err != nil {
		return Unit{}, none, err
	}
	defer unlock()
	prior, err := h.findAction(ctx, w.Owner, w.Session, w.Operation, digest)
	if err != nil {
		return Unit{}, none, err
	}
	if prior != nil {
		if unit != prior.unit {
			return Unit{}, none, fail(CodeInvalidArgument, "the original build belongs to another service")
		}
		u, err := h.copyUnit(ctx, w, prior.unit, panel)
		if err != nil {
			return Unit{}, none, err
		}
		run, err := h.services.BuildRun(h.scope(u), prior.ref)
		if codeOf(err) == webservice.CodeBuildNotFound {
			err = fail("OPERATION_RESULT_EXPIRED", "what this operation came to is not known any more; it was not repeated")
		}
		return u, run, err
	}
	if _, err := buildMarkUnit(w.Workspace, folder, unit); err != nil {
		return Unit{}, none, err
	}
	u, err := h.copyUnit(ctx, w, unit, panel)
	if err != nil {
		return Unit{}, none, err
	}
	c, err := h.workspaceCopyBase(ctx, w, u, folder)
	if err != nil {
		return Unit{}, none, err
	}
	spec, err := h.copySpec(ctx, u, c, purpose)
	if err != nil {
		return Unit{}, none, err
	}
	scope := h.scope(u)
	scope.Workspace = w.Workspace
	run, err := h.services.Build(ctx, scope, webservice.BuildOrder{OperationID: w.operation(), ServiceID: u.Service, Spec: spec, Purpose: purpose})
	if err != nil {
		return Unit{}, none, err
	}
	what := "build"
	if purpose == webservice.PurposeTest {
		what = "test"
	}
	return u, run, h.remember(context.WithoutCancel(ctx), w, u, action{digest: digest, unit: u.ID, ref: run.ID}, what, run.ID)
}

// AgentBuild reads a build run of one of an Agent's services.
func (h *Host) AgentBuild(ctx context.Context, w Work, build string) (Unit, webservice.BuildRun, error) {
	if w.Agent == "" {
		return Unit{}, webservice.BuildRun{}, fail(webservice.CodeBuildNotFound, "build not found")
	}
	units, err := h.list(ctx, unitsOfEditorAgent(unitColumns), w.Owner, w.Agent, editorAccount(ctx, w.Owner), w.Owner, w.Agent)
	if err != nil {
		return Unit{}, webservice.BuildRun{}, err
	}
	for _, u := range units {
		run, err := h.services.BuildRun(h.scope(u), build)
		if err == nil {
			h.sawRun(run)
			return u, run, nil
		}
		if code := codeOf(err); code != webservice.CodeBuildNotFound && code != CodeNotFound {
			return Unit{}, webservice.BuildRun{}, err
		}
	}
	return Unit{}, webservice.BuildRun{}, fail(webservice.CodeBuildNotFound, "build not found")
}

// AgentBuilds lists the build runs of one of an Agent's services.
func (h *Host) AgentBuilds(ctx context.Context, w Work, unit string) ([]Build, error) {
	u, err := h.copyUnit(ctx, w, unit, false)
	if err != nil {
		return nil, err
	}
	return h.Builds(ctx, u.Owner, u.ID)
}

// WaitForBuild waits for a build run of a service to be over, for at most this
// long.
func (h *Host) WaitForBuild(ctx context.Context, u Unit, build string, wait time.Duration) (webservice.BuildRun, error) {
	run, err := h.services.WaitBuildRun(ctx, h.scope(u), build, wait)
	if err == nil {
		h.sawRun(run) // it is waited for by an Agent, which is shown it
	}
	return run, err
}

// An editor's grant or the Agent binding may change during a long build.
// Wait outside the ACL lock and authorize the final receipt at delivery.
func (h *Host) WaitForAgentBuild(ctx context.Context, w Work, u Unit, build string, wait time.Duration) (webservice.BuildRun, error) {
	run, err := h.WaitForBuild(ctx, u, build, wait)
	if _, accessErr := h.copyUnit(ctx, w, u.ID, false); accessErr != nil {
		return webservice.BuildRun{}, accessErr
	}
	return run, err
}

// ReadBuild reads what a step of a build run printed.
func (h *Host) ReadBuild(ctx context.Context, u Unit, build string, step int, cursor string, limit int) (webservice.LogPage, error) {
	return h.services.BuildRunLogs(ctx, h.scope(u), build, step, cursor, limit)
}

// StopBuild cancels a build run of one of an Agent's services.
func (h *Host) StopBuild(ctx context.Context, w Work, build string) (Unit, webservice.BuildRun, error) {
	u, run, err := h.AgentBuild(ctx, w, build)
	if err == nil && u.Owner != w.Owner {
		return Unit{}, webservice.BuildRun{}, fail(webservice.CodeBuildNotFound, "build not found")
	}
	if err != nil || run.Over() {
		return u, run, err
	}
	if run, err = h.services.CancelBuildRun(ctx, h.scope(u), build); err != nil {
		return u, run, err
	}
	return u, run, h.record(context.WithoutCancel(ctx), w.Owner, u.ID, u.CreatedBy, "cancel", build)
}

// ---- proposing ----

// Asking is how a person is asked, as the host provides for it.
type Asking struct {
	// Answered refuses where nobody would answer. Nothing is stored then.
	Answered func() error
	// Ask shows the card and waits for an answer. It is the only place a person
	// is asked, and it ends without one when the context does.
	Ask func(context.Context, Card) (Answer, error)
	// Keep stores a proposal that nobody can be asked about (Answered refuses
	// with NobodyToAsk) to wait for its owner, instead of refusing it. The
	// owner is told of it (NoticeProposed), and decides in the panel.
	Keep bool
	// Place is what the conversation is called, for the owner to know a kept
	// one by.
	Place func() string
}

// Answer is what a person said. Neither means that nobody decided.
type Answer struct {
	Accepted, Declined bool
	Reason             string
	// Name is the name a person gave a new service on its card, where they
	// changed it (AskCreate).
	Name string
}

// Card is what a person is shown of a request. Files is against the version in
// use, which is not always the one the proposal is based on.
type Card struct {
	Unit         string `json:"service_id"`
	Name         string `json:"name"`
	Version      int    `json:"service_version"`
	VersionLabel string `json:"service_version_label"`
	Current      int    `json:"current_version,omitempty"`
	CurrentLabel string `json:"current_version_label,omitempty"`
	Base         int    `json:"based_on"`
	BaseLabel    string `json:"based_on_label,omitempty"`
	Request      string `json:"request_id"`
	Message      string `json:"message"`
	Files        Counts `json:"files"`
	// Changes is the first of those files.
	Changes []Changed `json:"changes"`
	Tests   *Tests    `json:"tests,omitempty"`
	Session string    `json:"session"`
}

// cardChanges is how many of them a card lists.
const cardChanges = 20

// Proposal is what a proposal came to so far. Run is what puts the version into
// use, once it was accepted.
type Proposal struct {
	Unit    Unit
	Request Request
	Run     *webservice.BuildRun
	// Failure is why the version could not be put into use although it was
	// accepted. The request waits on then.
	Failure error
	// Kept: nobody could be asked, and the request waits for its owner.
	Kept bool

	folder string    // the working copy
	copied [2]Origin // what it was marked as, and is
	asIs   bool      // its tests are of what is stored, under the manifest in use
}

// Propose stores a working copy as the next version of its service and asks the
// owner whether it is put into use. The answer may also be given in the panel,
// or later. Proposed again under the same name, it is answered from what is
// stored and nobody is asked. label is what the version is called, empty for
// the next one of the day.
func (h *Host) Propose(ctx context.Context, w Work, unit, folder, message, label string, asking Asking) (Proposal, error) {
	done, err := h.ordering(ctx, w)
	if err != nil {
		return Proposal{}, err
	}
	p, fresh, err := h.storeProposal(ctx, w, unit, folder, message, label, asking)
	var decided <-chan struct{}
	release := func() {}
	if err == nil && fresh {
		decided, release = h.await(p.Request.ID)
	}
	done()
	if err != nil || !fresh {
		return p, err
	}
	defer release()
	u, r, after := p.Unit, p.Request, context.WithoutCancel(ctx)
	if now, err := h.request(ctx, u.ID, r.ID); err != nil || now.State != RequestPending {
		return h.proposed(ctx, w, u.ID, r.ID, err) // decided before anyone waited for it
	}
	if u.Config.SwapWhenTested && r.Tests.Pass() && p.asIs {
		// Its owner decided that beforehand, of what is run and tested the way it
		// was: what a service needs, and what its tests are, is not for an Agent to
		// decide.
		if _, _, err = h.Decide(after, w.Owner, u.ID, r.ID, true, "", u.CreatedBy); err == nil {
			err = h.automatic(after, r.ID)
		}
		return h.proposed(ctx, w, u.ID, r.ID, err)
	}
	if p.Kept {
		// Nobody is there to ask: it waits for its owner, who is told.
		h.tellProposed(u, r)
		kept, err := h.proposed(ctx, w, u.ID, r.ID, nil)
		kept.Kept = err == nil && kept.Request.State == RequestPending
		return kept, err
	}
	asked, stop := context.WithCancel(ctx)
	defer stop()
	go func() {
		select {
		case <-decided:
			stop() // in the panel
		case <-asked.Done():
		}
	}()
	answer, err := asking.Ask(asked, Card{
		Unit: u.ID, Name: u.Name, Version: r.Version, VersionLabel: r.Label, Current: r.Current, CurrentLabel: r.CurrentLabel, Base: r.Base, BaseLabel: r.BaseLabel,
		Request: r.ID, Message: r.Message, Files: r.Files, Changes: r.Changes[:min(len(r.Changes), cardChanges)], Tests: r.Tests, Session: w.Session,
	})
	switch {
	case err != nil:
		// Nobody could be asked after all: it is as if it had not been proposed,
		// unless it was decided in the panel meanwhile.
		pending, version, failed := h.withdraw(after, u, r, func(tx *sql.Tx) error {
			return h.revertWorkspaceBaseTx(after, tx, w, p.folder, p.copied[1], p.copied[0])
		})
		if version {
			if release, lockErr := h.lockWorkspace(after, w.Workspace); lockErr == nil {
				_ = h.advanceWorkspaceCopy(after, w, u, p.folder, p.copied[1], p.copied[0])
				release()
			}
		}
		h.changed(u)
		if pending || failed != nil {
			return Proposal{}, errors.Join(err, failed)
		}
		err = nil
	case answer.Accepted:
		_, _, err = h.Decide(after, w.Owner, u.ID, r.ID, true, "", u.CreatedBy)
	case answer.Declined:
		if _, _, err = h.Decide(after, w.Owner, u.ID, r.ID, false, asNote(answer.Reason), u.CreatedBy); err != nil && codeOf(err) != CodeRequestDecided {
			return Proposal{}, err
		}
	}
	return h.proposed(ctx, w, u.ID, r.ID, err)
}

// proposed reads what a proposal came to. One that was decided elsewhere first
// is what it was decided to be there.
func (h *Host) proposed(ctx context.Context, w Work, unit, request string, failure error) (Proposal, error) {
	switch code := codeOf(failure); {
	case code == CodeRequestDecided:
		failure = nil
	case failure != nil && code == "":
		return Proposal{}, failure
	}
	ctx = context.WithoutCancel(ctx)
	u, err := h.agentUnit(ctx, w, unit)
	if err != nil {
		return Proposal{}, err
	}
	p := Proposal{Unit: u}
	if p.Request, err = h.request(ctx, u.ID, request); err != nil {
		return Proposal{}, err
	}
	if p.Request.State == RequestPending {
		p.Failure = failure
	}
	if p.Request.BuildID != "" {
		if run, err := h.services.BuildRun(h.scope(u), p.Request.BuildID); err == nil {
			p.Run = &run
			h.sawRun(run)
		}
	}
	return p, nil
}

// proposalRunes is how long the message of a proposal may be.
const proposalRunes = 500

// storeProposal stores what is proposed. fresh is unset when it was before.
func (h *Host) storeProposal(ctx context.Context, w Work, unit, folder, message, label string, asking Asking) (p Proposal, fresh bool, err error) {
	note, err := cleanNote(message)
	if err != nil || note == "" || strings.ContainsAny(note, "\r\n") || utf8.RuneCountInString(note) > proposalRunes {
		return p, false, fail(CodeInvalidArgument, fmt.Sprintf("propose needs a message: one line on what changed, of at most %d characters", proposalRunes))
	}
	digest := orderDigest("propose", unit, folder, note)
	if label != "" {
		asked, err := ParseLabel(label)
		if err != nil {
			return p, false, err
		}
		label = asked.String()
		digest = orderDigest("propose", unit, folder, note, label)
	}
	prior, err := h.findAction(ctx, w.Owner, w.Session, w.Operation, digest)
	if err != nil {
		return p, false, err
	}
	if prior != nil {
		p, err = h.proposed(ctx, w, prior.unit, prior.ref, nil)
		return p, false, err
	}
	unlock, err := h.lockWorkspace(ctx, w.Workspace)
	if err != nil {
		return p, false, err
	}
	defer unlock()
	c, err := h.readCopy(w.Workspace, folder, unit)
	if err != nil {
		return p, false, err
	}
	u, err := h.agentUnit(ctx, w, c.mark.Unit)
	if err != nil {
		return p, false, err
	}
	c, err = h.workspaceCopyBase(ctx, w, u, c.folder)
	if err != nil {
		return p, false, err
	}
	// The conversations of an Agent share a workspace. What another one has made
	// of the copy since is not what this one has seen.
	based, seen := c.mark.Version, 0
	if seen, err = h.copied(ctx, w.Owner, w.Session, u.ID, c.folder); err != nil {
		return p, false, err
	}
	if seen > 0 {
		based = min(based, seen)
	}
	if based != u.Last {
		return p, false, h.workspaceStale(ctx, w, u, c.folder, based)
	}
	release, now, newest, err := h.holdNewest(ctx, u.ID, based)
	if err != nil {
		return p, false, err
	}
	if !newest {
		return p, false, h.workspaceStale(ctx, w, now, c.folder, based)
	}
	defer release()
	if label != "" {
		// Before anything is collected or tested, as far as can be told yet.
		labels, err := h.labels(ctx, u.ID)
		if err != nil {
			return p, false, err
		}
		if _, err = labels.choose(label, h.now()); err != nil {
			return p, false, err
		}
	}
	files, err := h.objects.stage()
	if err != nil {
		return p, false, err
	}
	defer files.close()
	collected, next, err := h.prepareCopyVersion(ctx, w, u, c, based, note, files)
	if err != nil {
		return p, false, err
	}
	if err = runnable(next.manifest, h.services.Capabilities()); err != nil {
		return p, false, err
	}
	tests, err := h.tested(ctx, u, collected.source)
	if err != nil {
		return p, false, err
	}
	// It may have taken a while to get here. From here on it does not.
	if err = asking.Answered(); err != nil {
		if !asking.Keep || !nobodyToAsk(err) {
			return p, false, err
		}
		p.Kept = true
	}
	r := Request{ID: randomID("wr_"), Unit: u.ID, Base: based, Agent: w.Agent, Session: w.Session, Message: note, Tests: tests, CreatedBy: u.CreatedBy, Away: p.Kept}
	if p.Kept && asking.Place != nil {
		r.Place = asking.Place()
	}
	inUse, err := h.treeOf(ctx, u, u.Current)
	if err != nil {
		return p, false, err
	}
	r.against(u.Current, Compare(inUse, next.tree))
	is, _ := next.tree.Find(ManifestFile)
	was, _ := inUse.Find(ManifestFile)
	p.asIs = is.Hash == was.Hash && collected.exact
	var superseded []string
	next.source, next.by, next.label = SourceAgent, u.CreatedBy, label
	next.held = append(next.held, release)
	r.Version, err = h.addVersion(ctx, u.Owner, u.ID, based, next, files, func(tx *sql.Tx, number int, now time.Time) error {
		p.folder, p.copied = c.folder, [2]Origin{c.mark, h.mark(u, number, next.tree.Digest())}
		if err := h.recordWorkspaceBaseTx(ctx, tx, w, c.folder, p.copied[0], p.copied[1]); err != nil {
			return err
		}
		r.Version, r.CreatedAt = number, now
		var err error
		if superseded, err = putRequest(tx, r); err != nil {
			return err
		}
		if err = putAction(tx, w.Owner, w.Session, w.Operation, action{digest: digest, unit: u.ID, ref: r.ID, folder: c.folder, version: number}, now); err != nil {
			return err
		}
		return audit(tx, now, w.Owner, u.ID, u.CreatedBy, "propose", fmt.Sprintf("%d %s", number, w.Session))
	})
	if codeOf(err) == CodeVersionStale {
		if u, err = h.agentUnit(ctx, w, u.ID); err == nil {
			err = h.workspaceStale(ctx, w, u, c.folder, based)
		}
	}
	if err != nil {
		return p, false, err
	}
	h.tellDecided(superseded...)
	// The working copy is that version now, and what comes next is based on it.
	_ = h.advanceWorkspaceCopy(context.WithoutCancel(ctx), w, u, c.folder, p.copied[0], p.copied[1])
	if p.Unit, err = h.byID(ctx, u.ID); err != nil {
		return p, false, err
	}
	if p.Request, err = h.request(ctx, u.ID, r.ID); err != nil {
		return p, false, err
	}
	h.changed(p.Unit)
	h.lookAt(u.ID)
	return p, true, nil
}

// treeOf is the source of a version, by its number.
func (h *Host) treeOf(ctx context.Context, u Unit, number int) (Tree, error) {
	v, err := h.version(ctx, u.ID, number)
	if err != nil {
		return nil, err
	}
	return h.tree(ctx, v)
}

// staleCopy refuses what was made of a working copy of a version that is not
// the newest any more, with what was changed since (Store.changedSince, filled
// in by workspaceStale): as an edit is refused, but the version is the one the
// copy is based on.
func (h *Host) staleCopy(ctx context.Context, u Unit, base int, details map[string]any) error {
	labels, err := h.labels(ctx, u.ID)
	if err != nil {
		return err
	}
	err = staleVersion(labels, base, u.Last, details)
	var refused *webservice.Error
	if errors.As(err, &refused) && refused.Code == CodeVersionStale {
		refused.Details["based_on"], refused.Details["based_on_label"] = base, refused.Details["base_label"]
		delete(refused.Details, "base")
		delete(refused.Details, "base_label")
		// The version the copy was made of keeps only its record, or its name,
		// and the copy's own list of its files was not at hand: changed is empty
		// for that, not because nothing was changed.
		if kept, ok := refused.Details["base_kept"]; ok {
			refused.Details["based_on_kept"] = kept
			delete(refused.Details, "base_kept")
		}
		changed, _ := refused.Details["changed"].([]string)
		if more := len(changed) - conflictFiles; more > 0 {
			refused.Details["changed"], refused.Details["omitted"] = changed[:conflictFiles], more
		}
	}
	return err
}

// copyManifest reads the manifest of a working copy that was collected.
func (h *Host) copyManifest(tree Tree, files *staged) (Manifest, error) {
	m, err := h.manifestOf(tree, files)
	var refused *webservice.Error
	if errors.As(err, &refused) {
		problems, _ := refused.Details["problems"].([]Problem)
		if len(problems) == 0 {
			problems = []Problem{{Code: "MANIFEST_INVALID", File: ManifestFile, Message: refused.Message}}
		}
		err = manifestInvalid(problems)
	}
	return m, err
}

// tested is what the newest tests of a source came to, nil when exactly that
// source was not tested.
func (h *Host) tested(ctx context.Context, u Unit, source string) (*Tests, error) {
	if source == "" {
		return nil, nil
	}
	builds, err := h.Builds(ctx, u.Owner, u.ID)
	return newestTests(builds, source), err
}

// newestTests finds them among builds, which are newest first. One that came to
// no test, or was not let finish, says nothing.
func newestTests(builds []Build, source string) *Tests {
	for _, b := range builds {
		tested := slices.ContainsFunc(b.Steps, func(step webservice.BuildRunStep) bool {
			return step.Kind == webservice.StepTest && (step.State == webservice.StepSucceeded || step.State == webservice.StepFailed)
		})
		if tested && b.Source != nil && b.Source.Digest == source && b.Over() && b.State != webservice.RunCancelled {
			return testsOf(b.BuildRun)
		}
	}
	return nil
}

func testsOf(run webservice.BuildRun) *Tests {
	out := &Tests{State: run.State, BuildID: run.ID}
	if t := run.Tests; t != nil {
		out.Passed, out.Failed, out.Skipped, out.Omitted = t.Passed, t.Failed, t.Skipped, t.FailuresOmitted
		for i, f := range t.Failures {
			if i == requestFailures {
				out.Omitted += len(t.Failures) - i
				break
			}
			out.Failures = append(out.Failures, FailedTest{Suite: f.Suite, Name: f.Name, Message: f.Message})
		}
	}
	return out
}

// ---- deciding ----

// Requests lists a service's requests, newest first; an empty state is any. What
// a pending one changes is against the version that is in use now.
func (h *Host) Requests(ctx context.Context, owner, id, state string) ([]Request, error) {
	switch state {
	case "", RequestPending, RequestAccepted, RequestDeclined, RequestSuperseded:
	default:
		return nil, fail(CodeInvalidArgument, "state must be pending, accepted, declined or superseded")
	}
	u, err := h.unit(ctx, owner, id)
	if err != nil {
		return nil, err
	}
	requests, err := h.requests(ctx, u.ID, state)
	if err != nil {
		return nil, err
	}
	for i := range requests {
		r := &requests[i]
		if r.State != RequestPending || r.Current == u.Current {
			continue
		}
		inUse, err := h.treeOf(ctx, u, u.Current)
		if err == nil {
			var next Tree
			if next, err = h.treeOf(ctx, u, r.Version); err == nil {
				r.against(u.Current, Compare(inUse, next))
			}
		}
		if err != nil && codeOf(err) != CodeNotFound {
			return nil, err
		}
	}
	labels, err := h.labels(ctx, u.ID)
	for i := range requests {
		requests[i].labelled(labels)
	}
	return requests, err
}

// Decide decides a request. One that is accepted puts its version into use; it
// is pending until that was begun, and stays so if it cannot be.
func (h *Host) Decide(ctx context.Context, owner, id, request string, accept bool, reason, by string) (Unit, Request, error) {
	u, err := h.owned(ctx, owner, id)
	if err != nil {
		return Unit{}, Request{}, err
	}
	if reason, err = cleanNote(reason); err != nil {
		return Unit{}, Request{}, err
	}
	// Accepting one takes a moment. Who decides meanwhile hears what it became.
	done, err := h.orders.lock(ctx, "\x00"+request)
	if err != nil {
		return Unit{}, Request{}, err
	}
	defer done()
	r, err := h.request(ctx, u.ID, request)
	if err == nil && r.State != RequestPending {
		err = requestDecided(r.State)
	}
	if err == nil && accept {
		u, err = h.Activate(ctx, owner, id, r.Version, by)
	} else if err == nil {
		err = h.declineRequest(ctx, u, r.ID, reason, by)
	}
	if err != nil {
		return Unit{}, Request{}, err
	}
	h.tellDecided(r.ID)
	h.changed(u)
	r, err = h.request(ctx, u.ID, r.ID)
	return u, r, err
}

// await tells when a request is decided other than by whoever waits here.
func (h *Host) await(request string) (decided <-chan struct{}, release func()) {
	h.mu.Lock()
	defer h.mu.Unlock()
	ch := make(chan struct{})
	h.waiting[request] = ch
	return ch, func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		if h.waiting[request] == ch {
			delete(h.waiting, request)
		}
	}
}

func (h *Host) tellDecided(requests ...string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, id := range requests {
		if ch := h.waiting[id]; ch != nil {
			delete(h.waiting, id)
			close(ch)
		}
	}
}
