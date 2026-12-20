package web

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const seededIdentity = "[user]\n\tname = Server\n\temail = server@example.com\n[credential]\n\thelper = store\n"

// The private home is writable by the account's commands. A link put under
// .gitconfig after the server looked and before it wrote must not make the
// server write through it: the file it points at stays as it was.
func TestSeedingTheGitIdentityDoesNotWriteThroughALink(t *testing.T) {
	home := t.TempDir()
	victim := filepath.Join(t.TempDir(), "victim")
	if err := os.WriteFile(victim, []byte("keep\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	saved := seedGitIdentitySource
	t.Cleanup(func() { seedGitIdentitySource = saved })
	seedGitIdentitySource = func() ([]byte, error) {
		// Where a command in the boundary gets in: after the look.
		if err := os.Symlink(victim, filepath.Join(home, ".gitconfig")); err != nil {
			t.Fatal(err)
		}
		return []byte(seededIdentity), nil
	}
	seedSandboxGitIdentity(home)
	if got, _ := os.ReadFile(victim); string(got) != "keep\n" {
		t.Fatalf("the server wrote through the link: %q", got)
	}
	if info, err := os.Lstat(filepath.Join(home, ".gitconfig")); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("the name the command took was replaced: %v %v", info, err)
	}

	// A home nobody touched is seeded as before: the identity and nothing else.
	seedGitIdentitySource = func() ([]byte, error) { return []byte(seededIdentity), nil }
	fresh := t.TempDir()
	seedSandboxGitIdentity(fresh)
	got, err := os.ReadFile(filepath.Join(fresh, ".gitconfig"))
	if err != nil || !strings.Contains(string(got), "name = Server") || !strings.Contains(string(got), "email = server@example.com") || strings.Contains(string(got), "credential") {
		t.Fatalf("a fresh home: %q, %v", got, err)
	}
	if info, _ := os.Stat(filepath.Join(fresh, ".gitconfig")); info == nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("the seeded file's mode: %v", info)
	}
	// And one that has a file is left alone.
	seedGitIdentitySource = func() ([]byte, error) { return []byte("[user]\n\tname = Other\n"), nil }
	seedSandboxGitIdentity(fresh)
	if again, _ := os.ReadFile(filepath.Join(fresh, ".gitconfig")); string(again) != string(got) {
		t.Fatalf("an existing file was rewritten: %q", again)
	}
}
