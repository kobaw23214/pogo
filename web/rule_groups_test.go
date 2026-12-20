package web

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yosukeno/pogo/agent"
)

// rulesAPI is the rules endpoints of one Agent, as the page calls them.
type rulesAPI struct {
	t    *testing.T
	h    *harness
	base string
}

func (r rulesAPI) call(method, path, body string, out any) (int, map[string]any) {
	r.t.Helper()
	resp := r.h.do(method, r.base+path, body)
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	var problem map[string]any
	if resp.StatusCode >= 300 {
		_ = json.Unmarshal(raw, &problem)
		return resp.StatusCode, problem
	}
	if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			r.t.Fatalf("%s %s: %v in %s", method, path, err, raw)
		}
	}
	return resp.StatusCode, nil
}

func (r rulesAPI) groups() []RuleGroup {
	r.t.Helper()
	var listed struct {
		Groups []RuleGroup `json:"groups"`
	}
	if code, p := r.call(http.MethodGet, "", "", &listed); code != http.StatusOK {
		r.t.Fatalf("GET rules: %d %v", code, p)
	}
	return listed.Groups
}

func (r rulesAPI) group(id string) RuleGroup {
	r.t.Helper()
	for _, g := range r.groups() {
		if g.ID == id {
			return g
		}
	}
	r.t.Fatalf("no group %s", id)
	return RuleGroup{}
}

func groupIDs(groups []RuleGroup) []string {
	var out []string
	for _, g := range groups {
		out = append(out, g.ID)
	}
	return out
}

// reviewWithin reviews a call and reports how it ended: refused without a
// card, or waiting at one (answered with a refusal here).
func reviewWithin(t *testing.T, s *Session, req agent.GateRequest) (agent.GateDecision, bool) {
	t.Helper()
	done := make(chan agent.GateDecision, 1)
	go func() { done <- s.Gate().Review(context.Background(), req) }()
	select {
	case d := <-done:
		return d, false
	case <-time.After(300 * time.Millisecond):
	}
	gateID := waitForGate(t, s.Hub())
	if err := s.Gate().Decide(gateID, Verdict{Allow: false}); err != nil {
		t.Fatal(err)
	}
	return <-done, true
}

// The groups as the rules endpoint lists them and changes them, and as a
// conversation of the Agent is judged by them.
func TestRuleGroupsThroughTheEndpoints(t *testing.T) {
	h := newHarness(t, scriptedTurns(textTurn("unused")))
	a := createStudioAgent(t, h, "Builder", "", "ready")
	api := rulesAPI{t: t, h: h, base: "/api/apps/" + a.ID + "/assistant/approval-rules"}

	// Rules saved the way a card and the older page save them.
	for _, spec := range []string{
		`{"kind":"prefix","prefix":["go","test"]}`,
		`{"kind":"exact","command":"make dist > build.log"}`,
		`{"kind":"prefix","prefix":["curl"],"effect":"ask"}`,
		`{"kind":"prefix","prefix":["git","push"],"effect":"deny"}`,
	} {
		if code, p := api.call(http.MethodPost, "", spec, nil); code != http.StatusOK {
			t.Fatalf("POST %s: %d %v", spec, code, p)
		}
	}
	// The older endpoint takes no regex rule: those go into a group.
	if code, _ := api.call(http.MethodPost, "", `{"kind":"regex","pattern":"^go vet( |$)"}`, nil); code != http.StatusBadRequest {
		t.Errorf("a regex rule through the older endpoint: %d", code)
	}

	presets := []string{"dangerous", "ssh", "outbound", "escalation", "git_write", "external"}
	listed := api.groups()
	if got, want := groupIDs(listed), append([]string{groupSavedDeny, groupSavedAsk, groupSavedAllow}, presets...); !slices.Equal(got, want) {
		t.Fatalf("groups %v, want %v", got, want)
	}
	allow := listed[2]
	if allow.Kind != GroupSaved || allow.Name != "" || allow.Effect != "allow" || !allow.Enabled || len(allow.Rules) != 2 {
		t.Fatalf("the saved allow group: %+v", allow)
	}
	if r := allow.Rules[0]; r.Kind != RuleRegex || r.Pattern != `^go test( |$)` || !slices.Equal(r.Prefix, []string{"go", "test"}) || r.Source != "list" || r.Locked {
		t.Errorf("a card-saved prefix rule is listed as %+v", r)
	}
	if r := allow.Rules[1]; r.Kind != RuleExact || r.Command != "make dist > build.log" {
		t.Errorf("a card-saved exact rule is listed as %+v", r)
	}
	if p := listed[3]; p.Kind != GroupPreset || p.Effect != EffectConfirm || !p.Builtin || len(p.Rules) != 13 || !p.Rules[0].Locked {
		t.Errorf("the dangerous preset: %+v", p)
	}

	// A custom group, and its rules.
	var group RuleGroup
	if code, p := api.call(http.MethodPost, "/groups", `{"name":" 生产环境 ","effect":"deny"}`, &group); code != http.StatusOK || group.Name != "生产环境" || group.Kind != GroupCustom || group.Effect != "deny" {
		t.Fatalf("POST group: %d %v %+v", code, p, group)
	}
	for body, code := range map[string]string{
		`{"name":"","effect":"deny"}`:                               "group_name",
		`{"name":"` + strings.Repeat("长", 41) + `","effect":"ask"}`: "group_name",
		`{"name":"x","effect":"confirm"}`:                           "group_effect",
	} {
		if status, p := api.call(http.MethodPost, "/groups", body, nil); status != http.StatusBadRequest || p["code"] != code {
			t.Errorf("POST group %s: %d %v, want %s", body, status, p, code)
		}
	}
	var rule GroupRule
	if code, p := api.call(http.MethodPost, "/groups/"+group.ID+"/rules", `{"pattern":"^kubectl( .*)? delete( |$)","note":"删生产资源"}`, &rule); code != http.StatusOK || rule.Note != "删生产资源" {
		t.Fatalf("POST rule: %d %v", code, p)
	}
	var again GroupRule
	if api.call(http.MethodPost, "/groups/"+group.ID+"/rules", `{"pattern":"^kubectl( .*)? delete( |$)"}`, &again); again.ID != rule.ID {
		t.Errorf("the same pattern twice made two rules: %s, %s", rule.ID, again.ID)
	}
	if code, p := api.call(http.MethodPost, "/groups/"+group.ID+"/rules", `{"pattern":"^kubectl (delete"}`, nil); code != http.StatusBadRequest || p["code"] != "rule_regex" || p["detail"] != "missing_paren" {
		t.Errorf("a pattern RE2 does not read: %d %v", code, p)
	}
	if code, p := api.call(http.MethodPost, "/groups/"+groupSavedAllow+"/rules", `{"pattern":"go vet"}`, nil); code != http.StatusBadRequest || p["code"] != "rule_anchor" {
		t.Errorf("an allow pattern without ^: %d %v", code, p)
	}
	if code, p := api.call(http.MethodPost, "/groups/"+groupSavedAllow+"/rules", `{"pattern":"^go vet( |$)","note":"`+"ghp_"+strings.Repeat("x", 36)+`"}`, nil); code != http.StatusBadRequest || p["code"] != "rule_secret" {
		t.Errorf("a note with a credential: %d %v", code, p)
	}
	var vet GroupRule
	if code, p := api.call(http.MethodPost, "/groups/"+groupSavedAllow+"/rules", `{"pattern":"^go vet( |$)"}`, &vet); code != http.StatusOK {
		t.Fatalf("a regex rule into a saved group: %d %v", code, p)
	}
	if code, p := api.call(http.MethodPost, "/groups/dangerous/rules", `{"pattern":"^terraform( |$)"}`, nil); code != http.StatusForbidden || p["code"] != "group_locked" {
		t.Errorf("a rule into a preset: %d %v", code, p)
	}
	if code, _ := api.call(http.MethodPost, "/groups/gnone/rules", `{"pattern":"^x( |$)"}`, nil); code != http.StatusNotFound {
		t.Errorf("a rule into no group: %d", code)
	}
	if got := groupIDs(api.groups())[:4]; !slices.Equal(got, []string{group.ID, groupSavedDeny, groupSavedAsk, groupSavedAllow}) {
		t.Errorf("a custom group comes before the saved one of its effect: %v", got)
	}

	// How a conversation of the Agent is judged by them.
	s := h.session(startStudioConversation(t, h, a.ID))
	s.policy.Set(ModeAuto, 0)
	d, carded := reviewWithin(t, s, bashReq("kubectl -n prod delete pod api-1", ""))
	if carded || d.Allow || !strings.Contains(d.Reason, `(rule group "生产环境")`) {
		t.Fatalf("the custom deny group: carded=%v %+v", carded, d)
	}
	if d, carded := reviewWithin(t, s, bashReq("cd repo && git push", "")); carded || d.Allow || strings.Contains(d.Reason, "rule group") {
		t.Fatalf("the saved deny group: carded=%v %+v", carded, d)
	}
	if rule, auto := s.policy.Decide(bashReq("go vet ./...", "")); !auto || rule != "policy:auto" {
		t.Errorf("auto mode: %q %v", rule, auto)
	}
	s.policy.Set(ModeStandard, 0)
	if rule, auto := s.policy.Decide(bashReq("go vet ./... && go test ./...", "")); !auto || rule != RuleSavedRegex {
		t.Errorf("a regex rule in the saved allow group: %q %v", rule, auto)
	}

	// Switched off, a group decides nothing; the saved one too.
	var off RuleGroup
	if code, p := api.call(http.MethodPatch, "/groups/"+group.ID, `{"enabled":false}`, &off); code != http.StatusOK || off.Enabled {
		t.Fatalf("PATCH off: %d %v %+v", code, p, off)
	}
	s.policy.Set(ModeAuto, 0)
	if _, _, refusal := s.policy.Check(bashReq("kubectl -n prod delete pod api-1", "")); refusal != "" {
		t.Errorf("a group switched off still refuses: %q", refusal)
	}
	if _, auto := s.policy.Decide(bashReq("kubectl -n prod delete pod api-1", "")); auto {
		t.Error("kubectl delete ran without a card in auto mode") // the dangerous preset asks
	}
	if code, p := api.call(http.MethodPatch, "/groups/"+groupSavedDeny, `{"enabled":false,"name":"旧的拒绝"}`, nil); code != http.StatusOK {
		t.Fatalf("PATCH saved: %d %v", code, p)
	}
	if _, _, refusal := s.policy.Check(bashReq("git push", "")); refusal != "" {
		t.Errorf("the saved deny group switched off still refuses: %q", refusal)
	}
	if g := api.group(groupSavedDeny); g.Name != "旧的拒绝" || g.Enabled {
		t.Errorf("the saved deny group after PATCH: %+v", g)
	}
	if code, p := api.call(http.MethodPatch, "/groups/"+groupSavedDeny, `{"name":"","enabled":true}`, nil); code != http.StatusOK || api.group(groupSavedDeny).Name != "" {
		t.Errorf("a saved group's name emptied: %d %v", code, p)
	}

	// A preset only switches.
	if code, p := api.call(http.MethodPatch, "/groups/dangerous", `{"name":"x"}`, nil); code != http.StatusForbidden || p["code"] != "group_locked" {
		t.Errorf("renaming a preset: %d %v", code, p)
	}
	var preset RuleGroup
	if code, _ := api.call(http.MethodPatch, "/groups/ssh", `{"enabled":false}`, &preset); code != http.StatusOK || preset.Enabled || preset.Kind != GroupPreset {
		t.Fatalf("switching a preset off: %d %+v", code, preset)
	}
	if checks := s.sessionAutoSettings().checks; autoCheckEnabled(checks, "ssh") {
		t.Error("the ssh check is still on")
	}
	if code, _ := api.call(http.MethodDelete, "/groups/ssh", "", nil); code != http.StatusForbidden {
		t.Errorf("deleting a preset: %d", code)
	}

	// Deleting: a rule of either kind, a custom group, a saved one.
	if code, _ := api.call(http.MethodDelete, "/"+rule.ID, "", nil); code != http.StatusOK {
		t.Errorf("DELETE regex rule: %d", code)
	}
	if code, _ := api.call(http.MethodDelete, "/"+rule.ID, "", nil); code != http.StatusNotFound {
		t.Errorf("DELETE it again: %d", code)
	}
	if code, _ := api.call(http.MethodDelete, "/groups/"+group.ID, "", nil); code != http.StatusOK {
		t.Errorf("DELETE group: %d", code)
	}
	if code, _ := api.call(http.MethodDelete, "/groups/"+group.ID, "", nil); code != http.StatusNotFound {
		t.Errorf("DELETE group again: %d", code)
	}
	if code, _ := api.call(http.MethodDelete, "/groups/"+groupSavedAllow, "", nil); code != http.StatusOK {
		t.Errorf("DELETE saved group: %d", code)
	}
	if got := groupIDs(api.groups())[:2]; !slices.Equal(got, []string{groupSavedDeny, groupSavedAsk}) {
		t.Errorf("after deleting: %v", got)
	}
	if rules := h.mgr.savedRules(s.owner, a.ID); len(rules) != 0 {
		t.Errorf("the saved allow group's card-saved rules are still there: %+v", rules)
	}
	if rules := h.mgr.restrictRules(s.owner, a.ID); len(rules) != 2 {
		t.Errorf("deleting the allow group touched the others: %+v", rules)
	}
}

// What a server from before rule groups reads stays in the shape it reads:
// the card-saved files hold exact and prefix rules only, whatever was done
// to the groups, and nothing is written when a server starts.
func TestRuleGroupsLeaveTheOlderFilesAsTheyWere(t *testing.T) {
	h := newHarness(t, scriptedTurns(textTurn("unused")))
	a := createStudioAgent(t, h, "Builder", "", "ready")
	api := rulesAPI{t: t, h: h, base: "/api/apps/" + a.ID + "/assistant/approval-rules"}
	s := h.session(startStudioConversation(t, h, a.ID))
	groupsPath, err := h.mgr.groupsPath(s.owner, a.ID)
	if err != nil {
		t.Fatal(err)
	}

	api.call(http.MethodPost, "", `{"kind":"prefix","prefix":["go","test"]}`, nil)
	api.call(http.MethodPost, "", `{"kind":"prefix","prefix":["git","push"],"effect":"deny"}`, nil)
	api.groups()
	s.sessionRules()
	if _, err := os.Stat(groupsPath); !os.IsNotExist(err) {
		t.Fatalf("reading the rules wrote the groups file: %v", err)
	}

	var g RuleGroup
	api.call(http.MethodPost, "/groups", `{"name":"部署前先问","effect":"ask"}`, &g)
	api.call(http.MethodPost, "/groups/"+g.ID+"/rules", `{"pattern":"^terraform apply( |$)"}`, nil)
	api.call(http.MethodPost, "/groups/"+groupSavedAllow+"/rules", `{"pattern":"^go vet( |$)"}`, nil)
	api.call(http.MethodPatch, "/groups/"+groupSavedDeny, `{"enabled":false}`, nil)

	type oldRule struct {
		ID      string   `json:"id"`
		Kind    string   `json:"kind"`
		Command string   `json:"command"`
		Prefix  []string `json:"prefix"`
		Effect  string   `json:"effect"`
	}
	for _, effect := range []string{EffectAllow, EffectDeny} {
		path, _ := h.mgr.rulesPathFor(s.owner, a.ID, effect)
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var file struct {
			Version int       `json:"version"`
			Rules   []oldRule `json:"rules"`
		}
		if err := json.Unmarshal(raw, &file); err != nil || file.Version != 1 || len(file.Rules) != 1 {
			t.Fatalf("%s: %v %s", path, err, raw)
		}
		for _, r := range file.Rules {
			if r.Kind != RulePrefix && r.Kind != RuleExact {
				t.Errorf("%s holds a %q rule", path, r.Kind)
			}
		}
		if strings.Contains(string(raw), "pattern") || strings.Contains(string(raw), "group") {
			t.Errorf("%s holds what an older server does not know: %s", path, raw)
		}
	}
	raw, err := os.ReadFile(groupsPath)
	if err != nil {
		t.Fatal(err)
	}
	var data groupsData
	if err := json.Unmarshal(raw, &data); err != nil || data.Version != 1 || len(data.Groups) != 3 {
		t.Fatalf("the groups file: %v %s", err, raw)
	}
	if info, _ := os.Stat(groupsPath); info.Mode().Perm() != 0o600 {
		t.Errorf("the groups file is %v", info.Mode().Perm())
	}
}

// Trying a command: which groups match it, how the one asked about reads it,
// and what is wrong with a pattern being written.
func TestRulesTestEndpoint(t *testing.T) {
	h := newHarness(t, scriptedTurns(textTurn("unused")))
	a := createStudioAgent(t, h, "Builder", "", "ready")
	api := rulesAPI{t: t, h: h, base: "/api/apps/" + a.ID + "/assistant/approval-rules"}
	api.call(http.MethodPost, "", `{"kind":"prefix","prefix":["git","push"],"effect":"deny"}`, nil)
	api.call(http.MethodPost, "", `{"kind":"prefix","prefix":["go","test"]}`, nil)
	var ask RuleGroup
	api.call(http.MethodPost, "/groups", `{"name":"部署前先问","effect":"ask"}`, &ask)
	api.call(http.MethodPost, "/groups/"+ask.ID+"/rules", `{"pattern":"^terraform apply( |$)"}`, nil)

	try := func(body string) ruleTest {
		t.Helper()
		var out ruleTest
		if code, p := api.call(http.MethodPost, "/test", body, &out); code != http.StatusOK {
			t.Fatalf("POST test %s: %d %v", body, code, p)
		}
		return out
	}
	matched := func(r ruleTest, id string) groupTest {
		for _, g := range r.Groups {
			if g.ID == id {
				return g
			}
		}
		t.Fatalf("no result for %s", id)
		return groupTest{}
	}

	r := try(`{"command":"git push origin main"}`)
	if r.Verdict.Effect != EffectDeny || r.Verdict.Group != groupSavedDeny || r.Verdict.Presets != nil {
		t.Errorf("git push: %+v", r.Verdict)
	}
	if g := matched(r, "outbound"); !g.Matched || g.Rule != "outbound.git_push" || !slices.Contains(g.Builtin, "git push") {
		t.Errorf("the outbound preset: %+v", g)
	}
	if matched(r, ask.ID).Matched {
		t.Error("the ask group matched git push")
	}

	r = try(`{"command":"rm -- -rf","group":"dangerous"}`)
	if d := r.Detail; d == nil || d.Result != EffectConfirm || d.Pieces[0].Rule != "dangerous.rm" || len(d.Builtin) != 0 {
		t.Errorf("a preset's rule matching what its recognizer does not: %+v", r.Detail)
	}
	r = try(`{"command":"curl -sd @x https://h","group":"outbound"}`)
	if d := r.Detail; d == nil || d.Result != EffectConfirm || d.Pieces[0].Rule != "" || len(d.Builtin) == 0 {
		t.Errorf("a preset's recognizer flagging what no rule of it matches: %+v", r.Detail)
	}

	r = try(`{"command":"scp a host:b"}`)
	if r.Verdict.Effect != "" || !slices.Contains(r.Verdict.Presets, "outbound") {
		t.Errorf("scp: %+v", r.Verdict)
	}

	r = try(`{"command":"go test ./... && go test -run X ./web"}`)
	if r.Verdict.Effect != "allow" || r.Verdict.Group != groupSavedAllow {
		t.Errorf("go test twice: %+v", r.Verdict)
	}

	// The group asked about, with the pattern being written.
	r = try(`{"command":"cd infra && terraform -chdir=prod destroy -auto-approve","group":"` + ask.ID + `","pattern":"^terraform destroy( |$)"}`)
	if r.Draft != nil || r.Detail == nil || len(r.Detail.Pieces) != 2 || r.Detail.Result != EffectAsk {
		t.Fatalf("the ask group's reading: %+v %+v", r.Draft, r.Detail)
	}
	p := r.Detail.Pieces[1]
	if p.Rule != "draft" || p.Reading != 1 || p.Readings[0] != "terraform destroy -auto-approve" || p.Start != 0 || p.End != len("terraform destroy ") {
		t.Errorf("the second piece: %+v", p)
	}
	if r.Verdict.Effect != EffectAsk {
		t.Errorf("a draft counts in the group it is written for: %+v", r.Verdict)
	}

	r = try(`{"command":"terraform apply","group":"` + ask.ID + `","pattern":"^terraform (apply"}`)
	if r.Draft == nil || r.Draft.Code != "rule_regex" || r.Draft.Detail != "missing_paren" {
		t.Errorf("a draft RE2 does not read: %+v", r.Draft)
	}
	if r.Detail.Pieces[0].Rule == "" || r.Detail.Pieces[0].Rule == "draft" {
		t.Errorf("the group's own rule: %+v", r.Detail.Pieces)
	}

	r = try(`{"command":"go test ./... && rm -rf build","group":"` + groupSavedAllow + `"}`)
	if d := r.Detail; d == nil || d.Result != "" || d.Pieces[0].Status != "match" || d.Pieces[1].Status != "danger" {
		t.Errorf("an allow group and a risky piece: %+v", r.Detail)
	}
	r = try(`{"command":"go test ./... > out.txt","group":"` + groupSavedAllow + `"}`)
	if d := r.Detail; d.Plain || !slices.Contains(d.Reasons, "redirection") {
		t.Errorf("an allow group and a redirection: %+v", d)
	}

	if code, p := api.call(http.MethodPost, "/test", `{"command":"x","group":"gnone"}`, nil); code != http.StatusNotFound {
		t.Errorf("trying with no such group: %d %v", code, p)
	}
}

// A card brought up by a rule in a group names the group; a card's "always
// deny" goes into the saved deny group, named as a person named it.
func TestAGroupsAskRuleOnTheCard(t *testing.T) {
	h := newHarness(t, scriptedTurns(textTurn("unused")))
	a := createStudioAgent(t, h, "Builder", "", "ready")
	api := rulesAPI{t: t, h: h, base: "/api/apps/" + a.ID + "/assistant/approval-rules"}
	var ask RuleGroup
	api.call(http.MethodPost, "/groups", `{"name":"部署前先问","effect":"ask"}`, &ask)
	api.call(http.MethodPost, "/groups/"+ask.ID+"/rules", `{"pattern":"^terraform apply( |$)"}`, nil)
	api.call(http.MethodPatch, "/groups/"+groupSavedDeny, `{"name":"不许做的"}`, nil)

	s := h.session(startStudioConversation(t, h, a.ID))
	s.policy.Set(ModeAuto, 0)
	done := make(chan agent.GateDecision, 1)
	go func() { done <- s.Gate().Review(context.Background(), bashReq("terraform apply -auto-approve", "")) }()
	gateID := waitForGate(t, s.Hub())
	pending := s.Hub().Snapshot().Live.PendingGates
	if len(pending) != 1 || pending[0].AskRule != "^terraform apply( |$)" || pending[0].AskGroup != ask.ID || pending[0].AskGroupName != "部署前先问" {
		t.Fatalf("the ask group's card: %+v", pending)
	}
	offered := pending[0].DenyOptions
	if err := s.Gate().Decide(gateID, Verdict{Allow: false, Remember: "rule", Rule: &offered[len(offered)-1].RuleSpec}); err != nil {
		t.Fatal(err)
	}
	<-done
	saved := s.mgr.restrictRules(s.owner, a.ID)
	if len(saved) != 1 || saved[0].Kind != RulePrefix {
		t.Fatalf("the card's deny rule: %+v", saved)
	}
	r, err := s.mgr.named(s.owner, a.ID)(SavedRule{Group: groupSavedDeny}, nil)
	if err != nil || r.GroupName != "不许做的" {
		t.Errorf("the saved rule's group name: %+v", r)
	}
}
