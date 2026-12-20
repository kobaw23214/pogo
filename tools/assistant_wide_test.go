package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

type wideBackend struct {
	wide bool
	got  WorkItemRequest
	list SessionsListRequest
}

func (b *wideBackend) AccountWide() bool { return b.wide }
func (b *wideBackend) Work(_ context.Context, req WorkItemRequest) (string, error) {
	b.got = req
	return "ok", nil
}
func (b *wideBackend) List(_ context.Context, req SessionsListRequest) (string, error) {
	b.list = req
	return "ok", nil
}
func (b *wideBackend) Read(context.Context, SessionReadRequest) (string, error) { return "ok", nil }

func wideSchemaProps(t *testing.T, schema map[string]any) map[string]any {
	t.Helper()
	props, ok := schema["properties"].(map[string]any)
	if !ok {
		raw, _ := json.Marshal(schema)
		t.Fatalf("no properties in %s", raw)
	}
	return props
}

// The account's own assistant hands work to any of the user's Agents: its
// work_item names the Agent and its sessions_list narrows by one. A per-Agent
// Router's tools are unchanged and refuse the parameter.
func TestAssistantToolsAccountWide(t *testing.T) {
	perAgent, wide := &wideBackend{}, &wideBackend{wide: true}
	if _, ok := wideSchemaProps(t, (&WorkItem{Backend: perAgent}).InputSchema())["agent"]; ok {
		t.Fatal("a per-Agent work_item offers agent")
	}
	if _, ok := wideSchemaProps(t, (&WorkItem{Backend: wide}).InputSchema())["agent"]; !ok {
		t.Fatal("the account-wide work_item lacks agent")
	}
	if !strings.Contains((&WorkItem{Backend: wide}).Description(), "one of the user's Agents") ||
		strings.Contains((&WorkItem{Backend: perAgent}).Description(), "one of the user's Agents") {
		t.Fatal("work_item descriptions do not follow the scope")
	}
	ctx := context.Background()
	start := `{"action":"start","title":"周报","objective":"写周报","agent":"写作"}`
	if _, err := (&WorkItem{Backend: perAgent}).Execute(ctx, json.RawMessage(start)); err == nil {
		t.Fatal("a per-Agent work_item accepted agent")
	}
	if _, err := (&WorkItem{Backend: wide}).Execute(ctx, json.RawMessage(start)); err != nil || wide.got.Agent != "写作" {
		t.Fatalf("account-wide start: %v %+v", err, wide.got)
	}
	if _, err := (&WorkItem{Backend: wide}).Execute(ctx, json.RawMessage(`{"action":"start","title":"周报","objective":"写周报"}`)); err == nil || !strings.Contains(err.Error(), "start needs agent") {
		t.Fatalf("account-wide start without agent: %v", err)
	}
	adopt := `{"action":"start","title":"周报","objective":"接着写","session_id":"20261111T101010Z-abcd","session_title":"周报初稿"}`
	if _, err := (&WorkItem{Backend: wide}).Execute(ctx, json.RawMessage(adopt)); err != nil || wide.got.Agent != "" || wide.got.SessionID == "" {
		t.Fatalf("account-wide start in an earlier conversation: %v %+v", err, wide.got)
	}
	if _, err := (&WorkItem{Backend: wide}).Execute(ctx, json.RawMessage(`{"action":"read","work_id":"s1","agent":"写作"}`)); err == nil {
		t.Fatal("agent was accepted outside start")
	}

	if _, ok := wideSchemaProps(t, (&SessionsList{Backend: perAgent}).InputSchema())["agent"]; ok {
		t.Fatal("a per-Agent sessions_list offers agent")
	}
	if _, err := (&SessionsList{Backend: perAgent}).Execute(ctx, json.RawMessage(`{"agent":"写作"}`)); err == nil {
		t.Fatal("a per-Agent sessions_list accepted agent")
	}
	if _, err := (&SessionsList{Backend: wide}).Execute(ctx, json.RawMessage(`{"agent":"写作"}`)); err != nil || wide.list.Agent != "写作" {
		t.Fatalf("account-wide sessions_list: %v %+v", err, wide.list)
	}
	if !strings.Contains((&SessionRead{Backend: wide}).Description(), "any of their Agents") {
		t.Fatal("session_read does not describe the account-wide scope")
	}
}
