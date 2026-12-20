package web

// The Agent speaking up in a group conversation on its own.
//
// A room's third participation mode, "auto": chat stays among members as in
// "mention", and an @ still hands the Agent a request, but the Agent may also
// say something nobody asked for. Not after every line: once the chat has
// been quiet for a while (roomAutoPause), a judge looks at what was said
// since the Agent last spoke or was asked and decides "speak", "wait" or
// "no"; only "speak" calls a writer for the one line. Both calls are
// side calls with no tools (package roomauto holds their text): what the
// Agent says unasked is words, and anything that needs doing still needs
// someone to @ it, who then drives and approves as usual.
//
// Restraint is the default everywhere: the mode is off until the owner
// chooses it; two lines it says on its own are at least roomAutoGap apart
// and at most roomAutoPerHour fall in an hour; when what it said goes
// unanswered twice in a row the gap doubles, up to roomAutoMaxGap, until
// someone takes it up or @s it. Each judgement is a line in the room's ledger
// under roomAutoActor, with what it decided, why, and what it cost; the cost
// counts towards the room's budget, and a spent budget stops it.
//
// The plan, with the defaults taken and their alternatives, is item five of
// docs/group-chat-phase4.md.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/yosukeno/pogo/config"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/roomauto"
	"github.com/yosukeno/pogo/session"
)

const (
	// roomKindAuto is a line the Agent said on its own.
	roomKindAuto = "auto"
	// roomAutoActor is whom the ledger charges for those lines. No account can
	// be called this: login names never contain a slash (validLoginName).
	roomAutoActor = "/auto"
	// roomAuditAuto is one judgement: Subject is what came of it (speak, wait,
	// no, held, stale), Detail the judge's reason, Usage what both calls cost.
	roomAuditAuto = "auto"

	roomAutoPerHour = 3
	// roomAutoLines bounds the chat the judge is shown.
	roomAutoLines = 30
	// roomAutoAnswerRunes bounds the Agent's last answer as they see it.
	roomAutoAnswerRunes = 800
)

// What came of one judgement, besides the judge's own three answers.
const (
	// roomAutoHeld: the judge said speak, but the rules held it back (it had
	// just been ignored once more, which lengthened the gap).
	roomAutoHeld = "held"
	// roomAutoStale: the chat moved on, or a request started, while the line
	// was being written; it was not posted.
	roomAutoStale = "stale"
)

// Timing, as variables so tests can shorten it.
var (
	roomAutoPause    = 20 * time.Second
	roomAutoJudgeGap = time.Minute
	roomAutoGap      = 10 * time.Minute
	roomAutoMaxGap   = 2 * time.Hour
	roomAutoTimeout  = 90 * time.Second
)

// roomAutoState is one room's place in all this. It lives as long as the
// server: what has been said is in the room log, and only the ignored count
// starts over after a restart.
type roomAutoState struct {
	timer *time.Timer
	busy  bool
	// judgedAt and judgedSeq: the last judgement, and the newest member line
	// it saw. The same chat is never judged twice.
	judgedAt  time.Time
	judgedSeq int64
	// ignored counts the Agent's unprompted lines in a row nobody took up;
	// assessed is the newest such line already counted either way.
	ignored  int
	assessed int64
}

type roomAutoSpeaker struct {
	mu    sync.Mutex
	rooms map[string]*roomAutoState
}

func (a *roomAutoSpeaker) stateLocked(sid string) *roomAutoState {
	if a.rooms == nil {
		a.rooms = map[string]*roomAutoState{}
	}
	st := a.rooms[sid]
	if st == nil {
		st = &roomAutoState{}
		a.rooms[sid] = st
	}
	return st
}

// roomAutoArm starts, or starts over, the quiet period after which the room
// in sid is considered. Every member line calls it, so only a pause counts.
func (s *Server) roomAutoArm(sid string, after time.Duration) {
	s.auto.mu.Lock()
	defer s.auto.mu.Unlock()
	st := s.auto.stateLocked(sid)
	if st.timer != nil {
		st.timer.Stop()
	}
	st.timer = time.AfterFunc(after, func() { s.roomAutoConsider(sid) })
}

// roomAutoGapFor is how far apart two unprompted lines must be after ignored
// of them in a row went unanswered: the plain gap, doubled from the second.
func roomAutoGapFor(ignored int) time.Duration {
	gap := roomAutoGap
	for i := 1; i < ignored && gap < roomAutoMaxGap; i++ {
		gap *= 2
	}
	if gap > roomAutoMaxGap {
		gap = roomAutoMaxGap
	}
	return gap
}

// roomAutoView is what the room's log says at the moment of a judgement.
type roomAutoView struct {
	room roomauto.Room
	// newest is the newest member line, fresh how many member lines came
	// since the Agent last spoke or was asked.
	newest int64
	fresh  int
	// lastSelf is the Agent's newest unprompted line (zero if none), asked
	// whether a request has started since; spokeHour counts its lines in the
	// past hour.
	lastSelf  RoomLogEntry
	asked     bool
	spokeHour int
}

// roomAutoViewOf reads the log: entries is the whole of it, through how far
// the model of agent (the room's first Agent, the one that speaks unasked)
// has been shown it. Another Agent's answers are chat to it, not its own.
func roomAutoViewOf(entries []RoomLogEntry, through int64, agent string, now time.Time) roomAutoView {
	var v roomAutoView
	boundary := through
	lastAnswer := int64(0)
	mine := func(e RoomLogEntry) bool { return e.Agent == nil || e.Agent.ID == agent }
	for _, e := range entries {
		if !mine(e) {
			continue
		}
		switch {
		case e.Kind == roomKindAuto:
			v.lastSelf = e
			if now.Sub(time.UnixMilli(e.TS)) < time.Hour {
				v.spokeHour++
			}
			if e.Seq > boundary {
				boundary = e.Seq
			}
		case e.Kind == roomKindAnswer:
			lastAnswer = e.Seq
			if e.Seq > boundary {
				boundary = e.Seq
			}
			if e.Author != nil {
				v.room.LastAnswerTo = e.Author.Name
			}
		}
	}
	v.asked = v.lastSelf.Seq > 0 && (through > v.lastSelf.Seq || lastAnswer > v.lastSelf.Seq)
	var shown []RoomLogEntry
	for _, e := range entries {
		switch {
		case e.Kind == roomKindChat && !e.Recalled && e.Author != nil, e.Kind == roomKindAuto:
			shown = append(shown, e)
		case e.Kind == roomKindAnswer && !mine(e) && e.Text != "":
			// What another of the room's Agents answered someone.
			shown = append(shown, e)
		}
		if e.Kind == roomKindChat && !e.Recalled && e.Author != nil {
			v.newest = e.Seq
			if e.Seq > boundary {
				v.fresh++
			}
		}
	}
	if len(shown) > roomAutoLines {
		shown = shown[len(shown)-roomAutoLines:]
	}
	for _, e := range shown {
		text := e.Text
		for _, f := range e.Files {
			text += fmt.Sprintf(" [file: %s]", f.Name)
		}
		from := ""
		switch {
		case e.Kind == roomKindAnswer:
			from = e.Agent.Name + " (Agent)"
		case e.Author != nil:
			from = e.Author.Name
		}
		v.room.Lines = append(v.room.Lines, roomauto.Line{
			From: from, At: time.UnixMilli(e.TS), Text: strings.TrimSpace(text),
			Self: e.Kind == roomKindAuto, New: e.Seq > boundary,
		})
	}
	return v
}

// lastAnswerText is the Agent's latest answer in the conversation, clipped.
func lastAnswerText(msgs []Message) string {
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role != string(llm.RoleAssistant) {
			continue
		}
		var parts []string
		for _, b := range msgs[i].Content {
			if b.Type == llm.BlockText && strings.TrimSpace(b.Text) != "" {
				parts = append(parts, strings.TrimSpace(b.Text))
			}
		}
		if len(parts) > 0 {
			return clipRunes(strings.Join(parts, "\n"), roomAutoAnswerRunes)
		}
	}
	return ""
}

// roomAutoConsider is the timer's end: judge the room if the rules allow, and
// post the line if the judge says so and nothing has moved meanwhile.
func (s *Server) roomAutoConsider(sid string) {
	rec, ok := s.roomOf(sid)
	if !ok || rec.participation() != roomParticipationAuto {
		return
	}
	// Only a conversation already open: the timer is armed by a line posted
	// into it, and one closed since has nobody to speak to.
	sess := s.mgr.loadedSession(sid)
	if sess == nil || sess.room == nil {
		return
	}
	sess.mu.Lock()
	closing, cfg, ctx := sess.closing, sess.cfg, sess.sessCtx
	sess.mu.Unlock()
	if closing || ctx == nil {
		return
	}
	snap := sess.Hub().Snapshot()
	if snap.Run.Active {
		// The Agent is already at work; the next member line starts over.
		return
	}
	now := time.Now()
	if rec.BudgetTokens > 0 && sess.roomSpent(now) >= rec.BudgetTokens {
		return
	}
	sess.room.mu.Lock()
	entries := append([]RoomLogEntry(nil), sess.room.entries...)
	through := sess.roomThrough
	sess.room.mu.Unlock()
	v := roomAutoViewOf(entries, through, rec.AgentID, now)

	s.auto.mu.Lock()
	st := s.auto.stateLocked(sid)
	if st.busy {
		s.auto.mu.Unlock()
		s.roomAutoArm(sid, roomAutoPause)
		return
	}
	if v.fresh == 0 || v.newest <= st.judgedSeq {
		s.auto.mu.Unlock()
		return
	}
	if wait := roomAutoJudgeGap - now.Sub(st.judgedAt); wait > 0 {
		s.auto.mu.Unlock()
		s.roomAutoArm(sid, wait)
		return
	}
	if v.asked {
		// Someone has @'d the Agent since it last spoke unasked: it was taken
		// up, whatever came before, and the plain gap applies again.
		st.ignored, st.assessed = 0, v.lastSelf.Seq
	}
	if !roomAutoMaySpeak(v, st.ignored, now) {
		s.auto.mu.Unlock()
		return
	}
	st.busy, st.judgedAt, st.judgedSeq = true, now, v.newest
	s.auto.mu.Unlock()
	defer func() {
		s.auto.mu.Lock()
		st.busy = false
		s.auto.mu.Unlock()
	}()

	if b, ok := s.mgr.studio.binding(sid); ok {
		v.room.Assistant, v.room.Description, v.room.Instructions = b.Agent.Name, b.Agent.Description, b.Agent.Instructions
	}
	// A member's own Agent speaks as "<name>的Agent" (room_member_agents.go).
	if label := s.roomAgentLabel(sid); label != "" {
		v.room.Assistant = label
	}
	if v.room.Assistant == "" {
		v.room.Assistant = "Agent"
	}
	for _, m := range rec.Members {
		v.room.Members = append(v.room.Members, m.Username)
	}
	v.room.LastAnswer = lastAnswerText(snap.Messages)

	// Same model mapping as follow-up suggestions: small calls off any
	// critical path, which is what a cheaper model is for.
	if mapped := config.FollowupModel(cfg.Model); mapped != "" {
		if resolved, err := config.Resolve(mapped); err == nil {
			cfg = resolved
		}
	}
	client := sess.client(cfg)
	var spent llm.Usage
	call := func(system, input string) (llm.Response, error) {
		cctx, cancel := context.WithTimeout(ctx, roomAutoTimeout)
		defer cancel()
		resp, err := client.Stream(cctx, system, []llm.Message{llm.UserText(input)}, nil, nil)
		if err != nil {
			return llm.Response{}, err
		}
		spent.Input += resp.Usage.Input
		spent.Output += resp.Usage.Output
		spent.CacheRead += resp.Usage.CacheRead
		spent.Reasoning += resp.Usage.Reasoning
		return resp, nil
	}

	outcome, reason := roomauto.No, ""
	var said *RoomLogEntry
	defer func() {
		s.roomAutoSettle(sess, outcome, reason, spent, said, v.newest)
	}()
	judge, err := call(roomauto.JudgeSystem, roomauto.JudgeInput(v.room))
	if err != nil {
		outcome, reason = roomauto.Wait, "判断失败："+auditLine(err.Error(), roomAuditExcerpt)
		return
	}
	d, err := roomauto.ParseDecision(judge.Message.Text())
	if err != nil {
		outcome, reason = roomauto.Wait, "判断结果无法解析"
		return
	}
	outcome, reason = d.Decision, d.Reason

	// Was the Agent's previous unprompted line taken up? (An @ since has
	// already said yes, above.) The judge's word, when it gives one, counts
	// once per line.
	if v.lastSelf.Seq > 0 {
		s.auto.mu.Lock()
		if v.lastSelf.Seq > st.assessed && d.Engaged != nil {
			if *d.Engaged {
				st.ignored = 0
			} else {
				st.ignored++
			}
			st.assessed = v.lastSelf.Seq
		}
		ignored := st.ignored
		s.auto.mu.Unlock()
		if d.Decision == roomauto.Speak && !roomAutoMaySpeak(v, ignored, time.Now()) {
			outcome = roomAutoHeld
			return
		}
	}
	if d.Decision != roomauto.Speak {
		return
	}

	reply, err := call(roomauto.WriterSystem(v.room, d.Reason), roomauto.WriterInput(v.room))
	if err != nil {
		outcome, reason = roomAutoStale, "写回复失败："+auditLine(err.Error(), roomAuditExcerpt)
		return
	}
	line := roomauto.CleanReply(reply.Message.Text(), v.room.Assistant)
	if line == "" {
		outcome = roomauto.No
		return
	}
	said = &RoomLogEntry{Kind: roomKindAuto, Author: &llm.Author{ID: "agent", Name: v.room.Assistant}, Agent: &RoomAgentRef{ID: rec.AgentID, Name: v.room.Assistant}, Text: line,
		ModelOutput: roomModelOutput(llm.NewCallStats(client.Model(), reply.Timing, reply.Usage))}
}

// roomAutoMaySpeak applies the spacing rules to a view of the room.
func roomAutoMaySpeak(v roomAutoView, ignored int, now time.Time) bool {
	if v.spokeHour >= roomAutoPerHour {
		return false
	}
	return v.lastSelf.Seq == 0 || now.Sub(time.UnixMilli(v.lastSelf.TS)) >= roomAutoGapFor(ignored)
}

// roomAutoSettle records one judgement: a ledger line with what came of it
// and what it cost, charged to roomAutoActor, and the same cost on the
// conversation's own total, the way follow-up suggestions are.
func (s *Server) roomAutoSettle(sess *Session, outcome, reason string, u llm.Usage, said *RoomLogEntry, observedSeq int64) {
	var usage *RoomAuditUsage
	if u.Input > 0 || u.Output > 0 {
		usage = &RoomAuditUsage{Input: u.Input, Output: u.Output, CacheRead: u.CacheRead, Reasoning: u.Reasoning}
		sess.mu.Lock()
		var err error
		if !sess.closing {
			err = sess.store.AppendStats(session.Stats{Usage: &session.UsageStats{Input: u.Input, Output: u.Output, CacheRead: u.CacheRead, Reasoning: u.Reasoning}})
		}
		sess.mu.Unlock()
		if err != nil {
			fmt.Fprintf(os.Stderr, "session %s: room auto usage: %v\n", sess.ID, err)
		}
		sess.hub.RecordSpend(u)
	}
	record := RoomAuditEntry{Kind: roomAuditAuto, Actor: roomAutoActor, Subject: outcome, Detail: auditLine(reason, roomAuditExcerpt*2), Usage: usage}
	if said != nil {
		cur, ok := s.roomOf(sess.ID)
		if ok && cur.participation() == roomParticipationAuto && !sess.Hub().Snapshot().Run.Active {
			_, err := sess.appendAuditedRoomEntry(*said, &record, observedSeq)
			if err == nil {
				return
			}
			if !errors.Is(err, errRoomAutoChatMoved) {
				record.Detail = "发不出去：" + auditLine(err.Error(), roomAuditExcerpt)
			}
		}
		record.Subject = roomAutoStale
	}
	sess.audit(record)
}
