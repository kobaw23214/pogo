package web

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	af "github.com/yosukeno/pogo/agentworkflow"
	"github.com/yosukeno/pogo/mcpclient"
	"github.com/yosukeno/pogo/taskqueue"
)

// An upstream replays one occurrence after every "active" that Pogo cannot
// prepare a run for (here the agent's run directory is read-only, like a disk
// or resource fault on a real host). Before, each attempt was reported as a lost
// connection and redialed about once a second, holding one upstream stream per
// attempt. Now the binding pauses on that occurrence after a few tries, says
// what failed, and once the cause is fixed the account can resume it.
func TestMCPEventOccurrenceThatCannotBeAdmittedPausesWithItsReason(t *testing.T) {
	t.Setenv(eventProcessRetryBase, "20ms")
	root := t.TempDir()
	source := &eventDiskSource{path: filepath.Join(root, "unused-events.jsonl")}
	var streams atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Mcp-Method") != "events/stream" {
			source.ServeHTTP(w, r)
			return
		}
		var q struct {
			ID     string
			Params struct{ Cursor *string }
		}
		if err := json.NewDecoder(r.Body).Decode(&q); err != nil {
			t.Error(err)
			return
		}
		streams.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "data: "+`{"jsonrpc":"2.0","method":"notifications/events/active","params":{"_meta":{"io.modelcontextprotocol/subscriptionId":%q},"heartbeatMs":20000,"cursor":"before-empty"}}`+"\n\n", q.ID)
		after := "before-empty"
		if q.Params.Cursor != nil && *q.Params.Cursor == "after-empty" {
			after = ""
		}
		if after != "" {
			fmt.Fprintf(w, "data: "+`{"jsonrpc":"2.0","method":"notifications/events/event","params":{"_meta":{"io.modelcontextprotocol/subscriptionId":%q},"eventId":"stuck","name":%q,"timestamp":"2026-12-02T08:00:00Z","data":{"ticket":{"title":"disk full"},"paging":false},"cursor":"after-empty"}}`+"\n\n", q.ID, eventProcessName)
		}
		w.(http.Flusher).Flush()
		// Like a real source: the stream stays open until the client leaves.
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
		}
	}))
	t.Cleanup(upstream.Close)
	eventProcessJSON(t, filepath.Join(root, "mcp.json"), mcpclient.Config{Servers: map[string]*mcpclient.ServerConfig{"incidents": {URL: upstream.URL}}})
	eventProcessJSON(t, filepath.Join(root, "users.json"), usersFile{Users: []userRecord{{Username: "alice", Hash: "unused", Token: aliceToken, MCPTokens: map[string]string{"incidents": "upstream-for-alice"}}}})
	p := startEventPogo(t, root)
	admin := func(method, path string, body, out any) {
		eventProcessRequest(t, p.endpoint.URL, eventProcessAdmin, method, eventAdminPath+path, body, out)
	}
	account := func(method, path string, body, out any) {
		eventProcessRequest(t, p.endpoint.URL, aliceToken, method, eventAccountPath+path, body, out)
	}
	admin("PUT", "/settings", map[string]bool{"enabled": true}, nil)
	var grant struct{ ID string }
	admin("POST", "/grants", map[string]string{"username": "alice", "source_name": "incidents", "identity_mode": "account"}, &grant)
	var sub taskqueue.MCPEventSubscription
	account("POST", "/subscriptions", map[string]any{"request_id": "empty", "grant_id": grant.ID, "agent_id": p.endpoint.AgentID, "workflow_id": p.endpoint.WorkflowID, "version_id": p.endpoint.VersionID, "event_name": eventProcessName, "arguments": map[string]string{"team": "finance"}, "mapping": map[string]string{"topic": "/data/ticket/title", "paging": "/data/paging"}}, &sub)
	unblock := blockAgentRuns(t, root, p.endpoint.AgentID)
	account("POST", "/subscriptions/"+sub.ID+"/enable", map[string]int64{"expected_revision": sub.Revision}, nil)

	var paused taskqueue.MCPEventSubscription
	eventProcessWait(t, func() bool {
		var list struct {
			Subscriptions []taskqueue.MCPEventSubscription
		}
		account("GET", "/subscriptions", nil, &list)
		if len(list.Subscriptions) == 1 && !list.Subscriptions[0].Enabled {
			paused = list.Subscriptions[0]
			return true
		}
		if n := streams.Load(); n > 2*maxConsecutiveMCPEventFailures {
			t.Fatalf("still redialing after %d streams: %+v", n, list.Subscriptions)
		}
		return false
	}, func() any { return fmt.Sprintf("%d streams", streams.Load()) })
	if got := streams.Load(); got != maxConsecutiveMCPEventFailures {
		t.Fatalf("paused after %d streams, want %d: %+v detail=%q", got, maxConsecutiveMCPEventFailures, paused, paused.LastDetail)
	}
	const want = "permission denied"
	if paused.State != "blocked_mapping" || paused.LastReason != "local_prepare_failed" || paused.BlockedEventID == nil || *paused.BlockedEventID != "stuck" || !strings.Contains(paused.LastDetail, want) || strings.Contains(paused.LastDetail, root) {
		t.Fatalf("pause does not say what failed: %+v detail=%q", paused, paused.LastDetail)
	}
	var history struct{ History []taskqueue.MCPEventLog }
	account("GET", "/subscriptions/"+sub.ID+"/history", nil, &history)
	var reconnects, blocked int
	for _, h := range history.History {
		if h.Reason == "connection_lost" {
			t.Fatalf("a local failure was recorded as a lost connection: %+v", h)
		}
		if h.Kind == "reconnecting" && h.Reason == "local_prepare_failed" && strings.Contains(h.Detail, want) {
			reconnects += int(h.Attempts)
		}
		if h.Kind == "blocked_mapping" && h.EventID == "stuck" && strings.Contains(h.Detail, want) {
			blocked++
		}
	}
	if reconnects != maxConsecutiveMCPEventFailures-1 || blocked != 1 {
		t.Fatalf("history reconnects=%d blocked=%d: %+v", reconnects, blocked, history.History)
	}

	// With the cause fixed, resuming takes the same occurrence in.
	unblock()
	account("POST", "/subscriptions/"+sub.ID+"/resume", map[string]int64{"expected_revision": paused.Revision}, nil)
	eventProcessWait(t, func() bool {
		history.History = nil
		account("GET", "/subscriptions/"+sub.ID+"/history", nil, &history)
		for _, h := range history.History {
			// Wait for the run to settle, so nothing writes while the test cleans up.
			if h.Kind == "admitted" && h.EventID == "stuck" && h.RunStatus == af.WaitingConfirmation {
				return true
			}
		}
		return false
	}, func() any { return history.History })
}

// blockAgentRuns makes the directory that holds the agent's workflow runs
// read-only, so preparing any run fails on the host, and returns the undo.
func blockAgentRuns(t *testing.T, root, agentID string) func() {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("directory permissions do not stop root")
	}
	var agents []string
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() && d.Name() == "agents" && !strings.Contains(p, string(filepath.Separator)+"sessions") {
			agents = append(agents, p)
		}
		return nil
	})
	for _, dir := range agents {
		runs := filepath.Join(dir, agentID, awRunDirectory)
		if info, err := os.Stat(runs); err == nil && info.IsDir() {
			if err = os.Chmod(runs, 0o500); err != nil {
				t.Fatal(err)
			}
			undo := func() { _ = os.Chmod(runs, info.Mode().Perm()) }
			t.Cleanup(undo)
			return undo
		}
	}
	t.Fatalf("no workflow directory for %s under %v", agentID, agents)
	return nil
}
