package web

import (
	"encoding/json"
	"net/url"
	"strings"
	"testing"

	"github.com/yosukeno/pogo/llm"
)

// What the conversation's tool answers about a standing service, through the
// owner's links and the layer of the Agent's actions.
func TestSeamAnAgentReadsAStandingService(t *testing.T) {
	d := newServiceDesk(t, []llm.Response{textTurn("ready")})
	other := d.imported("another-agent", serviceDeskProject())
	status := d.answered(map[string]any{"action": "status", "service_id": d.unit})
	if status["service_id"] != d.unit || status["state"] != "ready" || status["running"] != true {
		t.Fatalf("%v", status)
	}
	for _, secret := range []string{d.view().ServiceID, "lease_", "instance", "installation"} {
		if b, _ := json.Marshal(status); strings.Contains(string(b), secret) {
			t.Errorf("status shows %s: %s", secret, b)
		}
	}
	logs := d.answered(map[string]any{"action": "logs", "service_id": d.unit, "limit_bytes": 10})
	if logs["service_id"] != d.unit || logs["text"] == nil {
		t.Fatalf("%v", logs)
	}
	if logs = d.answered(map[string]any{"action": "logs", "service_id": d.unit, "generation": 1}); logs["generation"] != 1.0 {
		t.Fatalf("%v", logs)
	}
	open := d.answered(map[string]any{"action": "open", "operation_id": "o1", "service_id": d.unit})
	link, _ := open["service_url"].(string)
	at, err := url.Parse(link)
	if open["service_id"] != d.unit || open["record_id"] != nil || err != nil || at.Path != "/a/"+d.agent || at.Query().Get("c") != d.sid || at.Query().Get("web_service") != d.view().ServiceID {
		t.Fatalf("%v", open)
	}
	if open["preview_url"] == nil || open["owner"] != nil || open["session"] != nil {
		t.Fatalf("%v", open)
	}
	again := d.answered(map[string]any{"action": "open", "operation_id": "o1", "service_id": d.unit})
	if again["preview_url"] != open["preview_url"] || again["service_url"] != open["service_url"] {
		t.Fatalf("%v", again)
	}
	for _, action := range []string{"status", "logs", "open"} {
		args := map[string]any{"action": action, "service_id": other}
		if action == "open" {
			args["operation_id"] = "other"
		}
		if answer, text, err := d.call(d.inRun(), args); err == nil || !strings.Contains(text, "NOT_FOUND") {
			t.Errorf("%s of another Agent's: %v %s", action, answer, text)
		}
	}
	// What only its owner does is asked of them, on a card; turned down, nothing
	// is done. A standing service has no lease to renew.
	sess := d.session(d.sid)
	for _, args := range []map[string]any{
		{"action": "stop", "operation_id": "s1", "service_id": d.unit},
		{"action": "restart", "operation_id": "s2", "service_id": d.unit},
		{"action": "rename", "operation_id": "s4", "service_id": d.unit, "display_name": "x"},
	} {
		answers := make(chan map[string]any, 1)
		go func() {
			answer, _, _ := d.call(d.inRun(), args)
			answers <- answer
		}()
		gate := waitPendingGate(t, sess)
		if gate.Tool != WebServiceRequestCard {
			t.Fatalf("%v: %s", args, gate.Tool)
		}
		if err := sess.Gate().Decide(gate.GateID, Verdict{Allow: false, Reason: "不用"}); err != nil {
			t.Fatal(err)
		}
		if answer := <-answers; answer["answer"] != "declined" || answer["request"] != args["action"] || answer["reason"] != "不用" {
			t.Errorf("%v: %v", args, answer)
		}
	}
	if answer, _, err := d.call(d.inRun(), map[string]any{"action": "renew", "operation_id": "s3", "service_id": d.unit, "lease_seconds": 60}); err == nil || !strings.Contains(err.Error(), "checkout and propose") {
		t.Errorf("renew: %v %v", answer, err)
	}
	if v := d.view(); v.State != "ready" || v.Generation != 1 {
		t.Fatalf("%+v", v)
	}
}
