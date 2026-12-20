package protocol

import (
	"slices"
	"strings"
)

// RestrictedDesktop narrows a full-desktop grant for this observation
// only. A missing or unstable foreground never authorizes a blind gesture.
func RestrictedDesktop(nodes []Node) bool {
	return slices.ContainsFunc(nodes, func(n Node) bool {
		return n.Ref == "desktop_restricted" || n.Ref == "surface" &&
			(n.Name == "Desktop · Protected view" || n.Name == "Desktop · No stable foreground")
	})
}

// DesktopRecoveryButton is an app entry point advertised for the current
// observation. Ordinary UI buttons belong to the hidden or unstable target.
func DesktopRecoveryButton(n Node) bool {
	return n.Role == "Button" && n.Ref != KeyboardRef && n.Ref != "desktop_restricted" && n.Ref != "surface" && n.Ref != "elevated_foreground" && n.Ref != "status_count" &&
		len(n.Bounds) == 0 && slices.Equal(n.Actions, []string{"invoke"}) &&
		(strings.HasPrefix(n.Name, "Open · ") || strings.HasPrefix(n.Name, "Focus · "))
}
