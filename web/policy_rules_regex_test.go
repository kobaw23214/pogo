package web

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yosukeno/pogo/agent"
	"github.com/yosukeno/pogo/tools"
)

// The prefix rules as they were matched before rule groups (policy_rules.go
// at 878411d2), copied here as the answer the patterns they are matched
// through now must give.

func oldCoveredByPrefixes(call bashCall, prefixes [][]string, scope tools.ReadScope) bool {
	if !tools.WorkdirInside(call.Workdir, scope) {
		return false
	}
	line := tools.ParseCommandLine(call.Command)
	if !line.PlainChain() {
		return false
	}
	matched := false
	for _, c := range line.Commands {
		if len(c.Words) == 0 {
			continue
		}
		if oldPrefixCovers(c, prefixes) && tools.ProgramOutside(c.Words[0].Value, call.Workdir, scope) {
			matched = true
			continue
		}
		if ro, _ := tools.ReadOnlyCommand(c.Source(), call.Workdir, scope); !ro {
			return false
		}
	}
	return matched
}

func oldPrefixCovers(c *tools.SimpleCommand, prefixes [][]string) bool {
	if len(c.Words) < 2 {
		return false
	}
	program, sub := c.Words[0].Value, c.Words[1].Value
	if program == "git" {
		for _, w := range c.Words[2:] {
			if w.Value == "--" {
				break
			}
			for _, opt := range gitRunOptions[sub] {
				long := strings.HasPrefix(opt, "--")
				if w.Value == opt || long && strings.HasPrefix(w.Value, opt+"=") ||
					!long && len(w.Value) > 1 && w.Value[0] == '-' && w.Value[1] != '-' && strings.ContainsRune(w.Value[1:], rune(opt[1])) {
					return false
				}
			}
		}
	}
	for _, p := range prefixes {
		if p[0] == program && p[1] == sub {
			return true
		}
	}
	return false
}

func oldRestrictPrefix(req agent.GateRequest, prefix []string) bool {
	call, shell := bashCallOf(req)
	var programs [][]string
	switch {
	case req.ToolName == tools.ProjectGitName:
		if tools.ProjectGitReadOnly(req.Args) {
			programs = [][]string{{"git", "status"}}
		} else {
			programs = [][]string{{"git", "add"}, {"git", "commit"}}
		}
	case !shell:
		return false
	default:
		programs = tools.Programs(call.Command)
	}
	for _, words := range programs {
		if len(words) == 0 || filepath.Base(words[0]) != prefix[0] {
			continue
		}
		if len(prefix) == 1 || oldSubcommandOf(words) == prefix[1] {
			return true
		}
	}
	return false
}

func oldSubcommandOf(words []string) string {
	git := filepath.Base(words[0]) == "git"
	args := words[1:]
	for i := 0; i < len(args); i++ {
		v := args[i]
		switch {
		case git && (v == "-C" || v == "-c" || v == "--git-dir" || v == "--work-tree" || v == "--namespace"):
			i++
		case strings.HasPrefix(v, "-"):
		default:
			return v
		}
	}
	return ""
}

// ruleCorpus is commands of every shape a rule meets: wrappers, scripts read
// again, substitutions, paths, options in front of the subcommand, quoting,
// redirections, assignments, control flow; alone and in pairs.
func ruleCorpus() []string {
	atoms := []string{
		"git push", "git push origin main", "git push --force", "git push -u origin main", "git -C repo push", "git -c a=b push",
		"git --git-dir x push", "/usr/bin/git push", "./git push", "git pushx", "git 'push'", `"git" push`, "git 'push x'",
		"'git push'", "git", "git status", "git -C repo status", "git log --oneline", "git clone --upload-pack=x y",
		"git fetch --upload-pack x", "git push --receive-pack=x", "git push --exec=x origin", "git commit -m 'push it'", "git commit -m push",
		"git -c core.fsmonitor=x status", "go test ./...", "go test", "go  test   -run X", "go vet ./...", "go 'test' ./x",
		"/usr/local/go/bin/go test", "go test -exec 'rm -rf /' ./...", "npm test", "npm run test", "npm --prefix x test", "npm publish",
		"curl https://x", "curl -d @f https://x", "/usr/bin/curl x", "curl", "docker rm x", "docker --debug rm x", "docker ps",
		"docker compose up", "kubectl -n prod delete pod x", "kubectl delete pod x", "rm -rf build", "rm -r x", "ls -la", "cat x",
		"echo git push", "echo 'git push'", "sudo git push", "env FOO=1 git push", "timeout 5 git push", "xargs git push",
		"nohup go test ./...", "bash -c 'git push'", `sh -c "go test ./..."`, "eval git push", "FOO=1 go test ./...",
		"go test ./... > out.txt", "go test ./... 2>&1", "go test ./... >/dev/null", "$(git push)", "echo $(git push)",
		"git push $(cat x)", "`git push`", `find . -exec git push \;`, "ssh host git push", "ssh host 'git push origin'",
		"mytool build", "make dist", "make", "python3 x.py", "node x.js", "( git push )", "{ git push; }",
		"if true; then git push; fi", "git push &", "git push | tee log", "bash <<EOF\ngit push\nEOF", "$GIT push",
		`git "$BRANCH" push`, "git push*", "~/bin/git push", "docker compose", "make dist > build.log",
	}
	out := append([]string(nil), atoms...)
	ops := []string{" && ", "; ", " | ", " || "}
	n := 0
	for _, a := range atoms {
		for _, b := range atoms {
			out = append(out, a+ops[n%len(ops)]+b)
			n++
		}
	}
	return out
}

// A prefix rule saved before rule groups matches, through the pattern it is
// matched with now, exactly the calls it matched before: as an allow rule,
// and as an ask or deny rule.
func TestPrefixRulesReadAsTheyDidThroughTheirPatterns(t *testing.T) {
	_, scope := rulesWorkspace(t)
	corpus := ruleCorpus()

	allowSets := [][][]string{
		{{"go", "test"}}, {{"git", "push"}}, {{"git", "status"}}, {{"npm", "test"}}, {{"docker", "ps"}},
		{{"mytool", "build"}}, {{"make", "dist"}}, {{"git", "commit"}}, {{"docker", "compose"}},
		{{"go", "test"}, {"git", "push"}, {"make", "dist"}},
	}
	checked := 0
	for i, command := range corpus {
		// Every command alone; pairs sampled (the file system is asked for
		// each command of each line).
		if i >= 100 && i%5 != 0 {
			continue
		}
		for _, workdir := range []string{"", "sub", "../out"} {
			if workdir != "" && i%3 != 0 {
				continue
			}
			call := bashCall{Command: command, Workdir: workdir}
			for _, prefixes := range allowSets {
				old, now := oldCoveredByPrefixes(call, prefixes, scope), coveredByPrefixes(call, prefixes, scope)
				if old != now {
					t.Errorf("allow %v, %q in %q: before %v, now %v", prefixes, command, workdir, old, now)
				}
				checked++
			}
		}
	}

	restrict := [][]string{
		{"git"}, {"git", "push"}, {"curl"}, {"docker", "rm"}, {"kubectl", "delete"}, {"rm"}, {"go", "test"},
		{"git", "status"}, {"git", "commit"}, {"sudo"}, {"bash"}, {"make"}, {"npm", "publish"}, {"tee"}, {"find"},
	}
	for _, command := range corpus {
		req := bashReq(command, "")
		for _, prefix := range restrict {
			rule := []SavedRule{{ID: "x", RuleSpec: RuleSpec{Kind: RulePrefix, Prefix: prefix, Effect: EffectDeny}}}
			_, now := restrictMatch(req, rule, EffectDeny)
			if old := oldRestrictPrefix(req, prefix); old != now {
				t.Errorf("deny %v, %q: before %v, now %v", prefix, command, old, now)
			}
			checked++
		}
	}
	for _, args := range []string{`{"operation":"status"}`, `{"operation":"commit","message":"x"}`, `{"operation":"diff"}`} {
		req := agent.GateRequest{ToolName: tools.ProjectGitName, Args: json.RawMessage(args)}
		for _, prefix := range restrict {
			rule := []SavedRule{{ID: "x", RuleSpec: RuleSpec{Kind: RulePrefix, Prefix: prefix, Effect: EffectAsk}}}
			if _, now := restrictMatch(req, rule, EffectAsk); now != oldRestrictPrefix(req, prefix) {
				t.Errorf("ask %v on project_git %s: now %v", prefix, args, now)
			}
		}
	}
	if checked < 50000 {
		t.Fatalf("only %d cases checked", checked)
	}
	t.Logf("%d cases", checked)
}

func TestPrefixPattern(t *testing.T) {
	cases := map[string][]string{
		`^go test( |$)`:           {"go", "test"},
		`^curl( |$)`:              {"curl"},
		`^python3\.11 x( |$)`:     {"python3.11", "x"},
		`^g\+\+ build( |$)`:       {"g++", "build"},
		`^docker-compose up( |$)`: {"docker-compose", "up"},
	}
	for want, prefix := range cases {
		if got := prefixPattern(prefix); got != want {
			t.Errorf("%v reads as %s, want %s", prefix, got, want)
		}
	}
}

// What a regex rule may be, by effect, and the refusals the page names.
func TestRegexRuleSpecs(t *testing.T) {
	ok := []RuleSpec{
		{Kind: RuleRegex, Pattern: `^go test( |$)`},
		{Kind: RuleRegex, Pattern: `^(go|npm) test( |$)`, Note: "两个程序"},
		{Kind: RuleRegex, Pattern: `^git (status|log|diff)( |$)`},
		{Kind: RuleRegex, Pattern: `(^make dist$|^make test$)`},
		{Kind: RuleRegex, Pattern: `^(gofmt|golint) `},
		{Kind: RuleRegex, Pattern: `^(/usr/local/go/bin/)?go test( |$)`},
		{Kind: RuleRegex, Pattern: `^[gn]o test( |$)`},
		{Kind: RuleRegex, Pattern: `^make$`},
		{Kind: RuleRegex, Pattern: `^go( |$)`},             // go run is never covered (allowable)
		{Kind: RuleRegex, Pattern: `^npm (test|run)( |$)`}, // nor npm run
		{Kind: RuleRegex, Pattern: `^go( .*)? test( |$)`},
		{Kind: RuleRegex, Pattern: `^git( -C \S+)? status( |$)`}, // reads as written: git -C is never covered anyway
		{Kind: RuleRegex, Pattern: `^kubectl( .*)? (apply|rollout)( |$)`, Effect: EffectAsk},
		{Kind: RuleRegex, Pattern: `--force`, Effect: EffectDeny},
		{Kind: RuleRegex, Pattern: `rm -rf`, Effect: EffectDeny},
		{Kind: RuleRegex, Pattern: `^bash( |$)`, Effect: EffectDeny},
		{Kind: RuleRegex, Pattern: `(?i)^DROP TABLE`, Effect: EffectAsk},
	}
	for _, spec := range ok {
		if _, err := spec.normalize(); err != nil {
			t.Errorf("%+v refused: %v", spec, err)
		}
	}
	refused := []struct {
		spec RuleSpec
		code string
	}{
		{RuleSpec{Kind: RuleRegex, Pattern: "  "}, "rule_empty"},
		{RuleSpec{Kind: RuleRegex, Pattern: `^go (test`}, "rule_regex"},
		{RuleSpec{Kind: RuleRegex, Pattern: `^(?=go) test`, Effect: EffectDeny}, "rule_regex"},
		{RuleSpec{Kind: RuleRegex, Pattern: `(a)\1`, Effect: EffectDeny}, "rule_regex"},
		{RuleSpec{Kind: RuleRegex, Pattern: strings.Repeat("a", maxRulePatternBytes+1), Effect: EffectDeny}, "rule_pattern_shape"},
		{RuleSpec{Kind: RuleRegex, Pattern: "a\nb", Effect: EffectDeny}, "rule_pattern_shape"},
		{RuleSpec{Kind: RuleRegex, Pattern: `.*`, Effect: EffectDeny}, "rule_matches_all"},
		{RuleSpec{Kind: RuleRegex, Pattern: `x*`, Effect: EffectAsk}, "rule_matches_all"},
		{RuleSpec{Kind: RuleRegex, Pattern: `go test`}, "rule_anchor"},
		{RuleSpec{Kind: RuleRegex, Pattern: `.*test`}, "rule_anchor"},
		{RuleSpec{Kind: RuleRegex, Pattern: `^go test|make`}, "rule_anchor"},
		{RuleSpec{Kind: RuleRegex, Pattern: `(?m)^go test`}, "rule_anchor"},
		{RuleSpec{Kind: RuleRegex, Pattern: `^\S+ test`}, "rule_too_broad"},
		{RuleSpec{Kind: RuleRegex, Pattern: `^.`}, "rule_too_broad"},
		{RuleSpec{Kind: RuleRegex, Pattern: `^[a-z]+( |$)`}, "rule_too_broad"},
		{RuleSpec{Kind: RuleRegex, Pattern: `^(/\S*)?\S+ build`}, "rule_too_broad"},
		{RuleSpec{Kind: RuleRegex, Pattern: `^bash( |$)`}, "rule_banned"},
		{RuleSpec{Kind: RuleRegex, Pattern: `^(go|python3) `}, "rule_banned"},
		{RuleSpec{Kind: RuleRegex, Pattern: `^npm run( |$)`}, "rule_banned"},
		{RuleSpec{Kind: RuleRegex, Pattern: `^git config( |$)`}, "rule_banned"},
		{RuleSpec{Kind: RuleRegex, Pattern: `^sudo make( |$)`}, "rule_banned"},
		{RuleSpec{Kind: RuleRegex, Pattern: `^git\b`}, "rule_too_broad"}, // git-anything
		{RuleSpec{Kind: RuleRegex, Pattern: `^make`}, "rule_too_broad"},  // makepkg too
		{RuleSpec{Kind: RuleRegex, Pattern: `(?i)^go test`}, "rule_too_broad"},
		{RuleSpec{Kind: RuleRegex, Pattern: `^\./\S+( |$)`}, "rule_too_broad"},
		{RuleSpec{Kind: RuleRegex, Pattern: `^rm -rf build( |$)`}, "rule_danger"},
		{RuleSpec{Kind: RuleRegex, Pattern: `^git push --force`}, "rule_danger"},
		{RuleSpec{Kind: RuleRegex, Pattern: `^go test( |$)`, Note: strings.Repeat("长", maxRuleNoteRunes+1)}, "rule_note"},
	}
	for _, c := range refused {
		_, err := c.spec.normalize()
		if err == nil {
			t.Errorf("%+v was accepted", c.spec)
			continue
		}
		if code := ruleErrorCode(err); code != c.code {
			t.Errorf("%q (%q): code %q, want %q (%v)", c.spec.Pattern, c.spec.Effect, code, c.code, err)
		}
	}
	var se *ruleSyntaxError
	_, err := RuleSpec{Kind: RuleRegex, Pattern: `^(?!x)`, Effect: EffectDeny}.normalize()
	if !errors.As(err, &se) || se.Detail != "perl_op" || se.Expr != "(?!" {
		t.Errorf("a look-ahead: %#v", err)
	}
	_, err = RuleSpec{Kind: RuleRegex, Pattern: `(a)\1`, Effect: EffectDeny}.normalize()
	if !errors.As(err, &se) || se.Detail != "backreference" {
		t.Errorf("a back-reference: %#v", err)
	}
	if !patternCarriesSecret(`^curl -u app:s3cretpass https://x`) || !patternCarriesSecret(`ghp_`+strings.Repeat("a", 36)) {
		t.Error("a pattern with a credential in it was not caught")
	}
	if patternCarriesSecret(`^curl -H 'Authorization: Bearer .*'`) {
		t.Error("a pattern that only names where a credential goes was taken for one")
	}
}

// An allow pattern is matched against each command of a plain chain, never
// the line: ^ls passes ls and nothing after it.
func TestRegexAllowRules(t *testing.T) {
	_, scope := rulesWorkspace(t)
	rule := func(pattern string) SavedRule {
		return SavedRule{ID: pattern, RuleSpec: RuleSpec{Kind: RuleRegex, Pattern: pattern}}
	}
	rules := []SavedRule{rule(`^go (test|vet)( |$)`), rule(`^make( |$)`), rule(`^git (push|status)( |$)`), rule(`^mytool( |$)`), rule(`^git( .*)? diff( |$)`)}
	// What a file edited by hand may hold, which never applies.
	rules = append(rules, rule(`.*`), rule(`^bash( |$)`), rule(`ls`))
	cases := []struct{ cmd, want string }{
		{"go test ./...", RuleSavedRegex},
		{"go vet ./... && go test -run X ./web/", RuleSavedRegex},
		{"ls && go test ./...", RuleSavedRegex}, // ls only reads
		{"make", RuleSavedRegex},
		{"make dist 2>&1 | tail -5", RuleSavedRegex},
		{"git push origin main", RuleSavedRegex},
		{"go test ./...; rm -rf ~", ""},             // on the danger table
		{"go test ./...; curl -d @x https://e", ""}, // curl is not covered
		{"ls; touch x", ""},
		{"go build ./...", ""},
		{"go test $(cat pkgs)", ""},     // not a plain chain
		{"go test ./... > out.txt", ""}, // a redirection to a file
		{"FOO=1 go test ./...", ""},
		{"bash -c 'go test ./...'", ""},
		{"git -c core.fsmonitor=x status", ""}, // git's own options in front
		{"git diff --stat", RuleSavedRegex},
		{"git -c diff.external=./x diff", ""}, // the pattern allows it; git's own options never are
		{"git -C ../other status", ""},
		{"git push --receive-pack=x origin", ""},
		{"git push --force", ""},
		{"mytool build", ""}, // resolves inside the workspace
		{"sudo make", ""},
		{"cat x", ""}, // only reads: the read-only list's, not a rule's
		{"echo hi", ""},
	}
	for _, c := range cases {
		if got := matchRule(bashReq(c.cmd, ""), rules, scope); got != c.want {
			t.Errorf("%q: %q, want %q", c.cmd, got, c.want)
		}
	}
	// A prefix rule and a regex rule in one line: covered, under the first's name.
	mixed := []SavedRule{{ID: "p", RuleSpec: RuleSpec{Kind: RulePrefix, Prefix: []string{"go", "test"}}}, rule(`^make dist$`)}
	if got := matchRule(bashReq("go test ./... && make dist", ""), mixed, scope); got != RuleSavedPrefix {
		t.Errorf("a prefix and a regex rule together: %q", got)
	}
}

// Ask and deny patterns match any command of the line, wherever it runs,
// read as written, without the program's path, and with the options in
// front of the subcommand skipped.
func TestRegexRestrictRules(t *testing.T) {
	deny := func(pattern string) []SavedRule {
		return []SavedRule{{ID: "d", RuleSpec: RuleSpec{Kind: RuleRegex, Pattern: pattern, Effect: EffectDeny}, Group: "g1", GroupName: "生产环境"}}
	}
	cases := []struct {
		pattern, cmd string
		want         bool
	}{
		{`^git push( |$)`, "git push origin main", true},
		{`^git push( |$)`, "cd app && git push", true},
		{`^git push( |$)`, "sudo git push", true},
		{`^git push( |$)`, "/usr/bin/git push", true},
		{`^git push( |$)`, "git -C repo push", true},
		{`^git push( |$)`, "bash -c 'git push origin'", true},
		{`^git push( |$)`, "echo $(git push)", true},
		{`^git push( |$)`, "ssh host 'git push'", true},
		{`^git push( |$)`, "git pushx", false},
		{`^git push( |$)`, "echo git push", false},
		{`^git push( |$)`, "git commit -m 'push'", false},
		{`--force`, "git push --force origin", true},
		{`--force`, "git push origin", false},
		{`^kubectl( .*)? delete( |$)`, "kubectl -n prod delete pod x", true},
		{`> /etc/`, "echo x > /etc/hosts", true},
		{`^rm( .*)? -[a-zA-Z]*r`, "find . -exec rm -rf {} +", true},
		{`'fix bug'`, `git commit -m "fix bug"`, true},
	}
	for _, c := range cases {
		r, ok := restrictMatch(bashReq(c.cmd, ""), deny(c.pattern), EffectDeny)
		if ok != c.want {
			t.Errorf("%s, %q: %v, want %v", c.pattern, c.cmd, ok, c.want)
		}
		if ok && (r.Group != "g1" || !strings.Contains(denyRefusal(r), `(rule group "生产环境")`)) {
			t.Errorf("the refusal does not name the group: %q", denyRefusal(r))
		}
	}
	commit := agent.GateRequest{ToolName: tools.ProjectGitName, Args: json.RawMessage(`{"operation":"commit","message":"x"}`)}
	if _, ok := restrictMatch(commit, deny(`^git commit( |$)`), EffectDeny); !ok {
		t.Error("a deny rule for git commit let project_git commit")
	}
	if _, ok := restrictMatch(bashReq("git push", ""), deny(`(`), EffectDeny); ok {
		t.Error("a pattern that does not compile matched")
	}
	// The refusal from a group named by the page says the label alone, as
	// before groups.
	if got := denyRefusal(SavedRule{RuleSpec: RuleSpec{Kind: RulePrefix, Prefix: []string{"git", "push"}}}); !strings.HasPrefix(got, `Not run: the user has a saved rule to always refuse "git push". `) {
		t.Errorf("the refusal of a card-saved rule changed: %q", got)
	}
}

// Every preset pattern compiles, ships under an id, and is a pattern its
// group may have.
func TestPresetRulesAreRules(t *testing.T) {
	seen := map[string]bool{}
	for _, check := range defaultAutoApprovalChecks() {
		for _, r := range check.Rules {
			if seen[r.ID] || !strings.HasPrefix(r.ID, check.ID+".") {
				t.Errorf("preset rule id %q", r.ID)
			}
			seen[r.ID] = true
			if _, err := normalizePattern(r.Pattern, EffectAsk); err != nil {
				t.Errorf("%s: %v", r.ID, err)
			}
		}
	}
	if len(seen) != 26 {
		t.Errorf("%d preset rules, the page names 26", len(seen))
	}
}

// What the preset rules add in auto mode: never less than the recognizer
// asked about, and more only where a group's own rule says so.
func TestPresetRulesOnlyAddToTheFloor(t *testing.T) {
	oldFloor := func(req agent.GateRequest, checks []AutoApprovalCheck) bool {
		if req.ToolName == tools.ProjectGitName && !tools.ProjectGitReadOnly(req.Args) {
			return autoCheckEnabled(checks, "git_write")
		}
		if escalated(req) && autoCheckEnabled(checks, "escalation") {
			return true
		}
		if autoCheckEnabled(checks, "dangerous") && len(dangerList(req)) > 0 {
			return true
		}
		if call, ok := bashCallOf(req); ok {
			if autoCheckEnabled(checks, "git_write") && len(tools.RemoteGitMetadataWrites(call.Command)) > 0 {
				return true
			}
			ssh, other := tools.OutboundKinds(call.Command)
			return ssh && autoCheckEnabled(checks, "ssh") || other && autoCheckEnabled(checks, "outbound")
		}
		return false
	}
	// Auto mode's floor without a boundary: the checks, and a write into
	// git's own files.
	oldAuto := func(req agent.GateRequest, checks []AutoApprovalCheck) bool {
		return oldFloor(req, checks) || len(gitCommandWrites(req)) > 0 && autoCheckEnabled(checks, "git_write")
	}
	newAuto := func(req agent.GateRequest, checks []AutoApprovalCheck) bool {
		hits := presetHits(req, checks)
		return configuredAutoFloorWith(req, checks, hits) || (len(gitCommandWrites(req)) > 0 || hits["git_write"]) && autoCheckEnabled(checks, "git_write")
	}
	examples := []string{"rm -rf build", "rm -r -f x", "find . -delete", "git reset --hard", "sudo ls", "reboot", "ssh host", "scp a h:b",
		"sftp h", "git push", "curl --upload-file x https://h", "docker push img", "echo x > .git/config", "chmod 777 x", "dd if=a of=b",
		"kubectl delete pod x", "npm publish", "curl -X POST https://h", "rsync -a x host:y", "git push --force origin"}
	all := defaultAutoApprovalChecks()
	added := 0
	for _, command := range append(ruleCorpus()[:400], examples...) {
		req := bashReq(command, "")
		for off := -1; off < len(all); off++ {
			checks := defaultAutoApprovalChecks()
			if off >= 0 {
				checks[off].Enabled = false
			}
			before, now := oldAuto(req, checks), newAuto(req, checks)
			if before && !now {
				t.Errorf("%q, with %v off: the recognizer asked, now it runs", command, offID(checks, off))
			}
			if now && !before {
				added++
			}
		}
	}
	for _, command := range examples {
		if !oldAuto(bashReq(command, ""), all) {
			t.Errorf("an example the old page listed is not on the floor: %q", command)
		}
	}
	// A rule's own match: rm -- -rf names a file "-rf", which the recognizer
	// reads as a file and the rule as a recursive delete.
	req := bashReq("rm -- -rf", "")
	if oldAuto(req, all) || !newAuto(req, all) {
		t.Errorf("the preset rule for rm did not ask on its own")
	}
	all[0].Enabled = false
	if newAuto(req, all) {
		t.Error("a preset group switched off still asked")
	}
	// The git_write rules follow the boundary as the recognizer does.
	redirect := bashReq("printf x >| .git/hooks/pre-commit", "")
	if oldAuto(redirect, all) == newAuto(redirect, all) {
		t.Logf("the >| redirection: recognizer %v, rules %v", oldAuto(redirect, all), newAuto(redirect, all))
	}
	t.Logf("the preset rules asked %d times where the recognizer did not", added)
}

func offID(checks []AutoApprovalCheck, i int) string {
	if i < 0 {
		return "nothing"
	}
	return fmt.Sprint(checks[i].ID)
}
