// Package memory is the agent's own notes, carried across sessions.
//
// # What this is, and what it is not
//
// pogo already reads AGENTS.md and CLAUDE.md into the system prompt: project
// conventions, written by a person, read-only. This package is the *writable*
// counterpart — the place the agent records what it worked out, for a future session
// that starts with no memory of this one. Anthropic's framing of the problem is the
// clearest one available: a project staffed by engineers working in shifts, where
// each new engineer arrives knowing nothing about the previous shift.
//
// It is deliberately not a new tool. Anthropic's memory tool is view / create /
// str_replace / insert / delete / rename, which is read, write and edit with
// different names — and their own harness-design guidance says memory, skills and
// programmatic tool calling are all compositions of the bash and text-editor
// primitives. So memory here is a *directory the existing tools can reach*, and it
// costs no extra schema tokens. Tool schemas are the largest fixed per-turn cost in
// this project (roughly 5.8x the system prompt), so a tool that duplicates three
// existing ones would be paid for on every single turn of every session.
//
// # It is the skills mechanism, inverted
//
// skills hands out a prompt string and a set of extra roots, and those roots go to
// read and ls only — a skill is instructions the model must not be able to rewrite.
// Memory is the same shape with the opposite grant: the roots go to read, ls, find,
// grep *and* write, edit. One mechanism, used twice, with the read/write split as
// the only difference. See tools.Options.WriteRoots.
//
// bash is not given the roots because bash never had a path restriction to widen.
// That is worth stating rather than leaving implicit: it means memory is not
// protected from bash, and nothing here pretends otherwise.
//
// # Two layers, and why the project one is off by default
//
// The user layer (~/.pogo/memory) is on. The project layer (<cwd>/.pogo/memory) is
// off unless asked for, and that is the same decision project skills already made,
// for the same reason: a file that changes how the agent behaves must not arrive with
// a `git clone`. Memory is worse than a skill in one specific way — it is presented
// to the model as *its own earlier conclusions*, which is a more credible voice than
// a document handed to it.
//
// The home directory is already as trusted as the binary (see config.FileName and
// CVE-2026-21852 for where that reasoning comes from), so the user layer needs no
// such flag.
//
// # The injection surface is real and it is measured
//
// Everything in these files is untrusted input. Tool output reaches memory, and tool
// output here is the contents of files in a repository — a README can contain a
// sentence addressed to whatever reads it. What memory changes is the *duration*: a
// prompt injection that lands in a session dies with it, and one that lands in a
// memory file is read again by every session afterwards.
//
// The literature on this is consistent and unflattering. Across 24 agent
// configurations, malicious memory persisted in 84.2% of cases and the full
// write-then-act chain succeeded in 50.3% (arXiv 2607.27080). Three injected records
// were enough for an 85.9% tool-hijacking rate, surviving three published defences
// (arXiv 2605.26154). And the failure does not need an attacker at all: routine
// conversation alone substantially corrupts long-term state over time, memory
// artefacts worst (arXiv 2605.06731).
//
// So three properties, each cheap because the mechanism for it already exists here:
//
//   - Contents are declared to be notes rather than instructions, inside a named
//     element, the same way compact.go declares <transcript> to be data. See
//     PromptSection.
//   - Every write is journalled, because write and edit already journal, so a memory
//     change shows up in the web workspace-diff view like any other file change. A
//     memory you can see change is a memory you can undo; the 84.2% figure above is
//     really a statement about how long a bad write survives unnoticed.
//   - The listing carries each file's age, so a note nobody has touched in months is
//     visible as such rather than reading exactly like one written this morning.
//
// The host enforces a per-Agent budget during distillation, consolidation, page
// saves and periodic checks. Old automatic notes are kept in bounded history before
// being trimmed; manual notes and preferences are protected. The write tools still
// do not know which paths are memory. Read truncation and the bounded listing also
// keep a large file or directory from growing the prompt without bound.
package memory

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// DirEnv relocates the user-level memory directory, for tests and for anyone
// keeping it elsewhere. Same shape as POGO_SESSION_DIR and POGO_WORKTREE_DIR.
const DirEnv = "POGO_MEMORY_DIR"

// DirName is the per-project subdirectory, under the same .pogo prefix skills use.
const DirName = "memory"

// Options is what the flags resolved to.
type Options struct {
	// Cwd is the session's working directory, for the project layer.
	Cwd string
	// User enables ~/.pogo/memory. On by default; -no-memory clears it.
	User bool
	// Project enables <cwd>/.pogo/memory. Off by default; -project-memory sets it.
	//
	// Off because memory arrives with a checkout and speaks to the model in the most
	// credible voice it has: its own. See the package comment.
	Project bool
}

// Store is one session's memory: the roots the tools may write, and the listing
// that goes in the prompt.
type Store struct {
	// dirs are the enabled roots in precedence order, user first.
	dirs []dir
	// describe, when set, gives the one-line summary the listing shows for a
	// note (dir is the root, rel the note's path in it), or "" for none. The
	// host sets it to summaries a person reviewed: the directory is writable
	// by every session, so its own text is not trusted into every prompt.
	describe func(dir, rel string) string
	// preference marks host-verified preference notes. They remain readable,
	// but are counted separately from the ordinary notes on the memory page.
	preference func(dir, rel string) bool
	// outside marks notes written by a run that had read content from outside
	// the conversation and not checked since (Note.ExternalInput): the listing
	// says so beside them.
	outside func(dir, rel string) bool
}

// WithDescriptions returns a copy of the Store whose listing carries the
// summaries describe gives. The receiver is not mutated.
func (s *Store) WithDescriptions(describe func(dir, rel string) string) *Store {
	if s == nil {
		return nil
	}
	out := *s
	out.dirs = append([]dir(nil), s.dirs...)
	out.describe = describe
	return &out
}

// WithPreferences labels the host's active, verified preference notes without
// trusting a file name or its writable frontmatter to make that claim.
func (s *Store) WithPreferences(preference func(dir, rel string) bool) *Store {
	if s == nil {
		return nil
	}
	out := *s
	out.dirs = append([]dir(nil), s.dirs...)
	out.preference = preference
	return &out
}

// WithOutside returns a copy of the Store whose listing marks the notes
// outside reports as written after outside content and not checked since.
// The receiver is not mutated.
func (s *Store) WithOutside(outside func(dir, rel string) bool) *Store {
	if s == nil {
		return nil
	}
	out := *s
	out.dirs = append([]dir(nil), s.dirs...)
	out.outside = outside
	return &out
}

// Refresh lists the same configured roots again without creating directories
// or adding another scope. A failed root loses its old listing: stale paths must
// not survive a deletion or a directory that is no longer safe to open.
func (s *Store) Refresh() (*Store, []string) {
	if s == nil {
		return nil, nil
	}
	out := *s
	out.dirs = make([]dir, 0, len(s.dirs))
	var diags []string
	for _, d := range s.dirs {
		unlock := LockNoteRoot(d.path)
		files, err := listForScope(d.path, d.scope)
		unlock()
		if err != nil {
			diags = append(diags, fmt.Sprintf("memory: cannot list %s: %v", d.path, err))
		}
		out.dirs = append(out.dirs, dir{path: d.path, scope: d.scope, label: d.label, files: files})
	}
	return &out, diags
}

// The scope names the layer a directory belongs to, so the listing can say
// which is which. A note in the repository and a note in the home directory
// carry different weight, and a model deciding whether to trust one should be
// told which it is reading. ScopeAgent is the web server's per-Agent layer:
// one directory per Agent definition, shared by that Agent's sessions.
// ScopeGlobal is another conversation's memory that this one may read and not
// change: another Agent's, or that of the account's conversations without an
// Agent, listed only where the account lets its Agents read each other's
// memory (WithGlobal).
const (
	ScopeUser    = "user"
	ScopeProject = "project"
	ScopeAgent   = "agent"
	ScopeGlobal  = "global"
)

type dir struct {
	path  string
	scope string
	// label says whose memory a ScopeGlobal directory is, for the listing.
	label string
	files []file
}

type file struct {
	rel   string
	size  int64
	mtime time.Time
}

// Load resolves the enabled directories, creating them when absent, and lists what
// is in them.
//
// Creating rather than skipping is deliberate and has a concrete cause:
// tools.CanonicalRoots drops a root that does not exist, on the reasonable grounds
// that a missing directory cannot grant anything. Applied here that would mean the
// agent has nowhere to write on a fresh install and no way to make one, because the
// only place it could create it is the place it is not allowed to reach. The SDK
// reference implementations of Anthropic's memory tool create the root before the
// model's first call for the same reason.
//
// Diagnostics are returned rather than printed, like skills.Load: in -mode json
// nothing may reach stdout.
func Load(o Options) (*Store, []string) {
	var diags []string
	s := &Store{}

	// 0o700 on the user directory, not 0o755. Notes accumulate whatever the agent
	// found worth keeping — paths, hostnames, the shape of a private codebase — and
	// there is no reason for another account on the machine to read them.
	if o.User {
		if path, err := UserDir(); err != nil {
			diags = append(diags, fmt.Sprintf("memory: no home directory, skipping user memory: %v", err))
		} else {
			s.add(path, ScopeUser, &diags)
		}
	}
	if o.Project && o.Cwd != "" {
		s.add(filepath.Join(o.Cwd, ".pogo", DirName), ScopeProject, &diags)
	}
	return s, diags
}

// LoadAgent resolves one Agent definition's own memory directory: the project
// convention applied to the Agent's workspace tree, so every session of that
// Agent shares it. Loaded fresh per session build rather than cached, so a
// note another session wrote a minute ago is listed.
func LoadAgent(workspace string) (*Store, []string) {
	var diags []string
	s := &Store{}
	if workspace == "" {
		return s, diags
	}
	s.add(ProjectDir(workspace), ScopeAgent, &diags)
	return s, diags
}

// add creates and lists one root. Failures degrade to a diagnostic rather than
// an error: a session with no memory is the behaviour that existed before this
// package, so the honest degradation is to carry on without it and say so —
// the same rule checkpointing follows: the failure mode is "unavailable",
// never "blocked".
func (s *Store) add(path, scope string, diags *[]string) {
	if err := MakeDir(path); err != nil {
		*diags = append(*diags, fmt.Sprintf("memory: %s is unusable, continuing without it: %v", path, err))
		return
	}
	files, err := listForScope(path, scope)
	if err != nil {
		*diags = append(*diags, fmt.Sprintf("memory: cannot list %s: %v", path, err))
		return
	}
	s.dirs = append(s.dirs, dir{path: path, scope: scope, files: files})
}

// Combine returns a Store whose directories are this Store's followed by the
// others', so a session can carry more than one layer at once — an Agent's own
// notes ahead of the owner-wide ones. The receiver is not mutated.
func (s *Store) Combine(others ...*Store) *Store {
	out := &Store{dirs: append([]dir(nil), s.dirs...), describe: s.describe, preference: s.preference}
	for _, o := range others {
		if o == nil {
			continue
		}
		out.dirs = append(out.dirs, o.dirs...)
	}
	return out
}

// Where returns a Store with only the directories keep accepts, in the same
// order. The receiver is not mutated. It is how a host that holds a
// conversation to one account's workspace leaves out a directory that no
// longer is inside it (web: Manager.heldMemory).
func (s *Store) Where(keep func(dir string) bool) *Store {
	if s == nil {
		return nil
	}
	out := &Store{describe: s.describe, preference: s.preference}
	for _, d := range s.dirs {
		if keep(d.path) {
			out.dirs = append(out.dirs, d)
		}
	}
	return out
}

// UserDir is the user-level memory directory.
func UserDir() (string, error) {
	if p := strings.TrimSpace(os.Getenv(DirEnv)); p != "" {
		return filepath.Abs(p)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".pogo", DirName), nil
}

// ProjectDir is where -project-memory looks.
func ProjectDir(cwd string) string { return filepath.Join(cwd, ".pogo", DirName) }

// Roots are the directories the file tools may read *and write*.
//
// The same slice goes to tools.Options.WriteRoots, which grants it to write and edit
// as well as the read-only four. That is the one difference from skills.Roots, and it
// is the whole point of the package.
//
// Another conversation's memory (ScopeGlobal) is never among them: it is read,
// never written, from here.
func (s *Store) Roots() []string {
	if s == nil {
		return nil
	}
	out := make([]string, 0, len(s.dirs))
	for _, d := range s.dirs {
		if d.scope == ScopeGlobal {
			continue
		}
		out = append(out, d.path)
	}
	return out
}

// GlobalDir is another conversation's memory directory, and whose it is in
// words for the listing: another Agent's, or the account's conversations
// without one.
type GlobalDir struct {
	Path  string
	Label string
}

// WithGlobal returns a copy of the Store with other conversations' memory
// appended after its own, for reading (ScopeGlobal): the listing an Agent
// gets where its account lets Agents read each other's memory. A directory
// that is not there, or is a symbolic link, is passed over rather than made:
// it is somebody else's, and what is not there has nothing to read.
func (s *Store) WithGlobal(dirs []GlobalDir) (*Store, []string) {
	out := &Store{}
	if s != nil {
		*out = *s
		out.dirs = append([]dir(nil), s.dirs...)
	}
	var diags []string
	for _, g := range dirs {
		if g.Path == "" || !filepath.IsAbs(g.Path) {
			continue
		}
		if info, err := os.Lstat(g.Path); err != nil || !info.IsDir() {
			continue
		}
		unlock := LockNoteRoot(g.Path)
		files, err := listForScope(g.Path, ScopeGlobal)
		unlock()
		if err != nil {
			diags = append(diags, fmt.Sprintf("memory: cannot list %s: %v", g.Path, err))
			continue
		}
		out.dirs = append(out.dirs, dir{path: g.Path, scope: ScopeGlobal, label: g.Label, files: files})
	}
	return out, diags
}

// Dirs are the enabled directories, for -memory to report.
func (s *Store) Dirs() []string { return s.Roots() }

// Empty reports whether there is nothing recorded anywhere.
//
// Used to decide whether the prompt gets a section at all: an empty memory produces
// no section, so a user who never uses this feature pays nothing for it — not even
// the two sentences of protocol. Same rule skills follows.
func (s *Store) Empty() bool {
	if s == nil {
		return true
	}
	for _, d := range s.dirs {
		if len(d.files) > 0 {
			return false
		}
	}
	return true
}

// Count is how many files are recorded, for diagnostics.
func (s *Store) Count() int {
	n := 0
	if s == nil {
		return 0
	}
	for _, d := range s.dirs {
		n += len(d.files)
	}
	return n
}

// maxListDepth bounds how deep the listing walks.
//
// Two levels, matching the documented behaviour of Anthropic's memory view command,
// so a memory directory organised for one harness reads the same in the other. Deeper
// nesting is not forbidden on disk — read and ls reach it — it is only absent from
// the prompt listing, which is a summary and not an index.
const maxListDepth = 2

// The web Agent index and its management page describe the same readable notes:
// top-level managed Markdown notes, excluding links, invalid types and oversized
// files. Another conversation's memory read from here is listed the same way.
// The CLI's user/project layers retain their established two-level view.
func listForScope(root, scope string) ([]file, error) {
	if scope != ScopeAgent && scope != ScopeGlobal {
		return list(root)
	}
	notes, err := ListNotes(root)
	if err != nil {
		return nil, err
	}
	out := make([]file, 0, len(notes))
	for _, n := range notes {
		out = append(out, file{rel: n.Path, size: n.SizeBytes, mtime: n.Modified})
	}
	sortFiles(out)
	return out, nil
}

// maxListFiles and maxListBytes bound the listing, which is in *every* prompt.
//
// Two limits rather than one because they fail differently: a hundred tiny notes and
// three notes with enormous paths are both ways to make this section large, and only
// one of them is caught by counting. Past either limit the remainder is reported as a
// count — "and 40 more" is short, honest, and tells the model to ls if it cares.
const (
	maxListFiles = 40
	// 6 KiB since the listing can carry a reviewed one-line summary per note:
	// a summary is what lets a model pick the note to read without opening
	// every file (Anthropic's agent memory work keeps a small index in every
	// session for the same reason).
	maxListBytes = 6144
)

// list walks a memory directory, newest first.
//
// Newest first because the listing is truncated, so the order decides what survives
// truncation, and a note written today is more likely to matter than one from six
// months ago. It is also the order that makes the age column worth having.
func list(root string) ([]file, error) {
	handle, err := OpenDir(root)
	if err != nil {
		return nil, err
	}
	defer handle.Close()
	var out []file
	// Walked beneath the directory's handle (OpenDir), as filepath.WalkDir
	// walks a path: links are reported, never followed.
	err = fs.WalkDir(handle.FS(), ".", func(slashed string, d fs.DirEntry, err error) error {
		if err != nil {
			// A single unreadable entry must not lose the rest of the listing.
			return nil
		}
		rel := filepath.FromSlash(slashed)
		if rel == "." {
			return nil
		}
		depth := len(strings.Split(rel, string(filepath.Separator)))
		if d.IsDir() {
			// Dotfile directories are skipped whole. Nothing writes one here, so its
			// presence means something else put it there.
			if strings.HasPrefix(d.Name(), ".") || depth >= maxListDepth {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasPrefix(d.Name(), ".") {
			return nil
		}
		info, statErr := d.Info()
		if statErr != nil {
			return nil
		}
		out = append(out, file{rel: filepath.ToSlash(rel), size: info.Size(), mtime: info.ModTime()})
		return nil
	})
	if err != nil {
		return nil, err
	}
	sortFiles(out)
	return out, nil
}

func sortFiles(out []file) {
	sort.Slice(out, func(i, j int) bool {
		if !out[i].mtime.Equal(out[j].mtime) {
			return out[i].mtime.After(out[j].mtime)
		}
		// Ties broken by name so the listing is stable, which matters more than it
		// looks: the listing is part of the cached prompt prefix, and an unstable
		// order would invalidate the cache on every turn for no reason.
		return out[i].rel < out[j].rel
	})
}

// humanSize formats a byte count the way Anthropic's memory view does, so the two
// listings are comparable at a glance.
func humanSize(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1fM", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1fK", float64(n)/(1<<10))
	default:
		return fmt.Sprintf("%dB", n)
	}
}

// age formats how long ago a note was written.
//
// Coarse on purpose, and rounded down to a unit rather than given as a timestamp.
// Two reasons, and the second is the load-bearing one:
//
//   - "4mo" answers the question a reader has ("is this still true?") without them
//     having to subtract dates.
//   - A timestamp, or an age in minutes, would change on every turn, and this text
//     sits in the cached prompt prefix. A field that changes every turn invalidates
//     the cache every turn — the same trap the context-clearing placeholders avoid by
//     being a pure function of their input, with no clock in them. Days are the
//     finest unit that is stable across a session.
func age(mtime, now time.Time) string {
	d := now.Sub(mtime)
	switch {
	case d < 24*time.Hour:
		return "today"
	case d < 48*time.Hour:
		return "1d"
	case d < 30*24*time.Hour:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	case d < 365*24*time.Hour:
		return fmt.Sprintf("%dmo", int(d.Hours()/24/30))
	default:
		return fmt.Sprintf("%dy", int(d.Hours()/24/365))
	}
}

// OpenDir opens a memory directory: every read and write of its notes goes
// through the handle it returns. MakeDir creates one. By path, unless the host
// replaces them: the web host opens a directory beneath the handle of the
// account workspace that holds it, so that one swapped for a link after the
// host checked it leads nowhere outside (web: memoryDirs).
var (
	OpenDir = os.OpenRoot
	MakeDir = func(dir string) error { return os.MkdirAll(dir, 0o700) }
)

// readDir is os.ReadDir through OpenDir.
func readDir(dir string) ([]os.DirEntry, error) {
	handle, err := OpenDir(dir)
	if err != nil {
		return nil, err
	}
	defer handle.Close()
	f, err := handle.Open(".")
	if err != nil {
		return nil, err
	}
	defer f.Close()
	entries, err := f.ReadDir(-1)
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	return entries, err
}
