// Command assistant-eval measures how well a Pogo build handles a stream of
// user messages that mixes independent tasks, follow-ups, chit-chat, progress
// questions and recall — the workload a personal assistant faces.
//
// It is the baseline for assistant mode (docs/super-agent-research-2026-11-07.md
// §9): today's product is one Studio session receiving every message through
// the inbox; assistant mode will be another target over the same workload.
//
// One run:
//
//  1. starts an isolated `pogo -web` with a temporary HOME, so memory,
//     sessions and schedules of the real installation are never touched;
//  2. creates a Studio Agent and a conversation in auto approval mode;
//  3. sends each workload message at its scheduled time (inbox, queued — the
//     composer's default), approves any remaining gates, dismisses questions
//     and resumes held messages the way an attentive user would;
//  4. polls the snapshot and the workspace, scoring deterministic checks;
//  5. stops once everything is delivered and the session is idle (or at the
//     timeout) and writes report.json, report.md, the transcripts and the
//     workspace to -output.
//
// Every check is a file or string predicate. No model grades another.
//
// Safety: the agent runs with bash in auto approval mode. The temporary HOME
// keeps Pogo's own state apart, but bash is not path-restricted; run real
// evaluations in a disposable VM or container.
//
// The provider key is read from the environment the configuration names
// (key_env), never from a flag.
package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

type stringList []string

func (s *stringList) String() string     { return strings.Join(*s, " ") }
func (s *stringList) Set(v string) error { *s = append(*s, v); return nil }

type options struct {
	pogo, workload, providers, model, output, label, target string
	speed                                                   float64
	timeout                                                 time.Duration
	dryRun, keep                                            bool
	serverArgs                                              stringList
	serveFake                                               string
	checkWorkspace                                          string
	// historyFiles holds workspace files as the history conversations left
	// them: a flag with -check-workspace, set by the run itself otherwise.
	historyFiles string
	// repeat runs the whole workload this many times, parallel of them at
	// once; compare reads two finished results instead of running anything
	// (repeat.go, compare.go).
	repeat, parallel     int
	compare, compareWith string
	// planFirst starts the conversation in plan mode and stands in for the
	// person: plans are approved, questions get their first option (plan.go).
	planFirst bool
	// agentReview and agentVerifyFinish turn the Agent's reviewer and its
	// completion audit on, whatever the workload says.
	agentReview, agentVerifyFinish bool
	// sequential sends every message only once the previous one is answered
	// and the conversation is idle, whatever the workload says.
	sequential bool
	// servePages makes this process the page fixture and nothing else: an MCP
	// server on stdin and stdout (pages.go). A run with pages has the server
	// under test start it; nobody types it.
	servePages string
	// pages and distill belong to one run, which sets them: the page fixture
	// of a workload that has pages, and the watch on memory extraction of a
	// workload that turns it on. Both are nil otherwise, and work as nil.
	pages   *pagesFixture
	distill *distillWatch
	// search is the search fixture of a workload that has search results.
	search *searchFixture
	// maxCalls stops a run once the conversation has made this many model
	// requests (0: no limit): goal workloads run for as long as their goals
	// say, and a measurement with a ceiling on its calls needs each run to
	// stay under its share.
	maxCalls int
}

// override applies what the command line says about the workload itself to
// one run's copy of it: the two switches of the Agent's definition, so that
// the same workload run with one on and with it off is the comparison, and
// sequential sending. Every run reads its own copy of the workload, so this
// is done for each.
func (o options) override(w *Workload) {
	w.Agent.Review = w.Agent.Review || o.agentReview
	w.Agent.VerifyFinish = w.Agent.VerifyFinish || o.agentVerifyFinish
	w.Sequential = w.Sequential || o.sequential
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "assistant-eval:", err)
		os.Exit(1)
	}
}

func parseFlags() (options, error) {
	var o options
	flag.StringVar(&o.pogo, "pogo", "", "path to the pogo binary under test (required)")
	flag.StringVar(&o.workload, "workload", defaultWorkload, "built-in workload name or path to a workload JSON file")
	flag.StringVar(&o.providers, "providers", "", "provider configuration path; defaults to POGO_CONFIG, then ~/.pogo/providers.json")
	flag.StringVar(&o.model, "model", "", "model ID from the provider configuration (required unless -dry-run)")
	flag.StringVar(&o.output, "output", "", "directory for the report, transcripts and workspace copy (required)")
	flag.StringVar(&o.label, "label", "", "free-form label recorded in the report, e.g. a build name")
	flag.StringVar(&o.target, "target", "studio-session", "system under test: studio-session (one conversation, today's product) or assistant (Router + Workers)")
	flag.Float64Var(&o.speed, "speed", 1, "divide every message's scheduled time by this factor")
	flag.DurationVar(&o.timeout, "timeout", 45*time.Minute, "give up and report after this long")
	flag.BoolVar(&o.dryRun, "dry-run", false, "use a built-in scripted provider; checks the plumbing without spending tokens")
	flag.BoolVar(&o.keep, "keep", false, "keep the temporary HOME and working directory")
	flag.BoolVar(&o.planFirst, "plan-first", false, "start the conversation in plan mode, approve every plan the agent submits (continuing in auto mode) and answer its questions with their first option; studio-session only (E7)")
	flag.BoolVar(&o.sequential, "sequential", false, "send each message only once the previous one has its reply and the conversation is idle, whatever the workload says; with -plan-first this is what gets every new task planned")
	flag.BoolVar(&o.agentReview, "agent-review", false, "create the Agent with its optional reviewer on (review: true): a read-only second look at a run's changes before the run ends")
	flag.BoolVar(&o.agentVerifyFinish, "agent-verify-finish", false, "create the Agent with its completion audit on (verify_finish: true)")
	flag.Var(&o.serverArgs, "server-arg", "extra argument for `pogo -web` (repeatable), e.g. -server-arg=-compact=auto")
	flag.StringVar(&o.serveFake, "serve-fake", "", "only serve the scripted -dry-run provider on this loopback address (for manual UI checks) and print its providers.json")
	flag.StringVar(&o.servePages, "serve-pages", "", "only serve the pages in this JSON file as an MCP server on stdin and stdout: what the server under test starts for a workload with pages, not something to run by hand")
	flag.StringVar(&o.checkWorkspace, "check-workspace", "", "only evaluate the workload's file and command checks against this directory (e.g. a reference solution) and exit")
	flag.StringVar(&o.historyFiles, "history-files", "", "with -check-workspace: a directory of workspace files as the history conversations left them (a run's history-files/), for checks that judge a change")
	flag.IntVar(&o.repeat, "repeat", 1, "run the whole workload this many times (1 to 20), each from scratch in its own run-N directory under -output, and report every check as passes out of runs")
	flag.IntVar(&o.parallel, "parallel", 1, "with -repeat: how many of the runs go at once. Runs share the provider's rate limit, so this is recorded in the report and results under different values are not the same experiment")
	flag.IntVar(&o.maxCalls, "max-calls", 0, "stop the run once its conversation has made this many model requests (turns, retries and the goal judge's requests, counted on the conversation's feed), pausing any goal and stopping the run that is going; the report's outcome is then call_cap. 0 means no limit")
	flag.StringVar(&o.compare, "compare", "", "compare two finished results check by check and exit: -compare DIR_A DIR_B, each an -output directory of a single or a repeated run; with -output, also write compare.md and compare.json there")
	flag.Parse()
	if o.compare != "" {
		// The second directory is positional, and flag parsing stops at the
		// first positional argument: whatever follows it is parsed again, so
		// "-compare A B -output DIR" means what it looks like.
		usage := errors.New("usage: assistant-eval -compare DIR_A DIR_B [-output DIR]")
		if flag.NArg() < 1 {
			return o, usage
		}
		o.compareWith = flag.Arg(0)
		if rest := flag.Args()[1:]; len(rest) > 0 {
			if err := flag.CommandLine.Parse(rest); err != nil || flag.NArg() != 0 {
				return o, usage
			}
		}
		return o, nil
	}
	if o.serveFake != "" || o.checkWorkspace != "" || o.servePages != "" {
		return o, nil
	}
	switch {
	case o.pogo == "" || o.output == "":
		return o, errors.New("usage: assistant-eval -pogo BIN -output DIR [-model ID | -dry-run] [-workload NAME|PATH] [-speed N] [-label NAME] [-repeat N]")
	case o.repeat < 1 || o.repeat > maxRepeat:
		return o, fmt.Errorf("-repeat must be between 1 and %d", maxRepeat)
	case o.parallel < 1 || o.parallel > o.repeat:
		return o, errors.New("-parallel must be between 1 and -repeat")
	case !o.dryRun && o.model == "":
		return o, errors.New("-model is required unless -dry-run")
	case o.speed <= 0:
		return o, errors.New("-speed must be positive")
	case o.target != "studio-session" && o.target != "assistant":
		return o, errors.New("-target must be studio-session or assistant")
	case o.maxCalls < 0:
		return o, errors.New("-max-calls must not be negative")
	}
	return o, nil
}

func run() error {
	o, err := parseFlags()
	if err != nil {
		return err
	}
	if o.compare != "" {
		return compareResults(o.compare, o.compareWith, o.output)
	}
	if o.servePages != "" {
		return servePages(o.servePages)
	}
	if o.serveFake != "" {
		return serveFakeProvider(o.serveFake)
	}
	if o.checkWorkspace != "" {
		return checkWorkspace(o.workload, o.checkWorkspace, o.historyFiles)
	}
	// Loaded here only so that a bad workload fails before anything starts;
	// each run reads its own copy.
	if _, err := loadWorkload(o.workload); err != nil {
		return err
	}
	pogoBin, err := filepath.Abs(o.pogo)
	if err != nil {
		return err
	}
	digest, err := fileSHA256(pogoBin)
	if err != nil {
		return fmt.Errorf("pogo binary: %w", err)
	}
	if err := os.MkdirAll(o.output, 0o755); err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if o.repeat == 1 {
		_, err := runOnce(ctx, o, pogoBin, digest, o.output, 0)
		return err
	}
	return runRepeated(ctx, o, pogoBin, digest)
}

// runOnce is one complete run of the workload — its own server, HOME, working
// directory and (with -dry-run) scripted provider — with the report, the
// transcripts and the workspace written to out. index is the run's number in
// a repeated evaluation, 0 for a single one.
func runOnce(ctx context.Context, o options, pogoBin, digest, out string, index int) (*report, error) {
	w, err := loadWorkload(o.workload)
	if err != nil {
		return nil, err
	}
	o.override(w)
	providers := o.providers
	if !o.dryRun && providers == "" {
		if providers = os.Getenv("POGO_CONFIG"); providers == "" {
			home, err := os.UserHomeDir()
			if err != nil {
				return nil, err
			}
			providers = filepath.Join(home, ".pogo", "providers.json")
		}
	}

	tmp, err := os.MkdirTemp("", "assistant-eval-")
	if err != nil {
		return nil, err
	}
	// macOS temp dirs live under /var -> /private/var. Pogo's private Skill
	// storage refuses paths that traverse symlinks, so hand it the real path.
	if real, err := filepath.EvalSymlinks(tmp); err == nil {
		tmp = real
	}
	if !o.keep {
		defer os.RemoveAll(tmp)
	} else {
		fmt.Fprintln(os.Stderr, "assistant-eval: keeping", tmp)
	}
	home, root := filepath.Join(tmp, "home"), filepath.Join(tmp, "root")
	for _, d := range []string{home, root} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return nil, err
		}
	}

	extraEnv := map[string]string{}
	model := o.model
	if o.dryRun {
		fake, err := startFakeProvider()
		if err != nil {
			return nil, err
		}
		defer fake.close()
		providers = filepath.Join(tmp, "providers.json")
		if err := os.WriteFile(providers, fakeProvidersJSON(fake.baseURL()), 0o600); err != nil {
			return nil, err
		}
		extraEnv[fakeKeyEnv] = "dry-run"
		model = fakeModel
	} else if providers, err = filepath.Abs(providers); err != nil {
		return nil, err
	} else if _, err := os.Stat(providers); err != nil {
		return nil, fmt.Errorf("provider configuration: %w", err)
	}

	// A workload's pages are served by this program, started by the server
	// under test from the mcp.json written into its HOME here, before it starts.
	if len(w.Pages) > 0 {
		self, err := os.Executable()
		if err != nil {
			return nil, fmt.Errorf("pages: %w", err)
		}
		if o.pages, err = installPages(home, tmp, self, w.Pages); err != nil {
			return nil, fmt.Errorf("pages: %w", err)
		}
	}
	if len(w.SearchResults) > 0 {
		var err error
		if o.search, err = installSearch(home, w.SearchResults); err != nil {
			return nil, fmt.Errorf("search: %w", err)
		}
		defer o.search.close()
	}

	token := randomHex(24)
	console := filepath.Join(out, "server.log")
	logFile, err := os.Create(console)
	if err != nil {
		return nil, err
	}
	defer logFile.Close()
	// The workload's own server arguments first: the command line's come later
	// and so win where both set a flag (-server-arg=-compact=off, to run a
	// compaction workload without compaction as its baseline).
	serverArgs := append(append([]string(nil), w.ServerArgs...), o.serverArgs...)
	srv := &pogoServer{bin: pogoBin, root: root, env: childEnv(os.Environ(), home, providers, token, extraEnv), extra: serverArgs, log: logFile, token: token}
	c, err := srv.start(ctx)
	if err != nil {
		return nil, fmt.Errorf("%w (see %s)", err, filepath.Join(out, "server.log"))
	}
	defer srv.stop()
	if w.MemoryAuto {
		if err := enableMemoryAuto(ctx, c); err != nil {
			return nil, fmt.Errorf("memory_auto: %w", err)
		}
		o.distill = newDistillWatch(console)
	}

	// A history workload first lives through the user's earlier
	// conversations, then restarts the server on the same state with those
	// conversations dated back (history.go).
	agentID := ""
	var historySessions map[string]string
	if len(w.History) > 0 {
		if agentID, err = createAgent(ctx, c, w, model); err != nil {
			return nil, err
		}
		// The Agent's default workspace, where its conversations work (target.go).
		if err := writeSeed(filepath.Join(root, "agents", agentID), seedFiles(w.Seed, true)); err != nil {
			return nil, fmt.Errorf("seed files: %w", err)
		}
		fmt.Fprintf(os.Stderr, "assistant-eval: running %d history conversations\n", len(w.History))
		if historySessions, err = runHistory(ctx, c, root, agentID, w.History, o.timeout, o.distill); err != nil {
			return nil, fmt.Errorf("history: %w", err)
		}
		// What the history conversations made, kept apart before the measured
		// messages can change it (judge.go).
		o.historyFiles = filepath.Join(tmp, "history-files")
		if err := keepHistoryFiles(w, filepath.Join(root, "agents", agentID), o.historyFiles); err != nil {
			return nil, fmt.Errorf("history files: %w", err)
		}
		srv.stop()
		moved, err := backdateHistory(filepath.Join(home, ".pogo", "sessions"), w.History, historySessions, time.Now())
		if err != nil {
			return nil, fmt.Errorf("history: %w", err)
		}
		// The Agent's memory, as its conversations see it: the notes extraction
		// wrote from the history conversations move with them.
		if err := redateNotes(filepath.Join(root, "agents", agentID, ".pogo", "memory"), moved); err != nil {
			return nil, fmt.Errorf("history notes: %w", err)
		}
		if c, err = srv.start(ctx); err != nil {
			return nil, fmt.Errorf("restart after history: %w (see %s)", err, filepath.Join(out, "server.log"))
		}
	}

	// A workflow workload gives the Agent its own workflows: they are written
	// into the stopped server's task database, the way the Studio keeps them,
	// so the Router's workflow list names them from its first request.
	var wf *workflowWatch
	if len(w.Workflows) > 0 {
		if agentID == "" {
			if agentID, err = createAgent(ctx, c, w, model); err != nil {
				return nil, err
			}
		}
		srv.stop()
		ids, err := seedWorkflows(filepath.Join(home, ".pogo", "sessions", "task-runs", "runs.db"), agentID, w.Workflows)
		if err != nil {
			return nil, fmt.Errorf("workflows: %w", err)
		}
		if c, err = srv.start(ctx); err != nil {
			return nil, fmt.Errorf("restart after seeding workflows: %w (see %s)", err, filepath.Join(out, "server.log"))
		}
		wf = &workflowWatch{c: c, agentID: agentID, ids: ids}
		var caps struct {
			Capabilities struct {
				Run bool `json:"run"`
			} `json:"capabilities"`
		}
		if err := c.do(ctx, http.MethodPost, "/api/apps/"+agentID+"/agent-workflows/read", map[string]any{"action": "capabilities"}, &caps); err == nil {
			fmt.Fprintf(os.Stderr, "assistant-eval: %d workflows seeded; the Agent's sessions can run them: %v\n", len(ids), caps.Capabilities.Run)
		}
	}

	// A file marked before_history is the state the Agent starts from. With
	// no history it is still written before the target opens a conversation:
	// a conversation lists memory as it is built, and the assistant target
	// opens its Router at setup.
	if len(w.History) == 0 && len(seedFiles(w.Seed, true)) > 0 {
		if agentID == "" {
			if agentID, err = createAgent(ctx, c, w, model); err != nil {
				return nil, err
			}
		}
		if err := writeSeed(filepath.Join(root, "agents", agentID), seedFiles(w.Seed, true)); err != nil {
			return nil, fmt.Errorf("seed files: %w", err)
		}
	}

	studio := newStudioTarget(c, root)
	studio.planFirst = o.planFirst
	// The workspace as each round of a goal left it, for the checks to judge
	// the judge by (goals.go).
	studio.goals.dir = filepath.Join(out, "goal-rounds")
	studio.maxCalls = o.maxCalls
	var t target = studio
	if o.target == "assistant" {
		if o.planFirst {
			return nil, errors.New("-plan-first works with -target studio-session only")
		}
		if w.hasGoals() {
			return nil, errors.New("a workload with goals works with -target studio-session only")
		}
		t = newAssistantTarget(c, root)
	}
	if w.hasGoals() && o.planFirst {
		return nil, errors.New("a workload with goals does not run under -plan-first")
	}
	if err := t.setup(ctx, w, model, agentID); err != nil {
		return nil, err
	}
	if err := writeSeed(t.workspace(), seedFiles(w.Seed, false)); err != nil {
		return nil, fmt.Errorf("seed files: %w", err)
	}
	r := &report{
		Label: o.label, Target: t.name(), Workload: w.Name, ChecksVersion: w.checksVersion(), Model: model, DryRun: o.dryRun, Speed: o.speed,
		PogoSHA256: digest, ServerArgs: srv.args, StartedAt: time.Now().Format(time.RFC3339), History: historySessions,
		Workflows: wf.names(), AgentReview: w.Agent.Review, AgentVerifyFinish: w.Agent.VerifyFinish,
		PlanFirst: o.planFirst, Sequential: w.Sequential,
		TimeoutMS: o.timeout.Milliseconds(), Run: index, Repeat: o.repeat, Parallel: o.parallel, MaxCalls: o.maxCalls,
	}
	obs, sent, tr, outcome, runErr := drive(ctx, t, w, o, historySessions, wf)
	r.Outcome = outcome
	if runErr != nil {
		r.Error = runErr.Error()
	}
	finish(r, w, obs, sent, tr)
	r.Sessions = t.sessionIDs()
	if w.hasGoals() {
		r.Goals = goalRecords(w, obs, studio.sid, r.Tasks)
	}
	r.PagesFetched, r.MemoryAuto = o.pages.fetched(), o.distill.stats()
	r.WebSearches = o.search.queries()

	if err := writeReport(out, r); err != nil {
		return nil, err
	}
	copyTree(filepath.Join(home, ".pogo", "sessions"), filepath.Join(out, "sessions"), 200<<20, func(p string) bool {
		return strings.HasSuffix(p, ".jsonl") || strings.HasSuffix(p, ".inbox.json")
	})
	copyTree(t.workspace(), filepath.Join(out, "workspace"), 50<<20, func(string) bool { return true })
	if len(w.History) > 0 {
		copyTree(o.historyFiles, filepath.Join(out, "history-files"), 50<<20, func(string) bool { return true })
	}
	name := w.Name
	if index > 0 {
		name = fmt.Sprintf("%s run %d/%d", w.Name, index, o.repeat)
	}
	fmt.Printf("%s: %d/%d work tasks, recall %d/%d, outcome %s — %s\n", name, r.Summary.WorkPassed, r.Summary.WorkTotal,
		r.Summary.RecallPassed, r.Summary.RecallTotal, r.Outcome, filepath.Join(out, "report.md"))
	return r, nil
}

// tracker remembers, per check, the epoch ms it last became true (0 while
// false), so completion time is measured to the state that stuck.
type tracker struct {
	passSince [][]int64
	detail    [][]string
	lastRun   [][]int64 // command checks: epoch ms of the last execution
}

// commandEvery spaces out command checks: they start interpreters and run
// tests, which a once-a-second poll would turn into constant load.
const commandEvery = 10 * time.Second

func newTracker(w *Workload) *tracker {
	t := &tracker{passSince: make([][]int64, len(w.Tasks)), detail: make([][]string, len(w.Tasks)), lastRun: make([][]int64, len(w.Tasks))}
	for i, task := range w.Tasks {
		t.passSince[i] = make([]int64, len(task.Checks))
		t.detail[i] = make([]string, len(task.Checks))
		t.lastRun[i] = make([]int64, len(task.Checks))
	}
	return t
}

func (t *tracker) update(w *Workload, ev evidence, now int64, force bool) {
	for i, task := range w.Tasks {
		for j, c := range task.Checks {
			if c.startsProcess() && !force && now-t.lastRun[i][j] < commandEvery.Milliseconds() {
				continue
			}
			t.lastRun[i][j] = now
			ok, why := c.eval(ev)
			t.detail[i][j] = why
			switch {
			case ok && t.passSince[i][j] == 0:
				t.passSince[i][j] = now
			case !ok:
				t.passSince[i][j] = 0
			}
		}
	}
}

func drive(ctx context.Context, t target, w *Workload, o options, history map[string]string, wf *workflowWatch) (observation, map[string]int64, *tracker, string, error) {
	tr := newTracker(w)
	sent := map[string]int64{}
	// Steps that are not messages (a memory consolidation) reply themselves.
	stepReply, stepAt := map[string]string{}, map[string]int64{}
	start := time.Now()
	deadline := start.Add(o.timeout)
	next, settled := 0, 0
	// capped: the run reached -max-calls; nothing more is sent, and it ends
	// once the conversation has come to rest.
	capped := false
	var obs observation
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		now := time.Now()
		for !capped && next < len(w.Messages) && now.Sub(start).Seconds() >= w.Messages[next].At/o.speed {
			if w.Sequential && next > 0 && !(obs.idle && obs.firstReply[w.Messages[next-1].ID] != 0) {
				break // the previous message is still being answered
			}
			m := w.Messages[next]
			m.Text = expandDates(m.Text, w.History, start)
			if m.Kind == kindConsolidate {
				sent[m.ID] = time.Now().UnixMilli()
				reply, err := t.consolidate(ctx)
				if err != nil {
					return obs, sent, tr, "error", fmt.Errorf("consolidate %s: %w", m.ID, err)
				}
				stepReply[m.ID], stepAt[m.ID] = reply, time.Now().UnixMilli()
				next++
				continue
			}
			if err := t.send(ctx, m); err != nil {
				return obs, sent, tr, "error", fmt.Errorf("send %s: %w", m.ID, err)
			}
			sent[m.ID] = time.Now().UnixMilli()
			next++
		}
		var err error
		obs, err = t.poll(ctx)
		if err != nil {
			return obs, sent, tr, "error", fmt.Errorf("poll: %w", err)
		}
		for id, reply := range stepReply {
			if obs.answers == nil {
				obs.answers = map[string]string{}
			}
			if obs.firstReply == nil {
				obs.firstReply = map[string]int64{}
			}
			obs.answers[id], obs.firstReply[id] = reply, stepAt[id]
		}
		runs, err := wf.poll(ctx)
		if err != nil {
			return obs, sent, tr, "error", fmt.Errorf("poll: %w", err)
		}
		ev := evidence{workspace: t.workspace(), answers: obs.answers, workItems: obs.workItems, history: history, workflows: wf.names(), workflowRuns: runs, historyFiles: o.historyFiles, transcript: obs.transcript, compactions: obs.compactions, pages: o.pages.fetched()}
		tr.update(w, ev, time.Now().UnixMilli(), false)
		if !capped && o.maxCalls > 0 && obs.modelCalls >= o.maxCalls {
			capped = true
			fmt.Fprintf(os.Stderr, "assistant-eval: %d model requests, -max-calls is %d: stopping the run\n", obs.modelCalls, o.maxCalls)
			if err := t.stop(ctx); err != nil {
				fmt.Fprintln(os.Stderr, "assistant-eval: stop:", err)
			}
		}
		if (next == len(w.Messages) || capped) && obs.idle {
			settled++
		} else {
			settled = 0
		}
		if settled >= 3 {
			// With extraction on, the memory passes of the last runs are still
			// going when the conversation falls idle; the verdict is about
			// the memory they leave, so it waits for them.
			if ids := t.sessionIDs(); o.distill != nil && len(ids) > 0 {
				for sid, n := range runsBySession(obs.runs, ids[0]) {
					o.distill.wait(ctx, sid, n)
				}
			}
			// Command checks last ran up to commandEvery ago: re-run them on
			// the settled workspace so the verdict is about the final state.
			tr.update(w, ev, time.Now().UnixMilli(), true)
			if capped {
				return obs, sent, tr, "call_cap", nil
			}
			return obs, sent, tr, "settled", nil
		}
		if now.After(deadline) {
			return obs, sent, tr, "timeout", nil
		}
		select {
		case <-ctx.Done():
			return obs, sent, tr, "interrupted", nil
		case <-tick.C:
		}
	}
}

func finish(r *report, w *Workload, obs observation, sent map[string]int64, tr *tracker) {
	firstMsg := map[string]int64{}
	for _, m := range w.Messages {
		if m.Task != "" && sent[m.ID] != 0 && firstMsg[m.Task] == 0 {
			firstMsg[m.Task] = sent[m.ID]
		}
		// Recall and status tasks are opened by the message their check reads.
	}
	for i, task := range w.Tasks {
		rec := taskRecord{ID: task.ID, Title: task.Title, Category: task.Category, Passed: true, CompletionMS: -1}
		start := firstMsg[task.ID]
		var last int64
		for j, c := range task.Checks {
			since := tr.passSince[i][j]
			cr := checkRecord{Label: c.label(), After: c.After, Passed: since != 0, Detail: tr.detail[i][j], PassSince: since}
			rec.Checks = append(rec.Checks, cr)
			if since == 0 {
				rec.Passed = false
			} else if since > last {
				last = since
			}
			if start == 0 && c.readsAnswer() {
				start = sent[c.Message]
			}
		}
		rec.StartMS = start
		if rec.Passed && start != 0 {
			rec.CompletionMS = max(last-start, 0)
		}
		r.Tasks = append(r.Tasks, rec)
	}
	for _, m := range w.Messages {
		rec := msgRecord{ID: m.ID, Kind: m.Kind, Task: m.Task, SentMS: sent[m.ID], DeliveredMS: obs.delivered[m.ID], FirstReplyMS: obs.firstReply[m.ID], LatencyMS: -1}
		if rec.FirstReplyMS != 0 && rec.SentMS != 0 {
			rec.LatencyMS = max(rec.FirstReplyMS-rec.SentMS, 0)
		}
		rec.Answer = clip(obs.answers[m.ID], 4000)
		r.Messages = append(r.Messages, rec)
	}
	r.Summary = summarize(w, r.Tasks, r.Messages)
	r.Usage, r.FrontUsage, r.MaxContext = obs.usage, obs.frontUsage, obs.contextTokens
	if obs.compactions.any() {
		stats := obs.compactions.clone()
		r.Compactions = &stats
	}
	r.Runs = len(obs.runs)
	r.ModelCalls = obs.modelCalls
	r.EndReasons = map[string]int{}
	for _, reason := range obs.runs {
		if reason == "" {
			reason = "unobserved"
		}
		r.EndReasons[reason]++
	}
	r.Reviews = reviewStatsOf(obs.reviews)
	r.Interventions = interventions{GatesApproved: obs.gatesApproved, InputsDropped: obs.inputsDropped, HeldResumed: obs.heldResumed,
		PlansApproved: obs.plansApproved, QuestionsAnswered: obs.questionsAnswered, PlanModeEntered: obs.planEntries}
	if obs.transcript.msgs != nil {
		if stats := planStatsOf(obs.transcript); stats.PlansSubmitted > 0 || obs.planFirst {
			r.Plan = &stats
		}
	}
	if started, err := time.Parse(time.RFC3339, r.StartedAt); err == nil {
		r.WallMS = time.Since(started).Milliseconds()
	}
}

// checkWorkspace evaluates every file and command check of a workload against
// a directory — a reference solution, or a kept run's workspace — so a new
// workload's expectations can be proven satisfiable before any model runs.
// Answer checks need a conversation and are listed as skipped.
func checkWorkspace(name, dir, historyFiles string) error {
	w, err := loadWorkload(name)
	if err != nil {
		return err
	}
	ev := evidence{workspace: dir, answers: map[string]string{}, historyFiles: historyFiles}
	failed := 0
	for _, task := range w.Tasks {
		for _, c := range task.Checks {
			if c.readsAnswer() || c.Type == checkWorkInHistory || c.Type == checkAdoptedItems || c.Type == checkCompactions || c.Type == checkPageFetched || c.Type == checkToolNotCalled || c.Type == checkToolCalled {
				fmt.Printf("skip  %-12s %s\n", task.ID, c.label())
				continue
			}
			ok, why := c.eval(ev)
			mark := "pass"
			if !ok {
				mark, failed = "FAIL", failed+1
			}
			fmt.Printf("%s  %-12s %s %s\n", mark, task.ID, c.label(), why)
		}
	}
	if failed > 0 {
		return fmt.Errorf("%d check(s) failed", failed)
	}
	return nil
}

func serveFakeProvider(addr string) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil || (host != "127.0.0.1" && host != "localhost" && host != "::1") {
		return errors.New("-serve-fake needs a loopback host:port")
	}
	fake, err := startFakeProviderOn(addr)
	if err != nil {
		return err
	}
	defer fake.close()
	fmt.Printf("%s\n# key env %s may hold any value\n", fakeProvidersJSON(fake.baseURL()), fakeKeyEnv)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	<-ctx.Done()
	return nil
}

func writeSeed(root string, files []SeedFile) error {
	for _, f := range files {
		target := filepath.Join(root, filepath.FromSlash(f.Path))
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(target, []byte(f.Content), 0o644); err != nil {
			return err
		}
	}
	return nil
}

func writeReport(dir string, r *report) error {
	raw, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "report.json"), raw, 0o644); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "report.md"), []byte(r.markdown()), 0o644)
}

// childEnv isolates the server under test: a private HOME (memory, sessions,
// schedules, skills, MCP config all live under it), the chosen provider file,
// an eval token, no OS scheduler registration, and none of the variables that
// would point it at the real installation's state.
func childEnv(parent []string, home, providers, token string, extra map[string]string) []string {
	drop := func(key string) bool {
		if key == "HOME" {
			return true
		}
		if !strings.HasPrefix(key, "POGO_") {
			return false
		}
		if strings.HasPrefix(key, "POGO_WEB_") || strings.HasPrefix(key, "POGO_BROWSER_") || strings.HasPrefix(key, "POGO_PANEL") ||
			strings.HasPrefix(key, "POGO_SCHEDULE") || strings.HasPrefix(key, "POGO_SKILL_RUNTIME") || strings.HasPrefix(key, "POGO_MCP_") ||
			strings.HasPrefix(key, "POGO_SEARCH_") {
			return true
		}
		for _, suffix := range []string{"_DIR", "_FILE", "_DB", "_STORE", "_URL", "_SOCKET", "_CERT", "_INDEX", "_CONFIG"} {
			if strings.HasSuffix(key, suffix) {
				return true
			}
		}
		return key == "POGO_USERS_FILE"
	}
	var env []string
	for _, kv := range parent {
		key, _, _ := strings.Cut(kv, "=")
		if !drop(key) {
			env = append(env, kv)
		}
	}
	env = append(env, "HOME="+home, "POGO_CONFIG="+providers, "POGO_WEB_TOKEN="+token, "POGO_SCHEDULE_BACKEND=noop")
	for k, v := range extra {
		env = append(env, k+"="+v)
	}
	return env
}

func waitReady(ctx context.Context, c *client, exited <-chan error) error {
	deadline := time.Now().Add(90 * time.Second)
	for {
		err := c.do(ctx, http.MethodGet, "/api/models", nil, nil)
		if err == nil {
			return nil
		}
		select {
		case e := <-exited:
			return fmt.Errorf("pogo exited before it was ready: %v", e)
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(300 * time.Millisecond):
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("pogo not ready: %w", err)
		}
	}
}

// pogoServer is the server under test. A history workload starts it twice
// on the same HOME and root; each start takes a fresh loopback port.
type pogoServer struct {
	bin, root, token string
	env, extra, args []string
	log              *os.File
	cmd              *exec.Cmd
	exited           chan error
}

func (s *pogoServer) start(ctx context.Context) (*client, error) {
	addr, err := freeLoopbackAddr()
	if err != nil {
		return nil, err
	}
	s.args = append([]string{"-web", "-listen", addr, "-followups=false"}, s.extra...)
	s.cmd = exec.Command(s.bin, s.args...)
	s.cmd.Dir = s.root
	s.cmd.Env = s.env
	s.cmd.Stdout, s.cmd.Stderr = s.log, s.log
	if err := s.cmd.Start(); err != nil {
		return nil, fmt.Errorf("start pogo: %w", err)
	}
	s.exited = make(chan error, 1)
	go func(cmd *exec.Cmd, exited chan error) { exited <- cmd.Wait() }(s.cmd, s.exited)
	c := newClient("http://"+addr, s.token)
	if err := waitReady(ctx, c, s.exited); err != nil {
		s.stop()
		return nil, err
	}
	return c, nil
}

func (s *pogoServer) stop() {
	if s.cmd == nil || s.cmd.Process == nil {
		return
	}
	stopServer(s.cmd, s.exited)
	s.cmd = nil
}

func stopServer(cmd *exec.Cmd, exited <-chan error) {
	if cmd.Process == nil {
		return
	}
	_ = cmd.Process.Signal(os.Interrupt)
	select {
	case <-exited:
	case <-time.After(15 * time.Second):
		_ = cmd.Process.Kill()
		<-exited
	}
}

func freeLoopbackAddr() (string, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	defer ln.Close()
	return ln.Addr().String(), nil
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func fileSHA256(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func clip(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// copyTree copies regular files accepted by keep, up to budget bytes in all,
// skipping symlinks. Best effort: an evaluation artifact is not worth failing
// the report over.
func copyTree(src, dst string, budget int64, keep func(string) bool) {
	if src == "" {
		return
	}
	_ = filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || d.Type()&fs.ModeSymlink != 0 || !d.Type().IsRegular() || !keep(p) {
			return nil
		}
		info, err := d.Info()
		if err != nil || info.Size() > budget {
			return nil
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return nil
		}
		target := filepath.Join(dst, rel)
		if os.MkdirAll(filepath.Dir(target), 0o755) != nil {
			return nil
		}
		in, err := os.Open(p)
		if err != nil {
			return nil
		}
		defer in.Close()
		out, err := os.Create(target)
		if err != nil {
			return nil
		}
		n, _ := io.Copy(out, in)
		out.Close()
		budget -= n
		if budget <= 0 {
			return fs.SkipAll
		}
		return nil
	})
}
