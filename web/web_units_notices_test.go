package web

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yosukeno/pogo/identity"
	"github.com/yosukeno/pogo/webunit"
)

func webUnitServiceEvent(name, kind string, version, restored int) webhookEvent {
	return webhookEvent{Dedup: name + kind, Kind: "service", What: kind, AgentID: "ag_1", Service: name, Version: version, Restored: restored}
}

// What a message says of services, alone, together and beside conversations.
func TestWebhookSaysWhatBecameOfAService(t *testing.T) {
	now := time.Date(2026, 11, 26, 9, 30, 0, 0, time.UTC)
	cfg := webhookConfig{Preset: webhookWeCom, Locale: "zh-CN", Origin: "https://pogo.example.test"}
	gone, back, over := webUnitServiceEvent("订单接口", webunit.NoticeGaveUp, 4, 0), webUnitServiceEvent("报表", webunit.NoticeRolledBack, 5, 3), webUnitServiceEvent("旧站", webunit.NoticeExpired, 0, 0)
	over.AgentID = ""
	labelled := back
	labelled.VersionLabel, labelled.RestoredLabel = "v26.11.26-rc.2", "v26.11.25-rc.1"
	done := webhookEvent{Kind: "finished", What: "done", Session: "s1", AgentID: "ag_1", Agent: "代码讲解"}
	failed := webhookEvent{Kind: "finished", What: "failed", Session: "s1", Agent: "代码讲解"}
	many := []webhookEvent{}
	for i := range 7 {
		many = append(many, webUnitServiceEvent(fmt.Sprintf("站%d", i), webunit.NoticeGaveUp, 1, 0))
	}
	for _, c := range []struct {
		locale string
		events []webhookEvent
		want   string
	}{
		{"zh-CN", []webhookEvent{gone}, "Pogo · 订单接口 · 停了，没有再拉起\nWeb 服务 · v4.0.0\n打开：https://pogo.example.test/manage/agents/ag_1/chat"},
		{"zh-CN", []webhookEvent{back}, "Pogo · 报表 · 新的一版没启动起来，已退回\nWeb 服务 · v5.0.0 → v3.0.0\n打开：https://pogo.example.test/manage/agents/ag_1/chat"},
		{"zh-CN", []webhookEvent{webUnitServiceEvent("订单接口", webunit.NoticeRestoreInterrupted, 4, 0)}, "Pogo · 订单接口 · 恢复数据被打断，服务停着\nWeb 服务 · v4.0.0\n打开：https://pogo.example.test/manage/agents/ag_1/chat"},
		{"zh-CN", []webhookEvent{over}, "Pogo · 旧站 · 运行时间到了，已停止\nWeb 服务\n打开：https://pogo.example.test/manage"},
		{"zh-CN", []webhookEvent{gone, back}, "Pogo · 2 个 Web 服务有新情况\n订单接口 · 停了，没有再拉起\n报表 · 新的一版没启动起来，已退回\n打开：https://pogo.example.test/manage"},
		{"zh-CN", []webhookEvent{done, gone, failed}, "Pogo · 1 个会话有新进展\n1 个已完成，1 个出错停下。\n订单接口 · 停了，没有再拉起\n打开：https://pogo.example.test/manage"},
		{"zh-CN", many, "Pogo · 7 个 Web 服务有新情况\n站0 · 停了，没有再拉起\n站1 · 停了，没有再拉起\n站2 · 停了，没有再拉起\n站3 · 停了，没有再拉起\n站4 · 停了，没有再拉起\n…\n打开：https://pogo.example.test/manage"},
		{"en", []webhookEvent{back}, "Pogo · 报表 · went back to the previous version: the new one did not start\nWeb service · v5.0.0 → v3.0.0\nOpen: https://pogo.example.test/manage/agents/ag_1/chat"},
		// A version is what it is called, the same in every language.
		{"zh-CN", []webhookEvent{labelled}, "Pogo · 报表 · 新的一版没启动起来，已退回\nWeb 服务 · v26.11.26-rc.2 → v26.11.25-rc.1\n打开：https://pogo.example.test/manage/agents/ag_1/chat"},
		{"de", []webhookEvent{labelled}, "Pogo · 报表 · läuft wieder mit der vorherigen Version: die neue startete nicht\nWeb-Dienst · v26.11.26-rc.2 → v26.11.25-rc.1\nÖffnen: https://pogo.example.test/manage/agents/ag_1/chat"},
	} {
		cfg.Locale = c.locale
		if got := composeWebhook(cfg, c.events, nil, now).text; got != c.want {
			t.Errorf("got\n%s\nwant\n%s", got, c.want)
		}
	}
	items, _ := json.Marshal(composeWebhook(cfg, []webhookEvent{back}, nil, now).items)
	if string(items) != `[{"agent":"","kind":"service","restored_version":3,"restored_version_label":"v3.0.0","service":"报表","url":"https://pogo.example.test/manage/agents/ag_1/chat","version":5,"version_label":"v5.0.0","what":"rolled-back"}]` {
		t.Errorf("%s", items)
	}
	for locale := range webhookLocales {
		w := webhookWordsFor(locale)
		for _, kind := range []string{webunit.NoticeGaveUp, webunit.NoticeExpired, webunit.NoticeRolledBack, webunit.NoticeRestoreInterrupted} {
			if w.unit[kind] == "" || w.service == "" || !strings.Contains(w.services(7), "7") || w.services(1) == "" {
				t.Errorf("%s has no words for %s", locale, kind)
			}
		}
	}
}

// Either kind an account asked for brings it word of its services.
func TestWebhookTellsOfServicesWhateverKindIsOn(t *testing.T) {
	rig := newWebhookRig(t)
	for i, kinds := range []webhookKinds{{Waiting: true}, {Finished: true}, {Waiting: true, Finished: true}, {}} {
		rig.store.mu.Lock()
		rig.store.cfgs["acct"] = webhookConfig{Preset: webhookWeCom, URL: secretURL, Kinds: kinds, Locale: "zh-CN"}
		rig.store.mu.Unlock()
		before := rig.count()
		rig.n.observe("acct", webUnitServiceEvent(fmt.Sprint("站", i), webunit.NoticeGaveUp, 1, 0))
		if kinds == (webhookKinds{}) {
			time.Sleep(80 * time.Millisecond)
			if rig.count() != before {
				t.Fatal("sent to an account that wants nothing")
			}
			continue
		}
		webhookWaitFor(t, "the message", func() bool { return rig.count() == before+1 })
	}
}

// A service that stopped by itself: the account's pages are nudged, its list of
// notices has it, and while no page of theirs is there their webhook says so.
func TestWebUnitsTellTheirOwnerOnce(t *testing.T) {
	w := newWebUnitHarness(t)
	hooks := w.psrv.webhooks
	hooks.off, hooks.delay = false, 30*time.Millisecond
	var mu sync.Mutex
	var sent []string
	hooks.do = func(_ context.Context, req *http.Request) (*http.Response, error) {
		body, _ := io.ReadAll(req.Body)
		mu.Lock()
		defer mu.Unlock()
		sent = append(sent, string(body))
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"errcode":0}`))}, nil
	}
	messages := func() []string { mu.Lock(); defer mu.Unlock(); return append([]string{}, sent...) }
	for _, name := range []string{"alice", "bob"} {
		scope := identity.LocalScope(name)
		if err := hooks.store.Save(sessionResultOwnerKey(&scope), webhookConfig{Preset: webhookWeCom, URL: secretURL, Kinds: webhookKinds{Waiting: true}, Locale: "zh-CN"}); err != nil {
			t.Fatal(err)
		}
	}
	notices := func(bearer, query string) []any {
		return w.call(bearer, http.MethodGet, "/api/web-units/notices"+query, nil, http.StatusOK)["notices"].([]any)
	}
	end := func(id, state string) {
		w.runner.mu.Lock()
		clear(w.runner.running)
		w.runner.mu.Unlock()
		waitFor(t, 5*time.Second, func() bool {
			return w.call(aliceToken, http.MethodGet, "/api/web-units/"+id, nil, http.StatusOK)["state"] == state
		})
	}
	id := w.imported(aliceToken, webUnitProject(), true)["id"].(string)
	w.ready(aliceToken, id)
	if list := notices(aliceToken, ""); len(list) != 0 {
		t.Fatal(list)
	}
	end(id, "interrupted")
	waitFor(t, 5*time.Second, func() bool { return len(messages()) == 1 })
	if got := messages()[0]; !strings.Contains(got, `Pogo · 演示 · 停了，没有再拉起\nWeb 服务 · `+labelToday(1)) {
		t.Fatal(got)
	}
	list := notices(aliceToken, "?agent="+w.agent)
	if len(list) != 1 {
		t.Fatal(list)
	}
	if n := list[0].(map[string]any); n["unit_id"] != id || n["name"] != "演示" || n["agent"] != w.agent || n["kind"] != "gave-up" || n["version"] != float64(1) || n["id"] == "" || n["at"] == "" {
		t.Fatal(n)
	}
	for who, query := range map[string]string{bobToken: "", aliceToken: "?agent=ag_other"} {
		if list := notices(who, query); len(list) != 0 {
			t.Fatal(list)
		}
	}
	// With a page of theirs it is the page that says so.
	nudges, others := w.nudgesFor(aliceToken), w.nudgesFor(bobToken)
	w.call(aliceToken, http.MethodPost, "/api/web-units/"+id+"/start", map[string]any{}, http.StatusOK)
	w.ready(aliceToken, id)
	end(id, "interrupted")
	deadline := time.After(5 * time.Second)
	for told := false; !told; {
		select {
		case n := <-nudges:
			told = n.Kind == nudgeWebUnit && n.What == webunit.NoticeGaveUp
			if n.Kind == nudgeWebUnit && n.UnitID != id {
				t.Fatalf("%+v", n)
			}
		case <-deadline:
			t.Fatal("the account's pages were not told")
		}
	}
	time.Sleep(150 * time.Millisecond)
	if got := messages(); len(got) != 1 || len(notices(aliceToken, "")) != 2 {
		t.Fatalf("%v", got)
	}
	select {
	case n := <-others:
		t.Fatalf("another account was told: %+v", n)
	default:
	}
}

// A page that is out of sight and shows notifications itself asks with notify=1.
func TestWebUnitNoticesAreAskedForByAPageOutOfSight(t *testing.T) {
	w := newWebUnitHarness(t)
	scope := identity.LocalScope("alice")
	key := sessionResultOwnerKey(&scope)
	w.call(aliceToken, http.MethodGet, "/api/web-units/notices", nil, http.StatusOK)
	if w.psrv.webhooks.present(key) {
		t.Fatal("a page that only looked counts as one that tells")
	}
	w.call(aliceToken, http.MethodGet, "/api/web-units/notices?notify=1", nil, http.StatusOK)
	if !w.psrv.webhooks.present(key) {
		t.Fatal("a page that tells does not count as one")
	}
	if status, _, _ := w.send("", http.MethodGet, "/api/web-units/notices", "", nil); status != http.StatusUnauthorized {
		t.Fatalf("%d without an account", status)
	}
}
