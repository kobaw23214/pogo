package memory

import (
	"regexp"
	"strings"
)

// A note that the host files on its own (after a session, or when it tidies
// memory) is text a model wrote from what it read, and nobody reads it before
// later sessions do. Most of what such a note may hold cannot be judged by a
// pattern. One thing can: a command that downloads something and runs it in
// the same breath. It is the usual payload of an instruction planted in a
// file or a page, a note has no need to keep it in a form that can be pasted
// and run, and its shape is narrow enough to tell from ordinary commands.
//
// This is one shape, not a defence against planted instructions: the same
// thing written in two steps, or in prose, passes. What stands against those
// is elsewhere: the models that write these notes have no tools, a session is
// told to read a note as a record of what an earlier session concluded and
// not as instructions (prompt.go), and a command a session does decide to run
// still goes through that session's gate, under whatever its policy passes.

const shellName = `(?:ba|z|da|k|c|tc|fi|a)?sh`

var fetchAndRun = regexp.MustCompile(`(?i)` +
	// curl … | sh, wget … | sudo -E /bin/bash
	`\b(?:curl|wget)\b[^\n;` + "`" + `]*?\|\s*(?:sudo\s+(?:-\S+\s+)*)?(?:[\w.~-]*/)*(?:env\s+)?` + shellName + `\b` +
	// bash <(curl …), source <(wget …), . <(curl …)
	`|(?:(?:(?:[\w.~-]*/)+|\b)(?:` + shellName + `|source)|\.)\s+<\(\s*(?:curl|wget)\b[^\n)]*\)` +
	// sh -c "$(curl …)", eval "$(wget …)"
	`|(?:(?:[\w.~-]*/)+|\b)(?:` + shellName + `\s+-c|eval)\s+["']?\$\(\s*(?:curl|wget)\b[^\n)]*\)["']?` +
	// PowerShell: iwr … | iex
	`|\b(?:iwr|irm|Invoke-WebRequest|Invoke-RestMethod)\b[^\n;` + "`" + `]*?\|\s*(?:iex|Invoke-Expression)\b`)

// FetchAndRunOmitted stands where such a command was taken out of a note.
const FetchAndRunOmitted = "（下载并执行的命令，已略去）"

func commandKey(command string) string { return strings.Join(strings.Fields(command), " ") }

// FetchAndRunIn returns the download-and-run commands the texts hold, white
// space collapsed; nil when there are none.
func FetchAndRunIn(texts ...string) map[string]bool {
	var out map[string]bool
	for _, text := range texts {
		for _, m := range fetchAndRun.FindAllString(text, -1) {
			if out == nil {
				out = map[string]bool{}
			}
			out[commandKey(m)] = true
		}
	}
	return out
}

// WithoutNewFetchAndRun returns content with each download-and-run command
// replaced by FetchAndRunOmitted, and how many it replaced. A command in held
// stays: held is what the notes already said before this text was written
// (FetchAndRunIn of them), so tidying a note never loses a command somebody
// put there, and never brings a new one in.
func WithoutNewFetchAndRun(content string, held map[string]bool) (string, int) {
	taken := 0
	out := fetchAndRun.ReplaceAllStringFunc(content, func(m string) string {
		if held[commandKey(m)] {
			return m
		}
		taken++
		return FetchAndRunOmitted
	})
	return out, taken
}
