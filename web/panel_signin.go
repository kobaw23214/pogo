package web

// The panel proxy (/panels/<name>/) forwards to backends on the server's
// network. Where accounts exist it is for people signed in, any account; an
// instance without accounts keeps it open, as the Panel doc says. On every
// instance Pogo's own credentials stop at the proxy: the sign-in cookie, the
// panel cookie below, and a Pogo key in the Authorization header or the
// ?token= query never reach a backend, and a backend cannot set Pogo's
// cookies through it.
//
// A page signed in with an access key sends the key as a header, which a
// frame's navigation cannot carry. GET /api/panels, which that page loads at
// boot, gives it a panel cookie: HttpOnly, SameSite=Strict, sent only under
// /panels/, good there and nowhere else, bound to the key it was given for
// (the account's key changing or the account going ends it), and never
// longer-lived than a password sign-in.

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

const (
	panelGrantCookie = "pogo_panel_grant"
	panelGrantPath   = "/panels/"
)

// isPanelPath reports whether a request goes to the panel proxy (or would,
// for a name that is not registered: the answer must not say which).
func isPanelPath(p string) bool {
	return p == "/panels" || strings.HasPrefix(p, "/panels/")
}

// panelCaller resolves who is asking for a panel: the ordinary channels
// first, then the panel cookie.
func (s *Server) panelCaller(r *http.Request) (requestIdentity, bool) {
	if id, ok := s.authenticate(r); ok {
		return id, true
	}
	if user, ok := s.panelGrantUser(r, time.Now()); ok {
		return s.localIdentity(user), true
	}
	return requestIdentity{}, false
}

// keyAccount is the account a Pogo key enters: an account's own access key,
// or the deployment token, which is the default admin's where accounts exist.
func (s *Server) keyAccount(key string) (string, bool) {
	if key == "" {
		return "", false
	}
	if user, ok := s.auth.userByToken(key); ok {
		return user, true
	}
	if s.opts.Token != "" && subtle.ConstantTimeCompare([]byte(key), []byte(s.opts.Token)) == 1 {
		return bootstrapUser, true
	}
	return "", false
}

// isAppKey reports whether value is one of Pogo's keys, which a panel
// backend never gets.
func (s *Server) isAppKey(value string) bool {
	_, ok := s.keyAccount(value)
	return ok
}

type panelGrant struct {
	User    string `json:"u"`
	Expires int64  `json:"e"` // Unix seconds
	Issued  int64  `json:"i"` // Unix milliseconds, against the account's SessionsFrom
	Key     string `json:"k"` // hex SHA-256 of the key the grant was given for
}

func (s *Server) panelGrantMAC(payload string) []byte {
	mac := hmac.New(sha256.New, s.auth.key)
	// A purpose of its own: a panel cookie never verifies as a sign-in.
	mac.Write([]byte("pogo-panel-grant/v1\n"))
	mac.Write([]byte(payload))
	return mac.Sum(nil)
}

func keyDigest(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])
}

// grantPanels gives the caller signed in with key a panel cookie for user.
func (s *Server) grantPanels(w http.ResponseWriter, user, key string, now time.Time) {
	raw, err := json.Marshal(panelGrant{User: user, Expires: now.Add(sessionTTL).Unix(), Issued: now.UnixMilli(), Key: keyDigest(key)})
	if err != nil {
		return
	}
	payload := base64.RawURLEncoding.EncodeToString(raw)
	http.SetCookie(w, &http.Cookie{
		Name:     panelGrantCookie,
		Value:    payload + "." + base64.RawURLEncoding.EncodeToString(s.panelGrantMAC(payload)),
		Path:     panelGrantPath,
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
	})
}

// clearPanelGrant is signing out's half.
func clearPanelGrant(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{Name: panelGrantCookie, Value: "", Path: panelGrantPath, HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: -1})
}

// panelGrantUser verifies the panel cookie: signed here, not expired, and the
// key it was given for still the account's.
func (s *Server) panelGrantUser(r *http.Request, now time.Time) (string, bool) {
	if !s.auth.Enabled() {
		return "", false
	}
	c, err := r.Cookie(panelGrantCookie)
	if err != nil || c.Value == "" {
		return "", false
	}
	payload, sig, ok := strings.Cut(c.Value, ".")
	if !ok {
		return "", false
	}
	got, err := base64.RawURLEncoding.DecodeString(sig)
	if err != nil || !hmac.Equal(got, s.panelGrantMAC(payload)) {
		return "", false
	}
	raw, err := base64.RawURLEncoding.DecodeString(payload)
	var g panelGrant
	if err != nil || json.Unmarshal(raw, &g) != nil || g.User == "" || now.Unix() > g.Expires {
		return "", false
	}
	if g.User == bootstrapUser && s.opts.Token != "" && subtle.ConstantTimeCompare([]byte(g.Key), []byte(keyDigest(s.opts.Token))) == 1 {
		return g.User, true
	}
	s.auth.mu.RLock()
	rec, known := s.auth.users[g.User]
	s.auth.mu.RUnlock()
	if !known || rec.Token == "" || g.Issued < rec.SessionsFrom || subtle.ConstantTimeCompare([]byte(g.Key), []byte(keyDigest(rec.Token))) != 1 {
		return "", false
	}
	return g.User, true
}

// grantPanelsOnKey is GET /api/panels' part: a caller that came in on a key
// gets the panel cookie for the account that key enters.
func (s *Server) grantPanelsOnKey(w http.ResponseWriter, r *http.Request) {
	if !s.multiuser() {
		return
	}
	key := bearerOrQueryToken(r)
	user, ok := s.keyAccount(key)
	if !ok {
		return
	}
	if id, signed := identityFrom(r); !signed || !id.Local || id.Username != user {
		return
	}
	s.grantPanels(w, user, key, time.Now())
}

// panelRequest is r as a panel backend may see it: Pogo's cookies, and a Pogo
// key in the Authorization header or the ?token= query, taken out; the rest
// exactly as sent. A backend's own cookies, bearer and token pass.
func (s *Server) panelRequest(r *http.Request) *http.Request {
	out := r.Clone(r.Context())
	dropRequestCookies(out.Header, sessionCookie, panelGrantCookie)
	if values := out.Header.Values("Authorization"); len(values) > 0 {
		kept := make([]string, 0, len(values))
		for _, v := range values {
			if !s.isAppKey(strings.TrimPrefix(v, "Bearer ")) {
				kept = append(kept, v)
			}
		}
		if len(kept) != len(values) {
			out.Header.Del("Authorization")
			for _, v := range kept {
				out.Header.Add("Authorization", v)
			}
		}
	}
	if q := dropKeyParams(out.URL.RawQuery, s.isAppKey); q != out.URL.RawQuery {
		out.URL.RawQuery = q
		out.URL.ForceQuery = false
	}
	return out
}

// dropRequestCookies takes the named cookies out of a request's Cookie
// header and leaves the others as they were written.
func dropRequestCookies(h http.Header, names ...string) {
	lines := h.Values("Cookie")
	if len(lines) == 0 {
		return
	}
	var kept []string
	dropped := false
	for _, line := range lines {
		for _, part := range strings.Split(line, ";") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			name, _, _ := strings.Cut(part, "=")
			if slices.Contains(names, strings.TrimSpace(name)) {
				dropped = true
				continue
			}
			kept = append(kept, part)
		}
	}
	if !dropped {
		return
	}
	h.Del("Cookie")
	if len(kept) > 0 {
		h.Set("Cookie", strings.Join(kept, "; "))
	}
}

// dropKeyParams takes token=<a Pogo key> out of a raw query and leaves every
// other pair, and their order and spelling, as they were.
func dropKeyParams(raw string, isKey func(string) bool) string {
	if raw == "" {
		return raw
	}
	parts := strings.Split(raw, "&")
	kept := make([]string, 0, len(parts))
	for _, part := range parts {
		key, value, _ := strings.Cut(part, "=")
		if k, err := url.QueryUnescape(key); err == nil && k == "token" {
			if v, err := url.QueryUnescape(value); err == nil && isKey(v) {
				continue
			}
		}
		kept = append(kept, part)
	}
	if len(kept) == len(parts) {
		return raw
	}
	return strings.Join(kept, "&")
}

// dropAppSetCookies takes out of a panel's answer the cookies named like
// Pogo's sign-in and the panel cookie: a backend cannot set them through the
// proxy.
func dropAppSetCookies(h http.Header) {
	values := h.Values("Set-Cookie")
	if len(values) == 0 {
		return
	}
	kept := make([]string, 0, len(values))
	for _, v := range values {
		name, _, _ := strings.Cut(v, "=")
		if name = strings.TrimSpace(name); name == sessionCookie || name == panelGrantCookie {
			continue
		}
		kept = append(kept, v)
	}
	if len(kept) == len(values) {
		return
	}
	h.Del("Set-Cookie")
	for _, v := range kept {
		h.Add("Set-Cookie", v)
	}
}
