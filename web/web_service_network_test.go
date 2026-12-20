package web

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yosukeno/pogo/identity"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/webservice"
)

// networkRunner starts what it is given on the newer network, and can have one
// service that does not stop.
type networkRunner struct {
	*webServiceBuildRunner
	smu   sync.Mutex
	stuck string
}

func (r *networkRunner) Capabilities(ctx context.Context) (webservice.Capabilities, error) {
	caps, err := r.webServiceBuildRunner.Capabilities(ctx)
	caps.Features = append(caps.Features, webservice.FeatureLoopbackNetwork)
	return caps, err
}

func (r *networkRunner) Stop(ctx context.Context, rec webservice.Record) error {
	r.smu.Lock()
	stuck := r.stuck == rec.ServiceID
	r.smu.Unlock()
	if stuck {
		return webservice.Fail("STOP_UNCONFIRMED", "runtime still running")
	}
	return r.webServiceBuildRunner.Stop(ctx, rec)
}

func networkHarness(t *testing.T) (*muHarness, *networkRunner, *bytes.Buffer) {
	t.Helper()
	runner := &networkRunner{webServiceBuildRunner: &webServiceBuildRunner{webServiceHostRunner: &webServiceHostRunner{running: map[string]bool{}}, builds: map[string]*webservice.Build{}, requests: map[string]webservice.BuildRequest{}, output: map[string]string{}}}
	managed, err := webservice.NewManager(webservice.Options{Root: filepath.Join(t.TempDir(), "private-services"), Installation: "network-test", Runner: runner, Gateway: webServiceBuildGateway{}, PollInterval: 10 * time.Millisecond, HealthInterval: 20 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = managed.Close() })
	h := newMultiuserHarness(t, func(int) (llm.Response, error) {
		t.Error("the network's routes contacted the model")
		return llm.Response{}, nil
	}, func(c *Config) { c.WebServices = managed })
	h.psrv.auth.mu.Lock()
	h.psrv.auth.users["settings-admin"] = userRecord{Username: "settings-admin", Admin: true, Token: websiteSettingsAdminToken}
	h.psrv.auth.mu.Unlock()
	var lines bytes.Buffer
	h.psrv.opts.Logger = log.New(&lines, "", 0)
	return h, runner, &lines
}

const (
	networkRoute     = "/api/web-services/network"
	networkStopRoute = "/api/web-services/network/stop"
)

// An administrator sees what runs on the newer network, of every account, and
// stops all of it. Nobody else does either.
func TestWebServiceNetworkHTTP(t *testing.T) {
	h, runner, lines := networkHarness(t)
	list := func() []map[string]any {
		t.Helper()
		var body map[string][]map[string]any
		data := websiteSettingsHTTP(t, h, websiteSettingsAdminToken, http.MethodGet, networkRoute, nil, http.StatusOK)
		if err := json.Unmarshal(data, &body); err != nil || len(body) != 1 || body["services"] == nil {
			t.Fatalf("%s %v", data, err)
		}
		return body["services"]
	}
	if services := list(); len(services) != 0 {
		t.Fatalf("%v", services)
	}
	websiteSettingsHTTP(t, h, websiteSettingsAdminToken, http.MethodPost, networkStopRoute, nil, http.StatusOK)
	if lines.Len() != 0 {
		t.Fatalf("stopping nothing is noted: %q", lines.String())
	}

	alice, bob := h.createAs(aliceToken), h.createAs(bobToken)
	websiteSettingsProject(t, h, alice)
	websiteSettingsProject(t, h, bob)
	mine := websiteSettingsStart(t, h, aliceToken, alice, "site")
	theirs := websiteSettingsStart(t, h, bobToken, bob, "other")
	aliceScope, bobScope := identity.LocalScope("alice"), identity.LocalScope("bob")
	services := list()
	if len(services) != 2 {
		t.Fatalf("%v", services)
	}
	for _, service := range services {
		at, err := time.Parse(time.RFC3339Nano, service["started_at"].(string))
		if err != nil || time.Since(at) > time.Minute || time.Since(at) < -time.Minute {
			t.Errorf("%v %v", service, err)
		}
		delete(service, "started_at")
	}
	want := []map[string]any{
		{"service_id": mine.ID, "name": "site", "owner": sessionResultOwnerKey(&aliceScope), "account": "alice", "unit": "", "state": "ready"},
		{"service_id": theirs.ID, "name": "other", "owner": sessionResultOwnerKey(&bobScope), "account": "bob", "unit": "", "state": "ready"},
	}
	if !reflect.DeepEqual(services, want) && !reflect.DeepEqual(services, []map[string]any{want[1], want[0]}) {
		t.Fatalf("%v", services)
	}

	// Nobody else.
	for _, token := range []string{aliceToken, bobToken} {
		for method, route := range map[string]string{http.MethodGet: networkRoute, http.MethodPost: networkStopRoute} {
			if body := websiteSettingsHTTP(t, h, token, method, route, nil, http.StatusForbidden); strings.Contains(string(body), "ws_") {
				t.Errorf("%s", body)
			}
		}
	}
	websiteSettingsHTTP(t, h, "wrong-token", http.MethodGet, networkRoute, nil, http.StatusUnauthorized)
	websiteSettingsHTTP(t, h, "wrong-token", http.MethodPost, networkStopRoute, nil, http.StatusUnauthorized)
	if services = list(); len(services) != 2 {
		t.Fatalf("%v", services)
	}
	if logged := lines.String(); strings.Contains(logged, mine.ID) {
		t.Fatalf("%s", logged)
	}

	// One does not stop.
	runner.smu.Lock()
	runner.stuck = theirs.ID
	runner.smu.Unlock()
	webServiceNetworkWait = 300 * time.Millisecond
	t.Cleanup(func() { webServiceNetworkWait = time.Minute })
	var stop map[string]any
	data := websiteSettingsHTTP(t, h, websiteSettingsAdminToken, http.MethodPost, networkStopRoute, map[string]any{}, http.StatusOK)
	if err := json.Unmarshal(data, &stop); err != nil || len(stop) != 2 || stop["stopped"] != 1.0 {
		t.Fatalf("%s %v", data, err)
	}
	failed, _ := stop["failed"].([]any)
	if len(failed) != 1 {
		t.Fatalf("%s", data)
	}
	failure := failed[0].(map[string]any)
	if message, _ := failure["message"].(string); len(failure) != 6 || failure["service_id"] != theirs.ID || failure["name"] != "other" || failure["owner"] != sessionResultOwnerKey(&bobScope) || failure["account"] != "bob" || failure["code"] != "STOP_UNCONFIRMED" || message == "" {
		t.Fatalf("%s", data)
	}
	if logged := lines.String(); !strings.Contains(logged, "settings-admin") || !strings.Contains(logged, mine.ID) || !strings.Contains(logged, theirs.ID) || !strings.Contains(logged, "1 stopped") || !strings.Contains(logged, "1 not confirmed") || strings.Contains(logged, h.session(alice).cwd) {
		t.Fatalf("%q", logged)
	}
	if services = list(); len(services) != 1 || services[0]["service_id"] != theirs.ID || services[0]["state"] != "stopping" {
		t.Fatalf("%v", services)
	}
	// An account that is gone has no name any more; its key is still said.
	h.psrv.auth.mu.Lock()
	bobRecord := h.psrv.auth.users["bob"]
	delete(h.psrv.auth.users, "bob")
	h.psrv.auth.mu.Unlock()
	if services = list(); len(services) != 1 || services[0]["owner"] != sessionResultOwnerKey(&bobScope) {
		t.Fatalf("%v", services)
	} else if _, named := services[0]["account"]; named {
		t.Fatalf("%v", services)
	}
	data = websiteSettingsHTTP(t, h, websiteSettingsAdminToken, http.MethodPost, networkStopRoute, nil, http.StatusOK)
	if !strings.Contains(string(data), theirs.ID) || strings.Contains(string(data), `"account"`) {
		t.Fatalf("%s", data)
	}
	h.psrv.auth.mu.Lock()
	h.psrv.auth.users["bob"] = bobRecord
	h.psrv.auth.mu.Unlock()
	runner.smu.Lock()
	runner.stuck = ""
	runner.smu.Unlock()
	webServiceNetworkWait = 10 * time.Second
	data = websiteSettingsHTTP(t, h, websiteSettingsAdminToken, http.MethodPost, networkStopRoute, nil, http.StatusOK)
	if err := json.Unmarshal(data, &stop); err != nil || !reflect.DeepEqual(stop["failed"], []any{}) {
		t.Fatalf("%s %v", data, err)
	}
	if services = list(); len(services) != 0 {
		t.Fatalf("%v", services)
	}
	// Its owner may start it again, and finds its address as it was.
	body := websiteSettingsHTTP(t, h, aliceToken, http.MethodPost, "/api/sessions/"+alice+"/web-services/"+mine.ID+"/restart", map[string]any{}, http.StatusOK)
	if !strings.Contains(string(body), mine.ID) {
		t.Fatalf("%s", body)
	}
	websiteSettingsReady(t, h, aliceToken, alice, mine.ID, mine.Generation+1)
	if services = list(); len(services) != 1 {
		t.Fatalf("%v", services)
	}
	for method, route := range map[string]string{http.MethodPost: networkRoute, http.MethodGet: networkStopRoute, http.MethodDelete: networkRoute} {
		response := h.doAs(websiteSettingsAdminToken, method, route, "")
		response.Body.Close()
		if response.StatusCode == http.StatusOK {
			t.Errorf("%s %s is something", method, route)
		}
	}
}

// Where one person is the operator it is theirs; where there are no managed
// websites, the answer says so.
func TestWebServiceNetworkWithoutAccounts(t *testing.T) {
	managed := newWebServiceHostManager(t)
	h, _ := newStudioHarness(t, []llm.Response{textTurn("ready")}, func(c *Config) { c.WebServices = managed })
	for _, tc := range []struct{ method, route, says string }{
		{http.MethodGet, networkRoute, `{"services":[]}`},
		{http.MethodPost, networkStopRoute, `{"stopped":0,"failed":[]}`},
	} {
		response := h.do(tc.method, tc.route, "")
		body, _ := io.ReadAll(response.Body)
		response.Body.Close()
		if response.StatusCode != http.StatusOK || strings.TrimSpace(string(body)) != tc.says || response.Header.Get("Cache-Control") != "no-store" {
			t.Errorf("%s: %d %s %v", tc.route, response.StatusCode, body, response.Header)
		}
	}
	if err := managed.Close(); err != nil {
		t.Fatal(err)
	}
	h.post(networkStopRoute, "", http.StatusServiceUnavailable)
	without, _ := newStudioHarness(t, []llm.Response{textTurn("ready")})
	without.post(networkStopRoute, "", http.StatusServiceUnavailable)
	response := without.do(http.MethodGet, networkRoute, "")
	response.Body.Close()
	if response.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("%d", response.StatusCode)
	}
}

// Nor has what is kept for one person a name: there are no accounts.
func TestWebServiceNetworkOfOnePerson(t *testing.T) {
	runner := &networkRunner{webServiceBuildRunner: &webServiceBuildRunner{webServiceHostRunner: &webServiceHostRunner{running: map[string]bool{}}, builds: map[string]*webservice.Build{}, requests: map[string]webservice.BuildRequest{}, output: map[string]string{}}}
	managed, err := webservice.NewManager(webservice.Options{Root: filepath.Join(t.TempDir(), "private-services"), Installation: "network-test", Runner: runner, Gateway: webServiceBuildGateway{}, PollInterval: 10 * time.Millisecond, HealthInterval: 20 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = managed.Close() })
	workspace := t.TempDir()
	if workspace, err = filepath.EvalSymlinks(workspace); err != nil {
		t.Fatal(err)
	}
	if err = os.MkdirAll(filepath.Join(workspace, "site"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(workspace, "site", "app.py"), []byte("print('x')\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err = managed.Preflight(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err = managed.Execute(context.Background(), webservice.Scope{Owner: sessionResultOwnerKey(nil), Session: "s", Workspace: workspace}, webservice.Request{Action: "start", OperationID: "start", Spec: webservice.Spec{Name: "site", ProjectRoot: "site", Profile: "python-web", StartArgv: []string{"python3", "app.py"}}}); err != nil {
		t.Fatal(err)
	}
	h, _ := newStudioHarness(t, []llm.Response{textTurn("ready")}, func(c *Config) { c.WebServices = managed })
	response := h.do(http.MethodGet, networkRoute, "")
	body, _ := io.ReadAll(response.Body)
	response.Body.Close()
	if !strings.Contains(string(body), `"owner":"single-user"`) || strings.Contains(string(body), `"account"`) {
		t.Fatalf("%s", body)
	}
}
