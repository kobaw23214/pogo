package web

// A room's ledger: what each run spent and whom it is charged to, the monthly
// budget that is enforced from those figures, and the record of who did what.

import (
	"encoding/csv"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yosukeno/pogo/identity"
	"github.com/yosukeno/pogo/llm"
)

func readBody(t *testing.T, resp *http.Response) string {
	t.Helper()
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func spending(r llm.Response, in, out int64) llm.Response {
	r.Usage = llm.Usage{Input: in, Output: out}
	return r
}

type roomUsageReply struct {
	Month        string            `json:"month"`
	Current      bool              `json:"current"`
	BudgetTokens int64             `json:"budget_tokens"`
	Total        roomUsageSum      `json:"total"`
	Mine         roomUsageSum      `json:"mine"`
	Members      []roomMemberUsage `json:"members"`
	Months       []string          `json:"months"`
}

func (h *muHarness) roomUsage(bearer, rid string) (roomUsageReply, string) {
	h.t.Helper()
	raw := h.expect(bearer, http.MethodGet, "/api/rooms/"+rid+"/usage", "", http.StatusOK)
	var out roomUsageReply
	if err := json.Unmarshal(raw, &out); err != nil {
		h.t.Fatal(err)
	}
	return out, string(raw)
}

func (h *muHarness) roomAuditOf(bearer, rid, query string) ([]RoomAuditEntry, int64) {
	h.t.Helper()
	var out struct {
		Entries []RoomAuditEntry `json:"entries"`
		Next    int64            `json:"next"`
	}
	if err := json.Unmarshal(h.expect(bearer, http.MethodGet, "/api/rooms/"+rid+"/audit"+query, "", http.StatusOK), &out); err != nil {
		h.t.Fatal(err)
	}
	return out.Entries, out.Next
}

func auditKinds(entries []RoomAuditEntry) []string {
	out := make([]string, len(entries))
	for i, e := range entries {
		out[i] = e.Kind
	}
	return out
}

func findAudit(entries []RoomAuditEntry, kind string) (RoomAuditEntry, bool) {
	for _, e := range entries {
		if e.Kind == kind {
			return e, true
		}
	}
	return RoomAuditEntry{}, false
}

// A run's spend is written against whoever started it. Everyone in the room
// sees the room's total and their own share; who else spent what is the
// owner's to see.
func TestRoomUsageIsChargedToWhoStartedTheRun(t *testing.T) {
	var mu sync.Mutex
	calls := 0
	h, agentID := newRoomHarness(t, func(int) (llm.Response, error) {
		mu.Lock()
		defer mu.Unlock()
		calls++
		if calls == 1 {
			return spending(textTurn("alice's answer"), 100, 20), nil
		}
		return spending(textTurn("bob's answer"), 300, 50), nil
	})
	rid, sid := h.createRoom(aliceToken, agentID, "周报", "bob")
	sess := h.session(sid)

	if got, _ := h.roomUsage(aliceToken, rid); got.Total.tokens() != 0 || !got.Current || got.Month != roomMonth(time.Now()) {
		t.Fatalf("a new room's usage = %+v", got)
	}
	h.askAgent(aliceToken, sid, "@Team Bot 第一件事")
	waitIdleRun(t, sess)
	h.askAgent(bobToken, sid, "@Team Bot 第二件事")
	waitIdleRun(t, sess)

	owner, _ := h.roomUsage(aliceToken, rid)
	if owner.Total.Input != 400 || owner.Total.Output != 70 || owner.Total.Runs != 2 {
		t.Fatalf("the room's total = %+v", owner.Total)
	}
	if owner.Mine.tokens() != 120 || owner.Mine.Runs != 1 {
		t.Fatalf("the owner's own share = %+v", owner.Mine)
	}
	if len(owner.Members) != 2 || owner.Members[0].Username != "bob" || owner.Members[0].tokens() != 350 || owner.Members[1].Username != "alice" || owner.Members[1].tokens() != 120 {
		t.Fatalf("what the owner sees of each member, biggest first: %+v", owner.Members)
	}
	if len(owner.Months) != 1 || owner.Months[0] != owner.Month {
		t.Fatalf("months with spend = %v", owner.Months)
	}

	member, raw := h.roomUsage(bobToken, rid)
	if member.Total.tokens() != 470 || member.Mine.tokens() != 350 {
		t.Fatalf("a member's view: total %+v, own %+v", member.Total, member.Mine)
	}
	if member.Members != nil || strings.Contains(raw, `"members"`) {
		t.Fatalf("a member was shown what the others spent: %s", raw)
	}
	h.expect(carolToken, http.MethodGet, "/api/rooms/"+rid+"/usage", "", http.StatusNotFound)
	h.expect(aliceToken, http.MethodGet, "/api/rooms/"+rid+"/usage?month=last", "", http.StatusBadRequest)
	// A month with nothing in it reads as nothing, not as an error.
	var past roomUsageReply
	if err := json.Unmarshal(h.expect(aliceToken, http.MethodGet, "/api/rooms/"+rid+"/usage?month=2020-01", "", http.StatusOK), &past); err != nil {
		t.Fatal(err)
	}
	if past.Total.tokens() != 0 || past.Current || past.Month != "2020-01" {
		t.Fatalf("an empty month = %+v", past)
	}

	// The sums are read back from the ledger when the conversation is loaded
	// again; nothing else holds them.
	reloaded := openRoomAudit(roomAuditPath(h.mgr.transcriptPath(sid)))
	if total, by := reloaded.month(roomMonth(time.Now())); total.tokens() != 470 || by["bob"].tokens() != 350 || by["alice"].Runs != 1 {
		t.Fatalf("read back from the file: total %+v, by member %+v", total, by)
	}
}

// Steering hands the run to someone else for approvals; it does not move who
// the run is charged to. The ledger keeps who asked, who pushed in and who
// approved what.
func TestRoomRunStaysChargedToItsStarterWhenSteered(t *testing.T) {
	var mu sync.Mutex
	calls := 0
	h, agentID := newRoomHarness(t, func(int) (llm.Response, error) {
		mu.Lock()
		defer mu.Unlock()
		calls++
		if calls == 1 {
			return spending(toolTurn("write", `{"path":"report.md","content":"draft"}`), 200, 30), nil
		}
		return spending(textTurn("done"), 250, 10), nil
	})
	rid, sid := h.createRoom(aliceToken, agentID, "周报", "bob", "carol")
	sess := h.session(sid)

	long := "@Team Bot 写周报，" + strings.Repeat("要点很多", 40) + "结尾的秘密不该出现在审计里"
	h.askAgent(bobToken, sid, long)
	gate := waitPendingGate(t, sess)
	var queued struct {
		Item InboxItem `json:"item"`
	}
	if err := json.Unmarshal(h.expect(carolToken, http.MethodPost, "/api/sessions/"+sid+"/messages", studioBody(map[string]any{"prompt": "@Team Bot 标题改一下", "to_agent": true}), http.StatusAccepted), &queued); err != nil {
		t.Fatal(err)
	}
	h.control(carolToken, sid, map[string]any{"action": "inbox_steer", "id": queued.Item.ID, "revision": queued.Item.Revision}, http.StatusOK)
	// A refused decision leaves no line; the accepted one does.
	h.control(bobToken, sid, map[string]any{"action": "gate_decide", "gate_id": gate.GateID, "allow": true}, http.StatusForbidden)
	h.control(carolToken, sid, map[string]any{"action": "gate_decide", "gate_id": gate.GateID, "allow": true}, http.StatusOK)
	waitIdleRun(t, sess)

	usage, _ := h.roomUsage(aliceToken, rid)
	if len(usage.Members) != 1 || usage.Members[0].Username != "bob" || usage.Members[0].tokens() != 490 {
		t.Fatalf("the steered run was charged to %+v, want all 490 to bob who started it", usage.Members)
	}

	entries, _ := h.roomAuditOf(aliceToken, rid, "")
	// Newest first.
	for i := 1; i < len(entries); i++ {
		if entries[i-1].Seq <= entries[i].Seq {
			t.Fatalf("audit is not newest first: %v", auditKinds(entries))
		}
	}
	ask, ok := findAudit(entries, roomAuditAsk)
	if !ok || ask.Actor != "bob" || ask.RunID == "" {
		t.Fatalf("no line for bob asking: %v", auditKinds(entries))
	}
	if n := len([]rune(ask.Detail)); n > roomAuditExcerpt+1 || !strings.HasPrefix(ask.Detail, "@Team Bot 写周报") {
		t.Fatalf("the request's excerpt is %d characters: %q", n, ask.Detail)
	}
	for _, e := range entries {
		if strings.Contains(e.Detail, "秘密") || strings.Contains(e.Subject, "秘密") {
			t.Fatalf("the ledger kept more than the start of a request: %+v", e)
		}
	}
	if steer, ok := findAudit(entries, roomAuditSteer); !ok || steer.Actor != "carol" || steer.RunID != ask.RunID {
		t.Fatalf("no line for carol pushing in: %+v", steer)
	}
	approve, ok := findAudit(entries, roomAuditApprove)
	if !ok || approve.Actor != "carol" || approve.Subject != "write" || approve.Detail != "report.md" || approve.RunID != ask.RunID {
		t.Fatalf("the approval's line = %+v", approve)
	}
	approvals := 0
	for _, e := range entries {
		if e.Kind == roomAuditApprove || e.Kind == roomAuditDeny {
			approvals++
		}
	}
	if approvals != 1 {
		t.Fatalf("%d decisions on the ledger, want only the accepted one", approvals)
	}
	if spend, ok := findAudit(entries, roomAuditUsage); !ok || spend.Actor != "bob" || spend.Usage == nil || spend.Usage.Input+spend.Usage.Output != 490 {
		t.Fatalf("the run's spend line = %+v", spend)
	}
}

// A spent budget stops new work for the Agent and nothing else: chat goes on,
// what is queued still runs, and raising or lifting the budget opens the door
// again.
func TestRoomBudgetStopsNewRequestsOnly(t *testing.T) {
	h, agentID := newRoomHarness(t, func(int) (llm.Response, error) {
		return spending(textTurn("ok"), 90, 10), nil
	})
	rid, sid := h.createRoom(aliceToken, agentID, "周报", "bob")
	sess := h.session(sid)
	room := "/api/rooms/" + rid
	h.expect(aliceToken, http.MethodPatch, room, `{"participation":"mention"}`, http.StatusOK)

	// The budget is the owner's to set.
	h.expect(bobToken, http.MethodPatch, room, `{"budget_tokens":150}`, http.StatusForbidden)
	h.expect(aliceToken, http.MethodPatch, room, `{"budget_tokens":-1}`, http.StatusBadRequest)
	h.expect(aliceToken, http.MethodPatch, room, `{"budget_tokens":150}`, http.StatusOK)
	if got := h.roomAs(bobToken, rid).BudgetTokens; got != 150 {
		t.Fatalf("a member sees budget %d, want 150", got)
	}
	if got := h.systemEvents(sid); got[len(got)-1] != "budget:150" {
		t.Fatalf("the room was not told its budget: %v", got)
	}

	ask := func(bearer string) int {
		return h.statusOf(bearer, http.MethodPost, "/api/sessions/"+sid+"/messages", `{"prompt":"@Team Bot 做点事","to_agent":true}`)
	}
	// 100 spent of 150: still open. 200 of 150: closed, to the owner too.
	if got := ask(bobToken); got != http.StatusAccepted {
		t.Fatalf("first request under budget: %d", got)
	}
	waitIdleRun(t, sess)
	if got := ask(aliceToken); got != http.StatusAccepted {
		t.Fatalf("second request, 100 of 150 spent: %d", got)
	}
	waitIdleRun(t, sess)
	if usage, _ := h.roomUsage(bobToken, rid); usage.Total.tokens() != 200 || usage.BudgetTokens != 150 {
		t.Fatalf("usage after two runs = %+v", usage)
	}
	for _, bearer := range []string{bobToken, aliceToken} {
		resp := h.doAs(bearer, http.MethodPost, "/api/sessions/"+sid+"/messages", `{"prompt":"@Team Bot 再做一件","to_agent":true}`)
		body := readBody(t, resp)
		if resp.StatusCode != http.StatusForbidden || !strings.Contains(body, errRoomBudgetSpent.Error()) {
			t.Fatalf("a request over budget: %d %s", resp.StatusCode, body)
		}
	}
	h.control(bobToken, sid, map[string]any{"action": "inbox_send", "id": "room-" + randomID(8), "prompt": "排队的也不行", "mode": "queued"}, http.StatusForbidden)
	// Members still talk to each other: that costs nothing.
	h.postChat(bobToken, sid, "预算用完了，大家先聊着")

	// Raised, the room works again; lifted, there is no cap at all.
	h.expect(aliceToken, http.MethodPatch, room, `{"budget_tokens":1000}`, http.StatusOK)
	if got := ask(bobToken); got != http.StatusAccepted {
		t.Fatalf("after raising the budget: %d", got)
	}
	waitIdleRun(t, sess)
	h.expect(aliceToken, http.MethodPatch, room, `{"budget_tokens":250}`, http.StatusOK)
	if got := ask(bobToken); got != http.StatusForbidden {
		t.Fatalf("300 of 250 spent: %d", got)
	}
	h.expect(aliceToken, http.MethodPatch, room, `{"budget_tokens":0}`, http.StatusOK)
	if got := ask(bobToken); got != http.StatusAccepted {
		t.Fatalf("with no budget: %d", got)
	}
	waitIdleRun(t, sess)
}

// The ledger is the owner's to read. It notes changes to the room, its files
// and its settings beside the work itself, can be narrowed and paged, and
// goes away with the room.
func TestRoomAuditIsTheOwnersRecord(t *testing.T) {
	h, agentID := newRoomHarness(t, func(int) (llm.Response, error) {
		return spending(textTurn("ok"), 10, 5), nil
	})
	rid, sid := h.createRoom(aliceToken, agentID, "周报", "bob")
	sess := h.session(sid)
	room := "/api/rooms/" + rid

	h.expect(aliceToken, http.MethodPost, room+"/members", `{"username":"carol","role":"viewer"}`, http.StatusOK)
	h.expect(aliceToken, http.MethodPatch, room, `{"budget_tokens":100000}`, http.StatusOK)
	h.control(aliceToken, sid, map[string]any{"action": "set_policy", "mode": "standard"}, http.StatusOK)
	h.askAgent(bobToken, sid, "=SUM(A1:A9) 这样开头的请求")
	waitIdleRun(t, sess)
	// A member edits the room's files through the file panel.
	dir := "agents/" + agentID
	if err := os.WriteFile(filepath.Join(h.mgr.UserRoot(identity.RoomScope(rid)), "agents", agentID, "notes.md"), []byte("草稿"), 0o600); err != nil {
		t.Fatal(err)
	}
	h.expect(bobToken, http.MethodPut, "/api/files/content?room="+rid, studioBody(map[string]any{"path": dir + "/notes.md", "text": "第一版", "force": true}), http.StatusOK)
	// The same route on one's own files is nobody's business.
	h.statusOf(bobToken, http.MethodPut, "/api/files/content", studioBody(map[string]any{"path": "mine.md", "text": "私人的"}))
	h.uploadAs(bobToken, sid, "data.csv", []byte("a,b\n1,2\n"))

	entries, _ := h.roomAuditOf(aliceToken, rid, "")
	want := map[string]string{
		"member_added": "alice", roomAuditBudget: "alice", roomAuditPolicy: "alice", roomAuditAsk: "bob",
		roomAuditUsage: "bob", roomAuditFileSave: "bob", roomAuditUpload: "bob",
	}
	for kind, actor := range want {
		if e, ok := findAudit(entries, kind); !ok || e.Actor != actor {
			t.Errorf("no %q line by %s: %v", kind, actor, auditKinds(entries))
		}
	}
	if e, _ := findAudit(entries, "member_added"); e.Subject != "carol" {
		t.Errorf("who was added: %+v", e)
	}
	if e, _ := findAudit(entries, roomAuditPolicy); e.Detail != "standard" {
		t.Errorf("the policy change: %+v", e)
	}
	if e, _ := findAudit(entries, roomAuditFileSave); e.Subject != dir+"/notes.md" {
		t.Errorf("the saved file: %+v", e)
	}
	saves := 0
	for _, e := range entries {
		if e.Kind == roomAuditFileSave {
			saves++
		}
		if strings.Contains(e.Subject, "mine.md") {
			t.Errorf("a member's private file is on the room's ledger: %+v", e)
		}
	}
	if saves != 1 {
		t.Errorf("%d file saves on the ledger, want 1", saves)
	}

	// Narrowed and paged.
	if got, _ := h.roomAuditOf(aliceToken, rid, "?kind="+roomAuditUsage); len(got) != 1 || got[0].Usage == nil || got[0].Usage.Input != 10 {
		t.Fatalf("kind=usage: %+v", got)
	}
	if got, _ := h.roomAuditOf(aliceToken, rid, "?kind="+roomAuditAsk+","+roomAuditUsage); len(got) != 2 || got[0].Kind != roomAuditUsage || got[1].Kind != roomAuditAsk {
		t.Fatalf("kind=ask,usage: %v", auditKinds(got))
	}
	// An account is found on either side of a line: carol did nothing here,
	// but was added.
	if got, _ := h.roomAuditOf(aliceToken, rid, "?actor=carol"); len(got) != 1 || got[0].Kind != "member_added" {
		t.Fatalf("actor=carol: %v", auditKinds(got))
	}
	page, next := h.roomAuditOf(aliceToken, rid, "?limit=2")
	if len(page) != 2 || next != page[1].Seq {
		t.Fatalf("first page: %d entries, next %d", len(page), next)
	}
	rest, _ := h.roomAuditOf(aliceToken, rid, "?before="+strconv.FormatInt(next, 10))
	if len(rest) != len(entries)-2 || rest[0].Seq >= next {
		t.Fatalf("the page after: %d entries of %d", len(rest), len(entries))
	}

	// Only the owner reads it.
	h.expect(bobToken, http.MethodGet, room+"/audit", "", http.StatusForbidden)
	h.expect(carolToken, http.MethodGet, room+"/audit", "", http.StatusForbidden)
	h.expect(aliceToken, http.MethodPatch, room+"/members/bob", `{"role":"owner"}`, http.StatusOK)
	h.expect(aliceToken, http.MethodGet, room+"/audit", "", http.StatusForbidden)
	h.expect(bobToken, http.MethodGet, room+"/audit", "", http.StatusOK)

	// As a file to keep: a header, a row a line, and nothing a spreadsheet
	// would run.
	resp := h.doAs(bobToken, http.MethodGet, room+"/audit?format=csv", "")
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusOK || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/csv") {
		t.Fatalf("export: %d %s", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	rows, err := csv.NewReader(strings.NewReader(strings.TrimPrefix(body, "\xEF\xBB\xBF"))).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	all, _ := h.roomAuditOf(bobToken, rid, "")
	if len(rows) != len(all)+1 || rows[0][0] != "time" || rows[0][1] != "kind" {
		t.Fatalf("export has %d rows for %d entries; header %v", len(rows), len(all), rows[0])
	}
	formula := false
	for _, row := range rows[1:] {
		for _, cell := range row {
			if strings.HasPrefix(cell, "=") {
				t.Fatalf("a cell a spreadsheet would run: %q", cell)
			}
			formula = formula || strings.HasPrefix(cell, "'=SUM(")
		}
	}
	if !formula {
		t.Fatal("the request that began like a formula is missing from the export")
	}

	// The ledger goes with the room.
	path := roomAuditPath(h.mgr.transcriptPath(sid))
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("the ledger file: %v", err)
	}
	h.expect(bobToken, http.MethodDelete, "/api/sessions/"+sid, "", http.StatusNoContent)
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("the ledger outlived the room: %v", err)
	}
}

// The sums are kept by month, survive a torn last line, and pick the count up
// where the file left it.
func TestRoomAuditSumsByMonth(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.jsonl.room-audit.ndjson")
	a := openRoomAudit(path)
	october := time.Date(2026, 10, 31, 23, 0, 0, 0, time.Local).UnixMilli()
	november := time.Date(2026, 11, 1, 0, 30, 0, 0, time.Local).UnixMilli()
	for _, e := range []RoomAuditEntry{
		{TS: october, Kind: roomAuditUsage, Actor: "alice", Usage: &RoomAuditUsage{Input: 100, Output: 10}},
		{TS: november, Kind: roomAuditUsage, Actor: "alice", Usage: &RoomAuditUsage{Input: 30, Output: 3}},
		{TS: november, Kind: roomAuditUsage, Actor: "bob", Usage: &RoomAuditUsage{Input: 7, Output: 1}},
		{TS: november, Kind: roomAuditAsk, Actor: "bob", Detail: "not spend"},
	} {
		if err := a.append(e); err != nil {
			t.Fatal(err)
		}
	}
	// A crash mid-write leaves half a line; the next entry must not be lost
	// with it.
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(`{"seq":5,"ts":1,"kind":"usa`); err != nil {
		t.Fatal(err)
	}
	f.Close()

	b := openRoomAudit(path)
	if err := b.append(RoomAuditEntry{TS: november, Kind: roomAuditUsage, Actor: "bob", Usage: &RoomAuditUsage{Input: 2}}); err != nil {
		t.Fatal(err)
	}
	c := openRoomAudit(path)
	if total, by := c.month("2026-10"); total.tokens() != 110 || total.Runs != 1 || by["alice"].tokens() != 110 {
		t.Fatalf("October: %+v %+v", total, by)
	}
	if total, by := c.month("2026-11"); total.tokens() != 43 || by["alice"].tokens() != 33 || by["bob"].tokens() != 10 || by["bob"].Runs != 2 {
		t.Fatalf("November: %+v %+v", total, by)
	}
	if got := c.months(); len(got) != 2 || got[0] != "2026-11" || got[1] != "2026-10" {
		t.Fatalf("months = %v", got)
	}
	for n, want := range map[int64]string{0: "0", 999: "999", 1000: "1,000", 46841: "46,841", 1234567: "1,234,567", -1234: "-1,234"} {
		if got := groupDigits(n); got != want {
			t.Errorf("groupDigits(%d) = %q, want %q", n, got, want)
		}
	}
	entries, more := c.read(0, 100, "", "")
	if more || len(entries) != 5 || entries[0].Seq != 5 || entries[4].Seq != 1 {
		t.Fatalf("read back %d entries, more %v: %+v", len(entries), more, entries)
	}
}
