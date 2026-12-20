package web

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	af "github.com/yosukeno/pogo/agentworkflow"
	"github.com/yosukeno/pogo/catalog"
	"github.com/yosukeno/pogo/identity"
	"github.com/yosukeno/pogo/mcpclient"
	"github.com/yosukeno/pogo/skills"
	"github.com/yosukeno/pogo/taskqueue"
)

const eventProcessRoot = "POGO_TEST_EVENT_PROCESS_ROOT"

// The backoff unit of the child Pogo; a parent test sets it with t.Setenv.
const eventProcessRetryBase = "POGO_TEST_EVENT_RETRY_BASE"
const eventProcessAdmin = "process-admin-key"
const eventProcessName = "issue.created"

// OtherAgentID is a second Agent of the same account, for checks that one
// Agent's conversations do not reach another's bindings.
type eventProcessAddress struct{ URL, AgentID, WorkflowID, VersionID, OtherAgentID string }

func eventProcessJSON(t *testing.T, path string, item any) {
	t.Helper()
	raw, e := json.Marshal(item)
	if e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(path, raw, 0600); e != nil {
		t.Fatal(e)
	}
}

func runEventPogoProcess(t *testing.T, root string) {
	t.Helper()
	t.Setenv("KIMI_API_KEY", "test-key")
	installTestCatalog(t)
	dirs, e := skills.MaterializeEmbedded(filepath.Join(root, "embedded"))
	if e != nil {
		t.Fatal(e)
	}
	loaded, diagnostics := skills.Load(skills.Options{Embedded: dirs, UserDir: filepath.Join(root, "skills")})
	if len(diagnostics) != 0 {
		t.Fatal(diagnostics)
	}
	cat, e := catalog.Open(filepath.Join(root, "catalog.db"))
	if e != nil {
		t.Fatal(e)
	}
	cfg := Config{Cwd: root, SessionDir: filepath.Join(root, "sessions"), Catalog: cat, Model: "k3", Skills: loaded, MCPClientStore: filepath.Join(root, "mcp.json")}
	m, e := NewManager(cfg)
	if e != nil {
		t.Fatal(e)
	}
	s, e := NewServer(m, ServerOptions{UsersFile: filepath.Join(root, "users.json"), Token: eventProcessAdmin, MCPClientStore: cfg.MCPClientStore})
	if e != nil {
		t.Fatal(e)
	}
	server := httptest.NewServer(s.Handler())
	h := &muHarness{t: t, mgr: m, psrv: s, srv: server, token: eventProcessAdmin}
	var data eventProcessAddress
	seed := filepath.Join(root, "workflow-fixture.json")
	if raw, e := os.ReadFile(seed); e == nil {
		if e = json.Unmarshal(raw, &data); e != nil {
			t.Fatal(e)
		}
	} else if os.IsNotExist(e) {
		a := awTestAgent(t, h, "Event receipt test")
		d := awTestValue[af.Definition](t, awTestCall(t, h, aliceToken, a.ID, "edit", map[string]any{"action": "create", "request_id": "make-confirm-flow", "name": "Review new issue", "start_mode": "dataflow", "inputs": []af.Input{{Key: "topic", Required: true}, {Key: "paging", Type: "boolean", Required: true}}, "steps": []af.Step{{ID: "review", Kind: "confirm", Prompt: "Review {{ inputs.topic }}"}}}, 200), "workflow")
		d = awTestValue[af.Definition](t, awTestCall(t, h, aliceToken, a.ID, "enable", map[string]any{"action": "enable", "workflow_id": d.ID, "expected_revision": d.Revision, "expected_hash": d.DefinitionHash}, 200), "workflow")
		other := awTestAgent(t, h, "Event other Agent")
		data = eventProcessAddress{AgentID: a.ID, WorkflowID: d.ID, VersionID: d.EnabledVersion, OtherAgentID: other.ID}
		eventProcessJSON(t, seed, data)
	} else {
		t.Fatal(e)
	}
	data.URL = server.URL
	tmp := filepath.Join(root, "endpoint.tmp")
	eventProcessJSON(t, tmp, data)
	if e = os.Rename(tmp, filepath.Join(root, "endpoint.json")); e != nil {
		t.Fatal(e)
	}
	// The parent kills this actual operating-system process between admissions.
	<-make(chan struct{})
}

type runningEventPogo struct {
	cmd      *exec.Cmd
	wait     chan error
	endpoint eventProcessAddress
}

func startEventPogo(t *testing.T, root string) *runningEventPogo {
	t.Helper()
	ready := filepath.Join(root, "endpoint.json")
	if e := os.Remove(ready); e != nil && !os.IsNotExist(e) {
		t.Fatal(e)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestMCPEventsProcessOfflineReplay$", "-test.count=1")
	cmd.Env = append(os.Environ(), eventProcessRoot+"="+root)
	var output bytes.Buffer
	cmd.Stdout = &output
	cmd.Stderr = &output
	if e := cmd.Start(); e != nil {
		t.Fatal(e)
	}
	p := &runningEventPogo{cmd: cmd, wait: make(chan error, 1)}
	go func() { p.wait <- cmd.Wait() }()
	t.Cleanup(func() { p.kill() })
	for deadline := time.Now().Add(25 * time.Second); time.Now().Before(deadline); {
		if b, e := os.ReadFile(ready); e == nil {
			if e = json.Unmarshal(b, &p.endpoint); e != nil {
				t.Fatal(e)
			}
			return p
		}
		select {
		case e := <-p.wait:
			p.cmd = nil
			t.Fatalf("Pogo child stopped: %v\n%s", e, output.String())
		case <-time.After(20 * time.Millisecond):
		}
	}
	p.kill()
	t.Fatalf("Pogo child did not start: %s", output.String())
	return nil
}
func (p *runningEventPogo) kill() {
	if p.cmd == nil {
		return
	}
	_ = p.cmd.Process.Kill()
	<-p.wait
	p.cmd = nil
}

type eventWireRequest struct {
	Method string
	Cursor *string
}
type eventDiskSource struct {
	path           string
	retentionFloor int
	payloadSchema  json.RawMessage
	// One source batch may use the same checkpoint for several event IDs.
	eventCursors         map[int]string
	dropAfterReplayFrame int
	dropOnReplay         int
	replaysOpened        int
	expectedBearer       string
	mu                   sync.Mutex
	wire                 []eventWireRequest
	violations           []string
}
type eventDiskEntry struct {
	ID, Title string
	Paging    bool
}

func (src *eventDiskSource) append(t *testing.T, entries ...eventDiskEntry) {
	t.Helper()
	src.mu.Lock()
	defer src.mu.Unlock()
	f, e := os.OpenFile(src.path, os.O_APPEND|os.O_WRONLY|os.O_CREATE, 0600)
	if e != nil {
		t.Fatal(e)
	}
	defer f.Close()
	for _, entry := range entries {
		if e = json.NewEncoder(f).Encode(entry); e != nil {
			t.Fatal(e)
		}
	}
	if e = f.Sync(); e != nil {
		t.Fatal(e)
	}
}
func (src *eventDiskSource) entries() ([]eventDiskEntry, error) {
	src.mu.Lock()
	defer src.mu.Unlock()
	f, e := os.Open(src.path)
	if e != nil {
		return nil, e
	}
	defer f.Close()
	list := []eventDiskEntry{}
	lines := bufio.NewScanner(f)
	for lines.Scan() {
		var row eventDiskEntry
		if e = json.Unmarshal(lines.Bytes(), &row); e != nil {
			return nil, e
		}
		list = append(list, row)
	}
	return list, lines.Err()
}
func (src *eventDiskSource) streams(t *testing.T) []string {
	t.Helper()
	src.mu.Lock()
	defer src.mu.Unlock()
	if len(src.violations) > 0 {
		t.Fatalf("wire violations: %v", src.violations)
	}
	var out []string
	for _, req := range src.wire {
		if req.Method != "events/stream" {
			continue
		}
		if req.Cursor == nil {
			out = append(out, "<initial>")
		} else {
			out = append(out, *req.Cursor)
		}
	}
	return out
}

func (src *eventDiskSource) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var q struct {
		ID     json.RawMessage
		Method string
		Params struct {
			Meta struct {
				Capabilities struct {
					Extensions map[string]json.RawMessage `json:"extensions"`
				} `json:"io.modelcontextprotocol/clientCapabilities"`
			} `json:"_meta"`
			Cursor    *string
			Name      string
			Arguments map[string]any
		}
	}
	if e := json.NewDecoder(r.Body).Decode(&q); e != nil {
		if r.Header.Get("Last-Event-ID") != "" || strings.HasPrefix(r.Header.Get("Mcp-Method"), "events/") {
			src.mu.Lock()
			src.violations = append(src.violations, "transport-level Events resume")
			src.mu.Unlock()
		}
		http.Error(w, "invalid JSON-RPC", 400)
		return
	}
	// The ordinary tool pool can independently discover the configured server on
	// startup. Reject its unrelated requests at the same endpoint. Count all
	// events/* traffic and every request from clients advertising Events.
	_, advertisesEvents := q.Params.Meta.Capabilities.Extensions["io.modelcontextprotocol/events"]
	if !advertisesEvents && !strings.HasPrefix(q.Method, "events/") {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": q.ID, "error": map[string]any{"code": -32601, "message": "no tools"}})
		return
	}
	src.mu.Lock()
	src.wire = append(src.wire, eventWireRequest{q.Method, q.Params.Cursor})
	bearer := src.expectedBearer
	if bearer == "" {
		bearer = "upstream-for-alice"
	}
	if r.Method != "POST" || r.Header.Get("Last-Event-ID") != "" || r.Header.Get("Mcp-Method") != q.Method || r.Header.Get("Authorization") != "Bearer "+bearer {
		src.violations = append(src.violations, "invalid transport/auth for "+q.Method)
	}
	src.mu.Unlock()
	send := func(v any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": q.ID, "result": v})
	}
	switch q.Method {
	case "server/discover":
		send(map[string]any{"resultType": "complete", "supportedVersions": []string{"2026-07-28"}, "capabilities": map[string]any{"extensions": map[string]any{"io.modelcontextprotocol/events": map[string]any{}}}})
		return
	case "events/list":
		payload := src.payloadSchema
		if payload == nil {
			payload = json.RawMessage(`{"type":"object","properties":{"ticket":{"type":"object"},"paging":{"type":"boolean"}},"required":["ticket","paging"]}`)
		}
		send(map[string]any{"resultType": "complete", "events": []mcpclient.EventDescriptor{{Name: eventProcessName, Delivery: []string{"push"}, InputSchema: json.RawMessage(`{"type":"object","properties":{"team":{"type":"string"}},"required":["team"]}`), PayloadSchema: payload}}})
		return
	case "events/stream":
	default:
		src.mu.Lock()
		src.violations = append(src.violations, "unexpected "+q.Method)
		src.mu.Unlock()
		http.Error(w, "unsupported", 400)
		return
	}
	if q.Params.Name != eventProcessName || q.Params.Arguments["team"] != "finance" || r.Header.Get("Mcp-Name") != eventProcessName {
		http.Error(w, "wrong subscription binding", 400)
		return
	}
	rows, e := src.entries()
	if e != nil {
		http.Error(w, "history unavailable", 500)
		return
	}
	offset := len(rows)
	dropThisReplay := false
	if q.Params.Cursor != nil {
		if src.dropOnReplay > 0 {
			src.mu.Lock()
			src.replaysOpened++
			dropThisReplay = src.replaysOpened == src.dropOnReplay
			src.mu.Unlock()
		}
		offset, e = strconv.Atoi(*q.Params.Cursor)
		if e != nil || offset < 0 || offset > len(rows) {
			http.Error(w, "bad cursor", 400)
			return
		}
	}
	w.Header().Set("Content-Type", "text/event-stream")
	emit := func(kind string, args map[string]any) bool {
		args["_meta"] = map[string]any{"io.modelcontextprotocol/subscriptionId": q.ID}
		raw, e := json.Marshal(map[string]any{"jsonrpc": "2.0", "method": "notifications/events/" + kind, "params": args})
		if e != nil {
			return false
		}
		if _, e = fmt.Fprintf(w, "event: message\ndata: %s\n\n", raw); e != nil {
			return false
		}
		w.(http.Flusher).Flush()
		return true
	}
	truncated := offset < src.retentionFloor
	if truncated {
		offset = src.retentionFloor
	}
	if !emit("active", map[string]any{"cursor": strconv.Itoa(offset), "truncated": truncated, "heartbeatMs": 5000}) {
		return
	}
	read := time.NewTicker(25 * time.Millisecond)
	defer read.Stop()
	heartbeat := time.NewTicker(2 * time.Second)
	defer heartbeat.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-heartbeat.C:
			if !emit("heartbeat", map[string]any{"cursor": strconv.Itoa(offset)}) {
				return
			}
		case <-read.C:
			rows, e = src.entries()
			if e != nil {
				return
			}
			for ; offset < len(rows); offset++ {
				item := rows[offset]
				ticket := map[string]string{"subject": "subject " + item.ID}
				if item.Title != "" {
					ticket["title"] = item.Title
				}
				cursor, ok := src.eventCursors[offset+1]
				if !ok {
					cursor = strconv.Itoa(offset + 1)
				}
				if !emit("event", map[string]any{"eventId": item.ID, "name": eventProcessName, "timestamp": "2026-11-23T05:00:00Z", "data": map[string]any{"ticket": ticket, "paging": item.Paging}, "cursor": cursor}) {
					return
				}
				if dropThisReplay && offset+1 == src.dropAfterReplayFrame {
					return
				}
			}
		}
	}
}

func eventProcessRequest(t *testing.T, url, bearer, method, path string, body, out any) {
	t.Helper()
	var input io.Reader
	if body != nil {
		b, e := json.Marshal(body)
		if e != nil {
			t.Fatal(e)
		}
		input = bytes.NewReader(b)
	}
	req, e := http.NewRequest(method, url+path, input)
	if e != nil {
		t.Fatal(e)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+bearer)
	resp, e := (&http.Client{Timeout: 5 * time.Second}).Do(req)
	if e != nil {
		t.Fatal(e)
	}
	defer resp.Body.Close()
	b, e := io.ReadAll(resp.Body)
	if e != nil {
		t.Fatal(e)
	}
	if resp.StatusCode != 200 {
		t.Fatalf("%s %s: HTTP %d: %s", method, path, resp.StatusCode, b)
	}
	if out != nil {
		if e = json.Unmarshal(b, out); e != nil {
			t.Fatal(e, string(b))
		}
	}
}
func eventProcessWait(t *testing.T, fn func() bool, onTimeout func() any) {
	t.Helper()
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); {
		if fn() {
			return
		}
		time.Sleep(30 * time.Millisecond)
	}
	t.Fatalf("condition timed out: %+v", onTimeout())
}

func TestMCPEventsProcessOfflineReplay(t *testing.T) {
	if root := os.Getenv(eventProcessRoot); root != "" {
		if base, e := time.ParseDuration(os.Getenv(eventProcessRetryBase)); e == nil && base > 0 {
			eventRetryBase = base
		}
		runEventPogoProcess(t, root)
		return
	}
	root := t.TempDir()
	source := &eventDiskSource{path: filepath.Join(root, "source-events.jsonl")}
	source.append(t, eventDiskEntry{"historical", "before subscription", false})
	upstream := httptest.NewServer(source)
	t.Cleanup(upstream.Close)
	eventProcessJSON(t, filepath.Join(root, "mcp.json"), mcpclient.Config{Servers: map[string]*mcpclient.ServerConfig{"incidents": {URL: upstream.URL, Transport: "streamable"}}})
	eventProcessJSON(t, filepath.Join(root, "users.json"), usersFile{Users: []userRecord{{Username: "alice", Hash: "unused-for-fixed-token", Token: aliceToken, MCPTokens: map[string]string{"incidents": "upstream-for-alice"}}}})
	p := startEventPogo(t, root)
	first := p.endpoint
	var settings struct{ Enabled bool }
	admin := func(method, path string, body, out any) {
		eventProcessRequest(t, p.endpoint.URL, eventProcessAdmin, method, eventAdminPath+path, body, out)
	}
	account := func(method, path string, body, out any) {
		eventProcessRequest(t, p.endpoint.URL, aliceToken, method, eventAccountPath+path, body, out)
	}
	admin("GET", "/settings", nil, &settings)
	source.mu.Lock()
	early := append([]eventWireRequest(nil), source.wire...)
	source.mu.Unlock()
	if settings.Enabled || len(early) != 0 {
		t.Fatalf("installed enabled=%v, requests=%v", settings.Enabled, early)
	}
	admin("PUT", "/settings", map[string]bool{"enabled": true}, nil)
	var grant struct{ ID string }
	admin("POST", "/grants", map[string]string{"username": "alice", "source_name": "incidents", "identity_mode": "account"}, &grant)
	var sub taskqueue.MCPEventSubscription
	form := map[string]any{"request_id": "one", "grant_id": grant.ID, "agent_id": first.AgentID, "workflow_id": first.WorkflowID, "version_id": first.VersionID, "event_name": eventProcessName, "arguments": map[string]string{"team": "finance"}, "mapping": map[string]string{"topic": "/data/ticket/title", "paging": "/data/paging"}}
	account("POST", "/subscriptions", form, &sub)
	subPath := "/subscriptions/" + sub.ID
	account("POST", subPath+"/enable", map[string]int64{"expected_revision": sub.Revision}, nil)
	var list struct {
		Subscriptions []taskqueue.MCPEventSubscription
	}
	eventProcessWait(t, func() bool {
		account("GET", "/subscriptions", nil, &list)
		return len(list.Subscriptions) == 1 && list.Subscriptions[0].State == "active"
	}, func() any { return list })
	// A draft edit must neither interrupt this live subscription nor change
	// the snapshot that is resumed by the replacement Pogo process.
	var edit struct{ Workflow af.Definition }
	eventProcessRequest(t, p.endpoint.URL, aliceToken, "POST", "/api/apps/"+first.AgentID+"/agent-workflows/edit", map[string]any{
		"action": "patch", "workflow_id": first.WorkflowID, "expected_revision": 1, "request_id": "draft-manual",
		"operations": []any{map[string]string{"op": "set_metadata", "start_mode": "manual"}},
	}, &edit)
	if edit.Workflow.StartMode != af.StartManual || edit.Workflow.EnabledVersion != first.VersionID {
		t.Fatalf("invalid draft while listening: %+v", edit.Workflow)
	}
	a := eventDiskEntry{"A", "Admission before shutdown", false}
	b := eventDiskEntry{"B", "Produced while offline", true}
	c := eventDiskEntry{"C", "Second offline occurrence", false}
	source.append(t, a)
	var history struct{ History []taskqueue.MCPEventLog }
	readHistory := func() map[string]taskqueue.MCPEventLog {
		history.History = nil // decode a fresh HTTP snapshot; omitted zero counters belong to this page
		account("GET", subPath+"/history", nil, &history)
		events := map[string]taskqueue.MCPEventLog{}
		for _, entry := range history.History {
			if entry.Kind == "admitted" {
				events[entry.EventID] = entry
			}
		}
		return events
	}
	var original string
	eventProcessWait(t, func() bool {
		events := readHistory()
		original = events["A"].RunID
		return len(events) == 1 && original != "" && events["A"].RunStatus == af.WaitingConfirmation
	}, func() any { return history })
	p.kill()
	source.append(t, a, b, b, b, c)
	p = startEventPogo(t, root)
	if first.WorkflowID != p.endpoint.WorkflowID {
		t.Fatal("runtime lost fixture after restart")
	}
	var admitted map[string]taskqueue.MCPEventLog
	eventProcessWait(t, func() bool {
		admitted = readHistory()
		return len(admitted) == 3 && admitted["A"].Duplicates == 1 && admitted["B"].Duplicates == 2 && admitted["C"].Duplicates == 0 && admitted["A"].RunStatus == af.WaitingConfirmation && admitted["B"].RunStatus == af.WaitingConfirmation && admitted["C"].RunStatus == af.WaitingConfirmation
	}, func() any { return history })
	if admitted["A"].RunID != original || admitted["historical"].RunID != "" {
		t.Fatalf("replayed from the wrong position: %+v", admitted)
	}
	var runs struct{ Runs []af.Run }
	eventProcessRequest(t, p.endpoint.URL, aliceToken, "POST", "/api/apps/"+first.AgentID+"/agent-workflows/read", map[string]string{"action": "runs", "workflow_id": first.WorkflowID}, &runs)
	if len(runs.Runs) != 3 {
		t.Fatalf("expected one logical run per ID, got %d", len(runs.Runs))
	}
	byRun := map[string]af.Run{}
	for _, r := range runs.Runs {
		byRun[r.ID] = r
	}
	for _, entry := range []eventDiskEntry{a, b, c} {
		paging := "no"
		if entry.Paging {
			paging = "yes"
		}
		r := byRun[admitted[entry.ID].RunID]
		if r.Inputs["topic"] != entry.Title || r.Inputs["paging"] != paging || r.Status != af.WaitingConfirmation || r.VersionID != first.VersionID || r.Definition.StartMode != af.StartDataflow {
			t.Fatalf("ID %s mapped run %+v", entry.ID, r)
		}
	}
	p.kill()
	store, e := taskqueue.Open(filepath.Join(root, "sessions", "task-runs", "runs.db"))
	if e != nil {
		t.Fatal(e)
	}
	defer store.Close()
	owner := identity.LocalScope("alice")
	for _, entry := range admitted {
		segments, e := store.AWExecutions(sessionResultOwnerKey(&owner), first.AgentID, first.WorkflowID, entry.RunID)
		if e != nil || len(segments) != 1 || segments[0].ID != entry.ExecutionID || segments[0].Trigger != "mcp_event" || segments[0].Source != "agent_workflow" {
			t.Fatalf("unexpected queue for %s: %+v %v", entry.EventID, segments, e)
		}
	}
	streams := source.streams(t)
	if len(streams) != 2 || streams[0] != "<initial>" || streams[1] != "2" {
		t.Fatalf("unexpected stream resume: %v", streams)
	}
	t.Logf("SIGKILL and fresh Pogo process; resume cursors %v; three persisted Runs, each with one initial queue execution; A, B, C duplicate counts %d/%d/%d", streams, admitted["A"].Duplicates, admitted["B"].Duplicates, admitted["C"].Duplicates)

	// Restart the upstream HTTP server on its original endpoint, reopening its
	// durable event file. Its retention floor has now moved past one record.
	addr := upstream.Listener.Addr().String()
	upstream.Close()
	newSource := &eventDiskSource{path: source.path, retentionFloor: 8}
	newSource.append(t, eventDiskEntry{"expired", "outside retention", false}, eventDiskEntry{"D", "still retained", true})
	listener, e := net.Listen("tcp", addr)
	if e != nil {
		t.Fatal(e)
	}
	restarted := httptest.NewUnstartedServer(newSource)
	_ = restarted.Listener.Close()
	restarted.Listener = listener
	restarted.Start()
	t.Cleanup(restarted.Close)
	p = startEventPogo(t, root)
	eventProcessWait(t, func() bool {
		got := readHistory()
		var gaps int
		for _, log := range history.History {
			if log.Kind == "gap" && log.Reason == "truncated" {
				gaps++
			}
		}
		return gaps == 1 && len(got) == 4 && got["expired"].RunID == "" && got["D"].RunStatus == af.WaitingConfirmation
	}, func() any { return history })
	newSource.append(t, eventDiskEntry{"E", "after gap on same stream", false})
	eventProcessWait(t, func() bool { return readHistory()["E"].RunStatus == af.WaitingConfirmation }, func() any { return history })
	streams = newSource.streams(t)
	if len(streams) != 1 || streams[0] != "7" {
		t.Fatalf("truncation reopened stream: %v", streams)
	}
	t.Log("Source HTTP restart: requested cursor 7, received active(cursor=8,truncated=true), recorded one gap and admitted retained D + live E on one stream")

	// F is a valid occurrence under the source schema, but "title" is absent.
	// G can already be on the wire when the reader detects the mapping failure.
	newSource.append(t, eventDiskEntry{"F", "", true}, eventDiskEntry{"G", "also queued at source", false})
	var blocked taskqueue.MCPEventSubscription
	eventProcessWait(t, func() bool {
		list.Subscriptions = nil
		account("GET", "/subscriptions", nil, &list)
		if len(list.Subscriptions) != 1 {
			return false
		}
		blocked = list.Subscriptions[0]
		return !blocked.Enabled && blocked.State == "blocked_mapping"
	}, func() any { return list })
	grantRow, e := store.MCPEventGrant(grant.ID)
	if e != nil {
		t.Fatal(e)
	}
	checked, e := store.MCPEventSubscription(grantRow.OwnerID, grantRow.AccountID, sub.ID)
	if e != nil || checked.Cursor == nil || *checked.Cursor != "10" {
		t.Fatalf("bad mapping advanced cursor %+v: %v", checked, e)
	}
	got := readHistory()
	if len(got) != 5 || got["F"].RunID != "" || got["G"].RunID != "" {
		t.Fatalf("unexpected admission across blocked F: %+v", got)
	}
	var foundFailure bool
	for _, log := range history.History {
		if log.Kind == "blocked_mapping" && log.EventID == "F" && log.Reason == "invalid_workflow_input/topic" {
			foundFailure = true
		}
	}
	if !foundFailure {
		t.Fatalf("missing mapping error in account history: %+v", history)
	}
	form["expected_revision"] = blocked.Revision
	form["mapping"] = map[string]string{"topic": "/data/ticket/subject", "paging": "/data/paging"}
	var edited taskqueue.MCPEventSubscription
	account("PUT", subPath, form, &edited)
	account("POST", subPath+"/resume", map[string]int64{"expected_revision": edited.Revision}, nil)
	eventProcessWait(t, func() bool {
		got = readHistory()
		return len(got) == 7 && got["F"].RunStatus == af.WaitingConfirmation && got["G"].RunStatus == af.WaitingConfirmation
	}, func() any { return history })
	for _, id := range []string{"F", "G"} {
		var reply struct{ Run af.Run }
		eventProcessRequest(t, p.endpoint.URL, aliceToken, "POST", "/api/apps/"+first.AgentID+"/agent-workflows/read", map[string]string{"action": "run", "workflow_id": first.WorkflowID, "run_id": got[id].RunID}, &reply)
		if reply.Run.Inputs["topic"] != "subject "+id || got[id].Duplicates != 0 {
			t.Fatalf("repair did not admit exactly once with new mapping %s: %+v", id, reply.Run)
		}
	}
	p.kill()
	streams = newSource.streams(t)
	if len(streams) != 2 || streams[1] != "10" {
		t.Fatalf("mapping repair resumed from unsafe cursor %v", streams)
	}
	t.Log("Valid event F lacked required mapped field; held cursor 10, blocked G; account repaired JSON Pointer and resumed from 10, F/G each admitted once with corrected inputs")

}
