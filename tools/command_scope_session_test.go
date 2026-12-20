package tools

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func sessionScopeDirs(t *testing.T) (account, ws, home, tmp string) {
	t.Helper()
	base := commandScopeCanonical(t, t.TempDir())
	account = filepath.Join(base, "users", "alice")
	ws = filepath.Join(account, "agents", "a1")
	home = filepath.Join(base, "sessions", "sandbox", "alice", "home")
	tmp = filepath.Join(base, "tmp", "pogo-scope", "alice")
	for _, d := range []string{ws, filepath.Join(account, "agents", "a2"), home, tmp} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return
}

// An ordinary conversation's scope: a private home and /tmp outside the
// workspace, bound writable, with HOME and the XDG directories in the home.
func TestCommandScopePrivateHomeAndTmp(t *testing.T) {
	_, ws, home, tmp := sessionScopeDirs(t)
	spec, err := normalizedCommandScope(&CommandScope{Cwd: ws, Home: home, Tmp: tmp}, "")
	if err != nil {
		t.Fatal(err)
	}
	args := strings.Join(scopedBwrapArgs(spec, nil, []string{"true"}), "\x00")
	for _, want := range []string{
		"--bind\x00" + tmp + "\x00/tmp\x00",
		"--bind\x00" + home + "\x00" + home + "\x00",
		"--setenv\x00HOME\x00" + home + "\x00",
		"--setenv\x00XDG_CACHE_HOME\x00" + filepath.Join(home, ".cache") + "\x00",
	} {
		if !strings.Contains(args, want) {
			t.Errorf("missing %q", strings.ReplaceAll(want, "\x00", " "))
		}
	}
	if strings.Contains(args, "--tmpfs\x00/tmp\x00") {
		t.Error("/tmp is still a fresh tmpfs")
	}
	// Without them, a room's arrangement is unchanged: HOME is the workspace
	// and /tmp is fresh.
	spec, _ = normalizedCommandScope(&CommandScope{Cwd: ws}, "")
	args = strings.Join(scopedBwrapArgs(spec, nil, []string{"true"}), "\x00")
	if !strings.Contains(args, "--tmpfs\x00/tmp\x00") || !strings.Contains(args, "--setenv\x00HOME\x00"+ws+"\x00") {
		t.Errorf("room scope changed: %q", strings.ReplaceAll(args, "\x00", " "))
	}
}

// A private directory must be its own: not the workspace, not inside or
// around it, not holding the host home.
func TestCommandScopeRefusesMisplacedPrivateDirs(t *testing.T) {
	account, ws, home, _ := sessionScopeDirs(t)
	inside := filepath.Join(ws, ".home")
	if err := os.MkdirAll(inside, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, scope := range map[string]*CommandScope{
		"home inside the workspace": {Cwd: ws, Home: inside},
		"home around the workspace": {Cwd: ws, Home: account},
		"home is the workspace":     {Cwd: ws, Home: ws},
		"tmp inside the workspace":  {Cwd: ws, Tmp: inside},
		"home missing":              {Cwd: ws, Home: filepath.Join(home, "missing")},
	} {
		if _, err := normalizedCommandScope(scope, ""); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	t.Setenv("HOME", filepath.Dir(home))
	if _, err := normalizedCommandScope(&CommandScope{Cwd: ws, Home: filepath.Dir(filepath.Dir(home))}, ""); err == nil {
		t.Error("a home holding the host home was accepted")
	}
}

// Full access widens the writable root to the account workspace while it
// lasts; commands still start in the conversation's directory.
func TestCommandScopeWidensForFullAccess(t *testing.T) {
	account, ws, _, _ := sessionScopeDirs(t)
	wide := false
	scope := &CommandScope{Cwd: ws, WideCwd: account, Wide: func() bool { return wide }}
	spec, err := normalizedCommandScope(scope, "")
	if err != nil || spec.cwd != ws || spec.workdir != ws {
		t.Fatalf("narrow: %+v %v", spec, err)
	}
	wide = true
	spec, err = normalizedCommandScope(scope, "")
	if err != nil || spec.cwd != account || spec.workdir != ws {
		t.Fatalf("wide: cwd=%s workdir=%s err=%v", spec.cwd, spec.workdir, err)
	}
	// Relative workdirs still start from the conversation's directory.
	if err := os.MkdirAll(filepath.Join(ws, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	if spec, err = normalizedCommandScope(scope, "sub"); err != nil || spec.workdir != filepath.Join(ws, "sub") {
		t.Fatalf("relative workdir: %s %v", spec.workdir, err)
	}
	// A sibling Agent's directory is reachable as a workdir only while wide.
	sibling := filepath.Join(account, "agents", "a2")
	if _, err := normalizedCommandScope(scope, sibling); err != nil {
		t.Errorf("wide: sibling workdir refused: %v", err)
	}
	wide = false
	if _, err := normalizedCommandScope(scope, sibling); err == nil {
		t.Error("narrow: sibling workdir accepted")
	}
	// A widened root that does not hold the workspace is ignored.
	other := filepath.Join(filepath.Dir(account), "bob")
	if err := os.MkdirAll(other, 0o700); err != nil {
		t.Fatal(err)
	}
	wide = true
	scope.WideCwd = other
	if spec, err := normalizedCommandScope(scope, ""); err != nil || spec.cwd != ws {
		t.Fatalf("unrelated wide root: cwd=%s err=%v", spec.cwd, err)
	}
}

// The scope travels to a subagent intact, except the widening; a value that
// does not decode refuses every command instead of dropping the boundary.
func TestCommandScopeEnvironmentRoundTrip(t *testing.T) {
	_, ws, home, tmp := sessionScopeDirs(t)
	scope := &CommandScope{Cwd: ws, ReadRoots: []string{"/skills/a"}, ReadOnlyRoots: []string{"/data"}, Network: true,
		Home: home, Tmp: tmp, SpillToHost: true, WideCwd: "/x", Wide: func() bool { return true }}
	t.Setenv(EnvCommandScope, CommandScopeEnv(scope))
	got := CommandScopeFromEnvironment()
	if got == nil || got.Cwd != ws || got.Home != home || got.Tmp != tmp || !got.Network || !got.SpillToHost ||
		!slices.Equal(got.ReadRoots, scope.ReadRoots) || !slices.Equal(got.ReadOnlyRoots, scope.ReadOnlyRoots) || got.Wide != nil || got.WideCwd != "" {
		t.Fatalf("round trip: %+v", got)
	}
	t.Setenv(EnvCommandScope, "{not json")
	if got := CommandScopeFromEnvironment(); got == nil {
		t.Fatal("a malformed scope dropped the boundary")
	} else if _, err := normalizedCommandScope(got, ""); err == nil {
		t.Fatal("a malformed scope allows commands")
	}
	t.Setenv(EnvCommandScope, "")
	if CommandScopeFromEnvironment() != nil {
		t.Fatal("no scope in the environment produced one")
	}
}

// An installed skill under .pogo/skills is readable; the rest of .pogo is not.
func TestCommandScopeReadRootsUnderPogo(t *testing.T) {
	_, ws, _, _ := sessionScopeDirs(t)
	base := filepath.Dir(filepath.Dir(filepath.Dir(filepath.Dir(ws))))
	skill := filepath.Join(base, "server", ".pogo", "skills", "notes")
	state := filepath.Join(base, "server", ".pogo", "memory", "notes")
	for _, d := range []string{skill, state} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "SKILL.md"), []byte("---\nname: x\n---\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := normalizedCommandScope(&CommandScope{Cwd: ws, ReadRoots: []string{skill}}, ""); err != nil {
		t.Errorf("an installed skill was refused: %v", err)
	}
	if _, err := normalizedCommandScope(&CommandScope{Cwd: ws, ReadRoots: []string{state}}, ""); err == nil {
		t.Error("agent state under .pogo was accepted as a skill directory")
	}
}
