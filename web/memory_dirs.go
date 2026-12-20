package web

import (
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/yosukeno/pogo/memory"
	"github.com/yosukeno/pogo/tools"
)

// The memory notes are read and written beneath a handle on their directory
// (memory.OpenDir). The host checks a directory before it uses it (it lies in
// the account's workspace: memoryHeld; it is pinned in place where there are
// no accounts: memory_pins.go) and the package then opened it by path, so a
// command that swapped the directory, or one above it, for a link in between
// had the notes read and written wherever the link led. Now the directory
// is opened from the handle of the account workspace that holds it
// (tools.OpenDirIn), where such a link is refused; by path with
// POGO_FILE_HANDLES=0.
//
// The workspace is read off the directory's path against the server roots of
// the Managers in this process: users/<key>, rooms/<key> or agents/<id> under
// a root with accounts, the root itself without. A directory under no root
// (the user-level memory of a terminal session) is opened by path.

var (
	memoryRoots sync.Map // server root -> whether it has accounts
	memoryHooks sync.Once
)

func registerMemoryRoot(root string, accounts bool) {
	memoryRoots.Store(filepath.Clean(root), accounts)
	memoryHooks.Do(func() {
		memory.OpenDir = func(dir string) (*os.Root, error) {
			trunk, held := memoryTrunk(dir)
			return tools.OpenDirIn(dir, trunk, held)
		}
		memory.MakeDir = func(dir string) error {
			trunk, held := memoryTrunk(dir)
			return tools.MkdirAllIn(dir, trunk, held, 0o700)
		}
	})
}

// memoryTrunk is the account workspace a memory directory lies in, and
// whether a directory there is held to it.
func memoryTrunk(dir string) (string, bool) {
	clean := filepath.Clean(dir)
	root, accounts := "", false
	memoryRoots.Range(func(k, v any) bool {
		if candidate := k.(string); insideRoot(candidate, clean) && len(candidate) > len(root) {
			root, accounts = candidate, v.(bool)
		}
		return true
	})
	switch {
	case root == "":
		// Nothing holds it: opened and made by path, as it always was.
		return "", false
	case !accounts:
		return root, false
	}
	if rel, err := filepath.Rel(root, clean); err == nil && rel != "." {
		if parts := strings.Split(rel, string(filepath.Separator)); len(parts) >= 2 && (parts[0] == "users" || parts[0] == "rooms" || parts[0] == "agents") {
			return filepath.Join(root, parts[0], parts[1]), true
		}
	}
	return root, false
}
