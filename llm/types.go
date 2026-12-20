// Package llm is the only place that knows about the wire protocol.
// Everything above it works with the neutral types declared here, mirroring pi's
// split between packages/ai and the agent harness.
package llm

import (
	"context"
	"encoding/json"
	"time"

	"github.com/yosukeno/pogo/inputref"
)

type Role string

const (
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
)

// BlockType enumerates the content blocks we care about.
type BlockType string

const (
	BlockText       BlockType = "text"
	BlockThinking   BlockType = "thinking"
	BlockToolUse    BlockType = "tool_use"
	BlockToolResult BlockType = "tool_result"
	// BlockImage is a user attachment or tool observation. Its persisted form carries only a
	// session-workspace-relative path plus metadata — never the bytes, so a
	// session file stays small — and the description field is what a text-only
	// model receives in the image's place (see convert.go's fallback).
	BlockImage BlockType = "image"
	// BlockFile is a non-image attachment: a document or text file that lives
	// in the session workspace. It never carries bytes to the model — the
	// read tools and the docs skill reach it by path, which is the whole
	// point of putting attachments in the workspace.
	BlockFile BlockType = "file"
)

// Block is a single piece of message content. The flat shape keeps JSONL session
// records easy to read and diff.
type Block struct {
	Type BlockType `json:"type"`

	// Text / Thinking
	Text string `json:"text,omitempty"`

	// InputElement marks a bounded user-supplied page observation for local UI.
	InputElement bool `json:"input_element,omitempty"`
	// InputRoomEvents marks the block that shows a group conversation's
	// member messages to the model at the start of a run. Local, like the
	// other Input* marks: the model reads the text, pages hide the block
	// because they show the same messages from the room log.
	InputRoomEvents bool `json:"input_room_events,omitempty"`
	// InputElementFavicon is frozen local display metadata. Provider adapters
	// never include these image bytes in model input or token accounting.
	InputElementFavicon string `json:"input_element_favicon,omitempty"`
	// InputSkill is trusted local provenance for an explicitly selected skill
	// atom. Text contains the host-loaded instructions; providers only see Text.
	InputSkill string `json:"input_skill,omitempty"`
	// InputMCP preserves a selected external method for local history/editing.
	// Providers receive only the host-produced Text, not this metadata.
	InputMCP *inputref.MCPReference `json:"input_mcp,omitempty"`
	// InputShortcut is frozen display data for an explicitly referenced user
	// library entry. Text contains its titled ordinary model-facing prose;
	// this metadata retains the exact original body for history/editing only.
	InputShortcut *InputShortcutSnapshot   `json:"input_shortcut,omitempty"`
	InputOffice   *inputref.OfficeSnapshot `json:"input_office,omitempty"`

	// ToolUse
	ID    string          `json:"id,omitempty"`
	Name  string          `json:"name,omitempty"`
	Input json.RawMessage `json:"input,omitempty"`
	// Failed tool arguments travel as a JSON string on local UI/storage wires.
	// These additive flags distinguish it from a legitimate JSON string input.
	// Provider adapters still send the original argument text, never these flags.
	InputInvalid bool   `json:"input_invalid,omitempty"`
	InputError   string `json:"input_error,omitempty"`
	// Local provenance only; never included in provider requests.
	ToolOrigin   string `json:"tool_origin,omitempty"`
	OriginalName string `json:"original_name,omitempty"`

	// ToolResult
	ToolUseID string `json:"tool_use_id,omitempty"`
	IsError   bool   `json:"is_error,omitempty"`
	// ResultID is the host-issued handle for saved tool output. It survives local
	// persistence and context editing; provider adapters only receive the recovery
	// hint carried in Text, never this metadata as a protocol field.
	ResultID string `json:"result_id,omitempty"`
	// EmptyNote is what the model is given in place of this tool result's
	// text when the text is blank: a sentence saying what the nothing was
	// ("[The file is empty: 0 bytes.]"). Set by the loop when a tool returns
	// nothing, from the tool's own account of it or a general one.
	//
	// It is kept beside Text rather than in it because an empty result is not
	// something that was read: Text is what gets a citation header, is
	// counted as evidence, is cleared by context editing and is shown as the
	// tool's output, and none of that should happen to a sentence the host
	// wrote. A provider request cannot carry a blank tool message, though —
	// some refuse one — so the request carries this (ToolResultContent).
	EmptyNote string `json:"empty_note,omitempty"`
	// Images are observations belonging to this tool result. The provider
	// adapter sends them after all results in the tool-call batch, preserving
	// tool-call/result adjacency. Image bytes are resolved only for the request.
	Images []Block `json:"images,omitempty"`
	// Details is a tool's structured payload (tools.EditDetails and friends) in
	// its marshalled form. It is carried here so that it reaches the session file,
	// and it is the one field on this type that must never reach a provider.
	//
	// That it cannot is a property of convert.go, not a rule someone has to
	// remember: toWireMessages builds each wire struct field by field, so a field
	// it does not mention has no path to the API. TestDetailsNeverReachTheWire
	// pins it (for Source too).
	//
	// Why it lives on the wire-shaped type at all: pi keeps two message types, a
	// rich persisted one and a lean protocol one, converting between them. That is
	// the cleaner design and also the more expensive one — it would mean a second
	// type threaded through the agent, the session and the Hub. One field plus one
	// test buys the same user-visible result: a diff that is still there after a
	// reload.
	Details json.RawMessage `json:"details,omitempty"`

	// Source is the citation stamp (agent.Source in marshalled form): which
	// registered source a tool_result's text was filed under. Same deal as
	// Details — persisted with the block so a reloaded session can still resolve
	// the labels its answers cite, and kept off the provider wire by convert.go's
	// field-by-field construction. The stamp the *model* sees is the [cite:...]
	// header in Text; this copy is for interfaces.
	Source json.RawMessage `json:"source,omitempty"`

	// DurationMS is a display-only wall-clock duration: for a thinking block, how
	// long it took to stream (first delta to first non-thinking one); for a
	// tool_result block, how long the call took to execute. Same guarantees as
	// Details — convert.go's field-by-field build is what keeps it off the wire.
	DurationMS int64 `json:"duration_ms,omitempty"`

	// Image fields, all persisted by reference: ImageRef is the session-
	// workspace path ("uploads/shot.png") the store resolves back to bytes,
	// ImageAlt the description a vision model wrote for the benefit of a
	// text-only one. DataURL is the wire-side exception — filled in at request
	// time by the agent's image resolver, never persisted (json:"-"), so the
	// session file never carries the base64 payload.
	ImageRef  string `json:"image_ref,omitempty"`
	ImageMime string `json:"image_mime,omitempty"`
	ImageName string `json:"image_name,omitempty"`
	ImageAlt  string `json:"image_alt,omitempty"`
	ImageW    int    `json:"image_w,omitempty"`
	ImageH    int    `json:"image_h,omitempty"`
	DataURL   string `json:"-"`
	// ImageNote is request-time only, like DataURL, and its opposite: text a
	// request sends in the image's place when the pixels are deliberately left
	// out although the model could see them — an older image past the request's
	// image budget (agent/image_budget.go). It replaces the generic stand-in,
	// which is worded for a model that cannot see images at all. Ignored when
	// DataURL is set.
	ImageNote string `json:"-"`

	// File fields: an attachment the model reads by path rather than seeing.
	// FilePath is session-workspace relative; the fallback note in convert.go
	// is what a provider receives, pointing at the tools and the docs skill.
	FilePath string `json:"file_path,omitempty"`
	// Session-scoped identity of a file or image at the time it was sent.
	// Older messages keep using their original relative paths.
	AttachmentID string `json:"attachment_id,omitempty"`
	FileName     string `json:"file_name,omitempty"`
	FileSize     int64  `json:"file_size,omitempty"`
	FileKind     string `json:"file_kind,omitempty"`
}

type InputShortcutSnapshot struct {
	ID         string          `json:"id"`
	Title      string          `json:"title"`
	Text       string          `json:"text"`
	Icon       string          `json:"icon,omitempty"`
	Language   string          `json:"language,omitempty"`
	Parts      []inputref.Part `json:"parts,omitempty"`
	BlockCount int             `json:"block_count,omitempty"`
}

// Message keeps a block list even though the OpenAI wire format is flatter.
// Grouping all of one turn's tool results into a single message is what lets the
// loop stay protocol-agnostic; the expansion into role:"tool" entries happens at
// the boundary in openai.go.
type Message struct {
	Role         Role                `json:"role"`
	Content      []Block             `json:"content"`
	AnswerReview *AnswerReviewStatus `json:"answer_review,omitempty"`
	// RequestSuffix resolves host-owned context when this input actually reaches
	// a run. The agent consumes it before recording the message in history.
	RequestSuffix func(context.Context) string `json:"-"`
	// HostNotice marks a queued state update from the host. It leaves the
	// current user's input context in place; its prose cannot set this flag.
	HostNotice bool `json:"-"`
	// Local conversation provenance. Provider adapters build their own message
	// structs, so these receipt fields never become model input. Retry marks
	// the words a page sends for its "retry" after a failed run ("继续"): the
	// model reads the message as it is; the mark only tells the page to draw
	// the turn as retried, not as the person speaking.
	InboxID     string `json:"inbox_id,omitempty"`
	WakeID      string `json:"wake_id,omitempty"`
	RunID       string `json:"run_id,omitempty"`
	Steering    bool   `json:"steering,omitempty"`
	Retry       bool   `json:"retry,omitempty"`
	InputLayout string `json:"input_layout,omitempty"`
	// CompactionSpan marks the message a compaction aimed "from here" leaves
	// after the messages it kept: the summary of the part it replaced, with
	// the state the host carried over (agent/compact_at.go). Host-set like the
	// fields above, and what readers go by: its text alone would not tell it
	// from a message that quotes one.
	CompactionSpan bool `json:"compaction_span,omitempty"`
	// Origin says whose a user-role message is, where the host knows: one of
	// the loop's own notices, or something a person sent. Host-set like the
	// fields above, and what readers go by where it is set: a notice is
	// recognisable by how its text begins ("[pogo] "), but so is a message
	// from someone who pasted one. Empty on a message from before the field
	// existed and on what the host has not classified; readers then fall back
	// on the text (session.IsNotice). Never forwarded by provider adapters.
	Origin Origin `json:"origin,omitempty"`
	// Author names the account that wrote a user message in a group
	// conversation. Local provenance like the receipt fields above: adapters
	// never forward it, and the agent renders it into the request view itself
	// (see agent's speaker view) so the transcript keeps the words as written.
	Author *Author `json:"author,omitempty"`
	// RoomThrough is the last room-log line shown to the model with this
	// message; a reload derives the room's read position from it.
	RoomThrough int64 `json:"room_through,omitempty"`
	// SourceState is versioned, host-owned citation bookkeeping for a compacted
	// continuation. It is persisted with the session, never rendered as message
	// text, counted as prompt tokens or forwarded by provider adapters.
	SourceState json.RawMessage `json:"source_state,omitempty"`
	// Call is the host's record of the model call that produced an assistant
	// message: how long it waited and what it was billed. Local bookkeeping like
	// the receipt fields above, never forwarded by provider adapters. It is what
	// lets a slow turn be explained afterwards from the transcript alone.
	Call *CallStats `json:"call,omitempty"`
	// Cut records that the host cut this reply off while it streamed
	// (guard.go): "role_line", "text_budget" or "repetition". Local
	// bookkeeping like Call: why an answer ends where it does.
	Cut CutKind `json:"cut,omitempty"`
}

// Origin is who wrote a user-role message, as far as the host has said
// (Message.Origin).
//
// Everything the model is to read as input arrives in the user's role: what a
// person typed, but also what the loop tells the model about its own run, a
// background task's report, a wake. The host's messages mark themselves in
// their text, and for a long time the text was all there was to go by — which
// made a person's message that happened to begin the same way one of the
// host's: left out of what a compaction carries over word for word, not
// counted as a turn. The two values here are the two cases where the host
// knows for certain and says so on the message.
type Origin string

const (
	// OriginLoop is a notice the agent loop put into the conversation about
	// its own run: a reminder at the finish, a checkpoint, a reply that was
	// cut off, a tool protocol error — and what the host hands the loop to
	// say in the same voice, such as a switch into or out of plan mode. The
	// model reads it; no person sent it.
	OriginLoop Origin = "loop"
	// OriginPerson is a message that reached the host from a person, through
	// the page or its API, whatever its text begins with.
	OriginPerson Origin = "person"
)

// CallStats is one model call's latency and token accounting, kept with the
// assistant message the call produced.
//
// Offsets use the final attempt's clock. TotalMS includes retries and
// backoff. A missing offset can also mean a sub-millisecond measurement.
// An entire answer in one stream chunk has no measurable generation span.
type CallStats struct {
	// Model is the model that answered. Recorded per call because a
	// conversation can change models between runs.
	Model string `json:"model,omitempty"`
	// TTFBMS is request start to response headers: connection plus however
	// long the provider queued the request.
	TTFBMS int64 `json:"ttfb_ms,omitempty"`
	// TTFTMS is request start to the first content of any kind — thinking,
	// text or a tool call. This is the wait a person sees.
	TTFTMS int64 `json:"ttft_ms,omitempty"`
	// FirstTextMS is request start to the first visible text. Zero when the
	// reply carried none (a turn that went straight to a tool call).
	FirstTextMS int64 `json:"first_text_ms,omitempty"`
	// FirstOutputMS includes tool-only replies. ThinkingMS and GenerationMS
	// split the observed content span on the final attempt (see Timing).
	FirstToolMS    int64 `json:"first_tool_ms,omitempty"`
	FirstOutputMS  int64 `json:"first_output_ms,omitempty"`
	ThinkingMS     int64 `json:"thinking_ms,omitempty"`
	GenerationMS   int64 `json:"generation_ms,omitempty"`
	AttemptTotalMS int64 `json:"attempt_total_ms,omitempty"`
	Attempts       int   `json:"attempts,omitempty"`
	UsageReported  bool  `json:"usage_reported,omitempty"`
	// LastContentMS is the final attempt's request start to the last content
	// delta. It shares TTFTMS's clock, so their difference excludes retries.
	LastContentMS int64 `json:"last_content_ms,omitempty"`
	TotalMS       int64 `json:"total_ms,omitempty"`
	// Usage is this call's own report, the per-call numbers a run total cannot
	// be split back into: prompt size and how much of it came from cache.
	Usage Usage `json:"usage,omitzero"`

	// The four fingerprints below name the request's cacheable prefix, layer by
	// layer (fingerprint.go). They say nothing on their own; compared with the
	// call before, they say which layer changed, which is the one thing a
	// provider's "nothing came from cache" does not tell. Absent on transcripts
	// written before they were recorded.
	//
	// ToolsFP is the tool declarations as serialised for the request, SystemFP
	// the system prompt as sent.
	ToolsFP  string `json:"tools_fp,omitempty"`
	SystemFP string `json:"system_fp,omitempty"`
	// HistoryFP is the message history the request carried. HeadFP is the part
	// of that history the previous recorded call also carried, as it looks in
	// this request: equal to that call's HistoryFP when nothing before the new
	// messages was rewritten (cleared, retired, compacted) in between. Empty
	// when the history holds no earlier recorded call to compare with.
	HistoryFP string `json:"history_fp,omitempty"`
	HeadFP    string `json:"head_fp,omitempty"`
}

// NewCallStats records a call that was measured, or returns nil when there is
// nothing to keep: a call that neither produced content nor reported usage.
func NewCallStats(model string, t Timing, u Usage) *CallStats {
	if t.TTFT <= 0 && t.Total <= 0 && !t.UsageReported && u == (Usage{}) {
		return nil
	}
	return &CallStats{
		Model:          model,
		TTFBMS:         t.TTFB.Milliseconds(),
		TTFTMS:         t.TTFT.Milliseconds(),
		FirstTextMS:    t.FirstText.Milliseconds(),
		FirstToolMS:    t.FirstTool.Milliseconds(),
		FirstOutputMS:  t.FirstOutput.Milliseconds(),
		ThinkingMS:     t.Thinking.Milliseconds(),
		GenerationMS:   t.Generation.Milliseconds(),
		AttemptTotalMS: t.AttemptTotal.Milliseconds(),
		Attempts:       t.Attempts,
		UsageReported:  t.UsageReported || u != (Usage{}),
		LastContentMS:  t.LastContent.Milliseconds(),
		TotalMS:        t.Total.Milliseconds(),
		Usage:          u,
	}
}

// Clone returns a copy, so a message and the events built from it never share
// one mutable record.
func (c *CallStats) Clone() *CallStats {
	if c == nil {
		return nil
	}
	d := *c
	return &d
}

// Author is who wrote a message in a conversation several accounts share.
// ID is a short, stable account handle (never a credential); Name is the
// account name people see. Both come from the server's own account record,
// never from message text.
type Author struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Clone returns a copy, so a message and the events built from it never share
// one mutable author.
func (a *Author) Clone() *Author {
	if a == nil {
		return nil
	}
	c := *a
	return &c
}

// UserText builds a plain user message.
func UserText(text string) Message {
	return Message{Role: RoleUser, Content: []Block{{Type: BlockText, Text: text}}}
}

// ToolCalls returns the tool_use blocks of an assistant message.
func (m Message) ToolCalls() []Block {
	var out []Block
	for _, b := range m.Content {
		if b.Type == BlockToolUse {
			out = append(out, b)
		}
	}
	return out
}

// Text concatenates all text blocks, which is what the -p mode prints.
func (m Message) Text() string {
	s := ""
	for _, b := range m.Content {
		if b.Type == BlockText {
			s += b.Text
		}
	}
	return s
}

// StopReason is the subset of finish reasons the loop branches on.
type StopReason string

const (
	StopEndTurn   StopReason = "end_turn"
	StopToolUse   StopReason = "tool_use"
	StopMaxTokens StopReason = "max_tokens"
	StopAborted   StopReason = "aborted"
	StopError     StopReason = "error"

	// StopRepetition is the provider cutting a reply off because the model had
	// started repeating itself (Zhipu's finish_reason "repeat"). The stream ends
	// wherever that happened, so the reply is unusable — its text is the loop and
	// any tool call in it may be truncated — but it is the provider's explicit
	// verdict on a delivered stream, not a broken connection. The agent loop
	// discards the reply and lets the model try again; see agent/cutoff.go.
	StopRepetition StopReason = "repetition"

	// StopProviderError is the provider's inference failing partway through a
	// reply that had already reached the caller (Zhipu's finish_reason
	// "network_error"). What arrived is real but unfinished, and any tool call in
	// it may be truncated. Before any output the client replays the request like
	// a dropped connection instead, so the loop only ever sees the mid-reply case,
	// and discards it like a repetition cut-off.
	StopProviderError StopReason = "provider_error"

	// StopInterrupted is a reply whose stream broke after part of it had been
	// shown: a dropped connection, an end of stream with no completion, a stream
	// that went quiet. No client returns it — nothing was settled, so the client
	// reports a *StreamInterruptedError instead. It is the agent loop's name for
	// that reply once it has decided to discard it and ask again, which lets the
	// provider's own cut-offs and a broken connection share one path
	// (agent/cutoff.go).
	StopInterrupted StopReason = "interrupted"
)

// BytesPerToken is the divisor every size estimate in this project uses.
//
// It lives here, beside convert.go, because that file defines what actually goes
// on the wire and therefore what an estimate is allowed to count: thinking blocks
// are not replayed and Block.Details cannot reach a provider at all, so neither
// belongs in any estimate. Two packages estimate sizes for different purposes —
// session.Compose for the record, the agent for its context-edit trigger — and a
// divisor that differed between them would make their numbers incomparable rather
// than merely imprecise.
//
// Four is roughly right for English and reads *high* for Chinese — not low, which
// is what this comment used to claim ("off by about two and a half times", with the
// implied direction being an underestimate). Recovered from 25 real sessions the
// ratio of measured to estimated is 0.98 for mostly-ASCII prompts and 0.83 for
// CJK-heavy ones: both providers run tokenizers trained on Chinese, where a
// two-character word costs six bytes and often one token, so the honest divisor for
// that text is nearer six. The full table and the methodological trap behind it are
// in session.Composition.Calibration, which is where the measurement lives.
//
// The direction is the part worth carrying: four bytes per token is the conservative
// side on these providers, so a threshold set from this estimate fires early rather
// than late. Anyone tightening one on the opposite assumption would be removing the
// margin instead of adding it.
const BytesPerToken = 4

// EstimateTokens is the estimated prompt cost of some messages, counting only what
// convert.go actually sends. Used for the parts of a prompt no provider has
// measured yet — see Agent.promptTokens, which adds this to the last measured
// total rather than estimating the whole history.
func EstimateTokens(msgs []Message) int64 {
	// Text is counted in bytes and divided once; images that travel as pixels
	// are counted in tokens, because that is the unit providers bill them in
	// and their byte size says nothing about it.
	var b, pixels int64
	image := func(im Block) {
		// Mirrors what convert.go sends: the pixels when the request carries
		// them, and otherwise the text that stands in for the image.
		if im.DataURL != "" {
			pixels += ImageTokens(im)
		} else {
			b += int64(len(ImageStandIn(im)))
		}
	}
	for _, m := range msgs {
		for _, blk := range m.Content {
			switch blk.Type {
			case BlockText, BlockToolResult:
				b += int64(len(blk.Text))
				for _, im := range blk.Images {
					if im.Type == BlockImage {
						image(im)
					}
				}
			case BlockToolUse:
				b += int64(len(blk.Input)) + int64(len(blk.Name))
			case BlockImage:
				image(blk)
			case BlockFile:
				// The fallback note is all a provider sees.
				b += int64(len(blk.FilePath)) + int64(len(blk.FileName)) + 64
			case BlockThinking:
				// Not replayed; see convert.go.
			}
		}
	}
	return b/BytesPerToken + pixels
}

// MaxImageTokens is the estimated prompt cost of one image at the largest size
// a provider bills: both the OpenAI and the Anthropic scales downscale an image
// to roughly 1568 pixels on its long edge first, and such an image costs about
// 1,600 tokens. It is also the estimate for an image of unknown size, which
// keeps the estimate on the high side like the rest of this file.
const MaxImageTokens = 1600

// ImageTokens estimates what one image costs when it is sent as pixels.
//
// Providers bill images by area, not by file size: Anthropic documents
// width*height/750 tokens for an image that needs no resizing, and OpenAI's
// tile arithmetic lands within about a quarter of that for screenshot-sized
// images. A 1280x800 viewport screenshot comes to about 1,365. The floor is
// OpenAI's flat charge for any image, however small.
//
// Until 2026-11 this figure was added to a byte count and divided by
// BytesPerToken with it, so an image weighed 400 tokens — and only when it
// had already been resolved, which the agent's own estimates never did.
func ImageTokens(im Block) int64 {
	if im.ImageW <= 0 || im.ImageH <= 0 {
		return MaxImageTokens
	}
	return min(MaxImageTokens, max(85, int64(im.ImageW)*int64(im.ImageH)/750))
}

// Usage is one call's token accounting, exactly as the provider reported it.
// Every field is a count of tokens.
//
// The fields are not disjoint, and that trips people up: Input is the whole
// prompt the provider billed for, and CacheRead is the part of that prompt which
// came from the cached prefix. So CacheRead <= Input, and the fresh part of the
// prompt is Input - CacheRead. Adding them together double-counts.
//
// Reasoning is the opposite arrangement for the completion side: on providers
// that report it, the reasoning tokens are already inside Output.
type Usage struct {
	// Input is prompt tokens: system prompt + tool schemas + the whole
	// conversation so far, resent on every turn.
	Input int64 `json:"input"`
	// Output is completion tokens, reasoning included where the provider
	// reports it separately below.
	Output int64 `json:"output"`
	// CacheRead is the subset of Input served from the provider's cached prefix,
	// billed at a lower rate. Not an addition to Input.
	CacheRead int64 `json:"cache_read,omitempty"`
	// Reasoning is the subset of Output spent on thinking. Not an addition to
	// Output.
	Reasoning int64 `json:"reasoning,omitempty"`
}

// FreshInput is the part of the prompt that was not served from cache. This is
// the number that moves when the prompt prefix changes, so it is the one worth
// looking at when a turn suddenly costs more than the one before it.
func (u Usage) FreshInput() int64 {
	if u.CacheRead > u.Input {
		// Defensive: a provider that reports cached_tokens against a prompt total
		// it computed differently would otherwise produce a negative number.
		return 0
	}
	return u.Input - u.CacheRead
}

// Timing is where one streaming call spent its wall clock.
//
// It exists because a slow turn has three quite different causes and they are
// indistinguishable from the outside: a slow connection, a model that takes a
// long time to start, or a model that streams slowly once it has started. TTFB
// and TTFT separate the first two, and LastContent minus TTFT measures the
// final attempt's stream.
type Timing struct {
	// Attempts counts HTTP attempts. AttemptTotal ends before any following
	// retry delay, including a delay interrupted by cancellation.
	Attempts     int           `json:"attempts,omitempty"`
	AttemptTotal time.Duration `json:"attempt_total,omitempty"`
	HTTPStatus   int           `json:"http_status,omitempty"`
	// A zero-usage frame and an absent usage frame are different observations.
	UsageReported bool `json:"usage_reported,omitempty"`
	// HeadersReceived distinguishes a real response-header latency from a call
	// that timed out before receiving any response. TTFB is zero in that case.
	HeadersReceived bool `json:"headers_received"`
	// TTFB is request start to response headers: DNS, dial, TLS, and however
	// long the provider queued the request.
	TTFB time.Duration `json:"ttfb"`
	// TTFT is request start to the first content delta — thinking, text, or a
	// tool call name or argument. This is the wait a user perceives, and on a
	// reasoning model it is usually most of it.
	//
	// Zero when the call produced no content at all, which is why the aggregate
	// in the agent counts calls rather than dividing by turns.
	TTFT time.Duration `json:"ttft"`
	// FirstText is request start to the first visible text delta, rather than a
	// reasoning delta. Zero means none arrived, not a zero-latency answer.
	FirstText time.Duration `json:"first_text"`
	// FirstTool timestamps the first nonempty native tool name or argument.
	// FirstOutput is the earlier of text and tool output. Role, empty,
	// tool ID, usage and keep-alive frames do not start either clock.
	FirstTool   time.Duration `json:"first_tool,omitempty"`
	FirstOutput time.Duration `json:"first_output,omitempty"`
	// Thinking measures leading reasoning from TTFT until FirstOutput, or
	// until LastContent if the stream ended with reasoning alone. Generation
	// spans FirstOutput through LastContent. Both describe observed deltas,
	// not provider compute time. They exclude the final usage and close wait.
	Thinking   time.Duration `json:"thinking,omitempty"`
	Generation time.Duration `json:"generation,omitempty"`
	// LastContent locates the last thinking/text/tool delta before completion or
	// failure. Byte counts are observed UTF-8 bytes, not billed token estimates.
	LastContent   time.Duration `json:"last_content"`
	ThinkingBytes int64         `json:"thinking_bytes"`
	TextBytes     int64         `json:"text_bytes"`
	// Total is the whole call as the caller experienced it, including any
	// retries and their backoff. TTFB and TTFT are measured against the final
	// attempt, so Total can be much larger than either.
	Total time.Duration `json:"total"`
}

// ToolSchema is the tool declaration sent to the model.
type ToolSchema struct {
	Name        string
	Description string
	// RemoteName is an optional MCP alias from the captured registry. It is
	// never sent as a declaration and cannot activate a hidden tool.
	RemoteName string
	// InputSchema is a hand-written JSON Schema object. No reflection: four
	// literals are cheaper to read than a generator.
	InputSchema map[string]any
}

// DeltaKind describes an incremental update during streaming.
type DeltaKind string

const (
	DeltaText          DeltaKind = "text"
	DeltaThinking      DeltaKind = "thinking"
	DeltaToolCallStart DeltaKind = "tool_call_start"
	// DeltaToolCallArgs carries one fragment of a tool call's arguments while the
	// model is still generating them: the raw text rides in Text, the call's
	// identity in ToolID. It exists so a UI can preview a large argument as it
	// streams in — the settled arguments still arrive with the response itself.
	DeltaToolCallArgs DeltaKind = "tool_call_args"
)

// Delta is what the client streams out while a response is being produced.
// The agent loop forwards these as events; it never inspects partial state.
type Delta struct {
	Kind     DeltaKind
	Text     string
	ToolName string
	ToolID   string
}

// Response is the settled result of one LLM call.
type Response struct {
	// ProtocolIssue describes a completed response that requested a tool in an
	// unusable format. No calls from that response may execute.
	ProtocolIssue *ToolProtocolIssue
	Message       Message
	StopReason    StopReason
	Usage         Usage
	// Timing is filled in by the client for every outcome, including an abort:
	// how long a cancelled turn spent waiting is worth knowing too.
	Timing Timing
	// RequestProfile is safe host metadata, not model output or provider usage.
	RequestProfile *RequestProfile
	// Cut is set when a StreamGuard cut the reply off (guard.go): the message
	// holds what it kept, never a tool call. Usage is then whatever the
	// provider had reported before the cut, usually nothing.
	Cut *Cut
}

// Client is what the agent loop depends on. Keeping it an interface is what
// makes swapping models at runtime a pointer assignment.
type Client interface {
	Model() string
	Stream(ctx context.Context, systemPrompt string, history []Message, tools []ToolSchema, onDelta func(Delta)) (Response, error)
}
