package web

// A group conversation's shell.
//
// An ordinary conversation's Bash runs in the generic sandbox: the whole host
// filesystem visible read-only, the configured roots writable (see
// docs/multiuser.md, "Process boundary still requiring work"). In a private
// conversation that exposes the host to its owner. In a room it exposes the
// host to every member, and the per-call approval does not help: the driver
// who approves a command may be the one who wrote it to read another
// account's directory.
//
// So a room's commands run inside the strict per-session boundary,
// tools.CommandScope (bubblewrap with private mount, PID and proc
// namespaces): the room's workspace is the only writable directory, the
// built-in skill directories are readable, the runtime directories are there,
// and nothing else of the host's data is. Where that boundary is not
// available (not Linux, no bubblewrap) a room gets no shell at all: the tool
// is left out of the room's selection, so the model is not offered it. There
// is no weaker fallback, here or in WrapScopedCommand.
//
// A room's subagents run as separate processes that do not carry the
// boundary, so they get no shell either; they keep the file tools, which are
// held to the workspace by their own rules.
//
// The plan, with the defaults taken and their alternatives, is item one of
// docs/group-chat-phase4.md.

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/yosukeno/pogo/identity"
	"github.com/yosukeno/pogo/tools"
)

// roomShellScopeFunc builds a room's command boundary; tests replace it to
// stand in for a host that has (or lacks) bubblewrap.
var roomShellScopeFunc = roomShellScope

// roomShellScope is the boundary a room's commands run in, checked against
// this host before it is handed out: a scope WrapScopedCommand cannot apply
// here (not Linux, no bubblewrap, a directory it refuses) is reported as an
// error, and the room goes without a shell.
func roomShellScope(cwd string, readRoots []string) (*tools.CommandScope, error) {
	scope := &tools.CommandScope{Cwd: cwd, ReadRoots: roomSkillDirs(readRoots), Network: true}
	probe := exec.Command("true")
	probe.Dir = cwd
	if err := tools.WrapScopedCommand(probe, scope); err != nil {
		return nil, err
	}
	return scope, nil
}

// roomSkillDirs narrows the session's read roots to what a strict scope
// accepts: individual skill directories, each with its SKILL.md. A root that
// holds several skills is expanded one level; anything else (the deployment's
// extra data roots) stays out of a room's shell, though the file tools still
// read it.
func roomSkillDirs(roots []string) []string {
	var out []string
	add := func(dir string) {
		if info, err := os.Lstat(filepath.Join(dir, "SKILL.md")); err == nil && info.Mode().IsRegular() && !slices.Contains(out, dir) {
			out = append(out, dir)
		}
	}
	for _, root := range roots {
		if info, err := os.Lstat(filepath.Join(root, "SKILL.md")); err == nil && info.Mode().IsRegular() {
			add(root)
			continue
		}
		entries, err := os.ReadDir(root)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() {
				add(filepath.Join(root, e.Name()))
			}
		}
	}
	// A scope takes at most 64, and refuses overlapping ones: a skill nested
	// inside another is dropped in favour of the outer one, which already
	// shows it.
	sort.Strings(out)
	var kept []string
	for _, dir := range out {
		nested := false
		for _, outer := range kept {
			if within(outer, dir) {
				nested = true
				break
			}
		}
		if !nested {
			kept = append(kept, dir)
		}
		if len(kept) == 64 {
			break
		}
	}
	return kept
}

// within reports whether path lies strictly inside root.
func within(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

// roomWithoutShell reports whether sid is a group conversation that has no
// shell on this host, for the listings that say what a conversation can do.
// A conversation not in memory is judged by the platform alone.
func (s *Server) roomWithoutShell(sid string) bool {
	if sess := s.mgr.loadedSession(sid); sess != nil {
		return sess.roomNoShell
	}
	if _, ok := s.roomOf(sid); ok {
		return runtime.GOOS != "linux"
	}
	return false
}

// isShellTool names the shell and its inventory and task tools.
func isShellTool(name string) bool {
	return name == "bash" || name == tools.ShellDescribeName || name == tools.ShellTaskName || name == tools.ShellTasksName || name == tools.ShellOutputName || name == tools.ShellStopName
}

// withoutShell is a native-tool selection like the one given minus the
// shell. Nil, the legacy "everything", becomes every built-in but the shell;
// the shell's own task tools follow it out (tools.BuiltinSelected).
func withoutShell(selection *[]string) *[]string {
	var names []string
	if selection == nil {
		for name := range tools.BuiltinNameSet() {
			names = append(names, name)
		}
		sort.Strings(names)
	} else {
		names = slices.Clone(*selection)
	}
	names = slices.DeleteFunc(names, func(name string) bool { return name == "bash" })
	if names == nil {
		names = []string{}
	}
	return &names
}

// EnvSandboxScope chooses the command boundary of an ordinary conversation on
// Linux. "session" (the default) gives each conversation the strict
// per-session scope a room has: only its workspace, the skills it may read,
// and a private home and /tmp of its account are mounted. "shared" goes back
// to the generic sandbox, where the whole filesystem is visible read-only and
// HOME is writable — on a multi-user instance that lets one account's
// commands read another's files and the server's keys
// (docs/sandbox-escape-experiment.md). Set "shared" only on a single-user
// instance whose commands need the server's own HOME (its SSH keys, git and
// package-manager credentials, tool settings) or files outside the workspace,
// or to rule the scope out while diagnosing a regression.
const EnvSandboxScope = "POGO_SANDBOX_SCOPE"

// runtimeGOOS is runtime.GOOS, named so the platform check reads as one.
const runtimeGOOS = runtime.GOOS

// sessionShellScopeFunc builds an ordinary conversation's command boundary;
// tests replace it.
var sessionShellScopeFunc = (*Manager).sessionShellScope

// Isolation states of an ordinary conversation's commands, as GET
// /api/sandbox reports them.
const (
	// IsolationSession: each conversation's commands in their own boundary.
	IsolationSession = "session"
	// IsolationShared: the generic sandbox, by the operator's choice
	// (POGO_SANDBOX_SCOPE=shared). Conversations are not kept apart.
	IsolationShared = "shared"
	// IsolationNone: no per-session isolation — the sandbox is off, or the
	// boundary cannot be applied on this single-account host.
	IsolationNone = "none"
	// IsolationNoCommands: the boundary cannot be applied on this
	// multi-account host, so conversations have no commands and no terminal.
	IsolationNoCommands = "no_commands"
)

var scopeProbe struct {
	once sync.Once
	err  error
}

// sessionScopeProbe runs one command inside a throwaway scope, once per
// process, to learn whether this host can apply the boundary at all: wrapping
// alone only finds bubblewrap, while namespaces the container refuses show up
// only when something runs.
func sessionScopeProbe() error {
	scopeProbe.once.Do(func() {
		dir, err := os.MkdirTemp("", "pogo-scope-probe-")
		if err != nil {
			scopeProbe.err = err
			return
		}
		defer os.RemoveAll(dir)
		if dir, err = filepath.EvalSymlinks(dir); err != nil {
			scopeProbe.err = err
			return
		}
		cmd := exec.Command("true")
		cmd.Dir = dir
		if err := tools.WrapScopedCommand(cmd, &tools.CommandScope{Cwd: dir}); err != nil {
			scopeProbe.err = err
			return
		}
		if out, err := cmd.CombinedOutput(); err != nil {
			scopeProbe.err = fmt.Errorf("%v: %s", err, strings.TrimSpace(string(out)))
		}
	})
	return scopeProbe.err
}

// isolationState is how this host keeps ordinary conversations' commands
// apart, and why when it does not; "" off Linux, where there is no boundary to
// speak of.
func (m *Manager) isolationState() (state, reason string) {
	if runtimeGOOS != "linux" {
		return "", ""
	}
	if strings.EqualFold(strings.TrimSpace(os.Getenv(EnvSandboxScope)), "shared") {
		return IsolationShared, EnvSandboxScope + "=shared"
	}
	if tools.InitSandbox().Mode == tools.SandboxOff {
		return IsolationNone, "the sandbox is off"
	}
	why := ""
	if err := sessionScopeProbe(); err != nil {
		why = err.Error()
	} else {
		why = workspaceRootAlias(m.cfg.Cwd)
	}
	if why == "" {
		return IsolationSession, ""
	}
	if m.Isolation() {
		return IsolationNoCommands, why
	}
	return IsolationNone, why
}

// workspaceRootAlias says why the server's workspace root keeps every
// conversation out of the boundary, "" when it does not: a path that goes
// through a symbolic link, which the boundary refuses for each directory
// under it (tools' scopedCanonicalDir), so that every conversation ends where
// scopeUnavailable puts one. The host can build the boundary, so without this
// the start-up line and the settings page said each conversation had its own.
// The operator sets this path and the fix is theirs.
func workspaceRootAlias(root string) string {
	if strings.TrimSpace(root) == "" {
		return ""
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return ""
	}
	real, err := filepath.EvalSymlinks(abs)
	if err != nil || real == abs {
		return ""
	}
	return fmt.Sprintf("the workspace root %s goes through a symbolic link (to %s), which the boundary refuses for every conversation under it; "+
		"configure %s as the workspace, or mount the disk at %s", abs, real, real, abs)
}

// reportIsolation says at startup, on Linux, when conversations' commands are
// not kept apart.
func (m *Manager) reportIsolation() {
	switch state, reason := m.isolationState(); state {
	case IsolationNoCommands:
		fmt.Fprintf(os.Stderr, "pogo: per-session command isolation is unavailable on this host (%s); "+
			"this instance has several accounts, so conversations get no command tool and no terminal until it is fixed\n", reason)
	case IsolationNone:
		fmt.Fprintf(os.Stderr, "pogo: NO ISOLATION between conversations' commands (%s); "+
			"they run in the shared sandbox, or unconfined if that is off too\n", reason)
	case IsolationShared:
		fmt.Fprintf(os.Stderr, "pogo: conversations' commands share one sandbox (%s): no isolation between conversations\n", reason)
	}
}

// sessionShellScope is the strict boundary for an ordinary conversation's
// commands. Nil keeps the generic sandbox: off Linux, when the operator
// turned the sandbox off or chose the shared boundary, and on a
// single-account host that cannot apply the boundary. On a multi-account host
// that cannot apply it, noShell is true: the conversation gets no commands at
// all rather than commands that could reach other accounts' files.
//
// The network follows the deployment's sandbox setting, as it did under the
// generic sandbox. Home and Tmp are the account's own, outside every
// workspace, so caches and temporary files persist between commands.
func (m *Manager) sessionShellScope(cwd, root string, readRoots []string, owner *identity.Scope) (scope *tools.CommandScope, noShell bool) {
	if runtimeGOOS != "linux" || strings.EqualFold(strings.TrimSpace(os.Getenv(EnvSandboxScope)), "shared") {
		return nil, false
	}
	policy := tools.InitSandbox()
	if policy.Mode == tools.SandboxOff {
		return nil, false
	}
	if err := sessionScopeProbe(); err != nil {
		// The host cannot build the boundary at all: said at start-up and on
		// the settings page (isolationState), not once per conversation.
		return nil, m.Isolation()
	}
	home, tmp, err := m.sandboxDirs(owner)
	if err != nil {
		return m.scopeUnavailable(cwd, err)
	}
	scope = &tools.CommandScope{
		Cwd: cwd, ReadRoots: scopeReadRoots(roomSkillDirs(readRoots), cwd), ReadOnlyRoots: scopeDataRoots(m.cfg.ReadRoots, cwd),
		Network: policy.Net, Home: home, Tmp: tmp, SpillToHost: true, WideCwd: root, CanEscalate: true,
	}
	// Behind the egress proxy when the operator turned it on and it runs:
	// no network of the boundary's own, the allowed hosts through the proxy.
	// That is a boundary the default mode does not ask about again (policy.go,
	// SetBoundary gets Network). When it cannot start, the network stays as
	// POGO_SANDBOX_NET says, and the default mode asks.
	if tools.EgressProxyEnabled() {
		if socket, err := tools.EgressProxySocket(); err == nil {
			scope.Network, scope.Egress = false, socket
		} else if _, said := scopeRefusals.LoadOrStore("egress", struct{}{}); !said {
			fmt.Fprintf(scopeLog, "pogo: %s=1 but the egress proxy could not start (%v); commands keep %s's network and the default mode asks about them\n",
				tools.EnvEgressProxy, err, tools.EnvSandboxNet)
		}
	}
	// This workspace in particular: a directory the scope refuses (the host
	// home, a system directory) is as unavailable as no bubblewrap.
	probe := exec.Command("true")
	probe.Dir = cwd
	if err := tools.WrapScopedCommand(probe, scope); err != nil {
		return m.scopeUnavailable(cwd, err)
	}
	// Attach live memory pins after the host probe, alongside the per-command
	// memory fence (manager.go). A workspace with too many protected paths must
	// refuse the command, never trigger the single-user shared sandbox fallback.
	if owner == nil {
		scope.PinnedFunc = func() []string { return append(m.cfg.Memory.Roots(), memoryPins(root)...) }
	}
	return scope, false
}

// scopeLog is where scopeUnavailable writes; tests replace it.
var scopeLog io.Writer = os.Stderr

// scopeRefusals holds the lines scopeUnavailable has written, so that each is
// written once.
var scopeRefusals sync.Map

// scopeUnavailable is what a conversation gets when this host can build the
// boundary and this conversation's own directories cannot be put in one: its
// workspace is a path the boundary refuses (one that goes through a symlink,
// the server's home, a system directory), or its account's private home and
// /tmp could not be made. The answer is the one sessionShellScope gives for a
// host without the boundary — no commands where there are several accounts,
// the shared sandbox where there is one — and the reason is said, once per
// workspace.
//
// It has to be said here because nothing else can say it. The start-up line
// and the settings page speak for the host (isolationState), and for the host
// the answer is that the boundary works. Without this line a conversation on
// a multi-account host had no shell and no word why, and on a single-account
// host its commands ran in the shared sandbox while the settings page said
// each conversation had its own boundary. A data directory reached through a
// symlink does that to every conversation of an instance.
func (m *Manager) scopeUnavailable(cwd string, err error) (*tools.CommandScope, bool) {
	noCommands := m.Isolation()
	consequence := "commands there run in the shared sandbox, not in a boundary of their own"
	if noCommands {
		consequence = "this instance has several accounts, so conversations there get no command tool and no terminal"
	}
	line := fmt.Sprintf("pogo: the per-session command boundary cannot be applied to %s (%v); %s", cwd, err, consequence)
	if _, said := scopeRefusals.LoadOrStore(line, struct{}{}); !said {
		fmt.Fprintln(scopeLog, line)
	}
	return nil, noCommands
}

// scopeReadRoots drops skill directories a scope would refuse alongside this
// workspace: one that holds it or sits inside it.
func scopeReadRoots(dirs []string, cwd string) []string {
	var out []string
	for _, dir := range dirs {
		if !within(dir, cwd) && !within(cwd, dir) && dir != cwd {
			out = append(out, dir)
		}
	}
	return out
}

// scopeDataRoots are the deployment's extra readable roots (POGO_READ_ROOTS)
// that a scope can mount read-only: existing directories with no link on the
// way, apart from the workspace. The file tools read them already.
func scopeDataRoots(roots []string, cwd string) []string {
	var out []string
	for _, root := range roots {
		abs, err := filepath.Abs(root)
		if err != nil {
			continue
		}
		real, err := filepath.EvalSymlinks(abs)
		if err != nil || filepath.Clean(real) != filepath.Clean(abs) {
			continue
		}
		if info, err := os.Stat(real); err != nil || !info.IsDir() {
			continue
		}
		if real == cwd || within(real, cwd) || within(cwd, real) || slices.Contains(out, real) {
			continue
		}
		out = append(out, real)
	}
	return out
}

// sandboxDirs are an account's private home and temporary directory for its
// commands: the home under the session directory, so tool caches survive a
// restart; /tmp under the host's temporary directory, so it is cleared with
// it. Both are created on first use, 0700, and returned without links so the
// scope accepts them.
func (m *Manager) sandboxDirs(owner *identity.Scope) (home, tmp string, err error) {
	sum := sha256.Sum256([]byte(sessionResultOwnerKey(owner)))
	key := hex.EncodeToString(sum[:8])
	home = filepath.Join(m.cfg.SessionDir, "sandbox", key, "home")
	tmp = filepath.Join(os.TempDir(), "pogo-scope", key)
	for _, dir := range []string{home, tmp} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return "", "", err
		}
	}
	if home, err = filepath.EvalSymlinks(home); err != nil {
		return "", "", err
	}
	if tmp, err = filepath.EvalSymlinks(tmp); err != nil {
		return "", "", err
	}
	seedSandboxGitIdentity(home)
	return home, tmp, nil
}

// seedGitIdentitySource reads the server's own git configuration. A variable
// so that a test can act between seedSandboxGitIdentity's look and its write.
var seedGitIdentitySource = func() ([]byte, error) {
	serverHome, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	return os.ReadFile(filepath.Join(serverHome, ".gitconfig"))
}

// seedSandboxGitIdentity gives a new private home the server's git identity,
// and nothing else from its git configuration: commits made by commands keep
// the author they had under the shared sandbox, while credential helpers,
// includes and hooks settings stay with the server.
func seedSandboxGitIdentity(home string) {
	target := filepath.Join(home, ".gitconfig")
	if _, err := os.Lstat(target); err == nil {
		return
	}
	raw, err := seedGitIdentitySource()
	if err != nil {
		return
	}
	var name, email string
	section := ""
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "[") {
			section = strings.ToLower(strings.Trim(line, "[] \t"))
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok || section != "user" {
			continue
		}
		value = strings.Trim(strings.TrimSpace(value), `"`)
		if strings.ContainsAny(value, "\n\r[]\\") {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(key)) {
		case "name":
			name = value
		case "email":
			email = value
		}
	}
	if name == "" && email == "" {
		return
	}
	var b strings.Builder
	b.WriteString("[user]\n")
	if name != "" {
		b.WriteString("\tname = " + name + "\n")
	}
	if email != "" {
		b.WriteString("\temail = " + email + "\n")
	}
	// Created, never opened: the home is writable by the account's commands,
	// and a link put under this name after the look above would have the
	// server write through it. O_EXCL does not follow one and fails on it.
	f, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return
	}
	_, _ = f.WriteString(b.String())
	_ = f.Close()
}
