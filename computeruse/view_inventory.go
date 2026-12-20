package computeruse

import (
	"strings"

	"github.com/yosukeno/pogo/computeruse/protocol"
)

// Inventory is opt-in, read-only and part of the same visual sample.
// Missing rows are not a permission to infer a count. The consumer must
// separately verify header completeness and validate all row labels.
func validInventoryScope(nodes []protocol.Node, scope string, visual bool) bool {
	var header, rows bool
	for _, n := range nodes {
		if n.Ref != "inventory" && !strings.HasPrefix(n.Ref, "inventory_") {
			continue
		}
		if !visual || scope == "" || n.Role != "Text" || n.State != "" || n.Parent != "" || len(n.Bounds) != 0 || len(n.Actions) != 0 {
			return false
		}
		if n.Ref == "inventory" {
			if header || !strings.HasPrefix(n.Name, scope+":") {
				return false
			}
			header = true
		} else {
			rows = true
		}
	}
	return !rows || header
}
