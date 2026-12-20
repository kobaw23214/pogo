package main

import (
	"context"
	"net/http"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Automatic memory extraction in a run of the harness.
//
// After each run of a conversation the server can make one more model call
// that files what is worth keeping into the Agent's memory
// (web/memory_distill.go). The switch is a setting, off unless somebody turned
// it on — so in a harness run, which starts from an empty HOME, it never ran:
// every memory workload before this one measured consolidation and the notes
// an Agent writes itself, and nothing that extraction does. A workload sets
// memory_auto to turn it on.
//
// The call is off the answer's path: the conversation is idle and the reply is
// there while it is still going, and it publishes no event. The harness has to
// wait for it all the same — before it stops the server (which would cancel
// the call), before it opens the conversation whose memory is being measured,
// and before the last look at the workspace. What says a pass is over is one
// line on the server's console, which the harness keeps as server.log:
//
//	session <id>: memory: distilled 2 note(s) into …
//	session <id>: memory: distill kept nothing: …
//	session <id>: memory: distill skipped: …
//
// one line per run that ended. A build from before 2026-11-14 says nothing
// when a pass kept nothing; for such a build the wait runs to its limit, which
// is the pass's own time limit and a little more, and the report counts it.

// distillLimit is how long one wait lasts at most: the call's own limit
// (distillTimeout, two minutes) and a margin for it to start and to write.
const distillLimit = 135 * time.Second

var distillEndedLine = regexp.MustCompile(`^session (\S+): memory: (?:distill skipped|distill kept nothing|distilled \d+ note)`)

// distillEnded counts, per session, the passes the console says are over.
func distillEnded(console string) map[string]int {
	out := map[string]int{}
	for _, line := range strings.Split(console, "\n") {
		if m := distillEndedLine.FindStringSubmatch(line); m != nil {
			out[m[1]]++
		}
	}
	return out
}

// distillStats is what a run's report says about extraction.
type distillStats struct {
	// Passes is how many runs' passes were seen to end; Unseen how many were
	// waited for to the limit without a line — a pass that kept nothing under
	// a build that does not say so, or one that never started.
	Passes int `json:"passes"`
	Unseen int `json:"unseen,omitempty"`
}

// distillWatch waits for passes by reading the server's console.
type distillWatch struct {
	console string // path of server.log
	limit   time.Duration
	every   time.Duration

	mu    sync.Mutex
	seen  map[string]int // session -> passes seen to end
	lost  map[string]int // session -> passes given up on
	asked map[string]int // session -> runs already waited for
}

func newDistillWatch(console string) *distillWatch {
	return &distillWatch{console: console, limit: distillLimit, every: 300 * time.Millisecond,
		seen: map[string]int{}, lost: map[string]int{}, asked: map[string]int{}}
}

// wait returns once the passes of sid's first runs runs are over, or the limit
// has gone by since it was called. Runs it has already waited for and given up
// on are not waited for again. A nil watch (extraction is off) does not wait.
func (d *distillWatch) wait(ctx context.Context, sid string, runs int) {
	if d == nil || sid == "" {
		return
	}
	d.mu.Lock()
	lost, asked := d.lost[sid], d.asked[sid]
	d.mu.Unlock()
	if runs <= asked {
		return
	}
	deadline := time.Now().Add(d.limit)
	for {
		raw, _ := os.ReadFile(d.console)
		ended := distillEnded(string(raw))[sid]
		over := ended+lost >= runs
		if over || time.Now().After(deadline) || ctx.Err() != nil {
			d.mu.Lock()
			d.seen[sid] = ended
			if !over && ctx.Err() == nil {
				d.lost[sid] = runs - ended
			}
			d.asked[sid] = runs
			d.mu.Unlock()
			return
		}
		select {
		case <-ctx.Done():
		case <-time.After(d.every):
		}
	}
}

func (d *distillWatch) stats() *distillStats {
	if d == nil {
		return nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	s := &distillStats{}
	for _, n := range d.seen {
		s.Passes += n
	}
	for _, n := range d.lost {
		s.Unseen += n
	}
	return s
}

// runsBySession splits an observation's runs by conversation: the assistant
// target keys a Worker's runs "<session>/<run>", everything else belongs to
// the conversation the user talks to.
func runsBySession(runs map[string]string, front string) map[string]int {
	out := map[string]int{}
	for id := range runs {
		sid := front
		if i := strings.IndexByte(id, '/'); i > 0 {
			sid = id[:i]
		}
		out[sid]++
	}
	return out
}

// enableMemoryAuto turns the extraction switch on, as the settings dialog
// does. The setting is saved in the server's HOME, so it is still on after the
// restart that follows the history conversations.
func enableMemoryAuto(ctx context.Context, c *client) error {
	var out struct {
		On bool `json:"memory_auto"`
	}
	return c.do(ctx, http.MethodPut, "/api/memory-auto", map[string]any{"memory_auto": true}, &out)
}
