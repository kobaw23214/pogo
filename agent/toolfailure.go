package agent

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/yosukeno/pogo/llm"
)

// Stop-loss for a tool that keeps failing.
//
// Found in Pogo's own deployed sessions (2026-11, the llmEvals usage mining): an
// MCP query that answered "业务查询失败，请稍后重试" 26 times in a row, and a browser
// that stayed locked after a cancellation it could not confirm, failing 342 of 344
// calls while the model went back and forth between its actions. Both runs went on
// for the web app's whole 30-minute run timeout and ended with no reply at all.
//
// The identical-rounds check (StagnationThreshold, stagnation.go) did not stop
// them. The web app ran with it off then, and it would not have fired anyway: it
// compares whole rounds — calls, arguments and results — and here the arguments
// and the failing action changed from call to call while the failure did not.
//
// So this check looks at one thing: the same tool failing call after call,
// whatever its arguments and whatever its error says. A success of that tool
// starts the count again. At the limit the model is told to stop retrying and
// either change approach or report; at twice the limit the run ends.
//
// A command that ran and exited non-zero does not count. That is the program's
// verdict — a failing test, a grep with no match — and a model iterating on it is
// working, not stuck. A command the tool could not run at all (it timed out, the
// sandbox refused it) still counts.

// DefaultToolFailureLimit is the CLI default and the web app's setting: five
// failures in a row earn a notice, ten end the run. The transient errors a retry
// is for clear within two or three attempts.
const DefaultToolFailureLimit = 5

// toolFailures is one run's count of consecutive failures, per tool name.
type toolFailures struct {
	streak map[string]int
	last   map[string]string // the latest error's first line, for the notice
	warned map[string]bool
}

// observe records one batch of results in call order. It returns the notice to
// give the model when a tool reaches limit failures in a row, and a non-empty
// reason when one reaches twice that and the run should end. limit <= 0 disables
// the check.
func (f *toolFailures) observe(limit int, calls, results []llm.Block) (notice, end string) {
	if limit <= 0 {
		return "", ""
	}
	names := make(map[string]string, len(calls))
	for _, c := range calls {
		names[c.ID] = c.Name
	}
	var warn []string
	for _, r := range results {
		name, ok := names[r.ToolUseID]
		if !ok {
			continue
		}
		if !r.IsError {
			delete(f.streak, name)
			delete(f.warned, name)
			continue
		}
		if commandExitedNonZero(r.Details) {
			continue
		}
		if f.streak == nil {
			f.streak, f.last, f.warned = map[string]int{}, map[string]string{}, map[string]bool{}
		}
		f.streak[name]++
		f.last[name] = firstLine(StripCiteHeader(r.Text), 200)
		n := f.streak[name]
		if n >= 2*limit {
			return "", fmt.Sprintf("tool %q failed %d times in a row; last error: %s", name, n, f.last[name])
		}
		if n >= limit && !f.warned[name] {
			f.warned[name] = true
			warn = append(warn, name)
		}
	}
	if len(warn) == 0 {
		return "", ""
	}
	sort.Strings(warn)
	parts := make([]string, len(warn))
	for i, name := range warn {
		parts[i] = toolFailureNotice(name, f.streak[name], f.last[name], 2*limit)
	}
	return strings.Join(parts, "\n\n"), ""
}

func toolFailureNotice(name string, n int, last string, stopAt int) string {
	return fmt.Sprintf("[pogo] Tool failure: %q has failed %d times in a row in this run. The last error was: %s\n"+
		"Retrying it the same way is not working. Do not call %q again unless something has changed that makes it "+
		"likely to succeed. If another tool or approach can finish the task, use it; otherwise stop now and tell the "+
		"user what failed, what you tried, and what they could do about it. This notice did not block any call, but "+
		"the run will be stopped if %q reaches %d failures in a row.", name, n, last, name, name, stopAt)
}

// commandExitedNonZero reports a result whose details record a command that ran
// and exited non-zero (tools.BashDetails): the program failed, not the tool. A
// timeout is the tool failing, whatever exit code it left behind.
func commandExitedNonZero(details json.RawMessage) bool {
	if len(details) == 0 {
		return false
	}
	var d struct {
		ExitCode *int `json:"exit_code"`
		TimedOut bool `json:"timed_out"`
	}
	if json.Unmarshal(details, &d) != nil || d.ExitCode == nil {
		return false
	}
	return *d.ExitCode > 0 && !d.TimedOut
}

// firstLine is the first non-empty line of s, cut to max runes.
func firstLine(s string, max int) string {
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if utf8.RuneCountInString(line) > max {
			r := []rune(line)
			line = string(r[:max]) + "…"
		}
		return line
	}
	return "(no error text)"
}
