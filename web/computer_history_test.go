package web

import (
	cu "github.com/yosukeno/pogo/computeruse"
	"github.com/yosukeno/pogo/computeruse/protocol"
	"github.com/yosukeno/pogo/tools"
	"strings"
	"testing"
)

func TestComputerDesktopHistory(t *testing.T) {
	w := workspace{enabled: true, desktop: true}
	nodes := []protocol.Node{{Ref: "surface", Role: "Text", Name: "untrusted"}, {Ref: "screen_mode", Role: "Text", Name: "Monitor filled"}}
	if _, err := w.present(cu.Observation{ID: "frame", Frame: &protocol.Frame{FrameID: "id", Width: 500, Height: 300}, Nodes: nodes}); err != nil || w.view.ScreenMode != "Monitor filled" {
		t.Fatal(err, w.view)
	}
	op := protocol.Operation{Kind: "press", Key: "f11"}
	var h desktopHistory
	if h.repeated(op, nodes) {
		t.Fatal()
	}
	h.verified(op, nodes)
	if !h.repeated(op, nodes) {
		t.Fatal("immediate toggle")
	}
	nodes[0].Name = "different"
	if h.repeated(op, nodes) {
		t.Fatal("unrelated foreground")
	}
	literal := protocol.Operation{Kind: "type", Text: "https://example.invalid/opaque"}
	for i := 0; i < 2; i++ {
		if h.repeated(literal, nodes) {
			t.Fatal(i)
		}
		if strings.Contains(h.verified(literal, nodes), "opaque") {
			t.Fatal("leak")
		}
		h.verified(protocol.Operation{Kind: "press", Key: "enter"}, nodes)
		h.verified(protocol.Operation{Kind: "hotkey", Key: "ctrl+l"}, nodes)
	}
	if !h.repeated(literal, nodes) || desktopControl(literal) != "" {
		t.Fatal("repeated navigation")
	}
	literal.Text += "2"
	if h.repeated(literal, nodes) {
		t.Fatal("new address")
	}
}

func TestDesktopRefusedShortcutAfterClick(t *testing.T) {
	view := func(name string) []protocol.Node { return []protocol.Node{{Ref: "surface", Role: "Text", Name: name}} }
	before := view("Desktop · Sample · first")
	after := view("Desktop · Sample · another")
	other := view("Desktop · Different · first")
	zoom := view("Foreground detail · Zoom · center · Sample · another")
	key := protocol.Operation{Kind: "hotkey", Key: "ctrl+l"}
	var h desktopHistory
	h.refuseShortcut(key, before)
	h.verified(protocol.Operation{Kind: "click"}, before)
	h.refuseShortcut(key, after)
	h.refuseShortcut(protocol.Operation{Kind: "type", Text: "private"}, before)
	h.refuseShortcut(protocol.Operation{Kind: "hotkey", Key: "unknown"}, before)
	for _, nodes := range [][]protocol.Node{before, after, zoom} {
		denied := h.refusedShortcuts(nodes)
		if len(denied) != 1 || denied[0] != key.Key {
			t.Fatalf("lost shortcut refusal: %v", denied)
		}
		denied[0] = "must not change history"
	}
	if len(h.refusedShortcuts(other)) > 0 || len(new(desktopHistory).refusedShortcuts(before)) > 0 {
		t.Fatal("refusal leaked across apps or tasks")
	}
}

func TestDesktopKeyRecoveryBudget(t *testing.T) {
	view := func(name string) []protocol.Node {
		return []protocol.Node{{Ref: "surface", Role: "Text", Name: "Desktop · " + name + " · screen"}}
	}
	a, b := view("AppA"), view("AppB")
	w := workspace{}
	v := &tools.DecisionView{}
	for i := 0; i < 4; i++ {
		if !w.canReplan("key_unavailable") {
			t.Fatal("progress exhausted budget", i)
		}
		w.history.rejectKey(a, "before")
		w.replans++
		if w.history.preferPointer(a, v) != (i >= 1) || w.history.preferPointer(b, v) || w.history.preferPointer(a, &tools.DecisionView{DesktopField: true}) {
			t.Fatal("wrong keyboard scope")
		}
		w.history.finishKeyFallback("after", true)
		w.history.finishKeyFallback("other", true)
		if w.history.recoveredKeys != i+1 {
			t.Fatal("duplicate credit")
		}
	}
	if w.canReplan("binding") {
		t.Fatal("unrelated rejection used key credit")
	}
	w.replans = 6
	if w.canReplan("key_unavailable") {
		t.Fatal("missing hard ceiling")
	}
	for _, sample := range []struct {
		after   string
		clicked bool
	}{{"before", true}, {"", true}, {"other", false}} {
		empty := workspace{replans: 3}
		empty.history.rejectKey(a, "before")
		empty.history.finishKeyFallback(sample.after, sample.clicked)
		if empty.canReplan("key_unavailable") {
			t.Fatal("unverified progress")
		}
	}
}

func TestDesktopCurrentAppDoesNotOfferRelaunch(t *testing.T) {
	w := workspace{enabled: true, desktop: true}
	nodes := []protocol.Node{
		{Ref: "surface", Role: "Text", Name: "Desktop · Sample Studio · A document"},
		{Ref: "open", Name: "Open · sample studio", Role: "Button", Actions: []string{"invoke"}},
		{Ref: "other", Name: "Open · Sample Studio Pro", Role: "Button", Actions: []string{"invoke"}},
		{Ref: "focus", Name: "Focus · Sample Studio · Other document", Role: "Button", Actions: []string{"invoke"}},
	}
	observe := func() string {
		data, err := w.present(cu.Observation{ID: "observation", Frame: &protocol.Frame{FrameID: "current", Width: 500, Height: 300}, Nodes: nodes})
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	data := observe()
	if strings.Contains(data, "Open · sample studio") || !strings.Contains(data, "Open · Sample Studio Pro") || !strings.Contains(data, "Focus · Sample Studio · Other document") {
		t.Fatal("must suppress only exact relaunches", data)
	}
	for _, ref := range w.view.Refs {
		if ref == "open" {
			t.Fatal("stale launcher retained a reference")
		}
	}
	nodes[0].Name = "Desktop · Another Tool · Sample Studio"
	if !strings.Contains(observe(), "Open · sample studio") {
		t.Fatal("a document title must not suppress an application")
	}
}

func TestDesktopPendingInputSurvivesReadingDetail(t *testing.T) {
	var h desktopHistory
	nodes := []protocol.Node{
		{Ref: "surface", Role: "Text", Name: "Desktop · Sample · Start"},
		{Ref: "zoom", Role: "Button", Name: "Zoom · center", Actions: []string{"invoke"}},
	}
	text := protocol.Operation{Kind: "type", Text: "example input"}
	h.verified(text, nodes)
	h.verified(protocol.Operation{Kind: "invoke", Ref: "zoom"}, nodes)
	h.verified(protocol.Operation{Kind: "move"}, nodes)
	if !h.repeated(text, nodes) {
		t.Fatal("a detail or move allowed duplicate typing")
	}
	if h.repeated(protocol.Operation{Kind: "type", Text: "new input"}, nodes) {
		t.Fatal("new input blocked")
	}
	if h.repeated(protocol.Operation{Kind: "press", Key: "enter"}, nodes) {
		t.Fatal("an unrelated key was blocked")
	}
	h.verified(protocol.Operation{Kind: "click"}, nodes)
	if h.repeated(text, nodes) {
		t.Fatal("a new field kept a pending literal")
	}
}
