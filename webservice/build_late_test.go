package webservice

import (
	"bytes"
	"context"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

// lateDocker is a Docker that takes its time to make one thing, and goes on with
// it when its maker has given up: the request is over, what it makes is there a
// moment later.
type lateDocker struct {
	http.RoundTripper
	late                   func(r *http.Request, body []byte) bool // once
	entered, release, made chan struct{}
}

func (l *lateDocker) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Method != http.MethodPost || r.Body == nil || l.late == nil {
		return l.RoundTripper.RoundTrip(r)
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return nil, err
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	if !l.late(r, body) {
		return l.RoundTripper.RoundTrip(r)
	}
	l.late = nil
	later := r.Clone(context.WithoutCancel(r.Context()))
	later.Body, later.ContentLength = io.NopCloser(bytes.NewReader(body)), int64(len(body))
	answered := make(chan *http.Response, 1)
	close(l.entered)
	go func() {
		defer close(l.made)
		<-l.release
		if res, err := l.RoundTripper.RoundTrip(later); err == nil {
			answered <- res
		}
	}()
	select {
	case res := <-answered:
		return res, nil
	case <-r.Context().Done():
		return nil, r.Context().Err()
	}
}

// lately is a runner on such a Docker: what is late is asked for at an endpoint,
// by a name or with a body that has the suffix in it.
func lately(t *testing.T, endpoint, suffix string) (*DockerRunner, *fakeBuilds, *lateDocker) {
	t.Helper()
	r, f := proxied(t, nil)
	late := &lateDocker{RoundTripper: r.http.Transport, entered: make(chan struct{}), release: make(chan struct{}), made: make(chan struct{})}
	late.late = func(r *http.Request, body []byte) bool {
		return strings.HasSuffix(r.URL.Path, endpoint) && (strings.HasSuffix(r.URL.Query().Get("name"), suffix) || bytes.Contains(body, []byte(suffix+`"`)))
	}
	r.http.Transport = late
	r.builds.latePause = 50 * time.Millisecond
	return r, f, late
}

var madeForABuild = map[string][2]string{
	"the volume of its result":    {"/volumes/create", "-out"},
	"what gives the volumes away": {"/containers/create", "-help"},
	"its network":                 {"/networks/create", "-net"},
	"its watcher":                 {"/containers/create", "-watch"},
	"its step":                    {"/containers/create", "-s0"},
}

func (f *fakeBuilds) ofBuild(name string) (left []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, names := range [][]string{slices.Collect(maps.Keys(f.here)), slices.Collect(maps.Keys(f.volumes)), slices.Collect(maps.Keys(f.networks))} {
		for _, n := range names {
			if strings.HasPrefix(n, name) {
				left = append(left, n)
			}
		}
	}
	return left
}

// What Docker is still making when a build is cancelled is removed with the rest,
// and the cancelled build is over only then.
func TestWhatIsBeingMadeWhenABuildIsCancelledGoesWithIt(t *testing.T) {
	for what, where := range madeForABuild {
		t.Run(what, func(t *testing.T) {
			r, f, late := lately(t, where[0], where[1])
			r.builds.grace = time.Minute
			req := buildRequestOf(nil)
			createBuild(t, r, req)
			sendSource(t, r, req)
			<-late.entered
			cancelled := make(chan Build, 1)
			go func() {
				build, _ := r.CancelBuild(context.Background(), req.BuildID)
				cancelled <- build
			}()
			select {
			case build := <-cancelled:
				t.Errorf("over before that: %s", mustJSON(t, build))
			case <-time.After(50 * time.Millisecond):
			}
			close(late.release)
			if build := <-cancelled; build.State != BuildCancelled {
				t.Fatalf("%s", mustJSON(t, build))
			}
			for _, left := range f.ofBuild(r.buildName(req.BuildID)) {
				if !strings.HasSuffix(left, "-src") && !strings.HasSuffix(left, "-tmp") && !strings.HasSuffix(left, "-out") {
					t.Errorf("%s is left", left)
				}
			}
			soon(t, "rid of its volumes", func() bool { return len(f.ofBuild(r.buildName(req.BuildID))) == 0 })
		})
	}
}

// A Docker that takes longer than anybody waits is looked after: what it makes of
// a build that is over keeps nothing, and the next build of the service need not
// wait for it.
func TestWhatIsMadeTooLateIsRemoved(t *testing.T) {
	for what, where := range madeForABuild {
		t.Run(what, func(t *testing.T) {
			r, f, late := lately(t, where[0], where[1])
			r.builds.grace = 10 * time.Millisecond
			req := buildRequestOf(nil)
			createBuild(t, r, req)
			sendSource(t, r, req)
			<-late.entered
			if build, err := r.CancelBuild(context.Background(), req.BuildID); err != nil || build.State != BuildCancelled {
				t.Fatalf("%s %v", mustJSON(t, build), err)
			}
			soon(t, "rid of the rest", func() bool { return len(f.ofBuild(r.buildName(req.BuildID))) == 0 })
			close(late.release)
			<-late.made
			soon(t, "rid of what came late", func() bool { return len(f.ofBuild(r.buildName(req.BuildID))) == 0 })
			if build := buildNow(t, r, buildRequestOf(nil)); build.State != BuildSucceeded {
				t.Errorf("the next one: %s", mustJSON(t, build))
			}
			f.mu.Lock()
			defer f.mu.Unlock()
			if len(f.networks) != 0 {
				t.Errorf("%v", f.networks)
			}
		})
	}
}

// Also when nobody cancelled anything: Docker just does not answer.
func TestWhatIsMadeWithoutAnAnswerIsRemoved(t *testing.T) {
	r, f, late := lately(t, "/containers/create", "-s0")
	r.http.Timeout = 100 * time.Millisecond
	req := buildRequestOf(nil)
	createBuild(t, r, req)
	sendSource(t, r, req)
	if build := buildIs(t, r, req); build.State != BuildFailed || build.Error.Code != "RUNNER_UNAVAILABLE" {
		t.Fatalf("%s", mustJSON(t, build))
	}
	close(late.release)
	<-late.made
	soon(t, "rid of what came late", func() bool { return len(f.ofBuild(r.buildName(req.BuildID))) == 0 })
}

// The source of a build that is cancelled meanwhile.
func TestWhatIsMadeTooLateForASourceIsRemoved(t *testing.T) {
	for what, where := range map[string][2]string{"its volume": {"/volumes/create", "-src"}, "its loader": {"/containers/create", "-load"}} {
		t.Run(what, func(t *testing.T) {
			r, f, late := lately(t, where[0], where[1])
			r.builds.grace = 10 * time.Millisecond
			req := buildRequestOf(nil)
			createBuild(t, r, req)
			sent := make(chan error, 1)
			go func() {
				_, err := r.PutBuildSource(context.Background(), req.BuildID, bytes.NewReader(entriesTar(t, builtSource...)))
				sent <- err
			}()
			<-late.entered
			if build, err := r.CancelBuild(context.Background(), req.BuildID); err != nil || build.State != BuildCancelled {
				t.Fatalf("%s %v", mustJSON(t, build), err)
			}
			requireCode(t, <-sent, "STALE_OPERATION")
			close(late.release)
			<-late.made
			soon(t, "rid of what came late", func() bool { return len(f.ofBuild(r.buildName(req.BuildID))) == 0 })
		})
	}
}

// A runner that stops does not wait for it; the next one looks after it when it
// starts.
func TestRunnerStopsWithoutWaitingForWhatIsLate(t *testing.T) {
	r, f, late := lately(t, "/containers/create", "-help")
	r.builds.grace, r.builds.latePause = 10*time.Millisecond, time.Minute
	req := buildRequestOf(nil)
	createBuild(t, r, req)
	sendSource(t, r, req)
	<-late.entered
	if build, err := r.CancelBuild(context.Background(), req.BuildID); err != nil || build.State != BuildCancelled {
		t.Fatalf("%s %v", mustJSON(t, build), err)
	}
	began := time.Now()
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(began); took > 10*time.Second {
		t.Errorf("took %s", took)
	}
	close(late.release)
	<-late.made
	if len(f.ofBuild(r.buildName(req.BuildID))) == 0 {
		t.Fatal("nothing came late")
	}
	if err := f.runner(r.opts).ReconcileBuilds(context.Background()); err != nil {
		t.Fatal(err)
	}
	soon(t, "rid of what came late", func() bool { return len(f.ofBuild(r.buildName(req.BuildID))) == 0 })
}

// Nobody looks after builds that Docker answered for.
func TestNothingIsLateOfABuildThatWasAnswered(t *testing.T) {
	r, f := proxied(t, nil)
	r.builds.latePause = time.Millisecond
	f.step = func(c *fakeBuildContainer) int { c.print("working\n"); <-c.killed; return 137 }
	req := buildRequestOf(nil)
	createBuild(t, r, req)
	sendSource(t, r, req)
	soon(t, "working", func() bool { return buildLogText(t, r, req, 0) == "working\n" })
	if build, err := r.CancelBuild(context.Background(), req.BuildID); err != nil || build.State != BuildCancelled {
		t.Fatalf("%s %v", mustJSON(t, build), err)
	}
	soon(t, "rid of it", func() bool { return len(f.ofBuild(r.buildName(req.BuildID))) == 0 })
	asked := 0
	f.mu.Lock()
	f.refuse = func(method, endpoint string) int {
		if method == "DELETE" {
			asked++
		}
		return 0
	}
	f.mu.Unlock()
	time.Sleep(100 * time.Millisecond)
	f.mu.Lock()
	defer f.mu.Unlock()
	if asked != 0 {
		t.Errorf("asked %d times", asked)
	}
}

// Nothing is begun for a build that nobody wants any more.
func TestNothingIsMadeForABuildThatIsOver(t *testing.T) {
	r, _ := newFakeBuilds(t, nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	asked := 0
	if err := r.making(ctx, "bld_x", func(context.Context) error { asked++; return nil }); err != context.Canceled {
		t.Error(err)
	}
	if asked != 0 {
		t.Errorf("asked %d times", asked)
	}
}
