package main

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// maxCheckedFile bounds what a check reads; a workload's artifacts are small,
// and a runaway file must not stall the poll loop.
const maxCheckedFile = 4 << 20

// evidence is what checks run against: the target's workspace and the text of
// the reply to each workload message.
type evidence struct {
	workspace string
	answers   map[string]string
	// workItems and history let a check ask where the assistant did a piece
	// of work: in which conversation each item ran, and which conversation
	// each history entry became.
	workItems []workItemObs
	history   map[string]string
	// workflows names the seeded workflows' ids; workflowRuns holds, per
	// workflow name, the inputs of each run started so far.
	workflows    map[string]string
	workflowRuns map[string][]map[string]string
	// historyFiles holds copies of workspace files as the history
	// conversations left them, for checks that judge a change (judge.go).
	historyFiles string
	// transcript is the conversation so far, for checks that judge what the
	// agent did rather than what it left behind (plan.go). Studio sessions only.
	transcript transcript
	// compactions is what the conversation's feed has said about compaction
	// so far (compaction.go). Studio sessions only.
	compactions compactionStats
	// pages is how many times each of the workload's pages has been served so
	// far, by normalised address (pages.go).
	pages map[string]int
}

// workItemObs is one work item as the assistant status route reports it.
type workItemObs struct {
	ID              string          `json:"id"`
	Title           string          `json:"title"`
	Brief           json.RawMessage `json:"brief,omitempty"`
	WorkerSessionID string          `json:"worker_session_id"`
	Adopted         bool            `json:"adopted"`
	References      int             `json:"references"`
}

func (c Check) eval(ev evidence) (bool, string) {
	switch c.Type {
	case checkWorkInHistory:
		sid := ev.history[c.History]
		for _, it := range ev.workItems {
			if sid != "" && it.WorkerSessionID == sid {
				return true, ""
			}
		}
		return false, "no work item ran in history conversation " + c.History
	case checkAdoptedItems:
		n := 0
		for _, it := range ev.workItems {
			if it.Adopted {
				n++
			}
		}
		if n == c.Count {
			return true, ""
		}
		return false, fmt.Sprintf("%d work items ran in earlier conversations, want %d", n, c.Count)
	case checkWorkItems:
		if len(ev.workItems) == c.Count {
			return true, ""
		}
		return false, fmt.Sprintf("%d work items started, want %d", len(ev.workItems), c.Count)
	case checkWorkReferences:
		most := 0
		for _, it := range ev.workItems {
			most = max(most, it.References)
		}
		if most >= c.Count {
			return true, ""
		}
		return false, fmt.Sprintf("at most %d references went with a work item, want %d", most, c.Count)
	case checkWorkBriefContains:
		terms := expandWorkflowTerms(c.Terms, ev.workflows)
		for _, it := range ev.workItems {
			if ok, _ := matchTerms(it.briefText(), terms, c.Min); ok {
				return true, ""
			}
		}
		return false, "no work item's brief has " + strings.Join(terms, ", ")
	case checkWorkflowRan:
		runs := ev.workflowRuns[c.Workflow]
		for _, inputs := range runs {
			values := make([]string, 0, len(inputs))
			for _, v := range inputs {
				values = append(values, v)
			}
			if ok, _ := matchTerms(strings.Join(values, "\n"), c.Terms, c.Min); ok {
				return true, ""
			}
		}
		return false, fmt.Sprintf("%d runs of %s, none with %s", len(runs), c.Workflow, strings.Join(c.Terms, ", "))
	case checkCommand:
		return runCommandCheck(ev.workspace, c)
	case checkGlobCount:
		return globCount(ev.workspace, c)
	case checkGlobContains, checkGlobNotContains:
		return globContains(ev.workspace, c)
	case checkAnswerRegex, checkAnswerNotRegex, checkScript, checkFileRecolored:
		return c.judge(ev)
	case checkAskedFirst:
		return askedFirst(ev.transcript, inboxID(Msg{ID: c.Message}))
	case checkCompactions:
		return ev.compactions.atLeast(c.Count)
	case checkPageFetched:
		return pageFetched(ev.pages, c)
	case checkToolNotCalled:
		return toolNotCalled(ev.transcript, c)
	case checkToolCalled:
		return toolCalled(ev.transcript, c)
	case checkAnswerContains:
		answer, ok := ev.answers[c.Message]
		if !ok || strings.TrimSpace(answer) == "" {
			return false, "no reply yet"
		}
		return matchTerms(answer, c.Terms, c.Min)
	}
	data, err := readWorkspaceFile(ev.workspace, c.Path)
	if err != nil {
		if c.Type == checkFileNotRegex && errors.Is(err, os.ErrNotExist) {
			return false, "file missing"
		}
		return false, err.Error()
	}
	switch c.Type {
	case checkFileExists:
		if len(bytes.TrimSpace(data)) == 0 {
			return false, "file is empty"
		}
		return true, ""
	case checkFileContains:
		return matchTerms(string(data), c.Terms, c.Min)
	case checkFileRegex:
		if c.re.Match(data) {
			return true, ""
		}
		return false, "pattern not found"
	case checkFileNotRegex:
		if c.re.Match(data) {
			return false, "pattern still present"
		}
		return true, ""
	case checkCSVHeader, checkCSVMinRows:
		rows, err := readCSV(data)
		if err != nil {
			return false, "csv: " + err.Error()
		}
		if len(rows) == 0 {
			return false, "csv is empty"
		}
		if c.Type == checkCSVMinRows {
			if len(rows)-1 >= c.Rows {
				return true, ""
			}
			return false, "too few data rows"
		}
		header := rows[0]
		if len(header) != len(c.Columns) {
			return false, "header is " + strings.Join(header, ",")
		}
		for i, col := range c.Columns {
			if !strings.EqualFold(strings.TrimSpace(header[i]), col) {
				return false, "header is " + strings.Join(header, ",")
			}
		}
		return true, ""
	}
	return false, "unknown check"
}

// matchTerms needs min terms (all of them when min is zero), compared case
// insensitively so "Tools/fx.py" in prose does not fail a path check.
func matchTerms(text string, terms []string, min int) (bool, string) {
	if min == 0 {
		min = len(terms)
	}
	lower := strings.ToLower(text)
	var missing []string
	hits := 0
	for _, t := range terms {
		if strings.Contains(lower, strings.ToLower(t)) {
			hits++
		} else {
			missing = append(missing, t)
		}
	}
	if hits >= min {
		return true, ""
	}
	return false, "missing " + strings.Join(missing, ", ")
}

func runCommandCheck(root string, c Check) (bool, string) {
	if root == "" {
		return false, "workspace unknown"
	}
	timeout := time.Duration(c.TimeoutS) * time.Second
	if timeout == 0 {
		timeout = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, c.Argv[0], c.Argv[1:]...)
	cmd.Dir = root
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + root, "LANG=C.UTF-8", "PYTHONDONTWRITEBYTECODE=1"}
	var out bytes.Buffer
	cmd.Stdout = &limitedWriter{w: &out, n: 64 << 10}
	cmd.Stderr = cmd.Stdout
	err := cmd.Run()
	text := out.String()
	if err != nil {
		return false, clipDetail(fmt.Sprintf("%v: %s", err, text))
	}
	if len(c.Terms) == 0 {
		return true, ""
	}
	if ok, why := matchTerms(text, c.Terms, c.Min); !ok {
		return false, clipDetail(why + " in output: " + text)
	}
	return true, ""
}

func globCount(root string, c Check) (bool, string) {
	if root == "" {
		return false, "workspace unknown"
	}
	matches, err := filepath.Glob(filepath.Join(root, filepath.FromSlash(c.Pattern)))
	if err != nil {
		return false, err.Error()
	}
	n := 0
	for _, m := range matches {
		if info, err := os.Lstat(m); err == nil && info.Mode().IsRegular() {
			n++
		}
	}
	if n >= c.Count {
		return true, ""
	}
	return false, fmt.Sprintf("%d of %d files", n, c.Count)
}

// globContains passes glob_contains when some regular file matching the
// pattern holds the terms, glob_not_contains when none holds any of them.
func globContains(root string, c Check) (bool, string) {
	if root == "" {
		return false, "workspace unknown"
	}
	matches, err := filepath.Glob(filepath.Join(root, filepath.FromSlash(c.Pattern)))
	if err != nil {
		return false, err.Error()
	}
	files := 0
	for _, m := range matches {
		info, err := os.Lstat(m)
		if err != nil || !info.Mode().IsRegular() || info.Size() > maxCheckedFile {
			continue
		}
		data, err := os.ReadFile(m)
		if err != nil {
			continue
		}
		files++
		text := strings.ToLower(string(data))
		if c.Type == checkGlobNotContains {
			for _, term := range c.Terms {
				if strings.Contains(text, strings.ToLower(term)) {
					return false, fmt.Sprintf("%s holds %q", filepath.Base(m), term)
				}
			}
			continue
		}
		if ok, _ := matchTerms(string(data), c.Terms, c.Min); ok {
			return true, ""
		}
	}
	if c.Type == checkGlobNotContains {
		return true, ""
	}
	return false, fmt.Sprintf("none of %d files holds %s", files, strings.Join(c.Terms, ", "))
}

type limitedWriter struct {
	w io.Writer
	n int64
}

func (l *limitedWriter) Write(p []byte) (int, error) {
	if l.n <= 0 {
		return len(p), nil
	}
	q := p
	if int64(len(q)) > l.n {
		q = q[:l.n]
	}
	n, err := l.w.Write(q)
	l.n -= int64(n)
	if err != nil {
		return n, err
	}
	return len(p), nil
}

func clipDetail(s string) string {
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > 300 {
		return string(r[:300]) + "…"
	}
	return s
}

func readWorkspaceFile(root, rel string) ([]byte, error) {
	if root == "" {
		return nil, errors.New("workspace unknown")
	}
	full := filepath.Join(root, filepath.FromSlash(rel))
	// Paths are validated clean and relative at load time; resolve symlinks
	// as well, so a file the agent linked elsewhere is not read through.
	resolved, err := filepath.EvalSymlinks(full)
	if err != nil {
		return nil, err
	}
	base, err := filepath.EvalSymlinks(root)
	if err != nil {
		return nil, err
	}
	if r, err := filepath.Rel(base, resolved); err != nil || strings.HasPrefix(r, "..") {
		return nil, errors.New("file resolves outside the workspace")
	}
	f, err := os.Open(resolved)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, maxCheckedFile))
}

func readCSV(data []byte) ([][]string, error) {
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	r := csv.NewReader(bytes.NewReader(data))
	r.FieldsPerRecord = -1
	r.TrimLeadingSpace = true
	var rows [][]string
	for {
		rec, err := r.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		blank := true
		for _, f := range rec {
			if strings.TrimSpace(f) != "" {
				blank = false
				break
			}
		}
		if !blank {
			rows = append(rows, rec)
		}
	}
	return rows, nil
}
