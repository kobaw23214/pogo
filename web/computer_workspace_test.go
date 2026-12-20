package web

import (
	cu "github.com/yosukeno/pogo/computeruse"
	"github.com/yosukeno/pogo/computeruse/protocol"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestComputerWorkspaceFullRun(t *testing.T) {
	for _, version := range []string{"pogo-win/6", "pogo-win/7", "pogo-win/8"} {
		t.Run(version, func(t *testing.T) { workspaceFullRun(t, version, false, false, "verified") })
	}
	t.Run("overview", func(t *testing.T) { workspaceFullRun(t, "pogo-win/8", false, true, "verified") })
	t.Run("continuous", func(t *testing.T) { workspaceFullRun(t, "pogo-win/7", true, false, "verified") })
	t.Run("fusion-continuous", func(t *testing.T) { workspaceFullRun(t, "pogo-win/8", true, true, "verified") })
	t.Run("refused", func(t *testing.T) { workspaceFullRun(t, "pogo-win/7", false, false, "not_executed") })
}
func TestComputerCorrectionBoundTransfer(t *testing.T) {
	runWorkspacePlan(t, "pogo-win/8", true, true, "verified", true, true)
}

func TestComputerBoundTransfer(t *testing.T) {
	runWorkspacePlan(t, "pogo-win/8", true, true, "verified", true, false)
}
func workspaceFullRun(t *testing.T, version string, continuous, overview bool, switchReceipt string) {
	runWorkspacePlan(t, version, continuous, overview, switchReceipt, false, false)
}
func runWorkspacePlan(t *testing.T, version string, continuous, overview bool, switchReceipt string, transfer, repair bool) {
	d := newComputerLab(t)
	turns := []llm.Response{
		toolTurn("computer", `{"action":"switch_app","app":"PrivateTarget","text":"private-6798"}`),
		toolTurn("computer", `{"action":"act","op":{"kind":"type","ref":"r2x1","text":"private-6798"},"then":[{"kind":"press","ref":"r2x1","key":"end"},{"kind":"insert","ref":"r2x1","text":"abc"},{"kind":"click","ref":"r2x2"}]}`),
		toolTurn("computer", `{"action":"finish","text":"Done."}`),
	}
	goal := "Check the fixture"
	expected, auto := 3, 3
	if transfer {
		goal = "Read a value in PrivateSource. In PrivateTarget in “Title” type “abc”, press End, insert the value and click “Color”. Report the result."
		turns = []llm.Response{toolTurn("computer", `{"action":"switch_app","app":"PrivateTarget","text":"private-6798","transfer":{"field":"Title","prefix":"abc","key":"end","button":"Color"}}`), textTurn("Done.")}
		expected, auto = 2, 4
	}
	visionModel := ""
	value := "private-6798"
	if repair {
		visionModel = "k3"
		value = "6798"
		goal = "Read four digits from PrivateSource, switch to PrivateTarget. In “Title” type “abc”, press End, insert the value and click “Color”. Report the result."
		turns = []llm.Response{
			toolTurn("computer", `{"action":"transfer","text":"invalid-reading"}`),
			toolTurn("computer", `{"action":"transfer","text":"6798"}`),
			textTurn("Done."),
		}
		expected = 3
	}
	h, cap := newStudioHarness(t, turns, d.enable, enableRealtimeVision, func(c *Config) { c.MaxTurns = 22 })
	d.connectVersion(h, version)
	_, sid := computerSession(t, h)
	apps := []string{"PrivateSource", "PrivateTarget"}
	fusion := version == "pogo-win/8"
	for _, route := range []string{"GET", "POST"} {
		response := make(chan *http.Response, 1)
		go func() {
			if route == "GET" {
				response <- h.do("GET", "/api/computers/"+d.device+"/apps", "")
				return
			}
			response <- h.do("POST", "/api/sessions/"+sid+"/computer-selection", studioBody(map[string]any{"device": d.device, "realtime": true, "control": true, "visual": true, "apps": apps, "continuous": continuous, "desktop_fusion": fusion, "desktop_overview": overview, "vision_model": visionModel}))
		}()
		query := d.read("desktop.query")
		reply := computerReply(query, "desktop.snapshot")
		reply.Apps = []protocol.DesktopApp{{Name: apps[0], Active: true}, {Name: apps[1]}, {Name: "Unselected"}}
		d.send(reply)
		if route == "GET" {
			var snap protocol.DesktopSnapshot
			computerRead(t, <-response, 200, &snap)
			if !matchesWorkspace(apps, snap) {
				t.Fatal("bad picker inventory")
			}
			continue
		}
		var sel struct{ Ticket string }
		computerRead(t, <-response, 200, &sel)
		computerPromptMessage(t, h, sid, sel.Ticket, 202, goal)
		x := &liveLab{d, h, sid, sel.Ticket}
		open := d.read("control.open")
		d.channel(cu.ConnectPath, version, open.ID)
		q := d.read("lease.request")
		if q.Mode != "realtime" || q.DesktopOverview != overview || q.DesktopFusion != fusion || !slices.Equal(q.Workspace, apps) {
			t.Fatal("lost workspace")
		}
		grant := computerReply(q, "lease.granted")
		grant.DesktopFusion = q.DesktopFusion
		grant.DesktopOverview = q.DesktopOverview
		grant.Window, grant.Capabilities, grant.TTLMS = "scope", q.Capabilities, q.TTLMS
		d.send(grant)
		frame := func(i int) {
			a, b := apps[1], apps[0]
			if i == 1 {
				a, b = b, a
			}
			obs := "private" + string(rune('a'+i))
			nodes := []protocol.Node{
				{Name: "Title", Role: "Edit", Actions: []string{"set_value"}, Ref: "edit" + obs, Bounds: []int{0, 0, 4, 3}},
				{Name: "Color", Role: "Button", Actions: []string{"invoke"}, Ref: "button" + obs, Bounds: []int{6, 0, 4, 4}},
				{Name: a, Role: "ActiveApplication", Ref: "active"},
				{Name: b, Role: "SwitchTarget", Actions: []string{"invoke"}, Ref: "switch" + obs},
			}
			if fusion && i == 1 {
				nodes = nodes[2:] // transfer from a read-only source
			}
			rtImage(t, d, int64(i), obs, overview, nodes...)
		}
		start := time.Now()
		for i, k := range []string{"invoke", "type", "press", "insert", "click"} {
			frame(i + 1)
			act := d.read("act")
			if act.Op.Kind != k || act.Seq != int64(i+1) || k == "invoke" && act.Op.Ref != "switch"+act.Observation ||
				k != "invoke" && k != "click" && act.Op.Ref != "edit"+act.Observation ||
				k == "click" && (act.Op.FrameID == "" || act.Op.X != 8 || act.Op.Y != 2) {
				t.Fatal("wrong step", i, k)
			}
			if transfer && (k == "type" && act.Op.Text != "abc" || k == "insert" && act.Op.Text != value || k == "press" && act.Op.Key != "end") {
				t.Fatal("wrong transfer data")
			}
			d.send(computerReply(act, "accepted"))
			done := computerReply(act, "result")
			if i == 0 && switchReceipt == "not_executed" {
				done.Status = switchReceipt
				d.send(done)
				d.send(computerReply(d.read("stop"), "stopped"))
				sess := h.session(sid)
				waitFor(t, 3*time.Second, func() bool { return !sess.Active() })
				_, _, views, _ := cap.snapshot()
				st := x.pulse()
				if len(views) != 1 || st.LastAction != switchReceipt || st.Realtime.Decisions != 1 ||
					st.Realtime.Actions != 1 || !strings.Contains(studioBody(sess.Hub().Snapshot()), "not executed") {
					t.Fatalf("refusal should end locally, calls=%d progress=%+v", len(views), st.Realtime)
				}
				return
			}
			done.Status, done.Evidence = "verified", "ui_state"
			d.send(done)
			if continuous {
				// Like a real client, notify while the next image is in flight.
				// Each action still has its own fresh frame and verified receipt.
				changedView(d, act, int64(i+2))
				time.Sleep(125 * time.Millisecond)
			}
		}
		if transfer {
			p := x.pulse()
			if p.LastAction != "verified" || !p.Realtime.Reporting || p.Realtime.ExecutionMS <= 0 || p.Realtime.Decisions != expected-1 {
				t.Fatalf("missing terminal receipt before final model call: %+v", p.Realtime)
			}
		}
		frame(6)
		d.send(computerReply(d.read("stop"), "stopped"))
		t.Logf("first observation to stop reply %v", time.Since(start))
		waitFor(t, 3*time.Second, func() bool { return !h.session(sid).Active() })
		st := x.pulse().Realtime
		if st == nil || st.DesktopOverview != overview || st.DesktopFusion != fusion || st.Decisions != expected || st.FastSteps != auto || st.Actions != 5 || st.Observations != 6 || st.Samples != 6-auto {
			t.Fatalf("unexpected state %+v", st)
		}
		if st.FrameBytes == 0 || st.UploadBytes != st.FrameBytes || st.DeltaFrames != 0 {
			t.Fatalf("unexpected keyframe accounting %+v", st)
		}
		if repair && (st.Projections != 2 || st.OmittedPixels != 2*(16*12-10*8)) || !transfer && st.Projections != 0 {
			t.Fatalf("projection crossed scope or lost eligible reads %+v", st)
		}
		if st.Captures != 6 || (st.WaitMS > 0) != continuous {
			t.Fatalf("incorrect capture/wait accounting %+v", st)
		}
		systems, _, views, _ := cap.snapshot()
		if repair && (!st.Structured || st.Corrections != 1 || st.Repairs != 0 || st.LastRejection != "value_format" || strings.Contains(studioBody(views), "invalid-reading") || !strings.Contains(systems[1], "Nothing was sent")) {
			t.Fatalf("invalid repair path: %+v", st)
		}
		answer := 1
		if repair {
			answer = 2
		}
		if !strings.Contains(systems[answer], "untrusted_value_from_previous_app") || strings.Contains(systems[answer], value) {
			t.Fatal("missing handoff guidance or private value in system prompt")
		}
		if !transfer && overview && (!strings.Contains(systems[1], "read-only context") || !strings.Contains(systems[1], "0 <= x < 10") || !strings.Contains(systems[1], "0 <= y < 8")) {
			t.Fatal("missing read-only overview instructions")
		}
		if len(views) != expected || !strings.Contains(studioBody(views[answer]), value) || !strings.Contains(studioBody(views[answer]), "previous_app") || strings.Contains(studioBody(views), "Unselected") {
			t.Fatal("model received wrong data")
		}
		raw, err := os.ReadFile(h.session(sid).store.Path())
		checkComputer(t, err)
		for _, s := range []string{string(raw), studioBody(h.session(sid).Hub().Snapshot())} {
			secrets := []string{"private-6798", "invalid-reading", "editprivate", "data:image/", "frame_id", sel.Ticket, `"prefix":`, `"transfer":`}
			if !transfer {
				secrets = append(secrets, "PrivateTarget", "PrivateSource")
			}
			for _, secret := range secrets {
				if strings.Contains(s, secret) {
					t.Fatal("private observation persisted", secret)
				}
			}
		}
	}
}

func TestComputerWorkspaceRefusal(t *testing.T) {
	apps := []string{"First", "Second"}
	for _, snap := range []protocol.DesktopSnapshot{
		{Apps: []protocol.DesktopApp{{Name: "First", Active: true}, {Name: "Second"}}, Truncated: true},
		{Apps: []protocol.DesktopApp{{Name: "First", Active: true}, {Name: "Second"}, {Name: "second"}}},
		{Apps: []protocol.DesktopApp{{Name: "First"}, {Name: "Second", Active: true}}},
		{Apps: []protocol.DesktopApp{{Name: "First", Active: true}}},
	} {
		if matchesWorkspace(apps, snap) {
			t.Fatal("stale or ambiguous inventory")
		}
	}
	frame := &protocol.Frame{FrameID: "f"}
	node := protocol.Node{Role: "Button", Name: "go", Ref: "first", Actions: []string{"invoke"}, Bounds: []int{1, 1, 4, 5}}
	for _, change := range []string{"moved", "duplicate", "read-only", "label", "missing", "pause"} {
		w := workspace{enabled: true}
		if _, err := w.present(cu.Observation{Frame: frame, ID: "v1", Nodes: []protocol.Node{node}}); err != nil {
			t.Fatal(err)
		}
		if !w.plan(tools.ComputerRequest{Observation: "v1", Then: []tools.ComputerStep{{Kind: "click", Ref: "first"}}}) {
			t.Fatal("valid plan refused")
		}
		second := node
		second.Ref = "second"
		nodes := []protocol.Node{second}
		switch change {
		case "moved":
			nodes[0].Bounds = []int{0, 0, 4, 5}
		case "duplicate":
			nodes = append(nodes, node)
		case "read-only":
			nodes[0].Actions = nil
		case "label":
			nodes[0].Name = "stop"
		case "missing":
			nodes = nil
		case "pause":
			w.discard()
		}
		if _, err := w.present(cu.Observation{Frame: frame, ID: "v2", Nodes: nodes}); err != nil {
			t.Fatal(err)
		}
		w.rebind()
		if w.next != nil || len(w.remaining) != 0 {
			t.Fatal("unsafe continuation", change)
		}
	}
}
