// Package redact takes known credentials out of text that is about to leave
// the process: an error message that quotes the address it dialed, a reply
// that quotes the token it was sent.
//
// It works by value, not by pattern. The caller knows exactly which strings
// it sent as credentials; replacing those is the one rule that holds whatever
// shape the message has, and it never guesses at text that merely looks like
// a key.
package redact

import (
	"sort"
	"strings"
)

// Mark stands in for a credential. Plain ASCII, so it survives inside a URL
// or a command argument as it is; eight asterisks, so it reads as "hidden" in
// any language. The settings API shows a saved secret as the same text.
const Mark = "********"

// minLen keeps a very short value from turning a message into noise:
// replacing every "1" of "dial tcp 127.0.0.1:1" explains nothing, and a value
// that short protects nothing.
const minLen = 4

// Values is a set of credential texts to take out of messages. The zero value
// is ready to use.
type Values struct {
	list []string
	seen map[string]bool
}

// Add records a credential. A value of several words also records its last
// word: "Bearer abc123" may be quoted back as just "abc123".
func (v *Values) Add(text string) {
	text = strings.TrimSpace(text)
	v.keep(text)
	if i := strings.LastIndexAny(text, " \t"); i >= 0 {
		v.keep(text[i+1:])
	}
}

func (v *Values) keep(text string) {
	if len(text) < minLen || text == Mark || v.seen[text] {
		return
	}
	if v.seen == nil {
		v.seen = map[string]bool{}
	}
	v.seen[text] = true
	v.list = append(v.list, text)
	// Longest first: a value that contains another goes as a whole.
	sort.SliceStable(v.list, func(i, j int) bool { return len(v.list[i]) > len(v.list[j]) })
}

// List is what has been recorded, longest first.
func (v *Values) List() []string {
	return append([]string(nil), v.list...)
}

// Apply returns text with every recorded value replaced by Mark.
func (v *Values) Apply(text string) string {
	if text == "" {
		return text
	}
	for _, secret := range v.list {
		text = strings.ReplaceAll(text, secret, Mark)
	}
	return text
}
