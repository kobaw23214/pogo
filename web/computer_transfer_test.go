package web

import (
	"testing"

	"github.com/yosukeno/pogo/computeruse/protocol"
	"github.com/yosukeno/pogo/tools"
)

func TestComputerTransferRebindGuards(t *testing.T) {
	edit := protocol.Node{Role: "Edit", Name: "Input", Actions: []string{"set_value"}, Ref: "e", Bounds: []int{0, 0, 40, 10}}
	button := protocol.Node{Role: "Button", Name: "Paint", Actions: []string{"invoke"}, Ref: "b", Bounds: []int{0, 20, 40, 10}}
	plan := tools.ComputerTransfer{Field: "Input", Button: "Paint"}
	start := func() workspace {
		return workspace{enabled: true, previous: "A", active: "B", memory: "number", transfer: &plan, view: &tools.DecisionView{Frame: "new", Observation: "o"}, nodes: []protocol.Node{edit, button}}
	}
	for _, nodes := range [][]protocol.Node{{edit}, {button}, {edit, edit, button}, {edit, button, button}, {}} {
		w := start()
		w.nodes = nodes
		if w.rebind() || w.next != nil || len(w.remaining) > 0 || w.transfer != nil {
			t.Fatal("unbound or ambiguous controls accepted")
		}
	}
	w := start()
	if !w.rebind() || w.next.Op.Kind != "type" || w.next.Op.Ref != "e" || w.next.Op.Text != "number" {
		t.Fatal("no fresh binding")
	}
	w.claimed = true
	op := *w.next
	if !w.admit(op) {
		t.Fatal("admission denied")
	}
	w.verified(op)
	w.nodes[1].Bounds = []int{5, 20, 40, 10}
	if w.rebind() || w.next != nil || w.reporting {
		t.Fatal("button moved")
	}
	w = start()
	w.discard()
	if !w.rebind() || w.next != nil || w.transfer != nil {
		t.Fatal("pause left pending commands")
	}
	w = start()
	w.reporting = true
	w.discard()
	w.clearFrame()
	if !w.reporting || w.admit(op) {
		t.Fatal("readback must stay read only")
	}
}
