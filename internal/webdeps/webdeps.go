// Package webdeps is the dependency proxy of Web services.
//
// A build has no network but one on which there is nothing but this proxy. It
// gives builds what Maven, Go, pip and npm ask for, from four repositories that
// an administrator chooses, with the account the administrator entered, and
// keeps it for the next build. Without a repository it gives out what it has.
//
// Whoever is on the side of the builds is taken for hostile: a build runs
// whatever its project says. So that side only reads; what it asks for becomes
// an address only after it has been taken apart and checked; none of its
// headers goes to a repository and none of a repository's headers comes back;
// and what it is told never includes where a repository is or which account is
// used. A repository is trusted with what it gives out, but not with where else
// the proxy connects to: it goes to the hosts in the settings and nowhere else,
// at addresses that are public unless the settings say otherwise.
package webdeps

import (
	"cmp"
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	api "github.com/yosukeno/pogo/webdeps"
)

const (
	defaultCacheBytes = 10 << 30
	defaultFresh      = 5 * time.Minute
	defaultMaxFile    = 2 << 30

	// Requests to repositories at a time. One build cannot take all of them, also
	// with what it has left.
	maxFetches       = 64
	maxLeft          = 16 // fetches that nobody waits for
	requestsPerBuild = 32 // at a time; a build that asks for more waits
	readingPerBuild  = 4  // documents in memory, or waiting for room in it
	memoryBytes      = 192 << 20
	// What is small does not wait for what is large.
	smallBytes  = 2 << 20
	smallMemory = 24 << 20
	otherMemory = 76 << 20
)

// Options of a proxy. The zero value of each is its default.
type Options struct {
	StateDir   string        // private; required
	CacheBytes int64         // that the cache may take
	Fresh      time.Duration // for which something that may change is given out without asking again
	MaxFile    int64         // the largest file
	// Forbidden are networks that no repository is in, whatever the settings
	// allow: those that the rest of the installation is on.
	Forbidden []netip.Prefix
	Roots     *x509.CertPool // of certificates; nil is the system's
	Logf      func(format string, args ...any)
	// SeedDir has exports that the installation came with, which are imported
	// into the base library when the proxy starts (see seed.go).
	SeedDir string

	// For tests.
	resolve  func(ctx context.Context, host string) ([]netip.Addr, error)
	reach    func(netip.Addr) bool // also these addresses
	now      func() time.Time
	limits   *limits
	volatile bool // do not wait for the disk
}

// Memory is what a proxy with these options takes at most, if what is garbage is
// collected as soon as it would take more: documents, the cache's index, and the
// rest.
func (o Options) Memory() int64 {
	return memoryBytes + smallMemory + otherMemory + entryBytes*mostEntries(cmp.Or(o.CacheBytes, defaultCacheBytes))
}

// limits are how long and how much.
type limits struct {
	connect  time.Duration // to one address, and for the certificate
	answer   time.Duration // until a repository begins to
	patience time.Duration // until it begins to, if there is an old one of what is asked for
	stall    time.Duration // between two pieces of an answer
	file     time.Duration // for all of a file
	page     time.Duration // for all of anything else
	write    time.Duration // until a reader takes the next piece
	abandon  time.Duration // that a fetch goes on when nobody waits for it any more
	retry    time.Duration // before the second try
	outage   time.Duration // that a repository is not asked after there was no connection
	test     time.Duration // for one step of a connection test
	pageSize int64         // of what is read into memory
	minFree  int64         // left on the disk
	slowest  int64         // bytes a second that a reader has to take
}

var defaultLimits = limits{
	connect: 10 * time.Second, answer: 2 * time.Minute, patience: 15 * time.Second, stall: time.Minute, file: 30 * time.Minute, page: 5 * time.Minute,
	write: 2 * time.Minute, abandon: 20 * time.Second, retry: 500 * time.Millisecond, outage: 15 * time.Second, test: 10 * time.Second,
	pageSize: 64 << 20, minFree: 512 << 20, slowest: 64 << 10,
}

// A Proxy gives builds their dependencies.
type Proxy struct {
	opts     Options
	limits   limits
	settings *settings
	cache    *cache
	problems problems
	logged   ration // of problems
	faults   ration // of this proxy's own
	memory   *budget
	small    *budget // of the memory for what is small
	builds   *turns
	reading  *turns
	slots    chan struct{} // of requests to repositories
	left     atomic.Int32  // fetches that go on although nobody waits for them

	ctx  context.Context // ends with the proxy
	stop context.CancelFunc
	lock *os.File // of the state directory

	mu      sync.Mutex
	fetches map[string]*fetch // by key
	closed  bool
	running sync.WaitGroup

	fillMu sync.Mutex
	fill   *fillJob // that goes on, or the last one

	seeds *seeds // nil without a seed directory

	versionTurn chan struct{} // of asking which versions there are, one at a time
}

// New opens a state directory. One proxy has it at a time.
func New(opts Options) (*Proxy, error) {
	if !filepath.IsAbs(opts.StateDir) {
		return nil, errors.New("the state directory must be an absolute path")
	}
	if opts.CacheBytes == 0 {
		opts.CacheBytes = defaultCacheBytes
	}
	if opts.Fresh == 0 {
		opts.Fresh = defaultFresh
	}
	if opts.MaxFile == 0 {
		opts.MaxFile = defaultMaxFile
	}
	if opts.CacheBytes < 0 || opts.Fresh < 0 || opts.MaxFile < 0 {
		return nil, errors.New("limits cannot be negative")
	}
	var err error
	if opts.SeedDir, err = seedDir(opts.SeedDir); err != nil {
		return nil, err
	}
	// One file must not empty the cache.
	opts.MaxFile = min(opts.MaxFile, max(opts.CacheBytes/2, 1))
	if opts.Logf == nil {
		opts.Logf = log.Printf
	}
	if opts.now == nil {
		opts.now = time.Now
	}
	p := &Proxy{
		opts: opts, limits: defaultLimits,
		memory: newBudget(memoryBytes), small: newBudget(smallMemory), builds: newTurns(requestsPerBuild), reading: newTurns(readingPerBuild),
		slots: make(chan struct{}, maxFetches), fetches: map[string]*fetch{}, versionTurn: make(chan struct{}, 1),
	}
	if opts.limits != nil {
		p.limits = *opts.limits
	}
	if err := os.MkdirAll(opts.StateDir, 0o700); err != nil {
		return nil, err
	}
	if err := os.Chmod(opts.StateDir, 0o700); err != nil {
		return nil, err
	}
	if p.lock, err = lockDir(opts.StateDir); err != nil {
		return nil, fmt.Errorf("the state directory cannot be locked: %w", err)
	}
	p.ctx, p.stop = context.WithCancel(context.Background())
	if p.settings, err = p.loadSettings(filepath.Join(opts.StateDir, "repositories.json")); err == nil {
		p.cache, err = newCache(p.ctx, filepath.Join(opts.StateDir, "cache"), opts.CacheBytes, p.limits.minFree, !opts.volatile, opts.now, opts.Logf)
	}
	if err != nil {
		p.stop()
		p.lock.Close()
		return nil, err
	}
	p.cache.memory = p.memory
	if opts.SeedDir != "" {
		p.seeds = newSeeds(opts.SeedDir, opts.StateDir)
		p.running.Go(p.seed)
	}
	return p, nil
}

// Close stops what is under way and waits for it.
func (p *Proxy) Close() error {
	p.mu.Lock()
	p.closed = true
	p.mu.Unlock()
	p.stop()
	p.running.Wait()
	p.cache.close()
	p.settings.close()
	return p.lock.Close()
}

// Builds is the listener's handler on the side of the builds.
func (p *Proxy) Builds() http.Handler { return http.HandlerFunc(p.serveBuild) }

// A repository knows one kind's protocol.
type repository interface {
	// serve answers a request for what is below the kind's prefix; the path is
	// escaped. A failure is returned only if nothing has been answered yet.
	serve(p *Proxy, up *upstream, w http.ResponseWriter, r *http.Request, path string) *failure
	// refuse says why a build does not get what it asked for, in the way that
	// its tool shows to who reads the build's output.
	refuse(w http.ResponseWriter, r *http.Request, f *failure)
	// valid says whether something can be in the cache under a name of this
	// kind, which an import asks.
	valid(name string, e entry) bool
	// probe finds out whether a repository of the kind is at an address.
	probe(ctx context.Context, p *Proxy, up *upstream) api.Check
}

var repositories = map[api.Kind]repository{
	api.Maven: maven{}, api.Go: golang{}, api.PyPI: pypi{}, api.NPM: npm{},
}
