package web

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/mcpobserve"
	"github.com/yosukeno/pogo/tools"
	"github.com/yosukeno/pogo/webservice"
)

// This model lists services and returns the tool's actual receipt to the test.
type serviceListClient struct {
	t        *testing.T
	prompt   string
	schema   string
	receipts chan []string
}

func (*serviceListClient) Model() string { return "k3" }

func (c *serviceListClient) Stream(_ context.Context, system string, history []llm.Message, schemas []llm.ToolSchema, _ func(llm.Delta)) (llm.Response, error) {
	var schema string
	for _, s := range schemas {
		if s.Name == tools.WebServiceName {
			raw, _ := json.Marshal(s)
			schema = string(raw)
			break
		}
	}
	if !strings.Contains(system, c.prompt) {
		c.t.Error("standing-service instructions missing from model request")
	}
	if c.schema == "" {
		for _, action := range []string{"checkout", "build", "test", "builds", "cancel_build", "propose"} {
			if !strings.Contains(schema, `"`+action+`"`) {
				c.t.Errorf("missing action %s in request", action)
			}
		}
		c.schema = schema
	} else if schema != c.schema {
		c.t.Error("the standing-service schema changed during the conversation")
	}
	for _, b := range history[len(history)-1].Content {
		if b.Type != llm.BlockToolResult {
			continue
		}
		var result struct {
			Services []struct {
				ID string `json:"service_id"`
			} `json:"standing_services"`
		}
		text, _, _ := strings.Cut(b.Text, "\n\n[Stored result")
		if err := json.Unmarshal([]byte(text), &result); err != nil || result.Services == nil {
			c.t.Errorf("invalid list receipt: %q (%v)", text, err)
		}
		var ids []string
		for _, u := range result.Services {
			ids = append(ids, u.ID)
		}
		c.receipts <- ids
		return textTurn("done"), nil
	}
	return toolTurn(tools.WebServiceName, `{"action":"list"}`), nil
}

func TestStandingServiceDeclarationsAndLiveAccess(t *testing.T) {
	w := newWebUnitHarness(t)
	def := studioAgentCapsBody("Service editor", "ready", map[string]any{"tools": []string{tools.WebServiceName}})
	created := w.call(w.token, http.MethodPost, "/api/manage/agents", def, http.StatusCreated)
	originalAgent := w.agent
	w.agent = created["id"].(string)
	sid := w.studioConversationAs(aliceToken, w.agent)
	sess := w.session(sid)
	client := &serviceListClient{t: t, prompt: webServiceStandingPrompt(w.managed.Capabilities()), receipts: make(chan []string, 1)}
	observe := func(session *Session) {
		session.agent.SetClient(client)
		grantWebService(session.Policy())
	}
	list := func(session *Session, want ...string) {
		t.Helper()
		w.expect(aliceToken, http.MethodPost, "/api/sessions/"+session.ID+"/messages", `{"prompt":"list services"}`, http.StatusAccepted)
		// RunEnd is visible to the hub before the session releases its run.
		// The next message and idle eviction both need the reservation released.
		waitRunDone(t, session)
		select {
		case got := <-client.receipts:
			if !slices.Equal(got, want) {
				t.Fatalf("list = %v, want %v", got, want)
			}
		default:
			t.Fatal("the model did not receive the list")
		}
	}
	observe(sess)
	list(sess)
	created = w.call(aliceToken, http.MethodPost, "/api/web-units", map[string]any{"agent": w.agent, "name": "new service", "profile": "python-web"}, http.StatusCreated)
	first := created["id"].(string)
	list(sess, first)
	w.call(aliceToken, http.MethodPatch, "/api/web-units/"+first, map[string]any{"agent": originalAgent}, http.StatusOK)
	list(sess)
	second := w.imported(aliceToken, webUnitProject(), false)["id"].(string)
	list(sess, second)
	w.mgr.evictAll()
	restored := w.session(sid)
	if restored == sess {
		t.Fatal("same in-memory session after eviction")
	}
	observe(restored)
	list(restored, second)
	w.call(aliceToken, http.MethodDelete, "/api/web-units/"+second, nil, http.StatusNoContent)
	list(restored)
	// A classic session is eligible, but an unassigned unit is not attached to it.
	detached := w.call(aliceToken, http.MethodPost, "/api/web-units", map[string]any{"name": "detached", "profile": "python-web"}, http.StatusCreated)["id"].(string)
	classic := w.session(w.createAs(aliceToken))
	observe(classic)
	list(classic)
	b := w.mgr.webServiceBackend(classic)
	for _, id := range []string{first, detached} {
		if _, err := b.Execute(context.Background(), webservice.Request{Action: "checkout", OperationID: "try", ServiceID: id}); err == nil || !strings.Contains(err.Error(), "NOT_FOUND") {
			t.Errorf("classic session could check out %s", id)
		}
	}
}

func TestStandingServiceBindingAtRestrictedEntrypoints(t *testing.T) {
	d := newServiceDesk(t, []llm.Response{textTurn("ready")})
	definition, _ := d.mgr.studio.get(d.agent)
	exported, err := d.mgr.createStudioBoundConversation(definition, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	exportedTool := &tools.WebService{Backend: d.mgr.webServiceBackend(exported)}
	if exportedTool.Standing() {
		t.Fatal("public MCP entry inherited the single user's standing service")
	}
	if err := exportedTool.ValidateArgs(json.RawMessage(studioBody(map[string]any{"action": "checkout", "service_id": d.unit, "operation_id": "c1"}))); err == nil {
		t.Fatal("exported Agent accepted a standing action")
	}
	// A global MCP task can continue an ordinary conversation. It still has
	// the session's empty Agent scope and nobody to authorize a proposal.
	plain := d.session(d.createSession())
	backend := d.mgr.webServiceBackend(plain)
	ctx := mcpobserve.WithMetadata(context.Background(), mcpobserve.Metadata{SessionID: plain.ID, Entrypoint: "mcp", TaskID: "task1"})
	for _, r := range []webservice.Request{
		{Action: "status", ServiceID: d.unit},
		{Action: "propose", OperationID: "p1", Spec: webservice.Spec{ProjectRoot: "copy"}, Message: "change"},
	} {
		if _, err := backend.Execute(ctx, r); err == nil {
			t.Errorf("%s from MCP was allowed", r.Action)
		}
	}
}

// Follow a normal message through the HTTP entrypoint, across a tool result and
// into the next turn. Only the matched turn's model requests get the reference.
func TestWebUnitNameReferenceIsLocalToTheMatchedTurn(t *testing.T) {
	w := newWebUnitHarness(t)
	otherAgent := w.agent
	def := studioAgentCapsBody("Editor", "ready", map[string]any{"tools": []string{tools.WebServiceName, "ls"}})
	w.agent = w.call(w.token, http.MethodPost, "/api/manage/agents", def, http.StatusCreated)["id"].(string)
	sid := w.studioConversationAs(aliceToken, w.agent)
	sess := w.session(sid)
	sess.Policy().AllowTool("ls")
	unit := w.call(aliceToken, http.MethodPost, "/api/web-units", map[string]any{
		"agent": w.agent, "name": "报表导出", "profile": "python-web",
	}, http.StatusCreated)["id"].(string)
	const prompt = "看看报表导出的配置"
	capture := &studioCapture{}
	first := true
	sess.agent.SetClient(&studioClient{cap: capture, next: &scriptedClient{model: "k3", respond: func() (llm.Response, error) {
		if first {
			first = false
			return toolTurn("ls", `{"path":"."}`), nil
		}
		return textTurn("done"), nil
	}}})
	send := func(text string) {
		t.Helper()
		w.expect(aliceToken, http.MethodPost, "/api/sessions/"+sid+"/messages", studioBody(map[string]any{"prompt": text}), http.StatusAccepted)
		waitRunDone(t, sess)
	}
	send(prompt)
	w.call(aliceToken, http.MethodPatch, "/api/web-units/"+unit, map[string]any{"agent": otherAgent}, http.StatusOK)
	send(prompt)
	systems, _, histories, _ := capture.snapshot()
	if len(histories) != 3 {
		t.Fatalf("got %d model requests, want two before the move and one after", len(histories))
	}
	for i, history := range histories {
		var visible []string
		for _, m := range history {
			if m.Role == llm.RoleUser && strings.Contains(m.Text(), prompt) {
				visible = append(visible, m.Text())
			}
		}
		want := []string{prompt + "\nservice_id: " + unit}
		if i == 2 {
			want = []string{prompt, prompt}
		}
		if !slices.Equal(visible, want) || systems[i] != systems[0] || strings.Contains(systems[i], unit) {
			t.Fatalf("request %d, user messages %q; want %q and stable system prompt", i, visible, want)
		}
	}
	raw := w.expect(aliceToken, http.MethodGet, "/api/sessions/"+sid+"/transcript", "", http.StatusOK)
	var transcript struct {
		Snapshot struct{ Messages []llm.Message }
	}
	if err := json.Unmarshal(raw, &transcript); err != nil {
		t.Fatal(err)
	}
	var shown []string
	for _, m := range transcript.Snapshot.Messages {
		if m.Role == llm.RoleUser && strings.Contains(m.Text(), prompt) {
			shown = append(shown, m.Text())
		}
	}
	if !slices.Equal(shown, []string{prompt, prompt}) {
		t.Fatalf("transcript user messages = %q", shown)
	}
}

func TestMovedServiceRefusesOldCopiesAndReceipts(t *testing.T) {
	d := newServiceDesk(t, []llm.Response{textTurn("ready")})
	checkout := map[string]any{"action": "checkout", "operation_id": "check", "service_id": d.unit, "project_root": "copy"}
	build := map[string]any{"action": "build", "operation_id": "build", "project_root": "copy"}
	d.answered(checkout)
	ran := d.answered(build)["build"].(map[string]any)["build_id"].(string)
	if _, err := d.host.Move(context.Background(), serviceDeskOwner, d.unit, "other-agent", "owner"); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		args map[string]any
		code string
	}{
		{checkout, "NOT_FOUND"},
		{build, "NOT_FOUND"},
		{map[string]any{"action": "test", "operation_id": "test", "project_root": "copy"}, "NOT_FOUND"},
		{map[string]any{"action": "builds", "build_id": ran}, webservice.CodeBuildNotFound},
		{map[string]any{"action": "cancel_build", "build_id": ran}, webservice.CodeBuildNotFound},
		{map[string]any{"action": "propose", "operation_id": "propose", "project_root": "copy", "message": "change"}, "NOT_FOUND"},
	} {
		_, text, err := d.call(d.inRun(), tc.args)
		if err == nil || !strings.Contains(text, tc.code) {
			t.Errorf("%s returned %v, %s", tc.args["action"], err, text)
		}
	}
	if got := d.requests(); len(got) != 0 {
		t.Errorf("unexpected proposals after service moved: %+v", got)
	}
}

func TestExistingConversationEditsItsFirstImportedService(t *testing.T) {
	runner := &webServiceBuildRunner{webServiceHostRunner: &webServiceHostRunner{running: map[string]bool{}}, builds: map[string]*webservice.Build{}, requests: map[string]webservice.BuildRequest{}, output: map[string]string{}}
	w := newWebUnitHarnessOn(t, runner)
	def := studioAgentCapsBody("Service editor", "ready", map[string]any{"tools": []string{tools.WebServiceName, "edit"}})
	w.agent = w.call(w.token, http.MethodPost, "/api/manage/agents", def, http.StatusCreated)["id"].(string)
	sid := w.studioConversationAs(aliceToken, w.agent)
	sess := w.session(sid)
	grantWebService(sess.Policy())
	sess.Policy().AllowTool("edit")
	capture := &studioCapture{}
	answers := make(chan llm.Response, 4)
	sess.agent.SetClient(&studioClient{cap: capture, next: &scriptedClient{model: "k3", respond: func() (llm.Response, error) {
		select {
		case answer := <-answers:
			return answer, nil
		default:
			return textTurn("done"), nil
		}
	}}})
	ask := func(prompt string, calls ...llm.Response) []string {
		t.Helper()
		for _, call := range calls {
			answers <- call
		}
		w.expect(aliceToken, http.MethodPost, "/api/sessions/"+sid+"/messages", studioBody(map[string]any{"prompt": prompt}), http.StatusAccepted)
		waitIdleRun(t, sess)
		return deskResults(capture)
	}
	results := ask("List services", toolTurn(tools.WebServiceName, `{"action":"list"}`))
	if len(results) != 1 || !strings.Contains(results[0], `"standing_services":[]`) {
		t.Fatalf("before importing: %v", results)
	}
	files := serviceDeskProject()
	id := w.imported(aliceToken, files, false)["id"].(string)
	result := ask("Check out the imported service", toolTurn(tools.WebServiceName, studioBody(map[string]any{"action": "checkout", "operation_id": "co", "service_id": id, "project_root": "work"})))
	file := filepath.Join(sess.cwd, "work", "main.go")
	original, err := os.ReadFile(file)
	if err != nil || string(original) != files["main.go"] || !strings.Contains(result[len(result)-1], id) {
		t.Fatalf("checkout: %v; file %q, %v", result, original, err)
	}
	const replacement = "func main() { println(42) }"
	result = ask("Edit the source and build", toolTurn("edit", studioBody(map[string]any{"path": "work/main.go", "edits": []map[string]string{{"oldText": "func main() {}", "newText": replacement}}})), toolTurn(tools.WebServiceName, `{"action":"build","operation_id":"b1","project_root":"work"}`))
	if got, err := os.ReadFile(file); err != nil || !strings.Contains(string(got), replacement) {
		t.Fatalf("edit: got %q, %v", got, err)
	}
	var receipt struct {
		ServiceID string `json:"service_id"`
		Build     struct {
			State string `json:"state"`
			ID    string `json:"build_id"`
		} `json:"build"`
	}
	if err := json.Unmarshal([]byte(result[len(result)-1]), &receipt); err != nil || receipt.ServiceID != id || receipt.Build.State != webservice.RunSucceeded || receipt.Build.ID == "" {
		t.Fatalf("build: %v (%v)", result, err)
	}
	view := w.call(aliceToken, http.MethodGet, "/api/web-units/"+id, nil, http.StatusOK)
	if view["latest_version"] != float64(1) || view["current_version"] != float64(1) || view["state"] != "stopped" {
		t.Fatalf("working-copy build changed the service: %v", view)
	}
}
