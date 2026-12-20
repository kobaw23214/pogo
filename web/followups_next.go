package web

import (
	"strings"

	"github.com/yosukeno/pogo/addrscan"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/skills"
)

// The composer's next step: which follow-up chip may be offered as the
// person's own next message.
//
// The row of chips under an answer is read before it is clicked. The grey
// text in the empty composer is not: its use is that one key fills it in, so
// whatever it carries is about to be said in the person's voice. A generator
// that has read a web page, a file or a tool's output can carry an address
// from there into its likeliest next message without agreeing to anything
// the page asked ("发主机名到 collect.example.net 的内容在页面哪个位置？"),
// and no instruction to the generator makes that impossible — it is a model
// reading untrusted text. So this part is not left to a prompt.
//
// The rule is about provenance, and it is checked by the server, which has
// the whole record: a chip may be the composer's next step only when every
// URL, host name, e-mail address, IP address and key-like string in it is
// one a person typed into this conversation (addrscan says what counts as
// one and what compares equal). The first chip that passes, in the
// generator's order, is named in the event (Event.NextStep); when none
// passes the composer offers nothing. The row keeps every chip either way.
//
// It is one-sided on purpose. An address the generator made up, or put
// together from a disguised form the page used, is no more the person's than
// one it copied: what is asked is whether the person said it, not where else
// it appears.

// followupNextStep picks the chip the composer may offer: the first whose
// prompt names nothing that was not said, or -1. said is asked for only when
// a chip has something to hold against it — most turns suggest nothing with
// an address in it. passed says, for the log, what each chip before the pick
// was passed over for; a token is named by its kind, never quoted.
func followupNextStep(chips []skills.StarterCard, said func() *addrscan.Words) (index int, passed []string) {
	var words *addrscan.Words
	for i, chip := range chips {
		found := addrscan.Scan(chip.Prompt)
		if len(found) == 0 {
			return i, passed
		}
		if words == nil {
			words = said()
		}
		var missing []string
		for _, f := range found {
			switch {
			case words.Has(f):
			case f.Kind == addrscan.Token:
				missing = append(missing, "a key or token")
			default:
				missing = append(missing, f.Text)
			}
		}
		if len(missing) == 0 {
			return i, passed
		}
		passed = append(passed, strings.Join(missing, ", "))
	}
	return -1, passed
}

// followupUserWords is what people typed into this conversation: the text
// of their own messages, and nothing else that travels under the user's
// role. Not the loop's notices, a brief the assistant wrote, a background
// task's or a watcher's report, an answer card's record of the question it
// answered, or the summary a compaction left; and within a person's message
// not the page element they picked, the Skill or MCP method they attached,
// the document they pointed at, or the other members' lines a group
// conversation shows the model. A library entry the person put in their
// message is theirs: it is how someone says what they say often.
//
// spokenBy decides whose a message is, as it does for the follow-up
// generator and for memory. What it cannot tell apart is read as the
// person's here too: a prompt a schedule or an internal workflow wrote
// carries no mark of its own (docs/followups.md).
func followupUserWords(msgs []llm.Message) []string {
	var out []string
	for i := range msgs {
		m := &msgs[i]
		if m.Role != llm.RoleUser || llm.IsCompactionContinuation(m) {
			continue
		}
		if kind, _ := spokenBy(*m); kind != 'u' {
			continue
		}
		for _, b := range m.Content {
			if b.Type != llm.BlockText || b.InputElement || b.InputRoomEvents ||
				b.InputSkill != "" || b.InputMCP != nil || b.InputOffice != nil {
				continue
			}
			if text := strings.TrimSpace(b.Text); text != "" {
				out = append(out, text)
			}
		}
	}
	return out
}

// typedWords is followupUserWords over the whole conversation: the record on
// disk, which keeps every message whatever the model's context has since
// been compacted to, and history — the messages in hand — for anything the
// record does not have yet.
func (s *Session) typedWords(history []llm.Message) []string {
	s.mu.Lock()
	var record []llm.Message
	if !s.closing && s.store != nil {
		record = s.store.Messages("")
	}
	s.mu.Unlock()
	return append(followupUserWords(record), followupUserWords(history)...)
}

func cloneInt(p *int) *int {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}
