package web

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/yosukeno/pogo/agent"
	"github.com/yosukeno/pogo/mcpobserve"
	"github.com/yosukeno/pogo/session"
)

// DefaultGateTimeout bounds how long a call waits for a human.
const DefaultGateTimeout = 5 * time.Minute

// Verdict is a human's answer to one approval request.
type Verdict struct {
	Allow bool
	// Args, when set, replaces what the model asked for: the approve-after-editing
	// path.
	Args json.RawMessage
	// Reason is fed back to the model on a refusal.
	Reason string
	// Remember is "tool" or "command" to grant a session-scoped pass, or
	// "rule" to save an allow rule for the Agent (policy_rules.go). Ignored
	// when the call matched a danger pattern or came from a subagent.
	Remember string
	// Rule is the rule to save with Remember "rule": one of the card's
	// rule_options. Nil saves the exact call.
	Rule *RuleSpec
}

// WebGate implements agent.ToolGate against a browser.
//
// Review blocks in the runner's goroutine while the Hub and every SSE connection
// carry on independently. That is the payoff of tying a run's lifetime to the
// session: the tab can be closed, reloaded, or replaced and the pending approval
// is still there, with a deadline the new page can render correctly.
type WebGate struct {
	hub     *Hub
	policy  *Policy
	timeout time.Duration
	// before is checked ahead of the policy on every call (Before).
	before     func() string
	beforeRule string

	// serialMain and serialSub make sure only one card per lane is on screen at a
	// time: one lane for the session's own calls, one for subagents'.
	//
	// The loop now also reviews a parallel batch one call at a time, which is
	// what gives the cards a deterministic order — a mutex alone hands the queue
	// to whichever goroutine reaches it first, so the cards used to appear in an
	// order nobody chose. This stays anyway: it is the guarantee for any caller
	// that is not the loop, and a gate that stacks cards on a reviewer is worse
	// than a redundant lock.
	//
	// Two lanes rather than one because of background subagents: a delegated task
	// outlives the run that dispatched it, so its card can sit unanswered while
	// the main conversation keeps moving. One shared lane would let that card
	// hold the main agent's own approvals behind it for the whole gate timeout —
	// a hang indistinguishable from a stuck model.
	serialMain sync.Mutex
	serialSub  sync.Mutex

	mu      sync.Mutex
	pending map[string]*pendingGate
	epoch   string // prevents a delayed pre-restart decision from targeting a new request
	n       int

	// decided, when set, hears every card a person answered or let time out:
	// the tool, whether it was allowed, who ended it ("user" or "timeout"),
	// the grant remembered with it and how long the card waited. Automatic
	// passes and cancelled runs are not decisions. assistant_stats.go records
	// them per Agent.
	decided func(req agent.GateRequest, allow bool, by, remember string, waited time.Duration)

	// saveRule, when set, saves an allow rule picked on a card. Unset for a
	// conversation that keeps no rules (a group's); its cards offer none.
	saveRule func(req agent.GateRequest, spec *RuleSpec) (SavedRule, error)

	// unattendedRun is set while a run nobody started is going in a
	// conversation a person is in: the one a background command's result
	// started (RunUnattended). Its cards expire like an unattended
	// conversation's, and the account is told of each (notify_webhook.go).
	unattendedRun atomic.Bool
	// attended is a conversation with a person in it: its cards wait for that
	// person however long it takes (Attend).
	attended bool

	// waiting, when set, hears the calls of this conversation's own run that
	// wait at a card, each time that set changes (OnWaiting).
	waiting func(callIDs []string)
	waitMu  sync.Mutex

	// expired counts the cards refused because nobody confirmed them, since
	// the last takeExpired: a run nobody is in reports it as it ends.
	expired atomic.Int32

	// runAllows holds, by run ID, what a run may do without a card
	// (AllowInRun): the run Pogo starts for an Agent to look into its service.
	runAllows sync.Map // string → func(agent.GateRequest) bool

	// allowed, when set, hears every call the gate let through, with the
	// arguments it will run with (OnAllowed).
	allowed func(agent.GateRequest)
}

// OnAllowed sets the hook that hears every call the gate lets through,
// whichever way: a rule, the mode, a grant or a person's answer. The request
// carries the arguments the call will run with, a rewrite included. The
// session uses it to know which of the calls about to run read content from
// outside the conversation (external_input.go). Call it before the session
// runs.
func (g *WebGate) OnAllowed(f func(agent.GateRequest)) { g.allowed = f }

// runAllowsRule is the rule an EvGateAuto names for a call AllowInRun passed.
const runAllowsRule = "run"

// AllowInRun lets the run with that ID make, without a card, the calls allows
// passes; nil takes that back. Where every step is the person's (strict mode),
// in plan mode, for a call a saved rule always asks about and for a subagent's
// call, the card stays. Safe on a nil gate.
func (g *WebGate) AllowInRun(run string, allows func(agent.GateRequest) bool) {
	if g == nil || run == "" {
		return
	}
	if allows == nil {
		g.runAllows.Delete(run)
		return
	}
	g.runAllows.Store(run, allows)
}

// allowedInRun reports whether the run a call is made in may make it without a
// card (AllowInRun). The policy did not refuse it and would ask.
func (g *WebGate) allowedInRun(ctx context.Context, req agent.GateRequest) bool {
	run := mcpobserve.MetadataFrom(ctx).RunID
	if run == "" || req.Origin != "" {
		return false
	}
	found, ok := g.runAllows.Load(run)
	if !ok || g.policy.State().Mode != string(ModeStandard) {
		return false
	}
	if _, asks := g.policy.AskRule(req); asks {
		return false
	}
	return found.(func(agent.GateRequest) bool)(req)
}

// takeExpired returns how many cards were refused because nobody confirmed
// them since it was last called, and starts the count again.
func (g *WebGate) takeExpired() int { return int(g.expired.Swap(0)) }

// OnWaiting sets the hook that hears which of the run's own calls wait at a
// card. The session keeps the list beside its transcript, so that after a
// restart those calls are known to have been waiting, not run
// (session.Store.MarkWaiting). Call it before the session runs.
func (g *WebGate) OnWaiting(f func(callIDs []string)) { g.waiting = f }

// noteWaiting tells the hook the calls waiting now. Subagents' cards are for
// calls in another transcript and are left out.
func (g *WebGate) noteWaiting() {
	if g.waiting == nil {
		return
	}
	// One report at a time, in order: two cards changing at once must not
	// leave the older list on disk.
	g.waitMu.Lock()
	defer g.waitMu.Unlock()
	g.mu.Lock()
	ids := []string{}
	for _, p := range g.pending {
		if p.req.Origin == "" && p.req.CallID != "" {
			ids = append(ids, p.req.CallID)
		}
	}
	g.mu.Unlock()
	g.waiting(ids)
}

// Attend makes this conversation's cards wait for their person, without a
// deadline, until they are answered or the run is cancelled. A conversation
// someone is in (one a person started, one the assistant handed on, a group's)
// is attended: a card that expired after five minutes refused the step behind
// the person's back, and the run went on to report the work done. A run nobody
// can answer (a scheduled task, a workflow, a sentinel, an unattended server)
// is not, and its cards still expire after the gate timeout. Call it before
// the session runs.
func (g *WebGate) Attend(on bool) { g.attended = on }

// RunUnattended marks the run that is starting as one nobody started, in a
// conversation that is otherwise attended: a background command's result
// woke it, and its person may be anywhere. A card it raises gets the
// unattended deadline (on 11-18 a scheduled run's step sat waiting for a
// confirmation, and nobody was told), and a person who steers into the run
// takes it back (RunUnattended(false)). Safe on a nil gate.
func (g *WebGate) RunUnattended(on bool) {
	if g != nil {
		g.unattendedRun.Store(on)
	}
}

// Attended reports whether the conversation has a person who answers it
// (Attend). A request an MCP server makes for the person's input is shown
// only where this is so (mcp_elicit.go).
func (g *WebGate) Attended() bool { return g.attended }

// OnSaveRule sets the rule-saving hook; call it before the session runs.
func (g *WebGate) OnSaveRule(f func(req agent.GateRequest, spec *RuleSpec) (SavedRule, error)) {
	g.saveRule = f
}

// Before sets a check made ahead of everything else on every call: a reason
// it returns refuses the call, under rule. Call it before the session runs.
func (g *WebGate) Before(rule string, check func() string) {
	g.beforeRule, g.before = rule, check
}

// OnDecision sets the decision hook; call it before the session runs.
func (g *WebGate) OnDecision(f func(req agent.GateRequest, allow bool, by, remember string, waited time.Duration)) {
	g.decided = f
}

type pendingGate struct {
	id string
	// req is the call the card asks about, for ApproveAll to judge again.
	req agent.GateRequest
	// All three are buffered so a UI action never blocks on the reviewer
	// goroutine's scheduling.
	decide chan Verdict
	freeze chan struct{}
	thaw   chan struct{}
}

func NewWebGate(hub *Hub, policy *Policy, timeout time.Duration) *WebGate {
	if timeout <= 0 {
		timeout = DefaultGateTimeout
	}
	return &WebGate{
		hub: hub, policy: policy, timeout: timeout,
		pending: make(map[string]*pendingGate),
		epoch:   rand.Text(),
	}
}

// Review implements agent.ToolGate.
func (g *WebGate) Review(ctx context.Context, req agent.GateRequest) agent.GateDecision {
	d := g.review(ctx, req)
	if d.Allow && g.allowed != nil {
		if d.Args != nil {
			req.Args = d.Args
		}
		g.allowed(req)
	}
	return d
}

// review is Review's decision: refused, passed by the policy, or answered at
// a card.
func (g *WebGate) review(ctx context.Context, req agent.GateRequest) agent.GateDecision {
	if g.before != nil {
		if reason := g.before(); reason != "" {
			return g.refuse(req, g.beforeRule, reason)
		}
	}
	if rule, auto, refusal := g.policy.Check(req); refusal != "" {
		return g.refuse(req, rule, refusal)
	} else if auto {
		// An automatic pass still gets published: the timeline should be able to
		// show that a call went through under a rule, without a card.
		g.hub.Publish(Event{
			Type: EvGateAuto, CallID: req.CallID, Name: req.ToolName, Rule: rule,
		})
		return agent.Allow
	}
	if g.allowedInRun(ctx, req) {
		g.hub.Publish(Event{Type: EvGateAuto, CallID: req.CallID, Name: req.ToolName, Rule: runAllowsRule})
		return agent.Allow
	}

	// A subagent's card queues behind other subagents' cards, never behind the
	// session's own — see the lane fields for why.
	lane := &g.serialMain
	if req.Origin != "" {
		lane = &g.serialSub
	}
	lane.Lock()
	defer lane.Unlock()

	// The run may have been cancelled while this call waited its turn in the
	// queue behind another card.
	if err := ctx.Err(); err != nil {
		return agent.Deny("Run was cancelled")
	}

	p := g.open(req)
	// keep: the server is stopping while this card waits. The call stays
	// recorded as waiting (OnWaiting), as it would be had the process been
	// killed, and the conversation is stopped at it after the restart.
	keep := false
	defer func() {
		g.close(p.id)
		if !keep {
			g.noteWaiting()
		}
	}()
	// A previous request may have held the lane while the user changed mode
	// or remembered a grant. Register first so a concurrent ApproveAll cannot
	// miss this waiter between the policy check and opening its pending slot.
	if rule, auto, refusal := g.policy.Check(req); refusal != "" {
		return g.refuse(req, rule, refusal)
	} else if auto {
		g.hub.Publish(Event{Type: EvGateAuto, CallID: req.CallID, Name: req.ToolName, Rule: rule})
		return agent.Allow
	}

	danger := Danger(req)
	// A saved "always ask" rule that brought this card up: the card says so,
	// and offers no rule to save, since the ask rule would ask again anyway.
	askLabel, askGroup, askGroupName := "", "", ""
	if r, ok := g.policy.AskRule(req); ok {
		askLabel, askGroup, askGroupName = r.label(), r.Group, r.GroupName
	}
	// Outside content the conversation has read is why this card is up: an
	// address nobody gave, or a command auto mode would have run. The card
	// says so. A saved ask rule is its own reason.
	var external *ExternalAsk
	if askLabel == "" {
		external = g.policy.AfterExternal(req)
	}
	// The rules this card may offer to save. No allow rule for a risky call
	// or a subagent's: neither can become a standing grant. A deny rule only
	// narrows, so it is offered for those too.
	var options, denies []RuleOption
	if g.saveRule != nil {
		scope, ok := g.policy.scopeNow()
		if askLabel == "" {
			options = ruleOptions(req, scope, ok)
		}
		denies = denyOptions(req, scope, ok)
	}
	asked := time.Now()
	// One resettable timer for the whole wait, for a conversation nobody is
	// in; an attended one has no deadline and no timer (Attend). Deliberately
	// not created inside the loop with a deferred Stop: that accumulates
	// defers until the function returns.
	var deadline time.Time
	var timer *time.Timer
	var expired <-chan time.Time
	var deadlineMS int64
	if !g.attended || g.unattendedRun.Load() {
		deadline = asked.Add(g.timeout)
		deadlineMS = deadline.UnixMilli()
		timer = time.NewTimer(time.Until(deadline))
		defer timer.Stop()
		expired = timer.C
	}
	g.noteWaiting()
	g.hub.Publish(Event{
		Type: EvGateRequest, GateID: p.id, CallID: req.CallID, Name: req.ToolName,
		Args: req.Args, Deadline: deadlineMS, Danger: danger, Origin: req.Origin,
		RuleOptions: options, DenyOptions: denies, Outbound: Outbound(req), AskRule: askLabel,
		AskGroup: askGroup, AskGroupName: askGroupName, External: external,
	})

	var (
		frozen    bool
		remaining time.Duration
	)
	for {
		select {
		case v := <-p.decide:
			d := agent.GateDecision{Allow: v.Allow, Reason: v.Reason, Args: v.Args}
			if !v.Allow && d.Reason == "" {
				d.Reason = "The user rejected this call"
			}
			// A danger match cannot be turned into a standing grant: one fast
			// click should not open something for the rest of the session.
			//
			// Neither can a subagent's call. The grant is session-scoped, so
			// remembering one would let a delegated command widen the policy the
			// user's own calls are judged by — the invariant runs the other way,
			// and this is the one place it could be inverted.
			remembered := ""
			// Nor can a request to leave the boundary, or for the address of a
			// standing service: they are asked each time.
			//
			// What is remembered is the call as it was approved. An answer that
			// rewrote the arguments approved those, and the reviewer changed them
			// because they did not want the ones the model asked for: the grant
			// is keyed on the rewrite, and the rewrite is held to the same two
			// rules (the page never sends both; agent_task_approve can).
			approved := req
			if len(v.Args) > 0 {
				approved.Args = v.Args
			}
			if v.Allow && v.Remember != "" && len(danger) == 0 && req.Origin == "" && !escalated(req) &&
				len(Danger(approved)) == 0 && !escalated(approved) && !handsOutAddress(req) && !handsOutAddress(approved) {
				remembered = g.remember(v.Remember, v.Rule, approved, external)
			}
			// A refusal may save "always deny". It only narrows, so a risky
			// call, a subagent's and a request to leave the boundary may be
			// named too.
			if !v.Allow && v.Remember == "rule" && v.Rule != nil {
				g.rememberDeny(v.Rule, req)
			}
			g.hub.Publish(Event{
				Type: EvGateResolved, GateID: p.id, CallID: req.CallID,
				Allow: v.Allow, Reason: d.Reason, By: "user",
			})
			if g.decided != nil {
				g.decided(req, v.Allow, "user", remembered, time.Since(asked))
			}
			return d

		case <-p.freeze:
			// The user started editing the arguments. Rewriting a command takes
			// time and must not be judged as not answering. Without a deadline
			// there is nothing to pause.
			if timer != nil && !frozen {
				frozen, remaining = true, max(time.Duration(0), time.Until(deadline))
				timer.Stop()
				paused := true
				g.hub.Publish(Event{Type: EvGateDeadline, GateID: p.id, Deadline: deadline.UnixMilli(), Frozen: &paused, RemainingMS: remaining.Milliseconds()})
			}

		case <-p.thaw:
			if timer != nil && frozen {
				frozen = false
				deadline = time.Now().Add(remaining)
				timer.Reset(remaining)
				paused := false
				g.hub.Publish(Event{
					Type: EvGateDeadline, GateID: p.id, Deadline: deadline.UnixMilli(),
					Frozen: &paused,
				})
			}

		case <-expired:
			// Refusing on timeout, never allowing: an unattended gate must fail
			// closed. The refusal is information, so the loop keeps going and the
			// model can say what it wanted and why it could not. Only a run nobody
			// can answer gets here (Attend).
			reason := fmt.Sprintf("Nobody was there to confirm this call within %s (this run has no one to answer it), so it was not run", g.timeout)
			g.expired.Add(1)
			g.hub.Publish(Event{
				Type: EvGateResolved, GateID: p.id, CallID: req.CallID,
				Allow: false, Reason: reason, By: "timeout",
			})
			if g.decided != nil {
				g.decided(req, false, "timeout", "", time.Since(asked))
			}
			return agent.Deny(reason)

		case <-ctx.Done():
			reason := "Run was cancelled"
			if stoppingServer(ctx) && req.Origin == "" {
				// Not refused and not cancelled by anyone: the step waits, and
				// the person is asked again after the restart. What the model
				// reads is what recovery would have written for it.
				keep, reason = true, session.UnconfirmedResult
			}
			g.hub.Publish(Event{
				Type: EvGateResolved, GateID: p.id, CallID: req.CallID,
				Allow: false, Reason: reason, By: "cancel",
			})
			return agent.Deny(reason)
		}
	}
}

// remember carries out an answer's "do not ask again" and reports what was
// kept: the scope asked for, "command" when a rule could not be saved and
// the call's exact command is remembered for this conversation instead,
// "host" on the card for an address nobody gave, or "devtools" on the card
// for a devtools call that can run code in the page (external is why the
// card was raised, when outside content was).
func (g *WebGate) remember(scope string, rule *RuleSpec, req agent.GateRequest, external *ExternalAsk) string {
	var state PolicyState
	var saved *SavedRule
	switch scope {
	case "rule":
		if g.saveRule != nil {
			// An answer that allows saves an allow rule only, as a refusal
			// saves a deny rule only (rememberDeny).
			r, err := SavedRule{}, errRuleAllowAnswer
			if effect, _ := normalEffect(ruleEffect(rule)); effect == EffectAllow {
				r, err = g.saveRule(req, rule)
			}
			if err == nil {
				saved = &r
				state = g.policy.State()
				break
			}
			g.hub.Publish(Event{Type: EvError, Error: "the rule was not saved (" + err.Error() + "); this command will not be asked about again in this conversation"})
		}
		// Not saved: keep the answer for this conversation at least.
		key := grantKeyOf(req.Args)
		if key == "" {
			return ""
		}
		state = g.policy.AllowToolCommand(req.ToolName, key)
		scope = "command"
	case "tool":
		// The card for fetching an address nobody gave, or sending the
		// browser to one, after outside content (external_input.go), offers
		// "do not ask about this host again", and that is what its answer is:
		// the host of the address as approved, for this conversation. Not the
		// tool: a grant for all fetching would answer for every address the
		// model puts together from here on.
		if external != nil && external.Kind == ExternalAskAddress {
			host := g.policy.answerHost(req)
			if host == "" {
				return ""
			}
			state = g.policy.AllowFetchHost(host)
			scope = "host"
			break
		}
		// The card for a devtools call that can run code in the page offers
		// "do not ask about such calls again": not the browser, whose other
		// steps never asked, and not where pages go, which is still asked.
		if external != nil && external.Kind == ExternalAskDevTools {
			state = g.policy.AllowDevTools()
			scope = "devtools"
			break
		}
		// The card for a file change offers "do not ask about file changes
		// again": one answer about one kind of step. write and edit are two
		// tools only to the model, so the grant covers both — remembering one
		// and asking again for the other on the next step would read as the
		// answer having been ignored.
		if req.ToolName == "write" || req.ToolName == "edit" {
			g.policy.AllowTool("write")
			state = g.policy.AllowTool("edit")
		} else {
			state = g.policy.AllowTool(req.ToolName)
		}
	case "command":
		// The key, not the bare command: the grant covers the call the user actually
		// looked at, workdir included. See grantKeyOf.
		key := grantKeyOf(req.Args)
		if key == "" {
			return ""
		}
		state = g.policy.AllowToolCommand(req.ToolName, key)
	default:
		return ""
	}
	g.hub.Publish(Event{Type: EvPolicyChanged, Policy: &state, By: "user", SavedRule: saved})
	return scope
}

// rememberDeny saves the "always deny" rule a refusal asked for. Only a deny
// rule: a refusal never saves anything that lets a call through.
func (g *WebGate) rememberDeny(rule *RuleSpec, req agent.GateRequest) {
	if g.saveRule == nil {
		return
	}
	if effect, err := normalEffect(rule.Effect); err != nil || effect != EffectDeny {
		return
	}
	saved, err := g.saveRule(req, rule)
	if err != nil {
		// Not "the rule was not saved (…); …": the page reads that one as an
		// allow kept for the conversation instead.
		g.hub.Publish(Event{Type: EvError, Error: "the deny rule was not saved (" + err.Error() + "); the call was refused this once"})
		return
	}
	state := g.policy.State()
	g.hub.Publish(Event{Type: EvPolicyChanged, Policy: &state, By: "user", SavedRule: &saved})
}

// refuse turns a call away without a card (plan mode, a saved deny rule),
// leaving the refusal on the timeline.
func (g *WebGate) refuse(req agent.GateRequest, rule, reason string) agent.GateDecision {
	if rule == "" {
		rule = RulePlanRefused
	}
	g.hub.Publish(Event{Type: EvGateRefused, CallID: req.CallID, Name: req.ToolName, Rule: rule, Reason: reason, Origin: req.Origin})
	return agent.Deny(reason)
}

// RefuseAll answers every card waiting on a human with a refusal. Called when
// the session enters plan mode: the cards on screen ask to change something,
// which plan mode no longer allows.
func (g *WebGate) RefuseAll(reason string) {
	g.mu.Lock()
	pending := make([]*pendingGate, 0, len(g.pending))
	for _, p := range g.pending {
		pending = append(pending, p)
	}
	g.mu.Unlock()
	for _, p := range pending {
		select {
		case p.decide <- Verdict{Allow: false, Reason: reason}:
		default:
		}
	}
}

func (g *WebGate) open(req agent.GateRequest) *pendingGate {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.n++
	p := &pendingGate{
		id:     fmt.Sprintf("g%s_%d", g.epoch, g.n),
		req:    req,
		decide: make(chan Verdict, 1),
		freeze: make(chan struct{}, 1),
		thaw:   make(chan struct{}, 1),
	}
	g.pending[p.id] = p
	return p
}

func (g *WebGate) close(id string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.pending, id)
}

func (g *WebGate) get(id string) (*pendingGate, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	p, ok := g.pending[id]
	return p, ok
}

// Decide delivers a verdict from the UI.
func (g *WebGate) Decide(id string, v Verdict) error {
	p, ok := g.get(id)
	if !ok {
		return fmt.Errorf("no pending approval %q", id)
	}
	select {
	case p.decide <- v:
		return nil
	default:
		// Already answered by another tab, or resolved by timeout in between.
		return fmt.Errorf("approval %q is already resolved", id)
	}
}

// ApproveAll allows every card currently waiting on a human that the policy
// would now pass without one. Called when the session switches into auto
// mode or changes its confirmation checks. Decide only gates future calls,
// so cards already on screen would otherwise wait for a click or timeout
// even after the rule changed. Cards that still match an enabled
// confirmation check or a saved ask rule remain waiting.
// No Remember — the switch is the standing grant; a card resolved this way
// must not mint another one on top.
func (g *WebGate) ApproveAll() {
	g.mu.Lock()
	pending := make([]*pendingGate, 0, len(g.pending))
	for _, p := range g.pending {
		pending = append(pending, p)
	}
	g.mu.Unlock()
	for _, p := range pending {
		if _, auto, refusal := g.policy.Check(p.req); !auto || refusal != "" {
			continue
		}
		select {
		case p.decide <- Verdict{Allow: true}:
		default:
			// Resolved between the snapshot and the send: nothing to do.
		}
	}
}

// Freeze pauses the countdown while the user edits the arguments.
func (g *WebGate) Freeze(id string) error {
	return g.signal(id, func(p *pendingGate) chan struct{} { return p.freeze })
}

// Thaw resumes a paused countdown from where it stopped.
func (g *WebGate) Thaw(id string) error {
	return g.signal(id, func(p *pendingGate) chan struct{} { return p.thaw })
}

func (g *WebGate) signal(id string, pick func(*pendingGate) chan struct{}) error {
	p, ok := g.get(id)
	if !ok {
		return fmt.Errorf("no pending approval %q", id)
	}
	select {
	case pick(p) <- struct{}{}:
	default:
		// A duplicate click is not an error; the reviewer is already in that state.
	}
	return nil
}

// endUnconfirmed is the run info's end_reason for a conversation that stopped
// at a step waiting for confirmation: the server stopped while the card was
// open, so the step was not run (session.Store.StoppedAtConfirmation). The
// page says so, and the person can go on from there.
const endUnconfirmed = "unconfirmed"

// keepRunState has the gate's waiting calls kept beside the transcript, and
// says on the session's run info where an earlier process left the
// conversation: stopped at a step waiting for confirmation, or with its run
// interrupted by the server stopping.
func keepRunState(gate *WebGate, hub *Hub, store *session.Store) {
	gate.OnWaiting(func(callIDs []string) {
		if err := store.MarkWaiting(callIDs); err != nil {
			sessionLog(filepath.Base(store.Path()), "").Warn("could not record the calls waiting for confirmation", "err", err)
		}
	})
	switch {
	case store.StoppedAtConfirmation():
		hub.restoreRunEnd(endUnconfirmed, "", "")
	case store.InterruptedByRestart():
		hub.restoreRunEnd(string(agent.EndAborted), abortRestart, restartMessage)
	}
}
