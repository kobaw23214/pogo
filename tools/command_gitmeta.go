package tools

import (
	"path/filepath"
	"strings"
)

// GitMetadataWrites returns the parts of a command line that write into
// git's own files — a path with a component named .git — as far as the
// line's structure shows: a redirection to one, or one among the files given
// to a program that changes its operands (rm, mv, tee, chmod, sed -i), or as
// the destination of one that copies (cp, ln, install, rsync, dd of=).
//
// Those files decide what git runs (hooks, core.fsmonitor, filters), which
// is why a file tool's write to them asks in every mode (GitMetadataPath);
// this is the same question for a command. Like the other tables it reads
// structure wherever in the line the program runs, it is there to decide
// when to interrupt, and it does not see what a script or an interpreter
// does, nor git config, which changes .git/config without naming it.
func GitMetadataWrites(command string) []string {
	return gitMetadataWrites(command, false)
}

// RemoteGitMetadataWrites only reports writes inside SSH's remote command.
// A local sandbox's read-only .git mounts do not protect those remote files.
func RemoteGitMetadataWrites(command string) []string {
	return gitMetadataWrites(command, true)
}

func gitMetadataWrites(command string, remoteOnly bool) []string {
	g := &gitMetaScan{seen: map[string]bool{}}
	collect := func(line *CommandLine) {
		if !remoteOnly {
			eachProgram(line, 0, g.program, g.redirects)
			return
		}
		eachProgram(line, 0, func(c *SimpleCommand, words []Word) {
			if filepath.Base(words[0].Value) == "ssh" {
				eachProgram(sshRemoteCommand(c, words), 0, g.program, g.redirects)
			}
		}, nil)
	}
	line := ParseCommandLine(command)
	collect(line)
	if line.Err != nil {
		collect(lenientCommandLine(command))
	}
	return g.hits
}

type gitMetaScan struct {
	hits []string
	seen map[string]bool
}

func (g *gitMetaScan) add(fragment string) {
	fragment = strings.TrimSpace(fragment)
	if fragment == "" || g.seen[fragment] {
		return
	}
	g.seen[fragment] = true
	g.hits = append(g.hits, fragment)
}

var (
	// gitMetaChanges change every file they are given.
	gitMetaChanges = roWords("rm rmdir unlink shred touch truncate tee chmod chown chgrp mkdir mkfifo mv")
	// gitMetaCopies write their destination: the last operand, or the
	// directory -t names.
	gitMetaCopies = roWords("cp ln install rsync")
)

func (g *gitMetaScan) redirects(c *SimpleCommand) {
	for _, r := range c.Redirs {
		switch r.Op {
		case ">", ">>", ">|", "&>", "&>>", "<>":
			if underGitDir(r.Target.Value) {
				g.add(r.Op + " " + r.Target.Value)
			}
		}
	}
}

func (g *gitMetaScan) program(c *SimpleCommand, words []Word) {
	name := filepath.Base(words[0].Value)
	args := words[1:]
	upTo := func(last Word) string { return c.Text(words[0].Start, last.End) }
	var operands []Word
	plain := false
	for _, a := range args {
		switch {
		case plain || !strings.HasPrefix(a.Value, "-") || a.Value == "-":
			operands = append(operands, a)
		case a.Value == "--":
			plain = true
		}
	}
	switch {
	case gitMetaChanges[name]:
		for _, op := range operands {
			if underGitDir(op.Value) {
				g.add(upTo(op))
				return
			}
		}
	case gitMetaCopies[name]:
		for i, a := range args {
			target := ""
			switch {
			case (a.Value == "-t" || a.Value == "--target-directory") && i+1 < len(args):
				target = args[i+1].Value
			case strings.HasPrefix(a.Value, "--target-directory="):
				target = strings.TrimPrefix(a.Value, "--target-directory=")
			}
			if underGitDir(target) {
				g.add(upTo(a))
				return
			}
		}
		if n := len(operands); n > 0 && underGitDir(operands[n-1].Value) {
			g.add(upTo(operands[n-1]))
		}
	case name == "sed" || name == "perl":
		inPlace := false
		for _, a := range args {
			v := a.Value
			if strings.HasPrefix(v, "--in-place") || len(v) > 1 && v[0] == '-' && v[1] != '-' && strings.ContainsRune(v[1:], 'i') {
				inPlace = true
			}
		}
		if !inPlace {
			return
		}
		for _, op := range operands {
			if underGitDir(op.Value) {
				g.add(upTo(op))
				return
			}
		}
	case name == "dd":
		for _, a := range args {
			if strings.HasPrefix(a.Value, "of=") && underGitDir(strings.TrimPrefix(a.Value, "of=")) {
				g.add(upTo(a))
				return
			}
		}
	}
}
