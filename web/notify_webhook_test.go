package web

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yosukeno/pogo/identity"
	"github.com/yosukeno/pogo/tools"
)

// The account's notification webhook (parity list #2; plan reviewed by
// core-review): what may be saved, what is said, when it is sent, and what it
// keeps to itself.

func TestWebhookAddressesOnlyInTheirPresetsShape(t *testing.T) {
	ok := []struct{ preset, url string }{
		{webhookFeishu, "https://open.feishu.cn/open-apis/bot/v2/hook/abc-123"},
		{webhookFeishu, "https://open.larksuite.com/open-apis/bot/v2/hook/abc"},
		{webhookFeishu, "https://open.feishu.cn/open-apis/bot/v2/hook/2b8a7c8e-1f0d-4c3a-9b7e-0A1B2C3D4E5F"},
		{webhookDingTalk, "https://oapi.dingtalk.com/robot/send?access_token=tok"},
		{webhookWeCom, "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=k-1"},
	}
	for _, c := range ok {
		if _, err := checkWebhookURL(c.preset, c.url, false); err != nil {
			t.Errorf("%s %s: %v", c.preset, c.url, err)
		}
	}
	refused := []struct{ preset, url, code string }{
		{webhookFeishu, "http://open.feishu.cn/open-apis/bot/v2/hook/abc", "address_not_https"},
		{webhookFeishu, "https://evil.example/open-apis/bot/v2/hook/abc", "address_host"},
		{webhookFeishu, "https://open.feishu.cn/open-apis/im/v1/messages", "address_shape"},
		{webhookFeishu, "https://open.feishu.cn/open-apis/bot/v2/hook/abc?x=1", "address_shape"},
		{webhookFeishu, "https://open.feishu.cn/open-apis/bot/v2/hook/a/b", "address_shape"},
		// The token is letters, digits and "-": nothing the bot's host could
		// normalise into another of its paths (core-review, round 16).
		{webhookFeishu, "https://open.feishu.cn/open-apis/bot/v2/hook/..", "address_shape"},
		{webhookFeishu, "https://open.feishu.cn/open-apis/bot/v2/hook/%2e%2e", "address_shape"},
		{webhookFeishu, "https://open.feishu.cn/open-apis/bot/v2/hook/abc%2Fdef", "address_shape"},
		{webhookFeishu, "https://open.feishu.cn/open-apis/bot/v2/hook/abc.def", "address_shape"},
		{webhookFeishu, "https://open.feishu.cn/open-apis/bot/v2/hook/abc;v=1", "address_shape"},
		{webhookFeishu, "https://open.feishu.cn/open-apis/bot/v2/hook/abc_def", "address_shape"},
		{webhookFeishu, "https://open.feishu.cn/open-apis/bot/v2/hook/", "address_shape"},
		{webhookDingTalk, "https://oapi.dingtalk.com/robot/send", "address_shape"},
		{webhookDingTalk, "https://oapi.dingtalk.com/robot/send?access_token=t&other=1", "address_shape"},
		{webhookDingTalk, "https://oapi.dingtalk.com/topapi/message?access_token=t", "address_shape"},
		{webhookDingTalk, "https://qyapi.weixin.qq.com/robot/send?access_token=t", "address_host"},
		{webhookWeCom, "https://qyapi.weixin.qq.com:8443/cgi-bin/webhook/send?key=k", "address_port"},
		{webhookWeCom, "https://user:pw@qyapi.weixin.qq.com/cgi-bin/webhook/send?key=k", "address_shape"},
		{webhookWeCom, "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=k#x", "address_shape"},
		{webhookGeneric, "https://hooks.example.com/x", "generic_admin_only"},
		{"slack", "https://hooks.slack.com/x", "preset"},
		{webhookWeCom, "", "address_missing"},
	}
	for _, c := range refused {
		_, err := checkWebhookURL(c.preset, c.url, false)
		var refusal *webhookInputError
		if !errors.As(err, &refusal) || refusal.Code != c.code {
			t.Errorf("%s %q: got %v, want %s", c.preset, c.url, err, c.code)
		}
	}
	if _, err := checkWebhookURL(webhookGeneric, "https://hooks.example.com/x", true); err != nil {
		t.Errorf("an admin's generic address: %v", err)
	}
}

func TestWebhookOriginIsSchemeAndHostOnly(t *testing.T) {
	for in, want := range map[string]string{"https://pogo.example.test": "https://pogo.example.test", "http://127.0.0.1:5312/": "http://127.0.0.1:5312", "": ""} {
		if got, err := checkWebhookOrigin(in); err != nil || got != want {
			t.Errorf("%q: got %q %v", in, got, err)
		}
	}
	for _, in := range []string{"https://pogo.test/manage", "https://pogo.test/?x=1", "javascript:alert(1)", "https://u:p@pogo.test", "ftp://pogo.test"} {
		if _, err := checkWebhookOrigin(in); err == nil {
			t.Errorf("%q was accepted", in)
		}
	}
}

func TestWebhookRequestsAreEachPresetsOwnAndSigned(t *testing.T) {
	now := time.Unix(1794700000, 0)
	msg := webhookMessage{text: "Pogo · 代码讲解 · 等你确认", items: []map[string]any{{"kind": "waiting"}}}
	read := func(req *http.Request) map[string]any {
		t.Helper()
		var out map[string]any
		body, _ := io.ReadAll(req.Body)
		if err := json.Unmarshal(body, &out); err != nil {
			t.Fatal(err)
		}
		return out
	}

	req, err := buildWebhookRequest(webhookConfig{Preset: webhookFeishu, URL: "https://open.feishu.cn/open-apis/bot/v2/hook/x", Secret: "s3"}, msg, now)
	if err != nil {
		t.Fatal(err)
	}
	body := read(req)
	mac := hmac.New(sha256.New, []byte("1794700000\ns3"))
	if body["msg_type"] != "text" || body["content"].(map[string]any)["text"] != msg.text || body["timestamp"] != "1794700000" || body["sign"] != base64.StdEncoding.EncodeToString(mac.Sum(nil)) {
		t.Fatalf("feishu: %v", body)
	}

	req, _ = buildWebhookRequest(webhookConfig{Preset: webhookDingTalk, URL: "https://oapi.dingtalk.com/robot/send?access_token=tok", Secret: "s4"}, msg, now)
	q := req.URL.Query()
	mac = hmac.New(sha256.New, []byte("s4"))
	mac.Write([]byte("1794700000000\ns4"))
	if q.Get("access_token") != "tok" || q.Get("timestamp") != "1794700000000" || q.Get("sign") != base64.StdEncoding.EncodeToString(mac.Sum(nil)) {
		t.Fatalf("dingtalk query: %v", q)
	}
	if body := read(req); body["msgtype"] != "text" || body["text"].(map[string]any)["content"] != msg.text {
		t.Fatalf("dingtalk: %v", body)
	}

	req, _ = buildWebhookRequest(webhookConfig{Preset: webhookWeCom, URL: "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=k"}, msg, now)
	if body := read(req); body["msgtype"] != "text" || req.Header.Get("User-Agent") != "pogo-notify" || req.Header.Get("Authorization") != "" || req.Header.Get("Cookie") != "" {
		t.Fatalf("wecom: %v %v", body, req.Header)
	}

	req, _ = buildWebhookRequest(webhookConfig{Preset: webhookGeneric, URL: "https://hooks.example.com/x", Secret: "s5"}, msg, now)
	raw, _ := io.ReadAll(req.Body)
	mac = hmac.New(sha256.New, []byte("s5"))
	mac.Write(raw)
	if req.Header.Get("X-Pogo-Signature") != "sha256="+fmt.Sprintf("%x", mac.Sum(nil)) || !strings.Contains(string(raw), `"source":"pogo"`) {
		t.Fatalf("generic: %s %v", raw, req.Header)
	}
}

func TestWebhookSaysWhoWhichConversationAndWhatOnly(t *testing.T) {
	now := time.Date(2026, 11, 16, 11, 30, 0, 0, time.UTC)
	cfg := webhookConfig{Locale: "zh-CN", Origin: "https://pogo.example.test", TimeZone: "UTC"}
	facts := map[string]webhookFacts{"s1": {title: "把登录接口拆成两个函数", began: time.Date(2026, 11, 16, 11, 5, 0, 0, time.UTC)}}
	wait := webhookEvent{Kind: "waiting", What: "approval", Session: "s1", AgentID: "ag_1", Agent: "代码讲解"}
	got := composeWebhook(cfg, []webhookEvent{wait}, facts, now).text
	want := "Pogo · 代码讲解 · 等你确认\n11:05 开始的对话\n打开：https://pogo.example.test/manage/agents/ag_1/chat?c=s1"
	if got != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
	// The title only when the account asked for it.
	cfg.WithTitle = true
	done := webhookEvent{Kind: "finished", What: "done", Session: "s1", AgentID: "ag_1", Agent: "代码讲解", Took: 4*time.Minute + 10*time.Second}
	if got := composeWebhook(cfg, []webhookEvent{done}, facts, now).text; got != "Pogo · 代码讲解 · 已完成\n对话：把登录接口拆成两个函数（用了 4 分钟）\n打开：https://pogo.example.test/manage/agents/ag_1/chat?c=s1" {
		t.Fatalf("titled: %s", got)
	}
	// Merged: how many conversations, how many of each.
	cfg.WithTitle = false
	failed := webhookEvent{Kind: "finished", What: "failed", Session: "s2", Agent: "周报"}
	got = composeWebhook(cfg, []webhookEvent{done, wait, failed}, facts, now).text
	if got != "Pogo · 2 个会话有新进展\n1 个已完成，1 个出错停下，1 个等你确认。\n打开：https://pogo.example.test/manage" {
		t.Fatalf("merged: %s", got)
	}
	// Another language; no origin, no link.
	en := composeWebhook(webhookConfig{Locale: "en"}, []webhookEvent{{Kind: "waiting", What: "question", Session: "s3", Agent: "Docs"}}, nil, now).text
	if en != "Pogo · Docs · has a question for you\nA conversation" {
		t.Fatalf("en: %s", en)
	}
	for locale := range webhookLocales {
		w := webhookWordsFor(locale)
		for _, what := range webhookOrder {
			if w.what[what] == "" || w.noun[what] == "" {
				t.Errorf("%s has no words for %s", locale, what)
			}
		}
	}
}

// fakeWebhookStore keeps settings in memory.
type fakeWebhookStore struct {
	mu   sync.Mutex
	cfgs map[string]webhookConfig
}

func (f *fakeWebhookStore) Load(key string) (webhookConfig, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c, ok := f.cfgs[key]
	return c, ok, nil
}
func (f *fakeWebhookStore) Save(key string, c webhookConfig) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cfgs[key] = c
	return nil
}
func (f *fakeWebhookStore) Delete(key string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.cfgs, key)
	return nil
}

type webhookRig struct {
	n     *webhookNotifier
	store *fakeWebhookStore
	mu    sync.Mutex
	sent  []string
	logs  []string
	reply func() (*http.Response, error)
	here  bool
}

func newWebhookRig(t *testing.T) *webhookRig {
	rig := &webhookRig{store: &fakeWebhookStore{cfgs: map[string]webhookConfig{}}}
	n := newWebhookNotifier(rig.store)
	n.off = false
	n.delay = 30 * time.Millisecond
	n.retries = []time.Duration{20 * time.Millisecond, 20 * time.Millisecond}
	n.stream = func(string) bool { rig.mu.Lock(); defer rig.mu.Unlock(); return rig.here }
	n.logf = func(format string, args ...any) {
		rig.mu.Lock()
		rig.logs = append(rig.logs, fmt.Sprintf(format, args...))
		rig.mu.Unlock()
	}
	n.do = func(_ context.Context, req *http.Request) (*http.Response, error) {
		body, _ := io.ReadAll(req.Body)
		rig.mu.Lock()
		rig.sent = append(rig.sent, string(body))
		reply := rig.reply
		rig.mu.Unlock()
		if reply != nil {
			return reply()
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"errcode":0,"errmsg":"ok"}`))}, nil
	}
	rig.n = n
	t.Cleanup(n.Close)
	return rig
}

func (r *webhookRig) count() int { r.mu.Lock(); defer r.mu.Unlock(); return len(r.sent) }

func webhookWaitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("waited for %s", what)
}

const secretURL = "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=SECRET-KEY-1234"

func TestWebhookMergesWaitsForAPageAndTellsOnce(t *testing.T) {
	rig := newWebhookRig(t)
	rig.store.cfgs["acct"] = webhookConfig{Preset: webhookWeCom, URL: secretURL, Kinds: webhookKinds{Waiting: true, Finished: true}, Locale: "zh-CN"}
	ev := func(dedup, what string) webhookEvent {
		kind := "waiting"
		if what == "done" {
			kind = "finished"
		}
		return webhookEvent{Dedup: dedup, Kind: kind, What: what, Session: "s-" + dedup, Agent: "代码讲解"}
	}
	rig.n.observe("acct", ev("a", "approval"))
	rig.n.observe("acct", ev("b", "done"))
	rig.n.observe("acct", ev("a", "approval")) // the same thing again
	webhookWaitFor(t, "one merged message", func() bool { return rig.count() == 1 })
	time.Sleep(60 * time.Millisecond)
	if rig.count() != 1 || !strings.Contains(rig.sent[0], "2 个会话有新进展") {
		t.Fatalf("sent %v", rig.sent)
	}
	// A page of the account's in front: nothing.
	rig.mu.Lock()
	rig.here = true
	rig.mu.Unlock()
	rig.n.observe("acct", ev("c", "approval"))
	time.Sleep(80 * time.Millisecond)
	if rig.count() != 1 {
		t.Fatalf("sent while a page was there: %v", rig.sent)
	}
	rig.mu.Lock()
	rig.here = false
	rig.mu.Unlock()
	// A hidden page that notifies by itself (notify=1) keeps it quiet too.
	rig.n.sawWatcher("acct")
	rig.n.observe("acct", ev("d", "approval"))
	time.Sleep(80 * time.Millisecond)
	if rig.count() != 1 {
		t.Fatalf("sent while a page was watching: %v", rig.sent)
	}
	// A kind the account left off.
	rig.store.cfgs["acct"] = webhookConfig{Preset: webhookWeCom, URL: secretURL, Kinds: webhookKinds{Waiting: true}, Locale: "zh-CN"}
	rig.n.presence.mu.Lock()
	rig.n.presence.watcher = nil
	rig.n.presence.mu.Unlock()
	rig.n.observe("acct", ev("e", "done"))
	time.Sleep(80 * time.Millisecond)
	if rig.count() != 1 {
		t.Fatalf("sent a kind left off: %v", rig.sent)
	}
	// An account with no address: nothing, and it is not asked again.
	rig.n.observe("nobody", ev("f", "approval"))
	time.Sleep(80 * time.Millisecond)
	rig.n.mu.Lock()
	known := rig.n.absent["nobody"]
	rig.n.mu.Unlock()
	if rig.count() != 1 || !known {
		t.Fatalf("an account without an address: sent %d, remembered %v", rig.count(), known)
	}
}

func TestWebhookRetriesThenSwitchesOffAndNeverLogsTheAddress(t *testing.T) {
	rig := newWebhookRig(t)
	rig.store.cfgs["acct"] = webhookConfig{Preset: webhookWeCom, URL: secretURL, Kinds: webhookKinds{Waiting: true}}
	rig.reply = func() (*http.Response, error) { return nil, errors.New("dial tcp: connection refused") }
	for i := 0; i < webhookFailuresOff; i++ {
		rig.n.observe("acct", webhookEvent{Dedup: fmt.Sprint("w", i), Kind: "waiting", What: "approval", Session: "s"})
		// Three attempts each: the first and two retries.
		webhookWaitFor(t, "the attempts", func() bool { return rig.count() == 3*(i+1) })
		webhookWaitFor(t, "the failure recorded", func() bool {
			c, _, _ := rig.store.Load("acct")
			return c.Status.Failures == i+1
		})
	}
	c, _, _ := rig.store.Load("acct")
	if !c.Status.Disabled || c.Status.Problem != "unreachable" {
		t.Fatalf("after %d failures: %+v", webhookFailuresOff, c.Status)
	}
	rig.n.observe("acct", webhookEvent{Dedup: "after", Kind: "waiting", What: "approval", Session: "s"})
	time.Sleep(80 * time.Millisecond)
	if rig.count() != 3*webhookFailuresOff {
		t.Fatalf("sent while switched off")
	}
	rig.mu.Lock()
	defer rig.mu.Unlock()
	for _, line := range rig.logs {
		if strings.Contains(line, "SECRET") || strings.Contains(line, "/cgi-bin/") {
			t.Fatalf("a log line carries the address: %q", line)
		}
	}
}

func TestWebhookGenericAddressGoesOnlyWhileItsAccountIsAnAdmin(t *testing.T) {
	rig := newWebhookRig(t)
	var admin sync.Map // key → bool
	rig.n.generic = func(key string) bool { v, _ := admin.Load(key); return v == true }
	rig.store.cfgs["acct"] = webhookConfig{Preset: webhookGeneric, URL: "https://hooks.example.com/SECRET-PATH", Kinds: webhookKinds{Waiting: true}}
	admin.Store("acct", true)
	rig.n.observe("acct", webhookEvent{Dedup: "w0", Kind: "waiting", What: "approval", Session: "s"})
	webhookWaitFor(t, "an admin's notification", func() bool { return rig.count() == 1 })
	// Made an ordinary account: the address stays on file, and nothing goes —
	// as many times as would switch a failing address off, and it stays on.
	admin.Store("acct", false)
	for i := 1; i <= webhookFailuresOff; i++ {
		rig.n.observe("acct", webhookEvent{Dedup: fmt.Sprint("w", i), Kind: "waiting", What: "approval", Session: "s"})
		webhookWaitFor(t, "the refusal recorded", func() bool {
			c, _, _ := rig.store.Load("acct")
			return c.Status.Problem == "admin_only"
		})
		c, _, _ := rig.store.Load("acct")
		c.Status = webhookStatus{} // the next refusal shows anew
		rig.store.Save("acct", c)
	}
	c, _, _ := rig.store.Load("acct")
	if rig.count() != 1 || c.URL == "" || c.Status.Disabled || c.Status.Failures != 0 {
		t.Fatalf("after the account stopped being an admin: sent %d, setting %+v", rig.count(), c)
	}
	// The other shapes do not ask.
	rig.store.Save("other", webhookConfig{Preset: webhookWeCom, URL: secretURL, Kinds: webhookKinds{Waiting: true}})
	rig.n.forget("other")
	rig.n.observe("other", webhookEvent{Dedup: "o", Kind: "waiting", What: "approval", Session: "s"})
	webhookWaitFor(t, "a preset's notification", func() bool { return rig.count() == 2 })
	rig.mu.Lock()
	defer rig.mu.Unlock()
	for _, line := range rig.logs {
		if strings.Contains(line, "SECRET") {
			t.Fatalf("a log line carries the address: %q", line)
		}
	}
}

func TestWebhookTellsWhatTheBotSaidAndNotMore(t *testing.T) {
	rig := newWebhookRig(t)
	cfg := webhookConfig{Preset: webhookDingTalk, URL: "https://oapi.dingtalk.com/robot/send?access_token=SECRET", Kinds: webhookKinds{Waiting: true}}
	rig.store.cfgs["acct"] = cfg
	rig.reply = func() (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"errcode":310000,"errmsg":"keywords not in content` + strings.Repeat("!", 300) + `"}`))}, nil
	}
	status, ok := rig.n.test("acct", cfg)
	if !ok || status.OK || status.ErrCode != 310000 || status.Problem != "rejected" || len([]rune(status.Message)) > 201 {
		t.Fatalf("test: %+v", status)
	}
	// Three tests a minute.
	rig.n.test("acct", cfg)
	rig.n.test("acct", cfg)
	if _, ok := rig.n.test("acct", cfg); ok {
		t.Fatal("a fourth test in a minute went out")
	}
	// A generic address: the status code only, whatever the body says.
	generic := webhookConfig{Preset: webhookGeneric, URL: "https://hooks.example.com/x"}
	rig.store.cfgs["admin"] = generic
	rig.reply = func() (*http.Response, error) {
		return &http.Response{StatusCode: 403, Body: io.NopCloser(strings.NewReader(`{"internal":"10.0.0.5 said no"}`))}, nil
	}
	status, _ = rig.n.test("admin", generic)
	if status.Code != 403 || status.Message != "" || status.ErrCode != 0 {
		t.Fatalf("generic: %+v", status)
	}
}

func TestWebhookRefusesAnAddressThatIsNotPublic(t *testing.T) {
	rig := newWebhookRig(t)
	// The real way out, with the bot's name answering a private address.
	rig.n.do = tools.PublicHTTP{PinProxy: true, Resolve: func(context.Context, string) ([]net.IP, error) {
		return []net.IP{net.ParseIP("10.1.2.3")}, nil
	}}.Do
	cfg := webhookConfig{Preset: webhookWeCom, URL: secretURL}
	rig.store.cfgs["acct"] = cfg
	status, _ := rig.n.test("acct", cfg)
	if status.Problem != "not_public" || status.OK {
		t.Fatalf("status %+v", status)
	}
}

func TestWebhookObserverTellsLongRunsWaitsAndQuestionsNotStops(t *testing.T) {
	m := &Manager{}
	var got []webhookEvent
	var mu sync.Mutex
	m.sessionWebhook = func(key string, ev webhookEvent) { mu.Lock(); got = append(got, ev); mu.Unlock() }
	observe := m.sessionWebhookObserver(nil, "s1", "ag_1", "代码讲解")
	observe(Event{Type: EvRunStart, RunID: "r1"})
	observe(Event{Type: EvRunEnd, EndReason: "completed"}) // a quick one: still being waited for
	observe(Event{Type: EvRunStart, RunID: "r2"})
	observe(Event{Type: EvRunEnd, EndReason: "aborted"}) // stopped by a person
	observe(Event{Type: EvRunStart, RunID: "r3"})
	observe(Event{Type: EvRunEnd, EndReason: "turn_limit"}) // failed: told whatever it took
	observe(Event{Type: EvGateRequest, GateID: "g1"})
	observe(Event{Type: EvUserInputRequest, UserInput: &PendingUserInput{RequestID: "q1"}})
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 3 || got[0].What != "failed" || got[0].Dedup != "run:s1:r3" || got[1].Dedup != "wait:s1:g1" || got[2].What != "question" || got[0].Agent != "代码讲解" || got[0].AgentID != "ag_1" {
		t.Fatalf("got %+v", got)
	}
}

// The addresses live beside the conversations: not in any workspace or read
// root a conversation's commands reach, 0600 in a 0700 directory.
func TestWebhookSettingsStayOutOfReachOfConversations(t *testing.T) {
	h := newMultiuserHarness(t, scriptedTurns(textTurn("ok")))
	store := h.psrv.webhooks.store.(*fileWebhookStore)
	if err := store.Save("k", webhookConfig{Preset: webhookWeCom, URL: secretURL}); err != nil {
		t.Fatal(err)
	}
	dir, file := store.dir, store.path("k")
	roots := append([]string{h.mgr.cfg.Cwd}, h.mgr.cfg.ReadRoots...)
	roots = append(roots, h.mgr.cfg.Memory.Roots()...)
	// An account's own command home and temporary directory: an owner of this
	// test's alone, so removing what it makes touches nobody else's.
	owner := identity.LocalScope("webhook-roots-test")
	home, tmp, err := h.mgr.sandboxDirs(&owner)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(tmp) })
	roots = append(roots, home, tmp)
	for _, root := range roots {
		if root == "" {
			continue
		}
		if rel, err := filepath.Rel(root, dir); err == nil && !strings.HasPrefix(rel, "..") {
			t.Fatalf("%s is inside %s, which a conversation reaches", dir, root)
		}
	}
	info, err := os.Stat(dir)
	if err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("directory: %v %v", info.Mode(), err)
	}
	if info, err := os.Stat(file); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("file: %v %v", info.Mode(), err)
	}
}

func TestWebhookEndpointsAreTheCallersOwnAndNeverReadTheAddressBack(t *testing.T) {
	h := newMultiuserHarness(t, scriptedTurns(textTurn("ok")))
	h.psrv.webhooks.off = false
	alice, bob := h.alice(t), h.bob(t)
	call := func(bearer, method, path, body string) (int, map[string]any) {
		t.Helper()
		resp := h.doAs(bearer, method, path, body)
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		if strings.Contains(string(raw), "SECRET") {
			t.Fatalf("%s %s gave the address or secret back: %s", method, path, raw)
		}
		var out map[string]any
		_ = json.Unmarshal(raw, &out)
		return resp.StatusCode, out
	}
	put := `{"preset":"dingtalk","url":"https://oapi.dingtalk.com/robot/send?access_token=SECRET-TOKEN-abcd","secret":"SECRET-SIGN","kinds":{"waiting":true,"finished":false},"locale":"ja","origin":"https://pogo.example.test"}`
	code, out := call(alice, http.MethodPut, "/api/me/notify-webhook", put)
	if code != http.StatusOK || out["configured"] != true || out["host"] != "oapi.dingtalk.com" || out["tail"] != "abcd" || out["has_secret"] != true {
		t.Fatalf("alice saves: %d %v", code, out)
	}
	if _, out := call(bob, http.MethodGet, "/api/me/notify-webhook", ""); out["configured"] != false {
		t.Fatalf("bob sees alice's: %v", out)
	}
	// A non-admin's generic address, a wrong host: refused, by name.
	if code, out := call(bob, http.MethodPut, "/api/me/notify-webhook", `{"preset":"generic","url":"https://hooks.example.com/x"}`); code != http.StatusBadRequest || out["error"] != "generic_admin_only" {
		t.Fatalf("bob's generic: %d %v", code, out)
	}
	if code, out := call(bob, http.MethodPut, "/api/me/notify-webhook", `{"preset":"wecom","url":"https://evil.example/cgi-bin/webhook/send?key=k"}`); code != http.StatusBadRequest || out["error"] != "address_host" {
		t.Fatalf("bob's wrong host: %d %v", code, out)
	}
	// Kinds changed without the address: it stays.
	if code, out := call(alice, http.MethodPut, "/api/me/notify-webhook", `{"preset":"dingtalk","kinds":{"waiting":true,"finished":true},"with_title":true}`); code != http.StatusOK || out["tail"] != "abcd" || out["with_title"] != true {
		t.Fatalf("alice changes kinds: %d %v", code, out)
	}
	// Bob's own, removed by bob.
	bobOwner := identity.LocalScope("bob")
	bobKey := sessionResultOwnerKey(&bobOwner)
	if code, _ := call(bob, http.MethodPut, "/api/me/notify-webhook", `{"preset":"wecom","url":"https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=SECRET-K"}`); code != http.StatusOK {
		t.Fatalf("bob saves: %d", code)
	}
	if code, out := call(bob, http.MethodDelete, "/api/me/notify-webhook", ""); code != http.StatusOK || out["configured"] != false {
		t.Fatalf("bob deletes: %d %v", code, out)
	}
	if _, had, _ := h.psrv.webhooks.store.Load(bobKey); had {
		t.Fatal("deleted, but still stored")
	}
	// Alice's goes with her account.
	aliceOwner := identity.LocalScope("alice")
	aliceKey := sessionResultOwnerKey(&aliceOwner)
	if _, had, _ := h.psrv.webhooks.store.Load(aliceKey); !had {
		t.Fatal("alice's setting is not stored under her account")
	}
	const adminToken = "notify-webhook-admin-token-32chars00"
	h.psrv.auth.mu.Lock()
	h.psrv.auth.users["admin"] = userRecord{Username: "admin", Admin: true, Token: adminToken}
	// Deleting an account saves the users file: somewhere of the test's own.
	h.psrv.auth.path = filepath.Join(t.TempDir(), "users.json")
	h.psrv.auth.mu.Unlock()
	resp := h.doAs(adminToken, http.MethodDelete, "/api/accounts/alice", "")
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("deleting alice: %d", resp.StatusCode)
	}
	if _, had, _ := h.psrv.webhooks.store.Load(aliceKey); had {
		t.Fatal("alice's account is gone, her webhook is not")
	}
}

// An admin's generic address, asked again at each send and test (core-review,
// round 16): saving checks the admin grant, and so does everything after it.
func TestWebhookGenericIsAskedAgainWhenAnAdminIsMadeOrdinary(t *testing.T) {
	h := newMultiuserHarness(t, scriptedTurns(textTurn("ok")))
	w := h.psrv.webhooks
	w.off = false
	w.delay = 20 * time.Millisecond
	var mu sync.Mutex
	sent := 0
	w.do = func(context.Context, *http.Request) (*http.Response, error) {
		mu.Lock()
		sent++
		mu.Unlock()
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{}`))}, nil
	}
	count := func() int { mu.Lock(); defer mu.Unlock(); return sent }
	const carolToken = "notify-webhook-carol-token-32chars00"
	setCarol := func(admin bool) {
		h.psrv.auth.mu.Lock()
		h.psrv.auth.users["carol"] = userRecord{Username: "carol", Admin: admin, Token: carolToken}
		h.psrv.auth.mu.Unlock()
	}
	call := func(method, path, body string) (int, map[string]any) {
		t.Helper()
		resp := h.doAs(carolToken, method, path, body)
		defer resp.Body.Close()
		var out map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return resp.StatusCode, out
	}
	carolOwner := identity.LocalScope("carol")
	carolKey := sessionResultOwnerKey(&carolOwner)

	setCarol(true)
	if code, out := call(http.MethodPut, "/api/me/notify-webhook", `{"preset":"generic","url":"https://hooks.example.com/x","kinds":{"waiting":true,"finished":true}}`); code != http.StatusOK || out["generic_allowed"] != true {
		t.Fatalf("an admin saves a generic address: %d %v", code, out)
	}
	if code, out := call(http.MethodPost, "/api/me/notify-webhook/test", ""); code != http.StatusOK || out["ok"] != true || count() != 1 {
		t.Fatalf("an admin's test: %d %v, sent %d", code, out, count())
	}
	if !h.psrv.webhookGenericAllowed(carolKey) {
		t.Fatal("an admin's key is refused the generic shape")
	}

	setCarol(false)
	if h.psrv.webhookGenericAllowed(carolKey) {
		t.Fatal("an ordinary account's key may use the generic shape")
	}
	if code, out := call(http.MethodPost, "/api/me/notify-webhook/test", ""); code != http.StatusForbidden || out["error"] != "generic_admin_only" || count() != 1 {
		t.Fatalf("an ordinary account tests a generic address: %d %v, sent %d", code, out, count())
	}
	w.observe(carolKey, webhookEvent{Dedup: "wait:s:1", Kind: "waiting", What: "approval", Session: "s", AgentID: "a", Agent: "A"})
	webhookWaitFor(t, "the refusal on the setting", func() bool {
		c, _, _ := w.store.Load(carolKey)
		return c.Status.Problem == "admin_only"
	})
	if count() != 1 {
		t.Fatalf("an ordinary account's generic address was sent to: %d", count())
	}
	code, out := call(http.MethodGet, "/api/me/notify-webhook", "")
	status, _ := out["status"].(map[string]any)
	if code != http.StatusOK || out["generic_allowed"] != false || out["preset"] != "generic" || status["problem"] != "admin_only" || status["disabled"] == true {
		t.Fatalf("the page is told: %d %v", code, out)
	}
	if code, out := call(http.MethodPut, "/api/me/notify-webhook", `{"preset":"generic","kinds":{"waiting":true,"finished":false}}`); code != http.StatusBadRequest || out["error"] != "generic_admin_only" {
		t.Fatalf("an ordinary account keeps a generic address by changing the kinds: %d %v", code, out)
	}

	setCarol(true)
	if code, _ := call(http.MethodPost, "/api/me/notify-webhook/test", ""); code != http.StatusOK || count() != 2 {
		t.Fatalf("an admin again: %d, sent %d", code, count())
	}
	// No account's key: one since deleted, the operator's from before accounts.
	ghost := identity.LocalScope("ghost")
	if h.psrv.webhookGenericAllowed(sessionResultOwnerKey(&ghost)) || h.psrv.webhookGenericAllowed(sessionResultOwnerKey(nil)) {
		t.Fatal("a key that is no account's may use the generic shape")
	}
}
