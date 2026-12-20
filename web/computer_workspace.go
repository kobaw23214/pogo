package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	cu "github.com/yosukeno/pogo/computeruse"
	"github.com/yosukeno/pogo/computeruse/protocol"
	"github.com/yosukeno/pogo/tools"
)

// Only an explicit picker request reads the application inventory. It
// exposes neither window titles nor a control lease or reusable references.
func (s *Server) computerApps(w http.ResponseWriter, r *http.Request) {
	owner, ok := s.computerOwner(w, r)
	if !ok {
		return
	}
	snap, err := s.mgr.cfg.Computers.Desktop(r.Context(), owner.AccountID, r.PathValue("device"))
	if err != nil {
		writeErr(w, 409, cu.ErrDenied)
		return
	}
	if snap.Apps == nil {
		snap.Apps = []protocol.DesktopApp{}
	}
	writeJSON(w, 200, snap)
}

func matchesWorkspace(apps []string, snap protocol.DesktopSnapshot) bool {
	if !protocol.ValidWorkspace(apps) || snap.Truncated {
		return false
	}
	for i, name := range apps {
		count := 0
		for _, row := range snap.Apps {
			if strings.EqualFold(row.Name, name) {
				if row.Name != name || row.Active != (i == 0) {
					return false
				}
				count++
			}
		}
		if count != 1 {
			return false
		}
	}
	return true
}

// workspace is owned by the task lock. Only operation kinds and aggregate
// counters go to history. UI strings, mappings and text die with the run.
type workspace struct {
	history desktopHistory
	batch   windowBatch
	reads   desktopReads
	// Bind desktop launch suppression to this task only, never a global list.
	desktop                bool
	opened                 map[string]bool
	appEntryExpired        bool
	structured             bool
	repairs                int
	corrections            int
	lastRejection          string
	replans, nonDeliveries int
	replannedStep          bool
	pointerFallback        bool
	started                time.Time
	executionMS            int64
	reporting              bool
	launch                 desktopLaunch
	navigation             desktopNavigation
	transfer               *tools.ComputerTransfer
	finalSequence          bool
	enabled                bool
	apps                   []string
	active, memory         string
	previous               string
	afterSwitch            bool
	route                  switchRoute
	view                   *tools.DecisionView
	switches               map[string]string
	nodes                  []protocol.Node
	remaining              []proposal
	next                   *tools.ComputerRequest
	claimed                bool
	round, fastSteps       int
	decisions              int
	decisionMS             int64
}
type proposal struct {
	step        tools.ComputerStep
	role, label string
	bounds      []int
}

// Between verified operations, allow A -> B -> A -> B for a missed
// reading, but not another round trip. Count each selected pair separately.
type switchRoute struct {
	crossings      map[[2]string]int
	sourceEditable bool
	recovery       bool
	prior          *priorHandoff
}

type priorHandoff struct {
	From  string `json:"from"`
	To    string `json:"to"`
	Value string `json:"value"`
}

func appPair(a, b string) [2]string { return [2]string{min(a, b), max(a, b)} }

func (w *workspace) editable() bool {
	return slices.ContainsFunc(w.nodes, func(n protocol.Node) bool {
		return n.Role == "Edit" && slices.Contains(n.Actions, "set_value")
	})
}

func (w *workspace) forgetHandoff() {
	w.previous, w.memory, w.afterSwitch = "", "", false
	w.transfer = nil
	w.finalSequence = false
	w.route = switchRoute{}
}

// Update only on a verified receipt. A new frame or a watch is not
// progress. Keep the current value for the answer after a successful edit.
func (w *workspace) verified(req tools.ComputerRequest) {
	if req.Action != "switch_app" {
		if w.finalSequence && len(w.remaining) == 0 && req.Op != nil {
			w.finalSequence = false
			w.reporting = true
			if !w.started.IsZero() {
				w.executionMS = max(int64(1), time.Since(w.started).Milliseconds())
			}
		}
		w.afterSwitch = false
		w.route.prior = nil
		if req.Op != nil && req.Op.Kind != "move" && req.Op.Kind != "focus" {
			w.route = switchRoute{}
		}
		return
	}
	r := &w.route
	reverse := r.crossings != nil && req.App == w.previous
	r.prior = nil
	if reverse && w.memory != "" {
		// One hop only, with explicit provenance. An empty payload must
		// never look like a new reading or propagate an older value.
		r.prior = &priorHandoff{From: w.previous, To: w.active, Value: w.memory}
	}
	if r.crossings == nil {
		r.crossings = make(map[[2]string]int)
	}
	r.crossings[appPair(w.active, req.App)]++
	r.sourceEditable, r.recovery = w.editable(), reverse && req.Text == ""
	w.previous, w.active, w.memory = w.active, req.App, req.Text
	w.afterSwitch = true
	if req.Transfer != nil {
		proposal := *req.Transfer
		w.transfer = &proposal
	}
}

// Filter only after validating the complete workspace inventory. Removing
// the wire reference also denies a stale or hand-crafted reverse request.
func (w *workspace) limitSwitches(v *tools.DecisionView) {
	v.HasHandoff = w.memory != ""
	r := &w.route
	if r.crossings == nil {
		return
	}
	delivered := v.HasHandoff && !r.sourceEditable && w.editable()
	v.Apps = slices.DeleteFunc(v.Apps, func(app string) bool {
		if r.crossings[appPair(w.active, app)] < 3 && !(app == w.previous && delivered) {
			return false
		}
		delete(w.switches, app)
		if app == w.previous {
			v.ReturnBlocked = true
		}
		return true
	})
	v.Recovery = r.recovery && !v.ReturnBlocked
}

func (w *workspace) discard() {
	w.transfer = nil
	w.finalSequence = false
	w.remaining = nil
	w.next = nil
	w.claimed = false
}
func (w *workspace) clearFrame() {
	if w.desktop {
		w.reporting = false
		w.launch = desktopLaunch{}
		w.navigation.ref = ""
		w.batch.ref = ""
	}
	w.view = nil
	w.switches = nil
	w.nodes = nil
	w.next = nil
	w.claimed = false
}

var desktopProcessLabel = regexp.MustCompile(`^[A-Za-z0-9_-][A-Za-z0-9._-]{0,47}$`)

// The client may identify a stable foreground independently of its
// input policy. The legacy marker still denotes a non-interactive surface.
// A foreground rectangle is a same-frame reading aid, never a target.
func readOnlyForeground(nodes []protocol.Node, width, height int) (string, [4]int) {
	var label string
	var box [4]int
	var surface, restricted bool
	for _, n := range nodes {
		if n.Ref != "surface" && n.Ref != "desktop_restricted" && n.Ref != "elevated_foreground" {
			continue
		}
		if n.Role != "Text" || len(n.Actions) != 0 || n.State != "" || n.Parent != "" || n.Ref != "elevated_foreground" && len(n.Bounds) > 0 {
			return "", [4]int{}
		}
		switch n.Ref {
		case "desktop_restricted":
			if restricted || n.Name != "Use Open or Focus only" {
				return "", [4]int{}
			}
			restricted = true
		case "surface":
			if surface || n.Name != "Desktop · No stable foreground" {
				return "", [4]int{}
			}
			surface = true
		case "elevated_foreground":
			if label != "" || !desktopProcessLabel.MatchString(n.Name) || strings.Contains(n.Name, "..") || desktopLabel(n.Name) == "" {
				return "", [4]int{}
			}
			if len(n.Bounds) != 0 {
				b := n.Bounds
				if len(b) != 4 || b[0] < 0 || b[1] < 0 || b[2] <= 0 || b[3] <= 0 || b[0] > width-b[2] || b[1] > height-b[3] {
					return "", [4]int{}
				}
				box = [4]int(b)
			}
			label = n.Name
		}
	}
	if !surface || !restricted {
		return "", [4]int{}
	}
	return label, box
}

func elevatedApp(nodes []protocol.Node) string {
	label, _ := readOnlyForeground(nodes, 0, 0)
	return label
}

var statusBarTotal = regexp.MustCompile(`^Status bar · (0|[1-9][0-9]{0,8}) items$`)

// The status bar describes one foreground view, not the node list. A
// malformed, hidden or conflicting value leaves the count unknown. Never
// give this metadata an alias, action or lifetime beyond the current frame.
func foregroundTotal(n protocol.Node, width, height int) string {
	b := n.Bounds
	if n.Role != "Text" || n.Parent != "" || n.State != "" || len(n.Actions) != 0 ||
		len(b) != 4 || b[0] < 0 || b[1] < 0 || b[2] <= 0 || b[3] <= 0 ||
		b[0] > width-b[2] || b[1] > height-b[3] {
		return ""
	}
	if m := statusBarTotal.FindStringSubmatch(n.Name); m != nil {
		return m[1]
	}
	return ""
}

// Build the small model-facing view. Never expose wire identities, frame
// hashes, leases, or inactive application trees. The outgoing image still
// uses its exact dimensions, with no lossy scaling of mouse coordinates.
func (w *workspace) present(o cu.Observation) ([]byte, error) {
	return w.presentFrame(o, false)
}

// Only the fixed, non-actionable native envelope can close the previous
// target. Missing pixels or a label from a document do not establish this.
func closedDesktopTarget(nodes []protocol.Node) bool {
	if len(nodes) != 3 {
		return false
	}
	labels := map[string]string{"surface": "Desktop · No stable foreground", "desktop_restricted": "Use Open or Focus only", "previous_target_closed": "The previous input target window closed"}
	for _, n := range nodes {
		name, ok := labels[n.Ref]
		if !ok || name != n.Name || n.Role != "Text" || n.State != "" || n.Parent != "" || len(n.Bounds) != 0 || len(n.Actions) != 0 {
			return false
		}
		delete(labels, n.Ref)
	}
	return true
}

func (w *workspace) presentFrame(o cu.Observation, independent bool) ([]byte, error) {
	w.round++
	v := &tools.DecisionView{Observation: o.ID, Frame: o.Frame.FrameID, Refs: map[string]string{},
		TargetWidth: o.Frame.TargetWidth, TargetHeight: o.Frame.TargetHeight}
	width, height := o.Frame.TargetSize()
	w.switches = map[string]string{}
	w.nodes = nil
	v.DesktopRestricted = w.desktop && protocol.RestrictedDesktop(o.Nodes)
	v.DesktopProtected = v.DesktopRestricted
	v.PreviousTargetClosed = v.DesktopRestricted && !o.Truncated && closedDesktopTarget(o.Nodes)
	if w.desktop {
		w.navigation.bind(o.Nodes, v, independent && !o.Truncated && o.Frame != nil && o.Frame.Revision > 0)
	}
	if v.DesktopRestricted && !o.Truncated && o.Frame != nil && o.Frame.Revision > 0 {
		if independent {
			v.ElevatedForeground, v.ForegroundBox = readOnlyForeground(o.Nodes, width, height)
		} else {
			v.ElevatedForeground = elevatedApp(o.Nodes)
		}
	}
	// Only the current worker-supplied application label can suppress an
	// unnecessary launch. Never consult prior answers or a document title.
	// Focus entries can refer to other windows of this app and stay usable.
	foreground := ""
	if w.desktop && !v.DesktopRestricted && !o.Truncated {
		for _, node := range o.Nodes {
			if node.Ref == "surface" && node.Role == "Text" && len(node.Actions) == 0 {
				foreground = foregroundLabel("desktop", node.Name)
				break
			}
		}
	}
	var visible = make([]protocol.Node, 0, len(o.Nodes))
	active := ""
	seenTotal := false
	for _, n := range o.Nodes {
		if w.desktop && (n.Ref == "location_current" || n.Ref == "window_state") {
			continue // validated separately, never give these nodes aliases
		}
		if w.desktop && strings.HasPrefix(n.Name, "Location · ") && (w.navigation.ref == "" || n.Ref != w.navigation.ref) {
			continue
		}
		if w.desktop && n.Role == "Button" && len(w.history.failedRoutes) > 0 && slices.Contains(w.history.failedRoutes, routeKey(n, o.Nodes)) {
			continue
		}
		if w.desktop && n.Ref == "elevated_foreground" {
			continue
		}
		if w.desktop && n.Ref == "status_count" {
			if !seenTotal && !v.DesktopRestricted {
				v.StatusItems = foregroundTotal(n, width, height)
			} else {
				v.StatusItems = ""
			}
			seenTotal = true
			continue
		}
		if w.desktop && n.Ref == "app_scan" {
			v.DesktopAppsLoading = n.Role == "Text" && len(n.Actions) == 0
			continue
		}
		if v.DesktopRestricted && !protocol.DesktopRecoveryButton(n) {
			// Keep only fixed safety labels, never other window metadata,
			// editable fields or UI controls from a restricted observation.
			if n.Ref != "surface" || n.Role != "Text" || len(n.Actions) != 0 ||
				(n.Name != "Desktop · Protected view" && n.Name != "Desktop · No stable foreground") {
				continue
			}
			v.DesktopProtected = n.Name == "Desktop · Protected view"
			v.ReadOnlyPixels = independent && !v.DesktopProtected && !o.Truncated && o.Frame != nil && o.Frame.Revision > 0
			if v.ReadOnlyPixels {
				visible = append(visible, protocol.Node{Role: "Text", Name: "Desktop · Current screen (read only)", Actions: []string{}})
				continue
			}
			if v.ElevatedForeground != "" {
				// Mark the visible view accurately, preserving the original
				// restriction marker for all gateway and workspace checks.
				visible = append(visible, protocol.Node{Role: "Text", Name: "Desktop · Foreground content masked", Actions: []string{}})
				continue
			}
		}
		if foreground != "" && protocol.DesktopRecoveryButton(n) && strings.EqualFold(n.Name, "Open · "+foreground) {
			continue
		}
		if w.desktop && n.Role == "Button" && (w.opened[n.Name] || w.reads.hides(n.Name)) {
			continue
		}
		if w.desktop && n.Ref == "desktop_epoch" {
			// Private comparison metadata, never a model alias or an operation.
			if n.Role != "Text" || len(n.Actions) != 0 || n.Name == "" {
				return nil, cu.ErrDenied
			}
			w.nodes = append(w.nodes, n)
			continue
		}
		switch n.Role {
		case "ActiveApplication":
			if active != "" || !slices.Contains(w.apps, n.Name) || len(n.Actions) != 0 {
				return nil, cu.ErrDenied
			}
			active = n.Name
		case "SwitchTarget":
			if !slices.Contains(w.apps, n.Name) || w.switches[n.Name] != "" || !slices.Equal(n.Actions, []string{"invoke"}) {
				return nil, cu.ErrDenied
			}
			w.switches[n.Name] = n.Ref
			v.Apps = append(v.Apps, n.Name)
		default:
			w.nodes = append(w.nodes, n)
			alias := fmt.Sprintf("r%dx%d", w.round, len(visible)+1)
			if len(n.Actions) > 0 {
				v.Refs[alias] = n.Ref
			}
			n.Ref = alias
			n.Parent = ""
			visible = append(visible, n)
		}
	}
	if len(w.apps) > 0 && (active == "" || active != w.active || w.switches[active] != "" || len(w.switches)+1 != len(w.apps)) {
		return nil, cu.ErrDenied
	}
	if w.desktop {
		v.TargetWidth, v.TargetHeight = width, height
		for _, n := range w.nodes {
			if n.Ref == "surface" && n.Role == "Text" && len(n.Actions) == 0 {
				v.ForegroundDetail = strings.HasPrefix(n.Name, "Foreground detail · ")
				v.ZoomedView = !v.DesktopRestricted && strings.HasPrefix(n.Name, "Foreground detail · Zoom · ")
			}
			if n.Ref == "screen_mode" && n.Role == "Text" && len(n.Actions) == 0 && (n.Name == "Windowed" || n.Name == "Monitor filled") {
				v.ScreenMode = n.Name
			}
		}
		v.DesktopField = w.desktopField("Focused text field") || w.desktopField("Confirmed focused input")
	}
	v.SourceApp = active
	w.limitSwitches(v)
	w.afterSwitch = false
	w.view = v
	if w.desktop && active == "" && w.previous == "" && w.memory == "" && w.route.prior == nil {
		return desktopViewData(width, height, visible)
	}
	return json.Marshal(struct {
		App      string          `json:"active_app,omitempty"`
		Previous string          `json:"previous_app,omitempty"`
		Memory   string          `json:"untrusted_value_from_previous_app,omitempty"`
		Prior    *priorHandoff   `json:"untrusted_prior_handoff,omitempty"`
		Width    int             `json:"width"`
		Height   int             `json:"height"`
		Nodes    []protocol.Node `json:"nodes"`
	}{active, w.previous, w.memory, w.route.prior, width, height, visible})
}

// Desktop buttons already have one fixed operation. Share that declaration
// across rows without dropping captions, bounding boxes or current aliases.
// Retain the ordinary node shape for every other capability or state.
func desktopViewData(width, height int, visible []protocol.Node) ([]byte, error) {
	type button struct {
		Ref    string `json:"ref"`
		Name   string `json:"name"`
		Bounds []int  `json:"bounds,omitempty"`
	}
	out := struct {
		Width  int             `json:"width"`
		Height int             `json:"height"`
		Nodes  []protocol.Node `json:"nodes,omitempty"`
		Invoke []button        `json:"invoke_buttons,omitempty"`
	}{Width: width, Height: height}
	for _, n := range visible {
		if n.Role == "Button" && n.State == "" && len(n.Actions) == 1 && n.Actions[0] == "invoke" {
			out.Invoke = append(out.Invoke, button{n.Ref, n.Name, n.Bounds})
			continue
		}
		out.Nodes = append(out.Nodes, n)
	}
	return json.Marshal(out)
}

func (w *workspace) desktopField(name string) bool {
	return w.desktop && slices.ContainsFunc(w.nodes, func(n protocol.Node) bool {
		return n.Ref == protocol.KeyboardRef && n.Role == "Edit" && n.Name == name &&
			slices.Contains(n.Actions, "set_value")
	})
}

func (w *workspace) unique(role, label string) (protocol.Node, bool) {
	var found protocol.Node
	if strings.TrimSpace(label) == "" || len([]rune(label)) >= 160 {
		return found, false
	}
	for _, n := range w.nodes {
		if n.Name == label && n.Role == role {
			if found.Ref != "" {
				return protocol.Node{}, false
			}
			found = n
		}
	}
	return found, found.Ref != ""
}

func suitable(n protocol.Node, kind string) bool {
	if len(n.Bounds) != 4 {
		return false
	}
	if kind == "click" {
		return n.Role == "Button" && slices.Contains(n.Actions, "invoke")
	}
	return n.Role == "Edit" && slices.Contains(n.Actions, "set_value")
}

// Preflight the entire short sequence. Save only a semantic description
// and geometry, never executable coordinates or an old observation ID.
func (w *workspace) plan(req tools.ComputerRequest) bool {
	if len(req.Then) == 0 {
		return true
	}
	if !w.enabled || w.view == nil || req.Observation != w.view.Observation || w.next != nil {
		return false
	}
	if w.desktop {
		if !w.view.DesktopField || !req.IsTextFollowup() || len(w.remaining) != 0 {
			return false
		}
		w.remaining = []proposal{{step: tools.ComputerStep{Kind: "press", Key: req.Then[0].Key}}}
		return true
	}
	var pending []proposal
	for _, step := range req.Then {
		i := slices.IndexFunc(w.nodes, func(n protocol.Node) bool { return n.Ref == step.Ref })
		if i < 0 {
			return false
		}
		target := w.nodes[i]
		if _, ok := w.unique(target.Role, target.Name); !ok || !suitable(target, step.Kind) {
			return false
		}
		step.Ref = ""
		pending = append(pending, proposal{step, target.Role, target.Name, slices.Clone(target.Bounds)})
	}
	w.remaining = pending
	w.finalSequence = req.ReportAfter
	return true
}

// Rebind one step to the fresh frame after a verified receipt. A changed
// surface, pause, ambiguity or policy change discards the remaining plan.
func (w *workspace) rebind() bool {
	if p := w.transfer; p != nil {
		w.transfer = nil
		if !w.bindTransfer(*p) {
			w.discard()
			return false
		}
	}
	if len(w.remaining) == 0 || w.view == nil {
		return true
	}
	p := w.remaining[0]
	if w.desktop {
		// This attestation is generated by the device on the first observation
		// after verified input. A matching label on any other node is inert.
		if len(w.remaining) != 1 || p.step.Kind != "press" ||
			(p.step.Key != "enter" && p.step.Key != "tab") || !w.desktopField("Confirmed focused input") {
			w.discard()
			return false
		}
		w.next = &tools.ComputerRequest{Action: "act", Observation: w.view.Observation, Op: &protocol.Operation{
			Kind: "press", Ref: protocol.KeyboardRef, Key: p.step.Key,
		}}
		w.claimed = false
		return true
	}
	n, ok := w.unique(p.role, p.label)
	if !ok || !slices.Equal(p.bounds, n.Bounds) || !suitable(n, p.step.Kind) {
		w.discard()
		return false
	}
	op := protocol.Operation{Kind: p.step.Kind, Ref: n.Ref, Key: p.step.Key, Text: p.step.Text}
	if op.Kind == "click" {
		op.Ref = ""
		op.FrameID = w.view.Frame
		op.X = n.Bounds[0] + n.Bounds[2]/2
		op.Y = n.Bounds[1] + n.Bounds[3]/2
	}
	w.next = &tools.ComputerRequest{Action: "act", Observation: w.view.Observation, Op: &op}
	w.claimed = false
	return true
}

func (w *workspace) admit(req tools.ComputerRequest) bool {
	if w.reporting {
		return false
	}
	if !w.enabled {
		return req.Action != "switch_app" && len(req.Then) == 0
	}
	if w.view == nil || w.view.Observation != req.Observation {
		return false
	}
	if w.batch.enabled {
		return w.admitWindowAction(req)
	}
	if w.navigation.ref != "" {
		return w.navigation.allows(req)
	}
	if w.desktop && req.Op != nil && req.Op.Kind == "invoke" {
		for _, n := range w.nodes {
			if n.Ref == req.Op.Ref && strings.HasPrefix(n.Name, "Location · ") {
				return false
			}
		}
	}
	if req.Op != nil && req.Op.Kind == "hotkey" && slices.Contains(w.history.usedLaunchKeys, req.Op.Key) {
		return false
	}
	if w.launch.target != "" {
		return req.Action == "act" && req.Op != nil && len(req.Then) == 0 && w.launchAllowed(*req.Op)
	}
	if w.view.DesktopRestricted {
		return req.Action == "act" && req.Op != nil && req.Op.Kind == "invoke" && len(req.Then) == 0 &&
			slices.ContainsFunc(w.nodes, func(n protocol.Node) bool {
				return req.Op.Ref == n.Ref && protocol.DesktopRecoveryButton(n)
			})
	}
	if w.next != nil {
		if !w.claimed || req.Action != "act" || req.Op == nil || *req.Op != *w.next.Op || len(req.Then) > 0 {
			return false
		}
		w.remaining = w.remaining[1:]
		w.fastSteps++
		w.next = nil
		return true
	}
	if req.Action == "switch_app" {
		return w.switches[req.App] != "" && slices.Contains(w.apps, req.App) && req.App != w.active
	}
	if req.Op == nil {
		return false
	}
	if req.Op.Ref != "" && (w.desktop && req.Op.Ref == "desktop_epoch" ||
		!slices.ContainsFunc(w.nodes, func(n protocol.Node) bool { return req.Op.Ref == n.Ref })) {
		return false
	}
	return w.plan(req)
}

// The decision clock excludes tool execution and host-resolved follow-ups.
func (t *computerTask) ComputerDecisionCompleted(elapsed time.Duration) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.realtime != nil && t.ctx.Err() == nil {
		t.workspace.decisions++
		t.workspace.decisionMS += elapsed.Milliseconds()
	}
}
