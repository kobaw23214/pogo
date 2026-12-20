package web

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	af "github.com/yosukeno/pogo/agentworkflow"
	"github.com/yosukeno/pogo/mcpclient"
	"github.com/yosukeno/pogo/taskqueue"
)

// replayingEventSource answers every stream with "active" at one cursor and
// then the given occurrences, and counts the streams. Nothing Pogo commits
// moves it: the test decides what each stream carries.
func replayingEventSource(t *testing.T, root string, streams *atomic.Int32, ids ...string) *httptest.Server {
	t.Helper()
	source := &eventDiskSource{path: filepath.Join(root, "unused-events.jsonl")}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Mcp-Method") != "events/stream" {
			source.ServeHTTP(w, r)
			return
		}
		var q struct{ ID string }
		if err := json.NewDecoder(r.Body).Decode(&q); err != nil {
			t.Error(err)
			return
		}
		streams.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "data: "+`{"jsonrpc":"2.0","method":"notifications/events/active","params":{"_meta":{"io.modelcontextprotocol/subscriptionId":%q},"heartbeatMs":20000,"cursor":"before"}}`+"\n\n", q.ID)
		for _, id := range ids {
			fmt.Fprintf(w, "data: "+`{"jsonrpc":"2.0","method":"notifications/events/event","params":{"_meta":{"io.modelcontextprotocol/subscriptionId":%q},"eventId":%q,"name":%q,"timestamp":"2026-12-04T08:00:00Z","data":{"ticket":{"title":"ioc %s"},"paging":false},"cursor":%q}}`+"\n\n", q.ID, id, eventProcessName, id, "after-"+id)
		}
		w.(http.Flusher).Flush()
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
		}
	}))
	t.Cleanup(upstream.Close)
	return upstream
}

func startReplayingEventPogo(t *testing.T, root string, upstream *httptest.Server) (*runningEventPogo, func(method, path string, body, out any), string) {
	t.Helper()
	eventProcessJSON(t, filepath.Join(root, "mcp.json"), mcpclient.Config{Servers: map[string]*mcpclient.ServerConfig{"incidents": {URL: upstream.URL}}})
	eventProcessJSON(t, filepath.Join(root, "users.json"), usersFile{Users: []userRecord{{Username: "alice", Hash: "unused", Token: aliceToken, MCPTokens: map[string]string{"incidents": "upstream-for-alice"}}}})
	p := startEventPogo(t, root)
	eventProcessRequest(t, p.endpoint.URL, eventProcessAdmin, "PUT", eventAdminPath+"/settings", map[string]bool{"enabled": true}, nil)
	var grant struct{ ID string }
	eventProcessRequest(t, p.endpoint.URL, eventProcessAdmin, "POST", eventAdminPath+"/grants", map[string]string{"username": "alice", "source_name": "incidents", "identity_mode": "account"}, &grant)
	account := func(method, path string, body, out any) {
		eventProcessRequest(t, p.endpoint.URL, aliceToken, method, eventAccountPath+path, body, out)
	}
	return p, account, grant.ID
}

// waitEventBindingStopped waits until the only binding stops listening, and
// fails if the source is dialed more than twice the tries one occurrence gets.
func waitEventBindingStopped(t *testing.T, account func(method, path string, body, out any), streams *atomic.Int32, since int32) taskqueue.MCPEventSubscription {
	t.Helper()
	var stopped taskqueue.MCPEventSubscription
	eventProcessWait(t, func() bool {
		var list struct {
			Subscriptions []taskqueue.MCPEventSubscription
		}
		account("GET", "/subscriptions", nil, &list)
		if len(list.Subscriptions) == 1 && !list.Subscriptions[0].Enabled {
			stopped = list.Subscriptions[0]
			return true
		}
		if n := streams.Load() - since; n > 2*maxConsecutiveMCPEventFailures {
			t.Fatalf("still redialing after %d streams: %+v", n, list.Subscriptions)
		}
		return false
	}, func() any { return fmt.Sprintf("%d streams", streams.Load()-since) })
	return stopped
}

// After the account skips an occurrence, the source sends it again first on
// every reconnect: a skipped occurrence leaves the cursor where it was, since
// it may share a checkpoint with the next one. It used to count as an event
// taken in, so every stream looked healthy and the failures on the next
// occurrence were counted from one again each time: the binding redialed about
// once a second for good, holding an upstream stream each time. Now the next
// occurrence that cannot be taken in pauses the binding after the same tries.
func TestMCPEventSkippedOccurrenceDoesNotResetTheFailuresAfterIt(t *testing.T) {
	t.Setenv(eventProcessRetryBase, "20ms")
	root := t.TempDir()
	var streams atomic.Int32
	upstream := replayingEventSource(t, root, &streams, "first", "second")
	p, account, grant := startReplayingEventPogo(t, root, upstream)
	var sub taskqueue.MCPEventSubscription
	account("POST", "/subscriptions", map[string]any{"request_id": "skip-then-fail", "grant_id": grant, "agent_id": p.endpoint.AgentID, "workflow_id": p.endpoint.WorkflowID, "version_id": p.endpoint.VersionID, "event_name": eventProcessName, "arguments": map[string]string{"team": "finance"}, "mapping": map[string]string{"topic": "/data/ticket/title", "paging": "/data/paging"}}, &sub)
	// Every run fails to prepare on the host, for both occurrences.
	blockAgentRuns(t, root, p.endpoint.AgentID)
	account("POST", "/subscriptions/"+sub.ID+"/enable", map[string]int64{"expected_revision": sub.Revision}, nil)

	paused := waitEventBindingStopped(t, account, &streams, 0)
	if paused.State != "blocked_mapping" || paused.BlockedEventID == nil || *paused.BlockedEventID != "first" {
		t.Fatalf("did not pause on the first occurrence: %+v", paused)
	}
	account("POST", "/subscriptions/"+sub.ID+"/skip", map[string]any{"expected_revision": paused.Revision, "event_id": "first", "reason": "known bad input"}, nil)

	before := streams.Load()
	paused = waitEventBindingStopped(t, account, &streams, before)
	if got := streams.Load() - before; got != maxConsecutiveMCPEventFailures {
		t.Fatalf("paused after %d streams, want %d: %+v", got, maxConsecutiveMCPEventFailures, paused)
	}
	if paused.State != "blocked_mapping" || paused.LastReason != "local_prepare_failed" || paused.BlockedEventID == nil || *paused.BlockedEventID != "second" {
		t.Fatalf("did not pause on the occurrence after the skipped one: %+v", paused)
	}
}

// A step naming a skill the owning Agent does not have (as after importing a
// template from another instance, where the same skill has another ID) fails
// every occurrence alike. The binding pauses at once on its version and names
// the step, rather than retrying one occurrence and pausing "on" it as if that
// occurrence were the problem. Once another version is enabled, resuming asks
// for a rebind instead of telling the account to enable a version that is.
func TestMCPEventStepSkillTheAgentLacksPausesTheBinding(t *testing.T) {
	t.Setenv(eventProcessRetryBase, "20ms")
	root := t.TempDir()
	var streams atomic.Int32
	upstream := replayingEventSource(t, root, &streams, "ioc")
	p, account, grant := startReplayingEventPogo(t, root, upstream)
	workflows := func(group string, body, out any) {
		eventProcessRequest(t, p.endpoint.URL, aliceToken, "POST", "/api/apps/"+p.endpoint.AgentID+"/agent-workflows/"+group, body, out)
	}
	var made struct{ Workflow af.Definition }
	workflows("edit", map[string]any{"action": "create", "request_id": "imported-flow", "name": "IOC expand", "start_mode": "dataflow",
		"inputs": []af.Input{{Key: "topic", Required: true}, {Key: "paging", Type: "boolean", Required: true}},
		"steps":  []af.Step{{ID: "expand", Kind: "agent", Title: "Expand", Task: "Expand {{ inputs.topic }}", Skills: []string{"21f7670a5e5b602b5c07c5f54e9088a3"}, OutputFile: "expand.md"}}}, &made)
	var enabled struct{ Workflow af.Definition }
	workflows("enable", map[string]any{"action": "enable", "workflow_id": made.Workflow.ID, "expected_revision": made.Workflow.Revision, "expected_hash": made.Workflow.DefinitionHash}, &enabled)
	var sub taskqueue.MCPEventSubscription
	account("POST", "/subscriptions", map[string]any{"request_id": "bind-imported", "grant_id": grant, "agent_id": p.endpoint.AgentID, "workflow_id": made.Workflow.ID, "version_id": enabled.Workflow.EnabledVersion, "event_name": eventProcessName, "arguments": map[string]string{"team": "finance"}, "mapping": map[string]string{"topic": "/data/ticket/title", "paging": "/data/paging"}}, &sub)
	account("POST", "/subscriptions/"+sub.ID+"/enable", map[string]int64{"expected_revision": sub.Revision}, nil)

	paused := waitEventBindingStopped(t, account, &streams, 0)
	if got := streams.Load(); got != 1 {
		t.Fatalf("paused after %d streams, want the first: %+v", got, paused)
	}
	if paused.State != "paused_version" || paused.LastReason != "resources_unavailable" || !strings.Contains(paused.LastDetail, "节点 expand 的技能不在所属Agent授权集合内") {
		t.Fatalf("the pause does not say which step lacks what: %+v detail=%q", paused, paused.LastDetail)
	}

	// The account fixes the step and enables the fixed version.
	var fixed struct{ Workflow af.Definition }
	workflows("edit", map[string]any{"action": "patch", "request_id": "drop-skill", "workflow_id": made.Workflow.ID, "expected_revision": enabled.Workflow.Revision,
		"operations": []any{map[string]string{"op": "set_metadata", "name": "IOC expand, fixed"}}}, &fixed)
	workflows("enable", map[string]any{"action": "enable", "workflow_id": fixed.Workflow.ID, "expected_revision": fixed.Workflow.Revision, "expected_hash": fixed.Workflow.DefinitionHash}, &enabled)
	if enabled.Workflow.EnabledVersion == sub.VersionID {
		t.Fatalf("no new version was enabled: %+v", enabled.Workflow)
	}
	var list struct {
		Subscriptions []taskqueue.MCPEventSubscription
	}
	account("GET", "/subscriptions", nil, &list)
	status, code := eventProcessProblem(t, p.endpoint.URL, aliceToken, eventAccountPath+"/subscriptions/"+sub.ID+"/resume", map[string]int64{"expected_revision": list.Subscriptions[0].Revision})
	if status != http.StatusConflict || code != "mcp_event_rebind" {
		t.Fatalf("resuming a binding on the earlier version: HTTP %d %q, want 409 mcp_event_rebind", status, code)
	}
}

// eventProcessProblem posts body and returns the status and the error code.
func eventProcessProblem(t *testing.T, url, bearer, path string, body any) (int, string) {
	t.Helper()
	b, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest("POST", url+path, bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+bearer)
	resp, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var problem struct{ Code string }
	_ = json.Unmarshal(raw, &problem)
	return resp.StatusCode, problem.Code
}
