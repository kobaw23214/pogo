package web

// Lending a member's own credentials to one request in a group conversation.
//
// An account can carry its own token for an MCP server (users.json
// mcp_tokens). In its private conversations that token is used instead of
// the shared one; a room belongs to everyone in it, so its conversations use
// the shared credentials only. A member who asks the room's Agent for
// something can lend their own for that one request: the run it starts
// calls those servers as them.
//
// Three rules keep the lender in charge of what their credentials reach:
//
//   - One run, and only while they drive it. Each call checks, at the moment
//     it is made, that the run is still the lent one and the lender is still
//     the person it works for. Once another member takes the run over, the
//     remaining calls go out on the shared credentials (or fail, for a server
//     with none). The next run starts without.
//   - The lender sees each result first. A call made with their credentials
//     is held when it comes back: everyone in the room is told that it is
//     waiting and for whom (lent_waiting, never the content), only the lender
//     can read it, and only they decide. Shared, it goes to the Agent and so
//     into the conversation; withheld, or not decided in time, the Agent is
//     told that the member did not share it. The owner cannot read it either.
//   - It is on the ledger: who lent which servers to which run, and each
//     result shared or withheld.
//
// The plan, with the defaults taken and their alternatives, is item seven of
// docs/group-chat-phase4.md.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/yosukeno/pogo/identity"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/mcpclient"
	"github.com/yosukeno/pogo/tools"
)

const (
	// EvLentWaiting says a result made with a member's credentials is held
	// for them; EvLentSettled that it was shared or withheld.
	EvLentWaiting EventType = "lent_waiting"
	EvLentSettled EventType = "lent_settled"

	roomAuditLend         = "lend"          // Actor lent Subject (servers) to RunID
	roomAuditLendShare    = "lend_share"    // Actor shared what Subject (server · tool) returned
	roomAuditLendWithhold = "lend_withhold" // Actor did not; Detail says why

	lentStateWaiting  = "waiting"
	lentStateShared   = "shared"
	lentStateWithheld = "withheld"

	// lentPreviewRunes bounds what the lender is shown of one result.
	lentPreviewRunes = 20000
)

var (
	// roomLendWait is how long a result waits for its lender.
	roomLendWait = 10 * time.Minute
	// roomLendArmed is how long a lend waits for the run it was asked for.
	roomLendArmed = 30 * time.Second
)

// LentWait is a held result as the room sees it: what, whose and its state,
// never its content.
type LentWait struct {
	ID     string `json:"id"`
	RunID  string `json:"run_id,omitempty"`
	Lender string `json:"lender"`
	Server string `json:"server"`
	Tool   string `json:"tool"`
	At     int64  `json:"at"`
	State  string `json:"state"`
	// Reason says why a result was withheld: declined, timeout or stopped.
	Reason string `json:"reason,omitempty"`
}

func (h *Hub) foldLentWaitLocked(t EventType, w LentWait) {
	kept := h.lentWaits[:0:0]
	for _, x := range h.lentWaits {
		if x.ID != w.ID {
			kept = append(kept, x)
		}
	}
	if t == EvLentWaiting {
		kept = append(kept, w)
	}
	h.lentWaits = kept
}

// roomLendRequest is a member's offer, made with their message, to lend
// their own credentials to the run it starts.
type roomLendRequest struct {
	lender  string
	scope   identity.Scope
	servers []string
	at      time.Time
}

// roomLend is a run that has a member's credentials.
type roomLend struct {
	runID   string
	lender  string
	scope   identity.Scope
	servers []string
}

// lentResult is a held result: the room's view of it and what came back.
type lentResult struct {
	LentWait
	res     *mcp.CallToolResult
	err     error
	decided chan bool
}

// armLend records the offer; the run start that follows takes it up if it is
// that member's (roomLendStartedLocked).
func (s *Session) armLend(req roomLendRequest) {
	s.mu.Lock()
	s.lendNext = &req
	s.mu.Unlock()
}

// roomLendStartedLocked gives the starting run the lend armed for its author,
// if there is one. Every run start clears both: an offer is for one run.
func (s *Session) roomLendStartedLocked(runID string, author *llm.Author) {
	next := s.lendNext
	s.lendNext, s.lend = nil, nil
	if next == nil || author == nil || next.lender != author.Name || time.Since(next.at) > roomLendArmed {
		return
	}
	s.lend = &roomLend{runID: runID, lender: next.lender, scope: next.scope, servers: next.servers}
	s.audit(RoomAuditEntry{Kind: roomAuditLend, Actor: next.lender, Subject: strings.Join(next.servers, ", "), RunID: runID})
}

// lendingFor names the lender while run runID still has their credentials:
// it is the lent run, under way, and still working for them.
func (s *Session) lendingFor(runID string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	l := s.lend
	if l == nil || l.runID != runID || s.active == nil || s.active.id != runID || s.driver == nil || s.driver.Name != l.lender {
		return "", false
	}
	return l.lender, true
}

// lentTools is what a lent run projects of the lender's servers: the
// lender's tools, each reaching its server through lentCaller.
type lentTools struct {
	tools   []tools.Tool
	trusted []string
	names   map[string]bool
}

// lentProjection builds the lent run's tools for the servers lent, from the
// lender's own pool. shared is the room's pool, for the calls made after the
// lender stops driving. Nil when the run is not lent.
func (s *Session) lentProjection(ctx context.Context, shared *mcpclient.Pool) *lentTools {
	s.mu.Lock()
	l, only, runID := s.lend, s.mcpOnly, ""
	if s.active != nil {
		runID = s.active.id
	}
	s.mu.Unlock()
	if l == nil || l.runID != runID {
		return nil
	}
	scope := l.scope
	pool := s.mgr.poolFor(&scope)
	if pool == nil || pool == shared {
		return nil
	}
	if err := pool.Refresh(ctx); err != nil {
		// Same as the shared refresh: a stale catalog stays usable.
		s.hub.Publish(Event{Type: EvError, Error: "个人授权的 MCP 目录刷新失败：" + err.Error()})
	}
	sharedTools, _, _ := shared.SnapshotServers(only)
	sharedByName := map[string]*tools.MCPTool{}
	for _, t := range sharedTools {
		if mt, ok := t.(*tools.MCPTool); ok {
			sharedByName[mt.Name()] = mt
		}
	}
	out := &lentTools{names: map[string]bool{}}
	for _, server := range l.servers {
		if only != nil && !only[server] {
			continue
		}
		mine, trusted, _ := pool.SnapshotServers(map[string]bool{server: true})
		for _, t := range mine {
			mt, ok := t.(*tools.MCPTool)
			if !ok {
				continue
			}
			var fallback tools.MCPCaller
			if st := sharedByName[mt.Name()]; st != nil {
				fallback = st.Caller()
			}
			lent := mt.WithCaller(s.lentCaller(l.runID, server, mt.Caller(), mt.Timeout(), fallback), mt.Timeout()+roomLendWait)
			out.tools = append(out.tools, lent)
			out.names[mt.Name()] = true
		}
		out.trusted = append(out.trusted, trusted...)
	}
	return out
}

// withLentTools puts the lent run's tools in place of the shared ones of the
// same name.
func withLentTools(all []tools.Tool, trusted []string, lent *lentTools) ([]tools.Tool, []string) {
	if lent == nil || len(lent.tools) == 0 {
		return all, trusted
	}
	var outTools []tools.Tool
	for _, t := range all {
		if !lent.names[t.Name()] {
			outTools = append(outTools, t)
		}
	}
	var outTrusted []string
	for _, n := range trusted {
		if !lent.names[n] {
			outTrusted = append(outTrusted, n)
		}
	}
	return append(outTools, lent.tools...), append(outTrusted, lent.trusted...)
}

// lentCaller makes one call of a lent run: with the lender's connection while
// they still drive it, held until they decide; with the shared one after.
func (s *Session) lentCaller(runID, server string, mine tools.MCPCaller, own time.Duration, shared tools.MCPCaller) tools.MCPCaller {
	return func(ctx context.Context, name string, args json.RawMessage) (*mcp.CallToolResult, error) {
		lender, ok := s.lendingFor(runID)
		if !ok {
			if shared == nil {
				return nil, fmt.Errorf("这次运行已经不再使用成员的个人授权，%s 没有共享的凭据可用", server)
			}
			callCtx, cancel := context.WithTimeout(ctx, own)
			defer cancel()
			return shared(callCtx, name, args)
		}
		callCtx, cancel := context.WithTimeout(ctx, own)
		res, err := mine(callCtx, name, args)
		cancel()
		return s.holdForLender(ctx, runID, lender, server, name, res, err)
	}
}

// holdForLender keeps a result back until its lender shares or withholds it,
// the run stops, or the wait runs out.
func (s *Session) holdForLender(ctx context.Context, runID, lender, server, tool string, res *mcp.CallToolResult, callErr error) (*mcp.CallToolResult, error) {
	w := &lentResult{
		LentWait: LentWait{ID: "lr" + randomID(6), RunID: runID, Lender: lender, Server: server, Tool: tool, At: nowMS(), State: lentStateWaiting},
		res:      res, err: callErr, decided: make(chan bool, 1),
	}
	s.lentMu.Lock()
	if s.lent == nil {
		s.lent = map[string]*lentResult{}
	}
	s.lent[w.ID] = w
	s.lentMu.Unlock()
	view := w.LentWait
	s.hub.Publish(Event{Type: EvLentWaiting, Lent: &view})

	shared, reason := false, ""
	select {
	case shared = <-w.decided:
		if !shared {
			reason = "declined"
		}
	case <-ctx.Done():
		reason = "stopped"
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			reason = "timeout"
		}
	}
	s.lentMu.Lock()
	delete(s.lent, w.ID)
	s.lentMu.Unlock()
	view.State, view.Reason = lentStateShared, reason
	subject := server + " · " + tool
	if shared {
		s.audit(RoomAuditEntry{Kind: roomAuditLendShare, Actor: lender, Subject: subject, RunID: runID})
	} else {
		view.State = lentStateWithheld
		s.audit(RoomAuditEntry{Kind: roomAuditLendWithhold, Actor: lender, Subject: subject, Detail: reason, RunID: runID})
	}
	s.hub.Publish(Event{Type: EvLentSettled, Lent: &view})
	if shared {
		return res, callErr
	}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{
		Text: fmt.Sprintf("这次调用用的是 %s 的个人授权，%s 没有把结果分享给群里。不要换个方式重试；需要的话请 %s 自己说明。", lender, lender, lender),
	}}}, nil
}

// lentResultFor is a held result, for its lender only.
func (s *Session) lentResultFor(id, me string) (*lentResult, bool) {
	s.lentMu.Lock()
	defer s.lentMu.Unlock()
	w, ok := s.lent[id]
	if !ok || w.Lender != me {
		return nil, false
	}
	return w, true
}

// lentPreview is a held result as its lender reads it: the words, and what
// else there is named.
func lentPreview(res *mcp.CallToolResult, err error) (string, bool) {
	if err != nil {
		return "调用失败：" + err.Error(), true
	}
	if res == nil {
		return "", false
	}
	var parts []string
	for _, c := range res.Content {
		switch v := c.(type) {
		case *mcp.TextContent:
			parts = append(parts, v.Text)
		case *mcp.ImageContent:
			parts = append(parts, "[图片 "+v.MIMEType+"]")
		case *mcp.AudioContent:
			parts = append(parts, "[音频 "+v.MIMEType+"]")
		default:
			parts = append(parts, fmt.Sprintf("[%T]", c))
		}
	}
	if res.StructuredContent != nil {
		if b, err := json.Marshal(res.StructuredContent); err == nil {
			parts = append(parts, string(b))
		}
	}
	return clipRunes(strings.Join(parts, "\n"), lentPreviewRunes), res.IsError
}

// ---- the server's side -----------------------------------------------------

// mcpServerNames is the servers mcp.json configures.
func (m *Manager) mcpServerNames() map[string]bool {
	m.mcpOwnerMu.Lock()
	defer m.mcpOwnerMu.Unlock()
	out := map[string]bool{}
	for name := range m.mcpBase.Servers {
		out[name] = true
	}
	return out
}

// roomLendable is what an account could lend an Agent of a room: the servers
// it has its own token for that the Agent uses.
func (s *Server) roomLendable(me, agentID string) []string {
	if s.auth == nil || me == "" {
		return nil
	}
	tokens := s.auth.mcpTokensFor(me)
	if len(tokens) == 0 {
		return nil
	}
	configured := s.mgr.mcpServerNames()
	var uses map[string]bool
	if a, ok := s.mgr.studio.get(agentID); ok && a.MCPServers != nil {
		uses = map[string]bool{}
		for _, name := range *a.MCPServers {
			uses[name] = true
		}
	}
	var out []string
	for name := range tokens {
		if configured[name] && (uses == nil || uses[name]) {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

// armRoomLend takes up a member's offer to lend their credentials to the
// request they are sending.
func (s *Server) armRoomLend(r *http.Request, sess *Session, rec roomRecord) error {
	me := callerName(r)
	servers := s.roomLendable(me, rec.agentOf(sess.ID))
	if len(servers) == 0 {
		return errors.New("你没有可以借给这个 Agent 的个人授权")
	}
	scope, ok := s.ownerScope(r)
	if !ok {
		return errors.New("无法确认你的账号")
	}
	sess.armLend(roomLendRequest{lender: me, scope: scope, servers: servers, at: time.Now()})
	return nil
}

// handleLentResult is GET /api/sessions/{sid}/lent/{id}: a held result, for
// its lender alone.
func (s *Server) handleLentResult(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.session(w, r)
	if !ok {
		return
	}
	held, ok := sess.lentResultFor(r.PathValue("id"), callerName(r))
	if !ok {
		writeErr(w, http.StatusNotFound, ErrNotFound)
		return
	}
	text, isError := lentPreview(held.res, held.err)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{"lent": held.LentWait, "text": text, "is_error": isError})
}

// handleLentDecide is POST /api/sessions/{sid}/lent/{id} {"share": bool}.
func (s *Server) handleLentDecide(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.session(w, r)
	if !ok {
		return
	}
	var body struct {
		Share *bool `json:"share"`
	}
	if err := decodeBody(r, &body); err != nil || body.Share == nil {
		writeErr(w, http.StatusBadRequest, errors.New(`需要 {"share": true 或 false}`))
		return
	}
	held, ok := sess.lentResultFor(r.PathValue("id"), callerName(r))
	if !ok {
		writeErr(w, http.StatusNotFound, ErrNotFound)
		return
	}
	select {
	case held.decided <- *body.Share:
	default:
		// Already decided; the second answer changes nothing.
	}
	w.WriteHeader(http.StatusNoContent)
}
