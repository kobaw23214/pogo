package web

import (
	"encoding/json"
	"net/http"
	"net/url"
	"path/filepath"
	"testing"

	"github.com/yosukeno/pogo/tools"
	"github.com/yosukeno/pogo/webservice"
	"github.com/yosukeno/pogo/webunit"
)

func TestWebUnitWorkspaceEditorsOnlyChangeCandidates(t *testing.T) {
	runner := &webServiceBuildRunner{webServiceHostRunner: &webServiceHostRunner{running: map[string]bool{}}, builds: map[string]*webservice.Build{}, requests: map[string]webservice.BuildRequest{}, output: map[string]string{}}
	w := newWebUnitHarnessOn(t, runner)
	// Legacy test accounts initially have no account-generation IDs.
	w.psrv.auth.path = filepath.Join(t.TempDir(), "test-accounts")
	unit := w.imported(aliceToken, serviceDeskProject(), false)["id"].(string)
	base := "/api/web-units/" + unit
	bobSession := w.studioConversationAs(bobToken, w.agent)
	aliceSession := w.studioConversationAs(aliceToken, w.agent)
	carolSession := w.studioConversationAs(carolToken, w.agent)
	open := func(token, sid, operation string, status int) map[string]any {
		t.Helper()
		return w.call(token, http.MethodPost, base+"/workspace/open", map[string]any{"session_id": sid, "operation_id": operation}, status)
	}
	discovery := func(token string) []any {
		return w.call(token, http.MethodGet, "/api/web-units?agent="+w.agent, nil, http.StatusOK)["shared_units"].([]any)
	}
	if len(discovery(bobToken)) != 0 {
		t.Fatal("ungranted editor discovered service")
	}
	open(bobToken, bobSession, "before", http.StatusNotFound)
	open(carolToken, carolSession, "before", http.StatusNotFound)
	get := func(token string, status int) map[string]any {
		return w.call(token, http.MethodGet, base+"/editors", nil, status)
	}
	get(bobToken, http.StatusNotFound)
	get(carolToken, http.StatusNotFound)
	get(w.token, http.StatusNotFound)
	list := get(aliceToken, http.StatusOK)
	var bobID string
	for _, row := range list["available"].([]any) {
		a := row.(map[string]any)
		if a["username"] == "bob" {
			bobID = a["id"].(string)
		}
	}
	if bobID == "" || list["revision"] != float64(0) {
		t.Fatalf("editor picker = %v", list)
	}
	put := func(token string, rev int, editors []string, status int) map[string]any {
		t.Helper()
		return w.call(token, http.MethodPut, base+"/editors", map[string]any{"revision": rev, "editors": editors}, status)
	}
	put(bobToken, 0, []string{bobID}, http.StatusNotFound)
	put(aliceToken, 0, []string{"unknown"}, http.StatusBadRequest)
	if x := put(aliceToken, 0, []string{bobID}, http.StatusOK); x["revision"] != float64(1) || len(x["editors"].([]any)) != 1 {
		t.Fatalf("grant %v", x)
	}
	put(aliceToken, 0, []string{}, http.StatusConflict)
	if rows := discovery(bobToken); len(rows) != 1 || rows[0].(map[string]any)["id"] != unit || len(discovery(carolToken)) != 0 {
		t.Fatalf("shared services = %v", rows)
	}
	open(bobToken, aliceSession, "foreign-session", http.StatusNotFound)
	from := open(bobToken, bobSession, "open", http.StatusOK)
	if from["can_activate"] != false || from["found"] != true || from["based_on"] != float64(1) {
		t.Fatalf("editor copy %v", from)
	}
	panel := from["panel_path"].(string)
	folder := from["project_root"].(string)
	detect := func() map[string]any {
		return w.call(bobToken, http.MethodGet, "/api/sessions/"+bobSession+"/web-service-copy?panel_path="+url.QueryEscape(panel+"/main.go"), nil, http.StatusOK)
	}
	if found := detect(); found["service_id"] != unit {
		t.Fatalf("file panel did not find the copy: %v", found)
	}
	ownerCopy := open(aliceToken, aliceSession, "open", http.StatusOK)
	if ownerCopy["can_activate"] != true {
		t.Fatalf("owner copy %v", ownerCopy)
	}

	// Granting source access did not grant any owner management route.
	for _, action := range []string{"/start", "/stop", "/open", "/versions/1/activate"} {
		w.call(bobToken, http.MethodPost, base+action, map[string]any{}, http.StatusNotFound)
	}
	for _, suffix := range []string{"/config", "/editors", "/logs", "/requests", "/data/backups"} {
		w.call(bobToken, http.MethodGet, base+suffix, nil, http.StatusNotFound)
	}
	w.call(bobToken, http.MethodPut, base+"/secrets/EXAMPLE", map[string]any{"value": "fixture"}, http.StatusNotFound)
	mainFile := panel + "/main.go"
	file := w.call(bobToken, http.MethodGet, "/api/files/content?path="+url.QueryEscape(mainFile), nil, http.StatusOK)
	w.call(bobToken, http.MethodPut, "/api/files/content", map[string]any{"path": mainFile, "text": "package main\nfunc main(){ println(42) }\n", "base_mtime_ms": file["mtime_ms"]}, http.StatusOK)
	if info := detect(); info["changed_count"] != float64(1) {
		t.Fatalf("edited copy %v", info)
	}
	for _, purpose := range []string{"build", "test"} {
		ret := w.call(bobToken, http.MethodPost, base+"/workspace/builds", map[string]any{"session_id": bobSession, "operation_id": purpose, "project_root": folder, "purpose": purpose}, http.StatusAccepted)
		build := ret["build_id"].(string)
		w.call(bobToken, http.MethodGet, base+"/builds/"+build, nil, http.StatusOK)
		w.call(carolToken, http.MethodGet, base+"/builds/"+build, nil, http.StatusNotFound)
		w.call(bobToken, http.MethodPost, base+"/builds/"+build+"/cancel", nil, http.StatusNotFound)
	}
	save := map[string]any{"session_id": bobSession, "operation_id": "save", "project_root": folder, "based_on": 1, "note": "editor updated main.go", "activate": true}
	w.call(bobToken, http.MethodPost, base+"/workspace/versions", save, http.StatusNotFound)
	save["activate"] = false
	if v := w.call(bobToken, http.MethodPost, base+"/workspace/versions", save, http.StatusCreated); v["version"] != float64(2) || v["current_version"] != float64(1) {
		t.Fatalf("editor saved %v", v)
	}
	if v := w.call(bobToken, http.MethodGet, base+"/versions/2", nil, http.StatusOK); v["created_by"] != "bob" {
		t.Fatalf("incorrect author %v", v["created_by"])
	}
	w.call(aliceToken, http.MethodPost, base+"/versions/2/activate", nil, http.StatusOK)
	w.ready(aliceToken, unit)
	if got := w.call(aliceToken, http.MethodGet, base, nil, http.StatusOK)["current_version"]; got != float64(2) {
		t.Fatalf("owner activation: v%v", got)
	}
	w.call(carolToken, http.MethodGet, base+"/versions/2/files", nil, http.StatusNotFound)
	put(aliceToken, 1, []string{}, http.StatusOK)
	if found := detect(); found["found"] != false || len(discovery(bobToken)) != 0 {
		t.Fatalf("revoked copy %v", found)
	}
	open(bobToken, bobSession, "open", http.StatusNotFound)
	w.call(bobToken, http.MethodPost, base+"/workspace/versions", save, http.StatusNotFound)
	w.call(bobToken, http.MethodGet, base+"/versions/2", nil, http.StatusNotFound)
	for _, purpose := range []string{"build", "test"} {
		w.call(bobToken, http.MethodPost, base+"/workspace/builds", map[string]any{"session_id": bobSession, "operation_id": purpose, "project_root": folder, "purpose": purpose}, http.StatusNotFound)
	}
	put(aliceToken, 2, []string{bobID}, http.StatusOK)
	w.psrv.auth.mu.Lock()
	rec := w.psrv.auth.users["bob"]
	rec.EventAccountID = "replacement-with-same-name"
	w.psrv.auth.users["bob"] = rec
	w.psrv.auth.mu.Unlock()
	if len(discovery(bobToken)) != 0 {
		t.Fatal("replacement account inherited editor grant")
	}
	open(bobToken, bobSession, "open", http.StatusNotFound)
	put(aliceToken, 3, []string{bobID}, http.StatusBadRequest)
}

func TestWebUnitAgentSourceGrantIsScopedAndRevocable(t *testing.T) {
	runner := &webServiceBuildRunner{webServiceHostRunner: &webServiceHostRunner{running: map[string]bool{}}, builds: map[string]*webservice.Build{}, requests: map[string]webservice.BuildRequest{}, output: map[string]string{}}
	w := newWebUnitHarnessOn(t, runner)
	def := studioAgentCapsBody("Workspace editor", "ready", map[string]any{"tools": []string{tools.WebServiceName}})
	w.agent = w.call(w.token, http.MethodPost, "/api/manage/agents", def, http.StatusCreated)["id"].(string)
	id := w.imported(aliceToken, serviceDeskProject(), false)["id"].(string)
	base := "/api/web-units/" + id
	w.psrv.auth.path = filepath.Join(t.TempDir(), "test-accounts")
	dir := w.call(aliceToken, http.MethodGet, base+"/editors", nil, http.StatusOK)
	var account string
	for _, v := range dir["available"].([]any) {
		if a := v.(map[string]any); a["username"] == "bob" {
			account = a["id"].(string)
		}
	}
	if account == "" {
		t.Fatal("missing editor account")
	}
	set := func(rev int, editors []string) {
		w.call(aliceToken, http.MethodPut, base+"/editors", map[string]any{"revision": rev, "editors": editors}, http.StatusOK)
	}
	s := w.session(w.studioConversationAs(bobToken, w.agent))
	backend := w.mgr.webServiceBackend(s)
	list := func(want int) {
		t.Helper()
		raw, err := backend.Execute(t.Context(), webservice.Request{Action: "list"})
		var got struct {
			Units []struct {
				ID   string `json:"service_id"`
				Role string `json:"role"`
			} `json:"standing_services"`
		}
		if err != nil || json.Unmarshal(raw, &got) != nil || len(got.Units) != want {
			t.Fatalf("list: %v (%s)", err, raw)
		}
		if want == 1 && (got.Units[0].ID != id || got.Units[0].Role != "editor") {
			t.Fatalf("editor role missing: %+v", got)
		}
	}
	list(0)
	set(0, []string{account})
	list(1)
	if got := w.mgr.webUnitMessageReference(t.Context(), s, "打开演示的源码"); got != id {
		t.Fatalf("shared Agent reference %q", got)
	}
	co := webservice.Request{Action: "checkout", ServiceID: id, OperationID: "copy", Spec: webservice.Spec{ProjectRoot: "src"}}
	if _, err := backend.Execute(t.Context(), co); err != nil {
		t.Fatal(err)
	}
	build := webservice.Request{Action: "build", ServiceID: id, OperationID: "build", Spec: webservice.Spec{ProjectRoot: "src"}}
	raw, err := backend.Execute(t.Context(), build)
	var receipt struct {
		Build struct {
			ID string `json:"build_id"`
		} `json:"build"`
	}
	if err != nil || json.Unmarshal(raw, &receipt) != nil || receipt.Build.ID == "" {
		t.Fatalf("editor Agent build %v %s", err, raw)
	}
	detail := webservice.Request{Action: "builds", BuildID: receipt.Build.ID}
	if _, err := backend.Execute(t.Context(), detail); err != nil {
		t.Fatal(err)
	}
	// Runtime controls, live logs and accepting a swap remain with the owner.
	for _, req := range []webservice.Request{{Action: "open", ServiceID: id}, {Action: "logs", ServiceID: id}, {Action: "cancel_build", BuildID: receipt.Build.ID}} {
		if _, err := backend.Execute(t.Context(), req); err == nil {
			t.Errorf("%s accepted a source grant", req.Action)
		}
	}
	set(1, []string{})
	list(0)
	if v := w.mgr.webUnitMessageReference(t.Context(), s, "演示"); v != "" {
		t.Fatalf("revoked reference %q", v)
	}
	for _, req := range []webservice.Request{co, build, detail} {
		if _, err := backend.Execute(t.Context(), req); err == nil {
			t.Errorf("%s still works after revoke", req.Action)
		}
	}
	_, err = webunit.Of(w.managed).EditableUnit(t.Context(), "", id)
	if err == nil {
		t.Fatal("an anonymous actor can edit")
	}
}
