package web

import (
	"errors"

	"github.com/yosukeno/pogo/identity"
	"github.com/yosukeno/pogo/memory"
	"github.com/yosukeno/pogo/tools"
)

// Memory stays inside the account's workspace.
//
// An account's memory is two kinds of directory in its own workspace:
// .pogo/memory under its root, which every conversation of the account
// shares, and .pogo/memory under agents/<id>, one per Agent. They are
// ordinary paths there, so a command of the account's can replace one, or a
// directory above it, with a symbolic link. Everything that uses the path
// then worked wherever the link led:
//
//   - the file tools, because a memory directory is a root they may read and
//     write, and a root is taken with its links followed (tools.New): read,
//     write and edit reached another account's workspace or the server's own
//     files, and none of them asks in the default mode;
//   - the notes themselves — the conversation's memory panel, the list in the
//     prompt with the summaries vouched for, what a finished run distils and
//     the tidying writes, the assistant's preferences and its memory_note —
//     which were then another account's notes, read, changed and deleted.
//
// So a memory directory of an account's is used only while it resolves inside
// that account's workspace, and that is asked each time it is used: the path
// is kept for as long as the conversation is, and the link can be made at any
// time in between. The memory page already resolves its directories this way
// (memory_management.go), and tools.New drops a writable root outside the
// workspace of a conversation held to one, whoever hands it over.
//
// The operator's configured memory directory may still be a link. Agent
// directories additionally stay at their own real paths (agentMemoryDir),
// so an alias cannot substitute another Agent's or the account's notes.

// errMemoryOutside is what a memory operation says of a directory that left
// the account's workspace.
var errMemoryOutside = errors.New("记忆目录经过符号链接通到了工作区之外，无法使用；请把它恢复成工作区里的普通目录")

// memoryHeld reports whether dir, a memory directory of owner's, resolves
// inside the owner's workspace. Without an owner every directory is held.
func (m *Manager) memoryHeld(owner *identity.Scope, dir string) bool {
	if owner == nil {
		return true
	}
	return dir != "" && tools.Confined(m.UserRoot(*owner), dir)
}

// heldMemory is store without the directories that left owner's workspace.
func (m *Manager) heldMemory(owner *identity.Scope, store *memory.Store) *memory.Store {
	if owner == nil || store == nil {
		return store
	}
	root := m.UserRoot(*owner)
	return store.Where(func(dir string) bool { return tools.Confined(root, dir) })
}

// memoryDir is the conversation's Agent memory directory, "" when it has
// none — or when it has one that no longer resolves inside the account's
// workspace, which every reader takes for none.
func (s *Session) memoryDir() string {
	if s.agentMemoryPath == "" || s.mgr == nil || !s.heldTo(s.agentMemoryPath) {
		return ""
	}
	if s.studioID != "" && !memorySamePath(s.agentMemoryPath, s.mgr.agentMemoryDir(s.owner, s.studioID)) {
		return ""
	}
	return s.agentMemoryPath
}
