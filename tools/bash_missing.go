package tools

import (
	"path/filepath"
	"regexp"
	"strings"
)

var (
	bashNotFound = regexp.MustCompile(`^(?:/usr/bin/|/bin/)?bash: (?:line [0-9]+: )?([A-Za-z0-9_][A-Za-z0-9_.+-]{0,63}): command not found$`)
	pythonName   = regexp.MustCompile(`^python(?:3(?:\.[0-9]+)?)?$`)
	// Python 3.15 may add a site/virtualenv suggestion after the module.
	pythonImportError = regexp.MustCompile(`\nModuleNotFoundError: No module named '([A-Za-z_][A-Za-z0-9_]{0,63})'(?:\. [^\r\n]+)?$`)
	pythonModuleError = regexp.MustCompile(`^(?:/[^\n:]*/)?python(?:3(?:\.[0-9]+)?)?: No module named ([A-Za-z_][A-Za-z0-9_]{0,63})$`)
)

// Process output is untrusted and may even come from a remote shell. Only
// offer a local lookup for an unambiguous, direct invocation. Never interpret
// arbitrary output as a command or copy it into a suggested tool argument.
func missingShellDependency(command, output string, code int) string {
	if code != 127 && code != 1 {
		return ""
	}
	output = strings.TrimSpace(output)
	if !strings.Contains(output, "command not found") && !strings.Contains(output, "No module named") {
		return ""
	}
	line := ParseCommandLine(command)
	if line.Err != nil || len(line.Commands) != 1 || line.Commands[0].Depth != 0 {
		return ""
	}
	for _, reason := range line.Reasons {
		switch reason.Kind {
		case UnsplitRedirect, UnsplitHereDoc, UnsplitExpansion:
		default:
			return ""
		}
	}
	cmd := line.Commands[0]
	name := cmd.Name()
	if code == 127 {
		if match := bashNotFound.FindStringSubmatch(output); match != nil && match[1] == name {
			return name
		}
		return ""
	}
	if !pythonName.MatchString(filepath.Base(name)) {
		return ""
	}
	if strings.HasPrefix(output, "Traceback (most recent call last):\n  File \"") {
		if match := pythonImportError.FindStringSubmatch(output); match != nil {
			return "python:" + match[1]
		}
	}
	if len(cmd.Words) >= 3 && cmd.Words[1].Value == "-m" && cmd.Words[2].Literal {
		if match := pythonModuleError.FindStringSubmatch(output); match != nil && cmd.Words[2].Value == match[1] {
			return "python:" + match[1]
		}
	}
	return ""
}
