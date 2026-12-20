package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/yosukeno/pogo/agent"
	"github.com/yosukeno/pogo/identity"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/mcpobserve"
	"github.com/yosukeno/pogo/tools"
	"github.com/yosukeno/pogo/webservice"
	"github.com/yosukeno/pogo/webunit"
)

// callTurn is a model's turn that calls a tool, under an id of its own.
func callTurn(id, args string) llm.Response {
	turn := toolTurn(tools.WebServiceName, args)
	turn.Message.Content[0].ID = id
	return turn
}

// wakeNotes are the notes a conversation was woken with, in order.
func wakeNotes(sess *Session) []string {
	sess.mu.Lock()
	defer sess.mu.Unlock()
	out := []string{}
	for _, m := range sess.store.Messages(sess.store.Head()) {
		if m.Role != llm.RoleUser {
			continue
		}
		for _, block := range m.Content {
			if block.Type == llm.BlockText && strings.HasPrefix(block.Text, bgNotificationMarker) && strings.Contains(block.Text, "\nWeb service: ") {
				out = append(out, block.Text)
			}
		}
	}
	return out
}

// gateAutoRules are the rules under which a call went through without a card.
func gateAutoRules(sess *Session, call string) []string {
	h := sess.Hub()
	h.mu.Lock()
	defer h.mu.Unlock()
	out := []string{}
	for _, e := range h.log {
		if e.Type == EvGateAuto && e.CallID == call {
			out = append(out, e.Rule)
		}
	}
	return out
}

// stop has the service stop by itself, and waits until it is seen to have.
func (d *serviceDesk) stop() {
	d.t.Helper()
	d.runner.mu.Lock()
	clear(d.runner.running)
	d.runner.mu.Unlock()
	d.wait("its end", func(v webunit.View) bool { return v.State == "interrupted" })
}

// The walk the owner never sees until they come back: the service stops; in
// the conversation that worked on it a note says so and a run answers it; the
// Agent looks at its status and its log and proposes a fix; nobody can confirm
// that, so nothing is put into use, and what it found is left in the
// conversation. The owner's notice leads there.
func TestAnAgentLooksIntoAServiceThatStopped(t *testing.T) {
	turns := make([]llm.Response, 5)
	d := newServiceDesk(t, turns, func(c *Config) { c.WakeServiceAgents = true })
	turns[0] = callTurn("w1", fmt.Sprintf(`{"action":"status","service_id":%q}`, d.unit))
	turns[1] = callTurn("w2", fmt.Sprintf(`{"action":"logs","service_id":%q}`, d.unit))
	// A copy of its own is taken without a card, though the conversation asks about commands (61 D).
	turns[2] = callTurn("w2b", fmt.Sprintf(`{"action":"checkout","operation_id":"wake-copy","service_id":%q,"project_root":"look"}`, d.unit))
	turns[3] = callTurn("w3", `{"action":"propose","operation_id":"fix-1","project_root":"copy","message":"start the server again after a crash"}`)
	turns[4] = textTurn("服务停了：日志里只有 owned-service-output。我在 copy 里改好了，提成了第 2 版，没人能确认，等你回来决定。")
	d.changed("package main // fixed\n")
	sess := d.session(d.sid)
	d.stop()
	waitFor(t, 10*time.Second, func() bool { return len(wakeNotes(sess)) == 1 })
	waitFor(t, 10*time.Second, func() bool {
		d.capture.mu.Lock()
		defer d.capture.mu.Unlock()
		return d.capture.turns >= len(turns)
	})
	waitIdleRun(t, sess)
	note := wakeNotes(sess)[0]
	for _, want := range []string{"[SYSTEM NOTIFICATION - NOT USER INPUT]", "Web service: " + d.unit, `Name: "演示"`, "Event: gave-up", "Version: " + labelToday(1), "\nAt: ", "What happened: it stopped", "is refused, or kept as a request", "in Chinese (Simplified)", "</task-notification>"} {
		if !strings.Contains(note, want) {
			t.Fatalf("the note has no %q:\n%s", want, note)
		}
	}
	if strings.Contains(note, "Owner present") || strings.Contains(note, "Asked by") {
		t.Fatal(note)
	}
	if mode := sess.Policy().State().Mode; mode != string(ModeStandard) {
		t.Fatalf("the conversation does not ask about commands: %s", mode)
	}
	// It reached the tool, which answered that the conversation has a copy already.
	if rules := gateAutoRules(sess, "w2b"); fmt.Sprint(rules) != "[run]" {
		t.Fatalf("the copy was not taken without a card: %v", rules)
	}
	told := toldTheModel(d.capture)
	for _, want := range []string{"owned-service-output", `\"state\":\"interrupted\"`, `\"state\":\"pending\"`, "waits for the owner", `\"reason\":\"shared-copy\"`} {
		if !strings.Contains(told, want) {
			t.Fatalf("the model was not told %s: %s", want, told)
		}
	}
	// The fix waits for its owner, who is told of it; nothing is put into use.
	if requests := d.requests(); len(requests) != 1 || requests[0].State != webunit.RequestPending {
		t.Fatalf("%+v", requests)
	}
	if v := d.view(); v.LatestVersion != 2 || v.CurrentVersion != 1 {
		t.Fatalf("%+v", v)
	}
	if proposed, err := d.host.WaitingNotices(context.Background(), serviceDeskOwner, nil); err != nil || len(proposed) != 1 {
		t.Fatalf("%+v %v", proposed, err)
	}
	// Its page says that the Agent looked into it, and left one request.
	var notices []webunit.Notice
	waitFor(t, 5*time.Second, func() bool {
		notices, _ = d.host.Notices(context.Background(), serviceDeskOwner, nil)
		return len(notices) == 1 && notices[0].Wake != nil && notices[0].Wake.State == webunit.WakeDone
	})
	if w := notices[0].Wake; w.Session != d.sid || w.Requests != 1 || w.ByOwner {
		t.Fatalf("%+v", w)
	}
	// What the run could do without a card went with it.
	left := 0
	sess.gate.runAllows.Range(func(any, any) bool { left++; return true })
	if left != 0 {
		t.Fatal("what the run could do without a card outlived it")
	}
	// Once: looking at it again asks nothing.
	time.Sleep(200 * time.Millisecond)
	if notes := wakeNotes(sess); len(notes) != 1 {
		t.Fatalf("asked %d times", len(notes))
	}
}

// A conversation somebody is at work in is waited out: the note comes after
// their run, not into it.
func TestABusyConversationIsWaitedOut(t *testing.T) {
	turns := make([]llm.Response, 3)
	d := newServiceDesk(t, turns, func(c *Config) { c.WakeServiceAgents = true })
	turns[0] = callTurn("p1", `{"action":"build","operation_id":"b1","project_root":"copy","wait_seconds":30}`)
	turns[1] = textTurn("built")
	turns[2] = textTurn("looked into it")
	d.changed("package main // two\n")
	sess := d.session(d.sid)
	grantWebService(sess.Policy())
	d.runner.bmu.Lock()
	d.runner.hold = true
	d.runner.bmu.Unlock()
	d.post("/api/sessions/"+d.sid+"/messages", `{"prompt":"build it"}`, http.StatusAccepted)
	waitFor(t, 10*time.Second, func() bool {
		d.runner.bmu.Lock()
		defer d.runner.bmu.Unlock()
		return len(d.runner.requests) > 0
	})
	d.stop()
	time.Sleep(300 * time.Millisecond)
	if notes := wakeNotes(sess); len(notes) != 0 || !sess.Hub().Snapshot().Run.Active {
		t.Fatalf("%d notes while the person's run goes on", len(notes))
	}
	d.runner.bmu.Lock()
	d.runner.hold = false
	d.runner.bmu.Unlock()
	waitFor(t, 10*time.Second, func() bool { return len(wakeNotes(sess)) == 1 })
	waitFor(t, 10*time.Second, func() bool {
		d.capture.mu.Lock()
		defer d.capture.mu.Unlock()
		return d.capture.turns >= 3
	})
	waitIdleRun(t, sess)
	// The person's run ended before the note began another.
	sess.mu.Lock()
	var order []string
	for _, m := range sess.store.Messages(sess.store.Head()) {
		for _, block := range m.Content {
			if block.Type == llm.BlockText {
				text := block.Text
				if strings.HasPrefix(text, bgNotificationMarker) {
					text = "note"
				}
				order = append(order, string(m.Role)+":"+text)
			}
		}
	}
	sess.mu.Unlock()
	if got := strings.Join(order, " | "); !strings.HasSuffix(got, "assistant:built | user:note | assistant:looked into it") {
		t.Fatal(got)
	}
}

// Which conversation: the first of those named that is the owner's and the
// Agent's still and may be continued, else a new one named after what
// happened. An Agent that is gone has none.
func TestTheConversationAnAgentIsAskedIn(t *testing.T) {
	d := newServiceDesk(t, []llm.Response{textTurn("ok")})
	ctx := context.Background()
	other := postStudioAgent(t, d.harness, studioAgentCapsBody("Other", "ready", map[string]any{"tools": []string{tools.WebServiceName}}), http.StatusCreated).ID
	elsewhere := startStudioConversation(t, d.harness, other)
	archived := startStudioConversation(t, d.harness, d.agent)
	if err := d.session(archived).SetArchived(true); err != nil {
		t.Fatal(err)
	}
	w := webunit.Wake{Key: "k1", Unit: d.unit, Owner: serviceDeskOwner, Agent: d.agent, Name: "演示", Kind: webunit.NoticeGaveUp, Version: 1, Sessions: []string{"s-gone", elsewhere, archived, d.sid}}
	named := "改合计的四舍五入"
	if err := d.session(d.sid).SetInfo(&named, nil); err != nil {
		t.Fatal(err)
	}
	if sess, err := d.mgr.webUnitWakeConversation(ctx, w, "zh-CN"); err != nil || sess.ID != d.sid || sessionTitleOf(sess) != named {
		t.Fatalf("%v %v", sess, err)
	}
	// One nobody said anything in is named after what happened.
	quiet := startStudioConversation(t, d.harness, d.agent)
	w.Sessions = []string{quiet}
	if sess, err := d.mgr.webUnitWakeConversation(ctx, w, "zh-CN"); err != nil || sess.ID != quiet || sessionTitleOf(sess) != "演示 · 停了，没有再拉起" {
		t.Fatalf("%v %v", sess, err)
	}
	w.Sessions = []string{"s-gone", elsewhere, archived, d.sid}
	w.Sessions = w.Sessions[:3]
	sess, err := d.mgr.webUnitWakeConversation(ctx, w, "zh-CN")
	if err != nil || sess.ID == d.sid || sess.ID == archived || sess.ID == elsewhere || sess.studioID != d.agent || sessionTitleOf(sess) != "演示 · 停了，没有再拉起" {
		t.Fatalf("%v %v", sess, err)
	}
	w.Kind = webunit.NoticeNotUsed
	if sess, err = d.mgr.webUnitWakeConversation(ctx, w, "en"); err != nil || sessionTitleOf(sess) != "演示 · a new version could not be put into use" {
		t.Fatalf("%v %v", sess, err)
	}
	w.Kind = webunit.NoticeRestoreInterrupted
	if sess, err = d.mgr.webUnitWakeConversation(ctx, w, "zh-CN"); err != nil || sessionTitleOf(sess) != "演示 · 恢复数据被打断，服务停着" {
		t.Fatalf("%v %v", sess, err)
	}
	w.Agent = "gone"
	if _, err = d.mgr.webUnitWakeConversation(ctx, w, "zh-CN"); !errors.Is(err, errWakeAgentGone) {
		t.Fatalf("asked an Agent that is not there: %v", err)
	}
}

// What the note says of each kind, and what it leaves out.
func TestWhatAnAgentIsWokenWith(t *testing.T) {
	at := time.Date(2026, 11, 27, 4, 12, 33, 0, time.UTC)
	w := webunit.Wake{Unit: "wu_1", Name: "请假", Kind: webunit.NoticeRolledBack, Version: 5, Restored: 4, At: at, Build: "b_1", Reason: &webservice.Error{Code: "HEALTH_CHECK_FAILED", Message: strings.Repeat("长", 400)}}
	note := webUnitWakeText(w, "ja", false)
	for _, want := range []string{"Web service: wu_1\nName: \"请假\"\nEvent: rolled-back\nVersion: v5.0.0\nRunning: v4.0.0\nAt: 2026-11-27T04:12:33Z\nBuild: b_1\nReason: \"HEALTH_CHECK_FAILED: 长", "v5.0.0 did not start, so v4.0.0 runs again", "in Japanese."} {
		if !strings.Contains(note, want) {
			t.Fatalf("no %q in\n%s", want, note)
		}
	}
	if strings.Contains(note, "Details:") {
		t.Fatal(note)
	}
	w.Reason.Details = map[string]any{"memory_mib": 512, "restarts": float64(5), "exit_reason": "oom"}
	if note = webUnitWakeText(w, "ja", false); !strings.Contains(note, "\nDetails: {\"memory_mib\":512,\"restarts\":5}\n") {
		t.Fatal(note)
	}
	if reason := note[strings.Index(note, "Reason: ")+len("Reason: ") : strings.Index(note, "\nDetails")]; len([]rune(reason)) > 310 {
		t.Fatalf("the reason is quoted whole: %d", len([]rune(reason)))
	}
	w.Kind, w.Reason = webunit.NoticeRestoreInterrupted, nil
	if note = webUnitWakeText(w, "zh-TW", false); strings.Contains(note, "propose") || !strings.Contains(note, "put the data back again") || !strings.Contains(note, "Chinese (Traditional)") {
		t.Fatal(note)
	}
	w.Kind = webunit.NoticeNotUsed
	if note = webUnitWakeText(w, "fr-CA", false); !strings.Contains(note, "builds with this build_id") || !strings.Contains(note, "in French.") || !strings.Contains(note, "nobody asked you") {
		t.Fatal(note)
	}
	// Its owner has the conversation open: they answer on a card.
	if note = webUnitWakeText(w, "en", true); !strings.Contains(note, "\nOwner present: yes\n") || !strings.Contains(note, "is asked of them on a card") || strings.Contains(note, "kept as a request") || strings.Contains(note, "Asked by") {
		t.Fatal(note)
	}
	// Its owner asked from the service's page.
	w.ByOwner = true
	if note = webUnitWakeText(w, "en", false); !strings.Contains(note, "\nAsked by: owner\n") || !strings.Contains(note, "asked you, from its page") || !strings.Contains(note, "kept as a request") {
		t.Fatal(note)
	}
}

// The owner's webhook names the conversation the Agent was asked in.
func TestAWebhookLeadsToWhereTheAgentLooks(t *testing.T) {
	now := time.Date(2026, 11, 27, 9, 30, 0, 0, time.UTC)
	ev := webUnitServiceEvent("订单接口", webunit.NoticeGaveUp, 4, 0)
	ev.Session = "s/1"
	for locale, want := range map[string]string{
		"zh-CN": "Pogo · 订单接口 · 停了，没有再拉起\nWeb 服务 · v4.0.0 · Agent 正在排查\n打开：https://pogo.example.test/manage/agents/ag_1/chat?c=s%2F1",
		"en":    "Pogo · 订单接口 · stopped and is not being restarted\nWeb service · v4.0.0 · its Agent is looking into it\nOpen: https://pogo.example.test/manage/agents/ag_1/chat?c=s%2F1",
	} {
		cfg := webhookConfig{Preset: webhookWeCom, Locale: locale, Origin: "https://pogo.example.test"}
		if got := composeWebhook(cfg, []webhookEvent{ev}, nil, now).text; got != want {
			t.Errorf("got\n%s\nwant\n%s", got, want)
		}
	}
	for locale := range webhookLocales {
		if w := webhookWordsFor(locale); w.looking == "" || w.unit[webunit.NoticeNotUsed] == "" || webUnitWakeLanguage(locale) == "" || strings.Count(w.capped, "%d") != 1 {
			t.Errorf("%s has no words for an Agent that looks", locale)
		}
	}
	// The day's were used up: the webhook says the Agent was not asked.
	ev.Session, ev.Capped = "", 3
	cfg := webhookConfig{Preset: webhookWeCom, Locale: "zh-CN", Origin: "https://pogo.example.test"}
	if got := composeWebhook(cfg, []webhookEvent{ev}, nil, now).text; !strings.Contains(got, "Web 服务 · v4.0.0 · 今天的 3 次已经用完，没有叫 Agent") {
		t.Error(got)
	}
}

// An owner key is read back as the account it was made of, and nothing else is.
func TestAnOwnerKeyIsReadBack(t *testing.T) {
	scope := identity.LocalScope("alice")
	if got, ok := ownerScopeOfKey(sessionResultOwnerKey(&scope)); !ok || got == nil || *got != scope {
		t.Fatalf("%v %v", got, ok)
	}
	if got, ok := ownerScopeOfKey("single-user"); !ok || got != nil {
		t.Fatalf("%v %v", got, ok)
	}
	odd := identity.Scope{AppID: `a"/b`, TenantID: "t", SubjectID: "s", ProjectID: "p"}
	if got, ok := ownerScopeOfKey(sessionResultOwnerKey(&odd)); odd.Valid() && (!ok || *got != odd) {
		t.Fatalf("%v %v", got, ok)
	}
	for _, key := range []string{"", `"a"/"b"/"c"`, `"a"/"b"/"c"/"d"/"e"`, `"a"/"b"/"c"/"d"x`, `"a""b""c""d"`, "single-user "} {
		if got, ok := ownerScopeOfKey(key); ok {
			t.Errorf("%q read as %v", key, got)
		}
	}
	if data, _ := json.Marshal(webunit.NoticeWake{State: webunit.WakeAsked, Session: "s1"}); string(data) != `{"state":"asked","session":"s1"}` {
		t.Fatal(string(data))
	}
}

// Its owner has the conversation open when the Agent is asked: the run is
// theirs, as one they started is, and the proposed version is asked about on a
// card that waits for them, instead of being kept for later.
func TestAnOwnerWhoIsThereAnswersOnACard(t *testing.T) {
	turns := make([]llm.Response, 3)
	d := newServiceDesk(t, turns, func(c *Config) { c.WakeServiceAgents = true })
	turns[0] = callTurn("w1", fmt.Sprintf(`{"action":"status","service_id":%q}`, d.unit))
	turns[1] = callTurn("w2", `{"action":"propose","operation_id":"fix-1","project_root":"copy","message":"start the server again after a crash"}`)
	turns[2] = textTurn("你没有换，第 1 版照旧。")
	d.changed("package main // fixed\n")
	sess := d.session(d.sid)
	leave := sess.watchPage()
	defer leave()
	d.stop()
	waitFor(t, 10*time.Second, func() bool { return len(wakeNotes(sess)) == 1 })
	if note := wakeNotes(sess)[0]; !strings.Contains(note, "\nOwner present: yes\n") {
		t.Fatal(note)
	}
	var card PendingGate
	waitFor(t, 10*time.Second, func() bool {
		for _, gate := range sess.Hub().Snapshot().Live.PendingGates {
			if gate.Tool == WebServiceSwapRequest {
				card = gate
				return true
			}
		}
		return false
	})
	if card.Deadline != 0 {
		t.Fatalf("the card of a person who is there runs out: %+v", card)
	}
	d.post("/api/sessions/"+d.sid+"/control", fmt.Sprintf(`{"action":"gate_decide","gate_id":%q,"allow":false}`, card.GateID), http.StatusOK)
	waitFor(t, 10*time.Second, func() bool {
		d.capture.mu.Lock()
		defer d.capture.mu.Unlock()
		return d.capture.turns >= len(turns)
	})
	waitIdleRun(t, sess)
	if requests := d.requests(); len(requests) != 1 || requests[0].State != webunit.RequestDeclined {
		t.Fatalf("%+v", requests)
	}
	if proposed, _ := d.host.WaitingNotices(context.Background(), serviceDeskOwner, nil); len(proposed) != 0 {
		t.Fatalf("what was answered is told as waiting: %+v", proposed)
	}
	var notices []webunit.Notice
	waitFor(t, 5*time.Second, func() bool {
		notices, _ = d.host.Notices(context.Background(), serviceDeskOwner, nil)
		return len(notices) == 1 && notices[0].Wake != nil && notices[0].Wake.State == webunit.WakeDone
	})
	if w := notices[0].Wake; w.Requests != 0 || w.Session != d.sid {
		t.Fatalf("%+v", w)
	}
}

// From the service's page its owner sees what happened to it lately, has the
// Agent look into it although asking is switched off, and puts it away once
// that is done.
func TestTheServicePageAsksTheAgent(t *testing.T) {
	d := newServiceDesk(t, []llm.Response{textTurn("看过了：内存不够。")}, func(c *Config) { c.WakeServiceAgents = true })
	d.changed("package main // fixed\n")
	sess := d.session(d.sid)
	resp := d.do(http.MethodPatch, "/api/web-units/"+d.unit+"/config", `{"wake_agent":false}`)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatal(resp.Status)
	}
	d.stop()
	recent := func() []webunit.Notice {
		t.Helper()
		resp := d.do(http.MethodGet, "/api/web-units/"+d.unit+"/notices", "")
		defer resp.Body.Close()
		var body struct{ Notices []webunit.Notice }
		if resp.StatusCode != http.StatusOK || json.NewDecoder(resp.Body).Decode(&body) != nil {
			t.Fatal(resp.Status)
		}
		return body.Notices
	}
	var list []webunit.Notice
	waitFor(t, 5*time.Second, func() bool { list = recent(); return len(list) == 1 })
	if w := list[0].Wake; w == nil || w.State != webunit.WakeOff || list[0].Kind != webunit.NoticeGaveUp {
		t.Fatalf("%+v", list[0])
	}
	time.Sleep(200 * time.Millisecond)
	if notes := wakeNotes(sess); len(notes) != 0 {
		t.Fatal("asked although asking is off")
	}
	notice := list[0].ID
	if status, _ := d.asOwner(http.MethodPost, "/api/web-units/"+d.unit+"/notices/nothing/wake"); status != http.StatusNotFound {
		t.Fatal(status)
	}
	if status, _ := d.asOwner(http.MethodPost, "/api/web-units/wu_nobody/notices/"+notice+"/wake"); status != http.StatusNotFound {
		t.Fatal(status)
	}
	status, body := d.asOwner(http.MethodPost, "/api/web-units/"+d.unit+"/notices/"+notice+"/wake")
	if status != http.StatusAccepted || fmt.Sprint(body["wake"]) != "map[by_owner:true state:asking]" {
		t.Fatal(status, body)
	}
	waitFor(t, 10*time.Second, func() bool { return len(wakeNotes(sess)) == 1 })
	if note := wakeNotes(sess)[0]; !strings.Contains(note, "\nAsked by: owner\n") {
		t.Fatal(note)
	}
	waitIdleRun(t, sess)
	waitFor(t, 5*time.Second, func() bool { list = recent(); return len(list) == 1 && list[0].Wake.State == webunit.WakeDone })
	if w := list[0].Wake; !w.ByOwner || w.Session != d.sid {
		t.Fatalf("%+v", w)
	}
	if view, err := d.host.Config(context.Background(), serviceDeskOwner, d.unit); err != nil || view.WakesUsed != 0 {
		t.Fatalf("asking by hand was counted: %+v %v", view, err)
	}
	if status, _ := d.asOwner(http.MethodPost, "/api/web-units/"+d.unit+"/notices/"+notice+"/dismiss"); status != http.StatusNoContent {
		t.Fatal(status)
	}
	if list = recent(); len(list) != 0 {
		t.Fatalf("%+v", list)
	}
}

// What the run that looks into a service does without a card: a copy of that
// service, and building, testing and previewing; nothing of another service,
// nothing that changes the service, not in another run, not a subagent's, not
// where every step is asked about or a saved rule always asks.
func TestWhatTheRunThatLooksDoesWithoutACard(t *testing.T) {
	policy := NewPolicy()
	gate := NewWebGate(NewHub(), policy, time.Second)
	gate.AllowInRun("run-1", webUnitWakeAllows(webunit.Wake{Unit: "wu_1"}))
	call := func(run, args string, origin ...string) bool {
		req := agent.GateRequest{ToolName: tools.WebServiceName, Args: json.RawMessage(args)}
		if len(origin) > 0 {
			req.Origin = origin[0]
		}
		return gate.allowedInRun(mcpobserve.WithMetadata(context.Background(), mcpobserve.Metadata{RunID: run}), req)
	}
	for args, want := range map[string]bool{
		`{"action":"checkout","service_id":"wu_1"}`:                      true,
		`{"action":"checkout","service_id":"wu_2"}`:                      false,
		`{"action":"build","project_root":"copy"}`:                       true,
		`{"action":"test","project_root":"copy"}`:                        true,
		`{"action":"preview","service_id":"wu_1","project_root":"copy"}`: true,
		`{"action":"preview","service_id":"wu_2","project_root":"copy"}`: false,
		`{"action":"start","service_id":"wu_1"}`:                         false,
		`{"action":"activate","service_id":"wu_1","service_version":2}`:  false,
		`{"action":"open","service_id":"wu_1"}`:                          false,
		`not json`:                                                       false,
	} {
		if got := call("run-1", args); got != want {
			t.Errorf("%s: %v", args, got)
		}
	}
	if call("run-2", `{"action":"checkout","service_id":"wu_1"}`) || call("", `{"action":"checkout","service_id":"wu_1"}`) {
		t.Error("another run passes")
	}
	if call("run-1", `{"action":"checkout","service_id":"wu_1"}`, "sub-1") {
		t.Error("a subagent's call passes")
	}
	if gate.allowedInRun(mcpobserve.WithMetadata(context.Background(), mcpobserve.Metadata{RunID: "run-1"}), agent.GateRequest{ToolName: "bash", Args: json.RawMessage(`{"command":"ls"}`)}) {
		t.Error("another tool passes")
	}
	policy.Set(ModeStrict, 0)
	if call("run-1", `{"action":"checkout","service_id":"wu_1"}`) {
		t.Error("passes where every step is asked about")
	}
	policy.Set(ModeStandard, 0)
	gate.AllowInRun("run-1", nil)
	if call("run-1", `{"action":"checkout","service_id":"wu_1"}`) {
		t.Error("passes after it was taken back")
	}
}
