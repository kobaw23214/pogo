package web

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	cu "github.com/yosukeno/pogo/computeruse"
	"github.com/yosukeno/pogo/computeruse/protocol"
	"github.com/yosukeno/pogo/tools"
)

func handoffView(t *testing.T, w *workspace, edit bool) string {
	t.Helper()
	var nodes []protocol.Node
	for _, app := range w.apps {
		n := protocol.Node{Ref: app, Name: app, Role: "ActiveApplication"}
		if app != w.active {
			n.Role, n.Actions = "SwitchTarget", []string{"invoke"}
		}
		nodes = append(nodes, n)
	}
	if edit {
		nodes = append(nodes, protocol.Node{Role: "Edit", Ref: "entry", Name: "Entry", Actions: []string{"set_value"}})
	}
	data, err := w.present(cu.Observation{ID: protocol.NewID(), Frame: &protocol.Frame{FrameID: protocol.NewID()}, Nodes: nodes})
	if err != nil || w.afterSwitch {
		t.Fatalf("unable to present current view: %v", err)
	}
	return string(data)
}

func handoffSwitch(t *testing.T, w *workspace, to, value string) {
	t.Helper()
	req := tools.ComputerRequest{Action: "switch_app", App: to, Text: value, Observation: w.view.Observation}
	if !w.admit(req) || w.active == to || w.afterSwitch {
		t.Fatal("switch denied or state changed before receipt")
	}
	w.verified(req)
	if !w.afterSwitch || w.active != to {
		t.Fatal("lost verified switch")
	}
}

func TestComputerWorkspaceHandoffRouting(t *testing.T) {
	w := workspace{enabled: true, apps: []string{"A", "B", "C"}, active: "A"}
	handoffView(t, &w, false)
	handoffSwitch(t, &w, "B", "0042")
	for i := 0; i < 2; i++ {
		data := handoffView(t, &w, true)
		if !w.view.HasHandoff || !w.view.ReturnBlocked || w.view.Recovery || !slices.Equal(w.view.Apps, []string{"C"}) ||
			!strings.Contains(data, `"previous_app":"A"`) || !strings.Contains(data, `"untrusted_value_from_previous_app":"0042"`) {
			t.Fatal("missing handoff or wrong destinations")
		}
		st := tools.ComputerState{Realtime: true, View: w.view, Actions: []string{"switch_app", "act", "finish"}}
		for _, app := range []string{"A", "C"} {
			req := tools.ComputerRequest{Action: "switch_app", App: app, Observation: w.view.Observation}
			raw, err := json.Marshal(req)
			checkComputer(t, err)
			_, err = tools.ValidateComputerCommand(raw, st)
			want := app == "C"
			if (err == nil) != want || w.admit(req) != want {
				t.Fatal("validator and gateway must both restrict the reverse switch only")
			}
		}
		// Invalidating stale references does not replenish travel.
		w.discard()
		w.clearFrame()
	}
	handoffView(t, &w, true)
	w.verified(tools.ComputerRequest{Action: "act", Op: &protocol.Operation{Kind: "type"}})
	data := handoffView(t, &w, true)
	if !slices.Contains(w.view.Apps, "A") || w.view.ReturnBlocked || !strings.Contains(data, "0042") {
		t.Fatal("verified edit did not allow a legitimate return or lost the value for the final answer")
	}
	handoffSwitch(t, &w, "A", "")
	if strings.Contains(handoffView(t, &w, false), "0042") {
		t.Fatal("stale value followed a return after a verified edit")
	}
}

func TestComputerWorkspaceHandoffRecovery(t *testing.T) {
	for _, value := range []string{"", "0021"} {
		w := workspace{enabled: true, apps: []string{"A", "B"}, active: "A"}
		handoffView(t, &w, false)
		handoffSwitch(t, &w, "B", "")
		handoffView(t, &w, true)
		if w.view.HasHandoff || w.view.ReturnBlocked || w.view.Recovery {
			t.Fatal("missing data must permit a source revisit")
		}
		handoffSwitch(t, &w, "A", "")
		handoffView(t, &w, false)
		if !w.view.Recovery || w.view.HasHandoff || w.view.ReturnBlocked {
			t.Fatal("source must have one opportunity to supply the missing value")
		}
		handoffSwitch(t, &w, "B", value)
		data := handoffView(t, &w, true)
		if w.view.Recovery || !w.view.ReturnBlocked || len(w.view.Apps) != 0 || w.view.HasHandoff != (value != "") ||
			strings.Contains(data, "untrusted_value_from_previous_app") != (value != "") ||
			w.admit(tools.ComputerRequest{Action: "switch_app", App: "A", Observation: w.view.Observation}) {
			t.Fatal("invented value or allowed a second recovery loop")
		}
	}
}

func TestComputerWorkspaceReadOnlyComparison(t *testing.T) {
	for _, reply := range []string{"", "B-value"} {
		w := workspace{enabled: true, apps: []string{"A", "B"}, active: "A"}
		handoffView(t, &w, false)
		handoffSwitch(t, &w, "B", "A-value")
		handoffView(t, &w, false)
		handoffSwitch(t, &w, "A", reply)
		data := handoffView(t, &w, false)
		if !strings.Contains(data, `"untrusted_prior_handoff":{"from":"A","to":"B","value":"A-value"}`) ||
			w.view.HasHandoff != (reply != "") || strings.Contains(data, "untrusted_value_from_previous_app") != (reply != "") {
			t.Fatal("comparison lost provenance or confused a prior with a fresh reading")
		}
		handoffSwitch(t, &w, "B", "")
		data = handoffView(t, &w, false)
		if strings.Contains(data, "A-value") || w.view.HasHandoff || !w.view.ReturnBlocked {
			t.Fatal("previously carried value propagated past one return or loop was not blocked")
		}
		w.forgetHandoff()
		data = handoffView(t, &w, false)
		if strings.Contains(data, "B-value") || strings.Contains(data, "previous_app") || w.view.ReturnBlocked || w.active != "B" {
			t.Fatal("interruption must clear transfer state and retain the verified foreground")
		}
	}
}
