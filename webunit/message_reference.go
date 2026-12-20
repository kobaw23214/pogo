package webunit

import (
	"context"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// A user-supplied service ID already targets the message. Even an ID for a
// different service should never be silently reinterpreted as a name lookup.
var explicitUnitID = regexp.MustCompile(Prefix + `[a-f0-9]{24}`)

// AgentServiceReference returns an ID only when the message mentions one
// active service the account may edit on its Agent. Query only scope and
// stored names; processing the message does not load services or their builds.
func (h *Host) AgentServiceReference(ctx context.Context, owner, agent, text string) (string, error) {
	if owner == "" || agent == "" || text == "" || explicitUnitID.MatchString(text) {
		return "", nil
	}
	rows, err := h.db.QueryContext(ctx, unitsOfEditorAgent("id,name"), owner, agent, editorAccount(ctx, owner), owner, agent)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	var match string
	for rows.Next() {
		var id, name string
		if err := rows.Scan(&id, &name); err != nil {
			return "", err
		}
		if mentionsServiceName(text, name) {
			if match != "" {
				return "", nil
			}
			match = id
		}
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	return match, nil
}

// Match the complete, case-sensitive display name. Chinese and Japanese text
// can refer to a service without spaces. Word boundaries keep a name such as
// "report" from matching "reporting" or "report-api".
func mentionsServiceName(text, name string) bool {
	if name == "" {
		return false
	}
	first, _ := utf8.DecodeRuneInString(name)
	last, _ := utf8.DecodeLastRuneInString(name)
	for offset := 0; offset < len(text); {
		i := strings.Index(text[offset:], name)
		if i < 0 {
			break
		}
		start := offset + i
		before, _ := utf8.DecodeLastRuneInString(text[:start])
		after, _ := utf8.DecodeRuneInString(text[start+len(name):])
		if !(serviceWordRune(before) && serviceWordRune(first)) && !(serviceWordRune(last) && serviceWordRune(after)) {
			return true
		}
		_, size := utf8.DecodeRuneInString(text[start:])
		offset = start + size
	}
	return false
}

func serviceWordRune(r rune) bool {
	if unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana) {
		return false
	}
	return unicode.IsLetter(r) || unicode.IsNumber(r) || unicode.IsMark(r) || r == '_' || r == '-'
}
