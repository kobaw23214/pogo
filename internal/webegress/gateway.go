// Package webegress is the egress gateway of Web services
// (docs/design/web-services-egress.md §3).
//
// A service that may reach outside has a second network, on which this gateway
// has taken over the address that the service's default route and DNS go
// through. The rules of its setup send it every TCP connection and every DNS
// question that the service sends, to whichever address. It knows the service
// by the sender's address, decides by the service's policy, and makes what it
// allows itself, from its own network: a service never has a route out.
//
// Whoever is behind a service is taken for hostile: it may run anything. So the
// gateway never connects to the installation's networks or to its own, whatever
// a policy says, nor to this machine but at its own addresses on a port that a
// policy names, never one of the platform's; a name on a list is reached only
// at the addresses that the gateway itself answered for it, and TLS there must
// be for that name; and what it keeps of a connection is where it went and how
// much, never what was in it.
package webegress

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	api "github.com/yosukeno/pogo/webegress"
)

const (
	defaultMaxConnections = 8192
	defaultMaxPerService  = 512
	defaultDialTimeout    = 10 * time.Second
	defaultLogDays        = 14
	defaultLogBytes       = 200 << 20

	// An address that the gateway answered for a name is remembered at least
	// this long, longer if the answer said so, but never longer than a week.
	rememberAtLeast = time.Hour
	rememberAtMost  = 7 * 24 * time.Hour
	// Addresses remembered for one service: a list with *.example.com could
	// otherwise have it remember without end. A service that may go anywhere
	// asks nothing of them, and keeps a few only to log its connections' names.
	maxAnswers     = 4096
	maxOpenAnswers = 256
	// Addresses of one answer that a service is given and that are
	// remembered: an answer may have thousands, more than a program needs.
	maxAnswerAddresses = 32

	// The runner puts the gateway on networks while it runs, and Docker Desktop
	// may change what its names for the host mean.
	refreshEvery = 15 * time.Second
	namesEvery   = time.Minute
	maxHosts     = 16
)

// Options of a gateway. The zero value of a limit is its default.
type Options struct {
	// StateDir is private and persistent: the services, the addresses answered
	// for them, and the log. Required.
	StateDir string
	// Pool is the range that egress networks are cut from, the runner's
	// -website-pool. Required.
	Pool netip.Prefix
	// Forbid are networks that no service reaches, whatever its policy says:
	// those this installation is on, and the host's addresses.
	Forbid []netip.Prefix
	// Upstream is the DNS server that questions are passed on to. Required.
	Upstream netip.AddrPort

	MaxConnections int           // connections out at a time, of all services
	MaxPerService  int           // of one service
	DialTimeout    time.Duration // for a connection out to be made
	LogDays        int           // that the day files of the log are kept
	LogBytes       int64         // that the day files take together

	Version string
	Logf    func(format string, args ...any)
	// Minutes takes a line for each minute with something in the log, with its
	// sums, for whoever reads the container's output; nil is standard output.
	Minutes io.Writer

	// For tests.
	now         func() time.Time
	originalDst func(net.Conn) (netip.AddrPort, error)
	dial        func(ctx context.Context, to netip.AddrPort) (net.Conn, error)
	interfaces  func() ([]netip.Prefix, error)
	hostNames   func(ctx context.Context) []netip.Addr
	route       func() string
	dnsTimeout  time.Duration
	helloWait   time.Duration
	noChores    bool // the test does the minute's work itself
}

// A Gateway decides what services reach, and connects them.
type Gateway struct {
	opts    Options
	started time.Time
	lock    *os.File // of the state directory
	log     *logger

	ctx     context.Context // ends with the gateway
	stop    context.CancelFunc
	running sync.WaitGroup

	// One change of the services at a time, together with their file.
	changing sync.Mutex

	mu             sync.Mutex
	services       map[netip.Addr]*service // by address
	own            []netip.Prefix          // the networks of the gateway's own interfaces
	hosts          []netip.Addr            // what Docker Desktop's names for the host mean
	open           int                     // connections out
	asking         int                     // DNS questions passed on
	streams        int                     // DNS connections over TCP
	answersChanged bool
	closers        map[io.Closer]struct{} // listeners and DNS connections, closed with the gateway
	closed         bool
	oopsAt         map[string]time.Time // when a kind of trouble was last logged
	namesAt        time.Time            // when the names for the host were last looked up

	// What large ClientHellos may take, of all connections (sni.go).
	helloRoom atomic.Int64
}

// service is one generation of a service, as the runner described it.
type service struct {
	api.Service
	addr    netip.Addr
	policy  api.Policy
	open    int // connections out
	asking  int // DNS questions passed on
	streams int // DNS connections over TCP
	conns   map[*conn]struct{}
	// answers are the addresses that the gateway gave the service for names,
	// and until when it may connect to them for those names.
	answers map[netip.Addr][]answer
	count   int // of answers
	full    int // times it had no room, and made some
	gone    bool
}

type answer struct {
	name  string
	until time.Time
}

func newService(s api.Service, a netip.Addr, p api.Policy) *service {
	return &service{Service: s, addr: a, policy: p, conns: map[*conn]struct{}{}, answers: map[netip.Addr][]answer{}}
}

// New opens a state directory, which one gateway has at a time, and takes back
// what it had.
func New(opts Options) (*Gateway, error) {
	if !filepath.IsAbs(opts.StateDir) {
		return nil, errors.New("the state directory must be an absolute path")
	}
	if err := CheckPool(opts.Pool); err != nil {
		return nil, err
	}
	if !opts.Upstream.IsValid() || opts.Upstream.Port() == 0 {
		return nil, errors.New("there is no DNS server to pass questions on to")
	}
	for _, n := range opts.Forbid {
		if !n.IsValid() || n.Masked() != n {
			return nil, fmt.Errorf("%s is not a network", n)
		}
	}
	opts.MaxConnections = cmp.Or(opts.MaxConnections, defaultMaxConnections)
	opts.MaxPerService = cmp.Or(opts.MaxPerService, defaultMaxPerService)
	opts.DialTimeout = cmp.Or(opts.DialTimeout, defaultDialTimeout)
	opts.LogDays = cmp.Or(opts.LogDays, defaultLogDays)
	opts.LogBytes = cmp.Or(opts.LogBytes, defaultLogBytes)
	if opts.MaxConnections < 0 || opts.MaxPerService < 0 || opts.DialTimeout < 0 || opts.LogDays < 0 || opts.LogBytes < 0 {
		return nil, errors.New("limits cannot be negative")
	}
	if opts.Logf == nil {
		opts.Logf = log.Printf
	}
	if opts.Minutes == nil {
		opts.Minutes = os.Stdout
	}
	if opts.now == nil {
		opts.now = time.Now
	}
	if opts.originalDst == nil {
		opts.originalDst = originalDst
	}
	if opts.interfaces == nil {
		opts.interfaces = interfaceNetworks
	}
	if opts.hostNames == nil {
		opts.hostNames = hostNames
	}
	if opts.route == nil {
		opts.route = defaultRoute
	}
	opts.dnsTimeout = cmp.Or(opts.dnsTimeout, dnsTimeout)
	opts.helloWait = cmp.Or(opts.helloWait, helloWait)
	g := &Gateway{opts: opts, started: opts.now().UTC(), services: map[netip.Addr]*service{}, closers: map[io.Closer]struct{}{}, oopsAt: map[string]time.Time{}}
	g.helloRoom.Store(largeHellos)
	if g.opts.dial == nil {
		g.opts.dial = g.dialOut
	}
	if err := os.MkdirAll(opts.StateDir, 0o700); err != nil {
		return nil, err
	}
	if err := os.Chmod(opts.StateDir, 0o700); err != nil {
		return nil, err
	}
	var err error
	if g.lock, err = lockDir(opts.StateDir); err != nil {
		return nil, fmt.Errorf("the state directory cannot be locked: %w", err)
	}
	g.ctx, g.stop = context.WithCancel(context.Background())
	if err = g.loadServices(); err == nil {
		g.log, err = newLogger(filepath.Join(opts.StateDir, "log"), opts.LogDays, opts.LogBytes, opts.Minutes, opts.Logf, g.started)
	}
	if err != nil {
		g.stop()
		g.lock.Close()
		return nil, err
	}
	g.loadAnswers(g.started)
	g.refresh(true)
	if !opts.noChores {
		g.running.Go(g.chores)
	}
	return g, nil
}

// Close stops all, ends every connection it made, and keeps what is to be
// kept.
func (g *Gateway) Close() error {
	g.mu.Lock()
	if g.closed {
		g.mu.Unlock()
		return nil
	}
	g.closed = true
	closers := make([]io.Closer, 0, len(g.closers))
	for c := range g.closers {
		closers = append(closers, c)
	}
	var conns []*conn
	for _, s := range g.services {
		for c := range s.conns {
			conns = append(conns, c)
		}
	}
	g.mu.Unlock()
	g.stop()
	for _, c := range closers {
		_ = c.Close()
	}
	for _, c := range conns {
		c.end()
	}
	g.running.Wait()
	now := g.opts.now()
	g.log.shut(now)
	g.saveAnswers(now)
	return g.lock.Close()
}

// hold has a connection closed with the gateway; it is false once the
// gateway is closing.
func (g *Gateway) hold(c io.Closer) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed {
		return false
	}
	g.closers[c] = struct{}{}
	return true
}

func (g *Gateway) letGo(c io.Closer) {
	g.mu.Lock()
	delete(g.closers, c)
	g.mu.Unlock()
}

// serving holds a listener, and counts the loop that serves it among what
// Close waits for: what that loop starts is then never started from nothing
// while Close waits.
func (g *Gateway) serving(l io.Closer) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed {
		return false
	}
	g.closers[l] = struct{}{}
	g.running.Add(1)
	return true
}

func (g *Gateway) served(l io.Closer) {
	g.letGo(l)
	g.running.Done()
}

// oops logs trouble of the gateway's own, a kind of it once a minute: a
// service could otherwise fill the log with it.
func (g *Gateway) oops(kind, format string, args ...any) {
	now := g.opts.now()
	g.mu.Lock()
	last, seen := g.oopsAt[kind]
	quiet := seen && now.Sub(last) < time.Minute
	if !quiet {
		g.oopsAt[kind] = now
	}
	g.mu.Unlock()
	if !quiet {
		g.opts.Logf("pogo-web-egress: "+format, args...)
	}
}

// chores is what is done every minute and now and then: the log is written,
// what was remembered and is past is forgotten, and the gateway looks at its
// own networks again.
func (g *Gateway) chores() {
	next := func() time.Duration {
		now := g.opts.now()
		return now.Truncate(time.Minute).Add(time.Minute + time.Second).Sub(now)
	}
	minute := time.NewTimer(next())
	defer minute.Stop()
	refresh := time.NewTicker(refreshEvery)
	defer refresh.Stop()
	for {
		select {
		case <-g.ctx.Done():
			return
		case <-refresh.C:
			g.refresh(false)
		case <-minute.C:
			g.minute(g.opts.now())
			minute.Reset(next())
		}
	}
}

// minute writes the minute that ended, and forgets what has expired.
func (g *Gateway) minute(now time.Time) {
	g.log.flush(now, false)
	g.mu.Lock()
	for _, s := range g.services {
		if s.forget(now) && s.policy.Mode == api.ModeList {
			g.answersChanged = true
		}
	}
	g.mu.Unlock()
	g.saveAnswers(now)
}

// refresh reads the networks of the gateway's own interfaces again, and now
// and then what Docker Desktop's names for the host mean.
func (g *Gateway) refresh(first bool) {
	own, err := g.opts.interfaces()
	if err != nil {
		g.oops("interfaces", "its own networks cannot be read: %v", err)
	}
	now := g.opts.now()
	g.mu.Lock()
	if err == nil {
		g.own = own
	}
	due := first || now.Sub(g.namesAt) >= namesEvery
	if due {
		g.namesAt = now
	}
	g.mu.Unlock()
	if !due {
		return
	}
	// The first time, the gateway does not serve yet: it waits, but not long.
	wait := 5 * time.Second
	if first {
		wait = 2 * time.Second
	}
	ctx, cancel := context.WithTimeout(g.ctx, wait)
	hosts := g.opts.hostNames(ctx)
	cancel()
	g.mu.Lock()
	// What they ever meant stays out of reach: a name that cannot be looked up
	// for a moment does not make an address any safer.
	for _, a := range hosts {
		if a = a.Unmap(); !slices.Contains(g.hosts, a) && len(g.hosts) < maxHosts {
			g.hosts = append(g.hosts, a)
		}
	}
	g.mu.Unlock()
}

// fence is what no service reaches, as the gateway knows it now. Its caller
// holds g.mu.
func (g *Gateway) fence() fence {
	return fence{pool: g.opts.Pool, forbid: g.opts.Forbid, own: g.own, hosts: g.hosts}
}

// names are the names that the gateway answered with an address, for which
// it still lets the service connect to it.
func (s *service) names(a netip.Addr, now time.Time) []string {
	var names []string
	for _, x := range s.answers[a] {
		if now.Before(x.until) {
			names = append(names, x.name)
		}
	}
	slices.Sort(names)
	return names
}

// remember lets the service connect to an address for a name until a time,
// or longer if it already may.
func (s *service) remember(a netip.Addr, name string, until, now time.Time) {
	for i, x := range s.answers[a] {
		if x.name == name {
			if until.After(x.until) {
				s.answers[a][i].until = until
			}
			return
		}
	}
	if s.count >= s.most() {
		s.makeRoom(now)
	}
	s.answers[a] = append(s.answers[a], answer{name: name, until: until})
	s.count++
}

// most is how many addresses the service remembers.
func (s *service) most() int {
	if s.policy.Mode == api.ModeList {
		return maxAnswers
	}
	return maxOpenAnswers
}

// makeRoom forgets what has expired, and if that leaves more than seven
// eighths of what the service remembers, what expires soonest until it does
// not. It is then a while until the service is full again: what is full is
// looked through now and then, not with each address it is given.
func (s *service) makeRoom(now time.Time) {
	s.full++
	s.forget(now)
	keep := s.most() - s.most()/8
	if s.count <= keep {
		return
	}
	untils := make([]time.Time, 0, s.count)
	for _, list := range s.answers {
		for _, x := range list {
			untils = append(untils, x.until)
		}
	}
	slices.SortFunc(untils, time.Time.Compare)
	s.forget(untils[s.count-keep-1])
}

// forget drops what has expired by a time, and says whether there was any.
func (s *service) forget(now time.Time) bool {
	dropped := false
	for a, list := range s.answers {
		kept := slices.DeleteFunc(list, func(x answer) bool { return !now.Before(x.until) })
		if len(kept) != len(list) {
			dropped = true
			s.count -= len(list) - len(kept)
		}
		if len(kept) == 0 {
			delete(s.answers, a)
		} else {
			s.answers[a] = kept
		}
	}
	return dropped
}

// retire takes a service out of use: its connections end, and what it was
// given is forgotten. Its caller holds g.mu.
func (g *Gateway) retire(s *service) {
	s.gone = true
	for c := range s.conns {
		c.end()
	}
	clear(s.answers)
	s.count = 0
	g.answersChanged = true
}

// rememberFor is how long the gateway lets a service connect to an address
// that an answer of this time to live gave it.
func rememberFor(ttl uint32) time.Duration {
	d := time.Duration(ttl) * time.Second
	return min(max(d, rememberAtLeast), rememberAtMost)
}
