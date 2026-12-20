package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/yosukeno/pogo/agent"
	"github.com/yosukeno/pogo/config"
	"github.com/yosukeno/pogo/identity"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/mcpobserve"
	"github.com/yosukeno/pogo/session"
	"github.com/yosukeno/pogo/skillobserve"
	"github.com/yosukeno/pogo/skillruntime"
	"github.com/yosukeno/pogo/skills"
	"github.com/yosukeno/pogo/tools"
)

// Session is one conversation: an Agent, its transcript on disk, its event Hub,
// and its approval gate.
type Session struct {
	computerEligible bool
	pendingComputer  *computerTask  // protected by mu until the next explicit message starts
	diveReference    *diveReference // last direct goal for the same Dive only, protected by mu
	ID               string
	// studioID pins this conversation to a server-owned Agent definition.
	studioID string
	// assistant is the conversation's assistant-mode role (Router or Worker),
	// copied from its Studio binding; nil for every other conversation.
	assistant *studioAssistantRole
	// Pinned, server-owned identity; read without taking a second Studio lease.
	studioName string
	// studioWeb reuses Pogo's original workbench runtime and policy. Older
	// text-only bindings keep their limited profile when restored.
	studioWeb bool
	// A personal Web session may use the standing-service host. The identity
	// and runtime binding that establish this are fixed when opened or restored.
	personalWebUnits bool
	runtimeSkill     *skillruntime.BoundSession
	// browserTool records whether the pinned definition's tool selection kept
	// the browser tool (legacy/nil selections keep it). The /skill:name arming
	// path consults it: an Agent without the tool never opens the gate.
	browserTool           bool
	workspaceContext      *tools.WorkspaceContext
	initialWorkspaceTools string // available while agent.New constructs its runtime prompt

	mgr           *Manager
	hub           *Hub
	policy        *Policy
	gate          *WebGate
	userInput     *WebUserInput
	browser       *BrowserGate
	nativeBrowser *nativeBrowser

	// Outside content the conversation has read (external_input.go).
	// outsideCalls holds the ids of the calls the gate passed whose results
	// will be outside content, until each ends. externalKept, guarded by mu,
	// says the mark is in the transcript. Guarded by subMu: subStarted and
	// subOutside are what the conversation's subagents read from outside,
	// subWrote and ownWrote what their calls and the conversation's own
	// carried, outsideClock what orders all of these, and givenSeen the
	// addresses found to be given.
	outsideCalls sync.Map
	externalKept bool
	subMu        sync.Mutex
	subStarted   map[string]json.RawMessage
	subOutside   []subagentOutside
	subWrote     carriedLog
	ownWrote     carriedLog
	outsideClock int
	givenSeen    map[string]bool

	// plan is what the running model has been told about plan mode (plan.go).
	plan planState

	// retryNow cuts short the wait before a model request is retried, at the
	// person's request (RetryNow). Every run's context carries it.
	retryNow *llm.RetryNow

	// mu guards everything an HTTP request and the run goroutine both touch.
	// Note what it does not guard: the Hub and the gate have their own locks and
	// never call back into Session, so a request can publish or answer an
	// approval while a run holds this.
	wakeMu             sync.Mutex
	mu                 sync.Mutex
	agent              *agent.Agent
	store              *session.Store
	cfg                config.Resolved
	modelConfigPending bool // saved settings waiting for an idle boundary; guarded by mu
	// lastContextUsage is the last context breakdown computed (context_usage.go),
	// returned marked stale while a run holds the conversation; guarded by mu.
	lastContextUsage *ContextUsage
	persisted        int
	// cwd is the session's working directory, resolved and validated at
	// creation. The file tools' path guard and the terminal's shell both root
	// here.
	cwd string
	// root is the workspace root this session belongs to: the server root, or
	// the owner's root in multi-user mode. The journal, checkpoint repo and
	// memory the session's tools use are the ones keyed to this root.
	root string
	// held, for a conversation without an account, is the directory it is
	// held to all the same: an MCP-exported Agent's own (file_access.go,
	// exportedAgentRoot). "" for every other conversation; one with an
	// account is held to root.
	held string
	// owner is the session's owning scope in multi-user mode; nil is the
	// classic unowned session of the single-user server.
	owner  *identity.Scope
	shadow *ShadowRepo
	// compactFails is the auto-compaction circuit breaker: consecutive failed
	// automatic compactions, tripping at 3 (the same number the terminal's
	// driver uses, for the same reason — a loop asking twice is a bug). Manual
	// compaction is not behind it; one success resets it. Guarded by mu because
	// Start's pre-run check reads it before a run exists.
	compactFails int
	// term is the lazily spawned shell; nil until the panel first attaches.
	term *Terminal
	// recorded is how much of the agent's running totals is already on disk, so each
	// run records only what it added. Touched only from finish(), under the same
	// conditions that make reading the agent's counters safe.
	recorded session.Recorded
	// Like unrecorded usage, keep the finished measurement until its stats
	// record lands. A later Start retries a failed append before admitting a run.
	pendingDiveTiming *session.DiveTiming
	active            *activeRun
	compacting        bool
	compactCancel     context.CancelFunc
	compactDone       chan struct{}
	closing           bool
	closeDone         chan struct{}
	lastUsed          atomic.Int64 // Unix nanoseconds; touching a loaded session never waits for its run
	busyForList       atomic.Bool  // active, compacting or starting an inbox item; published under mu
	// idle is this session's part in compacting after a run rather than
	// before the next one (idle_compact.go). Guarded by mu.
	idle idleCompaction
	// Inbox state is session-local and uses the same mutex and transcript owner.
	inbox         []InboxItem
	inboxHashes   map[string]string
	inboxLoaded   bool
	inboxErr      error
	inboxStarting string
	// driver is who the current run answers to in a group conversation: the
	// author of the message that started it, or of the last steering message
	// delivered into it. Nil outside rooms. Guarded by mu.
	driver *llm.Author
	// room is a group conversation's room log (room_log.go); nil elsewhere.
	room *roomLog
	// roomAudit is a group conversation's ledger of who did what and what
	// each run spent (room_audit.go); nil elsewhere. payer is who started the
	// run under way or last finished, the account its spend is written
	// against. Guarded by mu.
	roomAudit *roomAudit
	payer     *llm.Author
	// usagePayer is payer's account subject, for the usage ledger, which
	// reads it from model calls without the lock (usage_meter.go).
	usagePayer atomic.Pointer[string]
	// roomNoShell marks a conversation on a host without the strict command
	// boundary where it needs one — a group conversation, or any conversation
	// of a multi-account instance: it has no shell or terminal, and a tool
	// policy sync must not bring one back (room_shell.go). Set once, at
	// construction.
	roomNoShell bool
	// shellScope is the per-session boundary this conversation's commands run
	// in, nil for the generic sandbox; the web terminal opens inside it too.
	// Set once, at construction.
	shellScope *tools.CommandScope

	// roomThrough is the last room-log line this conversation's model has
	// been shown (guarded by room.mu); roomBase is the transcript path the
	// shared room log and ledger are kept beside (room_log.go).
	roomThrough int64
	roomBase    string

	// lendNext is a member's offer to lend their own MCP credentials to the
	// run their message starts, and lend the run that has them (guarded by
	// mu); lent holds the results waiting for that member (guarded by
	// lentMu). See room_lend.go.
	lendNext *roomLendRequest
	lend     *roomLend
	lentMu   sync.Mutex
	lent     map[string]*lentResult

	// images are this conversation's attachments, oldest first, in the shape
	// the analyze_image tool resolves names against. Seeded from history on
	// load, appended on each Start that carries images. Under mu.
	images []tools.ImageHandle

	// bg runs the session's backgrounded subagents; bgCancel is its lifetime,
	// cancelled when the session goes away. bgInbox collects completion
	// notifications that arrive while no run is in flight, and bgWake is the
	// timer that opens a run for them; bgOff latches when the session closes so
	// no late completion can start a run nobody is watching.
	bg *tools.BgRunner
	// shellJobs owns commands that outlive the run that dispatched them. Its
	// lifetime is the session's, so Cancel only stops foreground work.
	shellJobs         *tools.ShellJobRunner
	shellNotify       *shellNotificationState
	retainedSubagents *tools.SubagentStore
	bgCancel          context.CancelFunc
	bgInbox           []string
	bgWake            *time.Timer
	bgOff             bool

	// sessCtx is the session's own context: independent of any run (a run's
	// context is cancelled when its consume returns), cancelled when the
	// session goes away. Work a run spawns but must not wait on — follow-up
	// suggestion generation — is parented here. Shares bgCancel's lifetime.
	sessCtx context.Context
	// followupsOn enables model-generated suggestions for this conversation.
	// Fixed at construction so a background worker never schedules the call.
	followupsOn bool
	// recap is this session's part in the line written about a run nobody
	// was watching (recap.go).
	recap recapState
	// side is this session's part in questions asked beside the conversation
	// (side_question.go).
	side sideState
	// memoryDistill marks the session eligible for memory distillation:
	// an ordinary interactive Agent session. Background runs (schedule,
	// sentinel, workflow) are ineligible — their transcripts are task output,
	// not conclusions a person steered. The on/off switch is not stored here:
	// it is the Manager's live setting (prefs.json memory_auto), read at each
	// run's end so a settings change applies without a reload.
	memoryDistill bool
	// agentMemoryPath is the Agent-level memory directory, <owner root>/
	// agents/<id>/.pogo/memory. Empty for sessions without an Agent binding,
	// and for bindings whose id does not have the generated directory shape.
	// It is a path in the account's workspace and is kept for as long as the
	// conversation is: read it through memoryDir(), which gives it only while
	// it still resolves inside that workspace (memory_held.go).
	agentMemoryPath string
	// Effective Skill snapshot used for MCP name collisions. New MCP catalogs
	// never reload Skills; explicit Agent edits synchronize only while idle.
	mcpReserved []tools.Tool
	// plugins is set once, only for eligible Web Agent conversations and
	// workflow sessions. A nil binding cannot inherit any plugin tools.
	plugins *sessionPlugins
	// skillSnapshot is this session's captured skill observation view: the
	// trusted identities discovery events are emitted for and the read
	// targets loads are attributed through. Fixed at creation with the rest
	// of the skill views; explicit Agent selection edits replace them together
	// at an idle boundary, while uploads alone leave the current projection intact.
	skillSnapshot []skillSnapshotEntry

	// Model, Skill, native and MCP policies synchronize independently between
	// runs under mu; invocationSkills
	// is the skill set /skill:name may expand from;
	// mcpOnly narrows every MCP projection and refresh (nil = the whole
	// pool, which is also what ordinary sessions carry).
	studioModels []string
	// goal is the conversation's goal (goal.go), guarded by mu.
	goal             *Goal
	invocationSkills []skills.Skill
	buildSkillPrompt func(skillViews, string) (string, []agent.PromptPart)
	// buildMemoryPrompt re-reads only this conversation's configured memory
	// scope. Its snapshot is installed between runs, never while a loop owns it.
	buildMemoryPrompt       func() string
	skillProtectionManifest string
	mcpOnly                 map[string]bool
}

type activeRun struct {
	computer    *computerTask
	pluginInput *pluginRun
	review      turnCapture
	id          string
	cancel      context.CancelFunc
	// stopWith stops the run with a cause the run's context reports
	// (context.Cause): the watchdog's, or the server stopping.
	stopWith context.CancelCauseFunc
	done     chan struct{}
	// closing is set before run_end. It closes when synchronous end hooks
	// release the session; guarded by Session.mu.
	closing chan struct{}
	// stopped is set when this server stops the run itself — it went quiet, or
	// reached its ceiling — so the closing event can say which (run_watch.go).
	stopped atomic.Pointer[runStop]
	// Internal scheduled-run receipt; published only by closing done.
	persistErr            error
	model                 string
	observe               func(Event)
	wake                  *sentinelWakeBinding
	workflowModelRecovery agent.ModelRecovery
	workflowRecoveryStop  *workflowRecoveryStop
	// Input arriving during catalog/image preparation belongs to this run.
	// Guarded by Session.mu until it is handed to the agent at launch.
	preparing bool
	steering  []llm.Message
	// retry: the run is the page's "retry" after a failed one (StartRetryAs).
	retry bool
	// pageText marks an actual browser request. Automatic runs using this
	// session cannot resolve service names from their generated prompts.
	pageText *string
	// fallback is the backup model the conversation goes on with once this
	// run, stopped at a provider's limit, has finished (resume_later.go).
	fallback string
	// trace is the run's own span and what it records under it, when a
	// collector is configured (run_trace.go); nil otherwise.
	trace *runTrace
	// goal is the goal this run is a round of; judgeGoal says it ended
	// normally and is to be judged once it has finished; toolCalls counts
	// the calls it made (goal.go).
	goal      *Goal
	judgeGoal bool
	toolCalls int
	// recap is the line about this run that is held back while the goal's
	// judge decides whether another round follows (recap.go).
	recap *recapJob
}

func (s *Session) Hub() *Hub             { return s.hub }
func (s *Session) Gate() *WebGate        { return s.gate }
func (s *Session) Policy() *Policy       { return s.policy }
func (s *Session) Browser() *BrowserGate { return s.browser }

// browserToolEnabled reports whether this session's registry carries the
// browser tool. A pinned definition can withhold it, in which case the
// arming path refuses the grant as well.
func (s *Session) browserToolEnabled() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.browserTool
}

func (s *Session) Model() config.Resolved {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cfg
}

func (s *Session) Path() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.store.Path()
}

// Workspace is the session's working directory relative to the server root,
// slash-separated; "" means the root itself.
func (s *Session) Workspace() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	meta := s.store.Meta()
	if meta == nil {
		return ""
	}
	rel, err := filepath.Rel(s.mgr.Cwd(), meta.Cwd)
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
		return ""
	}
	return filepath.ToSlash(rel)
}

// SetInfo appends sidebar edits (pin state, custom title) as a meta record.
// Under s.mu for the same reason finish() persists under it: the run goroutine
// may be mid-append, and store.append is not internally locked.
// markRoom records in the transcript that this conversation belongs to a
// group conversation (session.Meta.Room).
func (s *Session) markRoom(roomID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closing {
		return ErrNotFound
	}
	return s.store.AppendMeta(&session.Meta{Room: roomID})
}

func (s *Session) SetInfo(title *string, pinned *bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closing {
		return ErrNotFound
	}
	if s.compacting {
		return ErrRunActive
	}
	return s.store.AppendMeta(&session.Meta{Title: title, Pinned: pinned})
}

// SetArchived records that the conversation was put away in the sidebar's
// archive, or taken out of it: a meta record like SetInfo's.
func (s *Session) SetArchived(archived bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closing {
		return ErrNotFound
	}
	if s.compacting {
		return ErrRunActive
	}
	return s.store.AppendMeta(&session.Meta{Archived: &archived})
}

// RetryNow asks for the model request this session's run is waiting to retry
// to be made now, skipping the rest of the wait, whether it is this side's
// backoff or the time the provider asked for. The retry frame that follows
// carries skipped_by "user". It reports whether a wait was in progress;
// nothing is kept for a later one.
func (s *Session) RetryNow() bool { return s.retryNow.Skip("user") }

func (s *Session) Active() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.busyLocked()
}

func (s *Session) busyLocked() bool {
	return s.active != nil || s.compacting || s.inboxStarting != ""
}

// Keep the lock-free list view current whenever one reservation changes. More
// than one can briefly be set while an inbox reservation becomes an active run.
func (s *Session) setActiveLocked(run *activeRun) {
	s.active = run
	if run == nil && s.plugins != nil {
		s.plugins.settings.setView(false)
	}
	s.busyForList.Store(s.busyLocked())
}

func (s *Session) setInboxStartingLocked(id string) {
	s.inboxStarting = id
	s.busyForList.Store(s.busyLocked())
}

func (s *Session) setCompactionLocked(cancel context.CancelFunc, done chan struct{}) {
	s.compacting, s.compactCancel, s.compactDone = done != nil, cancel, done
	s.busyForList.Store(s.busyLocked())
}

// Terminal returns the session's shell, spawning it on first use and
// respawning after the user exits it. The shell outlives page reloads and
// session switches — it dies only with the session itself.
func (s *Session) Terminal() (*Terminal, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closing {
		return nil, ErrNotFound
	}
	if s.term != nil && s.term.Exited() {
		s.term = nil
	}
	if s.term == nil {
		if s.roomNoShell {
			return nil, errors.New("the terminal is unavailable: this host cannot keep conversations' commands apart")
		}
		t, err := startTerminalWithScope(s.cwd, 80, 24, s.shellScope)
		if err != nil {
			return nil, err
		}
		s.term = t
	}
	return s.term, nil
}

// closeTerminal kills the shell, if one was ever spawned. Called wherever the
// session itself goes away — eviction, deletion, server shutdown — so a
// forgotten session never leaves a shell (and its children) behind.
func (s *Session) closeTerminal() {
	s.mu.Lock()
	t := s.term
	s.term = nil
	s.mu.Unlock()
	if t != nil {
		t.Kill()
	}
}

func (s *Session) touch() {
	s.lastUsed.Store(time.Now().UnixNano())
}

func (s *Session) idleSince() time.Time {
	return time.Unix(0, s.lastUsed.Load())
}

// compactCircuit is how many consecutive failed auto-compactions disable the
// browser's automatic compaction for the session — the same number, and for
// the same reason, as the terminal driver's breaker in main.go. A failing
// summariser must not turn every submitted prompt into a failed model call.
// A compaction that succeeds closes it again: an automatic one, or one the
// person asked for (compact).
const compactCircuit = 3

// prepareInputAttachments is outside the run lock, shared by immediate and
// queued/steering ordered input. Never persist bytes in the receipt ledger.
func (s *Session) prepareInputAttachments(attachments []string, parts []MessageInputPart) ([]llm.Block, []llm.Block, map[string][]llm.Block, []tools.ImageHandle, error) {
	var imageBlocks, fileBlocks []llm.Block
	byPath := make(map[string][]llm.Block)
	var handles []tools.ImageHandle
	files := s.filesAt(s.cwd)
	defer files.Close()
	requests := flatInputParts(parts)
	if parts == nil {
		for _, rel := range attachments {
			requests = append(requests, MessageInputPart{Type: "file", Path: rel})
		}
	}
	for _, part := range requests {
		if part.Type != "file" {
			continue
		}
		rel, key := part.Path, inputAttachmentKey(part)
		if _, exists := byPath[key]; parts != nil && exists {
			continue
		}
		var current []llm.Block
		abs, err := attachAbs(s.cwd, rel)
		if err != nil {
			return nil, nil, nil, nil, fmt.Errorf("%w: 附件 %s: %v", errMessageInputInvalid, rel, err)
		}
		if parts != nil {
			resolved, resolveErr := filepath.EvalSymlinks(abs)
			root, rootErr := filepath.EvalSymlinks(s.cwd)
			if resolveErr != nil || rootErr != nil || !withinRoot(root, resolved) {
				return nil, nil, nil, nil, fmt.Errorf("%w: 附件 %s 不存在或越出工作区", errMessageInputInvalid, rel)
			}
		}
		st, err := files.Stat(abs)
		if err != nil {
			return nil, nil, nil, nil, fmt.Errorf("%w: 附件 %s 不存在（可能已被移动或删除），请重新上传", errMessageInputInvalid, rel)
		}
		if !st.Mode().IsRegular() {
			return nil, nil, nil, nil, fmt.Errorf("%w: 附件 %s 不是普通文件", errMessageInputInvalid, rel)
		}
		attachmentID := ""
		if isUploadRef(rel) && s.ID != "" {
			sum, err := attachmentDigest(files, s.cwd, rel)
			if err != nil {
				return nil, nil, nil, nil, fmt.Errorf("%w: 附件 %s 无法读取，请重新选择", errMessageInputInvalid, rel)
			}
			attachmentID = attachmentRefID(s.ID, rel, sum)
		}
		if part.AttachmentID != "" && part.AttachmentID != attachmentID {
			return nil, nil, nil, nil, fmt.Errorf("%w: 附件 %s 已更改或不属于当前会话，请重新选择", errMessageInputInvalid, rel)
		}
		name := filepath.Base(rel)
		if runtime := s.runtimeSkillSnapshot(); runtime != nil {
			if !st.Mode().IsRegular() || st.Size() > 32<<20 {
				return nil, nil, nil, nil, fmt.Errorf("技能附件 %s 必须是最多 32 MiB 的普通文件", rel)
			}
			f, err := files.Open(abs)
			if err != nil {
				return nil, nil, nil, nil, err
			}
			data, readErr := io.ReadAll(io.LimitReader(f, (32<<20)+1))
			_ = f.Close()
			if readErr != nil {
				return nil, nil, nil, nil, readErr
			}
			upload, err := runtime.Upload(data)
			if err != nil {
				return nil, nil, nil, nil, fmt.Errorf("技能附件 %s: %w", rel, err)
			}
			note := llm.Block{Type: llm.BlockText, Text: fmt.Sprintf("Skill attachment %q: fileId=%s, digest=%s. Use this fileId with the bound Skill tools.", name, upload.FileID, upload.Digest)}
			fileBlocks = append(fileBlocks, note)
			current = append(current, note)
		}
		ext := strings.ToLower(filepath.Ext(name))
		if _, ok := attachImageExts[extToMime(ext)]; (ok || isImageExt(ext)) && !part.AsFile {
			block := llm.Block{Type: llm.BlockImage, ImageRef: rel, ImageName: name, AttachmentID: attachmentID}
			handles = append(handles, tools.ImageHandle{Ref: rel, Name: name})
			imageBlocks = append(imageBlocks, block)
			byPath[key] = append(current, block)
			continue
		}
		kind := fileKindByExt(ext)
		block := llm.Block{
			Type: llm.BlockFile, FilePath: rel, FileName: name, AttachmentID: attachmentID,
			FileSize: st.Size(), FileKind: kind,
		}
		fileBlocks = append(fileBlocks, block)
		byPath[key] = append(current, block)
	}

	return imageBlocks, fileBlocks, byPath, handles, nil
}

// Start kicks off one turn in the background and returns immediately.
//
// The returned run outlives this request by design: POST /messages and GET
// /stream are separate endpoints precisely so that the connection which started
// the work is not the only one that can watch it. Closing the browser mid-run
// leaves the agent running, which is the behaviour a coding agent needs — a
// reload should not abandon a half-finished edit.
//
// attachments are workspace-relative paths from the upload endpoint. They are
// validated before the lock is taken; describing the images is the run
// goroutine's first job, not this request's — a cold vision helper takes tens
// of seconds per image, and holding the POST (and the timeline) for that used
// to read as a frozen conversation.
//
// clientID is the sending client's own placeholder id, echoed back on
// EvUserMessage so an optimistic UI can reconcile its bubble with the settled
// event. It is passed through, never inspected, and never persisted.
func (s *Session) Start(prompt string, attachments []string, clientID string) (string, error) {
	return s.start(prompt, attachments, clientID, mcpobserve.Metadata{})
}

// StartObserved is Start for a run another observed call initiated (the MCP
// submit tool): the run continues the caller's trace instead of opening a new
// one, so the tool calls the model makes inside it correlate back to the
// inbound request that caused them. The host supplies the origin, trace and
// task metadata. The session assigns SessionID, OwnerID and RunID locally.
func (s *Session) StartObserved(prompt string, attachments []string, clientID string, observed mcpobserve.Metadata) (string, error) {
	return s.start(prompt, attachments, clientID, observed)
}

func (s *Session) start(prompt string, attachments []string, clientID string, observed mcpobserve.Metadata) (string, error) {
	return s.startInput(prompt, attachments, clientID, observed, "")
}

func (s *Session) startInput(prompt string, attachments []string, clientID string, observed mcpobserve.Metadata, inboxID string) (string, error) {
	return s.startOrderedInput(prompt, attachments, nil, "", clientID, observed, inboxID)
}

// StartParts accepts only user data parts; legacy callers keep StartObserved.
func (s *Session) StartParts(prompt string, attachments []string, parts []MessageInputPart, layout, clientID string, observed mcpobserve.Metadata) (string, error) {
	return s.startOrderedInput(prompt, attachments, parts, layout, clientID, observed, "")
}

// StartPartsAs is StartParts for a message with an author: in a group
// conversation the transcript, everyone reading it and the model all see who
// asked, and the asker becomes the run's driver.
func (s *Session) StartPartsAs(author *llm.Author, prompt string, attachments []string, parts []MessageInputPart, layout, clientID string, observed mcpobserve.Metadata) (string, error) {
	return s.startPreparedInput(prompt, attachments, parts, layout, clientID, observed, "", nil, nil, author)
}

// StartRetryAs is StartPartsAs for a page's "retry" after a failed run: the
// same words reach the model as any message ("继续"), and the message carries
// Retry so the page draws "retried" rather than a bubble the person never
// typed (walkthrough 13).
func (s *Session) StartRetryAs(author *llm.Author, prompt string, attachments []string, parts []MessageInputPart, layout, clientID string, observed mcpobserve.Metadata) (string, error) {
	return s.startPreparedInput(prompt, attachments, parts, layout, clientID, observed, "", nil, nil, author, func(run *activeRun) { run.retry = true })
}

// Driver is who the current run answers to in a group conversation, nil
// when nothing runs or the conversation is not a room's.
func (s *Session) Driver() *llm.Author {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.active == nil {
		return nil
	}
	return s.driver.Clone()
}

func (s *Session) startOrderedInput(prompt string, attachments []string, parts []MessageInputPart, layout, clientID string, observed mcpobserve.Metadata, inboxID string, capture ...func(*activeRun)) (string, error) {
	return s.startOrderedInputContext(nil, prompt, attachments, parts, layout, clientID, observed, inboxID, capture...)
}

func (s *Session) startOrderedInputContext(ctx context.Context, prompt string, attachments []string, parts []MessageInputPart, layout, clientID string, observed mcpobserve.Metadata, inboxID string, capture ...func(*activeRun)) (string, error) {
	return s.startPreparedInput(prompt, attachments, parts, layout, clientID, observed, inboxID, ctx, nil, nil, capture...)
}

func (s *Session) startPreparedInput(prompt string, attachments []string, parts []MessageInputPart, layout, clientID string, observed mcpobserve.Metadata, inboxID string, preparationContext context.Context, prepare func() error, author *llm.Author, capture ...func(*activeRun)) (string, error) {
	var err error
	parts, err = canonicalMCPInput(prompt, attachments, parts, layout)
	if err != nil {
		return "", err
	}
	prompt, attachments, err = normalizeMessageInput(prompt, attachments, parts, layout)
	if err != nil {
		return "", err
	}
	// Configuration synchronization and activation use Session.mu -> Studio.mu order.
	if _, err := s.syncModelConfig(inboxID); err != nil {
		return "", err
	}
	if s.onPlaceholderModel() {
		return "", ErrModelPlaceholder
	}
	if s.studioID != "" {
		if err := s.syncStudioCapabilities(inboxID); err != nil {
			return "", err
		}
	}
	if s.studioID != "" {
		release, err := s.mgr.studio.permit(s.studioID)
		if err != nil {
			return "", err
		}
		release()
		if !s.studioWeb && len(attachments) > 0 {
			return "", errors.New("此 Agent 暂不支持附件")
		}
	}
	if err := s.validateInputFiles(parts); err != nil {
		return "", fmt.Errorf("%w: %v", errMessageInputInvalid, err)
	}
	skillBlocks, skillObserved, armBrowser, err := s.prepareInputSkills(parts)
	if err != nil {
		return "", err
	}
	if observed.TraceID == "" && skillObserved.TraceID != "" {
		// Skill loading supplies a trace link. The caller still owns the
		// entrypoint and task identity, including a schedule continuing this session.
		observed.TraceID = skillObserved.TraceID
	}
	imageBlocks, fileBlocks, byPath, handles, err := s.prepareInputAttachments(attachments, parts)
	if err != nil {
		return "", err
	}
	var pluginFiles map[string]string
	if observed.TaskID == "" && (observed.Entrypoint == "" || observed.Entrypoint == "pogo") {
		pluginFiles = s.pluginAttachments(attachments)
	}

	// A compaction that began when the last run ended is waited out rather
	// than refused: the message is not asked to come back, it starts when the
	// compaction is over (idle_compact.go).
	s.awaitIdleCompaction(preparationContext)
	if err := s.lockAfterRunEnd(preparationContext); err != nil {
		return "", err
	}
	if s.closing {
		s.mu.Unlock()
		return "", ErrNotFound
	}
	if s.active != nil || s.compacting || (s.inboxStarting != "" && s.inboxStarting != inboxID) {
		s.mu.Unlock()
		return "", ErrRunActive
	}
	// A previous write failure may have left a suffix only in memory. Resolve
	// it before opening a new incremental writer, whose count must be a prefix.
	if err := s.persistMessagesLocked(s.agent.Messages()); err != nil {
		s.mu.Unlock()
		return "", fmt.Errorf("failed to persist previous run: %w", err)
	}
	if err := s.recordCostLocked(s.agent.Messages()); err != nil {
		s.mu.Unlock()
		return "", fmt.Errorf("failed to persist previous usage: %w", err)
	}
	// Auto-compaction, the browser twin of the terminal's pre-run check: the
	// same between-runs spot (nothing active — checked above), landing on the
	// same Session.Compact the /compact button uses, so the branch, the events
	// and the persistence are the ones the UI already knows how to render.
	// Run before the run is registered rather than inside it: compaction holds
	// a summarising call, and a run in flight would have to pay for it twice —
	// once in latency, once in the persister's counting. The small race with a
	// concurrent second Start is closed on the far side: Session.Compact
	// refuses when a run has appeared by the time it applies, so the worst case
	// is one wasted summary, never a double application.
	//
	// Not when the gap after the last run already had its attempt at this very
	// conversation: between two requests to the model there is one compaction
	// at most, and a message does not wait for a second try at what just failed.
	fails := s.compactFails
	due := s.agent.CompactThreshold() > 0 && fails < compactCircuit && !s.compactedHereLocked() && s.agent.ShouldCompact()
	s.mu.Unlock()
	if preparationContext != nil && preparationContext.Err() != nil {
		return "", preparationContext.Err()
	}
	if prepare != nil {
		if err := prepare(); err != nil {
			return "", err
		}
	}
	if due {
		// RunTimeout bounds the summarising call the same way it bounds a run:
		// Background alone would make this the one model call in the process
		// with no ceiling.
		if preparationContext == nil {
			preparationContext = context.Background()
		}
		cctx, ccancel := context.WithTimeout(preparationContext, s.mgr.cfg.RunTimeout)
		_, cerr := s.CompactAuto(cctx)
		ccancel()
		s.mu.Lock()
		// Cancel marks the compaction it stops, and the mark is cleared when a
		// compaction takes the session, so with a cancelled call it means this
		// one was stopped by a person.
		stopped := s.idle.stopped && errors.Is(cerr, context.Canceled)
		switch {
		case cerr == nil:
			s.compactFails = 0
		case stopped, errors.Is(cerr, ErrRunActive), errors.Is(cerr, ErrNotFound):
			// Someone pressed stop, a run or another compaction took the
			// session first, or the session is going away. None of them is a
			// failure of compaction, and the breaker counts those alone: the
			// gap after a run draws the same line (idle_compact.go). Counted,
			// three stops switched automatic compaction off for the
			// conversation with nothing said to the person in it.
		default:
			s.compactFails++
			sessionLog(s.ID, "").Warn("auto-compaction failed", "err", cerr)
			if s.compactFails == compactCircuit {
				sessionLog(s.ID, "").Warn("auto-compaction disabled after consecutive failures; the /compact button still works",
					"failures", compactCircuit)
			}
		}
		s.mu.Unlock()
	}
	if preparationContext != nil && preparationContext.Err() != nil {
		return "", preparationContext.Err()
	}
	// An administrator may have changed model policy while automatic
	// compaction was running. Apply it before activating the new run.
	if due {
		if _, err := s.syncModelConfig(inboxID); err != nil {
			return "", err
		}
	}
	if due && s.studioID != "" {
		if err := s.syncStudioCapabilities(inboxID); err != nil {
			return "", err
		}
	}

	s.mu.Lock()
	if s.closing {
		s.mu.Unlock()
		return "", ErrNotFound
	}
	if s.active != nil || s.compacting || (s.inboxStarting != "" && s.inboxStarting != inboxID) {
		s.mu.Unlock()
		return "", ErrRunActive
	}
	// A note can have changed in another conversation, the memory page or a
	// background consolidation while this Session stayed in memory. Install
	// the current index at the actual activation boundary, before taking active.
	if err := s.refreshMemoryPromptLocked(); err != nil {
		s.mu.Unlock()
		return "", err
	}
	runID := randomID(4)
	if isShellNotificationID(inboxID) && !s.shellNotificationPendingLocked(inboxID) {
		s.mu.Unlock()
		return "", errShellNotificationSettled
	}
	if inboxID != "" && !isShellNotificationID(inboxID) {
		i := s.inboxIndexLocked(inboxID)
		if i < 0 || s.inbox[i].Status != "steering" {
			s.mu.Unlock()
			return "", errInboxConflict
		}
		old := s.inbox[i]
		if author == nil {
			// A queued message keeps the author it was sent with.
			author = old.Author.Clone()
		}
		s.inbox[i].RunID = runID
		s.inbox[i].Revision++
		s.inbox[i].UpdatedAt = nowMS()
		if err := s.saveInboxLocked(); err != nil {
			s.inbox[i] = old
			s.mu.Unlock()
			return "", err
		}
		s.publishInboxLocked(s.inbox[i])
	}
	// Recheck availability at the actual activation point. Keep the registry
	// read lease only until active is visible, never while waiting for mu or
	// while compacting/preparing; disable/delete writers then see and cancel it.
	releaseActivation := func() {}
	if s.studioID != "" {
		var err error
		releaseActivation, err = s.mgr.studio.permit(s.studioID)
		if err != nil {
			s.mu.Unlock()
			return "", err
		}
	}
	// The run's context is what replaces "the client disconnected": cancelling
	// it reaches the HTTP request to the model and every bash child process.
	// Two things cancel it besides a person pressing stop, and each leaves its
	// reason on the run: the ceiling, a timer set here, and the idle watchdog,
	// started with the run below. A deadline on the context would do the first
	// and could not say afterwards that it had.
	runParent := preparationContext
	if runParent == nil {
		runParent = context.Background()
	}
	ctx, stopRun := context.WithCancelCause(runParent)
	ctx = llm.WithRetryNow(ctx, s.retryNow)
	// Observation wiring rides the run context: a fresh trace per run unless an
	// observed caller (MCP submit) continued one, with the session's own IDs as
	// the authoritative correlation — never the caller's. The recorder is the
	// manager's current one, read at start; nil means observe nothing.
	traceID := observed.TraceID
	if traceID == "" {
		traceID = mcpobserve.NewID()
	}
	runMeta := mcpobserve.Metadata{
		TraceID: traceID, ParentID: observed.ParentID,
		ParentSpanID: observed.ParentSpanID, TraceFlags: observed.TraceFlags,
		TraceState: observed.TraceState, ClientID: observed.ClientID,
		SessionID: s.ID, RunID: runID, TaskID: observed.TaskID,
		AgentID: s.studioID, AgentName: s.studioName,
	}
	if s.owner != nil {
		runMeta.OwnerID = s.owner.SubjectID
	}
	// A background wake is internal Pogo traffic for telemetry. Retain its
	// original source below when authorizing interactive host tools.
	runMeta.Entrypoint = observed.Entrypoint
	if runMeta.Entrypoint == "" || runMeta.Entrypoint == backgroundNotificationEntrypoint {
		runMeta.Entrypoint = "pogo"
	}
	// The run's own span, when a collector is configured, becomes the parent
	// of what its tools observe (run_trace.go).
	trace := newRunTrace(s.mgr.SpanRecorder(), &runMeta, time.Now())
	ctx = mcpobserve.WithMetadata(ctx, runMeta)
	ctx = s.withProjectGitRun(ctx, observed, author)
	if rec := s.mgr.MCPRecorder(); rec != nil {
		ctx = mcpobserve.WithRecorder(ctx, rec)
	}
	// Skill observation rides the same run context: local usage is the
	// internal caller wherever the run originated. Discovery is recorded
	// after preparation, when this snapshot is handed to the agent loop.
	ctx = skillobserve.WithSource(ctx, "internal", "")
	if rec := s.mgr.SkillRecorder(); rec != nil {
		ctx = skillobserve.WithRecorder(ctx, rec)
	}
	// A client shared between conversations (image descriptions) writes its
	// calls in this run to the usage ledger against this conversation.
	ctx = withUsageSource(ctx, s)
	run := &activeRun{id: runID, done: make(chan struct{}), preparing: true, model: s.cfg.Model, trace: trace}
	if s.plugins != nil {
		run.pluginInput = &pluginRun{session: s, files: pluginFiles}
		ctx = context.WithValue(ctx, pluginRunKey{}, run.pluginInput)
	}
	// A run a background command's result started has nobody in it until a
	// person steers into it (gate.go, RunUnattended).
	s.gate.RunUnattended(observed.Entrypoint == backgroundNotificationEntrypoint)
	// The ceiling counts from here, as the deadline it replaces did: preparation
	// is part of the run. NewManager always sets a limit; a Manager built
	// without one has no ceiling.
	stopWith := stopRun
	// Where a person is in the conversation the ceiling counts the run's own
	// time and not the time it waited for them at a card, and watchRun keeps
	// it (WebGate.Attend). Elsewhere it is plain wall clock, as below.
	watchedCeiling := s.ceilingWatched()
	if limit := s.mgr.cfg.RunTimeout; limit > 0 && !watchedCeiling {
		ceiling := time.AfterFunc(limit, func() { run.halt(abortTimeLimit, limit, stopRun, errRunTimeLimit) })
		stopWith = func(cause error) {
			ceiling.Stop()
			stopRun(cause)
		}
	}
	cancel := func() { stopWith(nil) }
	run.cancel, run.stopWith = cancel, stopWith
	s.setActiveLocked(run)
	// A new run: whatever was waiting at a card, or going, when an earlier
	// process stopped is behind it now (session.Store.StoppedAtConfirmation,
	// InterruptedByRestart). This one is going until it ends (finish).
	s.gate.takeExpired() // a count from before this run is not this run's
	if err := s.store.MarkWaiting(nil); err != nil {
		sessionLog(s.ID, runID).Warn("could not clear the calls waiting for confirmation", "err", err)
	}
	if err := s.store.MarkRunning(runID); err != nil {
		sessionLog(s.ID, runID).Warn("could not record the run as going", "err", err)
	}
	// And a plan to go on at a time is behind it too (resume_later.go).
	s.supersedeResumeLocked()
	s.runBeganLocked()
	s.diveReference = nil
	s.driver = author.Clone()
	s.roomRunStartedLocked(runID, author, prompt)
	if len(capture) > 0 && capture[0] != nil {
		capture[0](run)
	}
	if t := run.computer; t != nil {
		started := time.Now()
		t.startDiveTiming(started)
		t.mu.Lock()
		t.run, t.prompt = runID, prompt
		if t.realtime != nil {
			t.workspace.started = started
		}
		if t.realtime != nil && run.pageText != nil {
			t.prompt = *run.pageText
			t.display.begin(runID, *run.pageText)
		}
		t.mu.Unlock()
		ctx = tools.WithComputer(ctx, t)
		context.AfterFunc(ctx, t.stop)
		// A desktop grant covers this explicit request only. A goal's judge
		// and its next round would run outside that authorization.
		if s.goal != nil && s.goal.State == goalActive {
			s.goal.pause(goalStopped)
			s.goalChangedLocked("paused")
		}
		if s.shellJobs != nil {
			// Deferred shell receipts rearm on the next ordinary human input.
			s.shellNotificationStateLocked().held = true
		}
	} else {
		s.goalRoundStartedLocked(run)
	}
	// Only a host-dispatched event batch may expose watch_decide. Normal
	// conversations and scheduled executions never inherit that schema.
	if err := s.agent.SetSentinelEvent(run.wake != nil); err != nil {
		s.setActiveLocked(nil)
		cancel()
		close(run.done)
		s.reconcileInboxLocked(s.agent.Messages(), "任务准备失败，消息尚未处理。")
		releaseActivation()
		s.mu.Unlock()
		return "", err
	}
	if s.inboxStarting == inboxID {
		s.setInboxStartingLocked("")
	}
	s.touch()
	s.images = append(s.images, handles...)
	a, model, provider := s.agent, s.cfg.Model, s.cfg.Provider
	seesImages := s.cfg.SeesImages
	head := s.store.Head()
	releaseActivation()
	s.mu.Unlock()
	if armBrowser {
		s.Browser().Arm()
	}

	// The first message: images before the text (every provider's preference),
	// file notes after the images, and no text block at all for an
	// attachment-only turn. The image alts are deliberately NOT filled yet:
	// the describe step runs in the goroutine, announced per image, and
	// mutates this slice in place before the message is persisted and run.
	blocks := append(append(imageBlocks, fileBlocks...), llm.Block{Type: llm.BlockText, Text: prompt})
	if prompt == "" {
		blocks = append(imageBlocks, fileBlocks...)
	}
	if parts != nil {
		blocks = orderedInputBlocks(parts, byPath, skillBlocks)
	}
	// A group conversation shows the run what members said since the model
	// last looked, ahead of the request's words (images stay first), and
	// records how far that reaches. It goes into blocks itself: the describe
	// step below fills image alts in place, and first must share that slice.
	var roomThrough int64
	var roomImages []tools.ImageHandle
	blocks, roomThrough, roomImages = s.withRoomEvents(blocks, true)
	s.markRoomShown(roomThrough)
	if len(roomImages) > 0 {
		// Images members shared in the room are this conversation's images
		// too: a model that cannot look at them asks about them by handle.
		s.mu.Lock()
		s.images = append(s.images, roomImages...)
		s.mu.Unlock()
	}
	first := llm.Message{Role: llm.RoleUser, Content: blocks, InboxID: inboxID, RunID: runID, InputLayout: layout, Author: author.Clone(), RoomThrough: roomThrough}
	first.Steering = isShellNotificationID(inboxID)
	first.Retry = run.retry
	if run.wake != nil {
		first.WakeID = run.wake.input.ID
	}
	if run.pageText != nil {
		// An actual browser request: whatever the words begin with, a person
		// sent them. Every other start — a schedule, a hand-off, a wake, a
		// background task's report — leaves the message unmarked.
		sentByPerson(&first)
	}

	// The persister writes the run to disk as it happens: the prompt once the
	// describe step has filled its alts (see the goroutine), then each turn as
	// its events pass through consume. A kill mid-run loses only the
	// in-flight turn; finish() reconciles whatever the persister failed on,
	// since persisted counts only landed appends. The append runs under s.mu,
	// the store's locking protocol — see SetInfo.
	persister := agent.NewTurnPersister(func(ms []llm.Message) error {
		s.mu.Lock()
		defer s.mu.Unlock()
		if err := s.store.AppendAll(ms); err != nil {
			return err
		}
		s.persisted += len(ms)
		// These calls' results are in the transcript now: a restart would
		// find them there (restart_continue.go).
		if err := s.store.ToolsLanded(toolResultIDs(ms)); err != nil {
			sessionLog(s.ID, runID).Warn("could not record the tool calls as done", "err", err)
		}
		return nil
	}, func(err error) {
		s.hub.Publish(Event{Type: EvError, Error: "incremental persist failed; the run is still saved when it ends: " + err.Error()})
	})

	// The checkpoint must land before the run's first write: it is the state
	// a later rewind to this prompt restores to, and the transcript head at
	// this moment is its name. Failure degrades to conversation-only rewind
	// for this point — it never blocks the run.
	if s.shadow != nil {
		if err := s.shadow.Checkpoint(head); err != nil {
			sessionLog(s.ID, runID).Warn("checkpoint failed", "err", err)
		} else if s.held == "" {
			run.review.base = head
		}
	}

	s.hub.Publish(Event{Type: EvRunStart, RunID: runID, Model: model, Provider: provider, Author: author.Clone()})
	// Published rather than merely appended, so a second tab sees the prompt
	// appear as it happens — now literally as it happens, before the describe
	// step. Content gets a copy of the blocks: the goroutine fills the image
	// alts in place, and the event (and the Hub's fold of it) must keep the
	// pre-describe shape. Text stays the prompt alone; ClientID lets the
	// sending client retire the optimistic placeholder it drew before this
	// round-trip.
	s.hub.Publish(Event{Type: EvUserMessage, Text: prompt, Content: append([]llm.Block(nil), blocks...), ClientID: clientID, InboxID: inboxID, RunID: runID, Steering: first.Steering, Retry: first.Retry, InputLayout: layout, MessageOrigin: first.Origin, Author: author.Clone()})

	go func() {
		defer close(run.done)
		defer cancel()
		if run.wake != nil {
			defer run.wake.finish()
		}
		ceiling := time.Duration(0)
		if watchedCeiling {
			ceiling = s.mgr.cfg.RunTimeout
		}
		go s.watchRun(ctx, run, s.mgr.cfg.RunIdleTimeout, ceiling, stopRun)
		// Step one for a text-only conversation model: each image gets the
		// description it will carry for the rest of the session. Announced per
		// image because a cold helper takes tens of seconds — an operation
		// that long owes the user a visible step, not a spinner-less wait.
		// Sequential on purpose: the helper may be one local model, and
		// parallel calls would fight over it. blocks is indexed directly so
		// the alts land in the slice first.Content actually holds.
		if !seesImages && (len(imageBlocks) > 0 || len(roomImages) > 0) {
			for i := range blocks {
				if blocks[i].Type != llm.BlockImage {
					continue
				}
				ref, name := blocks[i].ImageRef, blocks[i].ImageName
				s.hub.Publish(Event{Type: EvImageDescribeStart, ImageRef: ref, ImageName: name})
				started := time.Now()
				text, ok := s.mgr.describeImage(ctx, s.cwd, ref)
				end := Event{
					Type: EvImageDescribeEnd, ImageRef: ref, ImageName: name,
					DurationMS: time.Since(started).Milliseconds(),
				}
				if ok {
					blocks[i].ImageAlt = text
					end.Text = text
				} else {
					blocks[i].ImageAlt = "（视觉服务当前不可用，可尝试 analyze_image 工具）"
					end.Error = "视觉服务不可用或未配置"
				}
				s.hub.Publish(end)
			}
		}
		persister.Add(first)
		if run.computer == nil && !persister.Failed() && !session.IsNotice(first) {
			s.rearmShellNotifications()
		}
		if run.wake != nil {
			var admissionErr error
			if persister.Failed() {
				admissionErr = errors.New("哨兵输入保存失败，未启动模型")
			} else {
				admissionErr = run.wake.admitted()
			}
			if admissionErr != nil {
				if !persister.Failed() {
					s.mu.Lock()
					a.SetMessages(append(a.Messages(), first))
					s.mu.Unlock()
				}
				run.persistErr = admissionErr
				s.finish(func() { s.hub.Publish(Event{Type: EvRunEnd, EndReason: "aborted", Error: admissionErr.Error()}) })
				return
			}
		}
		if inboxID != "" {
			if persister.Failed() {
				if isShellNotificationID(inboxID) {
					s.holdShellNotifications()
				}
				s.holdQueuedInputs("执行未完成，待处理消息需要点击发送。")
				s.finish(func() {
					s.hub.Publish(Event{Type: EvRunEnd, StopReason: "aborted", EndReason: "aborted", Error: "消息保存失败，未开始执行。"})
				})
				return
			}
			if err := s.markInboxDelivered(first); err != nil {
				// Add succeeded but the receipt did not. Keep the agent's history
				// aligned with its transcript without making a provider call.
				a.SetMessages(append(a.Messages(), first))
				s.holdQueuedInputs("执行未完成，待处理消息需要点击发送。")
				s.finish(func() {
					s.hub.Publish(Event{Type: EvRunEnd, StopReason: "aborted", EndReason: "aborted", Error: "收件状态保存失败，未开始执行。"})
				})
				return
			}
		}
		// active reserves the session while the bounded network check runs.
		// External MCP stays pinned. Interactive sessions can pick up saved
		// local plugin settings at the next safe point in the loop.
		modelCtx := s.refreshMCP(ctx)
		s.mu.Lock()
		if ctx.Err() == nil {
			s.recordSkillDiscovery(ctx)
		}
		if run.workflowModelRecovery != nil {
			modelCtx = llm.WithRateLimitWaitObserver(modelCtx, func(delay time.Duration) func() {
				resume := awPauseForRateLimit(ctx)
				clear := s.hub.beginWorkflowRateLimitWait(run.id, delay)
				return func() {
					clear()
					resume()
				}
			})
		}
		if run.pageText != nil {
			first.RequestSuffix = s.webServiceInputSuffix(*run.pageText)
		}
		events := a.RunMessageWithModelRecovery(modelCtx, first, s.planNoticeAtStart(a, run.steering), run.workflowModelRecovery)
		run.preparing, run.steering = false, nil
		s.mu.Unlock()
		end := s.consume(events, persister, run)
		if run.computer != nil {
			end.DiveTiming = run.computer.diveTiming(run.id, end.EndReason)
			s.mu.Lock()
			s.pendingDiveTiming = end.DiveTiming.Clone()
			s.mu.Unlock()
		}
		if run.workflowModelRecovery != nil && preparationContext != nil && errors.Is(context.Cause(preparationContext), errAWExecutionTimeout) {
			end.StopReason, end.EndReason = string(llm.StopAborted), string(agent.EndAborted)
			end.AbortReason, end.Error = abortTimeLimit, awTimeoutMessage(preparationContext)
		}
		run.trace.end(end, time.Now())
		completed := end.EndReason == string(agent.EndCompleted) && end.Error == "" && !persister.Failed()
		if run.computer == nil && (!completed || ctx.Err() != nil) {
			s.holdQueuedInputs("执行未完成，待处理消息需要点击发送。")
		}
		// The browser task gate closes with the run that opened it: page
		// operations are granted per task, and the next ordinary prompt must
		// find them closed without anyone remembering to close them.
		s.browser.Disarm()
		if run.computer != nil {
			recoverable := end.EndReason == string(agent.EndComputerDecision) && end.DiveTiming != nil &&
				end.DiveTiming.Outcome == "failed" && !persister.Failed()
			if (completed || recoverable) && run.pageText != nil && ctx.Err() == nil {
				ref := run.computer.completedReference(run.id, *run.pageText, end.DiveTiming)
				s.mu.Lock()
				s.diveReference = ref
				s.mu.Unlock()
			}
			run.computer.display.end(run.id, false)
			run.computer.stop()
		}
		// Read before finish: once it returns, another run may start writing.
		answered := s.roomAnswerLine(runID)
		s.finish(func() {
			s.publishAgentEnd(run, end)
			if s.room != nil {
				s.mu.Lock()
				answered.Author = s.driver.Clone()
				s.mu.Unlock()
				if _, err := s.appendRoomEntry(answered); err != nil {
					sessionLog(s.ID, run.id).Warn("could not add to the room log", "err", err)
				}
			}
		})
		if run.computer != nil {
			// Never carry a desktop task into an ordinary run or idle helper.
			return
		}
		if run.fallback != "" {
			s.goOnWithFallback(run.fallback)
		}
		// A round of the goal that ended normally is judged, and the next
		// one starts when the goal is not met (goal.go).
		s.afterGoalRound(run)
		if completed && ctx.Err() == nil {
			s.startNextQueuedInput()
			if s.userInput != nil {
				s.userInput.recoverAnswers()
			}
			// With nothing queued to start, the gap is the time to compact.
			s.compactWhenIdle()
		}
	}()
	return runID, nil
}

// consume forwards loop events to the Hub, feeding the persister first: a
// message enters the transcript at the moment it enters the conversation, not
// at the end of the run. This is the third consumer of the same event stream,
// after the terminal renderer and the tests.
func (s *Session) consume(events <-chan agent.Event, persister *agent.TurnPersister, run *activeRun) Event {
	var end Event
	var observe func(Event)
	if run != nil {
		observe = run.observe
	}
	for e := range events {
		persister.OnEvent(e)
		if e.SteerAck != nil && persister.Failed() {
			if isShellNotificationID(e.Message.InboxID) {
				s.holdShellNotifications()
			}
			e.SteerAck <- errors.New("引导消息保存失败，已停止执行")
			continue
		}
		carryOverhead := false
		var overheadTotal int64
		var overheadParts []agent.OverheadPart
		if e.Kind == agent.EventTurnStart {
			// Deferred MCP declarations and Skill-bound groups can change
			// between model requests, and refreshes at the run boundary update
			// the hub without an event. Keep the context breakdown aligned
			// with the current view, and carry it to connected clients
			// whenever the stream has not delivered this figure yet.
			overheadTotal, overheadParts = s.agent.OverheadBreakdown()
			carryOverhead = s.hub.OverheadUnstreamed(overheadTotal, overheadParts)
		}
		// A subagent made its calls in a process of its own; what it reported
		// is written to the usage ledger here. One sent to the background is
		// written when it completes (onBgComplete).
		if e.Kind == agent.EventToolEnd {
			if run != nil {
				switch d := e.ToolDetails.(type) {
				case tools.EditDetails:
					s.captureReceipt(&run.review, d.Path, d.BeforeBlob, d.AfterBlob)
				case tools.WriteDetails:
					s.captureReceipt(&run.review, d.Path, d.BeforeBlob, d.AfterBlob)
				}
				switch d := e.ToolDetails.(type) {
				case tools.BashDetails:
					if !d.Background {
						readOnly, _ := tools.ReadOnlyCommand(d.Command, d.Workdir, tools.ReadScope{Cwd: s.cwd})
						run.review.opaque = run.review.opaque || !readOnly
					}
				case tools.SubagentDetails:
					run.review.opaque = run.review.opaque || (!d.Background && d.Mode != "explore")
				}
			}
			if d, ok := e.ToolDetails.(tools.SubagentDetails); ok && !d.Background {
				s.recordChildUsage(d)
			}
		}
		// What the run read from outside the conversation (external_input.go).
		s.observeOutside(e)
		// What the run finished, as spans when a collector is configured.
		if run != nil {
			run.trace.observe(e, time.Now())
		}
		if e.Kind == agent.EventImagesRetired && e.ImagesRetired != nil {
			// The budget stopped sending a batch of older images as pixels.
			s.hub.Publish(Event{Type: EvImagesRetired, ImagesRetired: e.ImagesRetired})
			continue
		}
		if e.Kind == agent.EventFinishReview && e.FinishReview != nil {
			s.hub.Publish(Event{Type: EvReview, Review: e.FinishReview})
			continue
		}
		if e.Kind == agent.EventRetry && e.Retry != nil {
			// The loop discarded a cut-off reply and is asking again. Same frame
			// as the model client's own retries, which reach the hub directly.
			s.hub.Publish(retryEvent(*e.Retry))
			continue
		}
		we, ok := fromAgentEvent(e)
		if !ok {
			continue
		}
		if carryOverhead && we.Type == EvTurnStart {
			we.OverheadTokens, we.OverheadBreakdown = &overheadTotal, overheadParts
		}
		if we.Type == EvRunEnd {
			end = we
			continue
		}
		if observe != nil {
			observe(we)
		}
		if we.Type == EvToolStart && run != nil {
			run.toolCalls++
		}
		s.hub.Publish(we)
		if run != nil && run.computer != nil && run.computer.display != nil && we.Type == EvMessage {
			run.computer.display.reply(run.id, we)
		}
		var deliveryErr error
		if e.Kind == agent.EventSteer && e.Message.InboxID != "" {
			deliveryErr = s.markInboxDelivered(e.Message)
		}
		if e.SteerAck != nil {
			e.SteerAck <- deliveryErr
		}
		if we.Type == EvTurnStart {
			s.spendAutoTurn()
			s.planNoticeMidRun()
		}
	}
	if end.Type == "" {
		end = Event{Type: EvRunEnd, StopReason: "aborted", EndReason: string(agent.EndAborted)}
	}
	run.stopReason(&end)
	s.finishTurnReview(run)
	end.Unconfirmed = s.gate.takeExpired()
	if s.hub.HasCompactions() {
		end.ContextPrompt = newContextPrompt(s.agent.Messages(), s.agent.OverheadTokens())
	}
	if end.Limit != nil && (run == nil || run.computer == nil) {
		end.Limit.Fallback = s.fallbackFor(run)
	}
	return end
}

// The closing frame follows usage settlement. The session remains reserved
// while the hooks snapshot this run's history and schedule its continuations.
func (s *Session) publishAgentEnd(run *activeRun, end Event) {
	if run.observe != nil {
		run.observe(end)
	}
	s.hub.Publish(end)
	s.planRunEnded()
	if run.computer != nil {
		// Skip fallback, automatic resume, follow-ups, memory extraction
		// and recaps, even on success. No helper model inherits the grant.
		return
	}
	if end.Limit != nil && end.Limit.Fallback != "" {
		run.fallback = end.Limit.Fallback
	} else {
		s.planResume(end, run)
	}
	s.goalRoundEnded(run, end)
	for _, message := range end.Undelivered {
		if strings.HasPrefix(message, bgNotificationMarker) {
			s.queueBgNotification(message)
		}
	}
	// A Sentinel wake identifies its own run even if an old worker's
	// retained session link was unavailable when the conversation reopened.
	if run.wake == nil {
		s.maybeFollowups(end)
	}
	s.maybeDistillMemory(end)
	s.maybeRecap(end, run)
}

// A request made after run_end may need to wait for the remaining local
// bookkeeping. A genuinely running model is still rejected by the caller.
// A successful return holds s.mu, including when another run won the slot.
func (s *Session) lockAfterRunEnd(ctx context.Context) error {
	s.mu.Lock()
	for s.active != nil && s.active.closing != nil {
		closed := s.active.closing
		s.mu.Unlock()
		if ctx == nil {
			<-closed
		} else {
			select {
			case <-closed:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		s.mu.Lock()
	}
	return nil
}

// spendAutoTurn counts down a turn-limited auto mode and announces the reversion.
// Letting it lapse silently is the failure this exists to prevent: the gate would
// re-arm without anything on screen changing.
func (s *Session) spendAutoTurn() {
	from, state, reverted := s.policy.TurnStarted()
	if !reverted {
		return
	}
	s.hub.Publish(Event{
		Type: EvPolicyReverted, Policy: &state,
		From: string(from), To: state.Mode, Reason: "the auto-mode turn budget ran out",
	})
}

// finish persists whatever the run added and clears the active slot.
//
// Reading the agent's messages here is safe because the event channel is closed,
// which happens after the loop's final append. Doing it mid-run would be a data
// race, which is why persistence is per-run rather than per-turn.
func (s *Session) finish(announce func()) {
	s.mu.Lock()
	run := s.active
	msgs := s.agent.Messages()
	err := s.persistMessagesLocked(msgs)
	// Recorded here for the same reason the messages are: the channel is closed, so
	// reading the agent's counters is safe on this goroutine and nowhere else.
	if err == nil {
		err = s.recordCostLocked(msgs)
	}
	err = errors.Join(err, s.agent.SetSentinelEvent(false))
	if run != nil {
		run.persistErr = errors.Join(run.persistErr, err)
	}
	// The run is over, unless the server stopping ended it: then it is
	// interrupted, as if the process had ended under it, and says so after
	// the restart (session.Store.InterruptedByRestart).
	if run == nil || !run.stoppedBy(abortRestart) {
		if err := s.store.MarkRunning(""); err != nil {
			runID := ""
			if run != nil {
				runID = run.id
			}
			sessionLog(s.ID, runID).Warn("could not record the run as ended", "err", err)
		}
	}
	if announce != nil {
		run.closing = make(chan struct{})
		s.mu.Unlock()
		announce()
		s.mu.Lock()
		close(run.closing)
	}
	if run != nil && run.computer != nil {
		// Include messages queued during closing, up to the instant the
		// active slot is released. They require a fresh explicit submission.
		s.holdQueuedInputsLocked("电脑任务已结束，请确认后发送待处理消息。")
	}
	s.releaseShellNotificationsLocked()
	s.setActiveLocked(nil)
	s.reconcileInboxLocked(msgs, "本次执行已结束，消息尚未处理。")
	s.touch()
	finishedRun := ""
	if run != nil {
		finishedRun = run.id
	}
	s.mu.Unlock()
	// A Studio conversation carrying a work item reports the item's runs to
	// its Router (the ledger decides; see assistantWorkerFinished). Off the
	// run goroutine: delivery restores and wakes another session.
	if finishedRun != "" && s.mgr != nil && s.studioID != "" && s.assistant == nil {
		s.mgr.assistantGo(func() { s.mgr.assistantWorkerFinished(s, finishedRun) })
	}
	// A Router's run end sends the notices held while it ran
	// (assistant_notices.go).
	if finishedRun != "" && s.mgr != nil && s.studioID != "" && s.router() {
		s.mgr.assistantGo(func() { s.mgr.assistantDeliverNotices(s.owner, s.studioID, false) })
	}
	// The account's own assistant: its items' runs report, its own run end
	// sends the notices held meanwhile (super_assistant_work.go).
	if finishedRun != "" && s.mgr != nil && s.studioID != "" {
		s.mgr.assistantGo(func() { s.mgr.superRunEnded(s, finishedRun) })
	}

	if err != nil {
		s.hub.Publish(Event{Type: EvError, Error: "failed to persist session: " + err.Error()})
	}
	_, _ = s.SyncModelConfig()
	if s.studioID != "" {
		s.syncStudioCapabilitiesAtIdle()
	}
	s.resumeShellNotifications()
	// A review of the changes asked for while this run went (code_review.go).
	s.startQueuedCodeReview()
}

func (s *Session) persistMessagesLocked(msgs []llm.Message) error {
	if len(msgs) <= s.persisted {
		return nil
	}
	if err := s.store.AppendAll(msgs[s.persisted:]); err != nil {
		return err
	}
	s.persisted = len(msgs)
	return nil
}

// recordCostLocked writes the tokens spent since the last such record, and must be
// called with s.mu held and no run in flight — it reads the agent's counters, which
// the run goroutine writes without a lock.
//
// Shared by finish and Compact rather than copied into both, because they both move
// s.recorded: a second copy of this would eventually double-count a call or skip
// one, and the symptom would be a cost report that is quietly wrong rather than a
// failure anyone notices. The CLI keeps one such closure for the same reason.
func (s *Session) recordCostLocked(msgs []llm.Message) error {
	nextRecorded := s.recorded
	st, ok := session.UsageDelta(&nextRecorded, s.agent.Usage(), s.agent.Delegated())
	if !ok && s.pendingDiveTiming == nil {
		return nil
	}
	st.DiveTiming = s.pendingDiveTiming
	// A snapshot rather than a delta, so it is attached here rather than threaded
	// through UsageDelta; see the matching note in main.go.
	comp := session.Compose(msgs, s.agent.OverheadTokens())
	comp.Measured = s.agent.LastInput()
	comp.Cleared = s.agent.ClearedFromPrompt()
	st.Composition = &comp
	if err := s.store.AppendStats(st); err != nil {
		return err
	}
	s.pendingDiveTiming = nil
	s.recorded = nextRecorded
	// In a group conversation the same figure goes to the room's ledger,
	// against whoever started the run.
	s.roomSpendLocked(st)
	return nil
}

// errMessageUnknown is rewind's not-found: the timeline id the client sent is
// not a user message this session still has.
var errMessageUnknown = errors.New("message not found on the timeline")

// errFilesUnavailable is rewind's "you asked for file restoration but this
// point has no checkpoint": the snapshot predates the feature, or it failed
// to land when the run started. The conversation can still rewind; the files
// cannot follow.
var errFilesUnavailable = errors.New("no file checkpoint for that point")

// RewindPreview reports what restoring files for a rewind to messageID would
// do, without touching anything. available is false when the point has no
// checkpoint to restore to.
func (s *Session) RewindPreview(messageID string) (changes []FileChange, available bool, err error) {
	if s.shadow == nil {
		return nil, false, nil
	}
	k, ok := s.hub.UserMessageOrdinal(messageID)
	if !ok {
		return nil, false, errMessageUnknown
	}
	s.mu.Lock()
	point, ok := s.store.RewindPoint(k)
	s.mu.Unlock()
	if !ok {
		return nil, false, errMessageUnknown
	}
	changes, available = s.shadow.Preview(point)
	// What a rewind of this conversation would restore: its own folder's
	// files (rewind_scope.go).
	return s.scopedChanges(changes), available, nil
}

// Rewind abandons the branch from a user message onwards: the message itself,
// every turn that answered it, and everything after, all become unreachable
// from the session's head. Nothing is deleted — the transcript is append-only,
// so the abandoned records stay in the file as an unreachable branch — but the
// agent, the usage counters and every client's next snapshot all continue
// from the fork. A run in flight blocks it, the same way it blocks SetModel:
// the loop would go on appending to a branch nobody can see.
//
// mode chooses what the rewind acts on. RewindBoth restores the workspace to the
// checkpoint taken when that message was sent — modified files go back, deleted
// ones return, ones created afterwards are removed — and then forks. The restore
// runs before the fork and under the same lock, so that rewind is all-or-nothing:
// a failed restore leaves the conversation alone, and no run can slip into the
// gap between the two.
//
// RewindFiles is not a weaker RewindBoth, it is a different operation: put the
// files back, leave the conversation where it is. Claude Code's rewind menu and
// Roo's restore dialog both offer it, and the reason is that the two things a
// person wants to undo are not always the same thing — a turn whose reasoning was
// useful but whose edit was wrong is the common case. All-or-nothing still holds
// within each mode; it was never a claim that the two halves cannot be asked for
// separately.
//
// paths narrows a file restore to a subset. Empty means the whole checkpoint.
func (s *Session) Rewind(messageID string, mode RewindMode, paths []string) error {
	switch mode {
	case RewindChat, RewindFiles, RewindBoth, RewindTurn, RewindTurnFile, RewindRedo:
	default:
		return fmt.Errorf("%w: %q (want chat, files, both, turn or redo)", errRewindMode, mode)
	}
	k, ok := s.hub.UserMessageOrdinal(messageID)
	if !ok {
		return errMessageUnknown
	}

	s.mu.Lock()
	if s.closing {
		s.mu.Unlock()
		return ErrNotFound
	}
	if s.active != nil || s.compacting || (s.shellJobs != nil && s.shellJobs.InFlight() > 0) {
		s.mu.Unlock()
		return ErrRunActive
	}
	if err := s.settleShellReceiptsLocked(); err != nil {
		s.mu.Unlock()
		return err
	}
	point, ok := s.store.RewindPoint(k)
	if !ok {
		// The hub and the store count by the same rule, so this is a drift
		// bug, not user error — but a failed rewind must change nothing.
		s.mu.Unlock()
		return errMessageUnknown
	}
	if mode == RewindTurn || mode == RewindRedo || mode == RewindTurnFile {
		// A turn's own files taken back, or put back (turn_undo.go): the
		// files only, like a "files" rewind, and nothing below applies for
		// the same reason.
		undone, kept, err := false, false, error(nil)
		switch {
		case s.shadow == nil:
			err = errFilesUnavailable
			if mode == RewindRedo {
				err = errRedoUnavailable
			}
		case mode == RewindRedo:
			err = s.redoTurnFilesLocked(k, messageID)
		case mode == RewindTurnFile:
			err = s.restoreTurnReviewLocked(messageID, paths, false, true, nil)
		default:
			var abs []string
			if abs, err = s.folderPaths(paths); err == nil {
				kept, err = s.undoTurnLocked(k, messageID, abs)
				undone = err == nil
			}
		}
		if err == nil {
			s.touch()
		}
		s.mu.Unlock()
		if err == nil && mode != RewindTurnFile {
			s.hub.Publish(Event{Type: EvTurnFiles, MessageID: messageID, Undone: undone, Restorable: kept})
		}
		return err
	}
	if mode == RewindFiles || mode == RewindBoth {
		if s.shadow == nil {
			s.mu.Unlock()
			return errFilesUnavailable
		}
		// The conversation's own folder, not the whole workspace the
		// checkpoints cover (rewind_scope.go).
		if err := s.restoreFilesLocked(point, paths); err != nil {
			s.mu.Unlock()
			if errors.Is(err, errNoCheckpoint) {
				return errFilesUnavailable
			}
			return err
		}
	}
	if mode == RewindFiles {
		// Nothing below applies: the transcript did not move, so the agent's
		// messages, the usage totals and the persistence baselines are all still
		// correct. Touching them here would be the bug this early return exists
		// to avoid — SetMessages on an unchanged history would re-append the
		// whole branch on the next finish().
		s.touch()
		s.mu.Unlock()
		return nil
	}
	if err := s.store.Fork(point); err != nil {
		s.mu.Unlock()
		return err
	}
	history := s.store.TimedMessages("")
	promptHistory := s.store.PromptTimedMessages("")
	usage, delegated := s.store.UsageTotals()
	usage = withDiagramRepairSpend(usage, s.store.Path())
	// Undo records after the fork point went with the turns they were about.
	undone, restorable, _ := s.store.TurnUndos("")
	reviews := s.store.TurnReviews()
	msgs := make([]llm.Message, 0, len(promptHistory))
	for _, t := range promptHistory {
		msgs = append(msgs, t.Message)
	}
	s.agent.SetMessages(msgs)
	s.agent.SetUsage(usage, delegated)
	// The persistence baselines move with the agent: without that the next
	// finish() would append the whole surviving branch as if it were new, and
	// UsageDelta would re-record the surviving turns' tokens as a delta.
	s.persisted = len(msgs)
	s.recorded = session.Recorded{Usage: usage, Delegated: delegated}
	s.touch()
	// The tool view followed the surviving branch (a Skill loaded or a tool
	// selected after the rewind point is gone with it), and so does its cost.
	s.hub.SetOverhead(s.agent.OverheadBreakdown())
	// A recap describes the branch being left, like the chips Reset drops.
	s.recapOutdatedLocked()
	s.mu.Unlock()

	// The fork does NOT sweep the uploads only the abandoned branch
	// referenced. Attachments are message-bound, not workspace state: the
	// composer's draft rides back as path chips reusing the same bytes, so a
	// re-send uploads nothing and the rewind itself waits on nothing. The
	// files' cleanup is the session's own delete (gcSessionUploads), the same
	// as every other upload.

	// Reset before publishing, so the event only ever meets rebuilt state.
	s.hub.Reset(history, usage)
	s.hub.SetCompactions(s.store.Compactions(""))
	s.hub.SetTurnFiles(undone, restorable)
	s.hub.seedTurnReviews(reviews)
	if s.hub.HasCompactions() {
		s.hub.EstimateContext(newContextPrompt(msgs, s.agent.OverheadTokens()))
	}
	s.hub.Publish(Event{Type: EvRewound})
	return nil
}

// Compact replaces model context with a summary and appends a checkpoint to the
// visible transcript. Unlike Rewind it never forks or hides real messages.
//
// The summarising network call cannot run under s.mu — the snapshot endpoint takes
// that lock and the browser would freeze. A compacting reservation blocks competing
// mutations while snapshots remain readable. The commit hook persists the checkpoint
// before Agent swaps context; failures leave both the transcript and context unchanged.
func (s *Session) Compact(ctx context.Context) (agent.CompactResult, error) {
	return s.compact(ctx, 0, "", compactManual)
}

func (s *Session) CompactWithInstructions(ctx context.Context, instructions string) (agent.CompactResult, error) {
	return s.compact(ctx, 0, instructions, compactManual)
}

// CompactAuto is the pre-run check's shape: the same summary of the head plus a
// verbatim tail (agent.CompactKeepRecent), for the same reason the terminal's
// automatic path keeps one — the /compact button is a trade a person chose, a
// threshold is not, and the automatic path errs on keeping more.
func (s *Session) CompactAuto(ctx context.Context) (agent.CompactResult, error) {
	return s.compact(ctx, agent.CompactKeepRecent, "", compactBeforeRun)
}

// compact is the one body behind the entry points. kind says who asked: a
// person, or the threshold, and for the threshold at which of its two moments.
// It changes nothing about what is done. It is carried so the interface can say
// which it was, and so a compaction in the gap after a run can be told from the
// others while it holds the session (idle_compact.go).
//
// Once the reservation is taken, the compaction is announced (compact_start)
// and whatever happens next — a checkpoint, a refusal to replace anything, a
// cancellation, a failure to save — ends with exactly one compact_end. The
// returns before the reservation announce nothing: nothing started.
func (s *Session) compact(ctx context.Context, keep int64, instructions string, kind compactKind) (res agent.CompactResult, err error) {
	return s.compactAimed(ctx, keep, instructions, kind, nil)
}

// compactAimed is compact, with the message the person aimed it at when they
// did (compact_at.go); aim is nil for every other compaction, and the body is
// then exactly what it was.
func (s *Session) compactAimed(ctx context.Context, keep int64, instructions string, kind compactKind, aim *compactAim) (res agent.CompactResult, err error) {
	auto := kind != compactManual
	if err := s.lockAfterRunEnd(ctx); err != nil {
		return agent.CompactResult{}, err
	}
	if s.closing {
		s.mu.Unlock()
		return agent.CompactResult{}, ErrNotFound
	}
	if s.active != nil || s.compacting {
		s.mu.Unlock()
		return agent.CompactResult{}, ErrRunActive
	}
	releaseActivation := func() {}
	if keep > 0 && s.studioID != "" {
		var err error
		releaseActivation, err = s.mgr.studio.permit(s.studioID)
		if err != nil {
			s.mu.Unlock()
			return agent.CompactResult{}, err
		}
	}
	if err := s.persistMessagesLocked(s.agent.Messages()); err != nil {
		releaseActivation()
		s.mu.Unlock()
		return agent.CompactResult{}, err
	}
	if err := s.recordCostLocked(s.agent.Messages()); err != nil {
		releaseActivation()
		s.mu.Unlock()
		return agent.CompactResult{}, err
	}
	if err := s.settleShellReceiptsLocked(); err != nil {
		releaseActivation()
		s.mu.Unlock()
		return agent.CompactResult{}, err
	}
	a := s.agent
	if aim != nil {
		// Where the message is in the model's context, before anything is
		// reserved or announced: a message that cannot be found is the
		// request's fault, and nothing started.
		if err := s.resolveAimLocked(aim); err != nil {
			releaseActivation()
			s.mu.Unlock()
			return agent.CompactResult{}, err
		}
		ctx = withUsageKind(ctx, "compact_"+string(aim.scope))
	}
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	s.setCompactionLocked(cancel, done)
	s.idle.running, s.idle.stopped = kind == compactIdleGap, false
	releaseActivation()
	s.mu.Unlock()

	before := a.Messages()
	beforeTokens := llm.EstimateTokens(before)
	startedAt := time.Now().UnixMilli()
	running := CompactRun{Auto: auto, Idle: kind == compactIdleGap, StartedAt: startedAt, BeforeTokens: beforeTokens, PromptTokens: a.PromptTokens()}
	if auto {
		running.Threshold = a.CompactThreshold()
	}
	started := running
	s.hub.Publish(Event{Type: EvCompactStart, Compact: &started})
	// applied is whether the context was replaced. It is not "err == nil": a
	// compaction whose cost could not be recorded afterwards still happened.
	applied := false
	defer func() {
		cancel()
		s.mu.Lock()
		s.setCompactionLocked(nil, nil)
		s.idle.running = false
		// A compaction a person asked for that replaced the context closes the
		// breaker, as an automatic one that succeeds does where it is counted
		// (prepare, idle_compact.go). The breaker is open because the
		// summariser failed three times running; the person pressing the
		// button and getting a summary is the news that it works again, and
		// without this the conversation stayed without automatic compaction
		// until the server forgot the session. A manual attempt that fails
		// moves nothing: the person saw it fail, and it says nothing new about
		// the automatic path.
		if applied && !auto {
			s.compactFails = 0
		}
		close(done)
		s.mu.Unlock()
		// After the reservation is released, so that an interface which sends
		// the next message the moment it hears the end is not refused.
		ended := running
		ended.FinishedAt = time.Now().UnixMilli()
		ended.OK, ended.OmittedTurns = applied, res.OmittedTurns
		// Said only when the trial form of the summarising call was in play
		// (agent.Experiments.SummaryPrefix); the default says nothing new.
		if res.SummaryForm == agent.SummaryPrefix || res.DiscardedReplies > 0 {
			ended.SummaryForm, ended.DiscardedReplies = res.SummaryForm, res.DiscardedReplies
		}
		if applied {
			ended.AfterTokens = res.AfterTokens
		} else {
			ended.Reason = compactFailureReason(err)
			if err != nil {
				ended.Error = err.Error()
			}
		}
		s.hub.Publish(Event{Type: EvCompactEnd, Compact: &ended})
		// Manual compaction does not pass through finish(). It is still an idle
		// boundary at which a model update deferred during the summary applies.
		_, _ = s.SyncModelConfig()
		if s.studioID != "" {
			s.syncStudioCapabilitiesAtIdle()
		}
	}()
	var compaction session.CompactionView
	commit := func(msgs []llm.Message) error {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.closing {
			return ErrNotFound
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		record := session.Compaction{
			Instructions: instructions,
			Before:       len(before), BeforeTokens: beforeTokens, AfterTokens: llm.EstimateTokens(msgs),
			StartedAt: startedAt, FinishedAt: time.Now().UnixMilli(), Messages: msgs,
		}
		if len(msgs) > 0 {
			record.Summary, _ = agent.CompactionContinuationSummary(msgs[0])
		}
		if aim != nil {
			aim.record(&record, msgs)
		}
		var err error
		compaction, err = s.store.AppendCompaction(record)
		return err
	}
	if aim != nil {
		res, err = a.CompactAt(ctx, aim.at, aim.scope, commit, instructions)
	} else {
		res, err = a.CompactWithCommitInstructions(ctx, keep, commit, instructions)
	}
	s.mu.Lock()
	msgs := a.Messages()
	if err != nil {
		// Even a rejected or cancelled summary incurred usage. Keep its cursor
		// retryable if recording fails; the conversation is still unchanged.
		costErr := s.recordCostLocked(msgs)
		s.mu.Unlock()
		return res, errors.Join(err, costErr)
	}
	// The persistence baseline follows model context; new real messages still append
	// to the complete visible transcript after its checkpoint.
	s.persisted = len(msgs)
	// The summarising call is spend that already happened, so it is recorded now
	// rather than left for the next finish(): a session compacted and then closed or
	// evicted would otherwise lose it. The CLI's /compact does the same.
	costErr := s.recordCostLocked(msgs)
	s.touch()
	// The tool view follows the compacted context: restored Skills keep their
	// tools, selections whose describe results were summarised are gone.
	s.hub.SetOverhead(a.OverheadBreakdown())
	s.mu.Unlock()

	applied = true
	s.hub.Publish(Event{Type: EvCompacted, Compaction: &compaction, ContextPrompt: newContextPrompt(msgs, a.OverheadTokens())})
	return res, costErr
}

// compactFailureReason names why a compaction replaced nothing, as one of the
// CompactFailed* identifiers. The order matters in one place: a cancelled call
// often surfaces wrapped in whatever the provider client was doing, so
// cancellation and timeout are looked for before anything else is read into
// the error.
func compactFailureReason(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, context.Canceled), errors.Is(err, ErrNotFound):
		return CompactFailedCancelled
	case errors.Is(err, context.DeadlineExceeded):
		return CompactFailedTimeout
	case errors.Is(err, agent.ErrNothingToCompact):
		return CompactFailedNothing
	case errors.Is(err, agent.ErrNotSmaller):
		return CompactFailedNotSmaller
	case errors.Is(err, agent.ErrEmptySummary):
		return CompactFailedEmpty
	case errors.Is(err, agent.ErrIncompleteSummary):
		return CompactFailedIncomplete
	case errors.Is(err, agent.ErrRaced), errors.Is(err, agent.ErrRunActive):
		return CompactFailedChanged
	case llm.IsContextOverflow(err):
		return CompactFailedTooLarge
	}
	return CompactFailedOther
}

// Steer delivers a message into the run that is in flight. It reports whether
// there was one to deliver.
//
// The publish happens in the loop, not here: the message enters the conversation
// at a turn boundary the loop chooses, and putting it on the timeline any earlier
// would show it in a place the model never saw it.
func (s *Session) Steer(text string) bool {
	return s.steerText(text, false)
}

func (s *Session) steerText(text string, fromPage bool) bool {
	if strings.TrimSpace(text) == "" {
		return false
	}
	s.mu.Lock()
	if s.closing || s.compacting || s.active == nil || s.active.computer != nil {
		s.mu.Unlock()
		return false
	}
	message := llm.UserText(text)
	if fromPage {
		sentByPerson(&message)
	}
	if fromPage && s.active.pageText != nil {
		message.RequestSuffix = s.webServiceInputSuffix(text)
	}
	if s.active.preparing {
		s.active.steering = append(s.active.steering, message)
		s.mu.Unlock()
		s.gate.RunUnattended(false) // a person is here now
		return true
	}
	// The agent's own lock decides, so there is no window between "is a run
	// active" and "accept this message".
	if !s.agent.SteerMessage(message) {
		s.mu.Unlock()
		return false
	}
	s.mu.Unlock()
	s.gate.RunUnattended(false) // a person is here now
	return true
}

// Cancel stops the current run. It reports whether there was one.
//
// Cancellation goes through the run's context, so it reaches the in-flight HTTP
// request and any bash child process. That is the reason the UI cancels through
// this endpoint instead of aborting its own SSE connection: dropping a socket
// leaves `go test` running.
func (s *Session) Cancel() bool {
	s.mu.Lock()
	run := s.active
	compactCancel := s.compactCancel
	cancelledInput := false
	if run == nil && s.inboxStarting != "" {
		cancelledInput = s.cancelStartingInputLocked()
	}
	if run == nil && compactCancel != nil {
		// So that what follows it can tell a stop from a failure: the gap's
		// compaction and the one before a run both read it.
		s.idle.stopped = true
	}
	s.mu.Unlock()
	if run == nil {
		if compactCancel != nil {
			compactCancel()
			return true
		}
		return cancelledInput
	}
	run.cancel()
	return true
}

// Close ends this session's lifetime exactly once. Marking it first prevents a
// retained HTTP handler or a late task callback from starting more work while
// cancellation and persistence are draining.
func (s *Session) Close() {
	s.close(true, false)
}

// closeStopping is Close when the server is stopping (Manager.Close): a run
// that is going is interrupted rather than stopped. What waits for a person
// stays waiting on disk, and the conversation says after the restart that the
// restart cut the run off, as it would had the process been killed.
func (s *Session) closeStopping() {
	s.close(true, true)
}

// Constructors that were never published have no ownership of the shared
// transcript or conversation-wide Office identity. Release their private
// resources without impersonating the registered instance's final close.
func (s *Session) closeUnpublished() {
	s.close(false, false)
}

func (s *Session) close(published, stopping bool) {
	s.mu.Lock()
	if s.closeDone != nil {
		done := s.closeDone
		s.mu.Unlock()
		<-done
		return
	}
	done := make(chan struct{})
	s.closeDone, s.closing = done, true
	run, compactCancel, compactDone := s.active, s.compactCancel, s.compactDone
	s.mu.Unlock()
	if published && s.mgr != nil && s.mgr.officeRevokeSession != nil {
		s.mgr.officeRevokeSession(s.ID)
	}
	if run != nil {
		if stopping && run.stopWith != nil {
			run.halt(abortRestart, 0, run.stopWith, errServerStopping)
		} else {
			run.cancel()
		}
	}
	if compactCancel != nil {
		compactCancel()
	}
	s.closeBg()
	s.closeShellJobs()
	if s.userInput != nil {
		s.userInput.Close()
	}
	if run != nil {
		<-run.done
	}
	if compactDone != nil {
		<-compactDone
	}
	if published {
		s.mu.Lock()
		err := s.persistMessagesLocked(s.agent.Messages())
		if err == nil {
			err = s.recordCostLocked(s.agent.Messages())
		}
		s.mu.Unlock()
		if err != nil {
			sessionLog(s.ID, "").Warn("failed to persist while closing", "err", err)
		}
	}
	s.closeTerminal()
	if s.nativeBrowser != nil {
		s.nativeBrowser.Close()
	}
	s.releaseRoomLog()
	s.hub.Close()
	close(done)
}

func (s *Session) wait() {
	s.mu.Lock()
	run := s.active
	s.mu.Unlock()
	if run != nil {
		<-run.done
	}
}

// SetModel switches models between runs, keeping the transcript. Every provider
// here speaks the same wire format and thinking is not replayed, so there is
// nothing model-specific left to translate.
//
// A Studio conversation may switch too — inside its synchronized model-only
// policy. Outside it the switch is refused, and a
// legacy definition (no models field) has exactly its one default model in
// the set. A successful Studio switch is persisted on the binding so a
// restart resumes it.
//
// It refuses during a run: SetClient writes an Agent field with no
// synchronisation, and the value is read by the loop on every turn.
func (s *Session) SetModel(name string) (config.Resolved, error) {
	if s.studioID != "" {
		if _, err := s.SyncStudioModelPolicy(); err != nil {
			return config.Resolved{}, err
		}
	}
	cfg, err := config.Resolve(name)
	if err != nil {
		return config.Resolved{}, err
	}
	studio := s.studioID != ""
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closing {
		return config.Resolved{}, ErrNotFound
	}
	if s.active != nil || s.compacting || s.inboxStarting != "" {
		return config.Resolved{}, ErrRunActive
	}
	if studio {
		// Model policy can synchronize between runs; read its allowlist under mu.
		allowed := false
		for _, m := range s.studioModels {
			if m == cfg.Model {
				allowed = true
				break
			}
		}
		if !allowed {
			return config.Resolved{}, fmt.Errorf("模型 %s 不在此 Agent 允许的模型列表中", cfg.Model)
		}
		cfg = applyStudioEffortFor(cfg, s.assistant)
	}

	// Validate the Agent's idle state without changing its current declaration.
	// Session.mu prevents a run or another model switch from starting between
	// this check, durable binding update and the in-memory commit below.
	if err := s.agent.SetBrowserModelVision(s.cfg.SeesImages); err != nil {
		return config.Resolved{}, err
	}
	if studio {
		// Reject busy/closing sessions before writing, and serialize persistence
		// with the full switch. A failed write changes none of the session views.
		if err := s.mgr.studio.setCurrentModel(s.ID, cfg.Model); err != nil {
			return config.Resolved{}, err
		}
	}
	if err := s.applyModelLocked(cfg); err != nil {
		return config.Resolved{}, err
	}
	return cfg, nil
}

// applyModelLocked changes only model runtime state, leaving tools, skills,
// instructions, approvals and transcript history untouched. Session.mu is held.
func (s *Session) applyModelLocked(cfg config.Resolved) error {
	if err := s.agent.SetDelegationParentModel(cfg.Model); err != nil {
		return err
	}
	if err := s.agent.SetBrowserModelVision(cfg.SeesImages); err != nil {
		return err
	}
	s.installModelLocked(cfg)
	return nil
}

// installModelLocked commits a resolved model after its tool policy is ready.
// The session owns the idle agent or the agent loop's model recovery boundary.
func (s *Session) installModelLocked(cfg config.Resolved) {
	s.agent.SetClient(s.client(cfg))
	s.agent.SetPrice(cfg.Price)
	s.agent.SetToolOutputBudget(agent.ToolOutputBudgetConfig{ContextWindow: cfg.ContextWindow, MaxOutputTokens: cfg.MaxTokens})
	// The clearing threshold follows the model's working window and its automatic
	// compaction point, leaving at most 128K between the two stages. A bad
	// spec was rejected at startup, so the call cannot fail here; a model that
	// declares no window gets the working window alone.
	editCfg, _ := agent.ParseContextEdit(s.mgr.cfg.ContextEdit, cfg.ContextWindow, cfg.WorkingWindow)
	s.agent.SetContextEdit(editCfg)
	// The compaction threshold travels with the model for the same reason.
	if compactCfg, err := agent.ParseCompactSpec(s.mgr.cfg.Compact, cfg.ContextWindow, cfg.WorkingWindow); err == nil {
		s.agent.SetCompact(compactCfg)
	}
	// The gauge measures its bands against the trigger, so it has to move with the
	// model too — otherwise switching from a 262K model to a 1M one leaves the browser
	// colouring against a threshold the session no longer uses.
	trigger := editCfg.Trigger
	overhead, overheadParts := s.agent.OverheadBreakdown()
	s.cfg = cfg
	s.modelConfigPending = false
	s.touch()

	// Publish under the same lock: concurrent successful switches must reach
	// the Hub in commit order, or its model view can regress to an older choice.
	s.hub.Publish(Event{
		Type: EvModelChanged, Model: cfg.Model, Provider: cfg.Provider,
		ContextWindow: cfg.ContextWindow, WorkingWindow: meterWorkingWindow(cfg.ContextWindow, cfg.WorkingWindow),
		ClearTrigger: &trigger, OverheadTokens: &overhead, OverheadBreakdown: overheadParts,
	})
}

// SetPolicy changes the approval mode and broadcasts it, so a second tab sees the
// auto-mode banner immediately.
func (s *Session) SetPolicy(mode Mode, turns int) PolicyState {
	return s.setPolicyBy(mode, turns, "user")
}

// setPolicyBy sets the mode and keeps it in the transcript (approval.go): it
// is session state that outlives an idle eviction and a restart.
func (s *Session) setPolicyBy(mode Mode, turns int, by string) PolicyState {
	state := s.policy.Set(mode, turns)
	s.persistApprovalMode(mode, turns)
	s.hub.Publish(Event{Type: EvPolicyChanged, Policy: &state, By: by})
	switch mode {
	case ModeAuto:
		// Cards already on screen predate the switch and would otherwise wait
		// out the timeout: Decide only gates future calls. Answer them too.
		s.gate.ApproveAll()
	case ModePlan:
		// The cards on screen ask to change something, which plan mode no
		// longer allows.
		s.gate.RefuseAll(PlanRefusal)
	}
	return state
}

// AllowTool and AllowCommand install session-scoped standing grants.
func (s *Session) AllowTool(name string) PolicyState {
	state := s.policy.AllowTool(name)
	s.hub.Publish(Event{Type: EvPolicyChanged, Policy: &state, By: "user"})
	return state
}

func (s *Session) AllowCommand(cmd string) PolicyState {
	state := s.policy.AllowCommand(cmd)
	s.hub.Publish(Event{Type: EvPolicyChanged, Policy: &state, By: "user"})
	return state
}

// Deliberately no Usage accessor here. One existed, took s.mu, and returned
// s.agent.Usage() — but s.mu does not guard the Agent's fields, and the loop
// writes its usage totals from the run goroutine with no lock at all. Nothing
// called it, so -race never saw the race that wiring it up would have created.
//
// The token numbers the UI needs already travel as events: per-turn usage on
// message, the accumulated total on run_end. Anyone adding an endpoint here
// should read agent.Agent.Usage's contract first.
