package memory

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestAgentMemoryBudget(t *testing.T) {
	t.Run("bytes and protected notes", func(t *testing.T) {
		root := t.TempDir()
		for i, n := range []struct {
			name, origin string
			size         int
		}{
			{"manual.md", OriginManual, 8000}, {"pref-style.md", OriginSession, 1000},
			{"old.md", OriginDistill, 12000}, {"middle.md", OriginConsolidated, 12000}, {"new.md", OriginSession, 12000},
		} {
			if _, err := SaveNote(root, Note{Path: n.name, Type: NoteProject, Origin: n.origin, Content: strings.Repeat("x", n.size)}, false); err != nil {
				t.Fatal(err)
			}
			at := time.Now().Add(time.Duration(i-10) * time.Hour)
			if err := os.Chtimes(filepath.Join(root, n.name), at, at); err != nil {
				t.Fatal(err)
			}
		}
		// Hidden entries and nested files have no cost in this flat budget.
		if err := os.WriteFile(filepath.Join(root, ".scratch.md"), []byte(strings.Repeat("s", AgentBudgetBytes)), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(filepath.Join(root, "nested"), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "nested", "note.md"), []byte("nested"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(root, "manual.md"), filepath.Join(root, "alias.md")); err != nil {
			t.Fatal(err)
		}
		before, count, err := Usage(root)
		if err != nil || count != 5 || before <= AgentBudgetBytes {
			t.Fatalf("usage = %d, %d, %v", before, count, err)
		}
		result, err := Trim(root)
		if err != nil || result.Reason != "" || !reflect.DeepEqual(result.Removed, []string{"old.md"}) || result.Bytes > AgentBudgetBytes {
			t.Fatalf("trim = %+v, %v", result, err)
		}
		for _, name := range []string{"manual.md", "pref-style.md", "middle.md", "new.md"} {
			if _, err := ReadNote(root, name); err != nil {
				t.Fatalf("protected/newer note %s: %v", name, err)
			}
		}
		versions, err := ListVersions(root, "old.md")
		if err != nil || len(versions) != 1 || versions[0].Content != strings.Repeat("x", 12000)+"\n" {
			t.Fatalf("trim history = %+v, %v", versions, err)
		}
		if _, err := ReadVersion(root, "old.md", versions[0].ID); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("note count", func(t *testing.T) {
		root := t.TempDir()
		for i := 0; i < AgentMaxNotes+5; i++ {
			name := fmt.Sprintf("note-%02d.md", i)
			origin := OriginSession
			if i == 0 {
				name, origin = "manual.md", OriginManual
			}
			if i == 1 {
				name = "pref-style.md"
			}
			if _, err := SaveNote(root, Note{Path: name, Type: NoteProject, Origin: origin, Content: "short"}, false); err != nil {
				t.Fatal(err)
			}
			at := time.Now().Add(time.Duration(i-100) * time.Hour)
			if err := os.Chtimes(filepath.Join(root, name), at, at); err != nil {
				t.Fatal(err)
			}
		}
		result, err := Trim(root)
		if err != nil || result.Notes != AgentMaxNotes || !reflect.DeepEqual(result.Removed, []string{"note-02.md", "note-03.md", "note-04.md", "note-05.md", "note-06.md"}) {
			t.Fatalf("count trim = %+v, %v", result, err)
		}
	})
	t.Run("protected overage", func(t *testing.T) {
		root := t.TempDir()
		if _, err := SaveNote(root, Note{Path: "manual.md", Type: NoteProject, Content: strings.Repeat("x", AgentBudgetBytes)}, false); err != nil {
			t.Fatal(err)
		}
		result, err := Trim(root)
		if err != nil || result.Reason == "" || len(result.Removed) != 0 {
			t.Fatalf("protected trim = %+v, %v", result, err)
		}
	})
	t.Run("budgeted replacement is atomic", func(t *testing.T) {
		root := t.TempDir()
		_, err := SaveNote(root, Note{Path: "note.md", Type: NoteProject, Content: "original"}, false)
		if err != nil {
			t.Fatal(err)
		}
		unlock := LockNoteRoot(root)
		_, err = SaveNoteWithinBudget(root, Note{Path: "note.md", Type: NoteProject, Content: strings.Repeat("x", AgentBudgetBytes)}, false)
		unlock()
		if err != ErrAgentBudgetExceeded {
			t.Fatalf("oversized save: %v", err)
		}
		if n, _ := ReadNote(root, "note.md"); n.Content != "original\n" {
			t.Fatalf("rejected save changed note: %+v", n)
		}
		if versions, _ := ListVersions(root, "note.md"); len(versions) != 0 {
			t.Fatal("rejected save changed history")
		}
	})
}

func TestMemoryHistoryCap(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, HistoryDir), 0700); err != nil {
		t.Fatal(err)
	}
	var names []string
	for i := 0; i < 4; i++ {
		name := fmt.Sprintf("note-%d.%013d.md", i, time.Now().Add(time.Duration(i-5)*time.Hour).UnixMilli())
		names = append(names, name)
		if err := os.WriteFile(filepath.Join(root, HistoryDir, name), []byte(strings.Repeat("x", 50<<10)), 0600); err != nil {
			t.Fatal(err)
		}
	}
	handle, err := OpenDir(root)
	if err != nil {
		t.Fatal(err)
	}
	defer handle.Close()
	pruneVersions(handle, "note-3", time.Now())
	if _, err := os.Lstat(filepath.Join(root, HistoryDir, names[0])); !os.IsNotExist(err) {
		t.Fatalf("oldest version survived: %v", err)
	}
	var total int64
	for _, name := range names[1:] {
		st, err := os.Lstat(filepath.Join(root, HistoryDir, name))
		if err != nil {
			t.Fatal(err)
		}
		total += st.Size()
	}
	if total > HistoryBudgetBytes {
		t.Fatalf("history bytes = %d", total)
	}
}
