package tools

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/yosukeno/pogo/webservice"
)

// keptBackend is a conversation whose Agent has standing services that run as
// websites' records: kept from a conversation, or started as services. It
// answers which service a website's ID belongs to, and is asked only that.
type keptBackend struct {
	askingBackend
	websites map[string]WebsiteUnit
	asked    *[]string
}

func (b keptBackend) WebsiteUnit(_ context.Context, id string) (WebsiteUnit, bool) {
	*b.asked = append(*b.asked, id)
	u, ok := b.websites[id]
	return u, ok
}

const (
	keptWebsite = "ws_8c4ba96b7f58d625425452a8aaaaaaaa"
	keptUnit    = "wu_8c4ba96b7f58d625425452a8"
	startedRec  = "ws_00000000000000000000000000000001"
	liveWebsite = "ws_11111111111111111111111111111111"
)

func keptTool(standing bool, execute serviceBackendFunc) (*WebService, *[]string) {
	asked := &[]string{}
	backend := keptBackend{
		askingBackend: askingBackend{standingServiceBackend{contractServiceBackend{execute, contractView()}, standing}, true},
		websites: map[string]WebsiteUnit{
			keptWebsite: {ID: keptUnit, Name: "IOC 扩线结果", Kept: true},
			startedRec:  {ID: unitID, Name: "报表"},
		},
		asked: asked,
	}
	return &WebService{Backend: backend}, asked
}

// A website kept as a standing service leaves its conversation, and its ID
// leaves with it: every call that names it, whatever it is, is told which
// service it became and what to call instead, before anyone is asked about
// it or the host is reached.
func TestWebServiceKeptWebsiteNamesItsService(t *testing.T) {
	reached := 0
	tool, asked := keptTool(true, func(context.Context, webservice.Request) (json.RawMessage, error) {
		reached++
		return json.RawMessage(`{"service_id":"` + liveWebsite + `"}`), nil
	})
	for _, tc := range []struct{ raw, call string }{
		{`{"action":"status","service_id":"` + keptWebsite + `"}`, "Call status with service_id " + keptUnit + "."},
		{`{"action":"status","service_id":"` + keptWebsite + `","operation_id":"s1"}`, "Call status with service_id " + keptUnit + "."},
		{`{"action":"logs","service_id":"` + keptWebsite + `","cursor":"c"}`, "Call logs with service_id " + keptUnit + "."},
		{`{"action":"open","service_id":"` + keptWebsite + `","operation_id":"o1"}`, "Call open with service_id " + keptUnit + "."},
		{`{"action":"stop","service_id":"` + keptWebsite + `","operation_id":"o1"}`, "Call stop with service_id " + keptUnit + ": its owner is asked."},
		{`{"action":"restart","service_id":"` + keptWebsite + `","operation_id":"o1"}`, "Call restart with service_id " + keptUnit + ": its owner is asked."},
		{`{"action":"rename","service_id":"` + keptWebsite + `","operation_id":"o1","display_name":"新名"}`, "Call rename with service_id " + keptUnit + ": its owner is asked."},
		{`{"action":"renew","service_id":"` + keptWebsite + `","operation_id":"o1","lease_seconds":60}`, "no lease to renew; read it with status and service_id " + keptUnit},
		{`{"action":"create","service_id":"` + keptWebsite + `","operation_id":"o1"}`, "a standing service already"},
		// The actions for standing services refuse a website's ID by its shape,
		// and are told the service's instead.
		{`{"action":"builds","service_id":"` + keptWebsite + `"}`, "Call builds with service_id " + keptUnit + "."},
		{`{"action":"checkout","service_id":"` + keptWebsite + `","operation_id":"c1"}`, "Call checkout with service_id " + keptUnit + "."},
		{`{"action":"versions","service_id":"` + keptWebsite + `"}`, "Call versions with service_id " + keptUnit + "."},
		{`{"action":"diff","service_id":"` + keptWebsite + `"}`, "Call diff with service_id " + keptUnit + "."},
		{`{"action":"export","service_id":"` + keptWebsite + `"}`, "Call export with service_id " + keptUnit + "."},
		{`{"action":"backups","service_id":"` + keptWebsite + `"}`, "Call backups with service_id " + keptUnit + "."},
		{`{"action":"activate","service_id":"` + keptWebsite + `","operation_id":"a1","service_version":"v26.12.3-rc.1"}`, "Call activate with service_id " + keptUnit + "."},
		{`{"action":"delete","service_id":"` + keptWebsite + `","operation_id":"d1"}`, "Call delete with service_id " + keptUnit + "."},
	} {
		err := tool.ValidateArgs(json.RawMessage(tc.raw))
		if err == nil || !strings.Contains(err.Error(), "it was kept as the standing service “IOC 扩线结果”, service_id "+keptUnit) || !strings.Contains(err.Error(), tc.call) {
			t.Errorf("%s: %v, want the service and %q", tc.raw, err, tc.call)
		}
		if _, err := tool.Execute(context.Background(), json.RawMessage(tc.raw)); err == nil {
			t.Errorf("%s was executed", tc.raw)
		}
	}
	if reached != 0 {
		t.Fatalf("%d calls on a kept website reached the host", reached)
	}
	// An ID that a service runs as, and that no conversation knew, belongs to
	// it all the same, without the story of a website that was kept.
	if err := tool.ValidateArgs(json.RawMessage(`{"action":"status","service_id":"` + startedRec + `"}`)); err == nil || !strings.Contains(err.Error(), "belongs to the standing service “报表”, service_id "+unitID) || strings.Contains(err.Error(), "kept") {
		t.Fatalf("%v", err)
	}
	// The conversation's own websites, and anything that is no website's ID,
	// go on as ever; only a website's ID is looked up.
	*asked = nil
	for _, raw := range []string{
		`{"action":"status","service_id":"` + liveWebsite + `"}`,
		`{"action":"status","service_id":"` + unitID + `"}`,
		`{"action":"status","service_id":"` + previewID + `"}`,
		`{"action":"list"}`,
	} {
		if _, err := tool.Execute(context.Background(), json.RawMessage(raw)); err != nil {
			t.Fatalf("%s: %v", raw, err)
		}
	}
	if len(*asked) != 1 || (*asked)[0] != liveWebsite {
		t.Fatalf("looked up %v", *asked)
	}
	// Without standing services there is nothing to have become one.
	plain, plainAsked := keptTool(false, func(context.Context, webservice.Request) (json.RawMessage, error) {
		return nil, webservice.Fail("NOT_FOUND", "service not found")
	})
	if err := plain.ValidateArgs(json.RawMessage(`{"action":"status","service_id":"` + keptWebsite + `"}`)); err != nil || len(*plainAsked) != 0 {
		t.Fatalf("%v, looked up %v", err, *plainAsked)
	}
}

// Reads change nothing, and models send an operation_id with every call: a
// read takes one and lets it go. What changes something still needs one.
func TestWebServiceReadsLetAnOperationIDGo(t *testing.T) {
	var received []webservice.Request
	answer := func(_ context.Context, r webservice.Request) (json.RawMessage, error) {
		received = append(received, r)
		return json.RawMessage(`{}`), nil
	}
	standing := standingTool(answer)
	plain := &WebService{Backend: contractServiceBackend{answer, contractView()}}
	for _, tc := range []struct {
		tool *WebService
		raw  string
	}{
		{plain, `{"action":"list","operation_id":"l1"}`},
		{plain, `{"action":"status","service_id":"ws_one","operation_id":"s1"}`},
		{plain, `{"action":"logs","service_id":"ws_one","operation_id":"not an id"}`},
		{standing, `{"action":"list","operation_id":"l1"}`},
		{standing, `{"action":"status","service_id":"` + unitID + `","operation_id":"s1"}`},
		{standing, `{"action":"status","service_id":"` + previewID + `","operation_id":"s1"}`},
		{standing, `{"action":"logs","service_id":"` + unitID + `","operation_id":"s1"}`},
		{standing, `{"action":"builds","build_id":"` + buildID + `","operation_id":"b1"}`},
		{standing, `{"action":"backups","service_id":"` + unitID + `","operation_id":"b1"}`},
		{standing, `{"action":"versions","service_id":"` + unitID + `","operation_id":"v1"}`},
		{standing, `{"action":"diff","service_id":"` + unitID + `","operation_id":"d1"}`},
		{standing, `{"action":"requests","operation_id":"r1"}`},
	} {
		raw := json.RawMessage(tc.raw)
		if err := tc.tool.ValidateArgs(raw); err != nil {
			t.Errorf("%s: %v", tc.raw, err)
			continue
		}
		if !WebServiceReadOnly(raw) || tc.tool.ExecutionModeForArgs(raw) != Parallel {
			t.Errorf("%s is not taken for a read", tc.raw)
		}
		if _, err := tc.tool.Execute(context.Background(), raw); err != nil {
			t.Errorf("%s: %v", tc.raw, err)
			continue
		}
		if got := received[len(received)-1]; got.OperationID != "" {
			t.Errorf("%s reached the host with operation_id %q", tc.raw, got.OperationID)
		}
	}
	for _, raw := range []string{
		`{"action":"open","service_id":"ws_one"}`,
		`{"action":"stop","service_id":"ws_one"}`,
		`{"action":"checkout","service_id":"` + unitID + `"}`,
		`{"action":"build","project_root":"copy"}`,
		`{"action":"backup","service_id":"` + unitID + `"}`,
	} {
		if err := standing.ValidateArgs(json.RawMessage(raw)); err == nil || !strings.Contains(err.Error(), "operation_id") {
			t.Errorf("%s: %v, want operation_id", raw, err)
		}
	}
}

// A refusal of a field says what the action takes; a name or a folder where
// an ID belongs says where the ID is. A field the tool has none of is refused
// the same way, not with the decoder's words.
func TestWebServiceFieldRefusalsSayWhatTheActionTakes(t *testing.T) {
	standing := standingTool(nil)
	plain := &WebService{Backend: contractServiceBackend{view: contractView()}}
	const named = "named by its service_id, never by its name or folder: list gives each one's service_id next to its name"
	for _, tc := range []struct {
		tool  *WebService
		raw   string
		hints []string
	}{
		{standing, `{"action":"status","name":"IOC 扩线结果"}`, []string{"status does not accept name. status takes only service_id", named}},
		{standing, `{"action":"status","display_name":"IOC 扩线结果"}`, []string{"status takes only service_id", named}},
		{standing, `{"action":"status","service_id":"` + unitID + `","project_root":"copy"}`, []string{"status takes only service_id", named}},
		{plain, `{"action":"status","service_id":"ws_one","name":"site"}`, []string{"status takes only service_id", named}},
		{standing, `{"action":"logs","service_id":"` + unitID + `","name":"site"}`, []string{"logs takes service_id, generation, previous, cursor, limit_bytes", named}},
		{standing, `{"action":"open","service_id":"` + unitID + `","operation_id":"o1","wait_seconds":5}`, []string{"open does not accept wait_seconds. open takes service_id, operation_id"}},
		{standing, `{"action":"checkout","operation_id":"c1","name":"site"}`, []string{"checkout takes operation_id, service_id, service_version, project_root", named}},
		{standing, `{"action":"builds","project_root":"copy"}`, []string{"builds takes service_id, build_id, step, cursor, limit_bytes, wait_seconds"}},
		// A folder or a name that is a setting, not the service, is not a slip.
		{plain, `{"action":"restart","operation_id":"r1","service_id":"ws_one","project_root":"site"}`, []string{"put startup changes inside replacement_spec", "restart takes service_id, operation_id, replacement_spec"}},
		{plain, `{"action":"rename","operation_id":"r1","service_id":"ws_one","display_name":"站点","name":"site"}`, []string{"rename takes service_id, operation_id, display_name"}},
		{standing, `{"action":"requests","service_id":"` + unitID + `"}`, []string{"requests does not accept service_id. requests takes no other field"}},
		// A standing service's website actions are requests of its owner.
		{standing, `{"action":"stop","operation_id":"s1","service_id":"` + unitID + `","display_name":"x"}`, []string{"stop takes operation_id, service_id, message", named}},
		{standing, `{"action":"configure","operation_id":"c1","service_id":"` + unitID + `","env":{"A":"b"}}`, []string{"inside settings", "configure takes operation_id, service_id, message, settings, wait_seconds"}},
		{standing, `{"action":"configure","operation_id":"c1","service_id":"` + unitID + `","env":[{"name":"A","value":"b"}]}`, []string{"inside settings"}},
		// A field of the wrong kind, where the action takes it.
		{plain, `{"action":"renew","service_id":"ws_one","operation_id":"r1","lease_seconds":"3600"}`, []string{"lease_seconds has a string where a whole number belongs"}},
		{plain, `{"action":"start","operation_id":"s1","name":"a","project_root":"a","profile":"python-web","start_argv":"python3 app.py"}`, []string{"start_argv has a string where an array belongs"}},
		{plain, `{"action":"restart","operation_id":"r1","service_id":"ws_one","replacement_spec":{"project_root":"a","profile":"python-web","start_argv":"python3 app.py"}}`, []string{"replacement_spec.start_argv has a string where an array belongs"}},
		{plain, `{"action":"status","service_id":"ws_one","lease_seconds":"x"}`, []string{"status does not accept lease_seconds. status takes only service_id"}},
		// Fields the tool has none of.
		{standing, `{"action":"status","id":"` + unitID + `"}`, []string{"status does not accept id. status takes only service_id"}},
		{standing, `{"action":"open","service":"` + unitID + `","operation_id":"o1"}`, []string{"open does not accept service. open takes service_id, operation_id"}},
		{standing, `{"action":"stop","service_id":"` + unitID + `","operation_id":"s1","reason":"x"}`, []string{"stop does not accept reason. stop takes operation_id, service_id, message"}},
		{plain, `{"action":"status","service_id":"ws_one","unit":"wu_1"}`, []string{"status does not accept unit. status takes only service_id"}},
		{standing, `{"action":"frobnicate","x":1}`, []string{"unknown web_service action"}},
		{plain, `{"action":"checkout","x":1}`, []string{"unknown web_service action"}},
		// No ID, or a name in its place.
		{standing, `{"action":"status"}`, []string{"never a name: status needs one", "list gives each website's and service's service_id"}},
		{standing, `{"action":"status","service_id":"IOC 扩线结果"}`, []string{"never a name: status needs one"}},
		{standing, `{"action":"builds","service_id":"ws_one"}`, []string{"takes a standing service's ID (wu_…)", "ws_one is a website's ID"}},
	} {
		err := tc.tool.ValidateArgs(json.RawMessage(tc.raw))
		if err == nil {
			t.Errorf("%s was taken", tc.raw)
			continue
		}
		if setting := strings.Contains(tc.raw, `"action":"restart"`) || strings.Contains(tc.raw, `"action":"rename"`); setting && strings.Contains(err.Error(), named) {
			t.Errorf("%s is told it named a service: %v", tc.raw, err)
		}
		for _, hint := range tc.hints {
			if !strings.Contains(err.Error(), hint) {
				t.Errorf("%s: %v\nwant %q", tc.raw, err, hint)
			}
		}
	}
}

// A service, a website or a preview that is not there is answered with where
// the IDs are, as far as the refusal is about one; a version or a generation
// that is not there is not.
func TestWebServiceNotFoundSaysWhereTheIDsAre(t *testing.T) {
	refuse := func(refusal error) serviceBackendFunc {
		return func(context.Context, webservice.Request) (json.RawMessage, error) { return nil, refusal }
	}
	gone := webservice.Fail("NOT_FOUND", "service not found")
	kept := webservice.Fail("NOT_FOUND", "this website was kept as a standing service and is no longer managed from its conversation")
	for _, tc := range []struct {
		standing bool
		refusal  error
		raw      string
		want     string // "" for no recovery
	}{
		{true, gone, `{"action":"status","service_id":"ws_other"}`, "a website belongs to the conversation that started it. list shows this conversation's websites under services and this Agent's standing services under standing_services"},
		{true, gone, `{"action":"open","service_id":"ws_other","operation_id":"o1"}`, "a website belongs to the conversation that started it"},
		{true, gone, `{"action":"status","service_id":"wu_other"}`, "a service on another Agent cannot be reached from this conversation"},
		{true, gone, `{"action":"versions","service_id":"wu_other"}`, "a service on another Agent cannot be reached"},
		{true, gone, `{"action":"status","service_id":"site"}`, "service_id is an ID this tool returned, never a name"},
		{true, webservice.Fail("NOT_FOUND", "preview not found"), `{"action":"status","service_id":"` + previewID + `"}`, "a preview ends 30 minutes after it was last used"},
		{true, kept, `{"action":"status","service_id":"ws_kept"}`, "find it in list under standing_services, where kept_from is this ID"},
		{false, gone, `{"action":"status","service_id":"ws_other"}`, "Call list for this conversation's websites and their service_id"},
		{false, gone, `{"action":"stop","service_id":"site","operation_id":"s1"}`, "never a name"},
		// Not about the service.
		{true, webservice.Fail("NOT_FOUND", "“演示” has no version v1.0.0; it keeps v26.12.3-rc.1"), `{"action":"activate","service_id":"` + unitID + `","operation_id":"a1","service_version":"v1.0.0"}`, ""},
		{true, webservice.Fail("NOT_FOUND", "generation not found"), `{"action":"logs","service_id":"ws_one","generation":3}`, ""},
		{true, webservice.Fail("PERMISSION_DENIED", "no"), `{"action":"status","service_id":"ws_one"}`, ""},
	} {
		var tool *WebService
		if tc.standing {
			tool = standingTool(refuse(tc.refusal))
		} else {
			tool = &WebService{Backend: contractServiceBackend{refuse(tc.refusal), contractView()}}
		}
		result, err := tool.Execute(context.Background(), json.RawMessage(tc.raw))
		var refused *webservice.Error
		if !errors.As(err, &refused) {
			t.Fatalf("%s: %v", tc.raw, err)
		}
		if details, _ := result.Details.(map[string]any); details["error"] != refused {
			t.Errorf("%s: details %v", tc.raw, result.Details)
		}
		recovery := strings.Contains(result.Text, "\nRecovery: ")
		if tc.want == "" && recovery || tc.want != "" && !strings.Contains(result.Text, tc.want) {
			t.Errorf("%s:\n%s\nwant %q", tc.raw, result.Text, tc.want)
		}
		if !strings.HasPrefix(result.Text, refused.Error()) {
			t.Errorf("%s: the refusal is not first: %s", tc.raw, result.Text)
		}
	}
}
