package web

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/yosukeno/pogo/webservice"
)

// Before saving the website settings an administrator can ask what the save
// would do. The answer lists the services it would restart; asking changes
// nothing.
func TestWebServiceSettingsPreviewHTTP(t *testing.T) {
	h, managed, runner := websiteSettingsHarness(t)
	sid := h.createAs(aliceToken)
	websiteSettingsProject(t, h, sid)
	site := websiteSettingsStart(t, h, aliceToken, sid, "site")
	const route = "/api/web-services/settings/preview"
	before := managed.Settings().Settings
	policy := before
	policy.MemoryMiB, policy.MaxPerUser = 768, 9
	websiteSettingsHTTP(t, h, aliceToken, http.MethodPost, route, policy, http.StatusForbidden)
	data := websiteSettingsHTTP(t, h, websiteSettingsAdminToken, http.MethodPost, route, policy, http.StatusOK)
	var preview webservice.SettingsPreview
	if err := json.Unmarshal(data, &preview); err != nil {
		t.Fatalf("%s: %v", data, err)
	}
	if preview.Settings != policy || preview.Limits != policy.Limits() || !reflect.DeepEqual(preview.Effects.RestartRequired, []string{"memory_mib"}) || !reflect.DeepEqual(preview.Effects.Immediate, []string{"max_per_user"}) {
		t.Fatalf("preview: %s", data)
	}
	if len(preview.Restarts) != 1 || preview.Restarts[0].ServiceID != site.ID || preview.Restarts[0].Name != "site" || preview.Restarts[0].Session != sid || preview.Restarts[0].Error != nil ||
		!reflect.DeepEqual(preview.Restarts[0].Changes, []webservice.SettingsPreviewChange{{Field: "memory_mib", From: 512, To: 768}}) || len(preview.OverLimit) != 0 {
		t.Fatalf("what the save would restart: %s", data)
	}
	// Whose it is is said by name as well, as long as there is such an account.
	if preview.Restarts[0].Account != "alice" || preview.Restarts[0].Owner == "" || !strings.Contains(string(data), `"account":"alice"`) {
		t.Fatalf("whose it is: %s", data)
	}
	scope := webservice.Scope{Owner: preview.Restarts[0].Owner, Session: sid}
	if _, err := managed.SaveServiceConfig(context.Background(), scope, site.ID, webservice.ServiceConfig{MemoryMiB: 900}); err != nil {
		t.Fatal(err)
	}
	lower := policy
	lower.MaxMemoryMiB = 800
	over := websiteSettingsHTTP(t, h, websiteSettingsAdminToken, http.MethodPost, route, lower, http.StatusOK)
	var lowered webservice.SettingsPreview
	if err := json.Unmarshal(over, &lowered); err != nil || len(lowered.OverLimit) != 1 || lowered.OverLimit[0].Account != "alice" || lowered.OverLimit[0].Owner != preview.Restarts[0].Owner {
		t.Fatalf("what is over a limit, and whose: %s %v", over, err)
	}
	if _, err := managed.SaveServiceConfig(context.Background(), scope, site.ID, webservice.ServiceConfig{}); err != nil {
		t.Fatal(err)
	}
	h.psrv.auth.mu.Lock()
	record := h.psrv.auth.users["alice"]
	delete(h.psrv.auth.users, "alice")
	h.psrv.auth.mu.Unlock()
	if gone := websiteSettingsHTTP(t, h, websiteSettingsAdminToken, http.MethodPost, route, policy, http.StatusOK); strings.Contains(string(gone), `"account"`) || !strings.Contains(string(gone), site.ID) {
		t.Fatalf("of an account that is gone: %s", gone)
	}
	h.psrv.auth.mu.Lock()
	h.psrv.auth.users["alice"] = record
	h.psrv.auth.mu.Unlock()
	for _, private := range []string{`"workspace"`, h.session(sid).cwd, `"instance"`, `"control_id"`} {
		if strings.Contains(string(data), private) {
			t.Fatalf("the preview shows %s: %s", private, data)
		}
	}
	// Nothing was saved and nothing restarted.
	if managed.Settings().Settings != before || len(managed.Settings().Restarting) != 0 {
		t.Fatalf("asking saved something: %+v", managed.Settings())
	}
	if current := websiteSettingsReady(t, h, aliceToken, sid, site.ID, site.Generation); current.Generation != site.Generation {
		t.Fatalf("asking restarted the website: %+v", current)
	}
	runner.captureMu.Lock()
	starts := len(runner.starts)
	runner.captureMu.Unlock()
	if starts != 1 {
		t.Fatalf("asking started %d runtimes", starts)
	}
	// What could not be saved cannot be previewed.
	for _, invalid := range []any{
		map[string]any{"unknown": true},
		func() webservice.Policy { p := policy; p.CPUs = 65; return p }(),
		func() webservice.Policy { p := policy; p.MaxMemoryMiB = 256; return p }(),
	} {
		websiteSettingsHTTP(t, h, websiteSettingsAdminToken, http.MethodPost, route, invalid, http.StatusBadRequest)
	}
	var problem struct {
		Code string `json:"code"`
	}
	refused := websiteSettingsHTTP(t, h, websiteSettingsAdminToken, http.MethodPost, route, map[string]any{"default_lease_seconds": 0}, http.StatusBadRequest)
	if err := json.Unmarshal(refused, &problem); err != nil || problem.Code != "INVALID_SETTINGS" {
		t.Fatalf("a refused preview: %s", refused)
	}
	if response := h.doAs(websiteSettingsAdminToken, http.MethodGet, route, ""); response.StatusCode == http.StatusOK {
		t.Fatal("a preview was given without a policy to preview")
	} else {
		response.Body.Close()
	}
	// And the save that follows does what was said.
	var update webservice.SettingsUpdate
	if err := json.Unmarshal(websiteSettingsHTTP(t, h, websiteSettingsAdminToken, http.MethodPut, "/api/web-services/settings", policy, http.StatusOK), &update); err != nil || len(update.Restarted) != 1 || update.Restarted[0].ServiceID != site.ID {
		t.Fatalf("the save after the preview: %+v %v", update, err)
	}
	websiteSettingsReady(t, h, aliceToken, sid, site.ID, site.Generation+1)
}
