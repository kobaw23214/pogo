package tools

import (
	"errors"
	"slices"
	"strings"
)

// A bash command, taken apart far enough for the approval policy to reason about
// it by structure instead of by substring.
//
// Three readers use the result. The read-only table (command_readonly.go) asks
// whether every command in the line only reads, so the line can run without a
// confirmation. The danger table (command_danger.go) asks whether any command in
// it, at any depth, is worth a red card. Saved allow rules (web/policy_rules.go)
// ask what each command starts with. All three need the same thing first: where
// one command ends and the next begins, and which words reached the program as
// written.
//
// It is not bash. It reads what a model actually types — chains, pipes, quotes,
// redirections, substitutions, here-documents, the control-flow keywords — and
// it is conservative about everything else: whatever it does not recognise is
// recorded as a reason the line is not a plain chain, never guessed at. The
// consequence of a gap is a confirmation card, which is the behaviour without
// this file.
//
// None of this is a security boundary. A command that passes here is one the
// policy does not interrupt for; what a command can reach is decided by the
// sandbox.

// UnsplitKind names one thing that keeps a line from being a plain chain of
// simple commands. Together the kinds are the "cannot be split" table: a line
// with any of them is judged as a whole, and for the read-only question the
// answer is no.
type UnsplitKind string

const (
	// UnsplitSubstitution is $(…), `…`, <(…) or >(…): another command runs
	// inside this one, and its output becomes words nobody has seen.
	UnsplitSubstitution UnsplitKind = "substitution"
	// UnsplitControlFlow is if, for, while, until, case, select, function,
	// coproc, [[ … ]], (( … )) or a function definition.
	UnsplitControlFlow UnsplitKind = "control-flow"
	// UnsplitGrouping is ( … ) or { …; }.
	UnsplitGrouping UnsplitKind = "grouping"
	// UnsplitBackground is a command ended with &.
	UnsplitBackground UnsplitKind = "background"
	// UnsplitHereDoc is <<, <<- or <<<: the command's input is in the line.
	UnsplitHereDoc UnsplitKind = "here-document"
	// UnsplitRedirect is a redirection to or from a file. Duplicating one
	// descriptor onto another and anything aimed at /dev/null are not reasons;
	// see Redirect.Harmless.
	UnsplitRedirect UnsplitKind = "redirection"
	// UnsplitExpansion is a word the shell rewrites before the program sees
	// it: $VAR, ${…}, $((…)), $'…', a glob, a brace list, a leading ~.
	UnsplitExpansion UnsplitKind = "expansion"
	// UnsplitAssignment is NAME=value in front of a command, or alone.
	UnsplitAssignment UnsplitKind = "assignment"
	// UnsplitSyntax is text this parser could not read to the end.
	UnsplitSyntax UnsplitKind = "syntax"
)

// UnsplitKinds is the table in a fixed order, for tests and for anything that
// documents it.
var UnsplitKinds = []UnsplitKind{
	UnsplitSubstitution, UnsplitControlFlow, UnsplitGrouping, UnsplitBackground,
	UnsplitHereDoc, UnsplitRedirect, UnsplitExpansion, UnsplitAssignment, UnsplitSyntax,
}

// Unsplit is one reason, with where it was first seen.
type Unsplit struct {
	Kind UnsplitKind
	// At is a byte offset into CommandLine.Source. For a reason found inside
	// backticks or a here-document it is where that construct starts.
	At int
}

// CommandLine is a parsed bash command string.
type CommandLine struct {
	Source string
	// Commands holds every simple command in the line in source order,
	// including the ones nested in substitutions, groups, control flow and
	// function bodies (Depth says how deep).
	Commands []*SimpleCommand
	// Reasons says why the line is not a plain chain. One entry per kind.
	Reasons []Unsplit
	// Functions are the names the line defines as shell functions.
	Functions []Word
	// Err is set when the text ended inside a quote, a substitution or a
	// similar construct.
	Err error
}

// PlainChain reports a line made only of simple commands joined by &&, ||, ;,
// | or a newline, every word of which reaches its program as written.
func (l *CommandLine) PlainChain() bool {
	return l.Err == nil && len(l.Reasons) == 0 && len(l.Commands) > 0
}

// Has reports whether the line has a reason of the given kind.
func (l *CommandLine) Has(kind UnsplitKind) bool {
	for _, r := range l.Reasons {
		if r.Kind == kind {
			return true
		}
	}
	return false
}

// Kinds lists the reasons in the order they were first seen.
func (l *CommandLine) Kinds() []UnsplitKind {
	out := make([]UnsplitKind, 0, len(l.Reasons))
	for _, r := range l.Reasons {
		out = append(out, r.Kind)
	}
	return out
}

// SimpleCommand is one program invocation: assignments, a name and arguments,
// redirections.
type SimpleCommand struct {
	// Assigns are the NAME=value words in front of the name.
	Assigns []Word
	// Words are the name and the arguments. Empty for a bare assignment or a
	// bare redirection.
	Words  []Word
	Redirs []Redirect
	// Depth is 0 for a command of the line itself and one more for each
	// substitution, group or re-read string it sits in.
	Depth int
	// Next is the operator after the command: "&&", "||", ";", "|", "|&", "&",
	// "\n", or "" at the end.
	Next string
	// Piped reports that the command reads the output of the one before it.
	Piped bool
	// OpStart is the offset of the operator in front of the command, or -1.
	OpStart int

	source string
}

// Name is the program as written, when it is literal; "" otherwise.
func (c *SimpleCommand) Name() string {
	if len(c.Words) == 0 || !c.Words[0].Literal {
		return ""
	}
	return c.Words[0].Value
}

// Text is the source between two byte offsets of the string the command was
// read from (which, for a command inside backticks, is not the line's).
func (c *SimpleCommand) Text(from, to int) string {
	if from < 0 || to > len(c.source) || from > to {
		return ""
	}
	return c.source[from:to]
}

// Source is the command as written: from its first word, assignment or
// redirection to its last.
func (c *SimpleCommand) Source() string {
	start, end := -1, -1
	span := func(from, to int) {
		if start < 0 || from < start {
			start = from
		}
		if to > end {
			end = to
		}
	}
	for _, w := range c.Assigns {
		span(w.Start, w.End)
	}
	for _, w := range c.Words {
		span(w.Start, w.End)
	}
	for _, r := range c.Redirs {
		span(r.Start, r.End)
	}
	if start < 0 {
		return ""
	}
	return c.Text(start, end)
}

// Word is one shell word.
type Word struct {
	// Value is the word with its quoting removed. It is what the program
	// receives only when Literal is true; otherwise the parts the shell would
	// replace are left in as written.
	Value string
	// Start and End delimit the word in the source it was read from.
	Start, End int
	// Literal reports that nothing in the word is expanded: what is written is
	// what arrives.
	Literal bool
	// Quoted reports that some part of the word was quoted or escaped.
	Quoted bool
	// Subst reports a command or process substitution inside the word.
	Subst bool
	// Expands reports $VAR, ${…}, $((…)) or $'…'.
	Expands bool
	// Glob reports an unquoted *, ?, […], a brace list or a leading ~.
	Glob bool
}

// Redirect is one redirection.
type Redirect struct {
	// Op is the operator: ">", ">>", "<", "<<", "<<-", "<<<", ">&", "<&", "&>",
	// "&>>", ">|" or "<>".
	Op string
	// FD is the descriptor written in front of the operator, "" when absent.
	FD string
	// Target is the word after the operator; for a here-document, its
	// delimiter.
	Target     Word
	Start, End int
	// Body is a here-document's text. BodyLiteral reports a quoted delimiter,
	// which switches expansion off inside the text.
	Body        string
	BodyLiteral bool
}

// Harmless reports a redirection that neither reads nor writes a file: one
// descriptor duplicated onto or closed against another (2>&1, >&2, 2>&-), or
// anything sent to or taken from /dev/null.
func (r Redirect) Harmless() bool {
	if !r.Target.Literal {
		return false
	}
	t := r.Target.Value
	switch r.Op {
	case ">&", "<&":
		// >&word with a word that is not a descriptor is csh's "both streams
		// to a file".
		return t == "-" || isDigits(t) || (strings.HasSuffix(t, "-") && isDigits(strings.TrimSuffix(t, "-")))
	case ">", ">>", ">|", "&>", "&>>", "<":
		return t == "/dev/null"
	}
	return false
}

// WritesFile reports a redirection that opens its target for writing.
func (r Redirect) WritesFile() bool {
	switch r.Op {
	case ">", ">>", ">|", "&>", "&>>", "<>":
		return true
	case ">&":
		return !r.Harmless()
	}
	return false
}

// maxCommandNesting bounds recursion on hostile input; nothing a person or a
// model writes comes close.
const maxCommandNesting = 48

type listMode int

const (
	listTop   listMode = iota // to the end of the text
	listParen                 // to the matching )
	listCase                  // to ;; ;& ;;& or esac
)

type cmdParser struct {
	src   string
	i     int
	depth int
	nest  int
	// base is where this text sits in the outermost source, for reasons found
	// in text that was unescaped before it was read (backticks, here-documents).
	base int
	sub  bool

	line     *CommandLine
	heredocs []pendingHeredoc
}

type pendingHeredoc struct {
	cmd     *SimpleCommand
	index   int
	delim   string
	strip   bool
	literal bool
}

// ParseCommandLine reads a bash command string. It always returns a result;
// what it could not make sense of is in Reasons and Err.
func ParseCommandLine(src string) *CommandLine {
	line := &CommandLine{Source: src}
	p := &cmdParser{src: src, line: line}
	p.list(listTop)
	return line
}

func (p *cmdParser) note(kind UnsplitKind, at int) {
	if p.line.Has(kind) {
		return
	}
	if p.sub {
		at = p.base
	}
	p.line.Reasons = append(p.line.Reasons, Unsplit{Kind: kind, At: at})
}

func (p *cmdParser) fail(msg string) {
	if p.line.Err == nil {
		p.line.Err = errors.New(msg)
	}
	p.note(UnsplitSyntax, p.i)
}

func (p *cmdParser) eof() bool { return p.i >= len(p.src) }

func (p *cmdParser) has(s string) bool { return strings.HasPrefix(p.src[p.i:], s) }

// child reads text that is a command line of its own — the inside of
// backticks, the expansions of a here-document — and files what it finds under
// this line.
func (p *cmdParser) child(text string, at int) *cmdParser {
	base := at
	if p.sub {
		base = p.base
	}
	return &cmdParser{src: text, depth: p.depth + 1, nest: p.nest, base: base, sub: true, line: p.line}
}

// blanks skips spaces, tabs, line continuations and a comment, stopping in
// front of a newline.
func (p *cmdParser) blanks() {
	for !p.eof() {
		switch c := p.src[p.i]; {
		case c == ' ' || c == '\t':
			p.i++
		case c == '\\' && p.i+1 < len(p.src) && p.src[p.i+1] == '\n':
			p.i += 2
		case c == '#':
			// Only ever called between words, where # starts a comment.
			for !p.eof() && p.src[p.i] != '\n' {
				p.i++
			}
			return
		default:
			return
		}
	}
}

// blankLines skips blanks and newlines, reading any here-document bodies that
// a newline brings due.
func (p *cmdParser) blankLines() (sawNewline bool) {
	for {
		p.blanks()
		if p.eof() || p.src[p.i] != '\n' {
			return sawNewline
		}
		p.newline()
		sawNewline = true
	}
}

// newline consumes one newline and the here-document bodies waiting for it.
func (p *cmdParser) newline() {
	p.i++
	pending := p.heredocs
	p.heredocs = nil
	for _, h := range pending {
		start := p.i
		var body strings.Builder
		for !p.eof() {
			end := strings.IndexByte(p.src[p.i:], '\n')
			var text string
			if end < 0 {
				text, p.i = p.src[p.i:], len(p.src)
			} else {
				text, p.i = p.src[p.i:p.i+end], p.i+end+1
			}
			probe := text
			if h.strip {
				probe = strings.TrimLeft(probe, "\t")
			}
			if probe == h.delim {
				break
			}
			body.WriteString(text)
			body.WriteByte('\n')
		}
		h.cmd.Redirs[h.index].Body = body.String()
		if !h.literal {
			// An unquoted delimiter leaves $(…) and `…` live inside the text.
			p.child(body.String(), start).expansionsIn()
		}
	}
}

// expansionsIn walks free text for the substitutions the shell would run in
// it, the way it does inside a here-document.
func (p *cmdParser) expansionsIn() {
	var w Word
	var sink strings.Builder
	for !p.eof() {
		switch p.src[p.i] {
		case '\\':
			p.i += 2
		case '$':
			p.dollar(&w, &sink, true)
		case '`':
			p.backtick(&w, &sink)
		default:
			p.i++
		}
	}
}

// list reads commands up to the end of the text, the closing ) of a group or
// substitution, or the end of one case branch.
func (p *cmdParser) list(mode listMode) (closed bool) {
	p.nest++
	defer func() { p.nest-- }()
	if p.nest > maxCommandNesting {
		p.fail("nested too deeply")
		p.i = len(p.src)
		return false
	}
	var prev *SimpleCommand
	piped := false
	opStart := -1
	for {
		if p.blankLines() && prev != nil && prev.Next == "" {
			prev.Next = "\n"
		}
		if p.eof() {
			return false
		}
		if p.src[p.i] == ')' {
			if mode == listParen {
				p.i++
				return true
			}
			// In a case branch a ) with nothing in front of it belongs to
			// nobody; anywhere else it is unbalanced.
			p.note(UnsplitSyntax, p.i)
			p.i++
			continue
		}
		if mode == listCase && p.reservedAt("esac") {
			return true
		}
		start := p.i
		cmd := p.command(piped, opStart)
		if cmd != nil {
			prev = cmd
		}
		p.blanks()
		if p.eof() {
			return false
		}
		sep, at := "", p.i
		switch c := p.src[p.i]; {
		case c == '\n':
			p.newline()
			sep = "\n"
		case c == ';':
			if p.has(";;") || p.has(";&") {
				switch {
				case p.has(";;&"):
					p.i += 3
				default:
					p.i += 2
				}
				if mode == listCase {
					return true
				}
				p.note(UnsplitSyntax, at)
				sep = ";"
				break
			}
			p.i++
			sep = ";"
		case c == '&':
			if p.has("&&") {
				p.i += 2
				sep = "&&"
				break
			}
			p.i++
			sep = "&"
			p.note(UnsplitBackground, at)
		case c == '|':
			switch {
			case p.has("||"):
				p.i += 2
				sep = "||"
			case p.has("|&"):
				p.i += 2
				sep = "|&"
			default:
				p.i++
				sep = "|"
			}
		case c == ')':
			// The loop's head closes the list or reports it.
			continue
		default:
			// The command reader stopped at something that is neither an
			// operator nor the end.
			if p.i == start {
				p.note(UnsplitSyntax, p.i)
				p.i++
			}
			continue
		}
		if cmd != nil {
			cmd.Next = sep
		}
		piped = sep == "|" || sep == "|&"
		opStart = at
	}
}

var reservedWords = []string{
	"function", "select", "coproc", "until", "while", "then", "elif", "else", "done",
	"esac", "case", "time", "for", "if", "fi", "do", "[[", "{", "}", "!",
}

// reservedAt reports the keyword at the cursor, unquoted and whole.
func (p *cmdParser) reservedAt(word string) bool {
	if !p.has(word) {
		return false
	}
	end := p.i + len(word)
	if end >= len(p.src) {
		return true
	}
	switch p.src[end] {
	case ' ', '\t', '\n', ';', '&', '|', '(', ')', '<', '>':
		return true
	}
	return false
}

func (p *cmdParser) reserved() string {
	for _, w := range reservedWords {
		if p.reservedAt(w) {
			return w
		}
	}
	return ""
}

// command reads one element of a pipeline. It returns the simple command it
// read, or nil for a group, a keyword or nothing at all; whatever those
// contained is already in the line.
func (p *cmdParser) command(piped bool, opStart int) *SimpleCommand {
	for {
		p.blanks()
		if p.eof() {
			return nil
		}
		switch c := p.src[p.i]; c {
		case '\n', ';', '&', '|', ')':
			if c == '&' && p.has("&>") {
				return p.simple(piped, opStart)
			}
			return nil
		case '(':
			at := p.i
			if p.has("((") && p.arithmetic(2) {
				p.note(UnsplitControlFlow, at)
			} else {
				p.note(UnsplitGrouping, at)
				p.i++
				p.depth++
				closed := p.list(listParen)
				p.depth--
				if !closed {
					p.fail("unclosed (")
				}
			}
			// Redirections may follow a group: ( … ) > file.
			p.blanks()
			if !p.eof() && (p.src[p.i] == '<' || p.src[p.i] == '>' || p.fdPrefix() > 0) {
				p.simple(false, -1)
			}
			return nil
		}
		at := p.i
		switch kw := p.reserved(); kw {
		case "":
			return p.simple(piped, opStart)
		case "!":
			// Negation changes the exit status, nothing else.
			p.i++
		case "time":
			p.i += len(kw)
			p.blanks()
			if p.reservedAt("-p") {
				p.i += 2
			}
		case "{", "}":
			p.note(UnsplitGrouping, at)
			p.i++
		case "for", "select":
			p.note(UnsplitControlFlow, at)
			p.i += len(kw)
			p.forHeader()
		case "case":
			p.note(UnsplitControlFlow, at)
			p.i += len(kw)
			p.caseClause()
		case "function":
			p.note(UnsplitControlFlow, at)
			p.i += len(kw)
			p.blanks()
			if !p.eof() {
				name := p.word()
				p.line.Functions = append(p.line.Functions, name)
				p.blanks()
				p.emptyParens()
			}
		case "[[":
			p.note(UnsplitControlFlow, at)
			p.i += len(kw)
			p.conditional()
		default:
			// if then elif else fi while until do done coproc esac: the word
			// after each is a command again.
			p.note(UnsplitControlFlow, at)
			p.i += len(kw)
		}
	}
}

// forHeader reads "name [in words…]" or "(( … ))" after for or select.
func (p *cmdParser) forHeader() {
	p.blanks()
	if p.has("((") {
		// for (( init; test; step )): the one place arithmetic holds a ;.
		if !p.arithmeticWith(2, true) {
			p.fail("unterminated for ((")
			p.i = len(p.src)
		}
		return
	}
	if p.eof() || isCommandEnd(p.src[p.i]) {
		return
	}
	p.word()
	p.blankLines()
	if !p.reservedAt("in") {
		return
	}
	p.i += 2
	for {
		p.blanks()
		if p.eof() || isCommandEnd(p.src[p.i]) {
			return
		}
		if w := p.word(); w.End == w.Start {
			p.i++
		}
	}
}

// caseClause reads "word in pattern) list ;; … esac".
func (p *cmdParser) caseClause() {
	p.blanks()
	if !p.eof() && !isCommandEnd(p.src[p.i]) {
		p.word()
	}
	p.blankLines()
	if !p.reservedAt("in") {
		p.note(UnsplitSyntax, p.i)
		return
	}
	p.i += 2
	for {
		p.blankLines()
		if p.eof() {
			p.fail("unterminated case")
			return
		}
		if p.reservedAt("esac") {
			p.i += 4
			return
		}
		// A pattern list: [(] word [| word]… )
		if p.src[p.i] == '(' {
			p.i++
		}
		for {
			p.blanks()
			if p.eof() {
				p.fail("unterminated case pattern")
				return
			}
			c := p.src[p.i]
			if c == ')' {
				p.i++
				break
			}
			if c == '|' || c == '\n' || c == ';' || c == '&' || c == '<' || c == '>' || c == '(' {
				p.i++
				continue
			}
			if w := p.word(); w.End == w.Start {
				p.i++
			}
		}
		p.list(listCase)
	}
}

// conditional reads the inside of [[ … ]]. Its operators are not the shell's,
// so nothing in it is a command — but a substitution in it still runs.
func (p *cmdParser) conditional() {
	for {
		p.blankLines()
		if p.eof() {
			p.fail("unterminated [[")
			return
		}
		if p.reservedAt("]]") {
			p.i += 2
			return
		}
		switch p.src[p.i] {
		case '(', ')', '<', '>', '&', '|', ';':
			p.i++
			continue
		}
		if w := p.word(); w.End == w.Start {
			p.i++
		}
	}
}

// emptyParens consumes "()" with optional blanks inside, the mark of a
// function definition.
func (p *cmdParser) emptyParens() bool {
	if p.eof() || p.src[p.i] != '(' {
		return false
	}
	j := p.i + 1
	for j < len(p.src) && (p.src[j] == ' ' || p.src[j] == '\t') {
		j++
	}
	if j >= len(p.src) || p.src[j] != ')' {
		return false
	}
	p.i = j + 1
	return true
}

// arithmetic consumes (( … )) or $(( … )) starting at the cursor, whose
// opening is skip bytes long. It reports false, with the cursor back where it
// was, when the text is not arithmetic after all — "((cd a; ls) | wc)" is two
// groups.
func (p *cmdParser) arithmetic(skip int) bool { return p.arithmeticWith(skip, false) }

func (p *cmdParser) arithmeticWith(skip int, semicolons bool) bool {
	start := p.i
	p.i += skip
	depth := 0
	for !p.eof() {
		switch c := p.src[p.i]; c {
		case ';', '\n':
			if semicolons {
				p.i++
				continue
			}
			p.i = start
			return false
		case '(':
			depth++
			p.i++
		case ')':
			if depth == 0 {
				if p.has("))") {
					p.i += 2
					return true
				}
				p.i = start
				return false
			}
			depth--
			p.i++
		default:
			p.inert(c)
		}
	}
	p.i = start
	return false
}

// inert steps over one piece of text that is not a command position, running
// into whatever substitutions it holds.
func (p *cmdParser) inert(c byte) {
	var w Word
	var sink strings.Builder
	switch c {
	case '\\':
		p.i += 2
		if p.i > len(p.src) {
			p.i = len(p.src)
		}
	case '\'':
		end := strings.IndexByte(p.src[p.i+1:], '\'')
		if end < 0 {
			p.fail("unterminated '")
			p.i = len(p.src)
			return
		}
		p.i += end + 2
	case '"':
		p.i++
		p.doubleQuoted(&w, &sink)
	case '$':
		p.dollar(&w, &sink, false)
	case '`':
		p.backtick(&w, &sink)
	default:
		p.i++
	}
}

// fdPrefix reports how many digits at the cursor are a descriptor in front of
// a redirection operator.
func (p *cmdParser) fdPrefix() int {
	j := p.i
	for j < len(p.src) && p.src[j] >= '0' && p.src[j] <= '9' {
		j++
	}
	if j == p.i || j >= len(p.src) || (p.src[j] != '<' && p.src[j] != '>') {
		return 0
	}
	return j - p.i
}

// simple reads one simple command and adds it to the line.
func (p *cmdParser) simple(piped bool, opStart int) *SimpleCommand {
	cmd := &SimpleCommand{Depth: p.depth, Piped: piped, OpStart: opStart, source: p.src}
	slot := len(p.line.Commands)
	for {
		p.blanks()
		if p.eof() {
			break
		}
		c := p.src[p.i]
		if c == '\n' || c == ';' || c == '|' || c == ')' {
			break
		}
		if c == '&' {
			if p.has("&>") {
				p.redirect(cmd, "")
				continue
			}
			break
		}
		if c == '<' || c == '>' {
			if p.i+1 < len(p.src) && p.src[p.i+1] == '(' {
				p.add(cmd, p.word())
				continue
			}
			p.redirect(cmd, "")
			continue
		}
		if c == '(' {
			// name() starts a function definition; the body follows as a
			// command of its own.
			if len(cmd.Words) == 1 && len(cmd.Assigns) == 0 && len(cmd.Redirs) == 0 && p.emptyParens() {
				p.note(UnsplitControlFlow, cmd.Words[0].Start)
				p.line.Functions = append(p.line.Functions, cmd.Words[0])
				return p.command(false, -1)
			}
			p.note(UnsplitSyntax, p.i)
			p.i++
			continue
		}
		if n := p.fdPrefix(); n > 0 {
			fd := p.src[p.i : p.i+n]
			p.i += n
			p.redirect(cmd, fd)
			continue
		}
		p.add(cmd, p.word())
	}
	if len(cmd.Words)+len(cmd.Assigns)+len(cmd.Redirs) == 0 {
		return nil
	}
	// Inserted where it started, so that the commands nested in its words come
	// after it.
	p.line.Commands = slices.Insert(p.line.Commands, slot, cmd)
	return cmd
}

// add files a word as an assignment or as part of the command.
func (p *cmdParser) add(cmd *SimpleCommand, w Word) {
	if len(cmd.Words) == 0 && isAssignmentWord(p.src[w.Start:w.End]) {
		p.note(UnsplitAssignment, w.Start)
		cmd.Assigns = append(cmd.Assigns, w)
		// NAME=( … ) is an array; its elements are words, not a group.
		if !p.eof() && p.src[p.i] == '(' && strings.HasSuffix(p.src[w.Start:w.End], "=") {
			p.i++
			for {
				p.blankLines()
				if p.eof() {
					p.fail("unterminated array")
					return
				}
				if p.src[p.i] == ')' {
					p.i++
					return
				}
				if e := p.word(); e.End == e.Start {
					p.i++
				}
			}
		}
		return
	}
	cmd.Words = append(cmd.Words, w)
}

// isAssignmentWord reports NAME=…, NAME+=… or NAME[…]=… with a plain name.
func isAssignmentWord(raw string) bool {
	i := 0
	for i < len(raw) && isNameChar(raw[i]) {
		i++
	}
	if i == 0 || (raw[0] >= '0' && raw[0] <= '9') {
		return false
	}
	if i < len(raw) && raw[i] == '[' {
		end := strings.IndexByte(raw[i:], ']')
		if end < 0 {
			return false
		}
		i += end + 1
	}
	if i < len(raw) && raw[i] == '+' {
		i++
	}
	return i < len(raw) && raw[i] == '='
}

var redirectOps = []string{"<<<", "<<-", "&>>", "<<", "<>", "<&", ">>", ">&", ">|", "&>", "<", ">"}

// redirect reads an operator and its target.
func (p *cmdParser) redirect(cmd *SimpleCommand, fd string) {
	r := Redirect{FD: fd, Start: p.i - len(fd)}
	for _, op := range redirectOps {
		if p.has(op) {
			r.Op = op
			break
		}
	}
	p.i += len(r.Op)
	p.blanks()
	if p.eof() || isCommandEnd(p.src[p.i]) || p.src[p.i] == '(' {
		p.note(UnsplitSyntax, r.Start)
		r.End = p.i
		cmd.Redirs = append(cmd.Redirs, r)
		return
	}
	r.Target = p.word()
	r.End = r.Target.End
	switch r.Op {
	case "<<", "<<-":
		p.note(UnsplitHereDoc, r.Start)
		r.BodyLiteral = r.Target.Quoted
		p.heredocs = append(p.heredocs, pendingHeredoc{
			cmd: cmd, index: len(cmd.Redirs), delim: r.Target.Value,
			strip: r.Op == "<<-", literal: r.Target.Quoted,
		})
	case "<<<":
		p.note(UnsplitHereDoc, r.Start)
	default:
		if !r.Harmless() {
			p.note(UnsplitRedirect, r.Start)
		}
	}
	cmd.Redirs = append(cmd.Redirs, r)
}

func isCommandEnd(c byte) bool {
	return c == '\n' || c == ';' || c == '&' || c == '|' || c == ')'
}

func isNameChar(c byte) bool {
	return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// word reads one word starting at the cursor. The caller has made sure the
// cursor is not on a blank or an operator, with one exception it handles: the
// < or > that opens a process substitution.
func (p *cmdParser) word() Word {
	w := Word{Start: p.i}
	var val strings.Builder
	// braces tracks open { groups and whether each has seen a comma or "..",
	// which is what makes a group a brace expansion rather than text.
	var braces []bool
	bracket := false
loop:
	for !p.eof() {
		c := p.src[p.i]
		switch c {
		case '\\':
			if p.i+1 >= len(p.src) {
				val.WriteByte('\\')
				p.i++
				continue
			}
			if p.src[p.i+1] == '\n' {
				p.i += 2
				continue
			}
			val.WriteByte(p.src[p.i+1])
			p.i += 2
			w.Quoted = true
		case '\'':
			end := strings.IndexByte(p.src[p.i+1:], '\'')
			if end < 0 {
				p.fail("unterminated '")
				val.WriteString(p.src[p.i+1:])
				p.i = len(p.src)
				break loop
			}
			val.WriteString(p.src[p.i+1 : p.i+1+end])
			p.i += end + 2
			w.Quoted = true
		case '"':
			p.i++
			w.Quoted = true
			p.doubleQuoted(&w, &val)
		case '$':
			p.dollar(&w, &val, false)
		case '`':
			p.backtick(&w, &val)
		case '<', '>':
			if p.i != w.Start || p.i+1 >= len(p.src) || p.src[p.i+1] != '(' {
				break loop
			}
			start := p.i
			p.note(UnsplitSubstitution, start)
			p.i += 2
			p.depth++
			closed := p.list(listParen)
			p.depth--
			if !closed {
				p.fail("unclosed process substitution")
			}
			w.Subst = true
			val.WriteString(p.src[start:p.i])
		case ' ', '\t', '\n', ';', '&', '|', '(', ')':
			break loop
		default:
			switch c {
			case '*', '?':
				w.Glob = true
			case '[':
				bracket = true
			case ']':
				if bracket {
					w.Glob = true
				}
			case '{':
				braces = append(braces, false)
			case ',':
				if len(braces) > 0 {
					braces[len(braces)-1] = true
				}
			case '.':
				if len(braces) > 0 && p.i+1 < len(p.src) && p.src[p.i+1] == '.' {
					braces[len(braces)-1] = true
				}
			case '}':
				if n := len(braces); n > 0 {
					if braces[n-1] {
						w.Glob = true
					}
					braces = braces[:n-1]
				}
			case '~':
				if p.i == w.Start {
					w.Glob = true
				}
			}
			val.WriteByte(c)
			p.i++
		}
	}
	w.End = p.i
	w.Value = val.String()
	w.Literal = !w.Subst && !w.Expands && !w.Glob
	if w.Expands || w.Glob {
		p.note(UnsplitExpansion, w.Start)
	}
	return w
}

// doubleQuoted reads up to the closing quote; the opening one is consumed.
func (p *cmdParser) doubleQuoted(w *Word, val *strings.Builder) {
	for !p.eof() {
		switch c := p.src[p.i]; c {
		case '"':
			p.i++
			return
		case '\\':
			if p.i+1 < len(p.src) {
				switch n := p.src[p.i+1]; n {
				case '\n':
					p.i += 2
					continue
				case '$', '`', '"', '\\':
					val.WriteByte(n)
					p.i += 2
					continue
				}
			}
			val.WriteByte('\\')
			p.i++
		case '$':
			p.dollar(w, val, true)
		case '`':
			p.backtick(w, val)
		default:
			val.WriteByte(c)
			p.i++
		}
	}
	p.fail("unterminated \"")
}

// dollar reads whatever a $ introduces: a substitution, an expansion, or
// nothing (a lone $ is text).
func (p *cmdParser) dollar(w *Word, val *strings.Builder, quoted bool) {
	start := p.i
	rest := p.src[p.i+1:]
	switch {
	case strings.HasPrefix(rest, "((") && p.arithmetic(3):
		w.Expands = true
	case strings.HasPrefix(rest, "("):
		p.note(UnsplitSubstitution, start)
		p.i += 2
		p.depth++
		closed := p.list(listParen)
		p.depth--
		if !closed {
			p.fail("unclosed $(")
		}
		w.Subst = true
	case strings.HasPrefix(rest, "{"):
		p.i += 2
		p.braced()
		w.Expands = true
	case strings.HasPrefix(rest, "["):
		// $[ … ] is the old spelling of $(( … )).
		p.i += 2
		for !p.eof() && p.src[p.i] != ']' {
			p.inert(p.src[p.i])
		}
		if !p.eof() {
			p.i++
		}
		w.Expands = true
	case !quoted && strings.HasPrefix(rest, "'"):
		// $'…' decodes escapes. What it decodes to is fixed, but working that
		// out here would be one more place to get wrong, so the word is
		// treated as not literal.
		p.i += 2
		for !p.eof() && p.src[p.i] != '\'' {
			if p.src[p.i] == '\\' {
				p.i++
			}
			p.i++
		}
		if p.eof() {
			p.fail("unterminated $'")
		} else {
			p.i++
		}
		w.Expands, w.Quoted = true, true
	case !quoted && strings.HasPrefix(rest, `"`):
		// $"…" is a translated string.
		p.i += 2
		var inner strings.Builder
		p.doubleQuoted(w, &inner)
		w.Expands, w.Quoted = true, true
	case len(rest) > 0 && isNameChar(rest[0]) && !(rest[0] >= '0' && rest[0] <= '9'):
		j := 1
		for j < len(rest) && isNameChar(rest[j]) {
			j++
		}
		p.i += 1 + j
		w.Expands = true
	case len(rest) > 0 && strings.IndexByte("0123456789?#@*$!-", rest[0]) >= 0:
		p.i += 2
		w.Expands = true
	default:
		val.WriteByte('$')
		p.i++
		return
	}
	if p.i > len(p.src) {
		p.i = len(p.src)
	}
	val.WriteString(p.src[start:p.i])
}

// braced reads the rest of ${ … }.
func (p *cmdParser) braced() {
	for !p.eof() {
		c := p.src[p.i]
		if c == '}' {
			p.i++
			return
		}
		p.inert(c)
	}
	p.fail("unterminated ${")
}

// backtick reads `…` and the command line inside it.
func (p *cmdParser) backtick(w *Word, val *strings.Builder) {
	start := p.i
	p.i++
	var inner strings.Builder
	closed := false
	for !p.eof() {
		c := p.src[p.i]
		if c == '\\' && p.i+1 < len(p.src) {
			if n := p.src[p.i+1]; n == '`' || n == '\\' || n == '$' {
				inner.WriteByte(n)
				p.i += 2
				continue
			}
		}
		p.i++
		if c == '`' {
			closed = true
			break
		}
		inner.WriteByte(c)
	}
	p.note(UnsplitSubstitution, start)
	if !closed {
		p.fail("unterminated `")
	}
	w.Subst = true
	p.child(inner.String(), start).list(listTop)
	val.WriteString(p.src[start:p.i])
}
