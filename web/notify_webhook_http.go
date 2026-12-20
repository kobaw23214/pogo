package web

// The account's own notification webhook (notify_webhook.go), as the page
// reaches it: GET, PUT and DELETE /api/me/notify-webhook and POST
// /api/me/notify-webhook/test. Each acts on the caller's own account only and
// takes no other account's name; the address and the secret are written,
// never read back.

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/yosukeno/pogo/identity"
	"github.com/yosukeno/pogo/session"
)

// webhookView is what the page is shown of the setting.
type webhookView struct {
	Available      bool          `json:"available"`
	Configured     bool          `json:"configured"`
	Preset         string        `json:"preset,omitempty"`
	Host           string        `json:"host,omitempty"`
	Tail           string        `json:"tail,omitempty"`
	HasSecret      bool          `json:"has_secret,omitempty"`
	Kinds          webhookKinds  `json:"kinds"`
	WithTitle      bool          `json:"with_title"`
	Status         webhookStatus `json:"status"`
	GenericAllowed bool          `json:"generic_allowed"`
}

type webhookInput struct {
	Preset    string       `json:"preset"`
	URL       *string      `json:"url,omitempty"`
	Secret    *string      `json:"secret,omitempty"`
	Kinds     webhookKinds `json:"kinds"`
	WithTitle bool         `json:"with_title"`
	Locale    string       `json:"locale"`
	Origin    string       `json:"origin"`
	TimeZone  string       `json:"time_zone"`
	UTCOffset int          `json:"utc_offset"`
}

var webhookLocales = map[string]bool{"zh-CN": true, "en": true, "zh-TW": true, "ja": true, "ko": true, "de": true, "fr": true, "es": true}

func (s *Server) notifyWebhookRoutes() {
	s.mux.HandleFunc("GET /api/me/notify-webhook", s.handleWebhookGet)
	s.mux.HandleFunc("PUT /api/me/notify-webhook", s.handleWebhookPut)
	s.mux.HandleFunc("DELETE /api/me/notify-webhook", s.handleWebhookDelete)
	s.mux.HandleFunc("POST /api/me/notify-webhook/test", s.handleWebhookTest)
}

// webhookCaller is whose setting a request is about: a local account's, or the
// operator's on a server without accounts. Nobody else has one (a page an
// Agent was published on, a machine credential).
func (s *Server) webhookCaller(w http.ResponseWriter, r *http.Request) (key string, admin bool, ok bool) {
	if id, found := identityFrom(r); found && !id.Local && (id.Username != "" || id.Scope != (identity.Scope{}) || id.Admin) {
		writeErr(w, http.StatusForbidden, errors.New("not_an_account"))
		return "", false, false
	}
	if s.multiuser() {
		if id, found := identityFrom(r); !found || id.Username == "" {
			writeErr(w, http.StatusForbidden, errors.New("not_an_account"))
			return "", false, false
		}
	}
	return sessionResultOwnerKey(s.assistantOwner(r)), s.adminRequest(r), true
}

// webhookGenericAllowed is whether the account behind an owner key may send in
// the generic shape now — what the notifier asks before each send. On a server
// without accounts, the operator; on one with them, an account that is an
// admin today. A key that is no account's (one since deleted, the operator's
// from before accounts were turned on) may not.
func (s *Server) webhookGenericAllowed(key string) bool {
	if !s.multiuser() {
		return key == sessionResultOwnerKey(nil)
	}
	for _, name := range append([]string{bootstrapUser}, s.auth.usernames()...) {
		owner := identity.LocalScope(name)
		if sessionResultOwnerKey(&owner) == key {
			return s.accountUsable(&owner) && s.auth.isAdmin(name)
		}
	}
	return false
}

func (s *Server) webhookView(key string, admin bool) webhookView {
	v := webhookView{Available: !s.webhooks.off, GenericAllowed: admin, Kinds: webhookKinds{Waiting: true, Finished: true}}
	cfg, ok := s.webhooks.config(key)
	if !ok {
		return v
	}
	v.Configured, v.Preset, v.Kinds, v.WithTitle, v.Status, v.HasSecret = true, cfg.Preset, cfg.Kinds, cfg.WithTitle, cfg.Status, cfg.Secret != ""
	if u, err := url.Parse(cfg.URL); err == nil {
		v.Host = u.Hostname()
	}
	v.Tail = webhookTail(cfg.URL)
	return v
}

func (s *Server) handleWebhookGet(w http.ResponseWriter, r *http.Request) {
	key, admin, ok := s.webhookCaller(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, s.webhookView(key, admin))
}

func (s *Server) handleWebhookPut(w http.ResponseWriter, r *http.Request) {
	key, admin, ok := s.webhookCaller(w, r)
	if !ok {
		return
	}
	if s.webhooks.off {
		writeErr(w, http.StatusForbidden, errors.New("webhook_off"))
		return
	}
	var in webhookInput
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, errors.New("body"))
		return
	}
	existing, had := s.webhooks.config(key)
	cfg := webhookConfig{Preset: in.Preset, Kinds: in.Kinds, WithTitle: in.WithTitle}
	switch {
	case in.URL != nil:
		u, err := checkWebhookURL(in.Preset, *in.URL, admin)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		cfg.URL = u
	case had && existing.Preset == in.Preset:
		// The kinds or the title changed, not the address: it stays, and is
		// checked again as if newly given (an admin who is one no longer).
		u, err := checkWebhookURL(in.Preset, existing.URL, admin)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		cfg.URL = u
	default:
		writeErr(w, http.StatusBadRequest, refuseWebhook("address_missing"))
		return
	}
	switch {
	case in.Secret != nil:
		secret := strings.TrimSpace(*in.Secret)
		if len(secret) > webhookSecretMax || strings.ContainsAny(secret, "\r\n") {
			writeErr(w, http.StatusBadRequest, refuseWebhook("secret"))
			return
		}
		cfg.Secret = secret
	case had && existing.URL == cfg.URL:
		cfg.Secret = existing.Secret
	}
	if cfg.Preset == webhookWeCom {
		cfg.Secret = "" // WeCom's group bot signs nothing
	}
	origin, err := checkWebhookOrigin(in.Origin)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	cfg.Origin = origin
	cfg.Locale = "zh-CN"
	if webhookLocales[in.Locale] {
		cfg.Locale = in.Locale
	}
	if tz := strings.TrimSpace(in.TimeZone); tz != "" && len(tz) <= 64 {
		if _, err := time.LoadLocation(tz); err == nil {
			cfg.TimeZone = tz
		}
	}
	if in.UTCOffset >= -14*60 && in.UTCOffset <= 14*60 {
		cfg.UTCOffset = in.UTCOffset
	}
	// Saving starts afresh: a setting that had been switched off for failing is on again.
	if err := s.webhooks.store.Save(key, cfg); err != nil {
		writeErr(w, http.StatusInternalServerError, errors.New("save"))
		return
	}
	s.webhooks.forget(key)
	writeJSON(w, http.StatusOK, s.webhookView(key, admin))
}

func (s *Server) handleWebhookDelete(w http.ResponseWriter, r *http.Request) {
	key, admin, ok := s.webhookCaller(w, r)
	if !ok {
		return
	}
	if err := s.webhooks.store.Delete(key); err != nil {
		writeErr(w, http.StatusInternalServerError, errors.New("delete"))
		return
	}
	s.webhooks.forget(key)
	writeJSON(w, http.StatusOK, s.webhookView(key, admin))
}

func (s *Server) handleWebhookTest(w http.ResponseWriter, r *http.Request) {
	key, admin, ok := s.webhookCaller(w, r)
	if !ok {
		return
	}
	if s.webhooks.off {
		writeErr(w, http.StatusForbidden, errors.New("webhook_off"))
		return
	}
	cfg, had := s.webhooks.config(key)
	if !had {
		writeErr(w, http.StatusNotFound, errors.New("not_configured"))
		return
	}
	// Asked again, not only when saved: an admin made an ordinary account
	// keeps a generic address on file, and it does not go out.
	if cfg.Preset == webhookGeneric && !admin {
		writeErr(w, http.StatusForbidden, refuseWebhook("generic_admin_only"))
		return
	}
	status, allowed := s.webhooks.test(key, cfg)
	if !allowed {
		writeErr(w, http.StatusTooManyRequests, errors.New("test_too_often"))
		return
	}
	writeJSON(w, http.StatusOK, status)
}

// webhookOutcome is what a run's end is worth telling: "done", "failed", or
// "" — stopped by a person, or ended to wait for one (its card says that).
func webhookOutcome(endReason, errText string) string {
	switch endReason {
	case "aborted", "cancelled", "waiting_human", "waiting_confirmation":
		return ""
	}
	if errText != "" || (endReason != "" && endReason != "completed") {
		return "failed"
	}
	return "done"
}

// webhookFinishedAfter: a run that ended sooner was still being waited for.
const webhookFinishedAfter = 30 * time.Second

// sessionWebhookObserver turns a conversation's runs, confirmations and
// questions into what the account's webhook may be told. It runs inside the
// hub's publish, so it only notes and hands on (notify_webhook.go's observe
// takes no other lock and reads no file).
func (m *Manager) sessionWebhookObserver(owner *identity.Scope, sid, agentID, agentName string) func(Event) {
	key := sessionResultOwnerKey(owner)
	var mu sync.Mutex
	var runID string
	var started time.Time
	return func(e Event) {
		notify := m.sessionWebhook
		if notify == nil {
			return
		}
		base := webhookEvent{Session: sid, AgentID: agentID, Agent: agentName}
		switch e.Type {
		case EvRunStart:
			mu.Lock()
			runID, started = e.RunID, time.Now()
			mu.Unlock()
		case EvRunEnd:
			mu.Lock()
			id, began := runID, started
			runID, started = "", time.Time{}
			mu.Unlock()
			what := webhookOutcome(e.EndReason, e.Error)
			if what == "" {
				return
			}
			var took time.Duration
			if !began.IsZero() {
				took = time.Since(began)
				if what == "done" && took <= webhookFinishedAfter {
					return
				}
			}
			if id == "" {
				id = strconv.FormatInt(time.Now().UnixNano(), 36)
			}
			ev := base
			ev.Dedup, ev.Kind, ev.What, ev.Took = "run:"+sid+":"+id, "finished", what, took
			notify(key, ev)
		case EvGateRequest:
			ev := base
			ev.Dedup, ev.Kind, ev.What = "wait:"+sid+":"+e.GateID, "waiting", "approval"
			notify(key, ev)
		case EvUserInputRequest:
			request := ""
			if e.UserInput != nil {
				request = e.UserInput.RequestID
			}
			ev := base
			ev.Dedup, ev.Kind, ev.What = "ask:"+sid+":"+request, "waiting", "question"
			notify(key, ev)
		}
	}
}

// webhookFacts is what a notification may say about a loaded conversation:
// its title (sent only when the account asked) and when it began. Called from
// the notifier's own goroutine, never inside a publish.
func (m *Manager) webhookFacts(sid string) (string, time.Time) {
	s := m.loadedSession(sid)
	if s == nil {
		return "", time.Time{}
	}
	title := ""
	if text := s.hub.FirstUserTitle(); text != "" {
		title = session.Title(text)
	}
	s.mu.Lock()
	created := s.store.CreatedAt()
	s.mu.Unlock()
	var began time.Time
	if created > 0 {
		began = time.UnixMilli(created)
	}
	return title, began
}
