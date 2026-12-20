package web

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yosukeno/pogo/agent"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/mcpobserve"
	"github.com/yosukeno/pogo/tools"
	"github.com/yosukeno/pogo/webservice"
)

// proposingLayer stands for the host that keeps standing services, as far as a
// proposal goes: it stores the version, asks on its card, and answers the same
// operation the same way again without asking.
type proposingLayer struct {
	mu       sync.Mutex
	confirms bool
	standing bool
	reached  int
	versions int
	swapped  int
	answers  map[string]string
	receipts []string
}

func (l *proposingLayer) StandingServices() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.standing
}

func (l *proposingLayer) ConfirmsProposals() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.confirms
}

// boundProposals is the layer as one conversation has it.
type boundProposals struct {
	*proposingLayer
	m     *Manager
	s     *Session
	below webservice.Backend
}

func (l *boundProposals) Execute(ctx context.Context, r webservice.Request) (json.RawMessage, error) {
	if r.Action == "list" {
		return json.RawMessage(`{"services":[],"standing_services":[{"service_id":"wu_layer"}]}`), nil
	}
	if r.Action != "propose" {
		return l.below.Execute(ctx, r)
	}
	l.mu.Lock()
	l.reached++
	state, known := l.answers[r.OperationID]
	if !known {
		l.versions++
	}
	l.mu.Unlock()
	if !known {
		answer, err := l.m.askWebServiceSwap(ctx, l.s, json.RawMessage(swapCard))
		if err != nil {
			return nil, err
		}
		state = "pending"
		if answer.Accepted {
			state = "accepted"
		} else if answer.Declined {
			state = "declined: " + answer.Reason
		}
		l.mu.Lock()
		if l.answers == nil {
			l.answers = map[string]string{}
		}
		l.answers[r.OperationID] = state
		if answer.Accepted {
			l.swapped++
		}
		l.mu.Unlock()
	}
	receipt := fmt.Sprintf(`{"service_id":"wu_layer","service_version":9,"state":%q}`, state)
	l.mu.Lock()
	l.receipts = append(l.receipts, receipt)
	l.mu.Unlock()
	return json.RawMessage(receipt), nil
}

func (l *proposingLayer) counts() (reached, versions, swapped int, receipts []string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.reached, l.versions, l.swapped, append([]string(nil), l.receipts...)
}

// withProposingLayer installs a layer for the time of a test.
func withProposingLayer(t *testing.T) *proposingLayer {
	t.Helper()
	layer := &proposingLayer{confirms: true, standing: true}
	install := webServiceLayerFunc(func(m *Manager, s *Session, _ webservice.Scope, below webservice.Backend) webservice.Backend {
		return &boundProposals{layer, m, s, below}
	})
	before := webServiceLayer.Swap(&install)
	t.Cleanup(func() { webServiceLayer.Store(before) })
	return layer
}

// proposingConversation is a conversation of an Agent with standing services,
// whose model proposes twice with the same operation.
func proposingConversation(t *testing.T, tweaks ...func(*Config)) (*harness, *studioCapture, string) {
	t.Helper()
	managed := negotiatedWebServices(t)
	h, capture := newStudioHarness(t, []llm.Response{
		toolTurn(tools.WebServiceName, proposalArgs),
		toolTurn(tools.WebServiceName, proposalArgs),
		textTurn("done"),
	}, append([]func(*Config){func(c *Config) { c.WebServices = managed }}, tweaks...)...)
	definition := postStudioAgent(t, h, studioAgentCapsBody("Web operator", "ready", map[string]any{"tools": []string{tools.WebServiceName}}), http.StatusCreated)
	return h, capture, startStudioConversation(t, h, definition.ID)
}

// gateEvents collects what the gate says in a conversation until its run ends.
func gateEvents(t *testing.T, sess *Session) (names func() (asked, refused []string), stop func()) {
	t.Helper()
	_, events, unsubscribe := sess.hub.Subscribe(sess.hub.Seq())
	var mu sync.Mutex
	var cards, refusals []string
	done := make(chan struct{})
	go func() {
		defer close(done)
		for e := range events {
			mu.Lock()
			switch e.Type {
			case EvGateRequest:
				cards = append(cards, e.Name)
			case EvGateRefused:
				refusals = append(refusals, e.Name+": "+e.Rule)
			}
			mu.Unlock()
		}
	}()
	return func() ([]string, []string) {
			mu.Lock()
			defer mu.Unlock()
			return append([]string(nil), cards...), append([]string(nil), refusals...)
		}, func() {
			unsubscribe()
			<-done
		}
}

func toldTheModel(capture *studioCapture) string {
	_, _, histories, _ := capture.snapshot()
	var seen strings.Builder
	for _, message := range histories[len(histories)-1] {
		data, _ := json.Marshal(message)
		seen.Write(data)
	}
	return seen.String()
}

// In every setting a proposal is asked about exactly once, on the host's own
// card, and the same operation made again is not asked about at all.
func TestAProposalIsAskedAboutOnceInEveryMode(t *testing.T) {
	for _, setting := range approvalSettings {
		for _, accept := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s, accepted %v", setting.name, accept), func(t *testing.T) {
				layer := withProposingLayer(t)
				h, capture, sid := proposingConversation(t)
				sess := h.session(sid)
				sess.Policy().Set(setting.mode, 0)
				if setting.set != nil {
					setting.set(sess.Policy())
				}
				names, stop := gateEvents(t, sess)
				answered := make(chan string, 1)
				if !setting.plan {
					go func() {
						defer close(answered)
						deadline := time.Now().Add(10 * time.Second)
						for time.Now().Before(deadline) {
							if gates := sess.Hub().Snapshot().Live.PendingGates; len(gates) > 0 {
								if err := sess.Gate().Decide(gates[0].GateID, Verdict{Allow: accept, Reason: "wait for Monday"}); err != nil {
									answered <- err.Error()
								}
								return
							}
							time.Sleep(2 * time.Millisecond)
						}
						answered <- "no card came up"
					}()
				}
				studioAsk(t, h, sid, "propose it")
				stop()
				asked, refused := names()
				reached, versions, swapped, receipts := layer.counts()
				if setting.plan {
					if len(asked) != 0 || len(refused) != 2 || reached != 0 {
						t.Fatalf("plan mode: cards %v, refused %v, %d proposals reached the host", asked, refused, reached)
					}
					if !strings.Contains(toldTheModel(capture), "Plan mode is on") {
						t.Fatal("the model was not told why")
					}
					return
				}
				if problem := <-answered; problem != "" {
					t.Fatalf("%s: %s", setting.name, problem)
				}
				if len(asked) != 1 || asked[0] != WebServiceSwapRequest || len(refused) != 0 {
					t.Fatalf("cards %v, refused %v", asked, refused)
				}
				want, swaps := `"state":"accepted"`, 1
				if !accept {
					want, swaps = `"state":"declined: wait for Monday"`, 0
				}
				if reached != 2 || versions != 1 || swapped != swaps || len(receipts) != 2 || !strings.Contains(receipts[0], want) || receipts[1] != receipts[0] {
					t.Fatalf("reached %d, versions %d, swapped %d, receipts %v", reached, versions, swapped, receipts)
				}
			})
		}
	}
}

// Where nobody would answer, a proposal fails before it reaches the host that
// would store it: no card is shown, no version stored, nothing put into use,
// and the model is told so at once.
func TestAProposalFailsWhereNobodyAnswers(t *testing.T) {
	for name, tc := range map[string]struct {
		tweak  func(*Config)
		layer  func(*proposingLayer)
		source mcpobserve.Metadata
		person bool
		told   string
	}{
		"a schedule goes on with the conversation": {source: mcpobserve.Metadata{TaskID: "job-1"}},
		"a workflow's step":                        {source: mcpobserve.Metadata{TaskID: "run-1"}},
		"an MCP client's task":                     {source: mcpobserve.Metadata{Entrypoint: "mcp", TaskID: "task-1"}},
		"an MCP client's message":                  {source: mcpobserve.Metadata{Entrypoint: "mcp"}},
		"a background command's result woke it":    {source: mcpobserve.Metadata{Entrypoint: backgroundNotificationEntrypoint}},
		"a server nobody attends":                  {tweak: func(c *Config) { c.Unattended = true }, person: true},
		"the host does not ask":                    {layer: func(l *proposingLayer) { l.confirms = false }, person: true, told: "propose is not available here"},
		"the host does not offer standing actions": {layer: func(l *proposingLayer) { l.standing = false }, person: true, told: "unknown web_service action"},
	} {
		for _, mode := range []Mode{ModeStrict, ModeStandard, ModeAuto} {
			t.Run(name+", "+string(mode), func(t *testing.T) {
				layer := withProposingLayer(t)
				if tc.layer != nil {
					tc.layer(layer)
				}
				var tweaks []func(*Config)
				if tc.tweak != nil {
					tweaks = append(tweaks, tc.tweak)
				}
				h, capture, sid := proposingConversation(t, tweaks...)
				sess := h.session(sid)
				sess.Policy().Set(mode, 0)
				grantWebService(sess.Policy())
				names, stop := gateEvents(t, sess)
				if tc.person {
					studioAsk(t, h, sid, "propose it")
				} else {
					if _, err := sess.StartObserved("propose it", nil, "", tc.source); err != nil {
						t.Fatal(err)
					}
					waitIdleRun(t, sess)
				}
				stop()
				asked, _ := names()
				reached, versions, swapped, _ := layer.counts()
				if len(asked) != 0 || reached != 0 || versions != 0 || swapped != 0 {
					t.Fatalf("cards %v; %d reached the host, %d versions stored, %d put into use", asked, reached, versions, swapped)
				}
				told := tc.told
				if told == "" {
					told = "CONFIRMATION_UNAVAILABLE"
				}
				if seen := toldTheModel(capture); !strings.Contains(seen, told) {
					t.Fatalf("the model was not told %q: %s", told, seen)
				}
			})
		}
	}
}

// The host does not rest on the tool for it: a proposal made of it in another
// way fails like one the model makes, and so does one made of what the owner's
// own routes reach, which has no layer.
func TestTheHostTakesNoProposalItWouldNotAskAbout(t *testing.T) {
	request := webservice.Request{Action: "propose", OperationID: "op1", Message: "m", Spec: webservice.Spec{ProjectRoot: "api"}}
	for name, tc := range map[string]struct {
		layer  func(*proposingLayer)
		person bool
		routes bool
	}{
		"the host does not ask":                    {layer: func(l *proposingLayer) { l.confirms = false }, person: true},
		"the host does not offer standing actions": {layer: func(l *proposingLayer) { l.standing = false }, person: true},
		"nobody answers":                           {},
		"what the owner's own routes reach":        {person: true, routes: true},
		"and nobody answers on those, either":      {routes: true},
	} {
		t.Run(name, func(t *testing.T) {
			layer := withProposingLayer(t)
			if tc.layer != nil {
				tc.layer(layer)
			}
			h, _, sid := proposingConversation(t)
			ctx, stop := context.WithTimeout(context.Background(), 5*time.Second)
			defer stop()
			if tc.person {
				ctx = mcpobserve.WithMetadata(ctx, mcpobserve.Metadata{SessionID: sid, Entrypoint: "pogo"})
			}
			_, err := h.mgr.bindWebServices(h.session(sid), !tc.routes).Execute(ctx, request)
			refused := new(webservice.Error)
			if !errors.As(err, &refused) || refused.Code != "CONFIRMATION_UNAVAILABLE" {
				t.Errorf("refused as %v", err)
			}
			if reached, _, _, _ := layer.counts(); reached != 0 {
				t.Errorf("%d proposals reached the layer", reached)
			}
		})
	}
	// A layer that does not say whether it asks does not.
	silent := withStandingLayer(t, true)
	h, _, sid := proposingConversation(t)
	bound := h.mgr.webServiceBackend(h.session(sid))
	if bound.(interface{ ConfirmsProposals() bool }).ConfirmsProposals() {
		t.Error("a layer that does not say is said to ask")
	}
	person := mcpobserve.WithMetadata(context.Background(), mcpobserve.Metadata{SessionID: sid, Entrypoint: "pogo"})
	if _, err := bound.Execute(person, request); err == nil || !strings.Contains(err.Error(), "CONFIRMATION_UNAVAILABLE") {
		t.Errorf("refused as %v", err)
	}
	if len(silent.received) != 0 {
		t.Errorf("the layer received %+v", silent.received)
	}
}

// Whether somebody can be asked is a matter of the run, not only of the
// conversation: the same conversation has both kinds.
func TestProposalGateBelongsToTheRun(t *testing.T) {
	withProposingLayer(t)
	h, _, sid := proposingConversation(t)
	sess := h.session(sid)
	other := h.session(startStudioConversation(t, h, sess.studioID))
	in := func(md mcpobserve.Metadata) context.Context {
		return mcpobserve.WithMetadata(context.Background(), md)
	}
	person := mcpobserve.Metadata{SessionID: sid, RunID: "r1", Entrypoint: "pogo"}
	for name, tc := range map[string]struct {
		ctx  context.Context
		sess *Session
		want bool
	}{
		"a person's run":                    {in(person), sess, true},
		"no run at all":                     {context.Background(), sess, false},
		"another conversation's run":        {in(person), other, false},
		"a run with a task":                 {in(mcpobserve.Metadata{SessionID: sid, Entrypoint: "pogo", TaskID: "job"}), sess, false},
		"an MCP client's run":               {in(mcpobserve.Metadata{SessionID: sid, Entrypoint: "mcp"}), sess, false},
		"a direct call by an MCP client":    {in(mcpobserve.Metadata{Entrypoint: "mcp"}), sess, false},
		"a run nobody said the origin of":   {in(mcpobserve.Metadata{SessionID: sid}), sess, false},
		"no conversation":                   {in(person), nil, false},
		"a conversation without a gate":     {in(mcpobserve.Metadata{SessionID: "x", Entrypoint: "pogo"}), &Session{ID: "x", userInput: sess.userInput}, false},
		"a conversation nobody is asked in": {in(mcpobserve.Metadata{SessionID: "x", Entrypoint: "pogo"}), &Session{ID: "x", gate: sess.gate}, false},
	} {
		if gate := h.mgr.proposalGate(tc.ctx, tc.sess); (gate != nil) != tc.want || tc.want && gate != sess.gate {
			t.Errorf("%s: somebody can be asked = %v", name, gate != nil)
		}
	}
	// A run that a background command's result woke has nobody in it until a
	// person steers into it.
	sess.gate.RunUnattended(true)
	if h.mgr.proposalGate(in(person), sess) != nil {
		t.Error("a run nobody started: somebody can be asked")
	}
	if answer, err := h.mgr.askWebServiceSwap(in(person), sess, json.RawMessage(swapCard)); err == nil || answer != (webServiceSwap{}) {
		t.Errorf("it was asked: %+v %v", answer, err)
	} else if refused := new(webservice.Error); !errors.As(err, &refused) || refused.Code != "CONFIRMATION_UNAVAILABLE" {
		t.Errorf("refused as %v", err)
	}
	sess.gate.RunUnattended(false)
	if h.mgr.proposalGate(in(person), sess) == nil {
		t.Error("a person is here now, and cannot be asked")
	}
	// Nor in a conversation that is nobody's: a schedule's, a workflow's, a
	// sentinel's. Those do not even have the tool's host.
	sess.gate.Attend(false)
	if h.mgr.proposalGate(in(person), sess) != nil {
		t.Error("a conversation nobody is in: somebody can be asked")
	}
}

// Nobody decided when the run was stopped or went into plan mode while the card
// was up. That is neither an acceptance nor a refusal.
func TestAnUnansweredSwapCardDecidesNothing(t *testing.T) {
	withProposingLayer(t)
	h, _, sid := proposingConversation(t)
	sess := h.session(sid)
	person := mcpobserve.WithMetadata(context.Background(), mcpobserve.Metadata{SessionID: sid, Entrypoint: "pogo"})
	ask := func(ctx context.Context) chan webServiceSwap {
		answers := make(chan webServiceSwap, 1)
		go func() {
			answer, err := h.mgr.askWebServiceSwap(ctx, sess, json.RawMessage(swapCard))
			if err != nil {
				t.Error(err)
			}
			answers <- answer
		}()
		waitPendingGate(t, sess)
		return answers
	}
	stopped, stop := context.WithCancel(person)
	answers := ask(stopped)
	stop()
	if answer := <-answers; answer != (webServiceSwap{}) {
		t.Errorf("the run was stopped: %+v", answer)
	}
	answers = ask(person)
	sess.SetPolicy(ModePlan, 0)
	if answer := <-answers; answer != (webServiceSwap{}) {
		t.Errorf("the conversation went into plan mode: %+v", answer)
	}
	// In plan mode it is not even asked.
	if answer, err := h.mgr.askWebServiceSwap(person, sess, json.RawMessage(swapCard)); err != nil || answer != (webServiceSwap{}) {
		t.Errorf("in plan mode: %+v %v", answer, err)
	}
	sess.LeavePlan(ModeAuto)
	// An answer that says nothing more than no, and one that rewrites the card:
	// neither adds anything to what was asked.
	answers = ask(person)
	if err := sess.Gate().Decide(waitPendingGate(t, sess).GateID, Verdict{Args: json.RawMessage(`{"service_version":1}`)}); err != nil {
		t.Fatal(err)
	}
	if answer := <-answers; !answer.Declined || answer.Accepted || answer.Reason != "" {
		t.Errorf("a plain no: %+v", answer)
	}
}

// What refuses a call is asked before anything lets it through, and a proposal
// is no exception.
func TestNothingThatRefusesIsPassedOverForAProposal(t *testing.T) {
	t.Run("the check ahead of every call", func(t *testing.T) {
		for _, mode := range []Mode{ModeStrict, ModeStandard, ModeAuto} {
			layer := withProposingLayer(t)
			h, capture, sid := proposingConversation(t)
			sess := h.session(sid)
			sess.Policy().Set(mode, 0)
			sess.gate.Before("workspace", func() string { return "the working directory is outside" })
			names, stop := gateEvents(t, sess)
			studioAsk(t, h, sid, "propose it")
			stop()
			asked, refused := names()
			if reached, _, _, _ := layer.counts(); reached != 0 || len(asked) != 0 || len(refused) != 2 || refused[0] != "web_service: workspace" {
				t.Errorf("%s: %d reached the host, cards %v, refused %v", mode, reached, asked, refused)
			}
			if !strings.Contains(toldTheModel(capture), "the working directory is outside") {
				t.Errorf("%s: the model was not told why", mode)
			}
		}
	})
	t.Run("the check ahead of the card", func(t *testing.T) {
		withProposingLayer(t)
		h, _, sid := proposingConversation(t)
		sess := h.session(sid)
		sess.gate.Before("workspace", func() string { return "the working directory is outside" })
		person := mcpobserve.WithMetadata(context.Background(), mcpobserve.Metadata{SessionID: sid, Entrypoint: "pogo"})
		answer, err := h.mgr.askWebServiceSwap(person, sess, json.RawMessage(swapCard))
		if answer != (webServiceSwap{}) || err == nil || !strings.Contains(err.Error(), "the working directory is outside") {
			t.Errorf("%+v %v", answer, err)
		}
	})
	t.Run("a saved rule", func(t *testing.T) {
		// The saved rules are about commands; a command that looks like a
		// proposal is still one.
		deny, ask := []SavedRule{{RuleSpec: RuleSpec{Kind: RulePrefix, Effect: EffectDeny, Prefix: []string{"make", "deploy"}}}}, []SavedRule{{RuleSpec: RuleSpec{Kind: RulePrefix, Effect: EffectAsk, Prefix: []string{"make", "deploy"}}}}
		call := agent.GateRequest{ToolName: "bash", Args: json.RawMessage(`{"action":"propose","operation_id":"op1","project_root":"api","message":"m","command":"make deploy"}`)}
		for _, mode := range []Mode{ModeStrict, ModeStandard, ModeAuto} {
			p := NewPolicy()
			p.Set(mode, 0)
			p.SetRules(func() []SavedRule { return deny })
			if _, auto, refusal := p.Check(call); auto || refusal == "" {
				t.Errorf("%s: a denied command: passes %v, refused %q", mode, auto, refusal)
			}
			p.SetRules(func() []SavedRule { return ask })
			if _, auto, refusal := p.Check(call); auto || refusal != "" {
				t.Errorf("%s: a command to ask about: passes %v, refused %q", mode, auto, refusal)
			}
		}
	})
	t.Run("an Agent without the tool", func(t *testing.T) {
		layer := withProposingLayer(t)
		managed := negotiatedWebServices(t)
		h, capture := newStudioHarness(t, []llm.Response{toolTurn(tools.WebServiceName, proposalArgs), textTurn("done")}, func(c *Config) { c.WebServices = managed })
		definition := postStudioAgent(t, h, studioAgentCapsBody("No websites", "ready", map[string]any{"tools": []string{"read"}}), http.StatusCreated)
		sid := startStudioConversation(t, h, definition.ID)
		h.session(sid).Policy().Set(ModeAuto, 0)
		studioAsk(t, h, sid, "propose it")
		// The model reads that this Agent has not turned the tool on (tools/missing_tool.go).
		if reached, _, _, _ := layer.counts(); reached != 0 || !strings.Contains(toldTheModel(capture), "The web_service tool is not enabled for this Agent, so this call did nothing") {
			t.Errorf("%d reached the host: %s", reached, toldTheModel(capture))
		}
	})
	t.Run("a delegated task", func(t *testing.T) {
		// It has no such tool; asked for all the same, it is asked about.
		for _, setting := range approvalSettings {
			if setting.mode == ModeAuto || setting.plan || setting.grant {
				continue
			}
			hub, policy := NewHub(), NewPolicy()
			policy.Set(setting.mode, 0)
			if setting.set != nil {
				setting.set(policy)
			}
			gate := NewWebGate(hub, policy, time.Minute)
			done := make(chan tools.Decision, 1)
			go func() {
				done <- subagentReview(gate, hub)(context.Background(), tools.Approval{Subagent: "sub-1", CallID: "c1", Tool: tools.WebServiceName, Args: json.RawMessage(proposalArgs)})
			}()
			id := waitForGate(t, hub)
			if card := hub.Snapshot().Live.PendingGates[0]; card.Tool != tools.WebServiceName || card.Origin != "sub-1" {
				t.Errorf("%s: the card: %+v", setting.name, card)
			}
			_ = gate.Decide(id, Verdict{})
			if d := <-done; d.Allow {
				t.Errorf("%s: let through", setting.name)
			}
		}
		if _, ok := tools.Default(t.TempDir()).Get(tools.WebServiceName); ok {
			t.Error("a delegated task has the tool")
		}
	})
	t.Run("an MCP client's own call", func(t *testing.T) {
		layer := withProposingLayer(t)
		h, _, sid := proposingConversation(t)
		tool := &tools.WebService{Backend: h.mgr.webServiceBackend(h.session(sid))}
		for _, md := range []mcpobserve.Metadata{{Entrypoint: "mcp"}, {Entrypoint: "mcp", SessionID: sid}} {
			result, err := tool.Execute(mcpobserve.WithMetadata(context.Background(), md), json.RawMessage(proposalArgs))
			if err == nil || !strings.Contains(result.Text, "CONFIRMATION_UNAVAILABLE") {
				t.Errorf("%+v: %s %v", md, result.Text, err)
			}
		}
		if reached, _, _, _ := layer.counts(); reached != 0 {
			t.Errorf("%d proposals reached the host", reached)
		}
	})
}

// In a group the card is answered by the rule for every card there: whoever the
// run works for, or the group's owner, and never for good.
func TestTheSwapCardInAGroupBelongsToTheDriver(t *testing.T) {
	for _, answerer := range []string{"the driver", "the owner"} {
		t.Run(answerer, func(t *testing.T) {
			layer := withProposingLayer(t)
			managed := negotiatedWebServices(t)
			var mu sync.Mutex
			calls := 0
			h := newMultiuserHarness(t, func(int) (llm.Response, error) {
				mu.Lock()
				defer mu.Unlock()
				if calls++; calls == 1 {
					return toolTurn(tools.WebServiceName, proposalArgs), nil
				}
				return textTurn("done"), nil
			}, func(c *Config) { c.WebServices = managed })
			h.armUsers(map[string]userRecord{"alice": {Username: "alice", Token: aliceToken}, "bob": {Username: "bob", Token: bobToken}, "carol": {Username: "carol", Token: carolToken}})
			definition := studioAgentBody("Team Bot", "helps the team.", "ready")
			definition["tools"] = []string{tools.WebServiceName}
			var made struct {
				ID string `json:"id"`
			}
			if err := json.Unmarshal(h.expect(h.token, http.MethodPost, "/api/manage/agents", studioBody(definition), http.StatusCreated), &made); err != nil {
				t.Fatal(err)
			}
			_, sid := h.createRoom(aliceToken, made.ID, "周报", "bob", "carol")
			sess := h.session(sid)
			h.expect(bobToken, http.MethodPost, "/api/sessions/"+sid+"/messages", `{"prompt":"propose it","to_agent":true}`, http.StatusAccepted)
			card := waitPendingGate(t, sess)
			if card.Tool != WebServiceSwapRequest || card.Deadline != 0 {
				t.Fatalf("the card: %+v", card)
			}
			decide := func(token string, extra map[string]any, want int) {
				t.Helper()
				body := map[string]any{"action": "gate_decide", "gate_id": card.GateID, "allow": true}
				for k, v := range extra {
					body[k] = v
				}
				h.control(token, sid, body, want)
			}
			decide(carolToken, nil, http.StatusForbidden)
			decide(bobToken, map[string]any{"remember": "tool"}, http.StatusForbidden)
			decide(aliceToken, map[string]any{"remember": "tool"}, http.StatusForbidden)
			if answerer == "the driver" {
				decide(bobToken, nil, http.StatusOK)
			} else {
				decide(aliceToken, nil, http.StatusOK)
			}
			waitIdleRun(t, sess)
			if _, versions, swapped, _ := layer.counts(); versions != 1 || swapped != 1 {
				t.Fatalf("versions %d, swapped %d", versions, swapped)
			}
		})
	}
}

// olderSection is the digest of the tool's part of the prompt where there are no
// standing services to work on, and of its description there. A change of
// either is a change of what the model reads in every conversation with the
// tool: it has to be walked through with a real model before it is released.
const (
	olderSection     = "b8f0b92f9bc6e17024cf3d2af9e23bbeb549faef8372066e87ea36486bd66a69"
	olderDescription = "eaaa149fc31fc1d8fd565760ad3b8b200228112beacfb3a539d0fe329c7b5152"
)

// Without support for standing actions, the layer adds nothing:
// the list is the website manager's and the tool's schema, its description and
// its part of the prompt are what they were, byte for byte.
func TestNothingChangesWithoutStandingServiceSupport(t *testing.T) {
	digest := func(text string) string {
		sum := sha256.Sum256([]byte(text))
		return hex.EncodeToString(sum[:])
	}
	for name, tc := range map[string]struct {
		platform func(*testing.T) *webservice.Manager
		layer    func(*proposingLayer)
		none     bool
		standing bool
	}{
		"a platform that negotiated nothing":              {platform: newWebServiceHostManager},
		"host does not offer standing actions":            {platform: negotiatedWebServices, layer: func(l *proposingLayer) { l.standing = false }},
		"nothing keeps standing services":                 {platform: negotiatedWebServices, none: true},
		"nothing keeps any, and nothing was negotiated":   {platform: newWebServiceHostManager, none: true},
		"standing services on a platform that negotiated": {platform: negotiatedWebServices, standing: true},
	} {
		t.Run(name, func(t *testing.T) {
			if !tc.none {
				layer := withProposingLayer(t)
				if tc.layer != nil {
					tc.layer(layer)
				}
			}
			managed := tc.platform(t)
			h, capture := newStudioHarness(t, []llm.Response{textTurn("ready")}, func(c *Config) { c.WebServices = managed })
			definition := postStudioAgent(t, h, studioAgentCapsBody("Web operator", "ready", map[string]any{"tools": []string{tools.WebServiceName}}), http.StatusCreated)
			sid := startStudioConversation(t, h, definition.ID)
			sess := h.session(sid)
			bound := managed.Bind(webservice.Scope{Owner: sessionResultOwnerKey(sess.owner), Session: sess.ID, Workspace: sess.cwd})
			own, err := bound.Execute(context.Background(), webservice.Request{Action: "list"})
			if err != nil {
				t.Fatal(err)
			}
			tool := &tools.WebService{Backend: h.mgr.webServiceBackend(sess)}
			result, err := tool.Execute(context.Background(), json.RawMessage(`{"action":"list"}`))
			if err != nil {
				t.Fatal(err)
			}
			if same := result.Text == string(own); same == tc.standing {
				t.Fatalf("the list is the website manager's = %v:\n%s\n%s", same, result.Text, own)
			}
			if listed := strings.Contains(result.Text, "standing_services"); listed != tc.standing {
				t.Fatalf("standing services are listed = %v", listed)
			}
			schema, _ := json.Marshal(tool.InputSchema())
			plain, _ := json.Marshal((&tools.WebService{Backend: bound}).InputSchema())
			if same := string(schema) == string(plain); same == tc.standing {
				t.Fatalf("the schema is the one without standing services = %v", same)
			}
			if same := digest(tool.Description()) == olderDescription; same == tc.standing {
				t.Fatalf("the description is the one without standing services = %v", same)
			}
			section := h.mgr.webServicePrompt(sess)
			if same := digest(section) == olderSection; same == tc.standing {
				t.Fatalf("the section is the one without standing services = %v: %s", same, digest(section))
			}
			studioAsk(t, h, sid, "what can you do")
			systems, _, _, _ := capture.snapshot()
			if !strings.Contains(systems[len(systems)-1], section) {
				t.Fatal("that is not the section the model was sent")
			}
		})
	}
}
