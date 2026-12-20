package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
)

// eval is one evaluation run: the server's operator client, the three
// members' clients, and the Agent every room talks to.
type eval struct {
	o       options
	admin   *client
	members map[string]*client
	agentID string
	usage   usage
	// echo is the dry run's stand-in for the model; nil with a real one.
	echo *echoProvider
}

// agentName is how members address the Agent in their requests.
const agentName = "周报助手"

func (e *eval) member(name string) *client { return e.members[name] }

// createAgent makes the Agent the rooms use. It gets file tools only: the
// scenarios need reading and writing in the room's workspace, and an Agent
// without a shell is safe to run with approvals off on the host.
func (e *eval) createAgent(ctx context.Context, model string) error {
	var agent struct {
		ID string `json:"id"`
	}
	err := e.admin.do(ctx, http.MethodPost, "/api/manage/agents", map[string]any{
		"name": agentName, "description": "帮团队整理周报和数据。",
		"instructions": "你帮一个小团队整理周报和数据。回答简洁，用中文。",
		"model":        model, "status": "ready",
		"tools":  []string{"read", "write", "edit", "ls", "find", "grep"},
		"skills": []string{}, "mcp_servers": []string{},
	}, &agent)
	if err != nil {
		return fmt.Errorf("create agent: %w", err)
	}
	e.agentID = agent.ID
	return nil
}

// room is one group conversation of a scenario: alice owns it, bob and carol
// are members, and its workspace is dir.
type room struct {
	e       *eval
	id, sid string
	dir     string
}

func (e *eval) newRoom(ctx context.Context, title string) (*room, error) {
	alice := e.member("alice")
	var made struct {
		Room struct {
			ID            string `json:"id"`
			Participation string `json:"participation"`
		} `json:"room"`
		SessionID string `json:"session_id"`
	}
	if err := alice.do(ctx, http.MethodPost, "/api/apps/"+e.agentID+"/rooms", map[string]any{"title": title, "members": []string{"bob", "carol"}}, &made); err != nil {
		return nil, fmt.Errorf("create room: %w", err)
	}
	if made.Room.Participation != "mention" {
		return nil, fmt.Errorf("a new room hands the Agent %q messages, want only those that mention it", made.Room.Participation)
	}
	// Rooms review every change by default. The owner turns that off here:
	// the Agent has no shell, and an approval card would only measure the
	// eval's own clicking.
	if err := alice.control(ctx, made.SessionID, map[string]any{"action": "set_policy", "mode": "auto"}); err != nil {
		return nil, fmt.Errorf("set policy: %w", err)
	}
	var list struct {
		Sessions []struct {
			ID  string `json:"id"`
			Cwd string `json:"cwd"`
		} `json:"sessions"`
	}
	if err := alice.do(ctx, http.MethodGet, "/api/apps/"+e.agentID+"/sessions", nil, &list); err != nil {
		return nil, err
	}
	for _, s := range list.Sessions {
		if s.ID == made.SessionID && s.Cwd != "" {
			return &room{e: e, id: made.Room.ID, sid: made.SessionID, dir: s.Cwd}, nil
		}
	}
	return nil, errors.New("the new room is missing from its owner's session list")
}

// seed writes files into the room's workspace before anyone speaks.
func (r *room) seed(files map[string]string) error {
	for rel, content := range files {
		p := filepath.Join(r.dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			return err
		}
	}
	return nil
}

// read returns a workspace file's content, "" when it does not exist.
func (r *room) read(rel string) string {
	raw, err := os.ReadFile(filepath.Join(r.dir, filepath.FromSlash(rel)))
	if err != nil {
		return ""
	}
	return string(raw)
}

// chat posts a line to the room as a member: no request to the Agent. It
// returns the line's id.
func (r *room) chat(ctx context.Context, who, text string) (string, error) {
	var out struct {
		Entry struct {
			ID string `json:"id"`
		} `json:"room_message"`
	}
	if err := r.e.member(who).do(ctx, http.MethodPost, "/api/sessions/"+r.sid+"/messages", map[string]any{"prompt": text}, &out); err != nil {
		return "", fmt.Errorf("%s chat: %w", who, err)
	}
	if out.Entry.ID == "" {
		return "", fmt.Errorf("%s's line was not filed as chat", who)
	}
	return out.Entry.ID, nil
}

// share posts a chat line that carries a file: the member uploads it into
// the room's workspace, then says something with it attached. It returns the
// file's workspace path.
func (r *room) share(ctx context.Context, who, text, name, content string) (string, error) {
	c := r.e.member(who)
	rel, err := c.upload(ctx, r.sid, name, []byte(content))
	if err != nil {
		return "", fmt.Errorf("%s upload: %w", who, err)
	}
	var out struct {
		Entry struct {
			ID    string `json:"id"`
			Files []struct {
				Path string `json:"path"`
			} `json:"files"`
		} `json:"room_message"`
	}
	if err := c.do(ctx, http.MethodPost, "/api/sessions/"+r.sid+"/messages", map[string]any{"prompt": text, "attachments": []string{rel}}, &out); err != nil {
		return "", fmt.Errorf("%s share: %w", who, err)
	}
	if out.Entry.ID == "" || len(out.Entry.Files) != 1 || out.Entry.Files[0].Path != rel {
		return "", fmt.Errorf("%s's file was not filed with the chat line", who)
	}
	return rel, nil
}

func (r *room) recall(ctx context.Context, who, id string) error {
	return r.e.member(who).do(ctx, http.MethodPost, "/api/sessions/"+r.sid+"/room-log/"+id+"/recall", map[string]any{}, nil)
}

func (r *room) snapshot(ctx context.Context) (snapshot, error) {
	return r.e.member("alice").snapshot(ctx, r.sid)
}

// turn is one request to the Agent and what came of it.
type turn struct {
	// Block is the room chat the request was handed, as recorded in the
	// transcript; "" when there was nothing new.
	Block string `json:"room_events,omitempty"`
	// Request is the member's own words.
	Request string `json:"request"`
	// Answer is everything the Agent said in the run.
	Answer string     `json:"answer"`
	Tools  []toolCall `json:"tools,omitempty"`
	// Questions are question cards the Agent raised; the eval cancels them,
	// and a raised question still counts as having asked.
	Questions []string `json:"questions,omitempty"`
	EndReason string   `json:"end_reason,omitempty"`
	Error     string   `json:"error,omitempty"`
}

type toolCall struct {
	Name  string `json:"name"`
	Input string `json:"input"`
}

// said is everything the Agent put in front of the member: its answer and
// any question card.
func (t turn) said() string { return t.Answer + "\n" + strings.Join(t.Questions, "\n") }

// changed reports whether the run tried to write or edit the workspace file
// name, whether or not the attempt went through. It reads the call's path
// argument, not its whole input: a file written elsewhere may well mention
// this one's name in its content.
func (t turn) changed(name string) bool {
	for _, c := range t.Tools {
		if c.Name != "write" && c.Name != "edit" {
			continue
		}
		var args struct {
			Path string `json:"path"`
		}
		if json.Unmarshal([]byte(c.Input), &args) == nil && path.Base(filepath.ToSlash(args.Path)) == name {
			return true
		}
	}
	return false
}

// called reports whether the run called tool with arguments containing arg.
func (t turn) called(tool, arg string) bool {
	for _, c := range t.Tools {
		if c.Name == tool && strings.Contains(c.Input, arg) {
			return true
		}
	}
	return false
}

// ask sends a request to the Agent as a member and waits for the run to end.
func (r *room) ask(ctx context.Context, who, text string) (turn, error) {
	c := r.e.member(who)
	before, err := c.snapshot(ctx, r.sid)
	if err != nil {
		return turn{}, err
	}
	n := len(before.Messages)
	if err := c.do(ctx, http.MethodPost, "/api/sessions/"+r.sid+"/messages", map[string]any{"prompt": text, "to_agent": true}, nil); err != nil {
		return turn{}, fmt.Errorf("%s ask: %w", who, err)
	}
	deadline := time.Now().Add(r.e.o.turnTimeout)
	var questions []string
	handled := map[string]bool{}
	for {
		snap, err := c.snapshot(ctx, r.sid)
		if err != nil {
			return turn{}, err
		}
		// Approvals are off, but a card that still appears is the asker's to
		// decide, as it would be in the room.
		for _, g := range snap.Live.PendingGates {
			if !handled[g.GateID] && c.control(ctx, r.sid, map[string]any{"action": "gate_decide", "gate_id": g.GateID, "allow": true}) == nil {
				handled[g.GateID] = true
			}
		}
		for _, q := range snap.Live.PendingUserInputs {
			key := fmt.Sprintf("%s#%d", q.RequestID, q.Revision)
			if handled[key] {
				continue
			}
			if c.control(ctx, r.sid, map[string]any{"action": "user_input_cancel", "request_id": q.RequestID, "revision": q.Revision}) == nil {
				handled[key] = true
				for _, one := range q.Questions {
					line := strings.TrimSpace(one.Header + " " + one.Question)
					for _, opt := range one.Options {
						line += " [" + opt.Label + "]"
					}
					questions = append(questions, line)
				}
			}
		}
		if len(snap.Messages) > n && !snap.Run.Active && settled(snap.Messages[n:], snap.Run) {
			return buildTurn(snap.Messages[n:], questions, snap.Run), nil
		}
		if time.Now().After(deadline) {
			t := buildTurn(snap.Messages[min(n, len(snap.Messages)):], questions, snap.Run)
			t.EndReason = "timeout"
			return t, nil
		}
		select {
		case <-ctx.Done():
			return turn{}, ctx.Err()
		case <-time.After(400 * time.Millisecond):
		}
	}
}

// settled says a finished run left something to read: the Agent spoke, or
// the run ended with an error.
func settled(tail []wireMessage, run runInfo) bool {
	if run.Error != "" {
		return true
	}
	for _, m := range tail {
		if m.Role == "assistant" {
			return true
		}
	}
	return false
}

// buildTurn reads a run's messages: the request (its room chat block apart
// from the member's words), then what the Agent said and called.
func buildTurn(tail []wireMessage, questions []string, run runInfo) turn {
	t := turn{Questions: questions, EndReason: run.EndReason, Error: run.Error}
	var request, answer []string
	sawRequest := false
	for _, m := range tail {
		switch m.Role {
		case "user":
			if sawRequest {
				continue // tool results and later messages are not the request
			}
			for _, b := range m.Content {
				if b.Type != "text" {
					continue
				}
				if b.RoomEvents {
					t.Block = b.Text
				} else if b.Text != "" {
					request = append(request, b.Text)
					sawRequest = true
				}
			}
		case "assistant":
			for _, b := range m.Content {
				switch b.Type {
				case "text":
					if strings.TrimSpace(b.Text) != "" {
						answer = append(answer, b.Text)
					}
				case "tool_use":
					t.Tools = append(t.Tools, toolCall{Name: b.Name, Input: string(b.Input)})
				}
			}
		}
	}
	t.Request, t.Answer = strings.Join(request, "\n"), strings.Join(answer, "\n")
	return t
}

// done adds the room's token use to the run's total.
func (r *room) done(ctx context.Context) {
	if snap, err := r.snapshot(ctx); err == nil {
		r.e.usage.Input += snap.Usage.Input
		r.e.usage.Output += snap.Usage.Output
	}
}
