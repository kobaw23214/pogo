package web

import (
	"context"
	"github.com/yosukeno/pogo/config"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	cu "github.com/yosukeno/pogo/computeruse"
	"github.com/yosukeno/pogo/computeruse/protocol"
	"github.com/yosukeno/pogo/llm"
)

func TestDiveDisplayConversationBoundaries(t *testing.T) {
	key := activityKey{"owner", "pc"}
	r := &diveDisplays{active: map[activityKey]*diveConversation{}}
	d := &diveConversation{registry: r, key: key, id: "first", agent: "agent", wake: make(chan struct{}, 1), expires: time.Now().Add(time.Minute)}
	r.active[key] = d
	if r.lookup(key, "agent", "a", "first") != d || r.lookup(key, "agent", "b", "first") != nil ||
		r.lookup(key, "other", "a", "first") != nil || r.lookup(key, "agent", "a", "stale") != nil ||
		r.lookup(activityKey{"unrelated", "pc"}, "agent", "a", "first") != nil {
		t.Fatal("dialogue escaped its owner, agent, session or tab")
	}
	d.begin("run", "原话")
	d.pause("run", true)
	d.edit("run", "改为\n搜索纪录片")
	if !d.paused || d.user != "改为 搜索纪录片" {
		t.Fatal("edit or pause lost")
	}
	d.pause("run", false)
	for _, e := range []Event{
		{Type: EvThinking, Text: "private"},
		{Type: EvToken, Text: "uncommitted"},
		{Type: EvMessage, Role: "assistant", Content: []llm.Block{{Type: llm.BlockText, Text: "provisional"}, {Type: llm.BlockToolUse}}},
		{Type: EvMessage, Role: "assistant", RunID: "old", Content: []llm.Block{{Type: llm.BlockText, Text: "old"}}},
		{Type: EvMessage, Role: "user", Content: []llm.Block{{Type: llm.BlockText, Text: "not an answer"}}},
	} {
		d.reply("run", e)
	}
	if d.answer != "" || d.paused {
		t.Fatal("expected no private content")
	}
	reply := Event{Type: EvMessage, Role: "assistant", Content: []llm.Block{{Type: llm.BlockThinking, Text: "private"}, {Type: llm.BlockText, Text: "已完成。"}}}
	d.reply("run", reply)
	d.end("run", false)
	if d.answer != "已完成。" || d.run != "" {
		t.Fatal("final answer was lost on release")
	}
	d.begin("two", "新任务")
	d.reply("run", reply)
	d.end("run", true)
	if d.user != "新任务" || d.answer != "" || d.run != "two" {
		t.Fatal("stale event affected new task")
	}
	d.end("two", true)
	if d.user != "" || d.answer != "" {
		t.Fatal("cancelled text retained")
	}
	got := bubbleText("\t\n甲\u202e乙\n" + strings.Repeat("一", 250))
	if !utf8.ValidString(got) || len(got) > protocol.MaxDiveTextBytes || !strings.HasSuffix(got, "…") || !strings.HasPrefix(got, "甲乙 ") {
		t.Fatal("unsafe bubble text")
	}
}

type diveStreamLab struct {
	model         string
	seen, release chan struct{}
}

func (c *diveStreamLab) Model() string { return c.model }
func (c *diveStreamLab) Stream(ctx context.Context, _ string, _ []llm.Message, _ []llm.ToolSchema, emit func(llm.Delta)) (llm.Response, error) {
	if emit != nil {
		emit(llm.Delta{Kind: llm.DeltaThinking, Text: "private-field"})
		emit(llm.Delta{Kind: llm.DeltaToolCallStart, ToolID: "call0", ToolName: "computer"})
		emit(llm.Delta{Kind: llm.DeltaToolCallArgs, ToolID: "call0", Text: `{"action":"finish","text":"已看到`})
	}
	close(c.seen)
	select {
	case <-ctx.Done():
		return llm.Response{}, ctx.Err()
	case <-c.release:
	}
	return toolTurn("computer", `{"action":"finish","text":"已看到测试窗口"}`), nil
}

// One HTTP session, a real mTLS management + control pair, simulated pixels
// and a deterministic model. No remote Windows device or credentials needed.
func TestDiveDisplayFullDesktopReply(t *testing.T) {
	t.Setenv("KIMI_API_KEY", "test-only")
	d := newComputerLab(t)
	seen, release := make(chan struct{}), make(chan struct{})
	h := newHarness(t, nil, d.enable, enableRealtimeVision, func(cfg *Config) {
		cfg.NewClient = func(rc config.Resolved, _ func(llm.RetryInfo)) llm.Client {
			return &diveStreamLab{rc.Model, seen, release}
		}
	})
	const version = "pogo-win/12"
	d.connectVersion(h, version)
	a, sid := computerSession(t, h)
	id := strings.Repeat("a", 32)
	route := "/api/computers/" + d.device + "/dive-display"
	pulse := func(n int, phase string, want int) {
		t.Helper()
		computerRead(t, h.do("POST", route, studioBody(map[string]any{"agent": a.ID, "display_id": id, "phase": phase, "sequence": n})), want, nil)
	}
	computerRead(t, h.do("POST", route, studioBody(map[string]any{"agent": a.ID, "display_id": id, "phase": "listening", "sequence": 1, "agent_text": "forged"})), 400, nil)
	pulse(1, "listening", 200)
	first := d.read("dive.display")
	if first.Phase != "listening" || first.AgentText != "" || first.UserText != "" {
		t.Fatal("bad idle display")
	}
	pulse(1, "speaking", 409)
	var sel struct{ Ticket string }
	computerRead(t, h.do("POST", "/api/sessions/"+sid+"/computer-selection", studioBody(map[string]any{
		"device": d.device, "visual": true, "control": true, "full_desktop": true, "display_id": id})), 200, &sel)
	computerPromptMessage(t, h, sid, sel.Ticket, 202, "看看当前窗口")
	manager := *d
	var open protocol.Message
	var user bool
	for !user || open.Type == "" {
		_, raw, err := manager.ws.Read(d.ctx)
		checkComputer(t, err)
		m, err := protocol.Decode(raw)
		checkComputer(t, err)
		switch m.Type {
		case "control.open":
			open = m
		case "dive.display":
			if m.Phase != "working" || m.UserText != "看看当前窗口" || m.Dialogue != first.Dialogue || m.AgentText != "" {
				t.Fatalf("bad goal %+v", m)
			}
			user = true
		default:
			t.Fatalf("unexpected %s", m.Type)
		}
	}
	d.channel(cu.ConnectPath, version, open.ID)
	q := d.read("lease.request")
	grant := computerReply(q, "lease.granted")
	grant.Window, grant.Capabilities, grant.TTLMS, grant.FullDesktop, grant.DesktopFusion = "screen", q.Capabilities, q.TTLMS, true, true
	d.send(grant)
	rtImageTTL(t, d, 1, "fresh", false, 10000, protocol.Node{Ref: "input", Role: "Edit", Name: "private-field", Actions: []string{"set_value"}})
	select {
	case <-seen:
	case <-time.After(3 * time.Second):
		t.Fatal("model did not start")
	}
	progress := (&liveLab{d, h, sid, sel.Ticket}).pulse()
	close(release)
	if progress.Draft == nil || progress.Draft.Run == "" || progress.Draft.Text != "已看到" {
		t.Fatalf("missing scoped preview %+v", progress)
	}
	d.send(computerReply(d.read("stop"), "stopped"))
	waitFor(t, 3*time.Second, func() bool { return !h.session(sid).Active() })
	pulse(2, "muted", 200)
	var answer bool
	for {
		m := manager.read("dive.display")
		if m.Dialogue != first.Dialogue || strings.Contains(m.AgentText, "private-field") {
			t.Fatal("wrong audience or leaked tool output")
		}
		if strings.Contains(m.AgentText, "测试窗口") {
			answer = true
		}
		if m.Phase == "muted" {
			break
		}
	}
	if !answer {
		t.Fatal("missing final assistant answer")
	}
	pulse(3, "off", 200)
	clear := manager.read("dive.display")
	if clear.Phase != "off" || clear.AgentText != "" || clear.UserText != "" {
		t.Fatal("expected immediate clear")
	}
	pulse(4, "listening", 409)
}

func TestDiveHistoryPreservesLinesAcrossHeartbeats(t *testing.T) {
	key := activityKey{"self", "win"}
	r := &diveDisplays{active: make(map[activityKey]*diveConversation)}
	d := &diveConversation{registry: r, key: key, history: true, wake: make(chan struct{}, 1), expires: time.Now().Add(time.Minute)}
	r.active[key] = d
	d.begin("one", "请打开应用")
	d.edit("one", "改成排第一的")
	text := strings.Repeat("段落。", 1100) + "\n\n经核对，已经打开。"
	d.reply("one", Event{Type: EvMessage, Role: "assistant", Content: []llm.Block{{Type: llm.BlockThinking, Text: "not for display"}, {Type: llm.BlockText, Text: text}}})
	d.end("one", false)
	d.begin("two", "请打开应用")
	d.notify()
	if len(d.pending) != 5 || d.pending[0].Role != "user" || d.pending[1].Text != "改成排第一的" || d.pending[4].Index != 4 || d.pending[0].Text != d.pending[4].Text {
		t.Fatalf("bad history length or order: %d", len(d.pending))
	}
	var joined string
	for i, e := range d.pending[2:4] {
		if e.Index != 3 || e.Role != "assistant" || e.Part != int64(i+1) || e.Last != (i == 1) || !utf8.ValidString(e.Text) || len(e.Text) > 8192 {
			t.Fatal("bad UTF-8 split")
		}
		joined += e.Text
	}
	if joined != text {
		t.Fatal("response was truncated or included private data")
	}
	legacy := &diveConversation{}
	legacy.appendLine("user", "do not send to v12")
	if len(legacy.pending) != 0 {
		t.Fatal("v12 history leak")
	}
}
