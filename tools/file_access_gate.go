package tools

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const (
	// These are trusted process-local inheritance facts, never tool arguments.
	envFileAccessRoot = "POGO_SUBAGENT_FILE_ACCESS_ROOT"
	envFileAccessFull = "POGO_SUBAGENT_FILE_ACCESS_FULL"
	// The parent's FileAccess.Confine: the child's working directory is held
	// to the account's workspace on every one of its executions too.
	envFileAccessConfine = "POGO_SUBAGENT_FILE_ACCESS_CONFINE"
)

func fileAccessSnapshot(access *FileAccess, cwd string) (string, bool) {
	if access == nil || access.FullAccess == nil || !filepath.IsAbs(access.Root) {
		return "", false
	}
	root := canonical(access.Root)
	if filepath.Dir(root) == root || !within(canonical(cwd), root) {
		return "", false
	}
	return root, access.FullAccess()
}

func fileAccessChildEnv(env []string, root string, full, confine bool, fence string) []string {
	out := make([]string, 0, len(env)+4)
	for _, entry := range env {
		key, _, _ := strings.Cut(entry, "=")
		if !strings.EqualFold(key, envFileAccessRoot) && !strings.EqualFold(key, envFileAccessFull) && !strings.EqualFold(key, envFileAccessConfine) &&
			!strings.EqualFold(key, envMemoryFence) {
			out = append(out, entry)
		}
	}
	if root != "" {
		out = append(out, envFileAccessRoot+"="+root, envFileAccessFull+"="+strconv.FormatBool(full))
		if confine {
			out = append(out, envFileAccessConfine+"=true")
		}
		if fence != "" {
			out = append(out, envMemoryFence+"="+fence)
		}
	}
	return out
}

func (g *FDGate) initFileAccess() {
	depth, _ := strconv.Atoi(os.Getenv(EnvSubagentDepth))
	root := os.Getenv(envFileAccessRoot)
	if depth < 1 || !filepath.IsAbs(root) || filepath.Dir(filepath.Clean(root)) == filepath.Clean(root) {
		return
	}
	g.fileAccess = &FileAccess{Root: filepath.Clean(root), FullAccess: g.fullAccess.Load, Confine: os.Getenv(envFileAccessConfine) == "true"}
	// The parent's memory fence as it stood at the start. One that does not
	// decode hides the whole workspace: the child's file tools then refuse
	// every path rather than reach memory the parent kept them from.
	fence, ok := memoryFenceFromEnv()
	if !ok {
		fence = MemoryFence{Hidden: []string{filepath.Clean(root)}}.canonical()
	}
	if !fence.empty() {
		g.fileAccess.Fence = func() MemoryFence { return fence }
	}
	g.fullAccess.Store(os.Getenv(envFileAccessFull) == "true")
}

// FileAccess shares this particular child's latest parent verdict. There is no
// global mode: concurrent children of different sessions have separate channels.
func (g *FDGate) FileAccess() *FileAccess {
	return g.fileAccess
}

func (g *FDGate) updateFileAccess(verdict *gateVerdict) {
	if g.fileAccess != nil {
		g.fullAccess.Store(verdict != nil && verdict.Allow && verdict.FullAccess && verdict.FileAccessRoot == g.fileAccess.Root)
	}
}
