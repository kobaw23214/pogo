package agent

import (
	"fmt"
	"strings"
	"time"

	"github.com/yosukeno/pogo/llm"
)

// Session state: the facts about a session that change while its conversation
// goes on, and how they reach the model.
//
// A host supplies them through Config.RuntimePrompt — which files the session may
// touch under the approval mode it is in now, an assistant's work board, the
// conversations and Agents it can hand work to. They used to be rebuilt into the
// system prompt before every request. That put the most changeable text of the
// whole request in front of the least changeable: a request is tool declarations,
// then the system prompt, then the messages, and a provider's cache holds a prefix
// of it, so one new line on the work board made every message of the conversation
// uncached on the next request. An assistant's conversation is the longest there
// is and its board changes most.
//
// # Frozen in the prompt, changes as notes
//
// The system prompt now carries the state as it was when the agent was built, and
// never changes after that (the baseline). When the state later differs from what
// the model was last told, a note is placed in the conversation: a message the
// loop writes in the user's role, marked as its own (NoticePrefix), saying what
// the state is now and that it replaces both the system prompt's account and any
// earlier note. When a newer note is added, the earlier ones are reduced to a fixed
// one-line marker, so the model never reads two current accounts and never an
// outdated one — which matters most for the part of the state that is permission:
// a session moved back from full file access must not go on reading that it has it.
//
// A session whose state does not change sends exactly what it sent before: the same
// system prompt and no notes. When the state changes, what is read again is the
// part of the conversation since the previous note — that note's text changed to
// the marker — where it used to be the whole conversation, every time.
//
// # Where a note goes: the run's boundary, and only there
//
// The state is looked at once per run, when the run begins, and a note for it goes
// in front of the message that starts the run. It does not move after that and no
// other note is added until the next run begins, however the state changes while
// the tools are working.
//
// Two things follow, and both were learned the hard way. The first version looked
// before every request and put a note wherever the conversation then ended — after
// a batch of tool results, when the state had changed during the run. That made
// the note the last thing in the request, and a model answers the last thing it
// reads: with an assistant's work board changing at nearly every step, a real-model
// evaluation found 7 replies in 39 telling the user that a status update had been
// received (0 in 39 before). So:
//
//   - A note is never the last message of a request. The last message is what the
//     model is to act on — the person's words, or the results of its own calls —
//     and a note sits in front of the first of them. withStateNotes refuses to
//     place one at the end even if asked.
//   - Within a run the requests share a prefix up to the newest tool results. A
//     note that appeared or changed in the middle of the loop broke that; a note
//     fixed at the boundary does not.
//
// The price is that a change during a run is not reported until the next run. No
// part of the state needs better than that, for these reasons:
//
//   - What the session may touch (the approval mode's account of file access). The
//     prompt describes it; the gate enforces it. A model reading the old account
//     after access was narrowed has its call refused with the reason, and one
//     reading it after access was widened asks when it need not have. Neither is
//     unsafe, and a person who changes the mode usually says something next, which
//     is a boundary.
//   - An assistant's work board and what it can hand work to. During a run these
//     change because of the assistant's own calls, whose results already say what
//     happened; changes from outside (a conversation it dispatched has finished)
//     arrive as a message, which starts a run.
//   - The date.
//
// A host that has something the model must hear in the middle of a run has the
// channel for that already: a message steered into the run, which enters the
// conversation, is seen by the person, and is recorded (plan mode's notices are
// sent that way). State notes are not that channel.
//
// # Background, not a turn in the conversation
//
// A note says in its first line that it is background from the host, that nobody
// is speaking, and that it is not to be answered or reported to the user. The
// wording is part of the fix above and is held by a test.
//
// # A view, not history
//
// Notes are not in the conversation. They are placed into the copy of it built for
// each request — the same division context editing draws — at positions that are
// remembered, so every later request shows them in the same places and the prefix
// a provider has cached stays the prefix that is sent. The session file, the page
// and everything that reads a transcript are unchanged, and a session's access
// policy at some past moment is not written into its permanent record.
//
// The positions refer to the history, so replacing the history drops the notes
// (SetMessages, compaction); the next run then reports the state again if it
// differs from the baseline. A process restart builds a new agent, whose baseline
// is the state at that moment.
//
// # The date
//
// The system prompt states a date, written when the prompt is built, and that is
// left alone too: a conversation that runs past midnight, or is picked up days
// later, keeps the prompt it had. When today is no longer the date the prompt
// states, the state begins with a line that says what today is — so a new day is a
// change of state like any other, and reaches the model as a note. The date the
// prompt states is read back out of the prompt itself rather than carried beside
// it, so the comparison is always against what the model was actually told.

// stateNote is one report of the session state, anchored in the history.
type stateNote struct {
	// at is the index in the history the note sits in front of: the first
	// message of the run it was added for. Fixed when the note is added and
	// never revised: a note that moved would change the prefix of every later
	// request.
	at int
	// text is the state as it was reported. Only the newest note's is sent.
	text string
}

// What a note says before the state itself. Each of the three forms tells the
// model the same three things first: this comes from the host, it is background
// and not someone speaking, and it is not to be answered or passed on. A model
// left to guess treats a message as something to reply to.
const (
	// stateNoteOpening introduces the newest note.
	stateNoteOpening = NoticePrefix + "Background from the host, for reference only — nobody is speaking to you here. " +
		"Do not reply to this note, acknowledge it or mention it to the user; go on with what the user asks. " +
		"It is the current state of this session, and it replaces the session state given in the system prompt " +
		"and every earlier note like this one.\n\n"
	// stateNoteSuperseded is what every earlier note is reduced to. It is one
	// constant, with nothing of the old state in it, so that a note which has
	// been superseded reads the same on every request from then on.
	stateNoteSuperseded = NoticePrefix + "Background from the host, nothing to reply to: an earlier note on this " +
		"session's state stood here, and a later one replaces it."
	// stateNoteEmpty stands for the newest note when the state has gone from
	// something to nothing: what was said earlier still has to be taken back.
	stateNoteEmpty = NoticePrefix + "Background from the host, for reference only — nobody is speaking to you here. " +
		"Do not reply to this note, acknowledge it or mention it to the user. The session state reported earlier " +
		"no longer applies, and there is nothing to report in its place."
)

// promptDayLayout is how SystemPromptParts writes the date.
const promptDayLayout = "2006-01-02"

// refreshRuntimePrompt brings the state notes up to date for the run that is
// about to begin: when the session state differs from what the model was last
// told — the newest note, or the baseline in the system prompt when there is
// none — a note is anchored at the end of the history as it stands, which is in
// front of the message the run is about to add. It reports whether it added one.
//
// Called once per run, on the run goroutine, before the run's first message is
// appended (runMessage). Never between the requests of a run: see the file
// comment. The name is the hook's old one, from when the state was a piece of
// the system prompt.
func (a *Agent) refreshRuntimePrompt() bool {
	// A note anchored past the end has lost its place — the history was cut
	// short by something that did not go through SetMessages. It was never
	// shown where it now points, so it is not what the model was last told.
	for n := len(a.stateNotes); n > 0 && a.stateNotes[n-1].at > len(a.messages); n-- {
		a.stateNotes = a.stateNotes[:n-1]
	}
	next := a.sessionState()
	last := a.stateBaseline
	if n := len(a.stateNotes); n > 0 {
		last = a.stateNotes[n-1].text
	}
	if next == last {
		return false
	}
	a.stateNotes = append(a.stateNotes, stateNote{at: len(a.messages), text: next})
	return true
}

// sessionState is the state as it would be reported now: the date, when it is
// no longer the one the system prompt states, and whatever the host supplies.
func (a *Agent) sessionState() string {
	var parts []string
	if stated := promptDay(a.systemPrompt); stated != "" {
		now := time.Now
		if a.clock != nil {
			now = a.clock
		}
		if today := now().Format(promptDayLayout); today != stated {
			parts = append(parts, fmt.Sprintf("Today is %s. The date in the system prompt (%s) is the day "+
				"those instructions were written, not today.", today, stated))
		}
	}
	if a.runtimePrompt != nil {
		if text := strings.TrimSpace(a.runtimePrompt()); text != "" {
			parts = append(parts, text)
		}
	}
	return strings.Join(parts, "\n\n")
}

// promptDay is the date a system prompt built by SystemPromptParts states in
// its <env> block, or "" when the prompt states none — a prompt a host wrote
// itself, for instance, which then gets no date line either.
func promptDay(prompt string) string {
	_, env, ok := strings.Cut(prompt, "\n<env>\n")
	if !ok {
		return ""
	}
	env, _, ok = strings.Cut(env, "</env>")
	if !ok {
		return ""
	}
	for _, line := range strings.Split(env, "\n") {
		day, found := strings.CutPrefix(line, "date: ")
		if !found {
			continue
		}
		if _, err := time.Parse(promptDayLayout, day); err != nil {
			return ""
		}
		return day
	}
	return ""
}

// withStateNotes returns view with the state notes placed in it. view is a
// request's copy of the history, message for message, so the notes' positions
// in the history are their positions in it.
//
// Every note but the newest is the fixed marker. A view with no notes is
// returned as it came.
//
// A note is only ever placed in front of a message. One whose position is the
// end of the view or beyond has nothing to stand in front of and is left out:
// the last message of a request is what the model is to act on, and that is
// never a note. (refreshRuntimePrompt anchors each note in front of the message
// that starts a run, so this is a guarantee kept twice, not a case that occurs.)
func (a *Agent) withStateNotes(view []llm.Message) []llm.Message {
	if len(a.stateNotes) == 0 {
		return view
	}
	out := make([]llm.Message, 0, len(view)+len(a.stateNotes))
	next := 0
	for i, m := range view {
		for next < len(a.stateNotes) && a.stateNotes[next].at <= i {
			out = append(out, llm.UserText(a.stateNoteText(next)))
			next++
		}
		out = append(out, m)
	}
	return out
}

// stateNoteText is what note i is sent as.
func (a *Agent) stateNoteText(i int) string {
	if i < len(a.stateNotes)-1 {
		return stateNoteSuperseded
	}
	if text := a.stateNotes[i].text; text != "" {
		return stateNoteOpening + text
	}
	return stateNoteEmpty
}

// IsStateNote reports whether a message in a request is a state note rather
// than part of the conversation. Notes exist only in requests, never in the
// history, so this is for whoever reads what a model was sent — a scripted
// test model looking for the message it should answer, for instance.
func IsStateNote(m llm.Message) bool {
	if m.Role != llm.RoleUser {
		return false
	}
	text := m.Text()
	return strings.HasPrefix(text, stateNoteOpening) || text == stateNoteSuperseded || text == stateNoteEmpty
}

// resetStateNotes forgets the notes. For whoever replaces the history: their
// positions meant something in the old one only.
func (a *Agent) resetStateNotes() { a.stateNotes = nil }

// stateNotesBefore is how many state notes a request built from the whole
// history places in front of history[i] — with i == len(history), how many it
// holds in all. The counterpart of withStateNotes, for whoever has to find a
// message of the history in a request: a note anchored at i stands in front of
// history[i], and one anchored at the end is not placed.
func (a *Agent) stateNotesBefore(i int) int {
	n := 0
	for _, note := range a.stateNotes {
		if note.at <= i && note.at < len(a.messages) {
			n++
		}
	}
	return n
}

// previousRecordedCallInView is previousRecordedCall (fingerprint.go) for a
// request of viewLen messages built from the whole history: the position in
// that request of the reply the previous recorded request produced, or -1.
//
// The request holds the state notes as well as the history, so positions in
// the two differ by the notes in front. A previous request saw the notes that
// stood in front of its reply then; a note added since is anchored after that
// reply, at the start of a later run, so the prefix up to the reply is the
// same messages — and its fingerprint differs only where something in it was
// rewritten, a superseded note included.
func (a *Agent) previousRecordedCallInView(viewLen int) int {
	k := previousRecordedCall(a.messages, viewLen-a.stateNotesBefore(len(a.messages)))
	if k < 0 {
		return -1
	}
	return k + a.stateNotesBefore(k)
}
