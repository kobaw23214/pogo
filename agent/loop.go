// Package agent contains the loop. It is the whole program in one function:
// call the model, run whatever tools it asked for, feed the results back, repeat
// until the model stops asking for tools.
package agent

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/mcpobserve"
	"github.com/yosukeno/pogo/tools"
)

// DefaultMaxTurns bounds a single Run. A model stuck in a tool-calling cycle
// would otherwise spend the whole budget unattended.
const DefaultMaxTurns = 300

// DefaultSoftTurns is the CLI's checkpoint interval (see softcap.go). It is a
// flag default only: New does not apply it, so every embedding that constructs
// Config directly — web, tests — keeps the zero value, which is off.
const DefaultSoftTurns = 10

// DefaultToolConcurrency caps how many calls in one batch run at once.
//
// A batch is rarely larger than ten, so eight is not a bottleneck in practice.
// It exists as a ceiling on file descriptors and buffered output: without it, a
// turn that asks for fifty reads would open fifty files and hold fifty truncated
// buffers at once.
const DefaultToolConcurrency = 8

type Agent struct {
	// client is an interface so switching models mid-session is one assignment
	// and the conversation carries over untouched.
	client       llm.Client
	registry     *tools.Registry
	schemas      []llm.ToolSchema
	systemPrompt string
	// runtimePrompt reads trusted, live session facts for each model request.
	// The system prompt carries them as they were when the agent was built
	// (stateBaseline); later changes reach the model as state notes in the
	// request's view. See runtime_prompt.go.
	runtimePrompt func() string
	stateBaseline string
	// stateNotes are the reports of the session state placed in each request's
	// view, oldest first, anchored by position in messages.
	stateNotes []stateNote
	// clock is time.Now unless a test sets it; the state notes read the day
	// from it.
	clock func() time.Time
	// systemPromptParts labels systemPrompt for the overhead breakdown. Always
	// a validated description of systemPrompt (see labeledSystemPrompt), set
	// together with it.
	systemPromptParts []PromptPart
	// toolPrompts are sent only while their tool is declared (ToolPrompt).
	toolPrompts []ToolPrompt
	// maxTurns is atomic because SetMaxTurns may be called by the web
	// settings path while a Run is between turns. The run loop reads it
	// per turn, never caches it across one.
	maxTurns atomic.Int64
	// An explicit session/task limit survives changes to the ordinary default.
	// Zero inherits maxTurns, -1 is unlimited, and a positive value is finite.
	turnLimitOverride atomic.Int64
	// softTurns is the checkpoint interval, zero disables it. See softcap.go.
	softTurns int
	// continuation is opt-in and bounded independently of the model's own
	// per-response output limit. Its attempt counter belongs to one run.
	continuation ContinuationConfig

	// gate is optional. Nil means every call runs, which is what the CLI wants:
	// -p has no human to ask and must stay scriptable.
	gate ToolGate
	// toolExecution can force a whole session sequential regardless of what the
	// individual tools declare.
	toolExecution         tools.ExecutionMode
	toolConcurrency       int
	toolOutputBudget      ToolOutputBudgetConfig
	toolResultViews       map[toolResultPosition]cachedToolResultView
	retiredSkillBlocks    map[*llm.Block]string
	legacyBashHeaders     map[*llm.Block]string
	resultLeaseRefresh    time.Time
	lastToolBudgetPlan    toolResultBudgetPlan
	lastToolBudgetMessage int
	lastPromptEstimate    int64
	toolReadRecovery      toolReadRecoveryState
	// reviewBudget bounds how long one batch may spend waiting for approvals.
	// Zero means unbounded, which is right when there is no gate.
	reviewBudget time.Duration

	// stagnationThreshold is the stop-loss for identical rounds in a row
	// (stagnation.go). Zero means disabled.
	stagnationThreshold int

	// toolFailureLimit is the stop-loss for one tool failing call after call
	// (toolfailure.go). Zero means disabled.
	toolFailureLimit int

	// verifyFinish turns on the completion audit at the finish (verifyfinish.go).
	verifyFinish bool
	// inputWaiting is the host's word that a message from the user waits
	// behind this run; nil where the host has no such queue.
	inputWaiting func() bool
	// finishReview is the host's reviewer, nil when there is none (finishreview.go).
	finishReview FinishReviewer

	// budgets are run-level limits. Zero means unbounded.
	tokenBudget         int64
	costBudget          float64
	timeBudget          time.Duration
	answerReviewTimeout time.Duration
	// price is the rate costBudget is measured against, or nil when none was
	// declared. Moves with the model on a switch: see SetPrice.
	price *llm.Price

	// runStartTime tracks when the current run started, for time-budget enforcement.
	runStartTime time.Time

	// messages is the conversation so far, kept across Run calls so a REPL gets
	// multi-turn behaviour for free.
	messages []llm.Message
	usage    llm.Usage
	// delegated is the part of usage that was spent inside subagents. A subset of
	// usage, not a sibling of it: see the rollup in Run.
	delegated llm.Usage
	timing    timingAccum

	// Fixed cost tracking for overhead metrics (RFC B1).
	fixedCostTokens    int64
	overheadMu         sync.RWMutex // guards concurrent OverheadTokens readers
	systemPromptTokens int64
	toolSchemaTokens   int64
	// overheadParts itemizes fixedCostTokens (overhead.go). Written with it,
	// under overheadMu, whenever the view is installed.
	overheadParts []OverheadPart

	// Layered MCP discovery state: see mcpview.go. mcpDeferred marks that the
	// model-visible tool view hides most MCP declarations behind mcp_describe;
	// mcpSelected is the bounded recent-selection set (oldest first);
	// mcpViewKey identifies the last built view so accounting is invalidated
	// exactly when the wire definitions change; pendingSelect collects the
	// current batch's describe-detail activations, applied on the loop
	// goroutine only after the whole batch settles.
	mcpDeferred   bool
	mcpSelected   []mcpSelection
	mcpViewKey    string
	pendingSelect []pendingSelection
	selectMu      sync.Mutex
	// skillWithheld lists the Skill-bound groups the current view withholds
	// until the conversation loads their Skill; skillDeferrable is every group
	// that could be withheld here, loaded or not: see skillview.go.
	skillWithheld   []tools.DeferredSkillBinding
	skillDeferrable []tools.DeferredSkillBinding

	// lastInput is the provider's own token count for the most recent prompt. It is
	// the only authoritative measure of how full the window is: usage.Input is a
	// running total and grows quadratically with turn count, so it reads far past
	// the window on a long session.
	//
	// Written by the run goroutine beside the usage counters and read under the same
	// rule as Usage — after the run, on the goroutine that owns it.
	lastInput int64
	// measuredThrough is how many messages were in the prompt lastInput measured.
	// Together the two give promptTokens a measured baseline plus an estimated
	// increment, instead of an estimate of the whole history.
	measuredThrough int
	// sent is the latest request of the run in flight, kept where a reader
	// on another goroutine may have it (aside.go).
	sent lastSent

	// contextEdit is the clearing policy; a zero Trigger disables it.
	contextEdit ContextEditConfig

	// compactCfg is the auto-compaction policy; a zero Threshold leaves
	// compaction manual. The loop itself never acts on it — the trigger is the
	// driver's, between runs (see autocompact.go).
	compactCfg CompactConfig

	// experiments are the trial behaviours switched on for this agent
	// (experiments.go). The zero value is the default in every respect.
	experiments Experiments
	// cwd is Config.Cwd, and nested is which subdirectory instruction files
	// the conversation has been given (nested_instructions.go).
	cwd string
	// Trusted roots identify retained memory reads even while its listing is
	// paused or empty. They do not grant file access.
	memoryRoots []string
	nested      nestedInstructions
	// summaryCall says how the last compaction's summary was asked for; set by
	// summariseWithInstructions and read by the compaction that called it.
	summaryCall summaryCall

	// imageResolver comes from Config.ImageResolver; see there.
	imageResolver func(ref string) (dataURL string, ok bool)
	// imageBudget bounds the images a request carries as pixels, and
	// imagesRetired is the set it has already turned into text. Carried between
	// requests so a retired image stays retired: see resolveImages. Reset with
	// the history, which is what its keys index. Single-writer, like cleared.
	imageBudget   ImageBudgetConfig
	imagesRetired map[imageKey]bool
	// imagesSent is what the most recent request did with each image that is
	// not retired: true for pixels, false for text. It lets the estimates made
	// before the next request count images without reading them again.
	imagesSent map[imageKey]bool
	// lastImageRetirement is the batch the most recent resolveImages retired,
	// nil when it retired none; requestImages reports it and clears it.
	lastImageRetirement *ImageRetirement
	// cleared is the set of tool-result call ids already blanked in the prompt.
	// Carried between turns so a cleared result stays cleared — see editContext on
	// why anything else flaps the prompt prefix. Single-writer, like the counters.
	cleared map[string]bool
	// clearedTokens is how much the most recent pass took out of the prompt. Kept
	// so a composition snapshot can say what the difference between the history and
	// the prompt was: without it the estimate covers text the provider never
	// counted, and the ratio between them stops being a tokenizer ratio.
	clearedTokens int64

	// todoReminded is whether this run has already spent its one task-list
	// closing reminder (see todofinish.go). Reset at the top of every run, and
	// written only by the run goroutine, like the counters above.
	todoReminded bool
	// finishChecks are the checks at the finish of a run, the host's among
	// them, in order; hostFinish are the host's, for what they are told as a
	// run goes (finishchecks.go).
	finishChecks []finishCheck
	hostFinish   []FinishCheck
	// toolsStarting is Config.ToolsStarting.
	toolsStarting func(ids []string)

	// sources is the citation registry, nil when Config.Citations is off — the
	// zero value costs nothing: no stamp, no header, no validation. Next is
	// called from tool goroutines; the store owns its own lock.
	sources *SourceStore
	// citeRetried is whether this run has already spent its one citation retry
	// (see citecheck.go). Reset at the top of every run, like todoReminded.
	citeRetried bool

	// mu guards steering only: pending and running, nothing else.
	//
	// It deliberately does not guard messages. Steer is called from another
	// goroutine, but it only appends to pending; the run goroutine moves those
	// into messages at a turn boundary, so messages keeps its single writer and
	// the "do not read Messages() mid-run" rule stays true.
	mu      sync.Mutex
	pending []llm.Message
	running bool
}

type Config struct {
	Client       llm.Client
	Registry     *tools.Registry
	SystemPrompt string
	// RuntimePrompt supplies session facts that change while the conversation
	// goes on. The system prompt carries them as they are when the agent is
	// built and is never rebuilt for them; a later change is sent as a state
	// note at the tail of the request's view, and is never written into the
	// conversation history (runtime_prompt.go).
	RuntimePrompt func() string
	// SystemPromptParts optionally labels SystemPrompt for the itemized
	// overhead breakdown. Ignored unless the parts concatenate to exactly
	// SystemPrompt; see SystemPromptParts.
	SystemPromptParts []PromptPart
	// ToolPrompts are parts of the prompt that concern one tool each. They are
	// not in SystemPrompt: each is appended only while its tool is declared.
	ToolPrompts []ToolPrompt
	MaxTurns    int
	// SoftTurns turns the run up to MaxTurns into a series of checkpoints: every
	// this many turns the model is told where it stands and either finishes or
	// says what is left (see softcap.go). Zero disables it, and New applies no
	// default — the CLI owns that (DefaultSoftTurns), so embeddings constructing
	// Config directly, web among them, see no behaviour change.
	SoftTurns int
	// Continuation permits at most one completion after max_tokens, within this
	// run's existing turn, token, cost and time limits. Zero disables it.
	Continuation ContinuationConfig
	// Gate is optional; nil disables review entirely.
	Gate ToolGate
	// ToolExecution forces sequential execution for the whole session when set to
	// tools.Sequential. The default respects each tool's own declaration.
	ToolExecution tools.ExecutionMode
	// ToolConcurrency bounds how many calls in one batch run at once.
	ToolConcurrency int
	// ToolOutputBudget bounds model-visible tool text without rewriting UI or
	// transcript output. A zero config uses bounded defaults for unknown models.
	ToolOutputBudget ToolOutputBudgetConfig
	// ReviewBudget bounds the time one batch may spend waiting for approvals
	// before refusing the rest of its calls unreviewed. Zero means unbounded.
	// Only meaningful alongside a Gate; see reviewBudgetSpent.
	ReviewBudget time.Duration

	// StagnationThreshold is how many identical rounds in a row (the same calls,
	// arguments and results) earn the model a notice that it is repeating
	// itself; twice as many end the run as stagnation. A repeat whose result
	// differs does not count. Zero disables it. See stagnation.go.
	StagnationThreshold int

	// VerifyFinish turns on the completion audit: one reminder, at the moment
	// the model tries to finish, when this run changed files with write or edit
	// and no command has succeeded since. See verifyfinish.go.
	VerifyFinish bool

	// InputWaiting, when set, reports that the host is holding a message from
	// the user for after this run. The loop sees what is steered into a run and
	// not what waits behind it; a host with such a queue says so here, and the
	// completion audit is not sent while someone is waiting. Nil means no queue.
	InputWaiting func() bool

	// FinishReview, when set, is asked to review this run's changes before the
	// run ends: at most MaxFinishReviews rounds, and only when the run changed
	// files. Nil, the default, means no reviewer. See finishreview.go.
	FinishReview FinishReviewer

	// ToolsStarting, when set, is called on the run's own goroutine just before
	// a batch of tool calls is reviewed and run, with the calls' ids. A host
	// that must know after a crash whether a tool was in the middle of running
	// writes it down here: the transcript cannot tell it, because a turn that
	// asked for tools reaches it only together with their results
	// (TurnPersister), so a crash mid-batch leaves no trace of the batch there.
	ToolsStarting func(ids []string)

	// FinishChecks are checks the host adds to the finish of every run, each
	// in the place its Order gives it among the built-in ones (finishchecks.go).
	// The reminder for an unsaved Office document is one: a host whose
	// conversations edit them registers OfficeFinishCheck.
	FinishChecks []FinishCheck

	// ToolFailureLimit is how many failed calls in a row of one tool, whatever
	// their arguments, earn the model a notice to stop retrying it; twice as many
	// end the run as stagnation. A command that ran and exited non-zero does not
	// count. Zero disables it. See toolfailure.go.
	ToolFailureLimit int

	// TokenBudget is the maximum total tokens (input+output) allowed for this run.
	// Zero means unbounded. Reaching this limit is treated as failure.
	//
	// Input and Output only: CacheRead is a subset of Input and Reasoning is a subset
	// of Output, so neither is added. See checkBudgets.
	TokenBudget int64

	// CostBudget is the maximum estimated cost allowed for this run, in the same
	// unit Price is declared in. Zero means unbounded. Reaching this limit is
	// treated as failure.
	//
	// Needs Price to do anything. A caller setting this without one gets no ceiling,
	// which is why the CLI refuses that combination up front rather than leaving the
	// agent to ignore it.
	CostBudget float64

	// Price is the per-million-token rate CostBudget is measured against, or nil
	// when the model has no declared price. pogo ships no built-in prices; see
	// llm.Price for why.
	Price *llm.Price

	// TimeBudget is the maximum wall-clock time allowed for this run.
	// Zero means unbounded. Reaching this limit is treated as failure.
	TimeBudget time.Duration

	// ContextEdit clears the payload of old tool results from the prompt once it
	// grows past ContextEdit.Trigger. A zero Trigger — the zero value — disables it,
	// so every existing caller keeps sending byte-identical prompts until it opts in.
	ContextEdit ContextEditConfig

	// Compact arms auto-compaction at the driver's between-runs check; a zero
	// Threshold — the zero value — keeps compaction manual, so every existing
	// caller sees no behaviour change. The loop itself never reads it.
	Compact CompactConfig

	// Experiments switches on trial behaviours by name (experiments.go). The
	// zero value changes nothing.
	Experiments Experiments

	// ImageResolver turns an image reference into a data URL at request time.
	// Nil means image blocks ride the prompt unresolved — which is also the
	// correct signal, because convert.go then substitutes each block's
	// description text for the pixels. The resolver is asked per model call, so
	// a session that switches to a vision-capable model mid-conversation starts
	// sending pixels without any history rewrite.
	ImageResolver func(ref string) (dataURL string, ok bool)
	// ImageBudget bounds how many of those images, and how many bytes of them,
	// one request sends as pixels; older ones are sent as a note that keeps
	// their name. The zero value applies the defaults (see ImageBudgetConfig),
	// so only a caller that wants no bound has to say so.
	ImageBudget ImageBudgetConfig

	// Citations turns on source citation: every finished tool call is stamped
	// with a source label, the tool_result text entering the conversation gets a
	// [cite:...] header naming it, and a final answer citing a label the session
	// never produced, or omitting all citations after task evidence reads, gets
	// one text-only rewrite (source.go, citecheck.go). The prompt
	// contract is the caller's half of the deal — append CitationSection to the
	// system prompt when this is on. The zero value is off, so every existing
	// caller sees byte-identical prompts until it opts in.
	Citations bool
	// Optional citation/quotation review must not hold a complete answer for
	// the normal provider timeout. Zero uses DefaultAnswerReviewTimeout.
	AnswerReviewTimeout time.Duration

	// Cwd is the session's working directory, used only to shorten source titles
	// and locators to relative paths. Empty leaves paths exactly as the tool
	// reported them.
	Cwd string
	// MemoryRoots identifies trusted memory directories for prompt accounting,
	// including historical reads after its catalog was paused or emptied.
	// It grants no additional filesystem access.
	MemoryRoots []string
}

func New(c Config) *Agent {
	if c.AnswerReviewTimeout <= 0 {
		c.AnswerReviewTimeout = DefaultAnswerReviewTimeout
	}
	if c.MaxTurns <= 0 {
		c.MaxTurns = DefaultMaxTurns
	}
	if c.ToolConcurrency <= 0 {
		c.ToolConcurrency = DefaultToolConcurrency
	}
	schemas := make([]llm.ToolSchema, 0, len(c.Registry.All()))
	for _, t := range c.Registry.All() {
		schemas = append(schemas, llm.ToolSchema{
			Name:        t.Name(),
			Description: t.Description(),
			InputSchema: t.InputSchema(),
		})
	}
	agent := &Agent{
		client:                c.Client,
		registry:              c.Registry,
		schemas:               schemas,
		systemPrompt:          c.SystemPrompt,
		runtimePrompt:         c.RuntimePrompt,
		systemPromptParts:     labeledSystemPrompt(c.SystemPrompt, c.SystemPromptParts),
		toolPrompts:           append([]ToolPrompt(nil), c.ToolPrompts...),
		softTurns:             c.SoftTurns,
		continuation:          c.Continuation.normalized(),
		gate:                  c.Gate,
		toolExecution:         c.ToolExecution,
		toolConcurrency:       c.ToolConcurrency,
		toolOutputBudget:      c.ToolOutputBudget,
		lastToolBudgetPlan:    toolResultBudgetPlan{Headroom: -1},
		lastToolBudgetMessage: -1,
		reviewBudget:          c.ReviewBudget,
		stagnationThreshold:   c.StagnationThreshold,
		toolFailureLimit:      c.ToolFailureLimit,
		verifyFinish:          c.VerifyFinish,
		inputWaiting:          c.InputWaiting,
		finishReview:          c.FinishReview,
		finishChecks:          orderFinishChecks(c.FinishChecks),
		hostFinish:            append([]FinishCheck(nil), c.FinishChecks...),
		toolsStarting:         c.ToolsStarting,
		tokenBudget:           c.TokenBudget,
		costBudget:            c.CostBudget,
		price:                 c.Price,
		timeBudget:            c.TimeBudget,
		answerReviewTimeout:   c.AnswerReviewTimeout,
		contextEdit:           c.ContextEdit,
		compactCfg:            c.Compact,
		experiments:           c.Experiments,
		cwd:                   c.Cwd,
		memoryRoots:           append([]string(nil), c.MemoryRoots...),
		imageResolver:         c.ImageResolver,
		imageBudget:           c.ImageBudget,
	}
	// Before the fixed cost below, which counts it: the baseline is part of the
	// system prompt every request carries.
	agent.stateBaseline = agent.sessionState()
	agent.maxTurns.Store(int64(c.MaxTurns))
	if c.Citations {
		agent.sources = newSourceStore(c.Cwd)
	}

	// The fixed per-request cost: the system prompt and the tool declarations, both
	// resent on every turn. Divided by llm.BytesPerToken rather than a literal 4, so
	// that this number stays in the same unit as everything else derived from it —
	// session.Composition sums Fixed with byte counts that do use the constant, and a
	// divisor that differed between them would make Estimated a mixed-unit total and
	// silently wrong every percentage in the analyze report.
	agent.systemPromptTokens = int64(len(agent.modelSystemPrompt()) / llm.BytesPerToken)
	agent.toolSchemaTokens = int64(toolSchemaBytes(schemas) / llm.BytesPerToken)
	agent.fixedCostTokens = agent.systemPromptTokens + agent.toolSchemaTokens

	// Layered discovery decides what the model actually sees: below the
	// thresholds this is a no-op over the eager list built above; past them the
	// MCP section defers to mcp_describe. See mcpview.go.
	agent.rebuildMCPView()

	return agent
}

// SetMaxTurns replaces the turn cap on a live agent. It exists for the web
// settings path: the Manager calls it on cached sessions when the preferences
// file changes, so a run that starts after the save — including one in an
// already-open conversation — uses the new cap without a reload. A run that is
// already between turns picks the new value up at its next boundary unless
// its host selected an explicit session override. A finished run is unaffected.
func (a *Agent) SetMaxTurns(n int) {
	if n <= 0 {
		return
	}
	a.maxTurns.Store(int64(n))
}

// SetUnlimitedTurns explicitly removes only the hard turn cap. New and
// SetMaxTurns retain their existing defaults; cancellation and other budgets
// still apply. A negative internal sentinel cannot be selected by MaxTurns=0.
func (a *Agent) SetUnlimitedTurns() { a.SetTurnLimitOverride(-1) }

// SetTurnLimitOverride pins an explicit session limit independently of default
// preference updates. Zero clears it, -1 removes the hard cap, and positive
// values set a finite cap. Other negatives are unsupported and ignored.
func (a *Agent) SetTurnLimitOverride(n int) {
	if n < -1 {
		return
	}
	a.turnLimitOverride.Store(int64(n))
}

func (a *Agent) effectiveTurnLimit() int64 {
	if limit := a.turnLimitOverride.Load(); limit != 0 {
		return limit
	}
	return a.maxTurns.Load()
}

func (a *Agent) hasTurnCapacity(turn int) bool {
	limit := a.effectiveTurnLimit()
	return limit < 0 || int64(turn) <= limit
}

// toolSchemaBytes is what the tool declarations weigh on the wire.
//
// It replaced a hand-written estimator that padded every schema key by ten bytes and
// every nested object by forty, which on JSON Schema — a shape where each property is
// its own object — read high by a wide margin. The browser's overhead figure was that
// number, so it overstated the fixed cost and, because ContextMeter derives the
// conversation's share by subtracting overhead from the provider's measured total,
// understated everything else by the same amount.
//
// Measuring instead of estimating is possible here only because llm.ToolsWireJSON
// exists. The alternative was a second renderer of the same bytes living in this
// package — the arrangement cmd/measure-schema was already carrying, and the one
// ToolsWireJSON was added to remove.
func toolSchemaBytes(schemas []llm.ToolSchema) int {
	wire, err := llm.ToolsWireJSON(schemas)
	if err == nil {
		return len(wire)
	}
	// Not reachable through any registry this repository builds, and deliberately not
	// worth a second estimator: a schema that will not marshal here will not marshal
	// in the request either, so the first turn fails with the same error and there is
	// no session left to report a size for. The prose length keeps the answer a lower
	// bound rather than a zero, because zero would read as "these tools are free".
	n := 0
	for _, s := range schemas {
		n += len(s.Name) + len(s.Description)
	}
	return n
}

func (a *Agent) Messages() []llm.Message { return a.messages }
func (a *Agent) Model() string           { return a.client.Model() }

// Usage is the accumulated token total across every turn so far.
//
// Only safe to call while no run is in flight: the loop adds to these counters
// from the run goroutine without a lock, and mu deliberately guards steering
// alone. A concurrent caller needs to take that on properly rather than assume
// this is safe — see the note in web/runner.go about the accessor that did.
func (a *Agent) Usage() llm.Usage { return a.usage }

// Delegated is the part of Usage that subagents spent. Same concurrency caveat.
//
// Reported separately because the two numbers are fixed by different decisions: a
// large Usage with a small Delegated means the conversation itself is expensive, and
// the answer is compaction or a cheaper model; the other way round means delegation
// is, and the answer is fewer or narrower tasks. A single total cannot tell them
// apart, and "3–10× the tokens" is the usual reason to look.
func (a *Agent) Delegated() llm.Usage { return a.delegated }

// Timing is the latency summary across every model call so far. Same concurrency
// caveat as Usage.
func (a *Agent) Timing() Timing { return a.timing.summary() }

// promptTokens is how large the prompt about to be sent is: the provider's own
// count for the last one, plus an estimate of everything appended since.
//
// Neither half alone is usable, and the reason is the failure this whole mechanism
// exists to prevent. The measured count is authoritative but always one turn stale,
// and the turn it is stale by is exactly the dangerous one — a batch of tool results
// can add a hundred thousand tokens between two measurements, so a trigger reading
// only the last measurement would sail past the window on the very turn that filled
// it. Estimating the whole history instead would drop the one number that is not a
// guess: the measured total already accounts for the system prompt, the tool
// schemas and the wire envelope, none of which llm.EstimateTokens models.
//
// So: measured baseline, estimated increment. The same split Codex's
// body_after_prefix scope makes, and for the same reason.
//
// The direction of the estimate's error was wrong here for a while, and it matters
// because the trigger is chosen from it. It reads *high*, not low: measured against
// the providers' own counts across 25 real sessions the ratio is 0.98 for ASCII and
// 0.83 for Chinese-heavy text, because both tokenizers were trained on Chinese and a
// two-character word costing six bytes is often one token. So four bytes per token is
// the conservative side on these providers, not the dangerous one — but it is still
// part estimate, which is why the reduction thresholds keep headroom below the
// limit. See ParseContextEdit and ParseCompactSpec.
func (a *Agent) promptTokens() int64 {
	if a.contextEdit.Trigger <= 0 && a.compactCfg.Threshold <= 0 && a.toolOutputBudget.Disabled {
		return 0
	}
	// lastInput measured the actual model view, never the UI transcript. Compare
	// like with like when adding new observations or tightening cached views.
	view := a.cachedToolPrompt(a.messages)
	view, _ = editContext(view, a.activeContextEditConfig(), a.cleared, 0)
	// Images are counted the way the next request is expected to send them, so
	// this figure and lastPromptEstimate — taken from the request itself — are
	// in the same terms.
	view = a.imageEstimateView(view)
	// And the state notes the request carries, for the same reason.
	view = a.withStateNotes(view)
	estimate := toolBudgetAdd(max(int64(0), llm.EstimateTokensFor(a.client, view)), max(int64(0), a.fixedCostTokens))
	if a.lastInput > 0 && a.measuredThrough > 0 && a.measuredThrough <= len(a.messages) {
		if estimate >= a.lastPromptEstimate {
			return toolBudgetAdd(a.lastInput, estimate-a.lastPromptEstimate)
		}
		return max(int64(0), a.lastInput-(a.lastPromptEstimate-estimate))
	}
	return estimate
}

// LastInput is the provider's token count for the most recent prompt, or 0 before
// any call has returned. Same concurrency caveat as Usage.
//
// Distinct from Usage().Input on purpose, and the difference is the whole point:
// this one is how full the window is, that one is what the session has cost. Both
// front ends already tracked their own copy of this for their gauges; having it on
// the agent is what lets the measurement written to the transcript come from the
// same place the gauges read.
func (a *Agent) LastInput() int64 { return a.lastInput }

// forceClear runs a clearing pass that the provider has already justified,
// returning the smaller prompt and whether it is actually smaller than the one that
// was rejected.
//
// Three parts of the normal policy are overridden, and each for the same reason —
// they exist to avoid paying for clearing that might not be needed, and the
// rejection settles that question:
//
//   - The trigger, because it is compared against a figure that is part measured
//     and part estimated. The provider's count is neither.
//   - ClearAtLeast, which exists so a small saving does not buy a cache miss. A
//     cache miss is not the alternative here; a dead session is.
//   - Keep, reduced to the single most recent result. One rather than zero because
//     clearing the result the model is about to reason about would make the retry
//     answer a question whose evidence had just been removed. Zero is not even
//     expressible: editContext reads a non-positive Keep as its default, so the
//     guard is there rather than here — which is why the property is tested through
//     a forced pass rather than by inspecting this value.
//
// ExcludeTools is *not* overridden. It is the caller saying "never clear this", and
// a mechanism that discards an explicit instruction the moment it becomes
// inconvenient is worse than one that reports it could not help. If the exclusion
// is what makes the prompt too large, the rejection is returned and says so.
//
// ok is false when the pass freed nothing new, which is also what bounds this: the
// frozen set only grows, so a second overflow in the same run cannot loop — the
// second pass finds nothing to add and the error is returned.
func (a *Agent) forceClear() ([]llm.Message, bool) {
	before := len(a.cleared)
	cfg := ContextEditConfig{
		Trigger:      1,
		Keep:         1,
		ClearAtLeast: 1,
		ExcludeTools: a.contextEdit.ExcludeTools,
		images:       a.clearedImageCost(),
	}
	prompt, edit := editContext(a.cachedToolPrompt(a.messages), cfg, a.cleared, math.MaxInt64)
	if edit.cleared == nil || len(edit.cleared) <= before {
		return nil, false
	}
	a.cleared = edit.cleared
	a.clearedTokens = a.toolBudgetStats().FreedTokens + edit.ClearedTokens + edit.ClearedArgTokens
	return prompt, true
}

// ClearedFromPrompt is how many estimated tokens context editing removed from the
// prompt LastInput describes. Zero when clearing is off or did nothing. Same
// concurrency caveat as Usage.
//
// It exists so a composition snapshot can compare like with like: Compose measures
// the whole history, LastInput measured a prompt that clearing had shrunk, and the
// ratio of those two is only a tokenizer ratio once this is subtracted.
func (a *Agent) ClearedFromPrompt() int64 { return a.clearedTokens }

// OverheadTokens is the fixed per-request cost: system prompt plus tool schemas,
// estimated at four characters per token. Unlike Usage it is safe to read from
// any goroutine. The tool view can change between model requests, so readers
// synchronize with those updates without touching the run's other counters.
func (a *Agent) OverheadTokens() int64 {
	a.overheadMu.RLock()
	defer a.overheadMu.RUnlock()
	return a.fixedCostTokens
}

// SetMessages restores a previous conversation, e.g. from a session file.
//
// The measured baseline is reset with it: lastInput described a prompt this history
// is not a continuation of, so promptTokens has to estimate from scratch until the
// next call reports a real number. Leaving it would let a resumed session read as
// whatever the previous one last measured.
func (a *Agent) SetMessages(m []llm.Message) {
	a.messages = m
	a.retiredSkillBlocks = retiredBackgroundSkillBlocks(m)
	a.legacyBashHeaders = legacyBashCiteHeaders(m)
	a.resetNestedInstructions()
	// The state notes were anchored by position in the history just replaced.
	a.resetStateNotes()
	// The tool view is a function of the history (loaded Skills, selected MCP
	// tools), so it follows the history it now describes — and the fixed-cost
	// figure an interface reads before the next run is the one that run sends.
	a.resetMCPSelection()
	a.resetToolReadRecovery()
	a.lastInput, a.measuredThrough = 0, 0
	a.lastPromptEstimate = 0
	a.toolResultViews = nil
	a.imagesRetired, a.imagesSent = nil, nil
	a.resultLeaseRefresh = time.Time{}
	a.lastToolBudgetMessage = -1
	a.lastToolBudgetPlan = toolResultBudgetPlan{Headroom: -1}
	// A restored history may already carry stamps; the label sequence continues
	// past them rather than rehanding one. See SourceStore.observe.
	if a.sources != nil {
		a.sources.observe(m)
	}
}

// SetUsage restores the cost totals of a resumed session, so reopening a
// transcript does not zero the counters. Same single-writer caveat as Usage:
// call it before any run starts.
func (a *Agent) SetUsage(u, delegated llm.Usage) { a.usage, a.delegated = u, delegated }

// SetClient switches models between turns. The history stays as-is: every
// provider here speaks the same wire format, and thinking blocks are not
// replayed, so there is nothing model-specific left in the transcript to
// translate.
func (a *Agent) SetClient(c llm.Client) {
	a.client = c
	a.resetToolReadRecovery()
	a.lastInput, a.measuredThrough, a.lastPromptEstimate = 0, 0, 0
	// Whether the new model sees images is learned from its first request.
	// What is already retired stays retired: those are positions in the
	// history, which did not change.
	a.imagesSent = nil
}

// SetPrice re-points the rate a cost budget is measured against, which a model
// switch has to do for the same reason SetContextEdit exists: the figure belongs to
// the model, not to the run, and carrying the old one over would measure the new
// model's tokens at the old model's rate.
//
// nil is a legitimate argument — it means the new model has no declared price — and
// it disables the comparison rather than treating the model as free. A caller that
// has a cost budget and does not want it silently dropped has to refuse the switch
// itself; the agent cannot, because by the time it is told, the client has changed.
// The CLI does refuse: see the /model command.
//
// Same rule as SetClient: between runs only, on the goroutine that owns the agent.
func (a *Agent) SetPrice(p *llm.Price) { a.price = p }

// CostBudget is the run's spend ceiling, and Price is the rate it is measured
// against. Both are read by the CLI to decide whether a model switch would silently
// remove a ceiling the user asked for.
func (a *Agent) CostBudget() float64 { return a.costBudget }

// Price is the rate currently in effect, or nil when the model has no declared one.
func (a *Agent) Price() *llm.Price { return a.price }

// SetContextEdit re-points the clearing policy, which a model switch has to do:
// "auto" follows the working window, and that is per model — never larger
// than the model's own window, and configurable in its catalogue entry. Left alone,
// moving to a model with a smaller window would keep a trigger the new window cannot
// reach.
//
// Same rule as SetClient: between runs only, on the goroutine that owns the agent.
// The already-cleared set is deliberately kept — those results are gone from the
// prompt whatever the new threshold is, and restoring them would flap the prefix.
func (a *Agent) SetContextEdit(cfg ContextEditConfig) { a.contextEdit = cfg }

// ContextEditTrigger is the prompt size at which clearing begins, or 0 when it is
// off. Safe to read from any goroutine: it is only assigned between runs, by the
// goroutine that owns the agent.
//
// It exists for the interfaces rather than for the loop. A gauge drawn against fixed
// percentages of the window is wrong wherever the trigger sits, because clearing
// holds occupancy just below it — so the thing a warning colour has to be measured
// against is this, not a constant.
func (a *Agent) ContextEditTrigger() int64 { return a.contextEdit.Trigger }

// estimateToolSchemaSize and estimateParameterSize are deleted rather than kept
// behind a flag. They estimated the wire size of tool schemas by padding — fifty
// bytes per tool, forty per nested object, ten per key — and the padding was the
// whole problem: on JSON Schema every property is a nested object, so the sum ran
// well over the bytes actually sent, and that inflated number was what the browser
// showed as "system overhead".
//
// Nothing referenced them but the line above, and no test pinned their output, so
// there was no behaviour to preserve. toolSchemaBytes marshals instead.

// Steer queues a message for delivery inside the run that is currently in
// flight. It reports whether there was one to queue.
//
// The message arrives after the current turn's tool calls have finished and
// before the next model call — the earliest point at which adding to the
// conversation is legal, since a tool_use must be answered by its tool_result and
// nothing else. This is what makes "no, do it the other way" possible without
// cancelling and losing the turn.
//
// A false return means the caller should start a new run instead. Checking
// Active() first would be a race; the answer has to come from the same lock that
// accepts the message.
func (a *Agent) Steer(text string) bool {
	return a.SteerMessage(llm.UserText(text))
}

// SteerMessage retains a driver's local receipt identity on the ordinary
// steering path. A nonempty InboxID requires a persistence acknowledgement.
func (a *Agent) SteerMessage(message llm.Message) bool {
	if !hasUserInput(message) {
		return false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.running {
		return false
	}
	a.pending = append(a.pending, message)
	return true
}

func hasUserInput(message llm.Message) bool {
	if message.Role != llm.RoleUser {
		return false
	}
	if strings.TrimSpace(message.Text()) != "" {
		return true
	}
	for _, block := range message.Content {
		if (block.Type == llm.BlockFile && block.FilePath != "") || (block.Type == llm.BlockImage && block.ImageRef != "") {
			return true
		}
	}
	return false
}

// takePending hands the queued messages to the run goroutine.
func (a *Agent) takePending() []llm.Message {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := a.pending
	a.pending = nil
	return out
}

// someoneWaiting reports a message from the user that the host is holding for
// after this run (Config.InputWaiting). What is steered into the run is not
// this: that is hasPending, and the loop takes it before any reminder.
func (a *Agent) someoneWaiting() bool {
	return a.inputWaiting != nil && a.inputWaiting()
}

func (a *Agent) hasPending() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.pending) > 0
}

// finishIfNoPending closes the normal completion boundary under the same lock
// that accepts steering. A late sender either joins this run or sees it closed.
func (a *Agent) finishIfNoPending() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.pending) != 0 {
		return false
	}
	a.running = false
	return true
}

// stopRunning closes the run to further steering and returns anything that was
// accepted but never delivered.
//
// There is always a window for that: a message can be accepted microseconds
// before the loop hits its turn limit or a transport error. Returning it rather
// than dropping it silently is the difference between the user being told and the
// user watching their message vanish.
func (a *Agent) stopRunning() []llm.Message {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.running = false
	out := a.pending
	a.pending = nil
	return out
}

// Run appends the prompt and drives the loop until the model stops calling
// tools. The returned channel is closed after EventAgentEnd; the caller must
// drain it, which is what keeps the loop and its consumer in lockstep without
// any buffering policy.
func (a *Agent) Run(ctx context.Context, prompt string) <-chan Event {
	return a.RunMessage(ctx, llm.UserText(prompt))
}

// RunMessage drives the loop with an already-built first message — the entry
// point for turns whose content is more than text, which today means user
// messages carrying image blocks. Everything else about the run is identical.
func (a *Agent) RunMessage(ctx context.Context, first llm.Message) <-chan Event {
	return a.RunMessageWithSteering(ctx, first, nil)
}

// RunMessageWithSteering accepts messages queued while the driver prepared the
// run (for example, while refreshing MCP catalogs). Reserve steering before
// launching the goroutine so returning from this method never leaves a gap in
// which the run exists but cannot receive input.
func (a *Agent) RunMessageWithSteering(ctx context.Context, first llm.Message, steering []string) <-chan Event {
	pending := make([]llm.Message, 0, len(steering))
	for _, text := range steering {
		if strings.TrimSpace(text) != "" {
			pending = append(pending, llm.UserText(text))
		}
	}
	return a.RunMessageWithPending(ctx, first, pending)
}

// RunMessageWithPending is the same run entrypoint with durable receipt fields
// preserved for input accepted while the driver prepared a run.
func (a *Agent) RunMessageWithPending(ctx context.Context, first llm.Message, pending []llm.Message) <-chan Event {
	return a.RunMessageWithModelRecovery(ctx, first, pending, nil)
}

// ModelRecovery runs synchronously on the loop goroutine after the client
// exhausts its HTTP 429 retries. It may wait, or replace the active model
// and call setTools to update its declarations before the next request.
// setTools is only valid during this call. Returning false leaves the
// original error in place; an error from recovery explains why it stopped.
type ModelRecovery func(ctx context.Context, turn int, setTools func(model string, seesImages bool)) (retry bool, err error)

// The loop owns the agent during recovery. A setter retained by a host cannot
// change declarations after control has returned to the loop.
func (a *Agent) recoverModelRequest(ctx context.Context, turn int, recovery ModelRecovery) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	open := true
	defer func() {
		a.mu.Lock()
		open = false
		a.mu.Unlock()
	}()
	return recovery(ctx, turn, func(model string, seesImages bool) {
		a.mu.Lock()
		defer a.mu.Unlock()
		if open {
			a.setDelegationParentModel(model)
			a.setBrowserModelVision(seesImages)
		}
	})
}

// RunMessageWithModelRecovery retains one turn and its tool history across
// recovery. A nil recovery uses the usual provider error handling.
func (a *Agent) RunMessageWithModelRecovery(ctx context.Context, first llm.Message, pending []llm.Message, recovery ModelRecovery) <-chan Event {
	a.mu.Lock()
	a.running = true
	for _, m := range pending {
		if hasUserInput(m) {
			a.pending = append(a.pending, m)
		}
	}
	a.mu.Unlock()
	out := make(chan Event)
	go func() {
		defer close(out)
		a.runMessage(ctx, first, out, recovery)
	}()
	return out
}

func (a *Agent) runMessage(ctx context.Context, first llm.Message, out chan<- Event, recovery ModelRecovery) {
	// The run's guard: a panic on this goroutine ends this run and nothing
	// else (panicguard.go). Set up before anything can panic, which is why
	// the way out it uses is declared here and assigned further down.
	var (
		finish func(Event)
		// ending is set when finish begins and ended when its event is on the
		// stream: after that there is nothing left for a guard to do.
		ending, ended bool
		// streamed is how many of the conversation's messages had been put on
		// the stream when the latest reply was.
		streamed int
		// firstIn is set once the message that starts the run is in the
		// conversation.
		firstIn bool
	)
	defer func() {
		r := recover()
		if r == nil {
			return
		}
		reportPanic("the agent loop", r)
		if !firstIn {
			// A driver saves the opening message before it starts the run and
			// counts on finding it in the conversation afterwards. A panic
			// ahead of that line must not leave the two one message apart.
			a.messages = append(a.messages, first)
		}
		if !ended {
			a.endAfterPanic(ctx, out, ending, streamed, finish)
		}
	}()
	modelCtx := ctx
	if recovery != nil {
		// Only a wait on this step's own model blocks the whole step. A
		// tool's auxiliary request can overlap other tools that are working.
		ctx = llm.WithRateLimitWaitObserver(ctx, nil)
	}
	a.resetToolReadRecovery()
	// The session state is brought up to date here and nowhere else in the
	// run: at the boundary, in front of the message that starts it
	// (runtime_prompt.go).
	a.refreshRuntimePrompt()
	var inputContext requestInputContext
	inputContext.accept(ctx, &first, len(a.messages))
	a.messages = append(a.messages, first)
	firstIn = true

	// Every run starts from the view its history implies: tools the
	// conversation selected earlier stay declared (the same list the previous
	// request carried, so a prefix cache survives the run boundary), and
	// nothing outside the history's verified describe results can ride in.
	// In-flight selections from an interrupted batch are dropped. The
	// registry itself is untouched.
	a.resetMCPSelection()

	// Initialize tracking for this run
	a.runStartTime = time.Now()
	a.todoReminded = false
	a.beginFinishChecks()
	a.citeRetried = false
	// run is what this run keeps for the checks at its finish, and for the
	// rewrites and checkpoints they lead to (finishchecks.go).
	run := &finishRun{evidence: newEvidenceLedger(a), citationAsked: []string{first.Text()}}
	var repeating repeatedRounds
	var failing toolFailures
	protocolRetried := false
	// emptyReminded is the one notice a run gets for an empty reply; the next
	// empty reply ends it (emptyreply.go).
	emptyReminded := false
	// Replies in a row the provider cut off before they were usable; any other
	// reply resets it. See cutoff.go.
	cutoffsInARow := 0
	// interruption is the transport failure behind the most recent reply whose
	// stream broke mid-way, for the error of a run that ends on one.
	var interruption error
	// bgWait is the run's watch on the commands it started in the background,
	// which shapes the guard on each request (backgroundturn.go).
	var bgWait backgroundWait
	continuation := outputContinuation{limit: a.continuation.MaxAttempts}

	// finish is the single exit: it closes the run to steering and reports
	// anything accepted but not delivered, so no terminal path can drop a message
	// without saying so.
	finish = func(e Event) {
		ending = true
		// The run's requests are over, and with them the copy kept for a
		// question beside it.
		a.forgetSent()
		coverage := run.evidence.Snapshot()
		e.EvidenceCoverage = &coverage
		e.QuoteCheck, e.QuoteRepair = run.lastQuoteCheck, run.lastQuoteRepair
		for _, m := range a.stopRunning() {
			// Durable messages remain visible in the driver's inbox, rather than
			// returning a second copy to its legacy text-only composer.
			if m.InboxID == "" {
				e.Undelivered = append(e.Undelivered, m.Text())
			}
		}
		// Stamped here rather than at each call site so that no exit path — turn
		// limit, budget, stagnation, transport error — can forget it.
		e.Timing = a.timing.summary()
		a.emitFinal(out, e)
		ended = true
	}

	a.emit(ctx, out, Event{Kind: EventAgentStart})

	var stop llm.StopReason
	for turn := 1; ; turn++ {
		// Cancellation before the next model boundary must leave newly accepted
		// steering undelivered, rather than committing it into an already stopped
		// run only to issue a provider request with a cancelled context.
		if ctx.Err() != nil {
			finish(Event{Kind: EventAgentEnd, EndReason: EndAborted, StopReason: llm.StopAborted, Usage: a.usage})
			return
		}
		// Check budgets
		if reason, detail := a.checkBudgets(); reason != "" {
			if run.citationFallback != nil || run.quoteFallback != nil || run.coveragePending {
				// The task already produced a complete answer. An optional citation
				// rewrite must not turn that answer into a budget failure.
				finish(Event{Kind: EventAgentEnd, EndReason: endReasonForStop(stop), StopReason: stop, Usage: a.usage})
				return
			}
			finish(Event{
				Kind: EventAgentEnd, EndReason: reason, Usage: a.usage,
				Err: fmt.Errorf("budget exceeded: %s", detail),
			})
			return
		}

		if limit := int(a.effectiveTurnLimit()); limit >= 0 && turn > limit {
			if run.coveragePending {
				finish(Event{Kind: EventAgentEnd, EndReason: endReasonForStop(stop), StopReason: stop, Usage: a.usage})
				return
			}
			finish(Event{
				Kind: EventAgentEnd, EndReason: EndTurnLimit, Usage: a.usage,
				Err: fmt.Errorf("stopped after %d turns without a final answer", limit),
			})
			return
		}

		// The soft cap is a checkpoint, not an exit: one message, and the loop
		// continues. It lands before steering so that when both arrive at the
		// same boundary, the human's words are the fresher ones.
		if notice, ok := a.softCheckpoint(turn); ok {
			a.notify(ctx, out, notice)
		}

		announced := false
	computerBoundary:
		requestParent := modelCtx
		var edits []llm.Message
		var finishComputer func(bool) bool
		if live, ok := tools.ActiveComputer(ctx).(tools.LiveComputer); ok {
			requestParent, edits, finishComputer = live.StartComputerTurn(modelCtx)
		}
		// Steering lands here: after the previous turn's tool results, before the
		// next model call. Any earlier and it would come between a tool_use and its
		// tool_result, which the API rejects.
		for _, m := range append(a.takePending(), edits...) {
			// Fresh human steering starts a new evidence scope. Old reads stay
			// citable but cannot force citations into an unrelated follow-up.
			run.citationReads = nil
			run.citationMaterial = citationMaterial{}
			run.citationAsked = append(run.citationAsked, m.Text())
			run.citationFallback = nil
			run.quoteFallback = nil
			run.coveragePending = false
			run.coverageAnswer = nil
			run.standing = nil
			run.todoStood = todoStanding{}
			run.lastQuoteCheck, run.lastQuoteRepair = nil, nil
			run.evidence = newEvidenceLedger(a)
			inputContext.accept(ctx, &m, len(a.messages))
			a.messages = append(a.messages, m)
			bgWait.heard(m)
			e := Event{Kind: EventSteer, Text: m.Text(), Message: m}
			if m.InboxID != "" {
				e.SteerAck = make(chan error, 1)
			}
			a.emit(ctx, out, e)
			if e.SteerAck != nil {
				if err := <-e.SteerAck; err != nil {
					finish(Event{Kind: EventAgentEnd, EndReason: EndAborted, StopReason: llm.StopAborted, Usage: a.usage, Err: err})
					return
				}
			}
		}

	prepareRequest:
		a.refreshRunMCP(ctx)
		// A Skill read or invoked since the last request declares its bound tools
		// on this one (skillview.go). Before context editing and the turn-start
		// event, so both see the fixed cost this request actually carries.
		a.refreshSkillToolView()

		// Context editing runs here: after steering has landed, immediately before the
		// request is built, on the history exactly as it will be sent. a.messages is
		// not touched — prompt is a view for this one call, so the transcript, the
		// session file and every audit keep the original output.
		a.ensureToolHistoryBudgets(ctx)
		budgetStats := a.toolBudgetStats()
		prompt, edit := editContext(a.cachedToolPrompt(a.messages), a.activeContextEditConfig(), a.cleared, a.promptTokens())
		if edit.cleared != nil {
			a.cleared = edit.cleared
		}
		// Overwritten rather than accumulated: it describes the gap between the
		// history and the one prompt about to be sent, which is exactly the prompt
		// LastInput will report on.
		a.clearedTokens = budgetStats.FreedTokens + edit.ClearedTokens + edit.ClearedArgTokens

		if !announced {
			turnStart := Event{Kind: EventTurnStart, Turn: turn}
			if budgetStats.Batches > 0 && !a.toolOutputBudget.Disabled {
				turnStart.ToolOutputBudget = &budgetStats
			}
			if edit.Cleared() {
				turnStart.ContextEdit = &edit
			}
			a.emit(ctx, out, turnStart)
			announced = true
		}

		// Recorded before the call so promptTokens knows which messages the count it
		// is about to receive covers.
		a.measuredThrough = len(a.messages)

		// Images resolve against the live model decision: the same history sends
		// pixels to a model that sees them and description text to one that does
		// not. A view is built rather than mutating a.messages so the transcript
		// keeps the reference form.
		prompt = speakerView(inputContext.apply(prompt))
		prompt = a.requestImages(ctx, out, prompt)
		// Last, so that every stage before it sees the view message for message
		// with the history: the state notes are the one thing in a request that
		// is not in the conversation (runtime_prompt.go).
		prompt = a.withStateNotes(prompt)
		sentHistoryEstimate := llm.EstimateTokensFor(a.client, prompt)

		repairingCitation := run.citationFallback != nil
		repairingQuote := run.quoteFallback != nil
		repairingFinal := repairingCitation || repairingQuote
		var quoteRepair *EvidenceQuoteRepairStatus
		var citationRepair *CitationRepairStatus
		computer := tools.ActiveComputer(ctx)
		liveDesktop := false
		var controlFailure error
		if driver, ok := computer.(tools.ComputerController); ok {
			state := driver.ComputerState()
			liveDesktop = state.Realtime
			controlFailure = computerControlFailure(state)
		}
		schemas := computerSchemas(a.schemas, computer != nil)
		if repairingFinal {
			schemas = nil
		}
		sentFixedCost := a.fixedCostTokens
		if repairingFinal {
			sentFixedCost -= a.toolSchemaTokens
		}
		sentPromptEstimate := sentHistoryEstimate + sentFixedCost
		callCtx := requestParent
		cancelReview := func() {}
		var reviewStatus *AnswerReviewStatus
		var reviewStarted time.Time
		var reviewThinking strings.Builder
		if repairingFinal {
			reviewStarted = time.Now()
			kind := "citation"
			if repairingQuote {
				kind = "quote"
			}
			reviewStatus = &AnswerReviewStatus{Kind: kind, State: "running", Turn: turn, StartedAt: reviewStarted.UnixMilli()}
			a.emit(ctx, out, Event{Kind: EventAnswerReview, AnswerReview: reviewStatus.Clone()})
			callCtx, cancelReview = context.WithTimeout(requestParent, a.answerReviewTimeout)
		}
		// The optional checkpoint has now reached a real request. If it asks
		// for further tools, their subsequent work obeys the normal budgets.
		run.coveragePending = false
		system := a.modelSystemPrompt()
		// A question asked beside the run is answered from this same request
		// (aside.go).
		a.noteSent(system, prompt, schemas)
		// Watched as it streams (backgroundturn.go, llm/guard.go).
		guard := bgWait.guard(repairingFinal)
		callCtx = llm.WithStreamGuard(callCtx, guard)
		resp, err := a.streamTurn(callCtx, system, prompt, schemas, func(d llm.Delta) {
			// Only proposed prose/tool calls stay buffered until review. Actual
			// reasoning is visible while it arrives and retained on any fallback.
			if repairingFinal {
				if d.Kind == llm.DeltaThinking {
					reviewThinking.WriteString(d.Text)
					a.emit(ctx, out, Event{Kind: EventThinkingDelta, Text: d.Text})
				}
				return
			}
			if run.coverageAnswer != nil && d.Kind == llm.DeltaText {
				return
			}
			switch d.Kind {
			case llm.DeltaText:
				a.emit(ctx, out, Event{Kind: EventTextDelta, Text: d.Text})
			case llm.DeltaThinking:
				a.emit(ctx, out, Event{Kind: EventThinkingDelta, Text: d.Text})
			case llm.DeltaToolCallStart:
				// Name-bearing and fragment-less: it lets a consumer open a
				// preview card as early as possible, before any arguments arrive.
				a.emit(ctx, out, Event{Kind: EventToolArgs, ToolCallID: d.ToolID, ToolName: d.ToolName})
			case llm.DeltaToolCallArgs:
				a.emit(ctx, out, Event{Kind: EventToolArgs, ToolCallID: d.ToolID, Text: d.Text})
			}
		})
		reviewTimedOut := repairingFinal && ctx.Err() == nil && errors.Is(callCtx.Err(), context.DeadlineExceeded)
		cancelReview()
		reviewAttempt := resp.Message
		if err != nil {
			// One failure is recoverable without the model's help: the prompt did
			// not fit. Clearing normally waits for a threshold, and a threshold is a
			// guess — it is compared against a number that is part measured and part
			// estimated, so it can be crossed without anyone noticing. The provider's
			// rejection is not a guess, so it gets to force a pass.
			//
			// This is the difference between a failed turn and a dead session. The
			// history only grows, so without this the next prompt in the same session
			// is larger again: the first overflow made every later message in that
			// session fail too, and 400 is not in llm/retry.go's retryable set, so
			// nothing else was going to intervene. Recovering here is what makes the
			// failure a hiccup rather than "start a new session".
			//
			// No event announces this. A second EventTurnStart for the same turn
			// would be wrong — web/hub.go mints the turn's message id there, on the
			// stated contract that one turn produces one assistant message — and the
			// right home is a new event kind, which is a change to the wire contract
			// rather than to this file. It is not silent in the end: editContext
			// reports the whole frozen set on every pass, not just what it added, so
			// the next turn's turn_start carries the larger figure in both front ends.
			if !repairingFinal && llm.IsContextOverflow(err) {
				if retryPrompt, ok := a.forceClear(); ok {
					sentFixedCost = a.fixedCostTokens
					prompt = a.withStateNotes(a.requestImages(ctx, out, speakerView(inputContext.apply(retryPrompt))))
					sentPromptEstimate = llm.EstimateTokensFor(a.client, prompt) + sentFixedCost
					a.measuredThrough = len(a.messages)
					// nil observer: the first attempt streamed nothing (an overflow is
					// rejected before generation), but a consumer that had already been
					// handed fragments must not receive a second copy of them.
					resp, err = a.streamTurn(llm.WithStreamGuard(requestParent, guard), a.modelSystemPrompt(), prompt, schemas, nil)
				}
			}
		}
		// Even a provider ignoring cancellation cannot commit stale text or
		// actions. Reuse the open turn, retaining exactly one turn-start event.
		if finishComputer != nil && !finishComputer(err == nil && len(resp.Message.ToolCalls()) == 0 && resp.StopReason == llm.StopEndTurn) {
			if ctx.Err() != nil {
				finish(Event{Kind: EventAgentEnd, EndReason: EndAborted, StopReason: llm.StopAborted, Usage: a.usage})
				return
			}
			goto computerBoundary
		}
		// Record the bounded prompt that this successful request actually used,
		// including the retry prompt after context overflow. Host-only full pages
		// and failed requests never count as delivered evidence.
		if err == nil && resp.StopReason != llm.StopAborted {
			run.evidence.ObservePrompt(prompt)
		}
		if err == nil && run.coverageAnswer != nil && len(resp.Message.ToolCalls()) == 0 &&
			(resp.StopReason == llm.StopEndTurn || resp.StopReason == llm.StopMaxTokens) {
			if resp.StopReason == llm.StopMaxTokens {
				resp.Message = *run.coverageAnswer
				run.evidence.RejectCheckpointAnswer("checkpoint_output_incomplete")
			} else if !evidenceCheckpointFormatMatches(run.coverageAnswer.Text(), resp.Message.Text()) {
				resp.Message = *run.coverageAnswer
				run.evidence.RejectCheckpointAnswer("checkpoint_structured_format_changed")
			}
			run.coverageAnswer = nil
		}
		if repairingQuote {
			quoteRepair = &EvidenceQuoteRepairStatus{Attempted: true}
			failure := ""
			if ctx.Err() != nil {
				failure = "cancelled"
			} else if reviewTimedOut || err != nil || resp.ProtocolIssue != nil || resp.StopReason != llm.StopEndTurn ||
				len(resp.Message.ToolCalls()) != 0 || strings.TrimSpace(resp.Message.Text()) == "" {
				failure = "rewrite_failed"
			} else {
				failure = EvidenceQuoteRewriteFailure(run.quoteFallback.Text(), resp.Message.Text(), run.evidence)
			}
			if failure != "" {
				quoteRepair.Reason = failure
				resp.Message = *run.quoteFallback
				resp.StopReason = llm.StopEndTurn
				if ctx.Err() != nil {
					resp.StopReason = llm.StopAborted
				}
				resp.ProtocolIssue, err = nil, nil
			} else {
				quoteRepair.Accepted = true
			}
			run.lastQuoteRepair = quoteRepair
			run.quoteFallback = nil
		}
		if repairingCitation {
			citationRepair = &CitationRepairStatus{Attempted: true}
			structuredFailure := structuredCitationRewriteFailure(run.citationFallback.Text(), resp.Message.Text(), a.sources)
			// Tool declarations being absent is not an execution boundary by
			// itself. Reject every tool request before persistence and dispatch,
			// including a provider that ignores the text-only correction request.
			if ctx.Err() != nil {
				citationRepair.Reason = "cancelled"
				resp.Message = *run.citationFallback
				resp.StopReason = llm.StopAborted
				resp.ProtocolIssue = nil
				err = nil
			} else if reviewTimedOut || err != nil || resp.ProtocolIssue != nil ||
				resp.StopReason != llm.StopEndTurn || len(resp.Message.ToolCalls()) != 0 ||
				strings.TrimSpace(resp.Message.Text()) == "" ||
				citationRewriteAcknowledgement(resp.Message.Text()) ||
				structuredFailure == "" && (len(ValidateCitations(resp.Message.Text(), a.sources)) > 0 || len(FindPageMarkers(resp.Message.Text())) > 0) {
				citationRepair.Reason = "rewrite_failed"
				resp.Message = *run.citationFallback
				resp.StopReason = llm.StopEndTurn
				resp.ProtocolIssue = nil
				err = nil
			} else if structuredFailure != "" {
				citationRepair.Reason = structuredFailure
				resp.Message = *run.citationFallback
				resp.StopReason = llm.StopEndTurn
				resp.ProtocolIssue = nil
				err = nil
			} else {
				citationRepair.Accepted = true
			}
			run.citationFallback = nil
		}
		if reviewStatus != nil {
			status := reviewStatus.Clone()
			elapsed := time.Since(reviewStarted)
			status.FinishedAt, status.DurationMS = time.Now().UnixMilli(), elapsed.Milliseconds()
			accepted := citationRepair != nil && citationRepair.Accepted || quoteRepair != nil && quoteRepair.Accepted
			status.State = "completed"
			if !accepted {
				status.State = "fallback"
				if citationRepair != nil {
					status.Reason = citationRepair.Reason
				} else if quoteRepair != nil {
					status.Reason = quoteRepair.Reason
				}
			}
			if reviewTimedOut {
				status.Reason = "timeout"
				if citationRepair != nil {
					citationRepair.Reason = "timeout"
				}
				if quoteRepair != nil {
					quoteRepair.Reason = "timeout"
				}
			} else if ctx.Err() != nil {
				status.State, status.Reason = "cancelled", "cancelled"
			}
			resp.Message = preserveAnswerReviewThinking(resp.Message, reviewAttempt, reviewThinking.String(), !accepted, elapsed)
			resp.Message.AnswerReview = status.Clone()
			a.emit(ctx, out, Event{Kind: EventAnswerReview, AnswerReview: status})
		}
		if err != nil {
			// A stream that broke after the reply had started is the exception to
			// what follows: nothing of that reply was committed, so it becomes a
			// cut-off and the model is asked again (cutoff.go). The rewrites above
			// have already replaced their own failures with the answer they held.
			resp, interruption, err = interruptedReply(resp, err)
		}
		if err != nil && computer == nil && recovery != nil && llm.IsExhaustedRateLimit(err) {
			// Rebuild only this rejected model request. Previous tool results,
			// the turn's timeline entry, and pending steering keep their places.
			retry, recoveryErr := a.recoverModelRequest(modelCtx, turn, recovery)
			if ctx.Err() != nil {
				finish(Event{Kind: EventAgentEnd, EndReason: EndAborted, StopReason: llm.StopAborted, Usage: a.usage})
				return
			}
			if recoveryErr != nil {
				err = recoveryErr
			} else if retry {
				goto prepareRequest
			}
		}
		if err != nil {
			// A transport failure is the one thing the loop cannot hand back to
			// the model, so it ends the run.
			//
			// Still an overflow here means the branch above did not save it: either
			// clearing is off, or the frozen set had nothing left to add. Reported
			// apart from a transport error because the two are fixed by opposite
			// actions — this one by compacting or starting a session, that one by
			// waiting — and both are 400s on the same provider.
			reason := EndTransportError
			if llm.IsContextOverflow(err) {
				reason = EndContextOverflow
			}
			var protocolIssue *llm.ToolProtocolIssue
			if errors.As(err, &protocolIssue) {
				reason = EndToolProtocol
			}
			if errors.Is(err, errComputerDecision) {
				reason = EndComputerDecision
			}
			finish(Event{
				Kind: EventAgentEnd, EndReason: reason,
				StopReason: llm.StopError, Usage: a.usage, Err: err,
			})
			return
		}

		if _, cut := cutoffs[resp.StopReason]; cut {
			// Recorded without its effects, before anything else reads it: no
			// citation reservation, no tool review, nothing persisted that acts.
			resp.Message = keepReasoning(resp.Message)
		}
		if resp.Cut != nil {
			// Cut by the guard: the record says so, and a reply cut before
			// the provider reported its usage is counted as estimated.
			resp.Message.Cut = resp.Cut.Kind
			resp.Usage = cutUsage(resp, sentPromptEstimate)
		}
		// Nothing to add is an answer too. The model had answered, a reminder
		// sent the loop round again, and it came back with nothing: no tool call
		// since, nothing new from the user. The answer it gave stands, and is
		// restored as this turn's reply the way a rewrite that fails restores
		// its fallback above, so the run ends on the answer for everyone who
		// reads its last reply, instead of ending as an empty one.
		//
		// After the task-list reminder the answer stands whatever comes back:
		// alone when nothing has changed since, a line saying so included, and
		// followed by what the model did in addition when something has
		// (todoStanding). Settled first, on the reply as the model gave it.
		settled := false
		if resp.ProtocolIssue == nil && resp.StopReason == llm.StopEndTurn && len(resp.Message.ToolCalls()) == 0 {
			if whole, ok := run.todoStood.settle(a.messages, resp.Message); ok {
				resp.Message, settled = whole, true
			}
		}
		if !settled && run.standing != nil && resp.ProtocolIssue == nil && resp.StopReason == llm.StopEndTurn && emptyReply(resp.Message) {
			resp.Message = *run.standing
		}
		// A near miss of the anchor format that names a label this session
		// produced becomes the anchor before anything reads the reply as
		// recorded: the checks below, the transcript, every page
		// (citecheck_restated.go).
		if a.sources != nil && resp.ProtocolIssue == nil {
			resp.Message = normalizeMessageCitations(resp.Message, a.sources)
		}
		// A prose answer that restates material its run read and cites none of
		// it is said so on the message itself, before it is recorded, so the
		// note persists with the answer, with how many places restate it. It
		// is a note, not a retry: see the citation check below.
		if !liveDesktop && !repairingFinal && a.sources != nil && resp.ProtocolIssue == nil &&
			resp.StopReason == llm.StopEndTurn && len(resp.Message.ToolCalls()) == 0 {
			if text := resp.Message.Text(); answerLacksCitations(text, run.citationReads, a.sources) {
				if places := citationRestatedPlaces(text, run.citationMaterial, run.citationAsked); places > 0 {
					noted := time.Now().UnixMilli()
					resp.Message.AnswerReview = &AnswerReviewStatus{
						Kind: "citation", State: AnswerReviewMissing, Places: places, Turn: turn, StartedAt: noted, FinishedAt: noted,
					}
				}
			}
		}
		// The call's own latency and usage ride on the message it produced, so
		// they reach the transcript and every interface with it.
		// A dedicated vision call has its own model and private prompt. Do
		// not attribute it to the parent or fingerprint the wrong history.
		if computer == nil || resp.Message.Call == nil {
			resp.Message.Call = llm.NewCallStats(a.client.Model(), resp.Timing, resp.Usage)
			a.stampPrefix(resp.Message.Call, schemas, prompt)
		}
		executionCalls := resp.Message.ToolCalls()
		if computer != nil {
			resp.Message = safeComputerMessage(resp.Message)
		}
		a.messages = append(a.messages, resp.Message)
		bgWait.replied(resp.Message)
		if a.sources != nil {
			a.sources.reserveCitations(resp.Message.Text())
		}
		a.usage.Input += resp.Usage.Input
		a.usage.Output += resp.Usage.Output
		a.usage.CacheRead += resp.Usage.CacheRead
		a.usage.Reasoning += resp.Usage.Reasoning
		a.lastInput = resp.Usage.Input
		a.lastPromptEstimate = sentPromptEstimate
		a.timing.add(resp.Timing)
		// This turn's own usage rides along, not the accumulated total: it is the
		// only signal that says how full the context window currently is. Timing is
		// per-call for the same reason: an average is for the end of the run.
		event := Event{
			Kind: EventMessage, Message: resp.Message,
			Usage: resp.Usage, CallTiming: resp.Timing,
			CitationRepair: citationRepair,
			AnswerReview:   resp.Message.AnswerReview.Clone(),
			QuoteRepair:    quoteRepair,
		}

		if resp.StopReason == llm.StopEndTurn && len(resp.Message.ToolCalls()) == 0 {
			check := CheckEvidenceQuotes(resp.Message.Text(), run.evidence)
			run.lastQuoteCheck = nil
			if check.OptedIn {
				run.lastQuoteCheck = &check
				event.QuoteCheck = &check
			}
			coverage := run.evidence.Snapshot()
			event.EvidenceCoverage = &coverage
		}

		// Calculate overhead metrics for RFC B1
		if resp.Usage.Input > 0 {
			event.OverheadMetrics = &OverheadMetrics{
				FixedCostTokens:  a.fixedCostTokens,
				TotalInputTokens: resp.Usage.Input,
				OverheadRatio:    float64(a.fixedCostTokens) / float64(resp.Usage.Input),
			}
		}

		a.emit(ctx, out, event)
		// For the run's guard: the reply is on the stream (panicguard.go).
		streamed = len(a.messages)
		stop = resp.StopReason

		if stop == llm.StopAborted {
			break
		}
		if kind, cut := cutoffs[stop]; cut {
			cutoffsInARow++
			// Only an interruption has an error behind it; the provider's own
			// verdicts must not inherit one from an earlier reply in the streak.
			var cause error
			if stop == llm.StopInterrupted {
				cause = interruption
			}
			if cutoffsInARow > maxCutoffRetries {
				finish(Event{Kind: EventAgentEnd, EndReason: kind.end, StopReason: stop, Usage: a.usage,
					Err: cutoffError(cutoffsInARow, kind, cause)})
				return
			}
			notice := kind.notice
			if stop == llm.StopRepetition && resp.Cut != nil {
				notice = hostRepetitionNotice
			}
			a.notify(ctx, out, notice)
			var wait time.Duration
			if kind.backoff {
				wait = cutoffBackoff(cutoffsInARow)
			}
			// Said before the wait, not after it: the half reply has just vanished
			// from the screen, and this is what explains the pause that follows.
			retry := llm.RetryInfo{Kind: kind.retry, Attempt: cutoffsInARow, Max: maxCutoffRetries, Delay: wait, Reason: kind.why}
			if cause != nil {
				retry.Reason = cause.Error()
			}
			a.emit(ctx, out, Event{Kind: EventRetry, Retry: &retry})
			if kind.backoff {
				by, err := llm.Wait(ctx, wait)
				if err != nil {
					stop = llm.StopAborted
					break
				}
				if by != "" {
					// Cut short at someone's request (llm.RetryNow): the same
					// retry, now, and said so before it is made.
					skipped := retry
					skipped.Delay, skipped.SkippedBy = 0, by
					a.emit(ctx, out, Event{Kind: EventRetry, Retry: &skipped})
				}
			}
			continue
		}
		cutoffsInARow = 0
		if issue := resp.ProtocolIssue; issue != nil {
			// The client guarantees an issue response contains no executable
			// calls. One correction per run, under the existing turn budgets.
			if !protocolRetried && len(resp.Message.ToolCalls()) == 0 &&
				(stop == llm.StopEndTurn || stop == llm.StopToolUse) {
				protocolRetried = true
				notice := issue.Error()
				a.notify(ctx, out, notice)
				continue
			}
			finish(Event{Kind: EventAgentEnd, EndReason: EndToolProtocol,
				StopReason: llm.StopError, Usage: a.usage, Err: issue})
			return
		}

		calls := executionCalls
		if len(calls) == 0 {
			// The local stop report was delivered. It does not establish
			// successful completion of the user's desktop goal.
			if controlFailure != nil && stop == llm.StopEndTurn {
				finish(Event{Kind: EventAgentEnd, EndReason: EndComputerControl, StopReason: stop, Usage: a.usage, Err: controlFailure})
				return
			}
			// The model is finished — unless the user queued something while it
			// was finishing. Breaking with a message still in the queue would
			// swallow it, and it is exactly the message someone typed because they
			// saw where the answer was heading.
			if a.hasPending() {
				continue
			}
			// A reply the guard ended (backgroundturn.go) is the run's answer:
			// none of the reminders below sends it round again, which would
			// hand the model back the turn it was told to end.
			if resp.Cut != nil && stop == llm.StopEndTurn {
				break
			}
			if stop == llm.StopMaxTokens && continuation.limit > 0 && !repairingFinal {
				if again, terminal := a.continueOutput(ctx, turn, &continuation, out); again {
					continue
				} else if terminal != nil {
					finish(*terminal)
					return
				}
				break
			}
			// An empty reply is not an answer: ask once, then end the run under
			// its own reason instead of reporting it completed (emptyreply.go).
			// Before the reminders below, which all assume there is an answer to
			// improve on.
			if stop == llm.StopEndTurn && emptyReply(resp.Message) {
				if !emptyReminded && a.hasTurnCapacity(turn+1) {
					emptyReminded = true
					a.notify(ctx, out, emptyReplyNotice)
					continue
				}
				err := errEmptyReplyAgain
				if !emptyReminded {
					err = errEmptyReplyLast
				}
				finish(Event{Kind: EventAgentEnd, EndReason: EndEmptyReply, StopReason: stop, Usage: a.usage, Err: err})
				return
			}
			// This is an answer. If a reminder below sends the loop round again
			// and the model has nothing to add, it is the one that stands.
			if stop == llm.StopEndTurn {
				answer := resp.Message
				run.standing = &answer
			}
			// Before the run ends on this answer, the checks at the finish
			// (finishchecks.go) may send the loop round once more: one per
			// attempt to finish, in their fixed order.
			attempt := finishAttempt{ctx: ctx, out: out, first: first, turn: turn, stop: stop,
				answer: resp.Message, repairing: repairingFinal, run: run}
			// A desktop finish closes the one-use decision context.
			// General document/citation checks cannot reopen that scope.
			step := finishPass
			if !liveDesktop {
				step = a.runFinishChecks(&attempt)
			}
			if step == finishAgain {
				continue
			}
			if step == finishAbort {
				stop = llm.StopAborted
				break
			}
			if !a.finishIfNoPending() {
				continue
			}
			break
		}

		run.evidence.Register(calls)
		// The work goes on, so whatever was said before it is no longer the
		// last word: going quiet after this is an empty reply like any other.
		// The answer the task-list reminder found keeps its own record of
		// that (todoStanding): it stays, and the reply after the work is added
		// to it.
		run.standing = nil
		run.todoStood.work(calls)

		// Every tool_result for one assistant message must ride in a single user
		// message, in the same order as the tool_use blocks. Pre-allocating and
		// writing by index gives that ordering for free and needs no mutex, since
		// each goroutine owns one slot.
		//
		// Every tool_use must get a result even when the run is cancelled
		// mid-batch: an assistant message with an unpaired tool_use is rejected
		// by the API on the next request, which would make the session
		// unresumable.
		results := make([]llm.Block, len(calls))
		// delegated collects tokens spent by subagents, one slot per call for the
		// same reason results has one: each goroutine owns its own, so no lock is
		// needed. It is folded into the run's totals below, after the batch, on this
		// goroutine — the usage counters have a single writer by design (see the note
		// on Usage), and adding to them from a batch goroutine would be a race that
		// -race would catch and a reader would not.
		delegated := make([]llm.Usage, len(calls))
		// The host is told before any of the batch is reviewed or run, on this
		// goroutine, so that what it writes down is on disk before a tool starts.
		if a.toolsStarting != nil {
			ids := make([]string, len(calls))
			for i, c := range calls {
				ids[i] = c.ID
			}
			a.toolsStarting(ids)
		}
		// One approval budget for the whole batch, not per segment: it exists to
		// bound how long one assistant message can leave a run waiting on a person,
		// and that question does not reset because the batch changed shape.
		started := time.Now()
		a.refreshRunMCP(ctx)
		for _, seg := range a.segments(calls) {
			if !seg.parallel {
				// Review and execution interleave on purpose. It is the better
				// order here: approving the second command after seeing what the
				// first one did beats approving both blind.
				//
				// No budget check, matching what a wholly sequential batch has
				// always done. The budget answers "how long may a batch sit in the
				// gate before the rest is refused unreviewed", and refusing a
				// command whose predecessor's output is the reason to allow it
				// would trade a wait for a wrong answer.
				for i := seg.from; i < seg.to; i++ {
					results[i] = a.runToolCall(ctx, i, a.review(ctx, calls[i], turn, stop), &delegated[i], out)
					// A sequential configuration tool may have just saved a
					// change. Review the next call against the new policy.
					if i+1 < len(calls) {
						a.refreshRunMCP(ctx)
					}
				}
				continue
			}
			// Review the whole segment before running any of it, one call at a
			// time. The gate is a person: reviewing concurrently means three
			// approval cards appearing at once, in an order nobody chose, each
			// with its own countdown. Execution still overlaps — that is what the
			// parallel segment is for — but the questions are asked in call order.
			//
			// Asking one at a time means the waits add up, so the phase gets a
			// budget: see reviewBudgetSpent for why the run cannot be allowed to
			// spend its whole life here.
			reviews := make([]reviewedCall, seg.to-seg.from)
			for j := range reviews {
				i := seg.from + j
				if a.reviewBudgetSpent(started, i) {
					reviews[j] = settledCall(calls[i], fmt.Sprintf(
						"Tool call %q was not executed: the batch spent its whole approval budget (%s) waiting on "+
							"earlier calls in the same batch. Re-issue it, or ask the user to approve sooner.",
						calls[i].Name, a.reviewBudget))
					continue
				}
				reviews[j] = a.review(ctx, calls[i], turn, stop)
			}
			a.runBatchParallel(ctx, seg.from, reviews, results[seg.from:seg.to], delegated[seg.from:seg.to], out)
		}
		// The batch has fully settled. Any mcp_describe detail calls in it now
		// become view selections, rebuilt here on the loop goroutine — before
		// the next request and never while tool goroutines are running.
		a.applyPendingSelections()
		// A subagent's tokens are the parent's tokens: they were spent on the
		// parent's behalf, and without this a token budget would bound only the work
		// the agent did not delegate. The cost is one turn of latency — the budget is
		// checked at the top of the loop, so a child's spending lands on the next
		// check rather than this one, which is the price of keeping a single writer.
		// Counted twice on purpose, into two different questions. a.usage answers
		// "what has this run cost, all in", which is what a budget has to bound.
		// a.delegated answers "how much of that was spent by someone else", which is
		// the only way to tell an expensive conversation from an expensive delegation
		// after the fact — and the two are fixed by very different decisions.
		for _, u := range delegated {
			a.usage.Input += u.Input
			a.usage.Output += u.Output
			a.usage.CacheRead += u.CacheRead
			a.usage.Reasoning += u.Reasoning

			a.delegated.Input += u.Input
			a.delegated.Output += u.Output
			a.delegated.CacheRead += u.CacheRead
			a.delegated.Reasoning += u.Reasoning
		}
		// Text budgets are resolved after the complete batch, in call order.
		// Original results below remain unchanged for persistence and UI ranges.
		a.cacheToolBatch(ctx, calls, results, len(a.messages), a.promptTokens())
		a.messages = append(a.messages, llm.Message{Role: llm.RoleUser, Content: results})
		bgWait.started(results)
		views := a.citationResultViews(results, len(a.messages)-1)
		read := a.citationReadLabels(calls, views)
		run.citationReads = append(run.citationReads, read...)
		run.citationMaterial.add(views, read, a.sources)
		// The turn is now complete on disk terms: the assistant message and its
		// results can persist together, never one without the other.
		a.emit(ctx, out, Event{Kind: EventToolResults, Message: a.messages[len(a.messages)-1]})

		// review refused every call from a max_tokens response because its
		// arguments may be truncated. Settle and persist those pairs before
		// considering one completion, and never run them as part of recovery.
		if stop == llm.StopMaxTokens && continuation.limit > 0 && !repairingFinal {
			if a.hasPending() {
				continue
			}
			if again, terminal := a.continueOutput(ctx, turn, &continuation, out); again {
				continue
			} else if terminal != nil {
				finish(*terminal)
				return
			}
			break
		}

		// What this batch changed and whether anything was run after it, for the
		// completion audit at the finish (verifyfinish.go).
		if a.verifyFinish {
			run.verify.observe(calls, results)
		}
		if a.finishReview != nil {
			run.reviewed.observe(calls, results)
		}

		// The same round again and again, calls, arguments and results all
		// identical: tell the model it is repeating itself, and end the run if it
		// goes on (stagnation.go). The notice is delivered below, after the
		// abort check, so that an aborted run is not handed one.
		var repeated string
		if a.stagnationThreshold > 0 && len(results) > 0 {
			var stagnant string
			repeated, stagnant = repeating.observe(a.stagnationThreshold, a.hashToolResults(calls, results))
			if stagnant != "" {
				finish(Event{
					Kind: EventAgentEnd, EndReason: EndStagnation, Usage: a.usage,
					Err: fmt.Errorf("stagnation detected: %s", stagnant),
				})
				return
			}
		}

		if ctx.Err() != nil {
			stop = llm.StopAborted
			break
		}
		// One tool failing call after call, whatever its arguments: tell the model
		// to stop retrying it, and end the run if it does not (toolfailure.go).
		notice, failed := failing.observe(a.toolFailureLimit, calls, results)
		if failed != "" {
			finish(Event{
				Kind: EventAgentEnd, EndReason: EndStagnation, Usage: a.usage,
				Err: fmt.Errorf("stopped retrying a failing tool: %s", failed),
			})
			return
		}
		if repeated != "" {
			a.notify(ctx, out, repeated)
		}
		if notice != "" {
			a.notify(ctx, out, notice)
		}
		if notice := run.repeatedMCPReads.notice(a, calls, results); notice != "" {
			a.notify(ctx, out, notice)
		}
	}

	finish(Event{
		Kind: EventAgentEnd, EndReason: endReasonForStop(stop),
		StopReason: stop, Usage: a.usage,
	})
}

// segment is a run of consecutive calls in one batch that are dispatched together.
// The bounds are indices into the batch, [from, to), so that results and delegated
// slots stay addressed by tool_use position however the batch is carved up.
type segment struct {
	from, to int
	parallel bool
}

// segments splits a batch into runs of consecutive calls that may overlap.
//
// This replaces the rule inherited from pi, which was that one sequential tool in a
// batch serializes all of it. That rule is safe and too coarse: a turn that reads
// three files and runs a build has four calls, only one of which cannot overlap, and
// it used to run all four one at a time. The reads were serialized for a reason that
// had nothing to do with them.
//
// What the coarse rule bought is kept exactly. A sequential call still gets a
// segment to itself, so it overlaps nothing — which is the whole content of the
// promise, and the reason bash can keep assuming no sibling is reading a file it is
// about to rewrite. Grouping is over *consecutive* calls, so a sequential call also
// still acts as a barrier: nothing before it runs alongside anything after it.
//
// The two dispatch shapes are unchanged too, which is why this needed no change to
// the gate: a parallel segment is reviewed in call order and then executed
// concurrently, a sequential one interleaves review and execution so a person can
// see the first command's output before approving the second.
//
// A lone parallel call is marked sequential, because dispatching one call through
// the concurrent path buys nothing and would put it under the approval budget for
// no reason. That also keeps a single-call batch byte-for-byte what it was.
func (a *Agent) segments(calls []llm.Block) []segment {
	var out []segment
	for i := 0; i < len(calls); {
		j := i + 1
		if a.mayOverlap(calls[i]) {
			for j < len(calls) && a.mayOverlap(calls[j]) {
				j++
			}
		}
		out = append(out, segment{from: i, to: j, parallel: j-i > 1})
		i = j
	}
	return out
}

// mayOverlap reports whether one call is allowed to run alongside a sibling.
func (a *Agent) mayOverlap(c llm.Block) bool {
	if a.toolExecution == tools.Sequential {
		return false
	}
	t, ok := a.registry.Get(c.Name)
	// An unknown tool fails instantly, but treat it as sequential anyway rather
	// than guessing about a tool we know nothing about.
	if !ok {
		return false
	}
	if dynamic, ok := t.(tools.ArgumentExecutionMode); ok {
		return dynamic.ExecutionModeForArgs(c.Input) == tools.Parallel
	}
	return t.ExecutionMode() == tools.Parallel
}

// runBatchParallel executes already-reviewed calls with a bounded number in
// flight.
//
// A plain semaphore rather than errgroup: the only feature needed is the limit,
// and errgroup's error propagation is actively wrong here. Cancelling siblings
// when one call fails would leave tool_use blocks without results.
func (a *Agent) runBatchParallel(
	ctx context.Context, batchOffset int, reviews []reviewedCall, results []llm.Block,
	delegated []llm.Usage, out chan<- Event,
) {
	// Approval can rewrite a read-only operation into a writable one. Recheck
	// the approved arguments before starting goroutines; the original segment
	// must not make a rewritten edit overlap another call.
	for _, rv := range reviews {
		if rv.settled {
			continue
		}
		if dynamic, ok := rv.tool.(tools.ArgumentExecutionMode); ok && dynamic.ExecutionModeForArgs(rv.args) != tools.Parallel {
			for i, reviewed := range reviews {
				results[i] = a.runToolCall(ctx, batchOffset+i, reviewed, &delegated[i], out)
			}
			return
		}
	}
	var wg sync.WaitGroup
	sem := make(chan struct{}, a.toolConcurrency)
	for i, rv := range reviews {
		wg.Add(1)
		go func(i int, rv reviewedCall) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			results[i] = a.runToolCall(ctx, batchOffset+i, rv, &delegated[i], out)
		}(i, rv)
	}
	wg.Wait()
}

// reviewBudgetSpent reports whether a batch has spent its approval budget and
// the calls still queued should be refused unreviewed.
//
// Reviewing one call at a time makes the waits additive, and each one can run to
// the gate's own timeout. Left alone, a batch nobody answers waits its way to the
// run's ceiling — eight calls at five minutes apiece outlasted the thirty-minute
// run this was written for — and then the ceiling kills everything: every call
// comes back "aborted", the turn is lost, and nothing explains why.
//
// Spending the budget instead refuses the remainder with a reason the model can
// act on and leaves the run alive. The bound is the budget plus at most one gate
// timeout, since a review already under way is allowed to finish.
//
// i > 0 because the first call must always get its question asked: a budget that
// can refuse everything unreviewed is just a broken gate.
func (a *Agent) reviewBudgetSpent(started time.Time, i int) bool {
	return a.reviewBudget > 0 && i > 0 && time.Since(started) >= a.reviewBudget
}

// settledCall builds a call that was decided without running, carrying the text
// the model will read as its result.
func settledCall(call llm.Block, msg string) reviewedCall {
	return reviewedCall{call: call, args: call.Input, settled: true, output: msg, isError: true}
}

// reviewedCall is one tool call after review: either a decision that settles it
// without running anything, or a tool plus the arguments to run it with.
type reviewedCall struct {
	call llm.Block
	tool tools.Tool
	// args are what will execute and what tool_start reports. The gate's rewrite
	// lands here, which is why the event cannot be emitted before review.
	args json.RawMessage

	// settled marks a call decided during review: an unknown tool, arguments that
	// may be truncated, a refusal, or a cancellation. output and isError carry the
	// result the model will see.
	settled bool
	output  string
	isError bool
	// A host recovery receipt is not another observation of the saved data.
	recoverySuppressed bool
	// missing marks a call to a tool this conversation does not have, and
	// missingDetails is its receipt for the interfaces (tools.MissingTool).
	// Nothing ran, so the call observed nothing and is no source to cite.
	missing        bool
	missingDetails tools.MissingToolDetails
}

// review decides whether and how a call will run, without emitting anything and
// without touching the filesystem.
//
// Splitting this out from execution is what lets a parallel batch ask its
// approval questions one at a time while still running the work concurrently.
// It also means the phase that can block on a human is the phase that does no
// I/O, which is easier to reason about.
//
// Nothing here is fatal: an unknown tool, malformed arguments, or a refusal all
// become text the model can read and react to. Turning these into hard errors is
// the classic way to make an agent brittle.
func (a *Agent) review(ctx context.Context, call llm.Block, turn int, stop llm.StopReason) reviewedCall {
	rv := reviewedCall{call: call, args: call.Input}
	if len(rv.args) == 0 {
		rv.args = json.RawMessage("{}")
	}
	settle := func(msg string) reviewedCall {
		rv.settled, rv.output, rv.isError = true, msg, true
		return rv
	}

	if stop == llm.StopMaxTokens {
		// The response was cut off mid-stream, so the arguments of every tool
		// call in it may be silently incomplete. None are safe to run.
		return settle(fmt.Sprintf("Tool call %q was not executed: the response hit the output token limit, so its "+
			"arguments may be truncated. Re-issue the call with complete arguments.", call.Name))
	}
	if ctx.Err() != nil {
		return settle("Operation aborted")
	}
	scoped := tools.ActiveComputer(ctx) != nil
	if scoped != (call.Name == tools.ComputerName) {
		return settle("Tool is unavailable in this run. Computer access requires an explicit user selection and is isolated from other tools.")
	}
	if issue := llm.ToolInputJSONError(rv.args); issue != "" || call.InputInvalid {
		if scoped {
			return settle("Invalid computer arguments")
		}
		if issue == "" {
			issue = "arguments were recorded as invalid JSON"
		}
		return settle(fmt.Sprintf("Tool %q was not executed: invalid JSON arguments: %s. "+
			"Re-issue the call with complete, valid JSON; no operation was performed. "+
			`JSON strings do not escape '$': use '$' directly, or '\\' to encode a literal backslash.`, call.Name, issue))
	}

	tool, ok := a.registry.Get(call.Name)
	if !ok {
		// Why this conversation has no such tool and what does the job here
		// instead; a retired one says what replaced it (tools/missing_tool.go).
		text, receipt := a.registry.MissingTool(call.Name)
		rv = settle(text)
		rv.missing, rv.missingDetails = true, receipt
		return rv
	}
	rv.tool = tool

	// Validate before the gate, not after. A call with a missing field cannot run
	// whatever the human says, and asking someone to approve it wastes the one
	// thing the gate is spending: their attention.
	if err := tools.ValidateArgs(tool, rv.args); err != nil {
		if scoped {
			return settle("Invalid computer arguments; use the declared schema")
		}
		return settle(fmt.Sprintf("Tool %q was not executed: %s", call.Name, err))
	}

	// A gate that needs to tell the UI a call is awaiting approval does so through
	// its own channel; the loop only consumes the verdict.
	if a.gate != nil {
		reviewArgs := rv.args
		if scoped {
			reviewArgs = computerSummary(reviewArgs)
		}
		d := a.gate.Review(ctx, GateRequest{
			CallID: call.ID, ToolName: call.Name, Args: reviewArgs, Turn: turn,
		})
		if !d.Allow {
			reason := d.Reason
			if reason == "" {
				reason = "Tool execution was blocked"
			}
			// A refusal is information for the model, not a fatal error. It can
			// explain itself, try another approach, or ask the user. Ending the
			// run instead would make one click cost the whole turn.
			return settle(reason)
		}
		if d.Args != nil {
			rv.args = d.Args
		}
	}
	if _, native := rv.tool.(*tools.ToolResultRead); native {
		// The gate may have rewritten arguments. Normalize and guard only the
		// actual native request, never the model's earlier spelling of it.
		if err := tools.ValidateArgs(rv.tool, rv.args); err != nil {
			return settle(fmt.Sprintf("Tool %q was not executed: %s", call.Name, err))
		}
		if receipt, suppressed := a.repeatedToolReadReceipt(rv.args); suppressed {
			rv.recoverySuppressed = true
			return settle(receipt)
		}
		a.rememberToolReadExecution(rv.call.ID, rv.args)
	}
	return rv
}

// runToolCall executes a reviewed call and reports it, returning its result
// block. It never returns an error: failures are results.
//
// tool_start is emitted here rather than during review so that it carries the
// arguments that actually execute, including any the reviewer rewrote.
// delegatedUsage reports what a tool spent on the model's behalf inside another
// process. Only the subagent tool has any, and it reports it in its details rather
// than in its text: the model reads the answer, the accounting is the harness's
// business.
func delegatedUsage(details any) llm.Usage {
	d, ok := details.(tools.SubagentDetails)
	if !ok {
		return llm.Usage{}
	}
	return llm.Usage{Input: d.InputTok, Output: d.OutTok}
}

func (a *Agent) runToolCall(ctx context.Context, batchIndex int, rv reviewedCall, delegated *llm.Usage, out chan<- Event) (block llm.Block) {
	// The call comes back with a result whatever happens around the tool: a
	// panic in what the loop does with a tool's output must not leave a
	// tool_use unanswered, and on a parallel batch this is a goroutine the
	// run's own guard cannot reach (panicguard.go). The tool itself is
	// guarded closer in, in execute.
	var started time.Time
	toolEnded := false
	defer func() {
		r := recover()
		if r == nil {
			return
		}
		reportPanic("the handling of tool "+rv.call.Name, r)
		text := toolPanicText(rv.call.Name)
		if !toolEnded {
			a.emit(ctx, out, Event{Kind: EventToolEnd, ToolCallID: rv.call.ID, ToolName: rv.call.Name, ToolOutput: text, IsError: true})
		}
		block = llm.Block{Type: llm.BlockToolResult, ToolUseID: rv.call.ID, Text: text, IsError: true}
		if !started.IsZero() {
			block.DurationMS = time.Since(started).Milliseconds()
		}
	}()
	publicArgs := rv.args
	if tools.ActiveComputer(ctx) != nil {
		publicArgs = computerSummary(rv.args)
	}
	a.emit(ctx, out, Event{
		Kind: EventToolStart, ToolCallID: rv.call.ID,
		ToolName: rv.call.Name, ToolArgs: string(publicArgs),
	})
	started = time.Now()

	output, isError := rv.output, rv.isError
	sourceOutput := output
	// details are for interfaces only and never enter the conversation. A tool may
	// supply them alongside an error, which is how a failed command still reports
	// its exit code to the UI.
	var details any
	var images []llm.Block
	var resultID string
	// emptyHint is the tool's own sentence for a result with nothing in it
	// (tools.Result.Empty); see emptyResultNote below.
	var emptyHint string

	switch {
	case rv.settled:
		if rv.missing {
			// The receipt the page words as a skipped step, not a failure.
			details = rv.missingDetails
		}
	case ctx.Err() != nil:
		// Reviewing the batch may have taken a while — a whole gate timeout, in the
		// worst case. Work nobody is waiting for should not be started.
		output, isError = "Operation aborted", true
	default:
		res, err := a.execute(ctx, rv, out)
		a.finishToolResult(rv.call.Name, res)
		sourceOutput = res.Text
		if res.Payload != nil {
			sourceOutput = res.Payload.Text
		}
		if sourceOutput == "" && err != nil {
			sourceOutput = err.Error()
		}
		res = a.registry.PrepareResult(ctx, rv.call.Name, res, err)
		resultID = res.ResultID
		details = res.Details
		emptyHint = res.Empty
		for _, im := range res.Images {
			if im.Type == llm.BlockImage && im.ImageRef != "" {
				// Keep only reference metadata supplied by the trusted tool.
				images = append(images, llm.Block{Type: llm.BlockImage, ImageRef: im.ImageRef,
					ImageMime: im.ImageMime, ImageName: im.ImageName, ImageAlt: im.ImageAlt,
					ImageW: im.ImageW, ImageH: im.ImageH})
			}
		}
		// A successful mcp_describe detail is a layered-discovery selection.
		// Recorded here, applied once the batch settles; the typed checks
		// inside decide whether it counts. Settled (blocked/invalid) calls
		// never reach this branch.
		a.noteDescribeDetail(batchIndex, rv.tool, details, err)
		// Recorded even when the call failed: a subagent that crashed after four
		// turns still spent those tokens, and a budget that ignored them would be
		// wrong in the direction that costs money.
		if delegated != nil {
			*delegated = delegatedUsage(details)
		}
		// A tool's bounded observation and its failure status are separate.
		// Replacing Text with err.Error here used to resurrect oversized MCP
		// errors and discard both additional content blocks and spill paths.
		output, isError = res.Text, err != nil
	}

	// The stamp covers every completed call, errors included — a failed command
	// is evidence too (its exit code is the fact), and a refusal is the answer
	// to "did that run". Process state and account bookmark metadata are
	// exempt; see SourceStore.Next.
	var src *Source
	// A call to a tool the conversation does not have observed nothing: it is
	// no source, and the page's 来源 list does not count it (12-04).
	if a.sources != nil && !rv.recoverySuppressed && !rv.missing {
		if sourceOutput == "" {
			sourceOutput = output
		}
		// Source extraction uses the actual observation. A preview footer or
		// shape/sample envelope must not corrupt Information JSON citation
		// extraction or change evidence into a management notice.
		sourceDetails := details
		if rv.call.Name == tools.ToolResultReadName {
			if _, nativeReader := rv.tool.(*tools.ToolResultRead); !nativeReader {
				// Only the protected native reader can supply recovery provenance.
				sourceDetails = nil
			}
		}
		src = a.sources.Next(rv.call.Name, sourceDetails, rv.call.ID, sourceOutput, publicArgs)
		a.sources.bindResult(resultID, src)
		a.noteResultCatalogSource(resultID, src)
	}
	// The header goes only into the copy the model reads: the event keeps the
	// raw output, so a tool card does not gain a metadata line, and an empty
	// output is registered but gets no header — there is nothing to quote.
	blockText := output
	if src != nil && output != "" {
		blockText = fmt.Sprintf("[cite:%s | %s | %s]\n%s",
			src.Label, rv.call.Name, citeSummary(details, src), output)
	}
	// A result with nothing in it is still an answer, and the model is given
	// one: a sentence saying what the nothing was. It rides beside the text
	// rather than in it (llm.Block.EmptyNote): nothing was read, so there is
	// nothing here to cite, to count as evidence or to show as the tool's
	// output, and the request sends the sentence where the text would have
	// been (llm.ToolResultContent). A blank tool message is refused outright by
	// some providers, which used to end the run on a read of an empty file.
	var emptyNote string
	if strings.TrimSpace(blockText) == "" {
		emptyNote = emptyResultNote(rv.call.Name, emptyHint, isError, len(images) > 0)
	}
	// On trial: the instruction files of the directories this call reached,
	// in the model's copy only, like the header (nested_instructions.go).
	if !isError && !rv.settled {
		if nested := a.nestedInstructionsFor(rv.call, rv.args); nested != "" {
			// Something follows the result, so the sentence has to stand
			// where the result would have: in the text, ahead of it.
			blockText, emptyNote = emptyNote+blockText+nested, ""
		}
	}

	a.emit(ctx, out, Event{
		Kind: EventToolEnd, ToolCallID: rv.call.ID, ToolName: rv.call.Name,
		ToolOutput: output, ToolDetails: details, IsError: isError, Source: src,
	})
	toolEnded = true
	return llm.Block{
		Type:      llm.BlockToolResult,
		ToolUseID: rv.call.ID,
		ResultID:  resultID,
		Text:      blockText,
		EmptyNote: emptyNote,
		IsError:   isError,
		Images:    images,
		Details:   marshalDetails(details),
		Source:    marshalSource(src),
		// Display-only, like the thinking duration: the work log and the subagent
		// card read it to say how long the call took.
		DurationMS: time.Since(started).Milliseconds(),
	}
}

// emptyResultNote is the sentence the model is given for a tool result that
// has no text: the tool's own when it gave one (an empty file, a range of
// blank lines), and otherwise what can be said without knowing the tool —
// that it ran and had nothing to return, that it failed without saying why,
// or that what it returned is a picture. Each names the tool, because several
// results arrive together and a bare "no output" does not say whose.
func emptyResultNote(tool, hint string, failed, pictures bool) string {
	switch {
	case strings.TrimSpace(hint) != "":
		return hint
	case failed:
		return fmt.Sprintf("[%s failed and gave no reason.]", tool)
	case pictures:
		return fmt.Sprintf("[%s returned no text; what it shows follows as an image.]", tool)
	}
	return fmt.Sprintf("[%s returned no output.]", tool)
}

// execute runs the tool, forwarding output as it appears when the tool can
// produce it incrementally.
//
// The type assertion is the whole mechanism: a tool that does not implement
// StreamingTool is called exactly as before, so adding this changed nothing for
// six of the seven built-ins.
//
// Fragments go through emit, which means they can be dropped if the consumer has
// stopped reading — the right trade for output that is only ever a preview. The
// settled output rides on tool_end, so a consumer that missed every fragment
// still ends up correct.
//
// A panic in the tool is this call's failure and no more than that
// (panicguard.go): it comes back as the error of a tool that failed, which the
// loop already hands to the model.
func (a *Agent) execute(ctx context.Context, rv reviewedCall, out chan<- Event) (res tools.Result, err error) {
	defer func() {
		if r := recover(); r != nil {
			reportPanic("tool "+rv.call.Name, r)
			res, err = tools.Result{}, errors.New(toolPanicText(rv.call.Name))
		}
	}()
	// Stamp this call's provider-side id onto the observation metadata, so an
	// MCP tool wrapper down the line can name which llm tool call it served.
	// WithMetadata derives a fresh context per call — the shared run context is
	// never mutated, which is what makes concurrent batch calls safe.
	if md := mcpobserve.MetadataFrom(ctx); md.ToolCallID != rv.call.ID {
		md.ToolCallID = rv.call.ID
		ctx = mcpobserve.WithMetadata(ctx, md)
	}
	st, ok := rv.tool.(tools.StreamingTool)
	if !ok {
		return rv.tool.Execute(ctx, rv.args)
	}
	return st.ExecuteStreaming(ctx, rv.args, func(p tools.Partial) {
		a.emit(ctx, out, Event{
			Kind: EventToolPartial, ToolCallID: rv.call.ID,
			ToolName: rv.call.Name, Text: p.Text, ToolFrame: p.Frame,
		})
	})
}

// marshalDetails renders a tool's structured payload for the transcript.
//
// Details ride in the message so that they survive to the session file: a diff
// and an exit code are the parts of a transcript worth looking at afterwards, and
// before this they existed only in the live event stream. They still never reach
// the model — see llm.Block.Details.
//
// A payload that will not marshal is dropped rather than reported. It is display
// data; losing a rendering is not worth failing a tool call that already
// succeeded.
func marshalDetails(details any) json.RawMessage {
	if details == nil {
		return nil
	}
	raw, err := json.Marshal(details)
	if err != nil {
		return nil
	}
	return raw
}

// marshalSource renders a citation stamp for the transcript, so a reloaded
// session can still resolve the labels its answers cite. Same rule as
// marshalDetails: a stamp that will not marshal is dropped rather than
// reported — it is display data, and the tool call already succeeded.
func marshalSource(src *Source) json.RawMessage {
	if src == nil {
		return nil
	}
	raw, err := json.Marshal(src)
	if err != nil {
		return nil
	}
	return raw
}

// emitFinal delivers the terminating event with a plain blocking send.
//
// It must not go through emit: once ctx is cancelled, emit's second select is a
// coin flip between delivering and dropping, and dropping this particular event
// means the consumer never learns the run ended. A UI would sit there showing a
// turn in progress forever after a single cancel. Blocking is safe because the
// contract is that callers drain the channel, and this is the last event on it.
func (a *Agent) emitFinal(out chan<- Event, e Event) { out <- e }

// emit keeps transcript events lossless, including after cancellation. A slow
// persister must receive the same prefix as a.messages or its count-based final
// reconciliation can omit or duplicate messages. Callers already must drain the
// channel through emitFinal; cancellation stops work, not transcript delivery.
// Display-only events may be dropped after cancellation. Try a ready consumer
// first so draining callers need not lose those events to ctx.Done either.
func (a *Agent) emit(ctx context.Context, out chan<- Event, e Event) {
	switch e.Kind {
	case EventMessage, EventToolResults, EventSteer, EventAnswerReview:
		out <- e
		return
	}
	select {
	case out <- e:
		return
	default:
	}
	select {
	case out <- e:
	case <-ctx.Done():
	}
}

// hashToolResults computes a hash of one turn's tool calls and their results
// for stagnation detection. It hashes tool names, arguments, and outcomes —
// the shape of "the same action produced the same result" — and deliberately
// not the tool_use id, which is fresh on every call and would make two
// identical turns hash differently. That was the bug that kept this check from
// ever firing against a real provider: the id was the first thing hashed, and
// only the fixed ids of test doubles ever produced two equal hashes.
func (a *Agent) hashToolResults(calls, results []llm.Block) string {
	byID := make(map[string]llm.Block, len(calls))
	for _, c := range calls {
		byID[c.ID] = c
	}
	h := sha256.New()
	for _, r := range results {
		// A result with no matching call hashes as empty name and args — still
		// stable, which is all the detector asks. The citation header is stripped
		// for the same reason the tool_use id is not hashed: the label is fresh
		// on every call, and hashing it would make two identical turns differ.
		c := byID[r.ToolUseID]
		fmt.Fprintf(h, "%s|%s|%s|%v|", c.Name, c.Input, StripCiteHeader(r.Text), r.IsError)
	}
	return fmt.Sprintf("%x", h.Sum(nil))
}

// checkBudgets verifies that token, cost, and time budgets haven't been exceeded.
// It returns the EndReason to stop with and a detail string for the message, or a
// zero EndReason when every budget still has room.
//
// The reason is returned rather than derived from the detail text because the
// caller's only other option is matching prose, and which budget was hit changes
// what a driver should do about it: a token budget is refilled by spending more, a
// time budget by waiting.
func (a *Agent) checkBudgets() (EndReason, string) {
	// Input + Output, and deliberately not + Reasoning.
	//
	// Reasoning is a subset of Output (llm.Usage says so), so adding it charged
	// thinking tokens twice. That was the bug this line used to have, and it was the
	// wrong direction in a way worth naming: a thinking-heavy run hit its ceiling
	// early, so the budget looked like it was working while actually stopping runs
	// that had room left. CacheRead is a subset of Input and was already, correctly,
	// left out — so the pattern was known here and applied to only one of the two.
	if a.tokenBudget > 0 {
		totalTokens := a.usage.Input + a.usage.Output
		if totalTokens >= a.tokenBudget {
			return EndTokenBudget, fmt.Sprintf("token budget exceeded: %d/%d", totalTokens, a.tokenBudget)
		}
	}

	// The nil check is load-bearing in the plain sense — Cost is a method on a value
	// and a.price is a pointer, so dropping it panics — and it is worth saying that
	// this is the *only* thing it does. Substituting a zero Price for nil would not
	// stop a run either: a zero rate makes every cost zero, and zero never exceeds a
	// positive budget. The two are indistinguishable from inside this function.
	//
	// So the guarantee that an unpriced run cannot proceed uncapped does not live
	// here. It lives in checkCostBudget, which refuses to start at all. This function
	// only declines to invent a number, which is the most it can do once a run is
	// already going.
	if a.costBudget > 0 && a.price != nil {
		spent := a.price.Cost(a.usage)
		if spent >= a.costBudget {
			// %g rather than a fixed number of decimal places: the unit is whatever the
			// user's prices were written in (llm.Price declares no currency), so pogo
			// has no basis for deciding that two digits after the point is the right
			// precision, and a rate quoted in fractions of a cent needs more.
			return EndCostBudget, fmt.Sprintf("cost budget exceeded: %g/%g", spent, a.costBudget)
		}
	}

	// Check time budget
	if a.timeBudget > 0 {
		elapsed := time.Since(a.runStartTime)
		if elapsed >= a.timeBudget {
			return EndTimeBudget, fmt.Sprintf("time budget exceeded: %v/%v", elapsed, a.timeBudget)
		}
	}

	return "", ""
}
