package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"strings"
	"time"
)

// client speaks the public Web API as one account: the same routes a member's
// page uses, so the eval goes through membership checks, the room log and the
// request view rather than an in-process shortcut.
type client struct {
	base, token string
	http        *http.Client
}

func newClient(base, token string) *client {
	return &client{base: strings.TrimRight(base, "/"), token: token, http: &http.Client{Timeout: 30 * time.Second}}
}

// as is the same server reached as another account.
func (c *client) as(token string) *client { return &client{base: c.base, token: token, http: c.http} }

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

// upload puts a file into the conversation's workspace the way a member's
// composer does, and returns its workspace path.
func (c *client) upload(ctx context.Context, sid, name string, data []byte) (string, error) {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, err := mw.CreateFormFile("file", name)
	if err != nil {
		return "", err
	}
	if _, err := fw.Write(data); err != nil {
		return "", err
	}
	if err := mw.Close(); err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/api/sessions/"+sid+"/attachments", &buf)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := c.http.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var meta struct {
		Path string `json:"path"`
	}
	if resp.StatusCode/100 != 2 || json.Unmarshal(raw, &meta) != nil || meta.Path == "" {
		return "", fmt.Errorf("upload %s: %d %s", name, resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	return meta.Path, nil
}

func (c *client) control(ctx context.Context, sid string, body map[string]any) error {
	return c.do(ctx, http.MethodPost, "/api/sessions/"+sid+"/control", body, nil)
}

// snapshot is the subset of web.Snapshot the eval reads.
type snapshot struct {
	Messages []wireMessage `json:"messages"`
	Live     liveState     `json:"live"`
	Run      runInfo       `json:"run"`
	Usage    usage         `json:"usage"`
}

type wireMessage struct {
	ID      string      `json:"id"`
	Role    string      `json:"role"`
	Content []wireBlock `json:"content"`
	RunID   string      `json:"run_id,omitempty"`
}

type wireBlock struct {
	Type  string          `json:"type"`
	Text  string          `json:"text,omitempty"`
	Name  string          `json:"name,omitempty"`
	Input json.RawMessage `json:"input,omitempty"`
	// RoomEvents marks the block of room chat a request was handed.
	RoomEvents bool `json:"input_room_events,omitempty"`
}

type liveState struct {
	PendingGates      []pendingGate      `json:"pending_gates"`
	PendingUserInputs []pendingUserInput `json:"pending_user_inputs"`
}

type pendingGate struct {
	GateID string `json:"gate_id"`
}

type pendingUserInput struct {
	RequestID string `json:"request_id"`
	Revision  int    `json:"revision"`
	Questions []struct {
		Header   string `json:"header"`
		Question string `json:"question"`
		Options  []struct {
			Label string `json:"label"`
		} `json:"options"`
	} `json:"questions"`
}

type runInfo struct {
	Active    bool   `json:"active"`
	EndReason string `json:"end_reason,omitempty"`
	Error     string `json:"error,omitempty"`
}

type usage struct {
	Input  int64 `json:"input"`
	Output int64 `json:"output"`
}

func (c *client) snapshot(ctx context.Context, sid string) (snapshot, error) {
	var out struct {
		Snapshot snapshot `json:"snapshot"`
	}
	err := c.do(ctx, http.MethodGet, "/api/sessions/"+sid, nil, &out)
	return out.Snapshot, err
}
