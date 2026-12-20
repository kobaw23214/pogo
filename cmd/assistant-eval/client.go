package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// client speaks the public Web API — the same routes the browser uses — so the
// eval exercises the product path (Studio binding, inbox, approvals, subagent
// background tasks) rather than an in-process shortcut.
type client struct {
	base, token string
	http        *http.Client
}

func newClient(base, token string) *client {
	return &client{base: strings.TrimRight(base, "/"), token: token, http: &http.Client{Timeout: 30 * time.Second}}
}

func (c *client) do(ctx context.Context, method, path string, body, out any) error {
	var rd io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, rd)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("%s %s: %d %s", method, path, resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			return fmt.Errorf("%s %s: decode: %w", method, path, err)
		}
	}
	return nil
}

func (c *client) control(ctx context.Context, sid string, body map[string]any) error {
	return c.do(ctx, http.MethodPost, "/api/sessions/"+sid+"/control", body, nil)
}

// Snapshot is the subset of web.Snapshot the eval reads. Decoding a subset
// keeps the command independent of fields it does not use.
type snapshot struct {
	Inbox    []inboxItem   `json:"inbox"`
	Messages []wireMessage `json:"messages"`
	// Results holds every tool call's result by call id. The messages keep
	// the calls and not the results (web/hub.go folds them out).
	Results       map[string]toolResult `json:"results"`
	Live          liveState             `json:"live"`
	Run           runInfo               `json:"run"`
	Usage         usage                 `json:"usage"`
	BgTasks       []bgTask              `json:"bg_tasks"`
	ShellTasks    []bgTask              `json:"shell_tasks"` // background Bash jobs; status "running" while alive
	ContextTokens int64                 `json:"context_tokens"`
	// Goal is the conversation's goal, when it has one (goals.go).
	Goal *goalState `json:"goal,omitempty"`
}

type inboxItem struct {
	ID       string `json:"id"`
	Mode     string `json:"mode"`
	Status   string `json:"status"`
	Revision int    `json:"revision"`
	Note     string `json:"note,omitempty"`
}

type wireMessage struct {
	ID      string      `json:"id"`
	Role    string      `json:"role"`
	Content []wireBlock `json:"content"`
	InboxID string      `json:"inbox_id,omitempty"`
	RunID   string      `json:"run_id,omitempty"`
	TS      int64       `json:"ts,omitempty"`
}

type wireBlock struct {
	Type string `json:"type"`
	Text string `json:"text,omitempty"`
	// A tool call's id and tool, which the plan checks read (plan.go).
	ID   string `json:"id,omitempty"`
	Name string `json:"name,omitempty"`
}

// toolResult is one call's result as a snapshot carries it.
type toolResult struct {
	IsError bool            `json:"is_error,omitempty"`
	Details json.RawMessage `json:"details,omitempty"`
}

// transcript is a conversation as the plan checks read it: the messages, and
// the results of the calls in them.
type transcript struct {
	msgs    []wireMessage
	results map[string]toolResult
}

func (m wireMessage) text() string {
	var b strings.Builder
	for _, blk := range m.Content {
		if blk.Type == "text" && blk.Text != "" {
			if b.Len() > 0 {
				b.WriteString("\n")
			}
			b.WriteString(blk.Text)
		}
	}
	return b.String()
}

type liveState struct {
	PendingGates      []pendingGate      `json:"pending_gates"`
	PendingUserInputs []pendingUserInput `json:"pending_user_inputs"`
}

type pendingGate struct {
	GateID string `json:"gate_id"`
	Tool   string `json:"tool"`
}

type pendingUserInput struct {
	RequestID string `json:"request_id"`
	Revision  int    `json:"revision"`
	Questions []struct {
		ID      string `json:"id"`
		Options []struct {
			Label string `json:"label"`
		} `json:"options"`
	} `json:"questions"`
	// Plan is set when the question is the decision on a submitted plan.
	Plan *struct {
		Plan string `json:"plan"`
	} `json:"plan,omitempty"`
}

type runInfo struct {
	Active    bool   `json:"active"`
	RunID     string `json:"run_id,omitempty"`
	EndReason string `json:"end_reason,omitempty"`
	Error     string `json:"error,omitempty"`
}

type usage struct {
	Input     int64 `json:"input"`
	Output    int64 `json:"output"`
	CacheRead int64 `json:"cache_read,omitempty"`
	Reasoning int64 `json:"reasoning,omitempty"`
}

type bgTask struct {
	TaskID string `json:"task_id"`
	Status string `json:"status"`
}

// stream follows the session's SSE feed (id/event/data frames) from sequence
// from, calling fn for each event until the context ends or the feed drops.
// It returns the last sequence seen so a caller can resume.
func (c *client) stream(ctx context.Context, sid string, from int64, fn func(event string, data []byte)) (int64, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("%s/api/sessions/%s/stream?from=%d", c.base, sid, from), nil)
	if err != nil {
		return from, err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	resp, err := (&http.Client{}).Do(req)
	if err != nil {
		return from, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return from, fmt.Errorf("stream: %d", resp.StatusCode)
	}
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 0, 64<<10), 16<<20)
	var event string
	var data []byte
	for sc.Scan() {
		line := sc.Text()
		switch {
		case line == "":
			if event != "" {
				fn(event, data)
			}
			event, data = "", nil
		case strings.HasPrefix(line, "id: "):
			if n, err := strconv.ParseInt(strings.TrimPrefix(line, "id: "), 10, 64); err == nil {
				from = n + 1
			}
		case strings.HasPrefix(line, "event: "):
			event = strings.TrimPrefix(line, "event: ")
		case strings.HasPrefix(line, "data: "):
			data = append(data, strings.TrimPrefix(line, "data: ")...)
		}
	}
	return from, sc.Err()
}

func (c *client) snapshot(ctx context.Context, sid string) (snapshot, error) {
	var out struct {
		Snapshot snapshot `json:"snapshot"`
	}
	err := c.do(ctx, http.MethodGet, "/api/sessions/"+sid, nil, &out)
	return out.Snapshot, err
}
