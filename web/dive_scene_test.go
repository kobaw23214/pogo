package web

import (
	"context"
	"image"
	"image/color"
	"image/draw"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	cu "github.com/yosukeno/pogo/computeruse"
	"github.com/yosukeno/pogo/computeruse/protocol"
	"github.com/yosukeno/pogo/config"
	"github.com/yosukeno/pogo/llm"
)

// The fixture drives the real selection, observation, actor and HTTP path.
// A model stays in flight on the actor while a second model call answers.
type sceneRig struct {
	t        *testing.T
	actor    chan []llm.Message
	observer chan []llm.Message
	release  chan llm.Response
	answer   chan llm.Response
}

func (*sceneRig) Model() string { return "k3" }
func (l *sceneRig) Stream(ctx context.Context, system string, msgs []llm.Message, tools []llm.ToolSchema, emit func(llm.Delta)) (llm.Response, error) {
	target, gate := l.actor, l.release
	if system == diveViewSystem {
		target, gate = l.observer, l.answer
		if !llm.IsPrivateComputer(ctx) || len(tools) != 0 || len(msgs) != 1 || emit != nil {
			l.t.Error("unexpected narration capabilities")
		}
	}
	select {
	case target <- msgs:
	case <-ctx.Done():
		return llm.Response{}, ctx.Err()
	}
	select {
	case out := <-gate:
		return out, nil
	case <-ctx.Done():
		return llm.Response{}, ctx.Err()
	}
}

func setupSceneRig(t *testing.T) (*liveLab, *sceneRig) {
	t.Helper()
	return setupSceneRoute(t, false)
}

type sceneClient struct {
	*sceneRig
	id string
}

func (c sceneClient) Model() string { return c.id }
func setupSceneRoute(t *testing.T, separate bool) (*liveLab, *sceneRig) {
	t.Helper()
	return setupSceneVersion(t, separate, desktopVersion, "点击目标并观察变化")
}

func setupSceneVersion(t *testing.T, separate bool, version, goal string) (*liveLab, *sceneRig) {
	t.Helper()
	t.Setenv("KIMI_API_KEY", "test-only")
	d := newComputerLab(t)
	l := &sceneRig{t, make(chan []llm.Message, 3), make(chan []llm.Message, 3), make(chan llm.Response, 4), make(chan llm.Response, 4)}
	model := "k3"
	if separate {
		model = "vision"
		t.Setenv("ZHIPU_API_KEY", "test-only")
	}
	h := newHarness(t, nil, d.enable, enableRealtimeVision, func(c *Config) {
		if separate {
			yes, no := true, false
			config.SetCatalogForTest([]config.Model{
				{ID: "k3", Provider: "kimi", Vision: &no, ContextWindow: 200000},
				{ID: "vision", Provider: "zhipu", Vision: &yes, ContextWindow: 200000},
			})
		}
		c.NewClient = func(cfg config.Resolved, _ func(llm.RetryInfo)) llm.Client { return sceneClient{l, cfg.Model} }
	})
	d.connectVersion(h, version)
	var sid string
	if separate {
		a := postStudioAgent(t, h, studioAgentCapsBody("Shared view", "ready", map[string]any{"tools": []string{"computer"}, "models": []string{"k3", "vision"}}), 201)
		sid = startStudioConversation(t, h, a.ID)
	} else {
		_, sid = computerSession(t, h)
	}
	var sel struct{ Ticket string }
	computerRead(t, h.do("POST", "/api/sessions/"+sid+"/computer-selection", studioBody(map[string]any{"device": d.device, "control": true, "visual": true, "full_desktop": true, "vision_model": model})), 200, &sel)
	computerPromptMessage(t, h, sid, sel.Ticket, 202, goal)
	d.channel(cu.ConnectPath, version, d.read("control.open").ID)
	q := d.read("lease.request")
	grant := computerReply(q, "lease.granted")
	grant.Window, grant.Capabilities, grant.TTLMS, grant.FullDesktop, grant.DesktopFusion = "screen", q.Capabilities, q.TTLMS, true, true
	d.send(grant)
	return &liveLab{d, h, sid, sel.Ticket}, l
}

func scenePixels(t *testing.T, x *liveLab, seq int64) protocol.Message {
	t.Helper()
	frame := image.NewRGBA(image.Rect(0, 0, 800, 450))
	draw.Draw(frame, frame.Bounds(), image.White, image.Point{}, draw.Src)
	if seq > 1 {
		draw.Draw(frame, image.Rect(336, 240, 444, 310), image.NewUniform(color.RGBA{R: 120, A: 255}), image.Point{}, draw.Src)
	}
	_, nodes, _ := perceptionFixture()
	return rtPixels(t, x.computerLab, seq, "sample"+string(rune('a'+seq)), false, 10000, frame, nodes...)
}
func receiveScene(t *testing.T, c <-chan []llm.Message) []llm.Message {
	t.Helper()
	select {
	case msgs := <-c:
		return msgs
	case <-time.After(3 * time.Second):
		t.Fatal("no scene in model request")
		return nil
	}
}

const sceneBody = `{"dive":true,"desktop_view":true,"question":"状态栏显示多少项？","earlier":[{"question":"private-earlier","answer":"private-earlier"}]}`

func sceneAsk(t *testing.T, x *liveLab, body string, tickets ...string) (int, string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "POST", x.h.srv.URL+"/api/sessions/"+x.sid+"/side-question", strings.NewReader(body))
	checkComputer(t, err)
	req.Header.Set("Authorization", "Bearer "+x.h.token)
	req.Header.Set("Accept", "text/event-stream")
	for _, ticket := range tickets {
		req.Header.Add("X-Pogo-Computer", ticket)
	}
	resp, err := x.h.srv.Client().Do(req)
	if err != nil {
		t.Error(err)
		return 0, ""
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Error(err)
	}
	return resp.StatusCode, string(data)
}

func TestDiveSharedObservation(t *testing.T) {
	x, l := setupSceneRig(t)
	scenePixels(t, x, 1)
	receiveScene(t, l.actor)
	l.release <- toolTurn("computer", `{"action":"act","op":{"kind":"click","x":10,"y":20}}`)
	op := x.read("act")
	x.send(computerReply(op, "accepted"))
	r := computerReply(op, "result")
	r.Status, r.Evidence = "verified", "ui_state"
	x.send(r)
	scenePixels(t, x, 2)
	main := receiveScene(t, l.actor)
	if !strings.Contains(main[0].Text(), "Change overlaps Button") || !strings.Contains(main[0].Text(), "status bar: 48 items") {
		t.Fatal("actor missing post-action ground truth", main[0].Text())
	}
	before := x.pulse()
	for _, bad := range []struct {
		body    string
		tickets []string
	}{
		{sceneBody, nil}, {sceneBody, []string{x.ticket, x.ticket}}, {sceneBody, []string{"invalid"}},
		{`{"dive":true,"classify_dive":true,"desktop_view":true,"question":"bye"}`, []string{x.ticket}},
		{`{"desktop_view":true,"question":"test"}`, []string{x.ticket}},
		{`{"dive":true,"question":"test"}`, []string{x.ticket}},
	} {
		if code, _ := sceneAsk(t, x, bad.body, bad.tickets...); code < 400 {
			t.Fatal("unexpected grant", code)
		}
	}
	l.answer <- textTurn("状态栏显示 40 个项目。")
	code, data := sceneAsk(t, x, sceneBody, x.ticket)
	if code != 200 || !strings.Contains(data, "event: done") || !strings.Contains(data, "48 个项目") || strings.Contains(data, "40 个项目") {
		t.Fatal(code, data)
	}
	msgs := receiveScene(t, l.observer)
	seen := msgs[0].Text()
	for _, s := range []string{`"status_items":"48"`, `"overlaps_change":true`, "结果", "Same frame, 2x", "状态栏显示多少项"} {
		if !strings.Contains(seen, s) {
			t.Errorf("missing %q in %s", s, seen)
		}
	}
	for _, s := range []string{"private-", x.ticket, "点击目标", "invoke", "samplec", "image/png"} {
		if strings.Contains(seen, s) {
			t.Error("shared private state", s)
		}
	}
	blocks := msgs[0].Content
	if len(blocks) != 4 || blocks[1].Type != llm.BlockImage || blocks[1].ImageRef != "" || blocks[3].ImageRef != "" || blocks[3].ImageW >= blocks[1].ImageW {
		t.Fatal("incorrect observation or detail")
	}
	if after := x.pulse(); after.Revision != before.Revision || after.Realtime.Observations != 2 || after.Realtime.Captures != 2 || after.Realtime.Actions != 1 || after.Realtime.Samples != before.Realtime.Samples {
		t.Fatal("side question consumed an observation, action or sample", after)
	}
	l.release <- toolTurn("computer", `{"action":"finish","text":"操作完成"}`)
	x.send(computerReply(x.read("stop"), "stopped"))
	sess := x.h.session(x.sid)
	waitFor(t, 3*time.Second, func() bool { return !sess.Active() })
	if code, _ := sceneAsk(t, x, sceneBody, x.ticket); code < 400 {
		t.Fatal("stale ticket")
	}
	raw, err := os.ReadFile(sess.store.Path())
	checkComputer(t, err)
	for _, s := range []string{"private-", "status_items", "data:image/", "48 个项目", "状态栏显示多少项"} {
		if strings.Contains(string(raw), s) {
			t.Error("private visual aside persisted", s)
		}
	}
}

func TestDiveSharedObservationRevocation(t *testing.T) {
	for _, reason := range []string{"switch", "pause", "stop", "next"} {
		t.Run(reason, func(t *testing.T) {
			x, l := setupSceneRig(t)
			q := scenePixels(t, x, 1)
			receiveScene(t, l.actor)
			result := make(chan bool, 1)
			go func() {
				code, data := sceneAsk(t, x, sceneBody, x.ticket)
				result <- code == 409 && strings.Contains(data, "desktop_view_unavailable") && !strings.Contains(data, "delta")
			}()
			receiveScene(t, l.observer)
			switch reason {
			case "switch":
				changedView(x.computerLab, q, 2)
			case "pause":
				pausing := x.command(x.pulse().Revision, "pause", "", 200)
				ack := x.read("lease.control")
				reply := computerReply(ack, "lease.controlled")
				reply.Mode, reply.Window = ack.Mode, ack.Window
				x.send(reply)
				x.wait("paused", pausing.Revision+1)
			case "stop":
				x.presence(x.h, x.sid, x.ticket, "stop")
			case "next":
				l.release <- toolTurn("computer", `{"action":"observe"}`)
			}
			select {
			case ok := <-result:
				if !ok {
					t.Fatal("stale visual reply escaped")
				}
			case <-time.After(2 * time.Second):
				t.Fatal("visual question survived invalidation")
			}
			if reason == "next" || reason == "switch" {
				scenePixels(t, x, 3)
				main := receiveScene(t, l.actor)
				if reason == "switch" && (strings.Contains(main[0].Text(), "Previous image") || x.pulse().Realtime.Invalidated == 0) {
					t.Fatal("actor kept a cross-window observation")
				}
			}
			if reason != "stop" {
				x.presence(x.h, x.sid, x.ticket, "stop")
			}
			x.send(computerReply(x.read("stop"), "stopped"))
			waitFor(t, 3*time.Second, func() bool { return !x.h.session(x.sid).Active() })
		})
	}
}

func TestDiveSharedObservationWait(t *testing.T) {
	x, l := setupSceneRig(t)
	sess := x.h.session(x.sid)
	sess.mu.Lock()
	task := sess.active.computer
	sess.mu.Unlock()
	result := make(chan bool, 1)
	go func() {
		code, data := sceneAsk(t, x, sceneBody, x.ticket)
		result <- code == 200 && strings.Contains(data, "48 个项目")
	}()
	waitFor(t, time.Second, func() bool { task.mu.Lock(); defer task.mu.Unlock(); return task.vision.sceneReady != nil })
	scenePixels(t, x, 1)
	receiveScene(t, l.actor)
	receiveScene(t, l.observer)
	l.answer <- textTurn("48 个项目")
	if !<-result {
		t.Fatal("failed to use the first fresh observation")
	}
	// A valid but old frame may not be loaned out.
	task.mu.Lock()
	task.vision.scene.at = time.Now().Add(-diveFrameMaxAge)
	task.mu.Unlock()
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if _, _, err := task.borrowScene(ctx); err == nil {
		t.Fatal("old view re-used")
	}
	if x.pulse().Realtime.Captures != 1 {
		t.Fatal("extra capture")
	}
	l.release <- toolTurn("computer", `{"action":"finish","text":"已核对"}`)
	x.send(computerReply(x.read("stop"), "stopped"))
	waitFor(t, 3*time.Second, func() bool { return !sess.Active() })
}

func TestDiveSharedObservationVisionRoute(t *testing.T) {
	x, l := setupSceneRoute(t, true)
	scenePixels(t, x, 1)
	receiveScene(t, l.actor)
	l.answer <- textTurn("窗口中有结果。")
	code, data := sceneAsk(t, x, sceneBody, x.ticket)
	if code != 200 || !strings.Contains(data, `"model":"vision"`) || strings.Contains(data, "private-earlier") {
		t.Fatal(code, data)
	}
	receiveScene(t, l.observer)
	l.answer <- toolTurn("computer", `{"action":"act","op":{"kind":"click","x":10,"y":20}}`)
	if code, body := sceneAsk(t, x, sceneBody, x.ticket); code < 400 || strings.Contains(body, "click") {
		t.Fatal("side call was not dropped", code, body)
	}
	if x.pulse().Realtime.Actions != 0 {
		t.Fatal("read-only route acted")
	}
	l.release <- toolTurn("computer", `{"action":"finish","text":"已完成"}`)
	x.send(computerReply(x.read("stop"), "stopped"))
	waitFor(t, 3*time.Second, func() bool { return !x.h.session(x.sid).Active() })
}
