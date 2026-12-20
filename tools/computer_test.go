package tools

import (
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/yosukeno/pogo/llm"
)

type testComputerRun struct{ calls []ComputerRequest }

func (c *testComputerRun) ExecuteComputer(_ context.Context, req ComputerRequest) (Result, error) {
	c.calls = append(c.calls, req)
	return Result{Text: "ok"}, nil
}
func (*testComputerRun) ComputerPrompt(ctx context.Context, messages []llm.Message) (context.Context, []llm.Message, context.CancelFunc) {
	return ctx, messages, func() {}
}

func TestComputerRequiresExplicitHostAndRun(t *testing.T) {
	selected := []string{ComputerName}
	for i, opt := range []Options{
		{Computer: true}, {Enabled: &selected}, {Computer: true, Enabled: &selected, ReadOnly: true},
		{Computer: true, Enabled: &selected},
	} {
		opt.Cwd = t.TempDir()
		_, ok := New(opt).Get(ComputerName)
		if ok != (i == 3) {
			t.Fatalf("registration case %d: %t", i, ok)
		}
	}
	for _, raw := range []string{`{"action":"observe"}`, `{"action":"list_devices"}`, `{"action":"device_info","device":"d1"}`, `{"action":"select_device","device":"d1"}`} {
		if _, err := (&Computer{}).Execute(t.Context(), json.RawMessage(raw)); err == nil {
			t.Fatal("ran without a host-scoped computer capability")
		}
	}
}

func TestComputerDeviceDirectoryActions(t *testing.T) {
	run := &testComputerRun{}
	ctx := WithComputer(t.Context(), run)
	pc := &Computer{}
	props := pc.InputSchema()["properties"].(map[string]any)
	actions := props["action"].(map[string]any)["enum"].([]string)
	if props["device"].(map[string]any)["maxLength"] != 96 {
		t.Fatal("unexpected device field limit")
	}
	want := []ComputerRequest{
		{Action: "connect"},
		{Action: "list_devices"},
		{Action: "device_info", Device: "pc_1"},
		{Action: "select_device", Device: "device-2"},
		{Action: "device_info", Device: strings.Repeat("机", 96)},
	}
	for _, req := range want {
		if !slices.Contains(actions, req.Action) || !strings.Contains(pc.Description(), req.Action) {
			t.Fatalf("missing discovery guidance for %q", req.Action)
		}
		raw, err := json.Marshal(req)
		if err != nil {
			t.Fatal(err)
		}
		if err := ValidateArgs(pc, raw); err != nil {
			t.Fatal(err)
		}
		if _, err := pc.Execute(ctx, raw); err != nil {
			t.Fatal(err)
		}
	}
	if !reflect.DeepEqual(run.calls, want) {
		t.Fatal("directory actions changed or triggered an extra call")
	}
}

func TestComputerDeviceRequestBoundaries(t *testing.T) {
	run := &testComputerRun{}
	ctx := WithComputer(t.Context(), run)
	pc := &Computer{}
	reject := func(raw json.RawMessage) {
		t.Helper()
		if err := ValidateArgs(pc, raw); err == nil || strings.Contains(err.Error(), "private-") {
			t.Error("invalid directory request reached review or leaked its arguments")
		}
		if _, err := pc.Execute(ctx, raw); err == nil || strings.Contains(err.Error(), "private-") {
			t.Error("invalid directory request dispatched or leaked its arguments")
		}
	}
	for _, raw := range []string{
		`{"action":"connect","device":"private-d1"}`,
		`{"action":"connect","resume":true}`,
		`{"action":"connect","op":null}`,
		`{"action":"list_devices","device":"private-d1"}`,
		`{"action":"list_devices","visual":false}`,
		`{"action":"list_devices","op":null}`,
		`{"action":"select_device","device":"private-d1","device":"private-d2"}`,
		`{"action":"select_device","device":"private-d1","\u0064evice":"private-d2"}`,
		`{"action":"select_device","device":"private-d1","control":true}`,
		`{"action":"device_info","device":"private-d1","visual":true}`,
		`{"action":"device_info","device":"private-d1","op":{"kind":"invoke","ref":"button"}}`,
		`{"action":"act","device":"private-d1","observation":"v","op":{"kind":"invoke","ref":"button"}}`,
		`{"action":"release","device":"private-d1"}`,
		`{"action":"pause"}`, `{"action":"resume"}`,
	} {
		reject(json.RawMessage(raw))
	}
	for _, action := range []string{"device_info", "select_device"} {
		reject(json.RawMessage(`{"action":"` + action + `"}`))
		for _, val := range []any{nil, 3, true, "", "  ", " d1", "d1 ", "a\nb", "a\u0085b", "a\u2028b", "a\u2029b", strings.Repeat("测", 97)} {
			raw, err := json.Marshal(map[string]any{"action": action, "device": val})
			if err != nil {
				t.Fatal(err)
			}
			reject(raw)
		}
	}
	if len(run.calls) != 0 {
		t.Fatal("invalid input reached host")
	}
}

func TestComputerRequestValidation(t *testing.T) {
	run := &testComputerRun{}
	ctx := WithComputer(t.Context(), run)
	if !llm.IsPrivateComputer(ctx) || llm.IsPrivateComputer(t.Context()) {
		t.Fatal("missing or global private marking")
	}
	pc := &Computer{}
	for _, in := range []string{
		`{"action":"observe","action":"release"}`,
		`{"action":"observe","visual":null}`,
		`{"action":"observe","device":"other"}`,
		`{"action":"status","visual":false}`,
		`{"action":"act","observation":"v","op":{"kind":"point","frame_id":"f","x":0}}`,
		`{"action":"act","observation":"v","op":{"kind":"invoke","ref":"r","ref":"s"}}`,
		`{"action":"act","observation":"v","op":{"kind":"scroll","ref":"r","direction":"up","steps":6}}`,
		`{"action":"act","observation":"v","op":{"kind":"invoke","ref":"r","text":"private-string"}}`,
		`{"action":"act","observation":"v","op":{"kind":"set_value","ref":"r","text":"a\nb"}}`,
		`{"action":"act","op":{"kind":"invoke","ref":"r"}}`,
	} {
		if _, err := pc.Execute(ctx, json.RawMessage(in)); err == nil {
			t.Errorf("invalid request permitted: %s", in)
		}
	}
	if len(run.calls) > 0 {
		t.Fatal("invalid requests dispatched")
	}
	for _, in := range []string{
		`{"action":"status"}`, `{"action":"observe","visual":true}`,
		`{"action":"act","observation":"v","op":{"kind":"point","frame_id":"f","x":0,"y":0}}`,
		`{"action":"act","observation":"v","op":{"kind":"set_value","ref":"r","text":"一"}}`,
		`{"action":"release"}`,
	} {
		if _, err := pc.Execute(ctx, json.RawMessage(in)); err != nil {
			t.Fatalf("%s: %v", in, err)
		}
	}
	if len(run.calls) != 5 || run.calls[3].Op.Text != "一" {
		t.Fatal("valid operations changed")
	}
}

func TestComputerFillAcceptsOnlyExactUserFields(t *testing.T) {
	run := &testComputerRun{}
	ctx := WithComputer(t.Context(), run)
	pc := &Computer{}
	for _, req := range []ComputerRequest{
		{Action: "fill", Anchor: "电脑助手验收表单", Field: "标题", Text: "星河测试成功"},
		{Action: "fill", Anchor: strings.Repeat("测", 159), Field: strings.Repeat("😀", 159), Text: strings.Repeat("🚀", 1024)},
		{Action: "fill", Anchor: " A ", Field: "B", Text: "  保持间距  "},
	} {
		raw, err := json.Marshal(req)
		if err != nil {
			t.Fatal(err)
		}
		if err = ValidateArgs(pc, raw); err != nil {
			t.Fatal(err)
		}
		n := len(run.calls)
		if _, err = pc.Execute(ctx, raw); err != nil || len(run.calls) != n+1 || !reflect.DeepEqual(run.calls[n], req) {
			t.Fatalf("request changed or dropped: %v", err)
		}
	}
}

func TestComputerFillRejectsInvalidOrMixedActions(t *testing.T) {
	run := &testComputerRun{}
	ctx := WithComputer(t.Context(), run)
	pc := &Computer{}
	reject := func(raw json.RawMessage) {
		t.Helper()
		if err := ValidateArgs(pc, raw); err == nil || strings.Contains(err.Error(), "private-") {
			t.Error("invalid call reached gate or leaked private arguments")
		}
		if _, err := pc.Execute(ctx, raw); err == nil || strings.Contains(err.Error(), "private-") {
			t.Error("invalid call executed or leaked private arguments")
		}
	}
	for _, s := range []string{
		`{"action":"fill","anchor":"a","field":"private-field","text":"abc","text":"def"}`,
		`{"action":"fill","anchor":"a","field":"private-field","text":"abc","\u0074ext":"def"}`,
		`{"action":"fill","anchor":"a","field":"private-field","text":"\ud800"}`,
		`{"action":"fill","anchor":"a","field":"private-field","text":"abc"}{}`,
		`{"action":"fill","anchor":"a","field":"private-field","text":"abc","visual":false}`,
		`{"action":"fill","anchor":"a","field":"private-field","text":"abc","op":null}`,
		`{"action":"fill","anchor":"a","field":"private-field","text":"abc","observation":""}`,
		`{"action":"fill","anchor":"a","field":"private-field","text":"abc","device":"d"}`,
		`{"action":"fill","anchor":"a","field":"private-field","Text":"abc"}`,
		`{"action":"fill","anchor":"a","field":"private-field","visual":true}`,
		`{"action":"act","observation":"o","op":{"kind":"invoke","ref":"x"},"text":"private-extra"}`,
		`{"action":"observe","anchor":"private-extra"}`,
		`{"action":"status","field":"private-extra"}`,
		`{"action":"release","text":"private-extra"}`,
	} {
		reject(json.RawMessage(s))
	}
	for key, max := range map[string]int{"anchor": 159, "field": 159, "text": 1024} {
		for _, bad := range []any{"", "  ", nil, 123, true, "a\x00b", "a\nb", "\x7f", "\u0085", strings.Repeat("文", max+1)} {
			req := map[string]any{"action": "fill", "anchor": "private-anchor", "field": "private-field", "text": "private-text"}
			req[key] = bad
			raw, _ := json.Marshal(req)
			reject(raw)
			delete(req, key)
			raw, _ = json.Marshal(req)
			reject(raw)
		}
	}
	if len(run.calls) != 0 {
		t.Fatal("invalid call reached selected device")
	}
}
