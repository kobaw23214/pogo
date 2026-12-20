package webdeps

import (
	"bytes"
	"cmp"
	"context"
	"crypto/md5"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"hash"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"time"

	api "github.com/yosukeno/pogo/webdeps"
)

// A fetch brings one thing from a repository into the cache. Whoever asks for
// it meanwhile waits for the same fetch, and a file can be read while it comes.
type fetch struct {
	p    *Proxy
	key  string
	stop context.CancelCauseFunc

	mu       sync.Mutex
	users    int
	idle     *time.Timer   // ends a fetch that nobody waits for any more
	wake     chan struct{} // closed, and another one made, when anything below changes
	part     *part         // of a file that is coming
	size     int64         // of it, as the repository says, or -1
	readable int64         // of it
	complete bool          // all of it is readable
	over     bool
	entry    entry    // when over
	fail     *failure // when over and there is none
}

var errAbandoned = errors.New("nobody waits for it any more")

// join finds the fetch of a key that is under way, or begins one. The caller
// leaves it when it has what it wants.
func (p *Proxy) join(key string, limit time.Duration, bring func(ctx context.Context, f *fetch) (entry, *failure)) (*fetch, func()) {
	p.mu.Lock()
	defer p.mu.Unlock()
	f := p.fetches[key]
	if f == nil {
		ctx, stop := context.WithCancelCause(p.ctx)
		f = &fetch{p: p, key: key, stop: stop, wake: make(chan struct{}), size: -1}
		if p.closed {
			stop(nil)
			f.over, f.fail, f.users = true, goneAway(), 1
			return f, func() {}
		}
		p.fetches[key] = f
		p.running.Go(func() {
			defer stop(nil)
			ctx, cancel := context.WithTimeout(ctx, limit)
			defer cancel()
			e, fail := f.run(ctx, bring)
			p.mu.Lock()
			if p.fetches[key] == f {
				delete(p.fetches, key) // what comes now finds it in the cache
			}
			p.mu.Unlock()
			f.end(e, fail)
		})
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.users++
	f.notLeftLocked()
	return f, f.leave
}

// run is bring, but that a mistake in reading what a repository sent does not
// end the proxy.
func (f *fetch) run(ctx context.Context, bring func(ctx context.Context, f *fetch) (entry, *failure)) (e entry, fail *failure) {
	defer func() {
		if caught := recover(); caught != nil {
			if f.p.faults.allows(time.Now()) {
				f.p.opts.Logf("a fetch failed: %v\n%s", caught, debug.Stack())
			}
			fail = internalFailure()
		}
	}()
	return bring(ctx, f)
}

func internalFailure() *failure {
	return &failure{status: http.StatusInternalServerError, code: api.ProblemInternal, text: "the dependency proxy failed"}
}

func (f *fetch) changedLocked() {
	close(f.wake)
	f.wake = make(chan struct{})
}

func (f *fetch) end(e entry, fail *failure) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.over, f.entry, f.fail = true, e, fail
	f.changedLocked()
	f.notLeftLocked()
	if f.users == 0 {
		f.dropLocked()
	}
}

func (f *fetch) leave() {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.users--; f.users > 0 {
		return
	}
	if f.over {
		f.dropLocked()
		return
	}
	// It goes on for a while: whoever has gone may come back. But not all that
	// a build can leave.
	after := f.p.limits.abandon
	if f.p.left.Add(1) > maxLeft {
		after = 0
	}
	f.idle = time.AfterFunc(after, f.abandon)
}

// notLeftLocked: somebody waits for it again, or it has ended.
func (f *fetch) notLeftLocked() {
	if f.idle != nil {
		f.idle.Stop()
		f.idle = nil
		f.p.left.Add(-1)
	}
}

func (f *fetch) abandon() {
	f.p.mu.Lock()
	defer f.p.mu.Unlock()
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.users > 0 || f.over {
		return
	}
	if f.p.fetches[f.key] == f {
		delete(f.p.fetches, f.key) // who asks for it now begins another one
	}
	f.stop(errAbandoned)
}

func (f *fetch) dropLocked() {
	if f.part != nil {
		f.part.drop()
		f.part = nil
	}
}

// wait is for what is of no use before it is whole.
func (f *fetch) wait(ctx context.Context) (entry, *failure) {
	for {
		f.mu.Lock()
		over, e, fail, wake := f.over, f.entry, f.fail, f.wake
		f.mu.Unlock()
		if over {
			return e, fail
		}
		select {
		case <-wake:
		case <-ctx.Done():
			return entry{}, goneAway()
		}
	}
}

func goneAway() *failure {
	return &failure{status: http.StatusServiceUnavailable, text: "this is not being asked for any more"}
}

// begin lets a file be read while it comes. All but its last byte is: whether
// it is the right file is known only when it is whole, and until then nobody
// shall have all of it.
func (f *fetch) begin(p *part, size int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.part, f.size = p, size
	f.changedLocked()
}

func (f *fetch) came(written int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if next := written - 1; next > f.readable {
		f.readable = next
		f.changedLocked()
	}
}

func (f *fetch) whole(size int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.readable, f.complete = size, true
	f.changedLocked()
}

// A sum is what a repository's own index says about a file.
type sum struct {
	make  func() hash.Hash
	value string // in hexadecimal
}

var sumKinds = map[string]func() hash.Hash{
	"sha512": sha512.New, "sha384": sha512.New384, "sha256": sha256.New, "sha1": sha1.New, "md5": md5.New,
}

// sumOrder is from the strongest.
var sumOrder = []string{"sha512", "sha384", "sha256", "sha1", "md5"}

// newSum takes a value in hexadecimal. It is nil for one that cannot be.
func newSum(kind, value string) *sum {
	create := sumKinds[kind]
	if create == nil {
		return nil
	}
	if raw, err := hex.DecodeString(value); err != nil || len(raw) != create().Size() {
		return nil
	}
	return &sum{make: create, value: strings.ToLower(value)}
}

// newSum64 takes one in base64, as npm has them.
func newSum64(kind, value string) *sum {
	raw, err := base64.StdEncoding.DecodeString(value)
	if err != nil {
		return nil
	}
	return newSum(kind, hex.EncodeToString(raw))
}

// matches reads what is in the cache. Of the SHA-256 it need not.
func (s *sum) matches(f *os.File, e entry) bool {
	if s == nil {
		return true
	}
	if len(s.value) == sha256.Size*2 {
		return s.value == e.Digest
	}
	h := s.make()
	_, err := io.Copy(h, f)
	if _, back := f.Seek(0, io.SeekStart); back != nil || err != nil {
		return false
	}
	return hex.EncodeToString(h.Sum(nil)) == s.value
}

// content is something that never changes.
type content struct {
	key   string
	kind  api.Kind
	media string
	up    *upstream // nil: only what is in the cache
	// target is where it is at the repository.
	target *url.URL
	want   *sum // if it is known
}

// send answers with it: from the cache, or as it comes from the repository. A
// failure is returned only if nothing has been answered yet.
func (p *Proxy) send(w http.ResponseWriter, r *http.Request, c content) *failure {
	for range 2 {
		if file, e, ok := p.cached(c); ok {
			defer file.Close()
			p.serveFile(w, r, file, e, c.media)
			return nil
		}
		if c.up == nil {
			return notConfigured(c.kind)
		}
		answered, fail := p.sendComing(w, r, c)
		if answered || fail != nil {
			return fail
		}
		// It had come just before. Unless it has gone again, it is there now.
	}
	return internalFailure()
}

// sendComing answers with what comes from the repository, if it has not come by
// now.
func (p *Proxy) sendComing(w http.ResponseWriter, r *http.Request, c content) (answered bool, fail *failure) {
	f, leave := p.join(c.key, p.limits.file, func(ctx context.Context, f *fetch) (entry, *failure) {
		if file, e, ok := p.cached(c); ok {
			file.Close()
			return e, nil
		}
		return p.download(ctx, f, c)
	})
	defer leave()
	for {
		f.mu.Lock()
		coming, size, over, fail, wake := f.part, f.size, f.over, f.fail, f.wake
		f.mu.Unlock()
		switch {
		case fail != nil:
			return false, fail
		case coming != nil:
			if fail := f.stream(w, r, coming.file, size, c.media); fail != nil {
				p.note(r, c.kind, fail)
				panic(http.ErrAbortHandler) // what was sent looks whole to nobody
			}
			return true, nil
		case over:
			return false, nil
		}
		select {
		case <-wake:
		case <-r.Context().Done():
			return false, goneAway()
		}
	}
}

func (p *Proxy) cached(c content) (*os.File, entry, bool) {
	file, e, ok := p.cache.open(c.key)
	if ok && !c.want.matches(file, e) {
		file.Close()
		return nil, entry{}, false
	}
	return file, e, ok
}

// download is one attempt to get a file.
func (p *Proxy) download(ctx context.Context, f *fetch, c content) (entry, *failure) {
	a, fail := p.ask(ctx, c.up, c.target, http.Header{"Accept": {"*/*"}, "Accept-Encoding": {"identity"}}, p.limits.answer)
	if fail != nil {
		return entry{}, fail
	}
	defer a.close()
	if fail := a.looksLikeAFile(); fail != nil {
		return entry{}, fail
	}
	if a.ContentLength > p.opts.MaxFile {
		return entry{}, p.tooLarge(a, p.opts.MaxFile)
	}
	if !p.cache.room(a.ContentLength) {
		return entry{}, noRoom()
	}
	part, err := p.cache.create()
	if err != nil {
		return entry{}, p.diskFailure(err)
	}
	f.begin(part, a.ContentLength) // which it belongs to from here
	var also io.Writer = io.Discard
	var check hash.Hash
	if c.want != nil {
		check = c.want.make()
		also = check
	}
	buffer := make([]byte, 64<<10)
	for {
		n, err := a.Read(buffer)
		if n > 0 {
			if part.size+int64(n) > p.opts.MaxFile {
				return entry{}, p.tooLarge(a, p.opts.MaxFile)
			}
			if _, err := part.Write(buffer[:n]); err != nil {
				return entry{}, p.diskFailure(err)
			}
			_, _ = also.Write(buffer[:n])
			f.came(part.size)
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return entry{}, c.up.explain(a.ctx, err, hostName(a.Request.URL))
		}
	}
	if check != nil && hex.EncodeToString(check.Sum(nil)) != c.want.value {
		fail := &failure{status: http.StatusBadGateway, code: api.ProblemMismatch, host: hostName(a.Request.URL)}
		fail.text = "the " + title(c.kind) + " repository gave out something else than its index says"
		return entry{}, fail
	}
	f.whole(part.size)
	e, err := p.cache.keep(part, entry{Key: c.key, Fixed: true, Fetched: p.opts.now().UTC(), Origin: c.up.origin})
	if err != nil {
		return entry{}, p.diskFailure(err)
	}
	return e, nil
}

// looksLikeAFile: a page instead of the file is what somebody in between
// answers, such as a place to sign in.
func (a *answer) looksLikeAFile() *failure {
	if encoding := a.Header.Get("Content-Encoding"); encoding != "" && strings.ToLower(encoding) != "identity" {
		return a.up.badAnswer(a.Request.URL, "it sent a file in an encoding that was not asked for")
	}
	if media, _, _ := mime.ParseMediaType(a.Header.Get("Content-Type")); media == "text/html" || media == "application/xhtml+xml" {
		return a.up.badAnswer(a.Request.URL, "it sent a web page instead of the file")
	}
	return nil
}

func (p *Proxy) tooLarge(a *answer, limit int64) *failure {
	f := refused(api.ProblemTooLarge, "this is larger than the %d MiB that the dependency proxy takes", limit>>20)
	f.host = hostName(a.Request.URL)
	return f
}

func noRoom() *failure {
	return &failure{status: http.StatusInsufficientStorage, code: api.ProblemDisk, text: "the dependency proxy's disk is full"}
}

func (p *Proxy) diskFailure(err error) *failure {
	if p.faults.allows(time.Now()) {
		p.opts.Logf("the cache could not be read or written: %v", err)
	}
	if full(err) {
		return noRoom()
	}
	f := internalFailure()
	f.code = api.ProblemDisk
	return f
}

// stream answers with a file that is still coming. Unless all of it has been
// sent, the answer must not be finished: it may have no length, and would look
// whole.
func (f *fetch) stream(w http.ResponseWriter, r *http.Request, file io.ReaderAt, size int64, media string) *failure {
	header := w.Header()
	header.Set("Content-Type", media)
	header.Set("Cache-Control", "public, max-age=31536000, immutable")
	if size >= 0 {
		header.Set("Content-Length", strconv.FormatInt(size, 10))
	}
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodHead {
		return nil
	}
	control := http.NewResponseController(w)
	buffer := make([]byte, 64<<10)
	var sent int64
	for {
		f.mu.Lock()
		readable, complete, over, fail, wake := f.readable, f.complete, f.over, f.fail, f.wake
		f.mu.Unlock()
		last := f.p.until(readable - sent)
		for sent < readable {
			n, err := file.ReadAt(buffer[:min(int64(len(buffer)), readable-sent)], sent)
			if n == 0 && err != nil {
				return f.p.diskFailure(err)
			}
			deadline := f.p.until(0)
			if deadline.After(last) {
				deadline = last
			}
			if !giveUntil(w, r, deadline) {
				return goneAway()
			}
			if _, err := w.Write(buffer[:n]); err != nil {
				return goneAway()
			}
			sent += int64(n)
		}
		if complete {
			return nil
		}
		if over {
			return fail
		}
		_ = control.Flush()
		select {
		case <-wake:
		case <-r.Context().Done():
			return goneAway()
		}
	}
}

// until is when a reader has to have taken that much: not for ever, however
// slowly it reads.
func (p *Proxy) until(size int64) time.Time {
	return time.Now().Add(p.limits.write + time.Duration(size/p.limits.slowest)*time.Second)
}

// giveUntil sets when a reader has to have taken what is sent now. That it has
// gone stays so, whatever it would have had.
func giveUntil(w http.ResponseWriter, r *http.Request, deadline time.Time) bool {
	_ = http.NewResponseController(w).SetWriteDeadline(deadline)
	return r.Context().Err() == nil
}

// serveFile answers with something that is in the cache.
func (p *Proxy) serveFile(w http.ResponseWriter, r *http.Request, file *os.File, e entry, media string) {
	header := w.Header()
	header.Set("Content-Type", media)
	header.Set("ETag", `"`+e.Digest[:32]+`"`)
	if e.Fixed {
		header.Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		header.Set("Cache-Control", "no-cache")
	}
	if !giveUntil(w, r, p.until(e.Size)) {
		panic(http.ErrAbortHandler)
	}
	http.ServeContent(w, r, "", time.Time{}, file)
}

// What a connection takes at once, whether it is read or not.
const atOnce = 64 << 10

// sendMade answers with something that was made in memory, and releases that.
// What is larger waits on the disk for its reader, who may be slow: as many as
// there can be would take the memory from everybody else.
func (p *Proxy) sendMade(w http.ResponseWriter, r *http.Request, media string, body []byte, release func()) {
	size, sum := int64(len(body)), sha256.Sum256(body)
	var content io.ReadSeeker = bytes.NewReader(body)
	if size <= atOnce {
		release()
	} else if part, err := p.cache.create(); err == nil {
		defer part.drop()
		// On a full disk it stays in memory, so that there is an answer.
		if _, err := part.Write(body); err == nil {
			content, body = part.file, nil
			release()
		}
	}
	header := w.Header()
	header.Set("Content-Type", media)
	header.Set("ETag", `"`+hex.EncodeToString(sum[:16])+`"`)
	header.Set("Vary", "Accept")
	header.Set("Cache-Control", "no-cache")
	if !giveUntil(w, r, p.until(size)) {
		panic(http.ErrAbortHandler)
	}
	http.ServeContent(w, r, "", time.Time{}, content)
}

// A document is something that changes from time to time.
type document struct {
	key    string
	kind   api.Kind
	up     *upstream // nil: only what is in the cache
	target *url.URL
	accept string
	limit  int64
	// prepare looks at what came, and may make something else of it. Without
	// it, what came is kept as it is, and is not a web page. In memory it has
	// room for factor times as much.
	prepare func(raw []byte, media string, from *url.URL) ([]byte, string, *failure)
	factor  int64
	// problem is told of what did not keep the caller from getting something.
	problem func(*failure)
}

// document opens it: the one in the cache if that is recent, or if there is no
// other, else the one of the repository.
func (p *Proxy) document(ctx context.Context, d document) (*os.File, entry, *failure) {
	file, e, ok := p.cache.open(d.key)
	if ok && (d.up == nil || p.fresh(d, e)) {
		return file, e, nil
	}
	if ok {
		file.Close()
	}
	if d.up == nil {
		return nil, entry{}, notConfigured(d.kind)
	}
	for range 2 {
		f, leave := p.join(d.key, p.limits.page, func(ctx context.Context, _ *fetch) (entry, *failure) {
			return p.renew(ctx, d)
		})
		_, fail := f.wait(ctx)
		leave()
		if fail != nil && (fail.gone() || ctx.Err() != nil) {
			return nil, entry{}, fail
		}
		file, e, ok = p.cache.open(d.key)
		if ok && fail != nil && d.problem != nil {
			// Better an old one than none.
			stale := *fail
			stale.status, stale.code, stale.detail = http.StatusOK, api.ProblemStale, "the one in the cache was given out: "+cmp.Or(fail.detail, fail.text)
			d.problem(&stale)
		}
		if ok {
			return file, e, nil
		}
		if fail != nil {
			return nil, entry{}, fail
		}
		// It has been removed since the repository said that it is current.
	}
	return nil, entry{}, internalFailure()
}

func (p *Proxy) fresh(d document, e entry) bool {
	age := p.opts.now().Sub(e.checked)
	return e.Origin == d.up.origin && age >= 0 && age < p.opts.Fresh
}

// renew asks the repository whether there is another one.
func (p *Proxy) renew(ctx context.Context, d document) (entry, *failure) {
	file, old, ok := p.cache.open(d.key)
	if ok {
		file.Close()
		if p.fresh(d, old) {
			return old, nil
		}
	}
	header := http.Header{"Accept": {d.accept}}
	// What another repository said about its own does not count.
	if ok && old.Origin == d.up.origin {
		if old.ETag != "" {
			header.Set("If-None-Match", old.ETag)
		}
		if old.Modified != "" {
			header.Set("If-Modified-Since", old.Modified)
		}
	}
	patience := p.limits.answer
	if ok {
		patience = p.limits.patience
	}
	a, fail := p.ask(ctx, d.up, d.target, header, patience)
	if fail != nil {
		return entry{}, fail
	}
	defer a.close()
	if a.StatusCode == http.StatusNotModified {
		p.cache.checkedNow(d.key)
		return old, nil
	}
	if d.prepare == nil {
		if media, _, _ := mime.ParseMediaType(a.Header.Get("Content-Type")); media == "text/html" {
			return entry{}, d.up.badAnswer(a.Request.URL, "it sent a web page instead of the file")
		}
	}
	if a.ContentLength > d.limit {
		return entry{}, p.tooLarge(a, d.limit)
	}
	if !p.cache.room(a.ContentLength) {
		return entry{}, noRoom()
	}
	part, err := p.cache.create()
	if err != nil {
		return entry{}, p.diskFailure(err)
	}
	defer func() { part.drop() }()
	if fail := p.pour(part, a, d.limit); fail != nil {
		return entry{}, fail
	}
	e := entry{Key: d.key, Fetched: p.opts.now().UTC(), Origin: d.up.origin, ETag: a.Header.Get("ETag"), Modified: a.Header.Get("Last-Modified")}
	if len(e.ETag) > 512 {
		e.ETag = ""
	}
	if len(e.Modified) > 64 {
		e.Modified = ""
	}
	if d.prepare != nil {
		next, media, fail := p.prepare(ctx, d, part, a)
		if fail != nil {
			return entry{}, fail
		}
		if next != nil {
			part.drop()
			part = next
		}
		e.Media = media
	}
	if e, err = p.cache.keep(part, e); err != nil {
		return entry{}, p.diskFailure(err)
	}
	return e, nil
}

// prepare has a document looked at in memory, and returns what was made of it,
// if that is something else.
func (p *Proxy) prepare(ctx context.Context, d document, came *part, a *answer) (*part, string, *failure) {
	release, err := p.takeMemory(ctx, (1+d.factor)*came.size)
	if err != nil {
		return nil, "", p.memoryFailure(ctx, err)
	}
	defer release()
	raw := make([]byte, came.size)
	if _, err := came.file.ReadAt(raw, 0); err != nil && err != io.EOF {
		return nil, "", p.diskFailure(err)
	}
	media, _, _ := mime.ParseMediaType(a.Header.Get("Content-Type"))
	made, media, fail := d.prepare(raw, media, a.Request.URL)
	if fail != nil || made == nil {
		return nil, media, fail
	}
	next, err := p.cache.create()
	if err == nil {
		_, err = next.Write(made)
	}
	if err != nil {
		if next != nil {
			next.drop()
		}
		return nil, "", p.diskFailure(err)
	}
	return next, media, nil
}

func (p *Proxy) takeMemory(ctx context.Context, size int64) (func(), error) {
	if size <= smallBytes {
		return p.small.take(ctx, size)
	}
	return p.memory.take(ctx, size)
}

func (p *Proxy) memoryFailure(ctx context.Context, err error) *failure {
	if ctx.Err() != nil {
		return goneAway()
	}
	f := refused(api.ProblemTooLarge, "this is too large for the dependency proxy")
	f.detail = err.Error()
	return f
}

// pour copies what comes, up to a limit.
func (p *Proxy) pour(to io.Writer, a *answer, limit int64) *failure {
	buffer := make([]byte, 64<<10)
	var size int64
	for {
		n, err := a.Read(buffer)
		if size += int64(n); size > limit {
			return p.tooLarge(a, limit)
		}
		if n > 0 {
			if _, err := to.Write(buffer[:n]); err != nil {
				return p.diskFailure(err)
			}
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return a.up.explain(a.ctx, err, hostName(a.Request.URL))
		}
	}
}

// load reads a document that is in the cache into memory, until it is released,
// which may be done twice. What the caller makes of it has room for factor times
// as much.
func (p *Proxy) load(r *http.Request, file *os.File, e entry, factor int64) ([]byte, func(), *failure) {
	defer file.Close()
	leave, err := p.reading.enter(r.Context(), clientOf(r))
	if err != nil {
		return nil, nil, goneAway()
	}
	give, err := p.takeMemory(r.Context(), (1+factor)*e.Size)
	if err != nil {
		leave()
		return nil, nil, p.memoryFailure(r.Context(), err)
	}
	release := sync.OnceFunc(func() { give(); leave() })
	data := make([]byte, e.Size)
	if _, err := io.ReadFull(file, data); err != nil {
		release()
		return nil, nil, p.diskFailure(err)
	}
	return data, release, nil
}
