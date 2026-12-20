package tools

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const catTool = `{"tools":[{"name":"peek","description":"Print a file.",
  "inputSchema":{"type":"object","properties":{"path":{"type":"string"}},"required":["path"]},
  "x-pogo-exec":{"argv":["cat"],"map":{"path":"append"}}}]}`

// A session with a boundary gives it to its declared tools, at build time and
// when a skill-context update binds new ones.
func TestDeclaredToolsGetTheSessionScope(t *testing.T) {
	loaded, _, diags := LoadSynthTools([]SynthSource{writeManifest(t, "files", catTool)})
	if len(diags) != 0 || len(loaded) != 1 {
		t.Fatalf("load: %v %v", loaded, diags)
	}
	cwd := t.TempDir()
	scope := &CommandScope{Cwd: cwd, SpillToHost: true}
	r := New(Options{Cwd: cwd, Synth: loaded, Scope: scope})
	tool, ok := r.Get("peek")
	if !ok || tool.(*SynthTool).Scope != scope {
		t.Fatalf("the declared tool does not run in the session scope: %v", ok)
	}
	if loaded[0].(*SynthTool).Scope != nil {
		t.Fatal("the shared loader instance was changed")
	}
	next, apply, err := r.WithSkillContext(SkillContextUpdate{Previous: loaded, Tools: loaded, Cwd: cwd})
	if err != nil {
		t.Fatal(err)
	}
	apply()
	if tool, ok := next.Get("peek"); !ok || tool.(*SynthTool).Scope != scope {
		t.Fatal("a skill-context update dropped the scope")
	}
	// Without a scope, nothing changes.
	plain := New(Options{Cwd: cwd, Synth: loaded})
	if tool, _ := plain.Get("peek"); tool.(*SynthTool).Scope != nil {
		t.Fatal("a session without a boundary gave its declared tools one")
	}
}

// The deployment's own variables (POGO_SANDBOX_ENV) pass into the scope;
// others, and anything the scope sets itself, do not.
func TestScopedEnvironmentPassesTheDeploymentsVariables(t *testing.T) {
	t.Setenv(EnvSandboxEnvPass, "JAVA_HOME, CAPA_RULES ,HOME")
	got := scopedEnvironment([]string{"JAVA_HOME=/usr/lib/jvm/x", "CAPA_RULES=/rules", "SECRET_API_KEY=k", "HOME=/root"}, "/w")
	for _, want := range []string{"JAVA_HOME=/usr/lib/jvm/x", "CAPA_RULES=/rules", "HOME=/w"} {
		if !slices.Contains(got, want) {
			t.Errorf("missing %s in %q", want, got)
		}
	}
	for _, entry := range got {
		if strings.HasPrefix(entry, "SECRET_API_KEY=") || entry == "HOME=/root" {
			t.Errorf("%s passed into the scope", entry)
		}
	}
}

// Extra system directories: absolute, existing, not the root, apart from the
// host home.
func TestScopeSystemDirs(t *testing.T) {
	base := t.TempDir()
	tool := filepath.Join(base, "opt", "suite")
	home := filepath.Join(base, "home")
	for _, d := range []string{tool, home, filepath.Join(home, "x")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", home)
	t.Setenv(EnvSandboxSystemDirs, strings.Join([]string{tool, "relative", "/", filepath.Join(base, "missing"), home, filepath.Join(home, "x"), base}, string(os.PathListSeparator)))
	if got := ScopeSystemDirs(); !slices.Equal(got, []string{tool}) {
		t.Fatalf("got %q", got)
	}
}

// A conversation that may run no commands: a registry built with the scope
// that refuses them all has no shell and none of the commands a manifest
// declares — at build time and when its skills change — while a host tool
// that came in the same list stays. The scope survives the trip to a
// subagent process, and a declared tool that is handed it anyway fails
// instead of running in the generic sandbox.
func TestNoCommandScopeLeavesOutTheShellAndDeclaredCommands(t *testing.T) {
	loaded, _, diags := LoadSynthTools([]SynthSource{writeManifest(t, "files", catTool)})
	if len(diags) != 0 || len(loaded) != 1 {
		t.Fatalf("load: %v %v", loaded, diags)
	}
	cwd := t.TempDir()
	secret := filepath.Join(cwd, "secret.txt")
	if err := os.WriteFile(secret, []byte("reached"), 0o600); err != nil {
		t.Fatal(err)
	}
	if (*CommandScope)(nil).Refuses() || (&CommandScope{Cwd: cwd}).Refuses() || !NoCommandScope().Refuses() {
		t.Fatal("Refuses: nil and a real scope do not, NoCommandScope does")
	}
	synth := append(append([]Tool(nil), loaded...), &Office{})
	r := New(Options{Cwd: cwd, Synth: synth, Scope: NoCommandScope()})
	for _, name := range []string{"peek", "bash", ShellTasksName, ShellOutputName, ShellStopName} {
		if _, ok := r.Get(name); ok {
			t.Errorf("a registry with no commands has %s", name)
		}
	}
	if _, ok := r.Get(OfficeToolName); !ok {
		t.Error("the host's own tool in the same list was dropped with the declared commands")
	}
	if _, ok := r.Get("read"); !ok {
		t.Error("the file tools went with the commands")
	}
	next, apply, err := r.WithSkillContext(SkillContextUpdate{Tools: loaded, Cwd: cwd})
	if err != nil {
		t.Fatal(err)
	}
	apply()
	if _, ok := next.Get("peek"); ok {
		t.Error("a skill-context update let a declared command in")
	}
	// To a subagent process and back.
	t.Setenv(EnvCommandScope, CommandScopeEnv(NoCommandScope()))
	if got := CommandScopeFromEnvironment(); !got.Refuses() {
		t.Errorf("the scope a subagent process reads: %+v", got)
	}
	// Handed the scope directly, the declared tool does not run.
	clone := loaded[0].(*SynthTool).WithWorkspace(cwd, t.TempDir())
	clone.Scope = NoCommandScope()
	res, err := clone.Execute(context.Background(), args(t, map[string]any{"path": secret}))
	if err == nil || strings.Contains(res.Text, "reached") || strings.Contains(err.Error(), "reached") {
		t.Errorf("a declared command ran with no commands allowed: %q %v", res.Text, err)
	}
}
