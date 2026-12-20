package web

// Saved rules: "always allow", "always ask" and "always deny" that outlive
// the conversation.
//
// A rule belongs to one account's use of one Agent — the unit Pogo trusts —
// and is stored next to that account's other notes on the Agent
// (assistant/<owner>/<agent>.rules.json, beside .approvals.jsonl). It never
// crosses accounts. Group conversations neither save nor use rules: a room's
// requests come from several people.
//
// Its effect is what a matching bash call gets. Deny refuses it without a
// card, in every mode; ask raises a card for it whatever else would let it
// through — the mode, a grant for this conversation, the read-only list, an
// allow rule; allow lets it through without one. Deny comes first, then ask,
// then everything that lets a call through (Policy.Check). Ask and deny
// rules are kept in a file of their own (rulesPathFor), which a server from
// before them never reads: rolled back, it leaves them unapplied rather than
// reading "always deny git push" as an allow rule for git push.
//
// An allow rule has one of two shapes:
//
//   - exact: one command, character for character, in one workdir. Nothing
//     about it generalises; it is the session grant made durable.
//   - prefix: a program and its subcommand, `go test`, `npm test`. It covers
//     a call when the line is a plain chain (tools.ParseCommandLine) and every
//     command in it either starts with a saved prefix or only reads
//     (tools.ReadOnlyCommand). The program has to resolve outside everything
//     the session can write, and the workdir has to stay in the workspace.
//
// Some prefixes are refused outright (bannedPrefix): a shell, an interpreter,
// a wrapper that runs whatever follows it, `npm run`, `go run`, `git config`.
// Saving one would amount to "run anything", which is not what a person
// clicking "always allow" on one command means. A call the danger table flags
// is never covered by a rule and its card never offers to save one; a
// subagent's call cannot save one either.
//
// Ask and deny rules take the same two shapes, and a prefix may also be the
// program alone ("always ask before curl"). They only narrow, so nothing is
// banned and a risky command may be named. A prefix one matches when any
// program the line runs is that program (by its base name) with that
// subcommand, wherever in the line it runs: behind sudo, env or timeout, in
// a substitution, inside the script of bash -c (tools.Programs).
//
// Like the read-only list, rules exist to cut interruptions, or to keep one
// where it matters. They are not a boundary: what a command can reach is the
// sandbox's business, and a deny rule does not see a program a script runs.
//
// A rule never keeps a credential (policy_rules_secret.go).

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/yosukeno/pogo/agent"
	"github.com/yosukeno/pogo/identity"
	"github.com/yosukeno/pogo/tools"
)

// Rule kinds. A regex rule lives in a rule group (rule_groups.go); exact and
// prefix are the kinds a confirmation card saves, kept in the files they
// always were in.
const (
	RuleExact  = "exact"
	RulePrefix = "prefix"
	RuleRegex  = "regex"
)

// Rule effects. An allow rule is stored without the field, as it always was.
const (
	EffectAllow = ""
	EffectAsk   = "ask"
	EffectDeny  = "deny"
)

// Audit rules of a call a saved rule decided.
const (
	RuleSavedExact  = "rule:exact"
	RuleSavedPrefix = "rule:prefix"
	// RuleSavedRegex is the audit rule of a call a regex allow rule passed.
	RuleSavedRegex = "rule:regex"
	// RuleSavedDeny is the rule on the gate_refused event of a call an
	// "always deny" rule refused.
	RuleSavedDeny = "rule:deny"
)

// RuleSpec is what a person asks to save.
type RuleSpec struct {
	Kind string `json:"kind"`
	// Command and Workdir are an exact rule's call, as grantKeyOf reads it.
	Command string `json:"command,omitempty"`
	Workdir string `json:"workdir,omitempty"`
	// Prefix is a prefix rule's program and subcommand; an ask or deny rule
	// may name the program alone.
	Prefix []string `json:"prefix,omitempty"`
	// Pattern is a regex rule's regular expression (policy_rules_regex.go).
	Pattern string `json:"pattern,omitempty"`
	// Note is what a person wrote beside a regex rule, for themselves.
	Note string `json:"note,omitempty"`
	// Effect is what a matching call gets: allow (empty), ask or deny.
	Effect string `json:"effect,omitempty"`
}

// SavedRule is a rule on disk.
type SavedRule struct {
	ID string `json:"id"`
	RuleSpec
	CreatedAt int64 `json:"created_at"`
	// Session is the conversation the rule was saved from; empty when it was
	// added through the rules endpoint.
	Session string `json:"session,omitempty"`
	// Group is the rule group the rule is in, and GroupName that group's
	// name when a person gave it one; neither is stored with the rule.
	Group     string `json:"group,omitempty"`
	GroupName string `json:"group_name,omitempty"`
}

// AutoApprovalCheck describes one reason auto mode can still ask for review:
// a preset rule group. What decides it is the built-in recognizer (the danger
// and outbound tables, escalation, git's own files, outside content), which
// reads a command by structure and stays on for as long as the check is;
// Rules are regular expressions matched besides it, as an ask rule is
// matched (restrictMatch), so they only ever add to what it asks about.
// Commands are examples of the match, for pages from before rule groups.
type AutoApprovalCheck struct {
	ID       string       `json:"id"`
	Enabled  bool         `json:"enabled"`
	Commands []string     `json:"commands"`
	Rules    []PresetRule `json:"rules,omitempty"`
}

// PresetRule is one rule a preset group ships with. Its id names it for the
// page, which says in words what it is for.
type PresetRule struct {
	ID      string `json:"id"`
	Pattern string `json:"pattern"`
}

func defaultAutoApprovalChecks() []AutoApprovalCheck {
	return []AutoApprovalCheck{
		{ID: "dangerous", Enabled: true, Commands: []string{"rm -r", "find -delete", "git reset --hard", "sudo", "reboot"}, Rules: presetDangerous},
		{ID: "ssh", Enabled: true, Commands: []string{"ssh"}, Rules: presetSSH},
		{ID: "outbound", Enabled: true, Commands: []string{"scp", "sftp", "git push", "curl --upload-file", "docker push"}, Rules: presetOutbound},
		{ID: "escalation", Enabled: true, Commands: []string{"bash(escalate)"}},
		{ID: "git_write", Enabled: true, Commands: []string{"> .git/config", "> .git/hooks/pre-commit", "project_git(commit)"}, Rules: presetGitWrite},
		// After the conversation read outside content: commands are judged
		// as the default mode judges them, and fetching an address nobody
		// gave asks (external_input.go).
		{ID: AutoCheckExternal, Enabled: true, Commands: []string{"web_fetch", "npm install", "make build"}},
	}
}

// The preset groups' rules. Each names, in RE2 over tools.RuleText, a kind of
// command its recognizer already flags, written the way a person would
// write it; the recognizer goes further (wrappers, pipes into a shell, the
// options folded together, a device written to) and stays the judge. A
// rule here that matches more than the recognizer only asks more: in auto
// mode, while its group is on (policy_rules_preset_test.go).
var (
	presetDangerous = []PresetRule{
		{"dangerous.rm", `^rm( .*)? (-[a-zA-Z]*[rR][a-zA-Z]*|--recursive|--no-preserve-root)( |$)`},
		{"dangerous.find_delete", `^find( .*)? -delete( |$)`},
		{"dangerous.git_reset_hard", `^git reset( .*)? --hard( |$)`},
		{"dangerous.git_push_force", `^git push( .*)? (--force\S*|--mirror|-[a-zA-Z]*f[a-zA-Z]*|\+\S+)( |$)`},
		{"dangerous.sudo", `^(sudo|doas)( |$)`},
		{"dangerous.power", `^(shutdown|reboot|halt|poweroff)( |$)`},
		{"dangerous.wipe", `^(mkfs\S*|wipefs|shred)( |$)`},
		{"dangerous.dd", `^dd( .*)? of=`},
		{"dangerous.chmod", `^chmod( .*)? (0?777|1777|(a|ugo)[+=]rwx)( |$)`},
		{"dangerous.chown", `^chown( |$)`},
		{"dangerous.docker_rm", `^(docker|podman) (rm|rmi)( |$)`},
		{"dangerous.kubectl_delete", `^kubectl( .*)? delete( |$)`},
		{"dangerous.publish", `^(npm|pnpm|yarn|bun|cargo) publish( |$)`},
	}
	presetSSH      = []PresetRule{{"ssh.ssh", `^ssh( |$)`}}
	presetOutbound = []PresetRule{
		{"outbound.transfer", `^(scp|sftp|ftp|tftp|rsh|rcp|mosh|telnet)( |$)`},
		{"outbound.socket", `^(nc|ncat|netcat|socat)( |$)`},
		{"outbound.mail", `^(mail|mailx|sendmail|mutt|msmtp)( |$)`},
		{"outbound.git_push", `^git (push|send-email|request-pull)( |$)`},
		{"outbound.curl_data", `^curl( .*)? (-d|--data\S*|--json|-F|--form\S*|-T|--upload-file)( |$)`},
		{"outbound.curl_method", `^curl( .*)? (-X ?|--request[ =])(POST|PUT|PATCH|DELETE)( |$)`},
		{"outbound.wget_post", `^wget( .*)? --(post|body)-(data|file)`},
		{"outbound.rsync_remote", `^rsync( .*)? (rsync://|([\w.-]+@)?[\w.-]+:)`},
		{"outbound.image_push", `^(docker|podman|buildah) push( |$)`},
		{"outbound.publish", `^(npm|pnpm|yarn|bun|cargo|poetry|uv|flit|hatch|vsce|ovsx) publish( |$)`},
	}
	presetGitWrite = []PresetRule{
		{"git_write.redirect", `(>|>>|>\|) (\S*/)?\.git/`},
		{"git_write.change", `^(tee|touch|truncate|chmod|chown|chgrp|mkdir|mv|rm|rmdir|unlink)( .*)? (\S*/)?\.git(/\S*)?( |$)`},
	}
)

// RuleOption is a rule a confirmation card may offer to save for the call it
// shows. Label is what the card prints.
type RuleOption struct {
	RuleSpec
	Label string `json:"label"`
}

const (
	maxSavedRules       = 200
	maxRuleCommandBytes = 4096
)

var (
	errRuleKind        = errors.New(`kind must be "exact" or "prefix"`)
	errRuleRegexKind   = errors.New(`kind must be "exact", "prefix" or "regex"`)
	errRuleEffect      = errors.New(`effect must be "allow", "ask" or "deny"`)
	errRuleBanned      = errors.New("this prefix would allow running anything and cannot be saved")
	errRuleDanger      = errors.New("a command flagged as risky cannot be saved as a rule")
	errRuleTooMany     = fmt.Errorf("at most %d rules per Agent", maxSavedRules)
	errRuleNotFound    = errors.New("no such rule")
	errRuleNoCover     = errors.New("the rule does not cover the call it was saved from")
	errRuleSecret      = errors.New("the command looks like it carries a credential (a token, a password, a key); rules are kept on disk, so it is not saved")
	errRuleCardAsk     = errors.New(`a card answers with allow or deny; "always ask" is added to the list of rules`)
	errRuleAllowAnswer = errors.New("an answer that allows saves an allow rule only")
)

// prefixWord is one word of a prefix: plain text a shell passes through
// unchanged, not an option.
var prefixWord = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._+:@-]*$`)

// bannedPrograms may not start a prefix rule, whatever follows them: they run
// text or another program given in their arguments.
var bannedPrograms = wordSet(`
	sh bash zsh dash ksh ash fish csh tcsh busybox
	python python2 python3 pythonw py pypy pypy3 node nodejs deno bun perl php ruby irb lua luajit
	Rscript R julia java jshell groovy scala kotlin elixir erl ghci runghc ocaml tclsh wish expect
	osascript pwsh powershell cmd
	env sudo doas su xargs find awk gawk mawk nawk sed eval exec source command builtin
	nohup nice ionice timeout watch time stdbuf setsid chronic unbuffer strace ltrace gdb lldb script
	ssh sshpass tar rsync npx bunx uvx pipx open xdg-open crontab at launchctl
`)

// bannedPrefixes are program-and-subcommand pairs that run code or a program
// named in their arguments.
var bannedPrefixes = wordSet(`
	npm/run npm/exec npm/x pnpm/run pnpm/exec pnpm/dlx yarn/run yarn/exec yarn/dlx
	go/run go/generate go/tool cargo/run cargo/script uv/run uv/tool poetry/run pdm/run hatch/run
	dotnet/run docker/run docker/exec podman/run podman/exec kubectl/exec kubectl/run kubectl/debug
	git/config git/submodule git/bisect git/rebase git/filter-branch git/difftool git/mergetool
	git/daemon git/instaweb git/grep git/var gh/alias gh/extension
`)

// gitRunOptions are, per subcommand, the options that make git run a program
// named on the command line (or set configuration that does); a rule never
// covers a git command that carries one. Per subcommand because the letters
// mean different things: -u is the upload program to clone and the upstream
// to push.
var gitRunOptions = map[string][]string{
	"clone":     {"--upload-pack", "-u", "--config", "-c", "--template"},
	"fetch":     {"--upload-pack"},
	"pull":      {"--upload-pack"},
	"ls-remote": {"--upload-pack"},
	"archive":   {"--exec"},
	"push":      {"--receive-pack", "--exec"},
}

func wordSet(list string) map[string]bool {
	out := map[string]bool{}
	for _, w := range strings.Fields(list) {
		out[w] = true
	}
	return out
}

func bannedPrefix(program, sub string) bool {
	return bannedPrograms[program] || bannedPrefixes[program+"/"+sub]
}

// normalEffect is an effect in its stored form: "allow" is stored empty.
func normalEffect(effect string) (string, error) {
	switch strings.TrimSpace(effect) {
	case "", "allow":
		return EffectAllow, nil
	case EffectAsk:
		return EffectAsk, nil
	case EffectDeny:
		return EffectDeny, nil
	}
	return "", errRuleEffect
}

// normalize checks a spec and returns it in its stored form.
func (r RuleSpec) normalize() (RuleSpec, error) {
	effect, err := normalEffect(r.Effect)
	if err != nil {
		return RuleSpec{}, err
	}
	switch r.Kind {
	case RuleExact:
		out := RuleSpec{Kind: RuleExact, Command: strings.TrimSpace(r.Command), Workdir: strings.TrimSpace(r.Workdir), Effect: effect}
		switch {
		case out.Command == "":
			return RuleSpec{}, errors.New("command is required")
		case len(out.Command) > maxRuleCommandBytes:
			return RuleSpec{}, fmt.Errorf("command is longer than %d bytes", maxRuleCommandBytes)
		case strings.ContainsRune(out.Command+out.Workdir, 0):
			return RuleSpec{}, errors.New("command contains a NUL byte")
		case effect == EffectAllow && len(tools.DangerousFragments(out.Command)) > 0:
			return RuleSpec{}, errRuleDanger
		}
		return out, nil
	case RulePrefix:
		if effect != EffectAllow {
			// Ask and deny only narrow: the program alone may be named, and
			// nothing is banned.
			if len(r.Prefix) != 1 && len(r.Prefix) != 2 {
				return RuleSpec{}, errors.New("a prefix is a program, or a program and its subcommand: one or two words")
			}
			words := make([]string, len(r.Prefix))
			for i, w := range r.Prefix {
				words[i] = strings.TrimSpace(w)
				if !prefixWord.MatchString(words[i]) {
					return RuleSpec{}, errors.New("a prefix is plain words: a program name and a subcommand, no paths, options or quoting")
				}
			}
			return RuleSpec{Kind: RulePrefix, Prefix: words, Effect: effect}, nil
		}
		if len(r.Prefix) != 2 {
			return RuleSpec{}, errors.New("a prefix is a program and its subcommand: exactly two words")
		}
		program, sub := strings.TrimSpace(r.Prefix[0]), strings.TrimSpace(r.Prefix[1])
		if !prefixWord.MatchString(program) || !prefixWord.MatchString(sub) {
			return RuleSpec{}, errors.New("a prefix is two plain words: a program name and a subcommand, no paths, options or quoting")
		}
		if bannedPrefix(program, sub) {
			return RuleSpec{}, errRuleBanned
		}
		if len(tools.DangerousArgv([]string{program, sub})) > 0 {
			return RuleSpec{}, errRuleDanger
		}
		return RuleSpec{Kind: RulePrefix, Prefix: []string{program, sub}}, nil
	case RuleRegex:
		pattern, err := normalizePattern(r.Pattern, effect)
		if err != nil {
			return RuleSpec{}, err
		}
		note, err := normalizeNote(r.Note)
		if err != nil {
			return RuleSpec{}, err
		}
		return RuleSpec{Kind: RuleRegex, Pattern: pattern, Note: note, Effect: effect}, nil
	}
	return RuleSpec{}, errRuleRegexKind
}

// matchable is a stored rule as the matchers take it. An exact or a prefix
// rule is normalized as it is on saving, so that one banned since, or edited
// by hand, is not applied. A regex rule is not checked again on every call:
// that it is a pattern a rule may be was checked when it was saved, and what
// an allow pattern may cover is checked at every call anyway (allowable,
// coveredByPatterns) and its own shape once per pattern (allowPatternSafe).
// Here it only has to compile and to have an effect.
func (r RuleSpec) matchable() (RuleSpec, bool) {
	if r.Kind != RuleRegex {
		spec, err := r.normalize()
		return spec, err == nil
	}
	effect, err := normalEffect(r.Effect)
	if err != nil || compiledPattern(r.Pattern) == nil {
		return RuleSpec{}, false
	}
	return RuleSpec{Kind: RuleRegex, Pattern: r.Pattern, Note: r.Note, Effect: effect}, true
}

// ruleEffect is a spec's effect as given, "" (allow) for none.
func ruleEffect(r *RuleSpec) string {
	if r == nil {
		return EffectAllow
	}
	return r.Effect
}

func (r RuleSpec) label() string {
	switch r.Kind {
	case RulePrefix:
		return strings.Join(r.Prefix, " ")
	case RuleRegex:
		return r.Pattern
	}
	return r.Command
}

// same reports two rules that match alike; a note does not make a rule
// another one.
func (r RuleSpec) same(o RuleSpec) bool {
	return r.Kind == o.Kind && r.Command == o.Command && r.Workdir == o.Workdir && slices.Equal(r.Prefix, o.Prefix) && r.Pattern == o.Pattern && r.Effect == o.Effect
}

// bashCall is the arguments of a bash call the policy looks at.
type bashCall struct {
	Command  string `json:"command"`
	Workdir  string `json:"workdir"`
	Escalate string `json:"escalate"`
}

func bashCallOf(req agent.GateRequest) (bashCall, bool) {
	if req.ToolName != "bash" {
		return bashCall{}, false
	}
	var c bashCall
	if json.Unmarshal(req.Args, &c) != nil {
		return bashCall{}, false
	}
	c.Command, c.Workdir, c.Escalate = strings.TrimSpace(c.Command), strings.TrimSpace(c.Workdir), strings.TrimSpace(c.Escalate)
	return c, c.Command != ""
}

// matchRule returns the audit rule of the saved allow rule that covers a bash
// call, or "": an exact rule the call as it is, a prefix or regex rule each
// command of the line (coveredByPatterns).
func matchRule(req agent.GateRequest, rules []SavedRule, scope tools.ReadScope) string {
	call, ok := bashCallOf(req)
	if !ok || len(rules) == 0 || len(Danger(req)) > 0 {
		return ""
	}
	var patterns []allowPattern
	for _, r := range rules {
		spec, ok := r.RuleSpec.matchable()
		if !ok || spec.Effect != EffectAllow {
			continue // banned since it was saved, edited by hand, or not an allow
		}
		switch spec.Kind {
		case RuleExact:
			if spec.Command == call.Command && spec.Workdir == call.Workdir {
				return RuleSavedExact
			}
		case RulePrefix:
			patterns = append(patterns, allowPattern{re: compiledPattern(prefixPattern(spec.Prefix)), audit: RuleSavedPrefix})
		case RuleRegex:
			if allowPatternSafe(spec.Pattern) {
				patterns = append(patterns, allowPattern{re: compiledPattern(spec.Pattern), audit: RuleSavedRegex})
			}
		}
	}
	if len(patterns) > 0 {
		return coveredByPatterns(call, patterns, scope)
	}
	return ""
}

// restrictMatch is the first saved rule with the given effect, ask or deny,
// that matches a call: an exact one the bash call as it is, a prefix or regex
// one any command the line runs, read the ways pieceReadings lists (a prefix
// through the pattern it reads as). A call the danger table flags is matched
// like any other: these rules only narrow. project_git is matched as the git
// verbs it stands for, never by a broader allow.
func restrictMatch(req agent.GateRequest, rules []SavedRule, effect string) (SavedRule, bool) {
	if len(rules) == 0 {
		return SavedRule{}, false
	}
	call, shell := bashCallOf(req)
	if !shell && req.ToolName != tools.ProjectGitName {
		return SavedRule{}, false
	}
	var readings [][]string
	var pieces []tools.RulePiece
	listed := false
	for _, r := range rules {
		spec, ok := r.RuleSpec.matchable()
		if !ok || spec.Effect != effect {
			continue
		}
		switch spec.Kind {
		case RuleExact:
			if shell && spec.Command == call.Command && spec.Workdir == call.Workdir {
				r.RuleSpec = spec
				return r, true
			}
		case RulePrefix, RuleRegex:
			if !listed {
				pieces, _ = restrictPieces(req)
				readings, listed = readingsOf(pieces), true
			}
			if _, ok := matchPieces(compiledPattern(rulePattern(spec)), pieces, readings); ok {
				r.RuleSpec = spec
				return r, true
			}
		}
	}
	return SavedRule{}, false
}

// subcommandOf is the first argument that is not an option; for git, after
// git's own options (git -C dir push), as the danger table reads them.
func subcommandOf(words []string) string {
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

// ruleOptions are the rules a card may offer for a call: the exact one, and
// the prefix one when there is a single program-and-subcommand that, once
// saved, would cover this very call. Neither when it would keep a credential:
// it would not be saved.
func ruleOptions(req agent.GateRequest, scope tools.ReadScope, haveScope bool) []RuleOption {
	call, ok := bashCallOf(req)
	if !ok || req.Origin != "" || call.Escalate != "" || len(Danger(req)) > 0 {
		return nil
	}
	exact, err := RuleSpec{Kind: RuleExact, Command: call.Command, Workdir: call.Workdir}.normalize()
	if err != nil {
		return nil
	}
	var out []RuleOption
	if !specCarriesSecret(exact) {
		out = append(out, RuleOption{RuleSpec: exact, Label: exact.label()})
	}
	if !haveScope {
		return out
	}
	line := tools.ParseCommandLine(call.Command)
	if !line.PlainChain() {
		return out
	}
	var candidate []string
	for _, c := range line.Commands {
		if len(c.Words) == 0 {
			continue
		}
		if ro, _ := tools.ReadOnlyCommand(c.Source(), call.Workdir, scope); ro {
			continue
		}
		if len(c.Words) < 2 {
			return out
		}
		pair := []string{c.Words[0].Value, c.Words[1].Value}
		if candidate == nil {
			candidate = pair
		} else if !slices.Equal(candidate, pair) {
			return out // two different programs: no one prefix covers it
		}
	}
	if candidate == nil {
		return out
	}
	spec, err := RuleSpec{Kind: RulePrefix, Prefix: candidate}.normalize()
	if err != nil || specCarriesSecret(spec) || !coveredByPrefixes(call, [][]string{spec.Prefix}, scope) {
		return out
	}
	return append(out, RuleOption{RuleSpec: spec, Label: spec.label()})
}

// denySkipped are programs a card does not offer to deny: wrappers, which run
// the program named after them — tools.Programs lists that one on its own,
// and it is the one to deny — and the shell's own words that run nothing.
var denySkipped = wordSet(`
	sudo doas su env nohup nice ionice timeout watch time stdbuf setsid chronic unbuffer
	xargs exec command builtin eval sh bash zsh dash ksh ash fish
	cd pushd popd export set unset true false test [ :
`)

// maxDenyPrefixes is how many programs of one line a card offers to deny one
// by one; a line that runs more offers the exact command only.
const maxDenyPrefixes = 2

// denyOptions are the "always deny" rules a card may offer for a bash call:
// the exact one, and for each program the line runs — past its wrappers, and
// not one that only reads — that program with its subcommand, or the program
// alone when what follows it is not a plain word ("every git push …
// command", "every curl … command"); each is what restrictMatch matches. A
// deny rule only narrows, so a risky call, a subagent's and a request to
// leave the boundary are offered them too. None that would keep a
// credential: the card never hands back a command that carries one.
func denyOptions(req agent.GateRequest, scope tools.ReadScope, haveScope bool) []RuleOption {
	call, ok := bashCallOf(req)
	if !ok {
		return nil
	}
	var out []RuleOption
	exact, err := RuleSpec{Kind: RuleExact, Command: call.Command, Workdir: call.Workdir, Effect: EffectDeny}.normalize()
	if err == nil && !specCarriesSecret(exact) {
		out = append(out, RuleOption{RuleSpec: exact, Label: exact.label()})
	}
	var prefixes [][]string
	for _, words := range tools.Programs(call.Command) {
		program := filepath.Base(words[0])
		if denySkipped[program] || !prefixWord.MatchString(program) {
			continue
		}
		// Whether this program, with these arguments as they are, only reads.
		// A substitution among them is listed as a program of its own.
		if haveScope {
			if ro, _ := tools.ReadOnlyCommand(literalLine(words), call.Workdir, scope); ro {
				continue
			}
		}
		// A subcommand is the word right after the program (git's own options
		// aside, as subcommandOf reads them): in rm -rf build, build is what
		// rm removes, and the rule to offer is rm.
		prefix := []string{program}
		if sub := subcommandOf(words); prefixWord.MatchString(sub) && (program == "git" || words[1] == sub) {
			prefix = append(prefix, sub)
		}
		if !slices.ContainsFunc(prefixes, func(p []string) bool { return slices.Equal(p, prefix) }) {
			prefixes = append(prefixes, prefix)
		}
	}
	if len(prefixes) > maxDenyPrefixes {
		return out
	}
	for _, p := range prefixes {
		spec, err := RuleSpec{Kind: RulePrefix, Prefix: p, Effect: EffectDeny}.normalize()
		if err != nil || specCarriesSecret(spec) {
			continue
		}
		out = append(out, RuleOption{RuleSpec: spec, Label: spec.label()})
	}
	return out
}

// literalLine is words as one command line that passes each word through
// as it is: a word other than plain text is single-quoted.
func literalLine(words []string) string {
	quoted := make([]string, len(words))
	for i, w := range words {
		if i == 0 || prefixWord.MatchString(w) {
			quoted[i] = w
			continue
		}
		quoted[i] = "'" + strings.ReplaceAll(w, "'", `'\''`) + "'"
	}
	return strings.Join(quoted, " ")
}

// Storage.

type rulesFile struct {
	Version int         `json:"version"`
	Rules   []SavedRule `json:"rules"`
}

// ruleFile is one rules file in memory. This server is its only writer, so it
// is read once and kept; the map is keyed by absolute path, which already
// tells apart accounts, Agents and servers (a test's session directory).
type ruleFile struct {
	mu     sync.Mutex
	loaded bool
	rules  []SavedRule
}

var ruleFiles sync.Map // path -> *ruleFile

func ruleFileAt(path string) *ruleFile {
	f, _ := ruleFiles.LoadOrStore(path, &ruleFile{})
	return f.(*ruleFile)
}

func (f *ruleFile) loadLocked(path string) {
	if f.loaded {
		return
	}
	f.loaded = true
	raw, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var read rulesFile
	if json.Unmarshal(raw, &read) == nil {
		f.rules = read.Rules
	}
}

func (f *ruleFile) saveLocked(path string, rules []SavedRule) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(rulesFile{Version: 1, Rules: rules}, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	f.rules = rules
	return nil
}

func (m *Manager) rulesPath(owner *identity.Scope, agentID string) (string, error) {
	if owner != nil && owner.IsRoom() {
		return "", errors.New("group conversations do not keep rules")
	}
	if !validAgentDirName(agentID) {
		return "", errors.New("invalid agent id")
	}
	return filepath.Join(m.assistantDir(owner), agentID+".rules.json"), nil
}

// rulesPathFor is the file a rule with the effect is kept in: an allow rule
// in <agent>.rules.json, which servers from before ask and deny rules read
// too; ask and deny in <agent>.rules-ask-deny.json, which they never read.
func (m *Manager) rulesPathFor(owner *identity.Scope, agentID, effect string) (string, error) {
	path, err := m.rulesPath(owner, agentID)
	if err != nil || effect == EffectAllow {
		return path, err
	}
	return strings.TrimSuffix(path, ".rules.json") + ".rules-ask-deny.json", nil
}

func rulesIn(path string) []SavedRule {
	f := ruleFileAt(path)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.loadLocked(path)
	return slices.Clone(f.rules)
}

// savedRules lists an account's allow rules for an Agent, oldest first.
func (m *Manager) savedRules(owner *identity.Scope, agentID string) []SavedRule {
	path, err := m.rulesPath(owner, agentID)
	if err != nil {
		return nil
	}
	return rulesIn(path)
}

// restrictRules lists its ask and deny rules, oldest first.
func (m *Manager) restrictRules(owner *identity.Scope, agentID string) []SavedRule {
	path, err := m.rulesPathFor(owner, agentID, EffectDeny)
	if err != nil {
		return nil
	}
	return rulesIn(path)
}

// addRule saves a rule, or returns the one already saved with the same
// shape and effect. A rule that would keep a credential is refused.
func (m *Manager) addRule(owner *identity.Scope, agentID string, spec RuleSpec, session string) (SavedRule, error) {
	if spec.Kind != RuleExact && spec.Kind != RulePrefix {
		// A regex rule is added to a group (addGroupRule): this is the
		// card's and the older page's way, into the files a server from
		// before groups reads.
		return SavedRule{}, errRuleKind
	}
	spec, err := spec.normalize()
	if err != nil {
		return SavedRule{}, err
	}
	if specCarriesSecret(spec) {
		return SavedRule{}, errRuleSecret
	}
	path, err := m.rulesPathFor(owner, agentID, spec.Effect)
	if err != nil {
		return SavedRule{}, err
	}
	f := ruleFileAt(path)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.loadLocked(path)
	group := savedGroupID(spec.Effect)
	for _, r := range f.rules {
		if r.RuleSpec.same(spec) {
			r.Group = group
			return r, nil
		}
	}
	if len(f.rules) >= maxSavedRules {
		return SavedRule{}, errRuleTooMany
	}
	rule := SavedRule{ID: newRuleID("r"), RuleSpec: spec, CreatedAt: time.Now().UnixMilli(), Session: session}
	if err := f.saveLocked(path, append(slices.Clone(f.rules), rule)); err != nil {
		return SavedRule{}, err
	}
	rule.Group = group
	return rule, nil
}

// deleteRule removes a rule by id, of whichever effect, card-saved or in a
// group.
func (m *Manager) deleteRule(owner *identity.Scope, agentID, id string) error {
	err := m.deleteSavedRule(owner, agentID, id)
	if errors.Is(err, errRuleNotFound) {
		return m.deleteGroupRule(owner, agentID, id)
	}
	return err
}

// deleteSavedRule removes a card-saved rule by id.
func (m *Manager) deleteSavedRule(owner *identity.Scope, agentID, id string) error {
	for _, effect := range []string{EffectAllow, EffectDeny} {
		path, err := m.rulesPathFor(owner, agentID, effect)
		if err != nil {
			return err
		}
		f := ruleFileAt(path)
		f.mu.Lock()
		f.loadLocked(path)
		i := slices.IndexFunc(f.rules, func(r SavedRule) bool { return r.ID == id })
		if i >= 0 {
			err = f.saveLocked(path, slices.Delete(slices.Clone(f.rules), i, i+1))
		}
		f.mu.Unlock()
		if i >= 0 {
			return err
		}
	}
	return errRuleNotFound
}

// Sessions.

// sessionRules are the rules a conversation is judged by: its account's for
// its Agent, of every effect, in the groups that are on (groupRules). A
// conversation not bound to an Agent, and a group one, has none.
func (s *Session) sessionRules() []SavedRule {
	if s == nil || s.mgr == nil || s.studioID == "" || (s.owner != nil && s.owner.IsRoom()) {
		return nil
	}
	return s.mgr.groupRules(s.owner, s.studioID)
}

// saveRuleFromCard saves the rule a person picked on a card. With no spec it
// saves the exact call. The rule must cover the call it was saved from: a
// card is an answer about the command on it. An answer that allows saves an
// allow rule; one that refuses may save a deny rule ("always deny"), which
// only narrows, so it is saved for a risky call, a subagent's or a request
// to leave the boundary too.
func (s *Session) saveRuleFromCard(req agent.GateRequest, spec *RuleSpec) (SavedRule, error) {
	if s == nil || s.mgr == nil || s.studioID == "" || (s.owner != nil && s.owner.IsRoom()) {
		return SavedRule{}, errors.New("this conversation does not keep rules")
	}
	call, ok := bashCallOf(req)
	if !ok {
		return SavedRule{}, errors.New("only commands can be saved as rules")
	}
	want := RuleSpec{Kind: RuleExact, Command: call.Command, Workdir: call.Workdir}
	if spec != nil {
		want = *spec
	}
	if want.Kind != RuleExact && want.Kind != RulePrefix {
		return SavedRule{}, errRuleKind // a card offers these two kinds only
	}
	norm, err := want.normalize()
	if err != nil {
		return SavedRule{}, err
	}
	switch norm.Effect {
	case EffectAsk:
		return SavedRule{}, errRuleCardAsk
	case EffectDeny:
		if _, covers := restrictMatch(req, []SavedRule{{RuleSpec: norm}}, EffectDeny); !covers {
			return SavedRule{}, errRuleNoCover
		}
		return s.mgr.named(s.owner, s.studioID)(s.mgr.addRule(s.owner, s.studioID, norm, s.ID))
	}
	if call.Escalate != "" {
		return SavedRule{}, errors.New("a request to leave the boundary is answered each time; it cannot be saved")
	}
	scope, haveScope := s.readScope()
	switch norm.Kind {
	case RuleExact:
		if norm.Command != call.Command || norm.Workdir != call.Workdir {
			return SavedRule{}, errRuleNoCover
		}
	case RulePrefix:
		if !haveScope || !coveredByPrefixes(call, [][]string{norm.Prefix}, scope) {
			return SavedRule{}, errRuleNoCover
		}
	}
	return s.mgr.named(s.owner, s.studioID)(s.mgr.addRule(s.owner, s.studioID, norm, s.ID))
}

// named fills in the name a person gave the group a saved rule went into, for
// the notice that says where it went.
func (m *Manager) named(owner *identity.Scope, agentID string) func(SavedRule, error) (SavedRule, error) {
	return func(r SavedRule, err error) (SavedRule, error) {
		if err != nil || r.Group == "" {
			return r, err
		}
		for _, g := range m.readGroups(owner, agentID).Groups {
			if g.ID == r.Group {
				r.GroupName = g.Name
			}
		}
		return r, nil
	}
}

// HTTP: GET, POST /api/apps/{aid}/assistant/approval-rules and DELETE
// /api/apps/{aid}/assistant/approval-rules/{rid}, for the caller's own rules
// for the Agent. GET answers {groups, rules, ask, deny, auto_checks, allow_all_commands, limits}:
// "groups" is every rule group as the page lists them (rule_groups.go);
// "rules" is the card-saved allow rules, as it always was, so an older page
// shows no ask or deny rule as an allow. POST takes an exact or prefix
// RuleSpec with its effect, as a card saves one; a regex rule is added to a
// group. DELETE removes a rule of either kind.

func (s *Server) handleApprovalRules(w http.ResponseWriter, r *http.Request) {
	a, ok := s.studioApp(w, r)
	if !ok {
		return
	}
	owner := s.assistantOwner(r)
	if owner != nil && owner.IsRoom() {
		writeErr(w, http.StatusForbidden, errors.New("group conversations do not keep rules"))
		return
	}
	switch r.Method {
	case http.MethodGet:
		settings, err := s.mgr.autoApprovalSettings(owner, a.ID)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		groups := s.mgr.ruleGroupsWithChecks(owner, a.ID, settings.checks)
		allow, ask, deny := []SavedRule{}, []SavedRule{}, []SavedRule{}
		for _, r := range append(s.mgr.savedRules(owner, a.ID), s.mgr.restrictRules(owner, a.ID)...) {
			switch effect, _ := normalEffect(r.Effect); effect {
			case EffectAsk:
				ask = append(ask, r)
			case EffectDeny:
				deny = append(deny, r)
			default:
				allow = append(allow, r)
			}
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusOK, map[string]any{"groups": groups, "rules": allow, "ask": ask, "deny": deny, "auto_checks": settings.checks, "allow_all_commands": settings.allowAllCommands,
			"limits": map[string]int{"groups": maxRuleGroups, "group_rules": maxGroupRules, "saved_rules": maxSavedRules}})
	case http.MethodPost:
		var spec RuleSpec
		if err := decodeBody(r, &spec); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		rule, err := s.mgr.addRule(owner, a.ID, spec, "")
		status := http.StatusBadRequest
		if errors.Is(err, errRuleTooMany) {
			status = http.StatusConflict
		}
		switch code := ruleErrorCode(err); {
		case err == nil:
			writeJSON(w, http.StatusOK, rule)
		case code != "":
			writeJSON(w, status, map[string]string{"error": err.Error(), "code": code})
		default:
			writeErr(w, status, err)
		}
	}
}

// ruleErrorCode names a refusal to save a rule that the page puts in its own
// words, "" for any other.
func ruleErrorCode(err error) string {
	switch {
	case errors.Is(err, errRuleSecret):
		return "rule_secret"
	case errors.Is(err, errRuleBanned):
		return "rule_banned"
	case errors.Is(err, errRuleDanger):
		return "rule_danger"
	case errors.Is(err, errRuleTooMany), errors.Is(err, errGroupRules):
		return "rule_too_many"
	case errors.Is(err, errRuleRegexSyntax):
		return "rule_regex"
	case errors.Is(err, errRuleAnchor):
		return "rule_anchor"
	case errors.Is(err, errRuleTooBroad):
		return "rule_too_broad"
	case errors.Is(err, errRuleMatchesAll):
		return "rule_matches_all"
	case errors.Is(err, errRulePatternEmpty):
		return "rule_empty"
	case errors.Is(err, errRulePatternLong), errors.Is(err, errRulePatternLines):
		return "rule_pattern_shape"
	case errors.Is(err, errRuleNoteLong):
		return "rule_note"
	case errors.Is(err, errGroupName):
		return "group_name"
	case errors.Is(err, errGroupEffect):
		return "group_effect"
	case errors.Is(err, errGroupTooMany):
		return "group_too_many"
	case errors.Is(err, errGroupLocked):
		return "group_locked"
	case errors.Is(err, errGroupNotFound):
		return "group_not_found"
	}
	return ""
}

func (s *Server) handleApprovalRuleDelete(w http.ResponseWriter, r *http.Request) {
	a, ok := s.studioApp(w, r)
	if !ok {
		return
	}
	owner := s.assistantOwner(r)
	if owner != nil && owner.IsRoom() {
		writeErr(w, http.StatusForbidden, errors.New("group conversations do not keep rules"))
		return
	}
	switch err := s.mgr.deleteRule(owner, a.ID, r.PathValue("rid")); {
	case errors.Is(err, errRuleNotFound):
		writeErr(w, http.StatusNotFound, err)
	case err != nil:
		writeErr(w, http.StatusInternalServerError, err)
	default:
		writeJSON(w, http.StatusOK, map[string]any{"deleted": true})
	}
}
