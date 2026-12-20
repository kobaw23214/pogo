package web

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/yosukeno/pogo/identity"
)

// The work item archive (docs/assistant-mode-p0.md). The ledger is read by
// the Router's work board before every model request, by the queue, and by
// every status poll of the assistant window, and it is rewritten whole on
// every change; with every item kept there, all of that grew with the
// history. Finished items therefore leave it once they are old: they are
// appended to <agent>.archive.jsonl beside the ledger, and the ledger keeps
// the work in flight plus the most recent finished items.
//
// Nothing is lost. The Router still reads an archived item by its id, and a
// follow-up moves it back into the ledger (it reopens, as a finished item
// does). The window fetches archived items when it shows the stretch of the
// assistant conversation they belong to (GET .../assistant/archive).
//
// The archive is append-only and only appended under assistantStore.mu; the
// last record of an id wins, and an id the ledger holds is the ledger's —
// an item restored or written twice by a save cut short is never shown twice.

var (
	// assistantArchiveIdle is how long a finished item stays untouched
	// before it may leave the ledger.
	assistantArchiveIdle = 24 * time.Hour
	// assistantKeepClosed finished items, the most recently touched, stay in
	// the ledger however old: the board and the window keep some history.
	assistantKeepClosed = 30
	// assistantCompactEvery is how often a status read checks for items to
	// archive when nothing else wrote the ledger.
	assistantCompactEvery = 10 * time.Minute
)

// assistantArchiveLimit caps one archive read of the window.
const assistantArchiveLimit = 200

type archivedRecord struct {
	ArchivedAt string   `json:"archived_at"`
	Item       workItem `json:"item"`
}

// assistantArchiveInfo tells the window whether any stretch of the
// assistant conversation needs the archive: Through is the latest activity
// (unix ms) among archived items.
type assistantArchiveInfo struct {
	Count   int   `json:"count"`
	Through int64 `json:"through,omitempty"`
}

func archivePath(ledgerPath string) string {
	return strings.TrimSuffix(ledgerPath, ".json") + ".archive.jsonl"
}

func unixMilliOf(at string) int64 {
	t, err := time.Parse(time.RFC3339Nano, at)
	if err != nil {
		return 0
	}
	return t.UnixMilli()
}

// workSeq is the number in a work item id ("w12" -> 12), 0 when there is none.
func workSeq(id string) int {
	n, err := strconv.Atoi(strings.TrimPrefix(id, "w"))
	if err != nil || !strings.HasPrefix(id, "w") {
		return 0
	}
	return n
}

// archivable picks the ids to move out of the ledger: finished items with
// nothing waiting in them (follow-ups for the user, a notice for the
// Router), untouched for assistantArchiveIdle, beyond the
// assistantKeepClosed most recently touched finished ones.
func archivable(items []workItem, now time.Time) map[string]bool {
	type finished struct {
		id string
		at int64
	}
	var list []finished
	for _, it := range items {
		if (it.State != "done" && it.State != "dropped") || len(it.Queued) > 0 || it.NoticePending != "" {
			continue
		}
		at := unixMilliOf(it.UpdatedAt)
		if at == 0 {
			continue // no readable time: keep it
		}
		list = append(list, finished{it.ID, at})
	}
	if len(list) <= assistantKeepClosed {
		return nil
	}
	sort.SliceStable(list, func(i, j int) bool { return list[i].at > list[j].at })
	cutoff := now.Add(-assistantArchiveIdle).UnixMilli()
	var out map[string]bool
	for _, f := range list[assistantKeepClosed:] {
		if f.at <= cutoff {
			if out == nil {
				out = map[string]bool{}
			}
			out[f.id] = true
		}
	}
	return out
}

// archiveLedgerLocked moves the archivable items of l to the archive before
// l is written. Best effort: when the archive cannot be written they stay in
// the ledger and a later save tries again. Callers hold assistantStore.mu.
func (m *Manager) archiveLedgerLocked(owner *identity.Scope, ledgerPath string, l *assistantLedger) {
	move := archivable(l.Items, time.Now())
	if len(move) == 0 {
		return
	}
	now := assistantNow()
	var buf bytes.Buffer
	kept := make([]workItem, 0, len(l.Items)-len(move))
	var ids []string
	through := l.ArchivedThrough
	for _, it := range l.Items {
		if !move[it.ID] {
			kept = append(kept, it)
			continue
		}
		raw, err := json.Marshal(archivedRecord{ArchivedAt: now, Item: it})
		if err != nil {
			return
		}
		buf.Write(raw)
		buf.WriteByte('\n')
		ids = append(ids, it.ID)
		through = max(through, unixMilliOf(it.UpdatedAt))
	}
	if err := appendArchive(archivePath(ledgerPath), buf.Bytes()); err != nil {
		m.assistantEvent(owner, l.AgentID, "archive_failed", map[string]any{"error": err.Error()})
		return
	}
	l.Items = kept
	l.Archived += len(ids)
	l.ArchivedThrough = through
	m.assistantEvent(owner, l.AgentID, "work_archived", map[string]any{"work_ids": ids})
}

// appendArchive appends whole lines and syncs them. A record cut short by an
// earlier failure is closed with a newline first, so it costs only itself.
func appendArchive(path string, lines []byte) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	if st, err := f.Stat(); err == nil && st.Size() > 0 {
		last := make([]byte, 1)
		if _, err := f.ReadAt(last, st.Size()-1); err == nil && last[0] != '\n' {
			lines = append([]byte{'\n'}, lines...)
		}
	}
	_, werr := f.Write(lines)
	serr := f.Sync()
	cerr := f.Close()
	return errors.Join(werr, serr, cerr)
}

// readArchive returns the archived items, the last record of each id,
// oldest record first. It takes no lock: the archive is only appended to,
// and a line still being written is skipped like any unreadable one.
func readArchive(path string) ([]workItem, error) {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	pos := map[string]int{}
	var out []workItem
	r := bufio.NewReaderSize(f, 64<<10)
	for {
		line, err := r.ReadBytes('\n')
		if len(bytes.TrimSpace(line)) > 0 && (err == nil || errors.Is(err, io.EOF)) {
			var rec archivedRecord
			if json.Unmarshal(line, &rec) == nil && rec.Item.ID != "" {
				normalizeLegacyWorkReports(&rec.Item)
				if i, ok := pos[rec.Item.ID]; ok {
					out[i] = rec.Item
				} else {
					pos[rec.Item.ID] = len(out)
					out = append(out, rec.Item)
				}
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				return out, nil
			}
			return out, err
		}
	}
}

// assistantArchived returns the owner's archived items of the Agent that the
// ledger does not hold.
func (m *Manager) assistantArchived(owner *identity.Scope, agentID string) ([]workItem, error) {
	p, err := m.assistantLedgerPath(owner, agentID)
	if err != nil {
		return nil, err
	}
	m.assistant.mu.Lock()
	l, err := m.loadLedgerLocked(owner, agentID)
	m.assistant.mu.Unlock()
	if err != nil {
		return nil, err
	}
	items, err := readArchive(archivePath(p))
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(items, func(it workItem) bool { return l.item(it.ID) != nil }), nil
}

// archivedItem finds one archived item the ledger does not hold.
func (m *Manager) archivedItem(owner *identity.Scope, agentID, id string) (workItem, bool) {
	items, err := m.assistantArchived(owner, agentID)
	if err != nil {
		return workItem{}, false
	}
	for _, it := range items {
		if it.ID == id {
			return it, true
		}
	}
	return workItem{}, false
}

// restoreArchived moves an archived item back into the ledger, where a
// follow-up reopens it, and returns it as the ledger now holds it. An item
// already back (a concurrent restore) is returned as it is.
func (m *Manager) restoreArchived(owner *identity.Scope, agentID string, it workItem) (workItem, error) {
	m.assistant.mu.Lock()
	defer m.assistant.mu.Unlock()
	l, err := m.loadLedgerLocked(owner, agentID)
	if err != nil {
		return workItem{}, err
	}
	if cur := l.item(it.ID); cur != nil {
		return *cur, nil
	}
	// Touched now, so the next save does not archive it again at once.
	it.UpdatedAt = assistantNow()
	at := len(l.Items)
	for i, cur := range l.Items {
		if workSeq(cur.ID) > workSeq(it.ID) {
			at = i
			break
		}
	}
	l.Items = slices.Insert(l.Items, at, it)
	if l.Archived > 0 {
		l.Archived--
	}
	if err := m.saveLedgerLocked(owner, l); err != nil {
		return workItem{}, err
	}
	m.assistantEvent(owner, agentID, "work_restored", map[string]any{"work_id": it.ID})
	return it, nil
}

// assistantCompact archives what has become archivable in a ledger nothing
// wrote lately, at most once per assistantCompactEvery per ledger. Callers
// hold no lock.
func (m *Manager) assistantCompact(owner *identity.Scope, agentID string) {
	p, err := m.assistantLedgerPath(owner, agentID)
	if err != nil {
		return
	}
	if v, ok := m.assistant.compacted.Load(p); ok && time.Since(v.(time.Time)) < assistantCompactEvery {
		return
	}
	m.assistant.compacted.Store(p, time.Now())
	m.assistant.mu.Lock()
	defer m.assistant.mu.Unlock()
	l, err := m.loadLedgerLocked(owner, agentID)
	if err != nil || len(archivable(l.Items, time.Now())) == 0 {
		return
	}
	_ = m.saveLedgerLocked(owner, l)
}

// archiveQuery selects archived items for the window: the ids named, or
// those last touched in [since, until) (unix ms; 0 leaves a side open),
// newest first, at most limit; more reports a cut.
func archiveQuery(items []workItem, ids map[string]bool, since, until int64, limit int) (out []workItem, more bool) {
	for _, it := range items {
		if len(ids) > 0 {
			if ids[it.ID] {
				out = append(out, it)
			}
			continue
		}
		at := unixMilliOf(it.UpdatedAt)
		if (since > 0 && at < since) || (until > 0 && at >= until) {
			continue
		}
		out = append(out, it)
	}
	sort.SliceStable(out, func(i, j int) bool { return unixMilliOf(out[i].UpdatedAt) > unixMilliOf(out[j].UpdatedAt) })
	if len(out) > limit {
		return out[:limit], true
	}
	return out, false
}

// handleAssistantArchive answers GET /api/apps/{aid}/assistant/archive with
// archived items, as the status lists them: ?ids=w1,w2 names them, or
// ?since=&until= (unix ms) bound when they were last touched.
func (s *Server) handleAssistantArchive(w http.ResponseWriter, r *http.Request) {
	a, ok := s.studioApp(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	var ids map[string]bool
	if raw := strings.TrimSpace(q.Get("ids")); raw != "" {
		ids = map[string]bool{}
		for _, id := range strings.Split(raw, ",") {
			if !workIDPattern.MatchString(id) || len(ids) >= assistantArchiveLimit {
				writeErr(w, http.StatusBadRequest, errors.New("invalid work item ids"))
				return
			}
			ids[id] = true
		}
	}
	bound := func(name string) (int64, bool) {
		raw := q.Get(name)
		if raw == "" {
			return 0, true
		}
		n, err := strconv.ParseInt(raw, 10, 64)
		return n, err == nil && n >= 0
	}
	since, okSince := bound("since")
	until, okUntil := bound("until")
	if !okSince || !okUntil {
		writeErr(w, http.StatusBadRequest, errors.New("invalid since or until"))
		return
	}
	items, err := s.mgr.assistantArchived(s.assistantOwner(r), a.ID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	picked, more := archiveQuery(items, ids, since, until, assistantArchiveLimit)
	out := make([]workStatus, 0, len(picked))
	for _, it := range picked {
		out = append(out, s.mgr.workStatusOf(it))
	}
	writeJSON(w, http.StatusOK, map[string]any{"work_items": out, "more": more})
}

func (s *Server) assistantRoutes() {
	s.mux.HandleFunc("GET /api/apps/{aid}/assistant/archive", s.handleAssistantArchive)
	s.mux.HandleFunc("GET /api/assistant/attention", s.handleAssistantAttention)
	s.mux.HandleFunc("GET /api/assistant/stats", s.handleAssistantStats)
	s.memoryConsolidationRoutes()
}
