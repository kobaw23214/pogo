package web

// A group conversation's audit ledger, and what is read out of it: usage and
// the monthly budget.
//
// The ledger is one append-only file beside the transcript, a line per thing
// that happened: who asked the Agent for what, who approved or refused which
// tool call, who changed the room's members, roles, settings or files, and
// what each run spent. It records that things happened, not their content: a
// request keeps its first words, a tool call its name and target, and chat
// and answers are not copied at all, since they are in the conversation.
//
// Usage is not stored anywhere else. A run's spend is the delta the session
// already settles when the run ends (recordCostLocked); in a room the same
// figure is written here against whoever started the run, and a drawn
// block's repair against whoever asked for it (diagram_repair.go). This
// month's total, each member's share and whether the budget is spent are sums
// over those lines, so what the audit shows and what the budget enforces
// cannot disagree.
//
// The plan, with the defaults taken and their alternatives, is item five of
// docs/group-chat-phase3.md.

import (
	"bufio"
	"bytes"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/session"
)

// What an audit line records. Changes to the room itself (members, roles,
// name, visibility, a stopped run) reuse the kinds publishRoomChange is given,
// so the ledger and the room's own history name them alike.
const (
	roomAuditAsk           = "ask"            // Actor asked the Agent; Detail is how the request began
	roomAuditSteer         = "steer"          // Actor pushed a message into the run
	roomAuditUsage         = "usage"          // what a run spent, against whoever started it; with Subject diagram_repair, a block's repair, against who asked
	roomAuditApprove       = "approve"        // Actor let a tool call through; Subject is the tool
	roomAuditDeny          = "deny"           // Actor refused it
	roomAuditAnswer        = "answer"         // Actor answered the Agent's question
	roomAuditModel         = "model"          // the owner changed the model
	roomAuditPolicy        = "policy"         // the owner changed how approvals work
	roomAuditRewind        = "rewind"         // the owner rewound the conversation
	roomAuditCompact       = "compact"        // the owner compacted it
	roomAuditBudget        = "budget"         // the owner set the monthly budget
	roomAuditJoinRequested = "join_requested" // an outsider asked to join
	roomAuditJoinWithdrawn = "join_withdrawn"
	roomAuditJoinDeclined  = "join_declined"
	roomAuditFileSave      = "file_save" // through the file panel; Subject is the path
	roomAuditFileMkdir     = "file_mkdir"
	roomAuditFileRename    = "file_rename"
	roomAuditFileDelete    = "file_delete"
	roomAuditUpload        = "upload"
	roomAuditRecall        = "recall" // Actor took back a chat line
)

const (
	// A request keeps this many characters in the ledger, a tool call's
	// target this many.
	roomAuditExcerpt = 80
	roomAuditTarget  = 160
	roomAuditPage    = 100
	// roomAuditExportMax bounds one export; a room that has more is exported
	// in pieces with ?before=.
	roomAuditExportMax = 20000
	// roomBudgetMax keeps a budget inside what the sums can hold comfortably.
	roomBudgetMax = int64(1) << 50
)

// RoomAuditUsage is what a run spent. CacheRead is part of Input and
// Reasoning part of Output, as in llm.Usage.
type RoomAuditUsage struct {
	Input     int64 `json:"input"`
	Output    int64 `json:"output"`
	CacheRead int64 `json:"cache_read,omitempty"`
	Reasoning int64 `json:"reasoning,omitempty"`
}

// RoomAuditEntry is one line of the ledger.
type RoomAuditEntry struct {
	Seq     int64           `json:"seq"`
	TS      int64           `json:"ts"`
	Kind    string          `json:"kind"`
	Actor   string          `json:"actor,omitempty"`
	Subject string          `json:"subject,omitempty"`
	Detail  string          `json:"detail,omitempty"`
	RunID   string          `json:"run_id,omitempty"`
	Usage   *RoomAuditUsage `json:"usage,omitempty"`
}

// roomUsageSum is spend added up: for one account in one month, or for the
// room.
type roomUsageSum struct {
	Input     int64 `json:"input"`
	Output    int64 `json:"output"`
	CacheRead int64 `json:"cache_read,omitempty"`
	Reasoning int64 `json:"reasoning,omitempty"`
	// Runs counts the settlements added, one per run in the ordinary case;
	// a drawn block's repair is spend but no run, and not counted here
	// (countLocked).
	Runs int `json:"runs"`
}

// tokens is what counts against a budget.
func (u roomUsageSum) tokens() int64 { return u.Input + u.Output }

func (u *roomUsageSum) add(x RoomAuditUsage) {
	u.Input += x.Input
	u.Output += x.Output
	u.CacheRead += x.CacheRead
	u.Reasoning += x.Reasoning
}

// roomAudit is the ledger of one room: the file, and the sums over its usage
// lines, by month and account.
type roomAudit struct {
	mu    sync.Mutex
	path  string
	seq   int64
	usage map[string]map[string]*roomUsageSum
	// retired: no conversation of the room holds this copy any more
	// (roomShare); a late writer must not number lines from it.
	retired bool
}

func roomAuditPath(transcript string) string { return transcript + ".room-audit.ndjson" }

// roomMonth is the budget period a moment falls in, in the server's zone.
func roomMonth(t time.Time) string { return t.Format("2006-01") }

func readRoomAuditFile(path string, each func(RoomAuditEntry)) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64<<10), 1<<20)
	for sc.Scan() {
		var e RoomAuditEntry
		// A torn or foreign line is skipped, not fatal: the ledger must keep
		// taking entries after a crash mid-write.
		if json.Unmarshal(sc.Bytes(), &e) == nil && e.Kind != "" {
			each(e)
		}
	}
}

// openRoomAudit loads the sums from the ledger and finds where its numbering
// stands.
func openRoomAudit(path string) *roomAudit {
	a := &roomAudit{path: path, usage: map[string]map[string]*roomUsageSum{}}
	readRoomAuditFile(path, func(e RoomAuditEntry) {
		if e.Seq > a.seq {
			a.seq = e.Seq
		}
		a.countLocked(e)
	})
	return a
}

func (a *roomAudit) countLocked(e RoomAuditEntry) {
	// A run's settlement or a drawn block's repair (diagram_repair.go), or
	// one judgement of whether to speak unasked (room_auto.go), which is
	// spend like any other.
	if (e.Kind != roomAuditUsage && e.Kind != roomAuditAuto) || e.Usage == nil {
		return
	}
	month := roomMonth(time.UnixMilli(e.TS))
	if a.usage[month] == nil {
		a.usage[month] = map[string]*roomUsageSum{}
	}
	if a.usage[month][e.Actor] == nil {
		a.usage[month][e.Actor] = &roomUsageSum{}
	}
	sum := a.usage[month][e.Actor]
	sum.add(*e.Usage)
	// A repair is what the member asked for when a block did not draw, not a
	// run they started: its tokens are theirs, in the month and against the
	// budget, and the runs shown beside each member stay their runs.
	if e.Kind != roomAuditUsage || e.Subject != string(asideDiagramRepair) {
		sum.Runs++
	}
}

func (a *roomAudit) append(e RoomAuditEntry) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.retired {
		return errors.New("room ledger closed")
	}
	e.Seq = a.seq + 1
	if e.TS == 0 {
		e.TS = time.Now().UnixMilli()
	}
	line, err := json.Marshal(e)
	if err != nil {
		return err
	}
	if err := appendLine(a.path, line); err != nil {
		return err
	}
	a.seq = e.Seq
	a.countLocked(e)
	return nil
}

// month returns the room's spend in a month and each account's part of it.
func (a *roomAudit) month(month string) (roomUsageSum, map[string]roomUsageSum) {
	a.mu.Lock()
	defer a.mu.Unlock()
	var total roomUsageSum
	by := map[string]roomUsageSum{}
	for name, u := range a.usage[month] {
		by[name] = *u
		total.Input += u.Input
		total.Output += u.Output
		total.CacheRead += u.CacheRead
		total.Reasoning += u.Reasoning
		total.Runs += u.Runs
	}
	return total, by
}

// months lists the months that have any spend, newest first.
func (a *roomAudit) months() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]string, 0, len(a.usage))
	for m := range a.usage {
		out = append(out, m)
	}
	sort.Sort(sort.Reverse(sort.StringSlice(out)))
	return out
}

// read returns entries older than before (0 means the newest), newest first,
// narrowed to one account or to some kinds (comma-separated) when asked, and
// whether older ones that match remain.
func (a *roomAudit) read(before int64, limit int, actor, kind string) ([]RoomAuditEntry, bool) {
	a.mu.Lock()
	path := a.path
	a.mu.Unlock()
	var kinds map[string]bool
	for _, k := range strings.Split(kind, ",") {
		if k = strings.TrimSpace(k); k != "" {
			if kinds == nil {
				kinds = map[string]bool{}
			}
			kinds[k] = true
		}
	}
	var all []RoomAuditEntry
	readRoomAuditFile(path, func(e RoomAuditEntry) {
		if before > 0 && e.Seq >= before {
			return
		}
		// An account is looked for on either side of an entry: what it did,
		// and what was done to it.
		if actor != "" && e.Actor != actor && e.Subject != actor {
			return
		}
		if kinds != nil && !kinds[e.Kind] {
			return
		}
		all = append(all, e)
	})
	sort.SliceStable(all, func(i, j int) bool { return all[i].Seq > all[j].Seq })
	if len(all) > limit {
		return all[:limit], true
	}
	return all, false
}

// auditLine keeps the start of a text on one line, for the ledger.
func auditLine(text string, max int) string {
	text = strings.Join(strings.Fields(text), " ")
	if r := []rune(text); len(r) > max {
		return string(r[:max]) + "…"
	}
	return text
}

// ---- the session's side ----------------------------------------------------

// audit writes a line to the room's ledger. Outside rooms it does nothing. A
// failed write is reported and the action it describes goes ahead: the
// ledger records what the room does, it does not gate it.
func (s *Session) audit(e RoomAuditEntry) {
	if s == nil || s.roomAudit == nil {
		return
	}
	if err := s.roomAudit.append(e); err != nil {
		fmt.Fprintf(os.Stderr, "session %s: room audit: %v\n", s.ID, err)
	}
}

// roomRunStartedLocked notes who a run is charged to and that they asked.
// Steering changes who the run answers to (driver), never who started it.
func (s *Session) roomRunStartedLocked(runID string, author *llm.Author, prompt string) {
	if s.roomAudit == nil {
		return
	}
	s.payer = author.Clone()
	s.noteUsagePayer(author)
	s.audit(RoomAuditEntry{Kind: roomAuditAsk, Actor: authorName(author), RunID: runID, Detail: auditLine(prompt, roomAuditExcerpt)})
	s.roomLendStartedLocked(runID, author)
	s.nudgeRoom(nudgeRun)
}

// roomSpendLocked writes what was just settled against whoever started the
// run it belongs to. st is the delta recordCostLocked has written to the
// transcript; Delegated is part of Usage and is not added again.
func (s *Session) roomSpendLocked(st session.Stats) {
	if s.roomAudit == nil || st.Usage == nil {
		return
	}
	runID := ""
	if s.active != nil {
		runID = s.active.id
	}
	s.audit(RoomAuditEntry{
		Kind: roomAuditUsage, Actor: authorName(s.payer), RunID: runID, Detail: s.cfg.Model,
		Usage: &RoomAuditUsage{Input: st.Usage.Input, Output: st.Usage.Output, CacheRead: st.Usage.CacheRead, Reasoning: st.Usage.Reasoning},
	})
}

// roomSpent is what the room has used in the month now holds, in the tokens a
// budget counts.
func (s *Session) roomSpent(now time.Time) int64 {
	if s.roomAudit == nil {
		return 0
	}
	total, _ := s.roomAudit.month(roomMonth(now))
	return total.tokens()
}

func authorName(a *llm.Author) string {
	if a == nil {
		return ""
	}
	return a.Name
}

// ---- the server's side -----------------------------------------------------

// auditRoom writes a line to a room's ledger from a handler that has the
// record but not the session.
func (s *Server) auditRoom(rec roomRecord, e RoomAuditEntry) {
	sess, err := s.mgr.Get(rec.SessionID)
	if err != nil {
		return
	}
	sess.audit(e)
}

var errRoomBudgetSpent = errors.New("这个群本月的用量已到预算上限")

// roomBudgetRefuses writes 403 and reports true when sid is a group
// conversation whose monthly budget is spent. It guards the one way spend
// starts: a new request to the Agent, or a message pushed into a run. A run
// under way is not interrupted and what is already queued still runs, so a
// room can end a month a little over.
func (s *Server) roomBudgetRefuses(w http.ResponseWriter, sess *Session) bool {
	if err := s.roomBudgetSpent(sess); err != nil {
		writeErr(w, http.StatusForbidden, err)
		return true
	}
	return false
}

// roomBudgetSpent is the refusal roomBudgetRefuses writes, nil for a
// conversation that is not a room's or whose room has budget left: for a
// handler that words its refusals its own way (diagram_repair.go).
func (s *Server) roomBudgetSpent(sess *Session) error {
	rec, ok := s.roomOf(sess.ID)
	if !ok || rec.BudgetTokens <= 0 {
		return nil
	}
	spent := sess.roomSpent(time.Now())
	if spent < rec.BudgetTokens {
		return nil
	}
	return fmt.Errorf("%w（已用 %s，预算 %s）。请群主调高预算，或等下个月；成员之间聊天不受影响", errRoomBudgetSpent, groupDigits(spent), groupDigits(rec.BudgetTokens))
}

// groupDigits writes a count with its digits in threes: 46841 as 46,841.
func groupDigits(n int64) string {
	s := strconv.FormatInt(n, 10)
	for i := len(s) - 3; i > 0 && s[i-1] != '-'; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

type roomMemberUsage struct {
	Username string `json:"username"`
	roomUsageSum
}

// handleRoomUsage reports a month of the room's spend: the total and the
// budget to everyone in the room, each caller's own share, and to the owner
// every member's.
func (s *Server) handleRoomUsage(w http.ResponseWriter, r *http.Request) {
	rec, me, ok := s.roomForCaller(w, r)
	if !ok {
		return
	}
	sess, err := s.mgr.Get(rec.SessionID)
	if err != nil || sess.roomAudit == nil {
		writeErr(w, http.StatusNotFound, errRoomNotFound)
		return
	}
	now := time.Now()
	month := r.URL.Query().Get("month")
	if month == "" {
		month = roomMonth(now)
	} else if _, err := time.Parse("2006-01", month); err != nil {
		writeErr(w, http.StatusBadRequest, errors.New("month must look like 2026-11"))
		return
	}
	total, by := sess.roomAudit.month(month)
	reply := map[string]any{
		"month": month, "current": month == roomMonth(now), "budget_tokens": rec.BudgetTokens,
		"total": total, "mine": by[me], "months": sess.roomAudit.months(),
	}
	if rec.role(me) == roomRoleOwner {
		members := make([]roomMemberUsage, 0, len(by))
		for name, u := range by {
			members = append(members, roomMemberUsage{Username: name, roomUsageSum: u})
		}
		sort.Slice(members, func(i, j int) bool {
			if a, b := members[i].tokens(), members[j].tokens(); a != b {
				return a > b
			}
			return members[i].Username < members[j].Username
		})
		reply["members"] = members
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, reply)
}

// handleRoomAudit is the owner's view of the ledger, newest first; ?format=csv
// is the same lines as a file to keep.
func (s *Server) handleRoomAudit(w http.ResponseWriter, r *http.Request) {
	rec, me, ok := s.roomForCaller(w, r)
	if !ok {
		return
	}
	if rec.role(me) != roomRoleOwner {
		writeErr(w, http.StatusForbidden, errors.New("只有群主可以查看审计记录"))
		return
	}
	sess, err := s.mgr.Get(rec.SessionID)
	if err != nil || sess.roomAudit == nil {
		writeErr(w, http.StatusNotFound, errRoomNotFound)
		return
	}
	q := r.URL.Query()
	before, _ := strconv.ParseInt(q.Get("before"), 10, 64)
	export := q.Get("format") == "csv"
	limit := roomAuditPage
	if export {
		limit = roomAuditExportMax
	} else if n, err := strconv.Atoi(q.Get("limit")); err == nil && n > 0 && n < roomAuditPage {
		limit = n
	}
	entries, more := sess.roomAudit.read(before, limit, q.Get("actor"), q.Get("kind"))
	w.Header().Set("Cache-Control", "no-store")
	if export {
		var buf bytes.Buffer
		// A byte-order mark, so a spreadsheet opens the names as UTF-8.
		buf.WriteString("\xEF\xBB\xBF")
		cw := csv.NewWriter(&buf)
		_ = cw.Write([]string{"time", "kind", "actor", "subject", "detail", "run_id", "input_tokens", "output_tokens"})
		for _, e := range entries {
			in, out := "", ""
			if e.Usage != nil {
				in, out = strconv.FormatInt(e.Usage.Input, 10), strconv.FormatInt(e.Usage.Output, 10)
			}
			_ = cw.Write([]string{
				time.UnixMilli(e.TS).Format(time.RFC3339), e.Kind, csvCell(e.Actor), csvCell(e.Subject), csvCell(e.Detail), e.RunID, in, out,
			})
		}
		cw.Flush()
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="room-audit-`+rec.ID+`.csv"`)
		w.WriteHeader(http.StatusOK)
		_, _ = io.Copy(w, &buf)
		return
	}
	reply := map[string]any{"entries": entries}
	if entries == nil {
		reply["entries"] = []RoomAuditEntry{}
	}
	if more && len(entries) > 0 {
		reply["next"] = entries[len(entries)-1].Seq
	}
	writeJSON(w, http.StatusOK, reply)
}

// csvCell keeps a spreadsheet from running a cell that begins like a formula:
// the text comes from what people typed.
func csvCell(text string) string {
	if text != "" && strings.ContainsRune("=+-@\t\r", rune(text[0])) {
		return "'" + text
	}
	return text
}

// ---- control actions -------------------------------------------------------

// statusRecorder notes the status a handler answered with.
type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (w *statusRecorder) WriteHeader(code int) {
	if w.status == 0 {
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusRecorder) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.ResponseWriter.Write(b)
}

// Unwrap lets http.ResponseController reach the real writer (streaming).
func (w *statusRecorder) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *statusRecorder) ok() bool { return w.status/100 == 2 }

// roomAuditControl prepares the audit line for a control action in a group
// conversation and returns the writer to answer through and what to call once
// the action has been handled: the line is written only if it was accepted.
// What the line needs from before the action (which tool a pending approval
// is for) is read now, since deciding it clears it.
func (s *Server) roomAuditControl(w http.ResponseWriter, r *http.Request, sess *Session, req *controlRequest) (http.ResponseWriter, func()) {
	if _, role := s.roomRole(r, sess.ID); role == "" || sess.roomAudit == nil {
		return w, func() {}
	}
	e := RoomAuditEntry{Actor: callerName(r)}
	if run := sess.Hub().Snapshot().Run; run.Active {
		e.RunID = run.RunID
	}
	switch req.Action {
	case "gate_decide":
		if req.Allow == nil {
			return w, func() {}
		}
		e.Kind = roomAuditDeny
		if *req.Allow {
			e.Kind = roomAuditApprove
		}
		for _, g := range sess.Hub().Snapshot().Live.PendingGates {
			if g.GateID == req.GateID {
				e.Subject, e.Detail = g.Tool, toolTarget(g.Args)
			}
		}
	case "user_input_answer":
		e.Kind = roomAuditAnswer
	case "set_model":
		e.Kind, e.Detail = roomAuditModel, req.Model
	case "set_policy":
		e.Kind = roomAuditPolicy
		switch {
		case req.AllowTool != "":
			e.Detail = "allow tool: " + req.AllowTool
		case req.AllowCommand != "":
			e.Detail = "allow command: " + auditLine(req.AllowCommand, roomAuditTarget)
		default:
			e.Detail = req.Mode
		}
	case "rewind":
		e.Kind, e.Detail = roomAuditRewind, req.Mode
	case "compact":
		e.Kind = roomAuditCompact
	default:
		// Queue edits, freezes, previews and the like change nothing worth a
		// line; stopping a run is recorded where the room is told of it.
		return w, func() {}
	}
	rec := &statusRecorder{ResponseWriter: w}
	return rec, func() {
		if rec.ok() {
			sess.audit(e)
		}
	}
}

// toolTarget is the part of a tool call's arguments that says what it acts
// on: a path, a command, an address. Calls with none of those keep the start
// of their arguments.
func toolTarget(args json.RawMessage) string {
	var fields map[string]json.RawMessage
	if json.Unmarshal(args, &fields) == nil {
		for _, key := range []string{"path", "file_path", "command", "url", "query", "pattern"} {
			var v string
			if json.Unmarshal(fields[key], &v) == nil && v != "" {
				return auditLine(v, roomAuditTarget)
			}
		}
	}
	return auditLine(string(args), roomAuditTarget)
}

// roomFileAuditKind names what a workspace route does to a room's files, ""
// for the routes that change nothing.
func roomFileAuditKind(r *http.Request) string {
	switch r.Method + " " + r.URL.Path {
	case "PUT /api/files/content":
		return roomAuditFileSave
	case "POST /api/files/mkdir":
		return roomAuditFileMkdir
	case "POST /api/files/rename":
		return roomAuditFileRename
	case "DELETE /api/files":
		return roomAuditFileDelete
	}
	return ""
}

// roomAuditFiles runs a workspace route that changes a room's files and, when
// it succeeds, notes in the ledger who did what to which path. The path is in
// the JSON body these routes take; the body is read as far as they read it
// and handed on whole, so the route behaves exactly as without this.
func (s *Server) roomAuditFiles(rec roomRecord, kind string, next http.HandlerFunc, w http.ResponseWriter, r *http.Request) {
	e := RoomAuditEntry{Kind: kind, Actor: callerName(r)}
	if r.Body != nil {
		orig := r.Body
		// decodeBody stops at 1 MiB; one byte more keeps an oversized body
		// failing where it did.
		raw, _ := io.ReadAll(io.LimitReader(orig, 1<<20+1))
		r.Body = struct {
			io.Reader
			io.Closer
		}{io.MultiReader(bytes.NewReader(raw), orig), orig}
		var body struct {
			Path string `json:"path"`
			Name string `json:"name"`
		}
		if json.Unmarshal(raw, &body) == nil {
			e.Subject, e.Detail = auditLine(body.Path, roomAuditTarget), auditLine(body.Name, roomAuditTarget)
		}
	}
	rw := &statusRecorder{ResponseWriter: w}
	next(rw, r)
	if rw.ok() {
		s.auditRoom(rec, e)
	}
}
