package webunit

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// The files of a package that are the platform's own.
const (
	ManifestFile   = "pogo-web.json"
	ReadmeFile     = "README.md"
	EnvExampleFile = ".env.example"
	OriginFile     = ".pogo/origin.json"
)

// Hash names a file's content: its SHA-256.
type Hash [sha256.Size]byte

func (h Hash) String() string { return hex.EncodeToString(h[:]) }

// File is one file of a version. Time is when it was last changed, to the
// second: a build needs real times (Maven skips a resource whose time is the
// epoch), and it takes no part in what makes two versions the same.
type File struct {
	Path string
	Hash Hash
	Size int64
	Exec bool
	Text bool
	Time time.Time
}

// Tree is a version's files, sorted by path, no path twice.
type Tree []File

func (t Tree) sort() Tree {
	sort.Slice(t, func(i, j int) bool { return t[i].Path < t[j].Path })
	return t
}

// Find returns the file at a path.
func (t Tree) Find(name string) (File, bool) {
	i, ok := slices.BinarySearchFunc(t, name, func(f File, name string) int { return strings.Compare(f.Path, name) })
	if !ok {
		return File{}, false
	}
	return t[i], true
}

// Bytes is how much the files hold together.
func (t Tree) Bytes() int64 {
	var total int64
	for _, f := range t {
		total += f.Size
	}
	return total
}

// Digest is what a version's content is checked by: every path with its size,
// its SHA-256 and whether it is executable, in order of path.
func (t Tree) Digest() string {
	sum := sha256.New()
	for _, f := range t {
		exec := 0
		if f.Exec {
			exec = 1
		}
		fmt.Fprintf(sum, "%s\x00%d\x00%s\x00%d\n", f.Path, f.Size, f.Hash, exec)
	}
	return hex.EncodeToString(sum.Sum(nil))
}

// With is the tree with files put in, replacing those at the same paths, and
// paths taken out.
func (t Tree) With(put []File, remove ...string) Tree {
	drop := map[string]bool{}
	for _, name := range remove {
		drop[name] = true
	}
	for _, f := range put {
		drop[f.Path] = true
	}
	out := make(Tree, 0, len(t)+len(put))
	for _, f := range t {
		if !drop[f.Path] {
			out = append(out, f)
		}
	}
	return append(out, put...).sort()
}

// Change statuses, in the words the workspace's own list of changes uses.
const (
	Added    = "added"
	Modified = "modified"
	Deleted  = "deleted"
)

// Change is one file that two trees do not agree on. Old is nil for one that
// was added, New for one that was deleted.
type Change struct {
	Path   string
	Status string
	Old    *File
	New    *File
}

// Compare lists what is different in next, by path. A file that only became
// executable, or stopped being, is modified; one that only has another time is
// the same.
func Compare(base, next Tree) []Change {
	changes := []Change{}
	i, j := 0, 0
	for i < len(base) || j < len(next) {
		switch {
		case j == len(next) || i < len(base) && base[i].Path < next[j].Path:
			old := base[i]
			changes = append(changes, Change{Path: old.Path, Status: Deleted, Old: &old})
			i++
		case i == len(base) || next[j].Path < base[i].Path:
			added := next[j]
			changes = append(changes, Change{Path: added.Path, Status: Added, New: &added})
			j++
		default:
			old, now := base[i], next[j]
			if old.Hash != now.Hash || old.Exec != now.Exec {
				changes = append(changes, Change{Path: now.Path, Status: Modified, Old: &old, New: &now})
			}
			i, j = i+1, j+1
		}
	}
	return changes
}

const (
	maxPathBytes      = 1024
	maxComponentBytes = 240
)

// checkPath makes a path of a package into the one it is stored under, or says
// why it cannot be. A path must be relative, stay inside the project and be
// the same on every system.
func checkPath(name string) (string, *Problem) {
	refuse := func(code, why string) (string, *Problem) {
		return "", &Problem{Code: code, File: showName(name), Message: why}
	}
	switch {
	case name == "":
		return refuse("PATH_INVALID", "an entry has no name")
	case !utf8.ValidString(name):
		return refuse("PATH_INVALID", "the file name is not valid text")
	case strings.IndexFunc(name, unicode.IsControl) >= 0 || strings.ContainsRune(name, ' ') || strings.ContainsRune(name, ' '):
		return refuse("PATH_INVALID", "the file name contains control characters")
	case strings.Contains(name, "\\"):
		return refuse("PATH_INVALID", "the path is written with backslashes; use forward slashes")
	case strings.HasPrefix(name, "/"):
		return refuse("PATH_ABSOLUTE", "the path is absolute")
	case len(name) >= 2 && name[1] == ':' && (name[0] >= 'a' && name[0] <= 'z' || name[0] >= 'A' && name[0] <= 'Z'):
		return refuse("PATH_ABSOLUTE", "the path names a drive")
	}
	for _, part := range strings.Split(name, "/") {
		if part == ".." {
			return refuse("PATH_OUTSIDE", "the path leads outside the project with ..")
		}
		if len(part) > maxComponentBytes {
			return refuse("PATH_TOO_LONG", "a part of the path is too long")
		}
	}
	// One spelling of a letter with a mark: a Mac writes it as two characters
	// where everybody else writes one, and the name would come back changed.
	clean := norm.NFC.String(path.Clean(strings.TrimSuffix(name, "/")))
	if len(clean) > maxPathBytes {
		return refuse("PATH_TOO_LONG", "the path is too long")
	}
	return clean, nil
}

// showName is a name of a package as it can be shown and logged: of bounded
// length, and on one line whatever it holds.
func showName(name string) string {
	name = strings.ToValidUTF8(clip(name, 300), "?")
	return strings.Map(func(c rune) rune {
		if unicode.IsControl(c) || c == '\u2028' || c == '\u2029' {
			return '␀'
		}
		return c
	}, name)
}

// Why a file or a directory of a package is left out.
const (
	skipVCS      = "vcs"          // version control
	skipDeps     = "dependencies" // installed dependencies
	skipBuild    = "build"        // what a build leaves behind
	skipCache    = "cache"        // what a tool keeps for itself
	skipPrivate  = "private"      // likely to hold a password or a key
	skipJunk     = "junk"         // what an operating system or an editor adds
	skipReserved = "reserved"     // the platform's own
)

var skippedDirs = map[string]string{
	"node_modules": skipDeps, ".venv": skipDeps, "venv": skipDeps,
	"target": skipBuild, ".gradle": skipBuild,
	"__pycache__": skipCache, ".pytest_cache": skipCache, ".mypy_cache": skipCache, ".tox": skipCache,
	".idea": skipJunk,
}

var skippedNames = map[string]string{
	".git": skipVCS, ".hg": skipVCS, ".svn": skipVCS,
	".ssh": skipPrivate, ".aws": skipPrivate, "id_rsa": skipPrivate, "id_ed25519": skipPrivate,
	"__macosx": skipJunk, ".ds_store": skipJunk, "thumbs.db": skipJunk, "desktop.ini": skipJunk,
}

// skipName says why a part of a path is left out of a version, or "". What it
// leaves out beyond dependencies and build output are names a service never
// sees when it runs (webservice's snapshot leaves them out as well), so a
// package that carried them would differ from what runs.
func skipName(name string, dir bool) string {
	lower := strings.ToLower(name)
	if why := skippedNames[lower]; why != "" {
		return why
	}
	if dir {
		if why := skippedDirs[lower]; why != "" {
			return why
		}
	}
	trimmed := strings.TrimRight(lower, ". ")
	if trimmed == ".pogo" || strings.HasPrefix(trimmed, ".pogo-") {
		return skipReserved
	}
	if lower == ".env" || strings.HasPrefix(lower, ".env.") {
		// What shows the names without the values is source like any other.
		switch strings.TrimPrefix(lower, ".env") {
		case ".example", ".sample", ".template", ".dist":
			if !dir {
				return ""
			}
		}
		return skipPrivate
	}
	if strings.HasSuffix(lower, ".pem") || strings.HasSuffix(lower, ".key") {
		return skipPrivate
	}
	return ""
}

// skipPath is skipName for each part of a path: the part that is left out,
// with everything under it, and why.
func skipPath(name string, dir bool) (part, why string) {
	parts := strings.Split(name, "/")
	for i, p := range parts {
		if why := skipName(p, dir || i < len(parts)-1); why != "" {
			return strings.Join(parts[:i+1], "/"), why
		}
	}
	return "", ""
}

// textSample is how much of a file decides whether it is text.
const textSample = 8 << 10

// looksText reports whether a file is text, as far as a person reading it in
// the panel is concerned, by its first textSample bytes.
func looksText(head []byte) bool {
	if len(head) >= textSample {
		// The sample may have cut a character in two.
		for i := 0; i < utf8.UTFMax && !utf8.Valid(head); i++ {
			head = head[:len(head)-1]
		}
	}
	return utf8.Valid(head) && !slices.Contains(head, 0)
}
