package web

import (
	"context"
	"crypto/sha256"
	"fmt"
	"slices"
	"strings"
	"time"

	cu "github.com/yosukeno/pogo/computeruse"
	"github.com/yosukeno/pogo/computeruse/protocol"
)

// A verified desktop input starts a new observation budget. Switching the
// view, expiry, invalid proposals and moving the pointer do not buy reads.
type desktopReads struct {
	count, quiet, moving int
	details              [][32]byte
	restored             bool
}

func (r *desktopReads) limited() bool {
	return r.count >= 3 || r.quiet >= 2 || r.moving >= 2
}

func desktopDetail(name string) bool {
	return name == "Inspect foreground" || name == "Show desktop view" || strings.HasPrefix(name, "Zoom · ")
}

func (r *desktopReads) hides(name string) bool {
	if !desktopDetail(name) {
		return false
	}
	if name == "Show desktop view" {
		return r.restored
	}
	return len(r.details) >= 2 || slices.Contains(r.details, sha256.Sum256([]byte(name)))
}

func (r *desktopReads) detail(name string) string {
	if name == "Show desktop view" {
		r.restored = true
		return "restored desktop view"
	}
	r.details = append(r.details, sha256.Sum256([]byte(name)))
	if name == "Inspect foreground" {
		return "requested foreground detail"
	}
	return "requested one zoomed region"
}

// This identifier never enters a prompt or receipt. A transition, detail
// crop or protected view cannot contribute evidence about another layout.
func frameLayout(nodes []protocol.Node, width, height int, independent bool) string {
	surface := desktopSurface(nodes)
	if surface == [32]byte{} {
		return ""
	}
	mode, epoch := "", ""
	for _, n := range nodes {
		if n.Ref == "screen_mode" && n.Role == "Text" && len(n.Actions) == 0 {
			mode = n.Name
		}
		if n.Ref == "desktop_epoch" {
			if epoch != "" || n.Name == "" || n.Role != "Text" || len(n.Actions) != 0 {
				return ""
			}
			epoch = n.Name
		}
	}
	if protocol.RestrictedDesktop(nodes) {
		if !independent || epoch == "" {
			return ""
		}
		app, box := readOnlyForeground(nodes, width, height)
		if app == "" {
			return ""
		}
		surface = sha256.Sum256([]byte(fmt.Sprintf("read-only/%q/%v", app, box)))
	}
	key := sha256.Sum256([]byte(fmt.Sprintf("%x/%d/%d/%q/%q", surface, width, height, mode, epoch)))
	return string(key[:])
}

type desktopChange struct {
	first, last computerMotion
	resampled   bool
}

func quietDesktop(m computerMotion) bool {
	return m.Kind == "still" || m.Kind == "minor"
}

// Keep tile descriptors across verified inputs so the post-action view
// can be compared without retaining or uploading another image. The tracker
// is scoped to one uninterrupted lease. It resets on geometry/owner changes.
func trackDesktop(tracker *computerMotionTracker, o cu.Observation, independent bool) computerMotion {
	if o.Frame == nil || o.MIME != "image/png" || o.Truncated {
		tracker.reset()
		return computerMotion{}
	}
	layout := frameLayout(o.Nodes, o.Frame.Width, o.Frame.Height, independent)
	return tracker.observe(o.Pixels, layout)
}

func (t *computerTask) compareDesktop(ctx context.Context, l *cu.Lease, tracker *computerMotionTracker, repeat, watch bool, digest string, o cu.Observation) (cu.Observation, error) {
	change := desktopChange{last: trackDesktop(tracker, o, l.IndependentVision())}
	if repeat {
		// A single extra local sample can distinguish sustained movement
		// from a repaint or give a briefly stationary view time to change.
		const gap = 380 * time.Millisecond
		t.mu.Lock()
		enoughTime := time.Now().Add(gap + time.Second).Before(t.expires)
		t.mu.Unlock()
		if (watch || digest == o.Frame.SHA256) && change.last.Kind != "" && change.last.Kind != "unknown" &&
			change.last.Kind != "baseline" && enoughTime {
			clear(o.Pixels)
			next, err := t.captureDesktop(ctx, l, gap)
			if err != nil {
				return cu.Observation{}, err
			}
			o = next
			change.first, change.resampled = change.last, true
			change.last = trackDesktop(tracker, o, l.IndependentVision())
			if change.last.Kind == "baseline" || change.last.Kind == "unknown" {
				change.first, change.last = computerMotion{}, computerMotion{}
			}
		}
	}
	if repeat {
		if err := t.checkStep(ctx); err != nil {
			clear(o.Pixels)
			return cu.Observation{}, err
		}
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.ctx.Err() != nil || ctx.Err() != nil || t.lease != l || t.vision.motion != tracker || t.obsoleteLocked() {
		clear(o.Pixels)
		return cu.Observation{}, errObsoleteComputerCall
	}
	if repeat {
		t.vision.recordDesktopRead(&t.workspace.reads, change)
	} else {
		// First and required post-action frames do not consume the
		// voluntary read budget, even when their pixels are unchanged.
		t.vision.change = change
	}
	return o, nil
}

func (v *computerVision) recordDesktopRead(r *desktopReads, c desktopChange) {
	v.change = c
	limited := r.limited()
	r.count++
	if c.resampled {
		v.coalescedReads++
	}
	if quietDesktop(c.last) && (!c.resampled || quietDesktop(c.first)) {
		r.quiet++
		v.staticReads++
	} else {
		r.quiet = 0
	}
	if c.last.Kind == "motion" {
		v.motionReads++
		r.moving++
	} else {
		r.moving = 0
	}
	if !limited && r.limited() {
		v.readLimits++
	}
}

// Keep pixel estimates private to this decision. A changed region can be
// a transition or an unrelated animation. It never verifies an action.
func (c desktopChange) evidence() string {
	m := c.last
	if m.Kind == "" || m.Kind == "baseline" || m.Kind == "unknown" {
		return ""
	}
	var s strings.Builder
	if c.resampled {
		fmt.Fprintf(&s, "Three local samples. First interval: %s. ", c.first.Kind)
	}
	fmt.Fprintf(&s, "Latest interval: %s, estimated %.2f%% changed.", m.Kind, 100*m.Ratio)
	if m.W > 0 && m.H > 0 {
		fmt.Fprintf(&s, " Main region x,y,w,h=[%d,%d,%d,%d], %.1f%% of view.", m.X, m.Y, m.W, m.H, m.RegionRatio*100)
	}
	switch m.Kind {
	case "motion":
		s.WriteString(" Repeated motion in the same region. If this is the requested content and the goal is met, finish now.")
	case "still", "minor":
		s.WriteString(" No substantial movement in this interval. Check small indicators and available controls before deciding.")
	default:
		s.WriteString(" A single change may be a transition.")
	}
	if m.Minor {
		s.WriteString(" Small details also changed.")
	}
	return s.String()
}
