package web

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/yosukeno/pogo/agent"
	"github.com/yosukeno/pogo/catalog"
	"github.com/yosukeno/pogo/computeruse"
	"github.com/yosukeno/pogo/config"
	"github.com/yosukeno/pogo/identity"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/mcpclient"
	"github.com/yosukeno/pogo/mcpobserve"
	"github.com/yosukeno/pogo/memory"
	"github.com/yosukeno/pogo/session"
	"github.com/yosukeno/pogo/skillruntime"
	"github.com/yosukeno/pogo/skills"
	"github.com/yosukeno/pogo/tools"
	"github.com/yosukeno/pogo/webdeps"
	"github.com/yosukeno/pogo/webservice"
)

// subPaneIf loans the browser pane to this session's children, or withholds
// the loan when the definition's tool selection removed the browser tool.
func subPaneIf(enabled bool, g *BrowserGate) tools.BrowserLink {
	if !enabled {
		return nil
	}
	return subPane{g}
}

// Timeouts that replace "the client hung up" as the way a run ends.
//
// The CLI can rely on a person being present; a server cannot. Since a run
// deliberately survives its originating connection, these are the only things
// standing between a stuck loop and a process that never lets go of it.
//
// DefaultRunTimeout is the ceiling on one run, in wall clock: two hours. It is
// no longer what ends a stuck run — DefaultRunIdleTimeout is, in run_watch.go —
// so it only has to be high enough not to end a working one. The work is
// bounded by the turn limit, 300 by default, and a turn (a model call and the
// tools it asked for) takes ten to twenty seconds at the measured medians, so a
// run that uses its whole allowance takes somewhere between fifty and a hundred
// minutes; two hours lets it finish at twenty-four seconds a turn. The thirty
// minutes this replaced allowed six. (Codex gives a turn one hour.) It is not
// unlimited because some waits never look idle: see run_watch.go.
//
// DefaultIdleTimeout is unrelated to either: it is how long a session nobody
// is using stays loaded in memory.
const (
	DefaultRunTimeout  = 2 * time.Hour
	DefaultIdleTimeout = 15 * time.Minute
)

var (
	// ErrRunActive is the 409 case: one run at a time per session.
	ErrRunActive = errors.New("a run is already in progress for this session")
	ErrNotFound  = errors.New("session not found")
	// ErrModelPlaceholder is a run asked of the installation's stand-in model
	// (config.Provider.Placeholder): nothing is behind it, so the run is
	// refused at once instead of waiting on an address that never answers.
	ErrModelPlaceholder = errors.New("no model is connected yet: this conversation's model is the installation's placeholder; an administrator connects a model service under Models")
)

type Config struct {
	Computers *computeruse.Service
	// WebServices is optional, configured only with a real runtime and gateway.
	WebServices           *webservice.Manager
	WebServicePrivateDirs []string
	// WakeServiceAgents has the Agent on a standing service asked to look into
	// what went wrong with it, as its owner set (web_units_wake.go). A server
	// sets it; a test that does not is not answered by a model it did not ask.
	WakeServiceAgents bool
	// WebDependencies manages the dependency proxy of Web services; nil without one.
	WebDependencies *webdeps.Client
	// WebSearch is the search source (search.json, read at start-up); nil
	// declares web_search to no conversation.
	WebSearch *tools.WebSearchConfig
	// Catalog is the authoritative session-ownership registry (catalog/). Nil
	// keeps the classic single-user mode: no owner anywhere, every session
	// visible to the shared token. Non-nil switches the server to per-user
	// isolation — sessions are created with an owner scope, listed and reached
	// only through it, and each user's workspace and memory live under their own
	// root inside the server tree.
	Catalog *catalog.Store
	// Cwd is the server root, fixed at startup. A session's own working
	// directory is the root or one of its subdirectories (see Create): the path
	// guard is per-session, but it never bites anywhere outside this tree.
	// In multi-user mode each owner's sessions default to their own root under
	// <Cwd>/users/, which is still inside this tree.
	Cwd        string
	SessionDir string
	Model      string
	Retries    int
	MaxTurns   int
	// ToolFailureLimit is the agent's stop-loss for one tool failing call after
	// call (agent/toolfailure.go): at this many failures in a row the model is
	// told to stop retrying, at twice as many the run ends. Zero disables it;
	// serve.go passes -tool-failure-limit.
	ToolFailureLimit int
	// StagnationThreshold is the agent's stop-loss for a run repeating itself
	// (agent/stagnation.go): at this many identical rounds in a row, the same
	// calls with the same arguments and results, the model is told so, at twice
	// as many the run ends. Zero disables it; serve.go passes
	// -stagnation-threshold.
	StagnationThreshold int
	// Native browser worker. Empty URL leaves browser operations unavailable.
	BrowserURL   string
	BrowserToken string
	browser      *nativeBrowserConfig

	// Skills are already discovered by the caller. Loading them here would mean
	// re-scanning per session for no benefit: Cwd is fixed for the whole server,
	// so the set cannot differ between sessions.
	Skills []skills.Skill

	// SkillOptions are the options Skills was loaded with. The set is fixed no
	// longer — the skills sheet can upload a bundle at runtime — and a reload
	// needs the same locations and flags the boot scan used, or the uploaded
	// skill would install into a directory the next scan disagrees with.
	SkillOptions skills.Options

	// ReadRoots are extra directories the read-only tools may reach outside the
	// Cwd tree — tool installs, data mounts — from -read-root / POGO_READ_ROOTS.
	// The skill roots (below) exist so a bundle's instructions stay readable; these
	// exist so the things the instructions point *at* are. Same grant, never
	// writable, and fixed for the whole server like Skills.
	ReadRoots []string
	// Memory is the agent's note store, already resolved by the caller for the same
	// reason Skills is: Cwd is fixed for the whole server, so re-resolving per session
	// could only produce a view that disagrees with the one a session already recorded.
	//
	// Nil is valid and means -no-memory: Store's methods all tolerate a nil receiver,
	// so there is no branch here.
	Memory *memory.Store
	// MemoryAuto enables post-run memory distillation for new interactive sessions.
	MemoryAuto bool

	GateTimeout time.Duration
	// Unattended makes every conversation one nobody is in: confirmation
	// cards expire after GateTimeout and are refused, as in a scheduled task.
	// For evaluations and tests that drive the server with nobody at the page.
	// Off, a conversation a person is in waits for them (WebGate.Attend).
	Unattended bool
	// ResumeGrace is how long after startup a conversation whose time to go
	// on (resume_later.go) came while the server was down, or comes within
	// it, waits: the server finishes coming up first. Zero is 10 seconds.
	ResumeGrace time.Duration
	// RunTimeout is the ceiling on one run in wall clock; zero uses
	// DefaultRunTimeout. RunIdleTimeout ends a run that has shown no activity
	// for that long while nobody was being waited on; zero uses
	// DefaultRunIdleTimeout and a negative value turns the rule off, leaving the
	// ceiling alone. See run_watch.go.
	RunTimeout     time.Duration
	RunIdleTimeout time.Duration
	IdleTimeout    time.Duration

	// ContextEdit is the raw -context-edit spec, resolved per session against that
	// session's model. Kept as the spec rather than a resolved config because "auto"
	// means a fraction of the model's window and the browser can switch models mid-session,
	// so a value resolved once at startup would be wrong after the first switch.
	// Empty means "auto".
	ContextEdit string

	// Compact is the raw -compact spec, kept and resolved for exactly the
	// ContextEdit reasons. Empty means "off" — compaction stays on the /compact
	// button unless the flag armed it.
	Compact string

	// CompactIdle lets an automatic compaction run in the gap after a run, for
	// a conversation someone is watching, instead of making the next message
	// wait for it (idle_compact.go). It only moves the moment: Compact decides
	// whether there is automatic compaction at all, and the check before a run
	// stays as the fallback. Off by zero value, so a test's Manager compacts
	// where it always did; the browser server turns it on.
	CompactIdle bool

	// Experiments are the trial behaviours switched on for every session's
	// agent (agent.Experiments, -experiment). The zero value changes nothing.
	Experiments agent.Experiments

	// Citations stamps every tool result with a source label and asks the model
	// to cite them (agent.CitationSection). Same zero-value convention as
	// other optional features — off unless requested, so a test's Manager
	// produces answers with no [cite:...] headers nobody scripted.
	Citations bool

	// VerifyFinish turns on the agent's completion audit (agent/verifyfinish.go)
	// for every conversation: a run that changed files with write or edit and
	// ran nothing since gets one reminder when the model tries to finish. Off
	// unless -verify-finish asks for it. An Agent whose definition sets
	// verify_finish has it in its own conversations whatever this says.
	//
	// It was on by default for a day. Measured on six tasks with a trap in each
	// (cmd/assistant-eval, finish-v1; DeepSeek, three runs each way) it changed
	// no outcome and cost 28% more model calls, and the extra round held up
	// whatever the user had queued behind it. A cost that was measured against
	// a benefit that was not is off until a model shows the benefit.
	VerifyFinish bool

	// Followups turns on generated follow-up suggestion chips: after a run ends,
	// a model call predicts what the user asks next and publishes it as chips.
	// Same zero-value convention as Citations — off unless the flag asked for
	// it, so a test's Manager never makes a call nobody scripted.
	Followups bool

	// SpillSweepInterval turns on the spill directory's automatic sweeper
	// (web/spillsweep.go): one pass at startup, then one per interval.
	// Same zero-value convention again — off unless the caller asked, because
	// this one *deletes files*, and a test's Manager must never remove
	// anything nobody planted. serveWeb sets DefaultSpillSweepInterval; the
	// manual form (-spill-prune, POST /api/prefs/prune-spill) needs no timer.
	SpillSweepInterval time.Duration

	// ScheduleTickInterval turns on the in-process schedule timer
	// (web/scheduler.go) and is how often it re-reads jobs.json between
	// deadlines — the cadence at which a job added by the CLI or the panel
	// becomes visible to it. The timer stands down by itself when an OS
	// backend owns the triggers, so on a laptop it is inert overlap
	// protection rather than a second clock; it earns its keep in a
	// container, where it is the only clock there is. Zero keeps the
	// goroutine off (tests); serveWeb sets DefaultScheduleTickInterval.
	ScheduleTickInterval time.Duration

	// NewClient overrides how an LLM client is built. It exists so tests can
	// drive a whole run without a network, which is the only way to verify the
	// things that matter here: that a run outlives its connection and that an
	// unanswered approval turns into a tool result instead of a dead loop.
	NewClient             func(config.Resolved, func(llm.RetryInfo)) llm.Client
	workflowRateLimitWait func(context.Context, time.Duration) error

	// MCPClientStore is the mcp.json path — the external MCP servers this
	// agent connects *to* (mcpclient/), the mirror image of ServerOptions.MCP's
	// server surface. Empty leaves the client pool off entirely (tests);
	// serveWeb sets mcpclient.Path(), which is also what the CLI resolves, so
	// both fronts edit and read one file.
	MCPClientStore string
	// SkillRuntime enables the isolated declaration-based prototype. Nil disables it.
	SkillRuntime *skillruntime.Service
}

// Manager is the session registry.
//
// agent.Agent is not safe for concurrent use — its message slice is appended by
// the run goroutine and SetClient writes a field unsynchronised — so each session
// owns one Agent, one tool registry (the path guard is per-registry) and at most
// one run. Concurrency across sessions is unrestricted; within a session it is
// one.
type Manager struct {
	computerProfiles         computerProfiles
	webServicesReady         bool
	webServicePrivateRelease func()
	// lastBuild is when the latest build run that this process saw began, in
	// Unix nanoseconds: what builds missed and is there by now is listed until
	// the next build.
	lastBuild                atomic.Int64
	cfg                      Config
	sentinelMarkers          sync.Map // immutable first-record navigation roles
	backgroundTaskMarkers    sync.Map // immutable first-record schedule execution roles
	backgroundTaskLegacy     sync.Map // confirmed historical roles; bindings are rechecked on read
	sentinelWakeSessions     sync.Map // immutable first user-input host wake marker
	sentinelParents          sync.Map // legacy native receipt projection, keyed by source file fingerprint
	browserDownloadPrefsPath string
	studio                   *studioStore
	plugins                  *pluginStore
	// usage is the server's ledger of model calls (usage_ledger.go); nil
	// when it could not be opened, which leaves calls unmetered.
	usage *usageBook
	// assistant guards assistant-mode ledgers (assistant.go); zero value ready.
	assistant assistantStore
	// reviewed: which memory notes the host vouches for (memory_reviewed.go);
	// consolidation: memory consolidation runs (memory_consolidate.go).
	reviewed      reviewedState
	consolidation consolidationState
	// Bound by the authenticated Web host; model arguments never supply a
	// principal, credential, or arbitrary workflow owner.
	agentWorkflowHost *Server
	eventRuntime      *mcpEventRuntime
	// The authenticated host checks the current operator grant for a personal assistant's owner.
	personalAssistantOperator func(*identity.Scope) bool
	workspaceActor            func(*identity.Scope) (name, instance string)
	// Set by the authenticated Web host (web_workspace_preview_agent.go):
	// whether previews can be viewed at all (that takes sign-in), and the
	// path that lets an Agent's native browser into one start of one.
	agentPreviewsViewable func() bool
	agentPreviewEntry     func(preview string, epoch int, agent string) string
	// Installed once by a configured Web Office host before requests start.
	// The factory binds the live editor tool to trusted conversation identity;
	// unconfigured and non-docs conversations have no Office tool.
	officeForSession    func(id, cwd string, owner *identity.Scope, hub *Hub) tools.OfficeLink
	officeBeforeDelete  func(id string) error
	officeRevokeSession func(id string)
	officeSessionActive func(id string) bool
	// Installed once by the server before requests start: what goes with a
	// conversation once it is deleted, whichever path deletes it (its shares,
	// share.go). Called after ownership has ended, never under m.mu.
	afterSessionDelete func(id string)
	// Internal failure-injection seam for deletion. Production always uses the
	// tools package's scoped remover; no request or configuration can override it.
	spillScopeCleanup func(base, scope string) error
	// File publication protection is independent of whether an Agent selected
	// the docs skill. Omitting an editor tool must not make managed originals
	// writable through a different Agent's command tools.
	officeCommandProtection func(cwd string, owner *identity.Scope) (string, error)
	officeRegisterDocument  func(cwd string, owner *identity.Scope, absolute string) error

	// Derived from cfg.Skills once, because every session needs the same three
	// projections of it and rebuilding them per session is pure waste.
	skillRoots   []string
	skillSection string
	skillNames   []string
	// skillPathFlags are the -skill arguments children are spawned with: each
	// loaded bundle's directory (its SKILL.md path for a bare file). Derived
	// once like the other projections; a child re-loads the bundles itself.
	skillPathFlags []string
	// uiSection states what the answer surface can render (see
	// uiCapabilitiesSection). Built once like the skill projections: the UI's
	// capabilities are fixed for the life of the server.
	uiSection string
	// readRoots is skillRoots plus cfg.ReadRoots — everything the read-only four
	// may reach outside the session's own directory.
	readRoots []string

	// Manifest tools declared by the skill bundles (tools.json), loaded once
	// with the skills they travel with. Three projections for the same reason
	// as the skill ones: every session needs the same set, and a set that
	// changed between sessions would change what a resumed transcript's tool
	// calls mean.
	synthTools   []tools.Tool
	synthCatalog []tools.SynthInfo
	// synthReload is the post-reload hook; see OnSynthReload.
	synthReload func()
	// runtimeSkillChange is the packaged-runtime-Skill counterpart of
	// synthReload; see OnRuntimeSkillChange.
	runtimeSkillChange func()
	synthReadOnly      []string // wire names of read-only declared tools, for the gate
	// skillSnapshot is the observation view of the same skill set: trusted
	// identities plus their read targets, rebuilt with the other projections
	// so a session can never mix an old prompt with new attribution.
	skillSnapshot []skillSnapshotEntry

	// journal is the workspace-wide file pre-image store: one per workspace
	// root, shared by every session in that root so the workspace-changes view
	// sees all of them. Single-user mode has exactly one (the server root);
	// multi-user mode lazily creates one per owner root — see workspaceFor.
	journal        *tools.DirJournal
	reviewReserved func(*Session, string, string) bool

	// shadow is the per-workspace checkpoint store for rewinding files. Nil
	// when git (or the dir) is unavailable: rewind then degrades to
	// conversation-only, which is what it was before checkpoints existed.
	// Per-owner instances in multi-user mode, same as the journal.
	shadow *ShadowRepo

	// mcpPool owns the connections to the external MCP servers mcp.json names
	// (mcpclient.Pool). Nil when MCPClientStore is empty — the feature is off,
	// and sessions project nothing. Sessions snapshot it at creation; the pool
	// outlives them and dies with Close.
	mcpPool *mcpclient.Pool

	// Per-account MCP credentials (users.json "mcp_tokens"): an account with
	// overrides gets sessions backed by its own pool, so the bearer token the
	// connection authenticates with is the account's own — the shared pool's
	// credential is never spent on someone else's run. mcpTokenFor enumerates
	// the live overrides (keyed by the owner's identity.Scope); SetMCPUserTokens
	// arms it once the auth store exists. Accounts without overrides, and
	// owner-less sessions, keep using mcpPool unchanged.
	mcpOwnerMu    sync.Mutex
	mcpBase       mcpclient.Config
	mcpTokenFor   func() map[identity.Scope]map[string]string
	mcpOwnerPools map[string]*mcpclient.Pool
	// mcpAccountCount says how many people can own a conversation here
	// (Server.mcpPeople), read live; nil keeps single-account behaviour for
	// managers without a server. Guarded by mcpOwnerMu.
	mcpAccountCount func() int

	// roomNudge tells a room's members that something happened in the room
	// holding a session (web/activity_stream.go); set once by NewServer.
	roomNudge func(sid, what string)
	// sessionNudge tells the account that owns a conversation that it started
	// or stopped running or waiting (web/activity_stream.go); set once by
	// NewServer.
	sessionNudge func(owner *identity.Scope, sid, what string)
	// sessionWebhook hands what happened in an account's conversation to the
	// account's notification webhook (notify_webhook.go); set once by NewServer.
	sessionWebhook func(key string, ev webhookEvent)
	// roomPrimary names the first conversation of the room a session is in,
	// beside whose transcript the room's log and ledger live; set once by
	// NewServer. roomShares holds the loaded rooms' logs and ledgers, one
	// copy per room however many of its conversations are open (room_log.go).
	roomPrimary func(sid string) (string, bool)
	// roomAgentLabel names a member's own Agent in its room ("<name>的Agent",
	// room_member_agents.go); "" for any other conversation. Set once by
	// NewServer.
	roomAgentLabel func(sid string) string
	// roomTool is the room tool's backend for a group conversation
	// (room_tool.go). Set once by NewServer.
	roomTool        func(sid string) tools.RoomBackend
	projectGitTool  func(*Session) tools.ProjectGitBackend
	dshSettingsTool func(*Session) tools.Tool
	roomSharesMu    sync.Mutex
	roomShares      map[string]*roomShare

	// mcpRecorder is the MCP call observability sink (mcpobserve), installed by
	// NewServer once the store behind it exists. Nil until then, and nil again
	// if the store is absent: observation is additive, never a reason a run or
	// an MCP request fails. Read per run/request rather than captured, so a
	// late install still arms sessions created earlier.
	mcpRecorder   atomic.Pointer[mcpRecorderHolder]
	skillRecorder atomic.Pointer[skillRecorderHolder]
	// spanRecorder takes a run's own spans (run_trace.go): installed by
	// NewServer when a collector is configured, nil otherwise.
	spanRecorder atomic.Pointer[spanRecorderHolder]

	// Subagent settings, resolved once from the environment in NewManager so that a
	// bad value is a startup error and every session of this server agrees. Reading
	// them per session would let a variable changed under a long-lived server give
	// two sessions different delegation concurrency.
	subagentConcurrency int

	// maxTurnsOverride is the settings dialog's live turn cap (prefs.json
	// max_turns): 0 means cfg.MaxTurns — the -max-turns flag — decides. Set
	// by SetMaxTurnsOverride, which also pushes the value into every cached
	// session's agent, so an already-open conversation's next run obeys it.
	maxTurnsOverride atomic.Int64

	// memoryAuto is the settings dialog's live memory-distillation switch
	// (prefs.json memory_auto). Unlike the turn cap it needs no per-session
	// push: sessions read it through MemoryAutoEnabled at a run's end, the
	// moment a distillation would start, so a toggle applies to the next run
	// of an already-open conversation without a reload.
	memoryAuto atomic.Bool

	// workflowLimit is the live limit on one workflow execution, as a
	// time.Duration: the settings' prefs.json workflow_time_limit_minutes, set
	// by SetWorkflowTimeLimit; 0 means awExecutionLimit. Read when an
	// execution starts (workflowTimeLimit), so a change applies to the next
	// one without a restart. Tests set it here too, in seconds.
	workflowLimit atomic.Int64

	mu       sync.Mutex
	sessions map[string]*Session
	// Loads are reserved per conversation, so cold HTTP requests share one
	// construction while unrelated conversations remain independent. Eviction
	// keeps a reservation until the old instance has finished closing: a new
	// instance must not acquire an Office role the old one is about to revoke.
	sessionLoads map[string]*sessionLoad
	closed       bool
	closeDone    chan struct{}
	deleting     map[string]bool

	// sweepMu guards lastSweep, the most recent automatic spill-sweep outcome
	// (web/spillsweep.go). Its own lock rather than mu: the session lock is
	// held across run orchestration and a cleaner must not queue behind it.
	sweepMu   sync.Mutex
	lastSweep *SpillSweep

	// schedRunning tracks schedule-job runs started through the API's run-now
	// (web/scheduleapi.go), so GET jobs can mark a job in flight and a second
	// click answers 409. Its own lock, same reason as sweepMu.
	schedMu            sync.Mutex
	schedRunning       map[string]time.Time
	schedSessions      map[string]string
	scheduleOwnerValid func(*identity.Scope) bool

	// visionClients and visionCache back the vision helper (web/vision.go):
	// one client per configured vision_model, and answers memoised by
	// cwd+ref+question so a re-asked question is free. visionMu guards both.
	visionMu      sync.Mutex
	visionClients map[string]llm.Client
	visionCache   map[string]string

	// workspaces caches the per-root journal+checkpoint pairs and memories of
	// multi-user mode. The server-root pair lives in journal/shadow above and
	// cfg.Memory; these are the lazily created per-owner copies, keyed by the
	// owner's workspace root. wsMu guards the map only.
	wsMu       sync.Mutex
	workspaces map[string]*ownerWorkspace

	stop           chan struct{}
	wg             sync.WaitGroup
	scheduleCtx    context.Context
	scheduleCancel context.CancelFunc
	sentinels      *sentinelRuntime
	taskRuns       *taskRunRuntime
	shellScheduler *tools.ShellScheduler
	// commandScheduler is where every conversation's foreground commands
	// take their slots: so many at once for an account and for the server
	// (tools/command_slots.go). Background commands have shellScheduler.
	commandScheduler *tools.ShellScheduler
	// resumes are the conversations to go on at a time, after a provider's
	// usage limit (resume_later.go).
	resumes *resumeLater
}

type sessionLoad struct {
	done     chan struct{}
	session  *Session
	err      error
	retiring bool
}

// ownerWorkspace is one user's slice of the shared server state: the workspace
// root their sessions run in, and the journal, checkpoint repo and memory that
// are scoped to it instead of to the server root.
type ownerWorkspace struct {
	root    string
	journal *tools.DirJournal
	shadow  *ShadowRepo
	memory  *memory.Store
	// memoryOutsideSaid: the server's console was told, once, that this
	// owner's memory directory leads outside the workspace (workspaceFor).
	memoryOutsideSaid bool
}

func NewManager(cfg Config) (*Manager, error) {
	var browserErr error
	cfg.browser, browserErr = parseNativeBrowserConfig(cfg.BrowserURL, cfg.BrowserToken)
	if browserErr != nil {
		return nil, browserErr
	}
	if cfg.Cwd == "" {
		wd, err := os.Getwd()
		if err != nil {
			return nil, err
		}
		cfg.Cwd = wd
	}
	abs, err := filepath.Abs(cfg.Cwd)
	if err != nil {
		return nil, err
	}
	cfg.Cwd = abs
	if cfg.SkillRuntime != nil && !privateRuntimeSkillStore(cfg.SkillRuntime.Root, cfg.Cwd) {
		return nil, errors.New("Skill store must be outside the Agent workspace")
	}
	if cfg.SessionDir == "" {
		cfg.SessionDir = session.DefaultDir()
	}
	if cfg.GateTimeout <= 0 {
		cfg.GateTimeout = DefaultGateTimeout
	}
	if cfg.RunTimeout <= 0 {
		cfg.RunTimeout = DefaultRunTimeout
	}
	if cfg.RunIdleTimeout == 0 {
		cfg.RunIdleTimeout = DefaultRunIdleTimeout
	}
	if cfg.IdleTimeout <= 0 {
		cfg.IdleTimeout = DefaultIdleTimeout
	}
	// Fail at startup rather than on the first prompt: an unusable model or a
	// missing key should not look like a broken UI. The same reasoning covers a
	// timeout configuration that cannot hold — see CheckApprovalBudget for why that
	// one is otherwise invisible.
	_, err = tools.IsolationFromEnv()
	if err != nil {
		return nil, err
	}
	concurrency, err := tools.ConcurrencyFromEnv()
	if err != nil {
		return nil, err
	}
	if concurrency <= 0 {
		concurrency = tools.DefaultSubagentConcurrency
	}
	// Checked against the configured concurrency, not the constant: raising the
	// number of children raises the approval time they can hold between them, and
	// that is precisely the inequality this function exists to state.
	if err := CheckApprovalBudget(cfg.RunTimeout, cfg.GateTimeout, concurrency); err != nil {
		return nil, err
	}
	if _, err := config.Resolve(cfg.Model); err != nil {
		return nil, err
	}
	studio, err := openStudioStore(cfg.SessionDir)
	if err != nil {
		memoryLog("", "memory sweep skipped: studio did not load: "+err.Error())
		return nil, fmt.Errorf("agent studio: %w", err)
	}

	m := &Manager{
		studio:              studio,
		cfg:                 cfg,
		subagentConcurrency: concurrency,
		journal:             tools.NewDirJournal(filepath.Join(cfg.SessionDir, "journal", journalDirKey(cfg.Cwd)), cfg.Cwd),
		sessions:            make(map[string]*Session),
		schedRunning:        make(map[string]time.Time),
		workspaces:          make(map[string]*ownerWorkspace),
		shellScheduler:      tools.NewShellScheduler(tools.ShellSchedulerConfig{}),
		commandScheduler:    tools.NewCommandScheduler(os.Getenv),
		stop:                make(chan struct{}),
	}
	m.SetMemoryAuto(cfg.MemoryAuto)
	m.setAssistantMaxRunning(0)
	// The usage ledger is a record, not a gate: one that cannot be opened is
	// a log line and calls go unmetered rather than the server not starting.
	if book, err := openUsageBook(filepath.Join(cfg.SessionDir, ".usage"), nil); err != nil {
		fmt.Fprintf(os.Stderr, "usage ledger unavailable: %v\n", err)
	} else {
		m.usage = book
	}
	// Skill/MCP references on a definition validate against this manager's
	// live catalogs: a selection can only name what exists right now.
	studio.refs = m.validateStudioRefs
	studio.bindSkillTools = m.normalizeStudioSkillTools
	m.taskRuns = newTaskRunRuntime(m)
	if _, err := m.taskRuns.database(true); err != nil {
		return nil, fmt.Errorf("task control store: %w", err)
	}
	m.rebuildSkillViews()
	// Complete reset before starting any goroutines. Constructor failures must
	// also release the newly acquired persistent dispatcher lease.
	if err := m.finishStudioReset(); err != nil {
		_ = m.taskRuns.store.Close()
		_ = m.taskRuns.lease.Close()
		return nil, fmt.Errorf("studio format reset: %w", err)
	}
	m.sweepOrphanMemory()
	// Every account's assistant on the default and the connected models of
	// the providers.json this server starts with, which may have been changed
	// while it was down; the Models page's saves keep them there from now on.
	m.followServerModels()

	// The shadow repo sits next to the journal. Failure (no git, an
	// unwritable dir) turns checkpointing off, not the server: rewind still
	// works, just without file restoration.
	if shadow, err := NewShadowRepo(filepath.Join(cfg.SessionDir, "checkpoints", journalDirKey(cfg.Cwd)), cfg.Cwd); err != nil {
		fmt.Fprintf(os.Stderr, "checkpointing unavailable: %v\n", err)
	} else {
		m.shadow = shadow
	}
	// The MCP client pool connects in the background from construction on:
	// connects never block NewManager (Reconcile is asynchronous by design),
	// and a session created in the meantime simply projects the servers that
	// are already up. A file that exists but will not parse is a log line,
	// not a startup failure — prefs' LoadError call: a broken config is
	// exactly when the user needs the editor (/api/mcp) that fixes it.
	if cfg.MCPClientStore != "" {
		m.mcpPool = m.newMCPPool(true)
		mcpCfg, err := mcpclient.Load(cfg.MCPClientStore)
		if err != nil {
			fmt.Fprintf(os.Stderr, "mcp client config: %v\n", err)
		}
		m.mcpPool.Reconcile(context.Background(), mcpCfg)
		m.mcpBase = mcpCfg
		m.mcpOwnerPools = map[string]*mcpclient.Pool{}
	}
	if err := m.prepareWebServicesHost(); err != nil {
		_ = m.taskRuns.store.Close()
		_ = m.taskRuns.lease.Close()
		return nil, err
	}
	m.plugins = openPluginStore(cfg.SessionDir, os.Getenv("POGO_PLUGIN_SOCKET"))
	m.sentinels = newSentinelRuntime(m)
	m.wg.Add(1)
	go m.taskRuns.loop()
	m.wg.Add(1)
	go m.sentinels.loop()
	m.scheduleCtx, m.scheduleCancel = context.WithCancel(context.Background())
	m.wg.Add(1)
	go m.reap()
	m.wg.Add(1)
	go m.consolidationLoop()
	if cfg.SpillSweepInterval > 0 {
		m.wg.Add(1)
		go m.sweepSpill()
	}
	if cfg.ScheduleTickInterval > 0 {
		m.wg.Add(1)
		go m.runSchedule()
	}
	// On Linux, say now when conversations' commands will not be kept apart
	// (room_shell.go), rather than at the first conversation.
	m.reportIsolation()
	// Memory notes are opened beneath the account workspace that holds them
	// where the host works from directory handles (memory_dirs.go).
	registerMemoryRoot(m.cfg.Cwd, m.Isolation())
	// Last: a plan kept from before a restart may go on once the Manager is
	// ready to load its conversation.
	m.resumes = newResumeLater(m, cfg.SessionDir, cfg.ResumeGrace)
	return m, nil
}

// rebuildSkillViews recomputes every projection of the loaded skill set:
// prompt section, readable roots, manifest tools, child -skill flags. Called
// once at construction and again by SetSkills after an upload, so the two
// paths cannot drift. Callers hold mu (construction is single-threaded).
func (m *Manager) rebuildSkillViews() {
	list := agentConversationSkills(m.cfg.Skills)
	m.skillRoots = skills.Roots(list)
	m.skillSection = skills.PromptSection(list)
	m.skillNames = skills.Names(list)
	m.uiSection = uiCapabilitiesSection(list)

	// The -skill flags a subagent child is spawned with. Dir first (a bundle
	// re-scans whole), Path as the fallback for a bare SKILL.md file.
	m.skillPathFlags = nil
	for _, s := range list {
		if p := s.Dir; p != "" {
			m.skillPathFlags = append(m.skillPathFlags, p)
		} else if p := s.Path; p != "" {
			m.skillPathFlags = append(m.skillPathFlags, p)
		}
	}

	// The union of skill roots and the operator's read roots, computed once
	// here rather than per session: the components cannot differ.
	m.readRoots = append(append([]string{}, m.skillRoots...), m.cfg.ReadRoots...)

	// Keep these grants Manager-local. Ordinary subagents reload skillPathFlags;
	// explicit selections receive readRoots through their command-local Env.
	// Mutating POGO_READ_ROOTS here retains roots from every Manager and reload,
	// leaking grants and eventually exceeding the kernel's exec environment limit.

	// Manifest tools come from the same bundles as the skills and inherit their
	// trust boundary exactly. Failures skip the entry and say so, the skills
	// rule — a bundle is third-party-shaped input and must not be able to stop
	// the server.
	// The observation snapshot is built in the same pass: the identity a
	// manifest tool carries and the identity a SKILL.md read resolves to are
	// one computation, so they cannot disagree.
	m.skillSnapshot = nil
	sources := make([]tools.SynthSource, 0, len(list))
	for _, s := range list {
		id := skillIdentityOf(s)
		if id.ID != "" {
			m.skillSnapshot = append(m.skillSnapshot, skillSnapshotEntry{
				identity: id, path: canonicalSkillPath(s.Path), hidden: s.DisableModelInvocation,
			})
		}
		if s.Dir != "" {
			sources = append(sources, tools.SynthSource{Skill: s.Name, Dir: s.Dir, Identity: id})
		}
	}
	var synthDiags []tools.SynthDiag
	m.synthTools, m.synthCatalog, synthDiags = tools.LoadSynthTools(sources)
	for _, d := range synthDiags {
		if d.Path == "" {
			fmt.Fprintf(os.Stderr, "manifest tools: %s\n", d.Message)
			continue
		}
		fmt.Fprintf(os.Stderr, "manifest tools: %s (%s)\n", d.Message, d.Path)
	}
	m.synthReadOnly = nil
	for _, info := range m.synthCatalog {
		if info.ReadOnly {
			m.synthReadOnly = append(m.synthReadOnly, info.WireName)
		}
	}
}

// skillViews is a consistent snapshot of the skill-derived projections. The
// fields were immutable for the Manager's whole life until uploads could
// replace them at runtime; sessions still capture their view at creation, so
// a swap mid-Session-build cannot tear it.
type skillViews struct {
	section      string
	uiSection    string
	pathFlags    []string
	readRoots    []string
	synthTools   []tools.Tool
	synthCatalog []tools.SynthInfo
	synthRO      []string
	snapshot     []skillSnapshotEntry
}

func (m *Manager) skillViews() skillViews {
	m.mu.Lock()
	defer m.mu.Unlock()
	return skillViews{
		section:      m.skillSection,
		uiSection:    m.uiSection,
		pathFlags:    append([]string(nil), m.skillPathFlags...),
		readRoots:    append([]string(nil), m.readRoots...),
		synthTools:   append([]tools.Tool(nil), m.synthTools...),
		synthCatalog: append([]tools.SynthInfo(nil), m.synthCatalog...),
		synthRO:      append([]string(nil), m.synthReadOnly...),
		snapshot:     append([]skillSnapshotEntry(nil), m.skillSnapshot...),
	}
}

// SetSkills replaces the loaded skill set (after an upload installed a new
// bundle) and recomputes every projection derived from it. Sessions already
// in memory keep the prompt and tools they were built with — a system prompt
// that changed mid-conversation would invalidate the cached prefix on every
// turn — while sessions created or loaded afterwards see the new set.
func (m *Manager) SetSkills(list []skills.Skill) {
	m.mu.Lock()
	m.cfg.Skills = list
	m.rebuildSkillViews()
	// Captured under the lock, invoked after it: the MCP layer's resync calls
	// SynthTools/SynthCatalog right back in here, and calling those with m.mu
	// held would deadlock on the first skill upload.
	hook := m.synthReload
	m.mu.Unlock()
	if hook != nil {
		hook()
	}
}

func (m *Manager) Cwd() string { return m.cfg.Cwd }

// Journal is the workspace file pre-image store, for the /api/workspace
// handlers. Every session's registry writes through it.
func (m *Manager) Journal() *tools.DirJournal { return m.journal }

// Skills are the skills in effect for every session on this server. Guarded:
// an upload replaces the set at runtime, so the immutable-at-boot assumption
// no longer holds.
func (m *Manager) Skills() []skills.Skill {
	m.mu.Lock()
	defer m.mu.Unlock()
	return agentConversationSkills(m.cfg.Skills)
}

// loadedSkills includes retired compatibility entries for validating saved
// definitions. Runtime callers use Skills, whose projection excludes them.
func (m *Manager) loadedSkills() []skills.Skill {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]skills.Skill(nil), m.cfg.Skills...)
}

// SkillOptions are the options the boot scan used, for the reload an upload
// triggers: the same locations and flags, or the installed bundle would land
// where the next scan disagrees with.
func (m *Manager) SkillOptions() skills.Options {
	return m.cfg.SkillOptions
}

// SkillNames are the loaded skills' names, recorded into each new session's
// metadata. Snapshotted under the lock like the other projections.
func (m *Manager) SkillNames() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.skillNames...)
}

// SynthCatalog is the manifest tool catalog: every declared tool, registered
// or not, with its MCP-shaped fields. What /api/tools serves — and the shape
// the MCP layer's tools/list answers with, which is the reason the catalog
// keeps the full set rather than only the registered half. Guarded for the
// same reason Skills is.
func (m *Manager) SynthCatalog() []tools.SynthInfo {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := append([]tools.SynthInfo(nil), m.synthCatalog...)
	if m.officeForSession != nil {
		for _, name := range []string{"office", "docs"} {
			if slices.Contains(m.skillNames, name) {
				info := tools.OfficeCatalog()
				info.Skill = name
				out = append(out, info)
				break
			}
		}
	}
	return out
}

// SynthTools returns the synthesized tool instances behind the catalog's
// registered half — what the MCP layer forwards direct calls to, so a manifest
// tool runs the same Execute the model's own calls run. The catalog stays the
// metadata source (names, schemas, annotations); this is the executable pair,
// kept apart because the instance list has no reason to grow a JSON shape.
// Direct MCP calls have no conversation registry to bind these tools: their
// relative paths belong to the Manager workspace. Return fresh bindings so a
// session or another export cannot change that execution directory or spill path.
func (m *Manager) SynthTools() []tools.Tool {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]tools.Tool, 0, len(m.synthTools))
	spillDir := tools.DefaultSpillDir()
	for _, t := range m.synthTools {
		if st, ok := t.(*tools.SynthTool); ok {
			t = st.WithWorkspace(m.cfg.Cwd, spillDir)
		}
		out = append(out, t)
	}
	return out
}

// MCPCatalogs is the pool's per-server catalog projection for the skills
// panel: the requesting owner's pool (the shared one when the account carries
// no overrides), narrowed to the conversation's server selection. A nil pool
// answers nil — the feature is off, and the panel shows no MCP section.
func (m *Manager) MCPCatalogs(owner *identity.Scope, only map[string]bool) []mcpclient.ServerCatalog {
	pool := m.poolFor(owner)
	if pool == nil {
		return nil
	}
	return pool.Catalogs(only)
}

// OnSynthReload registers a callback fired after a skill reload has rebuilt
// the manifest tools (SetSkills — today only the upload endpoint drives it).
// The MCP layer uses it to re-register its passthrough tools so an uploaded
// bundle appears on tools/list without a restart. One slot, last setter wins:
// there is one MCP layer per server, and a test that builds a second server
// around the same manager wants the live one to own it.
func (m *Manager) OnSynthReload(fn func()) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.synthReload = fn
}

// OnRuntimeSkillChange registers a callback fired after the packaged runtime
// Skill catalog changes — an install, a disable (revoke) or a delete. The
// MCP layer uses it to re-register the global endpoint's runtime tools so a
// package change reaches tools/list without a restart. One slot, last setter
// wins, for the same reason as OnSynthReload.
func (m *Manager) OnRuntimeSkillChange(fn func()) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.runtimeSkillChange = fn
}

// fireRuntimeSkillChange invokes the hook with the manager lock released —
// the MCP layer's resync calls right back into the runtime service, and
// holding m.mu across it would deadlock the same way SetSkills' hook would.
func (m *Manager) fireRuntimeSkillChange() {
	m.mu.Lock()
	hook := m.runtimeSkillChange
	m.mu.Unlock()
	if hook != nil {
		hook()
	}
}

// mcpRecorderHolder boxes the recorder so a nil store (observation off) and a
// set one are both representable in the atomic pointer.
type mcpRecorderHolder struct{ recorder mcpobserve.Recorder }

// SetMCPRecorder installs the sink every subsequent MCP call observation goes
// to. Passing nil turns observation back off. Safe to call while runs and MCP
// requests are in flight: readers load the pointer per use.
func (m *Manager) SetMCPRecorder(r mcpobserve.Recorder) {
	if r == nil {
		m.mcpRecorder.Store(nil)
		return
	}
	m.mcpRecorder.Store(&mcpRecorderHolder{recorder: r})
}

// MCPRecorder is the currently installed sink, or nil when observation is off.
// Callers must treat a nil answer as "record nothing", not as an error.
func (m *Manager) MCPRecorder() mcpobserve.Recorder {
	if h := m.mcpRecorder.Load(); h != nil {
		return h.recorder
	}
	return nil
}

// mcpProjection is the session-facing view of the client pool: the tools a
// session registers, and the wire names its policy pre-approves. Creation
// seeds it immediately; each new run refreshes it from its owner's pool.
func (m *Manager) mcpProjection(synth []tools.Tool, owner *identity.Scope) (proj []tools.Tool, trusted []string) {
	return m.mcpProjectionFor(synth, owner, nil)
}

// mcpProjectionFor is mcpProjection narrowed to a selected server set: a
// Studio conversation with an explicit mcp_servers list projects exactly
// those servers' tools and trust, at creation and at every run refresh. A
// nil set is the whole pool (ordinary sessions and legacy definitions).
func (m *Manager) mcpProjectionFor(synth []tools.Tool, owner *identity.Scope, only map[string]bool) (proj []tools.Tool, trusted []string) {
	pool := m.poolFor(owner)
	if pool == nil {
		return nil, nil
	}
	all, trustedAll, _ := pool.SnapshotServers(only)
	return dedupeMCP(all, trustedAll, synth)
}

// SetMCPUserTokens arms per-account MCP credentials. NewServer calls it once
// the users.json store exists; the pools reconcile immediately so an account's
// first session finds its tools connected, mirroring the shared pool's startup
// behaviour. A nil function disarms the feature (nothing to override).
func (m *Manager) SetMCPUserTokens(all func() map[identity.Scope]map[string]string) {
	if all == nil {
		return
	}
	m.mcpOwnerMu.Lock()
	defer m.mcpOwnerMu.Unlock()
	m.mcpTokenFor = all
	m.reconcileOwnerPoolsLocked(context.Background())
}

// SetMCPAccountCount lets the shared pool check the users table when a server
// asks for input, since accounts can be added after startup.
func (m *Manager) SetMCPAccountCount(count func() int) {
	m.mcpOwnerMu.Lock()
	defer m.mcpOwnerMu.Unlock()
	m.mcpAccountCount = count
}

// ReconnectMCP redials one MCP server now, in the shared pool and in every
// account's own pool that holds it, and reports whether any did. See
// mcpclient.Pool.Reconnect.
func (m *Manager) ReconnectMCP(ctx context.Context, name string) bool {
	found := false
	if m.mcpPool != nil && m.mcpPool.Reconnect(ctx, name) {
		found = true
	}
	m.mcpOwnerMu.Lock()
	defer m.mcpOwnerMu.Unlock()
	for _, pool := range m.mcpOwnerPools {
		if pool.Reconnect(ctx, name) {
			found = true
		}
	}
	return found
}

// ReconcileMCP applies a new base mcp.json to the shared pool and to every
// owner pool, so a saved edit reaches accounts with their own credentials in
// the same breath as everyone else.
func (m *Manager) ReconcileMCP(ctx context.Context, cfg mcpclient.Config) {
	if m.mcpPool != nil {
		m.mcpPool.Reconcile(ctx, cfg)
	}
	m.mcpOwnerMu.Lock()
	defer m.mcpOwnerMu.Unlock()
	m.mcpBase = cfg
	if m.mcpOwnerPools == nil {
		m.mcpOwnerPools = map[string]*mcpclient.Pool{}
	}
	m.reconcileOwnerPoolsLocked(ctx)
}

// poolFor picks the pool a session owned by owner projects: its own when the
// account carries MCP token overrides, the shared one otherwise. Creation is
// lazy but idempotent - SetMCPUserTokens has usually reconciled it already,
// and an account added after boot still gets its pool on first session.
func (m *Manager) poolFor(owner *identity.Scope) *mcpclient.Pool {
	if m.mcpPool == nil {
		return nil
	}
	if owner == nil {
		return m.mcpPool
	}
	m.mcpOwnerMu.Lock()
	defer m.mcpOwnerMu.Unlock()
	if m.mcpTokenFor == nil {
		return m.mcpPool
	}
	tokens, ok := m.mcpTokenFor()[*owner]
	if !ok || len(tokens) == 0 {
		return m.mcpPool
	}
	if pool, ok := m.mcpOwnerPools[owner.SubjectID]; ok {
		return pool
	}
	pool := m.newMCPPool(false)
	if m.mcpOwnerPools == nil {
		m.mcpOwnerPools = map[string]*mcpclient.Pool{}
	}
	m.mcpOwnerPools[owner.SubjectID] = pool
	pool.Reconcile(context.Background(), ownerMCPConfig(m.mcpBase, tokens))
	return pool
}

// reconcileOwnerPoolsLocked aligns the owner-pool set with the live override
// map: new accounts get pools, changed tokens reconnect (the fingerprint
// covers BearerToken), accounts that lost their overrides lose theirs.
// Caller holds mcpOwnerMu.
func (m *Manager) reconcileOwnerPoolsLocked(ctx context.Context) {
	if m.mcpTokenFor == nil {
		return
	}
	live := make(map[string]bool)
	for scope, tokens := range m.mcpTokenFor() {
		if len(tokens) == 0 {
			continue
		}
		live[scope.SubjectID] = true
		pool, ok := m.mcpOwnerPools[scope.SubjectID]
		if !ok {
			pool = m.newMCPPool(false)
			m.mcpOwnerPools[scope.SubjectID] = pool
		}
		pool.Reconcile(ctx, ownerMCPConfig(m.mcpBase, tokens))
	}
	for id, pool := range m.mcpOwnerPools {
		if !live[id] {
			pool.Close()
			delete(m.mcpOwnerPools, id)
		}
	}
}

// newMCPPool is a pool whose servers can ask the person for input in the
// middle of a call, on the conversation's question card (mcp_elicit.go).
func (m *Manager) newMCPPool(shared bool) *mcpclient.Pool {
	pool := mcpclient.NewPool(nil)
	if shared {
		pool.SetElicitor(m.elicitSharedMCP)
	} else {
		pool.SetElicitor(m.elicitMCP)
	}
	return pool
}

// ownerMCPConfig clones the base mcp.json for one account: servers the account
// names in mcp_tokens get its bearer token (bearer_token_env cleared - two
// spellings of one credential, pick one, per ServerConfig's own rule); every
// other entry is shared verbatim, pointer included, so an untouched server
// stays one config object in memory.
func ownerMCPConfig(base mcpclient.Config, tokens map[string]string) mcpclient.Config {
	out := mcpclient.Config{
		Servers: make(map[string]*mcpclient.ServerConfig, len(base.Servers)),
		Server:  base.Server,
	}
	for name, cfg := range base.Servers {
		token, overridden := tokens[name]
		if !overridden || cfg == nil {
			out.Servers[name] = cfg
			continue
		}
		clone := *cfg
		clone.BearerToken = token
		clone.BearerTokenEnv = ""
		clone.Args = append([]string(nil), cfg.Args...)
		clone.Env = maps.Clone(cfg.Env)
		clone.Headers = maps.Clone(cfg.Headers)
		clone.IncludeTools = append([]string(nil), cfg.IncludeTools...)
		clone.ExcludeTools = append([]string(nil), cfg.ExcludeTools...)
		out.Servers[name] = &clone
	}
	return out
}

// ownerMCPStatus reports the per-account pools for the admin status view.
// Names are prefixed with the owner's short subject id: same server, different
// credential, and the prefix is what makes that visible instead of a mystery
// duplicate.
func (m *Manager) ownerMCPStatus() []mcpclient.Status {
	m.mcpOwnerMu.Lock()
	defer m.mcpOwnerMu.Unlock()
	out := make([]mcpclient.Status, 0, len(m.mcpOwnerPools))
	for subject, pool := range m.mcpOwnerPools {
		_, _, statuses := pool.Snapshot()
		prefix := "owner:" + subjectShort(subject) + ":"
		for i := range statuses {
			statuses[i].Name = prefix + statuses[i].Name
			out = append(out, statuses[i])
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// subjectShort renders a subject id for status lines - enough digits to tell
// accounts apart, never the whole hash.
func subjectShort(subject string) string {
	if len(subject) > 8 {
		return subject[:8]
	}
	return subject
}

// dedupeMCP resolves wire-name collisions with the session's manifest tools
// in the manifest's favour. Registering both is not an option: the
// registry's later write wins the name while its order keeps both entries —
// a doubling the model sees — and a trusted MCP wire name would then
// pre-approve the *manifest* tool standing under it. Skipping the MCP entry
// is the only answer that cannot lie. The built-ins need no check: every
// MCP wire name carries the mcp_ prefix (tools.WireNameFor) and none of
// theirs does.
func dedupeMCP(all []tools.Tool, trustedAll []string, synth []tools.Tool) (proj []tools.Tool, trusted []string) {
	if len(all) == 0 {
		return nil, nil
	}
	taken := make(map[string]bool, len(synth))
	for _, t := range synth {
		taken[t.Name()] = true
	}
	var dropped map[string]bool
	for _, t := range all {
		if taken[t.Name()] {
			if dropped == nil {
				dropped = map[string]bool{}
			}
			dropped[t.Name()] = true
			fmt.Fprintf(os.Stderr, "mcp client: tool %q collides with a manifest tool's wire name; skipped\n", t.Name())
			continue
		}
		proj = append(proj, t)
	}
	for _, name := range trustedAll {
		if !dropped[name] {
			trusted = append(trusted, name)
		}
	}
	return proj, trusted
}

// Close cancels every run and releases every session.
func (m *Manager) Close() {
	m.mu.Lock()
	if m.closed {
		done := m.closeDone
		m.mu.Unlock()
		if done != nil {
			<-done
		}
		return
	}
	m.closed = true
	events := m.eventRuntime
	m.closeDone = make(chan struct{})
	defer close(m.closeDone)
	list := make([]*Session, 0, len(m.sessions))
	for id, s := range m.sessions {
		list = append(list, s)
		delete(m.sessions, id)
	}
	loads := make(map[string]*sessionLoad, len(m.sessionLoads))
	for id, load := range m.sessionLoads {
		loads[id] = load
	}
	m.mu.Unlock()

	events.close()
	close(m.stop)
	if m.resumes != nil {
		m.resumes.close()
	}
	if m.sentinels != nil {
		m.sentinels.cancel()
	}
	if m.taskRuns != nil {
		m.taskRuns.stop()
	}
	if m.scheduleCancel != nil {
		m.scheduleCancel()
	}
	for _, s := range list {
		s.closeStopping()
	}
	// A constructor that observes closed disposes its unpublished resources.
	// Drain it before shared pools disappear underneath that cleanup.
	for id, load := range loads {
		<-load.done
		// No constructor can publish once closed. Dispose any Office role
		// allocated by that discarded constructor after it has drained.
		if m.officeRevokeSession != nil {
			m.officeRevokeSession(id)
		}
	}
	m.wg.Wait()
	if m.cfg.WebServices != nil {
		_ = m.cfg.WebServices.Close()
	}
	if m.webServicePrivateRelease != nil {
		m.webServicePrivateRelease()
	}
	m.plugins.close()
	// The pool goes last: the sessions above have drained their runs, so no
	// MCP tool call can still be in flight to have its transport vanish
	// underneath it.
	if m.mcpPool != nil {
		m.mcpPool.Close()
	}
	// Owner pools go last for the same reason: their sessions are drained
	// with everyone else's above.
	m.mcpOwnerMu.Lock()
	ownerPools := make([]*mcpclient.Pool, 0, len(m.mcpOwnerPools))
	for id, pool := range m.mcpOwnerPools {
		ownerPools = append(ownerPools, pool)
		delete(m.mcpOwnerPools, id)
	}
	m.mcpOwnerMu.Unlock()
	for _, pool := range ownerPools {
		pool.Close()
	}
	// After every session has drained, so no call is still writing to it.
	m.usage.close()
}

// List summarises the sessions on disk.
func (m *Manager) List() ([]session.Info, error) {
	infos, err := session.List(m.cfg.SessionDir)
	if err != nil {
		return nil, err
	}
	return m.ordinarySessionInfos(infos)
}

// ListWithin is List over ids alone, a caller's own conversations; a nil ids
// is every conversation (a server without accounts). The restriction comes
// before anything is ordered or cut by the caller, and before background runs
// are told apart, which reads a record of each: that is asked of the caller's
// conversations, never of every account's.
func (m *Manager) ListWithin(ids map[string]bool) ([]session.Info, error) {
	infos, err := session.List(m.cfg.SessionDir)
	if err != nil {
		return nil, err
	}
	if ids != nil {
		kept := infos[:0]
		for _, info := range infos {
			if ids[info.ID] {
				kept = append(kept, info)
			}
		}
		infos = kept
	}
	return m.ordinarySessionInfos(infos)
}

// Search finds sessions whose recorded conversation matches q, best match
// first. Served by the session index; without one it falls back inside
// session.Search to a scan, so the endpoint keeps working everywhere.
func (m *Manager) Search(q string, limit int) ([]session.Hit, error) {
	infos, err := session.List(m.cfg.SessionDir)
	if err != nil {
		return nil, err
	}
	workers, err := m.backgroundWorkerSet(infos)
	if err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 20
	}
	hits, err := session.Search(m.cfg.SessionDir, q, limit+len(workers))
	if err != nil {
		return nil, err
	}
	out := make([]session.Hit, 0, min(limit, len(hits)))
	for _, hit := range hits {
		if workers[hit.ID] == "" {
			out = append(out, hit)
			if len(out) == limit {
				break
			}
		}
	}
	return out, nil
}

// SearchWithin is Search over ids alone: a caller's own conversations. The
// restriction is part of the query (session.SearchWithin), so it is applied
// before the ranking and the limit. Searching everything and dropping what
// the caller does not own afterwards let other accounts' conversations take
// places in the ranking, which told the caller whether anyone else had
// written the words searched for.
//
// Background runs (scheduled tasks, Sentinel wakes, workflow runs) are left
// out, as the session list leaves them out. Telling one apart reads its first
// record, so it is asked of ids alone, never of every session on disk: the
// search box asks as the person types.
func (m *Manager) SearchWithin(q string, ids map[string]bool, limit int) ([]session.Hit, error) {
	infos := make([]session.Info, 0, len(ids))
	for id, ok := range ids {
		if ok {
			infos = append(infos, session.Info{ID: id})
		}
	}
	workers, err := m.backgroundWorkerSet(infos)
	if err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 20
	}
	scope := make([]string, 0, len(infos))
	for _, info := range infos {
		if workers[info.ID] == "" {
			scope = append(scope, info.ID)
		}
	}
	sort.Strings(scope)
	return session.SearchWithin(m.cfg.SessionDir, q, scope, limit)
}

// BusyIDs reports which sessions have a run in flight right now. Only a loaded
// session can be running — eviction requires idleness (see evictIdle) — so the
// in-memory map is the whole answer, and the sidebar's working indicators
// never have to touch disk.
func (m *Manager) BusyIDs() map[string]bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make(map[string]bool, len(m.sessions))
	for id, s := range m.sessions {
		if s.busyForList.Load() {
			out[id] = true
		}
	}
	return out
}

// LiveTitles overlays the sidebar's derived title for the window between a
// first prompt hitting the fold and the transcript append that would let the
// disk read derive it — with an image attachment that window is the whole
// describe step. Only a loaded session can be in that window, so the in-memory
// map is the whole answer. A renamed session already has its title on disk, so
// the overlay only ever fills a gap, never overrides.
func (m *Manager) LiveTitles() map[string]string {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make(map[string]string, len(m.sessions))
	for id, s := range m.sessions {
		if title := s.hub.firstTitle.Load(); title != nil {
			out[id] = title.sidebar
		}
	}
	return out
}

// UpdateInfo applies sidebar edits (pin, rename) to a session. They are
// appended as a meta record, not patched over the creation record: the
// transcript stays append-only, and the next List merges the latest values.
// A rename also retitles the catalog row, so the ownership registry and the
// transcript never disagree about what a session is called.
func (m *Manager) UpdateInfo(id string, title *string, pinned *bool) error {
	sess, err := m.Get(id)
	if err != nil {
		return err
	}
	if err := sess.SetInfo(title, pinned); err != nil {
		return err
	}
	if title != nil && m.cfg.Catalog != nil {
		if rec, rerr := m.cfg.Catalog.OwnerOf(context.Background(), id); rerr == nil {
			_ = m.cfg.Catalog.Rename(context.Background(), rec.Scope, id, *title)
		}
	}
	return nil
}

// SetArchived puts a conversation away in the sidebar's archive or takes it
// out, the same kind of edit as a pin (UpdateInfo).
func (m *Manager) SetArchived(id string, archived bool) error {
	sess, err := m.Get(id)
	if err != nil {
		return err
	}
	return sess.SetArchived(archived)
}

// Create starts a new session in the classic single-user arrangement: the
// workspace is resolved against the server root and no ownership row is
// written.
func (m *Manager) Create(model, workspace string) (*Session, error) {
	return m.CreateAs(model, workspace, nil)
}

// CreateAs starts a new session. workspace is a directory relative to the
// session's base root — the server root for the single-user server, the
// owner's own root in multi-user mode ("" or "." picks the base itself); it
// becomes the session's working directory, which the path guard then confines
// the file tools to. A non-nil owner also writes the catalog row that makes
// the session visible to that owner alone, and uses the collision-resistant
// session id the shared directory requires.
func (m *Manager) CreateAs(model, workspace string, owner *identity.Scope) (*Session, error) {
	if owner != nil && !owner.Valid() {
		return nil, errors.New("session owner scope is invalid")
	}
	if model == "" {
		model = m.cfg.Model
	}
	cfg, err := config.Resolve(model)
	if err != nil {
		return nil, err
	}
	base := m.cfg.Cwd
	createStore := session.Create
	if owner != nil {
		base = m.UserRoot(*owner)
		createStore = session.CreateMultiOwner
	}
	cwd, err := m.resolveWorkspaceFor(owner, base, workspace)
	if err != nil {
		return nil, err
	}
	store, err := createStore(m.cfg.SessionDir, cwd, cfg.Model, m.SkillNames()...)
	if err != nil {
		return nil, err
	}
	s := m.newSession(store, cfg, nil, cwd, llm.Usage{}, llm.Usage{}, owner, m.cfg.Followups)

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		s.closeUnpublished()
		return nil, errors.New("server is shutting down")
	}
	m.sessions[s.ID] = s
	m.mu.Unlock()

	// The catalog row goes in after the session object exists but before the
	// caller sees it: a crash before this point leaves an unowned file the
	// sidebar never lists, which is the safe direction to fail in. State
	// creating→active so the sidebar only ever lists usable sessions.
	if m.cfg.Catalog != nil && owner != nil {
		ctx := context.Background()
		if err := m.cfg.Catalog.Create(ctx, catalog.Session{ID: s.ID, Scope: *owner, State: "creating"}); err != nil {
			m.mu.Lock()
			delete(m.sessions, s.ID)
			m.mu.Unlock()
			s.Close()
			return nil, err
		}
		if err := m.cfg.Catalog.Activate(ctx, *owner, s.ID); err != nil {
			m.mu.Lock()
			delete(m.sessions, s.ID)
			m.mu.Unlock()
			s.Close()
			return nil, err
		}
	}
	return s, nil
}

// Isolation reports whether this server runs with per-user session ownership.
func (m *Manager) Isolation() bool { return m.cfg.Catalog != nil }

// claimImported records ownership for a transcript an importer just wrote
// (WriteImported names the file itself). Returns false when the catalog row
// could not land, in which case the file stays unowned — invisible in
// multi-user mode, the safe direction — and the caller reports it.
func (m *Manager) claimImported(scope identity.Scope, id, title string) bool {
	if m.cfg.Catalog == nil {
		return true
	}
	ctx := context.Background()
	if err := m.cfg.Catalog.Create(ctx, catalog.Session{ID: id, Scope: scope, Title: title, State: "creating"}); err != nil {
		return false
	}
	return m.cfg.Catalog.Activate(ctx, scope, id) == nil
}

// UserRoot is the directory an owner's sessions, files and memory live under.
// It is created on first use; failure to create it is the caller's error to
// report, since a session cannot exist without its workspace. The key is the
// subject id alone: it already hashes app, issuer and tenant in, so two
// owners never share a root, and truncating the display form keeps paths
// readable without weakening the key (the full id stays in the catalog).
func (m *Manager) UserRoot(scope identity.Scope) string {
	key := scope.SubjectID
	if len(key) > 16 {
		key = key[:16]
	}
	root := filepath.Join(m.cfg.Cwd, ownerRootDir(scope), key)
	if err := os.MkdirAll(root, 0o755); err != nil {
		// Unwritable: report through the path itself. CreateAs will fail on
		// the workspace resolution that follows, with the real error.
		return root
	}
	return root
}

// UserRootRel is the same root as a slash path relative to the server cwd —
// the form sessions' workspace fields and the files panel carry on the wire.
// The bool is false on the empty-key edge, so callers can skip the strip.
func (m *Manager) UserRootRel(scope identity.Scope) (string, bool) {
	key := scope.SubjectID
	if len(key) > 16 {
		key = key[:16]
	}
	if key == "" {
		return "", false
	}
	return ownerRootDir(scope) + "/" + key, true
}

// ownerRootDir is the top-level directory an owner's root sits in: accounts
// under users/, group conversations under rooms/, so an operator can tell the
// two apart on disk and no room key can ever land inside an account's tree.
func ownerRootDir(scope identity.Scope) string {
	if scope.IsRoom() {
		return "rooms"
	}
	return "users"
}

// OwnedIDs lists the session ids a scope owns, straight from the authoritative
// catalog: the newest 200 of them, which is where the unpaged account-wide
// list stops (GET /api/sessions without a limit). It is the ownership
// answer, not a performance cache; a list that must not stop there asks
// EveryOwnedID.
func (m *Manager) OwnedIDs(scope identity.Scope) map[string]bool {
	out := map[string]bool{}
	if m.cfg.Catalog == nil {
		return nil
	}
	recs, err := m.cfg.Catalog.List(context.Background(), scope, "", 200)
	if err != nil {
		return out
	}
	for _, rec := range recs {
		out[rec.ID] = true
	}
	return out
}

// EveryOwnedID is OwnedIDs without the cap of the catalog's list (the newest
// 200), for a search: that is how an older conversation is found again. Nil
// without a catalog, empty when the catalog cannot answer, as OwnedIDs.
func (m *Manager) EveryOwnedID(scope identity.Scope) map[string]bool {
	if m.cfg.Catalog == nil {
		return nil
	}
	out := map[string]bool{}
	ids, err := m.cfg.Catalog.ActiveIDs(context.Background(), scope)
	if err != nil {
		return out
	}
	for _, id := range ids {
		out[id] = true
	}
	return out
}

// workspaceFor returns the per-root workspace pair, creating it on first use.
// The server-root pair is the always-present zero value of this lookup and is
// held in the Manager's own fields; per-owner roots get their own journal,
// checkpoint repo and memory, so two users' pre-images, checkpoints and notes
// never share a namespace even though they share a process.
func (m *Manager) workspaceFor(root string) *ownerWorkspace {
	if root == m.cfg.Cwd {
		return &ownerWorkspace{
			root: root, journal: m.journal, shadow: m.shadow,
			memory: m.cfg.Memory,
		}
	}
	m.wsMu.Lock()
	defer m.wsMu.Unlock()
	ws, ok := m.workspaces[root]
	if !ok {
		ws = &ownerWorkspace{root: root}
		ws.journal = tools.NewDirJournal(filepath.Join(m.cfg.SessionDir, "journal", journalDirKey(root)), root)
		if shadow, err := NewShadowRepo(filepath.Join(m.cfg.SessionDir, "checkpoints", journalDirKey(root)), root); err == nil {
			ws.shadow = shadow
		} else {
			fmt.Fprintf(os.Stderr, "checkpointing unavailable under %s: %v\n", root, err)
		}
		m.workspaces[root] = ws
	}
	// Per-owner memory is project-shaped memory rooted at the owner's
	// workspace: the same feature, the same directory convention, one owner
	// per directory instead of one per host. Load's diagnostics are dropped
	// here rather than printed per session — a directory that cannot be
	// created reports itself through the workspace failure above.
	//
	// Not through a link out of the owner's workspace: Load makes the
	// directory when it is missing and lists what is in it, and both would
	// happen wherever the link led (memory_held.go). While it is such a link
	// the owner has no account-wide memory; it is looked at again on each
	// call, so the memory is back once the directory is a real one again.
	if ws.memory == nil {
		if dir := memory.ProjectDir(root); tools.Confined(root, dir) {
			ws.memory, _ = memory.Load(memory.Options{Project: true, Cwd: root})
		} else if !ws.memoryOutsideSaid {
			ws.memoryOutsideSaid = true
			fmt.Fprintf(os.Stderr, "memory under %s is not used: %s leads outside it through a symbolic link\n", root, dir)
		}
	}
	// A copy, taken under the lock: the memory above can be filled in by a
	// later call, and callers read the fields without the lock.
	out := *ws
	return &out
}

// JournalFor returns the file journal that owns a root's pre-images: the
// server root's shared one, or the per-owner one in multi-user mode.
func (m *Manager) JournalFor(root string) *tools.DirJournal {
	return m.workspaceFor(root).journal
}

// ShadowFor returns the checkpoint repo for a root, nil when unavailable.
func (m *Manager) ShadowFor(root string) *ShadowRepo {
	return m.workspaceFor(root).shadow
}

// resolveWorkspaceUnder is resolveWorkspace against an arbitrary base, which
// is how an owner's sessions resolve their workspace: relative to their own
// root, confined inside it, so one user cannot point a session at another's
// directory by naming it.
func (m *Manager) resolveWorkspaceUnder(base, rel string) (string, error) {
	if rel == "" || rel == "." {
		return base, nil
	}
	if filepath.IsAbs(rel) {
		return "", fmt.Errorf("workspace must be relative to the workspace root: %q", rel)
	}
	// Join cleans the result, so the prefix check below is what keeps
	// "a/../../elsewhere" from escaping.
	abs := filepath.Join(base, rel)
	if !insideRoot(base, abs) {
		return "", fmt.Errorf("workspace escapes the workspace root: %q", rel)
	}
	fi, err := os.Stat(abs)
	if err != nil {
		return "", fmt.Errorf("workspace %q: %w", rel, err)
	}
	if !fi.IsDir() {
		return "", fmt.Errorf("workspace is not a directory: %q", rel)
	}
	return abs, nil
}

// resolveWorkspaceFor is resolveWorkspaceUnder for a conversation of owner's.
// With accounts the directory must also lie inside base once its symbolic
// links are followed: the path guard follows them, so a workspace that is a
// link, or lies under one, would put the conversation's files wherever the
// link leads (file_access.go). Without accounts a linked directory is the
// operator's own and stays allowed.
func (m *Manager) resolveWorkspaceFor(owner *identity.Scope, base, rel string) (string, error) {
	abs, err := m.resolveWorkspaceUnder(base, rel)
	if err != nil || owner == nil {
		return abs, err
	}
	if !tools.Confined(base, abs) {
		return "", fmt.Errorf("workspace %q is, or lies under, a symbolic link that leads outside the workspace root", rel)
	}
	return abs, nil
}

// sessionCwd validates the working directory a transcript was created with. A
// hand-edited session file could point anywhere on disk, and honouring it
// would move the path guard outside the server root — so anything suspicious
// quietly falls back to the root.
func (m *Manager) sessionCwd(meta *session.Meta) string {
	if meta == nil || meta.Cwd == "" {
		return m.cfg.Cwd
	}
	abs, err := filepath.Abs(meta.Cwd)
	if err != nil || !insideRoot(m.cfg.Cwd, abs) {
		return m.cfg.Cwd
	}
	return abs
}

// insideRoot reports whether abs is the root itself or lives underneath it.
func insideRoot(root, abs string) bool {
	return abs == root || strings.HasPrefix(abs, root+string(filepath.Separator))
}

// citeSection is the citation contract for a new session's system prompt,
// appended last of the sections: it constrains how the final answer is written,
// so it sits closest to the conversation. Empty when citations are off;
// SystemPrompt drops empty sections.
func (m *Manager) citeSection() string {
	if !m.cfg.Citations {
		return ""
	}
	return agent.CitationSectionCore()
}

// citeToolPrompts are the citation rules that follow a tool (agent.CitationToolPrompts):
// sent while the session declares it, and only when citations are on.
func (m *Manager) citeToolPrompts() []agent.ToolPrompt {
	if !m.cfg.Citations {
		return nil
	}
	return agent.CitationToolPrompts()
}

// Get returns a live session, loading it from disk when it is not in memory.
func (m *Manager) Get(id string) (*Session, error) {
	if !validID(id) {
		return nil, ErrNotFound
	}
	for {
		m.mu.Lock()
		if m.closed || m.deleting[id] {
			m.mu.Unlock()
			return nil, ErrNotFound
		}
		load := m.sessionLoads[id]
		if s, ok := m.sessions[id]; ok && (load == nil || !load.retiring) {
			s.touch()
			m.mu.Unlock()
			// A loaded conversation's directory may have been swapped for a
			// link since it was loaded: nothing is done with it while it
			// leads outside its account's workspace (file_access.go).
			if s.workspaceOutside() {
				return nil, ErrWorkspaceOutside
			}
			return s, nil
		}
		if load != nil {
			m.mu.Unlock()
			<-load.done
			if load.retiring {
				continue
			}
			if load.err == nil && load.session.workspaceOutside() {
				return nil, ErrWorkspaceOutside
			}
			return load.session, load.err
		}
		if m.sessionLoads == nil {
			m.sessionLoads = make(map[string]*sessionLoad)
		}
		load = &sessionLoad{done: make(chan struct{})}
		m.sessionLoads[id] = load
		m.mu.Unlock()
		return m.loadReservedSession(id, load)
	}
}

func (m *Manager) loadReservedSession(id string, load *sessionLoad) (*Session, error) {
	s, err := m.loadSession(id)
	m.mu.Lock()
	if err == nil {
		switch {
		case m.closed:
			err = errors.New("server is shutting down")
		case m.deleting[id]:
			err = ErrNotFound
		default:
			if _, statErr := os.Stat(m.transcriptPath(id)); statErr != nil {
				err = ErrNotFound
			} else if existing := m.sessions[id]; existing != nil {
				// Defensive for a separately published instance. Discarding a
				// temporary constructor never revokes or persists the winner.
				m.mu.Unlock()
				s.closeUnpublished()
				s = existing
				m.mu.Lock()
			} else {
				m.sessions[id] = s
			}
		}
	}
	m.mu.Unlock()
	if err == nil && s != nil && s.studioID != "" {
		s.syncStudioCapabilitiesAtIdle()
	}
	if err != nil && s != nil {
		s.closeUnpublished()
		s = nil
	}
	m.mu.Lock()
	load.session, load.err = s, err
	delete(m.sessionLoads, id)
	close(load.done)
	m.mu.Unlock()
	if err == nil && s != nil {
		// Recovery may wake the Agent. Publish the fully constructed session and
		// release the load reservation before any completion can start a run.
		go s.restoreShellJobs()
	}
	return s, err
}

// loadSession constructs one private instance. Only loadReservedSession may
// publish it; it performs no registry mutation while doing disk/model setup.
func (m *Manager) loadSession(id string) (*Session, error) {

	path := m.transcriptPath(id)
	if _, err := os.Stat(path); err != nil {
		return nil, ErrNotFound
	}
	store, err := session.Open(path)
	if err != nil {
		return nil, err
	}
	studioBinding, studioBound := m.studio.binding(id)
	if meta := store.Meta(); meta != nil && meta.Runtime != "" {
		if !studioBound || meta.Runtime != studioBinding.runtime() {
			return nil, errors.New("conversation runtime binding is missing or unsupported")
		}
	} else if studioBound {
		return nil, errors.New("conversation runtime marker is missing")
	}
	// A recovered transcript that says nothing is indistinguishable from a healthy
	// one. The browser has no place to show this yet, so it goes to the server
	// console, which is where an operator would look for it.
	for _, d := range store.Diagnostics() {
		fmt.Fprintf(os.Stderr, "session %s: %s\n", id, d)
	}
	// The catalog row — not the file's presence — answers who this session
	// belongs to, and therefore whose memory and workspace roots to build it
	// against. No row means the classic unowned session (single-user server,
	// or a CLI-written transcript); the HTTP layer has already refused to name
	// such an id in multi-user mode, so reaching here with one is an internal
	// caller, which gets exactly the single-user treatment.
	var owner *identity.Scope
	if m.cfg.Catalog != nil {
		if rec, err := m.cfg.Catalog.OwnerOf(context.Background(), id); err == nil {
			scope := rec.Scope
			owner = &scope
		}
	}
	if studioBound && ((owner == nil) != (studioBinding.Owner == nil) || (owner != nil && *owner != *studioBinding.Owner)) {
		return nil, errors.New("Agent conversation ownership does not match its binding")
	}
	model := m.cfg.Model
	if meta := store.Meta(); meta != nil && meta.Model != "" {
		if _, err := config.Resolve(meta.Model); err == nil {
			model = meta.Model
		}
	}
	if studioBound {
		// A conversation's last in-allowlist switch outlives restarts: it is
		// part of the binding, not of the immutable definition snapshot.
		model = studioBinding.currentModel()
		// A conversation of an account's assistant opens on the models the
		// assistant has now: on the default when it changed while the
		// conversation was out of memory, or when the model it was switched
		// to was taken away (that one would not open at all).
		if a, ok := m.studio.get(studioBinding.Agent.ID); ok && m.studio.isSuper(a.ID) {
			model = superConversationModel(studioBinding, a, model)
		}
	}
	cfg, err := config.Resolve(model)
	if err != nil {
		return nil, err
	}
	usage, delegated := store.UsageTotals()
	// What its drawn blocks' repairs spent is the conversation's too, kept
	// beside the transcript rather than in it (diagram_repair.go).
	usage = withDiagramRepairSpend(usage, store.Path())
	cwd := m.sessionCwd(store.Meta())
	if owner != nil {
		// An owned session's working directory stays inside its owner's root
		// even when the transcript claims otherwise (a hand-edited or imported
		// file): the path guard must never leave the owner's tree, which is
		// the one thing the single-user clamp above cannot promise.
		// Nor may it lead out through a symbolic link: the guard follows
		// links, and the directory may have become one, or come to lie under
		// one, since the conversation was created (file_access.go).
		userRoot := m.UserRoot(*owner)
		if !insideRoot(userRoot, cwd) || !tools.Confined(userRoot, cwd) {
			cwd = userRoot
		}
	} else if studioBound && studioBinding.MCPExport {
		// The same for an MCP-exported Agent's conversation and the Agent's
		// own directory (file_access.go, exportedAgentRoot).
		if own := m.exportedAgentRoot(studioBinding.Agent.ID); own != "" && (!insideRoot(own, cwd) || !tools.Confined(own, cwd)) {
			cwd = own
		}
	}
	followups := m.cfg.Followups
	if followups && studioBound && studioBinding.runtime() == studioWebRuntime {
		meta := store.Meta() // the runtime binding was verified above
		followups = meta.BackgroundTask == nil && meta.Sentinel == nil && meta.AgentWorkflow == nil
		if followups && !studioBinding.ScheduleContinuation && studioBinding.Assistant == nil {
			followups = !m.legacyFollowupWorker(id, studioBinding)
		}
	}
	return m.newSession(store, cfg, store.TimedMessages(""), cwd, usage, delegated, owner, followups), nil
}

// transcriptPath locates a session file: user sessions sit at the top of the
// session dir, delegated runs one level down (see session.SubagentDirName).
// The subagents/ copy is only consulted when the top level misses, so an id
// can never shadow a user session.
func (m *Manager) transcriptPath(id string) string {
	top := filepath.Join(m.cfg.SessionDir, id+".jsonl")
	if _, err := os.Stat(top); err == nil {
		return top
	}
	return filepath.Join(m.cfg.SessionDir, session.SubagentDirName, id+".jsonl")
}

// Delete removes a session file. An in-progress run blocks it: deleting the
// transcript of something still writing to it loses data for no reason.
func (m *Manager) Delete(id string) error { return m.deleteSession(id, true) }

// DeleteRetainingFiles is Delete without collecting the uploads the
// conversation referenced: a room's further Agent goes, and what its
// conversation was given stays for the room, whose chat may point at it
// (room_agents.go).
func (m *Manager) DeleteRetainingFiles(id string) error { return m.deleteSession(id, false) }

func (m *Manager) deleteSession(id string, collectUploads bool) error {
	if !validID(id) {
		return ErrNotFound
	}
	m.mu.Lock()
	if m.closed || m.deleting[id] {
		m.mu.Unlock()
		return ErrNotFound
	}
	if m.deleting == nil {
		m.deleting = make(map[string]bool)
	}
	// Reserve deletion before waiting for a private constructor (or an
	// eviction's close) to drain. A constructor must not publish after the
	// Office preflight has revoked the conversation's previous generation.
	m.deleting[id] = true
	if load := m.sessionLoads[id]; load != nil {
		m.mu.Unlock()
		<-load.done
		m.mu.Lock()
		if m.closed {
			delete(m.deleting, id)
			m.mu.Unlock()
			return ErrNotFound
		}
	}
	s, live := m.sessions[id]
	afterDelete := m.afterSessionDelete
	m.wg.Add(1)
	m.mu.Unlock()
	defer m.wg.Done()
	// The per-id reservation excludes new loads while preflight examines the
	// session, Office documents and disk. Other sessions can be read throughout.
	markedClosing, retire := false, false
	defer func() {
		if markedClosing && !retire {
			s.mu.Lock()
			if s.closeDone == nil {
				s.closing = false
			}
			s.mu.Unlock()
		}
		m.mu.Lock()
		delete(m.deleting, id)
		if retire && m.sessions[id] == s {
			delete(m.sessions, id)
		}
		m.mu.Unlock()
	}()
	if live {
		s.mu.Lock()
		if s.busyLocked() {
			s.mu.Unlock()
			return ErrRunActive
		}
		markedClosing = !s.closing
		s.closing = true
		s.mu.Unlock()
	}
	// Asked while the binding is still there: an MCP-exported Agent's
	// conversation is held to the Agent's own directory (file_access.go), and
	// the clean-up below has to know.
	exportedRoot := ""
	if b, ok := m.studio.binding(id); ok && b.Owner == nil && b.MCPExport {
		exportedRoot = m.exportedAgentRoot(b.Agent.ID)
	}
	resultOwner, err := m.sessionResultOwnerForDelete(id, s)
	if err != nil {
		return err
	}
	if m.officeBeforeDelete != nil {
		if err := m.officeBeforeDelete(id); err != nil {
			return err
		}
	}
	retire = true

	if live {
		s.Close()
	}
	// Close drains foreground work, background child processes and completion
	// hooks before their result registry can be removed. Cleanup is explicit,
	// so retained/active-read TTL protection does not preserve a deleted scope.
	// On failure the transcript and ownership row remain intact for retry;
	// files already removed during a partial cleanup cannot be restored.
	if m.cfg.WebServices != nil {
		if err := m.cfg.WebServices.DeleteSession(context.Background(), sessionResultOwnerKey(resultOwner), id); err != nil {
			return fmt.Errorf("managed Web service cleanup pending; conversation retained for retry: %w", err)
		}
	}
	removeSpill := tools.RemoveResultScopeSpill
	if m.spillScopeCleanup != nil {
		removeSpill = m.spillScopeCleanup
	}
	if err := removeSpill(tools.DefaultSpillDir(), sessionResultScope(id, resultOwner)); err != nil {
		return fmt.Errorf("Spill 清理失败，会话记录尚未删除，可重试: %w", err)
	}
	if err := os.RemoveAll(m.shellJobStoreDir(id, resultOwner)); err != nil {
		return fmt.Errorf("后台命令记录清理失败，会话记录尚未删除，可重试: %w", err)
	}
	// Its subagents, Skill package data, restore points and sentinel receipts
	// (session_delete_leftovers.go), read from the transcript while it is
	// there.
	tp := m.transcriptPath(id)
	if err := m.removeSessionData(id, resultOwner, m.readSessionLeftovers(tp)); err != nil {
		return fmt.Errorf("会话附带的数据清理失败，会话记录尚未删除，可重试: %w", err)
	}
	// Ownership ends before the file does: a tombstoned id stays taken even
	// if the file removal below fails, and a crash between the two leaves an
	// unreachable file rather than an ownerless visible one.
	if m.cfg.Catalog != nil {
		if terr := m.cfg.Catalog.Tombstone(context.Background(), *resultOwner, id); terr != nil {
			return terr
		}
	}
	// What goes with the conversation goes now that it is no one's: a share
	// of it must not outlive it even if the file removal below fails.
	if afterDelete != nil {
		afterDelete(id)
	}
	// Read what the cleanup needs before the transcript goes: the session's
	// workspace and the uploads its messages reference.
	refs, cwd := sessionUploadRefs(tp)
	if err := os.Remove(tp); err != nil {
		if os.IsNotExist(err) {
			return ErrNotFound
		}
		return err
	}
	_ = os.Remove(browserIconArchivePath(tp))
	_ = os.Remove(inboxPath(tp))
	_ = os.Remove(roomLogPath(tp))
	_ = os.Remove(roomAuditPath(tp))
	session.RemoveRunState(tp)
	_ = os.Remove(goalPath(tp))
	// Under the reviews' lock, the session being closed by now: a review
	// finishing as its conversation goes writes only while the conversation
	// is open (runCodeReview), so it cannot put the file back after this.
	codeReviewMu.Lock()
	_ = os.Remove(codeReviewPath(tp))
	codeReviewMu.Unlock()
	// The same for its drawn blocks' repairs (runDiagramRepair). The sweep of
	// the transcript's side files below takes the file too, but not under the
	// lock a repair finishing now would write it under.
	removeDiagramRepairs(tp)
	if m.resumes != nil {
		m.resumes.drop(id)
	}
	m.afterSessionRemoved(id, tp, resultOwner)
	// The working directory is what the transcript says it was, and by now it
	// may be a link out of the account's workspace (the conversation can be
	// deleted in that state; it cannot be opened). The clean-up removes files
	// by the names this conversation used, and through such a link they would
	// be another account's uploads of the same names: nothing is collected
	// then.
	held := resultOwner == nil || tools.Confined(m.UserRoot(*resultOwner), cwd)
	if resultOwner == nil && exportedRoot != "" {
		held = tools.RealAt(m.cfg.Cwd, exportedRoot) && tools.Confined(exportedRoot, cwd)
	}
	if collectUploads && held {
		m.gcSessionUploads(id, cwd, refs)
	}
	return nil
}

// newSession wires a transcript store into a live Session. cwd is the
// session's working directory — the server root or one of its subdirectories —
// and it is what the tool registry's path guard confines file tools to. The
// journal stays workspace-wide: its paths are root-relative, so writes from
// any workspace subdirectory still land in the same workspace view.
//
// owner is the session's owning scope in multi-user mode (nil = the classic
// unowned session). It selects the per-owner workspace pair — journal,
// checkpoint repo, memory — that everything below resolves against, which is
// the whole of the isolation story: same tools, same runtime, one owner's
// roots.
//
// usage/delegated are the totals recovered from the transcript's stats
// SetMaxTurnsOverride applies the settings dialog's turn cap. n <= 0 explicitly
// disables it. The stored value covers sessions created later; the loop below
// pushes the choice into every cached session's agent too, so the next run of an
// already-open conversation obeys the save without a reload.
func (m *Manager) SetMaxTurnsOverride(n int) {
	if n < 0 {
		n = 0
	}
	m.maxTurnsOverride.Store(int64(n))
	m.mu.Lock()
	sessions := make([]*Session, 0, len(m.sessions))
	for _, s := range m.sessions {
		sessions = append(sessions, s)
	}
	m.mu.Unlock()
	for _, s := range sessions {
		s.mu.Lock()
		a := s.agent
		s.mu.Unlock()
		if a != nil {
			m.applyMaxTurns(a)
		}
	}
}

// SetMemoryAuto applies the settings dialog's memory-distillation switch.
// Nothing is pushed into sessions: maybeDistillMemory reads the live value
// through MemoryAutoEnabled at a run's end, so the toggle takes effect on the
// next run of even an already-open conversation.
func (m *Manager) SetMemoryAuto(on bool) {
	m.memoryAuto.Store(on)
}

// MemoryAutoEnabled reports whether completed runs distil into the Agent's
// memory directory right now.
func (m *Manager) MemoryAutoEnabled() bool {
	return m.memoryAuto.Load()
}

// effectiveMaxTurns is the cap a newly created session starts with. Zero means unlimited.
func (m *Manager) effectiveMaxTurns() int {
	return int(m.maxTurnsOverride.Load())
}

func (m *Manager) applyMaxTurns(a *agent.Agent) {
	if n := m.effectiveMaxTurns(); n > 0 {
		a.SetMaxTurns(n)
	} else {
		a.SetUnlimitedTurns()
	}
}

// records (zero for a fresh session). They seed three places that must agree:
// the agent's counters, the hub's snapshot, and the recorded baseline that
// keeps the next finish() from re-recording history as a delta.
func (m *Manager) newSession(store *session.Store, cfg config.Resolved, history []session.Timed, cwd string, usage, delegated llm.Usage, owner *identity.Scope, followups bool) *Session {
	id := strings.TrimSuffix(filepath.Base(store.Path()), ".jsonl")
	binding, studioBound := m.studio.binding(id)
	if studioBound {
		binding = binding.effectiveSkillBinding()
	}
	if studioBound && binding.runtime() == studioRuntime {
		s := m.newStudioSession(store, cfg, history, usage, delegated, owner, binding.Agent)
		s.gate.OnDecision(m.approvalRecorder(s))
		return s
	}
	if studioBound {
		cfg = applyStudioEffortFor(cfg, binding.Assistant)
	}
	root := m.cfg.Cwd
	if owner != nil {
		root = m.UserRoot(*owner)
	}
	// A conversation of an Agent reached over its own MCP endpoint has no
	// account and is held to the Agent's own directory (file_access.go).
	held := ""
	if owner == nil && studioBound && binding.MCPExport {
		held = m.exportedAgentRoot(binding.Agent.ID)
	}
	ws := m.workspaceFor(root)
	// One consistent view of the skill-derived projections: an upload can swap
	// them while this build runs, and a session torn between old prompt section
	// and new tool set is a session neither load explains.
	v := m.skillViews()
	// A Studio definition may pin a capability subset: its Skills selection
	// narrows every skill-derived surface at once, its MCP selection narrows
	// the pool projection below. Legacy definitions (nil selections) keep
	// every other surface but stop paying manifest-tool schema tokens — the
	// editor is where an explicit selection is made. Ordinary sessions (no
	// binding at all: embed bridge, MCP submit, legacy global schedules) have no selection
	// mechanism of their own, so the global set stays their registration.
	var mcpOnly map[string]bool
	invocationSkills := m.Skills()
	explicitSkills := false
	// The definition's native-tool selection travels the same pointer semantics
	// as its Skills: nil is the legacy full set. browserTool is the arming
	// path's half of the decision — the registry's half is Enabled below.
	toolSelection := m.studioNativeSelection(binding.effectiveNativeAgent())
	browserTool := !studioBound || toolSelected(toolSelection, "browser")
	if studioBound {
		effective := binding.Agent
		effective.MCPServers = binding.effectiveMCPServers()
		subset, only := m.studioSelection(effective)
		// The account's own assistant writes its reports' web pages from the
		// work-report Skill (super_report_page.go): offered to it, and only
		// to it, as one it may pick up itself. Elsewhere the Skill is asked
		// for by name only, so selecting it costs no prompt.
		if subset != nil && binding.Assistant != nil && binding.Assistant.Role == assistantRoleSuper && (owner == nil || !owner.IsRoom()) {
			subset = withReportSkill(subset, m.Skills())
		}
		if subset != nil {
			v = m.filterSkillViews(v, subset)
			invocationSkills = subset
			explicitSkills = true
		}
		mcpOnly = only
		if !explicitSkills {
			v = m.unregisterSynthTools(v)
		}
		if authored, err := m.authoredSkills(owner, binding.Agent.ID); err == nil && len(authored) > 0 {
			invocationSkills = appendAuthoredSkills(invocationSkills, authored)
			v = m.filterSkillViews(v, invocationSkills)
		}
	}
	// Assistants use a role-specific selection alongside their coordination
	// tools. Work-item conversations use the selected Agent's normal tools.
	var assistantRole *studioAssistantRole
	if studioBound && binding.Assistant != nil && (binding.Assistant.Role == assistantRoleRouter || binding.Assistant.Role == assistantRoleSuper) {
		role := *binding.Assistant
		assistantRole = &role
	}
	assistantRouter := assistantRole != nil
	personalCommands := superRole(assistantRole) && !roomSuper(assistantRole, owner) &&
		m.personalAssistantOperator != nil && m.personalAssistantOperator(owner)
	if assistantRouter {
		roleTools := []string{}
		if personalCommands {
			roleTools = []string{"bash"}
		}
		// A member's own Agent in a room works in the room's workspace like
		// any room Agent: it may change files there, every change reviewed by
		// whoever asked (room_member_agents.go). It still runs nothing.
		if assistantRole.Role == assistantRoleSuper && owner != nil && owner.IsRoom() {
			roleTools = []string{"write", "edit"}
		}
		toolSelection = &roleTools
		browserTool = false
	}
	// A group conversation's commands run inside the strict per-session
	// boundary or not at all, and its subagents run none (room_shell.go).
	var roomShell *tools.CommandScope
	roomNoShell := false
	childTools := cloneToolSelection(toolSelection)
	if owner != nil && owner.IsRoom() {
		if scope, err := roomShellScopeFunc(cwd, v.readRoots); err == nil {
			roomShell = scope
		} else {
			roomNoShell = true
			toolSelection = withoutShell(toolSelection)
		}
		childTools = withoutShell(toolSelection)
	}
	// An ordinary conversation's commands get the same kind of boundary on
	// Linux, with its account's own home and /tmp (room_shell.go,
	// sessionShellScope); nil keeps the generic sandbox.
	shellScope := roomShell
	if owner == nil || !owner.IsRoom() {
		var noShell bool
		// What full access and an approved escalation widen to: the account's
		// workspace, or what the conversation is held to instead.
		wide := root
		if held != "" {
			wide = held
		}
		shellScope, noShell = sessionShellScopeFunc(m, cwd, wide, v.readRoots, owner)
		if noShell {
			// A multi-account host that cannot apply the boundary: no
			// commands rather than commands that reach other accounts.
			roomNoShell = true
			toolSelection = withoutShell(toolSelection)
			childTools = withoutShell(toolSelection)
		}
	}
	// What the tools are built with. Where the conversation has no commands
	// that is not "no boundary" (which would send a skill's declared commands
	// to the generic sandbox, where every account's files are visible) but
	// the scope that refuses every command: bash is already out of the
	// selection, the commands a manifest declares are not registered, and
	// the subagent processes get the same.
	toolScope := shellScope
	if roomNoShell {
		toolScope = tools.NoCommandScope()
	}
	hub := NewHub()
	hub.Seed(history)
	m.restoreDiveHistory(hub, id)
	hub.SetCompactions(store.Compactions(""))
	seedTurnFiles(hub, store)
	modelHistory := store.PromptTimedMessages("")
	hub.SetRunInfo(cfg.Model, cfg.Provider, cfg.ContextWindow, cfg.WorkingWindow)
	hub.SetUsage(usage)
	if owner != nil && owner.IsRoom() {
		// A group conversation shows who is watching it.
		hub.EnablePresence()
	}

	policy := NewPolicy()
	if owner != nil && owner.IsRoom() {
		// A room reviews every mutation from the moment it loads, including
		// after a restart or an idle eviction: approval mode is memory only,
		// and the ordinary default (bash-only review) is not a room's rule.
		state := policy.Set(ModeStrict, 0)
		hub.Publish(Event{Type: EvPolicyChanged, Policy: &state, By: "room"})
	} else {
		// The mode chosen for this conversation, or synced to it, or the
		// Agent's default for one that never chose (approval.go).
		agentID, meta := "", store.Meta()
		if studioBound {
			agentID = binding.Agent.ID
		}
		background := meta != nil && (meta.BackgroundTask != nil || meta.Sentinel != nil || meta.AgentWorkflow != nil)
		mode, ok := m.restoredApprovalMode(store, owner, agentID, background)
		if personalCommands {
			mode, ok = ModeAuto, true
		}
		if ok && mode != ModeStandard {
			// The snapshot's mode follows the events, like a room's above.
			state := policy.Set(mode, 0)
			hub.Publish(Event{Type: EvPolicyChanged, Policy: &state, By: "restore"})
		}
		// Its runs, cards and questions change the status of work the
		// assistant hands it: the assistant's viewers hear (assistant_push.go).
		// The account's other pages hear too, so their lists show it running
		// or waiting at once rather than at their next poll.
		if studioBound && assistantRole == nil && !background {
			worker, nudge := m.assistantWorkerObserver(owner, binding.Agent.ID), m.sessionNudgeObserver(owner, id)
			// And the account's webhook, when no page of theirs would say it (notify_webhook.go).
			webhook := m.sessionWebhookObserver(owner, id, binding.Agent.ID, binding.Agent.Name)
			hub.Observe(func(e Event) {
				worker(e)
				nudge(e)
				webhook(e)
			})
		}
		// A background execution — a scheduled run, a sentinel's, a
		// workflow's — has nobody in it: a step that waits for confirmation
		// is told to the account at once, and refused at the gate's deadline
		// if nobody answers it (gate.go). On 11-18 one sat waiting for a
		// confirmation, and nobody was told.
		if studioBound && assistantRole == nil && background {
			webhook := m.sessionWebhookObserver(owner, id, binding.Agent.ID, binding.Agent.Name)
			hub.Observe(func(e Event) {
				if e.Type == EvGateRequest || e.Type == EvUserInputRequest {
					webhook(e)
				}
			})
		}
	}
	// Declared read-only tools skip review like the read-only built-ins do.
	// Marked per session on a policy computed from the snapshot above, because
	// the annotation travels with the manifest and the manifest is fixed for
	// the session's life once captured here.
	policy.MarkReadOnly(v.synthRO...)
	// A member's own Agent in a room hands work on without asking the room:
	// the tool itself refuses anyone but the member, and the work asks its
	// approvals in the member's own conversation (room_member_agents.go).
	if assistantRole != nil && assistantRole.Role == assistantRoleSuper && owner != nil && owner.IsRoom() {
		policy.AllowTool(tools.WorkItemName)
	}
	// Reading the group one is in changes nothing (room_tool.go).
	if owner != nil && owner.IsRoom() {
		policy.AllowTool(tools.RoomToolName)
	}
	boundRuntimeSkill, runtimeSkillTools, runtimeSkillPrompt := m.runtimeSkillTools(binding, id)
	if boundRuntimeSkill != nil {
		invocationSkills = append(append([]skills.Skill(nil), invocationSkills...), boundRuntimeSkill.Skills()...)
	}
	for _, t := range runtimeSkillTools {
		if ro, ok := t.(tools.ReadOnlyCapable); ok && ro.IsReadOnly() {
			policy.MarkReadOnly(t.Name())
		}
	}
	// Copy the shared view's slice before composing this session's tools.
	sessionTools := append(append([]tools.Tool(nil), v.synthTools...), runtimeSkillTools...)
	if assistantRouter {
		sessionTools = nil // declared Skill tools execute; a Router does not
	}
	if m.officeForSession != nil && (!studioBound || explicitSkills) && !assistantRouter {
		for _, sk := range invocationSkills {
			if sk.Name == "office" || sk.Name == "docs" {
				if link := m.officeForSession(id, cwd, owner, hub); link != nil {
					sessionTools = append(sessionTools, &tools.Office{Link: link})
				}
				break
			}
		}
	}
	// Seed the initial view without network I/O. New runs refresh this owner's
	// pool and replace only MCP entries. Explicit server trust is separate from
	// remembered session approvals so removal or redefinition can revoke those.
	mcpTools, mcpTrusted := m.mcpProjectionFor(sessionTools, owner, mcpOnly)
	if assistantRouter {
		mcpTools, mcpTrusted = nil, nil
	}
	gate := NewWebGate(hub, policy, m.cfg.GateTimeout)
	interactive := false
	if meta := store.Meta(); meta != nil && meta.BackgroundTask == nil && meta.Sentinel == nil && meta.AgentWorkflow == nil {
		interactive = true
	}
	// A conversation a person is in waits for them at a card; a background
	// execution, or every conversation of an unattended server, does not.
	gate.Attend(interactive && !m.cfg.Unattended)
	keepRunState(gate, hub, store)
	m.restoreResume(store, hub)
	goal := loadGoal(store.Path())
	hub.restoreGoal(goal)
	s := &Session{
		goal:         goal,
		retryNow:     llm.NewRetryNow(),
		roomNoShell:  roomNoShell,
		shellScope:   shellScope,
		ID:           strings.TrimSuffix(filepath.Base(store.Path()), ".jsonl"),
		mgr:          m,
		assistant:    assistantRole,
		hub:          hub,
		policy:       policy,
		gate:         gate,
		browser:      NewBrowserGate(gate),
		store:        store,
		cfg:          cfg,
		cwd:          cwd,
		root:         root,
		held:         held,
		owner:        owner,
		shadow:       ws.shadow,
		persisted:    len(modelHistory),
		recorded:     session.Recorded{Usage: usage, Delegated: delegated},
		mcpReserved:  sessionTools,
		runtimeSkill: boundRuntimeSkill,
		// The session's skill snapshot for observation: captured with the
		// same views lock as the prompt section and tool set, so a reload
		// can never re-attribute this session's reads or executions.
		skillSnapshot: append([]skillSnapshotEntry(nil), v.snapshot...),
		browserTool:   browserTool,
	}
	// The public MCP entry has no account, even on a single-user server.
	s.personalWebUnits = !binding.MCPExport && ((owner == nil && !m.Isolation()) || (owner != nil && owner.Valid() && !owner.IsRoom()))
	s.touch()
	gate.OnDecision(m.approvalRecorder(s))
	// No tool call of a run goes ahead while the working directory leads
	// outside the account's workspace (file_access.go).
	gate.Before(RuleWorkspaceOutside, func() string {
		if reason := s.workspaceRefusal(); reason != "" {
			return reason
		}
		if personalCommands && !m.personalAssistantOperator(owner) {
			return "Operator access changed. Reopen the personal assistant before using its tools."
		}
		return ""
	})
	// A submitted plan is shown on a card of its own: it needs no second one,
	// in any mode (plan.go).
	policy.MarkSelfConfirming(tools.SubmitPlanName)
	// In full access the file tools reach the whole account workspace; its
	// commands do too, for as long as the mode lasts. A room never widens.
	if shellScope != nil && shellScope != roomShell {
		shellScope.Wide = s.fullFileAccess
	}
	// Other conversations' memory stays out of the boundary as the owner's
	// switch stands at each command; in a room, the other members' Agents'
	// memory of the room always does (memory_fence.go).
	if shellScope != nil {
		shellScope.Fence = s.memoryFence
	}
	// Commands that only read, where read may already look, run without a
	// card in the default mode (policy.go, SetReadScope); the account's saved
	// rules for the Agent cover the commands it said to always allow
	// (policy_rules.go). A group conversation keeps none.
	policy.SetReadScope(s.readScope)
	// Inside its own boundary, one without the network, an ordinary
	// conversation's commands run without a card in the default mode; with
	// the network they ask as they do without a boundary. Auto mode uses the
	// account's configured confirmation checks (policy.go).
	inside := shellScope != nil && shellScope != roomShell
	policy.SetBoundary(inside, inside && shellScope.Network)
	if owner == nil || !owner.IsRoom() {
		policy.SetRules(s.sessionRules)
		policy.setAutoSettings(s.sessionAutoSettings)
		gate.OnSaveRule(s.saveRuleFromCard)
	}
	// A conversation that has read content from outside it is asked about
	// more afterwards, for as long as it lasts (external_input.go). The mark
	// is in the transcript; one from before the mark was kept is read for
	// what it fetched.
	s.externalKept = store.ExternalInput()
	if s.externalKept || readOutside(store.Messages("")) {
		policy.MarkExternal()
		state := policy.State()
		hub.Publish(Event{Type: EvPolicyChanged, Policy: &state, By: "restore"})
	}
	policy.SetGivenAddresses(s.addressGiven)
	gate.OnAllowed(s.callAllowed)
	if interactive {
		s.userInput = NewWebUserInputWithStore(hub, DefaultUserInputTimeout, store.Path(), s.deliverUserInputAnswer)
	}
	if m.cfg.browser != nil {
		s.nativeBrowser = newNativeBrowser(m.cfg.browser)
		s.nativeBrowser.bindDownloads(s, m.browserDownloadPolicy)
		s.nativeBrowser.uploadRoot = s.cwd
		icons := newBrowserIconArchive(store.Path(), owner)
		s.nativeBrowser.rememberIcons = icons.remember
		s.nativeBrowser.storeScreenshot = s.storeBrowserScreenshot
		s.browser.executor = s.nativeBrowser
		// Bind host metadata independently of the initial selection so a later
		// native-tool grant reuses this same Agent-scoped browser channel.
		{
			bookmarkOwner := owner
			if owner != nil {
				copy := *owner
				bookmarkOwner = &copy
			}
			bookmarkAgentID := ""
			if studioBound {
				bookmarkAgentID = binding.Agent.ID
			}
			s.browser.bookmarks = func(ctx context.Context, query string, limit, offset int) (tools.BrowserReply, error) {
				if err := ctx.Err(); err != nil {
					return tools.BrowserReply{}, err
				}
				return m.browserBookmarkReply(bookmarkOwner, query, limit, offset, bookmarkAgentID)
			}
		}
	}
	if studioBound {
		s.studioID, s.studioName = binding.Agent.ID, binding.Agent.Name
		s.studioWeb = true
		// The Agent's own memory layer: one directory per definition under the
		// owner's root, shared by every session of this Agent. Background
		// executions (schedule, sentinel, workflow) share the directory but do
		// not distill into it — their transcripts are task output, not
		// conclusions a person steered.
		if validAgentDirName(binding.Agent.ID) {
			s.agentMemoryPath = memory.ProjectDir(filepath.Join(root, "agents", binding.Agent.ID))
		}
		// Eligibility for distillation is fixed here (identity), while the
		// on/off switch is the Manager's live setting read at each run's end.
		s.memoryDistill = s.agentMemoryPath != "" &&
			s.store.Meta().BackgroundTask == nil && s.store.Meta().Sentinel == nil && s.store.Meta().AgentWorkflow == nil
		// The capability contract of the pinned definition revision: the
		// model allowlist SetModel checks against, the skills /skill:name may
		// expand, and the server set every MCP refresh re-narrows to. Model and
		// Skill/native/MCP policies may move at idle boundaries; Agent identity
		// and instructions retain their original definition snapshot.
		s.studioModels = binding.allowedModels()
		s.invocationSkills = invocationSkills
		s.mcpOnly = mcpOnly
		if meta := store.Meta(); s.personalWebUnits && !assistantRouter && (interactive || meta != nil && meta.AgentWorkflow != nil) {
			s.plugins = &sessionPlugins{agentID: s.studioID}
			mcpTools = s.plugins.project(m.plugins, mcpTools, sessionTools, mcpTrusted)
		}
	}
	policy.ReplaceMCP(mcpTools, mcpTrusted)
	// A managed transform uses this session's existing command permission. The
	// Office tool alone cannot grant a definition that withheld bash a shell.
	commandProtectionManifest := ""
	if m.officeCommandProtection != nil {
		manifest, protectionErr := m.officeCommandProtection(cwd, owner)
		commandProtectionManifest = manifest
		if protectionErr != nil {
			if commandProtectionManifest == "" {
				commandProtectionManifest = filepath.Join(m.cfg.SessionDir, "office-command-protection", ".unavailable-"+officeHash([]byte(s.ID))+".json")
			}
			hub.Publish(Event{Type: EvError, Error: "文档修改保护暂未就绪；命令不会绕过文档事务。请检查文档状态后重试。"})
		}
	}
	for _, tool := range sessionTools {
		if officeTool, ok := tool.(*tools.Office); ok {
			if link, ok := officeTool.Link.(*officeLink); ok {
				link.commandSession = s
				link.commandEnabled = toolSelection == nil || slices.Contains(*toolSelection, "bash")
			}
		}
	}
	// Attachments first: the tool registration below (Options.Images) resolves
	// against the images still present in model context.
	s.seedImages(modelHistory)
	s.seedManagedOfficeAttachments()
	// The background runner's context is the session's own: independent of any
	// run, cancelled when the session closes or is evicted. The hooks are the
	// session's methods, which is what puts a backgrounded child's progress on
	// the same hub every subscriber is already watching.
	bgCtx, bgCancel := context.WithCancel(context.Background())
	s.bgCancel = bgCancel
	// The same lifetime parents follow-up generation: a run's context dies with
	// the run, and this work only starts as the run ends.
	s.sessCtx = bgCtx
	s.followupsOn = followups
	// A recap is written for a person's own conversation (recap.go), and one
	// left standing by an earlier life of this session is put back.
	s.recap.on = m.cfg.Followups && interactive && !(owner != nil && owner.IsRoom())
	s.restoreRecap()
	s.restoreCodeReview()
	s.bg = tools.NewBgRunner(bgCtx, tools.BgHooks{
		OnStart:    s.onBgStart,
		OnFrame:    s.onBgFrame,
		OnComplete: s.onBgComplete,
	})
	s.initShellJobs(bgCtx)
	// A bad spec was already rejected at startup, so neither call can fail here.
	// A model that declares no window is not a failure either: both thresholds
	// then come from the working window alone (agent.WorkingWindow).
	editCfg, _ := agent.ParseContextEdit(m.cfg.ContextEdit, cfg.ContextWindow, cfg.WorkingWindow)
	compactCfg, _ := agent.ParseCompactSpec(m.cfg.Compact, cfg.ContextWindow, cfg.WorkingWindow)
	// A conversation has one memory scope. Agent notes are loaded fresh so
	// another conversation of this Agent's recent writes are listed too.
	memStore := ws.memory
	// Asked before the directory is made or listed, so that nothing is done
	// through a link out of the account's workspace (memory_held.go).
	if studioBound {
		memStore = nil
		if s.memoryDir() != "" {
			unlock := memory.LockNoteRoot(s.agentMemoryPath)
			if _, exists := m.studio.get(s.studioID); exists && s.memoryDir() != "" {
				memStore, _ = memory.LoadAgent(filepath.Join(root, "agents", s.studioID))
			}
			unlock()
		}
	}
	// The account directory may have been replaced by a link since loading.
	memStore = s.heldStore(memStore)
	// The provider retains the configured roots, rather than a listing frozen
	// at Session construction. Notes and the owner's pause switch can change
	// while this Session remains live (memory_prompt.go).
	s.buildMemoryPrompt = func() string { return s.liveMemoryPrompt(ws.memory, studioBound) }
	reportPages := m.rolePage(s, assistantRole, owner, cwd)
	citationSection := m.citeSection()
	// Labeled as it is assembled, so the context meter can itemize the fixed
	// cost (agent.OverheadBreakdown). The joined parts are the prompt itself.
	s.buildSkillPrompt = func(view skillViews, runtimePrompt string) (string, []agent.PromptPart) {
		parts := agent.SystemPromptParts(cwd,
			agent.PromptPart{Key: agent.PromptPartUI, Text: view.uiSection},
			agent.PromptPart{Key: agent.PromptPartSkills, Text: view.section},
			agent.PromptPart{Key: agent.PromptPartMemory, Text: s.buildMemoryPrompt()},
			agent.PromptPart{Key: agent.PromptPartCitations, Text: citationSection})
		if studioBound {
			agentName := binding.Agent.Name
			if m.roomAgentLabel != nil && assistantRole != nil && owner != nil && owner.IsRoom() {
				if label := m.roomAgentLabel(id); label != "" {
					agentName = label
				}
			}
			text := "\n\n# Agent configuration\nYou are " + agentName + ".\n" + binding.Agent.Instructions
			if assistantRole != nil {
				text += assistantRolePrompt(assistantRole.Role) + superRolePromptFor(assistantRole.Role, owner, agentName)
			}
			if reportPages != nil {
				text += assistantReportDelivery
			}
			if owner != nil && owner.IsRoom() {
				text += roomPrompt
			}
			parts = append(parts, agent.PromptPart{Key: agent.PromptPartAgent, Text: text})
		}
		if runtimePrompt != "" {
			parts = append(parts, agent.PromptPart{Key: agent.PromptPartRuntime, Text: runtimePrompt})
		}
		return agent.JoinPromptParts(parts), parts
	}
	s.skillProtectionManifest = commandProtectionManifest
	systemPrompt, systemPromptParts := s.buildSkillPrompt(v, runtimeSkillPrompt)
	var gitBackend tools.ProjectGitBackend
	var dshSettings tools.Tool
	if m.dshSettingsTool != nil && interactive && held == "" && s.plugins != nil {
		dshSettings = m.dshSettingsTool(s)
		if dshSettings != nil {
			policy.MarkSelfConfirming(tools.DSHPluginsName)
		}
	}
	if m.projectGitTool != nil && interactive && held == "" && !assistantRouter && !binding.MCPExport {
		gitBackend = m.projectGitTool(s)
	}
	childOwnerKey := sessionResultOwnerKey(owner)
	childStore, childStoreErr := tools.NewSubagentStore(m.cfg.SessionDir, s.ID, childOwnerKey)
	s.retainedSubagents = childStore
	informationStore, informationErr := m.InformationStore(owner)
	informationTool := &tools.Information{Store: informationStore, Err: informationErr, Cwd: cwd}
	var shortcutBackend tools.ShortcutBackend
	var authorBackend tools.SkillAuthorBackend
	if studioBound {
		if backend := m.shortcutToolBackend(s); backend != nil {
			shortcutBackend = backend
		}
		if backend := m.skillAuthorBackend(s); backend != nil {
			authorBackend = backend
		}
	}
	var informationRoot, informationScope string
	if informationErr == nil && informationStore != nil {
		informationRoot, informationScope = informationStore.Root(), informationStore.ScopeID()
	}
	msgs := make([]llm.Message, 0, len(modelHistory))
	for _, t := range modelHistory {
		msgs = append(msgs, t.Message)
	}
	var legacyResultPaths []string
	if owner == nil {
		// Legacy shared spill files have no owner provenance. Preserve exact
		// historical paths only for the single-user host, never turn a supplied
		// transcript path into a cross-owner read capability.
		legacyResultPaths = tools.LegacyResultPaths(msgs)
	}
	meta := store.Meta()
	s.workspaceContext = s.newWorkspaceContext(meta != nil && meta.AgentWorkflow != nil, memStore.Roots())
	s.computerEligible = m.cfg.Computers != nil && interactive && studioBound && s.personalWebUnits && !m.cfg.Unattended && binding.Assistant == nil && binding.DelegatedBy == "" && !binding.ScheduleContinuation && !binding.MCPExport && (owner == nil || !owner.IsRoom())
	registry := tools.New(tools.Options{
		Computer:                  s.computerEligible,
		Cwd:                       cwd,
		FileAccess:                s.fileAccess(),
		Attachments:               s,
		UserInput:                 s.userInput,
		AsyncUserInput:            s.userInput,
		Plan:                      s.planBroker(),
		ShellJobs:                 s.shellJobs,
		CommandSlots:              &tools.CommandSlots{Scheduler: m.commandScheduler, Owner: sessionResultOwnerKey(owner), Session: s.ID},
		ResultScope:               sessionResultScope(s.ID, owner),
		LegacyResultPaths:         legacyResultPaths,
		Information:               informationTool,
		Shortcuts:                 shortcutBackend,
		SkillAuthor:               authorBackend,
		Watches:                   m.watchBackendForConversation(s),
		AgentWorkflows:            m.agentWorkflowToolBackend(s),
		WebServices:               assistantWebServices(assistantRouter, m.webServiceBackend(s)),
		WebSearch:                 m.cfg.WebSearch,
		WorkItems:                 m.roleWorkItems(s, assistantRole, owner),
		Recall:                    m.roleRecall(s, assistantRole, owner),
		Sessions:                  m.roleSessions(s, assistantRole, owner),
		Preferences:               m.rolePreferences(s, assistantRole, owner),
		MemoryNotes:               m.roleMemoryNotes(s, assistantRole, owner),
		MemorySearch:              s.memorySearchTool(memStore.Roots()),
		ActivityReport:            m.roleReport(s, assistantRole, owner),
		ReportPage:                reportPages,
		Room:                      m.roomToolFor(s, owner),
		ProjectGit:                gitBackend,
		DSHPlugins:                dshSettings,
		CommandProtectionManifest: commandProtectionManifest,
		// The per-session boundary: a room's, or on Linux an ordinary
		// conversation's (room_shell.go). Nil keeps the generic sandbox;
		// a conversation with no commands gets the scope that refuses
		// them all, so that what its skills declare is not registered.
		Scope: toolScope,
		// The pinned definition's native-tool selection; nil for legacy and
		// ordinary sessions, which keeps every built-in exactly as before.
		// The protected core survives any selection — see Options.Enabled.
		Enabled: toolSelection,
		// The browser pane is this session's other executor: the browser
		// tool's operations travel through the gate below to whatever pane
		// the UI has open. Whether an operation may run at all is the
		// gate's armed-task decision, not a registry one — see
		// BrowserGate.Arm.
		Browser:          s.browser,
		BrowserImageMode: browserModelImageMode(cfg),
		// The image bridge: analyze_image reaches the vision helper through
		// the manager, and resolves names against this session's
		// attachments. Nil-safe by construction — the tool is only
		// registered when a vision_model exists, so a deployment without
		// one spends no schema tokens on a tool that cannot answer.
		Images: m.imageTool(s),
		// Skill bundles for the prompt-rewrite protection described on
		// Options.ReadRoots, plus the deployment's extra readable roots, one
		// union computed in NewManager.
		ReadRoots: v.readRoots,
		// A browser session is always top level, so it always gets memory, for the
		// same reason it always gets the task list. Children are separate processes
		// and decide in toolOptions, where the depth is known. The roots are the
		// Agent's own directory, or the account/host store for an unbound
		// conversation. The write grant follows the memory listing.
		WriteRoots: memStore.Roots(),
		// A browser session is always top level, so it always gets the task list.
		// Children are spawned as separate processes and decide for themselves in
		// toolOptions, where the depth is known.
		Todo: true,
		// Declared tools, after the built-ins and before the coordination
		// tools — see tools.Options.Synth.
		Synth: sessionTools,
		// The read tool's skill-load attribution, from the same snapshot —
		// see tools.Options.SkillReads.
		SkillReads: skillReadTargets(v.snapshot),
		// The external MCP servers' tools, after the declared ones — see
		// tools.Options.MCP. Later runs replace just this part of the set.
		MCP: mcpTools,
		// The journal is workspace-wide; ForSession stamps who touched first.
		Journal: ws.journal.ForSession(s.ID),
		Subagent: assistantSubagent(assistantRouter, m.subagentForAgentWorkflow(s, &tools.Subagent{
			Enabled:                   childTools,
			InformationRoot:           informationRoot,
			InformationScope:          informationScope,
			CommandProtectionManifest: commandProtectionManifest,
			Store:                     childStore, StoreError: childStoreErr,
			// MaxTurns is deliberately not inherited: see Subagent.MaxTurns. This
			// session's turn limit bounds this session's run.
			Cwd: cwd, Model: cfg.Model,
			// Both were validated when the server started — NewManager refuses a
			// bad value — so these cannot fail in a way a session could report.
			Concurrency: m.subagentConcurrency,
			// An explore child may be configured onto a different model than this
			// session's. Resolved from cfg rather than the manager's default, so
			// that switching models mid-session moves the subagent with it.
			ExploreModel: config.SubagentModel(cfg.Model),
			ExplorePool:  explorePool(),
			// The session's skills travel to every child; the read-only
			// declared tools are named for its explore note. See the fields.
			SkillPaths:     v.pathFlags,
			ExplicitSkills: studioBound && binding.Agent.Skills != nil,
			SkillReadRoots: append([]string(nil), v.readRoots...),
			// The child's commands run inside this conversation's boundary,
			// or, like the conversation's, not at all.
			CommandScope:       toolScope,
			ReadOnlySkillTools: tools.ReadOnlySynthNames(v.synthTools),
			// The child's calls come back through the same gate the user is
			// already watching, marked with the subagent they came from. Passing
			// the gate rather than a copy of the policy is what makes "a
			// subagent never exceeds its parent" structural.
			Review: subagentReview(s.gate, s.hub, commandProtectionManifest),
			// The same arrangement for the pane: a foreground child drives this
			// session's browser over a pipe instead of having one of its own. It
			// is the same gate object behind the subPane loan, so the armed-task
			// check applies to children transitively — a child spawned outside
			// a browser task gets the same refusal its parent would, and only
			// the main conversation can raise the arm card. A definition that
			// withheld the browser tool loans nothing: the child's registry
			// follows the parent's.
			Browser: subPaneIf(browserTool, s.browser),
			// The browser is where a run can end while delegated work continues,
			// which is exactly what the background runner is for. The terminal
			// gets none: a one-shot process has no "later" to deliver a result
			// in, so its calls stay synchronous.
			Bg: s.bg,
		})),
	})
	s.initialWorkspaceTools = strings.Join(tools.WorkspaceToolNames(registry.Get), ", ")
	s.agent = agent.New(agent.Config{
		MemoryRoots:   memStore.Roots(),
		Client:        s.client(cfg),
		RuntimePrompt: m.roleRuntimePrompt(s, assistantRole, owner),
		// The subagent tool is registered here too, not only in the terminal: the
		// browser is where an approval gate exists, so it is the mode where
		// delegating work is most useful and most in need of supervision.
		Registry:          registry,
		SystemPrompt:      systemPrompt,
		SystemPromptParts: systemPromptParts,
		// Sent only while this conversation declares the tool.
		ToolPrompts: append([]agent.ToolPrompt{{Tool: tools.WebServiceName,
			Part: agent.PromptPart{Key: agent.PromptPartWebService, Text: m.webServicePrompt(s)}}}, m.citeToolPrompts()...),
		MaxTurns: m.effectiveMaxTurns(),
		// One output-limit continuation stays inside this run's existing
		// allowance. It never increases the operator's model output cap.
		Continuation:     agent.ContinuationConfig{MaxAttempts: 1},
		ToolOutputBudget: agent.ToolOutputBudgetConfig{ContextWindow: cfg.ContextWindow, MaxOutputTokens: cfg.MaxTokens},
		// Images resolve per model call, so a mid-session switch between a
		// text-only and a vision model changes what the same history sends —
		// pixels to one, description text to the other — without a rewrite.
		ImageResolver: s.imageResolver,
		Gate:          s.gate,
		// One batch may wait this long for approvals before the rest of it is
		// refused unreviewed. Without a cap, a batch of unanswered calls at
		// GateTimeout apiece outlasts RunTimeout and the run's ceiling kills the
		// whole turn; see reviewBudget for the number. A conversation a person is
		// in has no budget: its cards wait for the person (WebGate.Attend).
		ReviewBudget: s.reviewBudget(),
		// Identical rounds in a row: a notice first, the end at twice as many
		// (agent/stagnation.go). It was pinned off here while it had one stage and
		// ended a run on the third repeat. VerifyFinish is the completion audit
		// at the finish (agent/verifyfinish.go).
		StagnationThreshold: m.cfg.StagnationThreshold,
		VerifyFinish:        m.cfg.VerifyFinish || (studioBound && binding.Agent.VerifyFinish),
		InputWaiting:        s.inputWaitingBehindRun,
		FinishReview:        m.finishReviewer(s, studioBound && binding.Agent.Review, cwd, agent.ToolOutputBudgetConfig{ContextWindow: cfg.ContextWindow, MaxOutputTokens: cfg.MaxTokens}),
		FinishChecks:        sessionFinishChecks(),
		ToolsStarting:       s.toolsStarting,
		TokenBudget:         0,
		CostBudget:          0,
		TimeBudget:          0,
		// Narrower than the identical-rounds check above: it counts one tool
		// failing call after call, whatever its arguments and whatever the error
		// says, and it too tells the model to stop before it ends anything.
		// Without it a run that kept retrying a broken tool went on until
		// RunTimeout with no reply (toolfailure.go).
		ToolFailureLimit: m.cfg.ToolFailureLimit,
		// The CLI's checkpoint interval (agent.DefaultSoftTurns) is a flag
		// default, not a Config one: pinned to 0 here like the budgets.
		SoftTurns: 0,
		// Resolved per session against this session's model, because "auto" is half
		// that model's window. A bad spec was already rejected at startup, so an error
		// here can only mean the catalogue lost the model; clearing off is the safe
		// reading of that, and it is what ParseContextEdit returns anyway.
		ContextEdit: editCfg,
		// Same resolution, same fallback: an unknown window means compaction
		// stays on the /compact button.
		Compact:     compactCfg,
		Experiments: m.cfg.Experiments,
		// Citations and Cwd: the stamp registry is per session, and the session's
		// directory is what shortens source paths to relative ones.
		Citations: m.cfg.Citations,
		Cwd:       cwd,
	})
	m.applyMaxTurns(s.agent)
	s.agent.SetMessages(msgs)
	s.agent.SetUsage(usage, delegated)
	hub.SetOverhead(s.agent.OverheadBreakdown())
	// An incoming write that replaces a file shows as the change to it: the
	// file is read through this conversation's own write tool, whatever it is
	// when the write comes (its selection can change), so the preview reads no
	// file the write itself could not replace.
	sessionAgent := s.agent
	hub.SetPreimage(func(path string) (string, bool) {
		tool, ok := sessionAgent.Tool("write")
		if !ok {
			return "", false
		}
		reader, ok := tool.(tools.Preimager)
		if !ok {
			return "", false
		}
		return reader.Preimage(path, maxIncomingStatsBytes)
	})
	legacyCompaction := false
	if len(msgs) > 0 {
		_, legacyCompaction = agent.CompactionContinuationSummary(msgs[0])
	}
	if len(store.Compactions("")) > 0 || legacyCompaction {
		hub.EstimateContext(newContextPrompt(msgs, s.agent.OverheadTokens()))
	}
	hub.SetClearTrigger(s.agent.ContextEditTrigger())
	if err := s.loadInboxLocked(); err != nil {
		hub.Publish(Event{Type: EvError, Error: "无法读取待处理消息：" + err.Error()})
	}
	if owner != nil && owner.IsRoom() {
		if err := s.openRoomLog(history); err != nil {
			hub.Publish(Event{Type: EvError, Error: "无法读取群消息：" + err.Error()})
		}
	}
	if s.userInput != nil {
		go s.userInput.recoverAnswers()
	}
	return s
}

// explorePool adapts the configured subagent pool into the tool's plain shape;
// package tools stays ignorant of the catalogue.
func explorePool() []tools.ExploreTarget {
	pool := config.SubagentPool()
	out := make([]tools.ExploreTarget, 0, len(pool))
	for _, m := range pool {
		out = append(out, tools.ExploreTarget{Provider: m.Provider, Model: m.ID})
	}
	return out
}

// client builds an LLM client whose retry notices reach the browser. A
// rate-limited turn should look like waiting, not like a hang.
func (s *Session) client(cfg config.Resolved) llm.Client {
	return s.mgr.metered(s.rawClient(cfg), cfg, func(context.Context) usageWho { return s.usageWho() })
}

// rawClient is client without the usage ledger's meter.
func (s *Session) rawClient(cfg config.Resolved) llm.Client {
	return s.newClient(cfg, func(r llm.RetryInfo) { s.hub.Publish(retryEvent(r)) }, s.hub.alive)
}

// newClient is client with its two hooks left to the caller: a run's client
// tells the stream about its retries and the run watchdog that bytes are
// arriving; a call beside a run does neither (aside.go).
func (s *Session) newClient(cfg config.Resolved, onRetry func(llm.RetryInfo), onAlive func()) llm.Client {
	if s.mgr.cfg.NewClient != nil {
		return s.mgr.cfg.NewClient(cfg, onRetry)
	}
	return llm.New(llm.Options{
		BaseURL:       cfg.BaseURL,
		APIKey:        cfg.APIKey,
		Model:         cfg.Model,
		MaxTokens:     cfg.MaxTokens,
		Timeout:       cfg.Timeout,
		Headers:       cfg.Headers,
		ExtraBody:     cfg.ExtraBody,
		Optional:      cfg.OptionalBody,
		Compatibility: cfg.Compatibility,
		MaxRetries:    s.mgr.cfg.Retries,
		OnRetry:       onRetry,
		// Bytes arriving from the provider are a sign of life for the run
		// watchdog even when they carry nothing to show (run_watch.go).
		OnAlive: onAlive,

		StreamIdleTimeout:     cfg.StreamIdleTimeout,
		ResponseHeaderTimeout: cfg.ResponseHeaderTimeout,
	})
}

// retryEvent is the one translation of a retry notice into a frame, shared by
// the two places a retry is decided: the model client, for a request that had
// shown nothing yet, and the loop, for a reply it discarded after a cut-off.
func retryEvent(r llm.RetryInfo) Event {
	return Event{
		Type: EvRetry, Attempt: r.Attempt, Max: r.Max,
		DelayMS: r.Delay.Milliseconds(), Reason: r.Reason,
		RetryKind: string(r.Kind), HTTPStatus: r.Status, ServerDelay: r.ServerDelay,
		SkippedBy: r.SkippedBy,
	}
}

// reap evicts idle sessions and gives up on runs that will never finish.
func (m *Manager) reap() {
	defer m.wg.Done()
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-m.stop:
			return
		case <-t.C:
			m.evictIdle(m.cfg.IdleTimeout)
		}
	}
}

// evictAll drops every idle session from memory. It is the eviction path with
// the clock taken out, which is what makes the reload-from-disk behaviour
// testable without waiting out a timeout.
func (m *Manager) evictAll() { m.evictIdle(0) }

func (m *Manager) evictIdle(maxIdle time.Duration) {
	// Reserve one generation at a time. Office, session locks, disk writes and
	// Close may all wait; only a Get/Delete of this same generation must wait
	// with them. A failed eligibility or persistence check keeps it usable.
	m.mu.Lock()
	sessions := maps.Clone(m.sessions)
	m.mu.Unlock()
	for id, s := range sessions {
		m.mu.Lock()
		if m.closed || m.sessions[id] != s || m.deleting[id] || m.sessionLoads[id] != nil ||
			s.busyForList.Load() || time.Since(s.idleSince()) < maxIdle {
			m.mu.Unlock()
			continue
		}
		if m.sessionLoads == nil {
			m.sessionLoads = make(map[string]*sessionLoad)
		}
		load := &sessionLoad{done: make(chan struct{}), retiring: true}
		m.sessionLoads[id] = load
		m.mu.Unlock()

		if (m.officeSessionActive == nil || !m.officeSessionActive(id)) && s.retireIfIdle(maxIdle) {
			m.mu.Lock()
			delete(m.sessions, id)
			m.mu.Unlock()
			s.Close()
		}
		m.mu.Lock()
		delete(m.sessionLoads, id)
		close(load.done)
		m.mu.Unlock()
	}
}

func (s *Session) retireIfIdle(maxIdle time.Duration) bool {
	if maxIdle == 0 {
		// A forced sweep drains idle sessions even during brief maintenance.
		s.mu.Lock()
	} else if !s.mu.TryLock() {
		return false
	}
	defer s.mu.Unlock()
	if s.closing || s.busyLocked() || time.Since(s.idleSince()) < maxIdle ||
		s.hub.Subscribers() > 0 || s.BgActive() {
		return false
	}
	if err := s.persistMessagesLocked(s.agent.Messages()); err != nil {
		return false
	}
	if err := s.recordCostLocked(s.agent.Messages()); err != nil {
		return false
	}
	s.closing = true
	return true
}

var idPattern = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

// validID keeps a session id from becoming a path. It is joined with the session
// directory, so anything that could escape it has to be rejected here.
func validID(id string) bool {
	return id != "" && len(id) <= 128 && idPattern.MatchString(id) &&
		!strings.Contains(id, "..") && !strings.ContainsAny(id, `/\`)
}

func randomID(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b)
}
