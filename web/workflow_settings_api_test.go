package web

import (
	"encoding/json"
	"net/http"
	"os"
	"testing"

	"github.com/yosukeno/pogo/prefs"
)

// The settings' workflow page: the limit is two hours until someone sets it,
// a save applies at once and lands in prefs.json, a restart reads it back,
// and the storage page's whole-file save carries it along untouched.
func TestWorkflowSettingsEndpoint(t *testing.T) {
	sweepEnv(t)
	front := prefsTestServer(t)
	view := func(code int, got map[string]any, want, effective float64) {
		t.Helper()
		if code != http.StatusOK || got["time_limit_minutes"] != want || got["effective_minutes"] != effective ||
			got["default_minutes"] != 120.0 || got["max_minutes"] != float64(prefs.WorkflowTimeLimitBound) {
			t.Fatalf("workflow settings: code %d, %v; want override %v, effective %v", code, got, want, effective)
		}
	}
	code, got := prefsRequest(t, front, "GET", "/api/workflow-settings", "")
	view(code, got, 0, 120)

	code, got = prefsRequest(t, front, "PUT", "/api/workflow-settings", `{"time_limit_minutes":30}`)
	view(code, got, 30, 30)
	if p, err := prefs.Load(prefs.Path()); err != nil || p.WorkflowTimeLimitMinutes != 30 {
		t.Fatalf("prefs.json after the save: %+v, %v", p, err)
	}

	// What the storage page sends: the fresh file with its own field changed.
	_, got = prefsRequest(t, front, "GET", "/api/prefs", "")
	whole, _ := got["prefs"].(map[string]any)
	if whole["workflow_time_limit_minutes"] != 30.0 {
		t.Fatalf("GET /api/prefs does not show the limit: %v", whole)
	}
	whole["spill_retention_days"] = 9
	body, _ := json.Marshal(whole)
	if code, _ = prefsRequest(t, front, "PUT", "/api/prefs", string(body)); code != http.StatusOK {
		t.Fatalf("whole-file save: %d", code)
	}
	code, got = prefsRequest(t, front, "GET", "/api/workflow-settings", "")
	view(code, got, 30, 30)

	for _, bad := range []string{`{}`, `{"time_limit_minutes":-1}`, `{"time_limit_minutes":1441}`, `{"time_limit_minutes":"60"}`} {
		if code, _ = prefsRequest(t, front, "PUT", "/api/workflow-settings", bad); code != http.StatusBadRequest {
			t.Errorf("PUT %s: %d, want 400", bad, code)
		}
	}
	code, got = prefsRequest(t, front, "GET", "/api/workflow-settings", "")
	view(code, got, 30, 30)

	// A restart: a new server over the same file starts with the saved limit.
	code, got = prefsRequest(t, prefsTestServer(t), "GET", "/api/workflow-settings", "")
	view(code, got, 30, 30)

	// 0 puts the default back and leaves the field out of the file.
	code, got = prefsRequest(t, front, "PUT", "/api/workflow-settings", `{"time_limit_minutes":0}`)
	view(code, got, 0, 120)
	if data, err := os.ReadFile(prefs.Path()); err != nil || json.Valid(data) && containsKey(data, "workflow_time_limit_minutes") {
		t.Fatalf("prefs.json still names a limit after going back to the default: %s, %v", data, err)
	}
}

// A file that will not load is a person's half-finished edit: the save applies
// for this process, says it was not kept, and leaves the file as it was.
func TestWorkflowSettingsLeaveABrokenPrefsFileAlone(t *testing.T) {
	sweepEnv(t)
	front := prefsTestServer(t)
	if err := os.WriteFile(prefs.Path(), []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, _ := prefsRequest(t, front, "PUT", "/api/workflow-settings", `{"time_limit_minutes":45}`)
	if code != http.StatusConflict {
		t.Fatalf("save over a broken prefs.json: %d, want 409", code)
	}
	if data, _ := os.ReadFile(prefs.Path()); string(data) != "{broken" {
		t.Fatalf("the broken file was rewritten: %q", data)
	}
	_, got := prefsRequest(t, front, "GET", "/api/workflow-settings", "")
	if got["effective_minutes"] != 45.0 {
		t.Fatalf("the limit did not apply for this process: %v", got)
	}
}

func containsKey(data []byte, key string) bool {
	var m map[string]any
	if json.Unmarshal(data, &m) != nil {
		return false
	}
	_, ok := m[key]
	return ok
}
