// Package web serves the browser interface. It is a second consumer of
// agent.Event, alongside the terminal renderer in main.go.
//
// The one structural decision everything else follows from: a run's lifetime
// belongs to the session, not to an HTTP connection. Starting a turn and
// subscribing to its events are two different requests, so closing the browser
// cannot cancel the work. See hub.go for the replay that makes reconnecting
// cheap, and manager.go for the timeouts that replace "the client hung up" as
// the way runs eventually end.
package web

import (
	"encoding/json"
	"errors"
	"time"

	"github.com/yosukeno/pogo/agent"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/session"
	"github.com/yosukeno/pogo/skills"
	"github.com/yosukeno/pogo/tools"
	"github.com/yosukeno/pogo/wire"
)

// EventType is the SSE `event:` name.
//
// An alias for wire.Type, not a separate type: the loop-derived names below are
// the shared contract, and `pogo -mode json` emits the same ones. Aliasing keeps
// the two from drifting while leaving every existing use site in this package
// unchanged.
type EventType = wire.Type

const (
	// The loop-derived names live in package wire, which is the single definition
	// shared with the JSON mode emitter. Referencing them here rather than
	// redeclaring the strings is what makes "one definition, two consumers" true
	// instead of aspirational.
	EvUserMessage  = wire.UserMessage
	EvTurnStart    = wire.TurnStart
	EvThinking     = wire.Thinking
	EvToken        = wire.Token
	EvMessage      = wire.Message
	EvAnswerReview = wire.AnswerReview
	EvToolArgs     = wire.ToolArgs
	EvToolStart    = wire.ToolStart
	EvToolPartial  = wire.ToolPartial
	EvToolEnd      = wire.ToolEnd
	EvRunEnd       = wire.RunEnd
)

// The rest are web's own: they describe the browser session rather than the loop,
// so they deliberately do not travel in the JSON mode contract.
const (
	// EvSnapshot is always the first frame of a subscription that did not ask to
	// resume from a sequence number.
	EvSnapshot EventType = "snapshot"

	EvRunStart EventType = "run_start"
	EvRetry    EventType = "retry"
	// EvResumeChanged says the conversation's "到点继续" changed
	// (resume_later.go): Event.Resume is the plan now, absent when there is
	// none, and Event.ResumeReason why it changed: "scheduled", "cancelled"
	// (a person cancelled it), "started" (it went on at its time),
	// "superseded" (a run started before then) or "failed" (it could not
	// start, Event.Error says why).
	EvResumeChanged EventType = "resume_changed"
	// EvGoalChanged carries the conversation's goal whole (goal.go):
	// Event.Goal, absent once it is removed, and Event.GoalReason why it
	// changed: "set", "round", "round_ended", "judged", "paused", "resumed",
	// "edited", "cleared" or "failed".
	EvGoalChanged EventType = "goal_changed"
	// EvReview is the progress of one round of the optional review at the end
	// of a run: Event.Review says which round, that it started, and how it
	// ended. A round can take a minute, and nothing else is published while it
	// runs.
	EvReview EventType = "review"
	// EvCodeReview is a review of the conversation's changes the person asked
	// for (code_review.go): Event.CodeReview is the review as it stands, sent
	// whenever it changes — queued, running, its findings, a finding dismissed
	// or sent back. Not the review at a run's finish, which is EvReview.
	EvCodeReview EventType = "code_review"
	// EvImagesRetired says the request about to be sent stopped carrying a
	// batch of older images as pixels: Event.ImagesRetired names them and says
	// why. It arrives after the turn_start of the turn it belongs to and before
	// that turn's first token. The images are still in the transcript and still
	// on disk; only what the model is sent changed.
	EvImagesRetired EventType = "images_retired"
	EvError         EventType = "error"
	EvInboxUpdated  EventType = "inbox_updated"

	// Group conversations (web/rooms.go). EvRoomChanged says membership, name
	// or a member-taken action changed, carrying who did what; EvPresence
	// carries the accounts currently watching the conversation.
	EvRoomChanged EventType = "room_changed"
	EvPresence    EventType = "presence"
	// EvRoomMessage carries one room-log line (room_log.go): a member's chat
	// message, a system line, an Agent answer marker, or a recall replacing
	// an earlier line with the same id.
	EvRoomMessage EventType = "room_message"

	// The gate publishes these itself rather than through the loop's event
	// channel, because the loop only consumes a verdict and knows nothing about
	// approval as a concept.
	//
	// One consequence clients must handle: a gate_request can arrive *before* the
	// assistant `message` that requested the call. The loop emits that message and
	// then enters the gate from its own goroutine, so the two publishes race over
	// the Hub lock. A snapshot is always self-consistent; a live stream is not
	// ordered across those two paths.
	// EvAssistantWork tells viewers of the Router and its worker sessions to
	// refresh the Agent's work, including pending questions and workflow actions.
	// This invalidation carries no work data and is not replayed.
	EvAssistantWork EventType = "assistant_work"

	EvGateRequest  EventType = "gate_request"
	EvGateDeadline EventType = "gate_deadline"
	EvGateResolved EventType = "gate_resolved"
	EvGateAuto     EventType = "gate_auto"
	// EvGateRefused: the policy refused a call without asking anyone (plan
	// mode, rule "plan"; a saved deny rule, rule "rule:deny"). Carries
	// call_id, name, rule and reason.
	EvGateRefused EventType = "gate_refused"

	EvUserInputRequest  EventType = "user_input_request"
	EvUserInputResolved EventType = "user_input_resolved"

	EvPolicyChanged       EventType = "policy_changed"
	EvPolicyReverted      EventType = "policy_reverted"
	EvModelChanged        EventType = "model_changed"
	EvModelConfigPending  EventType = "model_config_pending"
	EvToolConfig          EventType = "tool_config"
	EvWebServiceChanged   EventType = "web_service_changed"
	EvCapabilitiesChanged EventType = "capabilities_changed"

	// EvRewound tells subscribers the session was rewound to an earlier
	// message: everything they hold past that point describes a branch that
	// no longer exists, and only a fresh snapshot rebuilds the truth.
	EvRewound EventType = "rewound"
	// EvTurnFiles: a turn's file changes were taken back (undone) or put back
	// (turn_undo.go). Carries message_id, the user message that opened the
	// turn, undone, and restorable when they can still be put back.
	EvTurnFiles   EventType = "turn_files"
	EvTurnChanges EventType = "turn_changes"

	// EvSubagentStart, EvSubagentFrame and EvSubagentEnd track one backgrounded
	// delegation. They are web's own rather than the loop's because a background
	// task belongs to the session, not to any run: the run that dispatched it is
	// usually long gone by the time it finishes, so its progress cannot travel a
	// run's event channel the way a synchronous subagent's does.
	EvSubagentStart EventType = "subagent_start"
	EvSubagentFrame EventType = "subagent_frame"
	EvSubagentEnd   EventType = "subagent_end"

	EvShellTaskStart  EventType = "shell_task_start"
	EvShellTaskOutput EventType = "shell_task_output"
	EvShellTaskEnd    EventType = "shell_task_end"

	// EvCompacted appends a durable checkpoint marker. Model context moved to the
	// checkpoint; the visible transcript remains intact, so this is not a rewind.
	EvCompacted EventType = "compacted"

	// EvCompactStart and EvCompactEnd bracket one compaction, whether the
	// threshold started it or a person did; Event.Compact describes it. They
	// exist because a compaction holds a model call that can take a minute, and
	// with automatic compaction on by default it happens to a message somebody
	// has just sent: between the two events the session is neither idle nor
	// running, and a page that shows nothing looks hung.
	//
	// Every start is followed by exactly one end, on success, on failure and on
	// cancellation alike. A successful compaction publishes compacted between
	// the two. Both are logged, like the start and end of a background task: a
	// reconnecting page must not be left holding a start whose end it missed.
	// A page that connects in between finds the same description in the
	// snapshot (Snapshot.Compacting).
	EvCompactStart EventType = "compact_start"
	EvCompactEnd   EventType = "compact_end"

	// EvFollowups carries the generated follow-up suggestion chips for the run
	// that just ended. It is web's own for the same reason the subagent_* events
	// are: the generation happens off the run's event channel, after the run is
	// over, from a goroutine the loop knows nothing about. It can also arrive
	// well after run_end — it is produced by a model call that starts only once
	// the answer is complete, which is the whole point: suggesting a next step
	// must never delay the answer it builds on.
	EvFollowups EventType = "followups"

	// EvRecap carries the one line about what happened while nobody was
	// watching (recap.go), written by a model call of its own after the run
	// it describes — like followups, off the run's event channel and possibly
	// well after run_end. With Recap set it is the line; without, the line is
	// gone: someone has read it (the recap_seen control action). The next
	// run's start takes it away too, without an event of its own — run_start
	// is the event, and every reader drops the line on it.
	EvRecap EventType = "recap"

	// EvAttachmentUploaded announces a file landing in the session's uploads/
	// through the upload endpoint — before and regardless of any message ever
	// carrying it. It is what makes an upload visible to every attached pane
	// the moment it happens: the file tree refreshes, the session-files list
	// counts it. Logged, so a stream resuming with ?from= still hears of it;
	// a fresh snapshot never replays it, which is what the GET endpoint is for.
	EvAttachmentUploaded EventType = "attachment_uploaded"
	EvBrowserDownloads   EventType = "browser_downloads"
	EvShortcutsChanged   EventType = "shortcuts_changed"

	// EvImageDescribeStart and EvImageDescribeEnd track the vision helper's
	// bootstrap description of one attached image, for conversation models
	// that cannot see images. Web's own on two counts: the helper is not the
	// loop, and the work runs before the first turn — dressing it as a tool
	// call would forge a tool_use block the transcript never had. The pair is
	// logged like subagent start/end: a reconnecting pane replays the start
	// and shows the step still in flight.
	EvImageDescribeStart EventType = "image_describe_start"
	EvImageDescribeEnd   EventType = "image_describe_end"
)

// logged reports whether an event goes into the replay log.
//
// Only semantic events do. The incremental kinds are fanned out live so the
// typing effect is not lost, but they are folded into the live state instead of
// being stored: a reconnecting browser wants the current text, not a replay of
// the typing. That is what keeps memory proportional to the transcript rather
// than to the token count — and, for tool_args and tool_partial, to the
// transcript rather than to how much a model streamed or a command printed.
func logged(t EventType) bool {
	switch t {
	case EvToken, EvThinking, EvToolArgs, EvToolPartial, EvSnapshot, EvRewound, EvCompacted, EvSubagentFrame, EvShellTaskOutput, EvPresence, EvAssistantWork:
		// EvPresence is current state, which the snapshot carries; replaying
		// who was watching an hour ago would only mislead.
		// EvRewound joins the unlogged kinds: it is a control signal, not
		// history, and a reconnecting client already gets the post-rewind
		// truth from the snapshot the cleared log forces it to take.
		//
		// EvSubagentFrame is progress, same class as tool_partial: folded into
		// the hub's background-task state, which the snapshot serves. The start
		// and end of a task stay logged — they are state transitions a replaying
		// client must not miss.
		return false
	}
	return true
}

// CompactRun is one compaction as an interface sees it: in flight on
// compact_start and in the snapshot, finished on compact_end.
//
// It says nothing about the checkpoint a successful compaction leaves in the
// transcript — that is session.CompactionView, on the compacted event. This is
// the activity, so that it can be shown while it happens and explained when it
// fails; a failed compaction leaves no checkpoint to hang an explanation on.
type CompactRun struct {
	// Auto is true when the threshold started it and false when a person asked
	// for it.
	Auto bool `json:"auto"`
	// Idle is true when the threshold started it in the gap after a run, with
	// nobody waiting, rather than at the top of the run a message started. An
	// interface shows the two the same way; the difference is that a message
	// sent during this one is not lost or refused, it starts when this ends.
	Idle bool `json:"idle,omitempty"`
	// StartedAt is Unix milliseconds. FinishedAt is set on compact_end only.
	StartedAt  int64 `json:"started_at"`
	FinishedAt int64 `json:"finished_at,omitempty"`
	// BeforeTokens is the estimated size of the conversation going in, the same
	// estimate a checkpoint records: messages only.
	BeforeTokens int64 `json:"before_tokens,omitempty"`
	// PromptTokens is the estimated size of the whole prompt going in — the
	// conversation plus the system prompt and the tool declarations — and
	// Threshold is the size that armed an automatic compaction. These two are
	// the pair to show together: BeforeTokens leaves out the fixed part of
	// every request, so it can be a third of a threshold that was crossed.
	// Threshold is absent on a compaction a person asked for.
	PromptTokens int64 `json:"prompt_tokens,omitempty"`
	Threshold    int64 `json:"threshold,omitempty"`

	// The rest is compact_end's.
	//
	// OK reports that the context was replaced. AfterTokens is its estimated
	// size afterwards.
	OK          bool  `json:"ok,omitempty"`
	AfterTokens int64 `json:"after_tokens,omitempty"`
	// OmittedTurns is how many of the oldest turns the summary was written
	// without, because the whole transcript was too large to summarise at once.
	// It can be set on a failure too: that is how far the retries got.
	OmittedTurns int `json:"omitted_turns,omitempty"`
	// SummaryForm and DiscardedReplies are set on compact_end only while the
	// trial form of the summarising call is switched on (-experiment
	// summary-prefix): which form produced the summary ("prefix", or
	// "transcript" when the trial form was given up), and how many replies were
	// thrown away for not being one. Absent otherwise.
	SummaryForm      string `json:"summary_form,omitempty"`
	DiscardedReplies int    `json:"discarded_replies,omitempty"`
	// Reason says why nothing was replaced, as one of the CompactFailed*
	// identifiers, for an interface to put into words. Error is the underlying
	// message, for the cases an identifier is too coarse for.
	Reason string `json:"reason,omitempty"`
	Error  string `json:"error,omitempty"`
}

// The reasons a compaction ends without replacing the context
// (CompactRun.Reason). Identifiers rather than sentences because an interface
// localises them, and because most of them are not failures a person has to
// act on: "nothing to compact" and "would not be smaller" mean the conversation
// was left alone on purpose.
const (
	// CompactFailedNothing: the conversation is one message or less.
	CompactFailedNothing = "nothing_to_compact"
	// CompactFailedNotSmaller: the summary would not have been smaller than
	// what it replaced — usually a long pasted opening message, which is kept
	// verbatim on purpose.
	CompactFailedNotSmaller = "not_smaller"
	// CompactFailedTooLarge: the provider refused the summarising call as too
	// large, and leaving out the oldest turns did not make it fit.
	CompactFailedTooLarge = "too_large"
	// CompactFailedEmpty and CompactFailedIncomplete: the model answered with
	// nothing, or its answer was cut off.
	CompactFailedEmpty      = "empty_summary"
	CompactFailedIncomplete = "incomplete_summary"
	// CompactFailedCancelled: stopped by a person or by the session closing.
	// CompactFailedTimeout: the summarising call ran out of time.
	CompactFailedCancelled = "cancelled"
	CompactFailedTimeout   = "timeout"
	// CompactFailedChanged: the conversation changed while it was being
	// summarised, so the summary was not applied.
	CompactFailedChanged = "conversation_changed"
	// CompactFailedOther: anything else — the provider, the network, the disk.
	// Error has the detail.
	CompactFailedOther = "failed"
)

// Event is one SSE frame. It is a flat union rather than a nested `data` object
// so that each field has a name and a type in exactly one place; the cost is a
// wide struct, the benefit is that no consumer has to guess a payload shape.
type Event struct {
	WebService json.RawMessage `json:"web_service,omitempty"`
	ToolConfig *studioToolSync `json:"tool_config,omitempty"`
	// A scoped invalidation only: clients reread the authenticated shortcut API.
	ShortcutAgentID  string `json:"shortcut_agent_id,omitempty"`
	ShortcutRevision int64  `json:"shortcut_revision,omitempty"`
	ShortcutID       string `json:"shortcut_id,omitempty"`

	// AssistantAgentID names the Agent whose assistant work changed
	// (assistant_work, assistant_push.go): clients reread its status.
	AssistantAgentID string `json:"assistant_agent_id,omitempty"`

	// Office reveal events contain public document identity only. Editor
	// capabilities and configuration are fetched by the authenticated UI.
	OfficeDocumentSessionID string                  `json:"document_session_id,omitempty"`
	OfficeConversationID    string                  `json:"conversation_id,omitempty"`
	OfficePath              string                  `json:"path,omitempty"`
	OfficeFileType          string                  `json:"file_type,omitempty"`
	Seq                     int64                   `json:"seq"`
	Type                    EventType               `json:"type"`
	TS                      int64                   `json:"ts"`
	Compaction              *session.CompactionView `json:"compaction,omitempty"`
	// Compact rides on compact_start and compact_end: the compaction that just
	// began, or how the one that began ended.
	Compact *CompactRun `json:"compact,omitempty"`
	// ContextPrompt is the model-facing transcript used for context accounting,
	// not the complete user-visible history. Present after a compaction.
	ContextPrompt *ContextPrompt `json:"context_prompt,omitempty"`

	// Run lifecycle.
	DiveTiming         *session.DiveTiming `json:"dive_timing,omitempty"` // run_end, also on the initiating user message
	RunID              string              `json:"run_id,omitempty"`
	Model              string              `json:"model,omitempty"`
	Provider           string              `json:"provider,omitempty"`
	ContextWindow      int                 `json:"context_window,omitempty"`
	WorkingWindow      int                 `json:"working_window,omitempty"`
	ModelConfigPending bool                `json:"model_config_pending,omitempty"`
	// Model commits carry explicit zero values to clear disabled thresholds.
	ClearTrigger   *int64 `json:"clear_trigger,omitempty"`
	OverheadTokens *int64 `json:"overhead_tokens,omitempty"`
	// OverheadBreakdown itemizes OverheadTokens and travels with it: on
	// model_changed, and on turn_start when the tool view changed the figure.
	OverheadBreakdown []agent.OverheadPart `json:"overhead_breakdown,omitempty"`
	Turn              int                  `json:"turn,omitempty"`
	// ContextEdit rides on turn_start when this turn's prompt had old tool results
	// cleared from it. Present only on the turns that cleared something, so it is the
	// explanation for a context gauge that just dropped rather than a per-turn field.
	ContextEdit  *agent.ContextEdit      `json:"context_edit,omitempty"`
	AnswerReview *llm.AnswerReviewStatus `json:"answer_review,omitempty"`

	// Messages and streaming. MessageID is filled in by the Hub, which owns the
	// numbering, so publishers never have to track it.
	TurnChangePartial bool        `json:"turn_change_partial,omitempty"`
	TurnChangeCount   *int        `json:"turn_change_count,omitempty"`
	MessageID         string      `json:"message_id,omitempty"`
	Role              string      `json:"role,omitempty"`
	Text              string      `json:"text,omitempty"`
	Content           []llm.Block `json:"content,omitempty"`
	// ClientID echoes the client-generated id a POST /messages body may carry,
	// on EvUserMessage only: an optimistic client matches its placeholder
	// bubble to the settled event by it, instead of waiting out a reload.
	// Deliberately absent from the transcript — it reconciles a live fold,
	// nothing more.
	ClientID string `json:"client_id,omitempty"`
	// Author is who wrote a user message in a group conversation; on
	// run_start it names the run's driver.
	Author *llm.Author `json:"author,omitempty"`
	// RoomEvent rides on room_changed; Present on presence.
	RoomEvent   *RoomEvent    `json:"room_event,omitempty"`
	Present     []string      `json:"present,omitempty"`
	RoomEntry   *RoomLogEntry `json:"room_entry,omitempty"`
	InboxID     string        `json:"inbox_id,omitempty"`
	InputLayout string        `json:"input_layout,omitempty"`
	Steering    bool          `json:"steering,omitempty"`
	Retry       bool          `json:"retry,omitempty"`
	// MessageOrigin rides on user_message: whose the message is, where the
	// host has said (llm.Message.Origin, wire.Event.MessageOrigin). The fold
	// keeps it as the message's Origin; the name differs here because Origin
	// on an event is already the subagent a gated call came from.
	MessageOrigin llm.Origin `json:"message_origin,omitempty"`
	// Undone and Restorable ride on turn_files, where MessageID is set by the
	// publisher: the user message whose turn it was.
	Undone     bool       `json:"undone,omitempty"`
	Restorable bool       `json:"restorable,omitempty"`
	Item       *InboxItem `json:"item,omitempty"`
	// Chips ride on EvFollowups, where MessageID names the assistant message the
	// suggestions build on. Only Title and Prompt are ever set — a chip's one
	// action is putting its prompt in the composer. The cards share
	// skills.StarterCard's wire shape so client and server speak of one type.
	Chips []skills.StarterCard `json:"chips,omitempty"`
	// NextStep rides on EvFollowups with Chips: the index of the one chip the
	// composer may offer as the person's next message, to be filled in with a
	// key. Absent, the composer offers none of them — the row of chips is
	// still shown, where a chip is read before it is clicked. The server
	// decides because it has the whole record: see followups_next.go.
	NextStep *int `json:"next_step,omitempty"`
	// Recap rides on EvRecap: the line, or absent when it has been read.
	Recap *Recap `json:"recap,omitempty"`

	// Tool calls. CallID is the identity that ties tool_start, tool_end and any
	// gate traffic together; the browser files everything by it, which is why
	// out-of-order completion in a parallel batch needs no special handling.
	CallID         string          `json:"call_id,omitempty"`
	Name           string          `json:"name,omitempty"`
	Args           json.RawMessage `json:"args,omitempty"`
	PreviewAdded   *int            `json:"preview_added,omitempty"`
	PreviewRemoved *int            `json:"preview_removed,omitempty"`
	// WritePreview rides on a tool_args of a write replacing a file, when the
	// comparison with that file was made again (incoming_stats.go).
	WritePreview *WritePreview `json:"write_preview,omitempty"`
	IsError      bool          `json:"is_error,omitempty"`
	// Details is a tool's structured payload (tools.EditDetails and friends). It
	// never enters the conversation, which is why the diff can be full length
	// here while the model only ever sees the truncated text.
	Details any `json:"details,omitempty"`
	// Source is the citation stamp on EvToolEnd, absent when citations are off.
	// The client resolves an answer's [n](#cite:Sx) anchors against these.
	Source *agent.Source `json:"source,omitempty"`
	// DurationMS is how long the call took, on EvToolEnd. The Hub fills it in
	// from the pending tool's start stamp — publishers don't track time.
	DurationMS int64 `json:"duration_ms,omitempty"`

	// Frame is one structured progress event from a tool that reports them, on
	// EvToolPartial. Today only a subagent, whose child emits this same contract one
	// level down, so the browser renders a delegated run with the code it already has.
	Frame json.RawMessage `json:"frame,omitempty"`

	// TaskID identifies a background delegation on the subagent_* events. It is the
	// child spec's id — the same value the dispatching call's Details carry — so the
	// browser can join a running task to the card the call opened.
	TaskID string `json:"task_id,omitempty"`
	// ShellTask carries a bounded snapshot, including its output tail. Output
	// events are live-only; the Hub retains their latest state for reconnects.
	ShellTask *tools.ShellJobRecord `json:"shell_task,omitempty"`

	// Frames rides on EvSubagentEnd: the task's capped frame list, filled in by
	// the hub at completion. A client that missed frames (they are never in the
	// replay log) heals its card from this copy instead of showing a truncated
	// run forever; a client that saw them all ignores it.
	Frames []json.RawMessage `json:"frames,omitempty"`

	// Approval gate. Deadline is absolute epoch milliseconds, never a duration:
	// a client that reloads has to be able to recompute the remaining time, and
	// a countdown that started on the server cannot survive that.
	GateID      string   `json:"gate_id,omitempty"`
	Deadline    int64    `json:"deadline,omitempty"`
	Frozen      *bool    `json:"frozen,omitempty"`
	RemainingMS int64    `json:"remaining_ms,omitempty"`
	Danger      []string `json:"danger,omitempty"`
	Allow       bool     `json:"allow,omitempty"`
	Reason      string   `json:"reason,omitempty"`
	// Origin names the subagent a gated call came from, empty for the session's
	// own calls. Published because a background subagent's approval can outlive
	// every run: the hub needs to know which pending gates a run's end may not
	// clear, and the card needs to say whose command it is.
	Origin string `json:"origin,omitempty"`
	// By records who decided: user, timeout, cancel, or rule:<name>.
	By   string `json:"by,omitempty"`
	Rule string `json:"rule,omitempty"`
	// RuleOptions are the allow rules a gate_request's card may offer to
	// save (policy_rules.go); absent when none may be saved.
	RuleOptions []RuleOption `json:"rule_options,omitempty"`
	// DenyOptions are the "always deny" rules a gate_request's card may
	// offer to save with a refusal (denyOptions); absent when none may be.
	DenyOptions []RuleOption `json:"deny_options,omitempty"`
	// AskRule is the saved "always ask" rule, as its label, that brought a
	// gate_request's card up; such a card offers no rule to save. AskGroup
	// is the rule group it is in, and AskGroupName that group's name when a
	// person gave it one (rule_groups.go).
	AskRule      string `json:"ask_rule,omitempty"`
	AskGroup     string `json:"ask_group,omitempty"`
	AskGroupName string `json:"ask_group_name,omitempty"`
	// Outbound are the parts of a gate_request's command that send something
	// out of the machine (git push, an upload), as written.
	Outbound []string `json:"outbound,omitempty"`
	// External is on a gate_request raised because the conversation has read
	// content from outside it (external_input.go): which kind of step it is,
	// and for an address nobody gave, its host.
	External *ExternalAsk `json:"external,omitempty"`
	// SavedRule is the rule a policy_changed event saved.
	SavedRule *SavedRule `json:"saved_rule,omitempty"`

	UserInput  *PendingUserInput    `json:"user_input,omitempty"`
	Resolution *UserInputResolution `json:"user_input_resolution,omitempty"`

	// Policy.
	Policy *PolicyState `json:"policy,omitempty"`
	From   string       `json:"from,omitempty"`
	To     string       `json:"to,omitempty"`

	// Retry: a model request is being made again. Two sources share the frame:
	// the model client's OnRetry hook, for a request that had shown nothing yet,
	// and the loop, for a reply it discarded after a cut-off (agent.EventRetry).
	// Attempt is the 1-based number of the try that just failed, Max how many
	// retries are allowed in all, DelayMS the wait before the next one, and
	// Reason (above) the failure in the provider's or the transport's words.
	Attempt int   `json:"attempt,omitempty"`
	Max     int   `json:"max,omitempty"`
	DelayMS int64 `json:"delay_ms,omitempty"`
	// ImagesRetired is the payload of an images_retired event: the images (by
	// workspace path, with the tool call each came from), the bound that was
	// crossed ("count" or "bytes"), how many images and bytes the request still
	// carries as pixels, how many are retired in all, and the bounds in force.
	ImagesRetired *agent.ImageRetirement `json:"images_retired,omitempty"`
	// Review is the payload of a review event (agent.FinishReview).
	Review *agent.FinishReview `json:"review,omitempty"`
	// CodeReview is the payload of a code_review event.
	CodeReview *CodeReview `json:"code_review,omitempty"`

	// RetryKind is what is being recovered from (llm.RetryKind), so a page can
	// choose its sentence without parsing Reason. "connect", "status", "stream"
	// and "stalled" are a request that failed before any output: "retrying,
	// attempt N, in D". "interrupted", "provider_error" and "repetition" are a
	// reply that was cut off after output had been shown and has been
	// discarded: "the reply was interrupted, asking again".
	RetryKind string `json:"retry_kind,omitempty"`
	// HTTPStatus is the provider's status when RetryKind is "status" (429, 503,
	// 529 and so on), absent otherwise.
	HTTPStatus int `json:"http_status,omitempty"`
	// ServerDelay marks a wait the provider asked for with Retry-After, as
	// opposed to this side's own backoff.
	ServerDelay bool `json:"server_delay,omitempty"`
	// Unconfirmed is set on run_end: how many calls this run had refused
	// because nobody was there to confirm them (a run nobody is in, where
	// cards expire; WebGate.Attend). Such a run's result is not "done".
	Unconfirmed int `json:"unconfirmed,omitempty"`
	// Limit is set on run_end when the run stopped at a provider's limit:
	// which one, and when the provider said it resets (llm.LimitOf).
	Limit *RunLimit `json:"limit,omitempty"`
	// Resume and ResumeReason are a resume_changed event's (EvResumeChanged).
	Resume       *ResumePlan `json:"resume,omitempty"`
	ResumeReason string      `json:"resume_reason,omitempty"`
	// Goal and GoalReason are a goal_changed event's (EvGoalChanged).
	Goal       *Goal  `json:"goal,omitempty"`
	GoalReason string `json:"goal_reason,omitempty"`
	// SkippedBy is set on the retry frame that follows a wait cut short with
	// the retry_now control action: who asked, "user". DelayMS is then 0 and
	// the rest is the wait's own, server_delay included, so a page can say
	// that the provider's wait was not kept at the person's request. No retry
	// is spent on it: the next attempt is the one the wait was for.
	SkippedBy string `json:"skipped_by,omitempty"`

	// Run end.
	StopReason string `json:"stop_reason,omitempty"`
	// EndReason is why the run ended, in the harness's own vocabulary rather than
	// the provider's — the only field that can say "turn_limit" or "stagnation".
	// Defined in agent/endreason.go and carried here unchanged, so the browser and a
	// script reading the JSONL stream cannot disagree about what ended a run.
	EndReason string `json:"end_reason,omitempty"`
	// AbortReason is set on a run_end whose end_reason is "aborted" because this
	// server stopped the run itself, and says which of its limits did: "idle"
	// (nothing happened for the run idle timeout while nobody was being waited
	// on) or "time_limit" (the run reached its ceiling). Absent when a person
	// stopped it. Error carries the same thing as a sentence; this is the form a
	// page can word in its own language. See run_watch.go.
	AbortReason string     `json:"abort_reason,omitempty"`
	Usage       *llm.Usage `json:"usage,omitempty"`
	// Call is set on a settled assistant message: the model call that produced
	// it — time to first token, total time and that call's own usage.
	Call  *llm.CallStats `json:"call,omitempty"`
	Error string         `json:"error,omitempty"`
	// Undelivered lists steering messages the run accepted but never passed to the
	// model. A client should offer the text back rather than let it disappear.
	Undelivered []string `json:"undelivered,omitempty"`

	Snapshot *Snapshot `json:"snapshot,omitempty"`

	// Attachment rides on EvAttachmentUploaded: the saved upload's metadata, in
	// the same shape the upload endpoint returned, so a pane files it without a
	// second request.
	Attachment       *AttachmentMeta            `json:"attachment,omitempty"`
	BrowserDownloads *nativeBrowserDownloadList `json:"browser_downloads,omitempty"`

	// ImageRef/ImageName name the image on the image_describe_* events.
	// ImageRef doubles as the identity tying a start to its end — one run
	// never has two in-flight descriptions for the same ref. The end carries
	// the description in Text, or the failure in Error, and DurationMS filled
	// in by the publisher (the Hub only computes durations for tool calls).
	ImageRef  string `json:"image_ref,omitempty"`
	ImageName string `json:"image_name,omitempty"`

	// Lent rides on lent_waiting and lent_settled (room_lend.go).
	Lent *LentWait `json:"lent,omitempty"`
}

// Message is a settled conversation entry as the browser sees it.
//
// tool_result blocks are deliberately absent: they are keyed out into
// Snapshot.Results so that live rendering and replayed history have the same
// shape. Without that split, a session loaded from JSONL would arrive with
// results inline while a live one gets them as events.
type Message struct {
	DiveTiming        *session.DiveTiming     `json:"dive_timing,omitempty"`
	TurnChangePartial bool                    `json:"turn_change_partial,omitempty"`
	TurnChangeCount   *int                    `json:"turn_change_count,omitempty"`
	AnswerReview      *llm.AnswerReviewStatus `json:"answer_review,omitempty"`
	ID                string                  `json:"id"`
	Role              string                  `json:"role"`
	Content           []llm.Block             `json:"content"`
	InboxID           string                  `json:"inbox_id,omitempty"`
	RunID             string                  `json:"run_id,omitempty"`
	InputLayout       string                  `json:"input_layout,omitempty"`
	Steering          bool                    `json:"steering,omitempty"`
	Retry             bool                    `json:"retry,omitempty"`
	// Origin is whose a user message is, where the host has said
	// (llm.Message.Origin): "loop" for one of the loop's notices, "person" for
	// what a person sent, absent on a message from before the mark and on
	// what the host delivered without classifying. Everything here that asks
	// "is this a notice" asks the message first (wireNotice).
	Origin llm.Origin `json:"origin,omitempty"`
	// Undone marks a user message whose turn's file changes were taken back
	// (turn_undo.go); Restorable, the one whose changes can still be put back.
	Undone     bool        `json:"undone,omitempty"`
	Restorable bool        `json:"restorable,omitempty"`
	Author     *llm.Author `json:"author,omitempty"`
	// TS is when the message was recorded, epoch ms. Zero for a message from a
	// session file old enough to predate it being threaded through.
	TS int64 `json:"ts,omitempty"`
	// Call is the model call that produced an assistant message (time to first
	// token, total time, that call's usage); absent on transcripts written
	// before it was recorded.
	Call *llm.CallStats `json:"call,omitempty"`
}

// ToolResult is one finished call, filed by call id.
type ToolResult struct {
	CallID  string `json:"call_id"`
	Name    string `json:"name,omitempty"`
	Text    string `json:"text"`
	IsError bool   `json:"is_error,omitempty"`
	Details any    `json:"details,omitempty"`
	// Source is the call's citation stamp, so a reloaded session resolves the
	// labels its answers cite exactly the way the live stream does.
	Source *agent.Source `json:"source,omitempty"`
	// DurationMS is how long the call took. Live, it is computed from the
	// pending tool's start; replayed, it comes off the persisted block.
	DurationMS int64 `json:"duration_ms,omitempty"`
}

// PendingTool is a call that has started and not yet finished.
type PendingTool struct {
	CallID    string          `json:"call_id"`
	Name      string          `json:"name"`
	Args      json.RawMessage `json:"args,omitempty"`
	StartedAt int64           `json:"started_at"`
	// Output is what the call has printed so far, for the tools that report it.
	//
	// Accumulated here rather than left to the client because it is the only way a
	// browser that reconnects mid-command sees anything: the fragments are not
	// logged, so there is nothing to replay. Bounded by maxPendingOutput.
	Output string `json:"output,omitempty"`
	// Frames are the structured progress events of a call that reports them — today
	// a subagent, whose child produces this same contract one level down. Kept here
	// for the same reason Output is: the fragments are not logged, so a browser that
	// reconnects mid-delegation would otherwise see an empty card.
	//
	// Bounded by maxPendingFrames, and by count rather than by bytes because these
	// are whole events: dropping the oldest loses one line of history, while cutting
	// bytes would hand the client half a frame it cannot parse.
	Frames []json.RawMessage `json:"frames,omitempty"`
}

// IncomingCall is a tool call whose arguments the model is still streaming in —
// before review, before tool_start. It is what lets the browser show a
// progressive preview card while a large write is being generated.
type IncomingCall struct {
	CallID string `json:"call_id"`
	Name   string `json:"name"`
	// Head and Tail are raw — still JSON-escaped — argument text: the path field
	// lives in the head, a line preview in the tail. The client does the lenient
	// display-unescaping; the server stays dumb. Both are bounded because this
	// copy goes into every snapshot.
	Head string `json:"head,omitempty"`
	Tail string `json:"tail,omitempty"`
	// Bytes is the total fragment bytes seen, so the card can report progress
	// beyond what Head and Tail keep.
	Bytes int `json:"bytes"`
	// Lines counts content newlines seen so far (the two-character `\n` escape
	// in the raw arguments), so the UI can show a live +N next to the path.
	Lines          int `json:"lines"`
	PreviewAdded   int `json:"preview_added"`
	PreviewRemoved int `json:"preview_removed"`
	// WritePreview is a write replacing a file, compared with that file so far;
	// absent for a new file, an edit, or before the file was read.
	WritePreview *WritePreview `json:"write_preview,omitempty"`
	// escPending is the cross-fragment carry: a fragment may end with the lone
	// backslash of an escape whose second char arrives in the next one. It is
	// process-local state, never serialized.
	escPending bool
	raw        string
	statAt     int64
	// base is the text the write replaces, once read (Hub.SetPreimage);
	// baseAsked says it was asked for. previewChanged says WritePreview
	// changed since the last event carried it.
	base           *string
	baseAsked      bool
	previewChanged bool
	TS             int64 `json:"ts,omitempty"`
}

// WritePreview is a write that replaces a file, compared with that file while
// its arguments are still arriving (diff.Streaming): the page draws the change
// being made instead of the whole file typed out from its first line.
type WritePreview struct {
	// Base is how many lines the file being replaced has.
	Base int `json:"base"`
	// Reached is how many lines of the new text are complete.
	Reached int `json:"reached"`
	// Diff is the changes so far in the finished diff's format (diff.Display);
	// Earlier rows of it were let go above. Empty while nothing has changed.
	Diff    string `json:"diff,omitempty"`
	Earlier int    `json:"earlier,omitempty"`
	// Over: the new text is too far from the file to compare as it arrives.
	Over bool `json:"over,omitempty"`
}

// PendingGate is an approval still waiting on a human.
type PendingGate struct {
	GateID      string          `json:"gate_id"`
	CallID      string          `json:"call_id"`
	Tool        string          `json:"tool"`
	Args        json.RawMessage `json:"args,omitempty"`
	Deadline    int64           `json:"deadline"`
	Frozen      bool            `json:"frozen,omitempty"`
	RemainingMS int64           `json:"remaining_ms,omitempty"`
	Danger      []string        `json:"danger,omitempty"`
	// Origin names the subagent the call came from. Such a gate outlives runs —
	// a background task asks whenever it asks — so EvRunEnd keeps these while
	// clearing the session's own.
	Origin string `json:"origin,omitempty"`
	// RuleOptions are the allow rules the card may offer to save.
	RuleOptions []RuleOption `json:"rule_options,omitempty"`
	// DenyOptions are the "always deny" rules it may offer with a refusal.
	DenyOptions []RuleOption `json:"deny_options,omitempty"`
	// AskRule is the saved "always ask" rule that brought the card up, and
	// AskGroup, AskGroupName the rule group it is in.
	AskRule      string `json:"ask_rule,omitempty"`
	AskGroup     string `json:"ask_group,omitempty"`
	AskGroupName string `json:"ask_group_name,omitempty"`
	// Outbound are the parts of the command that send something out.
	Outbound []string `json:"outbound,omitempty"`
	// External says the card was raised because the conversation has read
	// outside content, and for which kind of step.
	External *ExternalAsk `json:"external,omitempty"`
}

// BgTaskLive is one backgrounded delegation as the hub knows it: what it is,
// how far it has got, and — once finished — how it went. Kept outside Live
// precisely because Live is cleared at every run's end and a background task
// is defined by outliving that.
type BgTaskLive struct {
	TaskID string `json:"task_id"`
	Mode   string `json:"mode"`
	// Task is the delegated brief, clipped at publish time. It is what a card
	// or task list shows instead of making the client dig out the dispatching
	// call's arguments.
	Task      string            `json:"task"`
	Status    string            `json:"status"` // "running", "done" or "failed"
	StartedAt int64             `json:"started_at"`
	Frames    []json.RawMessage `json:"frames,omitempty"`
	// Details is the settled SubagentDetails — turns, tokens, transcript,
	// commit — present once Status leaves "running".
	Details    any    `json:"details,omitempty"`
	Error      string `json:"error,omitempty"`
	DurationMS int64  `json:"duration_ms,omitempty"`
}

// Live is everything in flight: partial text, unfinished calls, undecided
// gates. It is the part of a snapshot that cannot be read back from the session
// file.
type Live struct {
	RunID     string `json:"run_id,omitempty"`
	Active    bool   `json:"active"`
	Turn      int    `json:"turn,omitempty"`
	MessageID string `json:"message_id,omitempty"`
	Thinking  string `json:"thinking,omitempty"`
	Text      string `json:"text,omitempty"`
	// The slices are non-nil in JSON so clients can index them without a guard.
	PendingTools      []PendingTool      `json:"pending_tools"`
	PendingGates      []PendingGate      `json:"pending_gates"`
	PendingUserInputs []PendingUserInput `json:"pending_user_inputs"`
	// Incoming holds calls whose arguments are still streaming in, ordered by
	// arrival. Entries leave when their tool_start (or tool_end) arrives.
	Incoming []IncomingCall `json:"incoming"`
}

func (l Live) clone() Live {
	out := l
	out.PendingTools = append([]PendingTool(nil), l.PendingTools...)
	out.PendingGates = append([]PendingGate(nil), l.PendingGates...)
	out.PendingUserInputs = make([]PendingUserInput, len(l.PendingUserInputs))
	for i, request := range l.PendingUserInputs {
		out.PendingUserInputs[i] = *clonePendingUserInputPtr(request)
	}
	out.Incoming = append([]IncomingCall(nil), l.Incoming...)
	if out.PendingTools == nil {
		out.PendingTools = []PendingTool{}
	}
	if out.PendingGates == nil {
		out.PendingGates = []PendingGate{}
	}
	if out.PendingUserInputs == nil {
		out.PendingUserInputs = []PendingUserInput{}
	}
	if out.Incoming == nil {
		out.Incoming = []IncomingCall{}
	}
	return out
}

// RunInfo tells a fresh client whether it may send a prompt, and what it is
// talking to.
type RunInfo struct {
	Active   bool   `json:"active"`
	RunID    string `json:"run_id,omitempty"`
	Model    string `json:"model,omitempty"`
	Provider string `json:"provider,omitempty"`
	// Latest terminal status in this live Hub. Snapshots must retain an
	// unfinished-run notice when the client reconnects after run_end.
	EndReason string `json:"end_reason,omitempty"`
	Error     string `json:"error,omitempty"`
	// AbortReason is Event.AbortReason of that run_end, kept for the same reason.
	AbortReason string `json:"abort_reason,omitempty"`
	// Unconfirmed is Event.Unconfirmed of that run_end.
	Unconfirmed int `json:"unconfirmed,omitempty"`
	// Limit is Event.Limit of that run_end: the provider's limit the run
	// stopped at.
	Limit *RunLimit `json:"limit,omitempty"`
	// Resume is the conversation's "到点继续", while one is set: at that
	// time the server sends "继续" in it (resume_later.go).
	Resume *ResumePlan `json:"resume,omitempty"`
	// HTTPStatus is Event.HTTPStatus of that run_end: the provider's status
	// when it refused the request, so a page does not call a refusal a
	// connection problem.
	HTTPStatus int `json:"http_status,omitempty"`
	// ContextWindow comes from the model catalog. It travels with the session so
	// the client does not have to join a model id against /api/models, and so an
	// unknown model degrades to "no meter" rather than to a wrong one.
	ContextWindow      int  `json:"context_window,omitempty"`
	WorkingWindow      int  `json:"working_window,omitempty"`
	ModelConfigPending bool `json:"model_config_pending,omitempty"`
	// Driver is the member a group conversation's current run answers to: who
	// started it, or whoever steered it last. Only they and the room's owner
	// decide its approvals.
	Driver *llm.Author `json:"driver,omitempty"`
}

// meterWorkingWindow keeps unknown models without a meter, even though their
// reductions can use a configured or fallback working window.
func meterWorkingWindow(modelWindow, configured int) int {
	if modelWindow <= 0 {
		return 0
	}
	return agent.WorkingWindow(modelWindow, configured)
}

// RunLimit is a provider's limit a run stopped at.
type RunLimit struct {
	// Kind is llm.LimitKind: "usage" (a plan's 5-hour, weekly or monthly
	// allowance is used up; it comes back by itself), "balance" (the account
	// must pay first), "wait" (the provider asked to wait longer than a call
	// waits, without saying why).
	Kind string `json:"kind"`
	// ResumeAt is when the provider said the limit resets, Unix
	// milliseconds; absent when it did not say.
	ResumeAt int64 `json:"resume_at,omitempty"`
	// Fallback is the backup model the Agent's owner chose, when the
	// conversation switches to it and goes on at once (resume_later.go): a
	// model_changed and the run that goes on follow.
	Fallback string `json:"fallback,omitempty"`
}

// ResumePlan is a conversation's "到点继续": at At (Unix milliseconds) the
// server sends "继续" in it, as the person's retry, unless a person cancels
// it or a run starts first.
type ResumePlan struct {
	At int64 `json:"at"`
	// Kind is the limit it waits on (RunLimit.Kind).
	Kind string `json:"kind"`
}

// RoomEvent says what happened to a group conversation and who did it:
// member_added, member_removed, member_left, renamed, or stopped (a member
// stopped the run). Subject is the account acted on, when there is one.
type RoomEvent struct {
	Kind    string `json:"kind"`
	Actor   string `json:"actor"`
	Subject string `json:"subject,omitempty"`
	RoomID  string `json:"room_id,omitempty"`
}

// PolicyState is the gate configuration. It has to travel in the snapshot:
// policy lives on the server, so a reload must not make the auto-mode banner
// disappear while the gate is in fact still open.
type PolicyState struct {
	Mode string `json:"mode"`
	// RemainingTurns is only set for a turn-limited auto mode; zero means "no
	// limit applies".
	RemainingTurns int `json:"remaining_turns,omitempty"`
	// PlanReturn, in plan mode, is the mode leaving it goes back to unless
	// another is chosen.
	PlanReturn string `json:"plan_return,omitempty"`
	// External reports that the conversation has read content from outside
	// it: a web page, a search result, a page in the browser, an MCP
	// server's answer, what a command fetched (external_input.go). From then
	// on fetching an address nobody gave asks first, and so do commands in
	// auto mode.
	External bool `json:"external,omitempty"`
}

// Followups are the generated suggestion chips for the most recent assistant
// message that produced any, carried in the snapshot so a full-page reload
// recovers them without waiting for a replay of the event itself.
type Followups struct {
	MessageID string               `json:"message_id"`
	Chips     []skills.StarterCard `json:"chips"`
	// NextStep is Event.NextStep, kept so a reload offers the same chip.
	NextStep *int `json:"next_step,omitempty"`
}

// Recap is the one line about what a conversation did while nobody was
// watching it, and where it stopped. It is carried in the snapshot — which is
// where someone coming back finds it — and on EvRecap for a page that connected
// while it was being written.
type Recap struct {
	Text string `json:"text"`
	// MessageID names the assistant message the described stretch ends on.
	MessageID string `json:"message_id,omitempty"`
	// EndedAt is when the run it describes ended, unix ms.
	EndedAt int64 `json:"ended_at,omitempty"`
}

// ContextMessage contains only provider-conversation fields, not host-side
// citation checkpoints or review receipts from llm.Message.
type ContextMessage struct {
	Role    string      `json:"role"`
	Content []llm.Block `json:"content"`
}

// ContextPrompt is the model-facing transcript and its estimated composition.
// It is emitted for compacted sessions, where visible history is not the prompt.
type ContextPrompt struct {
	Composition session.Composition `json:"composition"`
	Messages    []ContextMessage    `json:"messages"`
}

func newContextPrompt(messages []llm.Message, overhead int64) *ContextPrompt {
	prompt := &ContextPrompt{Composition: session.Compose(messages, overhead), Messages: make([]ContextMessage, len(messages))}
	for i, message := range messages {
		prompt.Messages[i] = ContextMessage{Role: string(message.Role), Content: append([]llm.Block(nil), message.Content...)}
	}
	return prompt
}

func cloneContextPrompt(prompt *ContextPrompt) *ContextPrompt {
	if prompt == nil {
		return nil
	}
	out := *prompt
	out.Messages = append([]ContextMessage(nil), prompt.Messages...)
	for i := range out.Messages {
		out.Messages[i].Content = append([]llm.Block(nil), prompt.Messages[i].Content...)
	}
	if prompt.Composition.Tools != nil {
		out.Composition.Tools = make(map[string]int64, len(prompt.Composition.Tools))
		for name, tokens := range prompt.Composition.Tools {
			out.Composition.Tools[name] = tokens
		}
	}
	return &out
}

// Snapshot is the whole session state as of Seq.
type Snapshot struct {
	// StreamInstance distinguishes sequence counters across process/session
	// reconstructions. It is a replay cursor hint, never an access credential.
	StreamInstance string `json:"stream_instance"`

	// Present lists the accounts watching a group conversation right now.
	Present []string `json:"present,omitempty"`
	// RoomLog is the tail of a group conversation's room log; RoomSeq its
	// newest line, which a client sends back as its read position.
	RoomLog []RoomLogEntry `json:"room_log,omitempty"`
	RoomSeq int64          `json:"room_seq,omitempty"`
	// LentWaits are results of calls made with a member's own credentials,
	// held until that member shares them (room_lend.go): what and whose,
	// never the content.
	LentWaits []LentWait `json:"lent_waits,omitempty"`

	AnswerReview *llm.AnswerReviewStatus `json:"answer_review,omitempty"`
	Inbox        []InboxItem             `json:"inbox"`
	// Goal is the conversation's goal, when it has one (goal.go).
	Goal        *Goal                    `json:"goal,omitempty"`
	Seq         int64                    `json:"seq"`
	Messages    []Message                `json:"messages"`
	Compactions []session.CompactionView `json:"compactions,omitempty"`
	// Compacting describes the compaction in flight, and is absent when there
	// is none: what a page that connects between compact_start and compact_end
	// needs in order to show the same state as one that saw the start.
	Compacting    *CompactRun           `json:"compacting,omitempty"`
	ContextPrompt *ContextPrompt        `json:"context_prompt,omitempty"`
	Results       map[string]ToolResult `json:"results"`
	// Clipped lists what a lite snapshot shortened (snapshot_lite.go); absent
	// from a full snapshot.
	Clipped *Clipped `json:"clipped,omitempty"`
	// Async question answers are session history, not a live run's pending call.
	UserInputAnswers map[string]tools.UserInputDetails `json:"user_input_answers,omitempty"`
	Live             Live                              `json:"live"`
	Run              RunInfo                           `json:"run"`
	Policy           PolicyState                       `json:"policy"`
	// Usage is the session's running total, for cost.
	Usage llm.Usage `json:"usage"`
	// BgTasks are the session's backgrounded delegations, running and recently
	// finished alike. Session-scoped rather than run-scoped, which is the whole
	// point of running in the background.
	BgTasks []BgTaskLive `json:"bg_tasks"`
	// ShellTasks outlive individual runs and are recovered from host records.
	ShellTasks []tools.ShellJobRecord `json:"shell_tasks"`
	// ContextTokens is the most recent turn's prompt size, for occupancy. It is
	// deliberately not derived from Usage: that one accumulates across turns and
	// would read many times the window on a long session.
	ContextTokens int64 `json:"context_tokens"`
	// ContextEstimated marks a retained prompt count from a previous model. The
	// current provider has not measured it yet; do not present it as an exact count.
	ContextEstimated bool `json:"context_estimated,omitempty"`
	// OverheadTokens is the fixed cost of every request: the system prompt plus the
	// tool schemas, both resent every turn.
	//
	// The byte counts are exact — the schemas go through llm.ToolsWireJSON, the same
	// renderer the request uses — but the conversion to tokens is still
	// llm.BytesPerToken, so this is a measured size divided by an approximate rate.
	// Accurate enough for the meter's breakdown, and still not something to decide
	// from: the only authoritative token count is ContextTokens, which the provider
	// reported.
	OverheadTokens int64 `json:"overhead_tokens,omitempty"`
	// OverheadBreakdown itemizes OverheadTokens: labeled system-prompt
	// sections, then tool declarations grouped by Skill or MCP server, in the
	// same units (agent.OverheadBreakdown). Keys are stable; clients localize.
	OverheadBreakdown []agent.OverheadPart `json:"overhead_breakdown,omitempty"`
	// ClearTrigger is the prompt size at which context clearing begins, or absent
	// when it is off. The gauge needs it because clearing holds occupancy just below
	// it: bands drawn at fixed fractions of the window would sit permanently in the
	// warning colour and stop carrying information.
	ClearTrigger int64 `json:"clear_trigger,omitempty"`
	// Followups are the latest generated suggestion chips, keyed to the assistant
	// message they build on. Absent until a run produces any; the client's
	// rule-based matching is the fallback for every message without them.
	Followups *Followups `json:"followups,omitempty"`
	// Recap is the line about what happened while nobody was watching, until
	// someone has read it or another run starts. Absent otherwise.
	Recap *Recap `json:"recap,omitempty"`
	// CodeReview is the latest review of the conversation's changes someone
	// asked for (code_review.go), whatever its state. Absent when there was none.
	CodeReview *CodeReview `json:"code_review,omitempty"`
	// RetiredImages are the workspace paths of the images this conversation no
	// longer sends as pixels, oldest first: every images_retired event so far,
	// folded, so a page that loads later can mark the same images.
	RetiredImages []string `json:"retired_images,omitempty"`
}

func nowMS() int64 { return time.Now().UnixMilli() }

// fromAgentEvent translates a loop event into a wire event. The second return
// value is false for events the web layer publishes itself with more context
// than the loop has: agent_start becomes run_start, which also carries the run
// id and the model.
// The mapping itself lives in wire.FromAgent, shared with the JSON mode emitter.
// This function only widens the result into the browser's frame, so a new event
// kind is wired up in one place rather than two — and the browser and a script
// cannot disagree about what `tool_end` means.
//
// Steering arrives as an ordinary user message, because that is what it is: the
// client already knows how to draw one, and the timeline should show it at the
// point it entered the conversation rather than when it was typed. That decision
// is wire's now (wire.UserMessage), which is why it is not repeated here.
func fromAgentEvent(e agent.Event) (Event, bool) {
	w, ok := wire.FromAgent(e)
	if !ok {
		return Event{}, false
	}
	// TS and Seq stay the Hub's job: it owns the numbering, so a publisher never
	// has to track it. wire's timestamp is discarded for the same reason.
	ev := Event{
		Type:         w.Type,
		Turn:         w.Turn,
		ContextEdit:  w.ContextEdit,
		Role:         w.Role,
		Text:         w.Text,
		Content:      w.Content,
		CallID:       w.CallID,
		Name:         w.Name,
		Args:         w.Args,
		IsError:      w.IsError,
		Details:      w.Details,
		Source:       w.Source,
		Frame:        w.Frame,
		StopReason:   w.StopReason,
		EndReason:    w.EndReason,
		Usage:        w.Usage,
		Error:        w.Error,
		Undelivered:  w.Undelivered,
		InboxID:      w.InboxID,
		RunID:        w.RunID,
		Steering:     w.Steering,
		InputLayout:  w.InputLayout,
		AnswerReview: w.AnswerReview.Clone(),
		Author:       w.Author.Clone(),
		Call:         w.Call,
	}
	ev.MessageOrigin = w.MessageOrigin
	// A run the provider refused ends with the provider's status: a 400 is
	// not a connection problem, and the page words it by the status.
	var apiErr *llm.APIError
	if e.Kind == agent.EventAgentEnd && errors.As(e.Err, &apiErr) {
		ev.HTTPStatus = apiErr.Status
	}
	// A run that stopped at a provider's limit says which, and when it lifts.
	if e.Kind == agent.EventAgentEnd {
		if kind, at, ok := llm.LimitOf(e.Err); ok {
			ev.Limit = &RunLimit{Kind: string(kind)}
			if !at.IsZero() {
				ev.Limit.ResumeAt = at.UnixMilli()
			}
		}
	}
	return ev, true
}
