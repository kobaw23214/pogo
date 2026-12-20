package computeruse

import (
	"slices"

	"github.com/yosukeno/pogo/computeruse/protocol"
)

// Node actions describe actual operations. Checkboxes and single-choice
// items use the invoke grant without exposing a blind invoke on that node.
// Focus can target only an approved editable field with a visible binding.
func validControlNode(n protocol.Node, caps []string, controls bool) bool {
	checked := n.Role == "CheckBox" && (n.State == "checked" || n.State == "unchecked")
	selected := (n.Role == "RadioButton" || n.Role == "ListItem") && (n.State == "selected" || n.State == "unselected")
	if n.State != "" && (!controls || !(checked || selected)) {
		return false
	}
	for _, kind := range n.Actions {
		required := kind
		switch kind {
		case "check", "uncheck":
			if !checked || len(n.Bounds) != 4 {
				return false
			}
			required = "invoke"
		case "select":
			if !selected || len(n.Bounds) != 4 {
				return false
			}
			required = "invoke"
		case "focus":
			if !controls || n.Role != "Edit" || len(n.Bounds) != 4 || !slices.Contains(n.Actions, "set_value") {
				return false
			}
			required = "set_value"
		default:
			if n.State != "" {
				return false
			}
		}
		if !slices.Contains(caps, required) {
			return false
		}
	}
	return true
}
