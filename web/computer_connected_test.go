package web

import (
	"slices"
	"testing"
	"time"

	cu "github.com/yosukeno/pogo/computeruse"
	"github.com/yosukeno/pogo/computeruse/protocol"
	"github.com/yosukeno/pogo/llm"
)

const connectedVersion = "pogo-win/9"

func TestComputerConnectedScreen(t *testing.T) {
	d := newComputerLab(t)
	h, _ := newStudioHarness(t, []llm.Response{textTurn("done")}, d.enable, enableRealtimeVision)
	d.connectVersion(h, connectedVersion)
	_, sid := computerSession(t, h)
	var cat struct{ Devices []computerRow }
	computerRead(t, h.do("GET", "/api/computers", ""), 200, &cat)
	if len(cat.Devices) != 1 || !cat.Devices[0].DesktopOverview || !cat.Devices[0].DesktopFusion {
		t.Fatal("connection not advertised")
	}
	a := admitComputer(t, h, sid, "请查看这台电脑的屏幕，告诉我画面是什么颜色")
	if a.Computer == nil || !a.Computer.Visual || a.Computer.Control {
		t.Fatal("screen request was not read-only visual")
	}
	open := d.read("control.open")
	d.channel(cu.ConnectPath, connectedVersion, open.ID)
	q := d.read("lease.request")
	if q.Mode != "realtime" || !q.DesktopOverview || !q.DesktopFusion || !slices.Equal(q.Capabilities, []string{"tree", "image"}) {
		t.Fatalf("wrong screen scope %+v", q)
	}
	grant := computerReply(q, "lease.granted")
	grant.Capabilities, grant.Window, grant.TTLMS = q.Capabilities, "w", q.TTLMS
	grant.DesktopFusion, grant.DesktopOverview = true, true
	d.send(grant)
	rtImage(t, d, 1, "source", true, protocol.Node{Ref: "x", Name: "status", Role: "Text", Bounds: []int{1, 1, 3, 4}})
	d.send(computerReply(d.read("stop"), "stopped"))
	waitFor(t, 3*time.Second, func() bool { return !h.session(sid).Active() })
}

func TestComputerConnectedPickerInventoryDoesNotCapture(t *testing.T) {
	d := newComputerLab(t)
	h, _ := newStudioHarness(t, []llm.Response{textTurn("done")}, d.enable, enableRealtimeVision)
	d.connectVersion(h, connectedVersion)
	_, sid := computerSession(t, h)
	var sel struct{ Ticket string }
	computerRead(t, h.do("POST", "/api/sessions/"+sid+"/computer-selection", studioBody(map[string]any{
		"device": d.device, "control": true, "visual": true, "realtime": true, "desktop_fusion": true, "desktop_overview": true, "continuous": true,
	})), 200, &sel)
	computerPromptMessage(t, h, sid, sel.Ticket, 202, "这台电脑现在开着什么软件")
	q := d.read("desktop.query")
	r := computerReply(q, "desktop.snapshot")
	r.Apps = []protocol.DesktopApp{{Name: "PrivateEditor", Active: true}}
	d.send(r)
	waitFor(t, 3*time.Second, func() bool { return !h.session(sid).Active() })
}

func TestComputerConnectedNoImage(t *testing.T) {
	d := newComputerLab(t)
	h, _ := newStudioHarness(t, []llm.Response{dirCall("observe", "", "read"), textTurn("done")}, d.enable, enableRealtimeVision)
	d.connectVersion(h, connectedVersion)
	a, sid := computerSession(t, h)
	result := admitComputer(t, h, sid, "请查看电脑前台窗口，不要截图")
	if result.Computer == nil || result.Computer.Visual || result.Computer.Control {
		t.Fatal("unrequested capture")
	}
	open := d.read("control.open")
	d.channel(cu.ConnectPath, connectedVersion, open.ID)
	d.grant(a, sid, "tree")
	q := d.read("observe")
	reply := computerReply(q, "observed")
	reply.Window, reply.Observation, reply.ValidMS = "window", "obs", 10000
	d.send(reply)
	d.send(computerReply(d.read("stop"), "stopped"))
	waitFor(t, 3*time.Second, func() bool { return !h.session(sid).Active() })
}
