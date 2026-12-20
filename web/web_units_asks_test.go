package web

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/yosukeno/pogo/mcpobserve"
	"github.com/yosukeno/pogo/webservice"
	"github.com/yosukeno/pogo/webunit"
)

// askRig is a conversation of Alice's with the Agent her service is on, and
// the layer its tool reaches.
type askRig struct {
	w      *webUnitHarness
	id     string
	sess   *Session
	layer  *webUnitLayer
	person context.Context
	n      int
}

func newAskRig(t *testing.T) *askRig {
	t.Helper()
	w := newWebUnitHarness(t)
	id := w.imported(aliceToken, webUnitProject(), true)["id"].(string)
	w.ready(aliceToken, id)
	sess := w.session(w.studioConversationAs(aliceToken, w.agent))
	scope := webservice.Scope{Owner: sessionResultOwnerKey(sess.owner), Session: sess.ID, Workspace: sess.cwd}
	layer, ok := webUnitsForAgent(w.mgr, sess, scope, w.managed.Bind(scope)).(*webUnitLayer)
	if !ok {
		t.Fatal("no layer")
	}
	person := mcpobserve.WithMetadata(context.Background(), mcpobserve.Metadata{SessionID: sess.ID, Entrypoint: "pogo"})
	return &askRig{w: w, id: id, sess: sess, layer: layer, person: person}
}

func (r *askRig) work() webunit.Work {
	r.n++
	return webunit.Work{Owner: sessionResultOwnerKey(r.sess.owner), Agent: r.w.agent, Session: r.sess.ID, Workspace: r.sess.cwd, Operation: fmt.Sprintf("ask-%d", r.n), By: "alice"}
}

type askOutcome struct {
	receipt map[string]any
	err     error
}

// ask asks in the background, and says what came of it.
func (r *askRig) ask(ctx context.Context, a webunit.Ask) chan askOutcome {
	out := make(chan askOutcome, 1)
	work := r.work()
	go func() {
		answer, err := r.layer.askFor(ctx, work, a, 10*time.Second)
		receipt, _ := answer.(map[string]any)
		out <- askOutcome{receipt, err}
	}()
	return out
}

func (r *askRig) decide(gate string, allow bool, reason string) {
	r.w.t.Helper()
	body := map[string]any{"action": "gate_decide", "gate_id": gate, "allow": allow}
	if reason != "" {
		body["reason"] = reason
	}
	r.w.expect(aliceToken, http.MethodPost, "/api/sessions/"+r.sess.ID+"/control", studioBody(body), http.StatusOK)
}

func outcomeOf(t *testing.T, outcomes chan askOutcome) askOutcome {
	t.Helper()
	select {
	case out := <-outcomes:
		return out
	case <-time.After(15 * time.Second):
		t.Fatal("nothing came of it")
	}
	return askOutcome{}
}

// What an Agent asks for comes up on its own card in the conversation, which
// its person answers; what the card says is what the host made of the ask.
func TestAnAgentsRequestIsAnsweredOnItsCard(t *testing.T) {
	r := newAskRig(t)
	outcomes := r.ask(r.person, webunit.Ask{Kind: webunit.AskRestart, Unit: r.id, Message: "连接池卡住了"})
	gate := waitPendingGate(t, r.sess)
	var card webunit.AskCard
	if err := json.Unmarshal(gate.Args, &card); err != nil || gate.Tool != WebServiceRequestCard || card.Kind != webunit.AskRestart || card.Unit != r.id || card.Name != "演示" || card.Message != "连接池卡住了" || !card.Running {
		t.Fatalf("%s %s %v", gate.Tool, gate.Args, err)
	}
	r.decide(gate.GateID, true, "")
	out := outcomeOf(t, outcomes)
	if out.err != nil || out.receipt["answer"] != webunit.AnswerAccepted || out.receipt["request"] != "restart" || out.receipt["service_id"] != r.id || out.receipt["name"] != "演示" {
		t.Fatalf("%+v %v", out.receipt, out.err)
	}

	outcomes = r.ask(r.person, webunit.Ask{Kind: webunit.AskStop, Unit: r.id})
	r.decide(waitPendingGate(t, r.sess).GateID, false, "晚上再停")
	if out = outcomeOf(t, outcomes); out.err != nil || out.receipt["answer"] != webunit.AnswerDeclined || out.receipt["reason"] != "晚上再停" {
		t.Fatalf("%+v %v", out.receipt, out.err)
	}
	if unit := r.w.call(aliceToken, http.MethodGet, "/api/web-units/"+r.id, nil, http.StatusOK); unit["running"] != true {
		t.Fatalf("stopped without a yes: %v", unit)
	}

	// A new service for this Agent: the card names the Agent it is for.
	outcomes = r.ask(r.person, webunit.Ask{Kind: webunit.AskCreate, Name: "请假", Profile: "python-web"})
	gate = waitPendingGate(t, r.sess)
	if err := json.Unmarshal(gate.Args, &card); err != nil || card.Kind != webunit.AskCreate || card.AgentName == "" || card.Quota == nil {
		t.Fatalf("%s", gate.Args)
	}
	r.decide(gate.GateID, true, "")
	if out = outcomeOf(t, outcomes); out.err != nil || out.receipt["answer"] != webunit.AnswerAccepted || !strings.HasPrefix(fmt.Sprint(out.receipt["service_id"]), "wu_") || out.receipt["service_version"] != labelToday(1) {
		t.Fatalf("%+v %v", out.receipt, out.err)
	}
}

// The card is answered by its person in every mode, whatever was granted, and
// by nobody else; plan mode refuses it.
func TestARequestCardIsItsPersonsToAnswer(t *testing.T) {
	r := newAskRig(t)
	r.sess.SetPolicy(ModeAuto, 0)
	grantWebService(r.sess.Policy())
	r.sess.Policy().AllowTool(WebServiceRequestCard)
	r.sess.Policy().AllowToolCommand(WebServiceRequestCard, "restart")
	r.sess.Policy().SetAutoChecks(noAutoChecks)
	outcomes := r.ask(r.person, webunit.Ask{Kind: webunit.AskRestart, Unit: r.id})
	gate := waitPendingGate(t, r.sess)
	r.sess.Gate().ApproveAll()
	layer := newMCPLayer(r.w.mgr, MCPOptions{}, true, nil)
	raw, _ := json.Marshal(map[string]any{"task_id": r.sess.ID, "gate_id": gate.GateID, "decision": "approve"})
	result, err := layer.taskApprove(context.Background(), &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{Name: "agent_task_approve", Arguments: raw}})
	if err != nil || !result.IsError || !strings.Contains(resultText(result), "person") {
		t.Fatalf("an MCP client answered it: %v %s", err, resultText(result))
	}
	select {
	case out := <-outcomes:
		t.Fatalf("settled without its person: %+v", out)
	case <-time.After(50 * time.Millisecond):
	}
	r.decide(gate.GateID, true, "")
	if out := outcomeOf(t, outcomes); out.err != nil || out.receipt["answer"] != webunit.AnswerAccepted {
		t.Fatalf("%+v %v", out.receipt, out.err)
	}

	// In plan mode it is not asked, and nothing is decided.
	r.sess.SetPolicy(ModePlan, 0)
	if out := outcomeOf(t, r.ask(r.person, webunit.Ask{Kind: webunit.AskStop, Unit: r.id})); out.err != nil || out.receipt["answer"] != webunit.AnswerUndecided {
		t.Fatalf("%+v %v", out.receipt, out.err)
	}
	r.sess.LeavePlan(ModeStandard)
	// A run that was stopped while the card was up decided nothing either.
	stopped, stop := context.WithCancel(r.person)
	outcomes = r.ask(stopped, webunit.Ask{Kind: webunit.AskStop, Unit: r.id})
	waitPendingGate(t, r.sess)
	stop()
	if out := outcomeOf(t, outcomes); out.err != nil || out.receipt["answer"] != webunit.AnswerUndecided {
		t.Fatalf("a stopped run: %+v %v", out.receipt, out.err)
	}
	if unit := r.w.call(aliceToken, http.MethodGet, "/api/web-units/"+r.id, nil, http.StatusOK); unit["running"] != true {
		t.Fatalf("%v", unit)
	}
}

// Where nobody would answer nothing is done, and the Agent is told why. What
// the owner allowed beforehand, in the service's settings, is done all the same.
func TestNobodyIsThereToAnswerARequest(t *testing.T) {
	r := newAskRig(t)
	unit := "/api/web-units/" + r.id
	before := r.w.call(aliceToken, http.MethodGet, unit, nil, http.StatusOK)["generation"]
	r.sess.gate.RunUnattended(true)
	// Nobody is there: nothing is done, and each waits for the owner as a request.
	for _, a := range []webunit.Ask{{Kind: webunit.AskRestart, Unit: r.id}, {Kind: webunit.AskSecret, Unit: r.id, Secret: "API_TOKEN"}, {Kind: webunit.AskCreate, Name: "x"}} {
		out := outcomeOf(t, r.ask(r.person, a))
		if out.err != nil || out.receipt["answer"] != webunit.AnswerPending || !strings.HasPrefix(fmt.Sprint(out.receipt["request_id"]), "wa_") || !strings.Contains(fmt.Sprint(out.receipt["reason"]), "waits for the owner") {
			t.Fatalf("%s: %+v %v", a.Kind, out.receipt, out.err)
		}
	}
	if len(r.sess.Hub().Snapshot().Live.PendingGates) != 0 {
		t.Fatal("a card came up")
	}
	if now := r.w.call(aliceToken, http.MethodGet, unit, nil, http.StatusOK); now["generation"] != before || now["pending_requests"] != 2.0 {
		t.Fatalf("%v", now)
	}
	if creates := r.w.call(aliceToken, http.MethodGet, "/api/web-units/asks?creates=1&agent="+r.w.agent, nil, http.StatusOK)["asks"].([]any); len(creates) != 1 {
		t.Fatalf("%v", creates)
	}
	// Alice lets the Agent restart it; only she can, in her panel.
	r.w.expect(bobToken, http.MethodPatch, unit+"/config", `{"agent_restart":true}`, http.StatusNotFound)
	if config := r.w.call(aliceToken, http.MethodPatch, unit+"/config", map[string]any{"agent_restart": true}, http.StatusOK); config["agent_restart"] != true {
		t.Fatalf("%v", config)
	}
	if config := r.w.call(aliceToken, http.MethodGet, unit+"/config", nil, http.StatusOK); config["agent_restart"] != true {
		t.Fatalf("%v", config)
	}
	out := outcomeOf(t, r.ask(r.person, webunit.Ask{Kind: webunit.AskRestart, Unit: r.id}))
	if out.err != nil || out.receipt["answer"] != webunit.AnswerAllowed {
		t.Fatalf("%+v %v", out.receipt, out.err)
	}
	waitFor(t, 10*time.Second, func() bool {
		now := r.w.call(aliceToken, http.MethodGet, unit, nil, http.StatusOK)
		return now["state"] == "ready" && now["generation"] != before && now["activation"] == nil
	})
}

// A secret is filled in on the card: the owner's page stores it as any other,
// and the Agent is told that it was. The value is nowhere else.
func TestASecretIsFilledInOnItsCard(t *testing.T) {
	r := newAskRig(t)
	var mu sync.Mutex
	var published bytes.Buffer
	r.sess.Hub().Observe(func(e Event) {
		data, _ := json.Marshal(e)
		mu.Lock()
		published.Write(data)
		mu.Unlock()
	})
	outcomes := r.ask(r.person, webunit.Ask{Kind: webunit.AskSecret, Unit: r.id, Secret: "API_TOKEN", Message: "连数据库"})
	gate := waitPendingGate(t, r.sess)
	var card webunit.AskCard
	if err := json.Unmarshal(gate.Args, &card); err != nil || card.Secret != "API_TOKEN" || card.SecretSet || !card.Restarts {
		t.Fatalf("%s", gate.Args)
	}
	set, _ := json.Marshal(map[string]string{"value": webUnitSecret})
	if status, data, _ := r.w.send(aliceToken, http.MethodPut, "/api/web-units/"+r.id+"/secrets/API_TOKEN", "application/json", set); status != http.StatusOK {
		t.Fatalf("%d %s", status, data)
	}
	r.decide(gate.GateID, true, "")
	out := outcomeOf(t, outcomes)
	if out.err != nil || out.receipt["answer"] != webunit.AnswerAccepted || out.receipt["secret"] != "API_TOKEN" || out.receipt["filled"] != true || out.receipt["restarted"] != true {
		t.Fatalf("%+v %v", out.receipt, out.err)
	}
	told, _ := json.Marshal(out.receipt)
	mu.Lock()
	seen := published.String()
	mu.Unlock()
	if strings.Contains(string(told)+string(gate.Args)+seen, webUnitSecret) {
		t.Fatal("the value went somewhere")
	}
	// Not declared: refused before anybody is asked, with how to declare it.
	out = outcomeOf(t, r.ask(r.person, webunit.Ask{Kind: webunit.AskSecret, Unit: r.id, Secret: "DB_PASSWORD"}))
	if out.err == nil || !strings.Contains(out.err.Error(), "SECRET_NOT_DECLARED") {
		t.Fatalf("%+v %v", out.receipt, out.err)
	}
}

// A version proposed while nobody is there waits for its owner, who hears of
// it with the other news of their services.
func TestAProposedVersionIsNewsWhereNobodyWasAsked(t *testing.T) {
	r := newAskRig(t)
	host := webunit.Of(r.w.managed)
	checkout := r.work()
	copy, err := host.Checkout(context.Background(), checkout, r.id, "", webservice.VersionRef{})
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(r.sess.cwd, copy.Folder, "app.py"), []byte("print('two')\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	asking := webunit.Asking{Answered: func() error { return webunit.NobodyToAsk("nobody") }, Keep: r.layer.KeepsProposals()}
	p, err := host.Propose(context.Background(), r.work(), "", copy.Folder, "第二版", "", asking)
	if err != nil || !p.Kept || p.Request.State != webunit.RequestPending {
		t.Fatalf("%+v %v", p, err)
	}
	notices := r.w.call(aliceToken, http.MethodGet, "/api/web-units/notices", nil, http.StatusOK)["notices"].([]any)
	if len(notices) != 1 {
		t.Fatalf("%v", notices)
	}
	if n := notices[0].(map[string]any); n["kind"] != webunit.NoticeProposed || n["unit_id"] != r.id || n["version"] != 2.0 || n["id"] != "request-"+p.Request.ID {
		t.Fatalf("%v", n)
	}
	if notices := r.w.call(bobToken, http.MethodGet, "/api/web-units/notices", nil, http.StatusOK)["notices"].([]any); len(notices) != 0 {
		t.Fatalf("Bob was told: %v", notices)
	}
	// Decided in the panel, it is no news any more.
	r.w.call(aliceToken, http.MethodPost, "/api/web-units/"+r.id+"/requests/"+p.Request.ID+"/decline", map[string]any{}, http.StatusOK)
	if notices := r.w.call(aliceToken, http.MethodGet, "/api/web-units/notices", nil, http.StatusOK)["notices"].([]any); len(notices) != 0 {
		t.Fatalf("%v", notices)
	}
}

// A call of the tool as the request it is: which calls ask the owner, and
// what each asks for.
func TestACallOfTheToolAsTheRequestItIs(t *testing.T) {
	swap := true
	memory, level := 1024.0, "debug"
	for _, tc := range []struct {
		call  webservice.Request
		asks  bool
		wants webunit.Ask
	}{
		{webservice.Request{Action: "create", Spec: webservice.Spec{DisplayName: "请假", Profile: "go-web", Version: "1.26"}, Message: "m"}, true, webunit.Ask{Kind: "create", Name: "请假", Profile: "go-web", ProfileVersion: "1.26", Message: "m"}},
		{webservice.Request{Action: "create", ServiceID: "ws_1"}, true, webunit.Ask{Kind: "create", Website: "ws_1"}},
		{webservice.Request{Action: "restart", ServiceID: "wu_1"}, true, webunit.Ask{Kind: "restart", Unit: "wu_1"}},
		{webservice.Request{Action: "rename", ServiceID: "wu_1", Spec: webservice.Spec{DisplayName: "新"}}, true, webunit.Ask{Kind: "rename", Unit: "wu_1", Name: "新"}},
		{webservice.Request{Action: "activate", ServiceID: "wu_1", ServiceVersion: webservice.VersionRef{Number: 3}}, true, webunit.Ask{Kind: "activate", Unit: "wu_1", Version: 3}},
		{webservice.Request{Action: "secret", ServiceID: "wu_1", Secret: "DB_PASSWORD"}, true, webunit.Ask{Kind: "secret", Unit: "wu_1", Secret: "DB_PASSWORD"}},
		{webservice.Request{Action: "restart", ServiceID: "ws_1"}, false, webunit.Ask{}},
		{webservice.Request{Action: "stop", ServiceID: "wp_1"}, false, webunit.Ask{}},
		{webservice.Request{Action: "status", ServiceID: "wu_1"}, false, webunit.Ask{}},
	} {
		if asksOwner(tc.call) != tc.asks {
			t.Errorf("%s %s: asks %v", tc.call.Action, tc.call.ServiceID, !tc.asks)
		}
		if tc.asks && !reflect.DeepEqual(askOf(tc.call), tc.wants) {
			t.Errorf("%+v: %+v", tc.call, askOf(tc.call))
		}
	}
	configure := askOf(webservice.Request{Action: "configure", ServiceID: "wu_1", Settings: &webservice.SettingsChange{Env: map[string]*string{"LOG_LEVEL": &level}, Resources: map[string]*float64{"memory_mib": &memory}, SwapWhenTested: &swap}})
	if *configure.Env["LOG_LEVEL"] != "debug" || *configure.Resources["memory_mib"] != 1024 || !*configure.SwapWhenTested || configure.Unit != "wu_1" {
		t.Fatalf("%+v", configure)
	}
}

// Through the conversation's own backend, as the tool reaches it: a version
// proposed in a run nobody answers waits for the owner, and a website's action
// on a standing service is a request asked on its card.
func TestTheToolsRequestsReachTheOwner(t *testing.T) {
	r := newAskRig(t)
	backend := r.w.mgr.webServiceBackend(r.sess)
	copied, err := backend.Execute(r.person, webservice.Request{Action: "checkout", OperationID: "co1", ServiceID: r.id})
	if err != nil {
		t.Fatal(err)
	}
	var copy struct {
		Folder string `json:"project_root"`
	}
	if err = json.Unmarshal(copied, &copy); err != nil || copy.Folder == "" {
		t.Fatalf("%s %v", copied, err)
	}
	if err = os.WriteFile(filepath.Join(r.sess.cwd, copy.Folder, "app.py"), []byte("print('two')\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Nobody is in this run: what is proposed is kept for the owner, not refused.
	nobody := mcpobserve.WithMetadata(context.Background(), mcpobserve.Metadata{SessionID: r.sess.ID, Entrypoint: "pogo", TaskID: "job-1"})
	raw, err := backend.Execute(nobody, webservice.Request{Action: "propose", OperationID: "p1", Message: "第二版", Spec: webservice.Spec{ProjectRoot: copy.Folder}})
	if err != nil {
		t.Fatal(err)
	}
	var kept map[string]any
	if err = json.Unmarshal(raw, &kept); err != nil || kept["state"] != webunit.RequestPending || !strings.Contains(fmt.Sprint(kept["reason"]), "waits for the owner") {
		t.Fatalf("%s %v", raw, err)
	}
	if unit := r.w.call(aliceToken, http.MethodGet, "/api/web-units/"+r.id, nil, http.StatusOK); unit["pending_requests"] != 1.0 || unit["current_version"] != 1.0 {
		t.Fatalf("%v", unit)
	}
	// A restart of the service is asked of its person.
	outcomes := make(chan askOutcome, 1)
	go func() {
		raw, err := backend.Execute(r.person, webservice.Request{Action: "restart", OperationID: "rs1", ServiceID: r.id})
		var receipt map[string]any
		_ = json.Unmarshal(raw, &receipt)
		outcomes <- askOutcome{receipt, err}
	}()
	gate := waitPendingGate(t, r.sess)
	if gate.Tool != WebServiceRequestCard {
		t.Fatalf("%s", gate.Tool)
	}
	r.decide(gate.GateID, false, "等一下")
	if out := outcomeOf(t, outcomes); out.err != nil || out.receipt["answer"] != webunit.AnswerDeclined || out.receipt["request"] != "restart" {
		t.Fatalf("%+v %v", out.receipt, out.err)
	}
	// Where nobody is, a request waits for the owner too, and nothing is done.
	raw, err = backend.Execute(nobody, webservice.Request{Action: "stop", OperationID: "st1", ServiceID: r.id, Message: "先停一下"})
	var stop map[string]any
	if err != nil || json.Unmarshal(raw, &stop) != nil || stop["answer"] != webunit.AnswerPending || !strings.HasPrefix(fmt.Sprint(stop["request_id"]), "wa_") || !strings.Contains(fmt.Sprint(stop["reason"]), "waits for the owner") {
		t.Fatalf("%s %v", raw, err)
	}
	if unit := r.w.call(aliceToken, http.MethodGet, "/api/web-units/"+r.id, nil, http.StatusOK); unit["pending_requests"] != 2.0 || unit["running"] != true {
		t.Fatalf("%v", unit)
	}

	// The owner finds both in the service's panel, and in the conversation.
	listed := r.w.call(aliceToken, http.MethodGet, "/api/web-units/"+r.id+"/requests?state=pending", nil, http.StatusOK)
	if asks := listed["asks"].([]any); len(asks) != 1 || asks[0].(map[string]any)["id"] != stop["request_id"] || listed["limit"] != float64(webunit.RequestsPending) || len(listed["requests"].([]any)) != 1 {
		t.Fatalf("%v", listed)
	}
	here := r.w.call(aliceToken, http.MethodGet, "/api/web-units/asks?session="+r.sess.ID, nil, http.StatusOK)
	asks, versions := here["asks"].([]any), here["requests"].([]any)
	if len(asks) != 1 || len(versions) != 1 {
		t.Fatalf("%v", here)
	}
	if a := asks[0].(map[string]any); a["kind"] != "stop" || a["state"] != webunit.AskPending || a["card"].(map[string]any)["message"] != "先停一下" {
		t.Fatalf("%v", a)
	}
	if v := versions[0].(map[string]any); v["service_id"] != r.id || v["name"] == "" || v["away"] != true || v["id"] != kept["request_id"] {
		t.Fatalf("%v", v)
	}
	// Nobody else's.
	if other := r.w.call(bobToken, http.MethodGet, "/api/web-units/asks?session="+r.sess.ID, nil, http.StatusOK); len(other["asks"].([]any)) != 0 || len(other["requests"].([]any)) != 0 {
		t.Fatalf("%v", other)
	}
	r.w.call(bobToken, http.MethodPost, "/api/web-units/asks/"+fmt.Sprint(stop["request_id"])+"/accept", map[string]any{}, http.StatusNotFound)
	r.w.call(aliceToken, http.MethodGet, "/api/web-units/asks", nil, http.StatusBadRequest)

	// Decided there, it is done; decided again, it says what it came to.
	decided := r.w.call(aliceToken, http.MethodPost, "/api/web-units/asks/"+fmt.Sprint(stop["request_id"])+"/accept", map[string]any{}, http.StatusOK)
	if decided["ask"].(map[string]any)["state"] != webunit.AskAccepted {
		t.Fatalf("%v", decided)
	}
	r.w.call(aliceToken, http.MethodPost, "/api/web-units/asks/"+fmt.Sprint(stop["request_id"])+"/decline", map[string]any{"reason": "x"}, http.StatusConflict)
	waitFor(t, 10*time.Second, func() bool {
		return r.w.call(aliceToken, http.MethodGet, "/api/web-units/"+r.id, nil, http.StatusOK)["running"] == false
	})
}
