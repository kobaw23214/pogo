package web

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
	"github.com/yosukeno/pogo/webservice"
)

// The owner's page asks for the run before the current one by name; a runner
// that does not tell runs apart answers with the generation before, which a
// website that started once has none of.
func TestAWebsitesPageAsksForTheRunBefore(t *testing.T) {
	managed := newWebServiceHostManager(t)
	h := newMultiuserHarness(t, func(int) (llm.Response, error) {
		t.Error("service management contacted model")
		return llm.Response{}, nil
	}, func(c *Config) { c.WebServices = managed })
	sid := h.createAs(aliceToken)
	sess := h.session(sid)
	if err := os.MkdirAll(filepath.Join(sess.cwd, "site"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sess.cwd, "site", "app.py"), []byte("print('fixture')\n"), 0600); err != nil {
		t.Fatal(err)
	}
	start := h.doAs(aliceToken, http.MethodPost, "/api/sessions/"+sid+"/web-services", `{"operation_id":"runs-start","name":"api","project_root":"site","profile":"python-web","start_argv":["python","app.py"]}`)
	data, _ := io.ReadAll(start.Body)
	start.Body.Close()
	var receipt struct {
		ServiceID string `json:"service_id"`
	}
	if err := json.Unmarshal(data, &receipt); err != nil || receipt.ServiceID == "" {
		t.Fatalf("start: %d %s %v", start.StatusCode, data, err)
	}
	logs := "/api/sessions/" + sid + "/web-services/" + receipt.ServiceID + "/logs"
	for query, want := range map[string]struct {
		status int
		says   string
	}{
		"":                         {200, "owned-service-output"},
		"?previous=true":           {400, "LOG_UNAVAILABLE"},
		"?previous=false":          {200, "owned-service-output"},
		"?previous=maybe":          {400, "previous"},
		"?previous=1&generation=1": {400, "leave out generation"},
	} {
		response := h.doAs(aliceToken, http.MethodGet, logs+query, "")
		b, _ := io.ReadAll(response.Body)
		response.Body.Close()
		if response.StatusCode != want.status || !strings.Contains(string(b), want.says) {
			t.Errorf("%q: %d %s, want %d with %q", query, response.StatusCode, b, want.status, want.says)
		}
	}
}

// A preview is read of its current run only: each change of its copy starts
// it anew, and there is no run before to offer.
func TestAPreviewsLogHasNoRunBefore(t *testing.T) {
	runner := &agentLogRunner{&webUnitRunner{webServiceHostRunner: &webServiceHostRunner{running: map[string]bool{}}}, map[string]webservice.LogPage{"": {Generation: 1, Text: "ready", EOF: true}}}
	w := newWebUnitHarnessOn(t, runner)
	sess := w.session(w.studioConversationAs(aliceToken, w.agent))
	tool := &tools.WebService{Backend: w.mgr.webServiceBackend(sess)}
	result, err := tool.Execute(context.Background(), json.RawMessage(studioBody(map[string]any{"action": "logs", "service_id": "wp_0123456789abcdef0123456789abcdef", "previous": true})))
	if err == nil && !strings.Contains(result.Text, "current run only") {
		t.Fatalf("%+v", result)
	}
	if err != nil && !strings.Contains(err.Error(), "current run only") {
		t.Fatal(err)
	}
}
