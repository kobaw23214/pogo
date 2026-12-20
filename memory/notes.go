package memory

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

type NoteType string

const (
	NoteUser      NoteType = "user"
	NoteFeedback  NoteType = "feedback"
	NoteProject   NoteType = "project"
	NoteReference NoteType = "reference"
)

const MaxManagedNoteBytes = 64 << 10

var (
	ErrInvalidNote   = errors.New("invalid memory note")
	ErrSensitiveNote = errors.New("memory note may contain credentials")
	ErrNoteNotFound  = errors.New("memory note not found")
	ErrNoteTooLarge  = errors.New("memory note is too large")
)

type Note struct {
	Path string   `json:"path"`
	Type NoteType `json:"type"`
	// Description is the note's one-line summary (CleanDescription); "" for
	// none. Saving without one keeps the note's previous summary, unless
	// ExactDescription says the empty summary is meant (a restored version).
	Description      string    `json:"description,omitempty"`
	ExactDescription bool      `json:"-"`
	Content          string    `json:"content"`
	Modified         time.Time `json:"modified"`
	Created          time.Time `json:"created,omitempty"`
	SourceSession    string    `json:"source_session,omitempty"`
	Origin           string    `json:"origin"`
	// ExternalInput marks a note written automatically by a run that had read
	// content from outside the conversation — a web page, the browser, an MCP
	// server. Such content can carry sentences written to be remembered, so the
	// note is kept apart from notes without the mark (only the conversation
	// that wrote it continues it, and it never replaces one of them), and
	// consolidation checks it once, beside that conversation, keeping what the
	// user's own words there support; the check takes the mark off. Host
	// metadata, set by the distiller; stored as "inputs: external" in the
	// frontmatter.
	ExternalInput bool  `json:"external_input,omitempty"`
	SizeBytes     int64 `json:"size_bytes"`
}

// Where a note came from, as its frontmatter says. A file without one was
// written straight into the directory — in practice by a session using its
// file tools, which is how most notes are made — and is OriginSession: the
// directory is writable by every session of its scope, so no origin in a file
// proves who wrote it; the labels only sort notes into "a person wrote this"
// and "the agent did" for how a change to them is proposed.
const (
	OriginManual       = "manual"       // saved by a person on the memory page
	OriginSession      = "session"      // written into the directory by a session
	OriginDistill      = "auto-distill" // the automatic distiller after a run
	OriginConsolidated = "consolidated" // an accepted consolidation proposal
	OriginAssistant    = "assistant"    // a preference the assistant recorded
)

// noteStem is a managed note's name without ".md": letters and digits of any
// script, "_" and "-", at most 64 characters, starting with a letter or digit.
// No dot, slash or space, so a name is never a path and a kept version's name
// (history.go) splits at its first dot. It used to be lowercase ASCII with
// hyphens only, which hid the notes sessions name themselves — 生产服务端口.md,
// production_service.md — from the memory page and from consolidation.
const noteStem = `[\p{L}\p{N}][\p{L}\p{M}\p{N}_-]{0,63}`

var (
	noteName = regexp.MustCompile(`^` + noteStem + `\.md$`)
	slugName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,47}\.md$`)
)

// ValidNoteName reports a name the managed layer reads and writes.
func ValidNoteName(path string) bool { return noteName.MatchString(path) }

// ValidNewNoteName is the stricter name a model may give a note it creates:
// a lowercase slug, so machine-made notes stay predictable to search and to
// tell apart. Notes that already exist keep whatever valid name they have.
func ValidNewNoteName(path string) bool { return slugName.MatchString(path) }

// maxDescription bounds a note's summary, in runes.
const maxDescription = 160

// CleanDescription makes a summary one line of at most maxDescription runes.
func CleanDescription(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > maxDescription {
		s = strings.TrimSpace(string(r[:maxDescription])) + "…"
	}
	return s
}

func ValidNoteType(kind NoteType) bool {
	switch kind {
	case NoteUser, NoteFeedback, NoteProject, NoteReference:
		return true
	default:
		return false
	}
}

var sensitivePatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----`),
	regexp.MustCompile(`(?i)\bBearer\s+[A-Za-z0-9._~+/=-]{16,}`),
	regexp.MustCompile(`(?i)\b(?:api[_-]?key|access[_-]?token|auth[_-]?token|secret|password|passwd)\s*[:=]\s*(?:"[^"\r\n]{8,}"|'[^'\r\n]{8,}'|[A-Za-z0-9_./+\-]{12,})`),
	regexp.MustCompile(`(?i)\b[a-z][a-z0-9+.-]*://[^\s/:@]+:[^\s/@]+@[^\s]+`),
	regexp.MustCompile(`\b(?:sk-[A-Za-z0-9_-]{16,}|ghp_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{20,}|xox[baprs]-[A-Za-z0-9-]{16,}|AKIA[A-Z0-9]{16}|AIza[A-Za-z0-9_-]{20,})\b`),
	regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\b`),
}

func ContainsSensitive(content string) bool {
	for _, pattern := range sensitivePatterns {
		if pattern.MatchString(content) {
			return true
		}
	}
	return false
}

var noteLocks sync.Map

func LockNoteRoot(root string) func() {
	key, err := filepath.Abs(root)
	if err != nil {
		key = filepath.Clean(root)
	}
	if resolved, resolveErr := filepath.EvalSymlinks(key); resolveErr == nil {
		key = resolved
	}
	value, _ := noteLocks.LoadOrStore(key, &sync.Mutex{})
	lock := value.(*sync.Mutex)
	lock.Lock()
	return lock.Unlock
}

func ReadNote(root, path string) (Note, error) {
	if !ValidNoteName(path) {
		return Note{}, ErrInvalidNote
	}
	handle, err := OpenDir(root)
	if err != nil {
		return Note{}, ErrNoteNotFound
	}
	defer handle.Close()
	info, err := handle.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return Note{}, ErrNoteNotFound
	}
	if info.Size() > MaxManagedNoteBytes*2 {
		return Note{}, ErrNoteTooLarge
	}
	file, err := handle.Open(path)
	if err != nil {
		return Note{}, ErrNoteNotFound
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, MaxManagedNoteBytes*2+1))
	if err != nil {
		return Note{}, err
	}
	if len(data) > MaxManagedNoteBytes*2 {
		return Note{}, ErrNoteTooLarge
	}
	note, err := parseNote(path, string(data))
	if err != nil {
		return Note{}, err
	}
	// A file a session wrote carries no dates: the file's own time stands in,
	// so it sorts and shows where it belongs and a later change is noticed.
	if note.Modified.IsZero() {
		note.Modified = info.ModTime().UTC()
	}
	if note.Created.IsZero() {
		note.Created = note.Modified
	}
	note.SizeBytes = info.Size()
	return note, nil
}

func ListNotes(root string) ([]Note, error) {
	notes := []Note{}
	err := VisitNotes(root, func(n Note) bool {
		notes = append(notes, n)
		return true
	})
	if err != nil {
		return nil, err
	}
	return notes, nil
}

// VisitNotes reads only current, top-level managed notes through the same
// held handles as the management view. Returning false stops before the
// next read, so a bounded search need not materialize an oversized root.
func VisitNotes(root string, visit func(Note) bool) error {
	entries, err := readDir(root)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.IsDir() || !ValidNoteName(entry.Name()) {
			continue
		}
		note, err := ReadNote(root, entry.Name())
		if err == nil && !visit(note) {
			break
		}
	}
	return nil
}

func SaveNote(root string, note Note, rejectSensitive bool) (Note, error) {
	return saveNote(root, note, rejectSensitive, false)
}

// SaveNoteWithinBudget rejects a save whose resulting directory exceeds either
// Agent limit, before changing the note or its history. The caller holds
// LockNoteRoot, as with SaveNote.
func SaveNoteWithinBudget(root string, note Note, rejectSensitive bool) (Note, error) {
	return saveNote(root, note, rejectSensitive, true)
}

func saveNote(root string, note Note, rejectSensitive, bounded bool) (Note, error) {
	if !ValidNoteName(note.Path) || !ValidNoteType(note.Type) {
		return Note{}, ErrInvalidNote
	}
	note.Content = strings.TrimSpace(stripNoteFrontmatter(note.Content)) + "\n"
	if strings.TrimSpace(note.Content) == "" {
		return Note{}, ErrInvalidNote
	}
	if len(note.Content) > MaxManagedNoteBytes {
		return Note{}, ErrNoteTooLarge
	}
	note.Description = CleanDescription(note.Description)
	// The summary too: it goes into every session's listing once reviewed.
	if rejectSensitive && (ContainsSensitive(note.Content) || ContainsSensitive(note.Description)) {
		return Note{}, ErrSensitiveNote
	}
	if err := MakeDir(root); err != nil {
		return Note{}, err
	}
	var previous Note
	existed := false
	if found, err := ReadNote(root, note.Path); err == nil {
		previous, existed = found, true
		if note.Description == "" && !note.ExactDescription {
			note.Description = previous.Description
		}
		if note.Created.IsZero() {
			note.Created = previous.Created
		}
		if note.SourceSession == "" {
			note.SourceSession = previous.SourceSession
		}
		if note.Origin == "" {
			note.Origin = previous.Origin
		}
	} else if !errors.Is(err, ErrNoteNotFound) {
		return Note{}, err
	}
	now := time.Now().UTC()
	if note.Modified.IsZero() {
		note.Modified = now
	}
	if note.Created.IsZero() {
		note.Created = note.Modified
	}
	if note.Origin == "" {
		note.Origin = OriginManual
	}
	data := []byte(formatNote(note))
	if bounded {
		bytes, count, err := Usage(root)
		if err != nil {
			return Note{}, err
		}
		if existed {
			bytes -= previous.SizeBytes
		} else {
			count++
		}
		if bytes+int64(len(data)) > AgentBudgetBytes || count > AgentMaxNotes {
			return Note{}, ErrAgentBudgetExceeded
		}
	}
	handle, err := OpenDir(root)
	if err != nil {
		return Note{}, err
	}
	defer handle.Close()
	if info, statErr := handle.Lstat(note.Path); statErr == nil && !info.Mode().IsRegular() {
		return Note{}, ErrInvalidNote
	}
	// The version it replaces is kept (history.go), unless nothing a reader
	// sees changes.
	if existed && (previous.Content != note.Content || previous.Description != note.Description || previous.Type != note.Type) {
		snapshotNote(handle, note.Path)
	}
	tmp := fmt.Sprintf(".%s.%d.tmp", note.Path, time.Now().UnixNano())
	file, err := handle.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return Note{}, err
	}
	ok := false
	defer func() {
		file.Close()
		if !ok {
			_ = handle.Remove(tmp)
		}
	}()
	if _, err = file.Write(data); err != nil {
		return Note{}, err
	}
	if err = file.Sync(); err != nil {
		return Note{}, err
	}
	if err = file.Close(); err != nil {
		return Note{}, err
	}
	if err = handle.Rename(tmp, note.Path); err != nil {
		return Note{}, err
	}
	ok = true
	note.SizeBytes = int64(len(data))
	return note, nil
}

func DeleteNote(root, path string) error {
	if !ValidNoteName(path) {
		return ErrInvalidNote
	}
	handle, err := OpenDir(root)
	if err != nil {
		return ErrNoteNotFound
	}
	defer handle.Close()
	info, err := handle.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return ErrNoteNotFound
	}
	snapshotNote(handle, path)
	return handle.Remove(path)
}

func parseNote(path, raw string) (Note, error) {
	// No frontmatter, or one that names no origin: not a file this package
	// wrote (formatNote always names one).
	note := Note{Path: path, Type: NoteProject, Origin: OriginSession}
	metadata, body := splitNoteFrontmatter(raw)
	for _, line := range strings.Split(metadata, "\n") {
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		value = strings.TrimSpace(value)
		switch strings.TrimSpace(key) {
		case "type":
			note.Type = NoteType(value)
		case "modified":
			note.Modified, _ = time.Parse(time.RFC3339, value)
		case "created":
			note.Created, _ = time.Parse(time.RFC3339, value)
		case "source_session":
			note.SourceSession = value
		case "description":
			note.Description = CleanDescription(value)
		case "origin":
			if value != "" {
				note.Origin = value
			}
		case "inputs":
			note.ExternalInput = value == "external"
		}
	}
	if !ValidNoteType(note.Type) {
		return Note{}, ErrInvalidNote
	}
	note.Content = strings.TrimSpace(body) + "\n"
	return note, nil
}

func formatNote(note Note) string {
	description := ""
	if d := CleanDescription(note.Description); d != "" {
		description = "description: " + d + "\n"
	}
	inputs := ""
	if note.ExternalInput {
		inputs = "inputs: external\n"
	}
	return fmt.Sprintf("---\ntype: %s\n%smodified: %s\ncreated: %s\nsource_session: %s\norigin: %s\n%s---\n\n%s",
		note.Type, description, note.Modified.UTC().Format(time.RFC3339Nano), note.Created.UTC().Format(time.RFC3339), note.SourceSession, note.Origin, inputs, note.Content)
}

func splitNoteFrontmatter(raw string) (metadata, body string) {
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	if !strings.HasPrefix(raw, "---\n") {
		return "", raw
	}
	if end := strings.Index(raw[4:], "\n---\n"); end >= 0 {
		return raw[4 : 4+end], raw[4+end+5:]
	}
	return "", raw
}

func stripNoteFrontmatter(raw string) string {
	_, body := splitNoteFrontmatter(strings.TrimSpace(raw))
	return body
}
