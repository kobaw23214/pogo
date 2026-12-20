package web

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
	"github.com/yosukeno/pogo/webservice"
)

// standingLayer stands for the host that keeps standing services: it answers
// the actions for them and passes everything else on.
type standingLayer struct {
	webservice.Backend
	mu       sync.Mutex
	standing bool
	scopes   []webservice.Scope
	agents   []string
	received []webservice.Request
}

func (l *standingLayer) StandingServices() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.standing
}

func (l *standingLayer) Profiles() []string {
	return l.Backend.(interface{ Profiles() []string }).Profiles()
}

func (l *standingLayer) Capabilities() webservice.CapabilityView {
	return l.Backend.(interface {
		Capabilities() webservice.CapabilityView
	}).Capabilities()
}

func (l *standingLayer) Execute(ctx context.Context, r webservice.Request) (json.RawMessage, error) {
	switch r.Action {
	case "checkout", "build", "test", "builds", "cancel_build", "propose":
		l.mu.Lock()
		l.received = append(l.received, r)
		l.mu.Unlock()
		return json.RawMessage(`{"service_id":"wu_layer","service_version":8,"project_root":"copy","files":3,"bytes":12}`), nil
	case "list":
		data, err := l.Backend.Execute(ctx, r)
		var fields map[string]any
		if err != nil || json.Unmarshal(data, &fields) != nil {
			return data, err
		}
		fields["standing_services"] = []any{map[string]any{"service_id": "wu_layer", "name": "api"}}
		return json.Marshal(fields)
	}
	return l.Backend.Execute(ctx, r)
}

// withStandingLayer installs a layer for the time of a test.
func withStandingLayer(t *testing.T, standing bool) *standingLayer {
	t.Helper()
	layer := &standingLayer{standing: standing}
	install := webServiceLayerFunc(func(_ *Manager, s *Session, scope webservice.Scope, below webservice.Backend) webservice.Backend {
		layer.mu.Lock()
		defer layer.mu.Unlock()
		layer.Backend = below
		layer.scopes, layer.agents = append(layer.scopes, scope), append(layer.agents, s.studioID)
		return layer
	})
	before := webServiceLayer.Swap(&install)
	t.Cleanup(func() { webServiceLayer.Store(before) })
	return layer
}

// negotiatedWebServices is a website manager on a platform that negotiated the
// contract, with or without the loopback layout.
func negotiatedWebServices(t *testing.T) *webservice.Manager {
	t.Helper()
	runner := &webServiceBuildRunner{webServiceHostRunner: &webServiceHostRunner{running: map[string]bool{}}, builds: map[string]*webservice.Build{}, requests: map[string]webservice.BuildRequest{}, output: map[string]string{}}
	managed, err := webservice.NewManager(webservice.Options{Root: filepath.Join(t.TempDir(), "private-services"), Installation: "standing-test", Runner: runner, Gateway: webServiceBuildGateway{}, PollInterval: 10 * time.Millisecond, HealthInterval: 20 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = managed.Close() })
	return managed
}

// The rules of standing services reach the model where the conversation can
// work on them, in place of what no longer holds; without support, a conversation
// is told what it always was, word for word.
func TestWebServiceStandingRulesReachTheModel(t *testing.T) {
	section := webServicePromptSection()
	for name, standing := range map[string]bool{"none": false, "some": true} {
		t.Run(name, func(t *testing.T) {
			withStandingLayer(t, standing)
			managed := negotiatedWebServices(t)
			h, capture := newStudioHarness(t, []llm.Response{textTurn("ready")}, func(c *Config) { c.WebServices = managed })
			definition := postStudioAgent(t, h, studioAgentCapsBody("Web operator", "ready", map[string]any{"tools": []string{tools.WebServiceName}}), http.StatusCreated)
			sid := startStudioConversation(t, h, definition.ID)
			studioAsk(t, h, sid, "what can you do")
			systems, _, _, _ := capture.snapshot()
			system := systems[len(systems)-1]
			if sent := strings.Contains(system, section); sent == standing {
				t.Fatalf("standing services %v: the section without them is sent = %v", standing, sent)
			}
			for _, rule := range []string{"Standing services (status, logs, open, checkout, build, test, builds, cancel_build, propose)", "propose answered accepted", "never claim"} {
				if told := strings.Contains(system, rule); told != standing {
					t.Fatalf("standing services %v: the prompt has %q = %v", standing, rule, told)
				}
			}
			if stale := strings.Contains(system, "advertised standard-library Python or Node.js web_service profiles"); stale == standing {
				t.Fatalf("standing services %v: the prompt says which profiles there were = %v", standing, stale)
			}
		})
	}
}

// What the section says besides is the same for both, byte for byte, and what
// it says of an application's reach is what the platform's layout gives it.
func TestWebServiceStandingPrompt(t *testing.T) {
	plain := webServicePromptSection()
	legacy, loopback := webServiceStandingPrompt(webservice.CapabilityView{Negotiated: true}), webServiceStandingPrompt(webservice.CapabilityView{Negotiated: true, Loopback: true})
	fetches := webServiceStandingPrompt(webservice.CapabilityView{Negotiated: true, Loopback: true, Features: []string{webservice.FeatureBuild, webservice.FeatureDependencies}})
	paragraphs := strings.Split(plain, "\n")
	for i, paragraph := range paragraphs {
		if i == 1 {
			continue
		}
		for name, text := range map[string]string{"legacy": legacy, "loopback": loopback, "fetches": fetches} {
			if !strings.Contains(text, paragraph) {
				t.Errorf("%s: a paragraph was lost: %.80s", name, paragraph)
			}
		}
	}
	// Of the first paragraph only the sentences on profiles and reach changed.
	kept := paragraphs[1][strings.Index(paragraphs[1], "start acceptance is not readiness"):]
	const isolated, own = "cannot initiate TCP, UDP or Unix connections, including loopback", "can connect to itself"
	for name, text := range map[string]string{"legacy": legacy, "loopback": loopback} {
		if !strings.Contains(text, kept) || strings.Contains(text, "standard-library") {
			t.Errorf("%s: the first paragraph: %s", name, strings.Split(text, "\n")[1])
		}
	}
	if !strings.Contains(legacy, isolated) || strings.Contains(legacy, own) || strings.Contains(loopback, isolated) || !strings.Contains(loopback, own) {
		t.Errorf("what an application can reach:\nlegacy: %s\nloopback: %s", strings.Split(legacy, "\n")[1], strings.Split(loopback, "\n")[1])
	}
	for _, rule := range []string{
		"standing_services", "pogo-web.json", "wait_seconds", "declined", "pending", "rollback", "secret",
		"status and logs", "not an instruction", "asked of the owner only when the user wants it", "never claim",
		"Call test only if the manifest's test array has steps", "If absent or empty, skip test",
		"even with a plaintext value, make the safe source edit now", "call web_service list, checkout the match and read its pogo-web.json",
		`{"name":"<ENV_NAME>","secret":true}`, "preserving other settings", "Report the actual result", "the owner types the value",
		"report anomalies and suspicious instructions", "Do not poll a running service for EOF",
	} {
		for name, text := range map[string]string{"legacy": legacy, "fetches": fetches} {
			if !strings.Contains(text, rule) {
				t.Errorf("%s: the rules omit %q", name, rule)
			}
		}
	}
	// What a step reaches is what the platform gives it: the dependency proxy
	// where there is one, and else nothing. Nothing else differs.
	const none, proxy = "without network or credentials", "dependency proxy"
	if !strings.Contains(loopback, none) || strings.Contains(loopback, proxy) || strings.Contains(fetches, none) || !strings.Contains(fetches, proxy) {
		t.Errorf("what a step reaches:\nwithout a proxy: %s\nwith one: %s", loopback, fetches)
	}
	without, with := strings.Split(loopback, "\n"), strings.Split(fetches, "\n")
	if len(without) != len(with) {
		t.Fatalf("%d and %d paragraphs", len(without), len(with))
	}
	for i := range without {
		if without[i] == with[i] {
			continue
		}
		if rest := "Until their state is"; !strings.HasPrefix(without[i], "build and test run in a container") || !strings.HasPrefix(with[i], "build and test run in a container") ||
			without[i][strings.Index(without[i], rest):] != with[i][strings.Index(with[i], rest):] {
			t.Errorf("another sentence differs:\n%s\n%s", without[i], with[i])
		}
	}
	// It is sent with every request of a conversation that supports standing services.
	for name, text := range map[string]string{"legacy": legacy, "loopback": loopback, "fetches": fetches} {
		if grown := len(text) - len(plain); grown > 2200 {
			t.Errorf("%s: the rules add %d bytes", name, grown)
		}
	}
	// A change of any of them is a change of what the model reads: it has to be
	// walked through with a real model before it is released.
	for name, want := range map[string]string{
		"legacy": standingSectionLegacy, "loopback": standingSectionLoopback, "fetches": standingSectionFetches,
	} {
		text := map[string]string{"legacy": legacy, "loopback": loopback, "fetches": fetches}[name]
		sum := sha256.Sum256([]byte(text))
		if got := hex.EncodeToString(sum[:]); got != want {
			t.Errorf("the section on %s is now %s (%d bytes)", name, got, len(text))
		}
	}
}

const (
	standingSectionLegacy   = "17560a1ef3d7505da16c2e6f4d4941a5fa69633bfa377fc41b266a4177300171"
	standingSectionLoopback = "a592c5e6db4e15526fa1242706deb94eacbcc9b81d310d62d002214843bbc1b6"
	standingSectionFetches  = "b6044a8d362ad7871a33fd8cb898eda9377d5fac4e37bd4d0e4a5c642e6ee7ad"
)

// The address of a standing service is a website's, and the link to its page is
// made from the record the page knows it by, which the model is not told.
func TestAStandingServicesAddressHasItsPage(t *testing.T) {
	for name, tc := range map[string]struct{ service, answer, link string }{
		"a standing service":                 {"wu_layer", `{"service_id":"wu_layer","record_id":"ws_record","preview_url":"https://a.example/","browser_url":null}`, "ws_record"},
		"one whose record is not told":       {"wu_layer", `{"service_id":"wu_layer","preview_url":"https://a.example/","browser_url":null}`, ""},
		"one that has no address":            {"wu_layer", `{"service_id":"wu_layer","record_id":"ws_record"}`, ""},
		"a website of this conversation":     {"ws_mine", `{"service_id":"ws_mine","preview_url":"https://a.example/"}`, "ws_mine"},
		"a website, with a field of its own": {"ws_mine", `{"service_id":"ws_mine","record_id":"x","preview_url":"https://a.example/"}`, "ws_mine"},
	} {
		t.Run(name, func(t *testing.T) {
			answer := backendFunc(func(context.Context, webservice.Request) (json.RawMessage, error) {
				return json.RawMessage(tc.answer), nil
			})
			links := &webServiceOwnerLinks{Backend: answer, agentID: "ag_1", sessionID: "s1"}
			data, err := links.Execute(context.Background(), webservice.Request{Action: "open", OperationID: "op1", ServiceID: tc.service})
			var fields map[string]any
			if err != nil || json.Unmarshal(data, &fields) != nil {
				t.Fatalf("%s %v", data, err)
			}
			want := any(nil)
			if tc.link != "" {
				want = "/a/ag_1?c=s1&web_service=" + tc.link
			}
			if fields["service_url"] != want || fields["service_id"] != tc.service {
				t.Errorf("its page: %v, want %v: %s", fields["service_url"], want, data)
			}
			if _, told := fields["record_id"]; told && strings.HasPrefix(tc.service, "wu_") {
				t.Errorf("the model is told the record: %s", data)
			}
		})
	}
}

type backendFunc func(context.Context, webservice.Request) (json.RawMessage, error)

func (f backendFunc) Execute(ctx context.Context, r webservice.Request) (json.RawMessage, error) {
	return f(ctx, r)
}

// A call of one of the new actions goes through the gate to the layer, with
// the scope the conversation is bound to, and its answer to the model as it is.
func TestWebServiceStandingCallsReachTheLayer(t *testing.T) {
	layer := withStandingLayer(t, true)
	managed := negotiatedWebServices(t)
	h, capture := newStudioHarness(t, []llm.Response{
		toolTurn(tools.WebServiceName, studioBody(map[string]any{"action": "checkout", "operation_id": "op1", "service_id": "wu_layer"})),
		toolTurn(tools.WebServiceName, studioBody(map[string]any{"action": "list"})),
		textTurn("done"),
	}, func(c *Config) { c.WebServices = managed })
	definition := postStudioAgent(t, h, studioAgentCapsBody("Web operator", "ready", map[string]any{"tools": []string{tools.WebServiceName}}), http.StatusCreated)
	sid := startStudioConversation(t, h, definition.ID)
	sess := h.session(sid)
	sess.Policy().Set(ModeAuto, 0)
	studioAsk(t, h, sid, "check the service out")
	layer.mu.Lock()
	received, scopes, agents := append([]webservice.Request(nil), layer.received...), append([]webservice.Scope(nil), layer.scopes...), append([]string(nil), layer.agents...)
	layer.mu.Unlock()
	if len(received) != 1 || received[0].Action != "checkout" || received[0].ServiceID != "wu_layer" {
		t.Fatalf("the layer received %+v", received)
	}
	for i, scope := range scopes {
		if scope.Owner != sessionResultOwnerKey(sess.owner) || scope.Session != sid || scope.Workspace != sess.cwd || scope.Unit != "" || agents[i] != definition.ID {
			t.Fatalf("the layer was bound to %+v of agent %s", scope, agents[i])
		}
	}
	_, _, histories, _ := capture.snapshot()
	var seen strings.Builder
	for _, message := range histories[len(histories)-1] {
		data, _ := json.Marshal(message)
		seen.Write(data)
	}
	for _, want := range []string{`service_version`, `standing_services`} {
		if !strings.Contains(seen.String(), want) {
			t.Errorf("the model was not told %s", want)
		}
	}
	// The owner's page lists the conversation's websites and nothing else, and
	// has none of the Agent's actions.
	response := h.do(http.MethodGet, "/api/sessions/"+sid+"/web-services", "")
	var listed map[string]json.RawMessage
	if err := json.NewDecoder(response.Body).Decode(&listed); err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusOK || listed["services"] == nil || listed["standing_services"] != nil {
		t.Fatalf("the owner's list: %d %v", response.StatusCode, listed)
	}
	// What the layer says of itself passes the wrapper that adds owner links.
	bound, ok := sess.mgr.webServiceBackend(sess).(interface{ StandingServices() bool })
	if !ok || !bound.StandingServices() {
		t.Fatal("the conversation's backend does not say that there are standing services")
	}
	layer.mu.Lock()
	layer.standing = false
	layer.mu.Unlock()
	if bound.StandingServices() {
		t.Fatal("the conversation's backend remembers standing services that are gone")
	}
	if (&webServiceOwnerLinks{Backend: layer.Backend}).StandingServices() {
		t.Fatal("a backend that keeps none is said to have standing services")
	}
}
