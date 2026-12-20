package web

import (
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/yosukeno/pogo/session"
	"github.com/yosukeno/pogo/tools"
	"github.com/yosukeno/pogo/web/checkpoint"
	"github.com/yosukeno/pogo/web/projectgit"
)

const RewindTurnFile RewindMode = "turn-file"

var errTurnFileChanged = checkpoint.ErrChanged

type turnCapture struct {
	base     string
	receipts map[string]checkpoint.Receipt
	opaque   bool
}

func (s *Session) turnPathAllowed(rel string) bool {
	if s.shadow == nil || !validProjectGitPath(rel) || rel == "." {
		return false
	}
	folder := s.rewindFolder()
	if !inFolder(folder, rel) || rel == folder {
		return false
	}
	abs := filepath.Join(s.shadow.Root(), filepath.FromSlash(rel))
	trunkRel, err := filepath.Rel(s.trunk(), abs)
	if err != nil || !filepath.IsLocal(trunkRel) {
		return false
	}
	for _, p := range strings.Split(filepath.ToSlash(trunkRel), "/") {
		if projectgit.ReservedPathComponent(p) || strings.HasPrefix(strings.ToLower(p), ".env.") {
			return false
		}
	}
	if s.mgr.reviewReserved != nil && s.mgr.reviewReserved(s, abs, trunkRel) {
		return false
	}
	// Never report files from another agent's directory as changes to a
	// conversation rooted at the account workspace itself.
	if folder == "" && strings.EqualFold(strings.SplitN(rel, "/", 2)[0], "agents") {
		return false
	}
	return true
}

func (s *Session) captureReceipt(c *turnCapture, path, before, after string) {
	if c == nil || c.base == "" {
		return
	}
	absolute, err := tools.Resolve(s.cwd, path)
	if err != nil {
		return
	}
	rel, err := filepath.Rel(s.shadow.Root(), absolute)
	if err != nil || !filepath.IsLocal(rel) {
		return
	}
	rel = filepath.ToSlash(rel)
	if !s.turnPathAllowed(rel) {
		return
	}
	if c.receipts == nil {
		c.receipts = map[string]checkpoint.Receipt{}
	}
	c.receipts[rel] = c.receipts[rel].Then(checkpoint.Receipt{Before: before, After: after})
}

func (s *Session) finishTurnReview(run *activeRun) {
	if run == nil || run.review.base == "" || s.shadow == nil {
		return
	}
	c := run.review
	run.review = turnCapture{}
	if len(c.receipts) == 0 && !c.opaque {
		return
	}
	review, err := s.shadow.CaptureReview(c.base, "review-"+randomID(12), s.rewindFolder(), c.receipts, c.opaque, s.turnPathAllowed)
	if err != nil {
		fmt.Fprintf(os.Stderr, "session %s: file review unavailable: %v\n", s.ID, err)
		return
	}
	review.Run = run.id
	folder := s.rewindFolder()
	review.Folder = folder
	for i := range review.Files {
		if folder != "" {
			review.Files[i].Path = strings.TrimPrefix(review.Files[i].Path, folder+"/")
		}
	}
	s.mu.Lock()
	err = s.store.AppendTurnReview(*review)
	s.mu.Unlock()
	if err != nil {
		fmt.Fprintf(os.Stderr, "session %s: file review not saved: %v\n", s.ID, err)
		return
	}
	count := len(review.Files)
	if id := s.hub.turnMessageID(run.id); id != "" {
		s.hub.Publish(Event{Type: EvTurnChanges, MessageID: id, TurnChangePartial: review.Truncated, TurnChangeCount: &count})
	}
}

func (h *Hub) turnMessageID(run string) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	for i := len(h.msgs) - 1; i >= 0; i-- {
		m := h.msgs[i]
		if m.Role == "user" && !m.Steering && m.RunID == run {
			return m.ID
		}
	}
	return ""
}

func (h *Hub) reviewRun(messageID string) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, m := range h.msgs {
		if m.ID == messageID && m.Role == "user" && !m.Steering {
			return m.RunID
		}
	}
	return ""
}
func (h *Hub) seedTurnReviews(reviews map[string]*session.TurnReview) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for i, m := range h.msgs {
		if m.Role == "user" && !m.Steering {
			if rev := reviews[m.RunID]; rev != nil {
				n := len(rev.Files)
				h.msgs[i].TurnChangeCount = &n
				h.msgs[i].TurnChangePartial = rev.Truncated
			}
		}
	}
}

func (s *Session) rootReviewFile(f session.ReviewFile) (session.ReviewFile, bool) {
	if !validProjectGitPath(f.Path) || f.Path == "." {
		return f, false
	}
	f.Path = filepath.ToSlash(filepath.Join(s.rewindFolder(), filepath.FromSlash(f.Path)))
	return f, s.turnPathAllowed(f.Path)
}

type reviewFileView struct {
	Path    string `json:"path"`
	Status  string `json:"status"`
	Added   int    `json:"added"`
	Removed int    `json:"removed"`
	Source  string `json:"source"`
	CanUndo bool   `json:"canUndo"`
}

func (s *Server) handleTurnChanges(w http.ResponseWriter, r *http.Request) {
	sess, canWrite := s.projectGitSession(w, r)
	if sess == nil {
		return
	}
	if room, role := s.roomRole(r, sess.ID); room.ID != "" && role != roomRoleOwner {
		canWrite = false
	}
	query := r.URL.Query()
	msg, want, image := query.Get("message_id"), query.Get("path"), query.Get("image")
	if query.Has("image") {
		w.Header().Set("Cache-Control", "private, no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if len(query["image"]) != 1 || (image != "before" && image != "after") ||
			len(query["message_id"]) != 1 || msg == "" || len(query["path"]) != 1 || want == "" {
			writeErr(w, http.StatusBadRequest, errors.New("an image requires a message, path, and before or after"))
			return
		}
	}
	if _, ok := sess.hub.UserMessageOrdinal(msg); !ok {
		writeErr(w, http.StatusNotFound, errMessageUnknown)
		return
	}
	run := sess.hub.reviewRun(msg)
	sess.mu.Lock()
	review := sess.store.TurnReviews()[run]
	sess.mu.Unlock()
	if review == nil || sess.shadow == nil || review.Folder != sess.rewindFolder() || (len(review.Files) > 0 && !sess.shadow.HasReview(review.Before, review.After)) {
		if query.Has("path") {
			writeErr(w, http.StatusUnprocessableEntity, errFilesUnavailable)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"available": false, "files": []reviewFileView{}})
		return
	}
	files := make([]reviewFileView, 0, len(review.Files))
	for _, f := range review.Files {
		if want != "" && f.Path != want {
			continue
		}
		rootFile, ok := sess.rootReviewFile(f)
		if !ok {
			continue
		}
		if want != "" {
			if image != "" {
				data, err := sess.shadow.ReviewContent(review.Before, review.After, rootFile, image == "after")
				if errors.Is(err, fs.ErrNotExist) {
					writeErr(w, http.StatusNotFound, fs.ErrNotExist)
				} else if err != nil {
					writeErr(w, http.StatusUnprocessableEntity, errFilesUnavailable)
				} else {
					serveReviewImage(w, r, data)
				}
				return
			}
			diff, err := sess.shadow.ReviewPatch(review.Before, review.After, rootFile.Path, f)
			if err != nil {
				writeErr(w, http.StatusUnprocessableEntity, errFilesUnavailable)
				return
			}
			writeJSON(w, http.StatusOK, diff)
			return
		}
		files = append(files, reviewFileView{Path: f.Path, Status: f.Status, Added: f.Added, Removed: f.Removed, Source: f.Source, CanUndo: canWrite && f.CanUndo && sess.shadow.MatchesReview(f, rootFile.Path, true)})
	}
	if want != "" {
		writeErr(w, http.StatusNotFound, fs.ErrNotExist)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"available": true, "files": files, "truncated": review.Truncated})
}

// Turn actions accept only the files whose complete byte transitions the
// tool receipts and the two frozen snapshots agree on.
func (s *Session) restoreTurnReviewLocked(message string, paths []string, redo, single bool, record func() error) error {
	review := s.store.TurnReviews()[s.hub.reviewRun(message)]
	if review == nil || s.shadow == nil || review.Folder != s.rewindFolder() {
		return errFilesUnavailable
	}
	if len(paths) == 0 || (single && len(paths) != 1) {
		return errTurnPaths
	}
	wanted := map[string]bool{}
	for _, p := range paths {
		if filepath.IsAbs(p) {
			rel, err := filepath.Rel(s.cwd, p)
			if err != nil {
				return errRewindOutside
			}
			p = filepath.ToSlash(rel)
		}
		if !validProjectGitPath(p) || p == "." {
			return errTurnPaths
		}
		wanted[p] = true
	}
	files := make([]session.ReviewFile, 0, len(wanted))
	for _, f := range review.Files {
		if !wanted[f.Path] {
			continue
		}
		rootFile, ok := s.rootReviewFile(f)
		if !ok || !f.CanUndo {
			return errFilesUnavailable
		}
		delete(wanted, f.Path)
		files = append(files, rootFile)
	}
	if len(wanted) > 0 || (!single && (review.Truncated || len(files) != len(review.Files))) {
		return errFilesUnavailable
	}
	point := review.Before
	if redo {
		point = review.After
	}
	return tools.WithFileMutationLock(s.cwd, func() error {
		if s.mgr.officeCommandProtection != nil {
			manifest, err := s.mgr.officeCommandProtection(s.cwd, s.owner)
			if err != nil {
				return errFilesUnavailable
			}
			for _, f := range files {
				if err := tools.CheckManagedDocumentMutation(filepath.Join(s.shadow.Root(), f.Path), manifest); err != nil {
					return errFilesUnavailable
				}
			}
		}
		err := s.shadow.RestoreReview(point, files, redo, record)
		if errors.Is(err, checkpoint.ErrNoCheckpoint) {
			return errFilesUnavailable
		}
		return err
	})
}
