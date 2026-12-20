package web

import (
	"io"
	"net/http"
	"testing"

	"github.com/yosukeno/pogo/identity"
)

// Walkthrough #28: in account mode the deployment's own key signs in as the
// default admin, also when users.json has no "admin" row (the trial's account
// mode is like that). The conversation page asks for its Agent's workflow
// status on every open; that read was refused with "当前账号不可用" for this
// admin while every other call let it in.
func TestTheOperatorKeysAdminIsAUsableAccount(t *testing.T) {
	h := newMultiuserHarness(t, scriptedTurns(textTurn("ok")))
	// A published Agent, which both reach: the flows of an id that is no
	// Agent are a 404 for anyone (agent_reach_test.go), whoever asks.
	probe, err := h.mgr.studio.put("", studioInput{Name: "Status probe", Instructions: "answers the status read", Model: "k3", Status: "ready"}, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, who := range []struct{ name, bearer string }{{"the operator key", h.token}, {"alice", aliceToken}} {
		for _, call := range []struct{ method, path, body string }{
			{http.MethodPost, "/api/apps/" + probe.ID + "/agent-workflows/read", `{"action":"run_status"}`},
			{http.MethodGet, "/api/apps/" + probe.ID + "/agent-workflows", ""},
		} {
			res := h.doAs(who.bearer, call.method, call.path, call.body)
			raw, _ := io.ReadAll(res.Body)
			res.Body.Close()
			if res.StatusCode != http.StatusOK {
				t.Fatalf("%s: %s %s = %d %s", who.name, call.method, call.path, res.StatusCode, raw)
			}
		}
	}

	admin, carol := identity.LocalScope(bootstrapUser), identity.LocalScope("carol")
	if !h.psrv.accountUsable(&admin) {
		t.Fatal("the admin the operator key signs in as was not usable")
	}
	if h.psrv.accountUsable(&carol) {
		t.Fatal("a name the users file does not hold was usable")
	}
	if h.psrv.accountUsable(nil) {
		t.Fatal("the unowned space was usable in account mode")
	}
	// Without the key nobody can sign in as that admin: with no row its work
	// stops like any removed account's.
	keyless := &Server{auth: h.psrv.auth}
	if keyless.accountUsable(&admin) {
		t.Fatal("the default admin without a row or a key was usable")
	}
	alice := identity.LocalScope("alice")
	if !keyless.accountUsable(&alice) {
		t.Fatal("an account the file holds was not usable")
	}
}
