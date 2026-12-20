package web

import (
	"net/http"
	"strings"
	"testing"

	"github.com/yosukeno/pogo/agent"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/session"
)

// Two things a person might paste back into a conversation to ask about, and
// a third that the host itself delivers. By their text all three are notices.
const (
	pastedAudit      = agent.NoticePrefix + "Completion audit: what does this line mean?"
	pastedCheckpoint = agent.NoticePrefix + "Turn checkpoint: and this one?"
	pastedLater      = agent.NoticePrefix + "Repeated round: one more, sent from the queue"
	hostNotification = bgNotificationMarker + "\n[SYSTEM NOTIFICATION - NOT USER INPUT] the build finished\n</task-notification>"
)

func personTexts(msgs []llm.Message) []string {
	var out []string
	for _, m := range msgs {
		if m.Origin == llm.OriginPerson {
			out = append(out, m.Text())
		}
	}
	return out
}

func sameTexts(got, want []string) bool {
	return strings.Join(got, "\x00") == strings.Join(want, "\x00") && len(got) == len(want)
}

// What reaches the server in a person's own request is marked as a person's
// on the message: the send that starts a run, a steer, and an inbox item
// pushed into the run. What the host steers in is not. The mark is the same
// in the history, in the transcript, on the events a page folds and in the
// hub's own fold — and the same again in a hub rebuilt from the transcript,
// which is what a reload shows.
func TestWhatAPersonSendsIsMarkedOnTheMessage(t *testing.T) {
	release := make(chan struct{})
	h := newHarness(t, func(n int) (llm.Response, error) {
		if n == 1 {
			// Hold the first turn open so everything below joins this run.
			<-release
			return toolTurn("bash", `{"command":"echo one"}`), nil
		}
		return textTurn("好的。"), nil
	})
	sid := h.createSession()
	h.setPolicy(sid, ModeAuto, 0)
	s := h.start(sid, pastedAudit)
	defer s.close()
	if e := s.wait(t, EvUserMessage); e.MessageOrigin != llm.OriginPerson || e.Text != pastedAudit {
		t.Fatalf("the send's event: origin %q, text %q", e.MessageOrigin, e.Text)
	}

	sess := h.session(sid)
	h.post("/api/sessions/"+sid+"/control", `{"action":"steer","prompt":"`+pastedCheckpoint+`"}`, http.StatusOK)
	inboxRequest(t, h, sid, map[string]any{"action": "inbox_send", "id": "q1", "prompt": pastedLater, "mode": "steer"}, http.StatusOK)
	if !sess.Steer(hostNotification) {
		t.Fatal("the host's steer was refused mid-run")
	}
	close(release)

	origins := map[string]llm.Origin{}
	for len(origins) < 3 {
		e := s.wait(t, EvUserMessage)
		origins[e.Text] = e.MessageOrigin
	}
	if origins[pastedCheckpoint] != llm.OriginPerson || origins[pastedLater] != llm.OriginPerson || origins[hostNotification] != "" {
		t.Errorf("the steered events' origins: %+v; want a person's for the two from the page and none for the host's", origins)
	}
	if end := s.wait(t, EvRunEnd); end.EndReason != "completed" {
		t.Fatalf("run_end = %+v", end)
	}

	want := []string{pastedAudit, pastedCheckpoint, pastedLater}
	history := sess.agent.Messages()
	if got := personTexts(history); !sameTexts(got, want) {
		t.Errorf("a person's, in the history: %q, want %q", got, want)
	}
	stored, err := session.Open(sess.Path())
	if err != nil {
		t.Fatal(err)
	}
	if got := personTexts(stored.Messages("")); !sameTexts(got, want) {
		t.Errorf("a person's, in the transcript: %q, want %q", got, want)
	}
	for _, m := range history {
		if m.Role == llm.RoleUser && m.Text() == hostNotification && (m.Origin != "" || !session.IsNotice(m)) {
			t.Errorf("the host's notification is marked %q; it is left to its text", m.Origin)
		}
	}

	// The hub, as it folded the run, and as a reload would rebuild it.
	reloaded := NewHub()
	reloaded.Seed(stored.TimedMessages(""))
	fold := func(msgs []Message) (person, notices []string, all []llm.Origin) {
		for _, m := range msgs {
			if m.Role != string(llm.RoleUser) {
				continue
			}
			all = append(all, m.Origin)
			if m.Origin == llm.OriginPerson {
				person = append(person, wireText(m))
			}
			if wireNotice(m) {
				notices = append(notices, wireText(m))
			}
		}
		return person, notices, all
	}
	livePerson, liveNotices, liveAll := fold(sess.Hub().Snapshot().Messages)
	if !sameTexts(livePerson, want) || !sameTexts(liveNotices, []string{hostNotification}) {
		t.Errorf("the hub's fold: a person's %q, notices %q", livePerson, liveNotices)
	}
	againPerson, againNotices, againAll := fold(reloaded.Snapshot().Messages)
	if !sameTexts(againPerson, livePerson) || !sameTexts(againNotices, liveNotices) || len(againAll) != len(liveAll) {
		t.Errorf("rebuilt from the transcript: a person's %q, notices %q, %d user messages; live had %q, %q, %d",
			againPerson, againNotices, len(againAll), livePerson, liveNotices, len(liveAll))
	}

	// And what was read from the text before now reads the message: the
	// conversation is named after its first send, and counts three of them.
	if title := sess.Hub().FirstUserTitle(); !strings.HasPrefix(title, agent.NoticePrefix+"Completion audit") {
		t.Errorf("the conversation's title is %q, want the first send", title)
	}
	for _, m := range history {
		if m.Origin == llm.OriginPerson && (!userTyped(m) || session.IsNotice(m)) {
			t.Errorf("%q is not read as something the user typed", m.Text())
		}
	}
}

// A run nobody's request started carries no mark: its opening message is the
// host's or a model's, and is read by its text as before. An inbox item the
// page submitted while nothing was running starts a run that does.
func TestOnlyAPersonsRequestMarksTheOpeningMessage(t *testing.T) {
	h := newHarness(t, scriptedTurns(textTurn("收到。"), textTurn("好的。")))
	sid := h.createSession()
	sess := h.session(sid)
	s := h.stream(sid, "")
	defer s.close()
	if first := s.next(t); first.Type != EvSnapshot {
		t.Fatalf("first frame = %s, want snapshot", first.Type)
	}

	if _, err := sess.Start(hostNotification, nil, ""); err != nil {
		t.Fatal(err)
	}
	if e := s.wait(t, EvUserMessage); e.MessageOrigin != "" {
		t.Errorf("a run the host started announces its opening message as %q", e.MessageOrigin)
	}
	s.wait(t, EvRunEnd)
	if first := sess.agent.Messages()[0]; first.Origin != "" || !session.IsNotice(first) {
		t.Errorf("the host's opening message is marked %q, notice by its text: %v", first.Origin, session.IsNotice(first))
	}

	inboxRequest(t, h, sid, map[string]any{"action": "inbox_send", "id": "q1", "prompt": pastedAudit, "mode": "queued"}, http.StatusOK)
	if e := s.wait(t, EvUserMessage); e.MessageOrigin != llm.OriginPerson || e.Text != pastedAudit {
		t.Errorf("the queued send's event: origin %q, text %q", e.MessageOrigin, e.Text)
	}
	s.wait(t, EvRunEnd)
	if got := personTexts(sess.agent.Messages()); !sameTexts(got, []string{pastedAudit}) {
		t.Errorf("a person's, in the history: %q, want the queued send alone", got)
	}
}

// A switch into plan mode is said in the loop's voice and marked as the
// loop's. Whether the model was last told plan mode is on is read from the
// conversation, and a person quoting the notice has not told it anything.
func TestAQuotedPlanNoticeSwitchesNothing(t *testing.T) {
	if m := planUpdate(planOnNotice); m.Origin != llm.OriginLoop || !m.HostNotice || !session.IsLoopNotice(m) {
		t.Errorf("the plan notice as queued: origin %q, host notice %v", m.Origin, m.HostNotice)
	}
	quoted := llm.UserText(planOnNotice)
	quoted.Origin = llm.OriginPerson
	if planToldIn([]llm.Message{quoted}) {
		t.Error("a person quoting the notice reads as the model having been told plan mode is on")
	}
	off := planUpdate(planOffNotice("auto"))
	if !planToldIn([]llm.Message{planUpdate(planOnNotice)}) || planToldIn([]llm.Message{planUpdate(planOnNotice), off}) {
		t.Error("the loop's own notices are not read")
	}
	// The same after a person quotes the other one: theirs is skipped, and
	// the last real notice stands.
	quotedOff := llm.UserText(planOffNotice("auto"))
	quotedOff.Origin = llm.OriginPerson
	if !planToldIn([]llm.Message{planUpdate(planOnNotice), quotedOff}) {
		t.Error("a person quoting the off notice reads as plan mode having been switched off")
	}
	// A transcript from before the mark is read by its text.
	if !planToldIn([]llm.Message{llm.UserText(planOnNotice)}) {
		t.Error("an unmarked plan notice is not read")
	}
}

// Whose words a user-role message is: the mark settles it where there is one.
func TestSpokenByAsksTheMessageFirst(t *testing.T) {
	marked := func(text string, origin llm.Origin, inbox string) llm.Message {
		m := llm.UserText(text)
		m.Origin, m.InboxID = origin, inbox
		return m
	}
	const correction = "tool protocol error (missing_calls): no tools in this response were executed."
	for _, c := range []struct {
		name  string
		m     llm.Message
		kind  byte
		typed bool
	}{
		{"a person pasting a notice", marked(pastedAudit, llm.OriginPerson, "inbox-1"), 'u', true},
		{"a person pasting a log with a task notification in it", marked("why did I get this?\n"+hostNotification, llm.OriginPerson, ""), 'u', true},
		{"a person's send under an id the host also uses", marked("do it", llm.OriginPerson, "brief-w1"), 'u', true},
		{"the loop's correction", marked(correction, llm.OriginLoop, ""), 'l', false},
		{"the loop's notice", marked(pastedCheckpoint, llm.OriginLoop, ""), 'l', false},
		// Unmarked: by the text and the ids, as before.
		{"an unmarked notice", marked(pastedCheckpoint, "", ""), 'l', false},
		{"an unmarked hand-off", marked("do it", "", "brief-w1"), 'b', false},
		{"an unmarked task notification", marked(hostNotification, "", ""), 'n', false},
		{"an unmarked message", marked("do it", "", "inbox-1"), 'u', true},
		{"an unmarked correction", marked(correction, "", ""), 'u', true},
	} {
		if kind, _ := spokenBy(c.m); kind != c.kind {
			t.Errorf("%s: spokenBy = %q, want %q", c.name, kind, c.kind)
		}
		if got := userTyped(c.m); got != c.typed {
			t.Errorf("%s: userTyped = %v, want %v", c.name, got, c.typed)
		}
	}
	// And so the generators that leave the loop's notices out leave the
	// correction out and keep the pasted notice in.
	kept := withoutLoopNotices([]llm.Message{
		marked(pastedAudit, llm.OriginPerson, ""), marked(correction, llm.OriginLoop, ""), marked(pastedCheckpoint, "", ""),
	})
	if len(kept) != 1 || kept[0].Text() != pastedAudit {
		t.Errorf("without the loop's notices: %+v, want the pasted notice alone", kept)
	}
}

// Who is following a work item's conversation is decided by who wrote there
// last. A person who answers with a quoted notice has written; the loop's
// correction has not, though its text does not say whose it is.
func TestTheAssistantsReadingOfAConversationAsksTheMessageFirst(t *testing.T) {
	wire := func(id, text string, origin llm.Origin, inbox string) Message {
		return Message{ID: id, Role: "user", Content: []llm.Block{{Type: llm.BlockText, Text: text}}, Origin: origin, InboxID: inbox}
	}
	const correction = "tool protocol error (missing_calls): no tools in this response were executed."
	brief := wire("u1", "tidy the importer", "", "brief-w1")
	pasted := wire("u2", pastedAudit, llm.OriginPerson, "inbox-1")
	corrected := wire("u3", correction, llm.OriginLoop, "")

	if got := conversationDriver([]Message{brief, corrected}, "w1", ""); got != "assistant" {
		t.Errorf("after the loop's correction the conversation is the %s's", got)
	}
	if got := conversationDriver([]Message{brief, pasted}, "w1", ""); got != "user" {
		t.Errorf("after the person wrote, the conversation is the %s's", got)
	}
	if got := lastSaidID([]Message{brief, pasted, corrected}); got != "u2" {
		t.Errorf("the last thing said is %s, want the person's message", got)
	}
	if got := lastSaidID([]Message{brief, corrected}); got != "u1" {
		t.Errorf("the last thing said is %s, want the brief", got)
	}

	// And a transcript the assistant reads turn by turn: a person's message
	// opens a turn, a notice is an item inside one.
	timed := []session.Timed{
		{Message: llm.Message{Role: llm.RoleUser, Content: brief.Content}},
		{Message: llm.Message{Role: llm.RoleUser, Content: corrected.Content, Origin: llm.OriginLoop}},
		{Message: llm.Message{Role: llm.RoleUser, Content: pasted.Content, Origin: llm.OriginPerson}},
	}
	turns := buildReadTurns(timed)
	if len(turns) != 2 || turns[0].user != "tidy the importer" || turns[1].user != pastedAudit {
		t.Fatalf("%d turns, want the brief's and the person's", len(turns))
	}
	if items := turns[0].items; len(items) != 1 || !items[0].notice || items[0].text != correction {
		t.Errorf("the first turn's items: %+v, want the correction as a notice", items)
	}
}
