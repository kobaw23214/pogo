package web

import (
	"os"
	"strings"
	"testing"
	"time"

	cu "github.com/yosukeno/pogo/computeruse"
	"github.com/yosukeno/pogo/computeruse/protocol"
	"github.com/yosukeno/pogo/llm"
)

func TestComputerDesktopChainAndRecovery(t *testing.T) {
	for _, mode := range []string{"chain", "focus_changed", "not_executed", "replan", "bounded"} {
		t.Run(mode, func(t *testing.T) {
			t.Setenv("KIMI_API_KEY", "test-only")
			d := newComputerLab(t)
			h := newHarness(t, func(n int) (llm.Response, error) {
				switch {
				case mode == "bounded" || mode == "replan" && n == 1:
					return toolTurn("computer", `{"action":"act","op":{"kind":"invoke","ref":"opaque-wrong-target"}}`), nil
				case mode == "replan" && n == 2:
					return toolTurn("computer", `{"action":"act","op":{"kind":"hotkey","key":"F11"}}`), nil
				case n == 1:
					return toolTurn("computer", `{"action":"act","op":{"kind":"type","text":"private-literal"},"then":[{"kind":"press","key":"enter"}]}`), nil
				}
				return toolTurn("computer", `{"action":"finish","text":"done"}`), nil
			}, d.enable, enableRealtimeVision, func(c *Config) { c.MaxTurns = 22 })
			const version = "pogo-win/11"
			d.connectVersion(h, version)
			_, sid := computerSession(t, h)
			a := admitComputer(t, h, sid, "打开应用输入并搜索")
			if a.Computer == nil || !a.Computer.FullDesktop {
				t.Fatal("not full desktop")
			}
			x := &liveLab{d, h, sid, a.Computer.Ticket}
			open := d.read("control.open")
			d.channel(cu.ConnectPath, version, open.ID)
			q := d.read("lease.request")
			grant := computerReply(q, "lease.granted")
			grant.Window, grant.Capabilities, grant.TTLMS, grant.FullDesktop, grant.DesktopFusion = "screen", q.Capabilities, q.TTLMS, true, true
			d.send(grant)
			show := func(n int64, obs, label string) {
				rtImageTTL(t, d, n, obs, false, 10000, protocol.Node{Ref: "keyboard", Role: "Edit", Name: label, Actions: []string{"set_value"}}, protocol.Node{Ref: "button" + obs, Role: "Button", Name: "Open · Fixture", Actions: []string{"invoke"}})
			}
			ack := func(obs, kind, key, status string) {
				op := d.read("act")
				if op.Observation != obs || op.Op.Kind != kind || op.Op.Key != key {
					t.Fatalf("unexpected dispatch %s/%s", op.Observation, op.Op.Kind)
				}
				d.send(computerReply(op, "accepted"))
				r := computerReply(op, "result")
				r.Status = status
				if status == "verified" {
					r.Evidence = "ui_state"
				}
				d.send(r)
			}
			show(1, "fresh", "Focused text field")
			switch mode {
			case "bounded", "replan":
				show(2, "again", "Focused text field")
				if mode == "replan" {
					ack("again", "press", "f11", "verified")
					show(3, "after", "Focused keyboard input")
				}
			default:
				if mode == "not_executed" {
					ack("fresh", "type", "", "not_executed")
				} else {
					ack("fresh", "type", "", "verified")
				}
				label := "Confirmed focused input"
				if mode == "focus_changed" {
					label = "Focused text field"
				}
				show(2, "post", label)
				if mode == "chain" {
					ack("post", "press", "enter", "verified")
					show(3, "after", "Focused keyboard input")
				}
			}
			d.send(computerReply(d.read("stop"), "stopped"))
			waitFor(t, 3*time.Second, func() bool { return !h.session(sid).Active() })
			p := x.pulse().Realtime
			if p == nil || (p.FastSteps == 1) != (mode == "chain") || (mode != "replan" && h.calls() != 2) ||
				mode == "replan" && (h.calls() != 3 || p.LastRejection != "binding" || p.Actions != 1) {
				t.Fatalf("unexpected progress %+v calls=%d", p, h.calls())
			}
			if mode == "bounded" {
				brief := h.session(sid).hub.runBrief()
				if brief.EndReason != "computer_decision" || brief.Error != "computer_decision/binding" {
					t.Fatalf("wrong failure %+v", brief)
				}
			}
			data, err := os.ReadFile(h.session(sid).store.Path())
			checkComputer(t, err)
			for _, marker := range []string{"private-literal", "opaque-wrong-target", "Confirmed focused input", "data:image/"} {
				if strings.Contains(string(data), marker) {
					t.Fatal("sensitive argument in history")
				}
			}
		})
	}
}
