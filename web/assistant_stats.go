package web

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/yosukeno/pogo/agent"
	"github.com/yosukeno/pogo/identity"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/session"
)

// How assistant mode is used (docs/assistant-mode-p0.md): a read-only report
// the next decisions are made on — whether "always allow" should hold for a
// whole Agent, whether the current concurrency limit is enough, how long
// work waits on the user. Numbers and categories only: no titles, messages
// or file names leave the server through it.
//
// Its sources are the work item ledger and archive, the orchestration events,
// the Router's own transcript (hand-offs that failed), the preference record
// and the approval log this file keeps: one line per card a person answered
// or let time out in any conversation of the Agent but the Router — the
// tool, a coarse kind (for a command, its program name), the decision and
// how long the card waited.

type approvalRecord struct {
	At         string `json:"at"`
	Session    string `json:"session"`
	Tool       string `json:"tool"`
	Kind       string `json:"kind"`
	Allow      bool   `json:"allow"`
	By         string `json:"by"` // user | timeout
	Remember   string `json:"remember,omitempty"`
	Sub        bool   `json:"sub,omitempty"`        // a subagent's call
	Background bool   `json:"background,omitempty"` // a background task, sentinel or workflow run
	WaitedMS   int64  `json:"waited_ms"`
}

func (m *Manager) approvalLogPath(owner *identity.Scope, agentID string) (string, error) {
	if !validAgentDirName(agentID) {
		return "", errors.New("invalid agent id")
	}
	return filepath.Join(m.assistantDir(owner), agentID+".approvals.jsonl"), nil
}

// approvalRecorder is the gate's decision hook for one session.
func (m *Manager) approvalRecorder(s *Session) func(req agent.GateRequest, allow bool, by, remember string, waited time.Duration) {
	return func(req agent.GateRequest, allow bool, by, remember string, waited time.Duration) {
		if s.studioID == "" || s.isAssistantRouter() {
			return
		}
		meta := s.store.Meta()
		rec := approvalRecord{
			At: assistantNow(), Session: s.ID, Tool: req.ToolName, Kind: approvalKind(req.ToolName, req.Args),
			Allow: allow, By: by, Remember: remember, Sub: req.Origin != "",
			Background: meta != nil && (meta.BackgroundTask != nil || meta.Sentinel != nil || meta.AgentWorkflow != nil),
			WaitedMS:   waited.Milliseconds(),
		}
		m.appendApproval(s.owner, s.studioID, rec)
	}
}

// appendApproval adds one line. Best effort, like the event log: a record
// that cannot be written must not hold up the call the card was about.
func (m *Manager) appendApproval(owner *identity.Scope, agentID string, rec approvalRecord) {
	p, err := m.approvalLogPath(owner, agentID)
	if err != nil {
		return
	}
	raw, err := json.Marshal(rec)
	if err != nil {
		return
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return
	}
	f, err := os.OpenFile(p, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.Write(append(raw, '\n'))
}

// approvalKind is what makes two approvals "the same kind": the tool, and for
// a command the program it runs, past cd, export and environment settings.
func approvalKind(tool string, args json.RawMessage) string {
	if tool != "bash" {
		return tool
	}
	var a struct {
		Command string `json:"command"`
	}
	if json.Unmarshal(args, &a) != nil {
		return "bash"
	}
	return "bash:" + commandHead(a.Command)
}

func commandHead(cmd string) string {
	for _, segment := range strings.FieldsFunc(cmd, func(r rune) bool { return r == ';' || r == '&' || r == '|' || r == '\n' }) {
		if head := segmentHead(segment); head != "" {
			return head
		}
	}
	return "?"
}

// segmentHead is the program one segment of a command runs; "" for a segment
// that only changes the shell's state (cd, export) or names nothing.
func segmentHead(segment string) string {
	for _, field := range strings.Fields(segment) {
		if eq := strings.IndexByte(field, '='); eq > 0 && !strings.ContainsAny(field[:eq], "/.-") {
			continue // FOO=bar
		}
		switch field {
		case "sudo", "env", "time", "nohup", "exec", "command":
			continue
		}
		head := filepath.Base(strings.Trim(field, `"'()`))
		switch head {
		case "cd", "export", "source", ".", "set", "pushd", "popd", "":
			return ""
		}
		var b strings.Builder
		for _, r := range head {
			if r < unicode.MaxASCII && (unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune("._+-", r)) {
				b.WriteRune(r)
			}
		}
		out := b.String()
		return out[:min(len(out), 24)]
	}
	return ""
}

// --- the report ----------------------------------------------------------------

type statsItems struct {
	Total          int `json:"total"`
	Open           int `json:"open"`
	Queued         int `json:"queued"`
	Done           int `json:"done"`
	Dropped        int `json:"dropped"`
	Archived       int `json:"archived"`
	Adopted        int `json:"adopted"`
	WithReferences int `json:"with_references"`
	Followups      int `json:"followups"`
}

type statsHandoffs struct {
	Calls         int `json:"calls"`          // work_item start and send calls the Router made
	FailedCalls   int `json:"failed_calls"`   // of which the host refused or failed
	Started       int `json:"started"`        // items started at once
	Queued        int `json:"queued"`         // items that waited for a free conversation
	StartFailures int `json:"start_failures"` // queued items that failed to start
	Forwarded     int `json:"forwarded"`      // follow-ups delivered
}

type statsReports struct {
	Runs        int `json:"runs"`
	Done        int `json:"done"`
	Partial     int `json:"partial"`
	Blocked     int `json:"blocked"`
	NeedsUser   int `json:"needs_user"`
	Synthesized int `json:"synthesized"` // no report of the conversation's own: the host wrote one from how the run ended
}

type statsWaits struct {
	// The assistant woke because a run needs the user or did not complete,
	// and how long until a follow-up went back (the user's answer).
	RouterWoken      int      `json:"router_woken"`
	Answered         int      `json:"answered"`
	AnswerMinutesP50 *float64 `json:"answer_minutes_p50,omitempty"`
	AnswerMinutesP90 *float64 `json:"answer_minutes_p90,omitempty"`
	// From start to the first reply, and to done.
	FirstReplyMinutesP50 *float64 `json:"first_reply_minutes_p50,omitempty"`
	FirstReplyMinutesP90 *float64 `json:"first_reply_minutes_p90,omitempty"`
	DoneMinutesP50       *float64 `json:"done_minutes_p50,omitempty"`
	DoneMinutesP90       *float64 `json:"done_minutes_p90,omitempty"`
}

type statsUserFollowed struct {
	FollowupsHeld int `json:"followups_held"` // the assistant's follow-ups held because the user was following the conversation
	Delivered     int `json:"delivered"`
	Discarded     int `json:"discarded"`
	HandedBack    int `json:"handed_back"`

	// AutoHandedBack counts the conversations that went back to the
	// assistant by themselves when the user's run there completed.
	AutoHandedBack int `json:"auto_handed_back"`
}

type statsKind struct {
	Kind     string `json:"kind"`
	Sessions int    `json:"sessions"`
	Times    int    `json:"times"`
}

type statsApprovals struct {
	Decided           int         `json:"decided"`
	Allowed           int         `json:"allowed"`
	Denied            int         `json:"denied"`
	TimedOut          int         `json:"timed_out"`
	Remembered        int         `json:"remembered"` // "always allow" chosen on the card
	WaitedSecondsP50  *float64    `json:"waited_seconds_p50,omitempty"`
	WaitedSecondsP90  *float64    `json:"waited_seconds_p90,omitempty"`
	RepeatedKinds     []statsKind `json:"repeated_kinds"` // allowed by the user in two or more conversations
	BackgroundDecided int         `json:"background_decided"`
}

type statsPreferences struct {
	Saved   int `json:"saved"`
	Deleted int `json:"deleted"`
	Kept    int `json:"kept"`
}

// statsMemory is memory consolidation (memory_consolidate.go): what the runs
// cost and proposed, and what the owner did with the proposals — the share
// accepted is the measure of whether they are worth the tokens.
type statsMemory struct {
	Runs          int            `json:"runs"`
	Scheduled     int            `json:"scheduled"`
	Failed        int            `json:"failed"`
	SessionsRead  int            `json:"sessions_read"`
	InputTokens   int64          `json:"input_tokens"`
	OutputTokens  int64          `json:"output_tokens"`
	Proposed      int            `json:"proposed"`
	ProposedKinds map[string]int `json:"proposed_kinds"`
	// Applied is what runs wrote into memory themselves, Skipped what they
	// left out on purpose (2026-11-11 on). Accepted and Rejected are the
	// owner's decisions from the time changes waited for a person.
	Applied       int            `json:"applied"`
	Skipped       int            `json:"skipped"`
	AppliedKinds  map[string]int `json:"applied_kinds"`
	Accepted      int            `json:"accepted"`
	Rejected      int            `json:"rejected"`
	Stale         int            `json:"stale"`
	NotWritten    int            `json:"not_written"`
	AcceptedKinds map[string]int `json:"accepted_kinds"`
	RejectedKinds map[string]int `json:"rejected_kinds"`
}

// assistantEventRecord is a line of an Agent's events log as the statistics
// read it.
type assistantEventRecord struct {
	At     string `json:"at"`
	Kind   string `json:"kind"`
	WorkID string `json:"work_id"`
	// Status of a notify: done reports a finished run, which waits on nobody.
	Status string `json:"status"`
	// Memory consolidation (memory_consolidated, memory_review).
	Sessions      int            `json:"sessions"`
	Items         int            `json:"items"`
	Manual        *bool          `json:"manual"`
	Kinds         map[string]int `json:"kinds"`
	InputTokens   int64          `json:"input_tokens"`
	OutputTokens  int64          `json:"output_tokens"`
	Accepted      int            `json:"accepted"`
	Rejected      int            `json:"rejected"`
	Stale         int            `json:"stale"`
	Failed        int            `json:"failed"`
	AcceptedKinds map[string]int `json:"accepted_kinds"`
	RejectedKinds map[string]int `json:"rejected_kinds"`
	// A run that writes what it finds (2026-11-11 on) counts it itself.
	Applied      int            `json:"applied"`
	Skipped      int            `json:"skipped"`
	AppliedKinds map[string]int `json:"applied_kinds"`
}

func newStatsMemory() statsMemory {
	return statsMemory{ProposedKinds: map[string]int{}, AcceptedKinds: map[string]int{}, RejectedKinds: map[string]int{}, AppliedKinds: map[string]int{}}
}

// add counts one event; false when it is not a memory consolidation's.
func (s *statsMemory) add(e assistantEventRecord) bool {
	switch e.Kind {
	case "memory_consolidated":
		s.Runs++
		if e.Manual != nil && !*e.Manual {
			s.Scheduled++
		}
		s.SessionsRead += e.Sessions
		s.Proposed += e.Items
		s.InputTokens, s.OutputTokens = s.InputTokens+e.InputTokens, s.OutputTokens+e.OutputTokens
		for k, n := range e.Kinds {
			s.ProposedKinds[k] += n
		}
		// What the run wrote itself; runs from the time changes waited for a
		// person carry none of these, their decisions are memory_review's.
		s.Applied, s.Skipped = s.Applied+e.Applied, s.Skipped+e.Skipped
		s.Stale, s.NotWritten = s.Stale+e.Stale, s.NotWritten+e.Failed
		for k, n := range e.AppliedKinds {
			s.AppliedKinds[k] += n
		}
	case "memory_consolidation_failed":
		s.Failed++
	case "memory_review":
		s.Accepted, s.Rejected = s.Accepted+e.Accepted, s.Rejected+e.Rejected
		s.Stale, s.NotWritten = s.Stale+e.Stale, s.NotWritten+e.Failed
		for k, n := range e.AcceptedKinds {
			s.AcceptedKinds[k] += n
		}
		for k, n := range e.RejectedKinds {
			s.RejectedKinds[k] += n
		}
	default:
		return false
	}
	return true
}

type assistantAgentStats struct {
	AgentID     string            `json:"agent_id"`
	AgentName   string            `json:"agent_name"`
	Items       statsItems        `json:"items"`
	Handoffs    statsHandoffs     `json:"handoffs"`
	Reports     statsReports      `json:"reports"`
	Waits       statsWaits        `json:"waits"`
	UserFollow  statsUserFollowed `json:"user_followed"`
	Approvals   statsApprovals    `json:"approvals"`
	Preferences statsPreferences  `json:"preferences"`
	Memory      statsMemory       `json:"memory"`
}

// assistantStatsFor reports one Agent of the owner, counting what happened
// at or after since (zero: everything).
func (m *Manager) assistantStatsFor(owner *identity.Scope, agentID, name string, since time.Time) assistantAgentStats {
	out := assistantAgentStats{AgentID: agentID, AgentName: name, Approvals: statsApprovals{RepeatedKinds: []statsKind{}}, Memory: newStatsMemory()}
	after := func(at string) bool {
		if since.IsZero() {
			return true
		}
		t, err := time.Parse(time.RFC3339Nano, at)
		return err == nil && !t.Before(since)
	}
	minutes := func(from, to string) (float64, bool) {
		a, err1 := time.Parse(time.RFC3339Nano, from)
		b, err2 := time.Parse(time.RFC3339Nano, to)
		if err1 != nil || err2 != nil || b.Before(a) {
			return 0, false
		}
		return b.Sub(a).Minutes(), true
	}

	// Items: the ledger and the archive, the ledger's copy first.
	m.assistant.mu.Lock()
	l, lerr := m.loadLedgerLocked(owner, agentID)
	prefs, _ := m.loadPrefsLocked(owner, agentID)
	m.assistant.mu.Unlock()
	var items []workItem
	router := ""
	if lerr == nil {
		items = append(items, l.Items...)
		router = l.RouterSessionID
	}
	live := len(items)
	if p, err := m.assistantLedgerPath(owner, agentID); err == nil {
		if archived, err := readArchive(archivePath(p)); err == nil {
			for _, it := range archived {
				if lerr == nil && l.item(it.ID) != nil {
					continue
				}
				items = append(items, it)
			}
		}
	}
	var firstReply, done []float64
	for i, it := range items {
		if !after(it.CreatedAt) {
			continue
		}
		out.Items.Total++
		if i >= live {
			out.Items.Archived++
		}
		switch it.State {
		case "open":
			out.Items.Open++
		case "queued":
			out.Items.Queued++
		case "done":
			out.Items.Done++
			if v, ok := minutes(it.CreatedAt, it.ClosedAt); ok {
				done = append(done, v)
			}
		case "dropped":
			out.Items.Dropped++
		}
		if it.Adopted {
			out.Items.Adopted++
		}
		if len(it.Refs) > 0 {
			out.Items.WithReferences++
		}
		out.Items.Followups += it.Followups
		out.Reports.Runs += it.Runs
		for _, r := range it.Reports {
			switch r.Status {
			case "done":
				out.Reports.Done++
			case "partial":
				out.Reports.Partial++
			case "blocked":
				out.Reports.Blocked++
			case "needs_user":
				out.Reports.NeedsUser++
			}
			if r.Synthesized {
				out.Reports.Synthesized++
			}
		}
		if len(it.Reports) > 0 {
			if v, ok := minutes(it.CreatedAt, it.Reports[0].At); ok {
				firstReply = append(firstReply, v)
			}
		}
	}
	out.Waits.FirstReplyMinutesP50, out.Waits.FirstReplyMinutesP90 = percentile(firstReply, 0.5), percentile(firstReply, 0.9)
	out.Waits.DoneMinutesP50, out.Waits.DoneMinutesP90 = percentile(done, 0.5), percentile(done, 0.9)

	// Events: hand-offs, wake-ups and the user's answers, follow-ups held.
	var events []assistantEventRecord
	if p, err := m.assistantLedgerPath(owner, agentID); err == nil {
		eachJSONLine(strings.TrimSuffix(p, ".json")+".events.jsonl", func(line []byte) {
			var e assistantEventRecord
			if json.Unmarshal(line, &e) == nil && after(e.At) {
				events = append(events, e)
			}
		})
	}
	woken := map[string]string{} // work id -> when the assistant was woken and not answered yet
	var answers []float64
	for _, e := range events {
		switch e.Kind {
		case "work_start":
			out.Handoffs.Started++
		case "work_queued":
			out.Handoffs.Queued++
		case "work_start_failed":
			out.Handoffs.StartFailures++
		case "work_send":
			out.Handoffs.Forwarded++
			if at, ok := woken[e.WorkID]; ok {
				if v, ok := minutes(at, e.At); ok {
					answers = append(answers, v)
					out.Waits.Answered++
				}
				delete(woken, e.WorkID)
			}
		case "memory_consolidated", "memory_consolidation_failed", "memory_review":
			out.Memory.add(e)
		case "work_send_queued":
			out.UserFollow.FollowupsHeld++
		case "work_followup_deliver":
			out.UserFollow.Delivered++
		case "work_followup_discard":
			out.UserFollow.Discarded++
		case "work_followup_hand_back":
			out.UserFollow.HandedBack++
		case "work_followup_auto_hand_back":
			out.UserFollow.AutoHandedBack++
		case "notify", "notify_redelivered":
			if e.Status == "done" {
				break
			}
			if _, waiting := woken[e.WorkID]; !waiting {
				out.Waits.RouterWoken++
				woken[e.WorkID] = e.At
			}
		case "preference_saved":
			out.Preferences.Saved++
		case "preference_deleted":
			out.Preferences.Deleted++
		}
	}
	out.Waits.AnswerMinutesP50, out.Waits.AnswerMinutesP90 = percentile(answers, 0.5), percentile(answers, 0.9)
	if prefs != nil {
		out.Preferences.Kept = len(prefs.Prefs)
	}

	// The Router's own hand-off calls, failed ones included.
	if router != "" {
		if store, err := session.Open(m.transcriptPath(router)); err == nil {
			calls := map[string]bool{}
			for _, t := range store.TimedMessages("") {
				if !since.IsZero() && t.Time > 0 && time.UnixMilli(t.Time).Before(since) {
					continue
				}
				for _, b := range t.Message.Content {
					if isHandoffCall(b) {
						calls[b.ID] = true
						out.Handoffs.Calls++
					}
					if b.Type == llm.BlockToolResult && calls[b.ToolUseID] && b.IsError {
						out.Handoffs.FailedCalls++
					}
				}
			}
		}
	}

	// Approvals.
	kinds := map[string]map[string]int{} // kind -> session -> times allowed
	var waited []float64
	if p, err := m.approvalLogPath(owner, agentID); err == nil {
		eachJSONLine(p, func(line []byte) {
			var a approvalRecord
			if json.Unmarshal(line, &a) != nil || !after(a.At) {
				return
			}
			if a.Background {
				out.Approvals.BackgroundDecided++
				return
			}
			out.Approvals.Decided++
			switch {
			case a.By == "timeout":
				out.Approvals.TimedOut++
			case a.Allow:
				out.Approvals.Allowed++
			default:
				out.Approvals.Denied++
			}
			if a.Remember != "" {
				out.Approvals.Remembered++
			}
			if a.By == "user" {
				waited = append(waited, float64(a.WaitedMS)/1000)
			}
			if a.Allow && a.By == "user" && !a.Sub {
				if kinds[a.Kind] == nil {
					kinds[a.Kind] = map[string]int{}
				}
				kinds[a.Kind][a.Session]++
			}
		})
	}
	out.Approvals.WaitedSecondsP50, out.Approvals.WaitedSecondsP90 = percentile(waited, 0.5), percentile(waited, 0.9)
	for kind, sessions := range kinds {
		if len(sessions) < 2 {
			continue
		}
		k := statsKind{Kind: kind, Sessions: len(sessions)}
		for _, n := range sessions {
			k.Times += n
		}
		out.Approvals.RepeatedKinds = append(out.Approvals.RepeatedKinds, k)
	}
	sort.Slice(out.Approvals.RepeatedKinds, func(i, j int) bool {
		a, b := out.Approvals.RepeatedKinds[i], out.Approvals.RepeatedKinds[j]
		if a.Sessions != b.Sessions {
			return a.Sessions > b.Sessions
		}
		if a.Times != b.Times {
			return a.Times > b.Times
		}
		return a.Kind < b.Kind
	})
	if len(out.Approvals.RepeatedKinds) > 10 {
		out.Approvals.RepeatedKinds = out.Approvals.RepeatedKinds[:10]
	}
	return out
}

// eachJSONLine calls fn for every non-empty line; a missing file has none.
func eachJSONLine(path string, fn func([]byte)) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	r := bufio.NewReaderSize(f, 64<<10)
	for {
		line, err := r.ReadBytes('\n')
		if trimmed := bytes.TrimSpace(line); len(trimmed) > 0 && (err == nil || errors.Is(err, io.EOF)) {
			fn(trimmed)
		}
		if err != nil {
			return
		}
	}
}

// percentile is the nearest-rank percentile rounded to a tenth, nil without
// values.
func percentile(values []float64, p float64) *float64 {
	if len(values) == 0 {
		return nil
	}
	sorted := append([]float64(nil), values...)
	sort.Float64s(sorted)
	rank := int(math.Ceil(p*float64(len(sorted)))) - 1
	v := math.Round(sorted[max(0, min(rank, len(sorted)-1))]*10) / 10
	return &v
}

// assistantStatsAgents lists the owner's Agents that have assistant data:
// a ledger, an approval log, or a memory consolidation.
func (m *Manager) assistantStatsAgents(owner *identity.Scope) []string {
	entries, err := os.ReadDir(m.assistantDir(owner))
	if err != nil {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	for _, e := range entries {
		name := e.Name()
		var id string
		switch {
		case strings.HasSuffix(name, ".approvals.jsonl"):
			id = strings.TrimSuffix(name, ".approvals.jsonl")
		case strings.HasSuffix(name, ".memory.json"):
			id = strings.TrimSuffix(name, ".memory.json")
		case strings.HasSuffix(name, ".json") && !strings.HasSuffix(name, ".prefs.json"):
			id = strings.TrimSuffix(name, ".json")
		default:
			continue
		}
		if validAgentDirName(id) && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	sort.Strings(out)
	return out
}

// handleAssistantStats answers GET /api/assistant/stats: the caller's own
// assistant usage per Agent, ?agent= for one, ?since= (unix ms) for a window.
func (s *Server) handleAssistantStats(w http.ResponseWriter, r *http.Request) {
	owner := s.assistantOwner(r)
	q := r.URL.Query()
	var since time.Time
	if raw := q.Get("since"); raw != "" {
		ms, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || ms < 0 {
			writeErr(w, http.StatusBadRequest, errors.New("invalid since"))
			return
		}
		since = time.UnixMilli(ms)
	}
	ids := s.mgr.assistantStatsAgents(owner)
	if one := q.Get("agent"); one != "" {
		if !validAgentDirName(one) {
			writeErr(w, http.StatusBadRequest, errors.New("invalid agent"))
			return
		}
		ids = []string{one}
	}
	agents := []assistantAgentStats{}
	for _, id := range ids {
		// Only an Agent the caller reaches, as its page does (studioApp).
		// Any other id, another account's draft or assistant included, is
		// answered as an unknown one is: with nothing, never its name.
		a, ok := s.reachableAgent(r, id)
		if !ok {
			continue
		}
		agents = append(agents, s.mgr.assistantStatsFor(owner, id, a.Name, since))
	}
	out := map[string]any{"generated_at": assistantNow(), "agents": agents}
	if !since.IsZero() {
		out["since"] = since.UTC().Format(time.RFC3339)
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, out)
}
