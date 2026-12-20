package workspacepaths

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestSplitUploadKeepsExactHistoricalAndCurrentPaths(t *testing.T) {
	for _, root := range []string{UploadsDir, LegacyUploadsDir} {
		name := "folder/报告.docx"
		rel, ok := SplitUpload(root + "/" + name)
		if !ok || rel != name {
			t.Fatalf("attachment in %s = %q, %t", root, rel, ok)
		}
	}
	for _, name := range []string{"uploads", "/uploads/a", "uploads/../a", "public/uploads/a", ".pogo/uploads//a", "uploads/a\\b", "uploads/a\nb"} {
		if _, ok := SplitUpload(name); ok {
			t.Errorf("accepted noncanonical attachment %q", name)
		}
	}
}

func TestLegacyEvidenceInMixedProject(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) {
		t.Helper()
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	hash := strings.Repeat("a", 64)
	infoFile := "uploads/information/inf_" + strings.Repeat("b", 32) + "/report.pdf"
	write("uploads/.cache/"+hash+".json", `{"path":"uploads/copied.png","name":"copied.png"}`)
	write("uploads/.cache/sessions/first.json", `["uploads/old.txt","uploads/../../README.md",".pogo/uploads/new.png"]`)
	write("uploads/.cache/"+hash+".txt", "caption")
	write("uploads/.cache/notes.txt", "project-owned")
	write("uploads/information/user-folder/script.js", "project-owned")
	write(infoFile, "library")
	write("uploads/project.txt", "project-owned")
	write("public/uploads/.cache/config.json", "{}")
	write("public/uploads/photo.png", "project-owned")
	write("symlink-target", `["uploads/project.txt"]`)
	if err := os.Symlink(filepath.Join(dir, "symlink-target"), filepath.Join(dir, "uploads/.cache/sessions/link.json")); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	got, err := LegacyUploadPaths(root, "uploads")
	want := []string{"uploads/copied.png", "uploads/old.txt", "uploads/.cache/" + hash + ".json", "uploads/.cache/" + hash + ".txt", "uploads/.cache/sessions/first.json", infoFile}
	slices.Sort(want)
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("legacy evidence = %v, %v; want %v", got, err, want)
	}
	if got, err := LegacyUploadPaths(root, "public/uploads"); err != nil || len(got) != 0 {
		t.Fatalf("ordinary uploads classified as attachments: %v, %v", got, err)
	}
}
