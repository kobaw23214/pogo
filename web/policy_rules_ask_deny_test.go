package web

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yosukeno/pogo/agent"
	"github.com/yosukeno/pogo/tools"
)

// Ask and deny rules only narrow: the program alone may be named, nothing is
// banned, and a risky command may be named. An unknown effect is refused.
func TestAskAndDenyRuleSpecs(t *testing.T) {
	for _, effect := range []string{EffectAsk, EffectDeny} {
		ok := []RuleSpec{
			{Kind: RulePrefix, Prefix: []string{"curl"}},
			{Kind: RulePrefix, Prefix: []string{"git", "push"}},
			{Kind: RulePrefix, Prefix: []string{"npm", "publish"}}, // risky as an allow
			{Kind: RulePrefix, Prefix: []string{"bash"}},           // banned as an allow
			{Kind: RulePrefix, Prefix: []string{"sudo"}},
			{Kind: RuleExact, Command: "rm -rf build"}, // risky as an allow
		}
		for _, spec := range ok {
			spec.Effect = effect
			got, err := spec.normalize()
			if err != nil {
				t.Errorf("%s %+v refused: %v", effect, spec, err)
			} else if got.Effect != effect {
				t.Errorf("%s %+v stored as %q", effect, spec, got.Effect)
			}
		}
		refused := []RuleSpec{
			{Kind: RulePrefix},
			{Kind: RulePrefix, Prefix: []string{"git", "push", "origin"}},
			{Kind: RulePrefix, Prefix: []string{"./deploy.sh"}},
			{Kind: RulePrefix, Prefix: []string{"git", "--force"}},
			{Kind: RuleExact, Command: " "},
		}
		for _, spec := range refused {
			spec.Effect = effect
			if _, err := spec.normalize(); err == nil {
				t.Errorf("%s %+v was accepted", effect, spec)
			}
		}
	}
	if _, err := (RuleSpec{Kind: RulePrefix, Prefix: []string{"curl"}, Effect: "maybe"}).normalize(); err == nil {
		t.Error("an unknown effect was accepted")
	}
	// "allow" is stored as it always was: without the field.
	if got, err := (RuleSpec{Kind: RulePrefix, Prefix: []string{"go", "test"}, Effect: "allow"}).normalize(); err != nil || got.Effect != EffectAllow {
		t.Errorf("allow: %+v %v", got, err)
	}
	// One word is still not an allow rule.
	if _, err := (RuleSpec{Kind: RulePrefix, Prefix: []string{"curl"}}).normalize(); err == nil {
		t.Error("a one-word allow rule was accepted")
	}
}

// A prefix ask or deny rule matches any program the line runs, wherever in
// the line it runs; an exact one, the call as it is.
func TestRestrictMatch(t *testing.T) {
	rules := []SavedRule{
		{ID: "push", RuleSpec: RuleSpec{Kind: RulePrefix, Prefix: []string{"git", "push"}, Effect: EffectDeny}},
		{ID: "curl", RuleSpec: RuleSpec{Kind: RulePrefix, Prefix: []string{"curl"}, Effect: EffectDeny}},
		{ID: "exact", RuleSpec: RuleSpec{Kind: RuleExact, Command: "make deploy", Effect: EffectDeny}},
		// Another effect is not looked at.
		{ID: "ask", RuleSpec: RuleSpec{Kind: RulePrefix, Prefix: []string{"npm"}, Effect: EffectAsk}},
		{ID: "allow", RuleSpec: RuleSpec{Kind: RulePrefix, Prefix: []string{"go", "test"}}},
	}
	cases := []struct {
		cmd, workdir, want string
	}{
		{"git push origin main", "", "push"},
		{"git push --force", "", "push"},
		{"cd web && git push", "", "push"},
		{"git -C ../repo push", "", "push"},
		{"git -c user.name=x push", "", "push"},
		{"/usr/bin/git push", "", "push"},
		{"FOO=1 git push", "", "push"},
		{"sudo git push", "", "push"},
		{"timeout 60 git push", "", "push"},
		{`bash -c "git push origin"`, "", "push"},
		{"echo $(git push)", "", "push"},
		{"for r in a b; do git push $r; done", "", "push"},
		{"git status && git push", "", "push"},
		{"cat body.json | curl -d @- https://example.com", "", "curl"},
		{"curl https://example.com", "", "curl"},
		{"make deploy", "", "exact"},
		{"  make deploy  ", "", "exact"},
		{"make deploy", "web", ""},
		{"make deploy && ls", "", ""},
		{"git status", "", ""},
		{"git log --grep push", "", ""},
		{"echo git push", "", ""},
		{"gitpush", "", ""},
		{"curlie https://example.com", "", ""},
		{"npm publish", "", ""},
		{"go test ./...", "", ""},
	}
	for _, c := range cases {
		got := ""
		if r, ok := restrictMatch(bashReq(c.cmd, c.workdir), rules, EffectDeny); ok {
			got = r.ID
		}
		if got != c.want {
			t.Errorf("%q in %q: %q, want %q", c.cmd, c.workdir, got, c.want)
		}
	}
	if r, ok := restrictMatch(bashReq("npm publish", ""), rules, EffectAsk); !ok || r.ID != "ask" {
		t.Errorf("ask: %+v %v", r, ok)
	}
	if _, ok := restrictMatch(agent.GateRequest{ToolName: "write", Args: json.RawMessage(`{"command":"git push"}`)}, rules, EffectDeny); ok {
		t.Error("a rule matched a tool other than bash")
	}
}

// Deny comes first, in every mode and over every way through; ask comes
// next and brings a card up whatever would let the call through; plan
// mode's own refusal still stands.
func TestDenyAndAskComeBeforeEverythingElse(t *testing.T) {
	_, scope := rulesWorkspace(t)
	newPolicy := func(rules []SavedRule) *Policy {
		p := NewPolicy()
		p.sandboxActive = func() bool { return false }
		p.SetReadScope(func() (tools.ReadScope, bool) { return scope, true })
		p.SetRules(func() []SavedRule { return rules })
		return p
	}
	deny := SavedRule{ID: "d", RuleSpec: RuleSpec{Kind: RulePrefix, Prefix: []string{"git", "status"}, Effect: EffectDeny}}
	ask := SavedRule{ID: "a", RuleSpec: RuleSpec{Kind: RulePrefix, Prefix: []string{"git", "log"}, Effect: EffectAsk}}
	allowLog := SavedRule{ID: "l", RuleSpec: RuleSpec{Kind: RulePrefix, Prefix: []string{"git", "log"}}}
	status, log, other := bashReq("git status", ""), bashReq("git log -3", ""), bashReq("git diff", "")

	// Every way a call gets through without a card, one at a time.
	ways := map[string]func(p *Policy, req agent.GateRequest){
		"the default mode (read-only list)": func(p *Policy, _ agent.GateRequest) {},
		"strict mode":                       func(p *Policy, _ agent.GateRequest) { p.Set(ModeStrict, 0) },
		"auto mode":                         func(p *Policy, _ agent.GateRequest) { p.Set(ModeAuto, 0) },
		"a grant for the tool":              func(p *Policy, _ agent.GateRequest) { p.AllowTool("bash") },
		"a grant for the command":           func(p *Policy, req agent.GateRequest) { p.AllowToolCommand("bash", grantKeyOf(req.Args)) },
		"a boundary without the network":    func(p *Policy, _ agent.GateRequest) { p.SetBoundary(true, false) },
	}
	for name, way := range ways {
		// Control: without ask and deny rules each of these lets the
		// command through (strict mode only on the strength of a grant or
		// a rule, so it is given the allow rule).
		p := newPolicy([]SavedRule{allowLog, {ID: "s", RuleSpec: RuleSpec{Kind: RuleExact, Command: "git status"}}})
		way(p, status)
		way(p, log)
		if _, auto, _ := p.Check(log); !auto {
			t.Errorf("%s: control: git log was not let through", name)
		}

		p = newPolicy([]SavedRule{deny, ask, allowLog, {ID: "s", RuleSpec: RuleSpec{Kind: RuleExact, Command: "git status"}}})
		way(p, status)
		way(p, log)
		rule, auto, refusal := p.Check(status)
		if auto || rule != RuleSavedDeny || !strings.Contains(refusal, `"git status"`) {
			t.Errorf("%s: deny: rule=%q auto=%v refusal=%q", name, rule, auto, refusal)
		}
		if _, auto, refusal := p.Check(log); auto || refusal != "" {
			t.Errorf("%s: ask: auto=%v refusal=%q, want a card", name, auto, refusal)
		}
		if r, ok := p.AskRule(log); !ok || r.ID != "a" {
			t.Errorf("%s: AskRule: %+v %v", name, r, ok)
		}
		// A call neither rule names is decided as before. (Whether git diff
		// only reads depends on where the test runs: inside a git checkout,
		// git reads its configuration. Both sides are given the same way.)
		way(p, other)
		pc := newPolicy([]SavedRule{allowLog})
		way(pc, other)
		_, wantAuto, _ := pc.Check(other)
		if _, auto, _ := p.Check(other); auto != wantAuto {
			t.Errorf("%s: an unnamed call: auto=%v, without the rules %v", name, auto, wantAuto)
		}
	}

	// Plan mode: deny refuses with its own reason; ask brings a card up for
	// what plan mode would let through (a command that only reads, wherever
	// the test runs: not git); plan mode's refusal stands for the rest.
	askLs := SavedRule{ID: "ls", RuleSpec: RuleSpec{Kind: RulePrefix, Prefix: []string{"ls"}, Effect: EffectAsk}}
	p := newPolicy([]SavedRule{deny, ask, askLs, {ID: "t", RuleSpec: RuleSpec{Kind: RulePrefix, Prefix: []string{"touch"}, Effect: EffectAsk}}})
	p.Set(ModePlan, 0)
	if rule, _, refusal := p.Check(status); rule != RuleSavedDeny || refusal == PlanRefusal || refusal == "" {
		t.Errorf("plan mode, deny: rule=%q refusal=%q", rule, refusal)
	}
	if _, auto, refusal := p.Check(bashReq("ls -la", "")); auto || refusal != "" {
		t.Errorf("plan mode, ask on a read: auto=%v refusal=%q, want a card", auto, refusal)
	}
	if _, _, refusal := p.Check(bashReq("touch x", "")); refusal != PlanRefusal {
		t.Errorf("plan mode, ask on a change: refusal=%q, want plan mode's", refusal)
	}
}

// Through the gate: an ask rule's card names it and offers nothing to save;
// a refusal saves "always deny", and the next such call is refused without a
// card; the endpoint lists, adds and deletes rules of the three effects, in
// two files, and the one older servers read holds allow rules only.
func TestAskAndDenyRulesThroughTheGateAndTheEndpoint(t *testing.T) {
	h := newHarness(t, scriptedTurns(textTurn("unused")))
	a := createStudioAgent(t, h, "Builder", "", "ready")
	s := h.session(startStudioConversation(t, h, a.ID))
	base := "/api/apps/" + a.ID + "/assistant/approval-rules"
	post := func(body string) (int, SavedRule) {
		t.Helper()
		resp := h.do(http.MethodPost, base, body)
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		var r SavedRule
		_ = json.Unmarshal(raw, &r)
		return resp.StatusCode, r
	}

	// An ask rule, added through the list, in auto mode.
	if code, r := post(`{"kind":"prefix","prefix":["npm","publish"],"effect":"ask"}`); code != http.StatusOK || r.Effect != EffectAsk {
		t.Fatalf("POST ask: %d %+v", code, r)
	}
	s.policy.Set(ModeAuto, 0)
	done := make(chan agent.GateDecision, 1)
	go func() { done <- s.Gate().Review(context.Background(), bashReq("npm publish --dry-run", "")) }()
	gateID := waitForGate(t, s.Hub())
	pending := s.Hub().Snapshot().Live.PendingGates
	if len(pending) != 1 || pending[0].AskRule != "npm publish" || len(pending[0].RuleOptions) != 0 {
		t.Fatalf("the ask rule's card: %+v", pending)
	}
	// It may still offer "always deny", which comes before the ask rule.
	if labels := optionLabels(pending[0].DenyOptions); !slices.Equal(labels, []string{"exact:npm publish --dry-run", "prefix:npm publish"}) {
		t.Errorf("the ask rule's card offers to deny %q", labels)
	}
	// The run summary a hidden page reads names the rule too.
	resp := h.do(http.MethodGet, "/api/sessions/runs?ids="+s.ID, "")
	var runs struct {
		Runs map[string]runBrief `json:"runs"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&runs); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if g := runs.Runs[s.ID].Gates; len(g) != 1 || g[0].AskRule != "npm publish" {
		t.Errorf("the run summary of the ask rule's card: %+v", runs.Runs[s.ID])
	}
	if err := s.Gate().Decide(gateID, Verdict{Allow: true}); err != nil {
		t.Fatal(err)
	}
	if d := <-done; !d.Allow {
		t.Fatal("the answer was not honoured")
	}

	// A refusal that saves "always deny": the one the card offers, as the
	// page sends it back.
	s.policy.Set(ModeStandard, 0)
	go func() { done <- s.Gate().Review(context.Background(), bashReq("git push origin main", "")) }()
	gateID = waitForGate(t, s.Hub())
	offered := s.Hub().Snapshot().Live.PendingGates[0].DenyOptions
	if labels := optionLabels(offered); !slices.Equal(labels, []string{"exact:git push origin main", "prefix:git push"}) {
		t.Fatalf("the card offers to deny %q", labels)
	}
	if err := s.Gate().Decide(gateID, Verdict{Allow: false, Remember: "rule", Rule: &offered[1].RuleSpec}); err != nil {
		t.Fatal(err)
	}
	if d := <-done; d.Allow {
		t.Fatal("a refusal let the call through")
	}
	// The next one, in another conversation of the Agent, in auto mode: no card.
	other := h.session(startStudioConversation(t, h, a.ID))
	other.policy.Set(ModeAuto, 0)
	reviewed := make(chan agent.GateDecision, 1)
	go func() { reviewed <- other.Gate().Review(context.Background(), bashReq("cd repo && git push", "")) }()
	select {
	case d := <-reviewed:
		if d.Allow || !strings.Contains(d.Reason, `"git push"`) {
			t.Fatalf("the deny rule: %+v", d)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a call the deny rule names waited for a card")
	}
	// A deny rule that does not cover the call on the card is not saved.
	go func() { done <- s.Gate().Review(context.Background(), bashReq("git fetch", "")) }()
	gateID = waitForGate(t, s.Hub())
	if err := s.Gate().Decide(gateID, Verdict{Allow: false, Remember: "rule", Rule: &RuleSpec{Kind: RulePrefix, Prefix: []string{"rm"}, Effect: EffectDeny}}); err != nil {
		t.Fatal(err)
	}
	<-done
	// An answer that allows never saves a deny rule: the call runs, and only
	// this conversation stops asking about it.
	go func() { done <- s.Gate().Review(context.Background(), bashReq("git fetch --all", "")) }()
	gateID = waitForGate(t, s.Hub())
	if err := s.Gate().Decide(gateID, Verdict{Allow: true, Remember: "rule", Rule: &RuleSpec{Kind: RulePrefix, Prefix: []string{"git", "fetch"}, Effect: EffectDeny}}); err != nil {
		t.Fatal(err)
	}
	if d := <-done; !d.Allow {
		t.Fatal("the answer was not honoured")
	}
	if rule, auto := s.policy.Decide(bashReq("git fetch --all", "")); !auto || rule != "session:command" {
		t.Errorf("an allow answer with a deny rule: rule=%q auto=%v, want this conversation's grant", rule, auto)
	}
	// Nor does a refusal ever save an allow.
	go func() { done <- s.Gate().Review(context.Background(), bashReq("go vet ./...", "")) }()
	gateID = waitForGate(t, s.Hub())
	if err := s.Gate().Decide(gateID, Verdict{Allow: false, Remember: "rule", Rule: &RuleSpec{Kind: RulePrefix, Prefix: []string{"go", "vet"}}}); err != nil {
		t.Fatal(err)
	}
	<-done

	// The list.
	resp = h.do(http.MethodGet, base, "")
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	var listed struct{ Rules, Ask, Deny []SavedRule }
	if err := json.Unmarshal(raw, &listed); err != nil || len(listed.Rules) != 0 || len(listed.Ask) != 1 || len(listed.Deny) != 1 ||
		!slices.Equal(listed.Deny[0].Prefix, []string{"git", "push"}) || listed.Deny[0].Session != s.ID {
		t.Fatalf("GET: %d %s", resp.StatusCode, raw)
	}
	if code, _ := post(`{"kind":"prefix","prefix":["go","test"]}`); code != http.StatusOK {
		t.Fatalf("POST allow: %d", code)
	}
	if code, _ := post(`{"kind":"prefix","prefix":["curl"],"effect":"block"}`); code != http.StatusBadRequest {
		t.Errorf("an unknown effect: %d", code)
	}

	// The file servers from before ask and deny read holds the allow rule
	// only; the other two are in a file of their own.
	allowPath, _ := h.mgr.rulesPathFor(s.owner, a.ID, EffectAllow)
	restrictPath, _ := h.mgr.rulesPathFor(s.owner, a.ID, EffectDeny)
	if allowPath == restrictPath {
		t.Fatalf("one file for every effect: %s", allowPath)
	}
	var old rulesFile
	if data, err := os.ReadFile(allowPath); err != nil || json.Unmarshal(data, &old) != nil {
		t.Fatalf("reading %s: %v", filepath.Base(allowPath), err)
	}
	if len(old.Rules) != 1 || old.Rules[0].Effect != "" || !slices.Equal(old.Rules[0].Prefix, []string{"go", "test"}) {
		t.Errorf("%s holds %+v", filepath.Base(allowPath), old.Rules)
	}
	if data, err := os.ReadFile(restrictPath); err != nil || !strings.Contains(string(data), `"deny"`) || !strings.Contains(string(data), `"ask"`) {
		t.Errorf("%s: %s %v", filepath.Base(restrictPath), data, err)
	}

	// Deleting a deny rule lets the call be asked about again.
	resp = h.do(http.MethodDelete, base+"/"+listed.Deny[0].ID, "")
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("DELETE deny: %d", resp.StatusCode)
	}
	other.policy.Set(ModeStandard, 0)
	if _, _, refusal := other.policy.Check(bashReq("git push", "")); refusal != "" {
		t.Errorf("a deleted deny rule still refuses: %q", refusal)
	}
	resp = h.do(http.MethodDelete, base+"/"+listed.Ask[0].ID, "")
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("DELETE ask: %d", resp.StatusCode)
	}
	if _, ok := other.policy.AskRule(bashReq("npm publish", "")); ok {
		t.Error("a deleted ask rule still asks")
	}
}

// A rule never keeps a credential: the card does not offer a rule that would
// keep one, an answer that asks for it anyway is kept for this conversation
// only, and the endpoint refuses it. Before this, the exact command was
// offered and written to the rules file, token and all.
func TestARuleNeverKeepsACredential(t *testing.T) {
	h := newHarness(t, scriptedTurns(textTurn("unused")))
	a := createStudioAgent(t, h, "Builder", "", "ready")
	s := h.session(startStudioConversation(t, h, a.ID))
	const token = "ghp_0123456789abcdefghijklmnopqrstuvwxyzAB"
	call := bashReq(`curl -H "Authorization: Bearer `+token+`" https://api.example.com/repos`, "")

	done := make(chan agent.GateDecision, 1)
	go func() { done <- s.Gate().Review(context.Background(), call) }()
	gateID := waitForGate(t, s.Hub())
	pending := s.Hub().Snapshot().Live.PendingGates
	if len(pending) != 1 {
		t.Fatalf("pending: %+v", pending)
	}
	for _, o := range append(pending[0].RuleOptions, pending[0].DenyOptions...) {
		if strings.Contains(o.Label, token) || strings.Contains(o.Command, token) {
			t.Errorf("the card offers to save the credential: %+v", o)
		}
	}
	// "Always deny" is still offered for the program.
	if labels := optionLabels(pending[0].DenyOptions); !slices.Equal(labels, []string{"prefix:curl"}) {
		t.Errorf("the card offers to deny %q, want curl alone", labels)
	}
	// The page asks for the exact rule anyway (no rule given).
	if err := s.Gate().Decide(gateID, Verdict{Allow: true, Remember: "rule"}); err != nil {
		t.Fatal(err)
	}
	if d := <-done; !d.Allow {
		t.Fatal("the answer was not honoured")
	}
	allowPath, _ := h.mgr.rulesPathFor(s.owner, a.ID, EffectAllow)
	if data, _ := os.ReadFile(allowPath); strings.Contains(string(data), token) {
		t.Fatalf("the rules file keeps the credential:\n%s", data)
	}
	if rule, auto := s.policy.Decide(call); !auto || rule != "session:command" {
		t.Errorf("this conversation: rule=%q auto=%v, want its own grant", rule, auto)
	}

	// Through the endpoint, of every effect.
	for _, body := range []string{
		`{"kind":"exact","command":"git clone https://bot:` + token + `@github.com/o/r.git"}`,
		`{"kind":"exact","command":"GITHUB_TOKEN=` + token + ` gh pr list","effect":"deny"}`,
		`{"kind":"exact","command":"mysql -uroot -phunter2 app","effect":"ask"}`,
		`{"kind":"prefix","prefix":["vault","` + token + `"],"effect":"deny"}`,
	} {
		resp := h.do(http.MethodPost, "/api/apps/"+a.ID+"/assistant/approval-rules", body)
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		// With a code the page words itself.
		var refused struct{ Error, Code string }
		_ = json.Unmarshal(raw, &refused)
		if resp.StatusCode != http.StatusBadRequest || !strings.Contains(refused.Error, "credential") || refused.Code != "rule_secret" {
			t.Errorf("%s: %d %s", body, resp.StatusCode, raw)
		}
	}
	for _, path := range []string{allowPath} {
		restrict, _ := h.mgr.rulesPathFor(s.owner, a.ID, EffectDeny)
		for _, p := range []string{path, restrict} {
			if data, _ := os.ReadFile(p); strings.Contains(string(data), token) || strings.Contains(string(data), "hunter2") {
				t.Errorf("%s keeps a credential:\n%s", filepath.Base(p), data)
			}
		}
	}
	// What carries none is saved as before.
	resp := h.do(http.MethodPost, "/api/apps/"+a.ID+"/assistant/approval-rules", `{"kind":"exact","command":"curl https://api.example.com/health"}`)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("a command without a credential: %d", resp.StatusCode)
	}
}

func optionLabels(opts []RuleOption) []string {
	var out []string
	for _, o := range opts {
		out = append(out, o.Kind+":"+o.Label)
	}
	return out
}

// What "always deny" a card offers: the exact command, and the program the
// line runs, past its wrappers and the shell's own words, with its
// subcommand when one follows it — up to two programs; each is what the deny
// rule, once saved, matches. Never one that keeps a credential.
func TestDenyOptions(t *testing.T) {
	_, scope := rulesWorkspace(t)
	const token = "ghp_0123456789abcdefghijklmnopqrstuvwxyzAB"
	cases := []struct {
		cmd  string
		want []string
	}{
		{"git push origin main", []string{"exact:git push origin main", "prefix:git push"}},
		// Risky: a deny rule only narrows.
		{"git push --force origin main", []string{"exact:git push --force origin main", "prefix:git push"}},
		{"rm -rf build", []string{"exact:rm -rf build", "prefix:rm"}},
		{"git -C web push", []string{"exact:git -C web push", "prefix:git push"}},
		{"sudo git push", []string{"exact:sudo git push", "prefix:git push"}},
		{`bash -c "npm publish"`, []string{`exact:bash -c "npm publish"`, "prefix:npm publish"}},
		{"cd web && npm publish", []string{"exact:cd web && npm publish", "prefix:npm publish"}},
		// A program that only reads is not offered; a substitution is its own program.
		{"ls && git push", []string{"exact:ls && git push", "prefix:git push"}},
		{"make deploy", []string{"exact:make deploy", "prefix:make deploy"}},
		{"echo $(git push)", []string{"exact:echo $(git push)", "prefix:git push"}},
		{"curl https://example.com/x", []string{"exact:curl https://example.com/x", "prefix:curl"}},
		{"git add . && git push", []string{"exact:git add . && git push", "prefix:git add", "prefix:git push"}},
		// More programs than a card offers one by one.
		{"git add . && git commit -m x && git push", []string{"exact:git add . && git commit -m x && git push"}},
		{`curl -H "Authorization: Bearer ` + token + `" https://api.example.com`, []string{"prefix:curl"}},
	}
	for _, c := range cases {
		got := denyOptions(bashReq(c.cmd, ""), scope, true)
		if labels := optionLabels(got); !slices.Equal(labels, c.want) {
			t.Errorf("%q: %q, want %q", c.cmd, labels, c.want)
		}
		req := bashReq(c.cmd, "")
		for _, o := range got {
			if o.Effect != EffectDeny {
				t.Errorf("%q: %+v is not a deny rule", c.cmd, o)
			}
			if _, ok := restrictMatch(req, []SavedRule{{RuleSpec: o.RuleSpec}}, EffectDeny); !ok {
				t.Errorf("%q: the offered %+v would not refuse it", c.cmd, o)
			}
		}
	}
	if opts := denyOptions(agent.GateRequest{ToolName: "write", Args: json.RawMessage(`{"path":"x"}`)}, scope, true); opts != nil {
		t.Errorf("a file change: %+v", opts)
	}
}

func TestCommandCarriesSecret(t *testing.T) {
	secret := []string{
		`curl -H "Authorization: Bearer abcdef0123456789" https://api.example.com`,
		`curl -H 'X-Api-Key: 0123456789abcdef' https://api.example.com`,
		`curl -u alice:s3cret https://example.com`,
		`curl --user=alice:s3cret https://example.com`,
		`git clone https://alice:s3cret@example.com/r.git`,
		`git push https://x-access-token:abc@github.com/o/r.git`,
		`curl "https://example.com/x?access_token=abc123"`,
		`GITHUB_TOKEN=abc123 gh pr list`,
		`export OPENAI_API_KEY=abc123`,
		`PGPASSWORD=hunter2 psql -h db app`,
		`mysql -uroot -phunter2 app`,
		`tool --password hunter2`,
		`tool --api-key=abc123`,
		`kubectl create secret generic app --from-literal=password=hunter2`,
		`docker build --build-arg=NPM_TOKEN=abc123 .`,
		`echo sk-ant-api03-0123456789abcdefghijABCDEF`,
		`aws configure set aws_access_key_id AKIAABCDEFGHIJKLMNOP`,
		`echo 0123456789abcdef0123456789abcdef.ABCDEFGHIJ012345`,
		`curl -H "Authorization: Bearer eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NSJ9.c2lnbmF0dXJlc2ln"`,
		`printf '%s' "-----BEGIN OPENSSH ` + `PRIVATE KEY-----"`,
		`curl -H "Authorization: Bearer abc`, // the parser gives up; read the crude way
	}
	for _, cmd := range secret {
		if !commandCarriesSecret(cmd) {
			t.Errorf("not seen: %s", cmd)
		}
	}
	clean := []string{
		`go test ./...`,
		`git push -u origin main`,
		`curl https://example.com/health`,
		`curl -u "$USER:$TOKEN" https://example.com`,
		`docker run -u 1000:1000 image`,
		`sudo -u postgres psql`,
		`GITHUB_TOKEN=$GITHUB_TOKEN gh pr list`,
		`curl -H "Authorization: Bearer $TOKEN" https://api.example.com`,
		`grep -r max_tokens src/`,
		`git log --format=%H -1`,
		`echo 0123456789abcdef0123456789abcdef01234567`, // a commit id
		`mysql -u root -p app`,                          // asks for the password
		`kubectl create configmap app --from-literal=mode=fast`,
		`docker build --build-arg=NPM_TOKEN=$NPM_TOKEN .`,
	}
	for _, cmd := range clean {
		if commandCarriesSecret(cmd) {
			t.Errorf("seen in a command that carries none: %s", cmd)
		}
	}
}
