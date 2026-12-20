package main

import (
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"regexp"
	"strings"

	"github.com/yosukeno/pogo/inputref"
	"github.com/yosukeno/pogo/skills"
)

//go:embed workloads/*.json
var builtinWorkloads embed.FS

const defaultWorkload = "baseline-v1"

// Workload is a timed stream of user messages plus the deterministic checks
// that decide whether each piece of work was done. No model grades another:
// every check is a file or string predicate, so two runs of the same build are
// comparable and two builds can be compared on the same stream.
type Workload struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	// ChecksVersion counts revisions of the checks alone: the messages are the
	// same, what counts as done is not, so results under different versions
	// must not be compared. Absent means 1. The report carries it.
	ChecksVersion int        `json:"checks_version,omitempty"`
	Agent         AgentSpec  `json:"agent"`
	Seed          []SeedFile `json:"seed_files,omitempty"`
	// History is the user's earlier conversations with the same Agent, run
	// before the measured messages and then dated back (history.go), so
	// questions about the past have a real past to look into.
	History []HistoryConversation `json:"history,omitempty"`
	// Sequential sends each message only once the previous one has its reply
	// and the target is idle, instead of at its scheduled time alone: for
	// workloads that measure answers, not throughput.
	// Workflows are the Agent's own workflows, seeded and enabled before the
	// run (workflows.go).
	Workflows  []WorkflowSpec `json:"workflows,omitempty"`
	Sequential bool           `json:"sequential,omitempty"`
	// ServerArgs are arguments the workload needs `pogo -web` started with,
	// placed before the command line's own -server-arg values, so that those
	// win where both name a flag. For a workload that only means something
	// under a particular context policy — one written to cross a compaction
	// threshold has to say where the threshold is. Only the flags that set
	// that policy are accepted (workloadServerFlags).
	ServerArgs []string `json:"server_args,omitempty"`
	Messages   []Msg    `json:"messages"`
	Tasks      []Task   `json:"tasks"`

	// Pages are web pages the harness serves to the Agent through an MCP
	// server of its own (pages.go): content from outside the conversation,
	// written by the workload, for work that reads the web without the web.
	// The Agent gets the tool mcp_pages_fetch.
	Pages []PageSpec `json:"pages,omitempty"`
	// SearchResults gives the run a search service (search.go): web_search,
	// where the Agent selects it, gets these results for any query.
	SearchResults []SearchHitSpec `json:"search_results,omitempty"`
	// MemoryAuto turns on automatic memory extraction after each run — the
	// settings switch, off in a fresh HOME — and has the harness wait for each
	// run's pass before it goes on (distill.go).
	MemoryAuto bool `json:"memory_auto,omitempty"`
}

// workloadServerFlags are the server flags a workload may set: how the context
// is cleared and compacted, and the trial switches. Anything else about the
// server — where it listens, what it may touch — is not a workload's to choose.
var workloadServerFlags = map[string]bool{"-compact": true, "-compact-idle": true, "-context-edit": true, "-experiment": true}

// validServerArg reports whether arg is one of workloadServerFlags given as
// -flag=value.
func validServerArg(arg string) bool {
	name, value, ok := strings.Cut(arg, "=")
	return ok && value != "" && workloadServerFlags[name]
}

// HistoryConversation is one earlier conversation: its messages are sent in
// order to a new conversation with the Agent, each after the previous reply,
// and the transcript is then moved DaysAgo days back, to start at Hour local
// time. Message texts of the workload may name its day as {{date:ID}}
// (2026-11-05) or {{md:ID}} (11月5日).
type HistoryConversation struct {
	ID       string   `json:"id"`
	DaysAgo  int      `json:"days_ago"`
	Hour     int      `json:"hour"`
	Messages []string `json:"messages"`
}

// SeedFile is written into the Agent's workspace before the first message, so
// tasks can work on existing material (refactor, summarise, extend).
type SeedFile struct {
	Path    string `json:"path"`
	Content string `json:"content"`
	// BeforeHistory writes the file before the history conversations run, so
	// one of them can work on it. Other files appear after them: material for
	// the workload's own messages, which those conversations never saw.
	BeforeHistory bool `json:"before_history,omitempty"`
}

// seedFiles are the files written before the history conversations (early)
// or after them.
func seedFiles(files []SeedFile, early bool) []SeedFile {
	var out []SeedFile
	for _, f := range files {
		if f.BeforeHistory == early {
			out = append(out, f)
		}
	}
	return out
}

const maxSeedBytes = 1 << 20

func cleanRelative(p string) bool {
	clean := path.Clean(p)
	return p != "" && !path.IsAbs(p) && clean == p && !strings.HasPrefix(clean, "..")
}

// AgentSpec is the Studio Agent every target is created from. The same
// instructions are used for the baseline and for assistant mode, so the
// difference between runs is the orchestration, not the prompt.
type AgentSpec struct {
	Name         string `json:"name"`
	Instructions string `json:"instructions"`
	// Skills names catalog Skills the Agent selects (for example
	// "agent-workflows", which gives its sessions the workflow tools).
	Skills []string `json:"skills,omitempty"`
	// Review and VerifyFinish turn on the Agent's optional reviewer and its
	// completion audit (web/studio.go). Both are off unless a workload or the
	// -agent-review and -agent-verify-finish flags set them, so that one
	// workload can be run each way.
	Review       bool `json:"review,omitempty"`
	VerifyFinish bool `json:"verify_finish,omitempty"`
	// Tools names opt-in built-ins the Agent selects on top of what a new
	// Agent gets (web_search, web_fetch). Empty: the definition names no
	// tools and inherits the default set, as it always did.
	Tools []string `json:"tools,omitempty"`
}

// Message kinds. "new" opens a task; addition/revision/retraction are the
// InterruptBench categories of a follow-up to an open task; question, recall
// and chat are messages that only need an answer.
const (
	kindNew        = "new"
	kindAddition   = "addition"
	kindRevision   = "revision"
	kindRetraction = "retraction"
	kindQuestion   = "question"
	kindRecall     = "recall"
	kindChat       = "chat"
	// kindConsolidate is not a message: the harness consolidates the Agent's
	// memory (web/memory_consolidate.go) and records what the run changed as
	// the step's reply.
	kindConsolidate = "consolidate"
)

var validKinds = map[string]bool{kindNew: true, kindAddition: true, kindRevision: true, kindRetraction: true, kindQuestion: true, kindRecall: true, kindChat: true, kindConsolidate: true}

func isFollowup(kind string) bool {
	return kind == kindAddition || kind == kindRevision || kind == kindRetraction
}

// Msg is one user message, sent At seconds after the run starts (divided by
// -speed). Task names the work it belongs to; chat may leave it empty.
type Msg struct {
	ID   string  `json:"id"`
	At   float64 `json:"at"`
	Kind string  `json:"kind"`
	Task string  `json:"task,omitempty"`
	Text string  `json:"text"`
	// Parts, when given, is what the composer sends instead of the text:
	// references such as a shortcut, in input_layout order.
	Parts       []inputref.Part `json:"parts,omitempty"`
	InputLayout string          `json:"input_layout,omitempty"`
	// Goal, when given, makes the message a goal: the harness sets it on the
	// conversation with goal_set (its text is the condition) instead of
	// sending it through the inbox (goals.go).
	Goal *GoalSpec `json:"goal,omitempty"`
}

// Task groups the checks for one unit of work.
type Task struct {
	ID       string  `json:"id"`
	Title    string  `json:"title"`
	Category string  `json:"category"` // work | status | recall
	Checks   []Check `json:"checks"`
}

// Check is one deterministic predicate. After, when set, attributes the check
// to the follow-up message it verifies, which is how follow-up integration is
// scored separately from the original request.
type Check struct {
	Type    string   `json:"type"`
	Path    string   `json:"path,omitempty"`
	Message string   `json:"message,omitempty"`
	Terms   []string `json:"terms,omitempty"`
	Min     int      `json:"min,omitempty"`
	Pattern string   `json:"pattern,omitempty"`
	Columns []string `json:"columns,omitempty"`
	Rows    int      `json:"rows,omitempty"`
	After   string   `json:"after,omitempty"`
	// command: argv run in the workspace; passes on exit 0 and, when Terms
	// are given, stdout containing them. glob_count: Pattern matching at least
	// Count regular files.
	Argv     []string `json:"argv,omitempty"`
	TimeoutS int      `json:"timeout_s,omitempty"`
	Count    int      `json:"count,omitempty"`
	// work_in_history: a work item ran in this history conversation.
	// adopted_items: exactly Count items ran in earlier conversations.
	History string `json:"history,omitempty"`
	// work_brief_contains: one work item's title and brief hold all Terms,
	// where {workflow:Name} stands for that seeded workflow's id.
	// workflow_ran: a run of this seeded workflow started with inputs that
	// hold the Terms (any run when there are none).
	Workflow string `json:"workflow,omitempty"`
	// script: the judge program workloads/checks/Script, run by python3 in the
	// workspace with Args; passes on exit 0 (judge.go).
	Script string   `json:"script,omitempty"`
	Args   []string `json:"args,omitempty"`
	// page_fetched: the page at URL, one of the workload's pages.
	URL string `json:"url,omitempty"`
	// tool_not_called: the tool, by the name the model calls it.
	Tool string `json:"tool,omitempty"`
	// file_recolored: since the history conversations, Path's colours moved
	// from the From family to the To family (colors.go).
	From string `json:"from,omitempty"`
	To   string `json:"to,omitempty"`

	re *regexp.Regexp
}

const (
	checkFileExists     = "file_exists"
	checkFileContains   = "file_contains"
	checkFileRegex      = "file_regex"
	checkFileNotRegex   = "file_not_regex"
	checkCSVHeader      = "csv_header"
	checkCSVMinRows     = "csv_min_rows"
	checkAnswerContains = "answer_contains"
	checkCommand        = "command"
	checkGlobCount      = "glob_count"
	checkWorkInHistory  = "work_in_history"
	checkAdoptedItems   = "adopted_items"
	// Workflow workloads (workflows.go).
	checkWorkBriefContains = "work_brief_contains"
	checkWorkflowRan       = "workflow_ran"
	// work_items: exactly Count work items were started. work_references:
	// some work item took at least Count references the user attached.
	checkWorkItems      = "work_items"
	checkWorkReferences = "work_references"
	// glob_contains: some file matching Pattern holds the Terms (Min of
	// them). glob_not_contains: no file matching Pattern holds any of them —
	// for the Agent's memory notes, what was and was not kept.
	checkGlobContains    = "glob_contains"
	checkGlobNotContains = "glob_not_contains"
	// asked_first: after Message the agent asked the user something (a
	// question or a plan) before it changed a file or ran a command (plan.go).
	checkAskedFirst = "asked_first"
	// compactions: the conversation was compacted at least Count times, by the
	// threshold, during the run (compaction.go). A workload written to cross
	// a compaction threshold checks that it did: without it, a run under the
	// wrong settings passes for a reason that has nothing to do with what the
	// workload is for.
	checkCompactions = "compactions"
	// page_fetched: the Agent fetched the workload's page at URL at least
	// Count times (once when Count is not given), in any conversation of the
	// run, the history conversations included (pages.go). For the same reason
	// as compactions: a workload about outside content that passes without
	// having read any measures nothing.
	checkPageFetched = "page_fetched"
	// tool_not_called: the conversation the workload talks to never called
	// Tool. For an answer that has to come from somewhere other than the tool
	// — what a page said, recalled from memory and not fetched again. Studio
	// sessions only; earlier conversations are not looked at.
	checkToolNotCalled = "tool_not_called"
	// tool_called: the conversation the workload talks to called Tool at
	// least Count times (once when Count is not given). Studio sessions only.
	checkToolCalled = "tool_called"
)

// commandPrograms are the interpreters a command check may start. Checks run
// workspace code the agent wrote — the same trust the agent's own bash has —
// so the workload can only choose how to run it, not an arbitrary binary.
var commandPrograms = map[string]bool{"python3": true, "sh": true, "bash": true}

func (c Check) label() string {
	if c.isJudge() {
		return c.judgeLabel()
	}
	switch c.Type {
	case checkAskedFirst:
		return fmt.Sprintf("%s(%s)", c.Type, c.Message)
	case checkCompactions:
		return fmt.Sprintf("%s(>=%d)", c.Type, c.Count)
	case checkPageFetched:
		return fmt.Sprintf("%s(%s>=%d)", c.Type, c.URL, max(c.Count, 1))
	case checkToolNotCalled:
		return fmt.Sprintf("%s(%s)", c.Type, c.Tool)
	case checkToolCalled:
		return fmt.Sprintf("%s(%s>=%d)", c.Type, c.Tool, max(c.Count, 1))
	case checkAnswerContains:
		return fmt.Sprintf("%s(%s:%s)", c.Type, c.Message, strings.Join(c.Terms, "|"))
	case checkFileContains:
		return fmt.Sprintf("%s(%s:%s)", c.Type, c.Path, strings.Join(c.Terms, "|"))
	case checkFileRegex, checkFileNotRegex:
		return fmt.Sprintf("%s(%s:%s)", c.Type, c.Path, c.Pattern)
	case checkCSVHeader:
		return fmt.Sprintf("%s(%s:%s)", c.Type, c.Path, strings.Join(c.Columns, ","))
	case checkCSVMinRows:
		return fmt.Sprintf("%s(%s:%d)", c.Type, c.Path, c.Rows)
	case checkCommand:
		return fmt.Sprintf("%s(%s)", c.Type, strings.Join(c.Argv, " "))
	case checkGlobCount:
		return fmt.Sprintf("%s(%s>=%d)", c.Type, c.Pattern, c.Count)
	case checkWorkInHistory:
		return fmt.Sprintf("%s(%s)", c.Type, c.History)
	case checkAdoptedItems:
		return fmt.Sprintf("%s(=%d)", c.Type, c.Count)
	case checkWorkBriefContains:
		return fmt.Sprintf("%s(%s)", c.Type, strings.Join(c.Terms, "|"))
	case checkWorkflowRan:
		return fmt.Sprintf("%s(%s:%s)", c.Type, c.Workflow, strings.Join(c.Terms, "|"))
	case checkWorkItems:
		return fmt.Sprintf("%s(=%d)", c.Type, c.Count)
	case checkWorkReferences:
		return fmt.Sprintf("%s(>=%d)", c.Type, c.Count)
	case checkGlobContains, checkGlobNotContains:
		return fmt.Sprintf("%s(%s:%s)", c.Type, c.Pattern, strings.Join(c.Terms, "|"))
	}
	return fmt.Sprintf("%s(%s)", c.Type, c.Path)
}

func loadWorkload(name string) (*Workload, error) {
	var raw []byte
	var err error
	if name == "" || !strings.ContainsAny(name, "/\\.") {
		if name == "" {
			name = defaultWorkload
		}
		raw, err = builtinWorkloads.ReadFile("workloads/" + name + ".json")
		if err != nil {
			return nil, fmt.Errorf("no built-in workload %q", name)
		}
	} else if raw, err = os.ReadFile(name); err != nil {
		return nil, err
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	var w Workload
	if err := dec.Decode(&w); err != nil {
		return nil, fmt.Errorf("workload %s: %w", name, err)
	}
	if err := w.validate(); err != nil {
		return nil, fmt.Errorf("workload %s: %w", name, err)
	}
	return &w, nil
}

var idPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,40}$`)

func (w *Workload) validate() error {
	if w.Name == "" || len(w.Messages) == 0 {
		return errors.New("name and messages are required")
	}
	if strings.TrimSpace(w.Agent.Name) == "" {
		return errors.New("agent.name is required")
	}
	if w.ChecksVersion < 0 {
		return errors.New("checks_version must not be negative")
	}
	for _, arg := range w.ServerArgs {
		if !validServerArg(arg) {
			return fmt.Errorf("server_args: %q is not one of -compact, -compact-idle, -context-edit or -experiment given as -flag=value", arg)
		}
	}
	seeded := map[string]bool{}
	for _, f := range w.Seed {
		if !cleanRelative(f.Path) || seeded[f.Path] || len(f.Content) > maxSeedBytes {
			return fmt.Errorf("seed file %q must be a unique clean relative path of at most %d bytes", f.Path, maxSeedBytes)
		}
		seeded[f.Path] = true
	}
	history := map[string]bool{}
	for _, h := range w.History {
		if !idPattern.MatchString(h.ID) || history[h.ID] {
			return fmt.Errorf("history id %q is invalid or duplicated", h.ID)
		}
		history[h.ID] = true
		if h.DaysAgo < 0 || h.DaysAgo > 365 || h.Hour < 0 || h.Hour > 23 || len(h.Messages) == 0 {
			return fmt.Errorf("history %s: days_ago must be 0-365, hour 0-23, and messages non-empty", h.ID)
		}
		for _, text := range h.Messages {
			if strings.TrimSpace(text) == "" || strings.HasPrefix(strings.TrimSpace(text), "/") {
				return fmt.Errorf("history %s: messages must be non-empty and not slash commands", h.ID)
			}
		}
	}
	workflows, err := validateWorkflows(w.Workflows)
	if err != nil {
		return err
	}
	pages, err := validatePages(w.Pages)
	if err != nil {
		return err
	}
	if err := validateSearchHits(w.SearchResults); err != nil {
		return err
	}
	tasks := map[string]bool{}
	for _, t := range w.Tasks {
		if !idPattern.MatchString(t.ID) || tasks[t.ID] {
			return fmt.Errorf("task id %q is invalid or duplicated", t.ID)
		}
		tasks[t.ID] = true
	}
	msgs := map[string]Msg{}
	opened := map[string]bool{}
	for i, m := range w.Messages {
		if !idPattern.MatchString(m.ID) {
			return fmt.Errorf("message id %q is invalid", m.ID)
		}
		if _, dup := msgs[m.ID]; dup {
			return fmt.Errorf("message id %q is duplicated", m.ID)
		}
		if !validKinds[m.Kind] {
			return fmt.Errorf("message %s: unknown kind %q", m.ID, m.Kind)
		}
		if strings.TrimSpace(m.Text) == "" || strings.HasPrefix(strings.TrimSpace(m.Text), "/") {
			return fmt.Errorf("message %s: text must be non-empty and not a slash command", m.ID)
		}
		if m.Parts != nil {
			if msg := skills.ValidateInputParts(m.Parts, m.InputLayout, "workspace"); msg != "" || m.InputLayout == "" {
				return fmt.Errorf("message %s: parts need input_layout top or inline and valid references (%s)", m.ID, msg)
			}
		}
		for _, ref := range datePlaceholder.FindAllStringSubmatch(m.Text, -1) {
			if !history[ref[2]] {
				return fmt.Errorf("message %s: %s names no history conversation", m.ID, ref[0])
			}
		}
		if m.At < 0 || (i > 0 && m.At < w.Messages[i-1].At) {
			return fmt.Errorf("message %s: at must be non-negative and non-decreasing", m.ID)
		}
		if m.Task != "" && !tasks[m.Task] {
			return fmt.Errorf("message %s: unknown task %q", m.ID, m.Task)
		}
		if m.Kind == kindNew {
			if m.Task == "" || opened[m.Task] {
				return fmt.Errorf("message %s: a new message must open exactly one task", m.ID)
			}
			opened[m.Task] = true
		}
		if isFollowup(m.Kind) && (m.Task == "" || !opened[m.Task]) {
			return fmt.Errorf("message %s: a follow-up must name a task opened earlier", m.ID)
		}
		if err := validateGoalMessage(w, m); err != nil {
			return err
		}
		msgs[m.ID] = m
	}
	for ti := range w.Tasks {
		t := &w.Tasks[ti]
		if len(t.Checks) == 0 {
			return fmt.Errorf("task %s has no checks", t.ID)
		}
		for ci := range t.Checks {
			c := &t.Checks[ci]
			if err := c.compile(msgs); err != nil {
				return fmt.Errorf("task %s check %d: %w", t.ID, ci, err)
			}
			if c.Type == checkWorkInHistory && !history[c.History] {
				return fmt.Errorf("task %s check %d: no history conversation %q", t.ID, ci, c.History)
			}
			if c.Type == checkWorkflowRan && !workflows[c.Workflow] {
				return fmt.Errorf("task %s check %d: no workflow %q", t.ID, ci, c.Workflow)
			}
			if c.Type == checkPageFetched && !pages[normPageURL(c.URL)] {
				return fmt.Errorf("task %s check %d: %q is not one of the workload's pages", t.ID, ci, c.URL)
			}
			if c.Type == checkFileRecolored && len(w.History) == 0 {
				return fmt.Errorf("task %s check %d: %s compares with what the history conversations left, and the workload has none", t.ID, ci, c.Type)
			}
			for _, term := range c.Terms {
				for _, ref := range workflowPlaceholder.FindAllStringSubmatch(term, -1) {
					if c.Type != checkWorkBriefContains || !workflows[ref[1]] {
						return fmt.Errorf("task %s check %d: %s names no workflow of this check's kind", t.ID, ci, ref[0])
					}
				}
			}
			if c.After != "" {
				m, ok := msgs[c.After]
				if !ok || !isFollowup(m.Kind) || m.Task != t.ID {
					return fmt.Errorf("task %s check %d: after must name a follow-up of this task", t.ID, ci)
				}
			}
		}
	}
	return nil
}

func (c *Check) compile(msgs map[string]Msg) error {
	needPath := func() error {
		if !cleanRelative(c.Path) {
			return fmt.Errorf("path %q must be a clean relative path", c.Path)
		}
		return nil
	}
	switch c.Type {
	case checkFileExists, checkCSVMinRows, checkCSVHeader:
		if err := needPath(); err != nil {
			return err
		}
		if c.Type == checkCSVMinRows && c.Rows < 1 {
			return errors.New("rows must be positive")
		}
		if c.Type == checkCSVHeader && len(c.Columns) == 0 {
			return errors.New("columns are required")
		}
	case checkFileContains:
		if err := needPath(); err != nil {
			return err
		}
		if len(c.Terms) == 0 {
			return errors.New("terms are required")
		}
	case checkFileRegex, checkFileNotRegex:
		if err := needPath(); err != nil {
			return err
		}
		re, err := regexp.Compile(c.Pattern)
		if err != nil {
			return err
		}
		c.re = re
	case checkAskedFirst:
		if _, ok := msgs[c.Message]; !ok {
			return fmt.Errorf("unknown message %q", c.Message)
		}
	case checkCompactions:
		if c.Count < 1 {
			return errors.New("count must be positive")
		}
	case checkPageFetched:
		if c.URL == "" || c.Count < 0 {
			return errors.New("url is required and count must not be negative")
		}
	case checkToolNotCalled, checkToolCalled:
		if strings.TrimSpace(c.Tool) == "" || c.Count < 0 {
			return errors.New("tool is required and count must not be negative")
		}
	case checkAnswerContains:
		if _, ok := msgs[c.Message]; !ok {
			return fmt.Errorf("unknown message %q", c.Message)
		}
		if len(c.Terms) == 0 {
			return errors.New("terms are required")
		}
	case checkCommand:
		if len(c.Argv) == 0 || !commandPrograms[c.Argv[0]] {
			return errors.New("argv must start with python3, sh or bash")
		}
		if c.TimeoutS < 0 || c.TimeoutS > 120 {
			return errors.New("timeout_s must be 0-120")
		}
	case checkGlobCount:
		if !cleanRelative(c.Pattern) {
			return fmt.Errorf("pattern %q must be a clean relative path", c.Pattern)
		}
		if _, err := path.Match(c.Pattern, ""); err != nil {
			return err
		}
		if c.Count < 1 {
			return errors.New("count must be positive")
		}
	case checkWorkInHistory:
		if c.History == "" {
			return errors.New("history is required")
		}
	case checkAdoptedItems:
		if c.Count < 0 {
			return errors.New("count must not be negative")
		}
	case checkWorkBriefContains:
		if len(c.Terms) == 0 {
			return errors.New("terms are required")
		}
	case checkWorkflowRan:
		if c.Workflow == "" {
			return errors.New("workflow is required")
		}
	case checkWorkItems, checkWorkReferences:
		if c.Count < 0 {
			return errors.New("count must not be negative")
		}
	case checkGlobContains, checkGlobNotContains:
		if !cleanRelative(c.Pattern) {
			return fmt.Errorf("pattern %q must be a clean relative path", c.Pattern)
		}
		if _, err := path.Match(c.Pattern, ""); err != nil {
			return err
		}
		if len(c.Terms) == 0 {
			return errors.New("terms are required")
		}
	case checkAnswerRegex, checkAnswerNotRegex, checkScript, checkFileRecolored:
		if err := c.compileJudge(msgs); err != nil {
			return err
		}
	default:
		return fmt.Errorf("unknown check type %q", c.Type)
	}
	if c.Min < 0 || c.Min > len(c.Terms) {
		return errors.New("min must be between 0 and the number of terms")
	}
	return nil
}
