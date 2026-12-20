package web

import (
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	cu "github.com/yosukeno/pogo/computeruse"
	"github.com/yosukeno/pogo/computeruse/protocol"
	"github.com/yosukeno/pogo/config"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

func clarifiedSelection(device string) map[string]any {
	return map[string]any{
		"device": device, "control": true, "visual": true, "realtime": true, "continuous": true, "full_desktop": true,
		"desktop_fusion": true, "vision_model": "k3", "display_id": "demo", "reference_run": "prior", "clarified_click": true,
	}
}

func singleSelection(device string) map[string]any {
	body := clarifiedSelection(device)
	delete(body, "reference_run")
	delete(body, "clarified_click")
	body["single_click"] = true
	return body
}

func TestComputerSingleClickSelection(t *testing.T) {
	t.Setenv("KIMI_API_KEY", "test-only")
	d := newComputerLab(t)
	h, _ := newStudioHarness(t, nil, d.enable, enableRealtimeVision)
	d.connectVersion(h, "pogo-win/19")
	_, sid := computerSession(t, h)
	path := "/api/sessions/" + sid + "/computer-selection"
	for k, v := range map[string]any{"apps": []string{"other"}, "snapshot_only": true, "desktop_overview": true,
		"reference_run": "prior", "clarified_click": true, "visual": false, "control": false, "realtime": false, "continuous": false, "desktop_fusion": false, "full_desktop": false} {
		bad := singleSelection(d.device)
		bad[k] = v
		computerRead(t, h.do("POST", path, studioBody(bad)), 403, nil)
	}
}

func TestComputerClarifiedClickSelection(t *testing.T) {
	t.Setenv("KIMI_API_KEY", "test-only")
	d := newComputerLab(t)
	h, _ := newStudioHarness(t, nil, d.enable, enableRealtimeVision)
	d.connectVersion(h, "pogo-win/19")
	_, sid := computerSession(t, h)
	path := "/api/sessions/" + sid + "/computer-selection"
	body := clarifiedSelection(d.device)
	for _, key := range []string{"control", "visual", "full_desktop", "realtime", "continuous", "desktop_fusion"} {
		bad := maps.Clone(body)
		delete(bad, key)
		computerRead(t, h.do("POST", path, studioBody(bad)), 403, nil)
	}
	for k, v := range map[string]any{"apps": []string{"other"}, "snapshot_only": true, "desktop_overview": true} {
		bad := maps.Clone(body)
		bad[k] = v
		computerRead(t, h.do("POST", path, studioBody(bad)), 403, nil)
	}
	// No known prior direct request in this session.
	computerRead(t, h.do("POST", path, studioBody(body)), 409, nil)
	// An old reference can retire between selection and redemption.
	sess := h.session(sid)
	route := modelRoute(sess.Model())
	sess.mu.Lock()
	sess.diveReference = &diveReference{run: "prior", device: d.device, display: "demo", route: route, vision: "k3", goal: "点一下目标", until: time.Now().Add(time.Minute), click: true}
	sess.mu.Unlock()
	var sel struct{ Ticket string }
	computerRead(t, h.do("POST", path, studioBody(body)), 200, &sel)
	sess.mu.Lock()
	sess.diveReference = nil
	sess.mu.Unlock()
	computerPromptMessage(t, h, sid, sel.Ticket, 403, "是左下角的图标")
}

// Run a new selection through the real server, gateway and agent. The model
// and computer are simulated. The client expects no packets beyond the
// listed observations, optional click, and stop.
func TestComputerClarifiedClick(t *testing.T) {
	for _, outcome := range []string{"ambiguous", "verified", "not_executed", "second_click", "pause_in_flight", "stop", "legacy", "needs_target", "failed", "ambiguous_prior"} {
		t.Run(outcome, func(t *testing.T) {
			initial := outcome == "legacy" || outcome == "needs_target" || outcome == "failed" || outcome == "ambiguous_prior"
			t.Setenv("KIMI_API_KEY", "test-only")
			d := newComputerLab(t)
			model := &sceneRig{t: t, actor: make(chan []llm.Message, 2), release: make(chan llm.Response, 2)}
			capture := &studioCapture{}
			h := newHarness(t, nil, d.enable, enableRealtimeVision, func(c *Config) {
				c.NewClient = func(config.Resolved, func(llm.RetryInfo)) llm.Client {
					return &studioClient{cap: capture, next: model}
				}
			})
			const version = "pogo-win/19"
			const goal = "点一下目标看看文件夹"
			const position = "不是不是，是左下角搜索框右边的图标"
			d.connectVersion(h, version)
			_, sid := computerSession(t, h)
			sess := h.session(sid)
			body, prompt := singleSelection(d.device), goal
			if !initial {
				route := modelRoute(sess.Model())
				sess.mu.Lock()
				sess.diveReference = &diveReference{run: "prior", device: d.device, display: "demo", route: route, vision: "k3", goal: goal, until: time.Now().Add(time.Minute), click: true}
				sess.mu.Unlock()
				body, prompt = clarifiedSelection(d.device), position
			}
			var sel struct{ Ticket string }
			computerRead(t, h.do("POST", "/api/sessions/"+sid+"/computer-selection", studioBody(body)), 200, &sel)
			sess.mu.Lock()
			task := sess.pendingComputer
			sess.mu.Unlock()
			computerPromptMessage(t, h, sid, sel.Ticket, 202, prompt)
			d.channel(cu.ConnectPath, version, d.read("control.open").ID)
			q := d.read("lease.request")
			if !slices.Equal(q.Capabilities, []string{"tree", "image", "point"}) || q.CloseVisible || q.WindowAction != "" || q.Mode != "realtime" || !q.FullDesktop {
				t.Fatalf("wrong gesture scope %+v", q.Capabilities)
			}
			grant := computerReply(q, "lease.granted")
			grant.Window, grant.Capabilities, grant.TTLMS, grant.FullDesktop, grant.DesktopFusion = "window", q.Capabilities, q.TTLMS, true, true
			d.send(grant)
			show := func(seq int64) string {
				id := protocol.NewID()
				rtFrame(t, d, seq, id, protocol.Node{Ref: "surface", Role: "Text", Name: "Desktop · Fixture"})
				return id
			}
			frame := func() string {
				msgs := receiveScene(t, model.actor)
				if len(msgs) != 1 || !strings.Contains(msgs[0].Text(), goal) || !strings.Contains(msgs[0].Text(), prompt) {
					t.Fatal("missing original goal or corrected location")
				}
				for _, block := range msgs[0].Content {
					if block.Type == llm.BlockImage && block.DataURL != "" {
						return block.DataURL
					}
				}
				t.Fatal("missing fresh frame")
				return ""
			}
			id := show(1)
			first := frame()
			st := task.ComputerState()
			if !st.OneClick() || st.SingleClick != initial || st.ClarifiedClick == initial || !slices.Equal(st.Operations, []string{"click"}) || !slices.Equal(st.Actions, []string{"finish", "act"}) || st.Initial != nil {
				t.Fatalf("wrong initial controls %s %v %v", st.Phase, st.Actions, st.Operations)
			}
			for _, bad := range []string{
				`{"action":"act","op":{"kind":"double_click","x":4,"y":3}}`,
				`{"action":"act","op":{"kind":"press","key":"enter"}}`,
				`{"action":"act","op":{"kind":"click","x":4,"y":3},"then":[{"kind":"click","ref":"a"}]}`,
				`{"action":"watch"}`,
			} {
				if _, err := tools.ValidateComputerCommand([]byte(bad), st); err == nil {
					t.Fatalf("unexpected authorization %s", bad)
				}
			}
			const click = `{"action":"act","op":{"kind":"click","x":4,"y":3}}`
			want := []int{1}
			expected := "needs_target"
			if outcome == "stop" {
				d.presence(h, sid, sel.Ticket, "stop")
			} else if outcome == "ambiguous" || outcome == "ambiguous_prior" {
				model.release <- toolTurn("computer", `{"action":"finish","text":"有两个图标，请告诉我是哪一个？","outcome":"needs_target"}`)
			} else {
				model.release <- toolTurn("computer", click)
				op := d.read("act")
				if op.Op.Kind != "click" || op.Observation != id || op.Op.X != 4 || op.Op.Y != 3 {
					t.Fatal("click not bound to first fresh observation")
				}
				d.send(computerReply(op, "accepted"))
				x := &liveLab{d, h, sid, sel.Ticket}
				if outcome == "pause_in_flight" {
					x.command(1, "pause", "", 200)
				}
				result := computerReply(op, "result")
				result.Status, result.Evidence = "verified", "ui_state"
				if outcome == "not_executed" {
					result.Status, result.Evidence = "not_executed", ""
				}
				d.send(result)
				if outcome == "pause_in_flight" {
					x.ack("pause")
					x.wait("paused", 3)
					x.command(3, "resume", "", 200)
					x.ack("resume")
				}
				show(2)
				if frame() == first {
					t.Fatal("reused pre-click pixels")
				}
				st = task.ComputerState()
				if st.Phase != "result" || !slices.Equal(st.Actions, []string{"finish"}) || len(st.Operations) != 0 || st.Initial != nil {
					t.Fatalf("click rearmed %s %v %v", st.Phase, st.Actions, st.Operations)
				}
				switch outcome {
				case "second_click":
					model.release <- toolTurn("computer", click)
				case "legacy":
					model.release <- textTurn("我已经全部处理好了。")
				default:
					expected = "completed"
					if outcome == "needs_target" || outcome == "failed" {
						expected = outcome
					}
					model.release <- textTurn(`{"action":"finish","text":"已核对当前画面。","outcome":"` + expected + `"}`)
					if outcome == "not_executed" {
						expected = "failed"
					}
				}
				want = append(want, 0)
			}
			d.send(computerReply(d.read("stop"), "stopped"))
			waitFor(t, 3*time.Second, func() bool { return !sess.Active() })
			if outcome != "stop" && outcome != "second_click" {
				task.mu.Lock()
				status := task.clickOutcomeLocked()
				task.mu.Unlock()
				if status != expected {
					t.Fatalf("outcome %q, expected %q", status, expected)
				}
				if strings.Contains(studioBody(sess.Hub().Snapshot()), "action\":\"finish") {
					t.Fatal("machine envelope in public message")
				}
			}
			_, counts, _, _ := capture.snapshot()
			if !slices.Equal(counts, want) {
				t.Fatalf("decision tools: %v want %v", counts, want)
			}
		})
	}
}
