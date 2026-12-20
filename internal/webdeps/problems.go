package webdeps

import (
	"sync"
	"time"

	api "github.com/yosukeno/pogo/webdeps"
)

const (
	keepProblems = 500
	// Lines in the log, at once and then from time to time.
	logBurst = 30
	logEvery = 2 * time.Second
)

// A ration of lines in the log. A build can cause as many as it likes.
type ration struct {
	mu     sync.Mutex
	lines  float64
	filled time.Time
}

// allows says whether there is another line in it.
func (r *ration) allows(now time.Time) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.filled.IsZero() {
		r.lines = logBurst
	} else {
		r.lines = min(logBurst, r.lines+max(0, float64(now.Sub(r.filled))/float64(logEvery)))
	}
	r.filled = now
	if r.lines < 1 {
		return false
	}
	r.lines--
	return true
}

// problems are what builds did not get lately. They are kept in memory only.
type problems struct {
	mu     sync.Mutex
	latest []api.Problem // the last one is the latest
}

// add says whether it is another one than the last.
func (p *problems) add(problem api.Problem) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if n := len(p.latest); n > 0 {
		// Tools ask more than once, and one after another.
		last := &p.latest[n-1]
		if last.Kind == problem.Kind && last.Path == problem.Path && last.Client == problem.Client && last.Code == problem.Code {
			last.At, last.Message, last.Host, last.Status = problem.At, problem.Message, problem.Host, problem.Status
			last.Count++
			return false
		}
	}
	p.latest = append(p.latest, problem)
	if len(p.latest) > keepProblems {
		p.latest = append(p.latest[:0], p.latest[len(p.latest)-keepProblems:]...)
	}
	return true
}

// list is the latest first.
func (p *problems) list(client string, since time.Time) []api.Problem {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := []api.Problem{}
	for i := len(p.latest) - 1; i >= 0; i-- {
		problem := p.latest[i]
		if (client == "" || problem.Client == client) && !problem.At.Before(since) {
			out = append(out, problem)
		}
	}
	return out
}

// last is the latest of a kind since a time, or nil.
func (p *problems) last(kind api.Kind, since time.Time) *api.Problem {
	p.mu.Lock()
	defer p.mu.Unlock()
	for i := len(p.latest) - 1; i >= 0; i-- {
		if problem := p.latest[i]; problem.Kind == kind && problem.Code != api.ProblemNotConfigured && !problem.At.Before(since) {
			return &problem
		}
	}
	return nil
}
