// Command context-replay rebuilds, request by request, what a conversation
// would have sent under thresholds it was not run with: how big each request
// would have been, when clearing would have started and how much of the cache
// each pass would have cost, and where a compaction would have triggered.
//
// It reads one transcript (a session's .jsonl file), replays it with
// agent.Replay under each configuration asked for, and prints one row per
// configuration — and with -requests, every request. No model is called and
// nothing is random: the same transcript and the same thresholds give the
// same numbers every time, which is what lets two settings, or two builds of
// the view logic, be compared on one long conversation.
//
// README.md says what each number means and what the replay does not do.
package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/yosukeno/pogo/agent"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/session"
)

type options struct {
	transcript                  string
	window                      int
	workWindows                 string
	contextEdit, compact        string
	keep                        int
	clearAtLeast, fixed, maxOut int64
	noBudget, requests          bool
	jsonOut                     string
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "context-replay:", err)
		os.Exit(1)
	}
}

func parseFlags(args []string) (options, error) {
	var o options
	fs := flag.NewFlagSet("context-replay", flag.ContinueOnError)
	fs.IntVar(&o.window, "window", 200_000, "the model's context window in tokens")
	fs.StringVar(&o.workWindows, "work-window", "", "comma-separated work windows W to compare, each replayed with clearing at W/2 and compaction at 90% of W (W no larger than -window); overrides -context-edit and -compact")
	fs.StringVar(&o.contextEdit, "context-edit", "auto", "clearing trigger as pogo's -context-edit takes it: auto (half the working window, or the automatic compaction point less 131,072 if that is later; the working window is the whole -window), a token count, or off")
	fs.StringVar(&o.compact, "compact", "off", "compaction threshold as pogo's -compact takes it: off, auto, auto:N% or auto:N")
	fs.IntVar(&o.keep, "keep", 0, "tool results clearing leaves untouched; 0 is the default, 3")
	fs.Int64Var(&o.clearAtLeast, "clear-at-least", 0, "the least a clearing pass must free, in tokens; 0 is the default, 8,000")
	fs.Int64Var(&o.fixed, "fixed-tokens", 13_600, "what every request carries before its history (system prompt and tool declarations); a transcript does not record it")
	fs.Int64Var(&o.maxOut, "max-output", 16_384, "the model's output limit, which the tool-output budget leaves room for")
	fs.BoolVar(&o.noBudget, "no-budget", false, "replay without the tool-output budget")
	fs.BoolVar(&o.requests, "requests", false, "also print every request of every configuration")
	fs.StringVar(&o.jsonOut, "json", "", "also write every configuration's requests and totals to this file")
	if err := fs.Parse(args); err != nil {
		return o, err
	}
	if fs.NArg() != 1 {
		return o, errors.New("usage: context-replay [flags] TRANSCRIPT.jsonl")
	}
	o.transcript = fs.Arg(0)
	if o.window <= 0 || o.fixed < 0 || o.maxOut < 0 || o.keep < 0 || o.clearAtLeast < 0 {
		return o, errors.New("-window must be positive and the other sizes not negative")
	}
	return o, nil
}

// setting is one configuration to replay under, with the name it is shown by.
type setting struct {
	Name    string             `json:"name"`
	Clear   int64              `json:"clear_at"`
	Compact int64              `json:"compact_at"`
	Config  agent.ReplayConfig `json:"-"`
}

func settings(o options) ([]setting, error) {
	base := agent.ReplayConfig{
		FixedTokens: o.fixed, Window: int64(o.window),
		Budget: agent.ToolOutputBudgetConfig{ContextWindow: o.window, MaxOutputTokens: o.maxOut, Disabled: o.noBudget},
	}
	edit := func(trigger int64) agent.ContextEditConfig {
		return agent.ContextEditConfig{Trigger: trigger, Keep: o.keep, ClearAtLeast: o.clearAtLeast}
	}
	if o.workWindows == "" {
		// As pogo resolves them: against the model's window and the default
		// working window (agent.WorkingWindow), which no flag here overrides.
		// -work-window is the way to replay under other working windows.
		ce, err := agent.ParseContextEdit(o.contextEdit, o.window, 0)
		if err != nil {
			return nil, err
		}
		cc, err := agent.ParseCompactSpec(o.compact, o.window, 0)
		if err != nil {
			return nil, err
		}
		cfg := base
		cfg.ContextEdit, cfg.CompactThreshold = edit(ce.Trigger), cc.Threshold
		return []setting{{Name: fmt.Sprintf("-context-edit %s -compact %s", o.contextEdit, o.compact), Clear: ce.Trigger, Compact: cc.Threshold, Config: cfg}}, nil
	}
	var out []setting
	for _, part := range strings.Split(o.workWindows, ",") {
		w, err := strconv.ParseInt(strings.TrimSpace(part), 10, 64)
		if err != nil || w <= 0 {
			return nil, fmt.Errorf("-work-window %q: want positive token counts separated by commas", o.workWindows)
		}
		w = min(w, int64(o.window))
		cfg := base
		cfg.ContextEdit, cfg.CompactThreshold = edit(w/2), w*9/10
		out = append(out, setting{Name: fmt.Sprintf("W=%s", thousands(w)), Clear: w / 2, Compact: w * 9 / 10, Config: cfg})
	}
	return out, nil
}

// transcript is a conversation as replayed: every message on its live branch,
// in order, and how many compactions the session actually made.
type transcript struct {
	Messages    []llm.Message
	Compactions int
}

// readTranscript follows a session file's live branch — the tip's ancestry —
// and keeps its messages. A compaction record does not stop it: the messages
// before one are what a session without that compaction would have carried,
// which is the question a replay asks.
func readTranscript(path string) (transcript, error) {
	f, err := os.Open(path)
	if err != nil {
		return transcript{}, err
	}
	defer f.Close()
	type node struct {
		parent string
		rec    session.Record
	}
	nodes := map[string]node{}
	last := ""
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64<<10), 64<<20)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var r session.Record
		if json.Unmarshal([]byte(line), &r) != nil || r.ID == "" {
			continue
		}
		nodes[r.ID] = node{parent: r.ParentID, rec: r}
		last = r.ID
	}
	if err := sc.Err(); err != nil {
		return transcript{}, err
	}
	var chain []session.Record
	for id := last; id != ""; {
		n, ok := nodes[id]
		if !ok {
			break
		}
		chain = append(chain, n.rec)
		id = n.parent
	}
	var t transcript
	for i := len(chain) - 1; i >= 0; i-- {
		switch r := chain[i]; {
		case r.Type == "message" && r.Message != nil:
			t.Messages = append(t.Messages, *r.Message)
		case r.Type == "compaction":
			t.Compactions++
		}
	}
	if len(t.Messages) == 0 {
		return t, fmt.Errorf("%s holds no messages", path)
	}
	return t, nil
}

type result struct {
	Setting setting            `json:"setting"`
	Replay  agent.ReplayResult `json:"replay"`
}

func run(args []string) error {
	o, err := parseFlags(args)
	if err != nil {
		return err
	}
	sets, err := settings(o)
	if err != nil {
		return err
	}
	t, err := readTranscript(o.transcript)
	if err != nil {
		return err
	}
	var results []result
	for _, s := range sets {
		results = append(results, result{Setting: s, Replay: agent.Replay(t.Messages, s.Config)})
	}
	fmt.Print(report(o, t, results))
	if o.jsonOut != "" {
		raw, err := json.MarshalIndent(results, "", "  ")
		if err != nil {
			return err
		}
		if err := os.WriteFile(o.jsonOut, append(raw, '\n'), 0o644); err != nil {
			return err
		}
	}
	return nil
}

func report(o options, t transcript, results []result) string {
	var b strings.Builder
	calls := 0
	for _, m := range t.Messages {
		if m.Role == llm.RoleAssistant {
			calls++
		}
	}
	fmt.Fprintf(&b, "Context replay: %s\n", o.transcript)
	fmt.Fprintf(&b, "Transcript: %d messages, %d model calls, history %s tokens by pogo's estimate",
		len(t.Messages), calls, thousands(llm.EstimateTokens(t.Messages)))
	if t.Compactions > 0 {
		fmt.Fprintf(&b, "; the session compacted %d times, replayed here as if it had not", t.Compactions)
	}
	fmt.Fprintf(&b, "\nAssumed: %s tokens of system prompt and tool declarations on every request; window %s; tool-output budget %s\n",
		thousands(o.fixed), thousands(int64(o.window)), map[bool]string{false: "on", true: "off"}[o.noBudget])

	b.WriteString("\n| setting | clear at | compact at | runs | requests | max prompt | final prompt | clearing passes (first) | results cleared | budget-reduced | sent | not from cache | of which rewrites | compaction before (first) | over window |\n")
	b.WriteString("| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |\n")
	for _, r := range results {
		x := r.Replay
		fmt.Fprintf(&b, "| %s | %s | %s | %d | %d | %s | %s | %d (%s) | %d | %d | %s | %s | %s | %d (%s) | %d |\n",
			r.Setting.Name, off(r.Setting.Clear), off(r.Setting.Compact), x.Runs, len(x.Requests),
			thousands(x.MaxPrompt), thousands(x.FinalPrompt), x.ClearingPasses, first(x.FirstClearing), x.ClearedResults,
			x.BudgetReduced, thousands(x.SentTokens), thousands(x.FreshTokens), thousands(x.RewriteTokens),
			x.CompactRuns, first(x.FirstCompact), x.OverWindow)
	}
	if !o.requests {
		return b.String()
	}
	for _, r := range results {
		fmt.Fprintf(&b, "\n%s\n\n| # | run | prompt | trigger | cleared (new) | common msgs | from cache | fresh | rewrite | notes |\n| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |\n", r.Setting.Name)
		for _, q := range r.Replay.Requests {
			var notes []string
			if q.RunStart {
				notes = append(notes, "run start")
			}
			if q.CompactBefore {
				notes = append(notes, "would compact first")
			}
			if q.OverWindow {
				notes = append(notes, "over the window")
			}
			fmt.Fprintf(&b, "| %d | %d | %s | %s | %d (%d) | %d | %s | %s | %s | %s |\n", q.N, q.Run,
				thousands(q.PromptTokens), thousands(q.TriggerTokens), q.Cleared, q.NewlyCleared, q.CommonMessages,
				thousands(q.CommonTokens), thousands(q.FreshTokens), thousands(q.RewriteTokens), strings.Join(notes, ", "))
		}
	}
	return b.String()
}

func off(n int64) string {
	if n <= 0 {
		return "off"
	}
	return thousands(n)
}

func first(n int) string {
	if n == 0 {
		return "—"
	}
	return "#" + strconv.Itoa(n)
}

// thousands writes a token count with separators, which a table of six-digit
// numbers needs to be read at all.
func thousands(n int64) string {
	s := strconv.FormatInt(n, 10)
	neg := strings.HasPrefix(s, "-")
	s = strings.TrimPrefix(s, "-")
	var b strings.Builder
	for i, r := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(r)
	}
	if neg {
		return "-" + b.String()
	}
	return b.String()
}
