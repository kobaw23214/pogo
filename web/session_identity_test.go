package web

import (
	"encoding/json"
	"net/http"
	"testing"
)

// A view that takes its transcript from the stream asks only who the session
// is: ?snapshot=0 answers the identity without the transcript, and the plain
// request still carries it.
func TestSessionIdentityWithoutTranscript(t *testing.T) {
	h := newHarness(t, nil)
	sid := h.createSession()

	read := func(path string) map[string]json.RawMessage {
		t.Helper()
		resp := h.do(http.MethodGet, path, "")
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s: %d", path, resp.StatusCode)
		}
		var out map[string]json.RawMessage
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Fatal(err)
		}
		return out
	}

	identity := read("/api/sessions/" + sid + "?snapshot=0")
	if string(identity["session_id"]) != `"`+sid+`"` {
		t.Fatalf("session_id = %s", identity["session_id"])
	}
	if _, ok := identity["snapshot"]; ok {
		t.Fatal("?snapshot=0 still sent the transcript")
	}
	if _, ok := read("/api/sessions/" + sid)["snapshot"]; !ok {
		t.Fatal("the plain request lost its snapshot")
	}
}
