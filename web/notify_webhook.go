package web

// The outgoing notification webhook (parity list #2, 11-16). An account can
// give one address — a Feishu, DingTalk or WeCom group bot, or, for an admin's
// own account, any https address in a generic JSON shape — and the server
// tells it "which Agent, which conversation, what happened, a link" when one
// of the account's conversations finishes or waits for them while no page of
// theirs would say so itself, and when one of its standing Web services stops
// or goes back from a version by itself. The plan was reviewed by core-review before it
// was built (ui-tasks-files-notify-webhook-plan.md in the program's shared
// notes). Its rules, as this file keeps them:
//
//   - Nothing of the conversation's content: no answer, command, path, file
//     name or error text. The conversation's title comes from its first
//     message, so it is said only when the account turned that on; otherwise
//     "the conversation begun at 11:05".
//   - Out through tools.PublicHTTP, web_fetch's way: every address the name
//     resolves to must be public, the dialler gets only those, a proxy is
//     always given the checked address, no redirect is followed.
//   - The presets' hosts, paths and parameters are fixed (a Feishu token is
//     letters, digits and "-"); the generic shape is an admin's, for their own
//     account, asked again at each send and test: an admin made an ordinary
//     account keeps the setting on file, and nothing goes out in that shape.
//   - Written, never read back: the page sees the preset, the host and the
//     last four characters. Logs name the host; no error carries the address
//     (DingTalk's and WeCom's token is in its query, and DingTalk's signature).
//     What the other side answers comes back as its status code and, for a
//     preset, its errcode and errmsg cut to 200 characters.
//   - Stored per account outside every workspace and read root, a 0600 file in
//     a 0700 directory, behind webhookStore so an encrypted store can replace
//     the files. Deleting the account deletes it.
//   - Sent in the background: four at a time across the server, merged per
//     account over ten seconds, at most six a minute; a network failure or a
//     5xx is tried twice more, after 30 seconds and two minutes; five failures
//     in a row switch it off until the account saves or tests it again. What is
//     still waiting when the server stops is dropped.
//
// "No page would say so itself": an account has a page in front when its
// activity stream is connected or a visible page polled the activity in the
// last 35 seconds, and a page that will notify from the background when a
// hidden page asked about its runs with notify=1 (agent/awayWatch.ts) in the
// last 45 seconds. Ten seconds after the first event the question is asked;
// if any of them holds, nothing is sent.

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/yosukeno/pogo/tools"
)

// EnvNotifyWebhook set to 0 switches the outgoing webhook off for the whole
// deployment: nothing is sent, and the page says the deployment does not allow it.
const EnvNotifyWebhook = "POGO_NOTIFY_WEBHOOK"

const (
	webhookFeishu   = "feishu"
	webhookDingTalk = "dingtalk"
	webhookWeCom    = "wecom"
	webhookGeneric  = "generic"

	webhookDelay         = 10 * time.Second // the grace before asking whether a page is there, and the merge window
	webhookPagePresence  = 35 * time.Second // a visible page polls the activity every 4 s, or every 30 s with its stream
	webhookWatchPresence = 45 * time.Second // a hidden page with notifications on asks every 15 s
	webhookPerMinute     = 6
	webhookTestsPerMin   = 3
	webhookConcurrency   = 4
	webhookTimeout       = 20 * time.Second
	webhookReadLimit     = 8 << 10
	webhookFailuresOff   = 5
	webhookSecretMax     = 256
	webhookURLMax        = 2048
)

// webhookRetries are the waits before the second and third attempt.
var webhookRetries = []time.Duration{30 * time.Second, 2 * time.Minute}

var webhookHosts = map[string][]string{
	webhookFeishu:   {"open.feishu.cn", "open.larksuite.com"},
	webhookDingTalk: {"oapi.dingtalk.com"},
	webhookWeCom:    {"qyapi.weixin.qq.com"},
}

type webhookKinds struct {
	Waiting  bool `json:"waiting"`
	Finished bool `json:"finished"`
}

// webhookStatus is what the last attempt came to, as the page may be told.
type webhookStatus struct {
	At       int64  `json:"at,omitempty"`      // unix ms
	OK       bool   `json:"ok"`                // the last attempt went through
	Code     int    `json:"code,omitempty"`    // the other side's HTTP status
	ErrCode  int    `json:"errcode,omitempty"` // a preset's own error code
	Message  string `json:"message,omitempty"` // a preset's own errmsg, cut short
	Problem  string `json:"problem,omitempty"` // "unreachable", "not_public", "rejected", "refused", "admin_only"
	Failures int    `json:"failures,omitempty"`
	Disabled bool   `json:"disabled,omitempty"`
}

type webhookConfig struct {
	Preset    string        `json:"preset"`
	URL       string        `json:"url"`
	Secret    string        `json:"secret,omitempty"`
	Kinds     webhookKinds  `json:"kinds"`
	WithTitle bool          `json:"with_title,omitempty"`
	Locale    string        `json:"locale,omitempty"`
	Origin    string        `json:"origin,omitempty"`
	TimeZone  string        `json:"time_zone,omitempty"`
	UTCOffset int           `json:"utc_offset,omitempty"` // minutes east of UTC, when the zone cannot be loaded
	Status    webhookStatus `json:"status"`
}

// webhookStore keeps one account's address. Files today; an encrypted store
// (the one MCP sign-in tokens will use) can take its place without the rest
// noticing.
type webhookStore interface {
	Load(key string) (webhookConfig, bool, error)
	Save(key string, c webhookConfig) error
	Delete(key string) error
}

type fileWebhookStore struct {
	dir string
	mu  sync.Mutex
}

func (f *fileWebhookStore) path(key string) string {
	sum := sha256.Sum256([]byte("notify:" + key))
	return filepath.Join(f.dir, hex.EncodeToString(sum[:])+".json")
}

func (f *fileWebhookStore) Load(key string) (webhookConfig, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	data, err := os.ReadFile(f.path(key))
	if errors.Is(err, os.ErrNotExist) {
		return webhookConfig{}, false, nil
	}
	if err != nil {
		return webhookConfig{}, false, err
	}
	var c webhookConfig
	if err := json.Unmarshal(data, &c); err != nil {
		return webhookConfig{}, false, err
	}
	return c, true, nil
}

func (f *fileWebhookStore) Save(key string, c webhookConfig) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := os.MkdirAll(f.dir, 0o700); err != nil {
		return err
	}
	if err := os.Chmod(f.dir, 0o700); err != nil {
		return err
	}
	data, err := json.Marshal(c)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(f.dir, ".webhook-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, f.path(key))
}

func (f *fileWebhookStore) Delete(key string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := os.Remove(f.path(key)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// --- what may be saved ------------------------------------------------------

// webhookInputError is a refusal the page words itself: Code names it.
type webhookInputError struct{ Code string }

func (e *webhookInputError) Error() string { return e.Code }

func refuseWebhook(code string) error { return &webhookInputError{Code: code} }

// checkWebhookURL accepts a preset's address only in that preset's shape — its
// host, its path, its one parameter — so nothing goes to another endpoint of
// the same host; the generic shape any https address, for an admin.
func checkWebhookURL(preset, raw string, admin bool) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > webhookURLMax {
		return "", refuseWebhook("address_missing")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.Opaque != "" {
		return "", refuseWebhook("address_not_https")
	}
	if u.User != nil || u.Fragment != "" {
		return "", refuseWebhook("address_shape")
	}
	if port := u.Port(); port != "" && port != "443" {
		return "", refuseWebhook("address_port")
	}
	host := strings.ToLower(u.Hostname())
	query := u.Query()
	onlyParam := func(name string) bool {
		return len(query) == 1 && len(query[name]) == 1 && strings.TrimSpace(query[name][0]) != ""
	}
	switch preset {
	case webhookFeishu:
		if !webhookHostIs(preset, host) {
			return "", refuseWebhook("address_host")
		}
		token, ok := strings.CutPrefix(u.EscapedPath(), "/open-apis/bot/v2/hook/")
		if !ok || !webhookFeishuToken(token) || u.RawQuery != "" {
			return "", refuseWebhook("address_shape")
		}
	case webhookDingTalk:
		if !webhookHostIs(preset, host) {
			return "", refuseWebhook("address_host")
		}
		if u.EscapedPath() != "/robot/send" || !onlyParam("access_token") {
			return "", refuseWebhook("address_shape")
		}
	case webhookWeCom:
		if !webhookHostIs(preset, host) {
			return "", refuseWebhook("address_host")
		}
		if u.EscapedPath() != "/cgi-bin/webhook/send" || !onlyParam("key") {
			return "", refuseWebhook("address_shape")
		}
	case webhookGeneric:
		if !admin {
			return "", refuseWebhook("generic_admin_only")
		}
	default:
		return "", refuseWebhook("preset")
	}
	return u.String(), nil
}

// webhookFeishuToken is the last segment of a Feishu hook's path: a UUID, so
// letters, digits and "-" only. Nothing else gets through — not "..", not an
// escape — that the other side could normalise into another path on its host
// (core-review, round 16).
func webhookFeishuToken(token string) bool {
	if token == "" {
		return false
	}
	for _, r := range token {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-') {
			return false
		}
	}
	return true
}

func webhookHostIs(preset, host string) bool {
	for _, h := range webhookHosts[preset] {
		if host == h {
			return true
		}
	}
	return false
}

// checkWebhookOrigin keeps only scheme://host[:port]: the page's own address,
// from which the server makes the links. Nothing else of the page's address.
func checkWebhookOrigin(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" {
		return "", refuseWebhook("origin")
	}
	return u.Scheme + "://" + u.Host, nil
}

// webhookTail is what the page shows of a saved address: its last four characters.
func webhookTail(raw string) string {
	r := []rune(raw)
	if len(r) <= 4 {
		return ""
	}
	return string(r[len(r)-4:])
}

// --- presence ------------------------------------------------------------------

type webhookPresence struct {
	mu      sync.Mutex
	page    map[string]time.Time
	watcher map[string]time.Time
}

func (p *webhookPresence) saw(m *map[string]time.Time, key string, at time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if *m == nil {
		*m = map[string]time.Time{}
	}
	(*m)[key] = at
}

// --- sending -------------------------------------------------------------------

// webhookEvent is one thing that happened, as much as a notification may say of
// it: in a conversation, or to a standing Web service (web_units.go), which has
// a name of its own and no conversation.
type webhookEvent struct {
	Dedup   string        // told once: "wait:<sid>:<id>", "run:<sid>:<run id>", "unit:<notice id>"
	Kind    string        // "waiting", "finished" or "service"
	What    string        // "approval", "question", "done", "failed"; of a service what its notice says (webunit.Notice)
	Session string        //
	AgentID string        // for the link
	Agent   string        // the Agent's name: a person gave it
	Took    time.Duration // a finished run's length; 0 when not known

	Service           string // a service's name: a person gave it
	Version, Restored int    // of a service: which version it is about, which runs instead
	// What the two are called (webunit/label.go).
	VersionLabel, RestoredLabel string
	// Capped: the Agent on the service was not asked to look into it, the
	// day's (this many) were used up.
	Capped int
}

type webhookNotifier struct {
	store  webhookStore
	do     func(ctx context.Context, req *http.Request) (*http.Response, error)
	stream func(key string) bool // the account's activity stream is connected
	// generic: the account may send in the generic shape — is an admin now.
	// Asked at each send, not only when the address was saved; nobody, until
	// the server says.
	generic func(key string) bool
	facts   func(sid string) (title string, began time.Time)
	now     func() time.Time
	delay   time.Duration
	retries []time.Duration
	logf    func(format string, args ...any)
	off     bool // EnvNotifyWebhook=0

	slots  chan struct{}
	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	presence webhookPresence

	mu      sync.Mutex
	closed  bool
	pending map[string]*webhookPending
	timers  map[*time.Timer]struct{}
	told    map[string]time.Time
	sent    map[string][]time.Time
	tests   map[string][]time.Time
	absent  map[string]bool // known to have no webhook
}

type webhookPending struct {
	events []webhookEvent
}

func newWebhookNotifier(store webhookStore) *webhookNotifier {
	ctx, cancel := context.WithCancel(context.Background())
	return &webhookNotifier{
		store:   store,
		do:      tools.PublicHTTP{PinProxy: true, Refusal: "notifications are only sent to public addresses"}.Do,
		stream:  func(string) bool { return false },
		generic: func(string) bool { return false },
		facts:   func(string) (string, time.Time) { return "", time.Time{} },
		now:     time.Now,
		delay:   webhookDelay, retries: webhookRetries,
		logf:  func(format string, args ...any) { fmt.Fprintf(os.Stderr, format, args...) },
		off:   strings.TrimSpace(os.Getenv(EnvNotifyWebhook)) == "0",
		slots: make(chan struct{}, webhookConcurrency),
		ctx:   ctx, cancel: cancel,
		pending: map[string]*webhookPending{}, timers: map[*time.Timer]struct{}{},
		told: map[string]time.Time{}, sent: map[string][]time.Time{}, tests: map[string][]time.Time{}, absent: map[string]bool{},
	}
}

// sawPage and sawWatcher are what the activity and runs endpoints report.
func (n *webhookNotifier) sawPage(key string) { n.presence.saw(&n.presence.page, key, n.now()) }
func (n *webhookNotifier) sawWatcher(key string) {
	n.presence.saw(&n.presence.watcher, key, n.now())
}

// present: some page of the account will tell them itself.
func (n *webhookNotifier) present(key string) bool {
	if n.stream(key) {
		return true
	}
	now := n.now()
	n.presence.mu.Lock()
	defer n.presence.mu.Unlock()
	if at, ok := n.presence.page[key]; ok && now.Sub(at) < webhookPagePresence {
		return true
	}
	if at, ok := n.presence.watcher[key]; ok && now.Sub(at) < webhookWatchPresence {
		return true
	}
	return false
}

// later runs f after d unless the notifier is closed first.
func (n *webhookNotifier) later(d time.Duration, f func()) {
	var t *time.Timer
	t = time.AfterFunc(d, func() {
		n.mu.Lock()
		delete(n.timers, t)
		closed := n.closed
		if !closed {
			n.wg.Add(1)
		}
		n.mu.Unlock()
		if closed {
			return
		}
		defer n.wg.Done()
		f()
	})
	n.timers[t] = struct{}{}
}

// observe takes one event of an account's conversation. Called from the
// conversation's observer, inside the hub's publish: it takes no lock but its
// own and reads no file.
func (n *webhookNotifier) observe(key string, ev webhookEvent) {
	if n == nil || n.off {
		return
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.closed || n.absent[key] {
		return
	}
	if _, dup := n.told[ev.Dedup]; dup {
		return
	}
	now := n.now()
	n.told[ev.Dedup] = now
	for k, at := range n.told {
		if now.Sub(at) > time.Hour {
			delete(n.told, k)
		}
	}
	p := n.pending[key]
	if p == nil {
		p = &webhookPending{}
		n.pending[key] = p
		n.later(n.delay, func() { n.flush(key) })
	}
	if len(p.events) < 50 {
		p.events = append(p.events, ev)
	}
}

// config is the account's saved address, remembered as absent when there is none.
func (n *webhookNotifier) config(key string) (webhookConfig, bool) {
	c, ok, err := n.store.Load(key)
	if err != nil {
		n.logf("notify webhook: reading an account's setting: %v\n", err)
		return webhookConfig{}, false
	}
	n.mu.Lock()
	if ok {
		delete(n.absent, key)
	} else {
		n.absent[key] = true
	}
	n.mu.Unlock()
	return c, ok
}

// forget is the account's setting changing or going: what was cached about it.
func (n *webhookNotifier) forget(key string) {
	n.mu.Lock()
	delete(n.absent, key)
	n.mu.Unlock()
}

func (n *webhookNotifier) flush(key string) {
	n.mu.Lock()
	p := n.pending[key]
	delete(n.pending, key)
	n.mu.Unlock()
	if p == nil || len(p.events) == 0 {
		return
	}
	cfg, ok := n.config(key)
	if !ok || cfg.Status.Disabled {
		return
	}
	events := make([]webhookEvent, 0, len(p.events))
	for _, ev := range p.events {
		// A service that stopped has both ended and waits for its owner.
		waiting, finished := ev.Kind == "waiting" || ev.Kind == "service", ev.Kind == "finished" || ev.Kind == "service"
		if waiting && cfg.Kinds.Waiting || finished && cfg.Kinds.Finished {
			events = append(events, ev)
		}
	}
	if len(events) == 0 || n.present(key) {
		return
	}
	// At most six a minute: past that, the next slot, and these merged into it.
	n.mu.Lock()
	now := n.now()
	recent := pruneTimes(n.sent[key], now, time.Minute)
	if len(recent) >= webhookPerMinute {
		wait := recent[0].Add(time.Minute).Sub(now)
		n.sent[key] = recent
		q := n.pending[key]
		if q == nil {
			q = &webhookPending{}
			n.pending[key] = q
			n.later(wait, func() { n.flush(key) })
		}
		q.events = append(events, q.events...)
		n.mu.Unlock()
		return
	}
	n.sent[key] = append(recent, now)
	n.mu.Unlock()
	n.deliver(key, events, 0)
}

func pruneTimes(times []time.Time, now time.Time, window time.Duration) []time.Time {
	out := times[:0]
	for _, at := range times {
		if now.Sub(at) < window {
			out = append(out, at)
		}
	}
	return out
}

// deliver sends one message for the events, and keeps what came of it.
func (n *webhookNotifier) deliver(key string, events []webhookEvent, attempt int) {
	cfg, ok := n.config(key)
	if !ok || cfg.Status.Disabled {
		return
	}
	if cfg.Preset == webhookGeneric && !n.generic(key) {
		n.refuseGeneric(key, cfg)
		return
	}
	facts := map[string]webhookFacts{}
	for _, ev := range events {
		if _, done := facts[ev.Session]; !done && ev.Session != "" {
			title, began := n.facts(ev.Session)
			facts[ev.Session] = webhookFacts{title: title, began: began}
		}
	}
	msg := composeWebhook(cfg, events, facts, n.now())
	status := n.send(cfg, msg)
	retry := !status.OK && (status.Problem == "unreachable" || status.Code >= 500) && attempt < len(n.retries)
	n.record(key, cfg, status, retry)
	if retry {
		n.mu.Lock()
		if !n.closed {
			n.later(n.retries[attempt], func() { n.deliver(key, events, attempt+1) })
		}
		n.mu.Unlock()
	}
}

// record keeps the outcome on the account's setting: five failures in a row
// switch it off. A retry still to come is not a failure yet.
func (n *webhookNotifier) record(key string, sent webhookConfig, status webhookStatus, retrying bool) {
	if retrying {
		return
	}
	cfg, ok := n.config(key)
	if !ok || cfg.URL != sent.URL {
		return // changed or removed meanwhile: that setting is not this one's to mark
	}
	if status.OK {
		status.Failures = 0
	} else {
		status.Failures = cfg.Status.Failures + 1
		status.Disabled = status.Failures >= webhookFailuresOff
	}
	cfg.Status = status
	if err := n.store.Save(key, cfg); err != nil {
		n.logf("notify webhook: saving an account's result: %v\n", err)
	}
}

// refuseGeneric is a generic address whose account is an admin no longer:
// nothing goes, and the setting says why. The address did not fail, so it
// does not count toward switching the setting off.
func (n *webhookNotifier) refuseGeneric(key string, sent webhookConfig) {
	host := ""
	if u, err := url.Parse(sent.URL); err == nil {
		host = u.Hostname()
	}
	n.logf("notify webhook: %s: admin_only\n", host)
	cfg, ok := n.config(key)
	if !ok || cfg.URL != sent.URL || cfg.Preset != webhookGeneric {
		return
	}
	cfg.Status = webhookStatus{At: n.now().UnixMilli(), Problem: "admin_only", Failures: cfg.Status.Failures}
	if err := n.store.Save(key, cfg); err != nil {
		n.logf("notify webhook: saving an account's result: %v\n", err)
	}
}

type webhookFacts struct {
	title string
	began time.Time
}

type webhookMessage struct {
	text  string
	items []map[string]any // the generic shape's
}

// send makes one request and says what came of it. The address goes nowhere
// but the request: logs name the host.
func (n *webhookNotifier) send(cfg webhookConfig, msg webhookMessage) webhookStatus {
	status := webhookStatus{At: n.now().UnixMilli()}
	req, err := buildWebhookRequest(cfg, msg, n.now())
	if err != nil {
		status.Problem = "refused"
		return status
	}
	select {
	case n.slots <- struct{}{}:
	case <-n.ctx.Done():
		status.Problem = "unreachable"
		return status
	}
	defer func() { <-n.slots }()
	ctx, cancel := context.WithTimeout(n.ctx, webhookTimeout)
	defer cancel()
	resp, err := n.do(ctx, req.WithContext(ctx))
	host := req.URL.Hostname()
	if err != nil {
		var refused *tools.NotPublicError
		if errors.As(err, &refused) {
			status.Problem = "not_public"
		} else {
			status.Problem = "unreachable"
		}
		n.logf("notify webhook: %s: %s\n", host, status.Problem)
		return status
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, webhookReadLimit))
	status.Code = resp.StatusCode
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		status.Problem = "rejected"
		n.logf("notify webhook: %s: HTTP %d\n", host, resp.StatusCode)
		return status
	}
	if cfg.Preset != webhookGeneric {
		code, text := webhookVendorResult(body)
		if code != 0 {
			status.Problem, status.ErrCode, status.Message = "rejected", code, cutRunes(text, 200)
			n.logf("notify webhook: %s: errcode %d\n", host, code)
			return status
		}
	}
	status.OK = true
	return status
}

// webhookVendorResult reads a bot's answer: DingTalk and WeCom say errcode and
// errmsg, Feishu code and msg (or StatusCode and StatusMessage). 0 is success.
func webhookVendorResult(body []byte) (int, string) {
	var r struct {
		ErrCode       *int   `json:"errcode"`
		ErrMsg        string `json:"errmsg"`
		Code          *int   `json:"code"`
		Msg           string `json:"msg"`
		StatusCode    *int   `json:"StatusCode"`
		StatusMessage string `json:"StatusMessage"`
	}
	if json.Unmarshal(body, &r) != nil {
		return 0, ""
	}
	switch {
	case r.ErrCode != nil:
		return *r.ErrCode, r.ErrMsg
	case r.Code != nil:
		return *r.Code, r.Msg
	case r.StatusCode != nil:
		return *r.StatusCode, r.StatusMessage
	}
	return 0, ""
}

func cutRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n]) + "…"
}

// buildWebhookRequest makes the request a preset expects, signed when the
// account gave a secret.
func buildWebhookRequest(cfg webhookConfig, msg webhookMessage, now time.Time) (*http.Request, error) {
	target, err := url.Parse(cfg.URL)
	if err != nil {
		return nil, err
	}
	var payload any
	header := http.Header{}
	switch cfg.Preset {
	case webhookFeishu:
		p := map[string]any{"msg_type": "text", "content": map[string]string{"text": msg.text}}
		if cfg.Secret != "" {
			ts := strconv.FormatInt(now.Unix(), 10)
			mac := hmac.New(sha256.New, []byte(ts+"\n"+cfg.Secret))
			p["timestamp"], p["sign"] = ts, base64.StdEncoding.EncodeToString(mac.Sum(nil))
		}
		payload = p
	case webhookDingTalk:
		payload = map[string]any{"msgtype": "text", "text": map[string]string{"content": msg.text}}
		if cfg.Secret != "" {
			ts := strconv.FormatInt(now.UnixMilli(), 10)
			mac := hmac.New(sha256.New, []byte(cfg.Secret))
			mac.Write([]byte(ts + "\n" + cfg.Secret))
			q := target.Query()
			q.Set("timestamp", ts)
			q.Set("sign", base64.StdEncoding.EncodeToString(mac.Sum(nil)))
			target.RawQuery = q.Encode()
		}
	case webhookWeCom:
		payload = map[string]any{"msgtype": "text", "text": map[string]string{"content": msg.text}}
	case webhookGeneric:
		payload = map[string]any{"source": "pogo", "text": msg.text, "items": msg.items, "at": now.UTC().Format(time.RFC3339)}
	default:
		return nil, refuseWebhook("preset")
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	if cfg.Preset == webhookGeneric && cfg.Secret != "" {
		mac := hmac.New(sha256.New, []byte(cfg.Secret))
		mac.Write(body)
		header.Set("X-Pogo-Signature", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	}
	req, err := http.NewRequest(http.MethodPost, target.String(), bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	for k, v := range header {
		req.Header[k] = v
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	req.Header.Set("User-Agent", "pogo-notify")
	return req, nil
}

// test sends "this is Pogo's test notification" now, whatever pages are open.
func (n *webhookNotifier) test(key string, cfg webhookConfig) (webhookStatus, bool) {
	n.mu.Lock()
	now := n.now()
	recent := pruneTimes(n.tests[key], now, time.Minute)
	if len(recent) >= webhookTestsPerMin {
		n.tests[key] = recent
		n.mu.Unlock()
		return webhookStatus{}, false
	}
	n.tests[key] = append(recent, now)
	n.mu.Unlock()
	words := webhookWordsFor(cfg.Locale)
	status := n.send(cfg, webhookMessage{text: "Pogo · " + words.test, items: []map[string]any{{"kind": "test"}}})
	if latest, ok := n.config(key); ok && latest.URL == cfg.URL {
		if status.OK {
			status.Failures = 0
		} else {
			status.Failures = latest.Status.Failures
		}
		latest.Status = status
		if err := n.store.Save(key, latest); err != nil {
			n.logf("notify webhook: saving an account's result: %v\n", err)
		}
	}
	return status, true
}

// Close drops what is waiting and stops what is in flight; nothing is retried.
func (n *webhookNotifier) Close() {
	if n == nil {
		return
	}
	n.mu.Lock()
	n.closed = true
	for t := range n.timers {
		t.Stop()
	}
	n.timers = map[*time.Timer]struct{}{}
	n.pending = map[string]*webhookPending{}
	n.mu.Unlock()
	n.cancel()
	n.wg.Wait()
}
