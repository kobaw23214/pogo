package web

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	cu "github.com/yosukeno/pogo/computeruse"
	"github.com/yosukeno/pogo/computeruse/protocol"
	rt "github.com/yosukeno/pogo/computeruse/realtime"
	"github.com/yosukeno/pogo/config"
	"github.com/yosukeno/pogo/tools"
)

// Action verbs alone only opt in for the dedicated computer agent. A
// general-purpose conversation must still target a computer explicitly.
var desktopGesture = regexp.MustCompile(`(?i)打开|启动|双击|单击|右击|右键|点击|切换到|切到|聚焦|拖动|拖拽|滚动|输入|键入|按下|播放|暂停播放|\b(open|launch|start|play|click|type|press|drag|scroll|focus|switch to)\b`)
var desktopNegative = regexp.MustCompile(`(?i)不要(?:再)?(?:操作|点击|打开|启动|播放|输入|控制)|别(?:打开|启动|操作)|禁止操作|\b(?:don't|do not|never) (?:open|launch|click|type|play)\b`)

func desktopCapable(d cu.Item) bool {
	return d.Managed && d.LiveControl && cu.SupportsFullDesktop(d.Version) && slices.Contains(d.Capabilities, "tree") && slices.Contains(d.Capabilities, "image")
}

// Resolve exactly the user's chosen recipient, including when the visual
// agent follows the conversation. Never try a different provider on failure.
func desktopVision(sess *Session, a studioAgent, cfg config.Resolved, model string) (computerVision, bool) {
	v, ok := desktopVisionForRun(sess, a, cfg, model, "")
	// Automatically routed desktop work is not an explicit Dive selection.
	v.observerConfig = nil
	return v, ok
}

func desktopVisionForRun(sess *Session, a studioAgent, cfg config.Resolved, model, disableVia string) (computerVision, bool) {
	if model == "" {
		model = cfg.Model
	}
	b, latest, err := sess.mgr.studio.modelPolicyState(sess.ID)
	v, allowed := visionCandidate(a, b, model)
	if err != nil || latest.ID != a.ID || latest.Revision != a.Revision || !allowed || model == cfg.Model && modelRoute(cfg) != modelRoute(v) {
		return computerVision{}, false
	}
	if disableVia != "" {
		if v, allowed = disableVisionThinking(v, disableVia); !allowed {
			return computerVision{}, false
		}
	}
	observer := visionProfile(v)
	return computerVision{observerConfig: &observer, fullDesktop: true, desktopFusion: true, continuous: true, model: v.Model, route: modelRoute(v), client: sess.computerClient(v), wake: make(chan struct{}, 1)}, true
}

func (t *computerTask) desktopOperations(st *tools.ComputerState, caps []string) {
	if isWindowBatch(t.lease) {
		b := &t.workspace.batch
		st.WindowBatch = true
		st.WindowAction = b.action
		st.WindowBatchReport = b.report(st.Goal)
		st.Operations = nil
		st.Actions = []string{"finish"}
		if b.ref != "" && b.terminal == "" && !t.workspace.reporting && t.live.editCount == 0 && st.Remaining >= 2 {
			st.Actions = append(st.Actions, "act")
			st.Operations = []string{"invoke"}
		}
		return
	}
	st.ExtendedKeyboard = t.lease.ExtendedKeyboard()
	st.SystemShortcuts = t.lease.SystemShortcuts()
	st.PointerFallback = t.workspace.pointerFallback || t.workspace.history.preferPointer(t.workspace.nodes, st.View)
	st.RefusedShortcuts = t.workspace.history.refusedShortcuts(t.workspace.nodes)
	st.UsedLaunchKeys = slices.Clone(t.workspace.history.usedLaunchKeys)
	st.LocationTarget = t.workspace.navigation.root
	st.LocationAttempted = t.workspace.navigation.attempted
	st.RouteFailed = len(t.workspace.history.failedRoutes) > 0
	st.Operations = nil
	restricted := st.View != nil && st.View.DesktopRestricted
	if !restricted && slices.Contains(caps, "point") {
		st.Operations = append(st.Operations, "click", "double_click", "right_click", "move", "drag")
		if slices.Contains(caps, "scroll") {
			st.Operations = append(st.Operations, "wheel")
		}
	}
	if !restricted && !st.PointerFallback && slices.Contains(caps, "set_value") && slices.ContainsFunc(t.workspace.nodes, func(n protocol.Node) bool {
		return n.Ref == "keyboard" && n.Role == "Edit" && slices.Contains(n.Actions, "set_value")
	}) {
		st.Operations = append(st.Operations, "type", "insert", "press", "hotkey")
	}
	if slices.Contains(caps, "invoke") && slices.ContainsFunc(t.workspace.nodes, func(n protocol.Node) bool {
		return n.Role == "Button" && slices.Contains(n.Actions, "invoke") && (!restricted || protocol.DesktopRecoveryButton(n))
	}) {
		st.Operations = append(st.Operations, "invoke")
	}
	if t.workspace.launch.target != "" {
		st.DirectLaunch = true
		st.Operations = slices.DeleteFunc(st.Operations, func(kind string) bool {
			return kind != "hotkey" && !(kind == "invoke" && slices.ContainsFunc(t.workspace.nodes, protocol.DesktopRecoveryButton))
		})
		st.Actions = slices.DeleteFunc(st.Actions, func(a string) bool { return a == "watch" })
	}
	if t.workspace.navigation.ref != "" {
		st.DirectLocation = true
		st.Operations = slices.DeleteFunc(st.Operations, func(kind string) bool { return kind != "invoke" })
		// The current scene and a unique verified entry are already in
		// the request. User edits and stale frames still force a refresh.
		st.Actions = slices.DeleteFunc(st.Actions, func(action string) bool {
			return action == "watch" || action == "observe"
		})
	}
	if len(st.Operations) == 0 {
		st.Actions = slices.DeleteFunc(st.Actions, func(a string) bool { return a == "act" })
	}
}

// The desktop may contain clocks, video and animations. It does not have
// to go completely still. The client checks the actual target at dispatch.
// A watch deliberately retains only the preceding image for comparison.
func (t *computerTask) desktopView(ctx context.Context, l *cu.Lease, watch bool) (cu.Observation, error) {
	t.mu.Lock()
	round := t.workspace.round
	recent := t.live.lastAction
	repeat := watch || t.realtime.Phase() == rt.Deciding
	want := t.workspace.navigation.root
	location := !repeat && recent == "verified" && t.workspace.navigation.delivered
	launched := !repeat && recent == "verified" && (t.workspace.launch.delivered || location)
	digest := t.vision.previousDigest
	if t.vision.motion == nil {
		t.vision.motion = &computerMotionTracker{}
	}
	tracker := t.vision.motion
	t.vision.change = desktopChange{}
	if repeat {
		t.vision.repeatReads++
	}
	t.mu.Unlock()
	var delay time.Duration
	if round > 0 {
		delay = 240 * time.Millisecond
		if recent != "verified" {
			delay = 480 * time.Millisecond
		}
		if watch {
			delay = 650 * time.Millisecond
		}
	}
	// Let a new foreground bind before the first pixel survey. Avoid
	// paying for two full captures during the usual focus transition.
	if isWindowBatch(l) && recent == "verified" && !repeat {
		// The client already verified this window change. The fresh frame
		// below is still mandatory before admitting another window.
		delay = 0
	}
	if launched {
		delay = 480 * time.Millisecond
	}
	o, err := t.captureDesktop(ctx, l, delay)
	if err != nil {
		return o, err
	}
	// Read through a focus transition without replaying the input. Only
	// a verified direct launch may also need to wait for content paint.
	// All such samples stay local to this observation and are discarded
	// before the next one. An unknown or empty window cannot loop forever.
	if !repeat && round > 0 && recent == "verified" && (location || l.SystemShortcuts()) {
		limit := 1
		if launched {
			limit = 3
		}
		for attempt := 0; attempt < limit; attempt++ {
			unstable := unstableDesktop(o.Nodes, o.Frame.Width, o.Frame.Height)
			// An OS receipt can precede the actual window switch. Allow one
			// fresh sample, without another decision or a second launch.
			switching := location && attempt == 0 && !atDesktopRoot(o.Nodes, want)
			if !switching && !unstable && (!launched || !unpaintedForeground(o)) {
				break
			}
			settle := 350 * time.Millisecond
			if launched {
				settle = time.Duration(240+60*attempt) * time.Millisecond
			}
			t.mu.Lock()
			recheck := t.lease == l && !t.obsoleteLocked() && !t.live.refresh &&
				t.realtime.Phase() == rt.NeedFrame && time.Now().Add(settle+time.Second).Before(t.expires)
			t.mu.Unlock()
			if !recheck {
				break
			}
			clear(o.Pixels)
			next, err := t.captureDesktop(ctx, l, settle)
			if err != nil {
				return cu.Observation{}, err
			}
			if next.Frame.Revision <= o.Frame.Revision {
				clear(next.Pixels)
				return cu.Observation{}, errIncompleteView
			}
			t.mu.Lock()
			t.vision.coalescedReads++
			t.mu.Unlock()
			o = next
		}
	}
	return t.compareDesktop(ctx, l, tracker, repeat, watch, digest, o)
}

func unstableDesktop(nodes []protocol.Node, width, height int) bool {
	label, _ := readOnlyForeground(nodes, width, height)
	return protocol.RestrictedDesktop(nodes) && label == "" &&
		slices.ContainsFunc(nodes, func(n protocol.Node) bool {
			return n.Ref == "surface" && n.Role == "Text" && n.Name == "Desktop · No stable foreground" && len(n.Actions) == 0
		})
}

func (t *computerTask) captureDesktop(ctx context.Context, l *cu.Lease, delay time.Duration) (cu.Observation, error) {
	// Refresh only the rejected image request, never its preceding action
	// or a sequence of tool calls. A pause, revocation or stop wins the wait.
	for attempt := 0; ; attempt++ {
		if delay > 0 {
			start := time.Now()
			select {
			case <-ctx.Done():
				return cu.Observation{}, ctx.Err()
			case <-l.Done():
				return cu.Observation{}, cu.ErrExpired
			case <-time.After(delay):
			}
			t.recordVisualWait(start)
		}
		if err := t.checkStep(ctx); err != nil {
			return cu.Observation{}, err
		}
		o, err := t.captureView(ctx, l)
		if err != nil {
			if attempt >= 2 || !errors.Is(err, cu.ErrRetryObservation) {
				return cu.Observation{}, err
			}
			delay = (200 * time.Millisecond) << attempt
			continue
		}
		if !completeLiveView(o) || o.Frame.TargetWidth != 0 || o.Frame.TargetHeight != 0 {
			clear(o.Pixels)
			return cu.Observation{}, errIncompleteView
		}
		return o, nil
	}
}

// Retain launch identity only within this run. The model still gets the
// new foreground and focus candidates, but cannot reissue this launch.
func (w *workspace) verifiedDesktopStep(op protocol.Operation) string {
	w.navigation.delivered = false
	if op.Kind == "invoke" && op.Ref != "" && op.Ref == w.navigation.ref {
		w.navigation.attempted, w.navigation.delivered = true, true
		w.reads = desktopReads{}
		return "location navigation accepted by OS; verify destination from the new view"
	}
	if w.launch.target != "" {
		w.launch.delivered = w.launchAllowed(op) && op.Key != "win+s"
	}
	if op.Kind == "invoke" {
		for _, n := range w.nodes {
			if n.Ref != op.Ref || n.Role != "Button" {
				continue
			}
			if desktopDetail(n.Name) {
				return w.reads.detail(n.Name)
			}
			w.reads = desktopReads{}
			switch {
			case strings.HasPrefix(n.Name, "Open · "):
				if w.opened == nil {
					w.opened = make(map[string]bool)
				}
				w.opened[n.Name] = true
				return "application window available, check foreground in next observation"
			case strings.HasPrefix(n.Name, "Focus · "):
				return "switched to selected window"
			default:
				return "clicked visible control"
			}
		}
	}
	if op.Kind != "move" {
		w.reads = desktopReads{}
	}
	return desktopStep(op)
}

// Leave the reference, local UI text and typed content out of history.
func desktopStep(op protocol.Operation) string {
	switch op.Kind {
	case "press", "hotkey":
		return op.Kind + " " + op.Key
	case "type", "insert":
		return fmt.Sprintf("%s (%d chars)", op.Kind, utf8.RuneCountInString(op.Text))
	case "click", "double_click", "right_click", "move", "drag", "wheel":
		return fmt.Sprintf("%s (%d,%d)", op.Kind, op.X, op.Y)
	}
	return op.Kind
}

// Record only the cause. Never rebind a label, repeat the invocation or
// retain a reference across observations. The new view needs a new decision.
func (t *computerTask) noteExpiredActionLocked(op protocol.Operation) {
	t.workspace.appEntryExpired = t.vision.fullDesktop && op.Kind == "invoke" &&
		slices.ContainsFunc(t.workspace.nodes, func(n protocol.Node) bool { return n.Ref == op.Ref && protocol.DesktopRecoveryButton(n) })
}
func (t *computerTask) desktopRefreshLocked() {
	t.workspace.discard()
	t.clearViewLocked()
	t.driver.result = ""
	t.driver.progress = append(t.driver.progress, "Observation expired before dispatch. No action sent. Decide again from the new image.")
}

// Discard an expired proposal while it is still private, before creating
// any tool call or receipt. No stale ID, key or coordinate is ever copied.
func (t *computerTask) expireProposalLocked(now time.Time) bool {
	if t.realtime == nil || t.realtime.Phase() != rt.Deciding || t.ctx.Err() != nil || t.workspace.view == nil || t.lease == nil {
		return false
	}
	until := t.vision.validUntil
	if until.IsZero() || now.Add(350*time.Millisecond).Before(until) {
		return false
	}
	t.realtime.ExpireDecision()
	t.desktopRefreshLocked()
	return true
}

func desktopProgress(progress []string) string {
	return strings.Join(progress[max(0, len(progress)-12):], ", ")
}
