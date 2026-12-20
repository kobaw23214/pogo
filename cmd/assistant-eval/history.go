package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// A history workload measures questions about the past (what did I do, when,
// what was in it). Its earlier conversations are produced by the model under
// test, through the same API a user's conversations go through, and then
// moved back in time while the server is stopped: record times shift by one
// offset per conversation, so their order and spacing stay as recorded, and
// the file's modification time — what Pogo reports as "last active" — moves
// with them. The session index is dropped so the next listing rebuilds it.

var datePlaceholder = regexp.MustCompile(`\{\{(date|md):([a-z0-9][a-z0-9_-]{0,40})\}\}`)

// historyStart is when a history conversation is dated to begin.
func historyStart(h HistoryConversation, now time.Time) time.Time {
	day := now.In(time.Local).AddDate(0, 0, -h.DaysAgo)
	return time.Date(day.Year(), day.Month(), day.Day(), h.Hour, 0, 0, 0, time.Local)
}

// expandDates replaces {{date:ID}} and {{md:ID}} with the day history
// conversation ID is dated to.
func expandDates(text string, history []HistoryConversation, now time.Time) string {
	byID := map[string]HistoryConversation{}
	for _, h := range history {
		byID[h.ID] = h
	}
	return datePlaceholder.ReplaceAllStringFunc(text, func(ref string) string {
		m := datePlaceholder.FindStringSubmatch(ref)
		h, ok := byID[m[2]]
		if !ok {
			return ref
		}
		t := historyStart(h, now)
		if m[1] == "md" {
			return fmt.Sprintf("%d月%d日", int(t.Month()), t.Day())
		}
		return t.Format("2006-01-02")
	})
}

// createAgent is the Studio Agent every target talks to. Tools are omitted on
// purpose: an omitted selection inherits the full built-in set.
type catalogSkill struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

func createAgent(ctx context.Context, c *client, w *Workload, model string) (string, error) {
	var agent struct {
		ID string `json:"id"`
	}
	// Skills are selected by catalog id; the workload names them.
	skills := []string{}
	if len(w.Agent.Skills) > 0 {
		var catalog struct {
			Skills []catalogSkill `json:"skills"`
		}
		if err := c.do(ctx, http.MethodGet, "/api/manage/capabilities", nil, &catalog); err != nil {
			return "", fmt.Errorf("skill catalog: %w", err)
		}
		for _, name := range w.Agent.Skills {
			i := slices.IndexFunc(catalog.Skills, func(s catalogSkill) bool { return s.Name == name })
			if i < 0 {
				return "", fmt.Errorf("the server has no Skill %q", name)
			}
			skills = append(skills, catalog.Skills[i].ID)
		}
	}
	body := agentBody(w.Agent, model, skills)
	if len(w.Agent.Tools) > 0 {
		selection, err := agentTools(ctx, c, w.Agent.Tools)
		if err != nil {
			return "", err
		}
		body["tools"] = selection
	}
	if len(w.Pages) > 0 {
		// The page fixture is the one MCP server of the run (pages.go).
		body["mcp_servers"] = []string{pagesServer}
	}
	if err := c.do(ctx, http.MethodPost, "/api/manage/agents", body, &agent); err != nil {
		return "", fmt.Errorf("create agent: %w", err)
	}
	return agent.ID, nil
}

// agentBody is the definition the eval creates its Agent from. The two
// switches are sent only when they are on: a definition is decoded strictly,
// and a build from before a switch existed would turn the whole request down
// for a field it does not know, even set to false.
func agentBody(spec AgentSpec, model string, skills []string) map[string]any {
	body := map[string]any{
		"name": spec.Name, "instructions": spec.Instructions, "model": model,
		"status": "ready", "skills": skills, "mcp_servers": []string{},
	}
	if spec.Review {
		body["review"] = true
	}
	if spec.VerifyFinish {
		body["verify_finish"] = true
	}
	return body
}

// historyParallel bounds how many history conversations run at once.
const historyParallel = 3

// runHistory runs every history conversation in its own new conversation
// with the Agent and returns history id -> session id. Each message waits for
// the previous reply and an idle conversation, the way a person types — and,
// with extraction on (distill, nil otherwise), for the memory pass of the run
// that answered it: the next message, and the server's stop after the last,
// must not overtake what that run left in memory.
func runHistory(ctx context.Context, c *client, root, agentID string, history []HistoryConversation, timeout time.Duration, distill *distillWatch) (map[string]string, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	sids := map[string]string{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	errs := make(chan error, len(history))
	slots := make(chan struct{}, historyParallel)
	for _, h := range history {
		var conv struct {
			ID string `json:"id"`
		}
		if err := c.do(ctx, http.MethodPost, "/api/apps/"+agentID+"/sessions", map[string]any{"approval_mode": "auto"}, &conv); err != nil {
			return nil, fmt.Errorf("history %s: create conversation: %w", h.ID, err)
		}
		mu.Lock()
		sids[h.ID] = conv.ID
		mu.Unlock()
		wg.Add(1)
		go func(h HistoryConversation, sid string) {
			defer wg.Done()
			slots <- struct{}{}
			defer func() { <-slots }()
			st := newStudioTarget(c, root)
			st.sid, st.agentID, st.ws = sid, agentID, filepath.Join(root, "agents", agentID)
			watchCtx, stopWatch := context.WithCancel(ctx)
			defer stopWatch()
			go st.watch(watchCtx)
			for i, text := range h.Messages {
				m := Msg{ID: fmt.Sprintf("%s-%d", h.ID, i+1), Kind: kindNew, Text: text}
				if err := st.send(ctx, m); err != nil {
					errs <- fmt.Errorf("history %s: send: %w", h.ID, err)
					return
				}
				settled := 0
				for settled < 2 {
					select {
					case <-ctx.Done():
						errs <- fmt.Errorf("history %s: %w", h.ID, ctx.Err())
						return
					case <-time.After(time.Second):
					}
					obs, err := st.poll(ctx)
					if err != nil {
						errs <- fmt.Errorf("history %s: poll: %w", h.ID, err)
						return
					}
					if obs.idle && obs.firstReply[m.ID] != 0 {
						settled++
					} else {
						settled = 0
					}
					if settled == 2 {
						distill.wait(ctx, sid, max(i+1, len(obs.runs)))
					}
				}
			}
		}(h, conv.ID)
	}
	wg.Wait()
	close(errs)
	if err := <-errs; err != nil {
		return sids, err
	}
	return sids, nil
}

// redatedID gives a session id the creation second it would have had: ids
// open with it (UTC), and a past conversation whose id still said today would
// contradict its own times — a model reading the id would date it wrongly.
func redatedID(sid string, start time.Time) string {
	_, rest, ok := strings.Cut(sid, "-")
	if !ok {
		return sid
	}
	return start.UTC().Format("20060102T150405Z") + "-" + rest
}

// redated is where backdateHistory moved one conversation: its new id, and by
// how many milliseconds its records moved.
type redated struct {
	id    string
	shift int64
}

// backdateHistory moves each history conversation's transcript to start at
// its dated time and re-dates its id: every file named after the session is
// renamed and its Studio binding re-keyed. sids is updated in place. The
// server must be stopped. It returns what moved, by the id each conversation
// had, for what else names a conversation or carries its times (redateNotes).
func backdateHistory(sessionsDir string, history []HistoryConversation, sids map[string]string, now time.Time) (map[string]redated, error) {
	moved := map[string]redated{}
	fail := func(err error) (map[string]redated, error) { return nil, err }
	renames := map[string]string{}
	for _, h := range history {
		sid := sids[h.ID]
		if sid == "" {
			return fail(fmt.Errorf("history %s has no conversation", h.ID))
		}
		path := filepath.Join(sessionsDir, sid+".jsonl")
		data, err := os.ReadFile(path)
		if err != nil {
			return fail(err)
		}
		lines := bytes.Split(bytes.TrimRight(data, "\n"), []byte("\n"))
		records := make([]map[string]json.RawMessage, len(lines))
		first, last := int64(-1), int64(0)
		for i, line := range lines {
			if err := json.Unmarshal(line, &records[i]); err != nil {
				return fail(fmt.Errorf("history %s: line %d: %w", h.ID, i+1, err))
			}
			if raw, ok := records[i]["time"]; ok {
				ts, err := strconv.ParseInt(string(raw), 10, 64)
				if err != nil {
					return fail(fmt.Errorf("history %s: line %d time: %w", h.ID, i+1, err))
				}
				if first < 0 {
					first = ts
				}
			}
		}
		if first < 0 {
			return fail(fmt.Errorf("history %s: no timed records", h.ID))
		}
		shift := historyStart(h, now).UnixMilli() - first
		var out bytes.Buffer
		for _, r := range records {
			if raw, ok := r["time"]; ok {
				ts, _ := strconv.ParseInt(string(raw), 10, 64)
				ts += shift
				r["time"] = json.RawMessage(strconv.FormatInt(ts, 10))
				last = max(last, ts)
			}
			line, err := json.Marshal(r)
			if err != nil {
				return fail(err)
			}
			out.Write(line)
			out.WriteByte('\n')
		}
		if err := os.WriteFile(path, out.Bytes(), 0o600); err != nil {
			return fail(err)
		}
		at := time.UnixMilli(last)
		if err := os.Chtimes(path, at, at); err != nil {
			return fail(err)
		}
		if next := redatedID(sid, historyStart(h, now)); next != sid {
			entries, err := os.ReadDir(sessionsDir)
			if err != nil {
				return fail(err)
			}
			for _, e := range entries {
				if name := e.Name(); strings.HasPrefix(name, sid+".") {
					if err := os.Rename(filepath.Join(sessionsDir, name), filepath.Join(sessionsDir, next+strings.TrimPrefix(name, sid))); err != nil {
						return fail(err)
					}
				}
			}
			renames[sid] = next
			sids[h.ID] = next
		}
		moved[sid] = redated{id: sids[h.ID], shift: shift}
	}
	if err := rekeyBindings(filepath.Join(sessionsDir, "agent-studio.json"), renames); err != nil {
		return fail(err)
	}
	for _, name := range []string{"index.db", "index.db-wal", "index.db-shm"} {
		if err := os.Remove(filepath.Join(sessionsDir, name)); err != nil && !os.IsNotExist(err) {
			return fail(err)
		}
	}
	return moved, nil
}

// redateNotes follows backdateHistory into a memory directory. A note the
// automatic distiller wrote after a history conversation's run names that
// conversation (source_session) and carries the time it was written. With the
// conversation moved back and its id re-dated, the note would name a
// conversation that is gone and be days younger than the run it was written
// after — and the server reads both: a note written after outside content is
// continued only by its own conversation, consolidation checks it beside that
// conversation in the part it was written in, and every conversation is shown
// how old each note is. So the note is re-keyed, and its dates and the file's
// move by as much as the conversation did.
//
// The notes are edited as text, front matter only: the harness drives builds
// of any age and does not link the server's own note format. A note that
// names no moved conversation is left as it is; earlier versions (.history)
// are not looked at.
func redateNotes(dir string, moved map[string]redated) error {
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) || len(moved) == 0 {
		return nil
	}
	if err != nil {
		return err
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") {
			continue
		}
		path := filepath.Join(dir, e.Name())
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		head, body, ok := strings.Cut(strings.TrimPrefix(string(raw), "---\n"), "\n---\n")
		if !ok || !strings.HasPrefix(string(raw), "---\n") {
			continue
		}
		lines := strings.Split(head, "\n")
		var to redated
		for _, line := range lines {
			if id, found := strings.CutPrefix(line, "source_session:"); found {
				to = moved[strings.TrimSpace(id)]
			}
		}
		if to.id == "" {
			continue
		}
		var at time.Time
		for i, line := range lines {
			key, value, _ := strings.Cut(line, ":")
			value = strings.TrimSpace(value)
			switch key {
			case "source_session":
				lines[i] = "source_session: " + to.id
			case "modified", "created":
				layout := time.RFC3339
				if key == "modified" {
					layout = time.RFC3339Nano
				}
				t, err := time.Parse(time.RFC3339, value)
				if err != nil {
					continue
				}
				t = t.Add(time.Duration(to.shift) * time.Millisecond).UTC()
				lines[i] = key + ": " + t.Format(layout)
				if key == "modified" {
					at = t
				}
			}
		}
		if err := os.WriteFile(path, []byte("---\n"+strings.Join(lines, "\n")+"\n---\n"+body), 0o600); err != nil {
			return err
		}
		if !at.IsZero() {
			if err := os.Chtimes(path, at, at); err != nil {
				return err
			}
		}
	}
	return nil
}

// rekeyBindings moves Studio bindings to renamed session ids. A registry
// without bindings (no history yet) is left alone.
func rekeyBindings(path string, renames map[string]string) error {
	if len(renames) == 0 {
		return nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var data map[string]json.RawMessage
	if err := json.Unmarshal(raw, &data); err != nil {
		return fmt.Errorf("studio registry: %w", err)
	}
	var bindings map[string]json.RawMessage
	if err := json.Unmarshal(data["bindings"], &bindings); err != nil {
		return fmt.Errorf("studio bindings: %w", err)
	}
	for old, next := range renames {
		b, ok := bindings[old]
		if !ok {
			return fmt.Errorf("session %s has no Studio binding", old)
		}
		bindings[next] = b
		delete(bindings, old)
	}
	if data["bindings"], err = json.Marshal(bindings); err != nil {
		return err
	}
	out, err := json.Marshal(data)
	if err != nil {
		return err
	}
	return os.WriteFile(path, out, 0o600)
}
