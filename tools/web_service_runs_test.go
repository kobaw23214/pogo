package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/yosukeno/pogo/webservice"
)

// Where the runner keeps a service's log a run at a time, logs offers the run
// before the current one in place of a generation's; where it does not, what
// the model is shown stays what it was (TestWebServiceSchemaIsUnchangedWithoutTheContract).
func TestWebServiceOffersTheRunBeforeWhereRunsAreToldApart(t *testing.T) {
	view := contractView()
	view.Features = append(view.Features, webservice.FeatureLogRuns)
	for name, tool := range map[string]*WebService{
		"website":  {Backend: contractServiceBackend{view: view}},
		"standing": {Backend: askingBackend{standingServiceBackend{contractServiceBackend{nil, view}, true}, true}},
	} {
		properties := tool.InputSchema()["properties"].(map[string]any)
		previous, ok := properties["previous"].(map[string]any)
		if !ok || previous["type"] != "boolean" || !strings.Contains(previous["description"].(string), "run before the current one") || properties["generation"] != nil {
			t.Errorf("%s: previous %v, generation %v", name, properties["previous"], properties["generation"])
		}
	}
	for name, tool := range map[string]*WebService{"contract": {Backend: contractServiceBackend{view: contractView()}}, "unbound": {}} {
		if properties := tool.InputSchema()["properties"].(map[string]any); properties["previous"] != nil || properties["generation"] == nil {
			t.Errorf("%s: shown the run before where runs are not told apart", name)
		}
	}
}

func TestWebServiceReadsTheRunBefore(t *testing.T) {
	view := contractView()
	view.Features = append(view.Features, webservice.FeatureLogRuns)
	var received []webservice.Request
	tool := &WebService{Backend: contractServiceBackend{view: view, serviceBackendFunc: func(_ context.Context, req webservice.Request) (json.RawMessage, error) {
		received = append(received, req)
		return json.RawMessage(`{"generation":2,"text":"","run":"previous","eof":true}`), nil
	}}}
	for _, raw := range []string{
		`{"action":"logs","service_id":"ws_one","previous":true}`,
		`{"action":"logs","service_id":"ws_one","previous":true,"cursor":"c","limit_bytes":4096,"operation_id":"ignored"}`,
		// The generation the service panel shows, as it always named it.
		`{"action":"logs","service_id":"ws_one","generation":2}`,
	} {
		if _, err := tool.Execute(context.Background(), json.RawMessage(raw)); err != nil {
			t.Fatalf("%s: %v", raw, err)
		}
	}
	if len(received) != 3 || !received[0].Previous || !received[1].Previous || received[1].Cursor != "c" || received[2].Previous || received[2].Generation != 2 {
		t.Fatalf("%+v", received)
	}
	for raw, hint := range map[string]string{
		`{"action":"logs","service_id":"ws_one","previous":true,"generation":1}`: "leave out generation",
		`{"action":"status","service_id":"ws_one","previous":true}`:              "status does not accept previous",
		`{"action":"logs","service_id":"ws_one","previous":"yes"}`:               "previous",
	} {
		if err := tool.ValidateArgs(json.RawMessage(raw)); err == nil || !strings.Contains(err.Error(), hint) {
			t.Errorf("%s: %v, want %q", raw, err, hint)
		}
	}
}
