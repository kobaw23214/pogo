package web

// What a conversation leaves outside its transcript and its nine sidecars
// (the ninth, <id>.jsonl.diagram-repairs.json, is its drawn blocks' repairs:
// diagram_repair.go), and that deleting it removes too (Manager.deleteSession):
//
//   - its structured questions' answers (<id>.jsonl.user-inputs.json);
//   - its subagents: the retained registry under
//     subagents/agents/<sha256(owner\x00id)>/ and each child's transcript
//     under subagents/, found in that registry and in the conversation's own
//     subagent results;
//   - its Skill packages' private inputs and artifacts (SkillRuntime);
//   - its restore points: refs/checkpoints/<record id> in its workspace's
//     shadow repository, one for each record of its transcript that a run
//     started at. The commits stay until a prune rewrites the chain;
//   - its sentinel wake receipts (sentinels/receipts/<id>/);
//   - its row in the session search index (session.ForgetIndexed), which
//     holds its text until the index heals on a later listing;
//   - its id in the workspace's file journal, as the first to touch a file;
//     the pre-images stay, they are the workspace's;
//   - the open work items it was carrying in its account's assistant
//     ledgers, closed as dropped with a note that it was deleted.
//
// The first five are removed before the conversation's ownership ends, so a
// failure leaves the conversation in place for a retry; the last two follow
// its transcript and are best effort.

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/yosukeno/pogo/identity"
	"github.com/yosukeno/pogo/session"
	"github.com/yosukeno/pogo/tools"
	"github.com/yosukeno/pogo/web/checkpoint"
)

// sessionLeftovers is what deleting a conversation reads from its transcript
// before the transcript goes.
type sessionLeftovers struct {
	// records are the transcript's record ids: its checkpoints are named
	// after some of them.
	records []string
	// children are its subagents' transcripts.
	children []string
}

// maxLeftoverLine bounds one transcript record while reading it for the
// clean-up; a longer one is skipped (it cannot be a subagent result's
// details, which are small, and its id only names a checkpoint that a run
// started at, which such a record never is).
const maxLeftoverLine = 64 << 20

func (m *Manager) readSessionLeftovers(transcript string) sessionLeftovers {
	var out sessionLeftovers
	f, err := os.Open(transcript)
	if err != nil {
		return out
	}
	defer f.Close()
	seenChild := map[string]bool{}
	addChild := func(p string) {
		if p = m.subagentTranscript(p); p != "" && !seenChild[p] {
			seenChild[p] = true
			out.children = append(out.children, p)
		}
	}
	r := bufio.NewReaderSize(f, 1<<20)
	for {
		line, err := readBoundedLine(r, maxLeftoverLine)
		if len(line) > 0 {
			var rec struct {
				ID      string `json:"id"`
				Message *struct {
					Content []struct {
						Details json.RawMessage `json:"details"`
					} `json:"content"`
				} `json:"message"`
			}
			if json.Unmarshal(line, &rec) == nil {
				if rec.ID != "" {
					out.records = append(out.records, rec.ID)
				}
				if rec.Message != nil {
					for _, b := range rec.Message.Content {
						for _, p := range subagentSessionsIn(b.Details) {
							addChild(p)
						}
					}
				}
			}
		}
		if err != nil {
			break
		}
	}
	return out
}

// readBoundedLine reads one line; a line over limit is consumed and returned
// empty.
func readBoundedLine(r *bufio.Reader, limit int) ([]byte, error) {
	var line []byte
	over := false
	for {
		chunk, err := r.ReadSlice('\n')
		if !over {
			if len(line)+len(chunk) > limit {
				over, line = true, nil
			} else {
				line = append(line, chunk...)
			}
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		return line, err
	}
}

// subagentSessionsIn is the child transcripts a tool result's details name:
// a delegation's own (tools.SubagentDetails) or a retained list's
// (tools.SubagentListDetails).
func subagentSessionsIn(details json.RawMessage) []string {
	if len(details) == 0 || details[0] != '{' {
		return nil
	}
	var d struct {
		Session string `json:"session"`
		Agents  []struct {
			Session string `json:"session"`
		} `json:"agents"`
	}
	if json.Unmarshal(details, &d) != nil {
		return nil
	}
	var out []string
	if d.Session != "" {
		out = append(out, d.Session)
	}
	for _, a := range d.Agents {
		if a.Session != "" {
			out = append(out, a.Session)
		}
	}
	return out
}

// subagentTranscript is p when it is a transcript in this server's subagents
// folder, where only delegated runs write; "" for anything else.
func (m *Manager) subagentTranscript(p string) string {
	if p == "" || !filepath.IsAbs(p) {
		return ""
	}
	p = filepath.Clean(p)
	dir := filepath.Join(m.cfg.SessionDir, session.SubagentDirName)
	name := filepath.Base(p)
	if filepath.Dir(p) != dir || filepath.Ext(name) != ".jsonl" || !validID(strings.TrimSuffix(name, ".jsonl")) {
		return ""
	}
	return p
}

// subagentRegistryDir is where a conversation's retained subagents are
// registered (tools.NewSubagentStore), relative to the session dir.
func subagentRegistryDir(owner *identity.Scope, id string) string {
	key := sha256.Sum256([]byte(sessionResultOwnerKey(owner) + "\x00" + id))
	return filepath.Join(session.SubagentDirName, "agents", hex.EncodeToString(key[:]))
}

// removeSessionData removes what a conversation keeps elsewhere, before its
// ownership ends. Each part is safe to repeat.
func (m *Manager) removeSessionData(id string, owner *identity.Scope, left sessionLeftovers) error {
	if m.cfg.SkillRuntime != nil {
		if err := m.cfg.SkillRuntime.PurgeSessionData(id); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("技能包数据: %w", err)
		}
	}
	if err := m.removeSubagents(id, owner, left.children); err != nil {
		return fmt.Errorf("子 Agent: %w", err)
	}
	// A restore point is a name for a commit, and a checkpoint repository
	// that cannot be used is "unavailable", never a reason to keep the
	// conversation (checkpoint.go): what cannot be dropped is logged.
	if shadow := m.shadowIfAny(m.ownerRootPath(owner)); shadow != nil {
		if err := shadow.Drop(left.records); err != nil {
			sessionLog(id, "").Warn("could not drop the deleted conversation's restore points", "err", err)
		}
	}
	root, err := os.OpenRoot(m.cfg.SessionDir)
	if err != nil {
		return err
	}
	defer root.Close()
	if err := root.RemoveAll(filepath.Join("sentinels", "receipts", id)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("哨兵记录: %w", err)
	}
	return nil
}

// removeSubagents removes a conversation's subagents: every child transcript
// its registry or its results name, with the child's own sidecars, then the
// registry. Nothing outside the subagents folder is touched.
func (m *Manager) removeSubagents(id string, owner *identity.Scope, children []string) error {
	root, err := os.OpenRoot(m.cfg.SessionDir)
	if err != nil {
		return err
	}
	defer root.Close()
	registry := subagentRegistryDir(owner, id)
	if dir, err := root.Open(registry); err == nil {
		entries, _ := dir.ReadDir(-1)
		dir.Close()
		for _, e := range entries {
			if !e.Type().IsRegular() || filepath.Ext(e.Name()) != ".json" {
				continue
			}
			raw, err := readRootLimited(root, filepath.Join(registry, e.Name()), 1<<20)
			if err != nil {
				continue
			}
			var rec struct {
				Session string `json:"session"`
			}
			if json.Unmarshal(raw, &rec) == nil {
				if p := m.subagentTranscript(rec.Session); p != "" {
					children = append(children, p)
				}
			}
		}
	}
	for _, p := range children {
		if err := root.Remove(filepath.Join(session.SubagentDirName, filepath.Base(p))); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		removeTranscriptSidecars(root, session.SubagentDirName, filepath.Base(p))
		session.ForgetIndexed(p)
	}
	if err := root.RemoveAll(registry); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// removeTranscriptSidecars removes every file beside a transcript that is
// named after it (<name>.<anything>: its inbox, goal, run markers, answers
// and the rest), the ones a later version adds included. dir is relative to
// root.
func removeTranscriptSidecars(root *os.Root, dir, name string) {
	f, err := root.Open(dir)
	if err != nil {
		return
	}
	entries, _ := f.ReadDir(-1)
	f.Close()
	for _, e := range entries {
		if e.Type().IsRegular() && strings.HasPrefix(e.Name(), name+".") {
			_ = root.Remove(filepath.Join(dir, e.Name()))
		}
	}
}

func readRootLimited(root *os.Root, name string, limit int64) ([]byte, error) {
	f, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, limit))
}

// ownerRootPath is an owner's workspace root, as UserRoot names it, without
// making it.
func (m *Manager) ownerRootPath(owner *identity.Scope) string {
	if owner == nil {
		return m.cfg.Cwd
	}
	if rel, ok := m.UserRootRel(*owner); ok {
		return filepath.Join(m.cfg.Cwd, filepath.FromSlash(rel))
	}
	return m.cfg.Cwd
}

// shadowIfAny is a workspace root's checkpoint repository when it has one.
// It never makes one, nor anything else of the workspace; a repository it
// opens is kept as workspaceFor keeps it, so a conversation opened later
// shares its lock.
func (m *Manager) shadowIfAny(root string) *ShadowRepo {
	if root == m.cfg.Cwd {
		return m.shadow
	}
	if !checkpoint.Exists(m.cfg.SessionDir, root) {
		return nil
	}
	return m.registeredWorkspace(root).shadow
}

// journalIfAny is a workspace root's file journal when it has one.
func (m *Manager) journalIfAny(root string) *tools.DirJournal {
	if root == m.cfg.Cwd {
		return m.journal
	}
	if _, err := os.Stat(filepath.Join(m.cfg.SessionDir, "journal", journalDirKey(root))); err != nil {
		return nil
	}
	return m.registeredWorkspace(root).journal
}

// registeredWorkspace is workspaceFor without its memory, which loading
// would make.
func (m *Manager) registeredWorkspace(root string) *ownerWorkspace {
	m.wsMu.Lock()
	defer m.wsMu.Unlock()
	ws, ok := m.workspaces[root]
	if !ok {
		ws = &ownerWorkspace{root: root}
		ws.journal = tools.NewDirJournal(filepath.Join(m.cfg.SessionDir, "journal", journalDirKey(root)), root)
		if shadow, err := NewShadowRepo(filepath.Join(m.cfg.SessionDir, "checkpoints", journalDirKey(root)), root); err == nil {
			ws.shadow = shadow
		}
		m.workspaces[root] = ws
	}
	out := *ws
	return &out
}

// afterSessionRemoved is the best-effort part, once the transcript is gone.
func (m *Manager) afterSessionRemoved(id, transcript string, owner *identity.Scope) {
	_ = os.Remove(userInputStorePath(transcript))
	session.ForgetIndexed(transcript)
	if root, err := os.OpenRoot(m.cfg.SessionDir); err == nil {
		if rel, err := filepath.Rel(m.cfg.SessionDir, filepath.Dir(transcript)); err == nil && !strings.HasPrefix(rel, "..") {
			removeTranscriptSidecars(root, rel, filepath.Base(transcript))
		}
		root.Close()
	}
	if journal := m.journalIfAny(m.ownerRootPath(owner)); journal != nil {
		journal.ForgetSession(id)
	}
	m.closeDeletedWork(owner, id)
}

// deletedWorkNote is what a work item a deleted conversation carried is
// closed with.
const deletedWorkNote = "会话已删除"

// closeDeletedWork closes the open work items a deleted conversation carried
// in its account's ledgers: each Agent's assistant mode's and the account
// assistant's. They are dropped (放弃), with a note that the conversation was
// deleted, and a hand-off waiting behind one may start.
func (m *Manager) closeDeletedWork(owner *identity.Scope, sid string) {
	dir := m.assistantDir(owner)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		name := e.Name()
		agentID := strings.TrimSuffix(name, ".json")
		if !e.Type().IsRegular() || agentID == name || !validAgentDirName(agentID) {
			continue
		}
		m.assistant.mu.Lock()
		l, err := m.loadLedgerLocked(owner, agentID)
		closed := []string{}
		if err == nil {
			now := assistantNow()
			for i := range l.Items {
				it := &l.Items[i]
				if it.WorkerSessionID == sid && it.State == "open" {
					it.State, it.Outcome, it.Note, it.ClosedAt, it.UpdatedAt = "dropped", "dropped", deletedWorkNote, now, now
					closed = append(closed, it.ID)
				}
			}
			if len(closed) > 0 {
				err = m.saveLedgerLocked(owner, l)
			}
		}
		m.assistant.mu.Unlock()
		if err != nil || len(closed) == 0 {
			continue
		}
		for _, wid := range closed {
			m.assistantEvent(owner, agentID, "work_close", map[string]any{"work_id": wid, "outcome": "dropped", "note": deletedWorkNote})
		}
		go m.assistantStartQueued(owner, agentID)
	}
	superLedgerMu.Lock()
	defer superLedgerMu.Unlock()
	if _, err := os.Stat(m.superLedgerPath(owner)); err != nil {
		return
	}
	l, err := m.loadSuperLedgerLocked(owner)
	if err != nil {
		return
	}
	changed := false
	now := assistantNow()
	for i := range l.Items {
		it := &l.Items[i]
		if it.WorkerSessionID == sid && it.State == "open" {
			it.State, it.Outcome, it.Note, it.ClosedAt, it.UpdatedAt = "dropped", "dropped", deletedWorkNote, now, now
			it.NoticePending, it.NoticeAt = "", 0
			changed = true
		}
	}
	if changed {
		_ = m.saveSuperLedgerLocked(owner, l)
	}
}
