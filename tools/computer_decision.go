package tools

import (
	"encoding/json"
	"errors"
	"slices"

	strict "github.com/go-json-experiment/json"
	"github.com/yosukeno/pogo/computeruse/protocol"
)

// ComputerDetailMarker labels a private enlargement of the current image.
// A colon cannot occur in an observation ID. Strip this before inference.
const ComputerDetailMarker = "desktop:same-frame-detail"

// DecisionView is ephemeral. These short model references have no authority
// outside the particular observation that assigned them.
type DecisionView struct {
	PreviousTargetClosed bool // Host-checked native terminal observation, never inferred from a title.

	// Only the host can mark a focused, non-sensitive editable field.
	DesktopField              bool
	DesktopRestricted         bool   // only current Open/Focus entry points may be invoked
	ReadOnlyPixels            bool   // v16: actual screen pixels independent of permission to operate
	ForegroundBox             [4]int // optional read-only xywh, never an input binding
	ElevatedForeground        string // Read-only process basename, never a title or an operation target.
	DesktopProtected          bool   // no device pixels may enter the vision prompt
	DesktopAppsLoading        bool
	ForegroundDetail          bool // host-provided view label only, never an authorization input
	ZoomedView                bool
	ScreenMode                string
	WindowState               string // native placement, distinct from monitor coverage
	CurrentLocation           string // positive same-frame OS root identity, no path
	StatusItems               string // canonical foreground status-bar total in this frame only, empty if unknown
	SourceApp                 string // host-verified active workspace, never a model argument
	Observation, Frame        string
	TargetWidth, TargetHeight int // actionable pixels (whole frame in full-desktop mode)
	Refs                      map[string]string
	Apps                      []string
	// Routing hints only. The private observation holds names and values.
	HasHandoff, ReturnBlocked, Recovery bool
}

// A continuation is a proposal, not a wire operation. It cannot carry
// coordinates, change applications, or paste arbitrary control messages.
type ComputerStep struct {
	Kind string `json:"kind"`
	Ref  string `json:"ref"`
	Text string `json:"text,omitempty"`
	Key  string `json:"key,omitempty"`
}

func (s ComputerStep) valid(last bool) bool {
	if !validComputerString(s.Ref, 96) {
		return false
	}
	switch s.Kind {
	case "click":
		return last && s.Text == "" && s.Key == ""
	case "type", "insert":
		return s.Key == "" && validComputerString(s.Text, 1024)
	case "press", "hotkey":
		if s.Text != "" || protocol.IsDesktopOnlyKey(s.Kind, s.Key) {
			return false
		}
		_, err := protocol.Encode(protocol.Message{Type: "act", ID: "v", Conn: "v", Lease: "v", Window: "v", Observation: "v", ActionID: "v", Seq: 1, DeadlineMS: 1, Fence: 1, Op: &protocol.Operation{Kind: s.Kind, Ref: s.Ref, Key: s.Key}})
		return err == nil
	}
	return false
}

var badDecision = errors.New("invalid or stale desktop decision")

// Resolve short refs before the ordinary tool validation and review path.
// Keep the original property presence (including zero-valued coordinates).
func ExpandComputerDecision(raw json.RawMessage, st ComputerState) (json.RawMessage, error) {
	v := st.View
	if v == nil || !st.Realtime {
		return raw, nil
	}
	var body map[string]json.RawMessage
	if len(raw) > protocol.MaxBytes || strict.Unmarshal(raw, &body) != nil {
		return nil, badDecision
	}
	var action string
	if json.Unmarshal(body["action"], &action) != nil {
		return nil, badDecision
	}
	if action != "act" && action != "switch_app" {
		return raw, nil
	}
	if v.Observation == "" || body["observation"] != nil {
		return nil, badDecision
	}
	body["observation"], _ = json.Marshal(v.Observation)
	if action == "act" {
		var op map[string]json.RawMessage
		if json.Unmarshal(body["op"], &op) != nil || op == nil || op["frame_id"] != nil {
			return nil, badDecision
		}
		var kind string
		if json.Unmarshal(op["kind"], &kind) != nil {
			return nil, badDecision
		}
		if st.FullDesktop && (kind == "type" || kind == "insert" || kind == "press" || kind == "hotkey") {
			// The focus endpoint belongs to this observation. Its fixed
			// protocol name cannot grant access if it was not advertised.
			var ref string
			if op["ref"] != nil && (json.Unmarshal(op["ref"], &ref) != nil ||
				ref != protocol.KeyboardRef && v.Refs[ref] != protocol.KeyboardRef) {
				return nil, badDecision
			}
			op["ref"], _ = json.Marshal(protocol.KeyboardRef)
		} else if op["ref"] != nil {
			var ref string
			if json.Unmarshal(op["ref"], &ref) != nil || v.Refs[ref] == "" {
				return nil, badDecision
			}
			op["ref"], _ = json.Marshal(v.Refs[ref])
		} else if op["x"] != nil && op["y"] != nil && v.Frame != "" {
			op["frame_id"], _ = json.Marshal(v.Frame)
		}
		body["op"], _ = json.Marshal(op)
		if body["then"] != nil {
			if st.FullDesktop {
				if kind != "type" || !st.CanFollowText() {
					return nil, badDecision
				}
				steps, ok := expandTextFollowup(body["then"])
				if !ok {
					return nil, badDecision
				}
				body["then"], _ = json.Marshal(steps)
				return json.Marshal(body)
			}
			var steps []ComputerStep
			if strict.Unmarshal(body["then"], &steps, strict.RejectUnknownMembers(true)) != nil || len(steps) < 1 || len(steps) > 3 {
				return nil, badDecision
			}
			for i := range steps {
				steps[i].Ref = v.Refs[steps[i].Ref]
				if !steps[i].valid(i == len(steps)-1) {
					return nil, badDecision
				}
			}
			body["then"], _ = json.Marshal(steps)
		}
	}
	return json.Marshal(body)
}

func decisionAllowed(in ComputerRequest, s ComputerState) bool {
	if s.FullDesktop {
		if !s.Realtime || !s.Visual || in.Transfer != nil || in.ReportAfter {
			return false
		}
		if len(in.Then) > 0 && (!s.CanFollowText() || !in.IsTextFollowup()) {
			return false
		}
		switch in.Action {
		case "observe", "watch", "finish":
		case "act":
			if s.View == nil || s.View.Observation == "" || s.View.Frame == "" ||
				s.View.TargetWidth < 1 || s.View.TargetHeight < 1 || in.Op == nil {
				return false
			}
			switch in.Op.Kind {
			case "type", "insert", "press", "hotkey":
				if in.Op.Ref != protocol.KeyboardRef {
					return false
				}
			case "invoke":
				if in.Op.Ref == protocol.KeyboardRef {
					return false
				}
			case "click", "double_click", "right_click", "drag", "move", "wheel":
			default:
				return false
			}
		default:
			return false
		}
	}
	if app, plan, ok := LiteralTransferPlan(s); ok && in.Action != "finish" {
		if in.Action != "switch_app" || in.App != app || in.Transfer == nil || *in.Transfer != plan {
			return false
		}
		if width := TransferDigits(s.Goal); width < 0 || width > 0 && (len(in.Text) != width || !digitValue.MatchString(in.Text)) {
			return false
		}
	}
	if in.Transfer != nil && (in.Action != "switch_app" || !s.AllowTransfer || len(s.Corrections) > 0 || s.Remaining < 10 || !in.Transfer.Matches(s.Goal, in.Text)) {
		return false
	}
	if in.ReportAfter && (!s.AllowReportAfter || in.Action != "act" || len(in.Then) == 0) {
		return false
	}
	if in.Action == "watch" {
		return s.Realtime && s.Continuous && s.View != nil
	}
	if in.Action == "switch_app" {
		return s.Realtime && s.View != nil && in.Observation == s.View.Observation && slices.Contains(s.View.Apps, in.App)
	}
	if len(in.Then) > 0 {
		if !s.FullDesktop && in.IsTextFollowup() {
			return false
		}
		if !s.Realtime || s.View == nil || in.Observation != s.View.Observation || s.Remaining < 2*(len(in.Then)+1) {
			return false
		}
		for _, step := range in.Then {
			if !slices.Contains(s.Operations, step.Kind) {
				return false
			}
		}
	}
	if in.Action == "act" && s.View != nil {
		if in.Observation != s.View.Observation || in.Op == nil {
			return false
		}
		if in.Op.Ref != "" {
			for _, ref := range s.View.Refs {
				if in.Op.Ref == ref {
					return true
				}
			}
			return false
		}
		if v := s.View; v.TargetWidth != 0 || v.TargetHeight != 0 {
			inside := func(x, y int) bool { return x >= 0 && x < v.TargetWidth && y >= 0 && y < v.TargetHeight }
			if !inside(in.Op.X, in.Op.Y) || (in.Op.Kind == "drag" && !inside(in.Op.ToX, in.Op.ToY)) {
				return false
			}
		}
		return in.Op.FrameID != "" && in.Op.FrameID == s.View.Frame
	}
	return true
}
