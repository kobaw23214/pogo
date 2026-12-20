package web

import (
	"crypto/sha256"
	"encoding/json"
	"regexp"
	"slices"
	"strings"

	"github.com/yosukeno/pogo/computeruse/protocol"
	"github.com/yosukeno/pogo/tools"
)

// Only unambiguous, single-location requests can expose a local root entry.
// Never construct a path, pass a user literal to Windows, or read a goal
// from the screen. All other requests keep the general desktop planner.
var (
	driveInspection   = regexp.MustCompile(`(?i)^(?:(?:请|帮我|你|您|麻烦|嗯|哦|先|能否|可以|再|一下|看一下|看看|看下|看|查一下|查看|检查|打开|进入|本机|我的|那个)[ ,，。]*)*([a-z]) *(?:盘|盤|:|：)(?:根目录|根目錄)?(?:里|裡|里面|内|中|下)?(?:都有|有|是|的|什麼|都有什么|有什么|有啥|有哪些|看一下|看看|显示|列出|还有|一共|总共|多少|什么|啥|哪些|文件夹|文件|项目|个|项|条|东西|内容|列表|和|及|呢|吗|吧|啊|[ ，,。])*[。?？!！]*$`)
	driveInspectionEN = regexp.MustCompile(`(?i)^(?:please )?(?:open|inspect|check|look at|what(?:'s| is) (?:on|in)|list(?: the contents of)?) (?:the )?(?:drive )?([a-z])(?::| drive)?(?: root)?[.?!]*$`)
	driveIntent       = regexp.MustCompile(`看|查|打开|进入|什么|什麼|啥|哪些|多少|显示|列出`)
	rootLabel         = regexp.MustCompile(`^Location · ([A-Z]:)$`)
)

func requestedRoot(goal string) string {
	if len(goal) > 512 {
		return ""
	}
	text := strings.TrimSpace(goal)
	for _, re := range []*regexp.Regexp{driveInspection, driveInspectionEN} {
		if m := re.FindStringSubmatch(text); m != nil {
			if re == driveInspection && (!driveIntent.MatchString(text) || strings.EqualFold(m[1], "u") && strings.ContainsAny(text, "盘盤")) {
				return ""
			}
			// A bare English letter alone is not a location.
			if re == driveInspectionEN && !strings.Contains(strings.ToLower(text), "drive ") && !strings.Contains(strings.ToLower(text), " drive") && !strings.Contains(text, ":") {
				return ""
			}
			return strings.ToUpper(m[1]) + ":"
		}
	}
	return ""
}

type desktopNavigation struct {
	root                 string // from the direct instruction
	attempted, delivered bool
	ref                  string // valid for this frame only
}

func locationMetadata(node protocol.Node) bool {
	return node.Role == "Text" && len(node.Actions) == 0 && len(node.Bounds) == 0 && node.Parent == "" && node.State == ""
}

func atDesktopRoot(nodes []protocol.Node, root string) bool {
	matches := 0
	for _, n := range nodes {
		if n.Ref == "location_current" {
			if !locationMetadata(n) || n.Name != "Location · "+root {
				return false
			}
			matches++
		}
	}
	return root != "" && matches == 1
}

func (n *desktopNavigation) bind(nodes []protocol.Node, v *tools.DecisionView, independent bool) {
	n.ref = ""
	if !independent || v.DesktopRestricted {
		return
	}
	var current, entries, states, surfaces int
	for _, node := range nodes {
		switch node.Ref {
		case "surface":
			if !strings.HasPrefix(node.Name, "Desktop · ") || node.Name == "Desktop · No stable foreground" {
				n.ref = ""
				return
			}
			surfaces++
		case "app_scan", "desktop_epoch", "status_count", "screen_mode", "elevated_foreground", "desktop_restricted", protocol.KeyboardRef:
			continue
		case "window_state":
			states++
			if locationMetadata(node) && (node.Name == "Normal" || node.Name == "Maximized") {
				v.WindowState = node.Name
			}
		case "location_current":
			current++
			if m := rootLabel.FindStringSubmatch(node.Name); m != nil && locationMetadata(node) {
				v.CurrentLocation = m[1]
			}
		default:
			if n.root != "" && node.Name == "Location · "+n.root {
				entries++
				if node.Ref != "" && node.Ref != protocol.KeyboardRef && node.Role == "Button" && node.Parent == "" && len(node.Bounds) == 0 && node.State == "" && slices.Equal(node.Actions, []string{"invoke"}) {
					n.ref = node.Ref
				}
			}
		}
	}
	if surfaces != 1 {
		n.ref = ""
		v.CurrentLocation = ""
		v.WindowState = ""
		return
	}
	if states != 1 {
		v.WindowState = ""
	}
	if current != 1 {
		v.CurrentLocation = ""
	}
	if entries != 1 || n.attempted || v.CurrentLocation == n.root {
		n.ref = ""
	}
}

func (n *desktopNavigation) allows(req tools.ComputerRequest) bool {
	return n.ref != "" && req.Action == "act" && len(req.Then) == 0 && req.Op != nil && req.Op.Kind == "invoke" && req.Op.Ref == n.ref
}

func (t *computerTask) navigationViewLocked() {
	w, p := &t.workspace, t.vision.scene
	n := &w.navigation
	if n.root == "" || w.view == nil {
		return
	}
	if p == nil || t.lease == nil || p.revision != t.lease.ViewRevision() || w.view.DesktopRestricted || w.view.ForegroundDetail || w.next != nil || t.live.hold != nil {
		n.ref = ""
		return
	}
	if w.view.CurrentLocation == n.root {
		// A selected tree/list item alone never proves arrival.
		w.reporting = true
		t.data = p.report()
		return
	}
	if n.ref == "" {
		return
	}
	// The model can decide to finish or invoke this one
	// exact current reference. Keep unrelated program inventory private.
	var ref string
	for alias, id := range w.view.Refs {
		if id == n.ref {
			ref = alias
			break
		}
	}
	if ref == "" {
		n.ref = ""
		return
	}
	w.view.Refs = map[string]string{ref: n.ref}
	raw, _ := json.Marshal(struct {
		Scene   json.RawMessage   `json:"current_view"`
		Entries map[string]string `json:"invoke_buttons"`
	}{json.RawMessage(p.report()), map[string]string{ref: "Location · " + n.root}})
	t.data = string(raw)
}

// Suppress only the exact failed route. The same label in another
// application and a genuinely different operation stay available.
func routeKey(node protocol.Node, nodes []protocol.Node) [32]byte {
	surface := shortcutSurface(nodes)
	if protocol.DesktopRecoveryButton(node) {
		surface = [32]byte{}
	}
	return sha256.Sum256(append(surface[:], node.Name...))
}
func (w *workspace) refusedRoute(op protocol.Operation) {
	if op.Kind != "invoke" {
		return
	}
	if op.Ref != "" && op.Ref == w.navigation.ref {
		w.navigation.attempted = true
		return
	}
	for _, node := range w.nodes {
		if node.Ref == op.Ref && node.Role == "Button" && !desktopDetail(node.Name) {
			w.history.failedRoutes = append(w.history.failedRoutes, routeKey(node, w.nodes))
			return
		}
	}
}
