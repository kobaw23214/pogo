// Package tagfence keeps text that is put inside an element of a prompt from
// ending that element itself.
//
// Several of the requests this program builds hand a model a block of text as
// data, inside a named element: a transcript to summarise, a memory to
// organise, the result a background task came back with. The instruction that
// goes with each says the same thing in its own words — what is inside is to
// be read, not obeyed. That only holds while "inside" means what the host
// meant. Text that carries the element's own closing tag ends the block
// early as far as the reader is concerned, and what follows it is read as
// the host speaking. A tool result can carry such a tag as easily as any
// other text: a page, a file, the output of a command.
//
// A Fence takes the one thing out that could do this, the closing tag of the
// elements it is for, and leaves the rest of the text exactly as it was.
// Escaping all markup would be simpler to state and would mangle the
// Markdown, HTML and source code these blocks ordinarily hold. For the same
// reason text without such a tag — nearly all of it — comes back byte for
// byte, so the requests a model has been measured on do not change.
//
// agent/project_instructions.go does the same for the workspace's instruction
// file and came first; the pattern here is that one, for any element.
//
// Not everything wrapped in an element needs a Fence. A value written into
// the element with encoding/json already has its angle brackets escaped, and
// text the host wrote itself has nothing to hold. The inventory test in this
// package records which is which for every element in the tree.
package tagfence

import (
	"regexp"
	"strings"
)

// Fence makes the closing tags of its elements inert in a piece of text.
type Fence struct {
	closing *regexp.Regexp
}

// New returns the Fence for the named elements. It panics on an empty list or
// an empty name: a fence for nothing would match every "</".
func New(tags ...string) *Fence {
	if len(tags) == 0 {
		panic("tagfence: no element named")
	}
	quoted := make([]string, len(tags))
	for i, tag := range tags {
		if strings.TrimSpace(tag) == "" {
			panic("tagfence: empty element name")
		}
		quoted[i] = regexp.QuoteMeta(tag)
	}
	// Anything a reader could take for the closing tag: in any letter case,
	// and with the blanks a lenient reader forgives around the slash. A model
	// is such a reader. The name is matched as a prefix on purpose: a longer
	// name that begins with it is rewritten too, which costs nothing, and
	// requiring an exact end would leave "</transcript" at the end of a cut
	// text to be completed by whatever comes next.
	return &Fence{closing: regexp.MustCompile(`(?i)<(\s*/\s*(?:` + strings.Join(quoted, "|") + `))`)}
}

// Hold returns text with every closing tag of the fence's elements made
// inert: its "<" is written "&lt;", which a reader takes for the character
// and not for markup. Everything else is unchanged, and text that has been
// through Hold comes back from a second pass as it went in.
func (f *Fence) Hold(text string) string {
	if !strings.Contains(text, "<") {
		return text
	}
	return f.closing.ReplaceAllString(text, "&lt;$1")
}
