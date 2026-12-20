package webunit

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"hash"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// objects is where the content of files is kept: one file each, named by the
// SHA-256 of what it holds, however many versions of however many units have
// it. A file only appears under its name once its content is on the disk.
type objects struct {
	dir string // the store's objects directory
	tmp string // where a file is written before it gets its name; same filesystem
}

// writers is how many files are flushed to the disk at the same time.
const writers = 8

func (o *objects) path(h Hash) string {
	name := h.String()
	return filepath.Join(o.dir, name[:2], name)
}

// content is what reading a file in full says about it.
type content struct {
	Hash Hash
	Size int64
	Text bool
}

// meter reads a file's content past: its hash, its size, and the sample that
// says whether it is text.
type meter struct {
	sum  hash.Hash
	size int64
	head []byte
}

func newMeter() *meter { return &meter{sum: sha256.New()} }

func (m *meter) Write(p []byte) (int, error) {
	m.size += int64(len(p))
	if len(m.head) < textSample {
		m.head = append(m.head, p[:min(len(p), textSample-len(m.head))]...)
	}
	return m.sum.Write(p)
}

func (m *meter) content() content {
	c := content{Size: m.size, Text: looksText(m.head)}
	m.sum.Sum(c.Hash[:0])
	return c
}

func measure(data []byte) content {
	m := newMeter()
	_, _ = m.Write(data)
	return m.content()
}

// has reports whether an object is there, by its name and size.
func (o *objects) has(h Hash, size int64) bool {
	info, err := os.Lstat(o.path(h))
	return err == nil && info.Mode().IsRegular() && info.Size() == size
}

// staged holds files on their way into the store: written and measured, not
// yet durable and not yet under their names. Close removes what is left.
type staged struct {
	dir string
	mu  sync.Mutex
	has map[Hash]bool
}

func (o *objects) stage() (*staged, error) {
	dir, err := os.MkdirTemp(o.tmp, "files-")
	if err != nil {
		return nil, err
	}
	return &staged{dir: dir, has: map[Hash]bool{}}, nil
}

func (s *staged) close() { _ = os.RemoveAll(s.dir) }

func (s *staged) path(h Hash) string { return filepath.Join(s.dir, h.String()) }

func (s *staged) holds(h Hash) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.has[h]
}

// add reads a file to its end. It stops with errTooMuch once more than limit
// bytes came.
func (s *staged) add(ctx context.Context, r io.Reader, limit int64) (content, error) {
	if s == nil {
		// A working-copy status check needs the index, not a stored copy.
		m := newMeter()
		n, err := io.Copy(m, io.LimitReader(&ctxReader{ctx, r}, limit+1))
		if err == nil && n > limit {
			err = errTooMuch
		}
		return m.content(), err
	}
	f, err := os.CreateTemp(s.dir, "in-")
	if err != nil {
		return content{}, err
	}
	name := f.Name()
	m := newMeter()
	n, err := io.Copy(io.MultiWriter(f, m), io.LimitReader(&ctxReader{ctx, r}, limit+1))
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err == nil && n > limit {
		err = errTooMuch
	}
	if err != nil {
		_ = os.Remove(name)
		return content{}, err
	}
	c := m.content()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.has[c.Hash] {
		return c, os.Remove(name)
	}
	if err = os.Rename(name, s.path(c.Hash)); err != nil {
		return content{}, err
	}
	s.has[c.Hash] = true
	return c, nil
}

// read returns a staged file that is no longer than limit.
func (s *staged) read(h Hash, limit int64) ([]byte, error) {
	f, err := os.Open(s.path(h))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err == nil && int64(len(data)) > limit {
		err = errTooMuch
	}
	return data, err
}

var errTooMuch = errors.New("more content than allowed")

type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (r *ctxReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}

// adopt makes every file of a tree an object: the staged ones the store does
// not have yet are flushed to the disk and then given their names. When it
// returns, each of them survives a power cut. The stage keeps its own names for
// them, so that what is done with the tree can fail and be tried again.
func (o *objects) adopt(ctx context.Context, tree Tree, from *staged) error {
	missing := []File{}
	seen := map[Hash]bool{}
	for _, f := range tree {
		if seen[f.Hash] || o.has(f.Hash, f.Size) {
			continue
		}
		seen[f.Hash] = true
		if from == nil || !from.has[f.Hash] {
			return fail(CodeStoreDamaged, "the content of "+f.Path+" is missing from the store")
		}
		missing = append(missing, f)
	}
	if len(missing) == 0 {
		return nil
	}
	err := each(ctx, missing, func(f File) error { return syncFile(from.path(f.Hash)) })
	if err != nil {
		return err
	}
	dirs := map[string]bool{}
	for _, f := range missing {
		dir := filepath.Dir(o.path(f.Hash))
		if !dirs[dir] {
			if err = os.MkdirAll(dir, 0o700); err != nil {
				return err
			}
			dirs[dir] = true
		}
		if err = o.put(from.path(f.Hash), f); err != nil {
			return err
		}
	}
	for dir := range dirs {
		if err = syncDir(dir); err != nil {
			return err
		}
	}
	return syncDir(o.dir)
}

// put gives a staged file that is on the disk its name in the store. A file of
// that name that is already there stays: another version may be using it.
func (o *objects) put(staged string, f File) error {
	target := o.path(f.Hash)
	for range 3 {
		err := os.Link(staged, target)
		switch {
		case err == nil || errors.Is(err, fs.ErrExist) && o.has(f.Hash, f.Size):
			return nil
		case !errors.Is(err, fs.ErrExist):
			return o.copyIn(staged, target)
		}
		// Not of that size, so not the object.
		if err = os.Remove(target); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return fail(CodeStoreDamaged, "the content of "+f.Path+" could not be stored")
}

// copyIn is put on a file system that has no second names.
func (o *objects) copyIn(staged, target string) error {
	in, err := os.Open(staged)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.CreateTemp(o.tmp, "copy-")
	if err != nil {
		return err
	}
	defer os.Remove(out.Name())
	if _, err = io.Copy(out, in); err == nil {
		err = out.Sync()
	}
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(out.Name(), target)
	}
	return err
}

// each runs work for every file, a few at a time, and returns the first error.
func each(ctx context.Context, files []File, work func(File) error) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	next := make(chan File)
	var once sync.Once
	var first error
	var wg sync.WaitGroup
	for range min(writers, len(files)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for f := range next {
				if err := work(f); err != nil {
					once.Do(func() { first = err; cancel() })
					return
				}
			}
		}()
	}
feed:
	for _, f := range files {
		select {
		case next <- f:
		case <-ctx.Done():
			break feed
		}
	}
	close(next)
	wg.Wait()
	if first == nil {
		first = ctx.Err()
	}
	return first
}

// syncFile flushes a file to the disk.
func syncFile(name string) error {
	f, err := os.Open(name)
	if err != nil {
		return err
	}
	err = f.Sync()
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	return err
}

// open returns an object to read. Reading it to the end and then calling
// verify says whether it is what its name says.
func (o *objects) open(f File) (*objectReader, error) {
	file, err := os.Open(o.path(f.Hash))
	if err != nil {
		return nil, damaged(f, err)
	}
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() != f.Size {
		_ = file.Close()
		return nil, damaged(f, err)
	}
	return &objectReader{file: file, want: f, sum: sha256.New()}, nil
}

type objectReader struct {
	file *os.File
	want File
	sum  hash.Hash
	size int64
}

func (r *objectReader) Read(p []byte) (int, error) {
	n, err := r.file.Read(p)
	r.size += int64(n)
	_, _ = r.sum.Write(p[:n])
	return n, err
}

func (r *objectReader) Close() error { return r.file.Close() }

// verify reports whether everything that was read is the file.
func (r *objectReader) verify() error {
	var got Hash
	r.sum.Sum(got[:0])
	if r.size != r.want.Size || got != r.want.Hash {
		return damaged(r.want, nil)
	}
	return nil
}

// copyTo writes a file's content and checks it on the way.
func (o *objects) copyTo(ctx context.Context, w io.Writer, f File) error {
	r, err := o.open(f)
	if err != nil {
		return err
	}
	defer r.Close()
	if _, err = io.Copy(w, &ctxReader{ctx, r}); err != nil {
		return err
	}
	return r.verify()
}

// read returns a whole object of at most limit bytes.
func (o *objects) read(f File, limit int64) ([]byte, error) {
	if f.Size > limit {
		return nil, errTooMuch
	}
	r, err := o.open(f)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err == nil {
		err = r.verify()
	}
	return data, err
}

func damaged(f File, _ error) error {
	return fail(CodeStoreDamaged, "the stored content of "+f.Path+" is missing or damaged")
}

// walk calls visit for every object.
func (o *objects) walk(visit func(Hash, string) error) error {
	return filepath.WalkDir(o.dir, func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		if entry.IsDir() || !entry.Type().IsRegular() || len(entry.Name()) != 2*sha256.Size || strings.ToLower(entry.Name()) != entry.Name() {
			return nil
		}
		var h Hash
		if _, err := hex.Decode(h[:], []byte(entry.Name())); err != nil {
			return nil
		}
		return visit(h, name)
	})
}
