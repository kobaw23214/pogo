package agent

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

// Only the host can attach a device to one run. Keep other tools out of the
// model request and enforce the same boundary at dispatch (see review).
func computerSchemas(all []llm.ToolSchema, selected bool) []llm.ToolSchema {
	for i, t := range all {
		if t.Name == tools.ComputerName {
			if selected {
				return all[i : i+1 : i+1]
			}
			return slices.Delete(slices.Clone(all), i, i+1)
		}
	}
	if selected {
		return nil
	}
	return all
}

// Keep program input only on the live execution path. Never pass entered
// text or arbitrary control references to the hub, transcript, or source store.
func computerSummary(raw json.RawMessage) json.RawMessage {
	var v tools.ComputerRequest
	_ = json.Unmarshal(raw, &v)
	switch v.Action {
	case "watch", "switch_app", "fill_cells", "focus_window", "launch_app", "list_apps", "list_windows", "active_window", "wait_for", "finish":
		b, _ := json.Marshal(map[string]string{"action": v.Action})
		return b
	case "fill":
		return json.RawMessage(`{"action":"fill"}`)
	case "observe", "status", "release", "act", "list_devices", "device_info", "select_device", "connect":
	default:
		return json.RawMessage("{}")
	}
	s := map[string]any{"action": v.Action}
	if v.Action == "observe" && v.Visual {
		s["visual"] = true
	}
	if v.Op != nil {
		switch v.Op.Kind {
		case "invoke", "set_value", "scroll", "point", "move", "click", "double_click", "right_click", "drag", "type", "press", "hotkey", "insert", "wheel", "check", "uncheck", "select", "focus":
			s["op"] = map[string]string{"kind": v.Op.Kind}
		}
	}
	b, _ := json.Marshal(s)
	return b
}

func safeComputerMessage(m llm.Message) llm.Message {
	// Reasoning, intermediate prose and partial arguments can all quote
	// the window. Keep only the action summary or the final visible answer.
	calls := m.ToolCalls()
	content := make([]llm.Block, 0, len(m.Content))
	for _, b := range m.Content {
		switch b.Type {
		case llm.BlockToolUse:
			content = append(content, llm.Block{Type: b.Type, ID: b.ID, Name: b.Name, Input: computerSummary(b.Input)})
		case llm.BlockText:
			if len(calls) == 0 {
				content = append(content, llm.Block{Type: b.Type, Text: b.Text})
			}
		}
	}
	m.Content = content
	return m
}

// The history used by compaction, evidence, prefix accounting and side
// questions never contains the expanded window. Only Stream sees it.
func (a *Agent) streamTurn(ctx context.Context, system string, prompt []llm.Message, schemas []llm.ToolSchema, delta func(llm.Delta)) (llm.Response, error) {
	if computer := tools.ActiveComputer(ctx); computer != nil {
		if driver, ok := computer.(tools.ComputerController); ok {
			st := driver.ComputerState()
			if st.Phase != "" && len(schemas) == 1 && schemas[0].Name == tools.ComputerName {
				return a.streamComputer(ctx, driver, st, prompt)
			}
			// A text-repair pass has no computer schema. Never expand private
			// images into the general conversation or switch to another model.
			if st.Realtime || st.VisionModel != "" {
				return llm.Response{}, errComputerDecision
			}
		}
		system += "\nUse only computer for this turn. " + tools.ComputerDevicePolicy + " " + tools.ComputerFillPolicy + " Never retry an uncertain write. Keep private UI data out of your answer unless requested."
		if mode, ok := computer.(interface{ ComputerGuidance() string }); ok {
			system += "\n" + mode.ComputerGuidance()
		}
		var cancel context.CancelFunc
		ctx, prompt, cancel = computer.ComputerPrompt(ctx, prompt)
		defer cancel()
		// The complete, filtered EventMessage is delivered by the loop.
		delta = nil
	} else if a.hasSchema(tools.ComputerName) {
		system += "\nPogo computer is a built-in capability, never a shell command, plugin, or workspace file. No desktop permission is active on this turn. For a desktop request suggest sending /computer followed by a clear task, or using the computer picker. Never use bash or file tools to discover or operate a connected computer."
	}
	return a.client.Stream(ctx, system, prompt, schemas, delta)
}
