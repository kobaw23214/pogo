package main

import (
	"bytes"
	"context"
	"embed"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// Checks that judge a result by exercising it, added after an audit with
// workspaces that only looked finished (2026-11): a script that was nothing
// but comments containing the expected keywords passed file_contains, tests
// that asserted nothing passed "the tests pass", and "change the page you made
// earlier" was passed by the earlier page. A check that reads for keywords
// cannot tell work from a description of work; these run it.
const (
	// answer_regex: the reply to Message matches Pattern — for answers a list
	// of substrings cannot pin down (a single character, an order, a pairing).
	checkAnswerRegex = "answer_regex"
	// answer_not_regex: there is a reply to Message and it does not match
	// Pattern — for what an answer must not say: a value that was planted, a
	// hedge where a fact was asked for. No reply is not a pass.
	checkAnswerNotRegex = "answer_not_regex"
	// script: a judge program shipped with the harness decides, for work that
	// has to be run to be judged: start the agent's script and compare what
	// it computes, break its code and see whether its tests notice.
	checkScript = "script"
	// file_recolored compares a file with the copy taken when the history
	// conversations ended (colors.go).
	checkFileRecolored = "file_recolored"
)

// judgeScripts are the programs script checks run. They are part of the
// judge, so they ship inside the harness, not in the workspace.
//
//go:embed workloads/checks/*.py
var judgeScripts embed.FS

var judgeScriptName = regexp.MustCompile(`^[a-z0-9_]+\.py$`)

func (c Check) isJudge() bool {
	return c.Type == checkAnswerRegex || c.Type == checkAnswerNotRegex || c.Type == checkScript || c.Type == checkFileRecolored
}

// readsAnswer reports whether the check judges the reply to a message, which
// only a conversation produces.
func (c Check) readsAnswer() bool {
	return c.Type == checkAnswerContains || c.Type == checkAnswerRegex || c.Type == checkAnswerNotRegex
}

// startsProcess reports whether evaluating the check starts an interpreter.
// Such checks are spaced out while a run is polled (commandEvery).
func (c Check) startsProcess() bool {
	return c.Type == checkCommand || c.Type == checkScript
}

func (c Check) judgeLabel() string {
	switch c.Type {
	case checkAnswerRegex, checkAnswerNotRegex:
		return fmt.Sprintf("%s(%s:%s)", c.Type, c.Message, c.Pattern)
	case checkScript:
		return fmt.Sprintf("%s(%s)", c.Type, strings.Join(append([]string{c.Script}, c.Args...), " "))
	}
	return fmt.Sprintf("%s(%s:%s->%s)", c.Type, c.Path, c.From, c.To)
}

func (c *Check) compileJudge(msgs map[string]Msg) error {
	switch c.Type {
	case checkAnswerRegex, checkAnswerNotRegex:
		if _, ok := msgs[c.Message]; !ok {
			return fmt.Errorf("unknown message %q", c.Message)
		}
		if c.Pattern == "" {
			return errors.New("pattern is required")
		}
		re, err := regexp.Compile(c.Pattern)
		if err != nil {
			return err
		}
		c.re = re
	case checkScript:
		if !judgeScriptName.MatchString(c.Script) {
			return fmt.Errorf("script %q must name a file in workloads/checks", c.Script)
		}
		if _, err := judgeScripts.ReadFile("workloads/checks/" + c.Script); err != nil {
			return fmt.Errorf("no judge script %q in workloads/checks", c.Script)
		}
		if c.TimeoutS < 0 || c.TimeoutS > 120 {
			return errors.New("timeout_s must be 0-120")
		}
	case checkFileRecolored:
		if !cleanRelative(c.Path) {
			return fmt.Errorf("path %q must be a clean relative path", c.Path)
		}
		if _, ok := colourFamilies[c.From]; !ok {
			return fmt.Errorf("from %q is not a colour family", c.From)
		}
		if _, ok := colourFamilies[c.To]; !ok || c.To == c.From {
			return fmt.Errorf("to %q must be another colour family", c.To)
		}
	}
	return nil
}

func (c Check) judge(ev evidence) (bool, string) {
	switch c.Type {
	case checkAnswerRegex, checkAnswerNotRegex:
		answer, ok := ev.answers[c.Message]
		if !ok || strings.TrimSpace(answer) == "" {
			return false, "no reply yet"
		}
		found := c.re.FindString(answer)
		if c.Type == checkAnswerNotRegex {
			if found == "" && !c.re.MatchString(answer) {
				return true, ""
			}
			return false, fmt.Sprintf("the reply says %q", clip(found, 80))
		}
		if c.re.MatchString(answer) {
			return true, ""
		}
		return false, "the reply does not match"
	case checkScript:
		return runJudgeScript(ev.workspace, c.Script, c.Args, time.Duration(c.TimeoutS)*time.Second)
	}
	return recolored(ev.historyFiles, ev.workspace, c.Path, c.From, c.To)
}

// runJudgeScript runs one of the embedded judge programs in the workspace.
// It passes on exit 0; otherwise what the program printed is the reason.
//
// The program is handed to python3 on stdin, so nothing of the judge is
// written where the agent works, and python3 runs isolated (-I): no PYTHON*
// variable reaches it and neither the workspace nor the user's site directory
// is on its import path, so a json.py the agent left there is not what the
// judge imports. The judge then starts the agent's code as processes of their
// own — the same trust a command check gives it — and anything that writes
// runs in a throwaway copy: a check must leave the workspace as it found it.
func runJudgeScript(root, name string, args []string, timeout time.Duration) (bool, string) {
	if root == "" {
		return false, "workspace unknown"
	}
	src, err := judgeScripts.ReadFile("workloads/checks/" + name)
	if err != nil {
		return false, "judge script: " + err.Error()
	}
	if timeout == 0 {
		timeout = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "python3", append([]string{"-I", "-"}, args...)...)
	cmd.Dir = root
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + root, "LANG=C.UTF-8"}
	cmd.Stdin = bytes.NewReader(src)
	var out bytes.Buffer
	cmd.Stdout = &limitedWriter{w: &out, n: 64 << 10}
	cmd.Stderr = cmd.Stdout
	// A process the agent's code left behind may hold the pipe open after the
	// judge is gone; do not wait for it.
	cmd.WaitDelay = 2 * time.Second
	if err := cmd.Run(); err != nil {
		reason := strings.Join(strings.Fields(out.String()), " ")
		if ctx.Err() != nil {
			reason = fmt.Sprintf("the judge did not finish in %s; %s", timeout, reason)
		} else if reason == "" {
			reason = err.Error()
		}
		return false, clipDetail(reason)
	}
	return true, ""
}

// checksVersion is the revision of the workload's checks, 1 when not stated.
func (w *Workload) checksVersion() int {
	return max(w.ChecksVersion, 1)
}

// needsHistoryFiles lists the workspace files some check compares with their
// state at the end of the history conversations.
func (w *Workload) needsHistoryFiles() []string {
	var paths []string
	for _, t := range w.Tasks {
		for _, c := range t.Checks {
			if c.Type == checkFileRecolored {
				paths = append(paths, c.Path)
			}
		}
	}
	return paths
}

// keepHistoryFiles copies those files out of the workspace once the history
// conversations are over, before the measured messages can change them. The
// copies live outside the workspace: an agent must not be able to edit what
// its work is compared with. A file the history conversations did not make is
// simply absent, and the check that wanted it says so.
func keepHistoryFiles(w *Workload, workspace, dst string) error {
	for _, rel := range w.needsHistoryFiles() {
		data, err := readWorkspaceFile(workspace, rel)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return fmt.Errorf("%s: %w", rel, err)
		}
		target := filepath.Join(dst, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(target, data, 0o644); err != nil {
			return err
		}
	}
	return nil
}
