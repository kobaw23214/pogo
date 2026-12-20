package tools

import "strings"

// Programs lists the programs a command line runs, for a table that matches
// a saved rule against them ("always deny git push", "always ask before
// curl"): every program eachProgram finds — wherever in the line it runs,
// behind a wrapper (sudo, env, xargs, timeout), in the script of bash -c or
// of a here-document fed to a shell, in the text eval re-reads, after find
// -exec — and the first word of every simple command at every level, so
// that a wrapper where it starts a command is listed as itself too. Each is
// the words with their quoting removed, the program first, as written.
// Leading NAME=value assignments are not words, so a program behind them is
// found.
//
// Like the tables before it, this is what makes a card come up or a call be
// refused, and not a boundary: a script's contents are not seen, a program
// whose name comes out of an expansion is not listed, and there are ways to
// run a program that no table reads.
func Programs(command string) [][]string {
	var out [][]string
	seen := map[string]bool{}
	add := func(words []Word) {
		if len(words) == 0 || !words[0].Literal {
			return
		}
		v := make([]string, len(words))
		for i, w := range words {
			v[i] = w.Value
		}
		key := strings.Join(v, "\x00")
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, v)
	}
	collect := func(l *CommandLine) {
		eachProgram(l, 0, func(_ *SimpleCommand, words []Word) { add(words) }, func(c *SimpleCommand) { add(c.Words) })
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
