package tools

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
)

// CommandScope is a trusted caller's per-session OS boundary. It must never be
// populated from model arguments. ReadRoots lists individual, operator-managed
// built-in skill directories, not arbitrary filesystem roots or user manifests.
// Network is opt-in. Interactive is only for a dedicated PTY owned by this
// session; it preserves that PTY's controlling session instead of detaching it.
type CommandScope struct {
	Cwd         string
	ReadRoots   []string
	Network     bool
	Interactive bool
	// Limits, when set, are what the command may take of the machine: the
	// supervisor is bound in and started first (command_limits.go). Set by
	// the callers that run a model's commands; a person's terminal has none.
	Limits CommandLimits
	// Egress is the host path of the egress proxy's socket
	// (EgressProxySocket). Set, and Network false, the boundary reaches the
	// outside only through that proxy, which connects to the hosts on its
	// allowlist and never to a non-public address (egress_proxy.go).
	Egress string
	// ReadOnlyRoots are trusted data directories exposed without write access.
	// Unlike ReadRoots they are not skill bundles. A transform may expose the
	// source workspace read-only while its Cwd is a writable staging directory.
	ReadOnlyRoots []string
	// ReadOnlyWorkspace is used by explicitly read-only command executors.
	ReadOnlyWorkspace bool
	// ProtectedFiles are existing managed document paths inside Cwd. Their
	// ancestor directories are pinned before each file is mounted read-only, so
	// a command cannot replace the original path by renaming its parent.
	ProtectedFiles []string
	// ProtectionManifest is a host-owned JSON manifest. Its private host roots
	// are mounted read-only even in legacy workspaces containing session state.
	// It is read
	// afresh for each command and may be inherited by child agent processes;
	// model arguments must never select or replace it.
	ProtectionManifest string
	// ProtectedFilesFunc supplies live host registry facts without scanning the
	// workspace. It supplements, rather than replaces, manifest protection.
	ProtectedFilesFunc func() ([]string, error)
	// Home, when set, is a host directory bound writable at its own path and
	// used as HOME and for the XDG directories, so tool caches and dot files
	// persist between commands without landing in the workspace. Unset, HOME
	// is the workspace (a room's arrangement).
	Home string
	// Tmp, when set, is a host directory bound writable at /tmp, so a file left
	// there survives into the next command. Unset, /tmp is a fresh tmpfs per
	// command.
	Tmp string
	// WideCwd and Wide widen the writable root while Wide reports true: the
	// account workspace that holds Cwd, for a conversation in full access,
	// where the file tools reach it too. Commands still start in Cwd.
	WideCwd string
	Wide    func() bool `json:"-"`
	// SpillToHost keeps long command output in the session's own spill
	// directory instead of a file in the workspace.
	SpillToHost bool
	// CanEscalate lets a command ask, through bash's escalate argument, to
	// run with the network and with the account workspace (WideCwd) writable.
	// Approval follows the conversation's policy (web/policy.go). Other
	// accounts and the server's own files stay outside even then.
	CanEscalate bool
	// Pinned are directories inside the workspace that the host trusts by
	// their path after the command is gone (the memory directories the next
	// conversation's file tools are handed as writable roots). A command must
	// not be able to put something else under such a path: each is mounted
	// at its own path, and so is every directory between the workspace and
	// it, and a mount point can be neither renamed nor removed. What is in
	// them stays as writable as the workspace. One that is missing, is a
	// symbolic link or lies behind one cannot be held this way and is left
	// as it is (scopedPinnedDirs). PinnedFunc, when set, supplies the list
	// afresh for each command.
	Pinned     []string
	PinnedFunc func() []string `json:"-"`
	// Fence keeps commands out of other conversations' memory, as the file
	// tools are kept out (MemoryFence), asked afresh for each command: a
	// hidden directory is an empty read-only one inside the boundary, a
	// read-only one is mounted read-only. Only real directories inside the
	// workspace are held this way (scopedPinnedDirs); what is outside it is
	// not in the boundary to begin with. A command may not start inside a
	// hidden directory.
	Fence func() MemoryFence `json:"-"`
}

// maxPinnedDirs bounds how many directories one command pins: each is an
// argument to bubblewrap, with its parents.
const maxPinnedDirs = 256

var errPinnedDirLimit = fmt.Errorf("command refused: more than %d protected directories in this workspace. Select a narrower workspace", maxPinnedDirs)

func (s *CommandScope) pinnedDirs() []string {
	if s.PinnedFunc != nil {
		return s.PinnedFunc()
	}
	return s.Pinned
}

// scopedPinnedDirs keeps, of the directories a scope asks to pin, those a
// command could replace and a mount can hold: strictly inside the writable
// root, there now, and a real directory with nothing but real directories
// between the root and it. A symbolic link cannot be pinned: mounting over
// one holds what it points at, not the name, and what it points at outside
// the workspace is not in the boundary to begin with. Count only actual
// mounts: a narrow workspace need not mount any of its siblings. A partial
// list would silently leave some of the workspace unprotected.
func scopedPinnedDirs(root string, dirs []string) ([]string, error) {
	seen := map[string]bool{}
	var out []string
	for _, given := range dirs {
		if !filepath.IsAbs(given) || strings.ContainsRune(given, 0) {
			continue
		}
		dir := filepath.Clean(given)
		if dir == root || !scopeWithin(root, dir) || seen[dir] {
			continue
		}
		held := true
		for p := dir; p != root; p = filepath.Dir(p) {
			if info, err := os.Lstat(p); err != nil || !info.IsDir() {
				held = false
				break
			}
		}
		if held {
			if len(out) == maxPinnedDirs {
				return nil, errPinnedDirLimit
			}
			seen[dir] = true
			out = append(out, dir)
		}
	}
	return out, nil
}

// EnvCommandProtectionManifest is set only by a trusted Web host when spawning
// its agent tree. It is not a grant: it adds read-only mounts to CommandScope.
const EnvCommandProtectionManifest = "POGO_COMMAND_PROTECTION_MANIFEST"

// CommandProtectionManifest is an atomic host-owned snapshot of managed paths.
// An empty paths array is valid; a missing or malformed manifest fails closed.
type CommandProtectionManifest struct {
	Schema       int      `json:"schema"`
	Paths        []string `json:"paths"`
	PrivateRoots []string `json:"private_roots,omitempty"`
}

var ErrScopedCommandUnavailable = errors.New("per-session command isolation requires Linux and working bubblewrap with private PID/proc namespaces")

type commandScopeSpec struct {
	cwd, workdir     string
	readRoots        []string
	readOnlyRoots    []string
	protectedFiles   []string
	protectedParents []string
	privateRoots     []string
	// metadata are the workspace's repository hooks and configuration and
	// its instruction files, bound read-only over the writable workspace.
	metadata          []string
	home, tmp         string
	readOnlyWorkspace bool
	network           bool
	interactive       bool
	// egress: behind the egress proxy; the command's proxy variables and
	// the bridge's socket are set after the environment is filtered.
	egress bool
	env    []string
	// fenceHidden and fenceReadOnly are CommandScope.Fence's directories
	// inside the workspace: masked, and mounted read-only.
	fenceHidden, fenceReadOnly []string
}

type scopeBind struct{ source, target string }

const scopedCommandPath = "/opt/venv/bin:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"

func scopeWithin(root, candidate string) bool {
	rel, err := filepath.Rel(root, candidate)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

// Reject aliases instead of silently granting a different host directory. The
// sandbox mount tree then protects later symlinks created *inside* the workspace:
// their outside targets simply do not exist in that namespace.
func scopedCanonicalDir(value string) (string, error) {
	if value == "" || value != strings.TrimSpace(value) || !filepath.IsAbs(value) || strings.ContainsRune(value, 0) {
		return "", errors.New("command scope requires an absolute directory")
	}
	abs := filepath.Clean(value)
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", errors.New("command scope directory is unavailable")
	}
	if filepath.Clean(real) != abs {
		return "", errors.New("command scope directory must not traverse a symlink")
	}
	info, err := os.Stat(real)
	if err != nil || !info.IsDir() {
		return "", errors.New("command scope target must be a directory")
	}
	if filepath.Dir(real) == real {
		return "", errors.New("filesystem root cannot be a command scope")
	}
	return real, nil
}

func scopedReservedRoot(value string) bool {
	// These are Linux namespace destinations, so POSIX semantics are deliberate.
	p := filepath.ToSlash(value)
	for _, root := range []string{"/usr", "/bin", "/sbin", "/lib", "/lib64", "/etc", "/proc", "/dev", "/sys", "/opt/venv"} {
		if p == root || strings.HasPrefix(p, root+"/") {
			return true
		}
	}
	return p == "/home" || p == "/root" || p == "/tmp" || p == "/run" || p == "/var" || p == "/opt"
}

func normalizedCommandScope(scope *CommandScope, workdir string) (commandScopeSpec, error) {
	var out commandScopeSpec
	if scope == nil {
		return out, errors.New("command scope is required")
	}
	base, err := scopedCanonicalDir(scope.Cwd)
	if err != nil {
		return out, err
	}
	if scopedReservedRoot(base) {
		return out, errors.New("runtime or system directory cannot be a session workspace")
	}
	if home, err := os.UserHomeDir(); err == nil && filepath.Clean(home) == base {
		return out, errors.New("host home cannot be a session workspace")
	}
	root := base
	if scope.WideCwd != "" && scope.Wide != nil && scope.Wide() {
		// The widened root holds the workspace and is held to the same
		// rules; one that fails them leaves the narrow root in place.
		if wide, err := scopedCanonicalDir(scope.WideCwd); err == nil && !scopedReservedRoot(wide) && scopeWithin(wide, base) {
			if home, err := os.UserHomeDir(); err != nil || (filepath.Clean(home) != wide && !scopeWithin(wide, filepath.Clean(home))) {
				root = wide
			}
		}
	}
	dir := workdir
	if dir == "" {
		dir = base
	} else if !filepath.IsAbs(dir) {
		dir = filepath.Join(base, dir)
	}
	if !scopeWithin(root, filepath.Clean(dir)) {
		return out, errors.New("command workdir is outside the session workspace")
	}
	dir, err = scopedCanonicalDir(dir)
	if err != nil || !scopeWithin(root, dir) {
		return out, errors.New("command workdir must be a real directory inside the session workspace")
	}
	out = commandScopeSpec{cwd: root, workdir: dir, network: scope.Network, interactive: scope.Interactive}
	out.readOnlyWorkspace = scope.ReadOnlyWorkspace
	for _, private := range []struct {
		given string
		dest  *string
		what  string
	}{{scope.Home, &out.home, "home"}, {scope.Tmp, &out.tmp, "temporary directory"}} {
		if private.given == "" {
			continue
		}
		dir, err := scopedCanonicalDir(private.given)
		if err != nil || scopedReservedRoot(dir) || scopeWithin(dir, root) || scopeWithin(root, dir) {
			return out, fmt.Errorf("the session's private %s must be its own directory outside the workspace", private.what)
		}
		if home, err := os.UserHomeDir(); err == nil && scopeWithin(dir, filepath.Clean(home)) {
			return out, fmt.Errorf("the session's private %s cannot contain the host home", private.what)
		}
		*private.dest = dir
	}
	for _, given := range scope.ReadOnlyRoots {
		shared, err := scopedCanonicalDir(given)
		if err != nil || scopedReservedRoot(shared) {
			return out, errors.New("read-only data root must be a canonical data directory")
		}
		out.readOnlyRoots = append(out.readOnlyRoots, shared)
	}
	protected := append([]string(nil), scope.ProtectedFiles...)
	if scope.ProtectionManifest != "" {
		manifest, err := readCommandProtectionManifest(scope.ProtectionManifest)
		if err != nil {
			return out, err
		}
		protected = append(protected, manifest.Paths...)
		out.privateRoots, err = commandProtectionPrivateRoots(scope.ProtectionManifest, manifest)
		if err != nil {
			return out, err
		}
	}
	if scope.ProtectedFilesFunc != nil {
		paths, err := scope.ProtectedFilesFunc()
		if err != nil {
			return out, errors.New("managed document protection is temporarily unavailable")
		}
		protected = append(protected, paths...)
	}
	if err := normalizeProtectedFiles(&out, protected); err != nil {
		return out, err
	}
	if len(scope.ReadRoots) > 64 {
		return out, errors.New("too many shared built-in skill directories")
	}
	for _, given := range scope.ReadRoots {
		shared, err := scopedCanonicalDir(given)
		if err != nil {
			return out, errors.New("shared built-in skill directory must be canonical")
		}
		components := strings.Split(filepath.ToSlash(shared), "/")
		for i, component := range components {
			// .pogo/skills/<name> is a skill the operator installed; the rest of
			// .pogo is agent state.
			installed := component == ".pogo" && i+1 < len(components) && components[i+1] == "skills"
			if (component == ".pogo" && !installed) || component == "transcripts" || component == "workspaces" {
				return out, errors.New("private agent state cannot be a shared skill directory")
			}
		}
		if scopedReservedRoot(shared) || scopeWithin(shared, root) || scopeWithin(root, shared) {
			return out, errors.New("shared skill directory overlaps a private or system root")
		}
		marker, err := os.Lstat(filepath.Join(shared, "SKILL.md"))
		if err != nil || !marker.Mode().IsRegular() {
			return out, errors.New("shared read root must be an individual built-in skill directory")
		}
		for _, previous := range out.readRoots {
			if scopeWithin(previous, shared) || scopeWithin(shared, previous) {
				return out, errors.New("shared skill directories must not overlap")
			}
		}
		out.readRoots = append(out.readRoots, shared)
	}
	// Other conversations' memory (CommandScope.Fence).
	if scope.Fence != nil {
		fence := scope.Fence().canonical()
		out.fenceHidden, err = scopedPinnedDirs(root, fence.Hidden)
		if err != nil {
			return out, err
		}
		out.fenceReadOnly, err = scopedPinnedDirs(root, fence.ReadOnly)
		if err != nil {
			return out, err
		}
		if len(out.fenceHidden)+len(out.fenceReadOnly) > maxPinnedDirs {
			return out, errPinnedDirLimit
		}
		for _, hidden := range fence.Hidden {
			if scopeWithin(hidden, dir) {
				return out, errors.New("command workdir is inside another conversation's memory directory")
			}
		}
	}
	// Private roots add write protection to an existing grant; they are not
	// new read grants. In particular a global SessionDir from a manifest must
	// never expose other conversations to a private CommandScope.
	out.privateRoots = scopedVisiblePrivateRoots(out)
	if !out.readOnlyWorkspace {
		meta, err := scopedWorkspaceMetadata(root, dir)
		if err != nil {
			return out, err
		}
		out.metadata = meta
	}
	parentSet := map[string]bool{}
	for _, parent := range out.protectedParents {
		parentSet[parent] = true
	}
	// Pin every directory between the workspace and a protected entry: a
	// mount point cannot be renamed, so `mv .git elsewhere` cannot carry the
	// read-only hooks away and leave a writable copy in their place.
	for _, entry := range out.metadata {
		for parent := filepath.Dir(entry); parent != root && scopeWithin(root, parent); parent = filepath.Dir(parent) {
			parentSet[parent] = true
		}
	}
	for _, private := range out.privateRoots {
		if scopeWithin(root, private) {
			for parent := filepath.Dir(private); parent != root && scopeWithin(root, parent); parent = filepath.Dir(parent) {
				parentSet[parent] = true
			}
		}
	}
	// What the scope asks to pin (CommandScope.Pinned) is held the same way,
	// the directory itself included. A read-only workspace needs none.
	if !out.readOnlyWorkspace {
		pinned, err := scopedPinnedDirs(root, scope.pinnedDirs())
		if err != nil {
			return out, err
		}
		for _, dir := range pinned {
			for p := dir; p != root && scopeWithin(root, p); p = filepath.Dir(p) {
				parentSet[p] = true
			}
		}
	}
	out.protectedParents = nil
	for parent := range parentSet {
		out.protectedParents = append(out.protectedParents, parent)
	}
	sortProtectionParents(out.protectedParents)
	return out, nil
}

// scopedWorkspaceMetadata lists what a command in the workspace must not
// change because something outside the command runs it or reads it later: the
// hooks and configuration of every repository within three levels of the
// workspace and of the workdir (submodules' included), and the instruction
// files the host reads into the next conversation's prompt. It is the same
// list the generic sandbox protects (sandboxDenyPaths), with two additions
// that list cannot make: a repository without a hooks directory gets an empty
// one first, so a command cannot create it, and hooks or configuration that
// are a symbolic link stop the command, since binding over a link would
// protect whatever it points at instead.
//
// Scanned per command: a repository the previous command created is one whose
// hooks the next could poison.
func scopedWorkspaceMetadata(root, workdir string) ([]string, error) {
	gitDirs := findGitDirs(root, 3)
	if workdir != root {
		gitDirs = append(gitDirs, findGitDirs(workdir, 3)...)
	}
	seen := map[string]bool{}
	var out []string
	add := func(p string, linkIsError bool) error {
		if seen[p] {
			return nil
		}
		info, err := os.Lstat(p)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return errors.New("repository metadata is unavailable")
		}
		if info.Mode()&os.ModeSymlink != 0 {
			if !linkIsError {
				return nil
			}
			rel, _ := filepath.Rel(root, p)
			return fmt.Errorf("%s is a symbolic link; commands do not run while a repository's hooks or configuration point somewhere else", filepath.ToSlash(rel))
		}
		seen[p] = true
		out = append(out, p)
		return nil
	}
	for _, dir := range []string{root, workdir} {
		for _, f := range promptFiles {
			if err := add(filepath.Join(dir, f), false); err != nil {
				return nil, err
			}
		}
	}
	for _, g := range gitDirs {
		hooks := filepath.Join(g, "hooks")
		if _, err := os.Lstat(hooks); errors.Is(err, os.ErrNotExist) {
			if head, err := os.Lstat(filepath.Join(g, "HEAD")); err == nil && head.Mode().IsRegular() {
				_ = os.Mkdir(hooks, 0o755)
			}
		}
		for _, name := range []string{"hooks", "config", "config.worktree"} {
			if err := add(filepath.Join(g, name), true); err != nil {
				return nil, err
			}
		}
	}
	sort.Strings(out)
	return out, nil
}

func scopedVisiblePrivateRoots(spec commandScopeSpec) []string {
	visible := append(append([]string{spec.cwd}, spec.readRoots...), spec.readOnlyRoots...)
	seen := map[string]bool{}
	var roots []string
	for _, private := range spec.privateRoots {
		for _, granted := range visible {
			intersection := ""
			if scopeWithin(granted, private) {
				intersection = private
			} else if scopeWithin(private, granted) {
				// Only the authorized descendant is visible. Mounting its
				// global private ancestor would widen the session's reads.
				intersection = granted
			}
			if intersection != "" && !seen[intersection] {
				seen[intersection] = true
				roots = append(roots, intersection)
			}
		}
	}
	sortProtectionParents(roots)
	return roots
}

func readCommandProtectionManifest(filename string) (CommandProtectionManifest, error) {
	var manifest CommandProtectionManifest
	if _, blocked := invalidCommandProtectionManifests.Load(filepath.Clean(filename)); blocked {
		return manifest, errors.New("managed document protection is unavailable; retry document registration before executing tools")
	}
	if !filepath.IsAbs(filename) {
		return manifest, errors.New("managed document manifest must be an absolute host path")
	}
	real, err := filepath.EvalSymlinks(filename)
	if err != nil || filepath.Clean(real) != filepath.Clean(filename) {
		return manifest, errors.New("managed document manifest is unavailable")
	}
	f, err := os.Open(real)
	if err != nil {
		return manifest, errors.New("managed document manifest is unavailable")
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > 1<<20 {
		return manifest, errors.New("managed document manifest is invalid")
	}
	d := json.NewDecoder(io.LimitReader(f, (1<<20)+1))
	d.DisallowUnknownFields()
	if d.Decode(&manifest) != nil || manifest.Schema != 1 || d.Decode(new(any)) != io.EOF {
		return manifest, errors.New("managed document manifest is invalid")
	}
	return manifest, nil
}

func commandProtectionPrivateRoots(filename string, manifest CommandProtectionManifest) ([]string, error) {
	seen := map[string]bool{}
	var roots []string
	for _, given := range append(append([]string(nil), manifest.PrivateRoots...), filepath.Dir(filename)) {
		root, err := scopedCanonicalDir(given)
		if err != nil || scopedReservedRoot(root) {
			return nil, errors.New("managed document private root is unavailable or invalid")
		}
		if !seen[root] {
			seen[root] = true
			roots = append(roots, root)
		}
	}
	sortProtectionParents(roots)
	return roots, nil
}

func normalizeProtectedFiles(spec *commandScopeSpec, paths []string) error {
	seen, parents := map[string]bool{}, map[string]bool{}
	for _, given := range paths {
		if !filepath.IsAbs(given) || strings.ContainsRune(given, 0) {
			return errors.New("managed document path is invalid")
		}
		file := filepath.Clean(given)
		// A shared owner manifest may also contain a sibling agent workspace.
		// Such paths are already absent from this namespace and add no grant.
		if !scopeWithin(spec.cwd, file) || seen[file] {
			continue
		}
		real, err := filepath.EvalSymlinks(file)
		if errors.Is(err, os.ErrNotExist) {
			// Keep the host registration, but there is no inode to mount in
			// this command. A later command protects it if it reappears. File
			// tools still reject direct writes by its registered pathname.
			continue
		}
		if err != nil || filepath.Clean(real) != file {
			return errors.New("managed document path is unavailable or aliased")
		}
		info, err := os.Lstat(file)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil || !info.Mode().IsRegular() {
			return errors.New("managed document must be a regular file")
		}
		// An existing hard link would expose the same inode through an
		// unprotected name. Do not pretend a path mount protects that alias.
		stat := reflect.Indirect(reflect.ValueOf(info.Sys()))
		if stat.IsValid() && stat.Kind() == reflect.Struct {
			links := stat.FieldByName("Nlink")
			if links.IsValid() && links.CanUint() && links.Uint() > 1 {
				return errors.New("managed document has hard-link aliases; use docs_office transform on a standalone document instead of overwriting the original")
			}
		}
		seen[file] = true
		spec.protectedFiles = append(spec.protectedFiles, file)
		for parent := filepath.Dir(file); parent != spec.cwd && scopeWithin(spec.cwd, parent); parent = filepath.Dir(parent) {
			parents[parent] = true
		}
	}
	for parent := range parents {
		spec.protectedParents = append(spec.protectedParents, parent)
	}
	sort.Slice(spec.protectedParents, func(i, j int) bool {
		left, right := spec.protectedParents[i], spec.protectedParents[j]
		if len(left) == len(right) {
			return left < right
		}
		return len(left) < len(right)
	})
	sort.Strings(spec.protectedFiles)
	return nil
}

// Apply the same environment to the bwrap launcher and the inner command.
// PATH/HOME/XDG/TMP are fixed, so shell startup and Python cannot load global
// user settings or inherited injection variables. No process-global mutation.
func scopedEnvironment(env []string, home string) []string {
	values := map[string]string{
		"PATH": scopedCommandPath, "HOME": home, "TMPDIR": "/tmp", "TMP": "/tmp", "TEMP": "/tmp",
		"XDG_CONFIG_HOME": path.Join(filepath.ToSlash(home), ".config"),
		"XDG_CACHE_HOME":  path.Join(filepath.ToSlash(home), ".cache"),
		"XDG_DATA_HOME":   path.Join(filepath.ToSlash(home), ".local/share"),
		"XDG_STATE_HOME":  path.Join(filepath.ToSlash(home), ".local/state"),
		"XDG_RUNTIME_DIR": "/run/user", "LANG": "C.UTF-8", "TERM": "xterm-256color",
		"USER": "pogo", "LOGNAME": "pogo", "SHELL": "/bin/bash", "PYTHONDONTWRITEBYTECODE": "1",
	}
	for _, entry := range commandReadEnv() {
		name, value, _ := strings.Cut(entry, "=")
		values[name] = value
	}
	// The deployment's own tool chains name their variables in
	// POGO_SANDBOX_ENV (JAVA_HOME, CAPA_RULES); they pass here as they do
	// into the generic sandbox. Never anything this function sets itself.
	extra := map[string]bool{}
	for _, name := range strings.Split(os.Getenv(EnvSandboxEnvPass), ",") {
		if name = strings.TrimSpace(name); name != "" {
			extra[name] = true
		}
	}
	for _, entry := range env {
		name, value, ok := strings.Cut(entry, "=")
		if !ok || strings.ContainsAny(value, "\x00\r\n") {
			continue
		}
		switch {
		case name == "LANG" || name == "LC_ALL" || name == "LC_CTYPE" || name == "TERM" || name == "COLORTERM" || name == "TZ":
			if len(value) <= 256 {
				values[name] = value
			}
		case extra[name] && len(value) <= 4096:
			if _, fixed := values[name]; !fixed {
				values[name] = value
			}
		}
	}
	names := make([]string, 0, len(values))
	for name := range values {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]string, 0, len(values))
	for _, name := range names {
		out = append(out, name+"="+values[name])
	}
	return out
}

// Bubblewrap starts with an empty mount root; no bind of /, /home, /proc or
// parent workspace directories is ever added. Returned argv excludes bwrap.
func scopedBwrapArgs(spec commandScopeSpec, binds []scopeBind, argv []string) []string {
	a := []string{"--unshare-user", "--unshare-pid", "--unshare-ipc", "--unshare-uts", "--unshare-cgroup-try",
		"--die-with-parent", "--cap-drop", "ALL", "--clearenv"}
	if !spec.interactive {
		a = append(a, "--new-session")
	}
	if !spec.network {
		a = append(a, "--unshare-net")
	}
	a = append(a, "--dev", "/dev", "--proc", "/proc")
	if spec.tmp != "" {
		a = append(a, "--bind", spec.tmp, "/tmp")
	} else {
		a = append(a, "--tmpfs", "/tmp")
	}
	a = append(a, "--tmpfs", "/run", "--dir", "/run/user")
	parents := func(target string) {
		var dirs []string
		for p := path.Dir(target); p != "/" && p != "."; p = path.Dir(p) {
			dirs = append(dirs, p)
		}
		for i := len(dirs) - 1; i >= 0; i-- {
			a = append(a, "--dir", dirs[i])
		}
	}
	for _, bind := range binds {
		parents(bind.target)
		a = append(a, "--ro-bind", bind.source, bind.target)
	}
	for _, shared := range spec.readRoots {
		parents(shared)
		a = append(a, "--ro-bind", shared, shared)
	}
	for _, shared := range spec.readOnlyRoots {
		parents(shared)
		a = append(a, "--ro-bind", shared, shared)
	}
	parents(spec.cwd)
	mode := "--bind"
	if spec.readOnlyWorkspace {
		mode = "--ro-bind"
	}
	a = append(a, mode, spec.cwd, spec.cwd)
	for _, parent := range spec.protectedParents {
		a = append(a, mode, parent, parent)
	}
	for _, file := range spec.protectedFiles {
		a = append(a, "--ro-bind", file, file)
	}
	for _, entry := range spec.metadata {
		a = append(a, "--ro-bind", entry, entry)
	}
	for _, private := range scopedVisiblePrivateRoots(spec) {
		parents(private)
		a = append(a, "--ro-bind", private, private)
	}
	// Other conversations' memory: an empty directory that cannot be written
	// in, or the notes read-only (CommandScope.Fence). Each is a mount point
	// afterwards, so it can be neither removed nor renamed.
	for _, hidden := range spec.fenceHidden {
		a = append(a, "--tmpfs", hidden, "--remount-ro", hidden)
	}
	for _, shared := range spec.fenceReadOnly {
		a = append(a, "--ro-bind", shared, shared)
	}
	if spec.home != "" {
		parents(spec.home)
		a = append(a, "--bind", spec.home, spec.home)
	}
	environment := scopedEnvironment(spec.env, spec.homeDir())
	if spec.egress {
		environment = append(environment, egressEnvironment()...)
	}
	for _, entry := range environment {
		name, value, _ := strings.Cut(entry, "=")
		a = append(a, "--setenv", name, value)
	}
	a = append(a, "--chdir", spec.workdir, "--remount-ro", "/", "--")
	return append(a, argv...)
}

func scopeError(err error) error { return fmt.Errorf("session command isolation: %w", err) }

// commandReadEnv is what every command the bash tool runs gets on top of its
// environment, so that looking does not write. GIT_OPTIONAL_LOCKS=0: without
// it git status rewrites .git/index to refresh its cache of file times, as a
// side effect of reporting — a file changed by a command the read-only table
// passes, and a lock taken in a repository the user may be working in at the
// same moment. Git's own name for the case is "processes running in the
// background".
func commandReadEnv() []string { return []string{"GIT_OPTIONAL_LOCKS=0"} }

// scopeSystemFiles are the entries of /etc a boundary shows, read-only, when
// the host has them. None of them holds an account, a key or a credential.
// All but two are the same on every installation of the distribution. The
// two that are this deployment's own are hosts and resolv.conf: in a
// container they carry the names of the services beside it and the address
// of its DNS server. Names cannot be looked up without them, and a command
// with the network on reaches those addresses anyway, so showing them adds
// nothing it could not find; with the network off they are names it cannot
// reach. What the entries are for:
//
//   - the loader and name lookups: ld.so.cache, nsswitch.conf, hosts,
//     resolv.conf, gai.conf, services, protocols;
//   - time: localtime, timezone (the zone data is under /usr);
//   - TLS: ssl/certs, ssl/openssl.cnf;
//   - which system this is: os-release, debian_version, lsb-release —
//     installers and scripts choose packages and binaries by them;
//   - alternatives: on Debian and Ubuntu awk, which, nc and pager are links
//     through /etc/alternatives, and do not exist without it;
//   - fonts, mime.types, and inputrc (the terminal's key bindings).
//
// /etc/passwd and /etc/group are not here: a boundary gets a one-line
// stand-in for each (scopePasswdGroup).
var scopeSystemFiles = []string{
	"/etc/ld.so.cache", "/etc/nsswitch.conf", "/etc/hosts", "/etc/resolv.conf", "/etc/gai.conf",
	"/etc/services", "/etc/protocols",
	"/etc/localtime", "/etc/timezone",
	"/etc/ssl/certs", "/etc/ssl/openssl.cnf",
	"/etc/os-release", "/etc/debian_version", "/etc/lsb-release",
	"/etc/alternatives",
	"/etc/fonts", "/etc/mime.types", "/etc/inputrc",
}

// scopePasswdGroup is what a boundary shows as /etc/passwd and /etc/group:
// one line each, for the user its commands run as — under the name USER
// carries inside (pogo), with the boundary's home, so a program that asks the
// account database for the home directory gets the same answer as $HOME.
// None of the host's accounts. (Files that root owns outside show as the
// overflow id inside a user namespace, so a line for root would name
// nothing.)
func scopePasswdGroup(uid, gid int, home string) (passwd, group string) {
	name := "pogo"
	if uid == 0 {
		name = "root"
	}
	return fmt.Sprintf("%s:x:%d:%d::%s:/bin/bash\n", name, uid, gid, home), fmt.Sprintf("%s:x:%d:\n", name, gid)
}

// homeDir is HOME inside the scope: the private home, or the workspace.
func (s commandScopeSpec) homeDir() string {
	if s.home != "" {
		return s.home
	}
	return s.cwd
}

// EnvCommandScope carries a conversation's command scope to its subagent
// processes. Set only by the parent when it spawns a child, like
// EnvCommandProtectionManifest; a top-level process ignores it.
const EnvCommandScope = "POGO_COMMAND_SCOPE"

type commandScopeWire struct {
	Cwd           string   `json:"cwd"`
	ReadRoots     []string `json:"read_roots,omitempty"`
	ReadOnlyRoots []string `json:"read_only_roots,omitempty"`
	Network       bool     `json:"network,omitempty"`
	Home          string   `json:"home,omitempty"`
	Tmp           string   `json:"tmp,omitempty"`
	SpillToHost   bool     `json:"spill_to_host,omitempty"`
	Egress        string   `json:"egress,omitempty"`
	Pinned        []string `json:"pinned,omitempty"`
	// MemoryFence is CommandScope.Fence as it stood when the child started.
	MemoryFence *MemoryFence `json:"memory_fence,omitempty"`
}

// CommandScopeEnv encodes a scope for EnvCommandScope. The widening for full
// access is not carried: a child's commands keep the conversation's own
// workspace.
func CommandScopeEnv(scope *CommandScope) string {
	if scope == nil {
		return ""
	}
	raw, _ := json.Marshal(commandScopeWire{
		Cwd: scope.Cwd, ReadRoots: scope.ReadRoots, ReadOnlyRoots: scope.ReadOnlyRoots, Network: scope.Network,
		Home: scope.Home, Tmp: scope.Tmp, SpillToHost: scope.SpillToHost, Egress: scope.Egress,
		// As the list stands now: the function does not travel.
		Pinned:      scope.pinnedDirs(),
		MemoryFence: scope.fenceSnapshot(),
	})
	return string(raw)
}

// NoCommandScope is the scope of a conversation that may run no commands at
// all: a host that owes its conversations a boundary and cannot build one
// (web/room_shell.go). Nothing can be wrapped in it. A registry built with it
// has no shell and none of the commands a skill's manifest declares, and it
// travels to subagent processes like any scope, so theirs have none either.
// Each call returns its own value: callers set fields on the scope they hold.
func NoCommandScope() *CommandScope { return &CommandScope{} }

// Refuses reports a scope no command can run in: NoCommandScope, or one that
// did not survive the trip to a subagent process
// (CommandScopeFromEnvironment).
func (s *CommandScope) Refuses() bool { return s != nil && strings.TrimSpace(s.Cwd) == "" }

// CommandScopeFromEnvironment is the scope a subagent's parent handed it, or
// nil when there is none. A value that does not decode yields a scope that
// refuses every command rather than none at all: a child that was meant to be
// confined must not fall back to the generic sandbox.
func CommandScopeFromEnvironment() *CommandScope {
	raw := os.Getenv(EnvCommandScope)
	if raw == "" {
		return nil
	}
	var w commandScopeWire
	if err := json.Unmarshal([]byte(raw), &w); err != nil || w.Cwd == "" {
		return &CommandScope{}
	}
	scope := &CommandScope{Cwd: w.Cwd, ReadRoots: w.ReadRoots, ReadOnlyRoots: w.ReadOnlyRoots, Network: w.Network,
		Home: w.Home, Tmp: w.Tmp, SpillToHost: w.SpillToHost, Egress: w.Egress, Pinned: w.Pinned}
	if w.MemoryFence != nil {
		fence := *w.MemoryFence
		scope.Fence = func() MemoryFence { return fence }
	}
	return scope
}

// fenceSnapshot is the scope's memory fence now, for a child's environment;
// nil when there is none.
func (s *CommandScope) fenceSnapshot() *MemoryFence {
	if s == nil || s.Fence == nil {
		return nil
	}
	fence := s.Fence().canonical()
	if fence.empty() {
		return nil
	}
	return &fence
}

// EnvSandboxSystemDirs names extra program directories a deployment installs
// outside /usr (an analysis suite under /opt), os.PathListSeparator
// separated. The per-session boundary mounts them read-only like /usr; a
// declared tool or command that needs one fails without it.
const EnvSandboxSystemDirs = "POGO_SANDBOX_SYSTEM_DIRS"

// ScopeSystemDirs are the EnvSandboxSystemDirs entries the boundary accepts:
// absolute existing directories, not the root, and neither holding nor inside
// the host home.
func ScopeSystemDirs() []string {
	home, _ := os.UserHomeDir()
	var out []string
	for _, dir := range filepath.SplitList(os.Getenv(EnvSandboxSystemDirs)) {
		dir = strings.TrimSpace(dir)
		if dir == "" || !filepath.IsAbs(dir) {
			continue
		}
		dir = filepath.Clean(dir)
		if filepath.Dir(dir) == dir {
			continue
		}
		if home != "" && (scopeWithin(dir, filepath.Clean(home)) || scopeWithin(filepath.Clean(home), dir)) {
			continue
		}
		if info, err := os.Stat(dir); err != nil || !info.IsDir() {
			continue
		}
		out = append(out, dir)
	}
	return out
}
