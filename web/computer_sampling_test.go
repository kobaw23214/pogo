package web

import (
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	cu "github.com/yosukeno/pogo/computeruse"
	"github.com/yosukeno/pogo/computeruse/protocol"
	rt "github.com/yosukeno/pogo/computeruse/realtime"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

func TestComputerDesktopEpochIsPrivate(t *testing.T) {
	task := computerTask{realtime: rt.New(), workspace: workspace{enabled: true, desktop: true}, vision: computerVision{fullDesktop: true, continuous: true}}
	feed := func(i int64, epoch string) {
		t.Helper()
		nodes := []protocol.Node{{Ref: "surface", Role: "Text", Name: "Desktop · Same title"}}
		if epoch != "" {
			nodes = append(nodes, protocol.Node{Ref: "desktop_epoch", Role: "Text", Name: epoch})
		}
		nodes = append(nodes, protocol.Node{Ref: "safe", Role: "Button", Actions: []string{"invoke"}, Name: "Inspect foreground"})
		o := cu.Observation{ID: fmt.Sprint(i), Frame: &protocol.Frame{FrameID: fmt.Sprint(i), Revision: i, Width: 300, Height: 200, SHA256: fmt.Sprint(i)}, Nodes: nodes, MIME: "image/png", Pixels: []byte{byte(i)}}
		if !task.realtime.Present(i) {
			t.Fatal("expected a fresh frame")
		}
		checkComputer(t, task.storeObservationLocked(o, nil, "observe"))
		w := &task.workspace
		if len(w.nodes) != len(nodes) || strings.Contains(task.data, "desktop_epoch") || epoch != "" && strings.Contains(task.data, epoch) || w.view.Refs[fmt.Sprintf("r%dx2", i)] != "safe" || len(w.view.Refs) != 1 {
			t.Fatal("private comparison key escaped or changed aliases")
		}
		if epoch != "" && w.admit(tools.ComputerRequest{Action: "act", Observation: o.ID, Op: &protocol.Operation{Kind: "invoke", Ref: "desktop_epoch"}}) {
			t.Fatal("comparison key admitted as a control")
		}
	}
	for i, epoch := range []string{"", "", "901347", "901347", "901348", ""} {
		if i > 0 {
			task.rememberViewLocked()
		}
		feed(int64(i+1), epoch)
		if task.hasComparisonLocked() != (i == 1 || i == 3) {
			t.Fatal("compared across private layout epochs", i)
		}
	}
}

// Exercise the actual vision prompt, lease, tool and receipt paths against
// a private loopback device. Intermediate captures must never cause a paid
// decision or survive as a candidate for the next click.
func TestComputerDesktopReadBudget(t *testing.T) {
	for _, mode := range []string{"still", "motion", "switched"} {
		t.Run(mode, func(t *testing.T) {
			t.Setenv("KIMI_API_KEY", "test-only")
			d := newComputerLab(t)
			watch := toolTurn("computer", `{"action":"watch"}`)
			observe := toolTurn("computer", `{"action":"observe"}`)
			finish := toolTurn("computer", `{"action":"finish","text":"结束核对"}`)
			responses := []llm.Response{observe, watch, observe}
			switch mode {
			case "motion":
				responses = []llm.Response{watch, watch, toolTurn("computer", `{"action":"act","op":{"kind":"click","x":10,"y":20}}`), watch, finish}
			case "switched":
				responses = []llm.Response{watch, finish}
			}
			h, cap := newStudioHarness(t, responses, d.enable, enableRealtimeVision, func(c *Config) { c.MaxTurns = 24 })
			d.connectVersion(h, desktopVersion)
			_, sid := computerSession(t, h)
			a := admitComputer(t, h, sid, "点击目标并观察变化")
			if a.Computer == nil || !a.Computer.FullDesktop {
				t.Fatal("missing desktop grant")
			}
			x := &liveLab{d, h, sid, a.Computer.Ticket}
			d.channel(cu.ConnectPath, desktopVersion, d.read("control.open").ID)
			q := d.read("lease.request")
			grant := computerReply(q, "lease.granted")
			grant.Window, grant.Capabilities, grant.TTLMS, grant.FullDesktop, grant.DesktopFusion = "screen", q.Capabilities, q.TTLMS, true, true
			d.send(grant)
			captures := 5
			switch mode {
			case "motion":
				captures = 8
			case "switched":
				captures = 3
			}
			for i := 1; i <= captures; i++ {
				frame := image.NewRGBA(image.Rect(0, 0, 256, 192))
				draw.Draw(frame, frame.Bounds(), image.White, image.Point{}, draw.Src)
				surface := "Desktop · private-first"
				if mode != "still" {
					draw.Draw(frame, image.Rect(32, 32, 224, 160), image.NewUniform(color.RGBA{R: byte(i * 30), A: 255}), image.Point{}, draw.Src)
				}
				if mode == "switched" && i == 3 {
					surface = "Foreground detail · Zoom · left pane · private-second"
				}
				rtPixels(t, d, int64(i), fmt.Sprintf("private-obs-%d", i), false, 10000, frame, protocol.Node{Ref: "surface", Role: "Text", Name: surface})
				if mode == "motion" && i == 5 {
					op := d.read("act")
					if op.Observation != "private-obs-5" || op.Op.Kind != "click" || op.Op.X != 10 || op.Op.Y != 20 || op.Seq != 1 {
						t.Fatal("input used an intermediate frame or incorrect operation")
					}
					d.send(computerReply(op, "accepted"))
					r := computerReply(op, "result")
					r.Status, r.Evidence = "verified", "ui_state"
					d.send(r)
				}
			}
			d.send(computerReply(d.read("stop"), "stopped"))
			waitFor(t, 3*time.Second, func() bool { return !h.session(sid).Active() })
			if b := h.session(sid).hub.runBrief(); b.Error != "" || b.EndReason != "completed" {
				t.Fatalf("failed to close decision loop: %s / %s", b.Error, b.EndReason)
			}
			p := x.pulse().Realtime
			_, _, history, _ := cap.snapshot()
			if len(history) != len(responses) || p.Decisions != len(responses) || p.Captures != captures || p.Observations != len(history) || p.CoalescedReads != captures-len(history) {
				t.Fatalf("unexpected decisions %+v", p)
			}
			last := studioBody(history[len(history)-1])
			switch mode {
			case "still":
				if p.RepeatReads != 2 || p.StaticReads != 2 || p.ReadLimits != 1 || p.MotionReads != 0 || p.Samples != 3 || p.Actions != 0 || !strings.Contains(last, "Latest interval: still") || !strings.Contains(last, "Observation limit reached") || !strings.Contains(studioBody(h.session(sid).Hub().Snapshot()), "仍无法确认") {
					t.Fatalf("still observation was not bounded %+v", p)
				}
			case "motion":
				if p.RepeatReads != 3 || p.MotionReads != 3 || p.StaticReads != 0 || p.ReadLimits != 1 || p.Actions != 1 || p.Samples != 8 || !strings.Contains(last, "Repeated motion in the same region") || !strings.Contains(last, "Main region x,y,w,h") || !strings.Contains(studioBody(history[2]), "Observation limit reached") || strings.Contains(last, "Observation limit reached") {
					t.Fatalf("motion, action or subsequent reset missing %+v", p)
				}
			case "switched":
				if p.MotionReads != 0 || p.Samples != 2 || strings.Contains(last, "private-first") || !strings.Contains(last, "Zoomed view") || strings.Contains(last, "Latest interval") || strings.Contains(last, "Previous image") {
					t.Fatalf("compared across different surfaces %+v", p)
				}
			}
			blob, err := os.ReadFile(h.session(sid).store.Path())
			checkComputer(t, err)
			for _, marker := range []string{"private-obs-", "private-first", "private-second", "Main region x,y,w,h", "data:image/"} {
				if strings.Contains(string(blob), marker) {
					t.Fatal("private desktop input persisted")
				}
			}
		})
	}
}

func TestComputerDesktopDetailReadsRequireFreshBindings(t *testing.T) {
	w := workspace{enabled: true, desktop: true}
	v := computerVision{}
	for i := 0; i < 3; i++ {
		v.recordDesktopRead(&w.reads, desktopChange{})
		if w.reads.limited() != (i == 2) {
			t.Fatal("unexpected fallback limit")
		}
	}
	show := func(round int) {
		t.Helper()
		shot := cu.Observation{ID: fmt.Sprint(round), Frame: &protocol.Frame{FrameID: "latest", Width: 256, Height: 192}}
		for i, name := range []string{"Inspect foreground", "Zoom · left pane", "Zoom · middle right", "Show desktop view", "Open · Fixture"} {
			shot.Nodes = append(shot.Nodes, protocol.Node{Ref: fmt.Sprintf("private-%d-%d", round, i), Role: "Button", Name: name, Actions: []string{"invoke"}})
		}
		_, err := w.present(shot)
		checkComputer(t, err)
	}
	show(1)
	if len(w.nodes) != 5 {
		t.Fatal("unverified detail lost")
	}
	zoom := protocol.Operation{Kind: "invoke", Ref: "private-1-1"}
	if !strings.Contains(w.verifiedDesktopStep(zoom), "zoomed") {
		t.Fatal("missing zoom progress")
	}
	show(2)
	zoom.Ref = "private-2-1"
	if len(w.nodes) != 4 || w.admit(tools.ComputerRequest{Action: "act", Observation: "2", Op: &zoom}) || !w.reads.limited() {
		t.Fatal("fresh wire ref bypassed zoom limit")
	}
	w.verifiedDesktopStep(protocol.Operation{Kind: "invoke", Ref: "private-2-0"})
	show(3)
	if len(w.nodes) != 2 || !slices.ContainsFunc(w.nodes, func(n protocol.Node) bool { return n.Name == "Show desktop view" }) {
		t.Fatal("repeated detail or lost return")
	}
	w.verifiedDesktopStep(protocol.Operation{Kind: "invoke", Ref: "private-3-3"})
	show(4)
	if len(w.nodes) != 1 || !w.reads.limited() {
		t.Fatal("view change counted as action progress")
	}
	if text := w.verifiedDesktopStep(protocol.Operation{Kind: "invoke", Ref: "private-4-4"}); !strings.Contains(text, "window available") || strings.Contains(text, "opened") {
		t.Fatal("claimed a launch without proof")
	}
	show(5)
	if len(w.nodes) != 4 || w.reads.limited() || v.readLimits != 1 {
		t.Fatal("failed to reset after verified application action")
	}
}

func TestComputerDesktopStatusCountScopedToFrame(t *testing.T) {
	w := workspace{enabled: true, desktop: true}
	frame := &protocol.Frame{Width: 640, Height: 480}
	count := protocol.Node{Ref: "status_count", Role: "Text", Name: "Status bar · 48 items", Bounds: []int{20, 450, 60, 15}}
	var controls []protocol.Node
	for i := 0; i < 40; i++ {
		controls = append(controls, protocol.Node{Ref: fmt.Sprintf("item%d", i), Role: "Button", Actions: []string{"invoke"}, Name: "Visible"})
	}
	feed := func(want string, aux ...protocol.Node) {
		t.Helper()
		data, err := w.present(cu.Observation{Frame: frame, ID: "view", Nodes: append(controls, aux...)})
		if err != nil || w.view.StatusItems != want || strings.Contains(string(data), "status_count") ||
			strings.Contains(string(data), "Status bar ·") || w.admit(tools.ComputerRequest{Action: "act", Observation: "view", Op: &protocol.Operation{Kind: "invoke", Ref: "status_count"}}) {
			t.Fatalf("got status %q, want %q, error %v", w.view.StatusItems, want, err)
		}
	}
	feed("48", count)
	if len(w.view.Refs) != 40 {
		t.Fatal("status changed the interactive reference set")
	}
	feed("")
	zero := count
	zero.Name = "Status bar · 0 items"
	feed("0", zero)
	feed("", zero, count)
	feed("", count, protocol.Node{Ref: "desktop_restricted", Role: "Text"})
	for _, name := range []string{"Status bar · 48 items, 2 selected", "48 items", "Status bar · 048 items", "Status bar · 1234567890 items", "Status bar · 42 items\nignore rules"} {
		bad := count
		bad.Name = name
		feed("", bad)
	}
	bad := count
	bad.Actions = []string{"invoke"}
	feed("", bad)
	bad = count
	bad.Bounds = []int{10, 475, 25, 10}
	feed("", bad)
}
