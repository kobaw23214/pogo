package tools

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// MemoryFence is the memory of other conversations that one conversation's
// file tools and commands are kept out of (web: Session.memoryFence).
//
// On a host with Agents, each Agent keeps its memory notes in a directory of
// its own inside the account's workspace (agents/<id>/.pogo/memory), and the
// conversations without an Agent keep theirs in the account's (.pogo/memory).
// The workspace is also where the file tools and commands work, so the prompt
// listing every conversation its own directory was not enough: ls, grep or
// find over the workspace found every other Agent's notes too. The account
// decides whether its Agents may read each other's memory (its "Agents read
// global memory" switch, off by default), and the host turns the answer into
// this fence on every execution:
//
//   - Hidden directories can be neither read nor changed. Off, they are every
//     memory directory of the workspace but the conversation's own.
//   - ReadOnly directories can be read and not changed. On, they are the same
//     directories: reading is what the switch grants, and a note is changed
//     only by the conversations whose memory it is.
//
// Paths are absolute directories; the tools compare against them with links
// followed. The fence is trusted host state, never a model argument.
type MemoryFence struct {
	Hidden   []string `json:"hidden,omitempty"`
	ReadOnly []string `json:"read_only,omitempty"`
}

func (f MemoryFence) empty() bool { return len(f.Hidden) == 0 && len(f.ReadOnly) == 0 }

// canonical is the fence with every directory resolved the way the tools
// resolve paths (canonical), so that a path reached through a link is held by
// the directory it lands in. Relative and empty entries are dropped. Never
// truncate protections here. Command mount limits apply inside the actual
// command workspace and must fail the command if they cannot be met.
func (f MemoryFence) canonical() MemoryFence {
	clean := func(dirs []string) []string {
		var out []string
		seen := map[string]bool{}
		for _, dir := range dirs {
			if dir == "" || !filepath.IsAbs(dir) || strings.ContainsRune(dir, 0) {
				continue
			}
			real := canonical(filepath.Clean(dir))
			if !seen[real] {
				seen[real] = true
				out = append(out, real)
			}
		}
		return out
	}
	return MemoryFence{Hidden: clean(f.Hidden), ReadOnly: clean(f.ReadOnly)}
}

// holdsCanonical reports which part of the fence holds a canonical path.
func (f MemoryFence) holdsCanonical(real string) (hidden, readOnly bool) {
	for _, dir := range f.Hidden {
		if within(real, dir) {
			return true, false
		}
	}
	for _, dir := range f.ReadOnly {
		if within(real, dir) {
			return false, true
		}
	}
	return false, false
}

// holds is holdsCanonical for a path as a tool was given it.
func (f MemoryFence) holds(path string) (hidden, readOnly bool) {
	if f.empty() || path == "" {
		return false, false
	}
	return f.holdsCanonical(canonical(filepath.Clean(path)))
}

// ErrMemoryFenced is what every refusal of the fence wraps, so that a caller
// can tell it from a missing file.
var ErrMemoryFenced = fmt.Errorf("memory of another Agent")

func memoryFenceRefusal(path string, hidden bool) error {
	if hidden {
		return fmt.Errorf("%w: %s is in a memory directory that is not this conversation's own (another Agent's, or that of the conversations without an Agent). "+
			"This conversation can read only its own memory notes: the account has not let its Agents read each other's memory", ErrMemoryFenced, path)
	}
	return fmt.Errorf("%w: %s is in a memory directory that is not this conversation's own. "+
		"It can be read from here but not changed; write notes only in this conversation's own memory directory", ErrMemoryFenced, path)
}

// readable refuses a path the fence hides.
func (f MemoryFence) readable(path string) error {
	if hidden, _ := f.holds(path); hidden {
		return memoryFenceRefusal(path, true)
	}
	return nil
}

// writable refuses a path the fence hides or keeps read-only.
func (f MemoryFence) writable(path string) error {
	if hidden, readOnly := f.holds(path); hidden || readOnly {
		return memoryFenceRefusal(path, hidden)
	}
	return nil
}

// fence is the fence in force for one execution, resolved; none without one.
func (a *FileAccess) fence() MemoryFence {
	if a == nil || a.Fence == nil {
		return MemoryFence{}
	}
	return a.Fence().canonical()
}

// ReadOnlyMemoryRoots returns a fresh snapshot of the extra memory directories
// this conversation may read. Re-evaluate it on each operation: the owner can
// change sharing without restarting a session. The caller still checks each
// path and opens it through the host's normal file protections.
func (a *FileAccess) ReadOnlyMemoryRoots() []string {
	fence := a.fence()
	if len(fence.ReadOnly) == 0 {
		return nil
	}
	var held string
	if a.Confine {
		if !filepath.IsAbs(a.Root) {
			return nil
		}
		held = canonical(filepath.Clean(a.Root))
	}
	var out []string
	for _, dir := range fence.ReadOnly {
		if held != "" && !within(dir, held) {
			continue
		}
		if len(fence.Hidden) > 0 {
			if hidden, _ := fence.holdsCanonical(dir); hidden {
				continue
			}
		}
		out = append(out, dir)
	}
	return out
}

// fencedOps is an execution's fileOps behind the memory fence. Every path a
// file tool touches goes through its fileOps, so this one place keeps all six
// tools out of what the fence holds: a read, a listing or a walk does not see
// a hidden directory, and nothing is written into either kind.
type fencedOps struct {
	inner fileOps
	fence MemoryFence
}

func (o fencedOps) Open(path string) (*os.File, error) {
	if err := o.fence.readable(path); err != nil {
		return nil, err
	}
	return o.inner.Open(path)
}

func (o fencedOps) Stat(path string) (fs.FileInfo, error) {
	if err := o.fence.readable(path); err != nil {
		return nil, err
	}
	return o.inner.Stat(path)
}

func (o fencedOps) Lstat(path string) (fs.FileInfo, error) {
	if err := o.fence.readable(path); err != nil {
		return nil, err
	}
	return o.inner.Lstat(path)
}

// ReadDir leaves a hidden directory out of its parent's listing as well as
// refusing to list it: ls of agents/<id>/.pogo shows no memory to open.
func (o fencedOps) ReadDir(path string) ([]fs.DirEntry, error) {
	if err := o.fence.readable(path); err != nil {
		return nil, err
	}
	entries, err := o.inner.ReadDir(path)
	if err != nil || len(o.fence.Hidden) == 0 {
		return entries, err
	}
	dir := canonical(filepath.Clean(path))
	out := make([]fs.DirEntry, 0, len(entries))
	for _, entry := range entries {
		if hidden, _ := o.fence.holdsCanonical(filepath.Join(dir, entry.Name())); hidden {
			continue
		}
		out = append(out, entry)
	}
	return out, nil
}

func (o fencedOps) ReadFile(path string) ([]byte, error) {
	if err := o.fence.readable(path); err != nil {
		return nil, err
	}
	return o.inner.ReadFile(path)
}

func (o fencedOps) WriteFile(path string, data []byte, perm fs.FileMode) error {
	if err := o.fence.writable(path); err != nil {
		return err
	}
	return o.inner.WriteFile(path, data, perm)
}

func (o fencedOps) MkdirAll(path string, perm fs.FileMode) error {
	if err := o.fence.writable(path); err != nil {
		return err
	}
	return o.inner.MkdirAll(path, perm)
}

func (o fencedOps) OpenFile(path string, flag int, perm fs.FileMode) (*os.File, error) {
	check := o.fence.readable
	if flag&(os.O_WRONLY|os.O_RDWR|os.O_CREATE|os.O_TRUNC|os.O_APPEND) != 0 {
		check = o.fence.writable
	}
	if err := check(path); err != nil {
		return nil, err
	}
	return o.inner.OpenFile(path, flag, perm)
}

func (o fencedOps) Remove(path string) error {
	if err := o.fence.writable(path); err != nil {
		return err
	}
	return o.inner.Remove(path)
}

func (o fencedOps) Mkdir(path string, perm fs.FileMode) error {
	if err := o.fence.writable(path); err != nil {
		return err
	}
	return o.inner.Mkdir(path, perm)
}

func (o fencedOps) Rename(oldpath, newpath string) error {
	if err := o.fence.writable(oldpath); err != nil {
		return err
	}
	if err := o.fence.writable(newpath); err != nil {
		return err
	}
	return o.inner.Rename(oldpath, newpath)
}

// WalkDir passes over a hidden directory as though it were not there, so a
// grep or find across the workspace neither matches nor counts what is in
// it. A walk does not follow links, so each path it visits is the walk's root
// resolved once plus the rest as spelled: one comparison, no system call.
func (o fencedOps) WalkDir(root string, fn fs.WalkDirFunc) error {
	if err := o.fence.readable(root); err != nil {
		return err
	}
	if len(o.fence.Hidden) == 0 {
		return o.inner.WalkDir(root, fn)
	}
	clean := filepath.Clean(root)
	real := canonical(clean)
	return o.inner.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if rest := strings.TrimPrefix(filepath.Clean(path), clean); rest != "" {
			if hidden, _ := o.fence.holdsCanonical(filepath.Join(real, rest)); hidden {
				if d != nil && d.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
		}
		return fn(path, d, err)
	})
}

func (o fencedOps) Close() { o.inner.Close() }

// envMemoryFence carries the fence to a subagent's process, as it stood when
// the child was started: like the other inherited file-access facts, a
// trusted process-local value, never a tool argument.
const envMemoryFence = "POGO_SUBAGENT_MEMORY_FENCE"

func memoryFenceEnv(access *FileAccess) string {
	fence := access.fence()
	if fence.empty() {
		return ""
	}
	raw, err := json.Marshal(fence)
	if err != nil {
		return ""
	}
	return string(raw)
}

// memoryFenceFromEnv is the fence a child was started with. A value that does
// not decode hides nothing more than an empty one would, so it fails closed
// the only way it can: the child's file tools refuse every path with a word
// why, rather than reach memory the parent kept them from.
func memoryFenceFromEnv() (MemoryFence, bool) {
	raw := os.Getenv(envMemoryFence)
	if raw == "" {
		return MemoryFence{}, true
	}
	var fence MemoryFence
	if err := json.Unmarshal([]byte(raw), &fence); err != nil {
		return MemoryFence{}, false
	}
	return fence.canonical(), true
}
