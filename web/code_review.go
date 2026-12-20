package web

// "评审这次改动": a review of a conversation's changes that the person asks
// for (review-on-demand-20261116.md in the lanes' notes).
//
// The reviewer is the one an Agent may run at each run's finish (review.go),
// asked another question (review.OnDemand): not "may this run call itself
// done" but "what is wrong with what this conversation has changed", answered
// with a list — file, line, how serious, one sentence, what it rests on — that
// the page walks through in the changes panel. Each finding can be sent back
// to the conversation as a message of the person's, or dismissed. The review
// at the finish is untouched by any of this.
//
// What it is shown is read here from the conversation's own record, not from
// the page: every successful write and edit with its patch (the same changes
// the panel lists for the conversation), what the user asked, the latest plan
// they approved, the commands run. Not the conversation itself, for the
// reason the finish reviewer is not given it. It reads the files as they are
// with a registry that can only read, inside the same bounds as the finish
// reviewer's; it can run nothing and ask nobody.
//
// # When
//
// One at a time per conversation. With no run going it starts at once; asked
// for while a run is going, it waits for that run to end and starts then
// (finish), whatever happens after: a later run goes ahead without waiting for
// it, and a review that saw the files change while it read them says so
// (stale). It can be stopped while it waits or runs.
//
// # Whose
//
// The conversation's owner's, like a side question: not a group
// conversation's, not another account's, not a browser authoring session's —
// all of them get the 404 a missing conversation gets. It is counted: every
// model call is in the usage ledger as kind "review", and in the
// conversation's own totals (aside.go).
//
// # Kept
//
// The latest review, in a file beside the transcript, so a reload, another
// tab and a restart see the same list and the same dismissals. A review the
// server stopped under is kept as failed ("interrupted").

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/yosukeno/pogo/agent"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/review"
)

// asideReview marks the reviewer's calls in the usage ledger.
const asideReview asideKind = "review"

// codeReviewTimeout bounds one review, reading included.
const codeReviewTimeout = 10 * time.Minute

// A review's states.
const (
	CodeReviewQueued    = "queued"
	CodeReviewRunning   = "running"
	CodeReviewDone      = "done"
	CodeReviewFailed    = "failed"
	CodeReviewCancelled = "cancelled"
)

// What a person may set a finding to: dismissed, sent back to the
// conversation, or open again.
const (
	codeFindingOpen      = ""
	codeFindingDismissed = "dismissed"
	codeFindingSent      = "sent"
)

// CodeReviewFinding is one finding as the page has it.
type CodeReviewFinding struct {
	ID string `json:"id"`
	review.Finding
	// State is "", "dismissed" or "sent".
	State string `json:"state,omitempty"`
}

// CodeReview is one review, whatever its state.
type CodeReview struct {
	ID          string `json:"id"`
	State       string `json:"state"`
	RequestedAt int64  `json:"requested_at"`
	StartedAt   int64  `json:"started_at,omitempty"`
	FinishedAt  int64  `json:"finished_at,omitempty"`
	// Files is how many changed files the review was given.
	Files    int                 `json:"files"`
	Summary  string              `json:"summary,omitempty"`
	Findings []CodeReviewFinding `json:"findings,omitempty"`
	// Stale: the conversation changed files while the review read them.
	Stale bool `json:"stale,omitempty"`
	// Error and Code say why a review failed or was cancelled. Codes:
	// cancelled, interrupted, timeout, unparsable, model_error.
	Error      string    `json:"error,omitempty"`
	Code       string    `json:"code,omitempty"`
	Model      string    `json:"model,omitempty"`
	Usage      llm.Usage `json:"usage"`
	DurationMS int64     `json:"duration_ms,omitempty"`
}

func cloneCodeReview(r *CodeReview) *CodeReview {
	if r == nil {
		return nil
	}
	c := *r
	c.Findings = append([]CodeReviewFinding(nil), r.Findings...)
	return &c
}

func (r *CodeReview) active() bool {
	return r != nil && (r.State == CodeReviewQueued || r.State == CodeReviewRunning)
}

// codeReviewError is a refusal with the status and the code a page words it by.
type codeReviewError struct {
	status int
	code   string
	msg    string
}

func (e *codeReviewError) Error() string { return e.msg }

func codeReviewRefusal(status int, code, msg string) *codeReviewError {
	return &codeReviewError{status: status, code: code, msg: msg}
}

// codeReviewJob is a review waiting for its run to end, or under way.
type codeReviewJob struct {
	review *CodeReview
	// cancel stops it once it runs; userCancelled says the person did.
	cancel        context.CancelFunc
	userCancelled bool
}

var (
	// codeReviewMu guards the jobs and every write of a review's file, across
	// conversations: reviews are few and short to write.
	codeReviewMu   sync.Mutex
	codeReviewJobs = map[*Session]*codeReviewJob{}
)

func codeReviewPath(transcript string) string { return transcript + ".code-review.json" }

// saveCodeReviewLocked writes the review beside the transcript. Called with
// codeReviewMu held.
func (s *Session) saveCodeReviewLocked(r *CodeReview) {
	if s.store == nil || s.store.Path() == "" {
		return
	}
	raw, err := json.MarshalIndent(r, "", "  ")
	if err == nil {
		path := codeReviewPath(s.store.Path())
		tmp := path + ".tmp"
		if err = os.WriteFile(tmp, raw, 0o600); err == nil {
			err = os.Rename(tmp, path)
		}
	}
	if err != nil {
		// The page has it; a reload after a restart would not.
		fmt.Fprintf(os.Stderr, "session %s: could not keep the code review: %v\n", s.ID, err)
	}
}

// publishCodeReviewLocked keeps the review and tells the pages. Called with
// codeReviewMu held, so that two changes reach the file and the stream in the
// order they were made.
func (s *Session) publishCodeReviewLocked(r *CodeReview) {
	s.saveCodeReviewLocked(r)
	s.hub.Publish(Event{Type: EvCodeReview, CodeReview: cloneCodeReview(r)})
}

// restoreCodeReview puts back the review a loaded conversation kept. One the
// server stopped under is failed now: nothing is reading any more.
func (s *Session) restoreCodeReview() {
	if s.store == nil || s.store.Path() == "" {
		return
	}
	raw, err := os.ReadFile(codeReviewPath(s.store.Path()))
	if err != nil {
		return
	}
	var r CodeReview
	if json.Unmarshal(raw, &r) != nil || r.ID == "" {
		return
	}
	if r.active() {
		r.State, r.Code, r.Error = CodeReviewFailed, "interrupted", "the server stopped while the review was waiting or running"
		r.FinishedAt = time.Now().UnixMilli()
		codeReviewMu.Lock()
		s.saveCodeReviewLocked(&r)
		codeReviewMu.Unlock()
	}
	s.hub.restoreCodeReview(&r)
}

func (h *Hub) restoreCodeReview(r *CodeReview) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.codeReview = cloneCodeReview(r)
}

// codeReviewNow is the latest review as the hub has it.
func (h *Hub) codeReviewNow() *CodeReview {
	h.mu.Lock()
	defer h.mu.Unlock()
	return cloneCodeReview(h.codeReview)
}

// conversationFacts reads what the conversation has done, from its record.
func (s *Session) conversationFacts() agent.ConversationFacts {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.store == nil {
		return agent.ConversationFacts{}
	}
	return agent.CollectConversationFacts(s.store.Messages(""))
}

func changedFiles(changes []agent.ReviewChange) int {
	seen := map[string]bool{}
	for _, c := range changes {
		seen[c.Path] = true
	}
	return len(seen)
}

// StartCodeReview asks for a review of the conversation's changes: started
// now, or queued behind the run in flight.
func (s *Session) StartCodeReview() (*CodeReview, error) {
	facts := s.conversationFacts()
	if len(facts.Changes) == 0 {
		return nil, codeReviewRefusal(http.StatusUnprocessableEntity, "no_changes", "this conversation has not changed any file yet")
	}
	id := make([]byte, 6)
	_, _ = rand.Read(id)
	rec := &CodeReview{
		ID: "cr" + hex.EncodeToString(id), State: CodeReviewQueued,
		RequestedAt: time.Now().UnixMilli(), Files: changedFiles(facts.Changes),
	}
	// Whether a run is going, and the job's being there, are decided under
	// the session's lock: finish clears the run under it and then looks for a
	// job, so a review is either seen by that look or starts here.
	s.mu.Lock()
	if s.closing {
		s.mu.Unlock()
		return nil, ErrNotFound
	}
	running := s.active != nil
	codeReviewMu.Lock()
	if job := codeReviewJobs[s]; job != nil {
		codeReviewMu.Unlock()
		s.mu.Unlock()
		return nil, codeReviewRefusal(http.StatusConflict, "busy", "a review of this conversation is already waiting or under way")
	}
	job := &codeReviewJob{review: rec}
	codeReviewJobs[s] = job
	codeReviewMu.Unlock()
	s.mu.Unlock()
	if !running {
		s.beginCodeReview(job)
	}
	codeReviewMu.Lock()
	defer codeReviewMu.Unlock()
	if running && codeReviewJobs[s] == job && job.review.State == CodeReviewQueued {
		// Still waiting: the run's end has not come between (it would have
		// started the review and said so itself).
		s.publishCodeReviewLocked(job.review)
	}
	return cloneCodeReview(job.review), nil
}

// startQueuedCodeReview starts the review that waited for the run that has
// just ended (finish).
func (s *Session) startQueuedCodeReview() {
	codeReviewMu.Lock()
	job := codeReviewJobs[s]
	queued := job != nil && job.review.State == CodeReviewQueued
	codeReviewMu.Unlock()
	if queued {
		s.beginCodeReview(job)
	}
}

func (s *Session) beginCodeReview(job *codeReviewJob) {
	ctx, cancel := context.WithTimeout(context.Background(), codeReviewTimeout)
	// The conversation going away ends the review too.
	stop := context.AfterFunc(s.sessCtx, cancel)
	codeReviewMu.Lock()
	if codeReviewJobs[s] != job || job.review.State != CodeReviewQueued {
		// Stopped meanwhile.
		codeReviewMu.Unlock()
		stop()
		cancel()
		return
	}
	job.cancel = cancel
	job.review.State = CodeReviewRunning
	job.review.StartedAt = time.Now().UnixMilli()
	s.publishCodeReviewLocked(job.review)
	codeReviewMu.Unlock()
	go func() {
		defer stop()
		defer cancel()
		s.runCodeReview(ctx, job)
	}()
}

func (s *Session) runCodeReview(ctx context.Context, job *codeReviewJob) {
	s.mu.Lock()
	cfg, cwd := s.cfg, s.cwd
	s.mu.Unlock()
	facts := s.conversationFacts()
	// Beneath directory handles where the conversation's own file tools are
	// (review.go, reviewTools).
	registry := s.reviewTools(cwd)
	started := time.Now()
	report, err := review.OnDemand(ctx, review.Config{
		Client: s.asideClient(cfg, asideReview), Registry: registry, Cwd: cwd,
		ToolOutputBudget: agent.ToolOutputBudgetConfig{ContextWindow: cfg.ContextWindow, MaxOutputTokens: cfg.MaxTokens},
	}, review.OnDemandRequest{Asked: facts.Asked, Plan: facts.Plan, Changes: facts.Changes, Commands: facts.Commands, TestFiles: facts.TestFiles})
	// Spent whether or not there is a list to show for it.
	s.recordAsideSpend(asideReview, report.Usage)
	stale := len(s.conversationFacts().Changes) != len(facts.Changes)

	codeReviewMu.Lock()
	defer codeReviewMu.Unlock()
	rec := job.review
	rec.FinishedAt = time.Now().UnixMilli()
	rec.DurationMS = time.Since(started).Milliseconds()
	rec.Model, rec.Usage, rec.Files = cfg.Model, report.Usage, changedFiles(facts.Changes)
	switch {
	case job.userCancelled:
		rec.State, rec.Code, rec.Error = CodeReviewCancelled, "cancelled", "the review was stopped"
	case errors.Is(err, context.DeadlineExceeded):
		rec.State, rec.Code, rec.Error = CodeReviewFailed, "timeout", "the review took longer than it may"
	case errors.Is(err, context.Canceled):
		rec.State, rec.Code, rec.Error = CodeReviewFailed, "interrupted", "the conversation was closed during the review"
	case errors.Is(err, review.ErrUnparsable):
		rec.State, rec.Code, rec.Error = CodeReviewFailed, "unparsable", err.Error()
	case err != nil:
		rec.State, rec.Code, rec.Error = CodeReviewFailed, "model_error", err.Error()
	default:
		rec.State, rec.Summary, rec.Stale = CodeReviewDone, report.Summary, stale
		rec.Findings = make([]CodeReviewFinding, 0, len(report.Findings))
		for i, f := range report.Findings {
			// Named within this review: a page still showing an earlier one
			// asks about a finding no later review has (SetCodeReviewFinding),
			// rather than about the one that took its number.
			rec.Findings = append(rec.Findings, CodeReviewFinding{ID: fmt.Sprintf("%s-f%d", rec.ID, i+1), Finding: f})
		}
	}
	if codeReviewJobs[s] == job {
		delete(codeReviewJobs, s)
	}
	if s.sessCtx.Err() != nil {
		// The conversation went away while the review read: deleted, or
		// unloaded and perhaps loaded again as another Session. Its file is
		// not this review's to write any more: a deletion removed it (under
		// this lock, after closing the session), and a newer review may have
		// its place.
		return
	}
	s.publishCodeReviewLocked(rec)
}

// CancelCodeReview stops the review waiting or under way.
func (s *Session) CancelCodeReview() (*CodeReview, error) {
	codeReviewMu.Lock()
	defer codeReviewMu.Unlock()
	job := codeReviewJobs[s]
	if job == nil {
		return nil, codeReviewRefusal(http.StatusNotFound, "none", "no review of this conversation is waiting or under way")
	}
	job.userCancelled = true
	if job.cancel != nil {
		// Running: it ends as cancelled and says so itself (runCodeReview).
		job.cancel()
		return cloneCodeReview(job.review), nil
	}
	delete(codeReviewJobs, s)
	rec := job.review
	rec.State, rec.Code, rec.Error = CodeReviewCancelled, "cancelled", "the review was stopped"
	rec.FinishedAt = time.Now().UnixMilli()
	s.publishCodeReviewLocked(rec)
	return cloneCodeReview(rec), nil
}

// SetCodeReviewFinding records what the person did with a finding of the
// latest review: dismissed it, sent it back to the conversation, or opened
// it again.
func (s *Session) SetCodeReviewFinding(findingID, state string) (*CodeReview, error) {
	switch state {
	case "open":
		state = codeFindingOpen
	case codeFindingDismissed, codeFindingSent:
	default:
		return nil, codeReviewRefusal(http.StatusBadRequest, "bad_state", `state must be "dismissed", "sent" or "open"`)
	}
	codeReviewMu.Lock()
	defer codeReviewMu.Unlock()
	rec := s.hub.codeReviewNow()
	if rec == nil || rec.State != CodeReviewDone {
		return nil, codeReviewRefusal(http.StatusConflict, "not_done", "there is no finished review to change")
	}
	for i := range rec.Findings {
		if rec.Findings[i].ID == findingID {
			rec.Findings[i].State = state
			s.publishCodeReviewLocked(rec)
			return cloneCodeReview(rec), nil
		}
	}
	return nil, codeReviewRefusal(http.StatusNotFound, "no_finding", "no such finding in the latest review")
}

// HTTP: GET, POST, DELETE /api/sessions/{sid}/code-review and POST
// /api/sessions/{sid}/code-review/findings/{fid}. Answers carry the review as
// {"code_review": …}.

func (s *Server) codeReviewSession(w http.ResponseWriter, r *http.Request) (*Session, bool) {
	sid := r.PathValue("sid")
	// The owner, and only the owner; everyone else is told what a missing
	// conversation is told.
	if isBrowserAuthoringID(sid) || !s.ownsSessionOutright(r, sid) {
		writeErr(w, http.StatusNotFound, ErrNotFound)
		return nil, false
	}
	sess, err := s.mgr.Get(sid)
	switch {
	case errors.Is(err, ErrNotFound):
		writeErr(w, http.StatusNotFound, err)
		return nil, false
	case errors.Is(err, ErrWorkspaceOutside):
		writeErr(w, http.StatusConflict, err)
		return nil, false
	case err != nil:
		writeErr(w, http.StatusInternalServerError, err)
		return nil, false
	}
	if sess.room != nil {
		writeErr(w, http.StatusNotFound, ErrNotFound)
		return nil, false
	}
	return sess, true
}

func writeCodeReviewError(w http.ResponseWriter, err error) {
	var refusal *codeReviewError
	switch {
	case errors.As(err, &refusal):
		writeJSON(w, refusal.status, map[string]string{"error": refusal.msg, "code": refusal.code})
	case errors.Is(err, ErrNotFound):
		writeErr(w, http.StatusNotFound, err)
	default:
		writeErr(w, http.StatusInternalServerError, err)
	}
}

func (s *Server) handleCodeReview(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.codeReviewSession(w, r)
	if !ok {
		return
	}
	switch r.Method {
	case http.MethodGet:
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusOK, map[string]any{"code_review": sess.hub.codeReviewNow()})
	case http.MethodPost:
		rec, err := sess.StartCodeReview()
		if err != nil {
			writeCodeReviewError(w, err)
			return
		}
		writeJSON(w, http.StatusAccepted, map[string]any{"code_review": rec})
	case http.MethodDelete:
		rec, err := sess.CancelCodeReview()
		if err != nil {
			writeCodeReviewError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"code_review": rec})
	}
}

func (s *Server) handleCodeReviewFinding(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.codeReviewSession(w, r)
	if !ok {
		return
	}
	var body struct {
		State string `json:"state"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, errors.New(`the body must be JSON with a "state"`))
		return
	}
	rec, err := sess.SetCodeReviewFinding(strings.TrimSpace(r.PathValue("fid")), strings.TrimSpace(body.State))
	if err != nil {
		writeCodeReviewError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"code_review": rec})
}
