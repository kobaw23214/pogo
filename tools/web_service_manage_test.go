package tools

import (
	"encoding/json"
	"strings"
	"testing"
)

// What the panel alone did, as the tool takes it: reading a standing service's
// backups and what was asked, making a backup and a package, and asking the
// owner to put a backup back, delete the service or take a secret's value
// away. Each call is checked for its shape before the host sees it; the reads
// are read-only, and the three asks carry the owner's own card.
func TestWebServiceManagementShapes(t *testing.T) {
	tool := standingTool(nil)
	cases := []struct{ args, refusal string }{
		{`{"action":"backups","service_id":"` + unitID + `"}`, ""},
		{`{"action":"backups"}`, "takes a standing service's service_id"},
		{`{"action":"backups","service_id":"ws_site"}`, "is a website's ID"},
		{`{"action":"backup","service_id":"` + unitID + `","operation_id":"bk1"}`, ""},
		{`{"action":"backup","service_id":"` + unitID + `"}`, "operation_id must be"},
		{`{"action":"export","service_id":"` + unitID + `"}`, ""},
		{`{"action":"export","service_id":"` + unitID + `","package":"delivery","service_version":3}`, ""},
		{`{"action":"export","service_id":"` + unitID + `","package":"everything"}`, "package"},
		{`{"action":"export","service_id":"` + unitID + `","project_root":"x"}`, "export does not accept project_root"},
		{`{"action":"requests"}`, ""},
		{`{"action":"requests","service_id":"` + unitID + `"}`, "requests does not accept service_id"},
		{`{"action":"restore","operation_id":"r1","service_id":"` + unitID + `","backup_id":"bk_1","message":"回到昨天的数据"}`, ""},
		{`{"action":"restore","operation_id":"r1","service_id":"` + unitID + `"}`, "restore needs backup_id"},
		{`{"action":"restore","operation_id":"r1","service_id":"ws_site","backup_id":"bk_1"}`, "takes a standing service's service_id"},
		{`{"action":"delete","operation_id":"d1","service_id":"` + unitID + `"}`, ""},
		{`{"action":"delete","operation_id":"d1","service_id":"` + unitID + `","backup_id":"bk_1"}`, "delete does not accept backup_id"},
		{`{"action":"unset_secret","operation_id":"u1","service_id":"` + unitID + `","secret":"API_TOKEN"}`, ""},
		{`{"action":"unset_secret","operation_id":"u1","service_id":"` + unitID + `"}`, "unset_secret needs secret"},
		{`{"action":"versions","service_id":"` + unitID + `"}`, ""},
		{`{"action":"versions"}`, "takes a standing service's service_id"},
		{`{"action":"diff","service_id":"` + unitID + `"}`, ""},
		{`{"action":"diff","service_id":"` + unitID + `","service_version":"v26.11.30-rc.2","base_version":"v26.11.30-rc.1"}`, ""},
		{`{"action":"diff","service_id":"` + unitID + `","base_version":"2.x"}`, "base_version is a version"},
		{`{"action":"diff","service_id":"` + unitID + `","package":"source"}`, "diff does not accept package"},
		{`{"action":"export","service_id":"` + unitID + `","base_version":"v1.0.0"}`, "export does not accept base_version"},
	}
	for _, c := range cases {
		err := tool.ValidateArgs(json.RawMessage(c.args))
		if c.refusal == "" && err != nil {
			t.Errorf("%s: refused: %v", c.args, err)
		}
		if c.refusal != "" && (err == nil || !strings.Contains(err.Error(), c.refusal)) {
			t.Errorf("%s: want a refusal naming %q, got %v", c.args, c.refusal, err)
		}
	}
	for args, want := range map[string]bool{
		`{"action":"backups","service_id":"` + unitID + `"}`:                     true,
		`{"action":"requests"}`:                                                  true,
		`{"action":"versions","service_id":"` + unitID + `"}`:                    true,
		`{"action":"diff","service_id":"` + unitID + `"}`:                        true,
		`{"action":"backup","service_id":"` + unitID + `","operation_id":"bk1"}`: false,
		`{"action":"export","service_id":"` + unitID + `"}`:                      false,
		`{"action":"delete","operation_id":"d1","service_id":"` + unitID + `"}`:  false,
	} {
		if got := WebServiceReadOnly(json.RawMessage(args)); got != want {
			t.Errorf("%s: read-only %v, want %v", args, got, want)
		}
	}
	for _, args := range []string{
		`{"action":"restore","operation_id":"r1","service_id":"` + unitID + `","backup_id":"bk_1"}`,
		`{"action":"delete","operation_id":"d1","service_id":"` + unitID + `"}`,
		`{"action":"unset_secret","operation_id":"u1","service_id":"` + unitID + `","secret":"API_TOKEN"}`,
	} {
		if !WebServiceAsksOwner(json.RawMessage(args)) {
			t.Errorf("%s is not asked of the owner on its own card", args)
		}
	}
	if WebServiceAsksOwner(json.RawMessage(`{"action":"backup","service_id":"` + unitID + `","operation_id":"bk1"}`)) {
		t.Error("a backup is asked of the owner")
	}
	// None of it is there for a conversation without standing services.
	plain := &WebService{Backend: contractServiceBackend{view: contractView()}}
	if err := plain.ValidateArgs(json.RawMessage(`{"action":"backups","service_id":"` + unitID + `"}`)); err == nil || !strings.Contains(err.Error(), "unknown web_service action") {
		t.Fatalf("without standing services: %v", err)
	}
}
