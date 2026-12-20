package webservice

import (
	"cmp"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/yosukeno/pogo/webdeps"
)

// MissingListHead is how a list of misses begins: "补齐…" tells it from the
// other files it is given by it (internal/webdeps/fillsource.go).
const MissingListHead = "# pogo-web-deps missing list"

var exactVersion = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]*$`)

// MissingList is what one run missed as a list of misses, the dependency
// proxy's own list (web/web_deps.go) as one build has it: a line of each thing
// that was asked for, for "补齐…" on a Pogo that reaches the repositories.
//
// what says which build it was, in a comment; target is the machine it ran on,
// whose CPU, and Python where it is known, the fill takes its files for. A
// range that a tool found nothing for names no file, and stays a comment.
func MissingList(run BuildRun, what string, target webdeps.Target, now time.Time) string {
	var lines []string
	for _, item := range run.Missing {
		if line := missingLine(item); line != "" {
			lines = append(lines, line)
		} else {
			version := cmp.Or(item.Version, "?")
			lines = append(lines, "# "+oneLine(item.Kind)+" "+oneLine(item.Name)+" "+oneLine(version)+": no version here fits what was asked for; name one to fill it")
		}
	}
	data := 0
	for _, line := range lines {
		if !strings.HasPrefix(line, "#") {
			data++
		}
	}
	var out strings.Builder
	out.WriteString(MissingListHead + ": what build " + oneLine(run.ID))
	if what = oneLine(what); what != "" {
		out.WriteString(" (" + what + ")")
	}
	out.WriteString(" did not get\n")
	if target.OS != "" && target.Arch != "" {
		out.WriteString("# platform: " + oneLine(target.OS) + "/" + oneLine(target.Arch) + "\n")
	}
	if target.Python != "" {
		out.WriteString("# python: " + oneLine(target.Python) + "\n")
	}
	fmt.Fprintf(&out, "# created %s, %d lines\n", now.UTC().Format(time.RFC3339), data)
	out.WriteString("# kind\tpath that was asked for, or a requirement\treason\n")
	for _, line := range lines {
		out.WriteString(line + "\n")
	}
	return out.String()
}

// missingLine is one thing that was missed as the fill reads it: the path the
// build asked the proxy for; of a version that pip found nothing of, the
// requirement; of npm's, the version's document. "" for what names no version.
func missingLine(item MissingDependency) string {
	line := func(what string) string {
		return oneLine(item.Kind) + "\t" + oneLine(what) + "\t" + oneLine(item.Reason)
	}
	switch {
	case item.Path != "":
		return line(item.Path)
	case !exactVersion.MatchString(item.Version):
		return ""
	case item.Kind == string(webdeps.PyPI):
		return line(item.Name + "==" + item.Version)
	case item.Kind == string(webdeps.NPM):
		return line("/npm/" + item.Name + "/" + item.Version)
	}
	return ""
}

// oneLine keeps a field of a line in it: no tabs, no line ends.
func oneLine(s string) string {
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if r == '\t' || r == '\n' || r == '\r' {
			return ' '
		}
		return r
	}, s))
}
