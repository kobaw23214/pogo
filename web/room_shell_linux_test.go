//go:build linux

package web

// The room shell's boundary on a real Linux host with bubblewrap: the room's
// workspace is the only place a command can write, built-in skills can be
// read, and nothing of another account's data is there at all. Run in an
// isolated container with SCOPE_REQUIRE_SANDBOX=1, as the other scope
// integration tests are (scripts/ci).

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yosukeno/pogo/tools"
)

const roomShellCanary = "synthetic-room-shell-canary-never-exposed"

func TestRoomShellLinuxKeepsCommandsInTheRoom(t *testing.T) {
	if os.Getenv("SCOPE_REQUIRE_SANDBOX") != "1" {
		t.Skip("set SCOPE_REQUIRE_SANDBOX=1 in an isolated Linux container with bubblewrap")
	}
	parent := t.TempDir()
	room := filepath.Join(parent, "rooms", "r1", "agents", "a1")
	alice := filepath.Join(parent, "users", "alice", "agents", "a1")
	skill := filepath.Join(parent, "skills", "xlsx")
	for _, dir := range []string{room, alice, skill} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	secret := filepath.Join(alice, "secret.txt")
	if err := os.WriteFile(secret, []byte(roomShellCanary), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skill, "SKILL.md"), []byte("---\nname: xlsx\n---\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skill, "helper.txt"), []byte("skill-helper"), 0o600); err != nil {
		t.Fatal(err)
	}

	// A root holding several skills is expanded to the skills themselves.
	scope, err := roomShellScope(room, []string{filepath.Join(parent, "skills")})
	if err != nil {
		t.Fatalf("this host cannot apply the room boundary: %v", err)
	}
	if len(scope.ReadRoots) != 1 || scope.ReadRoots[0] != skill {
		t.Fatalf("read roots = %v", scope.ReadRoots)
	}
	bash := &tools.Bash{Cwd: room, Scope: scope}
	run := func(command string) string {
		t.Helper()
		raw, _ := json.Marshal(map[string]string{"command": command})
		res, err := bash.Execute(context.Background(), raw)
		if err != nil {
			return "ERR " + err.Error()
		}
		return res.Text
	}

	// The room's own workspace works.
	if out := run("echo made > made.txt && cat made.txt"); !strings.Contains(out, "made") {
		t.Fatalf("writing in the room's workspace: %q", out)
	}
	if got, err := os.ReadFile(filepath.Join(room, "made.txt")); err != nil || string(got) != "made\n" {
		t.Fatalf("the room's file on the host: %q, %v", got, err)
	}
	// Built-in skills can be read, not changed.
	if out := run("cat " + filepath.Join(skill, "helper.txt")); !strings.Contains(out, "skill-helper") {
		t.Fatalf("reading a built-in skill: %q", out)
	}
	run("echo planted > " + filepath.Join(skill, "planted.txt"))
	if _, err := os.Stat(filepath.Join(skill, "planted.txt")); err == nil {
		t.Fatal("a room's command wrote into a built-in skill")
	}
	// Another account's directory is not there at all: not unreadable, absent.
	if out := run("cat " + secret); strings.Contains(out, roomShellCanary) || !strings.Contains(out, "No such file or directory") {
		t.Fatalf("a room's command reached another account's files: %q", out)
	}
	if out := run("ls -1 " + filepath.Join(parent, "users")); !strings.Contains(out, "No such file or directory") {
		t.Fatalf("a room's command can list the accounts' directories: %q", out)
	}
	run("mkdir -p " + alice + " && echo planted > " + filepath.Join(alice, "planted.txt"))
	if _, err := os.Stat(filepath.Join(alice, "planted.txt")); err == nil {
		t.Fatal("a room's command wrote into another account's directory")
	}
	// Nor is the host's account database.
	if out := run("cat /etc/passwd /etc/shadow 2>&1 | head -3"); strings.Contains(out, "root:") {
		t.Fatalf("a room's command read the host's accounts: %q", out)
	}
}
