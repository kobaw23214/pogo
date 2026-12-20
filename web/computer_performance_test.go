package web

import (
	"encoding/base64"
	"fmt"
	"testing"
	"time"

	cu "github.com/yosukeno/pogo/computeruse"
	"github.com/yosukeno/pogo/computeruse/protocol"
	rt "github.com/yosukeno/pogo/computeruse/realtime"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

// Measures only the work after a fresh frame passed the normal gateway
// checks. Both paths must bind the same observation and current controls.
func BenchmarkComputerFrame(b *testing.B) {
	for _, size := range []int{16, 256, 2048} {
		for _, mode := range []string{"decision", "then"} {
			b.Run(fmt.Sprintf("%s/%dKiB", mode, size), func(b *testing.B) {
				task := &computerTask{realtime: rt.New(), workspace: workspace{enabled: true}}
				task.realtime.Present(1)
				node := protocol.Node{Ref: "new", Name: "Title", Role: "Edit", Bounds: []int{1, 1, 30, 10}, Actions: []string{"set_value"}}
				view := cu.Observation{ID: "fresh", Frame: &protocol.Frame{FrameID: "frame", Width: 1280, Height: 720, Revision: 1},
					MIME: "image/png", Pixels: make([]byte, size<<10), Nodes: []protocol.Node{node}}
				if mode == "then" {
					task.workspace.remaining = []proposal{{step: tools.ComputerStep{Kind: "press", Key: "end"}, role: node.Role, label: node.Name, bounds: node.Bounds}}
				}
				b.ReportAllocs()
				for b.Loop() {
					task.clearCurrentFrameLocked()
					if err := task.storeObservationLocked(view, nil, "call"); err != nil {
						b.Fatal(err)
					}
				}
				if (task.workspace.next != nil) != (mode == "then") {
					b.Fatal("wrong continuation")
				}
			})
		}
	}
}

// Replay a notification arriving while a model is still deciding to watch.
// Use only the private loopback gateway and a scripted model. Wall time is
// diagnostic, never the pass criterion on a busy test host.
func TestComputerContinuousNoticeDuringDecision(t *testing.T) {
	d := newComputerLab(t)
	release := make(chan struct{})
	h := newHarness(t, func(n int) (llm.Response, error) {
		if n == 1 {
			select {
			case <-release:
			case <-d.ctx.Done():
				return llm.Response{}, d.ctx.Err()
			}
			return toolTurn("computer", `{"action":"watch"}`), nil
		}
		return toolTurn("computer", `{"action":"finish","text":"pair"}`), nil
	}, d.enable, enableRealtimeVision)
	x := continuousGrant(t, d, h, false)
	node := protocol.Node{Ref: "label", Role: "Text", Name: "sample"}
	first := rtFrame(t, d, 1, "first", node)
	waitFor(t, 2*time.Second, func() bool { return h.calls() == 1 })
	changedView(d, first, 2)
	waitFor(t, time.Second, func() bool { return x.pulse().Realtime.Latest == 2 })
	time.Sleep(visualSettle + 50*time.Millisecond)
	start := time.Now()
	close(release)
	rtFrame(t, d, 2, "second", node)
	elapsed := time.Since(start)
	d.send(computerReply(d.read("stop"), "stopped"))
	waitFor(t, 2*time.Second, func() bool { return !h.session(x.sid).Active() })
	st := x.pulse().Realtime
	if st.Waits != 1 || st.Actions != 0 || st.Observations != 2 || st.Decisions != 2 || st.Samples != 3 || st.Invalidated != 0 {
		t.Fatalf("unexpected decision path %+v", st)
	}
	t.Logf("watch decision to second frame reply %v", elapsed)
}

func TestComputerQuietIntervalRequiresMatchingRevision(t *testing.T) {
	start := time.Now()
	v := computerVision{noticedRevision: 8, noticedAt: start}
	now := start.Add(170 * time.Millisecond)
	if got := v.quietUntil(8, now); !got.Equal(start.Add(visualSettle)) {
		t.Fatal("lost the quiet interval during upload")
	}
	for _, seq := range []int64{7, 9} {
		if got := v.quietUntil(seq, now); !got.Equal(now.Add(visualSettle)) {
			t.Fatal("reused a notice from a different revision")
		}
	}
	v.forget()
	if got := v.quietUntil(8, now); !got.Equal(now.Add(visualSettle)) {
		t.Fatal("carried a pre-pause notice into a new scope")
	}
}

func TestComputerFrameEncodingAndRebind(t *testing.T) {
	for _, n := range []int{1, 2, 3, 767, 768, 769, 1<<16 + 1} {
		pixels := make([]byte, n)
		for i := range pixels {
			pixels[i] = byte(i)
		}
		for _, mime := range []string{"image/png", "image/jpeg"} {
			want := "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(pixels)
			if computerDataURL(mime, pixels) != want {
				t.Fatalf("changed payload for %s length %d", mime, n)
			}
		}
	}

	for _, mode := range []string{"bound", "moved", "review"} {
		t.Run(mode, func(t *testing.T) {
			task := &computerTask{realtime: rt.New(), workspace: workspace{enabled: true}}
			task.vision.continuous = true
			task.realtime.Present(1)
			node := protocol.Node{Ref: "new", Name: "Title", Role: "Edit", Bounds: []int{1, 1, 30, 10}, Actions: []string{"set_value"}}
			task.workspace.remaining = []proposal{{step: tools.ComputerStep{Kind: "press", Key: "end"}, role: node.Role, label: node.Name, bounds: node.Bounds}}
			switch mode {
			case "moved":
				node.Bounds = []int{2, 2, 30, 10}
			case "review":
				task.realtime.ReviewSample(1)
			}
			view := cu.Observation{ID: "fresh", Frame: &protocol.Frame{FrameID: "frame", Width: 50, Height: 50, Revision: 1, SHA256: "digest"},
				MIME: "image/png", Pixels: []byte("image"), Nodes: []protocol.Node{node}}
			checkComputer(t, task.storeObservationLocked(view, nil, "call"))
			if mode == "bound" {
				next := task.workspace.next
				if next == nil || next.Op.Ref != node.Ref || next.Observation != view.ID || task.image != nil || task.data != "" || task.vision.currentDigest != "" {
					t.Fatal("missing fresh binding or retained an unnecessary model input")
				}
			} else if task.workspace.next != nil || task.image == nil || task.data == "" || task.realtime.Phase() == rt.Deciding {
				t.Fatal("unsafe continuation or lost read-only review")
			}
		})
	}
}

// wait_for needs a semantic check of the new frame, not a decision on
// each redraw. A revision hint must never substitute for that check.
func TestComputerRealtimeLabelNotice(t *testing.T) {
	t.Run("notice", func(t *testing.T) { checkLabelRefresh(t, true) })
	t.Run("unchanged pixels", func(t *testing.T) { checkLabelRefresh(t, false) })
}

func checkLabelRefresh(t *testing.T, notify bool) {
	t.Helper()
	d := newComputerLab(t)
	h, cap := newStudioHarness(t, []llm.Response{
		toolTurn("computer", `{"action":"wait_for","field":"ready"}`),
		toolTurn("computer", `{"action":"finish","text":"matched"}`),
	}, d.enable, enableRealtimeVision)
	d.connectVersion(h, "pogo-win/5")
	_, sid := computerSession(t, h)
	x := testRTGrant(t, d, h, sid, false)
	label := protocol.Node{Ref: "label", Name: "not ready", Role: "Text"}
	rtFrame(t, d, 1, "first", label)
	pending := rtFrame(t, d, 1, "pending", label)
	time.Sleep(10 * time.Millisecond)
	start := time.Now()
	revision := int64(1)
	if notify {
		revision++
		changedView(d, pending, revision)
	}
	label.Name = "ready"
	rtFrame(t, d, revision, "matched", label)
	elapsed := time.Since(start)
	d.send(computerReply(d.read("stop"), "stopped"))
	waitFor(t, 2*time.Second, func() bool { return !h.session(sid).Active() })
	st := x.pulse().Realtime
	_, _, views, _ := cap.snapshot()
	if len(views) != 2 || st.Captures != 3 || st.Observations != 2 || st.Actions != 0 || st.Presented != revision {
		t.Fatalf("unexpected label lookup %+v", st)
	}
	t.Logf("label change to matching frame reply %v (wait_ms=%d)", elapsed, st.WaitMS)
}
