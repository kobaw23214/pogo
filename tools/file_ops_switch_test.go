package tools

import (
	"runtime"
	"testing"
)

// The file tools work beneath handles where the conversation has a command
// boundary, unless the operator switched them off, and a subagent's process,
// which gets the scope from its environment, decides as its parent did.
func TestFileHandlesFollowTheSwitchAndTheScope(t *testing.T) {
	unix := runtime.GOOS != "windows" && runtime.GOOS != "js" && runtime.GOOS != "plan9"
	scope := &CommandScope{Cwd: "/w"}
	built := func(o Options) bool {
		o.Cwd = "/w"
		r := New(o)
		read, _ := r.Get("read")
		on := FileHandles(read)
		for _, name := range []string{"read", "ls", "find", "grep", "write", "edit"} {
			tool, ok := r.Get(name)
			if !ok {
				t.Fatalf("no %s", name)
			}
			var handles bool
			switch typed := tool.(type) {
			case *Read:
				handles = typed.handles
			case *Ls:
				handles = typed.handles
			case *Find:
				handles = typed.handles
			case *Grep:
				handles = typed.handles
			case *Write:
				handles = typed.handles
			case *Edit:
				handles = typed.handles
			}
			if handles != on {
				t.Errorf("%s was built with handles=%v, read with %v", name, handles, on)
			}
		}
		return on
	}
	// The default: on.
	t.Setenv(EnvFileHandles, "")
	if !built(Options{Scope: scope}) {
		t.Error("a boundary and the switch left alone: no handles")
	}
	for _, off := range []string{"0", "false", "OFF", " no "} {
		t.Setenv(EnvFileHandles, off)
		if built(Options{Scope: scope}) {
			t.Errorf("handles with the switch at %q", off)
		}
	}
	t.Setenv(EnvFileHandles, "1")
	if !built(Options{Scope: scope}) {
		t.Error("the switch and a boundary: no handles")
	}
	if built(Options{}) {
		t.Error("handles without a command boundary")
	}
	if built(Options{Scope: NoCommandScope()}) {
		t.Error("handles in a conversation that may run no commands")
	}
	// What a subagent's process is handed.
	t.Setenv(EnvCommandScope, CommandScopeEnv(scope))
	if !built(Options{Scope: CommandScopeFromEnvironment()}) {
		t.Error("a subagent's process: no handles")
	}
	t.Setenv(EnvFileHandles, "0")
	if built(Options{Scope: scope}) {
		t.Error("handles with the switch at 0")
	}
	// Where handles hold, the operations are the held ones; elsewhere, and
	// whenever handles are off, they are the standard library on the path.
	if _, held := fileOpsFor(true, "/w", nil, nil).(pathOps); held == unix {
		t.Errorf("fileOpsFor(handles) gave pathOps=%v on %s", held, runtime.GOOS)
	}
	if _, byPath := fileOpsFor(false, "/w", nil, nil).(pathOps); !byPath {
		t.Error("fileOpsFor without handles is not by path")
	}
}
