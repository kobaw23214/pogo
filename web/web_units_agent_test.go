package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/mcpobserve"
	"github.com/yosukeno/pogo/tools"
	"github.com/yosukeno/pogo/webservice"
	"github.com/yosukeno/pogo/webunit"
)

// serviceDesk is a conversation of an Agent that has a standing service on it,
// with the real host of those behind the tool.
type serviceDesk struct {
	*harness
	capture *studioCapture
	runner  *webServiceBuildRunner
	managed *webservice.Manager
	host    *webunit.Host
	agent   string
	sid     string
	unit    string
	n       int
}

const serviceDeskOwner = "single-user"

func serviceDeskProject() map[string]string {
	return map[string]string{
		"pogo-web.json": `{"schema":1,"name":"demo","profile":"go-web","version":"1.26","build":[{"toolchain":"go","argv":["go","build","-o","app","."]}],"test":[{"toolchain":"go","argv":["go","test","./..."]}],"artifact":{"include":["app"],"entry":"app"},"start":["{{ARTIFACT}}"],"health":"/health"}`,
		"main.go":       "package main\n\nfunc main() {}\n", "go.mod": "module demo\n",
	}
}

// newServiceDesk makes one. turns is what its model answers.
func newServiceDesk(t *testing.T, turns []llm.Response, tweaks ...func(*Config)) *serviceDesk {
	t.Helper()
	d := &serviceDesk{runner: &webServiceBuildRunner{webServiceHostRunner: &webServiceHostRunner{running: map[string]bool{}}, builds: map[string]*webservice.Build{}, requests: map[string]webservice.BuildRequest{}, output: map[string]string{}}}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	store, err := webunit.Open(webunit.Options{Dir: filepath.Join(dir, "units"), KeyFile: filepath.Join(dir, "private", "unit-secrets.key")})
	if err != nil {
		t.Fatal(err)
	}
	d.managed, err = webservice.NewManager(webservice.Options{Root: filepath.Join(dir, "private"), Installation: "desk-test", Runner: d.runner, Gateway: webServiceBuildGateway{}, Secrets: store, PollInterval: 10 * time.Millisecond, HealthInterval: 20 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	d.host = webunit.Serve(d.managed, store)
	t.Cleanup(func() { _ = d.managed.Close(); _ = d.host.Close() })
	d.harness, d.capture = newStudioHarness(t, turns, append([]func(*Config){func(c *Config) { c.WebServices = d.managed }}, tweaks...)...)
	d.agent = postStudioAgent(t, d.harness, studioAgentCapsBody("Web operator", "ready", map[string]any{"tools": []string{tools.WebServiceName}}), http.StatusCreated).ID
	d.unit = d.imported(d.agent, serviceDeskProject())
	d.wait("the service", func(v webunit.View) bool { return v.State == "ready" && v.Activation == nil })
	d.sid = startStudioConversation(t, d.harness, d.agent)
	return d
}

func (d *serviceDesk) imported(agent string, files map[string]string) string {
	d.t.Helper()
	imp, err := d.host.Check(context.Background(), serviceDeskOwner, webunit.Upload{Agent: agent, Content: bytes.NewReader(webUnitZip(d.t, files))})
	if err != nil {
		d.t.Fatal(err)
	}
	made, err := d.host.Confirm(context.Background(), serviceDeskOwner, webunit.Confirmation{Token: imp.Token, Mode: imp.Mode, Name: "演示", By: "owner"}, true)
	if err != nil || made.StartError != nil {
		d.t.Fatal(err, made.StartError)
	}
	return made.Unit.ID
}

func (d *serviceDesk) view() webunit.View {
	d.t.Helper()
	v, err := d.host.View(context.Background(), serviceDeskOwner, d.unit)
	if err != nil {
		d.t.Fatal(err)
	}
	return v
}

func (d *serviceDesk) wait(what string, done func(webunit.View) bool) webunit.View {
	d.t.Helper()
	var v webunit.View
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if v = d.view(); done(v) {
			return v
		}
		time.Sleep(5 * time.Millisecond)
	}
	d.t.Fatalf("waiting for %s: %+v", what, v)
	return v
}

func (d *serviceDesk) requests() []webunit.Request {
	d.t.Helper()
	requests, err := d.host.Requests(context.Background(), serviceDeskOwner, d.unit, "")
	if err != nil {
		d.t.Fatal(err)
	}
	return requests
}

// changed is the working copy "copy" of the service, with a change in it.
func (d *serviceDesk) changed(content string) {
	d.t.Helper()
	sess := d.session(d.sid)
	d.n++
	work := webunit.Work{Owner: serviceDeskOwner, Agent: d.agent, Session: d.sid, Workspace: sess.cwd, Operation: fmt.Sprintf("prepare-%d", d.n)}
	if _, err := os.Stat(filepath.Join(sess.cwd, "copy")); err != nil {
		if _, err := d.host.Checkout(context.Background(), work, d.unit, "copy", webservice.VersionRef{}); err != nil {
			d.t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(sess.cwd, "copy", "main.go"), []byte(content), 0o644); err != nil {
		d.t.Fatal(err)
	}
}

// inRun is the context of a person's run in the conversation.
func (d *serviceDesk) inRun() context.Context {
	return mcpobserve.WithMetadata(context.Background(), mcpobserve.Metadata{SessionID: d.sid, RunID: "r1", Entrypoint: "pogo"})
}

// call is what the conversation's tool answers.
func (d *serviceDesk) call(ctx context.Context, args map[string]any) (map[string]any, string, error) {
	d.t.Helper()
	tool := &tools.WebService{Backend: d.mgr.webServiceBackend(d.session(d.sid))}
	result, err := tool.Execute(ctx, json.RawMessage(studioBody(args)))
	answer := map[string]any{}
	_ = json.Unmarshal([]byte(result.Text), &answer)
	return answer, result.Text, err
}

func (d *serviceDesk) answered(args map[string]any) map[string]any {
	d.t.Helper()
	answer, text, err := d.call(d.inRun(), args)
	if err != nil || len(answer) == 0 {
		d.t.Fatalf("%v: %s %v", args, text, err)
	}
	return answer
}

// looked is what the layer answers about a service, as the conversation has it.
func (d *serviceDesk) looked(r webservice.Request) map[string]any {
	d.t.Helper()
	sess := d.session(d.sid)
	scope := webservice.Scope{Owner: serviceDeskOwner, Session: d.sid, Workspace: sess.cwd}
	raw, err := webUnitsForAgent(d.mgr, sess, scope, d.managed.Bind(scope)).Execute(d.inRun(), r)
	answer := map[string]any{}
	if err != nil || json.Unmarshal(raw, &answer) != nil {
		d.t.Fatalf("%s: %s %v", r.Action, raw, err)
	}
	return answer
}

// answerCard answers the card that comes up in a conversation, once.
func answerCard(sess *Session, verdict Verdict) chan string {
	answered := make(chan string, 1)
	go func() {
		defer close(answered)
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			if gates := sess.Hub().Snapshot().Live.PendingGates; len(gates) > 0 {
				if err := sess.Gate().Decide(gates[0].GateID, verdict); err != nil {
					answered <- err.Error()
				}
				return
			}
			time.Sleep(2 * time.Millisecond)
		}
		answered <- "no card came up"
	}()
	return answered
}

// deskResults are what the model was told by its tools, in the last request,
// without the note on where the result is stored.
func deskResults(capture *studioCapture) []string {
	_, _, histories, _ := capture.snapshot()
	out := []string{}
	for _, message := range histories[len(histories)-1] {
		for _, block := range message.Content {
			if block.Type == llm.BlockToolResult {
				text, _, _ := strings.Cut(block.Text, "\n\n[Stored result")
				out = append(out, text)
			}
		}
	}
	return out
}

// deskProposal proposes the copy the way a model does.
const deskProposal = `{"action":"propose","operation_id":"op1","project_root":"copy","message":"two decimals"}`

// Every cell of what the host lane asks about, with the real host: in every
// setting exactly one card, the version put into use only when it was accepted,
// and the same order again answered the same without another card.
func TestAServiceIsChangedOnlyOnItsCard(t *testing.T) {
	for _, setting := range approvalSettings {
		for _, accept := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s, accepted %v", setting.name, accept), func(t *testing.T) {
				d := newServiceDesk(t, []llm.Response{toolTurn(tools.WebServiceName, deskProposal), toolTurn(tools.WebServiceName, deskProposal), textTurn("done")})
				d.changed("package main // two\n")
				sess := d.session(d.sid)
				sess.Policy().Set(setting.mode, 0)
				if setting.set != nil {
					setting.set(sess.Policy())
				}
				names, stop := gateEvents(t, sess)
				var answered chan string
				if !setting.plan {
					answered = answerCard(sess, Verdict{Allow: accept, Reason: "wait for Monday"})
				}
				studioAsk(t, d.harness, d.sid, "propose it")
				stop()
				asked, refused := names()
				v, requests, told := d.view(), d.requests(), deskResults(d.capture)
				if setting.plan {
					if len(asked) != 0 || len(refused) != 2 || v.LatestVersion != 1 || len(requests) != 0 || !strings.Contains(toldTheModel(d.capture), "Plan mode is on") {
						t.Fatalf("cards %v, refused %v, %+v, %+v", asked, refused, v, requests)
					}
					return
				}
				if problem := <-answered; problem != "" {
					t.Fatal(problem)
				}
				if len(asked) != 1 || asked[0] != WebServiceSwapRequest || len(refused) != 0 {
					t.Fatalf("cards %v, refused %v", asked, refused)
				}
				if len(told) != 2 || told[0] != told[1] || len(requests) != 1 || v.LatestVersion != 2 || v.PendingRequests != 0 {
					t.Fatalf("%v\n%+v %+v", told, requests, v)
				}
				var receipt map[string]any
				if err := json.Unmarshal([]byte(told[0]), &receipt); err != nil {
					t.Fatalf("%s %v", told[0], err)
				}
				if receipt["service_id"] != d.unit || receipt["name"] != "演示" || receipt["service_version"] != labelToday(2) || receipt["based_on"] != labelToday(1) || receipt["request_id"] != requests[0].ID {
					t.Fatalf("%v", receipt)
				}
				build, _ := receipt["build"].(map[string]any)
				if accept {
					if receipt["state"] != "accepted" || receipt["reason"] != nil || build["state"] != webservice.RunSucceeded || build["activate"] != true || requests[0].State != webunit.RequestAccepted || requests[0].DecidedBy != "owner" {
						t.Fatalf("%v %+v", receipt, requests[0])
					}
					d.wait("version 2", func(v webunit.View) bool { return v.State == "ready" && v.CurrentVersion == 2 && v.Generation == 2 })
				} else if receipt["state"] != "declined" || receipt["reason"] != "wait for Monday" || receipt["build"] != nil || v.CurrentVersion != 1 || v.Generation != 1 || v.Activation != nil || requests[0].State != webunit.RequestDeclined {
					t.Fatalf("%v %+v", receipt, v)
				}
			})
		}
	}
}

// Where nobody would answer, what is proposed waits for its owner and nothing
// is put into use, whatever was granted and whatever the service lets through:
// swap-when-tested passes only a version whose tests ran and passed.
func TestAServiceIsNotChangedWhereNobodyAnswers(t *testing.T) {
	for name, tc := range map[string]struct {
		tweak  func(*Config)
		source mcpobserve.Metadata
		person bool
	}{
		"a schedule goes on with the conversation": {source: mcpobserve.Metadata{TaskID: "job-1"}},
		"a workflow's step":                        {source: mcpobserve.Metadata{TaskID: "run-1"}},
		"an MCP client's task":                     {source: mcpobserve.Metadata{Entrypoint: "mcp", TaskID: "task-1"}},
		"an MCP client's message":                  {source: mcpobserve.Metadata{Entrypoint: "mcp"}},
		"a background command's result woke it":    {source: mcpobserve.Metadata{Entrypoint: backgroundNotificationEntrypoint}},
		"a server nobody attends":                  {tweak: func(c *Config) { c.Unattended = true }, person: true},
	} {
		for _, mode := range []Mode{ModeStrict, ModeStandard, ModeAuto} {
			t.Run(name+", "+string(mode), func(t *testing.T) {
				var tweaks []func(*Config)
				if tc.tweak != nil {
					tweaks = append(tweaks, tc.tweak)
				}
				d := newServiceDesk(t, []llm.Response{toolTurn(tools.WebServiceName, deskProposal), textTurn("done")}, tweaks...)
				on := true
				if _, err := d.host.SetConfig(context.Background(), serviceDeskOwner, d.unit, webunit.ConfigPatch{SwapWhenTested: &on}); err != nil {
					t.Fatal(err)
				}
				d.changed("package main // two\n")
				sess := d.session(d.sid)
				sess.Policy().Set(mode, 0)
				grantWebService(sess.Policy())
				names, stop := gateEvents(t, sess)
				began := time.Now()
				if tc.person {
					studioAsk(t, d.harness, d.sid, "propose it")
				} else {
					if _, err := sess.StartObserved("propose it", nil, "", tc.source); err != nil {
						t.Fatal(err)
					}
					waitIdleRun(t, sess)
				}
				stop()
				asked, _ := names()
				// It waits for its owner, untested as it is: nothing is put into use.
				requests := d.requests()
				if v := d.view(); len(asked) != 0 || v.LatestVersion != 2 || v.CurrentVersion != 1 || v.Generation != 1 || len(requests) != 1 || requests[0].State != webunit.RequestPending {
					t.Fatalf("cards %v, %+v, %+v", asked, v, requests)
				}
				if told := toldTheModel(d.capture); !strings.Contains(told, `\"state\":\"pending\"`) || !strings.Contains(told, "waits for the owner") || time.Since(began) > 10*time.Second {
					t.Fatalf("after %s the model was told: %s", time.Since(began), told)
				}
			})
		}
	}
}

// The layer does not rest on the tool for it: between the call and the moment
// the version is stored, whoever was there may be gone. Then the version waits
// for its owner, unasked; what refuses every call refuses it as it is.
func TestWhoAnswersIsSeenToBeforeAVersionIsStored(t *testing.T) {
	for name, setup := range map[string]func(*serviceDesk, *Session) context.Context{
		"no run at all":               func(*serviceDesk, *Session) context.Context { return context.Background() },
		"a run nobody started":        func(d *serviceDesk, sess *Session) context.Context { sess.gate.RunUnattended(true); return d.inRun() },
		"a conversation nobody is in": func(d *serviceDesk, sess *Session) context.Context { sess.gate.Attend(false); return d.inRun() },
	} {
		t.Run(name, func(t *testing.T) {
			d := newServiceDesk(t, []llm.Response{textTurn("ready")})
			d.changed("package main // two\n")
			sess := d.session(d.sid)
			layer := webUnitsForAgent(d.mgr, sess, webservice.Scope{Owner: serviceDeskOwner, Session: d.sid, Workspace: sess.cwd}, d.managed.Bind(webservice.Scope{Owner: serviceDeskOwner, Session: d.sid, Workspace: sess.cwd}))
			raw, err := layer.Execute(setup(d, sess), webservice.Request{Action: "propose", OperationID: "op1", Message: "two", Spec: webservice.Spec{ProjectRoot: "copy"}})
			var kept map[string]any
			if err != nil || json.Unmarshal(raw, &kept) != nil || kept["state"] != webunit.RequestPending {
				t.Fatalf("%s %v", raw, err)
			}
			if v := d.view(); v.LatestVersion != 2 || v.CurrentVersion != 1 || len(d.requests()) != 1 || len(sess.Hub().Snapshot().Live.PendingGates) != 0 {
				t.Fatalf("%+v %+v", v, d.requests())
			}
		})
	}
	d := newServiceDesk(t, []llm.Response{textTurn("ready")})
	d.changed("package main // two\n")
	sess := d.session(d.sid)
	layer := webUnitsForAgent(d.mgr, sess, webservice.Scope{Owner: serviceDeskOwner, Session: d.sid, Workspace: sess.cwd}, d.managed.Bind(webservice.Scope{Owner: serviceDeskOwner, Session: d.sid, Workspace: sess.cwd}))
	sess.gate.Before("workspace", func() string { return "the working directory is outside" })
	_, err := layer.Execute(d.inRun(), webservice.Request{Action: "propose", OperationID: "op1", Message: "two", Spec: webservice.Spec{ProjectRoot: "copy"}})
	var e *webservice.Error
	if !errors.As(err, &e) || e.Code != "CONFIRMATION_UNAVAILABLE" || !strings.Contains(e.Message, "the working directory is outside") {
		t.Fatalf("%v", err)
	}
	if v := d.view(); v.LatestVersion != 1 || len(d.requests()) != 0 || len(sess.Hub().Snapshot().Live.PendingGates) != 0 {
		t.Fatalf("%+v %+v", v, d.requests())
	}
}

// What happens to a card while it is up: nobody decided, or somebody else did.
func TestAServicesCardWhileItIsUp(t *testing.T) {
	propose := map[string]any{"action": "propose", "operation_id": "op1", "project_root": "copy", "message": "two decimals"}
	type outcome struct {
		answer map[string]any
		text   string
		err    error
	}
	// up has the card up, and what the tool answers when it is gone.
	up := func(t *testing.T, ctx func(*serviceDesk) context.Context) (*serviceDesk, PendingGate, chan outcome) {
		t.Helper()
		d := newServiceDesk(t, []llm.Response{textTurn("ready")})
		d.changed("package main // two\n")
		out := make(chan outcome, 1)
		c := ctx(d)
		go func() {
			answer, text, err := d.call(c, propose)
			out <- outcome{answer, text, err}
		}()
		return d, waitPendingGate(t, d.session(d.sid)), out
	}
	person := func(d *serviceDesk) context.Context { return d.inRun() }
	undecided := func(t *testing.T, d *serviceDesk) {
		t.Helper()
		requests := d.requests()
		if v := d.view(); len(requests) != 1 || requests[0].State != webunit.RequestPending || v.CurrentVersion != 1 || v.Generation != 1 || v.Activation != nil {
			t.Fatalf("%+v %+v", requests, v)
		}
		if gates := d.session(d.sid).Hub().Snapshot().Live.PendingGates; len(gates) != 0 {
			t.Fatalf("a card is still up: %+v", gates)
		}
	}
	t.Run("the card", func(t *testing.T) {
		d, gate, out := up(t, person)
		if gate.Tool != WebServiceSwapRequest || gate.Deadline != 0 {
			t.Fatalf("%+v", gate)
		}
		var card map[string]any
		if err := json.Unmarshal(gate.Args, &card); err != nil {
			t.Fatal(err)
		}
		request := d.requests()[0]
		if card["service_id"] != d.unit || card["name"] != "演示" || card["service_version"] != 2.0 || card["current_version"] != 1.0 || card["based_on"] != 1.0 || card["service_version_label"] != labelToday(2) || card["current_version_label"] != labelToday(1) || card["based_on_label"] != labelToday(1) || card["request_id"] != request.ID || card["message"] != "two decimals" || card["session"] != d.sid || card["tests"] != nil ||
			!reflect.DeepEqual(card["files"], map[string]any{"added": 0.0, "modified": 1.0, "deleted": 0.0}) || !reflect.DeepEqual(card["changes"], []any{map[string]any{"path": "main.go", "status": "modified"}}) {
			t.Fatalf("%s", gate.Args)
		}
		for name := range card {
			if name == "command" || name == "cmd" || name == "script" || strings.HasSuffix(name, "argv") {
				t.Errorf("the gate takes %q for a command", name)
			}
		}
		// An answer may not rewrite it.
		if err := d.session(d.sid).Gate().Decide(gate.GateID, Verdict{Allow: true, Args: json.RawMessage(`{"service_version":1,"request_id":"wr_x"}`)}); err != nil {
			t.Fatal(err)
		}
		if got := <-out; got.err != nil || got.answer["state"] != "accepted" || got.answer["service_version"] != labelToday(2) {
			t.Fatalf("%+v", got)
		}
	})
	t.Run("the run is stopped", func(t *testing.T) {
		ctx, stop := context.WithCancel(context.Background())
		d, _, out := up(t, func(d *serviceDesk) context.Context {
			return mcpobserve.WithMetadata(ctx, mcpobserve.Metadata{SessionID: d.sid, Entrypoint: "pogo"})
		})
		stop()
		if got := <-out; got.err != nil || got.answer["state"] != "pending" || got.answer["request_id"] == nil || got.answer["reason"] != nil {
			t.Fatalf("%+v", got)
		}
		undecided(t, d)
	})
	t.Run("another mode", func(t *testing.T) {
		d, gate, out := up(t, person)
		sess := d.session(d.sid)
		sess.SetPolicy(ModeAuto, 0)
		grantWebService(sess.Policy())
		time.Sleep(50 * time.Millisecond)
		if gates := sess.Hub().Snapshot().Live.PendingGates; len(gates) != 1 || gates[0].GateID != gate.GateID {
			t.Fatalf("%+v", gates)
		}
		// Into plan mode it goes away, undecided.
		sess.SetPolicy(ModePlan, 0)
		if got := <-out; got.err != nil || got.answer["state"] != "pending" {
			t.Fatalf("%+v", got)
		}
		undecided(t, d)
	})
	t.Run("the server is stopped", func(t *testing.T) {
		d := newServiceDesk(t, []llm.Response{toolTurn(tools.WebServiceName, deskProposal), textTurn("done")})
		d.changed("package main // two\n")
		d.session(d.sid).Policy().Set(ModeAuto, 0)
		d.post("/api/sessions/"+d.sid+"/messages", `{"prompt":"propose it"}`, http.StatusAccepted)
		waitPendingGate(t, d.session(d.sid))
		d.mgr.Close()
		// The request outlives the conversation's run, and the server.
		requests := d.requests()
		if v := d.view(); len(requests) != 1 || requests[0].State != webunit.RequestPending || v.CurrentVersion != 1 || v.Generation != 1 || v.Activation != nil {
			t.Fatalf("%+v %+v", requests, v)
		}
		if _, r, err := d.host.Decide(context.Background(), serviceDeskOwner, d.unit, requests[0].ID, false, "", "owner"); err != nil || r.State != webunit.RequestDeclined {
			t.Fatalf("%+v %v", r, err)
		}
	})
	t.Run("it is accepted and cannot be started", func(t *testing.T) {
		d, gate, out := up(t, person)
		_ = d.managed.Close() // the platform is gone when the owner says yes
		if err := d.session(d.sid).Gate().Decide(gate.GateID, Verdict{Allow: true}); err != nil {
			t.Fatal(err)
		}
		got := <-out
		reason, _ := got.answer["reason"].(string)
		if got.err != nil || got.answer["state"] != "pending" || !strings.Contains(reason, "accepted, but could not be put into use") || !strings.Contains(reason, "FEATURE_DISABLED") || got.answer["build"] != nil {
			t.Fatalf("%+v", got)
		}
		if requests := d.requests(); len(requests) != 1 || requests[0].State != webunit.RequestPending {
			t.Fatalf("%+v", requests)
		}
	})
	for _, accept := range []bool{true, false} {
		t.Run(fmt.Sprintf("the panel is first, accepted %v", accept), func(t *testing.T) {
			d, gate, out := up(t, person)
			request := d.requests()[0]
			// What is asked again meanwhile opens no other card.
			if answer := d.answered(propose); answer["state"] != "pending" || answer["request_id"] != request.ID {
				t.Fatalf("%v", answer)
			}
			what := "/accept"
			if !accept {
				what = "/decline"
			}
			resp := d.do(http.MethodPost, "/api/web-units/"+d.unit+"/requests/"+request.ID+what, `{"reason":"not now"}`)
			var answer map[string]any
			if err := json.NewDecoder(resp.Body).Decode(&answer); err != nil || resp.StatusCode != http.StatusOK {
				t.Fatalf("%d %v", resp.StatusCode, err)
			}
			resp.Body.Close()
			decided, _ := answer["request"].(map[string]any)
			got := <-out
			if accept {
				if decided["state"] != "accepted" || decided["build_id"] == nil || answer["id"] != d.unit || got.err != nil || got.answer["state"] != "accepted" || got.answer["build"] == nil || got.answer["reason"] != nil {
					t.Fatalf("%v %+v", decided, got)
				}
				d.wait("version 2", func(v webunit.View) bool { return v.State == "ready" && v.CurrentVersion == 2 })
			} else if decided["state"] != "declined" || decided["reason"] != "not now" || got.err != nil || got.answer["state"] != "declined" || got.answer["reason"] != "not now" || d.view().CurrentVersion != 1 {
				t.Fatalf("%v %+v", decided, got)
			}
			if gates := d.session(d.sid).Hub().Snapshot().Live.PendingGates; len(gates) != 0 {
				t.Fatalf("the card is still up: %+v", gates)
			}
			if err := d.session(d.sid).Gate().Decide(gate.GateID, Verdict{Allow: !accept}); err == nil {
				t.Fatal("the card took an answer after it was gone")
			}
			if state := d.requests()[0].State; state != decided["state"] {
				t.Fatalf("decided again: %s", state)
			}
		})
	}
}

// A conversation from the list of services to a proposal, as the tool has it.
func TestAnAgentWorksOnAService(t *testing.T) {
	d := newServiceDesk(t, []llm.Response{textTurn("ready")})
	sess := d.session(d.sid)
	d.imported("another-agent", serviceDeskProject()) // is not listed
	list := d.answered(map[string]any{"action": "list"})
	want := map[string]any{"service_id": d.unit, "name": "演示", "profile": "go-web", "version": "1.26", "service_version": labelToday(1), "latest_version": labelToday(1), "state": "ready"}
	if services, _ := list["standing_services"].([]any); len(services) != 1 || !reflect.DeepEqual(services[0], want) || list["services"] == nil || list["quota"] == nil {
		t.Fatalf("%v", list)
	}
	out := d.answered(map[string]any{"action": "checkout", "operation_id": "c1", "service_id": d.unit, "project_root": "copy"})
	if out["service_id"] != d.unit || out["name"] != "演示" || out["service_version"] != labelToday(1) || out["project_root"] != "copy" || out["files"] != 3.0 || out["bytes"].(float64) <= 0 {
		t.Fatalf("%v", out)
	}
	copied := filepath.Join(sess.cwd, "copy")
	if data, err := os.ReadFile(filepath.Join(copied, "main.go")); err != nil || string(data) != serviceDeskProject()["main.go"] {
		t.Fatalf("%s %v", data, err)
	}
	// A default checkout finds the same copy, even when it was explicitly named.
	if out = d.answered(map[string]any{"action": "checkout", "operation_id": "c2", "service_id": d.unit, "service_version": 1}); out["project_root"] != "copy" || out["reused"] != true {
		t.Fatalf("%v", out)
	}
	if err := os.WriteFile(filepath.Join(copied, "main.go"), []byte("package main // two\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{"build", "test"} {
		out = d.answered(map[string]any{"action": action, "operation_id": "run-" + action, "project_root": "./copy/"})
		build, _ := out["build"].(map[string]any)
		purpose := map[string]string{"build": webservice.PurposeArtifact, "test": webservice.PurposeTest}[action]
		if out["service_id"] != d.unit || out["project_root"] != "copy" || build["state"] != webservice.RunSucceeded || build["purpose"] != purpose || build["activate"] != nil || build["service_id"] != nil {
			t.Fatalf("%s: %v", action, out)
		}
		again := d.answered(map[string]any{"action": action, "operation_id": "run-" + action, "project_root": "./copy/"})
		if again["build"].(map[string]any)["build_id"] != build["build_id"] {
			t.Fatalf("%s was run again: %v", action, again)
		}
		one := d.answered(map[string]any{"action": "builds", "build_id": build["build_id"]})
		if one["service_id"] != d.unit || one["build"].(map[string]any)["build_id"] != build["build_id"] {
			t.Fatalf("%v", one)
		}
		output := d.answered(map[string]any{"action": "builds", "build_id": build["build_id"], "step": 1, "limit_bytes": 9})
		if output["service_id"] != d.unit || output["build_id"] != build["build_id"] || output["step"] != 1.0 || output["text"] != "compiling" || output["next_cursor"] != "9" || output["eof"] != false || output["truncated"] != false {
			t.Fatalf("%v", output)
		}
		if _, ok := output["read_hint"]; ok {
			t.Fatal("a build step received the runtime log hint")
		}
		rest := d.answered(map[string]any{"action": "builds", "build_id": build["build_id"], "step": 1, "cursor": "9"})
		if rest["eof"] != true || !strings.HasPrefix(rest["text"].(string), "…") {
			t.Fatalf("%v", rest)
		}
		stopped := d.answered(map[string]any{"action": "cancel_build", "build_id": build["build_id"]})
		if stopped["build"].(map[string]any)["state"] != webservice.RunSucceeded {
			t.Fatalf("%v", stopped)
		}
	}
	status := d.looked(webservice.Request{Action: "status", ServiceID: d.unit})
	if status["service_id"] != d.unit || status["state"] != "ready" || status["service_version"] != labelToday(1) || status["latest_version"] != labelToday(1) || status["generation"] != 1.0 || status["running"] != true || status["last_attempt"].(map[string]any)["state"] != "ready" || len(status["env"].([]any)) != 0 || status["pending_request"] != nil {
		t.Fatalf("%v", status)
	}
	logs := d.looked(webservice.Request{Action: "logs", ServiceID: d.unit})
	if logs["service_id"] != d.unit || logs["generation"] != 1.0 || logs["text"] != "owned-service-output" {
		t.Fatalf("%v", logs)
	}
	open := d.looked(webservice.Request{Action: "open", ServiceID: d.unit, OperationID: "o1"})
	if open["service_id"] != d.unit || open["record_id"] != d.view().ServiceID || open["preview_url"] == nil || open["owner"] != nil {
		t.Fatalf("%v", open)
	}
	builds := d.answered(map[string]any{"action": "builds", "service_id": d.unit})
	if rows, _ := builds["builds"].([]any); builds["service_id"] != d.unit || len(rows) != 3 || rows[0].(map[string]any)["purpose"] != webservice.PurposeTest || rows[0].(map[string]any)["service_id"] != nil {
		t.Fatalf("%v", builds)
	}
	// What the Agent calls the version: one that will not do is refused before
	// anybody is asked.
	if _, text, err := d.call(d.inRun(), map[string]any{"action": "propose", "operation_id": "p0", "project_root": "copy", "message": "two", "service_version": labelToday(1)}); err == nil || !strings.Contains(text, webunit.CodeLabelTaken) || !strings.Contains(text, `"latest":"`+labelToday(1)+`"`) {
		t.Fatalf("%s %v", text, err)
	}
	answered := answerCard(sess, Verdict{Allow: true})
	receipt := d.answered(map[string]any{"action": "propose", "operation_id": "p1", "project_root": "copy", "message": "two", "service_version": strings.TrimPrefix(labelDay(1, 1), "v")})
	if problem := <-answered; problem != "" || receipt["state"] != "accepted" || receipt["service_version"] != labelDay(1, 1) || receipt["based_on"] != labelToday(1) {
		t.Fatalf("%s %v", problem, receipt)
	}
	// The host knows the tests by the source they were of.
	tests, _ := receipt["tests"].(map[string]any)
	if tests["state"] != webservice.RunSucceeded || tests["failed"] != 0.0 {
		t.Fatalf("%v", receipt)
	}
	d.wait("version 2", func(v webunit.View) bool { return v.State == "ready" && v.CurrentVersion == 2 })
	if v := d.view(); v.CurrentVersionLabel != labelDay(1, 1) || v.NextVersionLabel != labelDay(1, 2) {
		t.Fatalf("%+v", v)
	}
	if list := d.answered(map[string]any{"action": "list"}); list["standing_services"].([]any)[0].(map[string]any)["service_version"] != labelDay(1, 1) {
		t.Fatalf("%v", list)
	}
	// A build that puts something into use is among the builds, and ten are
	// listed at most.
	for i := range 12 {
		if err := os.WriteFile(filepath.Join(copied, "main.go"), fmt.Appendf(nil, "package main // %d\n", i), 0o644); err != nil {
			t.Fatal(err)
		}
		d.answered(map[string]any{"action": "build", "operation_id": fmt.Sprintf("more-%d", i), "project_root": "copy"})
	}
	builds = d.answered(map[string]any{"action": "builds", "service_id": d.unit})
	if rows := builds["builds"].([]any); len(rows) != 10 {
		t.Fatalf("%d builds are listed", len(rows))
	}
}

type agentLogRunner struct {
	*webUnitRunner
	pages map[string]webservice.LogPage
}

func (r *agentLogRunner) Logs(_ context.Context, _ webservice.Record, cursor string, _ int) (webservice.LogPage, error) {
	page, ok := r.pages[cursor]
	if !ok {
		return webservice.LogPage{}, fmt.Errorf("unexpected log cursor %q", cursor)
	}
	return page, nil
}

func TestWebUnitAgentLogCursorCanResumeAfterReview(t *testing.T) {
	pages := map[string]webservice.LogPage{
		"":      {Generation: 1, NextCursor: "after", Text: "ready"},
		"after": {Generation: 1, FromCursor: "after", NextCursor: "last", Text: "stopped", EOF: true},
	}
	runner := &agentLogRunner{&webUnitRunner{webServiceHostRunner: &webServiceHostRunner{running: map[string]bool{}}}, pages}
	w := newWebUnitHarnessOn(t, runner)
	id := w.imported(aliceToken, webUnitProject(), true)["id"].(string)
	w.ready(aliceToken, id)
	sess := w.session(w.studioConversationAs(aliceToken, w.agent))
	tool := &tools.WebService{Backend: w.mgr.webServiceBackend(sess)}
	cursor := ""
	for _, want := range []webservice.LogPage{pages[""], pages["after"]} {
		args := map[string]any{"action": "logs", "service_id": id, "cursor": cursor, "generation": 1}
		result, err := tool.Execute(context.Background(), json.RawMessage(studioBody(args)))
		if err != nil {
			t.Fatal(err)
		}
		var got struct {
			webservice.LogPage
			ReadHint string `json:"read_hint"`
		}
		if err := json.Unmarshal([]byte(result.Text), &got); err != nil || got.LogPage != want {
			t.Fatalf("log page = %+v; want %+v (%v)", got.LogPage, want, err)
		}
		if want.EOF != (got.ReadHint == "") {
			t.Fatalf("eof %v, unexpected hint %q", want.EOF, got.ReadHint)
		}
		cursor = got.NextCursor
	}
}

// What is refused is told with what there is to do about it, and nothing of
// where things are.
func TestAnAgentIsToldWhyItWasRefused(t *testing.T) {
	d := newServiceDesk(t, []llm.Response{textTurn("ready")})
	sess := d.session(d.sid)
	d.changed("package main // two\n")
	other := d.imported("another-agent", serviceDeskProject())
	if err := os.MkdirAll(filepath.Join(sess.cwd, "mine"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sess.cwd, "mine", "x.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	reopened := d.answered(map[string]any{"action": "checkout", "operation_id": "a1", "service_id": d.unit, "project_root": "copy"})
	content, err := os.ReadFile(filepath.Join(sess.cwd, "copy", "main.go"))
	if err != nil || reopened["reused"] != true || string(content) != "package main // two\n" {
		t.Fatalf("edited shared checkout: %v %q %v", reopened, content, err)
	}
	untaken := d.imported(d.agent, serviceDeskProject())
	for _, tc := range []struct {
		args map[string]any
		code string
		says []string
	}{
		{map[string]any{"action": "checkout", "operation_id": "a2", "service_id": d.unit, "project_root": "mine"}, webunit.CodeCheckoutConflict, []string{`"reason":"shared-copy"`, `"project_root":"copy"`}},
		{map[string]any{"action": "checkout", "operation_id": "occupied", "service_id": untaken, "project_root": "mine"}, webunit.CodeCheckoutConflict, []string{`"reason":"not-a-copy"`}},
		{map[string]any{"action": "checkout", "operation_id": "a3", "service_id": other}, "NOT_FOUND", nil},
		{map[string]any{"action": "checkout", "operation_id": "a4", "service_id": "wu_nothing"}, "NOT_FOUND", nil},
		{map[string]any{"action": "checkout", "operation_id": "a5", "service_id": d.unit, "service_version": 9}, "NOT_FOUND", nil},
		{map[string]any{"action": "build", "operation_id": "a6", "project_root": "mine"}, webunit.CodeInvalidArgument, []string{"not a working copy"}},
		{map[string]any{"action": "build", "operation_id": "a7", "project_root": "copy", "service_id": other}, webunit.CodeInvalidArgument, nil},
		{map[string]any{"action": "test", "operation_id": "a8", "project_root": "nowhere"}, "INVALID_PROJECT_ROOT", nil},
		{map[string]any{"action": "builds", "service_id": other}, "NOT_FOUND", nil},
		{map[string]any{"action": "builds", "build_id": "bld_00000000000000000000000000000000"}, webservice.CodeBuildNotFound, nil},
		{map[string]any{"action": "cancel_build", "build_id": "bld_00000000000000000000000000000000"}, webservice.CodeBuildNotFound, nil},
	} {
		answer, text, err := d.call(d.inRun(), tc.args)
		if err == nil || !strings.Contains(text, tc.code) {
			t.Errorf("%v: %v %s", tc.args, answer, text)
		}
		for _, says := range tc.says {
			if !strings.Contains(text, says) {
				t.Errorf("%v: does not say %s: %s", tc.args, says, text)
			}
		}
		if strings.Contains(text, sess.cwd) || strings.Contains(text, "/units/") {
			t.Errorf("%v: says where things are: %s", tc.args, text)
		}
	}
	// What is not one of these goes to the conversation's websites as before.
	if answer, text, err := d.call(d.inRun(), map[string]any{"action": "status", "service_id": "ws_nothing"}); err == nil || !strings.Contains(text, "NOT_FOUND") {
		t.Errorf("%v %s", answer, text)
	}
	// What this platform does not run is told with what it does.
	if err := os.WriteFile(filepath.Join(sess.cwd, "copy", "pogo-web.json"), []byte(strings.Replace(serviceDeskProject()["pogo-web.json"], `"1.26"`, `"9.9"`, 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, text, err := d.call(d.inRun(), map[string]any{"action": "propose", "operation_id": "u1", "project_root": "copy", "message": "a newer Go"}); err == nil || !strings.Contains(text, webunit.CodeProfileUnavailable) || !strings.Contains(text, `"versions":["1.26"]`) {
		t.Errorf("%s", text)
	}
	// A manifest that is broken is told with every reason.
	if err := os.WriteFile(filepath.Join(sess.cwd, "copy", "pogo-web.json"), []byte(`{"schema":1,"profile":"no such","start":[],"health":"x"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{"build", "test", "propose"} {
		args := map[string]any{"action": action, "operation_id": "m-" + action, "project_root": "copy"}
		if action == "propose" {
			args["message"] = "broken"
		}
		_, text, err := d.call(d.inRun(), args)
		if err == nil || !strings.Contains(text, webunit.CodeManifestInvalid) || !strings.Contains(text, `"problems"`) {
			t.Errorf("%s: %s", action, text)
		}
	}
	if v := d.view(); v.LatestVersion != 1 {
		t.Fatalf("%+v", v)
	}
	// A store that fails says nothing of itself.
	scope := webservice.Scope{Owner: serviceDeskOwner, Session: d.sid, Workspace: sess.cwd}
	layer := webUnitsForAgent(d.mgr, sess, scope, d.managed.Bind(scope))
	_ = d.host.Close()
	for _, r := range []webservice.Request{{Action: "builds", ServiceID: d.unit}, {Action: "checkout", OperationID: "z1", ServiceID: d.unit}, {Action: "propose", OperationID: "z2", Message: "m", Spec: webservice.Spec{ProjectRoot: "copy"}}, {Action: "status", ServiceID: d.unit}, {Action: "list"}} {
		_, err := layer.Execute(d.inRun(), r)
		var refused *webservice.Error
		if !errors.As(err, &refused) || refused.Code != webunit.CodeUnitsUnavailable || strings.Contains(err.Error(), "sql") || strings.Contains(err.Error(), "/") {
			t.Errorf("%s: %v", r.Action, err)
		}
	}
}

// Whoever waits for a build may stop waiting. The build goes on.
func TestABuildOutlivesWhoeverWaitsForIt(t *testing.T) {
	d := newServiceDesk(t, []llm.Response{textTurn("ready")})
	d.changed("package main // two\n")
	d.runner.holding(true)
	began := time.Now()
	out := d.answered(map[string]any{"action": "build", "operation_id": "b1", "project_root": "copy", "wait_seconds": 1})
	build, _ := out["build"].(map[string]any)
	if took := time.Since(began); took < 900*time.Millisecond || took > 8*time.Second || build["state"] != webservice.RunBuilding {
		t.Fatalf("after %s: %v", took, out)
	}
	ctx, stop := context.WithCancel(d.inRun())
	time.AfterFunc(50*time.Millisecond, stop)
	if answer, text, err := d.call(ctx, map[string]any{"action": "builds", "build_id": build["build_id"], "wait_seconds": 60}); !errors.Is(err, context.Canceled) {
		t.Fatalf("%v %s %v", answer, text, err)
	}
	if one := d.answered(map[string]any{"action": "builds", "build_id": build["build_id"]}); one["build"].(map[string]any)["state"] != webservice.RunBuilding {
		t.Fatalf("%v", one)
	}
	d.runner.holding(false)
	if one := d.answered(map[string]any{"action": "builds", "build_id": build["build_id"], "wait_seconds": 30}); one["build"].(map[string]any)["state"] != webservice.RunSucceeded {
		t.Fatalf("%v", one)
	}
}

// A group's conversation is nobody's account: the services of those in it are
// not there, whichever Agent it is with.
func TestAGroupHasNoStandingServices(t *testing.T) {
	w := newWebUnitHarness(t)
	id := w.imported(aliceToken, webUnitProject(), true)["id"].(string)
	w.ready(aliceToken, id)
	_, sid := w.createRoom(aliceToken, w.agent, "周报", "bob")
	own := w.studioConversationAs(aliceToken, w.agent)
	for _, tc := range []struct {
		sid               string
		eligible, allowed bool
	}{{sid, false, false}, {own, true, true}, {w.studioConversationAs(bobToken, w.agent), true, false}} {
		sess := w.session(tc.sid)
		backend := w.mgr.webServiceBackend(sess)
		if got := backend.(interface{ StandingServices() bool }).StandingServices(); got != tc.eligible {
			t.Errorf("%s: standing services %v", tc.sid, got)
		}
		for _, r := range []webservice.Request{{Action: "checkout", OperationID: "c1", ServiceID: id}, {Action: "builds", ServiceID: id}} {
			scope := webservice.Scope{Owner: sessionResultOwnerKey(sess.owner), Session: sess.ID, Workspace: sess.cwd}
			_, err := webUnitsForAgent(w.mgr, sess, scope, w.managed.Bind(scope)).Execute(context.Background(), r)
			if reached := err == nil; reached != tc.allowed {
				t.Errorf("%s: %s: %v", tc.sid, r.Action, err)
			}
		}
	}
}

// Where there is no store for services, the conversation's backend is what it
// was.
func TestThereIsNoLayerWithoutAStore(t *testing.T) {
	managed := newWebServiceHostManager(t)
	h := newHarness(t, scriptedTurns(textTurn("ok")), func(c *Config) { c.WebServices = managed })
	sess := h.session(h.createSession())
	below := managed.Bind(webservice.Scope{Owner: "x", Session: sess.ID, Workspace: sess.cwd})
	if got := webUnitsForAgent(h.mgr, sess, webservice.Scope{Owner: "x"}, below); got != below {
		t.Fatalf("%T", got)
	}
}

// The requests of a service as its owner reads and decides them.
func TestWebUnitRequestsAreReadAndDecided(t *testing.T) {
	w := newWebUnitHarness(t)
	id := w.imported(aliceToken, webUnitProject(), true)["id"].(string)
	w.ready(aliceToken, id)
	unit := "/api/web-units/" + id
	host := webunit.Of(w.managed)
	sess := w.session(w.studioConversationAs(aliceToken, w.agent))
	work := webunit.Work{Owner: sessionResultOwnerKey(sess.owner), Agent: w.agent, Session: sess.ID, Workspace: sess.cwd}
	n := 0
	propose := func(content, message string) string {
		t.Helper()
		n++
		next := work
		next.Operation = fmt.Sprintf("op-%d", n)
		checkout := next
		checkout.Operation += "-c"
		copy, err := host.Checkout(context.Background(), checkout, id, "", webservice.VersionRef{})
		if err != nil || copy.Reused != (n > 1) {
			t.Fatalf("checkout for proposal %d: %+v %v", n, copy, err)
		}
		folder := copy.Folder
		if err := os.WriteFile(filepath.Join(sess.cwd, folder, "app.py"), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		p, err := host.Propose(context.Background(), next, "", folder, message, "", webunit.Asking{Answered: func() error { return nil }, Ask: func(context.Context, webunit.Card) (webunit.Answer, error) { return webunit.Answer{}, nil }})
		if err != nil {
			t.Fatal(err)
		}
		return p.Request.ID
	}
	if list := w.call(aliceToken, http.MethodGet, unit+"/requests", nil, http.StatusOK); len(list["requests"].([]any)) != 0 {
		t.Fatalf("%v", list)
	}
	nudges := w.nudgesFor(aliceToken)
	first := propose("print('two')\n", "第二版")
	deadline := time.After(5 * time.Second)
	for heard := false; !heard; {
		select {
		case n := <-nudges:
			heard = n.Kind == nudgeWebUnit
		case <-deadline:
			t.Fatal("the account's pages were not nudged")
		}
	}
	if v := w.call(aliceToken, http.MethodGet, unit, nil, http.StatusOK); v["pending_requests"] != 1.0 || v["latest_version"] != 2.0 || v["current_version"] != 1.0 {
		t.Fatalf("%v", v)
	}
	list := w.call(aliceToken, http.MethodGet, unit+"/requests?state=pending", nil, http.StatusOK)["requests"].([]any)
	if len(list) != 1 {
		t.Fatalf("%v", list)
	}
	r := list[0].(map[string]any)
	if r["id"] != first || r["service_version"] != 2.0 || r["based_on"] != 1.0 || r["state"] != "pending" || r["message"] != "第二版" || r["agent"] != w.agent || r["session"] != sess.ID || r["created_by"] != "alice" || r["created_at"] == nil ||
		!reflect.DeepEqual(r["files"], map[string]any{"added": 0.0, "modified": 1.0, "deleted": 0.0}) || !reflect.DeepEqual(r["changes"], []any{map[string]any{"path": "app.py", "status": "modified"}}) || r["current_version"] != 1.0 {
		t.Fatalf("%v", r)
	}
	for _, name := range []string{"tests", "decided_at", "decided_by", "reason", "build_id", "automatic", "owner"} {
		if _, there := r[name]; there {
			t.Errorf("a request that is pending has %q: %v", name, r)
		}
	}
	version := w.call(aliceToken, http.MethodGet, unit+"/versions/2", nil, http.StatusOK)
	if version["source"] != webunit.SourceAgent || version["note"] != "第二版" {
		t.Fatalf("%v", version)
	}
	w.refused(aliceToken, http.MethodGet, unit+"/requests?state=nonsense", "", webunit.CodeInvalidArgument, http.StatusBadRequest)
	w.refused(aliceToken, http.MethodPost, unit+"/requests/wr_nothing/accept", "{}", "NOT_FOUND", http.StatusNotFound)
	w.refused(aliceToken, http.MethodPost, unit+"/requests/"+first+"/decline", `{"reason":"`+strings.Repeat("x", 1001)+`"}`, webunit.CodeInvalidArgument, http.StatusBadRequest)
	w.expect(aliceToken, http.MethodPost, unit+"/requests/"+first+"/decline", `{"why":"x"}`, http.StatusBadRequest)
	answer := w.call(aliceToken, http.MethodPost, unit+"/requests/"+first+"/decline", map[string]any{"reason": " 先不换 "}, http.StatusOK)
	decided := answer["request"].(map[string]any)
	if answer["id"] != id || answer["pending_requests"] != nil && answer["pending_requests"] != 0.0 || decided["state"] != "declined" || decided["reason"] != "先不换" || decided["decided_by"] != "alice" || decided["decided_at"] == nil || decided["build_id"] != nil {
		t.Fatalf("%v", answer)
	}
	for _, what := range []string{"accept", "decline"} {
		if refused := w.refused(aliceToken, http.MethodPost, unit+"/requests/"+first+"/"+what, "", webunit.CodeRequestDecided, http.StatusConflict); refused["details"].(map[string]any)["state"] != "declined" {
			t.Fatalf("%v", refused)
		}
	}
	second := propose("print('three')\n", "第三版")
	answer = w.call(aliceToken, http.MethodPost, unit+"/requests/"+second+"/accept", nil, http.StatusOK)
	decided = answer["request"].(map[string]any)
	if decided["state"] != "accepted" || decided["build_id"] == nil || decided["reason"] != nil || answer["activation"] == nil {
		t.Fatalf("%v", answer)
	}
	if v := w.ready(aliceToken, id); v["current_version"] != 3.0 || v["generation"] != 2.0 {
		t.Fatalf("%v", v)
	}
	if build := w.call(aliceToken, http.MethodGet, unit+"/builds/"+decided["build_id"].(string), nil, http.StatusOK); build["service_version"] != 3.0 || build["state"] != webservice.RunSucceeded {
		t.Fatalf("%v", build)
	}
	list = w.call(aliceToken, http.MethodGet, unit+"/requests", nil, http.StatusOK)["requests"].([]any)
	if len(list) != 2 || list[0].(map[string]any)["id"] != second || list[1].(map[string]any)["id"] != first {
		t.Fatalf("%v", list)
	}
	// Another account does not see them, nor decide them.
	third := propose("print('four')\n", "第四版")
	for _, bearer := range []string{bobToken, w.token} {
		w.refused(bearer, http.MethodGet, unit+"/requests", "", "NOT_FOUND", http.StatusNotFound)
		w.refused(bearer, http.MethodPost, unit+"/requests/"+third+"/accept", "{}", "NOT_FOUND", http.StatusNotFound)
		w.refused(bearer, http.MethodPost, unit+"/requests/"+third+"/decline", "{}", "NOT_FOUND", http.StatusNotFound)
	}
	if v := w.call(aliceToken, http.MethodGet, unit, nil, http.StatusOK); v["current_version"] != 3.0 || v["pending_requests"] != 1.0 {
		t.Fatalf("%v", v)
	}
	// Whether tested versions are let through is the service's setting.
	if c := w.call(aliceToken, http.MethodGet, unit+"/config", nil, http.StatusOK); c["swap_when_tested"] != false {
		t.Fatalf("%v", c)
	}
	w.call(aliceToken, http.MethodPatch, unit+"/config", map[string]any{"swap_when_tested": true}, http.StatusOK)
	if c := w.call(aliceToken, http.MethodGet, unit+"/config", nil, http.StatusOK); c["swap_when_tested"] != true {
		t.Fatalf("%v", c)
	}
	if v := w.ready(aliceToken, id); v["generation"] != 2.0 {
		t.Fatalf("the setting restarted it: %v", v)
	}
	// They go with the service.
	if status, data, _ := w.send(aliceToken, http.MethodDelete, unit, "", nil); status != http.StatusNoContent && status != http.StatusAccepted {
		t.Fatalf("%d %s", status, data)
	}
	waitFor(t, 10*time.Second, func() bool {
		status, _, _ := w.send(aliceToken, http.MethodGet, unit+"/requests", "", nil)
		return status == http.StatusNotFound
	})
}
