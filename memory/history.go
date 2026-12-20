package memory

import (
	"errors"
	"fmt"
	"os"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Note history. Every write that replaces or removes a note keeps the version
// it replaced under <root>/.history/<stem>.<unix ms>.md for HistoryKeep, at
// most historyPerNote versions a note, so a summary a consolidation rewrote,
// a note a session overwrote or one deleted by mistake can be brought back.
// The listing skips dot directories, so history costs the prompt nothing.

// HistoryDir is the directory inside a memory root that keeps old versions.
const HistoryDir = ".history"

// HistoryKeep is how long an old version is kept.
const HistoryKeep = 30 * 24 * time.Hour

const historyPerNote = 20

// versionNameTries is how many names in a row snapshotNote tries when another
// writer keeps taking the one it chose.
const versionNameTries = 16

var versionName = regexp.MustCompile(`^(` + noteStem + `)\.(\d{13})\.md$`)

// NoteVersion is one kept version of a note.
type NoteVersion struct {
	ID          string    `json:"id"`
	SavedAt     time.Time `json:"saved_at"`
	Type        NoteType  `json:"type"`
	Description string    `json:"description,omitempty"`
	Content     string    `json:"content"`
	Origin      string    `json:"origin"`
	SizeBytes   int64     `json:"size_bytes"`
}

// snapshotNote keeps the current file of a note before it is replaced or
// removed. Best effort: a version that cannot be kept must not block the write.
func snapshotNote(handle *os.Root, notePath string) bool {
	data, err := handle.ReadFile(notePath)
	if err != nil {
		return false
	}
	if err := handle.MkdirAll(HistoryDir, 0o700); err != nil {
		return false
	}
	if !realHistoryDir(handle) {
		return false
	}
	stem := strings.TrimSuffix(notePath, ".md")
	// A version is named by the millisecond it was kept at, and the name is
	// also its place in the order. Saves of one note that land in the same
	// millisecond — a consolidation rewriting a note it has just written, a
	// burst of edits on a fast disk — therefore must not share a name, and
	// must not be dropped for want of one: the name moves past the newest
	// version kept so far when the clock has not. A few milliseconds ahead of
	// the clock is the price, and the order of the versions stays the order
	// they were kept in. (It used to try the next four milliseconds and then
	// give up without a word, which on Linux lost most of a burst.)
	at := time.Now().UnixMilli()
	if kept := versionFiles(handle, stem); len(kept) > 0 && kept[0].at >= at {
		at = kept[0].at + 1
	}
	// The tries that remain are for another writer taking the same name in
	// between, not for a burst.
	for try := 0; try < versionNameTries; try++ {
		name := fmt.Sprintf("%s.%013d.md", stem, at+int64(try))
		f, err := handle.OpenFile(path.Join(HistoryDir, name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			if errors.Is(err, os.ErrExist) {
				continue
			}
			return false
		}
		_, werr := f.Write(data)
		if err := f.Close(); werr == nil {
			werr = err
		}
		if werr != nil {
			_ = handle.Remove(path.Join(HistoryDir, name))
			return false
		}
		pruneVersions(handle, stem, time.Now())
		_, err = handle.Lstat(path.Join(HistoryDir, name))
		return err == nil
	}
	return false
}

type versionFile struct {
	name string
	at   int64
}

func versionFiles(handle *os.Root, stem string) []versionFile {
	if !realHistoryDir(handle) {
		return nil
	}
	dir, err := handle.Open(HistoryDir)
	if err != nil {
		return nil
	}
	defer dir.Close()
	entries, err := dir.ReadDir(-1)
	if err != nil {
		return nil
	}
	var out []versionFile
	for _, e := range entries {
		m := versionName.FindStringSubmatch(e.Name())
		if m == nil || m[1] != stem || !e.Type().IsRegular() {
			continue
		}
		at, _ := strconv.ParseInt(m[2], 10, 64)
		out = append(out, versionFile{name: e.Name(), at: at})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].at > out[j].at })
	return out
}

func pruneVersions(handle *os.Root, stem string, now time.Time) {
	if !realHistoryDir(handle) {
		return
	}
	cutoff := now.Add(-HistoryKeep).UnixMilli()
	for i, v := range versionFiles(handle, stem) {
		if i >= historyPerNote || v.at < cutoff {
			_ = handle.Remove(path.Join(HistoryDir, v.name))
		}
	}
	// The per-note/age limits alone let many different notes fill history.
	// Bound all regular files in this directory, oldest saved version first.
	dir, err := handle.Open(HistoryDir)
	if err != nil {
		return
	}
	defer dir.Close()
	entries, err := dir.ReadDir(-1)
	if err != nil {
		return
	}
	type kept struct {
		name string
		at   int64
		size int64
	}
	var files []kept
	var bytes int64
	for _, e := range entries {
		info, err := e.Info()
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		at := info.ModTime().UnixMilli()
		if m := versionName.FindStringSubmatch(e.Name()); m != nil {
			at, _ = strconv.ParseInt(m[2], 10, 64)
		}
		files = append(files, kept{e.Name(), at, info.Size()})
		bytes += info.Size()
	}
	sort.Slice(files, func(i, j int) bool {
		if files[i].at != files[j].at {
			return files[i].at < files[j].at
		}
		return files[i].name < files[j].name
	})
	for _, f := range files {
		if bytes <= HistoryBudgetBytes {
			break
		}
		if handle.Remove(path.Join(HistoryDir, f.name)) == nil {
			bytes -= f.size
		}
	}
}

func realHistoryDir(handle *os.Root) bool {
	info, err := handle.Lstat(HistoryDir)
	return err == nil && info.IsDir()
}

// ListVersions returns the kept versions of a note, newest first.
func ListVersions(root, notePath string) ([]NoteVersion, error) {
	if !ValidNoteName(notePath) {
		return nil, ErrInvalidNote
	}
	handle, err := OpenDir(root)
	if err != nil {
		return []NoteVersion{}, nil
	}
	defer handle.Close()
	out := []NoteVersion{}
	for _, v := range versionFiles(handle, strings.TrimSuffix(notePath, ".md")) {
		if note, size, err := readVersion(handle, v.name); err == nil {
			out = append(out, NoteVersion{ID: v.name, SavedAt: time.UnixMilli(v.at).UTC(), Type: note.Type, Description: note.Description,
				Content: note.Content, Origin: note.Origin, SizeBytes: size})
		}
	}
	return out, nil
}

// ReadVersion reads one kept version of a note.
func ReadVersion(root, notePath, id string) (Note, error) {
	m := versionName.FindStringSubmatch(id)
	if !ValidNoteName(notePath) || m == nil || m[1] != strings.TrimSuffix(notePath, ".md") {
		return Note{}, ErrInvalidNote
	}
	handle, err := OpenDir(root)
	if err != nil {
		return Note{}, ErrNoteNotFound
	}
	defer handle.Close()
	note, _, err := readVersion(handle, id)
	if err != nil {
		return Note{}, err
	}
	note.Path = notePath
	return note, nil
}

func readVersion(handle *os.Root, name string) (Note, int64, error) {
	p := path.Join(HistoryDir, name)
	info, err := handle.Lstat(p)
	if err != nil || !info.Mode().IsRegular() {
		return Note{}, 0, ErrNoteNotFound
	}
	if info.Size() > MaxManagedNoteBytes*2 {
		return Note{}, 0, ErrNoteTooLarge
	}
	data, err := handle.ReadFile(p)
	if err != nil {
		return Note{}, 0, ErrNoteNotFound
	}
	note, err := parseNote(strings.SplitN(name, ".", 2)[0]+".md", string(data))
	if err != nil {
		return Note{}, 0, err
	}
	return note, info.Size(), nil
}
