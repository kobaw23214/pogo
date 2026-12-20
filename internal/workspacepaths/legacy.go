package workspacepaths

import (
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"regexp"
	"slices"
	"strings"
)

var cacheFilename = regexp.MustCompile(`^[0-9a-f]{64}\.(json|txt)$`)
var informationID = regexp.MustCompile(`^inf_[0-9a-f]{32}$`)

// LegacyUploadPaths discovers individual old attachments using Pogo's ledger
// and metadata formats. An uploads folder may also contain project files.
// Keep the result relative to root so consumers can match exact paths without
// reserving a directory by name. This is read-only, including on old sessions.
func LegacyUploadPaths(root *os.Root, dir string) ([]string, error) {
	if !validRelative(dir) || path.Base(dir) != LegacyUploadsDir {
		return nil, nil
	}
	uploads, err := legacyDir(root, dir)
	if err != nil || uploads == nil {
		return nil, err
	}
	defer uploads.Close()
	cache, err := legacyDir(uploads, ".cache")
	if err != nil || cache == nil {
		return nil, err
	}
	defer cache.Close()
	paths := map[string]bool{}
	remember := func(ref string) bool {
		rel, ok := strings.CutPrefix(ref, LegacyUploadsDir+"/")
		if !ok || !validRelative(rel) || rel == ".cache" || strings.HasPrefix(rel, ".cache/") {
			return false
		}
		paths[path.Join(dir, rel)] = true
		return true
	}

	// Read only metadata, never the attachments. Bound both individual records
	// and total input when scanning a workspace supplied by the user.
	const maxBytes = 64 << 20
	budget := int64(maxBytes)
	entries, err := fs.ReadDir(cache.FS(), ".")
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		if !e.Type().IsRegular() || !cacheFilename.MatchString(e.Name()) || path.Ext(e.Name()) != ".json" {
			continue
		}
		var meta struct{ Path, Name string }
		valid, err := readRecord(cache, e.Name(), 1<<20, &budget, &meta)
		if err != nil {
			return nil, err
		}
		if valid && meta.Name != "" && path.Base(meta.Path) == meta.Name && remember(meta.Path) {
			paths[path.Join(dir, ".cache", e.Name())] = true
		}
	}
	sessions, err := legacyDir(cache, "sessions")
	if err != nil {
		return nil, err
	}
	if sessions != nil {
		defer sessions.Close()
		records, err := fs.ReadDir(sessions.FS(), ".")
		if err != nil {
			return nil, err
		}
		for _, record := range records {
			if !record.Type().IsRegular() || !validRelative(record.Name()) || path.Ext(record.Name()) != ".json" {
				continue
			}
			var refs []string
			valid, err := readRecord(sessions, record.Name(), 8<<20, &budget, &refs)
			if err != nil {
				return nil, err
			}
			if !valid {
				continue
			}
			for _, ref := range refs {
				if remember(ref) {
					paths[path.Join(dir, ".cache/sessions", record.Name())] = true
				}
			}
		}
	}
	if len(paths) == 0 {
		return nil, nil
	}
	for _, e := range entries {
		if e.Type().IsRegular() && cacheFilename.MatchString(e.Name()) && path.Ext(e.Name()) == ".txt" {
			paths[path.Join(dir, ".cache", e.Name())] = true
		}
	}
	// Information-library copies can be shared by several conversations and
	// have no per-session ledger. Recognize their host-assigned ID subfolders
	// only inside an uploads directory already identified as Pogo-managed.
	info, err := legacyDir(uploads, "information")
	if err != nil {
		return nil, err
	}
	if info != nil {
		defer info.Close()
		dirs, err := fs.ReadDir(info.FS(), ".")
		if err != nil {
			return nil, err
		}
		for _, e := range dirs {
			if !e.IsDir() || !informationID.MatchString(e.Name()) {
				continue
			}
			bucket, err := legacyDir(info, e.Name())
			if err != nil {
				return nil, err
			}
			if bucket == nil {
				continue
			}
			files, err := fs.ReadDir(bucket.FS(), ".")
			bucket.Close()
			if err != nil {
				return nil, err
			}
			for _, f := range files {
				if f.Type().IsRegular() && validRelative(f.Name()) {
					paths[path.Join(dir, "information", e.Name(), f.Name())] = true
				}
			}
		}
	}
	result := make([]string, 0, len(paths))
	for p := range paths {
		result = append(result, p)
	}
	slices.Sort(result)
	return result, nil
}

// Pin the directory under the caller's held root. A link cannot establish
// that the linked directory was created by Pogo.
func legacyDir(root *os.Root, name string) (*os.Root, error) {
	before, err := root.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) || err == nil && !before.IsDir() {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	dir, err := root.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	after, err := dir.Stat(".")
	if err != nil || !os.SameFile(before, after) {
		dir.Close()
		return nil, errors.New("legacy upload directory changed while reading")
	}
	return dir, nil
}

func readRecord(root *os.Root, name string, limit int64, budget *int64, target any) (bool, error) {
	before, err := root.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) || err == nil && (!before.Mode().IsRegular() || before.Size() > limit) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if before.Size() > *budget {
		return false, errors.New("legacy attachment metadata exceeds scan limit")
	}
	file, err := root.Open(name)
	if err != nil {
		return false, err
	}
	defer file.Close()
	pinned, err := file.Stat()
	if err != nil || !os.SameFile(before, pinned) {
		return false, errors.New("legacy attachment metadata changed while reading")
	}
	body, err := io.ReadAll(io.LimitReader(file, min(limit, *budget)+1))
	if err != nil {
		return false, err
	}
	if int64(len(body)) > *budget {
		return false, errors.New("legacy attachment metadata exceeds scan limit")
	}
	*budget -= int64(len(body))
	return int64(len(body)) <= limit && json.Unmarshal(body, target) == nil, nil
}
