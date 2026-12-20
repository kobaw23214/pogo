package mcpclient

import (
	"context"
	"net/url"
	"os"
	"strings"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// A server may ask the person something in the middle of a call
// (elicitation): fill in a form, or open a page and come back. The pool does
// not ask anyone itself. It finds which call the request belongs to and hands
// it to the host's Elicitor, with that call's own context — which says whose
// conversation it is and whether anybody is there to answer.
//
// Finding the call:
//
//   - A server on protocol 2026-07-28 does not send a request of its own. It
//     answers the tools/call with "input required", and the SDK, fulfilling
//     that inside CallTool, calls the handler with the call's context
//     (callBound marked it). That is the common case and it is exact.
//   - An older server (2025-11-25 and before) sends elicitation/create on its
//     own while the call is open, and the handler gets the connection's
//     context instead. The call it belongs to is then the one call in flight
//     on that session — when there is exactly one. With more than one (two
//     conversations, or two calls of one run, waiting on the same server at
//     once) the pool cannot tell whose it is, and asking the wrong person is
//     worse than not asking: the request is cancelled.
//
// The host is told which route the request took.
//
// What the conn declares: elicitation with both modes, as Claude Code does
// for the servers its user configured. POGO_MCP_ELICITATION=form declares the
// form mode only (a server that refuses the "url" key in the capability — the
// Java MCP SDK up to 0.17.0 does — connects again), and =off declares none.

// EnvElicitation selects what the client declares: "" (form and url),
// "form", or "off".
const EnvElicitation = "POGO_MCP_ELICITATION"

// Elicitation is one request for input as the host gets it.
type Elicitation struct {
	// Server is the server's name in mcp.json; Host is where a url server
	// lives (empty for a command).
	Server, Host string
	// Tool is the server-side name of the tool whose call asked.
	Tool string
	// Legacy means the server asked on its own and the pool matched the
	// request to the session's one open call, rather than the SDK's context.
	Legacy bool
	// Params is the request as the server sent it, the SDK having checked
	// its shape (a form's schema is flat and of the allowed types; a link
	// is present).
	Params *mcp.ElicitParams
}

// Elicitor answers one Elicitation. ctx is the call's own context; it ends
// when the call does, and the answer is not wanted after that. A nil result
// is read as cancel.
type Elicitor func(ctx context.Context, e Elicitation) *mcp.ElicitResult

// SetElicitor installs the host's answerer. Connections made after it is set
// declare elicitation; set it before the first Reconcile.
func (p *Pool) SetElicitor(e Elicitor) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.elicitor = e
}

// elicitationModes is what a conn declares, from EnvElicitation.
func elicitationModes() (form, link bool) {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(EnvElicitation))) {
	case "off", "none", "0", "false":
		return false, false
	case "form":
		return true, false
	}
	return true, true
}

// clientCapabilities is the conn's declaration: the SDK's default roots
// (kept as they were) and the elicitation modes in force.
func clientCapabilities(form, link bool) *mcp.ClientCapabilities {
	caps := &mcp.ClientCapabilities{RootsV2: &mcp.RootCapabilities{ListChanged: true}}
	if form || link {
		caps.Elicitation = &mcp.ElicitationCapabilities{}
		if form {
			caps.Elicitation.Form = &mcp.FormElicitationCapabilities{}
		}
		if link {
			caps.Elicitation.URL = &mcp.URLElicitationCapabilities{}
		}
	}
	return caps
}

// ---- calls in flight ---------------------------------------------------------

// inflightCall is one tools/call between callBound sending it and its
// answer.
type inflightCall struct {
	conn    *conn
	session *mcp.ClientSession
	tool    string
	ctx     context.Context
}

type inflightKey struct{}

type inflightSet struct {
	mu    sync.Mutex
	calls map[*inflightCall]struct{}
}

// track records a call and marks its context, so a handler running inside
// it knows it.
func (c *conn) track(ctx context.Context, cs *mcp.ClientSession, tool string) (context.Context, func()) {
	call := &inflightCall{conn: c, session: cs, tool: tool}
	// The call carries its context before anyone can find it: sole hands
	// it to a request that arrived on its own, whose handler reads call.ctx
	// without the lock.
	marked := context.WithValue(ctx, inflightKey{}, call)
	call.ctx = marked
	c.inflight.mu.Lock()
	if c.inflight.calls == nil {
		c.inflight.calls = map[*inflightCall]struct{}{}
	}
	c.inflight.calls[call] = struct{}{}
	c.inflight.mu.Unlock()
	return marked, func() {
		c.inflight.mu.Lock()
		delete(c.inflight.calls, call)
		c.inflight.mu.Unlock()
	}
}

// sole is the one call in flight on cs, if there is exactly one.
func (c *conn) sole(cs *mcp.ClientSession) *inflightCall {
	c.inflight.mu.Lock()
	defer c.inflight.mu.Unlock()
	var found *inflightCall
	for call := range c.inflight.calls {
		if call.session != cs {
			continue
		}
		if found != nil {
			return nil
		}
		found = call
	}
	return found
}

// ---- the handler -------------------------------------------------------------

var cancelElicitation = &mcp.ElicitResult{Action: "cancel"}

// handleElicit is the SDK's ElicitationHandler for this conn.
func (c *conn) handleElicit(ctx context.Context, req *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
	if req == nil || req.Params == nil || c.elicitor == nil {
		return cancelElicitation, nil
	}
	call, _ := ctx.Value(inflightKey{}).(*inflightCall)
	waitCtx := ctx
	legacy := false
	if call == nil || call.conn != c {
		// An older server asking on its own: the one call open on the
		// session it asked on, or nobody.
		call = c.sole(req.Session)
		if call == nil {
			c.logger.Warn("mcp elicitation cancelled: no single call it belongs to", "server", c.name)
			return cancelElicitation, nil
		}
		legacy = true
		var stop context.CancelFunc
		waitCtx, stop = context.WithCancel(call.ctx)
		defer stop()
		// The request also ends if the server gives up on it.
		defer context.AfterFunc(ctx, stop)()
	}
	res := c.elicitor(waitCtx, Elicitation{Server: c.name, Host: c.host(), Tool: call.tool, Legacy: legacy, Params: req.Params})
	if res == nil {
		return cancelElicitation, nil
	}
	return res, nil
}

// host is where a url server lives, for the person to see who asks.
func (c *conn) host() string {
	if c.cfg == nil || c.cfg.URL == "" {
		return ""
	}
	u, err := url.Parse(c.cfg.URL)
	if err != nil {
		return ""
	}
	return u.Host
}

// elicitationClientOptions adds the handler and the declaration to opts.
func (c *conn) elicitationClientOptions(opts *mcp.ClientOptions) {
	if c.elicitor == nil {
		return
	}
	form, link := elicitationModes()
	if !form && !link {
		return
	}
	opts.ElicitationHandler = c.handleElicit
	opts.Capabilities = clientCapabilities(form, link)
}
