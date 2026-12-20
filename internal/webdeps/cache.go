package webdeps

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"hash"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	api "github.com/yosukeno/pogo/webdeps"
)

// The cache is files:
//
//	blobs/<2>/<sha256>            content, once
//	entries/<kind>/<2>/<sha256>   an entry: what a name stands for
//	new/                          what is being written
//
// An entry's file is called after the hash of its name, so nothing that a build
// or a repository says is ever part of a path. Files are written in new/ and
// renamed when they are whole; what refers to another file is written after it.
// Whatever a power failure leaves is either whole or not referred to.
//
// Finding an entry needs only the disk. What is in memory is for counting and
// for knowing what was not used for the longest time; the time of an entry's
// file says when it was used, to within touchEvery.
type cache struct {
	dir     string
	limit   int64
	most    int // entries
	minFree int64
	durable bool
	now     func() time.Time
	logf    func(string, ...any)
	free    func(dir string) (int64, bool) // bytes of the disk

	mu      sync.Mutex
	entries map[string]*held // by the name of the entry's file
	blobs   map[string]*blob // by digest
	bytes   int64            // of all blobs
	coming  int64            // bytes of all parts, of which there are no more than the limit either
	// The base library: entries that an administrator has put there are never
	// removed to make room, and the limit of bytes is of what else there is. Its
	// entries count with the others, as what is in memory is made for that many.
	baseBytes   int64 // of the blobs that an entry of the base library has
	baseEntries int

	ctx     context.Context
	counted chan struct{} // closed when what was there at the start is known
	crowded chan struct{} // asks for room
	done    sync.WaitGroup

	importing sync.Mutex
	// memory is what merging documents takes from; nil is without a limit.
	memory *budget

	reviewMu sync.Mutex
	review   *staged // the import that waits for an administrator's choices
}

const (
	touchEvery = 10 * time.Minute
	// When there is no room, that much of the limit is made free, so that it is
	// not done again for each new file.
	roomPart = 10
	// Small things take memory and files as well: there are no more entries than
	// if each had this size.
	entryShare = 48 << 10
	fewEntries = 10_000
	entryBytes = 450 // of memory
	// Entries are removed in portions, between which others can use the cache.
	portion = 200

	maxEntryFile = 16 << 10
	// The disk is looked at each time that much more of a part has been written.
	lookEvery = 4 << 20
)

// An entry is what a name stands for. It is also a line of an export, without
// the fields that are about the repository it came from.
type entry struct {
	Key    string `json:"key"` // the kind, "/" and a name
	Digest string `json:"sha256"`
	Size   int64  `json:"size"`
	Media  string `json:"media,omitempty"` // where a name does not say it
	// Fixed things never change. Others are asked for again after a while.
	Fixed   bool      `json:"fixed,omitempty"`
	Fetched time.Time `json:"fetched"`

	Origin   string `json:"origin,omitempty"` // the repository's address
	ETag     string `json:"etag,omitempty"`
	Modified string `json:"modified,omitempty"`

	// Base: it is in the base library, which nothing removes but an
	// administrator. It is not part of an export: who imports chooses.
	Base bool `json:"base,omitempty"`

	// checked is when the repository last said that this is current.
	checked time.Time
}

func (e entry) kind() api.Kind {
	kind, _, _ := strings.Cut(e.Key, "/")
	return api.Kind(kind)
}

type held struct {
	kind    api.Kind
	digest  string
	size    int64
	used    time.Time
	touched time.Time // the time of the file
	checked time.Time
	base    bool
}

type blob struct {
	size  int64
	users int // entries, and imports that will make some
	bases int // entries of the base library
}

var digestName = regexp.MustCompile(`^[0-9a-f]{64}$`)

func newCache(ctx context.Context, dir string, limit, minFree int64, durable bool, now func() time.Time, logf func(string, ...any)) (*cache, error) {
	c := &cache{
		dir: dir, limit: limit, most: int(mostEntries(limit)), minFree: minFree, durable: durable, now: now, logf: logf, free: freeBytes,
		entries: map[string]*held{}, blobs: map[string]*blob{},
		ctx: ctx, counted: make(chan struct{}), crowded: make(chan struct{}, 1),
	}
	// What was being written when the last process ended is of no use.
	if err := os.RemoveAll(filepath.Join(dir, "new")); err != nil {
		return nil, err
	}
	for _, sub := range []string{"new", "blobs", "entries"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o700); err != nil {
			return nil, err
		}
	}
	c.done.Go(c.keepWithin)
	return c, nil
}

func mostEntries(limit int64) int64 { return max(fewEntries, limit/entryShare) }

// close waits for the cache's own work, which the context has ended.
func (c *cache) close() { c.done.Wait() }

// keepWithin counts what is there and then keeps it within the limit.
func (c *cache) keepWithin() {
	started := time.Now()
	for {
		err := c.count()
		if err == nil {
			break
		}
		if c.ctx.Err() == nil {
			c.logf("cache: it cannot be counted, and may grow beyond its limit until it is: %v", err)
		}
		select {
		case <-time.After(time.Minute):
		case <-c.ctx.Done():
			return
		}
	}
	close(c.counted)
	c.mu.Lock()
	entries, size := len(c.entries), c.bytes
	c.mu.Unlock()
	c.logf("cache: %d entries, %d MiB, counted in %v", entries, size>>20, time.Since(started).Round(time.Millisecond))
	for {
		c.mu.Lock()
		var size int64
		if over := c.bytes - c.baseBytes - c.limit; over > 0 {
			size = over + c.limit/roomPart
		}
		number := 0
		if over := len(c.entries) - c.most; over > 0 {
			number = over + c.most/roomPart
		}
		c.mu.Unlock()
		if size > 0 || number > 0 {
			c.makeRoom(size, number)
		}
		select {
		case <-c.crowded:
		case <-c.ctx.Done():
			return
		}
	}
}

func entryName(key string) string {
	kind, _, _ := strings.Cut(key, "/")
	sum := sha256.Sum256([]byte(key))
	name := hex.EncodeToString(sum[:])
	return kind + "/" + name[:2] + "/" + name
}

func (c *cache) entryPath(name string) string {
	return filepath.Join(c.dir, "entries", filepath.FromSlash(name))
}

func (c *cache) blobPath(digest string) string {
	return filepath.Join(c.dir, "blobs", digest[:2], digest)
}

// readEntry reads an entry's file. Anything wrong with it is an error.
func (c *cache) readEntry(name string) (entry, time.Time, error) {
	f, err := os.Open(c.entryPath(name))
	if err != nil {
		return entry{}, time.Time{}, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return entry{}, time.Time{}, err
	}
	var e entry
	if err := json.NewDecoder(io.LimitReader(f, maxEntryFile)).Decode(&e); err != nil {
		return entry{}, time.Time{}, errDamaged
	}
	if entryName(e.Key) != name || !digestName.MatchString(e.Digest) || e.Size < 0 {
		return entry{}, time.Time{}, errDamaged
	}
	return e, info.ModTime(), nil
}

var errDamaged = errors.New("damaged")

// open returns an entry and its content, which stays readable even if it is
// removed meanwhile. What is damaged is removed and counts as missing.
func (c *cache) open(key string) (*os.File, entry, bool) {
	name := entryName(key)
	e, touched, err := c.readEntry(name)
	if err != nil {
		if errors.Is(err, errDamaged) {
			c.mu.Lock()
			c.removeLocked(name)
			c.mu.Unlock()
		}
		return nil, entry{}, false
	}
	f, err := os.Open(c.blobPath(e.Digest))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			c.mu.Lock()
			if now, _, err := c.readEntry(name); err == nil && now.Digest == e.Digest {
				c.removeLocked(name)
			}
			c.mu.Unlock()
		}
		return nil, entry{}, false
	}
	if info, err := f.Stat(); err != nil || info.Size() != e.Size {
		f.Close()
		c.discard(e.Digest)
		return nil, entry{}, false
	}
	used, touch := c.use(name, &e, touched)
	if touch {
		_ = os.Chtimes(c.entryPath(name), used, used)
	}
	return f, e, true
}

// has says whether there is an entry, without using it.
func (c *cache) has(key string) bool {
	e, _, err := c.readEntry(entryName(key))
	if err != nil {
		return false
	}
	info, err := os.Stat(c.blobPath(e.Digest))
	return err == nil && info.Size() == e.Size
}

// use records that an entry is used, and says whether its file should say so.
func (c *cache) use(name string, e *entry, touched time.Time) (used time.Time, touch bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	h := c.entries[name]
	if h == nil {
		// Either it has not been counted yet, or it has just been removed.
		now, _, err := c.readEntry(name)
		if err != nil || now.Digest != e.Digest {
			e.checked = e.Fetched
			return used, false
		}
		h = c.addLocked(name, *e, touched)
	}
	h.used = c.now()
	e.checked = h.checked
	if touch = h.used.Sub(h.touched) > touchEvery; touch {
		h.touched = h.used
	}
	return h.used, touch
}

func (c *cache) addLocked(name string, e entry, touched time.Time) *held {
	h := &held{kind: e.kind(), digest: e.Digest, size: e.Size, used: touched, touched: touched, checked: e.Fetched, base: e.Base}
	c.entries[name] = h
	c.useLocked(e.Digest, e.Size, e.Base)
	if e.Base {
		c.baseEntries++
	}
	return h
}

func (c *cache) useLocked(digest string, size int64, base bool) {
	b := c.blobs[digest]
	if b == nil {
		b = &blob{size: size}
		c.blobs[digest] = b
		c.bytes += size
	}
	b.users++
	if base {
		if b.bases++; b.bases == 1 {
			c.baseBytes += b.size
		}
	}
}

func (c *cache) unuseLocked(digest string, base bool) {
	b := c.blobs[digest]
	if b == nil {
		return
	}
	if base {
		if b.bases--; b.bases == 0 {
			c.baseBytes -= b.size
		}
	}
	if b.users--; b.users > 0 {
		return
	}
	delete(c.blobs, digest)
	c.bytes -= b.size
	_ = os.Remove(c.blobPath(digest))
}

// letGoLocked is what an entry that is gone no longer holds.
func (c *cache) letGoLocked(h *held) {
	if h.base {
		c.baseEntries--
	}
	c.unuseLocked(h.digest, h.base)
}

// removeLocked removes an entry, and its content if nothing else has it.
func (c *cache) removeLocked(name string) {
	_ = os.Remove(c.entryPath(name))
	if h := c.entries[name]; h != nil {
		delete(c.entries, name)
		c.letGoLocked(h)
	}
}

// inBase says whether the entry of a name is in the base library, also before
// it has been counted.
func (c *cache) inBase(name string) bool {
	c.mu.Lock()
	h := c.entries[name]
	c.mu.Unlock()
	if h != nil {
		return h.base
	}
	e, _, err := c.readEntry(name)
	return err == nil && e.Base
}

// discard removes content that is not what it should be, with its entries.
func (c *cache) discard(digest string) {
	c.logf("cache: the content %s is damaged and has been removed", digest)
	c.mu.Lock()
	defer c.mu.Unlock()
	for name, h := range c.entries {
		if h.digest == digest {
			c.removeLocked(name)
		}
	}
	_ = os.Remove(c.blobPath(digest))
}

// checkedNow records that an entry is current.
func (c *cache) checkedNow(key string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if h := c.entries[entryName(key)]; h != nil {
		h.checked = c.now()
	}
}

// A part is content that is being written.
type part struct {
	cache   *cache
	file    *os.File
	hash    hash.Hash
	size    int64
	counted int64 // of it, as coming
	kept    bool  // its file has become a blob
}

func (c *cache) create() (*part, error) {
	f, err := os.CreateTemp(filepath.Join(c.dir, "new"), "part-*")
	if err != nil {
		return nil, err
	}
	return &part{cache: c, file: f, hash: sha256.New()}, nil
}

var errNoRoom = errors.New("there is no room")

// full: what could not be written does not fit.
func full(err error) bool { return errors.Is(err, errNoRoom) || diskFull(err) }

// Write looks whether there is still room: others are being written as well.
func (p *part) Write(data []byte) (int, error) {
	n, err := p.file.Write(data)
	p.hash.Write(data[:n])
	before := p.size
	p.size += int64(n)
	c := p.cache
	c.mu.Lock()
	c.countLocked(p, p.size)
	crowded := c.coming > c.limit
	c.mu.Unlock()
	if err == nil && (crowded || p.size/lookEvery > before/lookEvery && !c.room(0)) {
		err = errNoRoom
	}
	return n, err
}

// countLocked counts a part as coming, in place of as much as it was before.
func (c *cache) countLocked(p *part, size int64) {
	c.coming += size - p.counted
	p.counted = size
}

// drop closes the file, which may be read until then even if it is a blob by
// now.
func (p *part) drop() {
	p.file.Close()
	if !p.kept {
		_ = os.Remove(p.file.Name())
	}
	p.cache.mu.Lock()
	defer p.cache.mu.Unlock()
	p.cache.countLocked(p, 0)
}

func (p *part) digest() string { return hex.EncodeToString(p.hash.Sum(nil)) }

// keep makes a part the content of an entry, in place of what the entry had.
func (c *cache) keep(p *part, e entry) (entry, error) {
	e.Digest, e.Size = p.digest(), p.size
	// What a repository gives again for an entry of the base library stays there.
	e.Base = e.Base || c.inBase(entryName(e.Key))
	if c.durable {
		if err := p.file.Sync(); err != nil {
			return entry{}, err
		}
	}
	written, err := c.write(e, c.durable)
	if err != nil {
		return entry{}, err
	}
	defer os.Remove(written)
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.adoptLocked(p); err != nil {
		return entry{}, err
	}
	return e, c.placeLocked(written, e)
}

// write writes an entry's file, but not yet in its place.
func (c *cache) write(e entry, durable bool) (string, error) {
	data, err := json.Marshal(e)
	if err != nil {
		return "", err
	}
	if len(data) > maxEntryFile {
		return "", errors.New("an entry is too large")
	}
	f, err := os.CreateTemp(filepath.Join(c.dir, "new"), "entry-*")
	if err != nil {
		return "", err
	}
	_, err = f.Write(data)
	if err == nil && durable {
		err = f.Sync()
	}
	if closed := f.Close(); err == nil {
		err = closed
	}
	if err != nil {
		_ = os.Remove(f.Name())
		return "", err
	}
	return f.Name(), nil
}

// adoptLocked makes a part's file a blob, in place of one that is there: they
// are the same, unless the one that is there has been damaged.
func (c *cache) adoptLocked(p *part) error {
	path := c.blobPath(p.digest())
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	if err := os.Rename(p.file.Name(), path); err != nil {
		return err
	}
	p.kept = true
	c.countLocked(p, 0) // as it counts with the blobs
	return nil
}

// placeLocked puts an entry's file in its place. Its blob is there.
func (c *cache) placeLocked(written string, e entry) error {
	name := entryName(e.Key)
	path := c.entryPath(name)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	// The time of the file is when it was used.
	now := c.now()
	if err := os.Chtimes(written, now, now); err != nil {
		return err
	}
	old := c.entries[name]
	if old == nil {
		// It may be one that has not been counted yet.
		if before, touched, err := c.readEntry(name); err == nil {
			old = c.addLocked(name, before, touched)
		}
	}
	if err := os.Rename(written, path); err != nil {
		return err
	}
	c.addLocked(name, e, now)
	if old != nil {
		c.letGoLocked(old)
	}
	if c.bytes-c.baseBytes > c.limit || len(c.entries) > c.most {
		select {
		case c.crowded <- struct{}{}:
		default:
		}
	}
	return nil
}

// room says whether something of this size may be written. On a disk that is
// nearly full, what has not been used for the longest time makes room for it,
// if that is enough.
func (c *cache) room(size int64) bool {
	free, known := c.free(c.dir)
	if !known {
		return true
	}
	lacking := max(size, 0) + c.minFree - free
	if lacking <= 0 {
		return true
	}
	select {
	case <-c.counted:
	default:
		return false
	}
	c.mu.Lock()
	enough := c.bytes-c.baseBytes >= lacking
	c.mu.Unlock()
	return enough && c.makeRoom(lacking, 0) >= lacking
}

// makeRoom removes what has not been used for the longest time until that much
// is free and that many entries are gone, and returns how much is. The base
// library is left as it is.
func (c *cache) makeRoom(size int64, number int) int64 {
	c.mu.Lock()
	names := make([]string, 0, len(c.entries))
	used := make(map[string]time.Time, len(c.entries))
	for name, h := range c.entries {
		if h.base {
			continue
		}
		names = append(names, name)
		used[name] = h.used
	}
	c.mu.Unlock()
	slices.SortFunc(names, func(a, b string) int { return cmp.Or(used[a].Compare(used[b]), strings.Compare(a, b)) })
	freed, removed := c.remove(names, func(name string, h *held, freed int64, removed int) bool {
		return !h.base && (freed < size || removed < number) && h.used.Equal(used[name]) // not used meanwhile
	})
	if removed > 0 {
		c.logf("cache: made room: removed %d entries, %d MiB, that had not been used for the longest time", removed, freed>>20)
	}
	return freed
}

// remove removes those of the entries that it is told to, knowing how much has
// become free and how many are gone so far.
func (c *cache) remove(names []string, which func(name string, h *held, freed int64, removed int) bool) (freed int64, removed int) {
	for len(names) > 0 {
		next := names[:min(portion, len(names))]
		names = names[len(next):]
		c.mu.Lock()
		before := c.bytes
		for _, name := range next {
			if h := c.entries[name]; h != nil && which(name, h, freed+before-c.bytes, removed) {
				c.removeLocked(name)
				removed++
			}
		}
		freed += before - c.bytes
		c.mu.Unlock()
	}
	return freed, removed
}

// clean removes what an administrator wants to have removed: of the cache
// unless the scope says the base library, or all.
func (c *cache) clean(ctx context.Context, kinds []api.Kind, unused time.Duration, scope string) (api.CleanResult, error) {
	select {
	case <-c.counted:
	case <-ctx.Done():
		return api.CleanResult{}, ctx.Err()
	}
	c.mu.Lock()
	names := slices.Collect(maps.Keys(c.entries))
	c.mu.Unlock()
	limit := c.now().Add(-unused)
	freed, removed := c.remove(names, func(_ string, h *held, _ int64, _ int) bool {
		return inScope(h.base, scope) && (len(kinds) == 0 || slices.Contains(kinds, h.kind)) && (unused <= 0 || !h.used.After(limit))
	})
	return api.CleanResult{Entries: removed, Bytes: freed}, nil
}

// inScope says whether an entry is of a scope: the cache by default.
func inScope(base bool, scope string) bool {
	switch scope {
	case api.ScopeAll:
		return true
	case api.ScopeBase:
		return base
	}
	return !base
}

func (c *cache) usage() api.CacheUsage {
	// An import that waits to be reviewed is held, so that nothing goes to make
	// room for it; it is not here yet, and is not said to be.
	c.reviewMu.Lock()
	var waiting *arrival
	if c.review != nil {
		waiting = c.review.arrival
	}
	c.reviewMu.Unlock()
	c.mu.Lock()
	defer c.mu.Unlock()
	usage := api.CacheUsage{Bytes: c.bytes, LimitBytes: c.limit, Entries: len(c.entries), BaseBytes: c.baseBytes, BaseEntries: c.baseEntries, LimitEntries: c.most}
	if waiting != nil {
		for digest := range waiting.brought {
			if b := c.blobs[digest]; b != nil && b.users == 1 {
				usage.Bytes -= b.size
				if waiting.base && b.bases == 1 {
					usage.BaseBytes -= b.size
				}
			}
		}
	}
	for _, kind := range api.Kinds {
		usage.Kinds = append(usage.Kinds, api.KindUsage{Kind: kind})
	}
	for _, h := range c.entries {
		if i := slices.Index(api.Kinds, h.kind); i >= 0 {
			usage.Kinds[i].Bytes += h.size
			usage.Kinds[i].Entries++
			if h.base {
				usage.Kinds[i].BaseBytes += h.size
				usage.Kinds[i].BaseEntries++
			}
		}
	}
	select {
	case <-c.counted:
	default:
		usage.Counting = true
	}
	return usage
}

// count finds out what was there before this process, and removes what nothing
// refers to.
func (c *cache) count() error {
	err := c.walk(filepath.Join(c.dir, "entries"), 2, func(name string) error {
		e, touched, err := c.readEntry(name)
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.entries[name] != nil {
			return nil // written or used since the start
		}
		if err == nil {
			var info os.FileInfo
			if info, err = os.Lstat(c.blobPath(e.Digest)); err == nil && info.Size() == e.Size {
				if _, err := os.Lstat(c.entryPath(name)); err == nil { // it has not been removed just now
					c.addLocked(name, e, touched)
				}
				return nil
			}
		}
		if err == nil || errors.Is(err, errDamaged) || errors.Is(err, fs.ErrNotExist) {
			_ = os.Remove(c.entryPath(name))
			return nil
		}
		return err
	})
	if err != nil {
		return err
	}
	return c.walk(filepath.Join(c.dir, "blobs"), 1, func(name string) error {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.blobs[filepath.Base(name)] == nil {
			_ = os.Remove(filepath.Join(c.dir, "blobs", filepath.FromSlash(name)))
		}
		return nil
	})
}

// walk visits the files that are so many directories down, by their names
// below the root.
func (c *cache) walk(root string, depth int, visit func(name string) error) error {
	dir, err := os.Open(root)
	if err != nil {
		return err
	}
	defer dir.Close()
	for {
		// Not all at once: there may be very many.
		list, ended := dir.ReadDir(1000)
		for _, item := range list {
			if err := c.ctx.Err(); err != nil {
				return err
			}
			var err error
			switch {
			case depth > 0 && item.IsDir():
				err = c.walk(filepath.Join(root, item.Name()), depth-1, func(name string) error { return visit(item.Name() + "/" + name) })
			case depth == 0 && item.Type().IsRegular():
				err = visit(item.Name())
			}
			if err != nil {
				return err
			}
		}
		if errors.Is(ended, io.EOF) {
			return nil
		}
		if ended != nil {
			return ended
		}
	}
}
