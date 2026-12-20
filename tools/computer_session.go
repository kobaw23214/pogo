package tools

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"slices"

	"github.com/yosukeno/pogo/computeruse/protocol"
	"github.com/yosukeno/pogo/llm"
)

// ComputerState belongs to one direct, authorized run. The host, never the
// model, chooses the scope and supplies the current permitted action set.
type ComputerState struct {
	AllowTransfer     bool
	AllowReportAfter  bool
	Continuous        bool
	VisionModel       string
	View              *DecisionView
	Realtime          bool
	FullDesktop       bool
	SnapshotOnly      bool   // One full-desktop observation, then a tool-free answer.
	SingleClick       bool   // Initial single-click request with final readback.
	ClarifiedClick    bool   // Resolve a corrected target, click at most once, then report.
	ReferenceGoal     string // Prior direct user request, never an earlier tool plan.
	DiveContext       string `json:"-"` // Bounded private dialogue for referents, not part of the executable goal.
	InventoryScope    string // Verified by the host, never set by the model.
	AppEntryExpired   bool   // Last Open/Focus was invalidated before dispatch.
	ReadLimit         bool   // The host has exhausted voluntary desktop refreshes.
	SystemShortcuts   bool   // Requires a v15 full desktop lease.
	DirectLaunch      bool   // First decision of a single launch-and-read request.
	DirectLocation    bool
	WindowBatch       bool
	WindowAction      string
	WindowBatchReport string
	LocationTarget    string
	LocationAttempted bool
	UsedLaunchKeys    []string
	RouteFailed       bool
	PointerFallback   bool     // No further key attempts until a new route is used.
	RefusedShortcuts  []string // Confirmed non-delivery in this application on this run.
	ExtendedKeyboard  bool     // Negotiated independently from full desktop support.
	ViewRevision      int64
	Operations        []string
	LastCall, Receipt string
	Progress, Reason  string
	Refresh, Connect  bool
	Phase             string
	Actions           []string
	// Initial is a host-resolved high-level command. It still goes through
	// the Agent tool review, policy, validation and receipt path.
	Initial     *ComputerRequest
	Goal        string
	Corrections []string
	Additions   int // Number of trailing Corrections to apply cumulatively.
	Remaining   int
	Visual      bool
}

func (s ComputerState) OneClick() bool { return s.SingleClick || s.ClarifiedClick }

type ComputerController interface {
	ComputerRun
	ComputerState() ComputerState
	ClaimComputerCommand() bool
}

// ComputerSheet describes a bounded, ordered operation on one already
// authorized worksheet. No formula, file name, worksheet or range selector.
type ComputerSheet struct {
	Cells []ComputerCell `json:"cells"`
	Save  bool           `json:"save,omitempty"`
}
type ComputerCell struct {
	Address string `json:"address"`
	Text    string `json:"text"`
}

var plainExcelValue = regexp.MustCompile(`^(?:-?(?:0|[1-9][0-9]*)(?:\.[0-9]+)?|\p{L}[\p{L}\p{Nd} _.,。，！、（）()\-]*)$`)

func (sheet *ComputerSheet) valid() bool {
	if sheet == nil || len(sheet.Cells) == 0 || len(sheet.Cells) > 8 {
		return false
	}
	seen := map[string]bool{}
	for _, cell := range sheet.Cells {
		a := cell.Address
		if len(a) != 2 || a[0] < 'A' || a[0] > 'D' || a[1] < '1' || a[1] > '8' || seen[a] || !validComputerString(cell.Text, 256) || !plainExcelValue.MatchString(cell.Text) {
			return false
		}
		seen[a] = true
	}
	return true
}

func realtimeVerb(kind string) bool {
	switch kind {
	case "check", "uncheck", "select", "focus", "insert", "wheel", "move", "click", "double_click", "right_click", "drag", "type", "press", "hotkey":
		return true
	}
	return false
}

// Command admission is shared between typed host plans and model calls.
// Callers cannot use this interface to mint a ticket, grant access to a
// different window, or dispatch after their turn ends.
func ValidateComputerCommand(raw json.RawMessage, state ComputerState) (ComputerRequest, error) {
	in, err := decodeComputerRequest(raw)
	if err != nil {
		return ComputerRequest{}, err
	}
	if in.Op != nil && (state.Realtime && !slices.Contains(state.Operations, in.Op.Kind) || !state.Realtime && realtimeVerb(in.Op.Kind) ||
		(in.Op.Kind == "press" || in.Op.Kind == "hotkey") && !slices.Contains(state.Keys(in.Op.Kind), in.Op.Key)) {
		return ComputerRequest{}, errors.New("operation not available for this view")
	}
	if !decisionAllowed(in, state) || !slices.Contains(state.Actions, in.Action) || (in.Visual && !state.Visual) {
		return ComputerRequest{}, errors.New("computer action unavailable in current state")
	}
	return in, nil
}

func (s ComputerState) Keys(kind string) []string {
	if s.PointerFallback {
		return nil
	}
	keys := protocol.KeysForGrant(kind, s.FullDesktop, s.ExtendedKeyboard, s.SystemShortcuts)
	if kind == "hotkey" && len(s.UsedLaunchKeys) > 0 {
		keys = slices.DeleteFunc(keys, func(key string) bool { return slices.Contains(s.UsedLaunchKeys, key) })
	}
	if kind == "hotkey" && len(s.RefusedShortcuts) != 0 {
		keys = slices.DeleteFunc(keys, func(k string) bool { return slices.Contains(s.RefusedShortcuts, k) })
	}
	if s.DirectLaunch {
		// Intersect with the negotiated vocabulary, including the search
		// fallback. Never infer a key from the target name.
		keys = slices.DeleteFunc(keys, func(k string) bool {
			return kind != "hotkey" || !protocol.IsLaunchKey(k) && k != "win+s"
		})
	}
	return keys
}

// Operation families used by both the compact prompt and its schema.
// These are display hints, never a substitute for dispatch validation.
func (s ComputerState) HasOperation(kinds ...string) bool {
	for _, kind := range kinds {
		if slices.Contains(s.Operations, kind) {
			return true
		}
	}
	return false
}

func (s ComputerState) HasGesture() bool {
	return s.HasOperation("click", "double_click", "right_click", "move", "drag", "wheel", "point")
}

func (s ComputerState) MaxFollowups() int {
	if s.FullDesktop || s.View == nil || !s.HasOperation("type") {
		return 0
	}
	return min(3, max(0, s.Remaining/2-1))
}

// A compact view supplies its own handles. Do not advertise unrelated
// gesture parameters in the schema of a checkbox or a read-only control.
func (s ComputerState) compactOperationFields(ops map[string]any) {
	delete(ops, "frame_id")
	// These are already described by the current view and gesture hints.
	// Keep type, range and enum constraints, drop duplicate prose in op/then.
	for _, key := range []string{"x", "y", "to_x", "to_y", "ref", "steps", "text"} {
		if field, ok := ops[key].(map[string]any); ok {
			delete(field, "description")
		}
	}
	if s.View.TargetWidth > 0 && s.View.TargetHeight > 0 {
		for key, limit := range map[string]int{"x": s.View.TargetWidth, "to_x": s.View.TargetWidth, "y": s.View.TargetHeight, "to_y": s.View.TargetHeight} {
			axis := ops[key].(map[string]any)
			axis["minimum"], axis["maximum"] = 0, limit-1
		}
	}
	if !s.HasGesture() {
		delete(ops, "x")
		delete(ops, "y")
	}
	if !s.HasOperation("drag") {
		delete(ops, "to_x")
		delete(ops, "to_y")
	}
	if !s.HasOperation("scroll", "wheel") {
		delete(ops, "direction")
		delete(ops, "steps")
	}
	if !s.HasOperation("type", "insert", "set_value") {
		delete(ops, "text")
	}
	if s.HasOperation("press", "hotkey") {
		var keys []string
		for _, kind := range []string{"press", "hotkey"} {
			if s.HasOperation(kind) {
				keys = append(keys, s.Keys(kind)...)
			}
		}
		ops["key"] = map[string]any{"type": "string", "enum": keys}
	} else {
		delete(ops, "key")
	}
	if s.FullDesktop {
		if s.HasOperation("invoke") {
			ops["ref"] = map[string]any{"type": "string"}
		} else {
			delete(ops, "ref")
		}
		if s.HasOperation("wheel") {
			ops["steps"] = map[string]any{"type": "integer", "minimum": 1, "maximum": 5}
		}
	}
}

func (s ComputerState) followupSchema(ops map[string]any, n int) map[string]any {
	kinds := slices.DeleteFunc([]string{"type", "insert", "press", "hotkey", "click"}, func(k string) bool { return !s.HasOperation(k) })
	stepProps := map[string]any{"kind": map[string]any{"type": "string", "enum": kinds}, "ref": ops["ref"], "text": ops["text"]}
	if key := ops["key"]; key != nil {
		stepProps["key"] = key
	}
	step := object([]string{"kind", "ref"}, stepProps)
	step["additionalProperties"] = false
	return map[string]any{"type": "array", "minItems": 1, "maxItems": n, "items": step, "description": "Same view only. Optional final button click."}
}

// ComputerDecisionSchema deliberately drops irrelevant arguments. In
// particular a read-only inventory cannot accept a control ref or a command.
func ComputerDecisionSchema(s ComputerState) llm.ToolSchema {
	if _, _, ok := LiteralTransferPlan(s); ok {
		return literalDecisionSchema(s)
	}
	// Never serialize a null or empty enum while a view is unavailable.
	// Prune only unavailable alternatives on a local copy of the state.
	s.Actions = slices.DeleteFunc(slices.Clone(s.Actions), func(action string) bool {
		return action == "act" && s.Realtime && len(s.Operations) == 0 ||
			action == "switch_app" && (s.View == nil || len(s.View.Apps) == 0)
	})
	if s.FullDesktop {
		// Tool order is part of the rendered prefix. Never sort a slice
		// belonging to the live controller, or union different grants.
		slices.Sort(s.Actions)
		s.Actions = slices.Compact(s.Actions)
		s.Operations = slices.Clone(s.Operations)
		slices.Sort(s.Operations)
		s.Operations = slices.Compact(s.Operations)
	}
	if len(s.Actions) == 0 {
		// The driver will not ask for a decision in a paused/empty phase.
		// Even a diagnostic schema for it must not advertise any operation.
		empty := object(nil, map[string]any{})
		empty["additionalProperties"] = false
		return llm.ToolSchema{Name: ComputerName, Description: "No decision available.", InputSchema: empty}
	}
	schema := (&Computer{}).InputSchema()
	props := schema["properties"].(map[string]any)
	props["action"].(map[string]any)["enum"] = s.Actions
	ops := props["op"].(map[string]any)["properties"].(map[string]any)
	if s.Realtime {
		ops["kind"].(map[string]any)["enum"] = s.Operations
	} else {
		ops["kind"].(map[string]any)["enum"] = []string{"invoke", "set_value", "scroll", "point"}
		delete(ops, "to_x")
		delete(ops, "to_y")
		delete(ops, "key")
	}
	fields := map[string]bool{"action": true}
	for _, a := range s.Actions {
		switch a {
		case "device_info", "select_device":
			fields["device"] = true
		case "observe":
			fields["visual"] = s.Visual && !s.Realtime
		case "switch_app":
			fields["app"], fields["text"] = true, true
			if s.AllowTransfer {
				fields["transfer"] = true
				props["transfer"] = transferSchema()
			}
			if s.View != nil {
				props["app"] = map[string]any{"type": "string", "enum": s.View.Apps}
			}
		case "act":
			fields["observation"] = s.View == nil
			if s.View != nil {
				s.compactOperationFields(ops)
				if s.FullDesktop {
					s.desktopOperationSchema(props["op"].(map[string]any))
				}
				if n := s.MaxFollowups(); n > 0 {
					fields["then"] = true
					props["then"] = s.followupSchema(ops, n)
					if s.AllowReportAfter {
						fields["report_after"] = true
						props["report_after"] = map[string]any{"type": "boolean", "enum": []bool{true}, "description": "With then: final verified step ends all writes. Only readback remains."}
					}
				}
			}
			fields["op"] = true
		case "fill":
			fields["anchor"] = true
			fields["field"] = true
			fields["text"] = true
		case "wait_for":
			fields["field"] = true
		case "finish":
			fields["text"] = true
			if s.OneClick() {
				fields["outcome"] = true
				props["outcome"] = map[string]any{"type": "string", "enum": []string{"completed", "needs_target", "failed"}, "description": "finish only"}
			}
		case "fill_cells":
			fields["sheet"] = true
		case "focus_window", "launch_app":
			fields["app"] = true
		}
	}
	for key := range props {
		if !fields[key] {
			delete(props, key)
		}
	}
	if s.View != nil && fields["text"] {
		desc := "finish: requested result only."
		if slices.Contains(s.Actions, "switch_app") {
			desc += " switch_app: exact non-sensitive value needed next (max 128 chars)."
		}
		props["text"] = prop("string", desc)
	}
	if len(s.Actions) == 1 && s.Actions[0] == "finish" {
		schema["required"] = []string{"action", "text"}
		props["text"] = map[string]any{"type": "string", "minLength": 1, "maxLength": 4096, "description": "Brief verified answer in the user’s language"}
	}
	s.addDesktopContinuation(props)
	desc := "One Windows decision. Use only actions allowed in this phase. finish(text) returns the requested answer and automatically releases control."
	if s.Realtime && s.View != nil {
		desc = "One decision. finish(text) ends control."
	}
	if s.FullDesktop && s.View != nil && s.Realtime {
		desc = "One desktop decision."
		if fields["text"] && len(s.Actions) > 1 && !fields["app"] {
			props["text"] = map[string]any{"type": "string", "description": "finish only"}
		}
	}
	return llm.ToolSchema{Name: ComputerName, Description: desc, InputSchema: schema}
}

// DispatchComputer accepts a typed command only within a host-bound computer
// run. Both typed commands and JSON tool requests share the same validator.
func DispatchComputer(ctx context.Context, cmd ComputerRequest) (Result, error) {
	raw, err := json.Marshal(cmd)
	if err != nil {
		return Result{}, errors.New("invalid computer command")
	}
	return (&Computer{}).Execute(ctx, raw)
}
