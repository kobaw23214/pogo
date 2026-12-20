package web

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/yosukeno/pogo/memory"
	"github.com/yosukeno/pogo/tools"
)

// Vouched-for notes ("reviewed" in the names here, from when a person had to
// review each). The memory listing in every session's prompt can carry a
// one-line summary per note, so a model picks the note to read without
// opening every file (Anthropic's agent memory work keeps a small index in
// every session for the same reason). The memory directory is writable by
// every session of its scope, so text from the files themselves — a
// description in the frontmatter, a heading — proves nothing about who wrote
// it, and an always-loaded layer would carry an injected line into every
// session after. The host therefore keeps, outside the directory, the notes
// it can vouch for: one its own consolidation wrote (a tool-less model call
// the host made, its summary checked on the way in — memory_consolidate.go),
// a preference the user stated in their own words, a note a person saved or
// a version they restored on the memory page. Each entry holds the summary
// and the hash of the note as it was then; the listing shows the summary only
// while the note still matches, so a note a session rewrote loses it.

type reviewedNote struct {
	Hash        string `json:"hash"`
	Description string `json:"description"`
	At          string `json:"at"`
}

type reviewedIndex struct {
	Root  string                  `json:"root"`
	Notes map[string]reviewedNote `json:"notes"`
}

type reviewedCacheEntry struct {
	mod   time.Time
	size  int64
	index reviewedIndex
}

// reviewedState guards the index files; one per memory root.
type reviewedState struct {
	mu    sync.Mutex
	cache sync.Map // index path -> reviewedCacheEntry
}

func reviewedHash(note memory.Note) string {
	sum := sha256.Sum256([]byte(string(note.Type) + "\x00" + memory.CleanDescription(note.Description) + "\x00" + note.Content))
	return hex.EncodeToString(sum[:])
}

func cleanRoot(root string) string {
	if abs, err := filepath.Abs(root); err == nil {
		root = abs
	}
	if resolved, err := filepath.EvalSymlinks(root); err == nil {
		root = resolved
	}
	return filepath.Clean(root)
}

func (m *Manager) reviewedPath(root string) string {
	sum := sha256.Sum256([]byte(cleanRoot(root)))
	return filepath.Join(m.cfg.SessionDir, "memory-reviewed", hex.EncodeToString(sum[:8])+".json")
}

func (m *Manager) loadReviewed(root string) reviewedIndex {
	p := m.reviewedPath(root)
	st, err := os.Stat(p)
	if err != nil {
		return reviewedIndex{Root: cleanRoot(root), Notes: map[string]reviewedNote{}}
	}
	if v, ok := m.reviewed.cache.Load(p); ok {
		if e := v.(reviewedCacheEntry); e.mod.Equal(st.ModTime()) && e.size == st.Size() {
			return e.index
		}
	}
	raw, err := os.ReadFile(p)
	var idx reviewedIndex
	if err != nil || json.Unmarshal(raw, &idx) != nil || idx.Root != cleanRoot(root) {
		return reviewedIndex{Root: cleanRoot(root), Notes: map[string]reviewedNote{}}
	}
	if idx.Notes == nil {
		idx.Notes = map[string]reviewedNote{}
	}
	m.reviewed.cache.Store(p, reviewedCacheEntry{mod: st.ModTime(), size: st.Size(), index: idx})
	return idx
}

func (m *Manager) saveReviewed(root string, edit func(map[string]reviewedNote)) {
	m.reviewed.mu.Lock()
	defer m.reviewed.mu.Unlock()
	idx := m.loadReviewed(root)
	notes := make(map[string]reviewedNote, len(idx.Notes)+1)
	for k, v := range idx.Notes {
		notes[k] = v
	}
	edit(notes)
	idx.Notes = notes
	p := m.reviewedPath(root)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return
	}
	raw, err := json.MarshalIndent(idx, "", "  ")
	if err != nil {
		return
	}
	tmp := p + ".tmp"
	if os.WriteFile(tmp, raw, 0o600) == nil {
		_ = os.Rename(tmp, p)
	}
	m.reviewed.cache.Delete(p)
}

// markReviewed records a note as the host vouches for it now. Its summary is
// the note's description, or else its first heading or line.
func (m *Manager) markReviewed(root string, note memory.Note) {
	if !memory.ValidNoteName(note.Path) {
		return
	}
	about := memory.CleanDescription(note.Description)
	if about == "" {
		about = noteHeading(note.Content)
	}
	m.saveReviewed(root, func(notes map[string]reviewedNote) {
		notes[note.Path] = reviewedNote{Hash: reviewedHash(note), Description: about, At: assistantNow()}
	})
}

func (m *Manager) forgetReviewed(root, path string) {
	m.saveReviewed(root, func(notes map[string]reviewedNote) { delete(notes, path) })
}

func (m *Manager) forgetReviewedRoot(root string) {
	m.reviewed.mu.Lock()
	defer m.reviewed.mu.Unlock()
	// A linked directory's target can be another Agent's memory. Its reviewed
	// index is that Agent's, so delete only the original lexical index then.
	var paths []string
	if tools.RealAt(m.cfg.Cwd, root) {
		paths = append(paths, m.reviewedPath(root))
	}
	if abs, err := filepath.Abs(root); err == nil {
		sum := sha256.Sum256([]byte(filepath.Clean(abs)))
		paths = append(paths, filepath.Join(m.cfg.SessionDir, "memory-reviewed", hex.EncodeToString(sum[:8])+".json"))
	}
	for _, p := range paths {
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			memoryLog("", "cannot delete reviewed memory state: "+err.Error())
		}
		m.reviewed.cache.Delete(p)
	}
}

// reviewedNoteOf reports whether a note is as it was when last vouched for.
func (m *Manager) reviewedNoteOf(root string, note memory.Note) (reviewedNote, bool) {
	r, ok := m.loadReviewed(root).Notes[note.Path]
	return r, ok && r.Hash == reviewedHash(note)
}

// reviewedDescription is the listing's describer: the reviewed summary of a
// note that still matches, else "".
func (m *Manager) reviewedDescription(root, rel string) string {
	if strings.Contains(rel, "/") || !memory.ValidNoteName(rel) {
		return ""
	}
	note, err := memory.ReadNote(root, rel)
	if err != nil {
		return ""
	}
	if r, ok := m.reviewedNoteOf(root, note); ok {
		return r.Description
	}
	return ""
}

// noteHeading is a note's first heading, or else its first line, as a
// summary.
func noteHeading(content string) string {
	var first string
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || line == "---" {
			continue
		}
		if strings.HasPrefix(line, "#") {
			return memory.CleanDescription(strings.TrimSpace(strings.TrimLeft(line, "#")))
		}
		if first == "" {
			first = line
		}
	}
	return memory.CleanDescription(strings.Trim(first, "*_`> "))
}

// errStaleNote answers a change to a note that moved on since it was read.
var errStaleNote = errors.New("the note changed since; look at it again")
