package web

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/yosukeno/pogo/webservice"
)

// The capability view is an administrator's page: which runtimes are installed
// and why one is not.
func TestWebServiceCapabilitiesHTTPIsForAdministrators(t *testing.T) {
	h, _, _ := websiteSettingsHarness(t)
	const route = "/api/web-services/capabilities"
	websiteSettingsHTTP(t, h, aliceToken, http.MethodGet, route, nil, http.StatusForbidden)
	data := websiteSettingsHTTP(t, h, websiteSettingsAdminToken, http.MethodGet, route, nil, http.StatusOK)
	var view webservice.CapabilityView
	if err := json.Unmarshal(data, &view); err != nil {
		t.Fatalf("%s: %v", data, err)
	}
	// This harness has a runner and a gateway from before the contract.
	if view.Negotiated || view.Loopback || len(view.Profiles) != 1 || view.Profiles[0].Profile != webservice.DefaultProfile || !view.Profiles[0].Run || view.LoopbackReason == "" {
		t.Fatalf("capabilities: %s", data)
	}
	settings := websiteSettingsHTTP(t, h, websiteSettingsAdminToken, http.MethodGet, "/api/web-services/settings", nil, http.StatusOK)
	var response struct {
		State webservice.SettingsState `json:"state"`
	}
	want := webservice.DefaultPolicy().Limits()
	want.MaxPreviewsPerUser = 0 // this gateway does not advertise private workspace previews
	if err := json.Unmarshal(settings, &response); err != nil || response.State.Limits != want {
		t.Fatalf("settings do not report the per-service limits: %s %v", settings, err)
	}
}

// A service's own settings belong to the owner of its conversation. Saving
// them restarts that service only.
func TestWebServiceConfigHTTPIsScopedAndRestartsOneService(t *testing.T) {
	h, _, runner := websiteSettingsHarness(t)
	sid := h.createAs(aliceToken)
	websiteSettingsProject(t, h, sid)
	first := websiteSettingsStart(t, h, aliceToken, sid, "first")
	second := websiteSettingsStart(t, h, aliceToken, sid, "second")
	route := "/api/sessions/" + sid + "/web-services/" + first.ID + "/config"
	var state webservice.ServiceConfigState
	if err := json.Unmarshal(websiteSettingsHTTP(t, h, aliceToken, http.MethodGet, route, nil, http.StatusOK), &state); err != nil {
		t.Fatal(err)
	}
	if state.ServiceID != first.ID || state.Config != (webservice.ServiceConfig{}) || state.Effective.MemoryMiB != 512 || state.Limits.MaxMemoryMiB != 2048 {
		t.Fatalf("settings of a service that set none: %+v", state)
	}
	for _, denied := range []struct{ token, sid string }{{bobToken, sid}, {aliceToken, h.createAs(aliceToken)}} {
		other := "/api/sessions/" + denied.sid + "/web-services/" + first.ID + "/config"
		websiteSettingsHTTP(t, h, denied.token, http.MethodGet, other, nil, http.StatusNotFound)
		websiteSettingsHTTP(t, h, denied.token, http.MethodPut, other, map[string]any{"memory_mib": 1024}, http.StatusNotFound)
	}
	for _, invalid := range []struct {
		body any
		code string
	}{
		{map[string]any{"memory_mib": 99999}, "INVALID_SETTINGS"},
		{map[string]any{"cpus": 0.01}, "INVALID_SETTINGS"},
		{map[string]any{"pids_limit": 256}, "FEATURE_UNAVAILABLE"}, // a contract field; this platform has not negotiated it
	} {
		data := websiteSettingsHTTP(t, h, aliceToken, http.MethodPut, route, invalid.body, http.StatusBadRequest)
		var problem struct {
			Code    string         `json:"code"`
			Details map[string]any `json:"details"`
		}
		if err := json.Unmarshal(data, &problem); err != nil || problem.Code != invalid.code {
			t.Fatalf("%v: %s", invalid.body, data)
		}
		if invalid.code == "INVALID_SETTINGS" && (problem.Details["field"] == nil || problem.Details["limit"] == nil) {
			t.Fatalf("a refused setting does not name itself and its limit: %s", data)
		}
	}
	websiteSettingsHTTP(t, h, aliceToken, http.MethodPut, route, map[string]any{"memory_mib": 1024, "owner": "bob"}, http.StatusBadRequest)
	runner.captureMu.Lock()
	starts := len(runner.starts)
	runner.captureMu.Unlock()
	if starts != 2 {
		t.Fatalf("a refused change started something: %d", starts)
	}
	data := websiteSettingsHTTP(t, h, aliceToken, http.MethodPut, route, map[string]any{"cpus": 1.5, "memory_mib": 1024, "start_timeout_seconds": 120}, http.StatusOK)
	var update webservice.ServiceConfigUpdate
	if err := json.Unmarshal(data, &update); err != nil || !update.Restarted || update.Config.MemoryMiB != 1024 || update.Effective.StartTimeoutSeconds != 120 {
		t.Fatalf("saving settings: %s %v", data, err)
	}
	for _, private := range []string{`"workspace"`, `"owner"`, `"instance"`, "runtime:8080"} {
		if strings.Contains(string(data), private) {
			t.Fatalf("the settings response leaks %s: %s", private, data)
		}
	}
	current := websiteSettingsReady(t, h, aliceToken, sid, first.ID, first.Generation+1)
	if !current.Expires.Equal(first.Expires) {
		t.Fatal("a settings restart changed the service's lifetime")
	}
	runner.captureMu.Lock()
	launched := append([]webservice.Record(nil), runner.starts...)
	runner.captureMu.Unlock()
	if len(launched) != 3 || launched[2].ServiceID != first.ID || launched[2].Runtime != (webservice.RuntimeConfig{InternalPort: 8080, CPUs: 1.5, MemoryMiB: 1024}) {
		t.Fatalf("the restart did not carry the settings, or another service was restarted: %+v", launched)
	}
	if untouched := websiteSettingsReady(t, h, aliceToken, sid, second.ID, second.Generation); untouched.Generation != second.Generation {
		t.Fatal("another service was restarted")
	}
}

// A conversation's website's usage curves are its owner's, from the
// conversation it belongs to, like its settings.
func TestWebServiceUsageHTTPIsScoped(t *testing.T) {
	h, _, _ := websiteSettingsHarness(t)
	sid := h.createAs(aliceToken)
	websiteSettingsProject(t, h, sid)
	first := websiteSettingsStart(t, h, aliceToken, sid, "first")
	route := "/api/sessions/" + sid + "/web-services/" + first.ID + "/usage"
	var history webservice.UsageHistory
	if err := json.Unmarshal(websiteSettingsHTTP(t, h, aliceToken, http.MethodGet, route, nil, http.StatusOK), &history); err != nil {
		t.Fatal(err)
	}
	if history.ServiceID != first.ID || history.Points == nil || history.KeepSeconds != 3600 {
		t.Fatalf("usage of a website: %+v", history)
	}
	websiteSettingsHTTP(t, h, aliceToken, http.MethodGet, route+"?since=1", nil, http.StatusOK)
	websiteSettingsHTTP(t, h, aliceToken, http.MethodGet, route+"?since=x", nil, http.StatusBadRequest)
	for _, denied := range []struct{ token, sid string }{{bobToken, sid}, {aliceToken, h.createAs(aliceToken)}} {
		other := "/api/sessions/" + denied.sid + "/web-services/" + first.ID + "/usage"
		websiteSettingsHTTP(t, h, denied.token, http.MethodGet, other, nil, http.StatusNotFound)
	}
	websiteSettingsHTTP(t, h, aliceToken, http.MethodGet, "/api/sessions/"+sid+"/web-services/ws_missing/usage", nil, http.StatusNotFound)
}
