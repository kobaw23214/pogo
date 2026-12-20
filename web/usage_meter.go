package web

// Metering for the usage ledger (usage_ledger.go). Every model client this
// server builds is wrapped once, where it is built, and writes each call to
// the ledger as the call returns, against whoever the call was made for:
//
//   - a conversation's client (Session.client): the conversation's owner, or
//     in a room whoever started the run; its Agent; the conversation;
//   - a conversation's calls beside its runs (Session.asideClient): the same,
//     marked with what the call was for;
//   - memory consolidation: the owner and Agent whose memory it is;
//   - generated starters and icons: the account that asked;
//   - image descriptions, whose clients are shared by every conversation:
//     the conversation whose run made the call, carried on the run's context
//     (withUsageSource), or nobody when the call came from outside a run.
//
// Subagents run as processes of their own and call their models directly;
// what they report back when they finish (tools.SubagentDetails) is written
// as one record per subagent run (recordChildUsage). It has tokens and turns
// but no cache figure and no timing.

import (
	"context"
	"strings"
	"time"

	"github.com/yosukeno/pogo/config"
	"github.com/yosukeno/pogo/identity"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

// usageWho is whom a call is written against. Account is the owner's subject
// id (identity.Scope.SubjectID), empty on a single-user server.
type usageWho struct {
	Account string
	Agent   string
	Session string
}

type usageSourceKey struct{}

// withUsageSource marks ctx as a run of s, so a client shared between
// conversations can tell whose call it made.
func withUsageSource(ctx context.Context, s *Session) context.Context {
	return context.WithValue(ctx, usageSourceKey{}, s)
}

// usageWhoFrom is whose run ctx belongs to, or nobody.
func usageWhoFrom(ctx context.Context) usageWho {
	if s, ok := ctx.Value(usageSourceKey{}).(*Session); ok && s != nil {
		return s.usageWho()
	}
	return usageWho{}
}

type usageKindKey struct{}

// withUsageKind marks the calls made under ctx with what they are for
// (usageRecord.Kind), where the client that makes them is the conversation's
// own and so cannot say: a compaction the person aimed at one of their
// messages runs on the agent's client, like every compaction (compact_at.go).
func withUsageKind(ctx context.Context, kind string) context.Context {
	return context.WithValue(ctx, usageKindKey{}, kind)
}

// meteredClient writes each call to the ledger as it returns.
type meteredClient struct {
	llm.Client
	book  *usageBook
	line  string
	model string
	price *llm.Price
	who   func(context.Context) usageWho
	// kind is usageRecord.Kind for every call of this client: set for the
	// clients of calls beside a run (aside.go), empty otherwise.
	kind string
}

// Unwrap is the client underneath, for code that asks what kind of client
// it has (llm.EstimateTokensFor).
func (c *meteredClient) Unwrap() llm.Client { return c.Client }

func (c *meteredClient) Stream(ctx context.Context, system string, history []llm.Message, schemas []llm.ToolSchema, onDelta func(llm.Delta)) (llm.Response, error) {
	started := time.Now()
	resp, err := c.Client.Stream(ctx, system, history, schemas, onDelta)
	// A call that failed before the provider reported any usage is not
	// written: whether it counted against a plan is not known, and most such
	// failures never reached the model.
	if err != nil && resp.Usage == (llm.Usage{}) {
		return resp, err
	}
	ms := resp.Timing.Total.Milliseconds()
	if ms <= 0 {
		ms = time.Since(started).Milliseconds()
	}
	who := c.who(ctx)
	kind := c.kind
	if marked, _ := ctx.Value(usageKindKey{}).(string); marked != "" {
		kind = marked
	}
	r := usageRecord{
		Account: who.Account, Agent: who.Agent, Session: who.Session,
		Line: c.line, Model: c.model, Kind: kind, Calls: 1,
		Input: resp.Usage.Input, CacheRead: resp.Usage.CacheRead,
		Output: resp.Usage.Output, Reasoning: resp.Usage.Reasoning, MS: ms,
	}
	if c.price != nil {
		cost := c.price.Cost(resp.Usage)
		r.Cost = &cost
	}
	c.book.record(r)
	return resp, err
}

// metered wraps a client built for cfg so that its calls reach the ledger.
// who names whom each call is for; nil reads it from the call's context.
func (m *Manager) metered(c llm.Client, cfg config.Resolved, who func(context.Context) usageWho) llm.Client {
	if m == nil || m.usage == nil || c == nil {
		return c
	}
	if who == nil {
		who = usageWhoFrom
	}
	model := cfg.Model
	if model == "" {
		model = c.Model()
	}
	return &meteredClient{Client: c, book: m.usage, line: cfg.Provider, model: model, price: cfg.Price, who: who}
}

// fixedUsageWho is a who for a client that only ever works for one party.
func fixedUsageWho(who usageWho) func(context.Context) usageWho {
	return func(context.Context) usageWho { return who }
}

// usageWho is whom this conversation's calls are written against: its
// owner, or in a room whoever started the run under way or last finished.
func (s *Session) usageWho() usageWho {
	who := usageWho{Agent: s.studioID, Session: s.ID}
	if payer := s.usagePayer.Load(); payer != nil {
		who.Account = *payer
	} else if s.owner != nil && !s.owner.IsRoom() {
		who.Account = s.owner.SubjectID
	}
	return who
}

// noteUsagePayer records, for the ledger, which account a room's run is
// charged to. Only a member's own message names one: an author whose id is
// the one rooms derive from a local account name (rooms.go).
func (s *Session) noteUsagePayer(author *llm.Author) {
	if author == nil || author.Name == "" {
		return
	}
	subject := identity.LocalSubject(author.Name)
	if !strings.HasPrefix(author.ID, "u_") || author.ID != "u_"+subject[:8] {
		return
	}
	s.usagePayer.Store(&subject)
}

// recordChildUsage writes what a subagent process reported when it finished.
func (s *Session) recordChildUsage(d tools.SubagentDetails) {
	if s.mgr == nil || s.mgr.usage == nil || (d.InputTok <= 0 && d.OutTok <= 0) {
		return
	}
	who := s.usageWho()
	calls := int64(d.Turns)
	if calls < 1 {
		calls = 1
	}
	r := usageRecord{
		Account: who.Account, Agent: who.Agent, Session: who.Session,
		Model: d.Model, Child: true, Calls: calls, Input: d.InputTok, Output: d.OutTok,
	}
	if d.Model != "" {
		if cfg, err := config.Resolve(d.Model); err == nil {
			r.Line = cfg.Provider
			if cfg.Price != nil {
				cost := cfg.Price.Cost(llm.Usage{Input: d.InputTok, Output: d.OutTok})
				r.Cost = &cost
			}
		}
	}
	s.mgr.usage.record(r)
}
