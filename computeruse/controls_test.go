package computeruse

import (
	"errors"
	"github.com/yosukeno/pogo/computeruse/protocol"
	"testing"
)

func TestControlVersionAndNodeScope(t *testing.T) {
	for _, v := range []string{"pogo-win/7", "pogo-win-test/7", "pogo-win/8", "pogo-win-test/8", "pogo-win/9", "pogo-win-test/9", "pogo-win/10", "pogo-win-test/10", "pogo-win/11", "pogo-win-test/11", "pogo-win/12", "pogo-win-test/12", "pogo-win/13", "pogo-win-test/13", "pogo-win/14", "pogo-win-test/14", "pogo-win/15", "pogo-win-test/15", "pogo-win/16", "pogo-win-test/16", "pogo-win/17", "pogo-win-test/17", "pogo-win/18", "pogo-win-test/18", "pogo-win/19", "pogo-win-test/19", "pogo-win/20", "pogo-win-test/20"} {
		if !SupportsControls(v) || !SupportsWorkspace(v) || !SupportsRealtime(v) || !SupportsDesktop(v) {
			t.Fatalf("missing v7 feature for %q", v)
		}
	}
	for _, v := range []string{"", "pogo-win/6", "pogo-win-test/6", "pogo-win/7.0", "pogo-win/07", "pogo-win/70", "pogo-win-test/7 ", "pogo-win/21"} {
		if SupportsControls(v) {
			t.Fatalf("unexpected v7 features for %q", v)
		}
	}
	caps := []string{"tree", "image", "invoke", "set_value"}
	bounds := []int{1, 2, 3, 4}
	for _, test := range []struct {
		role, state string
		actions     []string
	}{
		{"CheckBox", "checked", []string{"check", "uncheck"}},
		{"CheckBox", "unchecked", []string{"check", "uncheck"}},
		{"RadioButton", "selected", []string{"select"}},
		{"ListItem", "unselected", []string{"select"}},
		{"Edit", "", []string{"set_value", "focus"}},
	} {
		n := protocol.Node{Role: test.role, State: test.state, Actions: test.actions, Bounds: bounds}
		if !validControlNode(n, caps, true) || validControlNode(n, caps, false) ||
			validControlNode(n, []string{"tree", "image"}, true) {
			t.Fatalf("incorrect scope for %+v", n)
		}
		if n.State != "" {
			readOnly := n
			readOnly.Actions = nil
			if !validControlNode(readOnly, []string{"tree", "image"}, true) {
				t.Fatal("read-only state rejected")
			}
		}
		for _, mutate := range []func(*protocol.Node){
			func(n *protocol.Node) { n.Bounds = nil },
			func(n *protocol.Node) { n.Role = "Button" },
			func(n *protocol.Node) { n.State = "unknown" },
			func(n *protocol.Node) {
				if n.Role == "Edit" {
					n.Actions = []string{"focus"}
				} else {
					n.Actions = []string{"invoke"}
				}
			},
		} {
			bad := n
			mutate(&bad)
			if validControlNode(bad, caps, true) {
				t.Fatalf("accepted malformed %+v", bad)
			}
		}
	}
}

func TestRealtimeControlBindings(t *testing.T) {
	r := newRealtimeLab(t, "pogo-win/7")
	checkLab(t, r.acquire([]string{"tree", "image", "invoke", "set_value"}))
	nodes := []protocol.Node{
		{Role: "CheckBox", Ref: "box", Name: "Option", State: "unchecked", Actions: []string{"check", "uncheck"}, Bounds: []int{0, 0, 3, 3}},
		{Role: "RadioButton", Ref: "choice", Name: "Small", State: "selected", Actions: []string{"select"}, Bounds: []int{0, 3, 3, 3}},
		{Role: "ListItem", Ref: "one", Name: "One", State: "unselected", Actions: []string{"select"}, Bounds: []int{0, 6, 3, 3}},
		{Role: "Edit", Ref: "name", Name: "Title", Actions: []string{"set_value", "focus"}, Bounds: []int{0, 9, 3, 3}},
	}
	var previous string
	for i, op := range []protocol.Operation{
		{Kind: "check", Ref: "box"}, {Kind: "uncheck", Ref: "box"}, {Kind: "select", Ref: "choice"}, {Kind: "select", Ref: "one"}, {Kind: "focus", Ref: "name"},
	} {
		view, err := r.observe(int64(i+1), nil, nodes...)
		checkLab(t, err)
		if view.Nodes[len(view.Nodes)-4].State != nodes[0].State {
			t.Fatal("lost state")
		}
		if previous != "" {
			if _, err := r.lease.Act(r.ctx, previous, op); !errors.Is(err, ErrStale) {
				t.Fatalf("old view accepted: %v", err)
			}
		}
		previous = view.ID
		for _, bad := range []protocol.Operation{{Kind: "invoke", Ref: "box"}, {Kind: "check", Ref: "button"}, {Kind: "focus", Ref: "field"}, {Kind: "select", Ref: "name"}} {
			if _, err := r.lease.Act(r.ctx, view.ID, bad); !errors.Is(err, ErrDenied) {
				t.Fatalf("wrong binding accepted: %v", err)
			}
		}
		done := make(chan error, 1)
		go func() { _, err := r.lease.Act(r.ctx, view.ID, op); done <- err }()
		q := r.read(r.control, "act")
		if *q.Op != op {
			t.Fatal("payload changed")
		}
		r.send(r.control, rtReply(q, "accepted"))
		receipt := rtReply(q, "result")
		receipt.Status, receipt.Evidence = "verified", "ui_state"
		r.send(r.control, receipt)
		checkLab(t, <-done)
		if i == 0 {
			nodes[0].State = "checked"
		}
	}
	r.stop()
}
