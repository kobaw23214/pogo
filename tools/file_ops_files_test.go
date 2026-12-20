//go:build unix

package tools

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The host's own reads and writes (Files, for uploads, the file panel, a
// room's recall, a checkpoint's restore): every operation with a directory on
// its way swapped for a link, at the moment between the host's check and the
// operation. The link leads out of the account, or elsewhere in it beside the
// directory the host was working in. By path each gets there (the control);
// beneath a handle none does.
func TestFilesDoNotFollowASwappedDirectory(t *testing.T) {
	ops := []struct {
		name string
		do   func(f *Files, dir string) error
	}{
		{"read", func(f *Files, dir string) error { _, err := f.ReadFile(filepath.Join(dir, "a.txt")); return err }},
		{"open", func(f *Files, dir string) error {
			file, err := f.Open(filepath.Join(dir, "a.txt"))
			if err == nil {
				file.Close()
			}
			return err
		}},
		{"stat", func(f *Files, dir string) error { _, err := f.Stat(filepath.Join(dir, "a.txt")); return err }},
		{"lstat", func(f *Files, dir string) error { _, err := f.Lstat(filepath.Join(dir, "a.txt")); return err }},
		{"list", func(f *Files, dir string) error { _, err := f.ReadDir(dir); return err }},
		{"create", func(f *Files, dir string) error {
			file, err := f.OpenFile(filepath.Join(dir, "new.txt"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
			if err == nil {
				file.Close()
			}
			return err
		}},
		{"write", func(f *Files, dir string) error {
			return f.WriteFile(filepath.Join(dir, "a.txt"), []byte("changed\n"), 0o644)
		}},
		{"remove", func(f *Files, dir string) error { return f.Remove(filepath.Join(dir, "a.txt")) }},
		{"mkdir", func(f *Files, dir string) error { return f.Mkdir(filepath.Join(dir, "made"), 0o755) }},
		{"mkdir -p", func(f *Files, dir string) error { return f.MkdirAll(filepath.Join(dir, "made", "deeper"), 0o755) }},
		{"rename", func(f *Files, dir string) error {
			return f.Rename(filepath.Join(dir, "a.txt"), filepath.Join(dir, "renamed.txt"))
		}},
	}
	for _, op := range ops {
		for _, elsewhere := range []bool{false, true} {
			for _, handles := range []bool{false, true} {
				name := op.name + map[bool]string{false: ", to outside the account", true: ", to elsewhere in the account"}[elsewhere] +
					map[bool]string{false: ", by path", true: ", beneath a handle"}[handles]
				t.Run(name, func(t *testing.T) {
					t.Setenv(EnvFileHandles, map[bool]string{false: "0", true: "1"}[handles])
					base, err := filepath.EvalSymlinks(t.TempDir())
					if err != nil {
						t.Fatal(err)
					}
					acct := filepath.Join(base, "acct")
					dir := filepath.Join(acct, "proj", "uploads")
					// there is where the link leads: out of the account, or beside
					// the directory the host works in, in the same account.
					there, target := filepath.Join(base, "outside"), filepath.Join(base, "outside")
					if elsewhere {
						there, target = filepath.Join(acct, "elsewhere"), filepath.Join("..", "elsewhere")
					}
					for _, d := range []string{dir, there} {
						if err := os.MkdirAll(d, 0o755); err != nil {
							t.Fatal(err)
						}
						if err := os.WriteFile(filepath.Join(d, "a.txt"), []byte("the file\n"), 0o644); err != nil {
							t.Fatal(err)
						}
					}
					files := FilesIn(filepath.Join(acct, "proj"), acct, true)
					defer files.Close()
					done := false
					restore := SetFileOpProbeForTest(func(string, string) {
						if done {
							return
						}
						done = true
						if err := os.Rename(dir, dir+".moved"); err != nil {
							t.Errorf("the swap: %v", err)
						}
						if err := os.Symlink(target, dir); err != nil {
							t.Errorf("the swap: %v", err)
						}
					})
					err = op.do(files, dir)
					restore()
					if !done {
						t.Fatal("the operation did not reach the moment of the swap")
					}
					entries, _ := os.ReadDir(there)
					var names []string
					for _, e := range entries {
						names = append(names, e.Name())
					}
					content, _ := os.ReadFile(filepath.Join(there, "a.txt"))
					untouched := strings.Join(names, ",") == "a.txt" && string(content) == "the file\n"
					if !handles {
						// Reading leaves nothing behind; that the control got there is
						// what err == nil says.
						if err != nil {
							t.Errorf("the control failed (%v): this case no longer shows what the handle is for", err)
						}
						return
					}
					if err == nil {
						t.Errorf("beneath a handle the operation succeeded through the swapped directory")
					}
					if !untouched {
						t.Errorf("beneath a handle the directory the link leads to changed: %v %q", names, content)
					}
				})
			}
		}
	}
}
