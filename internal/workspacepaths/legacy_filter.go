package workspacepaths

import (
	"errors"
	"io/fs"
	"os"
	"path"
	"strings"
)

// LegacyFilter recognizes individual historical attachments. One instance is
// scoped to a held root and one operation, so walking a mixed uploads directory
// consults its persisted evidence only once.
type LegacyFilter struct {
	root *os.Root
	dirs map[string]*legacyPaths
}

type legacyPaths struct {
	files, parents map[string]bool
	err            error
}

func NewLegacyFilter(root *os.Root) *LegacyFilter {
	return &LegacyFilter{root: root, dirs: make(map[string]*legacyPaths)}
}

func (f *LegacyFilter) paths(dir string) *legacyPaths {
	if v, ok := f.dirs[dir]; ok {
		return v
	}
	paths, err := LegacyUploadPaths(f.root, dir)
	v := &legacyPaths{files: make(map[string]bool, len(paths)), parents: make(map[string]bool), err: err}
	for _, p := range paths {
		if !fs.ValidPath(p) || !strings.HasPrefix(p, dir+"/") {
			continue
		}
		v.files[p] = true
		for parent := path.Dir(p); !v.parents[parent]; parent = path.Dir(parent) {
			v.parents[parent] = true
			if parent == dir {
				break
			}
		}
	}
	f.dirs[dir] = v
	return v
}

func (f *LegacyFilter) match(name string, directory bool) (bool, error) {
	if !strings.Contains(name, LegacyUploadsDir) {
		return false, nil
	}
	for prefix, rest := "", name; rest != ""; {
		part, more, _ := strings.Cut(rest, "/")
		if prefix != "" {
			prefix += "/"
		}
		prefix += part
		rest = more
		if part != LegacyUploadsDir {
			continue
		}
		v := f.paths(prefix)
		if v.err != nil {
			return false, v.err
		}
		if v.files[name] || directory && v.parents[name] {
			return true, nil
		}
	}
	return false, nil
}

func (f *LegacyFilter) Contains(name string) (bool, error) {
	return f.match(name, false)
}

// CoveredDir hides a legacy folder only when every present child belongs to
// the system. User material added alongside old attachments remains visible.
func (f *LegacyFilter) CoveredDir(name string) (bool, error) {
	maybe, err := f.match(name, true)
	if !maybe || err != nil {
		return false, err
	}
	count := 0
	mixed, hasFile := false, false
	err = fs.WalkDir(f.root.FS(), name, func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		count++
		if count > 4096 || e.Type()&fs.ModeSymlink != 0 {
			mixed = true
			return fs.SkipAll
		}
		hasFile = hasFile || !e.IsDir()
		owned, err := f.match(p, e.IsDir())
		if err != nil {
			return err
		}
		if !owned {
			mixed = true
			return fs.SkipAll
		}
		return nil
	})
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return !mixed && hasFile && err == nil, err
}
