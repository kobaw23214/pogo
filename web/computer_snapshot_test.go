package web

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	cu "github.com/yosukeno/pogo/computeruse"
	"github.com/yosukeno/pogo/computeruse/protocol"
	rt "github.com/yosukeno/pogo/computeruse/realtime"
	"github.com/yosukeno/pogo/config"
	"github.com/yosukeno/pogo/llm"
)

func TestComputerSnapshotOnlyUnstableSample(t *testing.T) {
	task := &computerTask{
		ctx: context.Background(), expires: time.Now().Add(time.Minute), snapshotOnly: true,
		realtime: rt.New(), driver: computerDriver{enabled: true}, vision: computerVision{fullDesktop: true},
	}
	if !task.realtime.ReviewSample(1) {
		t.Fatal("failed to prepare an unstable sample")
	}
	state := task.ComputerState()
	if !state.SnapshotOnly || state.Initial != nil || state.Phase != "ended" || state.Reason != "STALE_OBSERVATION" {
		t.Fatal("an unstable fallback cannot answer a confirmation", state)
	}
}

func TestComputerSnapshotOnlySelection(t *testing.T) {
	t.Setenv("KIMI_API_KEY", "test-only")
	d := newComputerLab(t)
	h, _ := newStudioHarness(t, nil, d.enable, enableRealtimeVision)
	d.connectVersion(h, "pogo-win/16")
	a, sid := computerSession(t, h)
	path := "/api/sessions/" + sid + "/computer-selection"
	for _, bad := range []map[string]any{
		{"visual": true}, // Even if the picker could infer the whole screen.
		{"visual": true, "full_desktop": false},
		{"visual": false, "full_desktop": true},
		{"visual": true, "full_desktop": true, "control": true},
		{"visual": true, "full_desktop": true, "desktop_overview": true},
		{"visual": true, "full_desktop": true, "apps": []string{"window"}},
	} {
		bad["snapshot_only"], bad["device"] = true, d.device
		computerRead(t, h.do("POST", path, studioBody(bad)), 403, nil)
	}
	id := strings.Repeat("a", 32)
	display := "/api/computers/" + d.device + "/dive-display"
	computerRead(t, h.do("POST", display, studioBody(displayPulse{ID: id, Agent: a.ID, Sequence: 1, Phase: "listening"})), 200, nil)
	d.read("dive.display")
	for _, tc := range []struct {
		snapshot bool
		display  string
		bound    bool
	}{
		{false, id, false}, // An ordinary read-only session may still watch.
		{true, strings.Repeat("b", 32), false},
		{true, id, true},
	} {
		var sel struct{ Ticket string }
		computerRead(t, h.do("POST", path, studioBody(map[string]any{
			"device": d.device, "full_desktop": true, "visual": true, "control": false,
			"snapshot_only": tc.snapshot, "display_id": tc.display,
		})), 200, &sel)
		sess := h.session(sid)
		sess.mu.Lock()
		task := sess.pendingComputer
		sess.mu.Unlock()
		if task == nil || task.ticket != sel.Ticket || task.control || task.snapshotOnly != tc.snapshot ||
			task.live.single != tc.snapshot || (task.display != nil) != tc.bound {
			t.Fatal("incorrect scope or dialogue binding")
		}
	}
	computerRead(t, h.do("POST", display, studioBody(displayPulse{ID: id, Agent: a.ID, Sequence: 2, Phase: "off"})), 200, nil)
}

// Actual selection, lease, PNG and Agent path. Only Windows and the model are
// simulated. Hold the model open to test revocation while it sees the image.
func TestComputerSnapshotOnlyFlow(t *testing.T) {
	const goal = "你打开了一个示例查看器是吗？"
	const answer = "当前画面里可以看到示例查看器。"
	for _, outcome := range []string{"answer", "legacy", "protected", "unexpected-tool", "stop", "switch"} {
		t.Run(outcome, func(t *testing.T) {
			t.Setenv("KIMI_API_KEY", "test-only")
			d := newComputerLab(t)
			model := &sceneRig{t: t, actor: make(chan []llm.Message, 1), release: make(chan llm.Response, 1)}
			cap := &studioCapture{}
			h := newHarness(t, nil, d.enable, enableRealtimeVision, func(c *Config) {
				c.NewClient = func(config.Resolved, func(llm.RetryInfo)) llm.Client {
					return &studioClient{cap: cap, next: model}
				}
			})
			version := "pogo-win/16"
			if outcome == "legacy" || outcome == "protected" {
				version = "pogo-win/12"
			}
			d.connectVersion(h, version)
			_, sid := computerSession(t, h)
			var sel struct{ Ticket string }
			computerRead(t, h.do("POST", "/api/sessions/"+sid+"/computer-selection", studioBody(map[string]any{
				"device": d.device, "control": false, "visual": true, "full_desktop": true, "snapshot_only": true,
			})), 200, &sel)
			x := &liveLab{d, h, sid, sel.Ticket}
			computerPromptMessage(t, h, sid, sel.Ticket, 202, goal)
			d.channel(cu.ConnectPath, version, d.read("control.open").ID)
			lease := d.read("lease.request")
			if lease.Mode != "realtime" || !lease.FullDesktop || !lease.DesktopFusion ||
				!slices.Equal(lease.Capabilities, []string{"tree", "image"}) {
				t.Fatalf("wrong snapshot scope %v", lease.Capabilities)
			}
			grant := computerReply(lease, "lease.granted")
			grant.Window, grant.Capabilities, grant.TTLMS, grant.FullDesktop, grant.DesktopFusion = "screen", lease.Capabilities, lease.TTLMS, true, true
			d.send(grant)
			surface := "Desktop · ExampleViewer · private-caption"
			if outcome == "protected" {
				surface = "Desktop · Protected view"
			}
			q := rtFrame(t, d, 1, "sample", protocol.Node{Ref: "surface", Role: "Text", Name: surface})
			msgs := receiveScene(t, model.actor)
			if len(msgs) != 1 || !strings.Contains(msgs[0].Text(), goal) || strings.Contains(msgs[0].Text(), "private-caption") {
				t.Fatal("snapshot request lost the question or sent the raw window title")
			}
			image := slices.ContainsFunc(msgs[0].Content, func(b llm.Block) bool {
				return b.Type == llm.BlockImage && b.DataURL != "" && b.ImageRef == ""
			})
			if image != (outcome != "protected") {
				t.Fatal("incorrect visibility for this desktop")
			}
			if p := x.pulse(); p.Revision != 0 || p.Realtime == nil || !p.Realtime.Reporting || p.LastAction != "" {
				t.Fatalf("readback should be final without an input receipt: %+v", p)
			}
			x.command(1, "pause", "", 409)
			x.command(1, "steer", "改为打开示例查看器", 409)
			x.command(1, "resume", "", 409)
			switch outcome {
			case "stop":
				d.presence(h, sid, sel.Ticket, "stop")
			case "switch":
				changedView(d, q, 2)
			case "unexpected-tool":
				model.release <- toolTurn("computer", `{"action":"act","op":{"kind":"click","x":3,"y":2}}`)
			case "protected":
				model.release <- textTurn("无法确认当前窗口。")
			default:
				model.release <- textTurn(answer)
			}
			// Anything else here, including another observe, fails the test.
			d.send(computerReply(d.read("stop"), "stopped"))
			waitFor(t, 3*time.Second, func() bool { return !h.session(sid).Active() })
			if _, counts, _, _ := cap.snapshot(); !slices.Equal(counts, []int{0}) {
				t.Fatalf("expected one decision without any tools, got %v", counts)
			}
			if p := x.pulse().Realtime; p == nil || p.Actions != 0 || p.Observations != 1 || p.Captures != 1 {
				t.Fatalf("unexpected desktop requests: %+v", p)
			}
			if (outcome == "answer" || outcome == "legacy") && !strings.Contains(studioBody(h.session(sid).Hub().Snapshot()), answer) {
				t.Fatal("missing answer")
			}
		})
	}
}
