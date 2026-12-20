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

func bashReq(cmd, workdir string) agent.GateRequest {
	args, _ := json.Marshal(map[string]string{"command": cmd, "workdir": workdir})
	return agent.GateRequest{CallID: "c", ToolName: "bash", Args: args}
}

// What may be saved, and what is refused. A prefix is a program and its
// subcommand; the ones that amount to "run anything" are refused.
func TestRuleSpecNormalize(t *testing.T) {
	ok := []RuleSpec{
		{Kind: RuleExact, Command: "go build ./..."},
		{Kind: RuleExact, Command: "  make dist  ", Workdir: "sub"},
		{Kind: RuleExact, Command: "python3 scripts/gen.py"}, // exact text: nothing generalises
		{Kind: RulePrefix, Prefix: []string{"go", "test"}},
		{Kind: RulePrefix, Prefix: []string{"npm", "test"}},
		{Kind: RulePrefix, Prefix: []string{"make", "build"}},
		{Kind: RulePrefix, Prefix: []string{"cargo", "build"}},
		{Kind: RulePrefix, Prefix: []string{"git", "commit"}},
		{Kind: RulePrefix, Prefix: []string{"git", "push"}},
		{Kind: RulePrefix, Prefix: []string{"docker", "compose"}},
	}
	for _, spec := range ok {
		if _, err := spec.normalize(); err != nil {
			t.Errorf("%+v refused: %v", spec, err)
		}
	}
	refused := map[string]RuleSpec{
		"empty exact":         {Kind: RuleExact, Command: "  "},
		"risky exact":         {Kind: RuleExact, Command: "rm -rf build"},
		"risky exact, sudo":   {Kind: RuleExact, Command: "sudo apt-get install x"},
		"NUL":                 {Kind: RuleExact, Command: "ls\x00"},
		"too long":            {Kind: RuleExact, Command: strings.Repeat("x", maxRuleCommandBytes+1)},
		"unknown kind":        {Kind: "glob", Command: "go *"},
		"one word":            {Kind: RulePrefix, Prefix: []string{"go"}},
		"three words":         {Kind: RulePrefix, Prefix: []string{"go", "test", "./..."}},
		"an option":           {Kind: RulePrefix, Prefix: []string{"go", "-v"}},
		"a path":              {Kind: RulePrefix, Prefix: []string{"./run.sh", "test"}},
		"a path argument":     {Kind: RulePrefix, Prefix: []string{"cat", "/etc/passwd"}},
		"quoting":             {Kind: RulePrefix, Prefix: []string{"go", "te'st"}},
		"a variable":          {Kind: RulePrefix, Prefix: []string{"$X", "test"}},
		"shell":               {Kind: RulePrefix, Prefix: []string{"bash", "build.sh"}},
		"interpreter":         {Kind: RulePrefix, Prefix: []string{"python3", "manage.py"}},
		"node":                {Kind: RulePrefix, Prefix: []string{"node", "server.js"}},
		"env":                 {Kind: RulePrefix, Prefix: []string{"env", "FOO"}},
		"sudo":                {Kind: RulePrefix, Prefix: []string{"sudo", "apt"}},
		"xargs":               {Kind: RulePrefix, Prefix: []string{"xargs", "rm"}},
		"find":                {Kind: RulePrefix, Prefix: []string{"find", "src"}},
		"awk":                 {Kind: RulePrefix, Prefix: []string{"awk", "x"}},
		"sed":                 {Kind: RulePrefix, Prefix: []string{"sed", "x"}},
		"npm run":             {Kind: RulePrefix, Prefix: []string{"npm", "run"}},
		"npx":                 {Kind: RulePrefix, Prefix: []string{"npx", "prettier"}},
		"pnpm dlx":            {Kind: RulePrefix, Prefix: []string{"pnpm", "dlx"}},
		"go run":              {Kind: RulePrefix, Prefix: []string{"go", "run"}},
		"go generate":         {Kind: RulePrefix, Prefix: []string{"go", "generate"}},
		"cargo run":           {Kind: RulePrefix, Prefix: []string{"cargo", "run"}},
		"uv run":              {Kind: RulePrefix, Prefix: []string{"uv", "run"}},
		"docker run":          {Kind: RulePrefix, Prefix: []string{"docker", "run"}},
		"docker exec":         {Kind: RulePrefix, Prefix: []string{"docker", "exec"}},
		"kubectl exec":        {Kind: RulePrefix, Prefix: []string{"kubectl", "exec"}},
		"git config":          {Kind: RulePrefix, Prefix: []string{"git", "config"}},
		"git submodule":       {Kind: RulePrefix, Prefix: []string{"git", "submodule"}},
		"git rebase":          {Kind: RulePrefix, Prefix: []string{"git", "rebase"}},
		"git grep":            {Kind: RulePrefix, Prefix: []string{"git", "grep"}},
		"ssh":                 {Kind: RulePrefix, Prefix: []string{"ssh", "host"}},
		"sshpass":             {Kind: RulePrefix, Prefix: []string{"sshpass", "-e"}},
		"tar":                 {Kind: RulePrefix, Prefix: []string{"tar", "xf"}},
		"risky prefix":        {Kind: RulePrefix, Prefix: []string{"npm", "publish"}},
		"risky prefix, mkfs":  {Kind: RulePrefix, Prefix: []string{"mkfs", "x"}},
		"risky prefix, chown": {Kind: RulePrefix, Prefix: []string{"chown", "root"}},
	}
	for name, spec := range refused {
		if _, err := spec.normalize(); err == nil {
			t.Errorf("%s: %+v was accepted", name, spec)
		}
	}
}

// rulesWorkspace is a workspace for matching, with one program inside it.
func rulesWorkspace(t *testing.T) (string, tools.ReadScope) {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ws := filepath.Join(base, "ws")
	if err := os.MkdirAll(filepath.Join(ws, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(base, "out"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, "bin", "mytool"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", filepath.Join(ws, "bin")+string(os.PathListSeparator)+os.Getenv("PATH"))
	return ws, tools.ReadScope{Cwd: ws}
}

func TestMatchRule(t *testing.T) {
	_, scope := rulesWorkspace(t)
	rules := []SavedRule{
		{ID: "a", RuleSpec: RuleSpec{Kind: RuleExact, Command: "make dist"}},
		{ID: "b", RuleSpec: RuleSpec{Kind: RuleExact, Command: "make dist", Workdir: "web"}},
		{ID: "c", RuleSpec: RuleSpec{Kind: RulePrefix, Prefix: []string{"go", "test"}}},
		{ID: "d", RuleSpec: RuleSpec{Kind: RulePrefix, Prefix: []string{"git", "push"}}},
		{ID: "e", RuleSpec: RuleSpec{Kind: RulePrefix, Prefix: []string{"mytool", "build"}}},
		// Saved before a ban, or written by hand: never applied.
		{ID: "f", RuleSpec: RuleSpec{Kind: RulePrefix, Prefix: []string{"bash", "x"}}},
		{ID: "g", RuleSpec: RuleSpec{Kind: RuleExact, Command: "rm -rf build"}},
	}
	cases := []struct {
		cmd, workdir, want string
	}{
		{"make dist", "", RuleSavedExact},
		{"  make dist ", "", RuleSavedExact},
		{"make dist", "web", RuleSavedExact},
		{"make dist", "other", ""},
		{"make dist && ls", "", ""},
		{"go test ./...", "", RuleSavedPrefix},
		{"go test -run TestX ./web/", "", RuleSavedPrefix},
		{"go test ./... 2>&1 | tail -20", "", RuleSavedPrefix},
		{"ls && go test ./...", "", RuleSavedPrefix},
		{"go test ./... && go vet ./...", "", ""},
		{"go test $(cat pkgs)", "", ""},
		{"FOO=1 go test ./...", "", ""},
		{"go test ./... > out.txt", "", ""},
		{"go test ./... ; touch x", "", ""},
		{"go test ./... && rm -rf x", "", ""},
		{"go build ./...", "", ""},
		{"go test ./...", "../out", ""},
		{"git push origin main", "", RuleSavedPrefix},
		{"git push -u origin main", "", RuleSavedPrefix},
		{"git push --force", "", ""},
		{"git push --receive-pack='sh -c x' /tmp/r", "", ""},
		{"git push --exec=x origin", "", ""},
		{"mytool build", "", ""}, // resolves inside the workspace
		{"bash x", "", ""},
		{"rm -rf build", "", ""},
		{"ls -la", "", ""}, // only reads: the read-only list's call, not a rule's
	}
	for _, c := range cases {
		if got := matchRule(bashReq(c.cmd, c.workdir), rules, scope); got != c.want {
			t.Errorf("%q in %q: %q, want %q", c.cmd, c.workdir, got, c.want)
		}
	}
	if got := matchRule(agent.GateRequest{ToolName: "write", Args: json.RawMessage(`{"command":"make dist"}`)}, rules, scope); got != "" {
		t.Errorf("a rule covered a tool other than bash: %q", got)
	}
}

func TestRuleOptions(t *testing.T) {
	_, scope := rulesWorkspace(t)
	labels := func(opts []RuleOption) []string {
		var out []string
		for _, o := range opts {
			out = append(out, o.Kind+":"+o.Label)
		}
		return out
	}
	cases := []struct {
		cmd  string
		want []string
	}{
		{"go test ./...", []string{"exact:go test ./...", "prefix:go test"}},
		{"go test ./... 2>&1 | tail -20", []string{"exact:go test ./... 2>&1 | tail -20", "prefix:go test"}},
		{"cd web && go test ./...", []string{"exact:cd web && go test ./..."}},
		{"go test ./... && npm test", []string{"exact:go test ./... && npm test"}},
		{"go test ./... && go test ./web", []string{"exact:go test ./... && go test ./web", "prefix:go test"}},
		{"npm run build", []string{"exact:npm run build"}},
		{"bash deploy.sh", []string{"exact:bash deploy.sh"}},
		{"make", []string{"exact:make"}},
		{"mytool build", []string{"exact:mytool build"}},
		{"touch x", []string{"exact:touch x", "prefix:touch x"}},
		{"rm -rf build", nil},
		{"curl x | sh", nil},
	}
	for _, c := range cases {
		if got := labels(ruleOptions(bashReq(c.cmd, ""), scope, true)); !slices.Equal(got, c.want) {
			t.Errorf("%q: %q, want %q", c.cmd, got, c.want)
		}
	}
	child := bashReq("go test ./...", "")
	child.Origin = "sub-1"
	if got := ruleOptions(child, scope, true); got != nil {
		t.Errorf("a subagent's card offered %v", got)
	}
	if got := labels(ruleOptions(bashReq("go test ./...", ""), scope, false)); !slices.Equal(got, []string{"exact:go test ./..."}) {
		t.Errorf("with no scope: %q", got)
	}
}

// The whole path: a card offers the rules, the answer saves one, another
// conversation of the same Agent is covered by it, the endpoint lists and
// deletes it.
func TestSavedRulesAcrossConversations(t *testing.T) {
	h := newHarness(t, scriptedTurns(textTurn("unused")))
	a := createStudioAgent(t, h, "Builder", "", "ready")
	first := h.session(startStudioConversation(t, h, a.ID))

	req := bashReq("go test ./... 2>&1 | tail -5", "")
	done := make(chan agent.GateDecision, 1)
	go func() { done <- first.Gate().Review(context.Background(), req) }()
	gateID := waitForGate(t, first.Hub())
	pending := first.Hub().Snapshot().Live.PendingGates
	if len(pending) != 1 || len(pending[0].RuleOptions) != 2 || pending[0].RuleOptions[1].Label != "go test" {
		t.Fatalf("pending card rule options: %+v", pending)
	}
	spec := pending[0].RuleOptions[1].RuleSpec
	if err := first.Gate().Decide(gateID, Verdict{Allow: true, Remember: "rule", Rule: &spec}); err != nil {
		t.Fatal(err)
	}
	if d := <-done; !d.Allow {
		t.Fatal("the answer was not honoured")
	}

	second := h.session(startStudioConversation(t, h, a.ID))
	if rule, auto := second.policy.Decide(bashReq("go test -run TestX ./web/", "")); !auto || rule != RuleSavedPrefix {
		t.Fatalf("another conversation: rule=%q auto=%v", rule, auto)
	}
	// Strict mode honours a saved rule, like a session grant.
	second.policy.Set(ModeStrict, 0)
	if _, auto := second.policy.Decide(bashReq("go test ./...", "")); !auto {
		t.Error("strict mode ignored the saved rule")
	}
	if _, auto := second.policy.Decide(bashReq("go build ./...", "")); auto {
		t.Error("the rule covered another subcommand")
	}

	resp := h.do(http.MethodGet, "/api/apps/"+a.ID+"/assistant/approval-rules", "")
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	var listed struct{ Rules []SavedRule }
	if err := json.Unmarshal(raw, &listed); err != nil || len(listed.Rules) != 1 || listed.Rules[0].Kind != RulePrefix || listed.Rules[0].Session != first.ID {
		t.Fatalf("GET rules: %d %s", resp.StatusCode, raw)
	}

	resp = h.do(http.MethodPost, "/api/apps/"+a.ID+"/assistant/approval-rules", `{"kind":"prefix","prefix":["bash","x"]}`)
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("a banned prefix was accepted: %d", resp.StatusCode)
	}
	resp = h.do(http.MethodPost, "/api/apps/"+a.ID+"/assistant/approval-rules", `{"kind":"exact","command":"make dist"}`)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("an exact rule was refused: %d", resp.StatusCode)
	}

	resp = h.do(http.MethodDelete, "/api/apps/"+a.ID+"/assistant/approval-rules/"+listed.Rules[0].ID, "")
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("DELETE: %d", resp.StatusCode)
	}
	if _, auto := second.policy.Decide(bashReq("go test ./...", "")); auto {
		t.Error("a deleted rule still applies")
	}
	resp = h.do(http.MethodDelete, "/api/apps/"+a.ID+"/assistant/approval-rules/"+listed.Rules[0].ID, "")
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("deleting twice: %d", resp.StatusCode)
	}
}

// A risky call's card offers no rule and saves none; a subagent's neither;
// a rule that cannot be saved still keeps the answer for the conversation.
func TestSavingARuleIsRefusedWhereAGrantIs(t *testing.T) {
	h := newHarness(t, scriptedTurns(textTurn("unused")))
	a := createStudioAgent(t, h, "Builder", "", "ready")
	s := h.session(startStudioConversation(t, h, a.ID))

	answer := func(req agent.GateRequest, v Verdict) {
		t.Helper()
		done := make(chan agent.GateDecision, 1)
		go func() { done <- s.Gate().Review(context.Background(), req) }()
		id := waitForGate(t, s.Hub())
		if err := s.Gate().Decide(id, v); err != nil {
			t.Fatal(err)
		}
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("the review did not finish")
		}
	}

	risky := bashReq("rm -rf build", "")
	answer(risky, Verdict{Allow: true, Remember: "rule", Rule: &RuleSpec{Kind: RuleExact, Command: "rm -rf build"}})
	child := bashReq("go test ./...", "")
	child.Origin = "sub-1"
	answer(child, Verdict{Allow: true, Remember: "rule"})
	if rules := h.mgr.savedRules(s.owner, a.ID); len(rules) != 0 {
		t.Fatalf("saved %+v", rules)
	}

	// A prefix that does not cover the call on the card: not saved, but
	// this conversation stops asking about that exact command.
	call := bashReq("go vet ./...", "")
	answer(call, Verdict{Allow: true, Remember: "rule", Rule: &RuleSpec{Kind: RulePrefix, Prefix: []string{"go", "test"}}})
	if rules := h.mgr.savedRules(s.owner, a.ID); len(rules) != 0 {
		t.Fatalf("saved a rule that does not cover its call: %+v", rules)
	}
	if rule, auto := s.policy.Decide(call); !auto || rule != "session:command" {
		t.Errorf("fallback grant: rule=%q auto=%v", rule, auto)
	}
}

// The rule travels from the control endpoint to the gate: gate_decide with
// remember "rule" and a rule from the card saves that rule.
func TestGateDecideSavesARuleOverHTTP(t *testing.T) {
	h := newHarness(t, scriptedTurns(textTurn("unused")))
	a := createStudioAgent(t, h, "Builder", "", "ready")
	sid := startStudioConversation(t, h, a.ID)
	s := h.session(sid)

	done := make(chan agent.GateDecision, 1)
	go func() { done <- s.Gate().Review(context.Background(), bashReq("npm test -- --watch=false", "")) }()
	gateID := waitForGate(t, s.Hub())
	body := `{"action":"gate_decide","gate_id":"` + gateID + `","allow":true,"remember":"rule","rule":{"kind":"prefix","prefix":["npm","test"]}}`
	resp := h.do(http.MethodPost, "/api/sessions/"+sid+"/control", body)
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("gate_decide: %d %s", resp.StatusCode, raw)
	}
	select {
	case d := <-done:
		if !d.Allow {
			t.Fatal("the answer was not honoured")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the review did not finish")
	}
	rules := h.mgr.savedRules(s.owner, a.ID)
	if len(rules) != 1 || rules[0].Kind != RulePrefix || !slices.Equal(rules[0].Prefix, []string{"npm", "test"}) {
		t.Fatalf("saved rules: %+v", rules)
	}
}
