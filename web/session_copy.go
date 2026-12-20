package web

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"

	"github.com/yosukeno/pogo/identity"
	"github.com/yosukeno/pogo/session"
)

// Copying a conversation into a new one: the sidebar's "复制到新会话". The new
// conversation starts with the original's whole history as it stands and
// goes its own way from there; the original is not touched. It is a
// conversation of the same Agent and the same owner, in the same workspace —
// what the history points at (uploads, files) is where it was, and deleting
// the original leaves what the copy still names (uploads_gc.go,
// uploadRefsElsewhere).
//
// The records are copied the way an import writes them (sessionio.go): host
// grants and background provenance are stripped, so the copy is an ordinary
// conversation. The sidebar's own edits — the pin, the archive, a name — are
// not carried over: the copy is named as the page asks.

// copyMaxRecords bounds one copy, as importMaxRecords bounds an import.
const copyMaxRecords = importMaxRecords

func (s *Server) handleSessionCopy(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("sid")
	var body struct {
		// Title is the copy's name, in the page's language; empty leaves the
		// copy to be named by its first message, as any conversation is.
		Title string `json:"title"`
	}
	if err := decodeBody(r, &body); err != nil && !errors.Is(err, io.EOF) {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if !validID(id) || !s.ownsSession(r, id) {
		writeErr(w, http.StatusNotFound, ErrNotFound)
		return
	}
	if s.rejectSentinelID(w, id) {
		return
	}
	// A group conversation is several people's; a copy of it would be one
	// person's conversation carrying the others' words.
	if _, role := s.roomRole(r, id); role != "" {
		writeErr(w, http.StatusBadRequest, errors.New("群聊不能复制到新会话"))
		return
	}
	b, bound := s.mgr.studio.binding(id)
	if bound && (b.runtime() != studioWebRuntime || b.MCPExport || (b.Assistant != nil && b.Assistant.Role != assistantRoleWorker)) {
		writeErr(w, http.StatusBadRequest, errors.New("这场会话不能复制到新会话"))
		return
	}
	// The turn in flight is not on disk yet: a copy now would end before it.
	if s.mgr.BusyIDs()[id] {
		writeErr(w, http.StatusConflict, errors.New("这场会话正在运行，等这一轮结束再复制"))
		return
	}
	var owner *identity.Scope
	if scope, ok := s.ownerScope(r); ok {
		owner = &scope
	}
	title := strings.TrimSpace(body.Title)
	if len([]rune(title)) > 200 {
		title = string([]rune(title)[:200])
	}
	copied, err := s.mgr.copyConversation(id, title, owner, b, bound)
	switch {
	case errors.Is(err, errCopyAgentGone):
		writeErr(w, http.StatusConflict, err)
	case err != nil:
		writeErr(w, http.StatusInternalServerError, err)
	default:
		writeJSON(w, http.StatusCreated, map[string]any{"id": copied})
	}
}

var errCopyAgentGone = errors.New("这个 Agent 已删除或暂时不可用，不能复制它的会话")

// copyConversation writes a new conversation holding the records of id and
// makes it a conversation of the same Agent (when id is one) for owner. The
// new conversation is not loaded: the first request for it reads it from
// disk like any other.
func (m *Manager) copyConversation(id, title string, owner *identity.Scope, b studioBinding, bound bool) (string, error) {
	var a studioAgent
	if bound {
		current, ok := m.studio.get(b.Agent.ID)
		if !ok || current.Deleted || current.Status != "ready" {
			return "", errCopyAgentGone
		}
		a = current
		if err := m.prepareRuntimeSkillAgent(context.Background(), a); err != nil {
			return "", err
		}
	}
	records, err := copyableRecords(m.transcriptPath(id))
	if err != nil {
		return "", err
	}
	store, err := session.WriteImported(m.sessionDir(), records)
	if err != nil {
		return "", err
	}
	copied := sessionIDOf(store)
	undo := func() { _ = os.Remove(store.Path()) }
	if title != "" {
		if err := store.AppendMeta(&session.Meta{Title: &title}); err != nil {
			undo()
			return "", err
		}
	}
	if bound {
		// As createStudioConversationCore makes a new conversation of a: the
		// Skills' workspace data and their lock, then the binding. The copy
		// goes on with the model the original was on, while the Agent still
		// allows it.
		cwd := m.sessionCwd(store.Meta())
		root := m.cfg.Cwd
		if owner != nil {
			root = m.UserRoot(*owner)
		}
		var lock json.RawMessage
		if len(a.SkillBinding) > 0 {
			if err := m.cfg.SkillRuntime.MaterializeWorkspaceData(a.SkillBinding, root, cwd); err != nil {
				undo()
				return "", fmt.Errorf("materialize skill workspace data: %w", err)
			}
			if lock, err = m.cfg.SkillRuntime.MakeLock(a.SkillBinding, copied); err != nil {
				undo()
				return "", err
			}
		}
		if err := m.studio.bindLocked(copied, a, owner, studioWebRuntime, lock); err != nil {
			undo()
			return "", err
		}
		if model := b.currentModel(); model != "" && model != a.Model && a.allowsModel(model) {
			_ = m.studio.setCurrentModel(copied, model)
		}
	}
	if owner != nil && !m.claimImported(*owner, copied, title) {
		undo()
		return "", errors.New("ownership could not be recorded")
	}
	return copied, nil
}

// copyableRecords reads a transcript's records for a copy: every record, in
// order, less what an import strips (stripImportedResultGrants) and less the
// sidebar's own edits and the room mark. Unlike an import it keeps the
// compaction checkpoints, stripped the same way: without them a long
// conversation's copy would replay everything said before its compactions,
// past what the model can take in.
func copyableRecords(path string) ([]session.Record, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, ErrNotFound
	}
	defer f.Close()
	var out []session.Record
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var rec session.Record
		if err := json.Unmarshal([]byte(line), &rec); err != nil || rec.ID == "" ||
			(rec.Type != "meta" && rec.Type != "message" && rec.Type != "stats" && rec.Type != "fork" && rec.Type != "compaction") {
			continue
		}
		if rec.Type == "compaction" && rec.Compaction == nil {
			continue
		}
		stripImportedResultGrants(&rec)
		if rec.Compaction != nil {
			for i := range rec.Compaction.Messages {
				kept := session.Record{Message: &rec.Compaction.Messages[i]}
				stripImportedResultGrants(&kept)
			}
		}
		if rec.Meta != nil {
			rec.Meta.Pinned, rec.Meta.Archived, rec.Meta.Title, rec.Meta.Room = nil, nil, nil, ""
		}
		out = append(out, rec)
		if len(out) > copyMaxRecords {
			return nil, fmt.Errorf("more than %d records to copy", copyMaxRecords)
		}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, errors.New("nothing to copy")
	}
	return out, nil
}
