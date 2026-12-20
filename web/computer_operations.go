package web

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"time"

	cu "github.com/yosukeno/pogo/computeruse"
	"github.com/yosukeno/pogo/computeruse/protocol"
	"github.com/yosukeno/pogo/tools"
)

// A pause drains at most one already-admitted call. Every substep of a
// compound command must pass admission again, including after observing.
func (t *computerTask) checkStep(ctx context.Context) error {
	if ctx.Err() != nil || !t.authorized() {
		return cu.ErrDenied
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.ctx.Err() != nil || !time.Now().Before(t.expires) {
		return cu.ErrExpired
	}
	if t.obsoleteLocked() {
		return errObsoleteComputerCall
	}
	return nil
}

func (t *computerTask) checkedAction(ctx context.Context, lease *cu.Lease, id string, op protocol.Operation) (tools.Result, error) {
	return t.checkedRequest(ctx, lease, tools.ComputerRequest{Action: "act", Observation: id, Op: &op})
}

func (t *computerTask) checkedRequest(ctx context.Context, lease *cu.Lease, req tools.ComputerRequest) (tools.Result, error) {
	if err := t.checkStep(ctx); err != nil {
		return tools.Result{}, err
	}
	op := *req.Op
	// A pause can retire the frame while its admitted action is in flight.
	t.mu.Lock()
	location := t.workspace.navigation.allows(req)
	t.mu.Unlock()
	r, err := lease.Act(ctx, req.Observation, op)
	t.mu.Lock()
	if location && (r.Status == "verified" || r.Status == "not_executed") && t.lease == lease && !t.obsoleteLocked() {
		t.workspace.navigation.attempted = true
	}
	if isWindowBatch(lease) && t.lease == lease && t.workspace.batch.enabled {
		b := &t.workspace.batch
		if r.Status == "verified" && r.Evidence == "ui_state" && err == nil && b.confirmed < b.initial {
			b.confirmed++
		} else if !(errors.Is(err, cu.ErrStale) && r.ActionID == "" && r.Status == "") {
			b.terminal = "blocked"
		}
	}
	t.live.lastAction = r.Status
	t.workspace.appEntryExpired = false
	t.driver.result = r.Status
	if t.realtime != nil {
		if r.Status != "verified" {
			t.workspace.discard()
		}
		if errors.Is(err, cu.ErrStale) && r.ActionID == "" && r.Status == "" {
			t.realtime.StaleBeforeDispatch()
			t.noteExpiredActionLocked(op)
			t.desktopRefreshLocked()
		} else if t.vision.fullDesktop && err == nil && r.ActionID != "" && t.lease == lease &&
			t.ctx.Err() == nil && !t.obsoleteLocked() && t.workspace.nonDeliveries < 2 &&
			lease.RemoteStopReason() == "" && t.realtime.ReobserveRefusal(r.Status) {
			t.workspace.refusedRoute(op)
			if op.Kind == "press" || op.Kind == "hotkey" {
				t.workspace.pointerFallback = true
				if r.Status == "not_executed" {
					t.workspace.history.refuseShortcut(op, t.workspace.nodes)
				}
			}
			t.workspace.nonDeliveries++
			t.driver.progress = append(t.driver.progress, "Device confirmed no input was delivered. Check the current target and choose a different approach, or finish. Do not assume success.")
		} else {
			t.realtime.Receipt(r.Status)
		}
	}
	if r.Status != "" {
		name := op.Kind
		if req.Action == "switch_app" {
			name = "switch_app"
		}
		if r.Status == "verified" && t.ctx.Err() == nil && t.workspace.enabled {
			t.workspace.history.verifyClick = t.workspace.pointerFallback && (op.Kind == "click" || op.Kind == "double_click")
			t.workspace.replannedStep = false
			if t.workspace.pointerFallback {
				// An inspect or zoom changes only our view. Restore keyboard
				// choices after actual navigation, never on another read.
				switch op.Kind {
				case "click", "double_click", "right_click":
					t.workspace.pointerFallback = false
				case "invoke":
					for _, n := range t.workspace.nodes {
						if n.Ref == op.Ref && !desktopDetail(n.Name) {
							t.workspace.pointerFallback = false
							break
						}
					}
				}
			}
			t.workspace.verified(req)
			// Pause can drain an already-admitted switch. Keep the
			// verified active app, never reintroduce cleared values.
			if t.live.hold != nil {
				t.workspace.forgetHandoff()
			}
		}
		if appControl(t.driver.command.Action) {
			name = t.driver.command.Action
		}
		t.recordComputer("action", name, r.Status)
		if t.driver.enabled {
			if t.vision.fullDesktop && r.Status == "verified" && t.ctx.Err() == nil {
				name = t.workspace.verifiedDesktopStep(op)
				if step := t.workspace.history.verified(op, t.workspace.nodes); step != "" {
					name = step
				}
			}
			t.driver.progress = append(t.driver.progress, name+" "+r.Status)
		}
	}
	t.mu.Unlock()
	details := map[string]any{"status": r.Status, "action_id": r.ActionID}
	if isWindowBatch(lease) && r.Status != "" {
		details["control_route"] = "window_close"
		if action := lease.WindowAction(); action != "" {
			details["control_route"] = action
		}
	}
	if location && r.Status != "" {
		details["control_route"] = "location"
	}
	if k := desktopControl(op); t.vision.fullDesktop && k != "" && r.Status != "" {
		details["control_key"] = k
	}
	if err != nil {
		if errors.Is(err, cu.ErrUnknown) {
			t.stop()
			return tools.Result{Details: details}, errors.New("操作已发出，未能核实结果。本次任务已停止，不会重复执行。")
		}
		return tools.Result{}, err
	}
	message := "Action outcome: " + r.Status + ". Observe again to verify."
	if appControl(t.driver.command.Action) {
		message = "Application action result: " + r.Status + ". Do not retry. Only verified proves success."
		if r.Status == "verified" {
			if t.driver.command.Action == "focus_window" {
				message = "Verified that the chosen application is in the foreground."
			} else {
				message = "Verified that Notepad opened. This does not establish foreground focus."
			}
		}
	}
	return tools.Result{Text: message, Details: details}, nil
}

func (t *computerTask) waitForControl(ctx context.Context, lease *cu.Lease, field string) (cu.Observation, error) {
	// No background polling or repeated model calls. Return the very view
	// that matched so an action can still use its single-use reference.
	until := time.Now().Add(3 * time.Second)
	for i := 0; i < 7; i++ {
		if err := t.checkStep(ctx); err != nil {
			return cu.Observation{}, err
		}
		o, err := lease.Observe(ctx)
		if err != nil {
			return cu.Observation{}, err
		}
		if slices.ContainsFunc(o.Nodes, func(n protocol.Node) bool { return n.Name == field }) {
			return o, nil
		}
		if i == 6 || time.Until(until) < 300*time.Millisecond {
			break
		}
		select {
		case <-ctx.Done():
			return cu.Observation{}, ctx.Err()
		case <-time.After(300 * time.Millisecond):
		}
	}
	return cu.Observation{}, errors.New("Requested control was not observed within the polling budget. No action sent.")
}

var (
	requestSave = regexp.MustCompile(`(?i)保存|\bsave\b`)
	forbidSave  = regexp.MustCompile(`(?i)另存|副本|保存为|保存到|\bsave (?:as|a copy)\b|(?:不|别|勿|禁止|无需|取消|不用|不必|暂停|停止).{0,6}保存|(?:don't|do not|no|without|never)\s+sav`)
)

// A macro can only bind literal address/value pairs supplied together by
// the user. Do not concatenate observations, old tasks or superseded goals.
func (t *computerTask) allowsCells(sheet *tools.ComputerSheet) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if sheet == nil || !t.driver.enabled || !t.control {
		return false
	}
	source := t.prompt
	if n := len(t.driver.edits); n != 0 {
		source = t.driver.edits[n-1]
	}
	if sheet.Save && (!requestSave.MatchString(source) || forbidSave.MatchString(source)) {
		return false
	}
	for _, cell := range sheet.Cells {
		pair := regexp.MustCompile(`(?:^|[^a-zA-Z0-9])(?i:` + regexp.QuoteMeta(cell.Address) + `)[”"’']?\s*(?:设置为|写入|填入|改为|改成|修改为|填写|填|设为|输入|=|：|:|to|with)\s*[“"'‘]?` + regexp.QuoteMeta(cell.Text) + `(?:$|[”"'’、，,。!！;；\n]|\.$|\s+(?:然后|并|再|and\b|then\b|保存|save\b)|并保存|然后保存)`)
		if !pair.MatchString(source) {
			return false
		}
	}
	return true
}

func (t *computerTask) fillCells(ctx context.Context, l *cu.Lease, sheet *tools.ComputerSheet) (tools.Result, error) {
	verified := 0
	saved := false
	result := func(err error) (tools.Result, error) {
		status := "verified"
		if err != nil {
			status = "incomplete"
		}
		return tools.Result{Text: fmt.Sprintf("Verified %d of %d cells. Save verified: %t. Do not replay verified or uncertain operations.", verified, len(sheet.Cells), saved), Details: map[string]any{"action": "fill_cells", "status": status, "verified": verified, "saved": saved}}, err
	}
	for i := 0; i <= len(sheet.Cells); i++ {
		save := i == len(sheet.Cells)
		if save && !sheet.Save {
			break
		}
		if err := t.checkStep(ctx); err != nil {
			return result(err)
		}
		o, err := l.Observe(ctx)
		if err != nil {
			return result(err)
		}
		// Preflight all requested controls before the first edit, then bind
		// each operation to a new, complete observation of this same worksheet.
		if i == 0 {
			for _, cell := range sheet.Cells {
				if _, err := uniqueControl(o, "单元格 "+cell.Address, "ExcelCell", "set_value"); err != nil {
					return result(err)
				}
			}
			if sheet.Save && !slices.ContainsFunc(o.Nodes, func(n protocol.Node) bool { return n.Role == "ExcelSave" && n.Name == "保存工作簿" }) {
				return result(cu.ErrDenied)
			}
		}
		label, role, kind, text := "保存工作簿", "ExcelSave", "invoke", ""
		if !save {
			cell := sheet.Cells[i]
			label, role, kind, text = "单元格 "+cell.Address, "ExcelCell", "set_value", cell.Text
		}
		ref, err := uniqueControl(o, label, role, kind)
		if err != nil {
			return result(err)
		}
		res, err := t.checkedAction(ctx, l, o.ID, protocol.Operation{Kind: kind, Ref: ref, Text: text})
		if err != nil {
			return result(err)
		}
		if res.Details.(map[string]any)["status"] != "verified" {
			return result(errors.New("Operation was not verified. Stop this task and do not repeat the action."))
		}
		if save {
			saved = true
		} else {
			verified++
		}
	}
	return result(nil)
}
