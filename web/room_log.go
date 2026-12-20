package web

// The room log: what a group conversation's members say to each other, and
// the room's own history (who joined, who stopped a run, when the Agent
// answered). It is a sidecar beside the transcript, never part of it.
//
// The transcript is the model's message chain. A member's chat line written
// into it mid-run would land between a tool call and its result and change
// the input of a run already under way; the inbox exists to avoid exactly
// that for requests, and the room log keeps chat out of the chain altogether.
// The model meets member messages only as a fenced block at the start of its
// next run (roomEventsBlock), recorded in the transcript as what it was told.
//
// The file is append-only JSONL. The one rewrite is a recall, which replaces
// the recalled line's text so it is gone from disk, not merely hidden.

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/session"
	"github.com/yosukeno/pogo/tools"
)

const (
	roomKindChat   = "chat"
	roomKindSystem = "system"
	roomKindAnswer = "answer"

	// roomLogTail is how much of the log a snapshot carries; older lines
	// page in through the room-log endpoint.
	roomLogTail = 200
	// roomMessageMax bounds one chat line, the same order as a long IM message.
	roomMessageMax = 4000
	// roomRecallWindow is how long a member can take a message back, a
	// chat line or a request to an Agent (room_recall.go).
	roomRecallWindow = 10 * time.Minute

	// What one run is shown of the room: the latest lines, within a budget, so
	// a busy room cannot crowd out the request it precedes.
	roomEventsMaxLines = 30
	roomEventsMaxRunes = 6000

	// roomMessageMaxFiles bounds what one chat line carries.
	roomMessageMaxFiles = 9
	// roomEventsMaxImages is how many of the room's newest images a run is
	// handed as images. Older ones are still named by path in the block.
	roomEventsMaxImages = 4
)

var (
	errRoomMessageInvalid = errors.New("群消息不能为空，且不超过 4000 字")
	errRoomRecallRefused  = errors.New("只能撤回自己 10 分钟内发送的消息")
	errRoomFileInvalid    = errors.New("群消息只能带已经上传到本群的文件")
	errRoomTooManyFiles   = fmt.Errorf("一条群消息最多带 %d 个文件", roomMessageMaxFiles)
)

// RoomFile is a file or image a chat line carries. It lives in the room's
// workspace under uploads/, where every member's file panel and the Agent's
// file tools reach it.
type RoomFile struct {
	Path string `json:"path"`
	Name string `json:"name"`
	// Kind is the upload's kind: "image", a document kind, or "text".
	Kind string `json:"kind,omitempty"`
	Size int64  `json:"size,omitempty"`
	// Own says the line's author uploaded this file themselves, so taking
	// the line back may take the file with it. It is decided when the line is
	// posted, from who the upload endpoint saw; a file nobody can vouch for
	// is never deleted by a recall.
	Own bool `json:"own,omitempty"`
}

// RoomLogEntry is one line of the room log, on disk and on the wire.
type RoomLogEntry struct {
	Seq      int64       `json:"seq"`
	ID       string      `json:"id"`
	TS       int64       `json:"ts"`
	Kind     string      `json:"kind"`
	Author   *llm.Author `json:"author,omitempty"`
	Text     string      `json:"text,omitempty"`
	Mentions []string    `json:"mentions,omitempty"`
	// Files are what a chat line carries besides its words.
	Files []RoomFile `json:"files,omitempty"`
	// System lines: what happened (member_added, member_removed, member_left,
	// renamed, stopped, participation) and to whom.
	Event   string `json:"event,omitempty"`
	Subject string `json:"subject,omitempty"`
	// Answer lines: the Agent run that ended; Author is who it worked for.
	RunID string `json:"run_id,omitempty"`
	// Recalled marks a message its author took back; its text and its file
	// references are gone.
	Recalled bool `json:"recalled,omitempty"`
	// Imported are the messages a room was started with, brought from its
	// creator's private conversation (kind "context", room_from.go).
	Imported []RoomImported `json:"imported,omitempty"`
	// Agent is the Agent an answer line is from, and Text the start of what
	// it answered, for the room's other Agents and its members (a room with
	// several Agents, room_agents.go).
	Agent *RoomAgentRef `json:"agent,omitempty"`
	// ModelOutput contains only the measurements needed for a room byline.
	ModelOutput *RoomModelOutput `json:"model_output,omitempty"`
}

// RoomModelOutput omits model request and prompt details from room messages.
type RoomModelOutput struct {
	OutputTokens int64 `json:"output_tokens"`
	GenerationMS int64 `json:"generation_ms"`
}

// RoomAgentRef names one of a room's Agents.
type RoomAgentRef struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// roomLog is a room's log in memory: every line (rooms are small; the file
// is read once per load). It is shared by every loaded conversation of the
// room (roomShare), so a room with several Agents has one chat.
type roomLog struct {
	mu      sync.Mutex
	path    string
	entries []RoomLogEntry
	seq     int64
	// through is the furthest any of the room's Agents has been shown: what a
	// recall must say is already in a transcript. Each conversation keeps its
	// own position too (Session.roomThrough).
	through int64
	// uploads remembers which account uploaded which workspace path, for as
	// long as the log stays loaded. It only answers "is this file the
	// poster's own" at the moment a chat line is posted.
	uploads map[string]string
	// hubs are the loaded conversations' hubs, each told of every line.
	hubs map[*Hub]struct{}
	// retired: no conversation holds this copy any more, and the next load
	// reads the file afresh. A late writer must not append from it.
	retired bool
}

// roomShare is one room's log and ledger and how many loaded conversations
// hold them.
type roomShare struct {
	log   *roomLog
	audit *roomAudit
	refs  int
}

// acquireRoomShare hands out the log and ledger kept at the given base
// transcript path, loading them on first use.
func (m *Manager) acquireRoomShare(base string) (*roomShare, error) {
	if m == nil {
		log, err := loadRoomLog(roomLogPath(base))
		return &roomShare{log: log, audit: openRoomAudit(roomAuditPath(base)), refs: 1}, err
	}
	m.roomSharesMu.Lock()
	defer m.roomSharesMu.Unlock()
	if sh := m.roomShares[base]; sh != nil {
		sh.refs++
		return sh, nil
	}
	log, err := loadRoomLog(roomLogPath(base))
	sh := &roomShare{log: log, audit: openRoomAudit(roomAuditPath(base)), refs: 1}
	if m.roomShares == nil {
		m.roomShares = map[string]*roomShare{}
	}
	m.roomShares[base] = sh
	return sh, err
}

// releaseRoomShare lets go of one hold; the last one retires the copy.
func (m *Manager) releaseRoomShare(base string) {
	if m == nil {
		return
	}
	m.roomSharesMu.Lock()
	defer m.roomSharesMu.Unlock()
	sh := m.roomShares[base]
	if sh == nil {
		return
	}
	if sh.refs--; sh.refs > 0 {
		return
	}
	delete(m.roomShares, base)
	sh.log.mu.Lock()
	sh.log.retired = true
	sh.log.mu.Unlock()
	sh.audit.mu.Lock()
	sh.audit.retired = true
	sh.audit.mu.Unlock()
}

func loadRoomLog(path string) (*roomLog, error) {
	log := &roomLog{path: path, hubs: map[*Hub]struct{}{}}
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return log, nil
	}
	if err != nil {
		return log, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 1<<20)
	for sc.Scan() {
		var e RoomLogEntry
		if json.Unmarshal(sc.Bytes(), &e) != nil || e.Seq <= log.seq {
			// A torn last line (a crash mid-append) or a duplicate is skipped:
			// the log is a record of what was said, not an authority anything
			// else depends on.
			continue
		}
		log.entries = append(log.entries, e)
		log.seq = e.Seq
	}
	return log, sc.Err()
}

// noteRoomUpload remembers who uploaded a file into a group conversation.
func (s *Session) noteRoomUpload(rel, by string) {
	if s.room == nil || by == "" {
		return
	}
	s.room.mu.Lock()
	if s.room.uploads == nil {
		s.room.uploads = map[string]string{}
	}
	s.room.uploads[rel] = by
	s.room.mu.Unlock()
	s.audit(RoomAuditEntry{Kind: roomAuditUpload, Actor: by, Subject: auditLine(rel, roomAuditTarget)})
}

// roomFiles checks what a chat line wants to carry: files already uploaded
// into this room's workspace, each named once, within the count a line may
// hold.
func (s *Session) roomFiles(author string, attachments []string) ([]RoomFile, error) {
	if s.room == nil || len(attachments) == 0 {
		return nil, nil
	}
	var out []RoomFile
	seen := map[string]bool{}
	for _, rel := range attachments {
		rel = path.Clean(filepath.ToSlash(rel))
		if seen[rel] {
			continue
		}
		seen[rel] = true
		if !isUploadRef(rel) {
			return nil, errRoomFileInvalid
		}
		meta, ok := s.attachmentMeta(rel)
		if !ok {
			return nil, errRoomFileInvalid
		}
		out = append(out, RoomFile{Path: meta.Path, Name: meta.Name, Kind: meta.Kind, Size: meta.Size})
	}
	if len(out) > roomMessageMaxFiles {
		return nil, errRoomTooManyFiles
	}
	s.room.mu.Lock()
	for i := range out {
		out[i].Own = author != "" && s.room.uploads[out[i].Path] == author
	}
	s.room.mu.Unlock()
	return out, nil
}

// The suffix is not .jsonl on purpose: every *.jsonl in the sessions
// directory is read as a transcript (the listing, the index, the startup sweep
// of empty sessions), and a room log is not one.
func roomLogPath(transcript string) string { return transcript + ".room.ndjson" }

// openRoomLog takes hold of the room's log and ledger and seeds the hub with
// the log's tail. They live beside the transcript of the room's first
// conversation; a further Agent's conversation shares them (roomPrimary).
// history is this conversation's transcript, which says how far its model
// has read.
func (s *Session) openRoomLog(history []session.Timed) error {
	base := s.store.Path()
	if s.mgr != nil && s.mgr.roomPrimary != nil {
		if primary, ok := s.mgr.roomPrimary(s.ID); ok && primary != s.ID {
			base = s.mgr.transcriptPath(primary)
		}
	}
	var through int64
	for _, m := range history {
		if m.Message.RoomThrough > through {
			through = m.Message.RoomThrough
		}
	}
	share, err := s.mgr.acquireRoomShare(base)
	// The room's ledger opens with its log: both exist for every group
	// conversation and for nothing else.
	s.room, s.roomAudit, s.roomBase = share.log, share.audit, base
	log := share.log
	log.mu.Lock()
	s.roomThrough = through
	if through > log.through {
		log.through = through
	}
	log.hubs[s.hub] = struct{}{}
	tail := log.tailLocked()
	log.mu.Unlock()
	s.hub.SeedRoomLog(tail)
	return err
}

// releaseRoomLog lets go of the room's log and ledger when the conversation
// closes.
func (s *Session) releaseRoomLog() {
	if s.room == nil {
		return
	}
	s.room.mu.Lock()
	delete(s.room.hubs, s.hub)
	s.room.mu.Unlock()
	s.mgr.releaseRoomShare(s.roomBase)
}

// rejoinRoomLog points a conversation just added to a room at the room's
// shared log and ledger: when it was built the room did not name it yet, so
// it opened a log of its own, still empty.
func (s *Session) rejoinRoomLog() error {
	s.releaseRoomLog()
	return s.openRoomLog(nil)
}

// roomHubs is every loaded conversation of the room the log belongs to,
// which each new line is published to.
func (s *Session) roomHubsLocked() []*Hub {
	out := []*Hub{s.hub}
	for h := range s.room.hubs {
		if h != s.hub {
			out = append(out, h)
		}
	}
	return out
}

func (l *roomLog) tailLocked() []RoomLogEntry {
	if len(l.entries) <= roomLogTail {
		return append([]RoomLogEntry(nil), l.entries...)
	}
	return append([]RoomLogEntry(nil), l.entries[len(l.entries)-roomLogTail:]...)
}

// appendRoomEntry stamps, persists and publishes one line. The caller fills
// kind and content; seq, id and time are the log's.
func (s *Session) appendRoomEntry(e RoomLogEntry) (RoomLogEntry, error) {
	return s.appendAuditedRoomEntry(e, nil, 0)
}

var errRoomAutoChatMoved = errors.New("room chat moved past this judgement")

// A judgement that produced a line becomes visible with that line. Write its
// audit record after the line was saved and before readers or hubs can see it.
func (s *Session) appendAuditedRoomEntry(e RoomLogEntry, record *RoomAuditEntry, observedSeq int64) (RoomLogEntry, error) {
	if s.room == nil {
		return RoomLogEntry{}, errors.New("not a group conversation")
	}
	l := s.room
	l.mu.Lock()
	if l.retired {
		l.mu.Unlock()
		return RoomLogEntry{}, ErrNotFound
	}
	if record != nil {
		for i := len(l.entries) - 1; i >= 0 && l.entries[i].Seq > observedSeq; i-- {
			if l.entries[i].Kind == roomKindChat {
				l.mu.Unlock()
				return RoomLogEntry{}, errRoomAutoChatMoved
			}
		}
	}
	e.Seq = l.seq + 1
	e.ID = "r" + randomID(6)
	e.TS = nowMS()
	line, err := json.Marshal(e)
	if err != nil {
		l.mu.Unlock()
		return RoomLogEntry{}, err
	}
	if err := appendLine(l.path, line); err != nil {
		l.mu.Unlock()
		return RoomLogEntry{}, err
	}
	if record != nil {
		s.audit(*record)
	}
	l.seq = e.Seq
	l.entries = append(l.entries, e)
	hubs := s.roomHubsLocked()
	l.mu.Unlock()
	for _, h := range hubs {
		h.Publish(Event{Type: EvRoomMessage, RoomEntry: &e})
	}
	s.nudgeRoom(nudgeLine)
	return e, nil
}

// nudgeRoom tells the room's members, wherever they are, that something
// happened here (activity_stream.go).
func (s *Session) nudgeRoom(what string) {
	if s.mgr != nil && s.mgr.roomNudge != nil {
		s.mgr.roomNudge(s.ID, what)
	}
}

func appendLine(path string, line []byte) error {
	// O_RDWR rather than O_WRONLY so the last byte can be checked; O_APPEND
	// still sends every write to the end.
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	// A crash mid-append leaves a line without its newline. Start a new line
	// instead of gluing this entry onto the torn one, which would cost both.
	if st, err := f.Stat(); err == nil && st.Size() > 0 {
		var last [1]byte
		if _, err := f.ReadAt(last[:], st.Size()-1); err == nil && last[0] != '\n' {
			line = append([]byte{'\n'}, line...)
		}
	}
	if _, err := f.Write(append(line, '\n')); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// postRoomMessage adds a member's chat line: words, files, or both. Mentions
// are already narrowed to the room's members and files checked by the caller.
func (s *Session) postRoomMessage(author *llm.Author, text string, mentions []string, files []RoomFile) (RoomLogEntry, error) {
	text = strings.TrimSpace(text)
	if (text == "" && len(files) == 0) || utf8.RuneCountInString(text) > roomMessageMax || author == nil {
		return RoomLogEntry{}, errRoomMessageInvalid
	}
	return s.appendRoomEntry(RoomLogEntry{Kind: roomKindChat, Author: author.Clone(), Text: text, Mentions: mentions, Files: files})
}

// recallResult says what taking a line back did.
type recallResult struct {
	// Seen: the model had already been shown the line; its copy stays in
	// the transcript.
	Seen bool
	// FilesRemoved and FilesKept count the line's files that left the
	// workspace with it and those that stayed.
	FilesRemoved, FilesKept int
}

// recallRoomMessage takes a member's own message back within the window. The
// line is rewritten without its text, so the words leave the disk too; a copy
// the model was already shown stays in the transcript, which the result says.
//
// The line's files leave the workspace with it only when nothing is lost or
// broken by that: the author uploaded the file themselves, the model has not
// been shown the line (the transcript would otherwise name a file that is
// gone), no other line or message refers to it, and it is still the size it
// was posted at. Any other file just loses this line's reference.
func (s *Session) recallRoomMessage(id, by string, now time.Time) (RoomLogEntry, recallResult, error) {
	var res recallResult
	if s.room == nil {
		return RoomLogEntry{}, res, ErrNotFound
	}
	l := s.room
	l.mu.Lock()
	i := -1
	for j := range l.entries {
		if l.entries[j].ID == id {
			i = j
			break
		}
	}
	if i < 0 {
		l.mu.Unlock()
		return RoomLogEntry{}, res, ErrNotFound
	}
	e := l.entries[i]
	if e.Kind != roomKindChat || e.Author == nil || e.Author.Name != by || e.Recalled ||
		now.Sub(time.UnixMilli(e.TS)) > roomRecallWindow {
		l.mu.Unlock()
		return RoomLogEntry{}, res, errRoomRecallRefused
	}
	res.Seen = e.Seq <= l.through
	var doomed []RoomFile
	for _, f := range e.Files {
		if f.Own && !res.Seen && !roomFileNamedElsewhere(l.entries, e.ID, f.Path) {
			doomed = append(doomed, f)
		} else {
			res.FilesKept++
		}
	}
	recalled := e
	recalled.Text, recalled.Mentions, recalled.Files, recalled.Recalled = "", nil, nil, true
	next := append([]RoomLogEntry(nil), l.entries...)
	next[i] = recalled
	if l.retired {
		l.mu.Unlock()
		return RoomLogEntry{}, recallResult{}, ErrNotFound
	}
	if err := rewriteRoomLog(l.path, next); err != nil {
		l.mu.Unlock()
		return RoomLogEntry{}, recallResult{}, err
	}
	l.entries = next
	hubs := s.roomHubsLocked()
	l.mu.Unlock()
	// Files go only after the log no longer names them.
	if len(doomed) > 0 {
		inTranscript := map[string]bool{}
		refs, _ := sessionUploadRefs(s.Path())
		for _, ref := range refs {
			inTranscript[ref] = true
		}
		files := s.filesAt(s.cwd)
		defer files.Close()
		for _, f := range doomed {
			abs, err := attachAbs(s.cwd, f.Path)
			if err != nil {
				res.FilesKept++
				continue
			}
			st, statErr := files.Stat(abs)
			if statErr != nil || inTranscript[f.Path] || st.Size() != f.Size || files.Remove(abs) != nil {
				res.FilesKept++
				continue
			}
			res.FilesRemoved++
		}
	}
	for _, h := range hubs {
		h.Publish(Event{Type: EvRoomMessage, RoomEntry: &recalled})
	}
	s.nudgeRoom(nudgeLine)
	return recalled, res, nil
}

// roomFileNamedElsewhere reports whether a line other than self still
// carries the file.
func roomFileNamedElsewhere(entries []RoomLogEntry, self, rel string) bool {
	for _, e := range entries {
		if e.ID == self || e.Recalled {
			continue
		}
		for _, f := range e.Files {
			if f.Path == rel {
				return true
			}
		}
	}
	return false
}

func rewriteRoomLog(path string, entries []RoomLogEntry) error {
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	w := bufio.NewWriter(f)
	for _, e := range entries {
		line, err := json.Marshal(e)
		if err != nil {
			f.Close()
			return err
		}
		w.Write(line)
		w.WriteByte('\n')
	}
	if err := w.Flush(); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// roomLogPage lists lines older than before (0 means the newest), oldest
// first, at most limit of them.
func (s *Session) roomLogPage(before int64, limit int) []RoomLogEntry {
	if s.room == nil {
		return nil
	}
	if limit <= 0 || limit > roomLogTail {
		limit = 50
	}
	l := s.room
	l.mu.Lock()
	defer l.mu.Unlock()
	end := len(l.entries)
	if before > 0 {
		end = 0
		for end < len(l.entries) && l.entries[end].Seq < before {
			end++
		}
	}
	start := end - limit
	if start < 0 {
		start = 0
	}
	return append([]RoomLogEntry(nil), l.entries[start:end]...)
}

// roomEvents is what a message bound for the model is shown of the room.
type roomEvents struct {
	// block is the fenced text: who said what, and which files they shared.
	block llm.Block
	// images are the newest images among those lines, oldest first, for a
	// model that can look at them.
	images []RoomFile
	// through is the log position this covers.
	through int64
}

// roomEventsNow gathers what members said and shared since the model last
// looked, newest kept within a line and size budget. ok is false when there
// is nothing new. The caller records the position only once the message is
// certain to reach the model, so a run that never starts shows the same lines
// next time.
func (s *Session) roomEventsNow() (roomEvents, bool) {
	if s.room == nil {
		return roomEvents{}, false
	}
	l := s.room
	l.mu.Lock()
	var fresh []RoomLogEntry
	for _, e := range l.entries {
		if e.Seq <= s.roomThrough || e.Recalled {
			continue
		}
		switch {
		case e.Kind == roomKindChat || e.Kind == roomKindContext || e.Kind == roomKindAuto:
			fresh = append(fresh, e)
		case e.Kind == roomKindAnswer && e.Text != "" && s.otherAgent(e.Agent):
			// What another of the room's Agents answered; this Agent's own
			// answers are in its transcript already.
			fresh = append(fresh, e)
		}
	}
	upTo := l.seq
	l.mu.Unlock()
	if len(fresh) == 0 {
		return roomEvents{}, false
	}
	omitted := 0
	if len(fresh) > roomEventsMaxLines {
		omitted = len(fresh) - roomEventsMaxLines
		fresh = fresh[omitted:]
	}
	// Newest first until the budget is spent; the newest line always fits.
	runes, keep := 0, 0
	for i := len(fresh) - 1; i >= 0; i-- {
		n := utf8.RuneCountInString(fresh[i].Text)
		for _, m := range fresh[i].Imported {
			n += utf8.RuneCountInString(m.Text) + 32
		}
		for _, f := range fresh[i].Files {
			n += utf8.RuneCountInString(f.Path) + utf8.RuneCountInString(f.Name) + 32
		}
		if keep > 0 && runes+n > roomEventsMaxRunes {
			break
		}
		runes += n
		keep++
	}
	omitted += len(fresh) - keep
	fresh = fresh[len(fresh)-keep:]

	var b strings.Builder
	var images []RoomFile
	fmt.Fprintf(&b, "<room_events count=\"%d\" omitted=\"%d\">\n", len(fresh), omitted)
	for _, e := range fresh {
		if e.Kind == roomKindContext {
			// What the room was started with: the creator's earlier
			// conversation with this Agent, in its own words and the Agent's.
			fmt.Fprintf(&b, "<imported from=\"%s\" id=\"%s\" at=\"%s\">\n",
				html.EscapeString(e.Author.Name), html.EscapeString(e.Author.ID), time.UnixMilli(e.TS).Format("01-02 15:04"))
			for _, m := range e.Imported {
				fmt.Fprintf(&b, "<msg role=\"%s\">%s</msg>\n", html.EscapeString(m.Role), html.EscapeString(m.Text))
			}
			for _, f := range e.Files {
				fmt.Fprintf(&b, "<file path=\"%s\" name=\"%s\" kind=\"%s\"/>\n",
					html.EscapeString(f.Path), html.EscapeString(f.Name), html.EscapeString(f.Kind))
			}
			b.WriteString("</imported>\n")
			continue
		}
		if e.Kind == roomKindAuto || e.Kind == roomKindAnswer {
			at := time.UnixMilli(e.TS).Format("01-02 15:04")
			if !s.otherAgent(e.Agent) {
				// What the model itself said in the room unasked (room_auto.go).
				fmt.Fprintf(&b, "<you_said at=\"%s\">%s</you_said>\n", at, html.EscapeString(e.Text))
				continue
			}
			// Another Agent of the room: its answer to someone, or a line it
			// said unasked (room_agents.go).
			to := ""
			if e.Kind == roomKindAnswer && e.Author != nil {
				to = fmt.Sprintf(" to=\"%s\"", html.EscapeString(e.Author.Name))
			}
			fmt.Fprintf(&b, "<agent from=\"%s\"%s at=\"%s\">%s</agent>\n", html.EscapeString(e.Agent.Name), to, at, html.EscapeString(e.Text))
			continue
		}
		fmt.Fprintf(&b, "<msg from=\"%s\" id=\"%s\" at=\"%s\">%s",
			html.EscapeString(e.Author.Name), html.EscapeString(e.Author.ID),
			time.UnixMilli(e.TS).Format("01-02 15:04"), html.EscapeString(e.Text))
		for _, f := range e.Files {
			fmt.Fprintf(&b, "<file path=\"%s\" name=\"%s\" kind=\"%s\"/>",
				html.EscapeString(f.Path), html.EscapeString(f.Name), html.EscapeString(f.Kind))
			if f.Kind == "image" {
				images = append(images, f)
			}
		}
		b.WriteString("</msg>\n")
	}
	// The block ends its own line: what follows it in the request (the
	// speaker tag, then the member's words) is joined on with no separator.
	b.WriteString("</room_events>\n")
	if len(images) > roomEventsMaxImages {
		images = images[len(images)-roomEventsMaxImages:]
	}
	return roomEvents{block: llm.Block{Type: llm.BlockText, Text: b.String(), InputRoomEvents: true}, images: images, through: upTo}, true
}

// withRoomEvents places what members said since the model last looked ahead
// of a message's words; images stay first. With asImages, the room's newest
// shared images join the message as images, marked as room context so the
// page does not draw them as the sender's own; without it they are only named
// by path in the block. It returns the content, the log position the block
// covers (0 when there was nothing new to show) and handles for the shared
// images. The caller passes the position to markRoomShown once the message
// is certain to reach the model. The content it was given is left as it was.
func (s *Session) withRoomEvents(blocks []llm.Block, asImages bool) ([]llm.Block, int64, []tools.ImageHandle) {
	ev, ok := s.roomEventsNow()
	if !ok {
		return blocks, 0, nil
	}
	at := 0
	for at < len(blocks) && blocks[at].Type == llm.BlockImage {
		at++
	}
	insert := make([]llm.Block, 0, len(ev.images)+1)
	var handles []tools.ImageHandle
	for _, f := range ev.images {
		// A file someone has since removed from the workspace is still named
		// in the block; it just cannot be looked at.
		if _, ok := s.attachmentMeta(f.Path); !ok {
			continue
		}
		handles = append(handles, tools.ImageHandle{Ref: f.Path, Name: f.Name})
		if asImages {
			insert = append(insert, llm.Block{Type: llm.BlockImage, ImageRef: f.Path, ImageName: f.Name, InputRoomEvents: true})
		}
	}
	insert = append(insert, ev.block)
	return append(blocks[:at:at], append(insert, blocks[at:]...)...), ev.through, handles
}

// markRoomShown records that the model has now been shown the room up to seq.
func (s *Session) markRoomShown(seq int64) {
	if s.room == nil || seq == 0 {
		return
	}
	s.room.mu.Lock()
	if seq > s.roomThrough {
		s.roomThrough = seq
	}
	if seq > s.room.through {
		s.room.through = seq
	}
	s.room.mu.Unlock()
}

// otherAgent reports whether a line names one of the room's Agents other than
// this conversation's. A line that names none is this Agent's: it was
// written before rooms had more than one.
func (s *Session) otherAgent(a *RoomAgentRef) bool {
	return a != nil && a.ID != s.studioID
}

// roomTalks counts what was said in a room, for its row in the room list:
// members' messages, the Agents' answers and their words of their own, none
// of them taken back. A request to an Agent lives in that Agent's
// conversation; the log marks it with the answer line, so it counts once,
// together with its answer. last is when the newest of them was said.
func roomTalks(entries []RoomLogEntry) (n int, last int64) {
	for _, e := range entries {
		if e.Recalled {
			continue
		}
		switch e.Kind {
		case roomKindChat, roomKindAnswer, roomKindAuto:
			n++
			last = max(last, e.TS)
		}
	}
	return n, last
}

// roomUnread counts what an account has not seen: other members' lines,
// room events about others, and every Agent answer, after its read position.
// mentioned says whether one of those lines names it.
func roomUnread(entries []RoomLogEntry, lastRead int64, me string) (unread int, mentioned bool) {
	for _, e := range entries {
		if e.Seq <= lastRead || e.Recalled {
			continue
		}
		switch e.Kind {
		case roomKindAnswer, roomKindAuto:
			unread++
		case roomKindChat, roomKindSystem, roomKindContext:
			if e.Author != nil && e.Author.Name == me {
				continue
			}
			unread++
			for _, m := range e.Mentions {
				if m == me {
					mentioned = true
				}
			}
		}
	}
	return unread, mentioned
}

// readRoomLogFile reads a room log without a live session, for list rows of
// rooms nobody has open.
func readRoomLogFile(path string) []RoomLogEntry {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	var out []RoomLogEntry
	var last int64
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 1<<20)
	for sc.Scan() {
		var e RoomLogEntry
		if json.Unmarshal(sc.Bytes(), &e) != nil || e.Seq <= last {
			continue
		}
		out = append(out, e)
		last = e.Seq
	}
	return out
}

// roomEntries is the whole log, from the live session when there is one.
func (s *Server) roomEntries(sid string) []RoomLogEntry {
	if sess := s.mgr.loadedSession(sid); sess != nil && sess.room != nil {
		sess.room.mu.Lock()
		defer sess.room.mu.Unlock()
		return append([]RoomLogEntry(nil), sess.room.entries...)
	}
	return readRoomLogFile(roomLogPath(s.mgr.transcriptPath(sid)))
}

// ---- handlers --------------------------------------------------------------

// postMemberMessage files a chat line from a member: text, @mentions of other
// members, and files already uploaded into the room's workspace. Anything
// only a request can carry (Skills, references, picked page elements) still
// goes to the Agent.
func (s *Server) postMemberMessage(w http.ResponseWriter, r *http.Request, sess *Session, rec roomRecord, prompt string, attachments []string, parts []MessageInputPart, mentions []string) {
	text := prompt
	if parts != nil {
		var b strings.Builder
		for _, p := range parts {
			if p.Type != "text" {
				writeErr(w, http.StatusBadRequest, errors.New("群消息只支持文字、图片和文件，技能和引用请 @Agent 发送"))
				return
			}
			b.WriteString(p.Text)
		}
		text = b.String()
	}
	me := callerName(r)
	files, err := sess.roomFiles(me, attachments)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	var named []string
	seen := map[string]bool{me: true}
	for _, m := range mentions {
		if !seen[m] && rec.role(m) != "" {
			seen[m] = true
			named = append(named, m)
		}
	}
	entry, err := sess.postRoomMessage(authorFor(me), text, named, files)
	if errors.Is(err, errRoomMessageInvalid) {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	// A room whose Agent may speak up unasked looks again once the chat
	// pauses (room_auto.go). It is the room's first Agent that speaks, so
	// its conversation is the one considered, loaded if the line was posted
	// from another Agent's page.
	if rec.participation() == roomParticipationAuto {
		if rec.SessionID == sess.ID {
			s.roomAutoArm(rec.SessionID, roomAutoPause)
		} else if _, err := s.mgr.Get(rec.SessionID); err == nil {
			s.roomAutoArm(rec.SessionID, roomAutoPause)
		}
	}
	writeJSON(w, http.StatusCreated, map[string]any{"room_message": entry})
}

// handleRoomLog pages older room-log lines for a member: ?before=<seq>
// (exclusive; absent means the newest) and ?limit=.
func (s *Server) handleRoomLog(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.session(w, r)
	if !ok {
		return
	}
	if _, role := s.roomRole(r, sess.ID); role == "" || sess.room == nil {
		writeErr(w, http.StatusNotFound, ErrNotFound)
		return
	}
	before, _ := strconv.ParseInt(r.URL.Query().Get("before"), 10, 64)
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	entries := sess.roomLogPage(before, limit)
	if entries == nil {
		entries = []RoomLogEntry{}
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{"entries": entries})
}

// handleRoomRecall takes back the caller's own recent message. The answer
// says whether the model had already been shown it (such a copy stays in the
// conversation's transcript) and what became of the line's files.
func (s *Server) handleRoomRecall(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.session(w, r)
	if !ok {
		return
	}
	if _, role := s.roomRole(r, sess.ID); role == "" {
		writeErr(w, http.StatusNotFound, ErrNotFound)
		return
	}
	entry, res, err := sess.recallRoomMessage(r.PathValue("id"), callerName(r), time.Now())
	switch {
	case errors.Is(err, ErrNotFound):
		writeErr(w, http.StatusNotFound, err)
	case errors.Is(err, errRoomRecallRefused):
		writeErr(w, http.StatusForbidden, err)
	case err != nil:
		writeErr(w, http.StatusInternalServerError, err)
	default:
		detail := ""
		if res.FilesRemoved > 0 {
			detail = fmt.Sprintf("files removed: %d", res.FilesRemoved)
		}
		sess.audit(RoomAuditEntry{Kind: roomAuditRecall, Actor: callerName(r), Detail: detail})
		writeJSON(w, http.StatusOK, map[string]any{"entry": entry, "seen_by_agent": res.Seen, "files_removed": res.FilesRemoved, "files_kept": res.FilesKept})
	}
}

// handleRoomRead moves the caller's read position forward, never back and
// never past the newest line.
func (s *Server) handleRoomRead(w http.ResponseWriter, r *http.Request) {
	rec, me, ok := s.roomForCaller(w, r)
	if !ok {
		return
	}
	var body struct {
		Seq int64 `json:"seq"`
	}
	if err := decodeBody(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	var latest int64
	if entries := s.roomEntries(rec.SessionID); len(entries) > 0 {
		latest = entries[len(entries)-1].Seq
	}
	seq := min(body.Seq, latest)
	m, _ := rec.member(me)
	if seq > m.LastRead {
		if _, err := s.rooms.update(rec.ID, func(x *roomRecord) error {
			for i := range x.Members {
				if x.Members[i].Username == me && seq > x.Members[i].LastRead {
					x.Members[i].LastRead = seq
				}
			}
			return nil
		}); err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
	} else {
		seq = m.LastRead
	}
	writeJSON(w, http.StatusOK, map[string]any{"last_read": seq})
}

// roomUnreadView is one room's unread state on the activity poll.
type roomUnreadView struct {
	Unread    int  `json:"unread"`
	Mentioned bool `json:"mentioned,omitempty"`
	// Requests is how many accounts wait to join; only the owner is told.
	Requests int `json:"requests,omitempty"`
}

// roomActivity is the caller's unread state in each of their group
// conversations, keyed by session id, for the sidebar's badges. It rides the
// activity poll the sidebar already makes, so a room nobody has open still
// shows that something new was said there, or, to its owner, that someone
// waits to join. Rooms with neither are left out.
func (s *Server) roomActivity(r *http.Request) map[string]roomUnreadView {
	me := callerName(r)
	if s.rooms == nil || me == "" || !s.multiuser() {
		return nil
	}
	var out map[string]roomUnreadView
	for _, rec := range s.rooms.forUser(me) {
		m, _ := rec.member(me)
		unread, mentioned := roomUnread(s.roomEntries(rec.SessionID), m.LastRead, me)
		requests := 0
		if m.Role == roomRoleOwner {
			requests = len(rec.Requests)
		}
		if unread == 0 && requests == 0 {
			continue
		}
		if out == nil {
			out = map[string]roomUnreadView{}
		}
		// Each of the room's conversations is a row on its own Agent's page.
		for _, sid := range rec.sessionIDs() {
			out[sid] = roomUnreadView{Unread: unread, Mentioned: mentioned, Requests: requests}
		}
	}
	return out
}
