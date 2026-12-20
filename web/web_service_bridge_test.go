package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
	"github.com/yosukeno/pogo/webservice"
	"github.com/yosukeno/pogo/webunit"
)

// bridgeDesk is the web_service tool as Agents of three accounts reach what it
// names: alice's websites, the standing services on her Agents, one of them
// shared with bob to edit, a working copy and its preview. carol has nothing.
type bridgeDesk struct {
	*webUnitHarness
	build *webServiceBuildRunner
	other string // a second Agent of the operator's, with a service of alice's on it
	// Conversations: alice's (her website, a working copy and a preview), the
	// one a website was kept from, another of hers, bob's and carol's.
	alice, aliceKept, aliceOther, bob, carol string
	// What the tool names: websites (ws_), services (wu_), a preview (wp_).
	website, otherWebsite, keptWebsite string
	unit, keptUnit, otherUnit          string
	preview                            string
	n                                  int
}

func newBridgeDesk(t *testing.T) *bridgeDesk {
	t.Helper()
	d := &bridgeDesk{build: &webServiceBuildRunner{webServiceHostRunner: &webServiceHostRunner{running: map[string]bool{}}, builds: map[string]*webservice.Build{}, requests: map[string]webservice.BuildRequest{}, output: map[string]string{}}}
	w := &webUnitHarness{}
	var err error
	if w.dir, err = filepath.EvalSymlinks(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	store, err := webunit.Open(webunit.Options{Dir: filepath.Join(w.dir, "units"), KeyFile: filepath.Join(w.dir, "private", "unit-secrets.key"), Limits: webunit.Limits{PackageBytes: 1 << 20}})
	if err != nil {
		t.Fatal(err)
	}
	w.managed, err = webservice.NewManager(webservice.Options{Root: filepath.Join(w.dir, "private"), Installation: "bridge", Runner: previewDeskRunner{d.build}, Gateway: previewDeskGateway{}, Secrets: store, PollInterval: 10 * time.Millisecond, HealthInterval: 20 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	host := webunit.Serve(w.managed, store)
	t.Cleanup(func() { _ = w.managed.Close(); _ = host.Close() })
	w.muHarness, _ = newRoomHarness(t, func(int) (llm.Response, error) {
		t.Error("the bridge contacted the model")
		return llm.Response{}, nil
	}, func(c *Config) { c.WebServices = w.managed })
	d.webUnitHarness = w
	// Editors are accounts with generation IDs.
	w.psrv.auth.path = filepath.Join(t.TempDir(), "test-accounts")
	operator := func(name string) string {
		def := studioAgentCapsBody(name, "ready", map[string]any{"tools": []string{tools.WebServiceName}})
		return w.call(w.token, http.MethodPost, "/api/manage/agents", def, http.StatusCreated)["id"].(string)
	}
	w.agent, d.other = operator("Web operator"), operator("Other operator")
	d.unit = w.imported(aliceToken, serviceDeskProject(), true)["id"].(string)
	w.ready(aliceToken, d.unit)
	main := w.agent
	w.agent = d.other
	d.otherUnit = w.imported(aliceToken, serviceDeskProject(), true)["id"].(string)
	w.ready(aliceToken, d.otherUnit)
	w.agent = main
	d.alice, d.aliceKept, d.aliceOther = w.studioConversationAs(aliceToken, main), w.studioConversationAs(aliceToken, main), w.studioConversationAs(aliceToken, main)
	d.bob, d.carol = w.studioConversationAs(bobToken, main), w.studioConversationAs(carolToken, main)
	d.website, d.otherWebsite, d.keptWebsite = w.startedWebsite(d.alice), w.startedWebsite(d.aliceOther), w.startedWebsite(d.aliceKept)
	kept := w.call(aliceToken, http.MethodPost, "/api/sessions/"+d.aliceKept+"/web-services/"+d.keptWebsite+"/keep", map[string]any{}, http.StatusCreated)
	d.keptUnit = kept["id"].(string)
	w.ready(aliceToken, d.keptUnit)
	// bob edits the first service.
	base := "/api/web-units/" + d.unit
	var bob string
	for _, v := range w.call(aliceToken, http.MethodGet, base+"/editors", nil, http.StatusOK)["available"].([]any) {
		if a := v.(map[string]any); a["username"] == "bob" {
			bob = a["id"].(string)
		}
	}
	w.call(aliceToken, http.MethodPut, base+"/editors", map[string]any{"revision": 0, "editors": []string{bob}}, http.StatusOK)
	for _, sid := range []string{d.alice, d.bob} {
		if _, err := d.tool(sid, map[string]any{"action": "checkout", "operation_id": "copy", "service_id": d.unit, "project_root": "copy"}); err != nil {
			t.Fatalf("checkout in %s: %v", sid, err)
		}
	}
	text, err := d.tool(d.alice, map[string]any{"action": "preview", "operation_id": "try", "project_root": "copy"})
	var preview struct {
		ID string `json:"preview_id"`
	}
	if err != nil || json.Unmarshal([]byte(text), &preview) != nil || !strings.HasPrefix(preview.ID, "wp_") {
		t.Fatalf("preview: %s %v", text, err)
	}
	d.preview = preview.ID
	return d
}

// tool is one call of the conversation's tool as the agent loop makes it: the
// shape is checked first, and a call that fails it is not executed.
func (d *bridgeDesk) tool(sid string, args map[string]any) (string, error) {
	d.t.Helper()
	tool := &tools.WebService{Backend: d.mgr.webServiceBackend(d.session(sid))}
	raw, err := json.Marshal(args)
	if err != nil {
		d.t.Fatal(err)
	}
	if err := tools.ValidateArgs(tool, raw); err != nil {
		return "", fmt.Errorf("not executed: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	result, err := tool.Execute(ctx, raw)
	if err != nil && result.Text == "" {
		return err.Error(), err
	}
	return result.Text, err
}

// outcome is a call's answer in a line: what it was about, or why it failed.
func outcome(text string, err error) string {
	if err != nil {
		line := strings.ReplaceAll(text, "\n", " ⏎ ")
		if line == "" {
			line = err.Error()
		}
		if len(line) > 700 {
			line = line[:700] + "…"
		}
		return "ERR " + line
	}
	var reply map[string]any
	if json.Unmarshal([]byte(text), &reply) != nil {
		return "OK (not JSON)"
	}
	keys := []string{}
	for k := range reply {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	about := []string{}
	for _, k := range []string{"service_id", "preview_id", "name", "state", "answer", "request"} {
		if v, ok := reply[k]; ok {
			about = append(about, fmt.Sprintf("%s=%v", k, v))
		}
	}
	return "OK " + strings.Join(about, " ") + " {" + strings.Join(keys, ",") + "}"
}

// expect checks one call against what it should come to: "ok" (and what the
// answer says), "shape" for a call refused before it ran, or the code of a
// refusal, each with words the answer has.
func (d *bridgeDesk) expect(t *testing.T, who, sid string, args map[string]any, want string) {
	t.Helper()
	text, err := d.tool(sid, args)
	if text == "" && err != nil {
		text = err.Error()
	}
	code, says, _ := strings.Cut(want, ":")
	var refused *webservice.Error
	switch {
	case code == "ok" && err == nil && strings.Contains(text, says):
	case code == "shape" && err != nil && strings.HasPrefix(text, "not executed: ") && strings.Contains(text, says):
	case code != "ok" && code != "shape" && errors.As(err, &refused) && refused.Code == code && strings.Contains(text, says):
	default:
		raw, _ := json.Marshal(args)
		t.Errorf("%s %s: %s\nwant %s", who, raw, text, want)
	}
}

// Every action that names something, with every kind of ID the tool hands out
// or a model might use instead, as the owner, as the owner in the
// conversation a website was kept from, as an editor of one of the services,
// and as another account (research-20261203/web-service-bridge.md). What
// reaches a service reaches its owner's alone; everything else is told why,
// and where the right ID is.
func TestWebServiceBridge(t *testing.T) {
	d := newBridgeDesk(t)
	ids := map[string]string{
		"ws:this-conv": d.website, "ws:other-conv": d.otherWebsite, "ws:kept": d.keptWebsite,
		"wu:this-agent": d.unit, "wu:kept": d.keptUnit, "wu:other-agent": d.otherUnit, "wp:preview": d.preview,
		"slot": "site", "display": "演示",
	}
	type caller struct{ name, sid string }
	callers := []caller{{"owner", d.alice}, {"owner, kept-from conversation", d.aliceKept}, {"editor", d.bob}, {"another account", d.carol}}
	const (
		website = "NOT_FOUND:a website belongs to the conversation that started it"
		service = "NOT_FOUND:a service on another Agent cannot be reached"
		preview = "NOT_FOUND:a preview ends 30 minutes"
		slot    = "NOT_FOUND:never a name"
		name    = "shape:never a name"
		editor  = "PERMISSION_DENIED:is shared with this account to edit"
		std     = "shape:takes a standing service's ID (wu_…)"
	)
	kept := func(call string) string {
		return "shape:it was kept as the standing service “site”, service_id " + d.keptUnit + ", which list shows under standing_services. " + call
	}
	op := func() string { d.n++; return fmt.Sprintf("op-%d", d.n) }

	// What reads a website reads a standing service and a preview.
	reads := map[string][4]string{
		"ws:this-conv":   {"ok:" + d.website, website, website, website},
		"ws:other-conv":  {website, website, website, website},
		"ws:kept":        {kept(""), kept(""), website, website},
		"wu:this-agent":  {"ok:" + d.unit, "ok:" + d.unit, editor, service},
		"wu:kept":        {"ok:" + d.keptUnit, "ok:" + d.keptUnit, service, service},
		"wu:other-agent": {service, service, service, service},
		"wp:preview":     {"ok:" + d.preview, "ok:" + d.preview, preview, preview},
		"slot":           {slot, slot, slot, slot},
		"display":        {name, name, name, name},
	}
	for _, action := range []string{"status", "logs", "open"} {
		for kind, wants := range reads {
			for i, c := range callers {
				args := map[string]any{"action": action, "service_id": ids[kind]}
				if action == "open" {
					args["operation_id"] = op()
				}
				want := wants[i]
				if action == "logs" && want == "ok:"+d.website {
					// A website's page of output does not repeat its ID.
					want = `ok:"text"`
				}
				if kind == "ws:kept" && i < 2 {
					want = kept("Call " + action + " with service_id " + d.keptUnit + ".")
				}
				d.expect(t, c.name+" "+kind, c.sid, args, want)
			}
		}
	}

	// The actions for standing services take a service's ID, and a kept
	// website's ID is told which.
	for _, action := range []string{"builds", "versions", "diff", "export", "checkout", "backups"} {
		args := func(id string) map[string]any {
			args := map[string]any{"action": action, "service_id": id}
			if action == "checkout" {
				args["operation_id"], args["project_root"] = op(), "elsewhere-"+fmt.Sprint(d.n)
			}
			return args
		}
		mine := "ok:" + d.unit
		switch action {
		case "checkout":
			mine = "CHECKOUT_CONFLICT:already has a working copy in copy"
		case "backups":
			mine = "FEATURE_UNAVAILABLE:"
		}
		shared := editor
		if action == "builds" || action == "checkout" {
			shared = map[string]string{"builds": "ok:" + d.unit, "checkout": "CHECKOUT_CONFLICT:already has a working copy in copy"}[action]
		}
		for kind, wants := range map[string][4]string{
			"ws:this-conv":   {std, std, std, std},
			"ws:kept":        {kept("Call " + action + " with service_id " + d.keptUnit + "."), kept("Call " + action + " with service_id " + d.keptUnit + "."), std, std},
			"wu:this-agent":  {mine, mine, shared, service},
			"wu:other-agent": {service, service, service, service},
			"display":        {"shape:", "shape:", "shape:", "shape:"},
		} {
			for i, c := range callers {
				d.expect(t, c.name+" "+action+" "+kind, c.sid, args(ids[kind]), wants[i])
			}
		}
	}

	// What only the owner does is asked of them, and a kept website's ID is
	// told the service's.
	asked := `ok:"answer":"pending"`
	for _, tc := range []struct {
		args  map[string]any
		wants [4]string
	}{
		{map[string]any{"action": "rename", "service_id": d.unit, "display_name": "新名"}, [4]string{asked, asked, "PERMISSION_DENIED:only its owner asks for a renaming", service}},
		{map[string]any{"action": "restart", "service_id": d.unit}, [4]string{asked, asked, "PERMISSION_DENIED:only its owner asks for a restart", service}},
		{map[string]any{"action": "stop", "service_id": d.otherUnit}, [4]string{service, service, service, service}},
		{map[string]any{"action": "rename", "service_id": d.keptWebsite, "display_name": "新名"}, [4]string{kept("Call rename with service_id " + d.keptUnit + ": its owner is asked."), kept("Call rename with service_id " + d.keptUnit + ": its owner is asked."), website, website}},
		{map[string]any{"action": "stop", "service_id": d.keptWebsite}, [4]string{kept("Call stop with service_id " + d.keptUnit + ": its owner is asked."), kept("Call stop with service_id " + d.keptUnit + ": its owner is asked."), website, website}},
		{map[string]any{"action": "renew", "service_id": d.keptWebsite, "lease_seconds": 60}, [4]string{kept("A standing service has no lease to renew"), kept("A standing service has no lease to renew"), website, website}},
		{map[string]any{"action": "create", "service_id": d.keptWebsite}, [4]string{kept("It is a standing service already"), kept("It is a standing service already"), website, website}},
		{map[string]any{"action": "rename", "service_id": d.website, "display_name": "新名"}, [4]string{`ok:"display_name":"新名"`, website, website, website}},
		// Asked for, and waiting for its owner: there is nobody to answer.
		{map[string]any{"action": "create", "service_id": d.website}, [4]string{asked, website, website, website}},
	} {
		for i, c := range callers {
			args := map[string]any{"operation_id": op()}
			for k, v := range tc.args {
				args[k] = v
			}
			d.expect(t, c.name, c.sid, args, tc.wants[i])
		}
	}

	// A working copy: an editor builds, tests and previews it, and the owner
	// puts a version into use.
	for _, tc := range []struct {
		args  map[string]any
		wants [4]string
	}{
		{map[string]any{"action": "build", "project_root": "copy"}, [4]string{"ok:" + d.unit, "ok:" + d.unit, "ok:" + d.unit, "INVALID_PROJECT_ROOT:"}},
		{map[string]any{"action": "preview", "project_root": "copy"}, [4]string{"ok:wp_", "ok:wp_", "ok:wp_", "INVALID_PROJECT_ROOT:"}},
		{map[string]any{"action": "propose", "project_root": "copy", "message": "m"}, [4]string{"NO_CHANGES:", "NO_CHANGES:", editor + ": only its owner reads how it runs, its versions and backups, and proposes or puts a version into use", "INVALID_PROJECT_ROOT:"}},
	} {
		for i, c := range callers {
			args := map[string]any{"operation_id": op()}
			for k, v := range tc.args {
				args[k] = v
			}
			d.expect(t, c.name, c.sid, args, tc.wants[i])
		}
	}

	// A read takes the operation_id models send with every call, and a name is
	// answered with where the service_id is.
	for _, tc := range []struct {
		args map[string]any
		want string
	}{
		{map[string]any{"action": "status", "service_id": d.unit, "operation_id": "s1"}, "ok:" + d.unit},
		{map[string]any{"action": "status", "service_id": d.website, "operation_id": "s2"}, "ok:" + d.website},
		{map[string]any{"action": "logs", "service_id": d.unit, "operation_id": "l1"}, "ok:" + d.unit},
		{map[string]any{"action": "list", "operation_id": "l2"}, "ok:" + d.unit},
		{map[string]any{"action": "status", "name": "演示"}, "shape:status takes only service_id. A website or a service is named by its service_id, never by its name or folder"},
		{map[string]any{"action": "status", "display_name": "site"}, "shape:status takes only service_id"},
	} {
		d.expect(t, "owner", d.alice, tc.args, tc.want)
	}

	// list: two kinds, each by its ID; a kept website says what it was, and a
	// service shared to edit says nothing of how it runs.
	type row struct {
		ID       string  `json:"service_id"`
		Name     string  `json:"name"`
		State    *string `json:"state"`
		Role     string  `json:"role"`
		KeptFrom string  `json:"kept_from"`
	}
	listed := func(sid string) (websites, services map[string]row) {
		t.Helper()
		text, err := d.tool(sid, map[string]any{"action": "list"})
		var reply struct{ Services, Standing []row }
		var raw map[string]json.RawMessage
		if err != nil || json.Unmarshal([]byte(text), &raw) != nil || json.Unmarshal(raw["services"], &reply.Services) != nil || json.Unmarshal(raw["standing_services"], &reply.Standing) != nil {
			t.Fatalf("list: %s %v", text, err)
		}
		websites, services = map[string]row{}, map[string]row{}
		for _, r := range reply.Services {
			websites[r.ID] = r
		}
		for _, r := range reply.Standing {
			services[r.ID] = r
		}
		return websites, services
	}
	for _, sid := range []string{d.alice, d.aliceKept} {
		websites, services := listed(sid)
		if _, there := websites[d.keptWebsite]; there || services[d.keptUnit].KeptFrom != d.keptWebsite || services[d.unit].KeptFrom != "" || services[d.unit].State == nil || len(services) != 2 {
			t.Errorf("%s: websites %v, services %v", sid, websites, services)
		}
	}
	if websites, _ := listed(d.alice); len(websites) != 1 || websites[d.website].ID == "" {
		t.Errorf("alice's websites: %v", websites)
	}
	if websites, services := listed(d.bob); len(websites) != 0 || len(services) != 1 || services[d.unit].Role != "editor" || services[d.unit].State != nil || services[d.unit].KeptFrom != "" {
		t.Errorf("bob's list: %v %v", websites, services)
	}
	if websites, services := listed(d.carol); len(websites) != 0 || len(services) != 0 {
		t.Errorf("carol's list: %v %v", websites, services)
	}
}

// TestWebServiceBridgeProbe calls every action with every kind of ID, as each
// caller, and logs what comes of it. It is a probe, not a check: run it with
// POGO_BRIDGE_PROBE=1 and -v.
func TestWebServiceBridgeProbe(t *testing.T) {
	if os.Getenv("POGO_BRIDGE_PROBE") == "" {
		t.Skip("set POGO_BRIDGE_PROBE=1 to run the probe")
	}
	d := newBridgeDesk(t)
	callers := []struct{ name, sid string }{{"owner", d.alice}, {"owner-kept-conv", d.aliceKept}, {"editor", d.bob}, {"other-account", d.carol}}
	ids := []struct{ kind, id string }{
		{"ws:this-conv", d.website}, {"ws:other-conv", d.otherWebsite}, {"ws:kept", d.keptWebsite},
		{"wu:this-agent", d.unit}, {"wu:kept", d.keptUnit}, {"wu:other-agent", d.otherUnit}, {"wp:preview", d.preview},
		{"slot", "site"}, {"display", "演示"},
	}
	log := func(caller, action, kind, result string) {
		t.Logf("PROBE\t%s\t%s\t%s\t%s", action, caller, kind, result)
	}
	for _, c := range callers {
		log(c.name, "list", "-", outcome(d.tool(c.sid, map[string]any{"action": "list"})))
		text, _ := d.tool(c.sid, map[string]any{"action": "list"})
		t.Logf("LIST\t%s\t%s", c.name, text)
	}
	op := func() string { d.n++; return fmt.Sprintf("op-%d", d.n) }
	reads := []struct {
		action string
		args   func(id string) map[string]any
	}{
		{"status", func(id string) map[string]any { return map[string]any{"action": "status", "service_id": id} }},
		{"logs", func(id string) map[string]any { return map[string]any{"action": "logs", "service_id": id} }},
		{"open", func(id string) map[string]any {
			return map[string]any{"action": "open", "service_id": id, "operation_id": op()}
		}},
		{"builds", func(id string) map[string]any { return map[string]any{"action": "builds", "service_id": id} }},
		{"backups", func(id string) map[string]any { return map[string]any{"action": "backups", "service_id": id} }},
		{"versions", func(id string) map[string]any { return map[string]any{"action": "versions", "service_id": id} }},
		{"diff", func(id string) map[string]any { return map[string]any{"action": "diff", "service_id": id} }},
		{"checkout", func(id string) map[string]any {
			return map[string]any{"action": "checkout", "service_id": id, "operation_id": op(), "project_root": "co-" + fmt.Sprint(d.n)}
		}},
		{"export", func(id string) map[string]any { return map[string]any{"action": "export", "service_id": id} }},
		{"backup", func(id string) map[string]any {
			return map[string]any{"action": "backup", "service_id": id, "operation_id": op()}
		}},
	}
	for _, r := range reads {
		for _, c := range callers {
			for _, i := range ids {
				log(c.name, r.action, i.kind, outcome(d.tool(c.sid, r.args(i.id))))
			}
		}
	}
	// The usual slips: a name instead of an ID, an operation_id on a read.
	for _, c := range callers[:1] {
		for _, args := range []map[string]any{
			{"action": "status", "name": "演示"},
			{"action": "status", "display_name": "演示"},
			{"action": "status", "service_id": d.unit, "operation_id": "s1"},
			{"action": "status", "service_id": d.website, "operation_id": "s2"},
			{"action": "status"},
			{"action": "logs", "service_id": d.unit, "operation_id": "l1"},
			{"action": "status", "service_id": d.unit, "project_root": "copy"},
			{"action": "builds", "project_root": "copy"},
			{"action": "build", "operation_id": "b1", "project_root": "copy"},
			{"action": "build", "operation_id": "b2", "project_root": "copy", "service_id": d.otherUnit},
			{"action": "build", "operation_id": "b3", "project_root": "nothing-here"},
			{"action": "test", "operation_id": "t1", "project_root": "copy"},
			{"action": "status", "service_id": strings.ToUpper(d.unit)},
		} {
			raw, _ := json.Marshal(args)
			log(c.name, "slip", string(raw), outcome(d.tool(c.sid, args)))
		}
	}
	// A working copy, as each caller has one or not.
	for _, c := range callers {
		for _, args := range []map[string]any{
			{"action": "build", "operation_id": op(), "project_root": "copy"},
			{"action": "test", "operation_id": op(), "project_root": "copy"},
			{"action": "preview", "operation_id": op(), "project_root": "copy"},
			{"action": "propose", "operation_id": op(), "project_root": "copy", "message": "probe"},
			{"action": "builds", "service_id": d.unit},
			{"action": "requests"},
			{"action": "secret", "operation_id": op(), "service_id": d.unit, "secret": "API_TOKEN"},
			{"action": "configure", "operation_id": op(), "service_id": d.unit, "settings": map[string]any{"env": map[string]any{"A": "b"}}},
			{"action": "unset_secret", "operation_id": op(), "service_id": d.unit, "secret": "API_TOKEN"},
			{"action": "restore", "operation_id": op(), "service_id": d.unit, "backup_id": "bk_1"},
			{"action": "start", "operation_id": op(), "service_id": d.unit},
		} {
			log(c.name, "copy:"+args["action"].(string), "-", outcome(d.tool(c.sid, args)))
		}
	}
	// What only the owner does, asked (nobody is there to answer: it waits).
	asks := []struct {
		action string
		args   func(id string) map[string]any
	}{
		{"rename", func(id string) map[string]any {
			return map[string]any{"action": "rename", "service_id": id, "operation_id": op(), "display_name": "改名"}
		}},
		{"renew", func(id string) map[string]any {
			return map[string]any{"action": "renew", "service_id": id, "operation_id": op(), "lease_seconds": 3600}
		}},
		{"restart", func(id string) map[string]any {
			return map[string]any{"action": "restart", "service_id": id, "operation_id": op()}
		}},
		{"activate", func(id string) map[string]any {
			return map[string]any{"action": "activate", "service_id": id, "operation_id": op(), "service_version": "v1.0.0"}
		}},
		{"delete", func(id string) map[string]any {
			return map[string]any{"action": "delete", "service_id": id, "operation_id": op()}
		}},
		{"create", func(id string) map[string]any {
			return map[string]any{"action": "create", "service_id": id, "operation_id": op()}
		}},
		{"stop", func(id string) map[string]any {
			return map[string]any{"action": "stop", "service_id": id, "operation_id": op()}
		}},
	}
	for _, r := range asks {
		for _, c := range callers {
			for _, i := range ids {
				log(c.name, r.action, i.kind, outcome(d.tool(c.sid, r.args(i.id))))
			}
		}
	}
}
