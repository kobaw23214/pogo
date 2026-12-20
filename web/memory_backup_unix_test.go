//go:build unix

package web

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestMemorySweepCrossDeviceBackup(t *testing.T) {
	m, _ := agentMemoryTestManager(t, nil)
	exdev := func(string, string) error { return &os.LinkError{Op: "rename", Err: syscall.EXDEV} }
	for _, fail := range []bool{false, true} {
		name := "complete"
		if fail {
			name = "failure"
		}
		t.Run(name, func(t *testing.T) {
			src := filepath.Join(m.cfg.Cwd, name)
			if err := os.MkdirAll(filepath.Join(src, ".history"), 0700); err != nil {
				t.Fatal(err)
			}
			for _, p := range []string{"note.md", ".history/old.md"} {
				if err := os.WriteFile(filepath.Join(src, p), []byte(p), 0600); err != nil {
					t.Fatal(err)
				}
			}
			target := realTempDir(t)
			if err := os.WriteFile(filepath.Join(target, "keep.md"), []byte("keep"), 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, filepath.Join(src, "link")); err != nil {
				t.Fatal(err)
			}
			if fail {
				if err := syscall.Mkfifo(filepath.Join(src, "unsupported"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			dst := filepath.Join(m.cfg.SessionDir, "memory-backup", name, "memory")
			err := m.moveMemoryBackupWithRename(src, dst, m.cfg.Cwd, exdev)
			if fail {
				if err == nil {
					t.Fatal("unsupported entry did not fail copy")
				}
				if _, err := os.ReadFile(filepath.Join(src, "note.md")); err != nil {
					t.Fatalf("failed copy removed source: %v", err)
				}
				if _, err := os.Lstat(dst); !os.IsNotExist(err) {
					t.Fatalf("partial copy published: %v", err)
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				if _, err := os.Lstat(src); !os.IsNotExist(err) {
					t.Fatalf("source remains: %v", err)
				}
				for _, p := range []string{"note.md", ".history/old.md"} {
					if data, err := os.ReadFile(filepath.Join(dst, p)); err != nil || string(data) != p {
						t.Fatalf("copy %s: %q %v", p, data, err)
					}
				}
				if _, err := os.Lstat(filepath.Join(dst, "link")); !os.IsNotExist(err) {
					t.Fatal("copy followed or copied a link")
				}
			}
			if data, err := os.ReadFile(filepath.Join(target, "keep.md")); err != nil || string(data) != "keep" {
				t.Fatal("symlink target changed")
			}
			entries, err := os.ReadDir(filepath.Dir(dst))
			if err != nil {
				t.Fatal(err)
			}
			for _, e := range entries {
				if e.Name() != "memory" {
					t.Fatalf("temporary copy left behind: %s", e.Name())
				}
			}
		})
	}
}
