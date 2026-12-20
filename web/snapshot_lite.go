package web

import (
	"errors"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/yosukeno/pogo/llm"
)

// Lite snapshots (docs/session-storage.md §3.1). Opening a conversation sends
// its whole transcript in one snapshot, and most of the bytes sit where nobody
// looks until they open something: thinking behind its fold and long tool
// output inside a collapsed call. A lite snapshot carries those older parts
// shortened and lists them in Clipped; the page fetches the rest from
// /api/sessions/{id}/full when one is opened.
//
// What is never shortened, so every summary drawn without opening anything
// stays exact: the latest exchange (from the last user message on), answer
// text, tool calls and their arguments, error results, the details of every
// result (diffs, counts, paths, favicons), and the text of any tool whose
// output is parsed rather than shown (todo lists, workflow and assistant
// receipts, MCP payloads, user input).
//
// Only a page that asks for it gets a lite snapshot (?view=lite). Pages that
// do not ask (an older bundle still open in a tab, the embedded view) get the
// full snapshot exactly as before.
const (
	liteThinkingOver = 2048
	liteThinkingKeep = 1024
	liteResultOver   = 4096
	liteResultKeep   = 2048
	// maxFullIDs bounds one /full request.
	maxFullIDs = 200
)

// liteResultTools are the tools whose result text is only ever displayed,
// never parsed for meaning, so a shortened copy cannot change what the page
// concludes from it.
var liteResultTools = map[string]bool{
	"read": true, "bash": true, "browser": true, "grep": true, "find": true,
	"ls": true, "web_service": true, "analyze_image": true,
}

// Clipped says what a lite snapshot shortened, with each part's full size in
// bytes, so a page knows what it has not seen and can ask for it.
type Clipped struct {
	// Results maps a call id to the byte length of its full result text.
	Results map[string]int `json:"results,omitempty"`
	// Thinking maps a message id to the byte length of its full thinking.
	Thinking map[string]int `json:"thinking,omitempty"`
}

var errTooManyIDs = errors.New("at most 200 ids per request")

func liteRequested(r *http.Request) bool { return r.URL.Query().Get("view") == "lite" }

// liteClip keeps at most keep bytes of s, cut on a rune boundary.
func liteClip(s string, keep int) string {
	if len(s) <= keep {
		return s
	}
	cut := keep
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

// liteSnapshot returns snap with the older exchanges' long thinking and long
// display-only tool output shortened. It never writes through to snap: the
// hub's messages share their content arrays with a snapshot, so a message is
// copied before any block of it changes.
func liteSnapshot(snap Snapshot) Snapshot {
	// The latest exchange starts at the last user message that opened a run;
	// a steering message only joins the run already going.
	last := -1
	for i := len(snap.Messages) - 1; i >= 0; i-- {
		if snap.Messages[i].Role == string(llm.RoleUser) && !snap.Messages[i].Steering {
			last = i
			break
		}
	}
	if last <= 0 {
		return snap
	}
	clipped := Clipped{}
	var messages []Message
	var results map[string]ToolResult
	for i := 0; i < last; i++ {
		msg := snap.Messages[i]
		var content []llm.Block
		thinking := 0
		for j, block := range msg.Content {
			switch block.Type {
			case llm.BlockThinking:
				if len(block.Text) <= liteThinkingOver {
					continue
				}
				if content == nil {
					content = append([]llm.Block(nil), msg.Content...)
				}
				thinking += len(block.Text)
				content[j].Text = liteClip(block.Text, liteThinkingKeep)
			case llm.BlockToolUse:
				result, ok := snap.Results[block.ID]
				if !ok || result.IsError || !liteResultTools[result.Name] || len(result.Text) <= liteResultOver {
					continue
				}
				if results == nil {
					results = make(map[string]ToolResult, len(snap.Results))
					for k, v := range snap.Results {
						results[k] = v
					}
					clipped.Results = map[string]int{}
				}
				clipped.Results[block.ID] = len(result.Text)
				result.Text = liteClip(result.Text, liteResultKeep)
				results[block.ID] = result
			}
		}
		if content == nil {
			continue
		}
		if messages == nil {
			messages = append([]Message(nil), snap.Messages...)
		}
		msg.Content = content
		messages[i] = msg
		if clipped.Thinking == nil {
			clipped.Thinking = map[string]int{}
		}
		clipped.Thinking[msg.ID] = thinking
	}
	if messages == nil && results == nil {
		return snap
	}
	if messages != nil {
		snap.Messages = messages
	}
	if results != nil {
		snap.Results = results
	}
	snap.Clipped = &clipped
	return snap
}

// liteEvent shortens the snapshot an event carries, when it carries one.
func liteEvent(e Event) Event {
	if e.Type == EvSnapshot && e.Snapshot != nil {
		lite := liteSnapshot(*e.Snapshot)
		e.Snapshot = &lite
	}
	return e
}

// handleSessionFull answers with the parts of a conversation a lite snapshot
// shortened: full results by call id (?calls=a,b) and full messages by id
// (?messages=m1,m2). Ids it does not know are left out of the answer.
func (s *Server) handleSessionFull(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.session(w, r)
	if !ok {
		return
	}
	calls := splitIDs(r.URL.Query().Get("calls"))
	wanted := splitIDs(r.URL.Query().Get("messages"))
	if len(calls) > maxFullIDs || len(wanted) > maxFullIDs {
		writeErr(w, http.StatusBadRequest, errTooManyIDs)
		return
	}
	snap := sess.Hub().Snapshot()
	out := struct {
		Results  map[string]ToolResult `json:"results"`
		Messages []Message             `json:"messages"`
	}{Results: map[string]ToolResult{}, Messages: []Message{}}
	for _, id := range calls {
		if result, ok := snap.Results[id]; ok {
			out.Results[id] = result
		}
	}
	if len(wanted) > 0 {
		want := make(map[string]bool, len(wanted))
		for _, id := range wanted {
			want[id] = true
		}
		for _, msg := range snap.Messages {
			if want[msg.ID] {
				out.Messages = append(out.Messages, msg)
			}
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// splitIDs reads a comma-separated id list, dropping empty and oversized ids.
func splitIDs(raw string) []string {
	if raw == "" {
		return nil
	}
	var ids []string
	for _, id := range strings.Split(raw, ",") {
		if id = strings.TrimSpace(id); id != "" && len(id) <= 200 {
			ids = append(ids, id)
		}
	}
	return ids
}
