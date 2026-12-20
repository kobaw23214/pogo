package tools

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestComputerPhaseCapabilities(t *testing.T) {
	for _, tc := range []struct {
		actions, fields []string
		ok, bad         string
	}{
		{[]string{"list_apps", "finish"}, []string{"text"}, `{"action":"list_apps"}`, `{"action":"observe"}`},
		{[]string{"focus_window"}, []string{"app"}, `{"action":"focus_window","app":"Excel"}`, `{"action":"focus_window","app":"c:/some-path"}`},
		{[]string{"launch_app"}, []string{"app"}, `{"action":"launch_app","app":"notepad"}`, `{"action":"launch_app","app":"notepad file.txt"}`},
		{[]string{"wait_for", "observe"}, []string{"field"}, `{"action":"wait_for","field":"确定"}`, `{"action":"observe","visual":true}`},
		{[]string{"finish"}, []string{"text"}, `{"action":"finish","text":"结果\n已核对"}`, `{"action":"finish","text":"","op":{}}`},
	} {
		st := ComputerState{Actions: tc.actions}
		schema := ComputerDecisionSchema(st)
		props := schema.InputSchema["properties"].(map[string]any)
		allowed := props["action"].(map[string]any)["enum"].([]string)
		if !slices.Equal(allowed, tc.actions) || len(props) != len(tc.fields)+1 {
			t.Fatal("schema exposed out-of-phase tools")
		}
		for _, f := range tc.fields {
			if _, ok := props[f]; !ok {
				t.Fatal("missing field", f)
			}
		}
		if _, err := ValidateComputerCommand(json.RawMessage(tc.ok), st); err != nil {
			t.Fatal(err)
		}
		if _, err := ValidateComputerCommand(json.RawMessage(tc.bad), st); err == nil {
			t.Fatal("invalid request allowed", tc.bad)
		}
	}
	if _, err := DispatchComputer(t.Context(), ComputerRequest{Action: "list_apps"}); err == nil {
		t.Fatal("unbound high-level command allowed")
	}
}
func TestComputerBatchValidation(t *testing.T) {
	good := `{"action":"fill_cells","sheet":{"cells":[{"address":"A2","text":"茉莉花茶"},{"address":"B2","text":"-3.5"}],"save":true}}`
	st := ComputerState{Actions: []string{"fill_cells"}}
	if _, err := ValidateComputerCommand([]byte(good), st); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{
		strings.Replace(good, "B2", "A2", 1), strings.Replace(good, "B2", "A9", 1), strings.Replace(good, "B2", "AA1", 1),
		strings.Replace(good, "-3.5", "=B2*C2", 1), strings.Replace(good, "true", "null", 1), strings.Replace(good, "true", "true,\"save\":false", 1),
		strings.Replace(good, "\"text\":\"-3.5\"", "\"text\":\"x\",\"path\":\"private-data\"", 1), `{"action":"fill_cells","sheet":{"cells":[]}}`,
	} {
		if _, err := ValidateComputerCommand([]byte(bad), st); err == nil || strings.Contains(err.Error(), "private-data") {
			t.Fatalf("unsafe shape %s", bad)
		}
	}
}

func TestRealtimeProtocolVerbsAndIsolation(t *testing.T) {
	st := ComputerState{Realtime: true, Visual: true, Actions: []string{"act", "finish"}, Operations: []string{"type", "click", "double_click", "right_click", "move", "drag", "hotkey", "press", "scroll", "invoke"}}
	for _, op := range []string{
		`{"kind":"move","frame_id":"target","x":0,"y":0}`,
		`{"kind":"click","frame_id":"target","x":9,"y":7}`,
		`{"kind":"right_click","frame_id":"target","x":9,"y":7}`,
		`{"kind":"double_click","frame_id":"target","x":9,"y":7}`,
		`{"kind":"drag","frame_id":"target","x":0,"y":0,"to_x":9,"to_y":7}`,
		`{"kind":"type","ref":"edit","text":"青山春雨"}`,
		`{"kind":"hotkey","ref":"edit","key":"ctrl+a"}`,
		`{"kind":"press","ref":"edit","key":"end"}`,
	} {
		raw := json.RawMessage(`{"action":"act","observation":"seq","op":` + op + `}`)
		if _, err := ValidateComputerCommand(raw, st); err != nil {
			t.Fatal(op, err)
		}
		legacy := st
		legacy.Realtime = false
		if _, err := ValidateComputerCommand(raw, legacy); err == nil {
			t.Fatal("leaked gesture to normal session")
		}
	}
	for _, bad := range []string{
		`{"kind":"type","text":"private"}`, `{"kind":"press","ref":"r","key":"enter"}`,
		`{"kind":"hotkey","ref":"r","key":"alt+tab"}`, `{"kind":"click","frame_id":"x","x":0}`,
		`{"kind":"drag","frame_id":"x","x":1,"y":1,"to_y":0}`} {
		if _, err := ValidateComputerCommand([]byte(`{"action":"act","observation":"first","op":`+bad+`}`), st); err == nil {
			t.Fatal("invalid action accepted")
		}
	}
	wire, _ := json.Marshal(ComputerDecisionSchema(st))
	for _, name := range []string{"fill_cells", "notepad", "Excel", "launch_app", "sheet"} {
		if strings.Contains(string(wire), name) {
			t.Fatal("non-generic command exposed", name)
		}
	}
}
