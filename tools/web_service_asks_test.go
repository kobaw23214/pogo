package tools

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/yosukeno/pogo/webservice"
)

// The shape of what an Agent asks its owner for; what is acceptable beyond the
// shape is the host's to say.
func TestTheShapeOfARequest(t *testing.T) {
	check := func(raw string) error {
		t.Helper()
		var req webservice.Request
		if err := json.Unmarshal([]byte(raw), &req); err != nil {
			t.Fatal(err)
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal([]byte(raw), &fields); err != nil {
			t.Fatal(err)
		}
		return checkAskCall(req, fields)
	}
	for _, raw := range []string{
		`{"action":"create","operation_id":"o1","display_name":"请假","profile":"java-web","version":"17","message":"用 Spring Boot"}`,
		`{"action":"create","operation_id":"o1","service_id":"ws_abc"}`,
		`{"action":"start","operation_id":"o1","service_id":"wu_1","wait_seconds":60}`,
		`{"action":"stop","operation_id":"o1","service_id":"wu_1"}`,
		`{"action":"restart","operation_id":"o1","service_id":"wu_1","message":"连接池卡住了"}`,
		`{"action":"activate","operation_id":"o1","service_id":"wu_1","service_version":5}`,
		`{"action":"rename","operation_id":"o1","service_id":"wu_1","display_name":"请假审批"}`,
		`{"action":"configure","operation_id":"o1","service_id":"wu_1","settings":{"env":{"LOG_LEVEL":"debug","OLD":null},"resources":{"memory_mib":1024,"cpus":null},"swap_when_tested":true}}`,
		`{"action":"secret","operation_id":"o1","service_id":"wu_1","secret":"DB_PASSWORD"}`,
	} {
		if err := check(raw); err != nil {
			t.Errorf("%s: %v", raw, err)
		}
	}
	for raw, want := range map[string]string{
		`{"action":"create","operation_id":"o1"}`:                                                                "display_name",
		`{"action":"create","operation_id":"o1","service_id":"wu_1"}`:                                            "ws_",
		`{"action":"create","operation_id":"o1","display_name":"x","profile":"Java Web"}`:                        "profile",
		`{"action":"restart","service_id":"wu_1"}`:                                                               "operation_id",
		`{"action":"restart","operation_id":"o1","service_id":"ws_1"}`:                                           "standing service",
		`{"action":"activate","operation_id":"o1","service_id":"wu_1"}`:                                          "service_version",
		`{"action":"rename","operation_id":"o1","service_id":"wu_1","display_name":" "}`:                         "display_name",
		`{"action":"configure","operation_id":"o1","service_id":"wu_1"}`:                                         "settings",
		`{"action":"configure","operation_id":"o1","service_id":"wu_1","settings":{}}`:                           "settings",
		`{"action":"configure","operation_id":"o1","service_id":"wu_1","env":[{"name":"A","value":"1"}]}`:        "inside settings",
		`{"action":"secret","operation_id":"o1","service_id":"wu_1","secret":"DB PASSWORD"}`:                     "secret",
		`{"action":"secret","operation_id":"o1","service_id":"wu_1","secret":"DB","value":"hunter2"}`:            "types its value",
		`{"action":"stop","operation_id":"o1","service_id":"wu_1","message":"一行\n两行"}`:                           "one line",
		`{"action":"stop","operation_id":"o1","service_id":"wu_1","message":"` + strings.Repeat("长", 501) + `"}`: "one line",
		`{"action":"start","operation_id":"o1","service_id":"wu_1","project_root":"x"}`:                          "does not accept project_root",
	} {
		if err := check(raw); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%.80s: want %q, got %v", raw, want, err)
		}
	}
	for request, asks := range map[string]bool{
		"create": true, "activate": true, "configure": true, "secret": true,
		"start wu_1": true, "stop wu_1": true, "restart wu_1": true, "rename wu_1": true,
		"start ws_1": false, "stop wp_1": false, "status wu_1": false, "propose": false, "checkout wu_1": false,
	} {
		action, id, _ := strings.Cut(request, " ")
		if got := webServiceAsks(webservice.Request{Action: action, ServiceID: id}); got != asks {
			t.Errorf("%s: %v", request, got)
		}
	}
}

func ptrTo[T any](v T) *T { return &v }
