package web

import (
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/yosukeno/pogo/identity"
)

const testAgentDeleteKey = "1234567890abcdef1234567890abcdef1234567890abcdef1234567890abcdef"

var testAgentDeleteDigest = sha256.Sum256([]byte(testAgentDeleteKey))

func TestAgentDeleteRequiresOperatorKey(t *testing.T) {
	h := newMultiuserHarness(t, nil)
	const password = " 账户 password  "
	hash, err := hashPassword(password)
	if err != nil {
		t.Fatal(err)
	}
	h.armUsers(map[string]userRecord{
		"alice": {Username: "alice", Token: aliceToken, Hash: hash, Admin: true},
		"bob":   {Username: "bob", Token: bobToken},
	})
	owner := identity.LocalScope("alice")
	a, err := h.mgr.studio.putOwned("", studioInputFor(t, "Confirm deletion"), 0, &owner)
	if err != nil {
		t.Fatal(err)
	}
	path := "/api/manage/agents/" + a.ID
	h.expect(aliceToken, http.MethodGet, path+"/delete-preview", "", http.StatusOK)
	// Someone else's Agent stays inaccessible even with the deletion key.
	h.expect(bobToken, http.MethodDelete, path, studioDeleteCredentialBody(testAgentDeleteKey), http.StatusNotFound)
	for _, tc := range []struct {
		body   string
		status int
		code   string
	}{
		{"", 400, "credential_required"},
		{studioDeleteCredentialBody("   "), 400, "credential_required"},
		{studioDeleteCredentialBody(aliceToken) + "{}", 400, "credential_required"},
		{studioDeleteCredentialBody(strings.Repeat("x", 5000)), 400, "credential_required"},
		{studioBody(map[string]string{"username": "bob", "credential": bobToken}), 403, "invalid_credential"},
		{studioDeleteCredentialBody(h.token), 403, "invalid_credential"},
		{studioDeleteCredentialBody(aliceToken), 403, "invalid_credential"},
	} {
		raw := h.expect(aliceToken, http.MethodDelete, path, tc.body, tc.status)
		var response struct{ Code string }
		if json.Unmarshal(raw, &response) != nil || response.Code != tc.code || strings.Contains(string(raw), bobToken) {
			t.Fatalf("unexpected confirmation response: %s", raw)
		}
		if _, pending := h.psrv.purges.log.get(a.ID); pending {
			t.Fatal("an unconfirmed request queued a deletion")
		}
		if got, ok := h.mgr.studio.agentRecord(a.ID); !ok || got.Deleted {
			t.Fatal("an unconfirmed request removed the Agent")
		}
	}

	// Even the account's exact password cannot confirm a cookie session.
	cookie, err := h.psrv.auth.signSession("alice", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		body   string
		status int
	}{{"", 400}, {studioDeleteCredentialBody(password), 403}, {studioDeleteCredentialBody(testAgentDeleteKey), 204}} {
		req, err := http.NewRequest(http.MethodDelete, h.srv.URL+path, strings.NewReader(tc.body))
		if err != nil {
			t.Fatal(err)
		}
		req.AddCookie(&http.Cookie{Name: sessionCookie, Value: cookie})
		resp, err := h.srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != tc.status {
			t.Fatalf("password session delete: got %d, want %d", resp.StatusCode, tc.status)
		}
	}
}

func TestAgentDeleteRetryRequiresConfirmation(t *testing.T) {
	h := newMultiuserHarness(t, nil)
	owner := identity.LocalScope("alice")
	a, err := h.mgr.studio.putOwned("", studioInputFor(t, "Partial deletion"), 0, &owner)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.psrv.purges.log.begin(a.ID, a, "alice"); err != nil {
		t.Fatal(err)
	}
	if _, err := h.mgr.studio.markDeleted(a.ID); err != nil {
		t.Fatal(err)
	}
	path := "/api/manage/agents/" + a.ID
	h.expect(aliceToken, http.MethodDelete, path, "", http.StatusBadRequest)
	h.expect(aliceToken, http.MethodDelete, path, studioDeleteCredentialBody(bobToken), http.StatusForbidden)
	if _, pending := h.psrv.purges.log.get(a.ID); !pending {
		t.Fatal("failed confirmation should leave the pending deletion untouched")
	}
	h.expect(aliceToken, http.MethodDelete, path, studioDeleteCredentialBody(testAgentDeleteKey), http.StatusNoContent)
}

func TestAgentDeleteTokenOnlyConfirmation(t *testing.T) {
	s := &Server{auth: &authStore{}}
	confirm := func(credential string, want int) {
		t.Helper()
		r := httptest.NewRequest(http.MethodDelete, "/", strings.NewReader(studioDeleteCredentialBody(credential)))
		w := httptest.NewRecorder()
		if ok := s.confirmAgentDeletion(w, r); ok != (want == http.StatusOK) || w.Code != want {
			t.Fatalf("confirmed=%v status=%d, want status %d", ok, w.Code, want)
		}
	}
	confirm("anything", http.StatusForbidden)
	s.opts.Token = "test-operator-key"
	confirm(s.opts.Token, http.StatusForbidden)
	confirm(testAgentDeleteKey, http.StatusForbidden)
	s.opts.AgentDeleteKeySHA256 = testAgentDeleteDigest
	confirm("", http.StatusBadRequest)
	confirm(s.opts.Token, http.StatusForbidden)
	confirm(testAgentDeleteKey+"\n", http.StatusOK)
	for range maxLoginFails {
		confirm("wrong-key", http.StatusForbidden)
	}
	confirm(testAgentDeleteKey, http.StatusTooManyRequests)
	if !s.auth.loginAllowed("192.0.2.1", time.Now()) {
		t.Fatal("deletion attempts interfered with login")
	}
}
