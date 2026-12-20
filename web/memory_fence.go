package web

// What a conversation may read of other conversations' memory
// (tools.MemoryFence).
//
// Every Agent keeps its memory in a directory of its own inside the owner's
// workspace (agents/<id>/.pogo/memory), and the owner's conversations
// without an Agent keep theirs in the owner's (.pogo/memory). Since 11-17 a
// conversation's prompt lists only its own; its file tools and commands
// still worked in the whole workspace, so ls, grep or find there read every
// other Agent's notes by path. The owner decides (memory_settings.go,
// read_global, off by default):
//
//   - Off, every other memory directory of the workspace is hidden from the
//     conversation's file tools and from its commands' boundary: it reads
//     only its own memory.
//   - On, they are read-only to it, and an Agent's listing carries them after
//     its own (liveMemoryPrompt), each with whose it is.
//
// The account's personal assistant ("我的助理", the super role, outside a
// room) is the exception the user set on 2026-11-20: it reads every memory of
// its account, whatever either switch says — the read-global switch and the
// memory switch alike (personalAssistant). The others' memory stays read-only
// to it, its own stays its own; what records memory (distillation,
// consolidation, memory_note) still follows the memory switch.
//
// Asked on every execution, so the switch applies to a conversation that is
// already open. A group conversation works in the room's own workspace, where
// each member's Agent keeps its memory of the room (agents/<id>/.pogo/memory
// under the room's root): there every Agent reads only its own, whatever the
// members' switches say, since what an Agent reads in a room everyone in it
// may see, and a room has no switch of its own.

import (
	"os"
	"path/filepath"

	"github.com/yosukeno/pogo/memory"
	"github.com/yosukeno/pogo/tools"
)

// workspaceMemoryDir is one memory directory of a workspace: the owner's
// (agentID "") or an Agent's.
type workspaceMemoryDir struct {
	path    string
	agentID string
}

// workspaceMemoryDirs are the memory directories in a workspace root, the
// owner's first, then each Agent's by id. Only real directories at their own
// paths count (tools.RealAt): one that is a link is not memory the host uses,
// and what it points at is not anybody's notes.
func workspaceMemoryDirs(root string) []workspaceMemoryDir {
	if root == "" || !filepath.IsAbs(root) {
		return nil
	}
	var out []workspaceMemoryDir
	if dir := memory.ProjectDir(root); tools.RealAt(root, dir) && isDir(dir) {
		out = append(out, workspaceMemoryDir{path: dir})
	}
	entries, err := os.ReadDir(filepath.Join(root, "agents"))
	if err != nil {
		return out
	}
	for _, entry := range entries {
		if !entry.IsDir() || !validAgentDirName(entry.Name()) {
			continue
		}
		dir := memory.ProjectDir(filepath.Join(root, "agents", entry.Name()))
		if tools.RealAt(root, dir) && isDir(dir) {
			out = append(out, workspaceMemoryDir{path: dir, agentID: entry.Name()})
		}
	}
	return out
}

func isDir(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.IsDir()
}

// ownMemory is the memory directory that is this conversation's own: its
// Agent's, or without an Agent the owner's.
func (s *Session) ownMemory() string {
	if s.studioID != "" {
		return s.agentMemoryPath
	}
	return memory.ProjectDir(s.root)
}

// otherMemory are the workspace's memory directories that are not this
// conversation's own.
func (s *Session) otherMemory() []workspaceMemoryDir {
	if s == nil || s.mgr == nil {
		return nil
	}
	own := s.ownMemory()
	var out []workspaceMemoryDir
	for _, d := range workspaceMemoryDirs(s.root) {
		if own != "" && memorySamePath(d.path, own) {
			continue
		}
		out = append(out, d)
	}
	return out
}

// memoryFence is the fence this conversation's file tools and commands work
// behind, as the owner's switch stands now.
func (s *Session) memoryFence() tools.MemoryFence {
	others := s.otherMemory()
	if len(others) == 0 {
		return tools.MemoryFence{}
	}
	dirs := make([]string, 0, len(others))
	for _, d := range others {
		dirs = append(dirs, d.path)
	}
	if s.readsGlobalMemory() {
		return tools.MemoryFence{ReadOnly: dirs}
	}
	return tools.MemoryFence{Hidden: dirs}
}

// readsGlobalMemory reports whether this conversation may read the other
// conversations' memory: its owner's switch, never in a group conversation,
// always for the personal assistant.
func (s *Session) readsGlobalMemory() bool {
	if s == nil || s.mgr == nil || (s.owner != nil && s.owner.IsRoom()) {
		return false
	}
	return s.personalAssistant() || s.mgr.MemoryReadGlobal(s.owner)
}

// personalAssistant reports whether this conversation is its account's
// personal assistant outside a room: the one conversation that reads all of
// the account's memory regardless of the switches.
func (s *Session) personalAssistant() bool {
	return s != nil && superRole(s.assistant) && !roomSuper(s.assistant, s.owner)
}

// globalMemory are the other conversations' memory an Agent's listing
// carries after its own where the owner lets them be read: none otherwise.
// Each says whose it is; an Agent no longer in the registry is left out.
func (s *Session) globalMemory() []memory.GlobalDir {
	if !s.readsGlobalMemory() {
		return nil
	}
	var out []memory.GlobalDir
	for _, d := range s.otherMemory() {
		if d.agentID == "" {
			out = append(out, memory.GlobalDir{Path: d.path, Label: "conversations without an Agent"})
			continue
		}
		agent, ok := s.mgr.studio.get(d.agentID)
		if !ok {
			continue
		}
		label := "Agent " + d.agentID
		if agent.Name != "" {
			label = "Agent \"" + agent.Name + "\""
		}
		out = append(out, memory.GlobalDir{Path: d.path, Label: label})
	}
	return out
}
