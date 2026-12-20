package webdeps

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"regexp"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	api "github.com/yosukeno/pogo/webdeps"
)

// A fill gets things as a build would ask for them, through the repositories of
// this proxy, and keeps the names of the entries that it ends up with: an
// export of those is what it was for. What it asks is not noted as a problem of
// a build. One goes on at a time; the last one is kept in memory until the
// next one begins.

const (
	fillClient  = "fill" // who asks, as far as notes of problems go
	fillHost    = "pogo-deps"
	fillWorkers = 8
	fillCurrent = 5
	// fillWait: what one worker waits for another to have read a project.
	fillWait = 2 * time.Minute
)

type walkMode int

const (
	walkProject    walkMode = iota // a project of its own: all of its scopes, and its plugins
	walkLibrary                    // a library as such: what it needs to run
	walkPlugin                     // a plugin, or surefire's provider, which Maven resolves as a root: its optional dependencies too
	walkDependency                 // below a project: its management decides versions
)

// pomWalk is how a project that a fill follows is taken.
type pomWalk struct {
	mode    walkMode
	managed map[string]pomDependency // for walkDependency: of the project that it is below
}

var (
	libraryWalk   = &pomWalk{mode: walkLibrary}
	pluginWalk    = &pomWalk{mode: walkPlugin}
	pythonVersion = regexp.MustCompile(`^3\.\d{1,2}$`)
)

type fillJob struct {
	p      *Proxy
	ctx    context.Context
	cancel context.CancelFunc
	target api.Target

	mu      sync.Mutex
	wake    *sync.Cond
	view    api.Fill
	queue   []fillThing
	busy    int
	queued  map[string]bool      // by thing and walk
	counted map[string]bool      // things, in Found
	got     map[string]*fillSlot // by thing
	models  map[string]*pomSlot  // by coordinates
	names   map[string]api.Kind  // the entries that an export has, and their kinds
	current []string             // things being got
	done    chan struct{}
	// What broke off, was not answered in time or could not be connected to
	// is asked for once more, in a round after the one that found it (see
	// run). pending waits for that; tried has had its second try.
	files   []api.FillFile // of the request: each round reads them
	pending []fillThing
	tried   map[string]bool
	lost    fillFailures // of getting things, which stay from round to round
}

type fillFailures struct {
	count int
	list  []api.FillFailure // the first MaxFillFailures
}

type fillSlot struct {
	ready chan struct{}
	ok    bool
}

type pomSlot struct {
	ready chan struct{}
	model *pomModel
}

// planFill says what a request comes to, without getting anything.
func (p *Proxy) planFill(request api.FillRequest) (api.FillPlan, error) {
	if err := checkFillRequest(request); err != nil {
		return api.FillPlan{}, err
	}
	things, roots, sources := readFillFiles(request.Files, request.Target)
	plan := api.FillPlan{Sources: sources, Things: []api.KindCount{}}
	counts := map[api.Kind]int{}
	for _, t := range things {
		counts[t.kind]++
	}
	if _, there := counts[api.Maven]; !there && len(roots) > 0 {
		counts[api.Maven] = 0 // what following the projects finds is not known yet
	}
	for _, kind := range api.Kinds {
		count, there := counts[kind]
		if !there {
			continue
		}
		plan.Things = append(plan.Things, api.KindCount{Kind: kind, Count: count})
		if p.settings.upstream(kind) == nil {
			plan.Unreachable = append(plan.Unreachable, kind)
		}
	}
	return plan, nil
}

func checkFillRequest(request api.FillRequest) error {
	if len(request.Files) == 0 || len(request.Files) > api.MaxFillFiles {
		return invalidRequest(fmt.Sprintf("a fill is made of 1 to %d files", api.MaxFillFiles))
	}
	size := 0
	for _, f := range request.Files {
		size += len(f.Content)
		if len(f.Name) > 255 {
			return invalidRequest("a name of a file is too long")
		}
	}
	if size > api.MaxFillBytes {
		return invalidRequest("the files of a fill are too large")
	}
	t := request.Target
	if t.OS != "" && t.OS != "linux" || t.Arch != "amd64" && t.Arch != "arm64" {
		return invalidRequest("the target is linux, amd64 or arm64")
	}
	if t.Python != "" && !pythonVersion.MatchString(t.Python) {
		return invalidRequest("python is a version such as 3.11")
	}
	return nil
}

// startFill begins a fill, in place of the last one, unless one goes on.
func (p *Proxy) startFill(request api.FillRequest) (api.Fill, error) {
	if err := checkFillRequest(request); err != nil {
		return api.Fill{}, err
	}
	things, roots, sources := readFillFiles(request.Files, request.Target)
	if len(things) == 0 && len(roots) == 0 {
		return api.Fill{}, &api.Error{Code: api.CodeNothingToFill, Message: "none of the files names anything to get"}
	}
	p.fillMu.Lock()
	defer p.fillMu.Unlock()
	if p.fill != nil && p.fill.running() {
		return api.Fill{}, &api.Error{Code: api.CodeBusy, Message: "another fill goes on"}
	}
	ctx, cancel := context.WithCancel(p.ctx)
	j := &fillJob{
		p: p, ctx: ctx, cancel: cancel, target: request.Target,
		view:   api.Fill{ID: reviewID(), State: api.FillRunning, Started: p.opts.now().UTC(), Target: request.Target, Sources: sources},
		queued: map[string]bool{}, counted: map[string]bool{}, got: map[string]*fillSlot{}, models: map[string]*pomSlot{}, names: map[string]api.Kind{},
		done: make(chan struct{}), files: request.Files, tried: map[string]bool{},
	}
	j.wake = sync.NewCond(&j.mu)
	for _, t := range things {
		j.enqueue(t)
	}
	p.fill = j
	p.opts.Logf("fill: began, %d things and %d projects to follow", len(things), len(roots))
	go j.run(roots)
	return j.snapshot(), nil
}

// fillState is the fill that goes on, or the last one.
func (p *Proxy) fillState() (api.Fill, error) {
	p.fillMu.Lock()
	j := p.fill
	p.fillMu.Unlock()
	if j == nil {
		return api.Fill{}, &api.Error{Code: api.CodeNoFill, Message: "there has been no fill since the proxy started"}
	}
	return j.snapshot(), nil
}

// stopFill ends the fill that goes on; what it got stays, and can be exported.
func (p *Proxy) stopFill() (api.Fill, error) {
	p.fillMu.Lock()
	j := p.fill
	p.fillMu.Unlock()
	if j == nil {
		return api.Fill{}, &api.Error{Code: api.CodeNoFill, Message: "there has been no fill since the proxy started"}
	}
	j.cancel()
	<-j.done
	return j.snapshot(), nil
}

func (j *fillJob) running() bool {
	select {
	case <-j.done:
		return false
	default:
		return true
	}
}

func (j *fillJob) snapshot() api.Fill {
	j.mu.Lock()
	defer j.mu.Unlock()
	view := j.view
	view.Failures = slices.Clone(j.view.Failures)
	view.Current = slices.Clone(j.current)
	view.Entries = len(j.names)
	view.Kinds = nil
	for _, kind := range api.Kinds {
		n := 0
		for _, of := range j.names {
			if of == kind {
				n++
			}
		}
		if n > 0 {
			view.Kinds = append(view.Kinds, api.KindCount{Kind: kind, Count: n})
		}
	}
	return view
}

// exportNames are the entries that an export of the fill has.
func (j *fillJob) exportNames() []string {
	j.mu.Lock()
	defer j.mu.Unlock()
	return slices.Sorted(maps.Keys(j.names))
}

func (j *fillJob) run(roots []*pomModel) {
	defer close(j.done)
	stopWaking := context.AfterFunc(j.ctx, func() {
		j.mu.Lock()
		j.wake.Broadcast()
		j.mu.Unlock()
	})
	defer stopWaking()
	for {
		j.round(roots)
		again := j.again()
		if len(again) == 0 {
			break
		}
		j.rest(again)
		if j.ctx.Err() != nil {
			break
		}
		var names []string
		for _, t := range again[:min(len(again), 5)] {
			names = append(names, t.id())
		}
		j.p.opts.Logf("fill: asking once more for %d things that broke off, were not answered in time or could not be connected to: %s", len(again), strings.Join(names, ", "))
		roots = nil
		if slices.ContainsFunc(again, func(t fillThing) bool { return !t.extra }) {
			// The round begins at the start again, with what is there by now,
			// which is not asked for again; nor is what was not got before.
			// A project whose parent or bom did not come is read again and
			// followed as that has it, and what it comes to is said anew.
			var things []fillThing
			things, roots, _ = readFillFiles(j.files, j.target)
			j.mu.Lock()
			clear(j.queued)
			clear(j.models)
			j.view.Failed, j.view.Failures = j.lost.count, slices.Clone(j.lost.list)
			j.mu.Unlock()
			for _, t := range things {
				j.enqueue(t)
			}
		}
		// A checksum is asked for when its file has come, which it had.
		for _, t := range again {
			if t.extra {
				j.mu.Lock()
				delete(j.queued, t.id())
				j.mu.Unlock()
				j.enqueue(t)
			}
		}
	}
	j.mu.Lock()
	j.view.Finished = j.p.opts.now().UTC()
	j.view.State = api.FillDone
	if j.ctx.Err() != nil {
		j.view.State = api.FillStopped
	}
	view := j.view
	j.mu.Unlock()
	j.cancel()
	j.p.opts.Logf("fill: %s, %d got, %d there already, %d not got, %d MiB", view.State, view.Fetched, view.Present, view.Failed, view.Bytes>>20)
}

// round gets what is queued, and what that and following the projects finds,
// until nothing is left.
func (j *fillJob) round(roots []*pomModel) {
	var workers sync.WaitGroup
	// The projects of the request are followed first, each by a worker of its
	// own; the others do not end while one of those may still find something.
	j.mu.Lock()
	j.busy += len(roots)
	j.mu.Unlock()
	for _, root := range roots {
		workers.Go(func() {
			j.followProject(root)
			j.mu.Lock()
			j.busy--
			j.wake.Broadcast()
			j.mu.Unlock()
		})
	}
	for range fillWorkers {
		workers.Go(j.work)
	}
	workers.Wait()
}

// again takes what the round has left to ask for once more, so that it is.
func (j *fillJob) again() []fillThing {
	j.mu.Lock()
	defer j.mu.Unlock()
	pending := j.pending
	j.pending = nil
	if j.ctx.Err() != nil {
		return nil
	}
	for _, t := range pending {
		j.tried[t.id()] = true
		delete(j.got, t.id())
	}
	return pending
}

// rest waits a little before things are asked for again, and until their
// repositories are asked at all: for a while after there was no connection to
// one, it is not (limits.outage).
func (j *fillJob) rest(things []fillThing) {
	until := time.Now().Add(j.p.limits.retry)
	for _, t := range things {
		if up := j.p.settings.upstream(t.kind); up != nil {
			if o := up.outage.Load(); o != nil && o.until.After(until) {
				until = o.until
			}
		}
	}
	wait := time.NewTimer(time.Until(until))
	defer wait.Stop()
	select {
	case <-wait.C:
	case <-j.ctx.Done():
	}
}

func (j *fillJob) work() {
	for {
		j.mu.Lock()
		for len(j.queue) == 0 && j.busy > 0 && j.ctx.Err() == nil {
			j.wake.Wait()
		}
		if len(j.queue) == 0 || j.ctx.Err() != nil {
			j.wake.Broadcast()
			j.mu.Unlock()
			return
		}
		t := j.queue[0]
		j.queue = j.queue[1:]
		j.busy++
		j.mu.Unlock()
		j.process(t)
		j.mu.Lock()
		j.busy--
		j.wake.Broadcast()
		j.mu.Unlock()
	}
}

// enqueue adds a thing to get, once for each way it is followed.
func (j *fillJob) enqueue(t fillThing) {
	j.mu.Lock()
	defer j.mu.Unlock()
	key := t.id()
	if t.next == nextPOM {
		key += fmt.Sprintf("#%p", cmp.Or(t.walk, libraryWalk))
	}
	if j.queued[key] {
		return
	}
	j.queued[key] = true
	if !j.counted[t.id()] && !t.extra {
		j.counted[t.id()] = true
		j.view.Found++
	}
	j.queue = append(j.queue, t)
	j.wake.Signal()
}

func (j *fillJob) process(t fillThing) {
	if !j.getOnce(t) {
		return
	}
	switch t.next {
	case nextPOM:
		j.followPOM(t)
	case nextPyPI:
		j.pickPyPI(t)
	}
}

// getOnce gets a thing, once in a fill; whoever asks again waits for that.
func (j *fillJob) getOnce(t fillThing) bool {
	j.mu.Lock()
	slot, there := j.got[t.id()]
	if !there {
		slot = &fillSlot{ready: make(chan struct{})}
		j.got[t.id()] = slot
		if !j.counted[t.id()] && !t.extra {
			j.counted[t.id()] = true
			j.view.Found++
		}
	}
	j.mu.Unlock()
	if there {
		select {
		case <-slot.ready:
			return slot.ok
		case <-j.ctx.Done():
			return false
		}
	}
	ok, again := j.get(t)
	slot.ok = ok
	close(slot.ready)
	if t.extra || again {
		return slot.ok
	}
	j.mu.Lock()
	j.view.Done++
	j.mu.Unlock()
	if slot.ok && t.kind == api.Maven {
		// Maven asks for the checksum of each file it gets, and says so loudly
		// where there is none.
		j.enqueue(fillThing{kind: api.Maven, path: t.path + ".sha1", extra: true})
	}
	return slot.ok
}

// get gets one thing, unless it is there, and counts it. again: it was not got,
// and is to be asked for once more (worthAgain) when the round is over.
func (j *fillJob) get(t fillThing) (ok, again bool) {
	key, accept := fillKey(t)
	j.working(t.id(), true)
	defer j.working(t.id(), false)
	had := key != "" && j.p.cache.has(key)
	if !had {
		j.mu.Lock()
		if j.tried[t.id()] && !t.extra {
			j.view.Retried++
		}
		j.mu.Unlock()
		f, worth := j.p.fillFetch(j.ctx, t.kind, t.path, accept)
		if f == nil && key != "" && !j.p.settled(j.ctx, key) {
			f, worth = &failure{code: "gone", text: "it came, and was not kept"}, false
		}
		if f != nil {
			if j.ctx.Err() != nil {
				return false, false
			}
			j.mu.Lock()
			if again = worth && !j.tried[t.id()]; again {
				j.pending = append(j.pending, t)
			}
			j.mu.Unlock()
			if !again && !t.extra {
				j.failedGetting(t.kind, "/"+string(t.kind)+"/"+t.path, cmp.Or(f.code, "missing"), f.text)
			}
			return false, again
		}
	}
	var size int64
	if key != "" {
		if e, _, err := j.p.cache.readEntry(entryName(key)); err == nil {
			size = e.Size
			j.mu.Lock()
			j.names[entryName(key)] = t.kind
			j.mu.Unlock()
		}
	}
	j.mu.Lock()
	switch {
	case t.extra:
	case had:
		j.view.Present++
	default:
		j.view.Fetched++
		j.view.Bytes += size
	}
	j.mu.Unlock()
	return true, false
}

func (j *fillJob) working(id string, on bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if !on {
		j.current = slices.DeleteFunc(j.current, func(other string) bool { return other == id })
		return
	}
	if len(j.current) < fillCurrent {
		j.current = append(j.current, id)
	}
}

// failed notes what the fill came to without getting it, in a round: that is
// said anew in the next one.
func (j *fillJob) failed(kind api.Kind, path, code, message string) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.view.Failed++
	if len(j.view.Failures) < api.MaxFillFailures {
		j.view.Failures = append(j.view.Failures, api.FillFailure{Kind: kind, Path: path, Code: code, Message: message})
	}
}

// failedGetting notes a thing that was not got. That stays: it is not asked
// for again.
func (j *fillJob) failedGetting(kind api.Kind, path, code, message string) {
	j.failed(kind, path, code, message)
	j.mu.Lock()
	defer j.mu.Unlock()
	j.lost.count++
	if len(j.lost.list) < api.MaxFillFailures {
		j.lost.list = append(j.lost.list, api.FillFailure{Kind: kind, Path: path, Code: code, Message: message})
	}
}

// fillKey is the entry that a thing comes to, and what is asked for: npm's
// short documents, which builds ask for.
func fillKey(t fillThing) (key, accept string) {
	switch t.kind {
	case api.Maven, api.Go:
		names, ok := segments(t.path)
		if !ok {
			return "", ""
		}
		return string(t.kind) + "/" + strings.Join(names, "/"), ""
	case api.NPM:
		q, ok := parseNPM(t.path)
		switch {
		case !ok:
			return "", ""
		case q.file != "":
			return npmFileKey(q.name, q.file), ""
		}
		return npmKey(q.name, true), npmShort + "; q=1.0, " + npmFull + "; q=0.8"
	case api.PyPI:
		if rest, ok := strings.CutPrefix(t.path, "simple/"); ok {
			return pypiPrefix + strings.TrimSuffix(rest, "/"), ""
		}
		if rest, ok := strings.CutPrefix(t.path, "files/"); ok {
			return "pypi/file/" + rest, ""
		}
	}
	return "", ""
}

// fillFetch asks for a thing as a build would, and throws the answer away: what
// counts is that it is in the cache then. What ends a build's answer half way
// (a panic with http.ErrAbortHandler, which the server of builds catches) ends
// only this. again: asking once more may well get it (worthAgain).
func (p *Proxy) fillFetch(ctx context.Context, kind api.Kind, path, accept string) (fail *failure, again bool) {
	cause := &fillCause{}
	defer func() {
		caught := recover()
		if caught == nil {
			return
		}
		if caught != http.ErrAbortHandler && p.faults.allows(time.Now()) {
			p.opts.Logf("fill: getting %s/%s failed: %v\n%s", kind, path, caught, debug.Stack())
		}
		fail = &failure{status: http.StatusBadGateway, code: api.ProblemError, text: "it broke off while it came"}
		if cause.f != nil && cause.f.text != "" {
			fail.text += ": " + cause.f.text
		}
		// What came and was wrong would be so again.
		again = cause.f == nil || worthAgain(cause.f)
	}()
	repository, known := repositories[kind]
	if !known {
		return notMade(kind), false
	}
	r, err := http.NewRequestWithContext(context.WithValue(ctx, fillCauseKey{}, cause), http.MethodGet, "http://"+fillHost+"/"+string(kind)+"/"+path, nil)
	if err != nil {
		return notMade(kind), false
	}
	r.RemoteAddr, r.Host = fillClient, fillHost
	if accept != "" {
		r.Header.Set("Accept", accept)
	}
	w := &discarded{header: http.Header{}}
	if f := repository.serve(p, p.settings.upstream(kind), w, r, path); f != nil {
		return f, worthAgain(f)
	}
	if w.status >= 300 {
		return &failure{status: w.status, code: api.ProblemError, text: fmt.Sprintf("it was answered with %d", w.status)}, false
	}
	return nil, false
}

// fillCause is where a request of a fill is told why its answer broke off
// (see note).
type fillCause struct{ f *failure }

type fillCauseKey struct{}

// worthAgain: a failure that asking once more may well not have. What broke
// off on its way, was not answered in time or could not be connected to; not
// what a repository has not, refuses, says is wrong or gives out other than
// its own index says.
func worthAgain(f *failure) bool {
	switch f.code {
	case api.ProblemTimeout, api.ProblemUnreachable, api.ProblemDNS:
		return true
	}
	return f.unconnected
}

// settled waits for what has been sent of a key to be in the cache: a file is
// sent while it comes, and kept once all of it has come.
func (p *Proxy) settled(ctx context.Context, key string) bool {
	for {
		if p.cache.has(key) {
			return true
		}
		p.mu.Lock()
		f := p.fetches[key]
		p.mu.Unlock()
		if f == nil {
			return p.cache.has(key)
		}
		f.mu.Lock()
		over, wake := f.over, f.wake
		f.mu.Unlock()
		if over {
			return p.cache.has(key)
		}
		select {
		case <-wake:
		case <-ctx.Done():
			return false
		}
	}
}

// discarded is an answer that nobody reads.
type discarded struct {
	header http.Header
	status int
}

func (d *discarded) Header() http.Header { return d.header }
func (d *discarded) Write(data []byte) (int, error) {
	if d.status == 0 {
		d.status = http.StatusOK
	}
	return len(data), nil
}
func (d *discarded) WriteHeader(status int) {
	if d.status == 0 {
		d.status = status
	}
}
func (d *discarded) Flush()                           {}
func (d *discarded) SetWriteDeadline(time.Time) error { return nil }

// read is what the cache has for a key, up to a size.
func (j *fillJob) read(key string, most int64) ([]byte, bool) {
	f, _, ok := j.p.cache.open(key)
	if !ok {
		return nil, false
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, most+1))
	return data, err == nil && int64(len(data)) <= most
}

// loadPOM gets a project and what it inherits, once in a fill.
func (j *fillJob) loadPOM(group, artifact, version string, stack []string) *pomModel {
	id := group + ":" + artifact + ":" + version
	if slices.Contains(stack, id) || len(stack) > 30 {
		return nil // a project that is its own parent
	}
	j.mu.Lock()
	slot, there := j.models[id]
	if !there {
		slot = &pomSlot{ready: make(chan struct{})}
		j.models[id] = slot
	}
	j.mu.Unlock()
	if there {
		select {
		case <-slot.ready:
			return slot.model
		case <-j.ctx.Done():
			return nil
		case <-time.After(fillWait):
			return nil
		}
	}
	defer close(slot.ready)
	pom, _ := mavenFiles(group, artifact, version, "pom", "")
	if !j.getOnce(fillThing{kind: api.Maven, path: pom}) {
		return nil
	}
	data, ok := j.read("maven/"+pom, maxPOM)
	if !ok {
		return nil
	}
	m, err := parsePOM(data)
	if err != nil {
		j.failed(api.Maven, "/maven/"+pom, "unreadable", "this is not a Maven project")
		return nil
	}
	j.resolveModel(m, append(stack, id))
	slot.model = m
	return m
}

// resolveModel gets a project's parents and the boms that it imports.
func (j *fillJob) resolveModel(m *pomModel, stack []string) {
	var parent *pomModel
	if r := m.raw.Parent; r != nil {
		group, artifact, version := strings.TrimSpace(r.GroupID), strings.TrimSpace(r.ArtifactID), strings.TrimSpace(r.Version)
		if mavenVersionUsable(version) {
			parent = j.loadPOM(group, artifact, version, stack)
		} else {
			j.unresolved(group, artifact, version)
		}
	}
	m.resolve(parent, func(d pomDependency) *pomModel {
		if !mavenVersionUsable(d.Version) {
			j.unresolved(d.GroupID, d.ArtifactID, d.Version)
			return nil
		}
		return j.loadPOM(d.GroupID, d.ArtifactID, d.Version, stack)
	})
}

func (j *fillJob) unresolved(group, artifact, version string) {
	j.failed(api.Maven, group+":"+artifact+":"+version, "unresolved", "no single version of it can be known here")
}

func (j *fillJob) followProject(m *pomModel) {
	j.resolveModel(m, []string{m.coordinates()})
	j.follow(m, &pomWalk{mode: walkProject})
}

func (j *fillJob) followPOM(t fillThing) {
	group, artifact, version, ok := mavenCoordinates(t.path)
	if !ok {
		return
	}
	if m := j.loadPOM(group, artifact, version, nil); m != nil {
		j.follow(m, cmp.Or(t.walk, libraryWalk))
	}
}

// follow takes what a project needs, as the walk says.
func (j *fillJob) follow(m *pomModel, walk *pomWalk) {
	if j.ctx.Err() != nil {
		return
	}
	if r := m.relocation; r != nil {
		j.need(r.GroupID, r.ArtifactID, r.Version, "jar", "", walk)
	}
	below := walk
	if walk.mode != walkDependency {
		below = &pomWalk{mode: walkDependency, managed: m.managed}
	}
	for _, d := range m.deps {
		if d.Scope == "system" || d.Scope == "import" {
			continue
		}
		if walk.mode != walkProject && d.Scope != "" && d.Scope != "compile" && d.Scope != "runtime" {
			continue
		}
		// What is optional is left out below the root of a resolution, as Maven
		// leaves it out; a plugin is one.
		if (walk.mode == walkLibrary || walk.mode == walkDependency) && d.Optional == "true" {
			continue
		}
		version := d.Version
		if walk.mode == walkDependency {
			if managed, ok := walk.managed[managementKey(d)]; ok && managed.Version != "" {
				version = managed.Version
			}
		}
		j.need(d.GroupID, d.ArtifactID, version, d.Type, d.Classifier, below)
	}
	if walk.mode != walkProject {
		return
	}
	plugins := slices.Clone(m.plugins)
	for _, standard := range defaultPlugins[m.packaging] {
		if !slices.ContainsFunc(plugins, func(p pomPlugin) bool { return p.GroupID == standard.GroupID && p.ArtifactID == standard.ArtifactID }) {
			plugins = append(plugins, pomPlugin{GroupID: standard.GroupID, ArtifactID: standard.ArtifactID})
		}
	}
	surefire := ""
	for _, plugin := range plugins {
		version := cmp.Or(plugin.Version, m.pluginVersions[plugin.GroupID+":"+plugin.ArtifactID])
		if version == "" {
			for _, standard := range defaultPlugins[m.packaging] {
				if standard.GroupID == plugin.GroupID && standard.ArtifactID == plugin.ArtifactID {
					version = standard.Version
				}
			}
		}
		if plugin.ArtifactID == "maven-surefire-plugin" {
			surefire = version
		}
		j.need(plugin.GroupID, plugin.ArtifactID, version, "maven-plugin", "", pluginWalk)
		for _, d := range plugin.Dependencies {
			j.need(d.GroupID, d.ArtifactID, d.Version, d.Type, d.Classifier, libraryWalk)
		}
	}
	if surefire != "" {
		for _, provider := range surefireProviders(m.deps) {
			j.need("org.apache.maven.surefire", provider, surefire, "jar", "", pluginWalk)
		}
	}
}

// need asks for a project's pom, to be followed, and for its file.
func (j *fillJob) need(group, artifact, version, typ, classifier string, walk *pomWalk) {
	if group == "" || artifact == "" || strings.Contains(group+artifact, "${") || !mavenVersionUsable(version) {
		j.unresolved(group, artifact, version)
		return
	}
	pom, file := mavenFiles(group, artifact, version, typ, classifier)
	j.enqueue(fillThing{kind: api.Maven, path: pom, next: nextPOM, walk: walk})
	if file != "" {
		j.enqueue(fillThing{kind: api.Maven, path: file})
	}
	if group == "org.junit.platform" && artifact == "junit-platform-engine" {
		// Surefire runs the tests on JUnit's platform with a launcher of the
		// version of the platform that the tests have.
		j.need(group, "junit-platform-launcher", version, "jar", "", libraryWalk)
	}
}

// pickPyPI chooses the files of a version from a project's page: those whose
// hashes the requirement has; or else the wheels that the target can install,
// and its source archives only where pip might build from one: none of the
// wheels is sure to be taken there (pypiWheelSure), or the requirements keep
// pip from the project's wheels (--no-binary).
func (j *fillJob) pickPyPI(t fillThing) {
	pick := t.pick
	data, ok := j.read(pypiPrefix+pick.project, maxMerged)
	var page simplePage
	if !ok || json.Unmarshal(data, &page) != nil {
		return
	}
	var names []string
	sure := false
	for _, f := range page.Files {
		if f.Yanked {
			continue
		}
		var take bool
		if len(pick.hashes) > 0 {
			take = slices.Contains(pick.hashes, strings.ToLower(f.Hashes["sha256"]))
		} else {
			version, ok := pypiFileVersion(f.Name)
			take = ok && pep440Same(version, pick.version) && pypiForTarget(f.Name, j.target)
			sure = sure || take && !pick.noBinary && pypiWheelSure(f.Name, j.target)
		}
		if take {
			names = append(names, f.Name)
		}
	}
	chosen := 0
	for _, name := range names {
		if sure && !strings.HasSuffix(name, ".whl") {
			continue
		}
		chosen++
		j.enqueue(fillThing{kind: api.PyPI, path: "files/" + pick.project + "/" + name})
	}
	if chosen == 0 {
		j.failed(api.PyPI, pick.project+"=="+pick.version, "no-file", "the project has no file of this version for the target")
	}
}

// pypiFileVersion is the version of a wheel or of a source archive.
func pypiFileVersion(name string) (string, bool) {
	if stem, ok := strings.CutSuffix(name, ".whl"); ok {
		parts := strings.Split(stem, "-")
		if len(parts) < 5 {
			return "", false
		}
		return parts[1], true
	}
	for _, end := range []string{".tar.gz", ".zip", ".tar.bz2", ".tgz", ".tar.xz", ".tar"} {
		if stem, ok := strings.CutSuffix(name, end); ok {
			if i := strings.LastIndex(stem, "-"); i > 0 {
				return stem[i+1:], true
			}
		}
	}
	return "", false
}

// pep440Same: two ways of writing a version that pip takes as one.
func pep440Same(a, b string) bool {
	normal := func(v string) string {
		v = strings.TrimPrefix(strings.ToLower(strings.TrimSpace(v)), "v")
		v = strings.NewReplacer("_", ".", "-", ".").Replace(v)
		for strings.HasSuffix(v, ".0") && strings.Count(v, ".") > 0 {
			v = strings.TrimSuffix(v, ".0")
		}
		return v
	}
	return normal(a) == normal(b)
}

// pypiForTarget: a source archive, or a wheel that the target can install.
// Build images have glibc, so that wheels for musl are of no use there.
func pypiForTarget(name string, target api.Target) bool {
	stem, wheel := strings.CutSuffix(name, ".whl")
	if !wheel {
		return true
	}
	parts := strings.Split(stem, "-")
	if len(parts) < 5 {
		return false
	}
	pythons, abi, platforms := strings.Split(parts[len(parts)-3], "."), parts[len(parts)-2], strings.Split(parts[len(parts)-1], ".")
	arch := map[string]string{"amd64": "x86_64", "arm64": "aarch64"}[target.Arch]
	platform := false
	for _, p := range platforms {
		if p == "any" || (strings.HasPrefix(p, "manylinux") || strings.HasPrefix(p, "linux_")) && strings.HasSuffix(p, "_"+arch) {
			platform = true
		}
	}
	if !platform {
		return false
	}
	if target.Python == "" {
		return true
	}
	nodot := strings.ReplaceAll(target.Python, ".", "")
	for _, tag := range pythons {
		switch {
		case tag == "py3" || tag == "py"+nodot || tag == "cp"+nodot:
			if abi == "none" || abi == "abi3" || abi == "cp"+nodot || strings.HasPrefix(abi, "cp"+nodot) {
				return true
			}
		case abi == "abi3" && strings.HasPrefix(tag, "cp3") && pythonMinor(tag[2:]) <= pythonMinor(nodot):
			return true
		}
	}
	return false
}

// buildGlibc is the glibc of the build images (Debian 12's): pip there takes
// wheels for manylinux of this version and of older ones. With a newer image
// pypiWheelSure is only more careful than it has to be.
var buildGlibc = []int{2, 36}

// pypiWheelSure: a wheel that pip, in the target's build image, takes before
// a source archive of its version. pypiForTarget takes it; it is for the
// target's Python, or for every Python 3 where the target names none; and it
// is for any platform, or for Linux on the target's architecture with a glibc
// that the build images have.
func pypiWheelSure(name string, target api.Target) bool {
	stem, wheel := strings.CutSuffix(name, ".whl")
	if !wheel || !pypiForTarget(name, target) {
		return false
	}
	parts := strings.Split(stem, "-")
	pythons, abi, platforms := strings.Split(parts[len(parts)-3], "."), parts[len(parts)-2], strings.Split(parts[len(parts)-1], ".")
	if target.Python == "" && (abi != "none" || !slices.Contains(pythons, "py3")) {
		return false
	}
	arch := map[string]string{"amd64": "x86_64", "arm64": "aarch64"}[target.Arch]
	for _, p := range platforms {
		if p == "any" || p == "linux_"+arch {
			return true
		}
		if glibc := manylinuxGlibc(p, arch); glibc != nil && slices.Compare(glibc, buildGlibc) <= 0 {
			return true
		}
	}
	return false
}

var manylinuxTag = regexp.MustCompile(`^manylinux_(\d{1,3})_(\d{1,3})$`)

// manylinuxGlibc is the glibc that a platform of manylinux for an architecture
// needs, as major and minor: manylinux_2_28_x86_64 2.28, manylinux2014_x86_64
// 2.17. Nil for another platform.
func manylinuxGlibc(platform, arch string) []int {
	rest, ok := strings.CutSuffix(platform, "_"+arch)
	if !ok {
		return nil
	}
	if legacy, ok := map[string][]int{"manylinux1": {2, 5}, "manylinux2010": {2, 12}, "manylinux2014": {2, 17}}[rest]; ok {
		return legacy
	}
	m := manylinuxTag.FindStringSubmatch(rest)
	if m == nil {
		return nil
	}
	major, _ := strconv.Atoi(m[1])
	minor, _ := strconv.Atoi(m[2])
	return []int{major, minor}
}

// pythonMinor of "311" is 11.
func pythonMinor(nodot string) int {
	minor := 0
	if len(nodot) > 1 {
		_, _ = fmt.Sscanf(nodot[1:], "%d", &minor)
	}
	return minor
}
