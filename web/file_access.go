package web

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/yosukeno/pogo/memory"
	"github.com/yosukeno/pogo/tools"
)

// File access follows the same live, session-local policy as approval. Keeping
// the callback on tool instances also covers limited auto expiry and tools
// retained across native/Skill configuration refreshes.
//
// Other conversations' memory in the workspace is fenced as the owner's switch
// stands at each execution (memory_fence.go).
func (s *Session) fileAccess() *tools.FileAccess {
	if s.owner == nil && s.held != "" {
		return &tools.FileAccess{Workspace: s.workspaceContext, Root: s.held, FullAccess: s.fullFileAccess, Confine: true, Fence: s.memoryFence}
	}
	return &tools.FileAccess{Workspace: s.workspaceContext, Root: s.root, FullAccess: s.fullFileAccess, Confine: s.owner != nil, Fence: s.memoryFence}
}

// exportedAgentRoot is the directory the conversations of an Agent reached
// over its own MCP endpoint are held to: the Agent's own, agents/<id> under
// the server's root. "" for an id the host did not generate.
//
// Such a conversation has no account. Whoever holds the Agent's token drives
// it, and it used to be treated as a conversation of the server's operator:
// its workspace was the server's whole root. In full access (an MCP policy of
// auto) its file tools read and wrote all of it, and its commands had all of
// it writable, which on a host with accounts is every account's workspace.
// The server's own memory notes were in its prompt and among its writable
// roots. Held to its own directory, full access and an approved escalation
// widen to that directory and so to nothing more, the memory it is handed is
// the Agent's own, and it is refused while the directory leads somewhere
// else. The directory has to be a real one at its own path (tools.RealAt): a
// link to anywhere, another account's workspace included, is not it.
func (m *Manager) exportedAgentRoot(agentID string) string {
	if !validAgentDirName(agentID) {
		return ""
	}
	return filepath.Join(m.cfg.Cwd, "agents", agentID)
}

// A conversation's working directory stays inside its account's workspace.
//
// The file tools, the uploads, the previews and everything else a
// conversation does with files start from its working directory, with its
// symbolic links followed. So a working directory that is a link, or lies
// under one, puts all of that wherever the link leads — and an account's own
// commands can leave a link anywhere in its workspace. A conversation started
// in such a link (POST /api/sessions {"workspace": "link"}), or whose
// directory was replaced by one afterwards, read and wrote other accounts'
// files, every transcript and the server's own configuration.
//
// With accounts the directory is therefore checked with its links followed:
// when a conversation is created (resolveWorkspaceFor), when it is loaded
// (loadSession puts it back at the account's root), each time it is fetched
// for a request (Manager.Get), before each tool call of a run (the gate), and
// by the file tools themselves on every execution, in a subagent's process
// too (tools.FileAccess.Confine). Without accounts nothing is checked: there
// is nobody to keep apart, and a linked project directory is the operator's
// own choice.
//
// The guard still checks a path and then opens it, so a link swapped in
// between the two can win by path. The file tools open beneath a directory
// handle instead, where it cannot (tools/file_ops_held.go), unless
// POGO_FILE_HANDLES=0.

// ErrWorkspaceOutside is what a conversation answers with while its working
// directory leads outside its account's workspace.
var ErrWorkspaceOutside = tools.ErrWorkspaceOutside

// RuleWorkspaceOutside is the rule on the gate_refused event of a tool call
// refused for that reason.
const RuleWorkspaceOutside = "workspace:outside"

// workspaceOutside reports whether this conversation belongs to an account
// and its working directory no longer resolves inside that account's
// workspace.
func (s *Session) workspaceOutside() bool {
	switch {
	case s == nil:
		return false
	case s.owner != nil:
		return !tools.Confined(s.root, s.cwd)
	case s.held != "":
		// An MCP-exported Agent's conversation (exportedAgentRoot).
		return s.mgr == nil || !tools.RealAt(s.mgr.cfg.Cwd, s.held) || !tools.Confined(s.held, s.cwd)
	}
	return false
}

// trunk is the tree this conversation's files are opened beneath where the
// host works from directory handles (tools.FilesIn): what the conversation is
// held to, or without that the workspace root it belongs to.
func (s *Session) trunk() string {
	if s.owner == nil && s.held != "" {
		return s.held
	}
	return s.root
}

// filesAt is the way to the files of dir, this conversation's working
// directory, for the host's own reads and writes (tools.FilesIn): beneath a
// handle on what the conversation is held to,
// its account's workspace or an exported Agent's directory, so that a
// directory swapped for a link after the host checked a path leads nowhere
// outside; by path with POGO_FILE_HANDLES=0. Close it when done.
func (s *Session) filesAt(dir string) *tools.Files {
	return tools.FilesIn(dir, s.trunk(), s.owner != nil || s.held != "")
}

// attachmentMeta is attachmentMetaFor in this conversation's working
// directory.
func (s *Session) attachmentMeta(rel string) (AttachmentMeta, bool) {
	files := s.filesAt(s.cwd)
	defer files.Close()
	return attachmentMetaFor(files, s.cwd, rel)
}

// filesFor is filesAt for a working directory known only by its path, as the
// vision helpers know it. The account's workspace is read off the path: the
// server lays it out as users/<key> or rooms/<key> under its root, and an
// exported Agent's directory as agents/<id>. Without accounts the anchor is
// the server's root.
func (m *Manager) filesFor(cwd string) *tools.Files {
	root := m.cfg.Cwd
	rel, err := filepath.Rel(root, cwd)
	if err != nil || (rel != "." && !filepath.IsLocal(rel)) {
		return tools.FilesIn(cwd, cwd, false)
	}
	if !m.Isolation() {
		return tools.FilesIn(cwd, root, false)
	}
	if parts := strings.Split(rel, string(filepath.Separator)); len(parts) >= 2 && (parts[0] == "users" || parts[0] == "rooms" || parts[0] == "agents") {
		return tools.FilesIn(cwd, filepath.Join(root, parts[0], parts[1]), true)
	}
	return tools.FilesIn(cwd, cwd, false)
}

// heldTo reports whether dir, with its links followed, lies inside what this
// conversation is held to: its account's workspace, or an MCP-exported
// Agent's own directory. A conversation held to nothing passes everything.
func (s *Session) heldTo(dir string) bool {
	switch {
	case s == nil:
		return true
	case s.owner != nil:
		return s.mgr != nil && s.mgr.memoryHeld(s.owner, dir)
	case s.held != "":
		return dir != "" && tools.Confined(s.held, dir)
	}
	return true
}

// heldStore is a memory store without the directories this conversation is
// not held to (heldTo).
func (s *Session) heldStore(store *memory.Store) *memory.Store {
	switch {
	case s == nil || store == nil:
		return store
	case s.owner != nil:
		return s.mgr.heldMemory(s.owner, store)
	case s.held != "":
		return store.Where(s.heldTo)
	}
	return store
}

// workspaceRefusal is the gate's check before every tool call: the reason to
// refuse it, or "".
func (s *Session) workspaceRefusal() string {
	if s.workspaceOutside() {
		return ErrWorkspaceOutside.Error()
	}
	return ""
}

func (s *Session) fullFileAccess() bool {
	return s != nil && s.policy != nil && s.policy.State().Mode == string(ModeAuto)
}

func (s *Session) currentWorkspaceTools() string {
	if s.agent != nil {
		return strings.Join(tools.WorkspaceToolNames(s.agent.Tool), ", ")
	}
	return s.initialWorkspaceTools
}

func (s *Session) fileAccessPrompt() string {
	var b strings.Builder
	fmt.Fprintf(&b, "File access: use paths relative to the current working directory (cwd) %q by default. Use \".\" for cwd. Pass relative paths as given, without prepending cwd or the account root. ", s.cwd)
	if s.fullFileAccess() && s.held == "" {
		fmt.Fprintf(&b, "full access is enabled. The account access boundary %q does not change cwd. Existing tools may reach sibling projects inside it, subject to file protections. ", s.root)
	} else {
		b.WriteString("File tools are limited to the working directory and explicit permitted roots. ")
	}
	names := s.currentWorkspaceTools()
	if names != "" {
		fmt.Fprintf(&b, "\nRegistered file and related tools: %s. Approval mode does not add tools. Use only declared operations. ", names)
	}
	b.WriteString("For attachments use the exact relative path in this session's message, including .pogo/uploads/ or legacy uploads/. A handoff may change the path or ID. Never substitute a sibling file.")
	registered := strings.Split(names, ", ")
	canRead, canList := slices.Contains(registered, "read"), slices.Contains(registered, "ls")
	if slices.Contains(registered, tools.MemorySearchName) && s.mgr != nil && (s.personalAssistant() || !s.mgr.MemoryPaused(s.owner)) {
		b.WriteString(" For earlier decisions or preferences, use memory_search with specific keywords if the listing is insufficient. Check the source and dates before acting. Similar wording alone does not answer a question. ")
	}
	if ws := s.workspaceContext; ws != nil && slices.Contains(registered, tools.WorkspaceInfoName) {
		fmt.Fprintf(&b, "\nWorkspace: %s, role: %s. %s ", ws.Type, ws.Role, tools.WorkspaceGuide)
	}
	if canRead {
		b.WriteString(` For attached text prefer read(attachment_id=...) when supplied. Otherwise use the relative path directly, e.g. read(path=".pogo/uploads/notes.txt").`)
	}
	if slices.Contains(registered, "find") {
		b.WriteString(` To locate a file on disk use find(pattern="name.ext", path=".").`)
	}
	if canList || canRead {
		b.WriteString(" ZIP uploads stay compressed. Keep each .zip in the virtual path and use exact entry names. Never assume an extracted folder exists.")
		if canList {
			b.WriteString(` Browse with ls(path="archive.zip") or ls(path="archive.zip/child.zip").`)
		}
		if canRead {
			b.WriteString(` For text inside a ZIP use read(path="archive.zip/dir/file.txt") or read(path="archive.zip/child.zip/file.txt").`)
		}
	}
	if !slices.Contains(registered, tools.ReportPageName) {
		b.WriteString(" A reports/ directory is optional. Do not assume it exists or look for it in another project.")
	}
	return b.String()
}
