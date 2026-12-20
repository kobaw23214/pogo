package web

// Rules written as regular expressions (rule groups, 2026-12-04).
//
// A rule's pattern is a Go regular expression (RE2) matched against one
// command at a time, as tools.RuleText writes a command: the words with
// their quoting removed, one space apart, a word with a blank or a quote in
// it single-quoted, the redirections last. It is never matched against the
// whole line: `^ls` must not pass `ls; rm -rf ~`.
//
// The rules that narrow — ask, deny, and the preset checks of auto mode —
// match when any command of the line matches (tools.RulePieces: wherever in
// the line it runs, behind sudo or env, in bash -c, in $(…)), and they read a
// command three ways (pieceReadings): as written, with the program's path
// dropped (/usr/bin/git is git), and with the options in front of the
// subcommand skipped (git -C app push is git push). Reading more only ever
// asks more.
//
// An allow rule is stricter, as the prefix rules it grew out of were: the
// line must be a plain chain, each command of it must be matched as written
// or only read, the program must resolve outside everything the session can
// write, and the line must not be on the danger table. On top of what the
// pattern says, a command is never covered when its program runs anything it
// is given (bannedPrefix), when it is git with options in front of the
// subcommand (git -c core.fsmonitor=… status), or when it carries one of
// git's options that run a program (gitRunOptions). An allow pattern starts
// with ^ and the program's name (anchoredAtStart), and one that would match
// any program at all is refused (tooBroad).
//
// A prefix rule saved before groups is matched through the pattern
// prefixPattern writes for it, which reads exactly as the prefix did; the
// file still holds the prefix, so a server from before rule groups reads it
// as it always has (policy_rules_regex_test.go pins the two together).

import (
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"regexp/syntax"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/yosukeno/pogo/agent"
	"github.com/yosukeno/pogo/tools"
)

const (
	maxRulePatternBytes = 512
	maxRuleNoteRunes    = 80
)

var (
	errRulePatternEmpty = errors.New("pattern is required")
	errRulePatternLong  = fmt.Errorf("a pattern is at most %d bytes", maxRulePatternBytes)
	errRulePatternLines = errors.New("a pattern is one line")
	errRuleRegexSyntax  = errors.New("the pattern is not a regular expression this server reads (RE2)")
	errRuleMatchesAll   = errors.New("this pattern matches every command (it matches empty text)")
	errRuleAnchor       = errors.New("an allow rule starts with ^ and the program's name, as in ^go test( |$)")
	errRuleTooBroad     = errors.New("this pattern would allow any program; start it with the program's name, as in ^go test( |$)")
	errRuleNoteLong     = fmt.Errorf("a note is at most %d characters", maxRuleNoteRunes)
)

// ruleSyntaxError is a pattern RE2 does not read, with what it stumbled on.
type ruleSyntaxError struct {
	// Detail names the kind of mistake for the page (patternSyntaxDetail).
	Detail string
	// Expr is the part of the pattern it is about.
	Expr string
	err  error
}

func (e *ruleSyntaxError) Error() string { return errRuleRegexSyntax.Error() + ": " + e.err.Error() }
func (e *ruleSyntaxError) Unwrap() error { return errRuleRegexSyntax }

// patternSyntaxDetail names an RE2 parse error for the page's own words.
func patternSyntaxDetail(err error) (detail, expr string) {
	var se *syntax.Error
	if !errors.As(err, &se) {
		return "other", ""
	}
	switch se.Code {
	case syntax.ErrMissingParen:
		detail = "missing_paren"
	case syntax.ErrUnexpectedParen:
		detail = "unexpected_paren"
	case syntax.ErrMissingBracket:
		detail = "missing_bracket"
	case syntax.ErrInvalidPerlOp:
		detail = "perl_op" // (?=…), (?!…), (?<=…): no looking around in RE2
	case syntax.ErrInvalidEscape:
		detail = "escape"
		if len(se.Expr) == 2 && se.Expr[1] >= '1' && se.Expr[1] <= '9' {
			detail = "backreference"
		}
	case syntax.ErrTrailingBackslash:
		detail = "trailing_backslash"
	case syntax.ErrMissingRepeatArgument, syntax.ErrInvalidRepeatOp:
		detail = "repeat"
	case syntax.ErrInvalidRepeatSize:
		detail = "repeat_size"
	case syntax.ErrInvalidCharRange, syntax.ErrInvalidCharClass:
		detail = "char_class"
	case syntax.ErrNestingDepth, syntax.ErrLarge:
		detail = "too_complex"
	default:
		detail = "other"
	}
	return detail, se.Expr
}

// parsePattern checks a pattern's shape and returns it parsed and compiled.
// It is kept as written: a space in a pattern is a space in the command
// (^go  is go and a word after it).
func parsePattern(pattern string) (string, *syntax.Regexp, *regexp.Regexp, error) {
	p := pattern
	switch {
	case strings.TrimSpace(p) == "":
		return "", nil, nil, errRulePatternEmpty
	case len(p) > maxRulePatternBytes:
		return "", nil, nil, errRulePatternLong
	case strings.ContainsAny(p, "\x00\n\r") || !utf8.ValidString(p):
		return "", nil, nil, errRulePatternLines
	}
	parsed, err := syntax.Parse(p, syntax.Perl)
	if err != nil {
		detail, expr := patternSyntaxDetail(err)
		return "", nil, nil, &ruleSyntaxError{Detail: detail, Expr: expr, err: err}
	}
	re, err := regexp.Compile(p)
	if err != nil {
		detail, expr := patternSyntaxDetail(err)
		return "", nil, nil, &ruleSyntaxError{Detail: detail, Expr: expr, err: err}
	}
	return p, parsed, re, nil
}

// normalizePattern checks a pattern for a rule with the effect and returns
// it in its stored form.
func normalizePattern(pattern, effect string) (string, error) {
	p, parsed, re, err := parsePattern(pattern)
	if err != nil {
		return "", err
	}
	if re.MatchString("") {
		return "", errRuleMatchesAll
	}
	if effect != EffectAllow {
		return p, nil
	}
	if !anchoredAtStart(parsed) {
		return "", errRuleAnchor
	}
	if tooBroad(parsed) {
		return "", errRuleTooBroad
	}
	if allowsBanned(parsed) {
		return "", errRuleBanned
	}
	// What the pattern names before its first wildcard, when that is a
	// risky command on its own: such a command is never covered anyway, and
	// the rule would say otherwise.
	if lit := literalStart(parsed); lit != "" && len(tools.DangerousFragments(lit)) > 0 {
		return "", errRuleDanger
	}
	return p, nil
}

// anchoredAtStart reports a pattern every match of which starts at the
// start of the text: ^, not (?m)^, in front of every alternative.
func anchoredAtStart(re *syntax.Regexp) bool {
	switch re.Op {
	case syntax.OpBeginText:
		return true
	case syntax.OpConcat:
		return len(re.Sub) > 0 && anchoredAtStart(re.Sub[0])
	case syntax.OpCapture:
		return anchoredAtStart(re.Sub[0])
	case syntax.OpAlternate:
		for _, sub := range re.Sub {
			if !anchoredAtStart(sub) {
				return false
			}
		}
		return len(re.Sub) > 0
	}
	return false
}

// literalStart is the literal text an anchored pattern starts with, up to
// its first construct that is not one: "go test" for ^go test( |$).
func literalStart(re *syntax.Regexp) string {
	if re.Op != syntax.OpConcat || len(re.Sub) < 2 || re.Sub[0].Op != syntax.OpBeginText {
		return ""
	}
	var b strings.Builder
	for _, sub := range re.Sub[1:] {
		if sub.Op != syntax.OpLiteral || sub.Flags&syntax.FoldCase != 0 {
			break
		}
		b.WriteString(string(sub.Rune))
	}
	return b.String()
}

// programWords is the programs an anchored pattern can start with: every
// text a match can begin with, up to the first space or the end of the
// text. ok is false when that is not a small, finite set of names spelled
// out — when a wildcard, a class of many characters, a repetition or a
// case-insensitive letter stands where the program's name is, or when the
// name is not followed by a space or the end (^make also matches makepkg).
// An allow pattern must name its programs (tooBroad).
func programWords(re *syntax.Regexp) ([]string, bool) {
	words, ok := wordLang(re, 0)
	if !ok || len(words) == 0 {
		return nil, false
	}
	var out []string
	for _, w := range words {
		if !w.cut || w.s == "" {
			return nil, false
		}
		if !slices.Contains(out, w.s) {
			out = append(out, w.s)
		}
	}
	return out, true
}

// wordPart is a start of the text a pattern can match: s so far, and cut
// once a space or the end of the text closed the first word.
type wordPart struct {
	s   string
	cut bool
}

const (
	maxWordParts = 256
	maxWordLen   = 128
	maxWordDepth = 64
)

// wordLang is the starts a pattern's matches can have, up to their first
// word's end; false when there are too many, or not finitely many.
func wordLang(re *syntax.Regexp, depth int) ([]wordPart, bool) {
	if depth > maxWordDepth {
		return nil, false
	}
	one := func(s string) []wordPart {
		if i := strings.IndexByte(s, ' '); i >= 0 {
			return []wordPart{{s: s[:i], cut: true}}
		}
		return []wordPart{{s: s}}
	}
	switch re.Op {
	case syntax.OpLiteral:
		if re.Flags&syntax.FoldCase != 0 {
			return nil, false
		}
		return one(string(re.Rune)), true
	case syntax.OpCharClass:
		var out []wordPart
		for i := 0; i+1 < len(re.Rune); i += 2 {
			for r := re.Rune[i]; r <= re.Rune[i+1]; r++ {
				if len(out) >= 16 {
					return nil, false
				}
				out = append(out, one(string(r))...)
			}
		}
		return out, true
	case syntax.OpEndText:
		return []wordPart{{cut: true}}, true
	case syntax.OpEmptyMatch, syntax.OpBeginText, syntax.OpWordBoundary, syntax.OpNoWordBoundary:
		return []wordPart{{}}, true
	case syntax.OpCapture:
		return wordLang(re.Sub[0], depth+1)
	case syntax.OpAlternate:
		var out []wordPart
		for _, sub := range re.Sub {
			parts, ok := wordLang(sub, depth+1)
			if !ok || len(out)+len(parts) > maxWordParts {
				return nil, false
			}
			out = append(out, parts...)
		}
		return out, true
	case syntax.OpConcat:
		parts := []wordPart{{}}
		for _, sub := range re.Sub {
			open := false
			for _, p := range parts {
				if !p.cut {
					open = true
					break
				}
			}
			if !open {
				break
			}
			next, ok := wordLang(sub, depth+1)
			if !ok {
				return nil, false
			}
			var grown []wordPart
			for _, p := range parts {
				if p.cut {
					grown = append(grown, p)
					continue
				}
				for _, n := range next {
					w := wordPart{s: p.s + n.s, cut: n.cut}
					if len(w.s) > maxWordLen {
						return nil, false
					}
					grown = append(grown, w)
				}
				if len(grown) > maxWordParts {
					return nil, false
				}
			}
			parts = grown
		}
		return parts, true
	case syntax.OpQuest:
		parts, ok := wordLang(re.Sub[0], depth+1)
		if !ok {
			return nil, false
		}
		return append([]wordPart{{}}, parts...), true
	case syntax.OpStar, syntax.OpPlus, syntax.OpRepeat:
		parts, ok := wordLang(re.Sub[0], depth+1)
		if !ok {
			return nil, false
		}
		if re.Op == syntax.OpRepeat && re.Max >= 0 && re.Max <= 4 {
			// A small count: spelled out.
			out := []wordPart{}
			seq := []wordPart{{}}
			for k := 0; k <= re.Max; k++ {
				if k >= re.Min {
					out = append(out, seq...)
				}
				var grown []wordPart
				for _, p := range seq {
					if p.cut {
						grown = append(grown, p)
						continue
					}
					for _, n := range parts {
						grown = append(grown, wordPart{s: p.s + n.s, cut: n.cut})
					}
				}
				if len(grown) > maxWordParts {
					return nil, false
				}
				seq = grown
			}
			return out, true
		}
		// Unbounded: finite only when every turn either closes the word
		// or adds nothing to it.
		out := []wordPart{{}}
		for _, p := range parts {
			if !p.cut && p.s != "" {
				return nil, false
			}
			out = append(out, p)
		}
		return out, true
	}
	return nil, false
}

// tooBroad reports an allow pattern that does not name its programs
// (programWords).
func tooBroad(parsed *syntax.Regexp) bool {
	_, ok := programWords(parsed)
	return !ok
}

// allowsBanned reports an allow pattern that names a program which runs
// whatever it is given (bash, python3, sudo, xargs…), or that starts with a
// subcommand that does (npm run, go run, git config…). A pattern that only
// could reach one of those subcommands (^npm( |$)) is let be: such a
// command is never covered whatever the pattern says (allowable).
func allowsBanned(parsed *syntax.Regexp) bool {
	programs, _ := programWords(parsed)
	for _, p := range programs {
		if bannedPrograms[filepath.Base(p)] {
			return true
		}
	}
	program, rest, _ := strings.Cut(literalStart(parsed), " ")
	sub, _, _ := strings.Cut(rest, " ")
	return program != "" && sub != "" && bannedPrefixes[filepath.Base(program)+"/"+sub]
}

// patternCarriesSecret reports a pattern that would keep a credential: one
// shaped like a known key, or whose literal start is a command that carries
// one (^curl -u app:s3cret ).
func patternCarriesSecret(pattern string) bool {
	if tokenShaped(pattern) {
		return true
	}
	parsed, err := syntax.Parse(pattern, syntax.Perl)
	if err != nil {
		return false
	}
	lit := literalStart(parsed)
	if lit == "" {
		lit = literalAnywhere(parsed)
	}
	// Cut inside a quote, the literal ends where a value would start: what
	// it holds is a pattern, not a credential.
	return lit != "" && tools.ParseCommandLine(lit).Err == nil && commandCarriesSecret(lit)
}

// literalAnywhere is the longest literal run of a pattern, for the
// credential check of one that is not anchored.
func literalAnywhere(re *syntax.Regexp) string {
	best := ""
	var walk func(*syntax.Regexp)
	walk = func(r *syntax.Regexp) {
		if r.Op == syntax.OpLiteral && len(string(r.Rune)) > len(best) {
			best = string(r.Rune)
		}
		for _, sub := range r.Sub {
			walk(sub)
		}
	}
	walk(re)
	return best
}

// normalizeNote checks a rule's note and returns it trimmed.
func normalizeNote(note string) (string, error) {
	n := strings.TrimSpace(note)
	if utf8.RuneCountInString(n) > maxRuleNoteRunes {
		return "", errRuleNoteLong
	}
	if strings.ContainsAny(n, "\x00\n\r") {
		return "", errors.New("a note is one line")
	}
	return n, nil
}

// prefixPattern is the pattern a prefix rule reads as: the program (and its
// subcommand) at the start, then a space or the end.
func prefixPattern(prefix []string) string {
	quoted := make([]string, len(prefix))
	for i, w := range prefix {
		quoted[i] = regexp.QuoteMeta(w)
	}
	return "^" + strings.Join(quoted, " ") + "( |$)"
}

// Compiled patterns, kept: a rule is matched on every call it may decide.
var (
	rulePatterns   sync.Map // pattern -> *regexp.Regexp
	rulePatternsN  int
	rulePatternsMu sync.Mutex
)

const maxCachedPatterns = 4096

// compiledPattern is a stored pattern compiled; nil when it does not compile
// (written by hand), which matches nothing.
func compiledPattern(pattern string) *regexp.Regexp {
	if re, ok := rulePatterns.Load(pattern); ok {
		return re.(*regexp.Regexp)
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		return nil
	}
	rulePatternsMu.Lock()
	if rulePatternsN >= maxCachedPatterns {
		rulePatterns.Range(func(k, _ any) bool { rulePatterns.Delete(k); return true })
		allowSafe.Range(func(k, _ any) bool { allowSafe.Delete(k); return true })
		rulePatternsN = 0
	}
	if _, loaded := rulePatterns.LoadOrStore(pattern, re); !loaded {
		rulePatternsN++
	}
	rulePatternsMu.Unlock()
	return re
}

// allowSafe remembers, per pattern, whether it may be an allow rule's.
var allowSafe sync.Map // pattern -> bool

// allowPatternSafe reports a stored pattern that may be an allow rule's
// (normalizePattern), once per pattern: a file edited by hand cannot turn an
// allow rule into "run anything".
func allowPatternSafe(pattern string) bool {
	if ok, found := allowSafe.Load(pattern); found {
		return ok.(bool)
	}
	normalized, err := normalizePattern(pattern, EffectAllow)
	ok := err == nil && normalized == pattern
	rulePatternsMu.Lock()
	if rulePatternsN < maxCachedPatterns {
		allowSafe.Store(pattern, ok)
	}
	rulePatternsMu.Unlock()
	return ok
}

// rulePattern is the pattern a saved rule matches with: its own, or the one
// its prefix reads as; "" for an exact rule.
func rulePattern(spec RuleSpec) string {
	switch spec.Kind {
	case RuleRegex:
		return spec.Pattern
	case RulePrefix:
		return prefixPattern(spec.Prefix)
	}
	return ""
}

// subcommandAt is where a command's subcommand is: the first argument that is
// not an option, git's own options and their values skipped as the danger
// table reads them; 0 for none.
func subcommandAt(words []string) int {
	if len(words) == 0 {
		return 0
	}
	git := filepath.Base(words[0]) == "git"
	for i := 1; i < len(words); i++ {
		v := words[i]
		switch {
		case git && (v == "-C" || v == "-c" || v == "--git-dir" || v == "--work-tree" || v == "--namespace"):
			i++
		case strings.HasPrefix(v, "-"):
		default:
			return i
		}
	}
	return 0
}

// pieceReadings are the texts a rule that narrows reads one command as: as
// written; with the program's path dropped; with the options in front of the
// subcommand skipped. The same text is listed once. A program the shell
// rewrites ($GIT, ~/bin/git) is read as written only: what it becomes is not
// known, and the prefix rules never matched it.
func pieceReadings(p tools.RulePiece) []string {
	out := []string{p.Text()}
	if len(p.Words) == 0 || len(p.Tokens) != len(p.Words) || !p.Literal {
		return out
	}
	add := func(tokens []string) {
		text := tools.JoinRuleTokens(tokens, p.Redirs)
		for _, have := range out {
			if have == text {
				return
			}
		}
		out = append(out, text)
	}
	base := tools.RuleWord(filepath.Base(p.Words[0]))
	add(append([]string{base}, p.Tokens[1:]...))
	if i := subcommandAt(p.Words); i > 1 {
		add(append([]string{base}, p.Tokens[i:]...))
	}
	return out
}

// restrictPieces are the commands a rule that narrows looks at for a call:
// a bash call's commands (tools.RulePieces), and for project_git the git
// verbs it stands for, so that "always deny git commit" also holds for a
// commit made without a shell. ok is false for any other call.
func restrictPieces(req agent.GateRequest) (pieces []tools.RulePiece, ok bool) {
	if req.ToolName == tools.ProjectGitName {
		if tools.ProjectGitReadOnly(req.Args) {
			return []tools.RulePiece{{Words: []string{"git", "status"}, Tokens: []string{"git", "status"}, Literal: true}}, true
		}
		return []tools.RulePiece{{Words: []string{"git", "add"}, Tokens: []string{"git", "add"}, Literal: true}, {Words: []string{"git", "commit"}, Tokens: []string{"git", "commit"}, Literal: true}}, true
	}
	call, shell := bashCallOf(req)
	if !shell {
		return nil, false
	}
	return tools.RulePieces(call.Command), true
}

// pieceMatch is where a pattern matched a call: which command, which of its
// readings, and the span of the match in that reading.
type pieceMatch struct {
	Piece, Reading int
	Text           string
	Start, End     int
}

// matchPieces is the first place a pattern matches one of the pieces.
func matchPieces(re *regexp.Regexp, pieces []tools.RulePiece, readings [][]string) (pieceMatch, bool) {
	if re == nil {
		return pieceMatch{}, false
	}
	for i := range pieces {
		for j, text := range readings[i] {
			if loc := re.FindStringIndex(text); loc != nil {
				return pieceMatch{Piece: i, Reading: j, Text: text, Start: loc[0], End: loc[1]}, true
			}
		}
	}
	return pieceMatch{}, false
}

// readingsOf lists each piece's readings.
func readingsOf(pieces []tools.RulePiece) [][]string {
	out := make([][]string, len(pieces))
	for i, p := range pieces {
		out[i] = pieceReadings(p)
	}
	return out
}

// allowable reports a command of a plain chain that an allow rule may cover,
// whatever its pattern says: not a program that runs what it is given, not
// git with its own options in front of the subcommand, not git with an
// option that runs a program.
func allowable(words []string) bool {
	if len(words) == 0 {
		return false
	}
	program, sub := filepath.Base(words[0]), ""
	if len(words) > 1 {
		sub = words[1]
	}
	if bannedPrefix(program, sub) {
		return false
	}
	if program != "git" {
		return true
	}
	if sub == "" || strings.HasPrefix(sub, "-") {
		return false
	}
	for _, w := range words[2:] {
		if w == "--" {
			break
		}
		for _, opt := range gitRunOptions[sub] {
			long := strings.HasPrefix(opt, "--")
			if w == opt || long && strings.HasPrefix(w, opt+"=") ||
				!long && len(w) > 1 && w[0] == '-' && w[1] != '-' && strings.ContainsRune(w[1:], rune(opt[1])) {
				return false
			}
		}
	}
	return true
}

// allowPattern is an allow rule ready to match, with the audit rule a call it
// covers is passed under.
type allowPattern struct {
	re    *regexp.Regexp
	audit string
}

// allowCovers is the allow pattern that covers one command of a plain chain,
// or nil.
func allowCovers(c *tools.SimpleCommand, patterns []allowPattern) *allowPattern {
	words := make([]string, len(c.Words))
	for i, w := range c.Words {
		words[i] = w.Value
	}
	if !allowable(words) {
		return nil
	}
	text := tools.CommandRuleText(c)
	for i := range patterns {
		if patterns[i].re != nil && patterns[i].re.MatchString(text) {
			return &patterns[i]
		}
	}
	return nil
}

// coveredByPatterns is the audit rule of the allow patterns that cover a bash
// call, or "": a plain chain, run in a workdir inside the scope, each command
// of which is covered by a pattern (and its program resolves outside
// everything the session can write) or only reads. At least one command must
// be covered: a line that only reads is the read-only list's to pass, in the
// modes that list applies to.
func coveredByPatterns(call bashCall, patterns []allowPattern, scope tools.ReadScope) string {
	if !tools.WorkdirInside(call.Workdir, scope) {
		return ""
	}
	line := tools.ParseCommandLine(call.Command)
	if !line.PlainChain() {
		return ""
	}
	audit := ""
	for _, c := range line.Commands {
		if len(c.Words) == 0 {
			continue
		}
		if p := allowCovers(c, patterns); p != nil && tools.ProgramOutside(c.Words[0].Value, call.Workdir, scope) {
			if audit == "" {
				audit = p.audit
			}
			continue
		}
		if ro, _ := tools.ReadOnlyCommand(c.Source(), call.Workdir, scope); !ro {
			return ""
		}
	}
	return audit
}

// coveredByPrefixes is coveredByPatterns for prefix rules.
func coveredByPrefixes(call bashCall, prefixes [][]string, scope tools.ReadScope) bool {
	patterns := make([]allowPattern, 0, len(prefixes))
	for _, p := range prefixes {
		patterns = append(patterns, allowPattern{re: compiledPattern(prefixPattern(p)), audit: RuleSavedPrefix})
	}
	return coveredByPatterns(call, patterns, scope) != ""
}
