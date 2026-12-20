package web

import (
	"bufio"
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	cu "github.com/yosukeno/pogo/computeruse"
	"github.com/yosukeno/pogo/computeruse/protocol"
	rt "github.com/yosukeno/pogo/computeruse/realtime"
	"github.com/yosukeno/pogo/config"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/session"
)

type diveQuestionLab struct {
	t         *testing.T
	desktop   chan struct{}
	proceed   chan struct{}
	queries   chan string
	finish    chan struct{}
	cancelled chan struct{}
}

func (*diveQuestionLab) Model() string { return "k3" }
func (l *diveQuestionLab) Stream(ctx context.Context, system string, messages []llm.Message, tools []llm.ToolSchema, emit func(llm.Delta)) (llm.Response, error) {
	if system != diveQuestionSystem {
		select {
		case l.desktop <- struct{}{}:
		case <-ctx.Done():
			return llm.Response{}, ctx.Err()
		}
		select {
		case <-l.proceed:
		case <-ctx.Done():
			return llm.Response{}, ctx.Err()
		}
		return toolTurn("computer", `{"action":"finish","text":"private desktop reply"}`), nil
	}
	if !llm.IsPrivateComputer(ctx) || len(messages) != 1 || len(messages[0].Content) != 1 || len(tools) != 0 {
		l.t.Error("incorrect Dive request scope")
		return llm.Response{}, context.Canceled
	}
	l.queries <- messages[0].Text()
	if emit != nil {
		emit(llm.Delta{Kind: llm.DeltaThinking, Text: "hidden"})
		emit(llm.Delta{Kind: llm.DeltaToolCallArgs, Text: "hidden"})
		emit(llm.Delta{Kind: llm.DeltaText, Text: "first"})
	}
	select {
	case <-l.finish:
	case <-ctx.Done():
		close(l.cancelled)
		return llm.Response{}, ctx.Err()
	}
	if emit != nil {
		emit(llm.Delta{Kind: llm.DeltaText, Text: " second"})
	}
	return textTurn("first second"), nil
}
func (l *diveQuestionLab) question(h *harness, sid string) *http.Response {
	ctx, cancel := context.WithTimeout(l.t.Context(), 6*time.Second)
	l.t.Cleanup(cancel)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, h.srv.URL+"/api/sessions/"+sid+"/side-question", strings.NewReader(`{"dive":true,"question":"How is it going?","earlier":[{"question":"last question","answer":"earlier answer"}]}`))
	checkComputer(l.t, err)
	req.Header.Set("Authorization", "Bearer "+h.token)
	req.Header.Set("Accept", "text/event-stream")
	resp, err := h.srv.Client().Do(req)
	checkComputer(l.t, err)
	l.t.Cleanup(func() { resp.Body.Close() })
	if resp.StatusCode != http.StatusOK {
		l.t.Fatal("unexpected side status", resp.StatusCode)
	}
	return resp
}

func TestDiveQuestionDuringDesktopRun(t *testing.T) {
	d := newComputerLab(t)
	rig := &diveQuestionLab{t, make(chan struct{}, 1), make(chan struct{}), make(chan string, 3), make(chan struct{}), make(chan struct{})}
	h := newHarness(t, nil, d.enable, enableRealtimeVision, func(c *Config) {
		c.NewClient = func(cfg config.Resolved, _ func(llm.RetryInfo)) llm.Client { return rig }
	})
	const version = "pogo-win/12"
	d.connectVersion(h, version)
	_, sid := computerSession(t, h)
	a := admitComputer(t, h, sid, "查看这台电脑的完整桌面")
	if a.Computer == nil || !a.Computer.FullDesktop {
		t.Fatal("no desktop task")
	}
	x := &liveLab{d, h, sid, a.Computer.Ticket}
	open := d.read("control.open")
	d.channel(cu.ConnectPath, version, open.ID)
	req := d.read("lease.request")
	grant := computerReply(req, "lease.granted")
	grant.Window, grant.Capabilities, grant.TTLMS, grant.FullDesktop, grant.DesktopFusion = "screen", req.Capabilities, req.TTLMS, true, true
	d.send(grant)
	rtImageTTL(t, d, 1, "fresh", false, 10000, protocol.Node{Ref: "surface", Role: "Text", Name: "private-field", Actions: []string{}})
	select {
	case <-rig.desktop:
	case <-time.After(3 * time.Second):
		t.Fatal("desktop request did not start", x.pulse(), h.session(sid).Hub().Snapshot().Run)
	}

	// A cancelled question releases only the narration slot.
	before := x.pulse()
	r := rig.question(h, sid)
	incoming := <-rig.queries
	for _, want := range []string{`"state":"active"`, `"observations":1`, "查看这台电脑的完整桌面", "earlier answer", "How is it going?"} {
		if !strings.Contains(incoming, want) {
			t.Errorf("question missing %q in %s", want, incoming)
		}
	}
	if strings.Contains(incoming, "private-") || strings.Contains(incoming, x.ticket) {
		t.Fatal("desktop data leaked")
	}
	r.Body.Close()
	select {
	case <-rig.cancelled:
	case <-time.After(2 * time.Second):
		t.Fatal("side stream did not cancel")
	}
	sess := h.session(sid)
	waitFor(t, time.Second, func() bool { sess.mu.Lock(); defer sess.mu.Unlock(); return !sess.side.busy })
	// The second answer starts while the desktop call is waiting. The desktop
	// task then finishes without waiting for the remainder of the answer.
	r = rig.question(h, sid)
	<-rig.queries
	reader := bufio.NewReader(r.Body)
	line, err := reader.ReadString('\n')
	checkComputer(t, err)
	if line != "event: delta\n" {
		t.Fatal("missing text delta", line)
	}
	line, err = reader.ReadString('\n')
	checkComputer(t, err)
	if !strings.Contains(line, `"text":"first"`) {
		t.Fatal("non-text delta", line)
	}
	if during := x.pulse(); during.State != "active" || during.Revision != before.Revision || during.Edits != before.Edits {
		t.Fatal("question paused or changed control")
	}
	close(rig.proceed)
	d.send(computerReply(d.read("stop"), "stopped"))
	waitFor(t, 3*time.Second, func() bool { return !sess.Active() })
	close(rig.finish)
	data, err := io.ReadAll(reader)
	checkComputer(t, err)
	if !strings.Contains(string(data), `"running":true`) || !strings.Contains(string(data), "event: done") || strings.Contains(string(data), "hidden") {
		t.Fatalf("unexpected side result %s", data)
	}
	if strings.Contains(studioBody(sess.Hub().Snapshot()), "How is it going?") {
		t.Fatal("question entered execution session")
	}
	after := h.ask(sid, `{"dive":true,"question":"What about now?"}`, 200)
	if after.Running {
		t.Fatal("completed worker reported as active")
	}
	if last := <-rig.queries; !strings.Contains(last, `"state":"idle"`) || !strings.Contains(last, `"observations":1`) ||
		strings.Contains(last, "private desktop reply") || strings.Contains(last, "ended") {
		t.Fatalf("invalid handoff: %s", last)
	}
	h.ask(sid, `{"dive":true,"question":"不是不是，是左下角的搜索框右边的一个文件夹。" }`, 200)
	if last := <-rig.queries; strings.Contains(last, "<progress>") || strings.Contains(last, "查看这台电脑的完整桌面") ||
		strings.Contains(last, "private desktop reply") || !strings.Contains(last, "搜索框右边") {
		t.Fatalf("a target correction got a stale desktop status: %s", last)
	}
}

func TestDiveQuestionContinuity(t *testing.T) {
	latest := diveQuestionSnapshot{State: "ended", Goal: "检查桌面上的文件", Correction: "点第二个", Actions: 1, Observations: 3}
	for _, q := range []string{"你刚才做了什么？", "刚才点了几次？", "现在到哪一步了", "完成了吗", "用了多久？", "How is it going?", "What about now?", "Status?"} {
		report := latest.forQuestion(q)
		if !strings.Contains(report, `"state":"idle"`) || !strings.Contains(report, latest.Correction) || !strings.Contains(report, `"actions":1`) {
			t.Errorf("no recent status for %q: %s", q, report)
		}
	}
	for _, q := range []string{"是右侧第二个", "不是那个，右边的", "你在吗？", "解释一下进度条的原理", "三加五等于几？", "What is a folder?"} {
		if report := latest.forQuestion(q); report != "" {
			t.Errorf("unrelated task metadata sent with %q: %s", q, report)
		}
	}
	if latest.State != "ended" || (diveQuestionSnapshot{State: "idle"}).forQuestion("刚才做了什么？") != "" {
		t.Error("changed the lifecycle or fabricated progress without a recent operation")
	}
	// Release can precede run_end, especially if speech is still streaming.
	task := &computerTask{realtime: rt.New(), vision: computerVision{fullDesktop: true}, state: "stopping", prompt: latest.Goal}
	task.realtime.Close()
	s := &Session{active: &activeRun{computer: task}}
	task.route = modelRoute(s.cfg)
	snapshot := s.diveQuestionLocked()
	if snapshot.State != "ended" || snapshot.forQuestion("我说的是右边的") != "" || strings.Contains(snapshot.forQuestion("刚才做了什么？"), "ended") {
		t.Error("desktop release treated as a conversation ending")
	}
}

func TestDiveQuestionPartialTiming(t *testing.T) {
	h := &Hub{run: RunInfo{EndReason: "completed"}, msgs: []Message{{
		Role: string(llm.RoleUser), RunID: "one", TS: nowMS(), Origin: llm.OriginPerson,
		Content: llm.UserText("查看窗口").Content, DiveTiming: &session.DiveTiming{RunID: "one", Partial: true},
	}}}
	if report := h.lastDiveQuestion().forQuestion("操作了几次？"); report != "" {
		t.Fatalf("partial timing presented as final counts: %s", report)
	}
}

func TestDiveQuestionPaused(t *testing.T) {
	task := &computerTask{realtime: rt.New(), vision: computerVision{fullDesktop: true}, state: "active", ctx: t.Context(), live: computerLive{phase: "paused", lastAction: "verified"}}
	task.realtime.Pause()
	task.driver.edits = []string{"replace second step"}
	task.data = "private"
	s := &Session{active: &activeRun{computer: task}}
	task.route = modelRoute(s.cfg)
	before := task.realtime.Epoch()
	snap := s.diveQuestionLocked()
	if snap.State != "paused" || snap.Correction != "replace second step" || snap.Receipt != "verified" || strings.Contains(snap.report(), "private") || before != task.realtime.Epoch() {
		t.Fatal(snap)
	}
}

func TestDiveQuestionOwnerOnly(t *testing.T) {
	d := newComputerLab(t)
	mu := newMultiuserHarness(t, scriptedTurns(textTurn("side")), d.enable)
	as := func(token string) *harness { return &harness{t: t, token: token, mgr: mu.mgr, srv: mu.srv} }
	alice, bob := as(aliceToken), as(bobToken)
	agent, sid := computerSession(t, alice)
	other := startStudioConversation(t, bob, agent.ID)
	const body = `{"dive":true,"question":"question"}`
	bob.ask(sid, body, 404)
	bob.ask(other, body, 404)
	if got := alice.ask(sid, body, 200); got.Answer != "side" || got.Running {
		t.Fatal("empty-session question", got)
	}
}

func TestDiveQuestionStrictThinking(t *testing.T) {
	d := newComputerLab(t)
	rig := &diveQuestionLab{t, make(chan struct{}, 1), make(chan struct{}), make(chan string, 3), make(chan struct{}), make(chan struct{})}
	close(rig.finish)
	observed := make(chan config.Resolved, 2)
	h := newHarness(t, nil, d.enable, enableRealtimeVision, func(c *Config) {
		c.NewClient = func(cfg config.Resolved, _ func(llm.RetryInfo)) llm.Client {
			if cfg.ExtraBody["enable_thinking"] == false {
				observed <- cfg
			}
			return rig
		}
	})
	_, sid := computerSession(t, h)
	const body = `{"dive":true,"question":"三加五等于几","vision_disable_thinking_via":"enable_thinking"}`
	// The fixture's K3 profile pins reasoning. Preserve that policy, then
	// emulate a provider without a catalog-level reasoning requirement.
	h.ask(sid, body, 400)
	sess := h.session(sid)
	sess.mu.Lock()
	sess.cfg.ExtraBody = nil
	sess.mu.Unlock()
	if v := h.ask(sid, body, 200); v.Answer == "" {
		t.Fatal("no side reply")
	}
	select {
	case cfg := <-observed:
		for _, name := range cfg.OptionalBody {
			if name == "enable_thinking" {
				t.Fatal("strict field optional")
			}
		}
	default:
		t.Fatal("missing explicit setting")
	}
	h.ask(sid, `{"dive":true,"question":"Hello","vision_disable_thinking_via":"custom"}`, 400)
	h.ask(sid, `{"question":"Hello","vision_disable_thinking_via":"enable_thinking"}`, 400)
}
