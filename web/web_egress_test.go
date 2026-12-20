package web

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yosukeno/pogo/webegress"
	"github.com/yosukeno/pogo/webservice"
)

// egressUnitRunner is a runner with the loopback layout and an egress gateway.
type egressUnitRunner struct{ *webUnitRunner }

func (r egressUnitRunner) Capabilities(ctx context.Context) (webservice.Capabilities, error) {
	caps, err := r.webUnitRunner.Capabilities(ctx)
	caps.Features = append(caps.Features, webservice.FeatureLoopbackNetwork, webservice.FeatureEgress)
	caps.WebsitePool = "10.213.0.0/16"
	return caps, err
}

func (r egressUnitRunner) EgressLog(_ context.Context, rec webservice.Record, limit int) (webservice.EgressLog, error) {
	return webservice.EgressLog{Available: true, LogPage: webegress.LogPage{Entries: []webegress.LogEntry{{ServiceID: rec.ServiceID, Kind: webegress.KindTCP, Name: "api.example.com", Address: "93.184.215.14", Port: 443, Allowed: true, Count: limit}}}}, nil
}

func (r egressUnitRunner) EgressHealth(context.Context) (webegress.Health, error) {
	return webegress.Health{Version: "test"}, nil
}

const egressAdminToken = "egress-admin-token-fixed-32-chars00"

func (r egressUnitRunner) lastEgress(t *testing.T) string {
	t.Helper()
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.launches) == 0 {
		t.Fatal("nothing was launched")
	}
	return r.launches[len(r.launches)-1].Record.Runtime.Egress
}

// An owner sees what their service asks for and what it may reach, and only
// an administrator says what it may: per service, and with the switch for the
// whole platform, from the next start.
func TestWebServiceEgressHTTP(t *testing.T) {
	runner := egressUnitRunner{&webUnitRunner{webServiceHostRunner: &webServiceHostRunner{running: map[string]bool{}}}}
	w := newWebUnitHarnessOn(t, runner)
	w.runner = runner.webUnitRunner
	w.psrv.auth.mu.Lock()
	w.psrv.auth.users["egress-admin"] = userRecord{Username: "egress-admin", Admin: true, Token: egressAdminToken}
	w.psrv.auth.mu.Unlock()
	var lines bytes.Buffer
	w.psrv.opts.Logger = log.New(&lines, "", 0)
	if err := w.managed.Preflight(context.Background()); err != nil {
		t.Fatal(err)
	}

	project := webUnitProject()
	project["pogo-web.json"] = strings.Replace(webUnitManifest, `"health":"/health",`, `"health":"/health","network":{"egress":["api.example.com:443","https://bad.example.com/x"]},`, 1)
	id := w.imported(aliceToken, project, true)["id"].(string)
	w.ready(aliceToken, id)

	egressOf := func(token string) map[string]any {
		t.Helper()
		config := w.call(token, http.MethodGet, "/api/web-units/"+id+"/config", nil, http.StatusOK)
		egress, ok := config["egress"].(map[string]any)
		if !ok {
			t.Fatalf("no egress: %v", config)
		}
		return egress
	}
	mine := egressOf(aliceToken)
	service := mine["service_id"].(string)
	if mine["available"] != true || mine["enabled"] != false || mine["approved"] != nil || mine["running"] != nil || mine["can_approve"] != false || mine["restart_required"] != false ||
		len(mine["requested"].([]any)) != 2 || len(mine["unreadable"].([]any)) != 1 || len(mine["pending"].([]any)) != 1 || mine["pending"].([]any)[0] != "api.example.com:443" {
		t.Fatalf("%v", mine)
	}

	// Nobody but an administrator.
	for method, route := range map[string]string{http.MethodGet: "/api/web-services/egress", http.MethodPut: "/api/web-services/egress/services/" + service} {
		if status, body, _ := w.send(aliceToken, method, route, "application/json", []byte(`{"mode":"open","entries":[]}`)); status != http.StatusForbidden {
			t.Fatalf("%s %s: %d %s", method, route, status, body)
		}
	}
	if status, body, _ := w.send(aliceToken, http.MethodPut, "/api/web-services/egress", "application/json", []byte(`{"enabled":true}`)); status != http.StatusForbidden {
		t.Fatalf("%d %s", status, body)
	}

	state := w.call(egressAdminToken, http.MethodGet, "/api/web-services/egress", nil, http.StatusOK)
	services := state["services"].([]any)
	if state["available"] != true || state["gateway"] != "ok" || state["enabled"] != false || len(services) != 1 {
		t.Fatalf("%v", state)
	}
	if row := services[0].(map[string]any); row["service_id"] != service || row["unit"] != id || row["account"] != "alice" || row["state"] != "ready" || row["can_approve"] != true || len(row["pending"].([]any)) != 1 {
		t.Fatalf("%v", row)
	}

	// What cannot be read is said line by line.
	refused := w.refused(egressAdminToken, http.MethodPut, "/api/web-services/egress/services/"+service, `{"mode":"list","entries":["ok.example.com","","10.1.2.3/24"]}`, "EGRESS_INVALID", http.StatusUnprocessableEntity)
	problems := refused["details"].(map[string]any)["problems"].([]any)
	if len(problems) != 1 || problems[0].(map[string]any)["line"] != 3.0 || problems[0].(map[string]any)["suggestion"] != "10.1.2.0/24" {
		t.Fatalf("%v", refused)
	}

	approved := w.call(egressAdminToken, http.MethodPut, "/api/web-services/egress/services/"+service, map[string]any{"mode": "list", "entries": []any{"API.example.com:443"}, "restart": true}, http.StatusOK)
	if approved["restarted"] != false || approved["restart_required"] != false || approved["approved"].(map[string]any)["by"] != "egress-admin" || len(approved["pending"].([]any)) != 0 {
		t.Fatalf("with the switch off nothing is to start again: %v", approved)
	}
	if mine := egressOf(aliceToken); mine["approved"].(map[string]any)["mode"] != "list" || mine["approved"].(map[string]any)["entries"].([]any)[0] != "api.example.com:443" || mine["running"] != nil {
		t.Fatalf("%v", mine)
	}

	turned := w.call(egressAdminToken, http.MethodPut, "/api/web-services/egress", map[string]any{"enabled": true}, http.StatusOK)
	if turned["enabled"] != true || turned["restarted"] != 1.0 || len(turned["failed"].([]any)) != 0 {
		t.Fatalf("%v", turned)
	}
	waitFor(t, 10*time.Second, func() bool {
		mine := egressOf(aliceToken)
		running, _ := mine["running"].(map[string]any)
		return running != nil && running["mode"] == "list" && mine["restart_required"] == false
	})
	waitFor(t, 10*time.Second, func() bool { return runner.lastEgress(t) == "list api.example.com:443" })
	w.ready(aliceToken, id)
	logged := w.call(aliceToken, http.MethodGet, "/api/web-units/"+id+"/egress/log?limit=7", nil, http.StatusOK)
	if entries := logged["entries"].([]any); logged["available"] != true || len(entries) != 1 || entries[0].(map[string]any)["service_id"] != service || entries[0].(map[string]any)["count"] != 7.0 {
		t.Fatalf("%v", logged)
	}
	if admin := w.call(egressAdminToken, http.MethodGet, "/api/web-services/egress/services/"+service+"/log", nil, http.StatusOK); admin["available"] != true {
		t.Fatalf("%v", admin)
	}
	// Bob sees nothing of Alice's.
	w.expect(bobToken, http.MethodGet, "/api/web-units/"+id+"/egress/log", "", http.StatusNotFound)

	turned = w.call(egressAdminToken, http.MethodPut, "/api/web-services/egress", map[string]any{"enabled": false}, http.StatusOK)
	if turned["restarted"] != 1.0 {
		t.Fatalf("%v", turned)
	}
	waitFor(t, 10*time.Second, func() bool { return egressOf(aliceToken)["running"] == nil })
	waitFor(t, 10*time.Second, func() bool { return runner.lastEgress(t) == "" })
	w.ready(aliceToken, id)

	// Open keeps no list: since 2026-12-12 it reaches local networks too, so a
	// list would add nothing, and what one says is not read.
	opened := w.call(egressAdminToken, http.MethodPut, "/api/web-services/egress/services/"+service, map[string]any{"mode": "open", "entries": []any{"10.20.1.5:5432", "nonsense:0"}}, http.StatusOK)
	if got := opened["approved"].(map[string]any); got["mode"] != "open" || len(got["entries"].([]any)) != 0 || len(opened["pending"].([]any)) != 0 || len(opened["unreadable"].([]any)) != 1 {
		t.Fatalf("%v", opened)
	}
	if !strings.Contains(lines.String(), "may reach: open\n") {
		t.Errorf("not logged as plain open: %q", lines.String())
	}
	for _, said := range []string{"web egress: egress-admin set what " + service, "web egress: egress-admin turned the switch on", "web egress: egress-admin turned the switch off"} {
		if !strings.Contains(lines.String(), said) {
			t.Errorf("not logged: %q in %q", said, lines.String())
		}
	}
	var none map[string]any
	if err := json.Unmarshal(w.expect(egressAdminToken, http.MethodPut, "/api/web-services/egress", `{"enabled":null}`, http.StatusBadRequest), &none); err != nil {
		t.Fatal(err)
	}
}

// Open covers a local address that a manifest asks for as it covers a public
// one (2026-12-12), and an open policy from before, with entries, is open as
// any other; a list covers a local address only where it names it.
func TestEgressViewOfOpenCoversLocalRequests(t *testing.T) {
	requested := []string{"api.example.com:443", "10.20.1.5:5432", "192.168.75.0/24", "https://bad.example.com/x"}
	of := func(policy string) egressView {
		return egressViewOf(webservice.EgressStatus{ServiceID: "ws_1", Available: true, Enabled: true, Approved: &webservice.EgressApproval{Policy: policy, By: "admin"}}, requested)
	}
	for _, policy := range []string{"open", "open 10.1.0.0/16:3306"} {
		if view := of(policy); len(view.Pending) != 0 || !slices.Equal(view.Unreadable, []string{"https://bad.example.com/x"}) || view.Approved == nil || view.Approved.Mode != "open" {
			t.Errorf("%q: %+v", policy, view)
		}
	}
	if view := of("list 10.20.0.0/16 api.example.com:443"); !slices.Equal(view.Pending, []string{"192.168.75.0/24"}) {
		t.Errorf("a list: %+v", view.Pending)
	}
}

// The ports of this machine (the user's request of 2026-12-12): an
// administrator writes them a port a line beside the list, under a list or
// open; each that cannot be taken is said on its line, the platform's ports
// among them; they go to the runner within the policy, are said apart from the
// list on both pages, and a change of them alone is one to restart for. A
// manifest cannot ask for them by the name that stands for this machine.
func TestWebServiceEgressHostPortsHTTP(t *testing.T) {
	runner := egressUnitRunner{&webUnitRunner{webServiceHostRunner: &webServiceHostRunner{running: map[string]bool{}}}}
	w := newWebUnitHarnessOn(t, runner)
	w.runner = runner.webUnitRunner
	w.psrv.auth.mu.Lock()
	w.psrv.auth.users["egress-admin"] = userRecord{Username: "egress-admin", Admin: true, Token: egressAdminToken}
	w.psrv.auth.mu.Unlock()
	if err := w.managed.Preflight(context.Background()); err != nil {
		t.Fatal(err)
	}
	project := webUnitProject()
	project["pogo-web.json"] = strings.Replace(webUnitManifest, `"health":"/health",`, `"health":"/health","network":{"egress":["api.example.com:443","pogo-host.invalid:9100"]},`, 1)
	id := w.imported(aliceToken, project, true)["id"].(string)
	w.ready(aliceToken, id)
	egressOf := func(token string) map[string]any {
		t.Helper()
		return w.call(token, http.MethodGet, "/api/web-units/"+id+"/config", nil, http.StatusOK)["egress"].(map[string]any)
	}
	service := egressOf(aliceToken)["service_id"].(string)
	route := "/api/web-services/egress/services/" + service
	if mine := egressOf(aliceToken); !slices.Equal(strings.Fields(strings.Trim(jsonText(t, mine["unreadable"]), "[]\"")), []string{"pogo-host.invalid:9100"}) {
		t.Fatalf("the name for this machine is read as asked for: %v", mine)
	}

	// Each port that cannot be taken, on its line of its field; the list's own.
	refused := w.refused(egressAdminToken, http.MethodPut, route, `{"mode":"list","entries":["api.example.com:443","pogo-host.invalid:9100"],"host_ports":["9100","","nine","9100-9200","0","19770","2375"]}`, "EGRESS_INVALID", http.StatusUnprocessableEntity)
	type problem struct{ field, code, text string }
	var got []problem
	for _, item := range refused["details"].(map[string]any)["problems"].([]any) {
		p := item.(map[string]any)
		field, _ := p["field"].(string)
		got = append(got, problem{field, p["code"].(string), fmt.Sprintf("%v:%v", p["line"], p["text"])})
	}
	want := []problem{{"", "ENTRY_HOST_NAME", "2:pogo-host.invalid:9100"}, {"host_ports", "HOST_PORT_INVALID", "3:nine"}, {"host_ports", "HOST_PORT_RANGE", "4:9100-9200"},
		{"host_ports", "HOST_PORT_OUT_OF_RANGE", "5:0"}, {"host_ports", "HOST_PORT_PLATFORM", "6:19770"}, {"host_ports", "HOST_PORT_PLATFORM", "7:2375"}}
	if !slices.Equal(got, want) {
		t.Fatalf("%v", got)
	}
	ports := make([]any, webegress.MaxHostPorts+1)
	for i := range ports {
		ports[i] = fmt.Sprint(9100 + i)
	}
	if problems := w.refused(egressAdminToken, http.MethodPut, route, studioBody(map[string]any{"mode": "open", "host_ports": ports}), "EGRESS_INVALID", http.StatusUnprocessableEntity)["details"].(map[string]any)["problems"].([]any); len(problems) != 1 || problems[0].(map[string]any)["code"] != "TOO_MANY_HOST_PORTS" {
		t.Fatalf("%v", problems)
	}
	if problems := w.refused(egressAdminToken, http.MethodPut, route, `{"mode":"list","entries":[" "],"host_ports":[""]}`, "EGRESS_INVALID", http.StatusUnprocessableEntity)["details"].(map[string]any)["problems"].([]any); len(problems) != 1 || problems[0].(map[string]any)["code"] != "LIST_EMPTY" {
		t.Fatalf("%v", problems)
	}

	// A list and two ports; with the switch on, the runner is given them within the policy.
	w.call(egressAdminToken, http.MethodPut, "/api/web-services/egress", map[string]any{"enabled": true}, http.StatusOK)
	approved := w.call(egressAdminToken, http.MethodPut, route, map[string]any{"mode": "list", "entries": []any{"API.example.com:443"}, "host_ports": []any{"9200", " 9100 ", "9100"}, "restart": true}, http.StatusOK)
	if a := approved["approved"].(map[string]any); jsonText(t, a["entries"]) != `["api.example.com:443"]` || jsonText(t, a["host_ports"]) != `[9100,9200]` || approved["restarted"] != true {
		t.Fatalf("%v", approved)
	}
	waitFor(t, 10*time.Second, func() bool {
		return runner.lastEgress(t) == "list api.example.com:443 pogo-host.invalid:9100 pogo-host.invalid:9200"
	})
	w.ready(aliceToken, id)
	waitFor(t, 10*time.Second, func() bool {
		running, _ := egressOf(aliceToken)["running"].(map[string]any)
		return running != nil && jsonText(t, running["host_ports"]) == `[9100,9200]` && jsonText(t, running["entries"]) == `["api.example.com:443"]`
	})
	mine := egressOf(aliceToken)
	if a := mine["approved"].(map[string]any); jsonText(t, a["host_ports"]) != `[9100,9200]` || mine["restart_required"] != false || jsonText(t, mine["pending"]) != `[]` {
		t.Fatalf("%v", mine)
	}
	state := w.call(egressAdminToken, http.MethodGet, "/api/web-services/egress", nil, http.StatusOK)
	if row := state["services"].([]any)[0].(map[string]any); jsonText(t, row["approved"].(map[string]any)["host_ports"]) != `[9100,9200]` {
		t.Fatalf("%v", row)
	}

	// A port less is a change, and open keeps the ports but no list.
	changed := w.call(egressAdminToken, http.MethodPut, route, map[string]any{"mode": "list", "entries": []any{"api.example.com:443"}, "host_ports": []any{"9100"}}, http.StatusOK)
	if changed["restart_required"] != true {
		t.Fatalf("%v", changed)
	}
	opened := w.call(egressAdminToken, http.MethodPut, route, map[string]any{"mode": "open", "entries": []any{"10.20.1.5:5432"}, "host_ports": []any{"9100"}, "restart": true}, http.StatusOK)
	if a := opened["approved"].(map[string]any); a["mode"] != "open" || jsonText(t, a["entries"]) != `[]` || jsonText(t, a["host_ports"]) != `[9100]` {
		t.Fatalf("%v", opened)
	}
	waitFor(t, 10*time.Second, func() bool { return runner.lastEgress(t) == "open pogo-host.invalid:9100" })
	w.ready(aliceToken, id)
	// Off has none.
	off := w.call(egressAdminToken, http.MethodPut, route, map[string]any{"mode": "off", "host_ports": []any{"9100"}}, http.StatusOK)
	if off["approved"] != nil {
		t.Fatalf("%v", off)
	}
}

func jsonText(t *testing.T, v any) string {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
