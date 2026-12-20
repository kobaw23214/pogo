package web

import (
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"testing"

	af "github.com/yosukeno/pogo/agentworkflow"
	"github.com/yosukeno/pogo/mcpclient"
	"github.com/yosukeno/pogo/taskqueue"
)

func TestMCPEventAccountSkipsOnlyTheBlockedOccurrence(t *testing.T) {
	root := t.TempDir()
	t.Setenv(mcpclient.EnvFile, filepath.Join(root, "mcp.json"))
	source := &eventDiskSource{
		path: filepath.Join(root, "source-events.jsonl"),
		payloadSchema: json.RawMessage(`{
		  "type":"object","required":["ticket","paging"],"properties":{
		    "ticket":{"type":"object","required":["title"],"properties":{"title":{"type":"string"},"subject":{"type":"string"}}},
		    "paging":{"type":"boolean"}
		  }
		}`),
		eventCursors: map[int]string{2: "3", 3: "3"},
		// Replay 1 retries the edited mapping. Replay 2 is the first connection
		// after the skip: drop it between the two members of the shared batch.
		dropOnReplay: 2, dropAfterReplayFrame: 2,
	}
	source.append(t, eventDiskEntry{"prior", "old", false})
	srv := httptest.NewServer(source)
	t.Cleanup(srv.Close)
	eventProcessJSON(t, filepath.Join(root, "mcp.json"), mcpclient.Config{Servers: map[string]*mcpclient.ServerConfig{"incidents": {URL: srv.URL, Transport: "streamable"}}})
	eventProcessJSON(t, filepath.Join(root, "users.json"), usersFile{Users: []userRecord{{Username: "alice", Hash: "unused-for-fixed-token", Token: aliceToken, MCPTokens: map[string]string{"incidents": "upstream-for-alice"}}}})
	pogo := startEventPogo(t, root)
	base := pogo.endpoint.URL
	eventProcessRequest(t, base, eventProcessAdmin, "PUT", eventAdminPath+"/settings", map[string]bool{"enabled": true}, nil)
	var grant struct{ ID string }
	eventProcessRequest(t, base, eventProcessAdmin, "POST", eventAdminPath+"/grants", map[string]string{"username": "alice", "source_name": "incidents", "identity_mode": "account"}, &grant)
	var sub taskqueue.MCPEventSubscription
	form := map[string]any{"request_id": "skip", "grant_id": grant.ID, "agent_id": pogo.endpoint.AgentID, "workflow_id": pogo.endpoint.WorkflowID, "version_id": pogo.endpoint.VersionID, "event_name": eventProcessName, "arguments": map[string]string{"team": "finance"}, "mapping": map[string]string{"topic": "/data/ticket/title", "paging": "/data/paging"}}
	eventProcessRequest(t, base, aliceToken, "POST", eventAccountPath+"/subscriptions", form, &sub)
	path := eventAccountPath + "/subscriptions/" + sub.ID
	eventProcessRequest(t, base, aliceToken, "POST", path+"/enable", map[string]int64{"expected_revision": sub.Revision}, nil)
	var listing struct {
		Subscriptions []taskqueue.MCPEventSubscription
	}
	waitState := func(state string) {
		eventProcessWait(t, func() bool {
			listing.Subscriptions = nil
			eventProcessRequest(t, base, aliceToken, "GET", eventAccountPath+"/subscriptions", nil, &listing)
			if len(listing.Subscriptions) == 1 {
				sub = listing.Subscriptions[0]
			}
			return sub.State == state
		}, func() any { return listing })
	}
	waitState("active")
	source.append(t, eventDiskEntry{"bad", "", false}, eventDiskEntry{"same-batch", "next good event", true}, eventDiskEntry{"bad", "", false})
	assertBlockedBySchema := func() {
		t.Helper()
		waitState("blocked_mapping")
		if sub.LastReason != "payload_schema" || sub.BlockedEventID == nil || *sub.BlockedEventID != "bad" {
			t.Fatalf("expected bad occurrence blocked by payload_schema, got %+v", sub)
		}
	}
	assertBlockedBySchema()

	// The source sends a string subject on every event, including "bad". Map
	// that usable field instead of title; the missing upstream-required title
	// must still prevent admission before the mapping even runs.
	form["expected_revision"] = sub.Revision
	form["mapping"] = map[string]string{"topic": "/data/ticket/subject", "paging": "/data/paging"}
	var edited taskqueue.MCPEventSubscription
	eventProcessRequest(t, base, aliceToken, "PUT", path, form, &edited)
	if edited.Mapping["topic"] != "/data/ticket/subject" {
		t.Fatalf("mapping was not saved: %+v", edited)
	}
	eventProcessRequest(t, base, aliceToken, "POST", path+"/resume", map[string]int64{"expected_revision": edited.Revision}, nil)
	assertBlockedBySchema()
	if got := source.streams(t); !slices.Equal(got, []string{"<initial>", "1"}) {
		t.Fatalf("mapping retry did not resume from original position: %v", got)
	}
	fencedCheckpoint := sub.CheckpointRevision
	eventProcessRequest(t, base, aliceToken, "POST", path+"/skip", map[string]any{"expected_revision": sub.Revision, "event_id": "bad", "reason": "upstream sent an incomplete title"}, &sub)
	if !sub.Enabled || sub.State != "pending" || sub.CheckpointRevision != fencedCheckpoint {
		t.Fatalf("skip moved checkpoint or failed to resume: %+v", sub)
	}
	var history struct{ History []taskqueue.MCPEventLog }
	var goodRun string
	eventProcessWait(t, func() bool {
		history.History = nil
		eventProcessRequest(t, base, aliceToken, "GET", path+"/history", nil, &history)
		var skip bool
		blocked := 0
		goodRun = ""
		for _, log := range history.History {
			if log.Kind == "blocked_mapping" && log.EventID == "bad" && log.Reason == "payload_schema" {
				blocked++
			}
			if log.Kind == "skipped" && log.EventID == "bad" && log.Actor == "alice" && log.RunID == "" && log.ExecutionID == "" && log.Duplicates == 3 && log.Reason == "upstream sent an incomplete title" {
				skip = true
			}
			if log.Kind == "admitted" && log.EventID == "same-batch" && log.RunStatus == af.WaitingConfirmation {
				goodRun = log.RunID
			}
			if log.Kind == "admitted" && log.EventID == "bad" {
				t.Fatalf("skipped event admitted %+v", log)
			}
		}
		return skip && goodRun != "" && blocked == 2
	}, func() any { return history })

	var details struct{ Run af.Run }
	eventProcessRequest(t, base, aliceToken, "POST", "/api/apps/"+pogo.endpoint.AgentID+"/agent-workflows/read", map[string]string{"action": "run", "workflow_id": pogo.endpoint.WorkflowID, "run_id": goodRun}, &details)
	if details.Run.Inputs["topic"] != "subject same-batch" || details.Run.Inputs["paging"] != "yes" {
		t.Fatalf("same-cursor sibling used wrong mapping: %+v", details.Run.Inputs)
	}
	if streams := source.streams(t); !slices.Equal(streams, []string{"<initial>", "1", "1", "1"}) {
		t.Fatalf("resume must replay the shared batch from its prior cursor, got %v", streams)
	} else {
		t.Logf("Initial delivery and the mapping retry both blocked bad on payload_schema. Wire cursors (initial, edited mapping, skip, reconnect after a forced disconnect between siblings): %v. Skipped receipt has three duplicate deliveries and no Run. Same-cursor sibling reached confirmation with the edited subject mapping", streams)
	}
}
