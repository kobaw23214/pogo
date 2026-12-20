package projectgit

import (
	"errors"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"slices"
	"strings"
	"sync"

	"github.com/yosukeno/pogo/internal/workspacepaths"
)

const excludeBegin = "# >>> Pogo workspace files"
const excludeEnd = "# <<< Pogo workspace files"
const previousDots = "# Pogo defaults: ignore dot-directories at any depth. Project .gitignore rules take precedence."
const excludeLimit = 128 << 10

func (r *repo) loadUploads(dir string) error {
	if r.legacyDirs[dir] {
		return nil
	}
	files, err := workspacepaths.LegacyUploadPaths(r.dir, dir)
	if err != nil {
		return err
	}
	for _, p := range files {
		r.legacyFiles[p] = true
	}
	r.legacyDirs[dir] = true
	return nil
}

func (r *repo) classify(name string) (pathClass, error) {
	class := classifyPath(name)
	if class != projectPath || !strings.Contains(name, workspacepaths.LegacyUploadsDir) {
		return class, nil
	}
	for prefix, rest := "", name; rest != ""; {
		part, more, _ := strings.Cut(rest, "/")
		prefix = path.Join(prefix, part)
		rest = more
		if part == workspacepaths.LegacyUploadsDir {
			if err := r.loadUploads(prefix); err != nil {
				return invalidPath, err
			}
		}
	}
	if r.legacyFiles[name] {
		return protectedPath, nil
	}
	return projectPath, nil
}

// Record names only, taking the union of HEAD and the index. Sensitive user
// files retain their previous protection without being identified as Pogo data.
func (r *repo) track(name string) {
	if r.legacyFiles[name] {
		r.trackedSystem[name] = true
		return
	}
	for part := range strings.SplitSeq(name, "/") {
		if workspacepaths.IsSystemComponent(part) {
			r.trackedSystem[name] = true
			return
		}
	}
	if validPath(name) && strings.HasPrefix(name, workspacepaths.LegacyUploadsDir+"/") {
		r.possibleUploads[name] = true
	}
}

var literalIgnore = strings.NewReplacer("\\", "\\\\", "*", "\\*", "?", "\\?", "[", "\\[", "]", "\\]", " ", "\\ ")

func managedExcludes(dots bool, legacy map[string]bool) string {
	lines := []string{excludeBegin}
	lines = append(lines, workspacepaths.NativeGitExcludes...)
	if dots {
		lines = append(lines, ".*/")
	}
	for _, name := range slices.Sorted(maps.Keys(legacy)) {
		lines = append(lines, "/"+literalIgnore.Replace(name))
	}
	return strings.Join(append(lines, excludeEnd, ""), "\n")
}

type excludeBlock struct {
	before, after string
	dots          bool
	legacyDirs    []string
}

func parseExcludes(text string) (excludeBlock, error) {
	b := excludeBlock{before: text}
	start, end := -1, -1
	for pos := 0; pos < len(text); {
		raw, _, _ := strings.Cut(text[pos:], "\n")
		next := min(len(text), pos+len(raw)+1)
		line := strings.TrimSuffix(raw, "\r")
		switch line {
		case excludeBegin:
			if start >= 0 {
				return b, ErrUnsupported
			}
			start = pos
		case excludeEnd:
			if start < 0 || end >= 0 {
				return b, ErrUnsupported
			}
			end = next
		default:
			if start >= 0 && end < 0 {
				if line == ".*/" {
					b.dots = true
				}
				if strings.HasPrefix(line, "/") {
					// Revisit previously discovered nested workspaces even when their
					// files are now hidden by the local ignore policy.
					name := strings.TrimPrefix(line, "/")
					var unescaped strings.Builder
					for i := 0; i < len(name); i++ {
						if name[i] == '\\' && i+1 < len(name) {
							i++
						}
						unescaped.WriteByte(name[i])
					}
					for dir := path.Dir(unescaped.String()); dir != "." && dir != "/"; dir = path.Dir(dir) {
						if path.Base(dir) == workspacepaths.LegacyUploadsDir && validPath(dir) {
							b.legacyDirs = append(b.legacyDirs, dir)
						}
					}
				}
			}
		}
		pos = next
	}
	if start >= 0 {
		if end < 0 {
			return b, ErrUnsupported
		}
		b.before, b.after = text[:start], text[end:]
		return b, nil
	}
	// Only migrate the exact pair emitted by previous Pogo builds. Standalone
	// native .*/ rules, their comments, and their precedence belong to the author.
	for _, sep := range []string{"\n", "\r\n"} {
		pair := previousDots + sep + ".*/" + sep
		ix := strings.Index(text, pair)
		if ix >= 0 && (ix == 0 || text[ix-1] == '\n') {
			b.before, b.after, b.dots = text[:ix], text[ix+len(pair):], true
			break
		}
	}
	return b, nil
}

// Readers can share the workspace state lock. Serialize the small read/replace
// operation between them; the on-disk lock also coordinates other processes.
var excludeMu sync.Mutex

func (r *repo) excludePolicy(manage bool, preference *bool) (bool, error) {
	excludeMu.Lock()
	defer excludeMu.Unlock()
	if err := r.ctx.Err(); err != nil {
		return false, err
	}
	fi, err := r.meta.Lstat("info")
	if errors.Is(err, fs.ErrNotExist) {
		if !manage {
			return false, nil
		}
		if err = r.meta.Mkdir("info", 0755); err != nil && !errors.Is(err, fs.ErrExist) {
			return false, err
		}
		fi, err = r.meta.Lstat("info")
	}
	if err != nil {
		return false, err
	}
	if !fi.IsDir() {
		return false, ErrUnsupported
	}
	info, err := r.meta.OpenRoot("info")
	if err != nil {
		return false, err
	}
	defer info.Close()
	after, err := info.Stat(".")
	if err != nil {
		return false, err
	}
	if !os.SameFile(fi, after) {
		return false, ErrConflict
	}
	read := func() (string, fs.FileMode, error) {
		fi, err := info.Lstat("exclude")
		if errors.Is(err, fs.ErrNotExist) {
			return "", 0644, nil
		}
		if err != nil {
			return "", 0, err
		}
		if !fi.Mode().IsRegular() {
			return "", 0, ErrUnsupported
		}
		if fi.Size() > excludeLimit {
			return "", 0, ErrTooLarge
		}
		f, err := (readFS{info, r.ctx}).Open("exclude")
		if err != nil {
			return "", 0, err
		}
		defer f.Close()
		body, err := io.ReadAll(io.LimitReader(f, excludeLimit+1))
		if len(body) > excludeLimit {
			return "", 0, ErrTooLarge
		}
		return string(body), fi.Mode().Perm(), err
	}
	original, mode, err := read()
	if err != nil {
		return false, err
	}
	b, err := parseExcludes(original)
	if err != nil {
		return false, err
	}
	if !manage {
		return b.dots, nil
	}
	if err := r.loadUploads(workspacepaths.LegacyUploadsDir); err != nil {
		return false, err
	}
	for _, dir := range b.legacyDirs {
		if err := r.loadUploads(dir); err != nil {
			return false, err
		}
	}
	if preference != nil {
		b.dots = *preference
	}
	if b.before != "" && !strings.HasSuffix(b.before, "\n") {
		b.before += "\n"
	}
	desired := b.before + managedExcludes(b.dots, r.legacyFiles) + b.after
	if len(desired) > excludeLimit {
		return false, ErrTooLarge
	}
	if desired == original {
		return b.dots, nil
	}
	l, err := lock(info, "exclude")
	if err != nil {
		return false, err
	}
	defer l.release()
	latest, currentMode, err := read()
	if err != nil {
		return false, err
	}
	if latest != original || currentMode != mode {
		return false, ErrConflict
	}
	if err = l.f.Chmod(mode); err != nil {
		return false, err
	}
	if _, err = l.f.WriteString(desired); err != nil {
		return false, err
	}
	if err = l.prepare(); err != nil {
		return false, err
	}
	return b.dots, l.publish()
}
