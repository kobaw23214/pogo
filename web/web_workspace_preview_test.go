package web

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestWorkspacePreviewNavigationChecksTheCurrentAccount(t *testing.T) {
	const accountKey = "fixture-account-key"
	const operatorKey = "fixture-operator-key"
	s := &Server{opts: ServerOptions{Token: operatorKey}, auth: &authStore{path: "synthetic", users: map[string]userRecord{
		"bob": {Username: "bob", Token: accountKey, EventAccountID: "first"},
	}}}
	issue := func(key string, when time.Time) *http.Cookie {
		t.Helper()
		req := httptest.NewRequest("GET", "https://local.test/api/panels", nil)
		req.Header.Set("Authorization", "Bearer "+key)
		out := httptest.NewRecorder()
		s.writeWorkspacePreviewCookie(out, req, when)
		cookies := out.Result().Cookies()
		if len(cookies) != 1 || !cookies[0].HttpOnly || !cookies[0].Secure || cookies[0].SameSite != http.SameSiteStrictMode || cookies[0].Path != workspacePreviewPath {
			t.Fatal("expected a preview-only browser cookie")
		}
		return cookies[0]
	}
	check := func(cookie *http.Cookie, user string, want bool) {
		t.Helper()
		req := httptest.NewRequest("GET", "/api/web-service-previews/wp_11111111111111111111111111111111/authorize", nil)
		req.AddCookie(cookie)
		got, ok := s.workspacePreviewCaller(req)
		if ok != want || ok && got.Username != user {
			t.Fatalf("identity %q ok=%v", got.Username, ok)
		}
		if _, ok := s.authenticate(req); ok {
			t.Fatal("a preview cookie authenticated as an application credential")
		}
		req.URL.RawQuery = "token=" + accountKey
		if _, ok := s.workspacePreviewCaller(req); ok {
			t.Fatal("accepted a key from a link")
		}
	}
	now := time.Now()
	cookie := issue(accountKey, now)
	check(cookie, "bob", true)
	check(issue(accountKey, now.Add(-sessionTTL-time.Minute)), "", false)
	rec := s.auth.users["bob"]
	rec.EventAccountID = "second"
	s.auth.users["bob"] = rec
	check(cookie, "", false)
	rec.EventAccountID = "first"
	rec.SessionsFrom = now.Add(time.Hour).UnixMilli()
	s.auth.users["bob"] = rec
	check(cookie, "", false)
	rec.SessionsFrom = 0
	rec.Token = "fixture-rotated-key"
	s.auth.users["bob"] = rec
	check(cookie, "", false)
	s.auth = &authStore{}
	op := issue(operatorKey, now)
	check(op, "", true)
	s.opts.Token = "another-operator-key"
	check(op, "", false)
}

func TestWorkspacePreviewOlderPlatformHasNoEntry(t *testing.T) {
	w := newWebUnitHarness(t)
	u := w.imported(aliceToken, webUnitProject(), false)["id"].(string)
	sid := w.studioConversationAs(aliceToken, w.agent)
	base := "/api/web-units/" + u + "/workspace/"
	copy := w.call(aliceToken, http.MethodPost, base+"open", map[string]any{"session_id": sid, "operation_id": "open"}, http.StatusOK)
	if _, found := copy["can_preview"]; found {
		t.Fatal("older platform advertised preview")
	}
	w.call(aliceToken, http.MethodPost, base+"preview", map[string]any{"session_id": sid, "operation_id": "preview", "project_root": copy["project_root"]}, webUnitStatus("FEATURE_UNAVAILABLE"))
	w.call(aliceToken, http.MethodGet, "/api/web-service-previews/wp_11111111111111111111111111111111/authorize", nil, http.StatusNotFound)
}
