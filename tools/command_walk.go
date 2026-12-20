package tools

import (
	"path/filepath"
	"strings"
)

// eachProgram calls program for every program a command line runs, wherever
// in the line it runs: behind a wrapper (sudo, env, xargs, timeout), in the
// script of bash -c or of a here-document fed to a shell, in an SSH remote
// command, in the text eval re-reads, after find -exec. program gets the simple
// command the words belong to (for quoting them back as written) and its own words,
// words[0] being the program. command, when not nil, is called once for
// every simple command at every level, for what is not a program's argument:
// its redirections.
//
// The tables that use it decide when to interrupt; they do not stop
// anything. A script's contents, and a program built from a variable, are
// not seen.
func eachProgram(l *CommandLine, depth int, program func(c *SimpleCommand, words []Word), command func(c *SimpleCommand)) {
	if l == nil || depth > maxDangerDepth {
		return
	}
	for _, c := range l.Commands {
		if command != nil {
			command(c)
		}
		walkProgram(c, c.Words, depth, program, command)
	}
}

func walkProgram(c *SimpleCommand, words []Word, depth int, program func(c *SimpleCommand, words []Word), command func(c *SimpleCommand)) {
	if len(words) == 0 || depth > maxDangerDepth || !words[0].Literal {
		return
	}
	name := filepath.Base(words[0].Value)
	args := words[1:]
	reread := func(text string) { eachProgram(ParseCommandLine(text), depth+1, program, command) }

	if valueOpts, ok := dangerWrappers[name]; ok {
		if name == "command" && len(args) > 0 && (args[0].Value == "-v" || args[0].Value == "-V") {
			return
		}
		rest := skipLeadingOptions(args, valueOpts)
		if (name == "timeout" || name == "flock") && len(rest) > 0 {
			// The duration, the lock file.
			rest = rest[1:]
		}
		if len(rest) == 1 && rest[0].Literal && strings.ContainsAny(rest[0].Value, " \t") {
			reread(rest[0].Value)
			return
		}
		walkProgram(c, rest, depth+1, program, command)
		return
	}

	program(c, words)
	switch {
	case name == "ssh":
		eachProgram(sshRemoteCommand(c, words), depth+1, program, command)
	case dangerShells[name]:
		// The script after -c is a command line of its own.
		for i, a := range args {
			if len(a.Value) > 1 && a.Value[0] == '-' && strings.ContainsRune(a.Value[1:], 'c') && i+1 < len(args) {
				reread(args[i+1].Value)
				return
			}
		}
		for _, r := range c.Redirs {
			switch r.Op {
			case "<<", "<<-":
				reread(r.Body)
			case "<<<":
				reread(r.Target.Value)
			}
		}
	case name == "eval":
		var text []string
		for _, a := range args {
			text = append(text, a.Value)
		}
		reread(strings.Join(text, " "))
	case name == "find":
		for i, a := range args {
			switch a.Value {
			case "-exec", "-execdir", "-ok", "-okdir":
				end := i + 1
				for end < len(args) && args[end].Value != ";" && args[end].Value != "+" {
					end++
				}
				walkProgram(c, args[i+1:end], depth+1, program, command)
			}
		}
	}
}

// SSH joins the command arguments into a remote shell command. Here-document
// input belongs to that remote command when it reads a script from stdin.
func sshRemoteCommand(c *SimpleCommand, words []Word) *CommandLine {
	if len(words) < 2 {
		return nil
	}
	rest, stdin, executes := sshRemoteWords(words[1:])
	if !executes {
		return nil
	}
	var input *Redirect
	if stdin {
		for _, r := range c.Redirs {
			if !redirectsStdin(r) {
				continue
			}
			// Only the last redirection of stdin supplies the remote input.
			input = nil
			if r.Op == "<<" || r.Op == "<<-" || r.Op == "<<<" {
				copy := r
				copy.Start, copy.End = 0, 0
				input = &copy
			}
		}
	}
	if len(rest) == 0 {
		// Without a command, SSH starts a login shell that reads stdin.
		if input == nil {
			return nil
		}
		if input.Op == "<<<" {
			return ParseCommandLine(input.Target.Value)
		}
		return ParseCommandLine(input.Body)
	}
	var text []string
	for _, word := range rest {
		text = append(text, word.Value)
	}
	remote := ParseCommandLine(strings.Join(text, " "))
	if input != nil {
		for _, command := range remote.Commands {
			// A pipe or an explicit remote redirect supplies its own stdin.
			ownInput := command.Piped
			for _, r := range command.Redirs {
				ownInput = ownInput || redirectsStdin(r)
			}
			if !ownInput {
				command.Redirs = append(command.Redirs, *input)
			}
		}
	}
	return remote
}

func redirectsStdin(r Redirect) bool {
	return r.FD == "0" || r.FD == "" && strings.HasPrefix(r.Op, "<")
}

// Read SSH's own options, including combined short options and options whose
// value is the next word. The destination is not part of the remote command.
func sshRemoteWords(args []Word) (remote []Word, stdin, executes bool) {
	stdin, executes = true, true
	host := false
	for i := 0; i < len(args); i++ {
		v := args[i].Value
		if v == "--" {
			if !host {
				i++ // The word after -- is the destination, even if it starts with -.
			}
			if i >= len(args) {
				return nil, stdin, false
			}
			return args[i+1:], stdin, executes
		}
		if !strings.HasPrefix(v, "-") || v == "-" {
			if host {
				return args[i:], stdin, executes
			}
			host = true
			continue
		}
		for j := 1; j < len(v); j++ {
			switch v[j] {
			case 'n', 'f':
				stdin = false
			case 'N', 's', 'G', 'V', 'O', 'Q', 'W':
				executes = false
			}
			if strings.IndexByte("BbcDEeFIiJLlmOoPpQRSWw", v[j]) >= 0 {
				if j+1 == len(v) {
					i++
				}
				break
			}
		}
	}
	return nil, stdin, executes && host
}
