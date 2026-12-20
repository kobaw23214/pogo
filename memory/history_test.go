package memory

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDescriptionRoundTripsAndSurvivesASaveWithoutOne(t *testing.T) {
	root := t.TempDir()
	if _, err := SaveNote(root, Note{Path: "deploy.md", Type: NoteProject, Description: "  部署到 /srv/app，\n端口 9090  ", Content: "# 部署\n\n目录 /srv/app"}, true); err != nil {
		t.Fatal(err)
	}
	read, err := ReadNote(root, "deploy.md")
	if err != nil || read.Description != "部署到 /srv/app， 端口 9090" {
		t.Fatalf("description = %q (%v)", read.Description, err)
	}
	if _, err := SaveNote(root, Note{Path: "deploy.md", Type: NoteProject, Content: "# 部署\n\n目录 /srv/app，端口 9090"}, true); err != nil {
		t.Fatal(err)
	}
	if read, _ := ReadNote(root, "deploy.md"); read.Description != "部署到 /srv/app， 端口 9090" {
		t.Fatalf("a save without a summary dropped it: %q", read.Description)
	}
	if long := CleanDescription(strings.Repeat("长", 300)); len([]rune(long)) != maxDescription+1 || !strings.HasSuffix(long, "…") {
		t.Fatalf("long summary = %d runes", len([]rune(long)))
	}
}

func TestReplacedAndDeletedNotesKeepTheirVersions(t *testing.T) {
	root := t.TempDir()
	save := func(content string) {
		t.Helper()
		if _, err := SaveNote(root, Note{Path: "port.md", Type: NoteProject, Content: content, Origin: "manual"}, true); err != nil {
			t.Fatal(err)
		}
		time.Sleep(3 * time.Millisecond)
	}
	save("端口 8080")
	save("端口 8080") // nothing a reader sees changed: no version
	save("端口 9090")
	if err := DeleteNote(root, "port.md"); err != nil {
		t.Fatal(err)
	}
	versions, err := ListVersions(root, "port.md")
	if err != nil || len(versions) != 2 {
		t.Fatalf("versions = %+v (%v)", versions, err)
	}
	if versions[0].Content != "端口 9090\n" || versions[1].Content != "端口 8080\n" || versions[0].Origin != "manual" {
		t.Fatalf("newest first, with content: %+v", versions)
	}
	note, err := ReadVersion(root, "port.md", versions[1].ID)
	if err != nil || note.Content != "端口 8080\n" || note.Path != "port.md" {
		t.Fatalf("read version: %+v %v", note, err)
	}
	for _, bad := range []string{"../port.md", "other.1700000000000.md", "port.123.md", versions[1].ID + "x"} {
		if _, err := ReadVersion(root, "port.md", bad); err == nil {
			t.Errorf("read %q", bad)
		}
	}
	// History costs the prompt nothing.
	t.Setenv(DirEnv, root)
	s, _ := Load(Options{User: true})
	if got := s.PromptSection(); strings.Contains(got, HistoryDir) {
		t.Fatalf("the listing shows history:\n%s", got)
	}
}

func TestOldVersionsArePruned(t *testing.T) {
	root := t.TempDir()
	hist := filepath.Join(root, HistoryDir)
	if err := os.MkdirAll(hist, 0o700); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-HistoryKeep - time.Hour).UnixMilli()
	if err := os.WriteFile(filepath.Join(hist, fmt.Sprintf("a.%013d.md", old)), []byte("---\ntype: project\n---\n\nold\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < historyPerNote+3; i++ {
		if _, err := SaveNote(root, Note{Path: "a.md", Type: NoteProject, Content: fmt.Sprintf("v%d", i)}, true); err != nil {
			t.Fatal(err)
		}
	}
	versions, _ := ListVersions(root, "a.md")
	if len(versions) != historyPerNote {
		t.Fatalf("%d versions kept, want %d", len(versions), historyPerNote)
	}
	for _, v := range versions {
		if v.Content == "old\n" {
			t.Fatal("a version older than the keep window survived")
		}
	}
	if _, err := ListVersions(root, "../x.md"); !errors.Is(err, ErrInvalidNote) {
		t.Fatalf("an unsafe path: %v", err)
	}
}

func TestListingCarriesOnlyTheSummariesItIsGiven(t *testing.T) {
	dir := t.TempDir()
	userAt(t, dir)
	write(t, filepath.Join(dir, "deploy.md"), "---\ntype: project\ndescription: 一条未经审阅的说明\n---\n\nTHE-BODY", time.Time{})
	write(t, filepath.Join(dir, "style.md"), "# 风格\nTHE-OTHER-BODY", time.Time{})

	s, _ := Load(Options{User: true})
	plain := s.PromptSection()
	if strings.Contains(plain, "about=") || strings.Contains(plain, "未经审阅") || strings.Contains(plain, "THE-BODY") {
		t.Fatalf("without a describer the listing carries text from the files:\n%s", plain)
	}
	described := s.WithDescriptions(func(root, rel string) string {
		if rel == "style.md" {
			return "写作风格：\"短句\" <b>\n第二行"
		}
		return ""
	}).PromptSection()
	if !strings.Contains(described, `<note path="style.md" about="写作风格：&quot;短句&quot; &lt;b&gt; 第二行"`) || strings.Contains(described, "未经审阅") {
		t.Fatalf("described listing:\n%s", described)
	}
	if !strings.Contains(described, "one-line summary kept with the note") || strings.Contains(plain, "one-line summary") {
		t.Fatal("the guidance about summaries should appear only with them")
	}
	combined := (&Store{}).Combine(s).WithDescriptions(func(string, string) string { return "x" })
	if !strings.Contains(combined.PromptSection(), `about="x"`) {
		t.Fatal("a combined store lost its describer")
	}
}

// Sessions name and write their notes themselves: 生产服务端口.md,
// production_service.md, no frontmatter. The managed layer has to see them.
func TestNotesASessionWroteAreManagedNotes(t *testing.T) {
	root := t.TempDir()
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("生产服务端口.md", "# 生产服务端口\n\n- 端口 9090\n")
	write("production_service.md", "# Production\n\nport 9090\n")
	write("README.md", "# Index\n")
	write("has space.md", "x\n")
	write("dotted.name.md", "x\n")
	write("-leading.md", "x\n")
	if err := os.MkdirAll(filepath.Join(root, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	write("sub/nested.md", "x\n")

	notes, err := ListNotes(root)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]Note{}
	for _, n := range notes {
		seen[n.Path] = n
	}
	for _, want := range []string{"生产服务端口.md", "production_service.md", "README.md"} {
		n, ok := seen[want]
		if !ok {
			t.Fatalf("%s is not listed: %v", want, seen)
		}
		if n.Origin != OriginSession {
			t.Fatalf("%s origin = %q, want a session's", want, n.Origin)
		}
		if n.Modified.IsZero() || time.Since(n.Modified) > time.Minute || n.Created.IsZero() {
			t.Fatalf("%s has no dates: %v %v", want, n.Modified, n.Created)
		}
	}
	if len(seen) != 3 {
		t.Fatalf("listed %d notes, want only the three plain names: %v", len(seen), seen)
	}
	for _, bad := range []string{"has space.md", "dotted.name.md", "-leading.md", "sub/nested.md", "../x.md", ".hidden.md", "a/b.md", `a\b.md`, "x.txt", ".md", strings.Repeat("长", 65) + ".md"} {
		if ValidNoteName(bad) {
			t.Fatalf("%q is accepted as a note name", bad)
		}
	}
	if !ValidNoteName(strings.Repeat("长", 64) + ".md") {
		t.Fatal("a 64-character name is refused")
	}

	// A person's save makes it theirs; the version a session wrote is kept.
	saved, err := SaveNote(root, Note{Path: "生产服务端口.md", Type: NoteProject, Content: "# 生产服务端口\n\n- 端口 9091\n", Origin: OriginManual}, true)
	if err != nil || saved.Origin != OriginManual {
		t.Fatalf("save = %+v (%v)", saved, err)
	}
	versions, err := ListVersions(root, "生产服务端口.md")
	if err != nil || len(versions) != 1 || versions[0].Origin != OriginSession || !strings.Contains(versions[0].Content, "9090") {
		t.Fatalf("versions = %+v (%v)", versions, err)
	}
	old, err := ReadVersion(root, "生产服务端口.md", versions[0].ID)
	if err != nil || old.Path != "生产服务端口.md" || !strings.Contains(old.Content, "9090") {
		t.Fatalf("version = %+v (%v)", old, err)
	}
	if _, err := ReadVersion(root, "production_service.md", versions[0].ID); !errors.Is(err, ErrInvalidNote) {
		t.Fatalf("another note's version was read: %v", err)
	}
	// A managed note names its origin; one that names none is not one of ours.
	write("typed.md", "---\ntype: feedback\n---\n\nbody\n")
	if n, err := ReadNote(root, "typed.md"); err != nil || n.Origin != OriginSession || n.Type != NoteFeedback {
		t.Fatalf("typed = %+v (%v)", n, err)
	}
}

func TestASummaryWithCredentialsIsRefused(t *testing.T) {
	root := t.TempDir()
	_, err := SaveNote(root, Note{Path: "deploy.md", Type: NoteProject, Description: "部署令牌 api_key=sk-abcdefghijklmnopqrstuvwx", Content: "# 部署\n\n见运维手册"}, true)
	if !errors.Is(err, ErrSensitiveNote) {
		t.Fatalf("err = %v, want the credential refusal", err)
	}
	if _, err := os.Stat(filepath.Join(root, "deploy.md")); !os.IsNotExist(err) {
		t.Fatalf("the note was written anyway: %v", err)
	}
}

// Saves of one note in the same millisecond each keep the version they
// replaced: none shares a name with another and none is dropped, and the
// versions read back in the order they were kept. On a fast file system a
// burst used to lose most of them.
func TestVersionsKeptInABurstAreAllKept(t *testing.T) {
	root := t.TempDir()
	const saves = 12 // under historyPerNote, so pruning takes none of them
	for i := 0; i < saves; i++ {
		if _, err := SaveNote(root, Note{Path: "a.md", Type: NoteProject, Content: fmt.Sprintf("v%d", i)}, true); err != nil {
			t.Fatal(err)
		}
	}
	versions, err := ListVersions(root, "a.md")
	if err != nil {
		t.Fatal(err)
	}
	// The first save replaced nothing; each later one kept its predecessor.
	if len(versions) != saves-1 {
		t.Fatalf("%d versions kept after %d saves, want %d", len(versions), saves, saves-1)
	}
	for i, v := range versions {
		if want := fmt.Sprintf("v%d\n", saves-2-i); v.Content != want {
			t.Fatalf("version %d (newest first) holds %q, want %q: the order is not the order they were kept in", i, v.Content, want)
		}
		if i > 0 && !v.SavedAt.Before(versions[i-1].SavedAt) {
			t.Fatalf("versions %d and %d share a time or are out of order: %v, %v", i-1, i, versions[i-1].SavedAt, v.SavedAt)
		}
	}
	// A name a little ahead of the clock is still inside the keep window.
	if ahead := time.Until(versions[0].SavedAt); ahead > time.Second {
		t.Errorf("the newest version is named %v ahead of the clock", ahead)
	}
}
