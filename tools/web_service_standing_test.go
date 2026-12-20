package tools

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/yosukeno/pogo/webservice"
)

// standingServiceBackend is a conversation that can work on standing services.
// It does not say that it asks the owner about a proposal: see askingBackend.
type standingServiceBackend struct {
	contractServiceBackend
	standing bool
}

func (b standingServiceBackend) StandingServices() bool { return b.standing }

// askingBackend also says whether it asks the owner about a proposal.
type askingBackend struct {
	standingServiceBackend
	asks bool
}

func (b askingBackend) ConfirmsProposals() bool { return b.asks }

func standingTool(execute serviceBackendFunc) *WebService {
	return &WebService{Backend: askingBackend{standingServiceBackend{contractServiceBackend{execute, contractView()}, true}, true}}
}

const (
	unitID    = "wu_3f9c21"
	buildID   = "bld_00000000000000000000000000000001"
	previewID = "wp_0123456789abcdef0123456789abcdef"
)

// What the model is shown changes only where a conversation can work on
// standing services: the platform negotiated the contract, and the host offers
// the actions to that conversation.
func TestWebServiceShowsStandingActionsOnlyWhereSupported(t *testing.T) {
	plain := &WebService{Backend: contractServiceBackend{view: contractView()}}
	none := &WebService{Backend: standingServiceBackend{contractServiceBackend{view: contractView()}, false}}
	legacyView := webservice.CapabilityView{Profiles: []webservice.ProfileInfo{{Profile: "python-web", Run: true}, {Profile: "node-web", Run: true}}}
	waiting := &WebService{Backend: standingServiceBackend{contractServiceBackend{view: legacyView}, true}}
	if got, want := schemaDigest(t, none), schemaDigest(t, plain); got != want {
		t.Fatalf("a conversation without standing services is shown something else: %s, want %s", got, want)
	}
	if got := schemaDigest(t, waiting); got != "6c5e1e17bff0a0cc07ef240dd4dcfabf1356b108a69cd359a655b874215aee6e" {
		t.Fatalf("a platform that has not negotiated the contract is shown something else: %s", got)
	}
	for name, tool := range map[string]*WebService{"none": none, "waiting": waiting, "plain": plain, "unbound": {}} {
		sum := sha256.Sum256([]byte(tool.Description()))
		if got := hex.EncodeToString(sum[:]); got != "eaaa149fc31fc1d8fd565760ad3b8b200228112beacfb3a539d0fe329c7b5152" {
			t.Fatalf("%s: the description changed: %s", name, got)
		}
		for _, raw := range []string{
			`{"action":"checkout","operation_id":"op1","service_id":"` + unitID + `"}`,
			`{"action":"build","operation_id":"op1","project_root":"copy"}`,
			`{"action":"builds","service_id":"` + unitID + `"}`,
			`{"action":"propose","operation_id":"op1","project_root":"copy","message":"x"}`,
		} {
			if err := tool.ValidateArgs(json.RawMessage(raw)); err == nil || !strings.Contains(err.Error(), "unknown web_service action") {
				t.Fatalf("%s: %s: %v", name, raw, err)
			}
			if _, err := tool.Execute(context.Background(), json.RawMessage(raw)); err == nil {
				t.Fatalf("%s: executed %s", name, raw)
			}
		}
	}

	tool := standingTool(nil)
	schema := tool.InputSchema()
	properties := schema["properties"].(map[string]any)
	if actions := properties["action"].(map[string]any)["enum"]; !reflect.DeepEqual(actions, []string{"start", "list", "status", "logs", "open", "stop", "restart", "renew", "rename", "checkout", "build", "test", "preview", "builds", "cancel_build", "propose", "create", "activate", "configure", "secret",
		"backups", "backup", "export", "requests", "restore", "delete", "unset_secret", "versions", "diff"}) {
		t.Fatalf("actions: %v", actions)
	}
	for _, name := range []string{"build_id", "step", "service_version", "message", "wait_seconds", "settings", "secret", "backup_id", "package", "base_version"} {
		if properties[name] == nil {
			t.Errorf("%s is not advertised", name)
		}
	}
	// Build steps are the manifest's, never an argument's.
	replacement := properties["replacement_spec"].(map[string]any)["properties"].(map[string]any)
	for _, name := range []string{"build", "test", "artifact", "secrets"} {
		if properties[name] != nil || replacement[name] != nil {
			t.Errorf("%s is advertised as an argument", name)
		}
	}
	if !reflect.DeepEqual(replacement["project_root"], (&WebService{Backend: contractServiceBackend{view: contractView()}}).InputSchema()["properties"].(map[string]any)["replacement_spec"].(map[string]any)["properties"].(map[string]any)["project_root"]) {
		t.Error("replacement_spec describes project_root otherwise")
	}
	raw, _ := json.Marshal(schema)
	for _, unsupported := range []string{`"oneOf"`, `"anyOf"`, `"$ref"`} {
		if strings.Contains(string(raw), unsupported) {
			t.Fatalf("unsupported schema %s", unsupported)
		}
	}
	// Both are paid for on every request of every conversation that has them.
	// What the owner is asked for (create, activate, configure, secret, and the
	// website actions on a standing service) added about 500 bytes of schema to
	// the 1249 there were. Versions called like v2.1.0 (then), which propose may name
	// and which say how to pick the next one, added about 110 to that (1909).
	// 2026-11-30: +456 for what the panel alone did (backups, backup, export,
	// requests; restore, delete and unset_secret asked of the owner): seven
	// action names, backup_id and package, one line of action text; +186 for
	// versions and diff (base_version), by their labels. Later that day:
	// versions are called after the day they are stored, v26.11.30-rc.2, and
	// propose leaves it to the day, about 40 bytes fewer.
	// 2026-12-03 (the bridge, research-20261203/web-service-bridge.md): +16 of
	// schema, service_id says the three kinds of ID and that a name is none;
	// +53 of description, on a kept website and kept_from. Within the page
	// conversation's fixed-cost ceiling (TestPageSessionFixedCostWithEverythingSelected).
	// Not yet walked through with a real model.
	before, _ := json.Marshal(plain.InputSchema())
	if grown := len(raw) - len(before); grown > 2600 {
		t.Errorf("the new actions add %d bytes of schema", grown)
	}
	if grown := len(tool.Description()) - len(plain.Description()); grown > 600 {
		t.Errorf("the new actions add %d bytes of description", grown)
	}
	// A change of either is a change of what the model reads: it has to be
	// walked through with a real model before it is released.
	if got := schemaDigest(t, tool); got != standingSchemaDigest {
		t.Errorf("the schema for standing services is now %s", got)
	}
	sum := sha256.Sum256([]byte(tool.Description()))
	if got := hex.EncodeToString(sum[:]); got != standingDescriptionDigest {
		t.Errorf("the description for standing services is now %s", got)
	}
}

const (
	standingSchemaDigest      = "aac9bf9f2b642d93809941cf82afda9e929e99d2064731c6c4bb013bb4acbf26"
	standingDescriptionDigest = "a82dcad7281a638f9291f5205d5684568871066a542d8cf3a16392ee2ffd023a"
)

// The description for standing services keeps every boundary the other one has,
// and says nothing that is no longer so.
func TestWebServiceStandingDescription(t *testing.T) {
	description := standingTool(nil).Description()
	for _, boundary := range []string{
		"service_url opens the authenticated owner service card",
		"preview_url is for the current client's iframe preview",
		"the native browser tool must use only a non-null browser_url",
		"If browser_url is null, do not fall back to preview_url or service_url for native browser navigation",
		"rewrite their host or port, or guess an internal address",
		"Keep the client iframe preview available",
		"open again to obtain a non-null browser_url before native browser validation",
		"existing browser availability and task authorization still apply",
		"never guess localhost or change Docker ports",
		"start returns acceptance, not readiness",
		"list.standing_services", "use checkout and edit pogo-web.json", "declare the secret by name", "Only the owner enters its value", "propose",
	} {
		if !strings.Contains(description, boundary) {
			t.Errorf("the description omits %q", boundary)
		}
	}
	for _, stale := range []string{"Python or Node.js", "Only standard-library applications are supported"} {
		if strings.Contains(description, stale) {
			t.Errorf("the description still says %q", stale)
		}
	}
	// What an application can reach is what the platform's layout lets it.
	const isolated, own = "cannot initiate TCP, UDP or Unix connections", "can connect to themselves, but reach nothing outside their own container"
	if !strings.Contains(description, isolated) || strings.Contains(description, own) {
		t.Errorf("on a platform with the older network layout: %s", description)
	}
	view := contractView()
	view.Loopback = true
	loopback := (&WebService{Backend: standingServiceBackend{contractServiceBackend{view: view}, true}}).Description()
	if strings.Contains(loopback, isolated) || !strings.Contains(loopback, own) {
		t.Errorf("on a platform with the loopback layout: %s", loopback)
	}
	// A conversation without standing services is told what it always was, also
	// there: its description is pinned.
	plain := (&WebService{Backend: contractServiceBackend{view: view}}).Description()
	if plain != (&WebService{}).Description() {
		t.Errorf("without standing services: %s", plain)
	}
}

// Every call is checked for its shape before anyone is asked about it, and
// reaches the host as it was made.
func TestWebServiceStandingActionsAreChecked(t *testing.T) {
	var received []webservice.Request
	tool := standingTool(func(_ context.Context, r webservice.Request) (json.RawMessage, error) {
		received = append(received, r)
		return json.RawMessage(`{"service_id":"` + unitID + `"}`), nil
	})
	accepted := []struct {
		raw  string
		want webservice.Request
	}{
		{`{"action":"checkout","operation_id":"op1","service_id":"` + unitID + `"}`, webservice.Request{Action: "checkout", OperationID: "op1", ServiceID: unitID}},
		{`{"action":"checkout","operation_id":"op1","service_id":"` + unitID + `","service_version":3,"project_root":"work/api"}`, webservice.Request{Action: "checkout", OperationID: "op1", ServiceID: unitID, ServiceVersion: webservice.VersionRef{Number: 3}, Spec: webservice.Spec{ProjectRoot: "work/api"}}},
		{`{"action":"build","operation_id":"op1","project_root":"api"}`, webservice.Request{Action: "build", OperationID: "op1", Spec: webservice.Spec{ProjectRoot: "api"}}},
		{`{"action":"test","operation_id":"op1","project_root":"api","service_id":"` + unitID + `","wait_seconds":600}`, webservice.Request{Action: "test", OperationID: "op1", ServiceID: unitID, WaitSeconds: 600, Spec: webservice.Spec{ProjectRoot: "api"}}},
		{`{"action":"builds","service_id":"` + unitID + `"}`, webservice.Request{Action: "builds", ServiceID: unitID}},
		{`{"action":"builds","build_id":"` + buildID + `","wait_seconds":30}`, webservice.Request{Action: "builds", BuildID: buildID, WaitSeconds: 30}},
		{`{"action":"builds","build_id":"` + buildID + `","step":2,"cursor":"100","limit_bytes":4096}`, webservice.Request{Action: "builds", BuildID: buildID, Step: 2, Cursor: "100", LimitBytes: 4096}},
		{`{"action":"cancel_build","build_id":"` + buildID + `"}`, webservice.Request{Action: "cancel_build", BuildID: buildID}},
		{`{"action":"cancel_build","build_id":"` + buildID + `","operation_id":"op1"}`, webservice.Request{Action: "cancel_build", BuildID: buildID, OperationID: "op1"}},
		{`{"action":"propose","operation_id":"op1","project_root":"api","message":"改了表头"}`, webservice.Request{Action: "propose", OperationID: "op1", Message: "改了表头", Spec: webservice.Spec{ProjectRoot: "api"}}},
		// What the new version is called, and a version by what it is called.
		{`{"action":"propose","operation_id":"op1","project_root":"api","message":"加了导出","service_version":"v26.11.30-rc.2"}`, webservice.Request{Action: "propose", OperationID: "op1", Message: "加了导出", ServiceVersion: webservice.VersionRef{Label: "v26.11.30-rc.2"}, Spec: webservice.Spec{ProjectRoot: "api"}}},
		{`{"action":"propose","operation_id":"op1","project_root":"api","message":"修了错字","service_version":"26.12.01-rc3"}`, webservice.Request{Action: "propose", OperationID: "op1", Message: "修了错字", ServiceVersion: webservice.VersionRef{Label: "26.12.01-rc3"}, Spec: webservice.Spec{ProjectRoot: "api"}}},
		{`{"action":"checkout","operation_id":"op1","service_id":"` + unitID + `","service_version":"v26.11.29-rc.1"}`, webservice.Request{Action: "checkout", OperationID: "op1", ServiceID: unitID, ServiceVersion: webservice.VersionRef{Label: "v26.11.29-rc.1"}}},
		// One from before, in an old conversation, is the host's to look for.
		{`{"action":"checkout","operation_id":"op1","service_id":"` + unitID + `","service_version":"v1.0.0"}`, webservice.Request{Action: "checkout", OperationID: "op1", ServiceID: unitID, ServiceVersion: webservice.VersionRef{Label: "v1.0.0"}}},
		{`{"action":"activate","operation_id":"op1","service_id":"` + unitID + `","service_version":"v26.11.30-rc.1"}`, webservice.Request{Action: "activate", OperationID: "op1", ServiceID: unitID, ServiceVersion: webservice.VersionRef{Label: "v26.11.30-rc.1"}}},
		// What reads a website reads a standing service too.
		{`{"action":"status","service_id":"` + unitID + `"}`, webservice.Request{Action: "status", ServiceID: unitID}},
		{`{"action":"logs","service_id":"` + unitID + `"}`, webservice.Request{Action: "logs", ServiceID: unitID}},
		{`{"action":"logs","service_id":"` + unitID + `","generation":2,"cursor":"c","limit_bytes":4096}`, webservice.Request{Action: "logs", ServiceID: unitID, Generation: 2, Cursor: "c", LimitBytes: 4096}},
		{`{"action":"open","service_id":"` + unitID + `","operation_id":"op1"}`, webservice.Request{Action: "open", ServiceID: unitID, OperationID: "op1"}},
		// A read changes nothing: an operation_id that comes along with one, as
		// models send it with every call, is let go of.
		{`{"action":"status","service_id":"` + unitID + `","operation_id":"op1"}`, webservice.Request{Action: "status", ServiceID: unitID}},
		{`{"action":"logs","service_id":"` + unitID + `","operation_id":"op 1"}`, webservice.Request{Action: "logs", ServiceID: unitID}},
		{`{"action":"builds","service_id":"` + unitID + `","operation_id":"op1"}`, webservice.Request{Action: "builds", ServiceID: unitID}},
		// A preview of a copy is started like a build and read like a website.
		{`{"action":"preview","operation_id":"op1","project_root":"api"}`, webservice.Request{Action: "preview", OperationID: "op1", Spec: webservice.Spec{ProjectRoot: "api"}}},
		{`{"action":"preview","operation_id":"op1","project_root":"api","service_id":"` + unitID + `","wait_seconds":300}`, webservice.Request{Action: "preview", OperationID: "op1", ServiceID: unitID, WaitSeconds: 300, Spec: webservice.Spec{ProjectRoot: "api"}}},
		{`{"action":"status","service_id":"` + previewID + `"}`, webservice.Request{Action: "status", ServiceID: previewID}},
		{`{"action":"logs","service_id":"` + previewID + `","cursor":"c","limit_bytes":4096}`, webservice.Request{Action: "logs", ServiceID: previewID, Cursor: "c", LimitBytes: 4096}},
		{`{"action":"open","service_id":"` + previewID + `","operation_id":"op1"}`, webservice.Request{Action: "open", ServiceID: previewID, OperationID: "op1"}},
		{`{"action":"stop","service_id":"` + previewID + `","operation_id":"op1"}`, webservice.Request{Action: "stop", ServiceID: previewID, OperationID: "op1"}},
		// What only the owner does is asked of them: a website's actions on a
		// standing service, and the requests' own.
		{`{"action":"stop","operation_id":"op1","service_id":"` + unitID + `"}`, webservice.Request{Action: "stop", OperationID: "op1", ServiceID: unitID}},
		{`{"action":"restart","operation_id":"op1","service_id":"` + unitID + `","message":"卡住了","wait_seconds":60}`, webservice.Request{Action: "restart", OperationID: "op1", ServiceID: unitID, Message: "卡住了", WaitSeconds: 60}},
		{`{"action":"rename","operation_id":"op1","service_id":"` + unitID + `","display_name":"请假审批"}`, webservice.Request{Action: "rename", OperationID: "op1", ServiceID: unitID, Spec: webservice.Spec{DisplayName: "请假审批"}}},
		{`{"action":"create","operation_id":"op1","display_name":"请假","profile":"java-web","version":"17"}`, webservice.Request{Action: "create", OperationID: "op1", Spec: webservice.Spec{DisplayName: "请假", Profile: "java-web", Version: "17"}}},
		{`{"action":"create","operation_id":"op1","service_id":"ws_site"}`, webservice.Request{Action: "create", OperationID: "op1", ServiceID: "ws_site"}},
		{`{"action":"activate","operation_id":"op1","service_id":"` + unitID + `","service_version":4}`, webservice.Request{Action: "activate", OperationID: "op1", ServiceID: unitID, ServiceVersion: webservice.VersionRef{Number: 4}}},
		{`{"action":"configure","operation_id":"op1","service_id":"` + unitID + `","settings":{"swap_when_tested":true}}`, webservice.Request{Action: "configure", OperationID: "op1", ServiceID: unitID, Settings: &webservice.SettingsChange{SwapWhenTested: ptrTo(true)}}},
		{`{"action":"secret","operation_id":"op1","service_id":"` + unitID + `","secret":"DB_PASSWORD"}`, webservice.Request{Action: "secret", OperationID: "op1", ServiceID: unitID, Secret: "DB_PASSWORD"}},
	}
	for _, tc := range accepted {
		if err := tool.ValidateArgs(json.RawMessage(tc.raw)); err != nil {
			t.Fatalf("%s: %v", tc.raw, err)
		}
		result, err := tool.Execute(context.Background(), json.RawMessage(tc.raw))
		if err != nil || result.Text != `{"service_id":"`+unitID+`"}` {
			t.Fatalf("%s: %+v %v", tc.raw, result, err)
		}
		if got := received[len(received)-1]; !reflect.DeepEqual(got, tc.want) {
			t.Fatalf("%s reached the host as %+v", tc.raw, got)
		}
	}
	calls := len(received)
	for _, tc := range []struct{ raw, hint string }{
		{`{"action":"checkout","operation_id":"op1"}`, "service_id"},
		{`{"action":"checkout","service_id":"` + unitID + `"}`, "operation_id"},
		{`{"action":"checkout","operation_id":"op1","service_id":"ws_one"}`, "standing_services"},
		{`{"action":"checkout","operation_id":"op1","service_id":"` + unitID + `","project_root":"."}`, "folder"},
		{`{"action":"checkout","operation_id":"op1","service_id":"` + unitID + `","project_root":"../x"}`, "project_root"},
		{`{"action":"checkout","operation_id":"op1","service_id":"` + unitID + `","project_root":"/x"}`, "project_root"},
		{`{"action":"checkout","operation_id":"op1","service_id":"` + unitID + `","project_root":"a\\b"}`, "project_root"},
		{`{"action":"checkout","operation_id":"op1","service_id":"` + unitID + `","service_version":-1}`, "service_version"},
		{`{"action":"checkout","operation_id":"op1","service_id":"` + unitID + `","service_version":"第二版"}`, "v26.11.30-rc.1"},
		{`{"action":"checkout","operation_id":"op1","service_id":"` + unitID + `","service_version":2.5}`, "v26.11.30-rc.1"},
		{`{"action":"propose","operation_id":"op1","project_root":"api","message":"m","service_version":"v2.1"}`, "the day it was stored"},
		{`{"action":"propose","operation_id":"op1","project_root":"api","message":"m","service_version":"v26.11.30-rc"}`, "after -rc."},
		{`{"action":"propose","operation_id":"op1","project_root":"api","message":"m","service_version":"v26.11.30-beta.1"}`, "service_version"},
		{`{"action":"propose","operation_id":"op1","project_root":"api","message":"m","service_version":3}`, "such as v26.11.30-rc.1"},
		{`{"action":"propose","operation_id":"op1","project_root":"api","message":"m","version":"v3.0.0"}`, "a new version is called after today"},
		{`{"action":"activate","operation_id":"op1","service_id":"` + unitID + `","service_version":"latest"}`, "service_version"},
		{`{"action":"checkout","operation_id":"op1","service_id":"` + unitID + `","version":"17"}`, "does not accept version"},
		{`{"action":"build","operation_id":"op1"}`, "project_root"},
		{`{"action":"build","operation_id":"op1","project_root":"api","build":[{"toolchain":"go","argv":["go","build"]}]}`, "pogo-web.json"},
		{`{"action":"build","operation_id":"op1","project_root":"api","wait_seconds":601}`, "wait_seconds"},
		{`{"action":"test","operation_id":"op1","project_root":"api","wait_seconds":-1}`, "wait_seconds"},
		{`{"action":"test","operation_id":"op1","project_root":"api","service_id":"ws_one"}`, "standing_services"},
		{`{"action":"builds"}`, "exactly one"},
		{`{"action":"builds","service_id":"` + unitID + `","build_id":"` + buildID + `"}`, "exactly one"},
		{`{"action":"builds","service_id":"` + unitID + `","step":1}`, "build_id"},
		{`{"action":"builds","service_id":"` + unitID + `","wait_seconds":10}`, "build_id"},
		{`{"action":"builds","build_id":"` + buildID + `","step":0}`, "step"},
		{`{"action":"builds","build_id":"` + buildID + `","cursor":"1"}`, "step"},
		{`{"action":"builds","build_id":"` + buildID + `","step":1,"wait_seconds":5}`, "wait_seconds"},
		{`{"action":"builds","build_id":"bld_1"}`, "build_id"},
		{`{"action":"cancel_build"}`, "build_id"},
		{`{"action":"cancel_build","build_id":"` + buildID + `","service_id":"` + unitID + `"}`, "does not accept service_id"},
		{`{"action":"propose","operation_id":"op1","project_root":"api"}`, "message"},
		{`{"action":"propose","operation_id":"op1","project_root":"api","message":"  "}`, "message"},
		{`{"action":"propose","operation_id":"op1","project_root":"api","message":"one\ntwo"}`, "one line"},
		{`{"action":"propose","operation_id":"op1","project_root":"api","message":"` + strings.Repeat("长", 501) + `"}`, "500"},
		{`{"action":"propose","operation_id":"op1","project_root":"api","message":"x","owner":"other"}`, "owner"},
		{`{"action":"propose","operation_id":"op 1","project_root":"api","message":"x"}`, "operation_id"},
		// A standing service has no lease; what else changes it is asked of its owner, in its shape.
		{`{"action":"renew","operation_id":"op1","service_id":"` + unitID + `","lease_seconds":60}`, "checkout and propose"},
		{`{"action":"stop","service_id":"` + unitID + `"}`, "operation_id"},
		{`{"action":"restart","operation_id":"op1","service_id":"` + unitID + `","replacement_spec":{"project_root":"a","profile":"python-web","start_argv":["python3"]}}`, "does not accept replacement_spec"},
		{`{"action":"rename","operation_id":"op1","service_id":"` + unitID + `","display_name":" "}`, "display_name"},
		{`{"action":"activate","operation_id":"op1","service_id":"` + unitID + `"}`, "service_version"},
		{`{"action":"configure","operation_id":"op1","service_id":"` + unitID + `","env":[{"name":"A","value":"1"}]}`, "inside settings"},
		{`{"action":"secret","operation_id":"op1","service_id":"` + unitID + `","secret":"a b"}`, "secret"},
		{`{"action":"create","operation_id":"op1","service_id":"` + unitID + `"}`, "ws_"},
		{`{"action":"open","service_id":"` + unitID + `"}`, "operation_id"},
		{`{"action":"logs","service_id":"` + unitID + `","limit_bytes":65537}`, "out of range"},
		{`{"action":"logs","service_id":"` + unitID + `","build_id":"` + buildID + `"}`, "does not accept build_id"},
		{`{"action":"start","operation_id":"op1","name":"a","project_root":"a","profile":"python-web","start_argv":["python3","a.py"],"message":"x"}`, "does not accept message"},
		{`{"action":"preview","operation_id":"op1"}`, "project_root"},
		{`{"action":"preview","project_root":"api"}`, "operation_id"},
		{`{"action":"preview","operation_id":"op1","project_root":"../api"}`, "project_root"},
		{`{"action":"preview","operation_id":"op1","project_root":"api","service_id":"ws_one"}`, "standing_services"},
		{`{"action":"preview","operation_id":"op1","project_root":"api","start_argv":["python3"]}`, "pogo-web.json"},
		{`{"action":"preview","operation_id":"op1","project_root":"api","wait_seconds":601}`, "wait_seconds"},
		{`{"action":"stop","service_id":"` + previewID + `"}`, "operation_id"},
		{`{"action":"restart","operation_id":"op1","service_id":"` + previewID + `"}`, "end it with stop"},
		{`{"action":"renew","operation_id":"op1","service_id":"` + previewID + `","lease_seconds":60}`, "built again whenever its copy changes"},
		{`{"action":"rename","operation_id":"op1","service_id":"` + previewID + `","display_name":"x"}`, "this conversation's websites"},
	} {
		if err := tool.ValidateArgs(json.RawMessage(tc.raw)); err == nil || !strings.Contains(err.Error(), tc.hint) {
			t.Errorf("%s: %v, want a hint at %q", tc.raw, err, tc.hint)
		}
	}
	if len(received) != calls {
		t.Fatal("a call that was refused reached the host")
	}
}

func TestWebServiceStandingActionsAndTheGate(t *testing.T) {
	tool := standingTool(nil)
	for raw, readOnly := range map[string]bool{
		`{"action":"builds","service_id":"` + unitID + `"}`:                            true,
		`{"action":"builds","build_id":"` + buildID + `","step":1}`:                    true,
		`{"action":"checkout","operation_id":"op1","service_id":"` + unitID + `"}`:     false,
		`{"action":"build","operation_id":"op1","project_root":"api"}`:                 false,
		`{"action":"test","operation_id":"op1","project_root":"api"}`:                  false,
		`{"action":"cancel_build","build_id":"` + buildID + `"}`:                       false,
		`{"action":"propose","operation_id":"op1","project_root":"api","message":"x"}`: false,
		`{"action":"builds","service_id":"` + unitID + `","owner":"forged"}`:           false,
		`{"action":"list"}`: true,
		`{"action":"restart","service_id":"ws_a","operation_id":"op1"}`:                                                 false,
		`{"action":"status","service_id":"ws_a"}`:                                                                       true,
		`{"action":"status","service_id":"` + unitID + `"}`:                                                             true,
		`{"action":"logs","service_id":"` + unitID + `","generation":1}`:                                                true,
		`{"action":"open","service_id":"` + unitID + `","operation_id":"op1"}`:                                          false,
		`{"action":"open","service_id":"ws_a","operation_id":"op1"}`:                                                    false,
		`{"action":"start","name":"a","operation_id":"o","project_root":"a","profile":"x-web","start_argv":["python"]}`: false,
		`{"action":"preview","operation_id":"op1","project_root":"api"}`:                                                false,
		`{"action":"status","service_id":"` + previewID + `"}`:                                                          true,
		`{"action":"logs","service_id":"` + previewID + `"}`:                                                            true,
		`{"action":"open","service_id":"` + previewID + `","operation_id":"op1"}`:                                       false,
		`{"action":"stop","service_id":"` + previewID + `","operation_id":"op1"}`:                                       false,
	} {
		if got := WebServiceReadOnly(json.RawMessage(raw)); got != readOnly {
			t.Errorf("read-only %s = %v", raw, got)
		}
		if parallel := tool.ExecutionModeForArgs(json.RawMessage(raw)) == Parallel; parallel != readOnly {
			t.Errorf("parallel %s = %v", raw, parallel)
		}
	}
	// The gate lets one kind of call through without a card, because the host
	// asks about it itself: a proposal, as the tool reads it. Anything the tool
	// would refuse stays with the calls that are asked about.
	for raw, proposes := range map[string]bool{
		`{"action":"propose","operation_id":"op1","project_root":"api","message":"x"}`:                                                 true,
		`{"action":"propose","operation_id":"op1","project_root":"api","message":"x","service_id":"` + unitID + `","wait_seconds":60}`: true,
		`{"action":"start","action":"propose","operation_id":"op1","project_root":"api","message":"x"}`:                                true,
		`{"action":"propose","action":"stop","operation_id":"op1","service_id":"ws_a"}`:                                                false,
		`{"action":"stop","Action":"propose","operation_id":"op1","project_root":"api","message":"x"}`:                                 false,
		`{"Action":"propose","operation_id":"op1","project_root":"api","message":"x"}`:                                                 false,
		`{"action":"Propose","operation_id":"op1","project_root":"api","message":"x"}`:                                                 false,
		`{"action":"propose "}`: false,
		`{"action":"propose"}`:  false,
		`{"action":"propose","operation_id":"op1","project_root":"api","message":"x","owner":"other"}`: false,
		`{"action":"propose","operation_id":"op1","project_root":"../api","message":"x"}`:              false,
		`{"action":"propose","operation_id":"op1","project_root":"api","message":"x"} {}`:              false,
		`[{"action":"propose"}]`: false,
		`{"action":"build","operation_id":"op1","project_root":"propose"}`:                                                                                            false,
		`{"action":"restart","operation_id":"op1","service_id":"ws_a","replacement_spec":{"project_root":"propose","profile":"python-web","start_argv":["propose"]}}`: false,
		`{"action":"list"}`: false,
		`nonsense`:          false,
		``:                  false,
	} {
		if got := WebServiceProposes(json.RawMessage(raw)); got != proposes {
			t.Errorf("proposes %s = %v", raw, got)
		}
	}
}

// Nothing is proposed where nobody would be asked about it. The gate lets the
// call through because the host asks, so a host that does not say it asks gets
// no such call: it is refused before the gate, and again when it is carried out.
func TestWebServiceProposesOnlyWhereTheHostAsks(t *testing.T) {
	const propose = `{"action":"propose","operation_id":"op1","project_root":"api","message":"x"}`
	reached := 0
	execute := serviceBackendFunc(func(context.Context, webservice.Request) (json.RawMessage, error) {
		reached++
		return json.RawMessage(`{"state":"accepted"}`), nil
	})
	platform := contractServiceBackend{execute, contractView()}
	for name, tc := range map[string]struct {
		backend webservice.Backend
		hint    string
	}{
		"the host does not say":          {standingServiceBackend{platform, true}, "asks"},
		"the host says that it does not": {askingBackend{standingServiceBackend{platform, true}, false}, "asks"},
		"no standing services":           {askingBackend{standingServiceBackend{platform, false}, true}, "unknown web_service action"},
		"nothing negotiated":             {askingBackend{standingServiceBackend{contractServiceBackend{serviceBackendFunc: execute}, true}, true}, "unknown web_service action"},
		"no host":                        {nil, "unknown web_service action"},
	} {
		tool := &WebService{Backend: tc.backend}
		if err := tool.ValidateArgs(json.RawMessage(propose)); err == nil || !strings.Contains(err.Error(), tc.hint) {
			t.Errorf("%s: the call is put before the gate: %v", name, err)
		}
		if result, err := tool.Execute(context.Background(), json.RawMessage(propose)); err == nil || !strings.Contains(err.Error(), tc.hint) {
			t.Errorf("%s: carried out: %+v %v", name, result, err)
		}
	}
	if reached != 0 {
		t.Fatalf("%d proposals reached a host that asks nobody", reached)
	}
	// The other actions do not depend on it.
	for _, raw := range []string{
		`{"action":"checkout","operation_id":"op1","service_id":"` + unitID + `"}`,
		`{"action":"build","operation_id":"op1","project_root":"api"}`,
		`{"action":"builds","service_id":"` + unitID + `"}`,
	} {
		tool := &WebService{Backend: standingServiceBackend{platform, true}}
		if _, err := tool.Execute(context.Background(), json.RawMessage(raw)); err != nil {
			t.Errorf("%s: %v", raw, err)
		}
	}
	if _, err := standingTool(execute).Execute(context.Background(), json.RawMessage(propose)); err != nil || reached != 4 {
		t.Fatalf("a host that asks: %v, %d calls", err, reached)
	}
}

// The details of a refusal say what to do next, so the model is given them: the
// files a checkout would overwrite, the ones that changed since, the builds
// that are under way.
func TestWebServiceStandingRefusalsSayWhatToDo(t *testing.T) {
	refuse := &webservice.Error{}
	tool := standingTool(func(context.Context, webservice.Request) (json.RawMessage, error) { return nil, refuse })
	for _, tc := range []struct {
		call string
		err  webservice.Error
		want []string
	}{
		{`{"action":"checkout","operation_id":"op1","service_id":"` + unitID + `"}`, webservice.Error{Code: "CHECKOUT_CONFLICT", Message: "the folder was edited", Details: map[string]any{"changed": []string{"app.py"}, "reason": "edited"}}, []string{"CHECKOUT_CONFLICT", "app.py", "existing shared copy", "project_root"}},
		{`{"action":"propose","operation_id":"op1","project_root":"api","message":"x"}`, webservice.Error{Code: "VERSION_STALE", Message: "a newer version was stored", Details: map[string]any{"latest": 9, "changed": []string{"db.py"}}}, []string{"VERSION_STALE", "db.py", `"latest":9`, "newest version", "shared copy", "workspace service bar"}},
		{`{"action":"propose","operation_id":"op1","project_root":"api","message":"x"}`, webservice.Error{Code: "NO_CHANGES", Message: "nothing was changed"}, []string{"NO_CHANGES", "nothing to propose"}},
		{`{"action":"build","operation_id":"op1","project_root":"api"}`, webservice.Error{Code: "QUOTA_EXCEEDED", Message: "4 builds under way", Retryable: true, Details: map[string]any{"scope": "builds", "current": 4, "limit": 4}}, []string{"QUOTA_EXCEEDED", "cancel_build"}},
		{`{"action":"build","operation_id":"op1","project_root":"api"}`, webservice.Error{Code: "MANIFEST_INVALID", Message: "the manifest is not valid", Details: map[string]any{"problems": []any{map[string]any{"message": "start is missing"}}}}, []string{"start is missing", "pogo-web.json"}},
		{`{"action":"propose","operation_id":"op1","project_root":"api","message":"x"}`, webservice.Error{Code: "SECRET_IN_SOURCE", Message: "a secret's value is in the source", Details: map[string]any{"files": []string{"settings.py"}}}, []string{"settings.py", "name it in the manifest"}},
		{`{"action":"cancel_build","build_id":"` + buildID + `"}`, webservice.Error{Code: "BUILD_NOT_FOUND", Message: "build not found"}, []string{"BUILD_NOT_FOUND"}},
		{`{"action":"propose","operation_id":"op1","project_root":"api","message":"x"}`, webservice.Error{Code: "CONFIRMATION_UNAVAILABLE", Message: "nobody can be asked"}, []string{"CONFIRMATION_UNAVAILABLE", "nothing was stored", "conversation"}},
		{`{"action":"preview","operation_id":"op1","project_root":"api"}`, webservice.Error{Code: "QUOTA_EXCEEDED", Message: "the workspace preview would exceed the previews limit", Details: map[string]any{"scope": "previews", "current": 1, "limit": 1}}, []string{"QUOTA_EXCEEDED", `"limit":1`, "stop with its preview_id"}},
	} {
		*refuse = tc.err
		result, err := tool.Execute(context.Background(), json.RawMessage(tc.call))
		if err == nil {
			t.Fatalf("%s: a refusal was hidden", tc.err.Code)
		}
		for _, want := range tc.want {
			if !strings.Contains(result.Text, want) {
				t.Errorf("%s: the model is not told %q: %s", tc.err.Code, want, result.Text)
			}
		}
		if result.Details == nil {
			t.Errorf("%s: the client is not given the refusal", tc.err.Code)
		}
	}
	// Details are bounded.
	*refuse = webservice.Error{Code: "CHECKOUT_CONFLICT", Message: "edited", Details: map[string]any{"changed": strings.Split(strings.Repeat("some/long/file/name.py,", 2000), ",")}}
	if result, _ := tool.Execute(context.Background(), json.RawMessage(`{"action":"checkout","operation_id":"op1","service_id":"`+unitID+`"}`)); len(result.Text) > 6000 {
		t.Errorf("a refusal of %d bytes", len(result.Text))
	}
	// A refusal of the other actions reads as it always did.
	*refuse = webservice.Error{Code: "QUOTA_EXCEEDED", Message: "This conversation has reached its website limit.", Details: map[string]any{"scope": "session", "current": 2, "limit": 2}}
	if result, _ := tool.Execute(context.Background(), json.RawMessage(`{"action":"start","operation_id":"op1","name":"a","project_root":"a","profile":"python-web","start_argv":["python3","a.py"]}`)); result.Text != "QUOTA_EXCEEDED: This conversation has reached its website limit." {
		t.Errorf("a website's refusal: %s", result.Text)
	}
}

// A receipt that carries a whole build run is told in fewer words; one that
// does not is passed on as it is, and so is what the host says of the new
// actions, which is in those words already.
func TestWebServiceReceiptsAreTrimmed(t *testing.T) {
	answer := ""
	tool := standingTool(func(context.Context, webservice.Request) (json.RawMessage, error) {
		return json.RawMessage(answer), nil
	})
	call := func(raw string) Result {
		t.Helper()
		result, err := tool.Execute(context.Background(), json.RawMessage(raw))
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	answer = `{"service_id":"ws_a","state":"ready","operation_status":"completed","build":{"build_id":"` + buildID + `","service_id":"ws_a","operation_id":"op9","purpose":"artifact","state":"failed","activate":true,"steps":[{"kind":"source","name":"source","state":"succeeded"},{"kind":"build","name":"go build","toolchain":"go","argv":["go","build","-trimpath"],"state":"failed","exit_code":1,"log_bytes":4096}],"toolchains":{"go":"sha256:feed"},"error":{"code":"BUILD_FAILED","message":"step 1 failed","retryable":false,"details":{"step":1}},"excerpt":"undefined: x","created_at":"2026-11-26T09:00:00Z","updated_at":"2026-11-26T09:00:41Z","finished_at":"2026-11-26T09:00:41Z"}}`
	result := call(`{"action":"status","service_id":"ws_a"}`)
	for _, gone := range []string{"trimpath", "sha256:feed", "op9", "log_bytes", "updated_at"} {
		if strings.Contains(result.Text, gone) {
			t.Errorf("the receipt still tells %s: %s", gone, result.Text)
		}
	}
	for _, kept := range []string{`"service_id":"ws_a"`, `"operation_status":"completed"`, `"build_id":"` + buildID + `"`, `"step":1`, `"excerpt":"undefined: x"`, `"seconds":41`} {
		if !strings.Contains(result.Text, kept) {
			t.Errorf("the receipt lost %s: %s", kept, result.Text)
		}
	}
	if details, ok := result.Details.(map[string]any); !ok || details["build"] == nil {
		t.Errorf("the client's copy: %#v", result.Details)
	}
	for _, plain := range []string{`{"b":1,"a":{"z":1,"y":2},"state":"ready"}`, `{"build":"a build by that name"}`, `{"services":[]}`} {
		answer = plain
		if result = call(`{"action":"status","service_id":"ws_a"}`); result.Text != plain {
			t.Errorf("a receipt without a build was rewritten: %s", result.Text)
		}
	}
	answer = `{"service_id":"` + unitID + `","build":{"build_id":"` + buildID + `","purpose":"test","state":"succeeded","seconds":3,"steps":[],"tests":{"passed":1,"failed":0,"skipped":0}}}`
	if result = call(`{"action":"builds","build_id":"` + buildID + `"}`); result.Text != answer {
		t.Errorf("what the host said of a build was rewritten: %s", result.Text)
	}
}

// The owner's own routes check their requests with the same tool, unbound: the
// Agent's new actions are none of theirs.
func TestWebServiceStandingActionsAreNoRoutes(t *testing.T) {
	for _, raw := range []string{`{"action":"propose","operation_id":"op1","project_root":"api","message":"x"}`, `{"action":"builds","service_id":"` + unitID + `"}`} {
		if err := (&WebService{}).ValidateArgs(json.RawMessage(raw)); err == nil {
			t.Errorf("an unbound tool accepts %s", raw)
		}
	}
}
