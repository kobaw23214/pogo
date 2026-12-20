package web

// Room log tests: chat between members never enters the transcript or starts
// a run, the Agent is shown what it missed once per line, recalls leave the
// disk, unread counts follow each member's read position, and room history
// keeps system lines.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/session"
)

func (h *muHarness) postChat(bearer, sid, prompt string, mentions ...string) RoomLogEntry {
	h.t.Helper()
	var out struct {
		Entry RoomLogEntry `json:"room_message"`
	}
	if err := json.Unmarshal(h.expect(bearer, http.MethodPost, "/api/sessions/"+sid+"/messages", studioBody(map[string]any{"prompt": prompt, "mentions": mentions}), http.StatusCreated), &out); err != nil {
		h.t.Fatal(err)
	}
	return out.Entry
}

func (h *muHarness) askAgent(bearer, sid, prompt string) {
	h.t.Helper()
	h.expect(bearer, http.MethodPost, "/api/sessions/"+sid+"/messages", studioBody(map[string]any{"prompt": prompt, "to_agent": true}), http.StatusAccepted)
}

func roomEventsOf(m llm.Message) string {
	for _, b := range m.Content {
		if b.InputRoomEvents && b.Type == llm.BlockText {
			return b.Text
		}
	}
	return ""
}

// uploadAs puts a file into the session's workspace the way a member's
// composer does.
func (h *muHarness) uploadAs(bearer, sid, name string, data []byte) AttachmentMeta {
	h.t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, err := mw.CreateFormFile("file", name)
	if err != nil {
		h.t.Fatal(err)
	}
	fw.Write(data)
	mw.Close()
	req, err := http.NewRequest(http.MethodPost, h.srv.URL+"/api/sessions/"+sid+"/attachments", &buf)
	if err != nil {
		h.t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+bearer)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := h.srv.Client().Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var meta AttachmentMeta
	if resp.StatusCode != http.StatusOK || json.Unmarshal(raw, &meta) != nil || meta.Path == "" {
		h.t.Fatalf("upload %s: %d %s", name, resp.StatusCode, raw)
	}
	return meta
}

// shareAs posts a chat line carrying files.
func (h *muHarness) shareAs(bearer, sid, prompt string, want int, paths ...string) RoomLogEntry {
	h.t.Helper()
	var out struct {
		Entry RoomLogEntry `json:"room_message"`
	}
	raw := h.expect(bearer, http.MethodPost, "/api/sessions/"+sid+"/messages", studioBody(map[string]any{"prompt": prompt, "attachments": paths}), want)
	if want == http.StatusCreated && json.Unmarshal(raw, &out) != nil {
		h.t.Fatalf("share: %s", raw)
	}
	return out.Entry
}

func userMessages(sess *Session) []llm.Message {
	var out []llm.Message
	for _, m := range sess.agent.Messages() {
		if m.Role == llm.RoleUser && m.Author != nil {
			out = append(out, m)
		}
	}
	return out
}

func TestRoomChatStaysOutOfTheTranscript(t *testing.T) {
	h, agentID := newRoomHarness(t, scriptedTurns(textTurn("ok")))
	_, sid := h.createRoom(aliceToken, agentID, "周报", "bob")
	sess := h.session(sid)

	e := h.postChat(bobToken, sid, "数据在 reports/w45.xlsx", "alice", "carol", "bob")
	if e.Kind != roomKindChat || e.Author == nil || e.Author.Name != "bob" || strings.Join(e.Mentions, ",") != "alice" {
		t.Fatalf("chat line = %+v (mentions keep members other than the sender only)", e)
	}
	time.Sleep(50 * time.Millisecond)
	if len(h.rec.systems()) != 0 || len(sess.agent.Messages()) != 0 {
		t.Fatal("a chat line started a run or entered the transcript")
	}
	snap := sess.Hub().Snapshot()
	if len(snap.RoomLog) == 0 || snap.RoomLog[len(snap.RoomLog)-1].ID != e.ID || snap.RoomSeq != e.Seq {
		t.Fatalf("snapshot room log = %+v seq %d", snap.RoomLog, snap.RoomSeq)
	}

	// Chat carries words only.
	h.expect(bobToken, http.MethodPost, "/api/sessions/"+sid+"/messages", `{"prompt":"x","attachments":["uploads/a.png"]}`, http.StatusBadRequest)
	h.expect(bobToken, http.MethodPost, "/api/sessions/"+sid+"/messages", `{"prompt":"   "}`, http.StatusBadRequest)
}

// The Agent is shown each member line once: the next request carries what
// it missed, the one after carries nothing new, and a reload remembers how
// far it read.
func TestRoomRequestCarriesWhatTheAgentMissed(t *testing.T) {
	h, agentID := newRoomHarness(t, scriptedTurns(textTurn("ok")))
	_, sid := h.createRoom(aliceToken, agentID, "周报", "bob")
	sess := h.session(sid)

	h.postChat(bobToken, sid, "数据在 reports/w45.xlsx")
	h.postChat(aliceToken, sid, `注意 <剔掉> 退款单 & "测试"`)
	h.askAgent(aliceToken, sid, "@周报助手 整理成表格")
	waitIdleRun(t, sess)

	asked := userMessages(sess)
	if len(asked) != 1 {
		t.Fatalf("requests = %d", len(asked))
	}
	block := roomEventsOf(asked[0])
	if !strings.Contains(block, `<msg from="bob"`) || !strings.Contains(block, "reports/w45.xlsx") || !strings.Contains(block, "&lt;剔掉&gt;") || strings.Contains(block, "<剔掉>") {
		t.Fatalf("room events block = %q", block)
	}
	if asked[0].RoomThrough == 0 {
		t.Fatal("the request does not record how far the Agent read")
	}

	h.askAgent(bobToken, sid, "@周报助手 再加一列")
	waitIdleRun(t, sess)
	if got := roomEventsOf(userMessages(sess)[1]); got != "" {
		t.Fatalf("lines the Agent already saw were shown again: %q", got)
	}

	// Reload: the read position comes back from the transcript.
	h.mgr.mu.Lock()
	delete(h.mgr.sessions, sid)
	h.mgr.mu.Unlock()
	sess.Close()
	reloaded := h.session(sid)
	if len(reloaded.Hub().Snapshot().RoomLog) == 0 {
		t.Fatal("the room log did not survive a reload")
	}
	h.postChat(bobToken, sid, "新消息")
	h.askAgent(aliceToken, sid, "@周报助手 看看")
	waitIdleRun(t, reloaded)
	last := userMessages(reloaded)
	got := roomEventsOf(last[len(last)-1])
	if !strings.Contains(got, "新消息") || strings.Contains(got, "w45") {
		t.Fatalf("after a reload the Agent was shown %q", got)
	}
}

// A request's words come after the room's chat and its speaker header names
// the asker, not the chat.
func TestRoomEventsPrecedeTheSpeaker(t *testing.T) {
	h, agentID := newRoomHarness(t, scriptedTurns(textTurn("ok")))
	_, sid := h.createRoom(aliceToken, agentID, "周报", "bob")
	sess := h.session(sid)
	h.postChat(bobToken, sid, "背景")
	h.askAgent(aliceToken, sid, "请求")
	waitIdleRun(t, sess)
	m := userMessages(sess)[0]
	if len(m.Content) < 2 || !m.Content[0].InputRoomEvents || m.Content[len(m.Content)-1].Text != "请求" {
		t.Fatalf("content order = %+v", m.Content)
	}
}

func TestRoomRecallLeavesTheDisk(t *testing.T) {
	h, agentID := newRoomHarness(t, scriptedTurns(textTurn("ok")))
	_, sid := h.createRoom(aliceToken, agentID, "周报", "bob")
	sess := h.session(sid)
	e := h.postChat(bobToken, sid, "密码是 hunter2", "alice")

	h.expect(aliceToken, http.MethodPost, "/api/sessions/"+sid+"/room-log/"+e.ID+"/recall", "", http.StatusForbidden)
	var out struct {
		Entry RoomLogEntry `json:"entry"`
		Seen  bool         `json:"seen_by_agent"`
	}
	if err := json.Unmarshal(h.expect(bobToken, http.MethodPost, "/api/sessions/"+sid+"/room-log/"+e.ID+"/recall", "", http.StatusOK), &out); err != nil {
		t.Fatal(err)
	}
	if !out.Entry.Recalled || out.Entry.Text != "" || out.Seen {
		t.Fatalf("recall = %+v seen=%v", out.Entry, out.Seen)
	}
	raw, err := os.ReadFile(roomLogPath(sess.store.Path()))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "hunter2") {
		t.Fatal("the recalled words are still on disk")
	}

	// Past the window, and once the Agent has seen a line, the answer says so.
	late := h.postChat(bobToken, sid, "旧消息")
	if _, _, err := sess.recallRoomMessage(late.ID, "bob", time.Now().Add(11*time.Minute)); err == nil {
		t.Fatal("a recall past the window was accepted")
	}
	seen := h.postChat(bobToken, sid, "给 Agent 看的")
	h.askAgent(aliceToken, sid, "@周报助手 看看")
	waitIdleRun(t, sess)
	if _, res, err := sess.recallRoomMessage(seen.ID, "bob", time.Now()); err != nil || !res.Seen {
		t.Fatalf("recall of a seen line: %+v err=%v", res, err)
	}
}

// A chat line can carry files a member uploaded into the room. It is still
// chat: no run, nothing in the transcript. Only real uploads are accepted,
// and a file is its poster's own only when they uploaded it.
func TestRoomChatCarriesFiles(t *testing.T) {
	h, agentID := newRoomHarness(t, scriptedTurns(textTurn("ok")))
	_, sid := h.createRoom(aliceToken, agentID, "周报", "bob", "carol")
	sess := h.session(sid)

	sheet := h.uploadAs(bobToken, sid, "w45.csv", []byte("order_id,amount\nA1,1200\n"))
	withWords := h.shareAs(bobToken, sid, "这周的数据", http.StatusCreated, sheet.Path)
	if len(withWords.Files) != 1 || withWords.Files[0] != (RoomFile{Path: sheet.Path, Name: "w45.csv", Kind: sheet.Kind, Size: sheet.Size, Own: true}) || withWords.Text != "这周的数据" {
		t.Fatalf("line with a file = %+v (upload %+v)", withWords, sheet)
	}
	shot := h.uploadAs(bobToken, sid, "shot.png", pngBytes2(t, 8, 6))
	if only := h.shareAs(bobToken, sid, "", http.StatusCreated, shot.Path); only.Text != "" || len(only.Files) != 1 || only.Files[0].Kind != "image" {
		t.Fatalf("a line of files alone = %+v", only)
	}
	// Carol passes bob's upload on: carried, but not hers to take back.
	if passed := h.shareAs(carolToken, sid, "转一下", http.StatusCreated, sheet.Path, sheet.Path); len(passed.Files) != 1 || passed.Files[0].Own {
		t.Fatalf("someone else's upload = %+v", passed.Files)
	}

	if err := os.WriteFile(filepath.Join(sess.cwd, "report.md"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"report.md", "uploads/nope.csv", "uploads/../report.md", "../outside.txt"} {
		h.shareAs(bobToken, sid, "看这个", http.StatusBadRequest, bad)
	}
	h.shareAs(bobToken, sid, "   ", http.StatusBadRequest)
	var many []string
	for i := 0; i <= roomMessageMaxFiles; i++ {
		many = append(many, h.uploadAs(bobToken, sid, fmt.Sprintf("part%d.csv", i), []byte("a,b\n1,2\n")).Path)
	}
	h.shareAs(bobToken, sid, "太多了", http.StatusBadRequest, many...)
	h.shareAs(bobToken, sid, "刚好", http.StatusCreated, many[:roomMessageMaxFiles]...)

	if n := len(sess.agent.Messages()); n != 0 || sess.Hub().Snapshot().Run.Active {
		t.Fatalf("files in chat reached the Agent: %d messages", n)
	}
}

// What members shared reaches the Agent with its next request: every file
// named by path in the room block, and the newest images handed over as
// images, marked as room context and within a cap.
func TestRoomRequestBringsSharedFiles(t *testing.T) {
	h, agentID := newRoomHarness(t, scriptedTurns(textTurn("ok")))
	_, sid := h.createRoom(aliceToken, agentID, "周报", "bob")
	sess := h.session(sid)

	sheet := h.uploadAs(bobToken, sid, "w45.csv", []byte("order_id,amount\nA1,1200\n"))
	h.shareAs(bobToken, sid, "这周的数据", http.StatusCreated, sheet.Path)
	var shots []string
	for i := 1; i <= roomEventsMaxImages+2; i++ {
		shot := h.uploadAs(bobToken, sid, fmt.Sprintf("shot%d.png", i), pngBytes2(t, 8+i, 6))
		shots = append(shots, shot.Path)
		h.shareAs(bobToken, sid, "", http.StatusCreated, shot.Path)
	}
	h.askAgent(aliceToken, sid, "@周报助手 看看 bob 发的东西")
	waitIdleRun(t, sess)

	asked := userMessages(sess)[0]
	block := roomEventsOf(asked)
	if !strings.Contains(block, `<file path="`+sheet.Path+`" name="w45.csv"`) {
		t.Fatalf("the shared file is not named in the block: %q", block)
	}
	for _, p := range shots {
		if !strings.Contains(block, `<file path="`+p+`"`) {
			t.Fatalf("image %s is not named in the block: %q", p, block)
		}
	}
	var handed []string
	sawText := false
	for _, b := range asked.Content {
		switch {
		case b.Type == llm.BlockImage:
			if !b.InputRoomEvents || sawText {
				t.Fatalf("a shared image must be room context ahead of the text: %+v", b)
			}
			handed = append(handed, b.ImageRef)
		case b.Type == llm.BlockText:
			sawText = true
		}
	}
	if strings.Join(handed, ",") != strings.Join(shots[len(shots)-roomEventsMaxImages:], ",") {
		t.Fatalf("images handed over = %v, want the newest %d of %v", handed, roomEventsMaxImages, shots)
	}
	known := map[string]bool{}
	for _, im := range sess.recentImages() {
		known[im.Ref] = true
	}
	for _, p := range handed {
		if !known[p] {
			t.Fatalf("shared image %s cannot be asked about by handle", p)
		}
	}

	h.askAgent(aliceToken, sid, "@周报助手 继续")
	waitIdleRun(t, sess)
	for _, b := range userMessages(sess)[1].Content {
		if b.InputRoomEvents {
			t.Fatalf("what was already shown came again: %+v", b)
		}
	}
}

// Taking a line back takes its files along only when nothing is lost or
// broken by it: the author's own upload, not yet shown to the Agent, named by
// no other line or message, unchanged since it was posted.
func TestRoomRecallTakesItsFilesAlong(t *testing.T) {
	h, agentID := newRoomHarness(t, scriptedTurns(textTurn("ok")))
	_, sid := h.createRoom(aliceToken, agentID, "周报", "bob", "carol")
	sess := h.session(sid)
	exists := func(rel string) bool {
		_, err := os.Stat(filepath.Join(sess.cwd, filepath.FromSlash(rel)))
		return err == nil
	}
	type recalled struct {
		Entry   RoomLogEntry `json:"entry"`
		Seen    bool         `json:"seen_by_agent"`
		Removed int          `json:"files_removed"`
		Kept    int          `json:"files_kept"`
	}
	recall := func(bearer, id string) recalled {
		t.Helper()
		var out recalled
		if err := json.Unmarshal(h.expect(bearer, http.MethodPost, "/api/sessions/"+sid+"/room-log/"+id+"/recall", "", http.StatusOK), &out); err != nil {
			t.Fatal(err)
		}
		if !out.Entry.Recalled || len(out.Entry.Files) != 0 || out.Entry.Text != "" {
			t.Fatalf("recalled line still carries something: %+v", out.Entry)
		}
		return out
	}
	upload := func(bearer, name string) AttachmentMeta {
		return h.uploadAs(bearer, sid, name, []byte("a,b\n1,2\n"))
	}

	own := upload(bobToken, "own.csv")
	if r := recall(bobToken, h.shareAs(bobToken, sid, "发错了", http.StatusCreated, own.Path).ID); r.Removed != 1 || r.Kept != 0 || r.Seen || exists(own.Path) {
		t.Fatalf("the author's own unseen file: %+v, still there %v", r, exists(own.Path))
	}

	theirs := upload(carolToken, "theirs.csv")
	if r := recall(bobToken, h.shareAs(bobToken, sid, "", http.StatusCreated, theirs.Path).ID); r.Removed != 0 || r.Kept != 1 || !exists(theirs.Path) {
		t.Fatalf("another member's upload: %+v", r)
	}

	shared := upload(bobToken, "shared.csv")
	first := h.shareAs(bobToken, sid, "", http.StatusCreated, shared.Path)
	h.shareAs(carolToken, sid, "我也要用", http.StatusCreated, shared.Path)
	if r := recall(bobToken, first.ID); r.Removed != 0 || r.Kept != 1 || !exists(shared.Path) {
		t.Fatalf("a file another line still carries: %+v", r)
	}

	edited := upload(bobToken, "edited.csv")
	line := h.shareAs(bobToken, sid, "", http.StatusCreated, edited.Path)
	if err := os.WriteFile(filepath.Join(sess.cwd, filepath.FromSlash(edited.Path)), []byte("a,b\n1,2\n3,4\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if r := recall(bobToken, line.ID); r.Removed != 0 || r.Kept != 1 || !exists(edited.Path) {
		t.Fatalf("a file changed since it was posted: %+v", r)
	}

	// A request already carries this upload; the line naming it again comes
	// after that run, so the Agent has not seen the line, but the transcript
	// names the file.
	asked := upload(bobToken, "asked.csv")
	h.expect(bobToken, http.MethodPost, "/api/sessions/"+sid+"/messages", studioBody(map[string]any{"prompt": "@周报助手 看这个", "to_agent": true, "attachments": []string{asked.Path}}), http.StatusAccepted)
	waitIdleRun(t, sess)
	if r := recall(bobToken, h.shareAs(bobToken, sid, "", http.StatusCreated, asked.Path).ID); r.Seen || r.Removed != 0 || r.Kept != 1 || !exists(asked.Path) {
		t.Fatalf("a file the transcript names: %+v", r)
	}

	seen := upload(bobToken, "seen.csv")
	line = h.shareAs(bobToken, sid, "", http.StatusCreated, seen.Path)
	h.askAgent(aliceToken, sid, "@周报助手 看看")
	waitIdleRun(t, sess)
	if r := recall(bobToken, line.ID); !r.Seen || r.Removed != 0 || r.Kept != 1 || !exists(seen.Path) {
		t.Fatalf("a file the Agent was shown: %+v", r)
	}
}

// The room list says how much was said in a room and when last: members'
// messages and requests with their answers, not what was taken back.
func TestRoomListTellsHowMuchWasSaid(t *testing.T) {
	h, agentID := newRoomHarness(t, scriptedTurns(textTurn("ok")))
	rid, sid := h.createRoom(aliceToken, agentID, "周报", "bob")
	sess := h.session(sid)

	row := func(bearer string) roomView {
		var out struct {
			Rooms []roomView `json:"rooms"`
		}
		if err := json.Unmarshal(h.expect(bearer, http.MethodGet, "/api/rooms", "", http.StatusOK), &out); err != nil {
			t.Fatal(err)
		}
		for _, r := range out.Rooms {
			if r.ID == rid {
				return r
			}
		}
		t.Fatal("room row missing")
		return roomView{}
	}

	if r := row(bobToken); r.Talks != 0 || r.LastTalk != 0 || r.CreatedAt == 0 {
		t.Fatalf("a new room: %+v", r)
	}
	chat := h.postChat(aliceToken, sid, "早")
	if r := row(bobToken); r.Talks != 1 || r.LastTalk != chat.TS {
		t.Fatalf("after one message: talks=%d last=%d, want 1 and %d", r.Talks, r.LastTalk, chat.TS)
	}
	h.askAgent(aliceToken, sid, "看看")
	waitIdleRun(t, sess)
	r := row(bobToken)
	if r.Talks != 2 || r.LastTalk < chat.TS {
		t.Fatalf("after a request and its answer: talks=%d last=%d", r.Talks, r.LastTalk)
	}
	h.expect(aliceToken, http.MethodPost, "/api/sessions/"+sid+"/room-log/"+chat.ID+"/recall", "", http.StatusOK)
	if after := row(aliceToken); after.Talks != 1 || after.LastTalk != r.LastTalk {
		t.Fatalf("after taking the message back: talks=%d last=%d", after.Talks, after.LastTalk)
	}
}

func TestRoomUnreadFollowsReadPosition(t *testing.T) {
	h, agentID := newRoomHarness(t, scriptedTurns(textTurn("ok")))
	rid, sid := h.createRoom(aliceToken, agentID, "周报", "bob")
	sess := h.session(sid)

	brief := func(bearer string) roomBrief {
		var out struct {
			Sessions []struct {
				ID   string     `json:"id"`
				Room *roomBrief `json:"room"`
			} `json:"sessions"`
		}
		if err := json.Unmarshal(h.expect(bearer, http.MethodGet, "/api/sessions", "", http.StatusOK), &out); err != nil {
			t.Fatal(err)
		}
		for _, s := range out.Sessions {
			if s.ID == sid && s.Room != nil {
				return *s.Room
			}
		}
		t.Fatal("room row missing")
		return roomBrief{}
	}

	// The sidebar's activity poll carries the same counts, so a room nobody
	// has open still shows something new was said.
	activity := func(bearer string) map[string]roomUnreadView {
		var out struct {
			Rooms map[string]roomUnreadView `json:"rooms"`
		}
		if err := json.Unmarshal(h.expect(bearer, http.MethodGet, "/api/sessions/activity", "", http.StatusOK), &out); err != nil {
			t.Fatal(err)
		}
		return out.Rooms
	}

	h.postChat(aliceToken, sid, "@bob 看下这个", "bob")
	h.postChat(aliceToken, sid, "还有这个")
	if b := brief(bobToken); b.Unread != 2 || !b.Mentioned || b.Participation != roomParticipationMention {
		t.Fatalf("bob's row = %+v", b)
	}
	if a := activity(bobToken)[sid]; a.Unread != 2 || !a.Mentioned {
		t.Fatalf("bob's activity = %+v", a)
	}
	if b := brief(aliceToken); b.Unread != 0 {
		t.Fatalf("own lines count as unread: %+v", b)
	}
	if a := activity(aliceToken); len(a) != 0 {
		t.Fatalf("alice's activity = %+v: nothing is unread for her", a)
	}

	seq := sess.Hub().Snapshot().RoomSeq
	h.expect(bobToken, http.MethodPost, "/api/rooms/"+rid+"/read", studioBody(map[string]any{"seq": seq + 100}), http.StatusOK)
	if b := brief(bobToken); b.Unread != 0 || b.Mentioned {
		t.Fatalf("after reading: %+v", b)
	}
	if a := activity(bobToken); len(a) != 0 {
		t.Fatalf("activity after reading = %+v", a)
	}

	// An Agent answer is news for everyone, the asker included.
	h.askAgent(bobToken, sid, "@周报助手 总结")
	waitIdleRun(t, sess)
	waitFor(t, 5*time.Second, func() bool { return brief(bobToken).Unread == 1 })
}

// Membership changes and stops stay in the room's history.
func TestRoomHistoryKeepsSystemLines(t *testing.T) {
	h, agentID := newRoomHarness(t, scriptedTurns(textTurn("ok")))
	rid, sid := h.createRoom(aliceToken, agentID, "周报", "bob")
	h.expect(aliceToken, http.MethodPost, "/api/rooms/"+rid+"/members", `{"username":"carol"}`, http.StatusOK)
	h.expect(aliceToken, http.MethodPatch, "/api/rooms/"+rid, `{"participation":"every"}`, http.StatusOK)
	h.expect(bobToken, http.MethodPatch, "/api/rooms/"+rid, `{"participation":"mention"}`, http.StatusForbidden)
	h.expect(aliceToken, http.MethodPatch, "/api/rooms/"+rid, `{"participation":"sometimes"}`, http.StatusBadRequest)

	var page struct {
		Entries []RoomLogEntry `json:"entries"`
	}
	if err := json.Unmarshal(h.expect(bobToken, http.MethodGet, "/api/sessions/"+sid+"/room-log", "", http.StatusOK), &page); err != nil {
		t.Fatal(err)
	}
	var events []string
	for _, e := range page.Entries {
		if e.Kind == roomKindSystem {
			events = append(events, e.Event+":"+e.Subject)
		}
	}
	if strings.Join(events, ",") != "member_added:carol,participation:every" {
		t.Fatalf("system lines = %v", events)
	}
	h.expect(h.token, http.MethodGet, "/api/sessions/"+sid+"/room-log", "", http.StatusNotFound)
}

// A room set to "every", and every room from before participation existed,
// sends each message to the Agent as phase one did.
func TestRoomEveryModeSendsEachMessage(t *testing.T) {
	h, agentID := newRoomHarness(t, scriptedTurns(textTurn("ok")))
	rid, sid := h.createRoom(aliceToken, agentID, "周报", "bob")
	if _, err := h.psrv.rooms.update(rid, func(x *roomRecord) error { x.Participation = ""; return nil }); err != nil {
		t.Fatal(err)
	}
	h.expect(bobToken, http.MethodPost, "/api/sessions/"+sid+"/messages", `{"prompt":"直接问"}`, http.StatusAccepted)
	waitIdleRun(t, h.session(sid))
	if len(userMessages(h.session(sid))) != 1 {
		t.Fatal("a phase-one room did not send the message to the Agent")
	}
}

// A room whose members have only chatted has a transcript without messages.
// The startup sweep of empty sessions keeps it, keeps its chat (which is not
// a transcript, and is never listed as a session), and the room opens again
// after the restart with its chat in place.
func TestRoomWithOnlyChatSurvivesARestart(t *testing.T) {
	h, agentID := newRoomHarness(t, scriptedTurns(textTurn("ok")))
	_, sid := h.createRoom(aliceToken, agentID, "周报", "bob")
	sess := h.session(sid)
	h.postChat(bobToken, sid, "先聊聊再叫 Agent")
	transcript, chat := sess.store.Path(), roomLogPath(sess.store.Path())
	if strings.HasSuffix(chat, ".jsonl") {
		t.Fatalf("room log %q would be read as a transcript", filepath.Base(chat))
	}

	// The process stops; the files age past the sweep's grace window.
	h.mgr.mu.Lock()
	delete(h.mgr.sessions, sid)
	h.mgr.mu.Unlock()
	sess.Close()
	past := time.Now().Add(-2 * time.Hour)
	for _, p := range []string{transcript, chat} {
		if err := os.Chtimes(p, past, past); err != nil {
			t.Fatal(err)
		}
	}
	dir := filepath.Dir(transcript)
	if _, err := session.CleanEmpty(dir); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{transcript, chat} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("the sweep removed %s: %v", filepath.Base(p), err)
		}
	}
	infos, err := session.List(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, info := range infos {
		if strings.Contains(info.ID, ".room") {
			t.Fatalf("the room log was listed as a session: %q", info.ID)
		}
	}

	reloaded := h.session(sid)
	log := reloaded.Hub().Snapshot().RoomLog
	if len(log) != 1 || log[0].Text != "先聊聊再叫 Agent" {
		t.Fatalf("room log after the restart = %+v", log)
	}
}

// A message pushed into a running task brings the chat along too: members
// talked while the Agent worked, and "do it the way alice said" needs her
// line. What it showed is not shown again with the next request.
func TestRoomSteeringBringsTheChatAlong(t *testing.T) {
	var mu sync.Mutex
	calls := 0
	h, agentID := newRoomHarness(t, func(int) (llm.Response, error) {
		mu.Lock()
		defer mu.Unlock()
		calls++
		if calls == 1 {
			return toolTurn("write", `{"path":"report.md","content":"draft"}`), nil
		}
		return textTurn("done"), nil
	})
	_, sid := h.createRoom(aliceToken, agentID, "周报", "bob", "carol")
	sess := h.session(sid)

	h.askAgent(bobToken, sid, "@周报助手 写周报")
	gate := waitPendingGate(t, sess)

	// The run waits on an approval. Alice says something in the room, and
	// carol's request, queued behind the run, is pushed into it.
	h.postChat(aliceToken, sid, "标题用《第45周周报》")
	shot := h.uploadAs(aliceToken, sid, "cover.png", pngBytes2(t, 8, 6))
	h.shareAs(aliceToken, sid, "封面用这张", http.StatusCreated, shot.Path)
	var queued struct {
		Item InboxItem `json:"item"`
	}
	if err := json.Unmarshal(h.expect(carolToken, http.MethodPost, "/api/sessions/"+sid+"/messages", studioBody(map[string]any{"prompt": "@周报助手 按 alice 说的改标题", "to_agent": true}), http.StatusAccepted), &queued); err != nil {
		t.Fatal(err)
	}
	h.control(carolToken, sid, map[string]any{"action": "inbox_steer", "id": queued.Item.ID, "revision": queued.Item.Revision}, http.StatusOK)
	// Whoever pushes a message in takes the run over, so the pending approval
	// is now carol's to give.
	h.control(carolToken, sid, map[string]any{"action": "gate_decide", "gate_id": gate.GateID, "allow": true}, http.StatusOK)
	// The transcript is read only once the run is over; the loop owns it
	// until then.
	waitIdleRun(t, sess)

	var pushed llm.Message
	for _, m := range userMessages(sess) {
		if m.Steering {
			pushed = m
		}
	}
	if pushed.Author == nil || pushed.Author.Name != "carol" {
		t.Fatalf("pushed message author = %+v", pushed.Author)
	}
	if block := roomEventsOf(pushed); !strings.Contains(block, `<msg from="alice"`) || !strings.Contains(block, "第45周周报") || !strings.Contains(block, `<file path="`+shot.Path+`"`) || pushed.RoomThrough == 0 {
		t.Fatalf("pushed message was shown %q (through %d)", block, pushed.RoomThrough)
	}
	// A message joining a run under way names shared images by path only.
	for _, b := range pushed.Content {
		if b.Type == llm.BlockImage {
			t.Fatalf("a pushed message carried a shared image as an image: %+v", b)
		}
	}

	h.askAgent(aliceToken, sid, "@周报助手 好了吗")
	waitIdleRun(t, sess)
	asked := userMessages(sess)
	if got := roomEventsOf(asked[len(asked)-1]); got != "" {
		t.Fatalf("chat the pushed message already carried was shown again: %q", got)
	}
}

// A crash can leave the log's last line torn. The next line starts on a line
// of its own, so only the torn one is lost.
func TestRoomLogSurvivesATornLine(t *testing.T) {
	h, agentID := newRoomHarness(t, scriptedTurns(textTurn("ok")))
	_, sid := h.createRoom(aliceToken, agentID, "周报", "bob")
	path := roomLogPath(h.session(sid).store.Path())
	h.postChat(bobToken, sid, "第一条")
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(`{"seq":2,"id":"rtorn","kind":"chat","text":"写到一半`); err != nil {
		t.Fatal(err)
	}
	f.Close()
	h.postChat(bobToken, sid, "第三条")

	var texts []string
	for _, e := range readRoomLogFile(path) {
		texts = append(texts, e.Text)
	}
	if strings.Join(texts, "|") != "第一条|第三条" {
		t.Fatalf("log after a torn line = %q", texts)
	}
}
