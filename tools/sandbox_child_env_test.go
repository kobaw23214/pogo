package tools

import (
	"strings"
	"testing"
)

// A mode switched in the settings reaches a subagent's process: the child
// gets the mode in effect, once, and nothing else of its environment changes.
// Without a switch the environment goes as it is.
func TestSubagentChildGetsTheSandboxModeInEffect(t *testing.T) {
	saved := SandboxOverride()
	t.Cleanup(func() { _ = SetSandboxOverride(saved) })
	if err := SetSandboxOverride(""); err != nil {
		t.Fatal(err)
	}
	env := []string{"A=1", EnvSandbox + "=" + SandboxOff, "B=2"}
	if got := sandboxModeChildEnv(env); strings.Join(got, "\n") != strings.Join(env, "\n") {
		t.Errorf("without a switch the environment changed: %q", got)
	}
	if err := SetSandboxOverride(SandboxEnforce); err != nil {
		t.Fatal(err)
	}
	got := sandboxModeChildEnv(env)
	var modes []string
	for _, entry := range got {
		if strings.HasPrefix(entry, EnvSandbox+"=") {
			modes = append(modes, entry)
		}
	}
	if len(modes) != 1 || modes[0] != EnvSandbox+"="+SandboxEnforce || len(got) != 3 || got[0] != "A=1" || got[1] != "B=2" {
		t.Errorf("with the switch: %q", got)
	}
	if env[1] != EnvSandbox+"="+SandboxOff {
		t.Errorf("the parent's slice was changed: %q", env)
	}
}
