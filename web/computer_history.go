package web

import (
	"crypto/sha256"
	"github.com/yosukeno/pogo/computeruse/protocol"
	"github.com/yosukeno/pogo/tools"
	"slices"
	"strings"
)

// No UI text, keys from the operator, or editable values leave this task.
// A digest associates a submitted literal with this run only.
type desktopHistory struct {
	pending, submitted               [32]byte
	pendingAddress, submittedAddress bool
	submissions                      int
	lastKey                          string
	lastSurface                      [32]byte
	refused                          map[[32]byte][]string
	usedLaunchKeys                   []string
	failedRoutes                     [][32]byte
	keyRejections                    map[[32]byte]int
	fallbackLayout                   string
	verifyClick                      bool
	recoveredKeys                    int
}

// A pointer action may restore the keyboard without changing the shortcut
// policy. Forget refusals with the run, and never retain window titles.
func shortcutSurface(nodes []protocol.Node) [32]byte {
	for _, n := range nodes {
		if n.Ref != "surface" || n.Role != "Text" || len(n.Actions) != 0 {
			continue
		}
		kind := "desktop"
		if strings.HasPrefix(n.Name, "Foreground detail · Zoom · ") {
			kind = "zoom"
		} else if strings.HasPrefix(n.Name, "Foreground detail · ") {
			kind = "foreground"
		}
		if app := foregroundLabel(kind, n.Name); app != "" {
			return sha256.Sum256([]byte(app))
		}
	}
	return desktopSurface(nodes)
}

// A proposal rejected by the host never reached Windows. Remember the
// affected surface, not the key or UI text. Two failed attempts on the
// same application favour its pointer controls until focus enters a field.
func (h *desktopHistory) rejectKey(nodes []protocol.Node, layout string) {
	h.fallbackLayout = layout
	scope := shortcutSurface(nodes)
	if scope == ([32]byte{}) {
		return
	}
	if h.keyRejections == nil {
		h.keyRejections = make(map[[32]byte]int)
	}
	h.keyRejections[scope]++
}

func (h *desktopHistory) preferPointer(nodes []protocol.Node, v *tools.DecisionView) bool {
	return v != nil && !v.DesktopField && !v.DesktopRestricted && len(h.keyRejections) > 0 &&
		h.keyRejections[shortcutSurface(nodes)] >= 2
}

// A click receipt by itself is insufficient. Credit a recovery only on the
// first post-action observation, once per rejection, and only when Windows
// reports a different foreground/layout. Reads and zooms do not qualify.
func (h *desktopHistory) finishKeyFallback(layout string, verifiedClick bool) {
	if verifiedClick && h.fallbackLayout != "" && layout != "" && layout != h.fallbackLayout {
		h.recoveredKeys++
	}
	h.fallbackLayout = ""
}

func (h *desktopHistory) refuseShortcut(op protocol.Operation, nodes []protocol.Node) {
	if op.Kind != "hotkey" || !slices.Contains(protocol.KeysForGrant("hotkey", true, true, true), op.Key) {
		return
	}
	scope := shortcutSurface(nodes)
	if scope == [32]byte{} || slices.Contains(h.refused[scope], op.Key) {
		return
	}
	if h.refused == nil {
		h.refused = make(map[[32]byte][]string)
	}
	h.refused[scope] = append(h.refused[scope], op.Key)
}

func (h *desktopHistory) refusedShortcuts(nodes []protocol.Node) []string {
	if len(h.refused) == 0 {
		return nil
	}
	return slices.Clone(h.refused[shortcutSurface(nodes)])
}

func desktopSurface(nodes []protocol.Node) [32]byte {
	for _, n := range nodes {
		if n.Ref == "surface" && n.Role == "Text" && len(n.Actions) == 0 {
			return sha256.Sum256([]byte(n.Name))
		}
	}
	return [32]byte{}
}

func desktopInput(text string) ([32]byte, bool) {
	// Only canonicalize trailing slashes on a bare origin, never path/query.
	trimmed := strings.TrimPrefix(strings.TrimPrefix(text, "https://"), "http://")
	address := len(trimmed) < len(text) || strings.HasPrefix(text, "www.")
	if address && !strings.ContainsAny(strings.TrimSuffix(trimmed, "/"), "/?#") {
		text = strings.TrimSuffix(text, "/")
	}
	return sha256.Sum256([]byte(text)), address
}

func (h *desktopHistory) verified(op protocol.Operation, nodes []protocol.Node) string {
	if op.Kind == "hotkey" && protocol.IsLaunchKey(op.Key) && !slices.Contains(h.usedLaunchKeys, op.Key) {
		h.usedLaunchKeys = append(h.usedLaunchKeys, op.Key)
	}
	// Reading detail or moving the pointer is not a new launch attempt.
	// Keep the duplicate guard when we return to the same overview.
	if op.Kind == "move" || op.Kind == "invoke" && slices.ContainsFunc(nodes, func(n protocol.Node) bool {
		return n.Ref == op.Ref && desktopDetail(n.Name)
	}) {
		return ""
	}
	h.lastKey = op.Key
	h.lastSurface = desktopSurface(nodes)
	if op.Kind == "type" || op.Kind == "insert" {
		h.pending, h.pendingAddress = desktopInput(op.Text)
		if h.pendingAddress {
			return "typed a web address"
		}
		return ""
	}
	defer func() { h.pending = [32]byte{}; h.pendingAddress = false }()
	if op.Kind == "press" && op.Key == "enter" && h.pending != [32]byte{} {
		if h.pending != h.submitted {
			h.submissions = 0
		}
		h.submissions++
		h.submitted, h.submittedAddress = h.pending, h.pendingAddress
		if h.submittedAddress {
			return "press enter after web address (navigation requested, check destination and move on)"
		}
		return "press enter after text entry (check the resulting screen and move on)"
	}
	return ""
}

func (h *desktopHistory) repeated(op protocol.Operation, nodes []protocol.Node) bool {
	if op.Kind == "hotkey" && slices.Contains(h.usedLaunchKeys, op.Key) {
		return true
	}
	// Do not toggle or launch twice while the same surface is still
	// visible. Repeating navigational gestures (arrows etc.) remains valid.
	if op.Key != "" && op.Key == h.lastKey && h.lastSurface != [32]byte{} && h.lastSurface == desktopSurface(nodes) {
		switch op.Key {
		case "f11", "win", "win+d", "win+s", "win+tab", "win+i", "win+e", "ctrl+escape", "ctrl+shift+escape":
			return true
		}
	}
	if op.Kind == "type" || op.Kind == "insert" {
		digest, addr := desktopInput(op.Text)
		// A verified text operation is evidence of delivery, not proof
		// that the page navigated. Read again and replan before retrying.
		if digest == h.pending && h.lastSurface != ([32]byte{}) && h.lastSurface == desktopSurface(nodes) {
			return true
		}
		return h.submissions >= 2 && h.submittedAddress && addr && digest == h.submitted
	}
	return false
}

// Called after validation and before tool review, including on a retry.
// A rejected decision may only trigger an observation, never an input.
func (t *computerTask) RepeatsDesktopCommand(s tools.ComputerState, r tools.ComputerRequest) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return s.FullDesktop && t.vision.fullDesktop && s.View != nil && t.workspace.view == s.View &&
		r.Op != nil && r.Action == "act" && t.workspace.history.repeated(*r.Op, t.workspace.nodes)
}

func desktopControl(op protocol.Operation) string {
	switch op.Kind {
	case "press", "hotkey":
		switch op.Key {
		case "enter", "tab", "space", "f11", "ctrl+t", "ctrl+l":
			return op.Key
		}
		if protocol.IsSystemKey(op.Kind, op.Key) {
			return op.Key
		}
	}
	return ""
}
