package protocol

import (
	"slices"
	"strconv"
	"strings"
)

const (
	batchRef    = "window_batch"
	batchButton = "Close visible window"
)

// Only these concrete operation names may be negotiated in v19.
// The empty selector is reserved for parsing the legacy close-visible API.
var batchButtons = map[string]string{
	"":                 batchButton,
	"close_folders":    "Close folder window",
	"minimize_folders": "Minimize folder window",
	"minimize_visible": "Minimize visible window",
}

func ValidWindowAction(action string) bool {
	return action != "" && batchButtons[action] != ""
}

func reservedBatchLabel(label string) bool {
	for _, name := range batchButtons {
		if name == label {
			return true
		}
	}
	return false
}

// HasWindowBatchControls also detects incomplete snapshots. Neither the
// marker nor its synthetic action is available on ordinary desktop leases.
func HasWindowBatchControls(nodes []Node) bool {
	return slices.ContainsFunc(nodes, func(n Node) bool {
		return n.Ref == batchRef || (n.Role == "Button" || slices.Contains(n.Actions, "invoke")) && reservedBatchLabel(n.Name)
	})
}

// WindowBatch parses only the legacy v18 close-visible controls.
func WindowBatch(nodes []Node) (state string, remaining int, ref string) {
	return WindowBatchFor(nodes, "")
}

// WindowBatchFor accepts exactly the label for the granted action, never
// an action inferred from an untrusted window title or control name.
// Return an empty state for ambiguity. A caller must additionally verify
// the lease, visual revision, observation ID, freshness and truncation.
func WindowBatchFor(nodes []Node, action string) (state string, remaining int, ref string) {
	button, ok := batchButtons[action]
	if !ok || RestrictedDesktop(nodes) {
		return "", 0, ""
	}
	seen := make(map[string]bool, len(nodes))
	for _, n := range nodes {
		if n.Ref == "" || seen[n.Ref] || n.Parent != "" || n.State != "" {
			return "", 0, ""
		}
		seen[n.Ref] = true
		switch {
		case n.Ref == batchRef:
			if n.Role != "Text" || len(n.Actions) != 0 || len(n.Bounds) != 0 {
				return "", 0, ""
			}
			phase, value, ok := strings.Cut(n.Name, ":")
			count, err := strconv.Atoi(value)
			if !ok || err != nil || count < 0 || count > 16 || value != strconv.Itoa(count) {
				return "", 0, ""
			}
			state, remaining = phase, count
		case n.Role == "Text" && len(n.Actions) == 0 && !reservedBatchLabel(n.Name):
			// Non-actionable surface and layout metadata can accompany the batch.
		default:
			if ref != "" || n.Role != "Button" || n.Name != button || len(n.Bounds) != 0 ||
				!slices.Equal(n.Actions, []string{"invoke"}) {
				return "", 0, ""
			}
			switch n.Ref {
			case KeyboardRef, "surface", "desktop_epoch", "desktop_restricted", "elevated_foreground", "status_count":
				return "", 0, ""
			}
			ref = n.Ref
		}
	}
	switch {
	case state == "ready" && remaining > 0 && ref != "":
		return state, remaining, ref
	case state == "done" && remaining == 0 && ref == "",
		state == "blocked" && ref == "":
		return state, remaining, ""
	default:
		return "", 0, ""
	}
}
