package tools

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// What a saved rule sees of a command.
//
// A saved rule (web/policy_rules.go) is a regular expression, and it is
// matched against one command at a time, never against the whole line: the
// line is taken apart first, as the other tables take it apart. This file
// says what text stands for one command.
//
// The text is the command's words with their quoting removed, joined by one
// space, then its redirections: `git commit -m "fix bug" 2>&1` reads
// `git commit -m 'fix bug' 2>&1`. A word that would not read back as one word
// — empty, or with a blank, a quote or a backslash in it — is written in
// single quotes, so a space between words is always a word's end: a rule
// anchored with ^ starts at the program, and no word passes for two. A word
// with a control character in it is written as $'…' with escapes, so the text
// is one line and a newline inside an argument cannot start a "line" that a
// rule's ^ would take for a program. A word the shell rewrites ($HOME/x,
// "$(git push)", *.go) is written as it is in the command: what it becomes is
// not known, and the line is never one an allow rule covers.

// RuleWord is one word as a rule sees it.
func RuleWord(w string) string {
	if w == "" {
		return "''"
	}
	plain := true
	for i := 0; i < len(w); {
		r, size := utf8.DecodeRuneInString(w[i:])
		switch {
		case r == utf8.RuneError && size == 1, unicode.IsControl(r):
			return controlQuoted(w)
		case r == '\'' || r == '"' || r == '\\' || unicode.IsSpace(r):
			plain = false
		}
		i += size
	}
	if plain {
		return w
	}
	return "'" + strings.ReplaceAll(w, "'", `'\''`) + "'"
}

// controlQuoted is a word written as bash's $'…', every control character
// and byte that is not UTF-8 escaped.
func controlQuoted(w string) string {
	var b strings.Builder
	b.WriteString("$'")
	for i := 0; i < len(w); {
		r, size := utf8.DecodeRuneInString(w[i:])
		switch {
		case r == utf8.RuneError && size == 1:
			fmt.Fprintf(&b, `\x%02x`, w[i])
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\t':
			b.WriteString(`\t`)
		case r == '\r':
			b.WriteString(`\r`)
		case r == '\'' || r == '\\':
			b.WriteByte('\\')
			b.WriteRune(r)
		case unicode.IsControl(r):
			if r < 0x100 {
				fmt.Fprintf(&b, `\x%02x`, r)
			} else {
				fmt.Fprintf(&b, `\u%04x`, r)
			}
		default:
			b.WriteRune(r)
		}
		i += size
	}
	b.WriteByte('\'')
	return b.String()
}

// RuleText is a command as a rule sees it: the words as RuleWord writes
// them, one space apart, then the redirections (RedirText) after one more.
func RuleText(words []string, redirs string) string {
	parts := make([]string, 0, len(words)+1)
	for _, w := range words {
		parts = append(parts, RuleWord(w))
	}
	if redirs != "" {
		parts = append(parts, redirs)
	}
	return strings.Join(parts, " ")
}

// RedirText is a command's redirections as a rule sees them, in order and
// one space apart: the descriptor and the operator, then the target as a
// word ("> .git/config", "2>> log.txt", "<< EOF"); one that only points a
// descriptor at another is written as one token ("2>&1", ">&2").
func RedirText(redirs []Redirect) string {
	parts := make([]string, 0, len(redirs))
	for _, r := range redirs {
		if (r.Op == ">&" || r.Op == "<&") && r.Harmless() {
			parts = append(parts, r.FD+r.Op+r.Target.Value)
			continue
		}
		parts = append(parts, r.FD+r.Op+" "+RuleWord(r.Target.Value))
	}
	return strings.Join(parts, " ")
}

// RuleToken is one word of a simple command as a rule sees it: RuleWord of
// its value, or for a word the shell rewrites, the word as written.
func RuleToken(c *SimpleCommand, w Word) string {
	if !w.Literal {
		if raw := c.Text(w.Start, w.End); raw != "" && !strings.ContainsAny(raw, "\n\r") {
			return raw
		}
	}
	return RuleWord(w.Value)
}

// JoinRuleTokens is a command from its words' tokens and its redirections.
func JoinRuleTokens(tokens []string, redirs string) string {
	if redirs == "" {
		return strings.Join(tokens, " ")
	}
	if len(tokens) == 0 {
		return redirs
	}
	return strings.Join(tokens, " ") + " " + redirs
}

// CommandRuleText is one simple command of a line as a rule sees it.
func CommandRuleText(c *SimpleCommand) string {
	tokens := make([]string, len(c.Words))
	for i, w := range c.Words {
		tokens[i] = RuleToken(c, w)
	}
	return JoinRuleTokens(tokens, RedirText(c.Redirs))
}

// RulePiece is one command of a line, as the rules that narrow (ask, deny,
// and the preset checks of auto mode) read it.
type RulePiece struct {
	// Words are the program and its arguments with their quoting removed;
	// none for a redirection that stands alone.
	Words []string
	// Tokens are the words as a rule sees them (RuleToken), one for each.
	Tokens []string
	// Redirs is the redirections of the simple command it is in, as
	// RedirText writes them; "" for none.
	Redirs string
	// Literal reports a program word that reaches the shell as written: one
	// the shell does not rewrite ($GIT, ~/bin/git, git*).
	Literal bool
}

// Text is the piece as a rule sees it.
func (p RulePiece) Text() string {
	if len(p.Tokens) != len(p.Words) {
		return RuleText(p.Words, p.Redirs)
	}
	return JoinRuleTokens(p.Tokens, p.Redirs)
}

// RulePieces lists the commands of a line for the rules that narrow. They are
// what Programs lists, each with the redirections of the command it sits in:
// every simple command at every depth as it is written (a wrapper as itself:
// `sudo git push`), every program found behind a wrapper (`git push`), in the
// script of bash -c or of a here-document fed to a shell, in the text eval
// reads again, after find -exec, and in ssh's remote command. Unlike
// Programs it keeps a command whose program is not literal (`$GIT push`) and
// a redirection that stands alone: a rule that narrows may want either, and
// reading more only ever asks more.
//
// It is not a boundary, as Programs is not: what a script runs, and a program
// whose name comes out of an expansion, are not seen as what they are.
func RulePieces(command string) []RulePiece {
	var out []RulePiece
	seen := map[string]bool{}
	add := func(c *SimpleCommand, words []Word) {
		piece := RulePiece{Words: make([]string, len(words)), Tokens: make([]string, len(words)), Redirs: RedirText(c.Redirs), Literal: len(words) > 0 && words[0].Literal}
		for i, w := range words {
			piece.Words[i], piece.Tokens[i] = w.Value, RuleToken(c, w)
		}
		if len(piece.Words) == 0 && piece.Redirs == "" {
			return
		}
		key := strings.Join(piece.Words, "\x00") + "\x01" + piece.Redirs
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, piece)
	}
	collect := func(l *CommandLine) {
		eachProgram(l, 0, func(c *SimpleCommand, words []Word) { add(c, words) }, func(c *SimpleCommand) { add(c, c.Words) })
	}
	line := ParseCommandLine(command)
	collect(line)
	if line.Err != nil {
		// As DangerousFragments: text the parser could not finish is read
		// again the crude way rather than not at all.
		collect(lenientCommandLine(command))
	}
	return out
}
