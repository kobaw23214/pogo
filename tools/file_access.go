package tools

import (
	"errors"
	"path/filepath"
)

// File tools resolve relative paths against their working directory without shell expansion.
const literalPathNote = " Prefer paths relative to the working directory. Use absolute paths only when required or for permitted external files. ~ and $HOME are literal."

// FileAccess is trusted host state for the session's ordinary file tools.
// Root is the authenticated owner's workspace, not a model-supplied path.
// FullAccess is consulted once per tool execution, so existing tools follow
// policy changes without replacing their objects or changing relative paths.
//
// Confine holds the conversation itself to Root, on a host where Root is one
// account's among several. The path guard measures every path against the
// working directory with its symbolic links followed (resolve), so a working
// directory that is a link, or lies under one, moves the guard to wherever
// the link leads: a conversation started in a link the account's own command
// left in its workspace, or one whose directory was swapped for a link
// afterwards, read and wrote other accounts' files and the server's own.
// With Confine set, every execution first checks that the working directory
// still resolves to Root or below it, and refuses when it does not. Without
// accounts there is nobody to keep apart and a linked project directory is
// the operator's own choice, so it is left unset.
//
// Fence, when set, keeps the tools out of other conversations' memory
// (MemoryFence), asked afresh on every execution like FullAccess: the
// account's switch applies to a conversation that is already open.
type FileAccess struct {
	// Workspace opts Web sessions into workspace hints and a read-only
	// overview. CLI callers and unrelated directories keep plain listings.
	Workspace  *WorkspaceContext
	Root       string
	FullAccess func() bool
	Confine    bool
	Fence      func() MemoryFence
}

// ErrWorkspaceOutside is the refusal of a conversation whose working
// directory no longer resolves inside its account's workspace.
var ErrWorkspaceOutside = errors.New("this conversation's working directory leads outside the account's workspace: " +
	"it, or a directory above it, is a symbolic link to somewhere else. Nothing is read or written through it; " +
	"make it a real directory inside the workspace again, or use another conversation")

// Confined reports whether dir, with its symbolic links followed, is root or
// lies inside it. A root that is not absolute confines nothing.
func Confined(root, dir string) bool {
	if root == "" || dir == "" || !filepath.IsAbs(root) || !filepath.IsAbs(dir) {
		return false
	}
	return within(canonical(filepath.Clean(dir)), canonical(filepath.Clean(root)))
}

// RealAt reports whether dir is a real directory at its own path under root:
// with links followed it is exactly where its spelling says, so no component
// from root down is a link. Stricter than Confined, which lets a link lead
// anywhere inside root; this is for a directory that must not have been put
// somewhere else at all.
func RealAt(root, dir string) bool {
	if root == "" || dir == "" || !filepath.IsAbs(root) || !filepath.IsAbs(dir) {
		return false
	}
	rel, err := filepath.Rel(filepath.Clean(root), filepath.Clean(dir))
	if err != nil || (rel != "." && !filepath.IsLocal(rel)) {
		return false
	}
	return canonical(filepath.Clean(dir)) == filepath.Join(canonical(filepath.Clean(root)), rel)
}

// confine refuses an execution whose working directory left its account's
// workspace; nil where the conversation is not held to one.
func (a *FileAccess) confine(cwd string) error {
	if a == nil || !a.Confine || Confined(a.Root, cwd) {
		return nil
	}
	return ErrWorkspaceOutside
}

// heldRoots are the roots, already canonical, that a conversation may be given
// to write in: all of them, unless it is held to an account's workspace, and
// then those inside the workspace only.
//
// The writable roots are the memory directories, and they are paths in the
// account's own workspace (.pogo/memory under its root and under each Agent's
// directory). A command of the account's can replace one with a symbolic
// link; canonical, the root is then wherever the link leads, and write and
// edit (and the four that read) would work there without asking, in another
// account's workspace or the server's own files. The host leaves such a
// directory out before it gets here (web: Manager.heldMemory); this is the
// same rule where the grant is made, so that no caller can hand a held
// conversation a writable root outside what it is held to.
func (a *FileAccess) heldRoots(roots []string) []string {
	if a == nil || !a.Confine {
		return roots
	}
	if a.Root == "" || !filepath.IsAbs(a.Root) {
		return nil
	}
	held := canonical(filepath.Clean(a.Root))
	var out []string
	for _, root := range roots {
		if within(root, held) {
			out = append(out, root)
		}
	}
	return out
}

func fileAccessRoots(cwd string, roots []string, access *FileAccess) ([]string, error) {
	if err := access.confine(cwd); err != nil {
		return nil, err
	}
	// Memory the fence lets this conversation read (MemoryFence.ReadOnly) is
	// readable where it is, though it lies outside the working directory: the
	// personal assistant works in its Agent's folder and reads every Agent's
	// notes. Never outside the workspace the conversation is held to, and
	// never writable: the fence refuses writes there (fencedOps).
	if extra := access.ReadOnlyMemoryRoots(); len(extra) > 0 {
		roots = append(append([]string(nil), roots...), extra...)
	}
	if access == nil || access.FullAccess == nil || !access.FullAccess() {
		return roots, nil
	}
	if access.Root == "" || !filepath.IsAbs(access.Root) {
		return nil, errors.New("full access requires an absolute account workspace")
	}
	root := canonical(access.Root)
	if filepath.Dir(root) == root || !within(canonical(cwd), root) {
		return nil, errors.New("full access workspace must contain this conversation and cannot be the filesystem root")
	}
	// Never append into a shared Roots backing array: the same session can run
	// parallel reads while another request changes its approval policy.
	return append(append([]string(nil), roots...), root), nil
}
