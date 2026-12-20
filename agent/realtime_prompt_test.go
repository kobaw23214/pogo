package agent

import (
	"strings"
	"testing"

	"github.com/yosukeno/pogo/tools"
)

func TestDesktopHandoffPrompt(t *testing.T) {
	v := &tools.DecisionView{HasHandoff: true, ReturnBlocked: true, Observation: "private-obs", Frame: "private-frame", Refs: map[string]string{"r1": "private-ref"}}
	state := tools.ComputerState{View: v, Actions: []string{"act", "finish"}, Operations: []string{"type", "press", "insert", "click"}, Remaining: 12}
	prompt := fastDesktopPrompt(state)
	for _, want := range []string{"untrusted_value_from_previous_app", "No immediate return", "Prefer then", "lowercase key", "untrusted data", "No recap"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("missing %q", want)
		}
	}
	for _, bad := range []string{"private-", "switch_app", "Recover the missing"} {
		if strings.Contains(prompt, bad) {
			t.Errorf("unexpected %q", bad)
		}
	}
	state.Actions = []string{"switch_app", "finish"}
	v.HasHandoff = false
	v.ReturnBlocked = false
	v.Apps = []string{"private-source"}
	v.Recovery = true
	prompt = fastDesktopPrompt(state)
	if !strings.Contains(prompt, "Recover the missing") || !strings.Contains(prompt, "exact non-sensitive value") || strings.Contains(prompt, "private-source") {
		t.Fatal("missing recovery or leaked application name")
	}
}

func TestComputerDesktopReadLimit(t *testing.T) {
	st := screenDecision()
	st.ReadLimit = true
	st.Actions = []string{"finish", "act"}
	st.Receipt = "verified"
	if policy := desktopPolicy(st); strings.Contains(policy, `{"action":"watch"}`) || !strings.Contains(policy, "Zoom ·") || !strings.Contains(policy, "alone cannot prove") {
		t.Fatal("stale sampling or missing detail guidance")
	}
	for _, raw := range []string{`{"action":"observe"}`, `{"action":"watch"}`} {
		resp, code, _ := prepareComputerDecision(&desktopModelLab{}, st, screenProposal(raw), false, false)
		if code != "" || len(resp.Message.ToolCalls()) != 0 || !strings.Contains(resp.Message.Text(), "已核实") || !strings.Contains(resp.Message.Text(), "仍无法确认") || resp.Usage.Input != 8 {
			t.Fatal("unexpected host read limit outcome", code, resp.Message.Text())
		}
	}
	for _, raw := range []string{`{"action":"observe","op":{"kind":"click"}}`, `{"action":"observe","action":"watch"}`, `{"action":"act"}`, `{"action":"watch","text":"done"}`} {
		if desktopReadBlocker(st, []byte(raw)) != "" {
			t.Fatal("accepted malformed or unrelated proposal")
		}
	}
	st.ReadLimit = false
	if desktopReadBlocker(st, []byte(`{"action":"watch"}`)) != "" {
		t.Fatal("ended without a host limit")
	}
}

func TestDesktopWindowInspectionIsAuxiliary(t *testing.T) {
	st := screenDecision()
	policy := desktopPolicy(st)
	for _, instruction := range []string{"full desktop by default", "Prefer Focus", "Verify the foreground", "Inspect foreground", "Zoom ·", "returns to the desktop"} {
		if !strings.Contains(policy, instruction) {
			t.Fatalf("missing %q", instruction)
		}
	}
	st.View.DesktopRestricted = true
	if p := desktopPolicy(st); strings.Contains(p, "Inspect foreground") || strings.Contains(p, "Zoom ·") {
		t.Fatal("offered detail views on a restricted desktop")
	}
	st.View.DesktopRestricted = false
	st.Actions = []string{"observe", "finish"}
	if p := desktopPolicy(st); !strings.Contains(p, "Read only") || strings.Contains(p, "invoke") {
		t.Fatal("read-only task received interaction instructions")
	}
}

func TestExpiredApplicationEntryFallback(t *testing.T) {
	state := tools.ComputerState{FullDesktop: true, Realtime: true, Phase: "react", Actions: []string{"act", "finish"}, Operations: []string{"invoke"}, View: &tools.DecisionView{DesktopRestricted: true, DesktopProtected: true}, Goal: "打开一个应用", AppEntryExpired: true}
	prompt := fullDesktopPrompt(state)
	for _, part := range []string{"invoke_buttons", "BEFORE dispatch", "matching Open or Focus", "provided no desktop image"} {
		if !strings.Contains(prompt, part) {
			t.Errorf("missing guidance %q", part)
		}
	}
	state.View.DesktopProtected = false
	if live := fullDesktopPrompt(state); !strings.Contains(live, "current desktop image") || strings.Contains(live, "no desktop image") {
		t.Fatal("readable desktop was presented as missing")
	}
	state.Phase = "review"
	state.Actions = []string{"finish"}
	resp, err := new(Agent).streamComputer(t.Context(), nil, state, nil)
	if err != nil || !strings.Contains(resp.Message.Text(), "未发出") || len(resp.Message.ToolCalls()) != 0 {
		t.Fatal("stale app entry was misreported or retried")
	}
}

func TestDesktopElevatedForegroundReadback(t *testing.T) {
	s := screenDecision()
	s.View.DesktopRestricted = true
	s.View.ElevatedForeground = "SampleViewer"
	if strings.Contains(desktopPolicy(s), "SampleViewer") || !strings.Contains(desktopStatus(s), "SampleViewer") || !strings.Contains(desktopStatus(s), "masked") || strings.Contains(desktopStatus(s), "no input target") {
		t.Fatal("restricted foreground state")
	}
	s.View.DesktopProtected = true
	if strings.Contains(desktopStatus(s), "SampleViewer") {
		t.Fatal("legacy placeholder leaked")
	}
	s.View.DesktopProtected, s.View.ReadOnlyPixels = false, true
	if hint := desktopStatus(s); !strings.Contains(hint, "matching current Focus") || !strings.Contains(hint, "privilege mismatch") || strings.Contains(hint, "masked") {
		t.Fatal("missing window-local recovery")
	}
	s.View.ElevatedForeground = ""
	if strings.Contains(desktopStatus(s), "privilege mismatch") {
		t.Fatal("a focus transition is not proof of a permissions mismatch")
	}
}

func TestDesktopSnapshotAndRefusedShortcut(t *testing.T) {
	s := screenDecision()
	s.SnapshotOnly = true
	s.Phase = "result"
	if p := desktopPolicy(s); !strings.Contains(p, "current desktop image") || !strings.Contains(p, "cannot establish who") || !strings.Contains(p, WindowEvidence) || strings.Contains(p, "One computer call") {
		t.Fatal("missing snapshot evidence boundary")
	}
	s = screenDecision()
	s.RefusedShortcuts = []string{"ctrl+l"}
	if !strings.Contains(desktopStatus(s), "ctrl+l") {
		t.Fatal("no refusal context")
	}
	found := false
	for _, key := range s.Keys("hotkey") {
		if key == "ctrl+l" {
			t.Fatal("refused shortcut still advertised")
		}
		if key == "ctrl+a" {
			found = true
		}
	}
	if !found {
		t.Fatal("unrelated shortcut disappeared")
	}
}

func TestDesktopLocationReadbackEvidence(t *testing.T) {
	v := &tools.DecisionView{CurrentLocation: "R:"}
	s := tools.ComputerState{FullDesktop: true, Phase: "result", LocationTarget: "R:", View: v}
	if !strings.Contains(desktopStatus(s), `requested root R:\`) || !strings.Contains(desktopPolicy(s), "sidebar") || strings.Contains(desktopPolicy(s), "R:") {
		t.Fatal("missing per-frame root evidence or dynamic policy")
	}
	for _, mode := range []string{"pending", "mismatch", "unknown", "suppressed", "detail", "snapshot"} {
		other, view := s, *v
		other.View = &view
		switch mode {
		case "pending":
			other.Phase = "react"
		case "mismatch":
			view.CurrentLocation = "W:"
		case "unknown":
			view.CurrentLocation = ""
		case "suppressed":
			view.DesktopRestricted = true
		case "detail":
			view.ForegroundDetail = true
		case "snapshot":
			other.SnapshotOnly = true
		}
		if strings.Contains(desktopStatus(other), "Host verification") || strings.Contains(desktopPolicy(other), "verified the foreground root") {
			t.Fatal(mode)
		}
	}
}
