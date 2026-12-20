package web

import (
	"bufio"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/session"
)

// liteHistory is two exchanges. The first has long thinking and four calls:
// a long read (display-only, clipped), a long todo (parsed, kept), a long
// failed bash (errors are kept) and a short read (kept). The second, the
// latest, has the same long thinking and a long read, and keeps everything.
func liteHistory() []session.Timed {
	thinking := strings.Repeat("思考", 600) // 3,600 bytes, three per rune
	long := strings.Repeat("output line\n", 450)
	return []session.Timed{
		{Message: llm.UserText("first question"), Time: 1},
		{Message: llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{
			{Type: llm.BlockThinking, Text: thinking},
			{Type: llm.BlockToolUse, ID: "c1", Name: "read", Input: json.RawMessage(`{"path":"a.txt"}`)},
			{Type: llm.BlockToolUse, ID: "c2", Name: "todo", Input: json.RawMessage(`{}`)},
			{Type: llm.BlockToolUse, ID: "c3", Name: "bash", Input: json.RawMessage(`{"command":"false"}`)},
			{Type: llm.BlockToolUse, ID: "c4", Name: "read", Input: json.RawMessage(`{"path":"b.txt"}`)},
		}}, Time: 2},
		{Message: llm.Message{Role: llm.RoleUser, Content: []llm.Block{
			{Type: llm.BlockToolResult, ToolUseID: "c1", Text: long, Details: json.RawMessage(`{"path":"a.txt","lines":450}`)},
			{Type: llm.BlockToolResult, ToolUseID: "c2", Text: long},
			{Type: llm.BlockToolResult, ToolUseID: "c3", Text: long, IsError: true},
			{Type: llm.BlockToolResult, ToolUseID: "c4", Text: "short"},
		}}, Time: 3},
		{Message: llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{{Type: llm.BlockText, Text: "first answer"}}}, Time: 4},
		{Message: llm.UserText("second question"), Time: 5},
		{Message: llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{
			{Type: llm.BlockThinking, Text: thinking},
			{Type: llm.BlockToolUse, ID: "c5", Name: "read", Input: json.RawMessage(`{"path":"c.txt"}`)},
		}}, Time: 6},
		{Message: llm.Message{Role: llm.RoleUser, Content: []llm.Block{{Type: llm.BlockToolResult, ToolUseID: "c5", Text: long}}}, Time: 7},
		{Message: llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{{Type: llm.BlockText, Text: "second answer"}}}, Time: 8},
	}
}

func thinkingOf(t *testing.T, snap Snapshot, index int) string {
	t.Helper()
	for _, block := range snap.Messages[index].Content {
		if block.Type == llm.BlockThinking {
			return block.Text
		}
	}
	t.Fatalf("message %d has no thinking", index)
	return ""
}

func TestLiteSnapshotShortensOnlyOlderDisplayOnlyParts(t *testing.T) {
	hub := NewHub()
	hub.Seed(liteHistory())
	full := hub.Snapshot()
	before, _ := json.Marshal(full)

	lite := liteSnapshot(full)
	if lite.Clipped == nil {
		t.Fatal("nothing was clipped")
	}
	// Messages: u1 question, m2 thinking+calls, m3 answer, u4 question, m5 thinking+call, m6 answer.
	if got := thinkingOf(t, lite, 1); len(got) > liteThinkingKeep || !utf8.ValidString(got) || !strings.HasPrefix(thinkingOf(t, full, 1), got) {
		t.Fatalf("older thinking not cut to a valid prefix: %d bytes", len(got))
	}
	if want := len(thinkingOf(t, full, 1)); lite.Clipped.Thinking[lite.Messages[1].ID] != want {
		t.Fatalf("clipped thinking size = %v, want %d", lite.Clipped.Thinking, want)
	}
	if got := lite.Results["c1"].Text; len(got) > liteResultKeep || !strings.HasPrefix(full.Results["c1"].Text, got) {
		t.Fatalf("long read not cut: %d bytes", len(got))
	}
	if lite.Clipped.Results["c1"] != len(full.Results["c1"].Text) || len(lite.Clipped.Results) != 1 {
		t.Fatalf("clipped results = %v", lite.Clipped.Results)
	}
	if string(lite.Results["c1"].Details.(json.RawMessage)) != `{"path":"a.txt","lines":450}` {
		t.Fatal("details changed")
	}
	for _, id := range []string{"c2", "c3", "c4", "c5"} {
		if lite.Results[id].Text != full.Results[id].Text {
			t.Fatalf("%s was shortened", id)
		}
	}
	if thinkingOf(t, lite, 4) != thinkingOf(t, full, 4) {
		t.Fatal("the latest exchange's thinking was shortened")
	}
	// Neither the snapshot passed in nor the hub's own transcript changed.
	if after, _ := json.Marshal(full); string(after) != string(before) {
		t.Fatal("liteSnapshot wrote through to its input")
	}
	if again := hub.Snapshot(); thinkingOf(t, again, 1) != thinkingOf(t, full, 1) || again.Results["c1"].Text != full.Results["c1"].Text || again.Clipped != nil {
		t.Fatal("the hub's transcript was shortened")
	}
}

func TestLiteSnapshotLeavesASingleExchangeAlone(t *testing.T) {
	hub := NewHub()
	hub.Seed(liteHistory()[:4])
	snap := hub.Snapshot()
	if lite := liteSnapshot(snap); lite.Clipped != nil || thinkingOf(t, lite, 1) != thinkingOf(t, snap, 1) {
		t.Fatal("a conversation with one exchange was shortened")
	}
}

// Pages ask for the lite view; everyone else keeps the full snapshot, and the
// shortened parts come back whole from /full.
func TestLiteViewAndFullRoute(t *testing.T) {
	h := newHarness(t, nil)
	sid := h.createSession()
	h.session(sid).Hub().Seed(liteHistory())

	read := func(path string, into any) {
		t.Helper()
		resp := h.do(http.MethodGet, path, "")
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s: %d", path, resp.StatusCode)
		}
		if err := json.NewDecoder(resp.Body).Decode(into); err != nil {
			t.Fatal(err)
		}
	}
	var plain, lite struct{ Snapshot Snapshot }
	read("/api/sessions/"+sid, &plain)
	read("/api/sessions/"+sid+"?view=lite", &lite)
	if plain.Snapshot.Clipped != nil || lite.Snapshot.Clipped == nil || lite.Snapshot.Clipped.Results["c1"] == 0 {
		t.Fatalf("view=lite not honoured: plain %v lite %v", plain.Snapshot.Clipped, lite.Snapshot.Clipped)
	}
	if len(lite.Snapshot.Results["c1"].Text) >= len(plain.Snapshot.Results["c1"].Text) {
		t.Fatal("lite result not shorter")
	}

	// The stream's snapshot is shortened the same way.
	// The snapshot is the stream's first event, written before any keepalive.
	resp := h.do(http.MethodGet, "/api/sessions/"+sid+"/stream?view=lite", "")
	lines := bufio.NewReader(resp.Body)
	frame, err := lines.ReadString('\n')
	for err == nil && !strings.HasPrefix(frame, "data: ") {
		frame, err = lines.ReadString('\n')
	}
	resp.Body.Close()
	var first Event
	if err != nil || json.Unmarshal([]byte(strings.TrimPrefix(strings.TrimSpace(frame), "data: ")), &first) != nil || first.Type != EvSnapshot || first.Snapshot == nil || first.Snapshot.Clipped == nil {
		t.Fatalf("stream snapshot not lite: %v", err)
	}

	messageID := lite.Snapshot.Messages[1].ID
	var full struct {
		Results  map[string]ToolResult
		Messages []Message
	}
	read("/api/sessions/"+sid+"/full?calls=c1,unknown&messages="+messageID, &full)
	if full.Results["c1"].Text != plain.Snapshot.Results["c1"].Text || len(full.Results) != 1 {
		t.Fatalf("full result not returned whole: %d results", len(full.Results))
	}
	if len(full.Messages) != 1 || thinkingOf(t, Snapshot{Messages: full.Messages}, 0) != thinkingOf(t, plain.Snapshot, 1) {
		t.Fatal("full message not returned whole")
	}
	resp = h.do(http.MethodGet, "/api/sessions/"+sid+"/full?calls="+strings.Repeat("c,", maxFullIDs+1), "")
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("too many ids: %d", resp.StatusCode)
	}
}
