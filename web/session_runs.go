package web

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/yosukeno/pogo/llm"
)

// The runs a hidden page asks after (ui-details 42).
//
// A tab out of sight lets go of its live streams after ten seconds
// (watchTabAway in the page), so a run that ends, or stops to ask the user
// something, while they are elsewhere would go untold until they came back —
// which is exactly when a system notification is wanted. So while its tab is
// hidden and the user has turned notifications on, the page asks this every
// fifteen seconds about the conversations that were running when they left.
//
// Read from memory only: no transcript is opened, and a conversation that is
// not loaded is left out — nothing can be running or waiting in it.

// maxRunsAsked bounds one request; a page asks after the few runs it saw going.
const maxRunsAsked = 20

type runBrief struct {
	Active bool `json:"active"`
	// RunID names the run in flight; the hub lets go of it when the run ends.
	RunID     string `json:"run_id,omitempty"`
	EndReason string `json:"end_reason,omitempty"`
	Error     string `json:"error,omitempty"`
	// Answer is the start of the last answer once the run is over, for the
	// body of a "done" notification. Lines are kept; the page picks one.
	Answer string `json:"answer,omitempty"`
	// TookMS is how long the last run took by the conversation's own clock:
	// from its prompt to its last message. The page learns of an end up to a
	// poll late, so it does not measure this itself.
	TookMS    int64           `json:"took_ms,omitempty"`
	Gates     []gateBrief     `json:"gates,omitempty"`
	Questions []questionBrief `json:"questions,omitempty"`
}

type gateBrief struct {
	GateID string `json:"gate_id"`
	Tool   string `json:"tool"`
	// Subject is what the call acts on — the command, the path, the address —
	// on one line and clipped. The rest of the arguments stay here.
	Subject string `json:"subject,omitempty"`
	// AskRule is the saved "always ask" rule that brought the card up, as
	// its label, when one did; AskGroup and AskGroupName its rule group.
	AskRule      string `json:"ask_rule,omitempty"`
	AskGroup     string `json:"ask_group,omitempty"`
	AskGroupName string `json:"ask_group_name,omitempty"`
}

type questionBrief struct {
	RequestID string `json:"request_id"`
	Question  string `json:"question,omitempty"`
}

func (s *Server) handleSessionRuns(w http.ResponseWriter, r *http.Request) {
	// A hidden page that will show a notification itself asks with notify=1
	// (agent/awayWatch.ts): the account's webhook stays quiet meanwhile.
	if r.URL.Query().Get("notify") == "1" {
		s.webhooks.sawWatcher(sessionResultOwnerKey(s.assistantOwner(r)))
	}
	runs := map[string]runBrief{}
	for _, id := range strings.Split(r.URL.Query().Get("ids"), ",") {
		id = strings.TrimSpace(id)
		if id == "" || len(runs) >= maxRunsAsked {
			continue
		}
		sess := s.mgr.loadedSession(id) // never loads one
		if sess == nil {
			continue
		}
		// Any of the caller's conversations, not only the newest the catalog
		// lists: an old one that is running again answers too.
		if !s.callerHas(r, id) {
			continue // somebody else's conversation says nothing here
		}
		runs[id] = sess.hub.runBrief()
	}
	writeJSON(w, http.StatusOK, map[string]any{"runs": runs})
}

func (h *Hub) runBrief() runBrief {
	h.mu.Lock()
	defer h.mu.Unlock()
	b := runBrief{
		Active:    h.run.Active,
		RunID:     h.run.RunID,
		EndReason: h.run.EndReason,
		Error:     clipRunes(strings.TrimSpace(h.run.Error), 300),
	}
	for _, g := range h.live.PendingGates {
		b.Gates = append(b.Gates, gateBrief{GateID: g.GateID, Tool: g.Tool, Subject: gateSubject(g.Args), AskRule: g.AskRule, AskGroup: g.AskGroup, AskGroupName: g.AskGroupName})
	}
	for _, in := range h.live.PendingUserInputs {
		q := questionBrief{RequestID: in.RequestID}
		if len(in.Questions) > 0 {
			q.Question = clipRunes(oneLine(in.Questions[0].Question), 200)
		}
		b.Questions = append(b.Questions, q)
	}
	if !b.Active {
		b.Answer, b.TookMS = lastRun(h.msgs)
	}
	return b
}

// gateSubject is what an approval is about, from the call's arguments.
func gateSubject(args json.RawMessage) string {
	var fields map[string]any
	if len(args) == 0 || json.Unmarshal(args, &fields) != nil {
		return ""
	}
	for _, key := range []string{"command", "path", "file_path", "url", "query"} {
		if v, ok := fields[key].(string); ok && strings.TrimSpace(v) != "" {
			return clipRunes(oneLine(v), 160)
		}
	}
	return ""
}

// lastRun is the start of the last run's answer — the newest assistant text
// after the last prompt — and how long the run took, from that prompt to the
// last message. A run that ended without saying anything has no answer,
// rather than an older run's; a length that cannot be told is 0.
func lastRun(msgs []Message) (answer string, tookMS int64) {
	var last int64
	for i := len(msgs) - 1; i >= 0; i-- {
		m := msgs[i]
		if last == 0 {
			last = m.TS
		}
		var text strings.Builder
		for _, b := range m.Content {
			if b.Type == llm.BlockText {
				text.WriteString(b.Text)
				text.WriteString("\n")
			}
		}
		t := strings.TrimSpace(text.String())
		switch {
		case m.Role == "assistant" && t != "" && answer == "":
			answer = clipRunes(t, 400)
		case m.Role == "user" && t != "":
			if m.TS > 0 && last > m.TS {
				tookMS = last - m.TS
			}
			return answer, tookMS
		}
	}
	return answer, 0
}
