package computeruse

import (
	"time"

	"github.com/yosukeno/pogo/computeruse/protocol"
)

// SupportsRealtime describes wire support only. The local operator must
// separately allow observation of a specific foreground window.
func SupportsRealtime(version string) bool {
	return version == "pogo-win/5" || version == "pogo-win-test/5" || SupportsWorkspace(version)
}

// SupportsWorkspace also gates the extended window-local edit gestures.
func SupportsWorkspace(version string) bool {
	return version == "pogo-win/6" || version == "pogo-win-test/6" || SupportsControls(version)
}

// SupportsControls gates per-control UIA state and idempotent interactions.
// A new verb still needs a matching grant, role and current visual reference.
func SupportsControls(version string) bool {
	return version == "pogo-win/7" || version == "pogo-win-test/7" || SupportsDesktopFusion(version)
}

// SupportsDesktopFusion covers both the v8 optional mode and v9 default.
func SupportsDesktopFusion(version string) bool {
	return version == "pogo-win/8" || version == "pogo-win-test/8" || ConnectedDesktop(version)
}

// ConnectedDesktop is advertised only by an interactive managed connection
// opened with desktop access. A local pairing or a legacy login is not one.
func ConnectedDesktop(version string) bool {
	return version == "pogo-win/9" || version == "pogo-win-test/9" || SupportsFullDesktop(version)
}

// SupportsFullDesktop identifies the v10 virtual-screen coordinate space.
// Permission is negotiated separately on each managed control lease.
func SupportsFullDesktop(version string) bool {
	return version == "pogo-win/10" || version == "pogo-win-test/10" || SupportsExtendedKeyboard(version)
}

// SupportsExtendedKeyboard identifies v11 full-desktop key support.
func SupportsExtendedKeyboard(version string) bool {
	return version == "pogo-win/11" || version == "pogo-win-test/11" || SupportsDiveDisplay(version)
}

// ExtendedKeyboard reports protocol support on the actual control channel.
// The caller still needs a full-desktop grant with a current keyboard node.
func (l *Lease) ExtendedKeyboard() bool {
	return l != nil && l.p != nil && SupportsExtendedKeyboard(l.p.version)
}

func SupportsSystemShortcuts(version string) bool {
	return version == "pogo-win/15" || version == "pogo-win-test/15" || SupportsIndependentVision(version)
}

func (l *Lease) SystemShortcuts() bool {
	return l != nil && l.p != nil && SupportsSystemShortcuts(l.p.version)
}

// SupportsIndependentVision indicates that input restrictions do not
// imply pixel redaction. It never adds gesture, key or UIA permissions.
func SupportsIndependentVision(version string) bool {
	return version == "pogo-win/16" || version == "pogo-win-test/16" || SupportsPreview(version)
}

func (l *Lease) IndependentVision() bool {
	return l != nil && l.p != nil && SupportsIndependentVision(l.p.version)
}

// SupportsWindowBatch reports wire support only. The host must authorize
// a separate grant, and the client must echo that exact scope.
func SupportsWindowBatch(version string) bool {
	return version == "pogo-win/18" || version == "pogo-win-test/18" || SupportsWindowActions(version)
}

// CloseVisible reports the scope actually granted for this lease.
func (l *Lease) CloseVisible() bool { return l != nil && l.closeVisible }

// SupportsWindowActions identifies clients which negotiate the exact
// folder-only or minimize scope in addition to the v18 close-visible grant.
func SupportsWindowActions(version string) bool {
	return version == "pogo-win/19" || version == "pogo-win-test/19" || SupportsViewInventory(version)
}

// SupportsViewInventory reports wire support, not permission to read labels.
func SupportsViewInventory(version string) bool {
	return version == "pogo-win/20" || version == "pogo-win-test/20"
}

// ViewInventory returns the exact read scope acknowledged by the client.
func (l *Lease) ViewInventory() string {
	if l == nil {
		return ""
	}
	return l.viewInventory
}

// WindowAction reports only the v19 scoped action. Both the ordinary and
// legacy close-visible leases leave it empty. Check CloseVisible separately.
func (l *Lease) WindowAction() string {
	if l == nil {
		return ""
	}
	return l.windowAction
}

func (l *Lease) windowBatch() bool { return l.CloseVisible() || l.WindowAction() != "" }

// Changes reports the latest available local view revision. This is a
// coalescing hint, not a grant to read or act. Only ObserveVisual binds
// pixels and coordinates to an observation. Select on Done for shutdown.
// Ordinary grants have no change stream and return a nil channel.
func (l *Lease) Changes() <-chan int64 { return l.changes }

// ViewRevision is the newest known local revision on this lease. A
// revision is independent of the write sequence and the control revision.
func (l *Lease) ViewRevision() int64 { return l.revision.Load() }

// Only the connection actor writes to this capacity-one channel.
func (l *Lease) discardChanges() {
	select {
	case <-l.changes:
	default:
	}
}

func (p *peer) viewChanged(m protocol.Message, now time.Time) bool {
	a := p.active
	if !a.matches(m) {
		return true // delayed event from an obsolete grant
	}
	l := a.lease
	if l.changes == nil || a.window == "" || a.window != m.Window {
		return false
	}
	if m.Seq <= a.latestNotice || m.Seq <= l.ViewRevision() {
		return true
	}
	a.latestNotice = m.Seq
	switching := p.pending != nil && p.pending.message.Type == "lease.control"
	if switching || a.paused || l.dispatch.Err() != nil || !now.Before(a.expiry) || now.Sub(a.lastAck) >= watchdog {
		return true
	}
	l.revision.Store(m.Seq)
	l.discardChanges()
	l.changes <- m.Seq // guaranteed room: the actor is the only producer
	return true
}
