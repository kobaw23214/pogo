package tools

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"
)

// An MCP server can stop in the middle of a call to ask the person something
// (elicitation: a form to fill in, or a page to open). Two things about the
// call change while it waits for them:
//
//   - The call's timeout bounds the server's work, not the person's: while
//     they answer, its clock stands still (PauseMCPCallClock), the way the
//     run's own ceiling does not count the time a card waits for them.
//   - What they were asked, and how it ended, is kept on the call's details
//     (MCPDetails.Elicitations) for the conversation to show — the fields'
//     names and the link's host, never what was typed. What was typed goes
//     to the server and nowhere else.

// MCPElicitation is one request for input a server made during a call, as
// the conversation records it.
type MCPElicitation struct {
	// Mode is "form" or "url".
	Mode string `json:"mode"`
	// Outcome is how it ended: "accepted", "declined", "cancelled" (the
	// person, or the run stopping, put it aside), "timed_out", and four the
	// host decided without asking anyone — "refused_secret" (the form asked
	// for a password or a key, which a form is not for), "no_one" (nobody
	// could answer in this run), "invalid" (a form or link that could not
	// be shown) and "shared" (an older request on a multi-account connection).
	Outcome string `json:"outcome"`
	// Fields are the form's fields as the person saw them (their titles).
	Fields []string `json:"fields,omitempty"`
	// Host is where a link led.
	Host string `json:"host,omitempty"`
}

// The outcomes.
const (
	ElicitAccepted      = "accepted"
	ElicitDeclined      = "declined"
	ElicitCancelled     = "cancelled"
	ElicitTimedOut      = "timed_out"
	ElicitRefusedSecret = "refused_secret"
	ElicitNoOne         = "no_one"
	ElicitInvalid       = "invalid"
	ElicitShared        = "shared"
)

// maxMCPElicitations bounds what one call keeps: a server that asks again
// and again cannot grow a tool result without end.
const maxMCPElicitations = 16

type mcpElicitationNotes struct {
	mu   sync.Mutex
	list []MCPElicitation
}

type mcpElicitationNotesKey struct{}

func withMCPElicitationNotes(ctx context.Context) (context.Context, *mcpElicitationNotes) {
	n := &mcpElicitationNotes{}
	return context.WithValue(ctx, mcpElicitationNotesKey{}, n), n
}

func (n *mcpElicitationNotes) taken() []MCPElicitation {
	n.mu.Lock()
	defer n.mu.Unlock()
	if len(n.list) == 0 {
		return nil
	}
	out := make([]MCPElicitation, len(n.list))
	for i, e := range n.list {
		e.Fields = append([]string(nil), e.Fields...)
		out[i] = e
	}
	return out
}

// RecordMCPElicitation keeps note on the MCP call ctx belongs to. Outside a
// call it does nothing.
func RecordMCPElicitation(ctx context.Context, note MCPElicitation) {
	n, ok := ctx.Value(mcpElicitationNotesKey{}).(*mcpElicitationNotes)
	if !ok {
		return
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if len(n.list) < maxMCPElicitations {
		note.Fields = append([]string(nil), note.Fields...)
		n.list = append(n.list, note)
	}
}

// mcpElicitationNote is what the model is told about a request the host
// settled without the person: it reads only the server's answer otherwise,
// and that answer says "declined" or "cancelled" without saying who or why.
func mcpElicitationNote(notes []MCPElicitation) string {
	var lines []string
	seen := map[string]bool{}
	for _, e := range notes {
		if seen[e.Outcome] {
			continue
		}
		seen[e.Outcome] = true
		switch e.Outcome {
		case ElicitRefusedSecret:
			lines = append(lines, "[This server sent a form during the call that asked for a password, a key or a similar secret. Pogo declined it on the person's behalf without showing it: a form is not where such things are given. If the service needs one, the person gives it on the service's own page.]")
		case ElicitNoOne:
			lines = append(lines, "[This server asked for input from the person during the call, and nobody could answer in this run, so Pogo cancelled the request.]")
		case ElicitInvalid:
			lines = append(lines, "[This server asked for input during the call in a shape Pogo cannot show (a field type it does not support, too many fields, or an unusable link), so Pogo cancelled the request.]")
		case ElicitShared:
			lines = append(lines, "[This server asked for input during the call through an older version of the MCP protocol, on a connection several accounts share. Pogo cannot tell whose call such a request is for, so it cancelled the request without showing it to anyone. Asking again will not help; an administrator can give this account its own credentials for this server, or the server can be updated to MCP 2026-07-28.]")
		}
	}
	return strings.Join(lines, "\n")
}

// ---- the call's clock -------------------------------------------------------

// errMCPCallTimedOut is the cause a call's context ends with when its own
// clock ran out.
var errMCPCallTimedOut = errors.New("mcp call timed out")

// mcpCallClock is one call's timeout, which a person's answer pauses. It is
// a timer rather than a context deadline because a deadline cannot be moved.
type mcpCallClock struct {
	mu      sync.Mutex
	left    time.Duration
	since   time.Time
	timer   *time.Timer
	paused  int
	fired   bool
	stopped bool
	cancel  context.CancelCauseFunc
}

type mcpCallClockKey struct{}

func startMCPCallClock(parent context.Context, limit time.Duration) (context.Context, *mcpCallClock) {
	ctx, cancel := context.WithCancelCause(parent)
	c := &mcpCallClock{left: limit, since: time.Now(), cancel: cancel}
	c.mu.Lock()
	c.timer = time.AfterFunc(limit, c.expire)
	c.mu.Unlock()
	return context.WithValue(ctx, mcpCallClockKey{}, c), c
}

func (c *mcpCallClock) expire() {
	c.mu.Lock()
	if c.paused > 0 || c.stopped || c.fired {
		// Paused just as it went off: resume starts it again with what was
		// left, which is about nothing, so it goes off then.
		c.mu.Unlock()
		return
	}
	c.fired = true
	c.mu.Unlock()
	c.cancel(errMCPCallTimedOut)
}

func (c *mcpCallClock) pause() func() {
	c.mu.Lock()
	if c.paused == 0 && !c.fired && !c.stopped {
		c.timer.Stop()
		c.left -= time.Since(c.since)
		if c.left < 0 {
			c.left = 0
		}
	}
	c.paused++
	c.mu.Unlock()
	var once sync.Once
	return func() { once.Do(c.resume) }
}

func (c *mcpCallClock) resume() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.paused--
	if c.paused > 0 || c.fired || c.stopped {
		return
	}
	c.since = time.Now()
	c.timer = time.AfterFunc(c.left, c.expire)
}

// stop ends the clock when the call has returned, and releases its context.
func (c *mcpCallClock) stop() {
	c.mu.Lock()
	c.stopped = true
	c.timer.Stop()
	c.mu.Unlock()
	c.cancel(nil)
}

// timedOut reports whether the call's own clock ran out.
func (c *mcpCallClock) timedOut() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.fired
}

// PauseMCPCallClock stops the timeout of the MCP call ctx belongs to until
// the returned function is called. Pauses nest; each returned function counts
// once however often it is called. Outside a call it does nothing.
func PauseMCPCallClock(ctx context.Context) (resume func()) {
	if c, ok := ctx.Value(mcpCallClockKey{}).(*mcpCallClock); ok {
		return c.pause()
	}
	return func() {}
}
