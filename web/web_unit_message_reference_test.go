package web

import (
	"net/http"
	"testing"

	"github.com/yosukeno/pogo/tools"
)

func TestWebUnitMessageReferenceScopeAndAmbiguity(t *testing.T) {
	w := newWebUnitHarness(t)
	newAgent := func(name string, selected ...string) string {
		def := studioAgentCapsBody(name, "ready", map[string]any{"tools": selected})
		return w.call(w.token, http.MethodPost, "/api/manage/agents", def, http.StatusCreated)["id"].(string)
	}
	create := func(account, agent, name string) string {
		return w.call(account, http.MethodPost, "/api/web-units", map[string]any{
			"agent": agent, "name": name, "profile": "python-web",
		}, http.StatusCreated)["id"].(string)
	}
	check := func(sess *Session, text, want string) {
		t.Helper()
		if got := w.mgr.webUnitMessageReference(t.Context(), sess, text); got != want {
			t.Errorf("reference for %q = %q, want %q", text, got, want)
		}
	}
	const name = "报表导出"
	editor := newAgent("Editor", tools.WebServiceName)
	viewer := newAgent("Viewer", "ls")
	session := w.session(w.studioConversationAs(aliceToken, editor))
	bob := w.session(w.studioConversationAs(bobToken, editor))
	viewOnly := w.session(w.studioConversationAs(aliceToken, viewer))
	check(session, name, "")
	target := create(aliceToken, editor, name)
	otherAccount := create(bobToken, editor, name)
	create(aliceToken, viewer, name)
	check(session, name+"和"+name, target)
	check(bob, name, otherAccount)
	check(viewOnly, name, "")
	check(w.session(w.createAs(aliceToken)), name, "")
	_, room := w.createRoom(aliceToken, editor, "项目", "bob")
	check(w.session(room), name, "")
	check(session, name+" "+otherAccount, "")
	shorter := create(aliceToken, editor, "报表")
	check(session, name, "")
	w.call(aliceToken, http.MethodDelete, "/api/web-units/"+shorter, nil, http.StatusNoContent)
	other := create(aliceToken, editor, "orders")
	check(session, "报表导出和orders", "")
	check(session, "orders", other)
	duplicate := create(aliceToken, editor, name)
	check(session, name, "")
	w.call(aliceToken, http.MethodDelete, "/api/web-units/"+duplicate, nil, http.StatusNoContent)
	check(session, name, target)
	w.call(aliceToken, http.MethodPatch, "/api/web-units/"+target, map[string]any{"agent": viewer}, http.StatusOK)
	check(session, name, "")
}

func TestWebUnitMessageReferenceOnOldPlatform(t *testing.T) {
	w := newWebUnitHarness(t, func(r *webUnitRunner) { r.old = true })
	def := studioAgentCapsBody("Editor", "ready", map[string]any{"tools": []string{tools.WebServiceName}})
	w.agent = w.call(w.token, http.MethodPost, "/api/manage/agents", def, http.StatusCreated)["id"].(string)
	session := w.session(w.studioConversationAs(aliceToken, w.agent))
	unit := w.imported(aliceToken, webUnitProject(), false)
	name := unit["name"].(string)
	registered, _ := session.agent.Tool(tools.WebServiceName)
	if tool, ok := registered.(*tools.WebService); !ok || tool.Standing() {
		t.Fatal("expected the original website tool without standing-service support")
	}
	if got := w.mgr.webUnitMessageReference(t.Context(), session, name); got != "" {
		t.Errorf("old platform produced service reference %q", got)
	}
}
