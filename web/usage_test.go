package web

// The usage ledger and the usage page's endpoints (usage_ledger.go,
// usage_meter.go, usage_api.go).

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yosukeno/pogo/config"
	"github.com/yosukeno/pogo/identity"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

type usageClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *usageClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *usageClock) set(t time.Time) {
	c.mu.Lock()
	c.t = t
	c.mu.Unlock()
}

func usageCost(v float64) *float64 { return &v }

func usageTotal(rows []usageDayRow) usageSum {
	var s usageSum
	for _, r := range rows {
		s.merge(r.usageSum)
	}
	return s
}

// A day's calls are summed when the day closes; the sums outlive the
// per-call file, and a restart reads back what was there.
func TestUsageLedgerClosesDaysAndReadsThemBack(t *testing.T) {
	dir := t.TempDir()
	day1 := time.Date(2026, 11, 16, 10, 0, 0, 0, time.Local)
	clock := &usageClock{t: day1}
	book, err := openUsageBook(dir, clock.now)
	if err != nil {
		t.Fatal(err)
	}
	alice, bob := identity.LocalSubject("alice"), identity.LocalSubject("bob")
	book.record(usageRecord{Account: alice, Agent: "a1", Line: "kimi", Model: "k3", Calls: 1, Input: 1000, CacheRead: 800, Output: 50, MS: 1200, Cost: usageCost(0.5)})
	book.record(usageRecord{Account: alice, Agent: "a1", Line: "kimi", Model: "k3", Calls: 1, Input: 2000, Output: 70, MS: 800, Cost: usageCost(1.25)})
	book.record(usageRecord{Account: bob, Agent: "a2", Line: "zhipu", Model: "g5", Calls: 1, Input: 300, Output: 30, MS: 400})
	book.record(usageRecord{Account: bob, Agent: "a2", Line: "zhipu", Model: "g5", Child: true, Calls: 4, Input: 5000, Output: 600})

	d1 := day1.Format(usageDayLayout)
	rows := book.rows(d1, d1, nil)
	if len(rows) != 2 {
		t.Fatalf("day one has %d rows, want one per account, Agent, line and model: %+v", len(rows), rows)
	}
	a := rows[0]
	if a.Account != alice {
		a = rows[1]
	}
	if a.Calls != 2 || a.Input != 3000 || a.CacheRead != 800 || a.Output != 120 || a.MS != 2000 || a.Cost != 1.75 || a.PricedCalls != 2 {
		t.Fatalf("alice's day = %+v", a)
	}
	if got := book.rows(d1, d1, func(k usageKey) bool { return k.Account == bob }); len(got) != 1 || got[0].Calls != 5 || got[0].SubagentCalls != 4 || got[0].PricedCalls != 0 || got[0].Cost != 0 {
		t.Fatalf("bob's day, with a subagent's report and no price = %+v", got)
	}

	day2 := day1.Add(20 * time.Hour)
	clock.set(day2)
	book.record(usageRecord{Account: alice, Agent: "a1", Line: "kimi", Model: "k3", Calls: 1, Input: 10, Output: 1})
	d2 := day2.Format(usageDayLayout)
	if _, err := os.Stat(usageMonthPath(dir, d1[:7])); err != nil {
		t.Fatalf("closing day one wrote no month file: %v", err)
	}
	before := book.rows(d1, d2, nil)
	book.close()

	reopened, err := openUsageBook(dir, clock.now)
	if err != nil {
		t.Fatal(err)
	}
	after := reopened.rows(d1, d2, nil)
	if len(after) != len(before) || usageTotal(after) != usageTotal(before) {
		t.Fatalf("after a restart: %+v, before: %+v", after, before)
	}
	reopened.close()

	// Forty days on: day one's per-call file is gone, its sums are not, and
	// day two, which nobody closed, was summed when the server started.
	later := day1.AddDate(0, 0, 40)
	clock.set(later)
	old, err := openUsageBook(dir, clock.now)
	if err != nil {
		t.Fatal(err)
	}
	defer old.close()
	if _, err := os.Stat(usageCallsPath(dir, d1)); !os.IsNotExist(err) {
		t.Fatalf("day one's calls were kept past %d days: %v", usageKeepCallDays, err)
	}
	if got := old.rows(d1, d2, nil); usageTotal(got) != usageTotal(before) {
		t.Fatalf("sums forty days on: %+v, want %+v", usageTotal(got), usageTotal(before))
	}
	if got := old.rows(later.Format(usageDayLayout), later.Format(usageDayLayout), nil); len(got) != 0 {
		t.Fatalf("a day without calls has rows: %+v", got)
	}
}

// A line's window is reported once when it goes past 80%, not on every call
// after, not again after a restart, and again only once it has fallen below
// 70% and gone past 80% anew.
func TestUsageQuotaWarnsOnceAtEightyPercent(t *testing.T) {
	dir := t.TempDir()
	start := time.Date(2026, 11, 16, 9, 0, 0, 0, time.Local)
	clock := &usageClock{t: start}
	book, err := openUsageBook(dir, clock.now)
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var alerts []usageAlert
	book.setNotify(func(a usageAlert) {
		mu.Lock()
		alerts = append(alerts, a)
		mu.Unlock()
	})
	count := func() int {
		mu.Lock()
		defer mu.Unlock()
		return len(alerts)
	}
	if err := book.setQuotas([]usageQuota{
		{Line: "kimi", Hours: 5, Metric: usageMetricRequests, Limit: 10},
		{Line: "kimi", Hours: 24, Metric: usageMetricTokens, Limit: 1_000_000},
	}); err != nil {
		t.Fatal(err)
	}
	call := func() {
		book.record(usageRecord{Line: "kimi", Model: "k3", Calls: 1, Input: 100, Output: 10})
		clock.set(clock.now().Add(time.Minute))
	}
	for i := 0; i < 7; i++ {
		call()
	}
	if count() != 0 {
		t.Fatalf("reported at 70%%: %+v", alerts)
	}
	call()
	if count() != 1 || alerts[0].Line != "kimi" || alerts[0].Hours != 5 || alerts[0].Percent != 80 || alerts[0].State != "warn" {
		t.Fatalf("at 80%%: %+v", alerts)
	}
	call()
	call()
	call()
	if count() != 1 {
		t.Fatalf("reported again past 80%%: %+v", alerts)
	}
	wins := book.windows()
	if len(wins) != 2 || wins[0].State != "over" || wins[0].Used != 11 || wins[0].Since == 0 || wins[1].State != "ok" {
		t.Fatalf("windows at 110%%: %+v", wins)
	}
	book.close()

	book, err = openUsageBook(dir, clock.now)
	if err != nil {
		t.Fatal(err)
	}
	defer book.close()
	book.setNotify(func(a usageAlert) {
		mu.Lock()
		alerts = append(alerts, a)
		mu.Unlock()
	})
	call()
	if count() != 1 {
		t.Fatalf("reported again after a restart: %+v", alerts)
	}
	if wins := book.windows(); wins[0].Used != 12 {
		t.Fatalf("a restart lost the window's calls: %+v", wins[0])
	}

	// Six hours on the five-hour window is empty and re-armed.
	clock.set(clock.now().Add(6 * time.Hour))
	if wins := book.windows(); wins[0].Used != 0 || wins[0].State != "ok" || wins[0].Since != 0 {
		t.Fatalf("an emptied window: %+v", wins[0])
	}
	for i := 0; i < 8; i++ {
		call()
	}
	if count() != 2 {
		t.Fatalf("a re-armed window going past 80%% again: %+v", alerts)
	}

	for _, bad := range [][]usageQuota{
		{{Line: "kimi", Hours: 0, Metric: usageMetricRequests, Limit: 1}},
		{{Line: "kimi", Hours: usageMaxWindowHours + 1, Metric: usageMetricRequests, Limit: 1}},
		{{Line: "kimi", Hours: 5, Metric: "calls", Limit: 1}},
		{{Line: "kimi", Hours: 5, Metric: usageMetricCost, Limit: 0}},
		{{Line: "", Hours: 5, Metric: usageMetricCost, Limit: 1}},
		{{Line: "kimi", Hours: 5, Metric: usageMetricTokens, Limit: 1}, {Line: "kimi", Hours: 5, Metric: usageMetricTokens, Limit: 2}},
	} {
		if err := book.setQuotas(bad); err == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
	if got := book.quotaList(); len(got) != 2 {
		t.Fatalf("a refused list replaced the quotas: %+v", got)
	}
}

// The meter is transparent to the one place that asks what kind of client
// it has.
func TestMeteredClientEstimatesLikeTheClientUnderIt(t *testing.T) {
	inner := llm.New(llm.Options{Model: "m", Compatibility: llm.Compatibility{PreserveReasoning: true}})
	wrapped := &meteredClient{Client: inner}
	history := []llm.Message{{Role: llm.RoleAssistant, Content: []llm.Block{{Type: llm.BlockThinking, Text: strings.Repeat("思", 400)}, {Type: llm.BlockText, Text: "ok"}}}}
	if got, want := llm.EstimateTokensFor(wrapped, history), llm.EstimateTokensFor(inner, history); got != want {
		t.Fatalf("estimate through the meter = %d, without it %d", got, want)
	}
}

const opsToken = "atk-ops-admin-fixed-32-chars-exampl"

type usageReply struct {
	Admin    bool                `json:"admin"`
	Self     string              `json:"self"`
	Accounts []usageAccountLabel `json:"accounts"`
	Agents   []usageAgentLabel   `json:"agents"`
	Rows     []usageDayRow       `json:"rows"`
	Total    usageSum            `json:"total"`
}

func (h *muHarness) usageOf(bearer, query string) usageReply {
	h.t.Helper()
	var out usageReply
	if err := json.Unmarshal(h.expect(bearer, http.MethodGet, "/api/usage"+query, "", http.StatusOK), &out); err != nil {
		h.t.Fatal(err)
	}
	return out
}

// Every call is written against whom it was made for, the conversation's
// owner or in a room whoever asked; an account reads its own usage and no
// one else's, an administrator everyone's; quotas are set by administrators,
// and only they are told when a line goes past 80%.
func TestUsagePageReadsOwnUsageAndAdministratorsReadAll(t *testing.T) {
	h, agentID := newRoomHarness(t, func(int) (llm.Response, error) {
		return spending(textTurn("ok"), 100, 20), nil
	})
	config.SetCatalogForTest([]config.Model{{ID: "k3", Provider: "kimi", ContextWindow: 200_000, Price: &llm.Price{Input: 2, Output: 8}}})
	h.armUsers(map[string]userRecord{
		"alice": {Username: "alice", Token: aliceToken},
		"bob":   {Username: "bob", Token: bobToken},
		"carol": {Username: "carol", Token: carolToken},
		"ops":   {Username: "ops", Token: opsToken, Admin: true},
	})
	alice, bob := identity.LocalSubject("alice"), identity.LocalSubject("bob")

	sid := h.studioConversationAs(aliceToken, agentID)
	h.expect(aliceToken, http.MethodPost, "/api/sessions/"+sid+"/messages", studioBody(map[string]any{"prompt": "你好"}), http.StatusAccepted)
	waitIdleRun(t, h.session(sid))
	_, roomSID := h.createRoom(aliceToken, agentID, "周报", "bob")
	h.askAgent(bobToken, roomSID, "@Team Bot 第二件事")
	waitIdleRun(t, h.session(roomSID))

	mine := h.usageOf(aliceToken, "")
	if mine.Admin || mine.Self != alice || len(mine.Rows) == 0 {
		t.Fatalf("alice's view: %+v", mine)
	}
	for _, row := range mine.Rows {
		if row.Account != alice {
			t.Fatalf("alice was shown another account's row: %+v", row)
		}
	}
	if mine.Total.Calls != 1 || mine.Total.Input != 100 || mine.Total.Output != 20 || mine.Total.PricedCalls != 1 || mine.Total.Cost != (100*2+20*8)/1e6 {
		t.Fatalf("alice's total = %+v", mine.Total)
	}
	if row := mine.Rows[0]; row.Agent != agentID || row.Line != "kimi" || row.Model != "k3" || row.Day != time.Now().Format(usageDayLayout) {
		t.Fatalf("alice's row = %+v", row)
	}
	if len(mine.Agents) != 1 || mine.Agents[0].ID != agentID || mine.Agents[0].Name != "Team Bot" {
		t.Fatalf("Agent labels = %+v", mine.Agents)
	}
	if len(mine.Accounts) != 1 || mine.Accounts[0].Name != "alice" {
		t.Fatalf("account labels in alice's view = %+v", mine.Accounts)
	}
	// In the room the run was bob's: he asked, so it is charged to him and
	// not to the room or its owner.
	if b := h.usageOf(bobToken, ""); b.Total.Calls != 1 || len(b.Rows) != 1 || b.Rows[0].Account != bob || b.Rows[0].Agent != agentID {
		t.Fatalf("bob's view: %+v", b)
	}
	if c := h.usageOf(carolToken, ""); c.Total.Calls != 0 || len(c.Rows) != 0 {
		t.Fatalf("carol, who made no calls: %+v", c)
	}
	for _, path := range []string{"/api/usage", "/api/usage/lines"} {
		if resp := h.doAs("", http.MethodGet, path, ""); resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("GET %s without a credential: %d", path, resp.StatusCode)
		}
	}
	h.expect(aliceToken, http.MethodGet, "/api/usage?account="+bob, "", http.StatusForbidden)
	h.expect(aliceToken, http.MethodGet, "/api/usage?account="+alice, "", http.StatusOK)
	h.expect(aliceToken, http.MethodGet, "/api/usage?from=2026-1-1", "", http.StatusBadRequest)
	h.expect(aliceToken, http.MethodGet, "/api/usage?from=2026-11-16&to=2026-11-10", "", http.StatusBadRequest)
	h.expect(aliceToken, http.MethodGet, "/api/usage?from=2026-01-01&to=2026-11-10", "", http.StatusBadRequest)

	all := h.usageOf(opsToken, "")
	if !all.Admin || all.Total.Calls != 2 {
		t.Fatalf("the administrator's view: %+v", all)
	}
	named := map[string]string{}
	for _, a := range all.Accounts {
		named[a.ID] = a.Name
	}
	if named[alice] != "alice" || named[bob] != "bob" {
		t.Fatalf("account labels for the administrator = %+v", all.Accounts)
	}
	if only := h.usageOf(opsToken, "?account="+bob); only.Total.Calls != 1 || only.Rows[0].Account != bob {
		t.Fatalf("the administrator narrowed to bob: %+v", only)
	}

	// Quotas: administrators only, on a configured line.
	h.expect(aliceToken, http.MethodPut, "/api/usage/quotas", `{"quotas":[]}`, http.StatusForbidden)
	h.expect(opsToken, http.MethodPut, "/api/usage/quotas", `{"quotas":[{"line":"nope","hours":5,"metric":"requests","limit":3}]}`, http.StatusBadRequest)
	h.expect(opsToken, http.MethodPut, "/api/usage/quotas", `{"quotas":[{"line":"kimi","hours":5,"metric":"requests","limit":0}]}`, http.StatusBadRequest)
	h.expect(opsToken, http.MethodPut, "/api/usage/quotas", `{"quotas":[{"line":"kimi","hours":5,"metric":"requests","limit":3}]}`, http.StatusOK)

	opsNudges, aliceNudges := h.nudgesFor(opsToken), h.nudgesFor(aliceToken)
	h.expect(aliceToken, http.MethodPost, "/api/sessions/"+sid+"/messages", studioBody(map[string]any{"prompt": "再来"}), http.StatusAccepted)
	waitIdleRun(t, h.session(sid))
	waitUsageNudge(t, opsNudges, true)
	waitUsageNudge(t, aliceNudges, false)

	var adminLines, aliceLines struct {
		Lines []map[string]any `json:"lines"`
	}
	if err := json.Unmarshal(h.expect(opsToken, http.MethodGet, "/api/usage/lines", "", http.StatusOK), &adminLines); err != nil {
		t.Fatal(err)
	}
	var kimi, zhipu map[string]any
	for _, l := range adminLines.Lines {
		switch l["line"] {
		case "kimi":
			kimi = l
		case "zhipu":
			zhipu = l
		}
	}
	if kimi == nil || zhipu == nil || zhipu["configured"] != true || len(zhipu["windows"].([]any)) != 0 {
		t.Fatalf("the administrator's lines: %+v", adminLines.Lines)
	}
	win := kimi["windows"].([]any)[0].(map[string]any)
	if win["used"] != float64(3) || win["limit"] != float64(3) || win["percent"] != float64(100) || win["state"] != "over" || win["since"] == nil {
		t.Fatalf("the kimi window for the administrator: %+v", win)
	}
	raw := h.expect(aliceToken, http.MethodGet, "/api/usage/lines", "", http.StatusOK)
	if err := json.Unmarshal(raw, &aliceLines); err != nil {
		t.Fatal(err)
	}
	if len(aliceLines.Lines) != 1 || aliceLines.Lines[0]["line"] != "kimi" {
		t.Fatalf("alice's lines: %s", raw)
	}
	seen := aliceLines.Lines[0]["windows"].([]any)[0].(map[string]any)
	if seen["percent"] != float64(100) || seen["state"] != "over" {
		t.Fatalf("alice's view of the window: %+v", seen)
	}
	for _, hidden := range []string{"used", "limit", "since"} {
		if _, ok := seen[hidden]; ok {
			t.Fatalf("alice was shown the window's %s: %s", hidden, raw)
		}
	}
}

func waitUsageNudge(t *testing.T, nudges <-chan activityNudge, want bool) {
	t.Helper()
	deadline := time.After(2 * time.Second)
	if !want {
		deadline = time.After(300 * time.Millisecond)
	}
	for {
		select {
		case n := <-nudges:
			if n.Kind == "usage" {
				if !want {
					t.Fatalf("a usage nudge reached an account that is not an administrator: %+v", n)
				}
				return
			}
		case <-deadline:
			if want {
				t.Fatal("no usage nudge reached the administrator")
			}
			return
		}
	}
}

// A subagent's own report is written once, as its calls, on its line.
func TestSubagentReportIsWrittenToTheLedger(t *testing.T) {
	h := newMultiuserHarness(t, func(int) (llm.Response, error) { return textTurn("ok"), nil })
	sid := h.createAs(aliceToken)
	s := h.session(sid)
	s.recordChildUsage(tools.SubagentDetails{Model: "k3", Turns: 3, InputTok: 1000, OutTok: 200})
	s.recordChildUsage(tools.SubagentDetails{Model: "k3"})
	day := h.mgr.usage.todayDay()
	rows := h.mgr.usage.rows(day, day, nil)
	if len(rows) != 1 {
		t.Fatalf("rows = %+v", rows)
	}
	r := rows[0]
	if r.Account != identity.LocalSubject("alice") || r.Agent != "" || r.Line != "kimi" || r.Model != "k3" || r.Calls != 3 || r.SubagentCalls != 3 || r.Input != 1000 || r.Output != 200 {
		t.Fatalf("the subagent's row = %+v", r)
	}
	if entries, _ := filepath.Glob(filepath.Join(h.mgr.cfg.SessionDir, ".usage", "calls-*.ndjson")); len(entries) != 1 {
		t.Fatalf("calls files = %v", entries)
	}
}
