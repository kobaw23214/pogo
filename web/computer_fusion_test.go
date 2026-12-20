package web

import (
	"strings"
	"testing"
	"time"

	cu "github.com/yosukeno/pogo/computeruse"
	"github.com/yosukeno/pogo/llm"
)

func TestComputerDesktopFusionSelection(t *testing.T) {
	for _, version := range []string{"pogo-win/6", "pogo-win/7", "pogo-win/8"} {
		t.Run(version, func(t *testing.T) {
			d := newComputerLab(t)
			h, _ := newStudioHarness(t, nil, d.enable, enableRealtimeVision)
			d.connectVersion(h, version)
			_, sid := computerSession(t, h)
			var catalog struct{ Devices []computerRow }
			computerRead(t, h.do("GET", "/api/computers", ""), 200, &catalog)
			supported := version == "pogo-win/8"
			if len(catalog.Devices) != 1 || catalog.Devices[0].DesktopFusion != supported {
				t.Fatal("catalog exposed incorrect fusion capability")
			}
			path := "/api/sessions/" + sid + "/computer-selection"
			prefix := `{"device":"` + d.device + `",`
			for _, bad := range []string{
				`"visual":true,"realtime":true,"desktop_fusion":false,"desktop_fusion":true}`,
				`"visual":true,"realtime":true,"desktop_fusion":"true"}`,
				`"visual":true,"realtime":true,"desktopFusion":true}`,
				`"visual":true,"realtime":true,"desktop_fusion":true} {}`,
			} {
				computerRead(t, h.do("POST", path, prefix+bad), 400, nil)
			}
			for _, bad := range []string{
				`"desktop_fusion":true}`,
				`"desktop_overview":true,"visual":true,"realtime":true}`,
				`"realtime":true,"desktop_fusion":true}`,
				`"visual":true,"desktop_fusion":true}`,
			} {
				computerRead(t, h.do("POST", path, prefix+bad), 403, nil)
			}
			var sel struct{ Ticket string }
			status := 403
			if supported {
				status = 200
			}
			computerRead(t, h.do("POST", path, prefix+`"visual":true,"realtime":true,"desktop_fusion":true}`), status, &sel)
			if supported {
				x := &liveLab{d, h, sid, sel.Ticket}
				if rt := x.pulse().Realtime; rt == nil || !rt.DesktopFusion {
					t.Fatal("fusion scope missing from ticket state")
				}
			}
			// A new ordinary selection replaces rather than inherits the prior opt-in.
			computerRead(t, h.do("POST", path, prefix+`"visual":true,"realtime":true}`), 200, &sel)
			x := &liveLab{d, h, sid, sel.Ticket}
			if rt := x.pulse().Realtime; rt == nil || rt.DesktopFusion || strings.Contains(studioBody(rt), "desktop_fusion") {
				t.Fatal("ordinary selection inherited fusion")
			}
		})
	}
}

func TestComputerDesktopFusionAutoSelectionStaysOrdinary(t *testing.T) {
	d := newComputerLab(t)
	h, _ := newStudioHarness(t, []llm.Response{dirCall("observe", "", "read"), textTurn("done")}, d.enable, enableRealtimeVision)
	const version = "pogo-win/8"
	d.connectVersion(h, version)
	a, sid := computerSession(t, h)
	x := admitComputer(t, h, sid, "请查看电脑前台窗口")
	if x.Computer == nil || x.Computer.Visual || x.Computer.Control {
		t.Fatal("unexpected automatic selection")
	}
	open := d.read("control.open")
	d.channel(cu.ConnectPath, version, open.ID)
	d.grant(a, sid, "tree")
	q := d.read("observe")
	r := computerReply(q, "observed")
	r.Window, r.Observation, r.ValidMS = "window", "obs1", 10000
	d.send(r)
	d.send(computerReply(d.read("stop"), "stopped"))
	waitFor(t, 3*time.Second, func() bool { return !h.session(sid).Active() })
}
