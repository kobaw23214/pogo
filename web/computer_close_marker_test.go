package web

import (
	"github.com/yosukeno/pogo/computeruse/protocol"
	"testing"
)

func TestComputerClosedMarker(t *testing.T) {
	n := []protocol.Node{{Ref: "surface", Role: "Text", Name: "Desktop · No stable foreground"}, {Ref: "desktop_restricted", Role: "Text", Name: "Use Open or Focus only"}, {Ref: "previous_target_closed", Role: "Text", Name: "The previous input target window closed"}}
	if !closedDesktopTarget(n) || closedDesktopTarget(n[:2]) {
		t.Fatal("bad native state check")
	}
	for _, x := range []protocol.Node{n[0], {Role: "Text", Ref: "previous_target_closed", Name: "arbitrary label"}, {Role: "Text", Ref: "previous_target_closed", Name: n[2].Name, Actions: []string{"invoke"}}} {
		n[2] = x
		if closedDesktopTarget(n) {
			t.Fatal("accepted non-terminal observation")
		}
	}
}
