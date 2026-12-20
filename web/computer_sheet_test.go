package web

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/yosukeno/pogo/computeruse/protocol"
	"github.com/yosukeno/pogo/llm"
)

func sheetDecision(id, args string) llm.Response {
	r := toolTurn("computer", args)
	r.Message.Content[0].ID = id
	return r
}

func startSheetTask(t *testing.T, follow ...llm.Response) (*liveLab, *studioCapture) {
	t.Helper()
	d := newComputerLab(t)
	batch := sheetDecision("sheet_batch", `{"action":"fill_cells","sheet":{"cells":[{"address":"A2","text":"茉莉花茶"},{"address":"B2","text":"3"}],"save":true}}`)
	h, cap := newStudioHarness(t, append([]llm.Response{batch}, follow...), d.enable)
	d.connectV4(h)
	a, sid := computerSession(t, h)
	admission := admitComputer(t, h, sid, "请用电脑编辑前台 Excel，A2 改成茉莉花茶，B2 改成3，保存工作簿。")
	if admission.Computer == nil || !admission.Computer.Control || admission.Computer.Visual || admission.Computer.Device != d.device {
		t.Fatal("expected a single non-visual Excel editing task")
	}
	d.openControl()
	d.grant(a, sid, "tree", "set_value", "invoke")
	return &liveLab{d, h, sid, admission.Computer.Ticket}, cap
}

// Mirror the adapter's dynamic action list. Save is a label with no action
// until the first verified edit. Each edited field then loses set_value.
func sheetView(t *testing.T, x *liveLab, id string, edited int) protocol.Message {
	t.Helper()
	q := x.read("observe")
	if q.Mode != "semantic" || q.Window != "window" {
		t.Fatal("unexpected Excel observation")
	}
	r := computerReply(q, "observed")
	r.Window, r.Observation, r.ValidMS = q.Window, id, 10000
	r.Nodes = []protocol.Node{
		{Ref: id + "a", Role: "ExcelCell", Name: "单元格 A2", Actions: []string{"set_value"}},
		{Ref: id + "b", Role: "ExcelCell", Name: "单元格 B2", Actions: []string{"set_value"}},
		{Ref: id + "save", Role: "ExcelSave", Name: "保存工作簿", Actions: []string{}},
	}
	if edited > 0 {
		r.Nodes[2].Actions = []string{"invoke"}
	}
	for i := 0; i < edited; i++ {
		r.Nodes[i].Actions = []string{}
	}
	return r
}

func TestComputerSheetPauseSteerResume(t *testing.T) {
	const edit = "保留 A2，取消后续写入和保存。重新查看后结束。"
	x, cap := startSheetTask(t, sheetDecision("sheet_refresh", `{"action":"observe"}`),
		sheetDecision("sheet_finish", `{"action":"finish","text":"保留第一项，已取消剩余操作。"}`))
	x.send(sheetView(t, x, "first", 0))
	q := x.read("act")
	if q.Seq != 1 || q.Observation != "first" || q.Op.Kind != "set_value" || q.Op.Ref != "firsta" || q.Op.Text != "茉莉花茶" {
		t.Fatal("unexpected first edit")
	}
	// Let Windows accept the first act. Trigger pause before acknowledging
	// the result, making the boundary deterministic even on a fast loopback.
	x.send(computerReply(q, "accepted"))
	if r := x.command(1, "pause", "", 200); r.State != "pausing" {
		t.Fatal(r)
	}
	done := computerReply(q, "result")
	done.Status, done.Evidence = "verified", "ui_state"
	x.send(done)
	x.ack("pause") // Any next substep instead of lease.control fails here.
	x.wait("paused", 3)
	if r := x.pulse(); r.LastAction != "verified" {
		t.Fatal("first receipt lost on pause")
	}
	if r := x.command(3, "steer", edit, 200); r.State != "paused" || r.Edits != 1 || r.Revision != 4 {
		t.Fatal(r)
	}
	if _, _, history, _ := cap.snapshot(); len(history) != 1 {
		t.Fatal("requested a decision during pause")
	}
	x.command(4, "resume", "", 200)
	x.ack("resume")
	fresh := sheetView(t, x, "postPause", 1)
	if fresh.Lease != q.Lease || fresh.Fence != q.Fence {
		t.Fatal("resume unexpectedly opened another grant")
	}
	if _, _, history, _ := cap.snapshot(); len(history) != 2 || !strings.Contains(studioBody(history[1]), edit) {
		t.Fatal("the post-resume read must be a new decision from the corrected goal")
	}
	x.send(fresh)
	// The fresh view would allow B2 and Save. Any leaked old plan, retry
	// of the first cell, or implicit save would dispatch act before stop.
	x.send(computerReply(x.read("stop"), "stopped"))
	s := x.h.session(x.sid)
	waitFor(t, 3*time.Second, func() bool { return !s.Active() && x.pulse().State == "stopped" })
	_, _, history, _ := cap.snapshot()
	if len(history) != 3 || !strings.Contains(studioBody(history[2]), "postPauseb") || strings.Contains(studioBody(history[2]), "firstb") {
		t.Fatal("final decision needs the fresh view only")
	}
	raw, err := os.ReadFile(s.store.Path())
	checkComputer(t, err)
	if !strings.Contains(string(raw), edit) || !strings.Contains(string(raw), "已取消剩余操作") ||
		strings.Contains(string(raw), x.ticket) || strings.Contains(string(raw), "postPauseb") {
		t.Fatal("missing correction or final answer, or private data escaped")
	}
	var catalog struct{ Devices []computerRow }
	computerRead(t, x.h.do("GET", "/api/computers", ""), 200, &catalog)
	if len(catalog.Devices) != 1 {
		t.Fatal("expected one device")
	}
	d := catalog.Devices[0]
	if !d.Managed || d.Busy || d.ControlConnected || d.Pending != 0 || d.Active != nil || len(d.History) != 5 ||
		d.History[0].State != "stopped" || d.History[1].State != "resumed" || d.History[2].State != "paused" ||
		d.History[3].Action != "set_value" || d.History[3].Status != "verified" || d.History[4].State != "active" {
		t.Fatalf("unexpected state or receipts after paused edit: %+v", d.History)
	}
}

// One model decision drives the whole verified edit chain. Every operation
// still needs its own observation and durable receipt.
func TestComputerSheetBatchVerifiedSave(t *testing.T) {
	x, cap := startSheetTask(t, sheetDecision("sheet_finish", `{"action":"finish","text":"两项填写已核实，保存完成。"}`))
	ids := map[string]bool{}
	for i, step := range []struct{ view, field, kind, text string }{
		{"one", "a", "set_value", "茉莉花茶"},
		{"two", "b", "set_value", "3"},
		{"three", "save", "invoke", ""},
	} {
		x.send(sheetView(t, x, step.view, i))
		q := x.read("act")
		if q.Seq != int64(i+1) || ids[q.ActionID] || q.Observation != step.view || q.Op.Ref != step.view+step.field ||
			q.Op.Kind != step.kind || q.Op.Text != step.text {
			t.Fatalf("wrong binding, sequence or repeated action at step %d", i+1)
		}
		ids[q.ActionID] = true
		x.send(computerReply(q, "accepted"))
		done := computerReply(q, "result")
		done.Status, done.Evidence = "verified", "ui_state"
		x.send(done)
	}
	x.send(computerReply(x.read("stop"), "stopped"))
	waitFor(t, 3*time.Second, func() bool { return !x.h.session(x.sid).Active() && x.pulse().State == "stopped" })
	_, _, history, _ := cap.snapshot()
	if len(history) != 2 || !strings.Contains(studioBody(history[1]), "Verified 2 of 2 cells") ||
		!strings.Contains(studioBody(history[1]), "Save verified: true") {
		t.Fatal("batch and save need exactly one decision and one verified final report")
	}
}

func TestComputerSheetRequireExcelAdapter(t *testing.T) {
	for _, tc := range []struct {
		label string
		index int
		role  string
	}{
		{"second field", 1, "Edit"},
		{"save", 2, "Button"},
	} {
		t.Run(tc.label, func(t *testing.T) {
			x, _ := startSheetTask(t, sheetDecision("sheet_finish", `{"action":"finish","text":"目标不符合要求，已停止。"}`))
			view := sheetView(t, x, "lookalike", 0)
			// A UIA node with the right label and action but no Excel
			// adapter role must fail preflight before the first A2 edit.
			view.Nodes[tc.index].Role = tc.role
			x.send(view)
			x.send(computerReply(x.read("stop"), "stopped"))
			waitFor(t, 3*time.Second, func() bool { return !x.h.session(x.sid).Active() && x.pulse().State == "stopped" })
			if x.pulse().LastAction != "" {
				t.Fatal("non-Excel match caused a partial edit")
			}
		})
	}
}
