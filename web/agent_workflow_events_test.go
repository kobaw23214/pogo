package web

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yosukeno/pogo/mcpclient"
	"github.com/yosukeno/pogo/taskqueue"
)

// awEventCall makes one internal-workflow call over HTTP, the way the
// conversation tools reach agentWorkflowAction, and returns the status and the
// answer as it is.
func awEventCall(t *testing.T, base, bearer, aid, group string, body map[string]any) (int, map[string]json.RawMessage, string) {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodPost, base+"/api/apps/"+aid+"/agent-workflows/"+group, bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+bearer)
	resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	text, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	var value map[string]json.RawMessage
	_ = json.Unmarshal(text, &value)
	return resp.StatusCode, value, string(text)
}

type awEventBindingRow struct {
	BindingID       string            `json:"binding_id"`
	SourceID        string            `json:"source_id"`
	EventName       string            `json:"event_name"`
	WorkflowID      string            `json:"workflow_id"`
	VersionID       string            `json:"version_id"`
	Mapping         map[string]string `json:"mapping"`
	Enabled         bool              `json:"enabled"`
	State           string            `json:"state"`
	Reason          string            `json:"reason"`
	BindingRevision int64             `json:"binding_revision"`
	OwnerID         *string           `json:"owner_id"`
	AccountID       *string           `json:"account_id"`
}

// A conversation sets up a dataflow workflow's MCP event trigger from start
// to end: it finds the account's sources and their event types, previews the
// mapping on a sample, saves a draft binding and enables it, and sees the
// event that arrives start a Run. It pauses, changes and archives the binding
// the same way, a repeated order changes nothing, and another Agent of the
// same account neither sees nor changes it. Turning events on and granting a
// source stay with the administrator: a conversation is told so.
func TestAgentWorkflowEventTriggersFromAConversation(t *testing.T) {
	root := t.TempDir()
	t.Setenv(mcpclient.EnvFile, filepath.Join(root, "mcp.json"))
	source := &eventDiskSource{path: filepath.Join(root, "events.jsonl")}
	source.append(t, eventDiskEntry{"historical", "before the binding", false})
	srv := httptest.NewServer(source)
	t.Cleanup(srv.Close)
	eventProcessJSON(t, filepath.Join(root, "mcp.json"), mcpclient.Config{Servers: map[string]*mcpclient.ServerConfig{"incidents": {URL: srv.URL, Transport: "streamable"}}})
	eventProcessJSON(t, filepath.Join(root, "users.json"), usersFile{Users: []userRecord{{Username: "alice", Hash: "unused", Token: aliceToken, MCPTokens: map[string]string{"incidents": "upstream-for-alice"}}}})
	p := startEventPogo(t, root)
	addr := p.endpoint
	call := func(aid, group string, body map[string]any, want int) map[string]json.RawMessage {
		t.Helper()
		status, value, text := awEventCall(t, addr.URL, aliceToken, aid, group, body)
		if status != want {
			t.Fatalf("%s %v: HTTP %d, want %d: %s", group, body, status, want, text)
		}
		return value
	}
	refused := func(aid, group string, body map[string]any, want int, says string) {
		t.Helper()
		status, _, text := awEventCall(t, addr.URL, aliceToken, aid, group, body)
		if status != want || !strings.Contains(text, says) {
			t.Fatalf("%s %v: HTTP %d %s; want %d saying %q", group, body, status, text, want, says)
		}
	}
	decode := func(raw json.RawMessage, out any) {
		t.Helper()
		if err := json.Unmarshal(raw, out); err != nil {
			t.Fatal(err, string(raw))
		}
	}

	// Off: the conversation is told who turns it on.
	off := call(addr.AgentID, "read", map[string]any{"action": "event_sources"}, 200)
	var next string
	decode(off["next"], &next)
	if string(off["events_enabled"]) != "false" || string(off["sources"]) != "[]" || !strings.Contains(next, "administrator") {
		t.Fatalf("events off: %v", off)
	}
	eventProcessRequest(t, addr.URL, eventProcessAdmin, "PUT", eventAdminPath+"/settings", map[string]bool{"enabled": true}, nil)
	var grant struct{ ID string }
	eventProcessRequest(t, addr.URL, eventProcessAdmin, "POST", eventAdminPath+"/grants", map[string]string{"username": "alice", "source_name": "incidents", "identity_mode": "account"}, &grant)

	var sources []struct {
		SourceID   string `json:"source_id"`
		SourceName string `json:"source_name"`
		Available  bool   `json:"available"`
	}
	decode(call(addr.AgentID, "read", map[string]any{"action": "event_sources"}, 200)["sources"], &sources)
	if len(sources) != 1 || sources[0].SourceID != grant.ID || sources[0].SourceName != "incidents" || !sources[0].Available {
		t.Fatalf("sources: %+v", sources)
	}
	var types []struct {
		EventName       string          `json:"event_name"`
		Bindable        bool            `json:"bindable"`
		ArgumentsSchema json.RawMessage `json:"arguments_schema"`
	}
	decode(call(addr.AgentID, "read", map[string]any{"action": "event_types", "source_id": grant.ID}, 200)["types"], &types)
	if len(types) != 1 || types[0].EventName != eventProcessName || !types[0].Bindable || !strings.Contains(string(types[0].ArgumentsSchema), "team") {
		t.Fatalf("types: %+v", types)
	}

	form := map[string]any{"source_id": grant.ID, "event_name": eventProcessName, "workflow_id": addr.WorkflowID, "version_id": addr.VersionID,
		"arguments": map[string]string{"team": "finance"}, "mapping": map[string]string{"topic": "/data/ticket/title", "paging": "/data/paging"}}
	with := func(extra map[string]any) map[string]any {
		out := map[string]any{}
		for k, v := range form {
			out[k] = v
		}
		for k, v := range extra {
			out[k] = v
		}
		return out
	}
	var inputs map[string]any
	decode(call(addr.AgentID, "read", with(map[string]any{"action": "event_preview", "sample": map[string]any{"data": map[string]any{"ticket": map[string]string{"title": "Printer on fire"}, "paging": true}}}), 200)["inputs"], &inputs)
	if inputs["topic"] != "Printer on fire" {
		t.Fatalf("preview inputs: %v", inputs)
	}
	// A wrong mapping is refused with what to do about it, before anything is saved.
	refused(addr.AgentID, "read", with(map[string]any{"action": "event_preview", "mapping": map[string]string{"paging": "/data/paging"}, "sample": map[string]any{"data": map[string]any{}}}), 400, "mapping 有误")
	refused(addr.AgentID, "read", with(map[string]any{"action": "event_preview", "arguments": map[string]int{"team": 7}, "sample": map[string]any{"data": map[string]any{}}}), 400, "arguments_schema")
	refused(addr.AgentID, "read", with(map[string]any{"action": "event_preview", "version_id": strings.Repeat("0", 64), "sample": map[string]any{"data": map[string]any{}}}), 409, "enabled_version")

	// A draft first; the same request_id gives back the same binding.
	bind := with(map[string]any{"action": "bind_event", "request_id": "bind-issues"})
	saved := call(addr.AgentID, "enable", bind, 200)
	var draft awEventBindingRow
	decode(saved["binding"], &draft)
	if draft.BindingID == "" || draft.State != "draft" || draft.Enabled || draft.SourceID != grant.ID || draft.OwnerID != nil || draft.AccountID != nil || saved["next"] == nil {
		t.Fatalf("draft binding: %s", saved["binding"])
	}
	var again awEventBindingRow
	decode(call(addr.AgentID, "enable", bind, 200)["binding"], &again)
	if again.BindingID != draft.BindingID {
		t.Fatalf("a repeated bind_event made another binding: %s vs %s", again.BindingID, draft.BindingID)
	}
	// The same request_id for something else is refused, and says to take a new one.
	refused(addr.AgentID, "enable", with(map[string]any{"action": "bind_event", "request_id": "bind-issues", "mapping": map[string]string{"topic": "/name", "paging": "/data/paging"}}), 409, "换一个没用过的 request_id")

	// Another Agent of the account sees none of it and changes none of it.
	if other := call(addr.OtherAgentID, "read", map[string]any{"action": "event_bindings"}, 200); string(other["bindings"]) != "[]" {
		t.Fatalf("another Agent sees %s", other["bindings"])
	}
	refused(addr.OtherAgentID, "enable", map[string]any{"action": "pause_binding", "binding_id": draft.BindingID, "binding_revision": draft.BindingRevision}, 404, "只能是这个 Agent 的工作流")
	refused(addr.OtherAgentID, "read", map[string]any{"action": "event_history", "binding_id": draft.BindingID}, 404, "没找到")

	bindings := func() []awEventBindingRow {
		t.Helper()
		var rows []awEventBindingRow
		decode(call(addr.AgentID, "read", map[string]any{"action": "event_bindings", "workflow_id": addr.WorkflowID}, 200)["bindings"], &rows)
		return rows
	}
	waitState := func(want string) awEventBindingRow {
		t.Helper()
		var row awEventBindingRow
		eventProcessWait(t, func() bool {
			rows := bindings()
			if len(rows) == 1 {
				row = rows[0]
			}
			return row.State == want
		}, func() any { return row })
		return row
	}
	var enabled awEventBindingRow
	decode(call(addr.AgentID, "enable", map[string]any{"action": "enable_binding", "binding_id": draft.BindingID, "binding_revision": draft.BindingRevision}, 200)["binding"], &enabled)
	if !enabled.Enabled {
		t.Fatalf("enable_binding: %+v", enabled)
	}
	active := waitState("active")
	// Repeated after a lost answer, with the revision it had then: nothing changes.
	repeat := call(addr.AgentID, "enable", map[string]any{"action": "enable_binding", "binding_id": draft.BindingID, "binding_revision": draft.BindingRevision}, 200)
	if string(repeat["unchanged"]) != "true" {
		t.Fatalf("repeated enable_binding: %v", repeat)
	}

	// An event starts a Run, and the history says which.
	source.append(t, eventDiskEntry{"evt-1", "Disk full", true})
	var admitted taskqueue.MCPEventLog
	eventProcessWait(t, func() bool {
		var rows []taskqueue.MCPEventLog
		decode(call(addr.AgentID, "read", map[string]any{"action": "event_history", "binding_id": draft.BindingID}, 200)["history"], &rows)
		for _, row := range rows {
			// The Run settles at its confirmation step: nothing of it is still
			// being written when the test ends.
			if row.Kind == "admitted" && row.EventID == "evt-1" && row.RunID != "" && row.RunStatus == "waiting_confirmation" {
				admitted = row
				return true
			}
		}
		return false
	}, func() any { return admitted })
	run := call(addr.AgentID, "read", map[string]any{"action": "run", "workflow_id": addr.WorkflowID, "run_id": admitted.RunID}, 200)
	if !strings.Contains(string(run["run"]), "Disk full") {
		t.Fatalf("the Run of the event: %s", run["run"])
	}

	// Pause, change the mapping, archive; each repeated order changes nothing.
	var paused awEventBindingRow
	decode(call(addr.AgentID, "enable", map[string]any{"action": "pause_binding", "binding_id": draft.BindingID, "binding_revision": active.BindingRevision}, 200)["binding"], &paused)
	if paused.Enabled || paused.State != "paused" {
		t.Fatalf("pause_binding: %+v", paused)
	}
	if again := call(addr.AgentID, "enable", map[string]any{"action": "pause_binding", "binding_id": draft.BindingID, "binding_revision": active.BindingRevision}, 200); string(again["unchanged"]) != "true" {
		t.Fatalf("repeated pause_binding: %v", again)
	}
	refused(addr.AgentID, "enable", map[string]any{"action": "update_binding", "binding_id": draft.BindingID, "binding_revision": active.BindingRevision, "mapping": map[string]string{"topic": "/name", "paging": "/data/paging"}}, 409, "event_bindings")
	var updated awEventBindingRow
	decode(call(addr.AgentID, "enable", map[string]any{"action": "update_binding", "binding_id": draft.BindingID, "binding_revision": paused.BindingRevision, "mapping": map[string]string{"topic": "/name", "paging": "/data/paging"}}, 200)["binding"], &updated)
	if updated.Mapping["topic"] != "/name" || updated.BindingRevision <= paused.BindingRevision || updated.Enabled {
		t.Fatalf("update_binding: %+v", updated)
	}
	if same := call(addr.AgentID, "enable", map[string]any{"action": "update_binding", "binding_id": draft.BindingID, "binding_revision": updated.BindingRevision, "mapping": updated.Mapping}, 200); string(same["unchanged"]) != "true" {
		t.Fatalf("an update to what is there already: %v", same)
	}
	// Changing what is listened to is a new binding.
	refused(addr.AgentID, "enable", map[string]any{"action": "update_binding", "binding_id": draft.BindingID, "binding_revision": updated.BindingRevision, "event_name": "other"}, 400, "update_binding 不接受 event_name")
	// Only an event the binding is stuck on is skipped.
	refused(addr.AgentID, "enable", map[string]any{"action": "skip_event", "binding_id": draft.BindingID, "binding_revision": updated.BindingRevision, "event_id": "evt-1", "reason": "not stuck"}, 409, "event_bindings")
	var archived awEventBindingRow
	decode(call(addr.AgentID, "enable", map[string]any{"action": "archive_binding", "binding_id": draft.BindingID, "binding_revision": updated.BindingRevision}, 200)["binding"], &archived)
	if archived.State != "archived" || archived.Enabled {
		t.Fatalf("archive_binding: %+v", archived)
	}
	if again := call(addr.AgentID, "enable", map[string]any{"action": "archive_binding", "binding_id": draft.BindingID, "binding_revision": updated.BindingRevision}, 200); string(again["unchanged"]) != "true" {
		t.Fatalf("repeated archive_binding: %v", again)
	}
	// The trigger fields belong to the trigger actions only.
	refused(addr.AgentID, "read", map[string]any{"action": "list", "binding_id": draft.BindingID}, 400, "MCP 事件触发")
}
