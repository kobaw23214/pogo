package web

import (
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/yosukeno/pogo/agent"
	"github.com/yosukeno/pogo/tools"
)

// Mode is how much of the agent's work needs a human's eyes.
type Mode string

const (
	// ModeStrict reviews every mutation, including file writes.
	ModeStrict Mode = "strict"
	// ModeStandard reviews bash only. The file tools are already confined to the
	// working directory by the path guard, and their effect is visible as a diff
	// and usually recoverable from git. bash has neither property, which makes it
	// the one tool worth interrupting for by default.
	ModeStandard Mode = "standard"
	// ModeAuto applies saved rules and this account's enabled checks unless
	// the account explicitly allows all commands for this Agent.
	ModeAuto Mode = "auto"
	// ModePlan lets the agent look but not change anything: read-only tools
	// and commands the read-only list passes run; every other call is refused
	// with PlanRefusal, without a card, whatever was granted before. The user
	// chooses it; it ends when they choose another mode (LeavePlan).
	ModePlan Mode = "plan"
)

// PlanRefusal is what the model is told when plan mode stops a call.
const PlanRefusal = "Plan mode is on: nothing may be changed yet, so this call was not run. " +
	"Keep investigating with read-only tools and read-only commands, then submit your plan for the user to approve. " +
	"Changes can be made once they approve it and choose another mode."

// RulePlanRefused is the rule on a gate_refused event from plan mode.
const RulePlanRefused = "plan"

// ParseMode validates a mode name coming off the wire.
func ParseMode(s string) (Mode, bool) {
	switch Mode(s) {
	case ModeStrict, ModeStandard, ModeAuto, ModePlan:
		return Mode(s), true
	}
	return "", false
}

// Policy decides which calls can skip review. It is session state, deliberately
// not per-connection: reloading the browser must not silently re-arm a gate the
// user turned off, nor leave the banner off while auto mode is still active.
type Policy struct {
	mu   sync.Mutex
	mode Mode
	// remaining counts down loop turns for a turn-limited auto mode. Turns, not
	// tool calls, because "let it run three more rounds" is the unit people
	// actually think in.
	remaining int
	limited   bool

	// allowTool and allowCmd are session-scoped "always allow" grants.
	allowTool map[string]bool
	allowCmd  map[string]bool
	// MCP grants are tied to immutable pool entries. Unchanged entries retain
	// identity across list pulls; definition/connection changes replace them.
	mcpTools    map[string]tools.Tool
	mcpTrusted  map[string]bool
	mcpCommands map[string]map[string]bool

	// readOnly names tools declared read-only by a skill manifest
	// (annotations.readOnlyHint). Set once at session creation from the
	// manager's fixed catalog. The annotation is only the bundle author's
	// claim, though, and an author's claim is not what grants the exemption:
	// Decide honours it solely while the OS sandbox is active and the mode is
	// not strict — the exemption rests on a host-controlled fact about where
	// the command runs, never on the manifest's say-so alone.
	readOnly map[string]bool

	// sandboxActive is the fact the readOnlyHint exemption rests on: whether
	// commands will really run inside the OS sandbox. A field rather than a
	// direct call so the policy's decisions stay testable on machines with no
	// sandbox at all; production code never touches it after NewPolicy.
	sandboxActive func() bool

	// readScope is where the session's read tool may look, asked at the
	// moment of deciding. Nil, or answering false, switches the read-only
	// command exemption and saved rules off; see SetReadScope.
	readScope func() (tools.ReadScope, bool)
	// rules lists the saved allow rules the session is judged by
	// (policy_rules.go); nil for none.
	rules        func() []SavedRule
	autoSettings func() autoApprovalSettings

	// planReturn is the mode plan mode was entered from, where LeavePlan
	// goes back to by default.
	planReturn Mode
	// selfConfirming names tools that carry their own confirmation (the plan
	// submission): they pass the gate in every mode, plan mode included.
	selfConfirming map[string]bool

	// boundary reports that this conversation's commands run inside its own
	// boundary (an ordinary conversation's CommandScope). Inside one the
	// files that decide what git runs are mounted read-only.
	boundary bool
	// boundaryNet reports that the boundary leaves the network reachable
	// (POGO_SANDBOX_NET=1). Only a boundary without it lets the default mode
	// run commands without a card (quietInsideLocked).
	boundaryNet bool

	// external reports that the conversation has read content from outside
	// it (MarkExternal). Set once and never cleared: what was read stays in
	// front of the model. See external_input.go for what it changes.
	external bool
	// given answers whether an address web_fetch or the browser would go to
	// is one the person gave or one an outside result showed
	// (SetGivenAddresses). Nil: no address is known to be either.
	given func(address string) bool
	// fetchHosts are the hosts the person said, on a card, not to ask about
	// again in this conversation (AllowFetchHost): one list for web_fetch
	// and the browser.
	fetchHosts map[string]bool
	// devTools: the person said, on a card, not to ask again in this
	// conversation about devtools calls that can run code in the page or
	// change it (AllowDevTools).
	devTools bool
}

// MarkExternal records that the conversation has read content from outside
// it, and reports whether this was the first time.
func (p *Policy) MarkExternal() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	first := !p.external
	p.external = true
	return first
}

// External reports whether the conversation has read content from outside it.
func (p *Policy) External() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.external
}

// SetGivenAddresses supplies the answer to "did the person give this address,
// or an earlier outside result show it". It is asked at the moment of
// deciding, outside the policy's lock: it reads the conversation's record.
func (p *Policy) SetGivenAddresses(f func(address string) bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.given = f
}

// AllowFetchHost stops asking, for the rest of the conversation, about
// fetching addresses on one host that nobody gave, or sending the browser to
// them.
func (p *Policy) AllowFetchHost(host string) PolicyState {
	p.mu.Lock()
	defer p.mu.Unlock()
	if host = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), "."); host != "" {
		if p.fetchHosts == nil {
			p.fetchHosts = map[string]bool{}
		}
		p.fetchHosts[host] = true
	}
	return p.stateLocked()
}

// newAddress reports a call, in a conversation that has read outside content,
// that goes to an address neither the person nor an earlier outside result
// gave, on a host the person has not answered for: a web_fetch, or the
// browser sending a page somewhere (tools.BrowserDestinations: navigate, a
// new tab, open_pages, those steps in a batch, devtools' Page.navigate). host
// is the one host those addresses are on; "" when they are on more than one,
// or when one of them does not say where it goes by itself.
//
// An address is the one part of such a call that can carry something out,
// and one nobody gave is one the model put together after reading someone
// else's text. Arguments the tool refuses before it asks anything of anyone
// are not asked about: nothing would leave.
func (p *Policy) newAddress(req agent.GateRequest) (host string, asks bool) {
	var goes []tools.BrowserDestination
	switch req.ToolName {
	case tools.WebFetchName:
		address, host, ok := tools.WebFetchAddress(req.Args)
		if !ok {
			return "", false
		}
		goes = []tools.BrowserDestination{{Address: address, Host: host}}
	case tools.BrowserName:
		goes = tools.BrowserDestinations(req.Args)
	}
	if len(goes) == 0 {
		return "", false
	}
	p.mu.Lock()
	external, given := p.external, p.given
	var open []tools.BrowserDestination
	for _, d := range goes {
		if d.Host == "" || !p.fetchHosts[d.Host] {
			open = append(open, d)
		}
	}
	p.mu.Unlock()
	if !external {
		return "", false
	}
	var asked []tools.BrowserDestination
	for _, d := range open {
		// An address that says where it goes only against the page the
		// browser is on is never one that was given: the same words lead
		// somewhere else from another page.
		if d.Host != "" && given != nil && given(d.Address) {
			continue
		}
		asked = append(asked, d)
	}
	if len(asked) == 0 {
		return "", false
	}
	for _, d := range asked[1:] {
		if d.Host != asked[0].Host {
			return "", true
		}
	}
	return asked[0].Host, true
}

// answerHost is the host a card for an address nobody gave is answered for:
// the host of the address as approved, or for the browser the one host the
// approved call's new addresses are on. "" when there is none to answer for.
func (p *Policy) answerHost(req agent.GateRequest) string {
	if req.ToolName == tools.WebFetchName {
		_, host, _ := tools.WebFetchAddress(req.Args)
		return host
	}
	host, _ := p.newAddress(req)
	return host
}

// devToolsAsks reports a devtools call that can run code in the page or change
// it (tools.BrowserDevToolsChangesPage), in a conversation that has read
// outside content and was not told on a card to stop asking about them. Where
// what such a call reads goes is up to the code it runs: there is no address
// to judge, so the call is asked about as a whole.
func (p *Policy) devToolsAsks(req agent.GateRequest) bool {
	if req.ToolName != tools.BrowserName || !tools.BrowserDevToolsChangesPage(req.Args) {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.external && !p.devTools
}

// AllowDevTools stops asking, for the rest of the conversation, about devtools
// calls that can run code in the page or change it.
func (p *Policy) AllowDevTools() PolicyState {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.devTools = true
	return p.stateLocked()
}

// AfterExternal says why a call the policy asks about is asked about because
// of outside content the conversation has read, for its card; nil when that
// is not the reason. An address nobody gave, and a devtools call that can run
// code in the page, are ones in every mode. A command is one only where auto
// mode would have run it without a card.
func (p *Policy) AfterExternal(req agent.GateRequest) *ExternalAsk {
	if host, asks := p.newAddress(req); asks {
		return &ExternalAsk{Kind: ExternalAskAddress, Host: host}
	}
	if p.devToolsAsks(req) {
		return &ExternalAsk{Kind: ExternalAskDevTools}
	}
	if _, ok := bashCallOf(req); !ok {
		return nil
	}
	p.mu.Lock()
	auto, external, boundary, readSettings := p.mode == ModeAuto, p.external, p.boundary, p.autoSettings
	p.mu.Unlock()
	if !auto || !external {
		return nil
	}
	var settings autoApprovalSettings
	if readSettings != nil {
		settings = readSettings()
	}
	if settings.allowAllCommands {
		return nil
	}
	checks := settings.checks
	hits := presetHits(req, checks)
	if !autoCheckEnabled(checks, AutoCheckExternal) || configuredAutoFloorWith(req, checks, hits) ||
		((len(gitCommandWrites(req)) > 0 || hits["git_write"]) && !boundary && autoCheckEnabled(checks, "git_write")) {
		return nil
	}
	return &ExternalAsk{Kind: ExternalAskCommand}
}

// WebServiceSwapRequest is the synthetic tool name under which a person is asked
// whether a proposed version of a standing service is put into use
// (askWebServiceSwap). Like BrowserArmRequest it is no tool, and the name is
// there so that the question rides the gate's card. Unlike it, no mode, grant
// or rule answers it: what a proposal replaces is in use by others, and who may
// replace it is its owner's to say each time. Plan mode, which changes nothing,
// refuses it.
const WebServiceSwapRequest = "web-service-swap"

// RuleBoundaryInside is the audit rule of a command that ran without a card
// because it runs inside the conversation's boundary, one without the network.
const RuleBoundaryInside = "boundary:inside"

// SetBoundary records whether this conversation's commands run inside its own
// boundary and whether that boundary leaves the network reachable. Set once,
// at construction.
func (p *Policy) SetBoundary(inside, network bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.boundary = inside
	p.boundaryNet = inside && network
}

// quietInsideLocked reports a boundary in which the default mode runs a
// command without a card, unless it is on the danger list, sends something
// out or asks to escalate: one without the network. With the network a
// command reaches whatever the machine reaches (the container's loopback,
// the private network, a cloud host's metadata address) and can send what it
// read in an ordinary request, which neither table sees; the files are kept
// apart, the network is not. There the default mode asks as it does without
// a boundary, and the read-only list, the saved rules and the grants for this
// conversation still spare the cards they spare there.
func (p *Policy) quietInsideLocked() bool {
	return p.boundary && !p.boundaryNet
}

// MarkSelfConfirming names tools whose call is itself a request for the
// user's decision, shown by their own card — the plan submission. They pass
// the gate without a second card, in every mode.
func (p *Policy) MarkSelfConfirming(names ...string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.selfConfirming == nil {
		p.selfConfirming = map[string]bool{}
	}
	for _, n := range names {
		p.selfConfirming[n] = true
	}
}

// LeavePlan ends plan mode: to the given mode, or with "" to the mode it was
// entered from (standard when that is unknown). Outside plan mode it changes
// nothing.
func (p *Policy) LeavePlan(to Mode) PolicyState {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.mode != ModePlan {
		return p.stateLocked()
	}
	if to == "" || to == ModePlan {
		to = p.planReturn
	}
	if to == "" {
		to = ModeStandard
	}
	p.mode, p.planReturn = to, ""
	p.remaining, p.limited = 0, false
	return p.stateLocked()
}

// PlanReturnMode is the mode LeavePlan(to) would switch to.
func (p *Policy) PlanReturnMode(to Mode) Mode {
	p.mu.Lock()
	defer p.mu.Unlock()
	if to != "" && to != ModePlan {
		return to
	}
	if p.planReturn != "" {
		return p.planReturn
	}
	return ModeStandard
}

// SetRules gives the policy the saved allow rules to judge commands by. They
// are read at the moment of deciding, so a rule saved or deleted elsewhere
// applies to the next call.
func (p *Policy) SetRules(f func() []SavedRule) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.rules = f
}

// SetAutoChecks supplies the account-and-Agent confirmation settings. They
// are read for each decision so a saved change applies to live conversations.
func (p *Policy) SetAutoChecks(f func() []AutoApprovalCheck) {
	if f == nil {
		p.setAutoSettings(nil)
		return
	}
	p.setAutoSettings(func() autoApprovalSettings { return autoApprovalSettings{checks: f()} })
}

func (p *Policy) setAutoSettings(f func() autoApprovalSettings) {
	p.mu.Lock()
	p.autoSettings = f
	p.mu.Unlock()
}

// scopeNow is the read scope as it is now.
func (p *Policy) scopeNow() (tools.ReadScope, bool) {
	p.mu.Lock()
	f := p.readScope
	p.mu.Unlock()
	if f == nil {
		return tools.ReadScope{}, false
	}
	return f()
}

// RuleReadOnlyCommand is the audit rule of a command that ran without a card
// because every command in it only reads (tools.ReadOnlyCommand).
const RuleReadOnlyCommand = "readonly:command"

// SetReadScope turns on the read-only command exemption: in the default mode,
// a bash call whose every command only reads, and only where the session's
// read tool may already look, runs without a card.
//
// It is there to stop asking about `ls` and `git status`, which is most of
// what the command card was raised for. It is not a boundary and nothing here
// should call it one: what a command can reach is the sandbox's business, and
// a command the table does not understand is simply asked about.
func (p *Policy) SetReadScope(f func() (tools.ReadScope, bool)) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.readScope = f
}

func NewPolicy() *Policy {
	return &Policy{
		mode:          ModeStandard,
		allowTool:     make(map[string]bool),
		allowCmd:      make(map[string]bool),
		readOnly:      make(map[string]bool),
		mcpTools:      make(map[string]tools.Tool),
		mcpTrusted:    make(map[string]bool),
		mcpCommands:   make(map[string]map[string]bool),
		sandboxActive: func() bool { return tools.InitSandbox().Active() },
	}
}

// MarkReadOnly registers declared read-only tool names. The declaration alone
// does not skip review: it becomes effective only while the sandbox is active
// (and never in strict mode) — see Decide.
func (p *Policy) MarkReadOnly(names ...string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, n := range names {
		p.readOnly[n] = true
	}
}

func (p *Policy) State() PolicyState {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.stateLocked()
}

func (p *Policy) stateLocked() PolicyState {
	state := PolicyState{Mode: string(p.mode), RemainingTurns: p.remaining, External: p.external}
	if p.mode == ModePlan {
		state.PlanReturn = string(p.planReturn)
		if state.PlanReturn == "" {
			state.PlanReturn = string(ModeStandard)
		}
	}
	return state
}

// Standing reports the mode when it is a choice that lasts, the kind another
// conversation may be started from. Two modes are not: an auto mode with a
// turn limit, which lapses by itself, and plan mode, which belongs to the task
// the conversation is on. Handing either on by its name alone would turn
// "three more rounds without asking" into no asking at all, somewhere else.
func (p *Policy) Standing() (Mode, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.mode == ModePlan || (p.mode == ModeAuto && p.limited) {
		return "", false
	}
	return p.mode, true
}

// Set switches mode. A positive turns argument only means anything for auto and
// makes it expire on its own.
func (p *Policy) Set(mode Mode, turns int) PolicyState {
	p.mu.Lock()
	defer p.mu.Unlock()
	switch {
	case mode == ModePlan && p.mode != ModePlan:
		p.planReturn = p.mode
		// A turn-limited auto is not a standing choice: it lapses to the
		// default by itself (TurnStarted), and its count is not kept through
		// plan mode. Going back to it would hand out an auto with no limit.
		if p.mode == ModeAuto && p.limited {
			p.planReturn = ModeStandard
		}
	case mode != ModePlan:
		p.planReturn = ""
	}
	p.mode = mode
	p.remaining, p.limited = 0, false
	if mode == ModeAuto && turns > 0 {
		p.remaining, p.limited = turns, true
	}
	return p.stateLocked()
}

// AllowTool grants a tool a pass for the rest of the session.
func (p *Policy) AllowTool(name string) PolicyState {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.allowTool[name] = true
	return p.stateLocked()
}

// ReplaceMCP synchronizes explicit server trust with the run's projection.
// Remembered approvals belong to a particular definition and connection, not
// just a reusable wire name. Operator-configured server trust is applied anew.
func (p *Policy) ReplaceMCP(projected []tools.Tool, trusted []string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	next := make(map[string]tools.Tool, len(projected))
	for _, t := range projected {
		next[t.Name()] = t
	}
	for name, old := range p.mcpTools {
		if next[name] != old {
			delete(p.allowTool, name)
			delete(p.mcpCommands, name)
		}
	}
	for name, t := range next {
		if p.mcpTools[name] != t {
			delete(p.allowTool, name)
			delete(p.mcpCommands, name)
		}
	}
	p.mcpTools = next
	p.mcpTrusted = make(map[string]bool, len(trusted))
	for _, name := range trusted {
		if next[name] != nil {
			p.mcpTrusted[name] = true
		}
	}
}

// AllowToolCommand scopes MCP argument grants to their current tool binding.
// Ordinary shell grants keep their existing command/workdir semantics.
func (p *Policy) AllowToolCommand(name, command string) PolicyState {
	p.mu.Lock()
	if p.mcpTools[name] != nil {
		if p.mcpCommands[name] == nil {
			p.mcpCommands[name] = make(map[string]bool)
		}
		p.mcpCommands[name][command] = true
		state := p.stateLocked()
		p.mu.Unlock()
		return state
	}
	p.mu.Unlock()
	return p.AllowCommand(command)
}

// AllowCommand grants one exact command string a pass for the rest of the
// session.
//
// Exact text, never a prefix. Prefix matching a shell command is not a security
// boundary — `ls; rm -rf ~` starts with `ls` — and its real damage is convincing
// people something is being blocked. An exact string has no syntax left to
// subvert, and it still fixes the fatigue case of the same `go build ./...`
// twenty times in one session.
//
// The argument is a grant key, not necessarily a command: the gate passes
// grantKeyOf, which folds in bash's workdir. A caller with only a command string —
// the HTTP endpoint, where that is all the request can carry — therefore grants the
// default-directory form and nothing else, which is the honest reading of what it
// asked for.
func (p *Policy) AllowCommand(cmd string) PolicyState {
	p.mu.Lock()
	defer p.mu.Unlock()
	if cmd = strings.TrimSpace(cmd); cmd != "" {
		p.allowCmd[cmd] = true
	}
	return p.stateLocked()
}

// TurnStarted spends one turn of a turn-limited auto mode. It reports the mode
// it left when the budget ran out, so the caller can tell the user rather than
// let the gate quietly re-arm.
//
// The budget is spent at the start of a turn and the reversion happens at the
// start of the turn after the last one, so `/auto 3` covers exactly three turns
// rather than two and a half.
func (p *Policy) TurnStarted() (from Mode, state PolicyState, reverted bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.mode != ModeAuto || !p.limited {
		return p.mode, p.stateLocked(), false
	}
	if p.remaining > 0 {
		p.remaining--
		return p.mode, p.stateLocked(), false
	}
	p.mode, p.limited = ModeStandard, false
	return ModeAuto, p.stateLocked(), true
}

// Decide reports whether a call may skip review, and which rule said so. The
// rule name is published as an audit trail, so an automatic pass still leaves a
// mark on the timeline. A call plan mode refuses is reported as not skipping
// review; the gate asks Check, which tells the two apart.
func (p *Policy) Decide(req agent.GateRequest) (rule string, auto bool) {
	rule, auto, _ = p.Check(req)
	return rule, auto
}

const RuleAllowAllCommands = "policy:auto:all-commands"

// Check is Decide with the third outcome: refusal, given as the reason to
// tell the model — plan mode's, or a saved "always deny" rule's. A refused
// call raises no card.
//
// Only the explicit command override in auto mode precedes saved deny and
// ask rules. A tool's own confirmation and non-command checks are separate.
func (p *Policy) Check(req agent.GateRequest) (rule string, auto bool, refusal string) {
	p.mu.Lock()
	mode, scope := p.mode, p.readScope
	self := p.selfConfirming[req.ToolName]
	declaredReadOnly := p.readOnly[req.ToolName]
	sandboxActive := p.sandboxActive
	rules, readSettings := p.rules, p.autoSettings
	p.mu.Unlock()
	if req.ToolName == WebServiceSwapRequest || req.ToolName == WebServiceRequestCard {
		if mode == ModePlan {
			return RulePlanRefused, false, PlanRefusal
		}
		return "", false, ""
	}
	if self {
		return "self:" + req.ToolName, true, ""
	}
	// Read outside the lock: both settings and rules may come from disk.
	command := req.ToolName == "bash" || req.ToolName == tools.ProjectGitName
	var settings autoApprovalSettings
	if mode == ModeAuto && readSettings != nil {
		settings = readSettings()
		if command && settings.allowAllCommands {
			// The user may have left auto mode during the settings read.
			p.mu.Lock()
			mode = p.mode
			p.mu.Unlock()
			if mode == ModeAuto {
				return RuleAllowAllCommands, true, ""
			}
		}
	}
	var saved []SavedRule
	if rules != nil && command {
		saved = rules()
	}
	if r, ok := restrictMatch(req, saved, EffectDeny); ok {
		return RuleSavedDeny, false, denyRefusal(r)
	}
	_, ask := restrictMatch(req, saved, EffectAsk)
	if mode == ModePlan {
		rule, auto, refusal = planCheck(req, scope, declaredReadOnly && sandboxActive())
		if auto && ask {
			return "", false, ""
		}
		// Looking is what plan mode is for, and a fetch looks; one for an
		// address nobody gave, after outside content, asks here as elsewhere.
		if auto {
			if _, asks := p.newAddress(req); asks {
				return "", false, ""
			}
		}
		return rule, auto, refusal
	}
	if ask {
		return "", false, ""
	}
	rule, auto = p.decide(req, settings.checks)
	return rule, auto, ""
}

// handsOutAddress reports a call that gives the Agent the address of a standing
// service. Outside auto mode it is asked about each time: a grant for the whole
// tool does not cover it, and its card leaves none.
func handsOutAddress(req agent.GateRequest) bool {
	return req.ToolName == tools.WebServiceName && tools.WebServiceOpensStanding(req.Args)
}

// denyRefusal is what the model is told when a saved "always deny" rule
// refuses its command.
// The rule group is named when a person named it; the page reads both.
func denyRefusal(r SavedRule) string {
	group := ""
	if r.GroupName != "" {
		group = fmt.Sprintf(" (rule group %q)", r.GroupName)
	}
	return fmt.Sprintf("Not run: the user has a saved rule to always refuse %q%s. "+
		"Do not try to get the same done another way; if it is needed, say so and leave the decision to the user.", r.label(), group)
}

// AskRule is the saved "always ask" rule a bash call matches, for its card
// to say why it asks. The card offers no rule to save then: the ask rule
// would ask again whatever was saved.
func (p *Policy) AskRule(req agent.GateRequest) (SavedRule, bool) {
	p.mu.Lock()
	rules := p.rules
	p.mu.Unlock()
	if rules == nil || (req.ToolName != "bash" && req.ToolName != tools.ProjectGitName) {
		return SavedRule{}, false
	}
	return restrictMatch(req, rules(), EffectAsk)
}

// planCheck is plan mode's matrix: look, never change. What passes is what
// changes nothing — the read-only tools, read-only commands, delegation (the
// child's own calls come back here), and declared read-only tools under the
// sandbox. Grants and saved rules from other modes do not count.
func planCheck(req agent.GateRequest, scope func() (tools.ReadScope, bool), declaredReadOnly bool) (string, bool, string) {
	if req.ToolName == "bash" {
		if scope != nil && !escalated(req) {
			if rs, ok := scope(); ok && readOnlyBash(req, rs) {
				return RuleReadOnlyCommand, true, ""
			}
		}
		return "", false, PlanRefusal
	}
	if planReads(req) {
		return "policy:" + string(ModePlan), true, ""
	}
	if declaredReadOnly {
		return "sandbox:auto-allow:" + req.ToolName, true, ""
	}
	return "", false, PlanRefusal
}

// planReads lists the calls that change nothing, for plan mode.
func planReads(req agent.GateRequest) bool {
	switch req.ToolName {
	case "read", "ls", "find", "grep", tools.WorkspaceInfoName, tools.MemorySearchName, tools.InformationToolName, tools.ToolResultReadName, tools.ShortcutQueryName, tools.ShortcutSearchName, tools.ShortcutReadName, tools.ShortcutListName, tools.SkillSearchName, tools.SkillReadName, tools.ShellTasksName, tools.ShellOutputName, tools.AgentWorkflowReadName, tools.RequestUserInputName, tools.RequestUserInputAsyncName,
		tools.SessionRecallName, tools.SessionsListName, tools.SessionReadName, tools.ActivityReportName,
		"todo", "analyze_image", "subagent_tasks", tools.MCPDescribeName, tools.ShellDescribeName, "subagent", tools.WebFetchName, tools.WebSearchName:
		return true
	case tools.ProjectGitName:
		return tools.ProjectGitReadOnly(req.Args)
	case tools.RoomToolName:
		// Reads the group the conversation is in and nothing else. Outside
		// plan mode it passes on a grant made when a group's conversation is
		// built, and plan mode sets grants aside.
		return true
	case tools.WatchName:
		return tools.WatchReadOnly(req.Args)
	case tools.ShellTaskName:
		return tools.ShellTaskReadOnly(req.Args)
	case tools.WebServiceName:
		return tools.WebServiceReadOnly(req.Args)
	case tools.BackgroundTaskName:
		return tools.BackgroundTaskReadOnly(req.Args)
	case tools.ShortcutMergeName:
		return tools.ShortcutMergeReadOnly(req.Args)
	case tools.OfficeToolName:
		return tools.OfficeReadOnly(req.Args)
	}
	return false
}

// decide is the decision outside plan mode.
func (p *Policy) decide(req agent.GateRequest, checks []AutoApprovalCheck) (rule string, auto bool) {
	// A file change to git's own files asks whatever was granted, in every
	// mode: those files decide what git runs, and the read-only exemption
	// lets git through on the strength of them not changing unseen. Checked
	// outside the lock, like the command below, because the scope asks the
	// agent.
	if req.ToolName == "write" || req.ToolName == "edit" {
		p.mu.Lock()
		scope := p.readScope
		p.mu.Unlock()
		if gitMetadataWrite(req, cwdOf(scope)) {
			return "", false
		}
	}
	p.mu.Lock()
	mode := p.mode
	p.mu.Unlock()
	// After outside content, a fetch or a page for an address nobody gave
	// asks whatever was granted: a grant for the whole tool was given for
	// fetching, not for where to, and the card it raises is answered for a
	// host. So does a devtools call that can run code in the page, whose
	// card is answered for such calls. The browser's task grant answers
	// neither: it was given for the task, not for where the page goes. Auto
	// mode asks while the account keeps that check on. Outside the lock: the
	// answer reads the conversation's record.
	if mode != ModeAuto || autoCheckEnabled(checks, AutoCheckExternal) {
		if _, asks := p.newAddress(req); asks || p.devToolsAsks(req) {
			return "", false
		}
	}
	var hits map[string]bool
	if mode == ModeAuto {
		hits = presetHits(req, checks)
	}
	rule, auto, more := p.decideLocked(req, autoFloor(req), len(gitCommandWrites(req)) > 0, checks, hits)
	if auto || more == nil {
		return rule, auto
	}
	// Outside the lock: the judgement reads the filesystem (links, the
	// program's location, the repository), the scope asks the agent and the
	// rules may be read from disk.
	if more.scope != nil {
		if scope, ok := more.scope(); ok {
			if more.rules != nil {
				if rule := matchRule(req, more.rules(), scope); rule != "" {
					return rule, true
				}
			}
			if more.readOnly && readOnlyBash(req, scope) {
				return RuleReadOnlyCommand, true
			}
		}
	}
	if more.boundary {
		// Inside a boundary without the network, except what is on the
		// danger list and what sends something out (git push, an upload,
		// ssh): those still ask.
		if call, ok := bashCallOf(req); ok && len(tools.DangerousFragments(call.Command)) == 0 && len(tools.OutboundFragments(call.Command)) == 0 {
			return RuleBoundaryInside, true
		}
	}
	return "", false
}

// Outbound returns the parts of a command call that send something out of
// the machine (tools.OutboundFragments), for the card to say why it asks.
func Outbound(req agent.GateRequest) []string {
	call, ok := bashCallOf(req)
	if !ok {
		return nil
	}
	return tools.OutboundFragments(call.Command)
}

// commandCheck is what Decide still has to look at for a command the
// policy's own state would ask about.
type commandCheck struct {
	scope func() (tools.ReadScope, bool)
	rules func() []SavedRule
	// readOnly: the default mode, where the read-only list applies.
	readOnly bool
	// boundary: the default mode in a conversation whose commands run inside
	// their own boundary without the network, where every command that is
	// not on the danger list and sends nothing out runs without a card.
	boundary bool
}

// autoFloor is the original set of confirmation checks, retained in modes
// other than auto. Auto mode reads its account-and-Agent overrides separately.
func autoFloor(req agent.GateRequest) bool {
	return escalated(req) || len(dangerList(req)) > 0 || len(Outbound(req)) > 0
}

func autoCheckEnabled(checks []AutoApprovalCheck, id string) bool {
	for _, check := range checks {
		if check.ID == id {
			return check.Enabled
		}
	}
	return true
}

func configuredAutoFloor(req agent.GateRequest, checks []AutoApprovalCheck) bool {
	return configuredAutoFloorWith(req, checks, presetHits(req, checks))
}

// configuredAutoFloorWith is configuredAutoFloor given which preset groups'
// rules match the call (presetHits): a group's rules count where its
// recognizer does, besides it.
func configuredAutoFloorWith(req agent.GateRequest, checks []AutoApprovalCheck, hits map[string]bool) bool {
	if req.ToolName == tools.ProjectGitName && !tools.ProjectGitReadOnly(req.Args) {
		return autoCheckEnabled(checks, "git_write")
	}
	if escalated(req) && autoCheckEnabled(checks, "escalation") {
		return true
	}
	if autoCheckEnabled(checks, "dangerous") && (len(dangerList(req)) > 0 || hits["dangerous"]) {
		return true
	}
	if call, ok := bashCallOf(req); ok {
		if autoCheckEnabled(checks, "git_write") && len(tools.RemoteGitMetadataWrites(call.Command)) > 0 {
			return true
		}
		ssh, other := tools.OutboundKinds(call.Command)
		ssh, other = ssh || hits["ssh"], other || hits["outbound"]
		return ssh && autoCheckEnabled(checks, "ssh") || other && autoCheckEnabled(checks, "outbound")
	}
	return false
}

// decideLocked is everything Decide answers from the policy's own state. When
// the answer is "ask" but the call is a command, it also hands back what the
// saved rules and the read-only list need. floor: the call is on the auto
// mode's floor, so that mode decides it as the standard mode does — a grant
// for this exact command and a saved rule count, nothing else passes it. A
// grant for the whole tool ("do not ask about bash again") does not, in any
// mode: it was given on a card for one ordinary call, and what is on the
// floor is what one fast answer must not open for the rest of the
// conversation. gitWrite: the command writes into git's own files, which is
// on the floor where commands have no boundary of their own; inside one the
// files that decide what git runs are mounted read-only, and asking would be
// asking about a write that cannot happen.
func (p *Policy) decideLocked(req agent.GateRequest, floor, gitWrite bool, checks []AutoApprovalCheck, hits map[string]bool) (rule string, auto bool, more *commandCheck) {
	p.mu.Lock()
	defer p.mu.Unlock()

	onFloor := floor || (gitWrite && !p.boundary)
	// asDefault: the command is judged as the default mode judges it, with
	// the read-only list, the saved rules and the boundary. That is the
	// default mode itself, and auto mode for a command once the conversation
	// has read outside content (external_input.go): what auto mode was
	// trusted with was the model's own next step, and after someone else's
	// text has been read the next command may be theirs.
	asDefault := p.mode == ModeStandard
	if p.mode == ModeAuto {
		onFloor = configuredAutoFloorWith(req, checks, hits) || ((gitWrite || hits["git_write"]) && !p.boundary && autoCheckEnabled(checks, "git_write"))
		_, command := bashCallOf(req)
		afterExternal := command && p.external && autoCheckEnabled(checks, AutoCheckExternal)
		if !onFloor && !afterExternal {
			return "policy:auto", true, nil
		}
		if !onFloor {
			// Not on auto mode's own floor: the default mode's floor decides
			// what a grant for the whole tool covers, as it does there.
			asDefault, onFloor = true, floor || (gitWrite && !p.boundary)
		}
	}
	// Escalation asks unless auto mode's configured checks already allowed it.
	if escalated(req) {
		return "", false, nil
	}
	if p.mcpTrusted[req.ToolName] {
		return "mcp:trusted:" + req.ToolName, true, nil
	}
	if p.allowTool[req.ToolName] && !onFloor && !handsOutAddress(req) {
		return "session:tool:" + req.ToolName, true, nil
	}
	if key := grantKeyOf(req.Args); key != "" && req.ToolName != tools.ShellStopName && req.ToolName != tools.ShellTaskName {
		if p.mcpTools[req.ToolName] != nil {
			if p.mcpCommands[req.ToolName][key] {
				return "session:command", true, nil
			}
		} else if p.allowCmd[key] {
			return "session:command", true, nil
		}
	}
	// A manifest's readOnlyHint is the bundle author's claim, and an author's
	// claim cannot be what grants an exemption — qwen-code#6917 is that design
	// failing in the wild, and MCP's own spec calls annotations untrusted.
	// What grants the exemption here is a fact the bundle author cannot
	// control: this command will run inside the OS sandbox. So the hint skips
	// review only while containment is actually on — and never in strict mode,
	// which is the operator's statement that they want eyes on everything.
	// Without the sandbox the hint is display text and the call falls through
	// to the ordinary matrix.
	if p.readOnly[req.ToolName] && p.mode != ModeStrict && p.sandboxActive() {
		return "sandbox:auto-allow:" + req.ToolName, true, nil
	}
	if !p.reviewsLocked(req) {
		return "policy:" + string(p.mode), true, nil
	}
	if req.ToolName == "bash" && p.readScope != nil {
		return "", false, &commandCheck{scope: p.readScope, rules: p.rules, readOnly: asDefault,
			boundary: asDefault && p.quietInsideLocked()}
	}
	if req.ToolName == "bash" && asDefault && p.quietInsideLocked() {
		return "", false, &commandCheck{boundary: true}
	}
	return "", false, nil
}

// escalated reports a bash call that asks to run outside the boundary.
func escalated(req agent.GateRequest) bool {
	call, ok := bashCallOf(req)
	return ok && call.Escalate != ""
}

// cwdOf is the session's directory as the read scope reports it, or "".
// Only the text of a path is judged without it.
func cwdOf(scope func() (tools.ReadScope, bool)) string {
	if scope == nil {
		return ""
	}
	if rs, ok := scope(); ok {
		return rs.Cwd
	}
	return ""
}

// readOnlyBash reports a bash call that the read-only table passes, judged
// against the scope as it is now. A call the danger table flags never
// passes, whatever the read-only table says.
func readOnlyBash(req agent.GateRequest, scope tools.ReadScope) bool {
	call, ok := bashCallOf(req)
	if !ok || len(tools.DangerousFragments(call.Command)) > 0 {
		return false
	}
	ro, _ := tools.ReadOnlyCommand(call.Command, call.Workdir, scope)
	return ro
}

// gitMetadataWrite reports a write or edit whose path lands in git's files.
func gitMetadataWrite(req agent.GateRequest, cwd string) bool {
	if req.ToolName != "write" && req.ToolName != "edit" {
		return false
	}
	var a struct {
		Path string `json:"path"`
	}
	if json.Unmarshal(req.Args, &a) != nil {
		return false
	}
	return tools.GitMetadataPath(cwd, strings.TrimSpace(a.Path))
}

// reviewsLocked is the mode matrix.
func (p *Policy) reviewsLocked(req agent.GateRequest) bool {
	switch req.ToolName {
	case "read", "ls", "find", "grep", tools.WorkspaceInfoName, tools.MemorySearchName, tools.InformationToolName, tools.ToolResultReadName, tools.ShortcutQueryName, tools.ShortcutSearchName, tools.ShortcutReadName, tools.ShortcutListName, tools.SkillSearchName, tools.SkillReadName, tools.ShellTasksName, tools.ShellOutputName, tools.AgentWorkflowReadName, tools.RequestUserInputName, tools.RequestUserInputAsyncName:
		// Read-only and confined by the path guard. Reviewing them would train
		// the habit of clicking approve, which is what makes the bash prompt
		// stop meaning anything.
		return false
	case tools.SessionRecallName, tools.SessionsListName, tools.SessionReadName, tools.ActivityReportName:
		// Assistant bookkeeping: listing, reading, searching and counting the
		// owner's own conversations. None of them touches the workspace.
		return false
	case "todo", "analyze_image", "subagent_tasks", tools.MCPDescribeName, tools.ShellDescribeName:
		// The Agent's own bookkeeping and looking: its task list, a question to
		// the vision model about an image already in the conversation, the list
		// of work it delegated, the directory of tools it was given. None of
		// them changes anything a person would want back, in any mode — and a
		// card for "update my own task list" is the fastest way to teach the
		// reflex that makes the command card stop meaning anything. They used
		// to fall through to the default below, which asked for all of them.
		return false
	case "subagent":
		// Delegating runs nothing by itself: every call the child makes comes
		// back through this same gate, labelled with its origin (see
		// subagentReview). Asking for the delegation as well charges one
		// decision twice — so it is reviewed like a write, in strict mode only,
		// where every step is meant to be seen.
		return p.mode == ModeStrict
	case tools.WorkItemName:
		// A work item only opens or feeds a Worker conversation, whose own
		// calls go through its own gate — reviewed like a write, so strict
		// mode still shows every delegation.
		return p.mode == ModeStrict
	case tools.PreferenceName, tools.MemoryNoteName:
		// Writes only the user's own words (the host checks the quote) into
		// the Agent's memory, or corrects a note on them: reviewed like a
		// write in strict mode only.
		return p.mode == ModeStrict
	case tools.WebFetchName, tools.WebSearchName:
		// Fetching a public page reads, and so does a search: the address,
		// or the words, leave the host and nothing here changes. Asks only
		// when every step is reviewed.
		return p.mode == ModeStrict
	case tools.ProjectGitName:
		return !tools.ProjectGitReadOnly(req.Args)
	case tools.WatchName:
		return !tools.WatchReadOnly(req.Args)
	case tools.ShellTaskName:
		return !tools.ShellTaskReadOnly(req.Args)
	case tools.WebServiceName:
		if req.Origin == "" && (tools.WebServiceProposes(req.Args) || tools.WebServiceAsksOwner(req.Args)) {
			// A proposal, and a request of a standing service's owner, carry their
			// own approval: the host asks on a card it shows in every mode
			// (WebServiceSwapRequest, WebServiceRequestCard), and a card here as
			// well would charge one decision twice. It asks or it
			// fails: the tool takes no proposal from a host that does not ask, and
			// the host none in a run nobody answers (webServiceOwnerLinks). Only
			// this card is spared. Plan mode, the check ahead of every call and
			// the saved rules come before it, and a delegated task, which has no
			// such tool, is asked about as ever.
			return false
		}
		return !tools.WebServiceReadOnly(req.Args)
	case tools.BackgroundTaskName:
		return !tools.BackgroundTaskReadOnly(req.Args)
	case tools.WatchTestName:
		return true
	case tools.WatchDecideName:
		return false
	case tools.ComputerName:
		return p.mode == ModeStrict // explicit run selection and on-device review are mandatory in every mode
	case "browser":
		// The browser channel carries its own approval at task granularity: the
		// user typed /skill:browser-use <task>, or approved the arm card the
		// first unarmed call raised (BrowserGate.askArm). Either way the grant
		// is explicit and task-scoped, and a per-action card here would charge
		// one decision twice — twenty times in a twenty-step task, which is
		// precisely the reflex that makes the bash card stop meaning anything.
		// So the loop passes browser calls unreviewed on both sides of the
		// armed check, and page operations are decided in exactly one place:
		// the channel, which refuses, asks once, or runs. The exception comes
		// before this matrix (decide): once the conversation has read outside
		// content, sending a page to an address nobody gave, and a devtools
		// call that can run code in the page, ask (external_input.go).
		return false
	case "write", "edit", tools.ReportPageName, tools.ShortcutManageName, tools.ShortcutCreateName, tools.ShortcutFolderCreateName, tools.ShortcutUpdateName, tools.ShortcutFolderRenameName, tools.ShortcutMoveName, tools.SkillSaveName:
		return p.mode == ModeStrict
	case tools.ShortcutDeleteName:
		// Removing private cards deserves a visible decision in reviewed modes.
		// Fully automatic access and explicit per-tool grants remain respected
		// by Decide above; this does not silently grant a missing capability.
		return true
	case tools.ShortcutMergeName:
		// Inspecting the host's exact-duplicate plan does not write anything.
		// Applying it removes entries and follows the delete approval policy.
		return !tools.ShortcutMergeReadOnly(req.Args)
	case tools.OfficeToolName:
		// This is a host-owned, path-confined editor capability, not a shell
		// manifest hint. Reads are observed without review; strict mode reviews
		// changes just as it reviews write/edit. Invalid arguments stay on the
		// mutating side until the tool rejects them.
		return p.mode == ModeStrict && !tools.OfficeReadOnly(req.Args)
	default:
		// bash, and any declared tool that did not claim to be read-only:
		// unknown blast radius, so ask. A host tool must never arrive here by
		// omission — TestPolicyMatrixCoversEveryBuiltin walks the catalog and
		// fails when a built-in that changes nothing would raise a card.
		return true
	}
}

// grantKeyOf is what an "always allow this command" grant is stored under.
//
// The command plus its workdir, not the command alone, and the difference is a real
// one rather than tidiness. Before bash had a workdir parameter, "always allow `go
// build ./...`" could only ever mean "in the session's directory", because there was
// nowhere else for it to run. Keying on the command alone now would silently promote
// that same click to "in any directory the agent names" — a widening the user was
// never shown and could not have intended.
//
// So a grant made for a bare command does not cover a workdir'd call, and one made
// for a workdir'd call does not cover the bare form. That is the same standard
// AllowCommand already holds itself to: exact text, no generalisation.
//
// NUL is the separator because it cannot occur in either field — both come out of a
// JSON string, and a NUL would have had to survive as an escape.
func grantKeyOf(args json.RawMessage) string {
	var a struct {
		Command string `json:"command"`
		Workdir string `json:"workdir"`
	}
	if json.Unmarshal(args, &a) != nil {
		return ""
	}
	cmd := strings.TrimSpace(a.Command)
	if cmd == "" {
		return ""
	}
	if dir := strings.TrimSpace(a.Workdir); dir != "" {
		return cmd + "\x00" + dir
	}
	return cmd
}

// Danger returns the parts of a call that turn its card red.
//
// It is a prompt for the human, not a control. It never blocks and never
// changes which calls get reviewed; treating it as protection would repeat the
// mistake that rules out a command whitelist. Its behavioural effects are
// that a matching approval cannot be turned into an "always allow" grant or a
// saved rule, so a fast click cannot open something permanently, and that a
// grant already given for the whole tool does not cover a matching call
// (decideLocked).
//
// Commands are read by structure (tools.DangerousFragments): each program and
// its arguments, wherever in the line it runs. A tool other than bash is
// judged by the command it carries in a "command", "cmd" or "script" field, or
// the argument vector in a field ending in "argv"; a file change by whether it
// lands in git's own files, whose hooks run on the next commit — and a bash
// command likewise, as far as its structure shows (tools.GitMetadataWrites).
func Danger(req agent.GateRequest) []string {
	hits := dangerList(req)
	for _, f := range gitCommandWrites(req) {
		if !slices.Contains(hits, f) {
			hits = append(hits, f)
		}
	}
	return hits
}

// gitCommandWrites returns the parts of a bash call that write into git's
// own files.
func gitCommandWrites(req agent.GateRequest) []string {
	call, ok := bashCallOf(req)
	if !ok {
		return nil
	}
	return tools.GitMetadataWrites(call.Command)
}

// dangerList is Danger without a command's writes to git's files: the danger
// table for commands, and a file tool's path in git's files.
func dangerList(req agent.GateRequest) []string {
	if req.ToolName == "write" || req.ToolName == "edit" {
		var a struct {
			Path string `json:"path"`
		}
		if json.Unmarshal(req.Args, &a) == nil && tools.GitMetadataPath("", a.Path) {
			return []string{strings.TrimSpace(a.Path)}
		}
		return nil
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(req.Args, &fields) != nil {
		return nil
	}
	var hits []string
	seen := map[string]bool{}
	add := func(found []string) {
		for _, f := range found {
			if !seen[f] {
				seen[f] = true
				hits = append(hits, f)
			}
		}
	}
	for _, key := range []string{"command", "cmd", "script"} {
		var text string
		if raw, ok := fields[key]; ok && json.Unmarshal(raw, &text) == nil {
			add(tools.DangerousFragments(text))
		}
	}
	keys := make([]string, 0, len(fields))
	for key := range fields {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		var argv []string
		if strings.HasSuffix(strings.ToLower(key), "argv") && json.Unmarshal(fields[key], &argv) == nil {
			add(tools.DangerousArgv(argv))
		}
	}
	return hits
}

// readScope is the session's read tool's boundary, for the read-only command
// exemption. A session whose agent has no read tool has none.
func (s *Session) readScope() (tools.ReadScope, bool) {
	if s == nil || s.agent == nil {
		return tools.ReadScope{}, false
	}
	t, ok := s.agent.Tool("read")
	if !ok {
		return tools.ReadScope{}, false
	}
	return tools.ReadScopeOf(t)
}

// LeavePlan ends this conversation's plan mode, to the given mode or, with
// "", to the one it was entered from. Outside plan mode it changes nothing.
// The new mode is kept like any other choice of mode (setPolicyBy), and the
// change is published with By "plan".
func (s *Session) LeavePlan(to Mode) PolicyState {
	if s.policy.State().Mode != string(ModePlan) {
		return s.policy.State()
	}
	return s.setPolicyBy(s.policy.PlanReturnMode(to), 0, "plan")
}
