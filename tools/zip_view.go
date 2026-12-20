package tools

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"path/filepath"
	"strings"
	"unicode"
)

// ZIPs are virtual, read-only directories for read and ls only. Never extract
// members, follow links inside an archive, or pass a member name to host I/O.
const (
	maxZIPSize    = 512 << 20
	maxZIPIndex   = 8 << 20
	maxZIPEntries = 10000
	maxZIPDepth   = 3
	maxNestedZIP  = 32 << 20
	maxZIPText    = 8 << 20
)

type zipView struct {
	dir  *dirListing
	text string
}

// zipPrefixes visits components ending in .zip, without cleaning away ".."
// inside a virtual path. A real directory named *.zip remains a directory.
func zipPrefixes(name string, visit func(prefix, rest string) bool) {
	for i := 0; i < len(name); {
		j := strings.IndexByte(name[i:], '/')
		if j == -1 {
			j = len(name)
		} else {
			j += i
		}
		if strings.EqualFold(filepath.Ext(name[i:j]), ".zip") && visit(name[:j], name[min(j+1, len(name)):]) {
			return
		}
		i = j + 1
	}
}

// nil, nil means the normal filesystem handler owns this path. A non-nil
// verify checks the actual archive bytes for read(attachment_id=...).
func lookupZIP(ctx context.Context, ops fileOps, cwd string, roots []string, requested string, limit int, listOnly bool, verify func([32]byte) bool) (*zipView, error) {
	var outer, member string
	var err error
	zipPrefixes(filepath.ToSlash(requested), func(prefix, rest string) bool {
		var p string
		p, err = resolve(cwd, filepath.FromSlash(prefix), roots...)
		if err != nil {
			return true
		}
		var info fs.FileInfo
		info, err = ops.Stat(p)
		if err != nil {
			return true
		}
		if info.IsDir() {
			return false
		}
		if !info.Mode().IsRegular() {
			err = fmt.Errorf("ZIP path %q is not a regular file", prefix)
			return true
		}
		outer, member = p, strings.TrimSuffix(rest, "/")
		return true
	})
	if err != nil || outer == "" {
		return nil, err
	}
	if member != "" && !validZIPName(member) {
		return nil, fmt.Errorf("invalid ZIP member path %q: use the exact names listed by ls without ..", member)
	}
	return withFileLock(outer, func() (*zipView, error) {
		f, err := ops.Open(outer)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		st, err := f.Stat()
		if err != nil {
			return nil, err
		}
		if !st.Mode().IsRegular() || st.Size() > maxZIPSize {
			return nil, fmt.Errorf("ZIP needs a regular file of at most %d MiB", maxZIPSize>>20)
		}
		if verify != nil {
			hash := sha256.New()
			src := &zipSource{ReaderAt: f, ctx: ctx, remaining: maxZIPSize}
			if _, err = io.Copy(hash, io.NewSectionReader(src, 0, st.Size())); err != nil {
				return nil, err
			}
			if !verify([32]byte(hash.Sum(nil))) {
				return nil, errAttachmentChanged
			}
		}
		return inspectZIP(ctx, f, st.Size(), member, relTo(cwd, requested), limit, listOnly, 1)
	})
}

func validZIPName(name string) bool {
	return name != "." && fs.ValidPath(name) && !strings.Contains(name, "\\") &&
		!(len(name) >= 2 && name[1] == ':') && strings.IndexFunc(name, unicode.IsControl) < 0 &&
		len(name) <= 4096 && strings.Count(name, "/") < 64
}

// Bound central directory reads while archive/zip parses it, before the final
// entry count is available. Afterwards only requested members are decompressed.
type zipSource struct {
	io.ReaderAt
	ctx       context.Context
	remaining int64
}

func (s *zipSource) ReadAt(p []byte, off int64) (int, error) {
	if err := s.ctx.Err(); err != nil {
		return 0, err
	}
	if int64(len(p)) > s.remaining {
		return 0, fmt.Errorf("ZIP directory or compressed member exceeds the read budget")
	}
	n, err := s.ReaderAt.ReadAt(p, off)
	s.remaining -= int64(n)
	return n, err
}

func inspectZIP(ctx context.Context, r io.ReaderAt, size int64, member, requested string, limit int, listOnly bool, depth int) (*zipView, error) {
	src := &zipSource{ReaderAt: r, ctx: ctx, remaining: maxZIPIndex}
	z, err := zip.NewReader(src, size)
	if err != nil {
		return nil, fmt.Errorf("cannot open ZIP %q: %w", requested, err)
	}
	if len(z.File) > maxZIPEntries {
		return nil, fmt.Errorf("ZIP exceeds %d entries", maxZIPEntries)
	}
	src.remaining = maxNestedZIP + (1 << 20)
	files := make(map[string]*zip.File, len(z.File))
	for _, f := range z.File {
		name := strings.TrimPrefix(strings.TrimSuffix(f.Name, "/"), "./")
		if name == "." && f.FileInfo().IsDir() {
			continue
		}
		if !validZIPName(name) || files[name] != nil || (!f.Mode().IsRegular() && !f.Mode().IsDir()) {
			return nil, fmt.Errorf("ZIP contains an invalid, duplicate or non-regular entry %q", f.Name)
		}
		files[name] = f
	}
	// Do not let the archive's file index and its directory view disagree.
	for name := range files {
		for p := path.Dir(name); p != "."; p = path.Dir(p) {
			if f := files[p]; f != nil && !f.Mode().IsDir() {
				return nil, fmt.Errorf("conflicting ZIP file and directory %q", p)
			}
		}
	}
	var child *zip.File
	var rest string
	zipPrefixes(member, func(prefix, tail string) bool {
		if f := files[prefix]; f != nil && !f.Mode().IsDir() {
			child, rest = f, tail
			return true
		}
		return false
	})
	if child != nil {
		if depth >= maxZIPDepth {
			return nil, fmt.Errorf("at most %d ZIP levels are supported", maxZIPDepth)
		}
		data, err := readZIPFile(child, maxNestedZIP)
		if err != nil {
			return nil, err
		}
		return inspectZIP(ctx, bytes.NewReader(data), int64(len(data)), rest, requested, limit, listOnly, depth+1)
	}
	if f := files[member]; f != nil && !f.Mode().IsDir() {
		if listOnly {
			return nil, fmt.Errorf("ls: %q is a file in the ZIP. Use read for text", requested)
		}
		data, err := readZIPFile(f, maxZIPText)
		if err != nil {
			return nil, err
		}
		if err = notText(requested, data[:min(len(data), sniffLen)]); err != nil {
			return nil, fmt.Errorf("ZIP member %q is not readable UTF-8 text. Extract it before using a binary file tool", member)
		}
		return &zipView{text: string(data)}, nil
	}
	dir := member
	if dir == "" {
		dir = "."
	}
	entries, err := fs.ReadDir(z, dir)
	if err != nil {
		base := strings.TrimSuffix(strings.TrimSuffix(filepath.ToSlash(requested), "/"), member)
		for p := member; p != "."; p = path.Dir(p) {
			for _, suffix := range []string{".zip", ".ZIP"} {
				if f := files[p+suffix]; f != nil && f.Mode().IsRegular() {
					return nil, fmt.Errorf("no member %q. A nested ZIP exists. Use ls(path=%q) first", member, base+p+suffix)
				}
			}
		}
		return nil, fmt.Errorf("cannot list ZIP member %q. Use ls(path=%q) to check the archive: %v", member, strings.TrimSuffix(base, "/"), err)
	}
	l := sortedListing(entries, limit, nil, "")
	return &zipView{dir: &l}, nil
}

func readZIPFile(f *zip.File, maxBytes int64) ([]byte, error) {
	if f.Flags&1 != 0 {
		return nil, fmt.Errorf("encrypted ZIP entry %q is unsupported", f.Name)
	}
	if f.UncompressedSize64 > uint64(maxBytes) {
		return nil, fmt.Errorf("ZIP entry %q exceeds %d MiB", f.Name, maxBytes>>20)
	}
	rc, err := f.Open()
	if err != nil {
		return nil, fmt.Errorf("cannot open ZIP entry %q: %w", f.Name, err)
	}
	defer rc.Close()
	b, err := io.ReadAll(io.LimitReader(rc, maxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("cannot read ZIP entry %q: %w", f.Name, err)
	}
	if int64(len(b)) > maxBytes {
		return nil, fmt.Errorf("ZIP entry %q exceeds %d MiB", f.Name, maxBytes>>20)
	}
	return b, nil
}

// A missing path is not permission to substitute another file. Offer an
// explicit candidate only if the archive is visible through this tool's roots.
func suggestZIP(ops fileOps, cwd string, roots []string, requested string, err error) error {
	if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	p := filepath.Clean(requested)
	for i := 0; i < 8 && p != "." && p != filepath.Dir(p); i++ {
		if strings.EqualFold(filepath.Ext(p), ".zip") {
			break
		}
		for _, suffix := range []string{".zip", ".ZIP"} {
			candidate := p + suffix
			full, e := resolve(cwd, candidate, roots...)
			if e != nil {
				return err
			}
			if st, e := ops.Stat(full); e == nil && st.Mode().IsRegular() {
				candidate = relTo(cwd, full)
				return fmt.Errorf("%w. A ZIP exists at %q. It is not automatically extracted. Use ls(path=%q), then read the exact path inside that ZIP", err, candidate, candidate)
			}
		}
		p = filepath.Dir(p)
	}
	return err
}
