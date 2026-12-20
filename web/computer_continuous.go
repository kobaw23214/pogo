package web

import (
	"context"
	"fmt"
	"slices"
	"time"

	cu "github.com/yosukeno/pogo/computeruse"
	rt "github.com/yosukeno/pogo/computeruse/realtime"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

const maxVisualWaits = 6
const visualWaitLimit = 9 * time.Second

// The first/post-action picture must be steady too: a rendering burst can
// otherwise cancel two inferences before the model gets to request watch.
const visualSettle = 450 * time.Millisecond
const initialSettleLimit = 2 * time.Second

// Give the v8 sampler two nominal 83 ms intervals to detect a burst.
// This is the earliest a model may see the candidate. Replies, including a
// plain final answer, still require the whole visualSettle interval.
const fusionPreviewMin = 2 * 83 * time.Millisecond

// Only the first complete observation of a new surface or the read-only
// result of a verified final action qualifies. Watch, edited goals,
// automatic follow-ups and retries after invalidation always settle first.
func (t *computerTask) fusionDeadlineLocked(l *cu.Lease, seq int64, limit time.Time) time.Time {
	v := &t.vision
	if !v.desktopFusion || !v.continuous || !t.live.enabled || t.live.refresh || t.live.final ||
		!t.workspace.enabled || len(t.workspace.apps) < 2 || t.workspace.next != nil ||
		len(t.workspace.remaining) != 0 || t.workspace.transfer != nil ||
		l == nil || t.lease != l || t.obsoleteLocked() || t.ctx.Err() != nil ||
		t.realtime.Phase() != rt.NeedFrame || t.realtime.CanClaim() ||
		v.previous != nil || v.noticedRevision != seq || v.noticedAt.IsZero() {
		return time.Time{}
	}
	p := t.realtime.Progress()
	if p.Invalidated != 0 || seq != p.Presented+1 || l.ViewRevision() != seq ||
		p.Observations != 0 && (t.live.lastAction != "verified" || !t.workspace.afterSwitch && !t.workspace.reporting) {
		return time.Time{}
	}
	select {
	case <-l.Done():
		return time.Time{}
	default:
	}
	until := v.noticedAt.Add(visualSettle)
	if !until.Before(limit) || !until.Before(t.expires) {
		return time.Time{}
	}
	return until
}

// A quick upload can beat the minimum preview age. Sleep only to the
// preview boundary, then recheck the lease, notice and decision phase.
func (t *computerTask) overlapFusionSettle(ctx context.Context, l *cu.Lease, seq int64, limit time.Time) bool {
	for ctx.Err() == nil {
		t.mu.Lock()
		until := t.fusionDeadlineLocked(l, seq, limit)
		now := time.Now()
		if !now.Before(until) {
			t.mu.Unlock()
			return false
		}
		preview := until.Add(fusionPreviewMin - visualSettle)
		if !now.Before(preview) {
			t.vision.settlingUntil = until
			t.mu.Unlock()
			return true
		}
		t.mu.Unlock()
		timer := time.NewTimer(time.Until(preview))
		select {
		case <-ctx.Done():
		case <-l.Done():
			timer.Stop()
			t.recordVisualWait(now)
			return false
		case <-t.vision.wake:
		case <-timer.C:
		}
		timer.Stop()
		t.recordVisualWait(now)
	}
	return false
}

// The provider may reply faster than the remaining quiet interval. Never
// block pause, stop, or the notification goroutine while waiting for it.
func (t *computerTask) awaitFusionSettle(ctx context.Context, until time.Time) {
	if left := time.Until(until); left > 0 {
		defer t.recordVisualWait(time.Now())
		timer := time.NewTimer(left)
		defer timer.Stop()
		select {
		case <-ctx.Done():
		case <-t.ctx.Done():
		case <-timer.C:
		}
	}
}

// Only a notice for this exact revision can overlap inference or upload
// with settling. Never use a timestamp from the remote clock or an older
// revision. An upload without a matching notice gets the entire interval.
func (v *computerVision) quietUntil(seq int64, now time.Time) time.Time {
	if seq == v.noticedRevision && !v.noticedAt.IsZero() {
		return v.noticedAt.Add(visualSettle)
	}
	return now.Add(visualSettle)
}

// Return the exact revision that was quiet for visualSettle, or zero if
// the shared budget expired. A change while uploading must settle again.
func (t *computerTask) waitForImage(ctx context.Context, l *cu.Lease, phase rt.Phase, after int64, until time.Time) (int64, error) {
	defer t.recordVisualWait(time.Now())
	var newest int64
	var settled time.Time
	var timer *time.Timer
	for {
		select {
		case <-ctx.Done():
			return 0, ctx.Err()
		case <-l.Done():
			return 0, cu.ErrExpired
		default:
		}
		t.mu.Lock()
		valid := !t.obsoleteLocked() && t.realtime.Phase() == phase && t.lease == l
		seq := l.ViewRevision()
		now := time.Now()
		if seq > after && seq != newest {
			newest = seq
			settled = t.vision.quietUntil(seq, now)
		}
		t.mu.Unlock()
		if !valid {
			return 0, errObsoleteComputerCall
		}
		if !now.Before(until) {
			return 0, nil
		}
		next := until
		if seq > after {
			if !now.Before(settled) {
				return seq, nil
			}
			if settled.Before(next) {
				next = settled
			}
		}
		if timer == nil {
			timer = time.NewTimer(time.Until(next))
			defer timer.Stop()
		} else {
			timer.Reset(time.Until(next))
		}
		select {
		case <-ctx.Done():
			return 0, ctx.Err()
		case <-l.Done():
			return 0, cu.ErrExpired
		case <-t.vision.wake:
		case <-timer.C:
		}
	}
}

// The initial observation settles after its first upload. An explicit
// watch waits for a newer revision before uploading. Both coalesce bursts
// into one model call, with a single bounded wait and no stale input.
func (t *computerTask) continuousView(ctx context.Context, l *cu.Lease, watch bool) (cu.Observation, error) {
	t.mu.Lock()
	phase := t.realtime.Phase()
	after := t.realtime.Progress().Presented
	baseline := t.vision.previousDigest
	t.mu.Unlock()
	if watch && phase != rt.Watching || !watch && phase != rt.NeedFrame && phase != rt.Deciding {
		return cu.Observation{}, errObsoleteComputerCall
	}
	until := time.Now().Add(initialSettleLimit)
	if watch {
		until = time.Now().Add(visualWaitLimit)
	}
	var stable int64
	var err error
	for read := 0; ; read++ {
		if watch && stable == 0 {
			stable, err = t.waitForImage(ctx, l, phase, after, until)
			if err != nil {
				return cu.Observation{}, err
			}
		}
		if err := t.checkStep(ctx); err != nil {
			return cu.Observation{}, err
		}
		o, err := t.captureView(ctx, l)
		if err != nil {
			return cu.Observation{}, err
		}
		if !completeLiveView(o) {
			clear(o.Pixels)
			return cu.Observation{}, errIncompleteView
		}
		seq := o.Frame.Revision
		if !watch && read == 0 && t.overlapFusionSettle(ctx, l, seq, until) {
			return o, nil
		}
		if seq > stable && time.Now().Before(until) {
			// A fresh upload can introduce a revision even before its
			// notification. Start the quiet interval at that revision.
			stable, err = t.waitForImage(ctx, l, phase, seq-1, until)
			if err != nil {
				clear(o.Pixels)
				return cu.Observation{}, err
			}
		}
		changed := !watch || (seq > after && baseline != "" && baseline != o.Frame.SHA256)
		if stable == seq && seq == l.ViewRevision() && changed && time.Now().Before(until) {
			return o, nil
		}
		if stable == 0 || read >= 5 || !time.Now().Before(until) {
			t.mu.Lock()
			if !t.obsoleteLocked() && t.realtime.Phase() == phase {
				t.vision.finalSample = true
			}
			t.mu.Unlock()
			return o, nil
		}
		// If these pixels returned to the baseline, wait for another
		// notice. If a newer revision already settled, read it directly.
		if stable <= seq {
			after = max(seq, after)
			stable = 0
		}
		clear(o.Pixels)
	}
}

func (v *computerVision) signal() {
	select {
	case v.wake <- struct{}{}:
	default:
	}
}
func (v *computerVision) forget() {
	v.noticedRevision, v.noticedAt = 0, time.Time{}
	v.clearSettlement()
	v.previous = nil
	v.previousSurface = [32]byte{}
	v.previousLayout = ""
	v.change = desktopChange{}
	v.previousEdges = cu.DesktopEdges{}
	v.previousRevision = 0
	v.previousDigest = ""
	v.finalSample = false
}

func (v *computerVision) clearSettlement() {
	v.settlingUntil = time.Time{}
	v.pendingOverlap = 0
}

// Use the actual Stream call boundaries. A reserved preview, prompt
// construction, a host-only command and a fast reply's remaining wait do
// not count. Commit this sample only if StartComputerTurn accepts it.
func (t *computerTask) ComputerVisionInterval(requested, returned time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	v := &t.vision
	if v.settlingUntil.IsZero() || t.live.cancelModel == nil || t.ctx.Err() != nil ||
		t.obsoleteLocked() || t.lease == nil || t.realtime.Phase() != rt.Deciding ||
		t.image == nil || t.realtime.Progress().Presented != t.lease.ViewRevision() {
		return
	}
	start := v.settlingUntil.Add(fusionPreviewMin - visualSettle)
	if requested.After(start) {
		start = requested
	}
	if returned.After(v.settlingUntil) {
		returned = v.settlingUntil
	}
	if returned.After(start) {
		v.pendingOverlap = returned.Sub(start)
	}
}

// Only a temporal comparison in this exact foreground scope may retain
// a preceding picture. Its metadata and UI references are never retained.
func (t *computerTask) rememberViewLocked() {
	if !t.vision.continuous || t.image == nil || t.workspace.view != nil && t.workspace.view.DesktopRestricted && (!t.workspace.view.ReadOnlyPixels || t.vision.currentLayout == "") {
		return
	}
	old := *t.image
	old.ImageRef = "previous"
	t.vision.previous = &old
	if t.vision.fullDesktop {
		t.vision.previousSurface = desktopSurface(t.workspace.nodes)
		t.vision.previousLayout = t.vision.currentLayout
		t.vision.previousEdges = t.vision.currentEdges
	}
	t.vision.previousDigest = t.vision.currentDigest
	t.vision.previousRevision = t.realtime.Progress().Presented
}
func (t *computerTask) hasComparisonLocked() bool {
	v := &t.vision
	return v.continuous && v.previous != nil && t.image != nil && v.previousRevision < t.realtime.Progress().Presented && v.currentDigest != v.previousDigest
}
func (t *computerTask) modelFramesLocked(b *llm.Block) {
	if t.image == nil {
		return
	}
	v := &t.vision
	if t.hasComparisonLocked() {
		if !v.fullDesktop {
			b.Text += "\nTwo frames in chronological order. The first is historical. Interpret changes over time. Act only on the second."
		}
		b.Images = []llm.Block{*v.previous, *t.image}
	} else {
		b.Images = []llm.Block{*t.image}
	}
	if v.continuous {
		b.Text += fmt.Sprintf("\nContinuous observation: watch calls=%d, frames supplied=%d.", v.waits, len(b.Images))
		if v.fullDesktop {
			if note := v.change.evidence(); note != "" {
				b.Text += "\n" + note
				// Labels and action refs are already present in the actor's
				// view. Add only the shared change-to-control associations.
				if scene := v.scene; scene != nil && scene.frame == t.image.ImageRef {
					for _, hint := range scene.hints[:scene.hintCount] {
						if hint.Overlap {
							b.Text += fmt.Sprintf(" Change overlaps %s at %v.", hint.Kind, hint.Box)
						}
					}
				}
			} else if len(b.Images) == 1 {
				b.Text += " One frame cannot prove change."
			}
		} else if len(b.Images) == 1 {
			b.Text += " A single frame cannot establish a change. If a comparison is required, watch when available, otherwise report incomplete evidence."
		}
	}
	v.samples += len(b.Images)
}

// Narrow proposed tools to visible, authorized control types. A visual
// button click will still be hit-tested on the Windows client.
func (t *computerTask) frameOperations(st *tools.ComputerState, caps []string) {
	if !t.vision.controls || st.View == nil {
		return
	}
	available := map[string]bool{}
	for _, n := range t.workspace.nodes {
		for _, action := range n.Actions {
			switch action {
			case "check", "uncheck", "select":
				if slices.Contains(caps, "invoke") {
					available[action] = true
				}
			case "focus":
				if slices.Contains(caps, "set_value") {
					available[action] = true
				}
			case "invoke", "set_value", "scroll":
				if !slices.Contains(caps, action) {
					continue
				}
				available[action] = true
				if action == "set_value" {
					for _, kind := range []string{"type", "insert", "hotkey", "press"} {
						available[kind] = true
					}
				}
				if len(n.Bounds) == 4 && slices.Contains(caps, "point") {
					if action == "scroll" {
						available["wheel"] = true
						continue
					}
					available["click"], available["move"], available["right_click"] = true, true, true
					if action == "set_value" {
						available["drag"], available["double_click"] = true, true
					}
				}
			}
		}
	}
	verbs := append(st.Operations, "check", "uncheck", "select", "focus")
	st.Operations = slices.DeleteFunc(verbs, func(v string) bool { return !available[v] })
	if len(st.Operations) == 0 {
		st.Actions = slices.DeleteFunc(st.Actions, func(a string) bool { return a == "act" })
	}
}
