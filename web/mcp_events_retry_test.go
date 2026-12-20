package web

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/yosukeno/pogo/mcpclient"
	"github.com/yosukeno/pogo/taskqueue"
)

// Exercise the HTTP decoder and the worker's persisted decision together.
// Proxies and upstream JSON-RPC services can return contradictory errors.
func TestMCPEventRetryPolicyAtTransportBoundary(t *testing.T) {
	for _, tc := range []struct {
		name, media string
		status, rpc int
		pause       bool
		reason      string
	}{
		{"empty 500", "text/plain", 500, 0, false, "upstream_unavailable"},
		{"503 wrapping forbidden", "application/json", 503, -32024, false, "upstream_unavailable"},
		{"404 wrapping invalid params", "application/json", 404, -32602, false, "upstream_not_found"},
		{"HTML success", "text/html", 200, 0, false, "unexpected_content_type"},
		{"RPC internal", "application/json", 200, -32603, false, "upstream_internal_error"},
		{"RPC reserved", "application/json", 200, -32099, false, "upstream_server_error"},
		{"RPC forbidden", "application/json", 200, -32024, true, "forbidden"},
		{"invalid params with null id", "application/json", 200, -32602, true, "invalid_arguments"},
		{"method absent", "application/json", 400, -32601, false, "recheck_descriptor"},
		{"no route proof", "text/plain", 400, 0, false, "recheck_descriptor"},
		{"forbidden wrapping internal", "application/json", 403, -32603, true, "forbidden"},
		{"quota wrapping invalid params", "application/json", 429, -32602, false, "remote_quota"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", tc.media)
				if tc.status == 429 {
					w.Header().Set("Retry-After", "12")
				}
				w.WriteHeader(tc.status)
				if tc.rpc != 0 {
					fmt.Fprintf(w, `{"jsonrpc":"2.0","id":null,"error":{"code":%d,"message":"private upstream text"}}`, tc.rpc)
				} else if tc.media == "text/html" {
					fmt.Fprint(w, "<!doctype html><title>login</title>")
				}
			}))
			defer srv.Close()
			c, err := mcpclient.NewEventsClient(t.Context(), &mcpclient.ServerConfig{URL: srv.URL})
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			err = c.Discover(t.Context())
			if err == nil {
				t.Fatal("expected a discovery error")
			}
			failure := classifyEventError(err, 9)
			if failure.pause != tc.pause || failure.reason != tc.reason {
				t.Errorf("decision for %v: pause=%v reason=%s; want %v/%s", err, failure.pause, failure.reason, tc.pause, tc.reason)
			}
			if tc.status == 404 && failure.delay < 30*time.Second || tc.status == 429 && failure.delay != 12*time.Second {
				t.Errorf("retry delay %s", failure.delay)
			}
		})
	}
}

func TestMCPEventUnknownNotificationsDoNotInterruptStream(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Method string
			ID     string
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.Method == "server/discover" {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "data: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/progress\"}\n\n")
			fmt.Fprintf(w, "data: "+`{"jsonrpc":"2.0","id":%q,"result":{"supportedVersions":["2026-07-28"],"capabilities":{"extensions":{"io.modelcontextprotocol/events":{}}}}}`+"\n\n", req.ID)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		for _, method := range []string{"notifications/events/future", "notifications/events/active", "notifications/message", "notifications/events/heartbeat"} {
			fmt.Fprintf(w, "data: "+`{"jsonrpc":"2.0","method":%q,"params":{"_meta":{"io.modelcontextprotocol/subscriptionId":%q},"heartbeatMs":500,"cursor":"c"}}`+"\n\n", method, req.ID)
		}
		fmt.Fprint(w, "data: "+`{"jsonrpc":"2.0","id":null,"error":{"code":-32603,"message":"upstream internal error"}}`+"\n\n")
	}))
	defer srv.Close()
	c, e := mcpclient.NewEventsClient(t.Context(), &mcpclient.ServerConfig{URL: srv.URL})
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	if e = c.Discover(t.Context()); e != nil {
		t.Fatalf("discovery with progress notification: %v", e)
	}
	d := mcpclient.EventDescriptor{Name: "updates", Delivery: []string{"push"}, InputSchema: json.RawMessage(`{"type":"object"}`), PayloadSchema: json.RawMessage(`{"type":"object"}`)}
	var got []string
	e = c.Stream(t.Context(), d, nil, nil, func(f mcpclient.EventFrame) error { got = append(got, f.Kind); return nil })
	if fmt.Sprint(got) != "[active heartbeat]" || classifyEventError(e, 0).reason != "upstream_internal_error" {
		t.Fatalf("seen=%v error=%v", got, e)
	}
}

// Exercise the real worker and its restart position through the account API.
// A transient failure between two 401s must not consume the next auth retry.
func TestMCPEventRetryWorkerCountsConsecutiveUnauthorized(t *testing.T) {
	// The bare "active" at request 4 resets the 401 count but not the backoff.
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
		step := streams.Add(1)
		if step > 4 && (q.Params.Cursor == nil || *q.Params.Cursor != "baseline") {
			t.Errorf("stream %d lost its committed active cursor", step)
		}
		switch step {
		case 2:
			w.WriteHeader(http.StatusServiceUnavailable)
		case 4:
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprintf(w, "data: "+`{"jsonrpc":"2.0","method":"notifications/events/active","params":{"_meta":{"io.modelcontextprotocol/subscriptionId":%q},"heartbeatMs":1000,"cursor":"baseline"}}`+"\n\n", q.ID)
		default:
			w.WriteHeader(http.StatusUnauthorized)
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
	account("POST", "/subscriptions", map[string]any{"request_id": "retry", "grant_id": grant.ID, "agent_id": p.endpoint.AgentID, "workflow_id": p.endpoint.WorkflowID, "version_id": p.endpoint.VersionID, "event_name": eventProcessName, "arguments": map[string]string{"team": "finance"}, "mapping": map[string]string{"topic": "/data/ticket/title", "paging": "/data/paging"}}, &sub)
	account("POST", "/subscriptions/"+sub.ID+"/enable", map[string]int64{"expected_revision": sub.Revision}, nil)
	for deadline := time.Now().Add(35 * time.Second); time.Now().Before(deadline); {
		var list struct {
			Subscriptions []taskqueue.MCPEventSubscription
		}
		account("GET", "/subscriptions", nil, &list)
		if len(list.Subscriptions) == 1 && !list.Subscriptions[0].Enabled {
			if got := streams.Load(); got != 7 || list.Subscriptions[0].LastReason != "unauthorized" {
				t.Fatalf("paused after %d requests, want three consecutive 401s after committed active at request 4; reason=%s", got, list.Subscriptions[0].LastReason)
			}
			return
		}
		time.Sleep(40 * time.Millisecond)
	}
	t.Fatalf("still retrying after %d requests", streams.Load())
}

func TestMCPEventRetryStateResetsAfterCommittedCheckpoint(t *testing.T) {
	auth := &mcpclient.EventHTTPError{StatusCode: http.StatusUnauthorized}
	s := eventRetryState{attempt: 5, unauthorized: 2}
	if failure := s.failure(auth, true, true, false); failure.pause || s.attempt != 0 || s.unauthorized != 1 {
		t.Fatalf("healthy committed stream must start a fresh retry sequence: %+v %+v", failure, s)
	}
	if s.failure(auth, false, false, false).pause {
		t.Fatal("second consecutive 401 stopped the worker")
	}
	if failure := s.failure(auth, false, false, false); !failure.pause || failure.state != "requires_auth" {
		t.Fatal(failure)
	}
}

// An upstream that accepts a stream and drops it at once (or a frame Pogo keeps
// failing to take in) must not be dialed again every second: "active" proves
// the credentials, not the stream.
func TestMCPEventRetryActiveAloneKeepsBackingOff(t *testing.T) {
	s := eventRetryState{attempt: 3, unauthorized: 2}
	f := s.failure(io.ErrUnexpectedEOF, true, false, false)
	if s.attempt != 3 || s.unauthorized != 0 || f.reason != "connection_lost" || f.detail != "connection closed by the other side" {
		t.Fatalf("active-only stream reset the backoff or lost its detail: %+v %+v", f, s)
	}
	defer func(old time.Duration) { eventRetryBase = old }(eventRetryBase)
	eventRetryBase = time.Second
	for i := 0; i < 20; i++ {
		probe := s
		if d := probe.delay(f); d < time.Second/4 || d > 8*time.Second {
			t.Fatalf("attempt 3 waited %v", d)
		}
	}
	quota := &eventFailure{state: "backpressure", reason: "remote_quota"}
	if d := (&eventRetryState{}).delay(quota); d < 5*time.Second {
		t.Fatalf("a full upstream without Retry-After was asked again after %v", d)
	}
}

func TestMCPEventLocalFailureIsNamedAndPausesOnTheSameOccurrence(t *testing.T) {
	defer func(old time.Duration) { eventRetryBase = old }(eventRetryBase)
	eventRetryBase = time.Second
	var s eventRetryState
	admit := fmt.Errorf("%w: 必填输入 topic 是空的", taskqueue.ErrConflict)
	var waited time.Duration
	for i := 1; i < maxConsecutiveMCPEventFailures; i++ {
		f := s.failure(eventLocalAt("local_admit_failed", "evt-1", admit), true, false, false)
		if f.pause || f.state != "reconnecting" || f.reason != "local_admit_failed" || f.detail != "必填输入 topic 是空的" {
			t.Fatalf("failure %d: %+v", i, f)
		}
		d := s.delay(f)
		if floor := time.Second << (i - 1); d < floor {
			t.Fatalf("retry %d of the same occurrence came after %v, want at least %v", i, d, floor)
		}
		waited += d
	}
	if waited < 15*time.Second {
		t.Fatalf("a short local fault would pause the binding after %v", waited)
	}
	// Another occurrence starts its own count; taking one in clears it.
	if f := s.failure(eventLocalAt("local_admit_failed", "evt-2", admit), true, false, false); f.pause || s.eventFailures != 1 {
		t.Fatalf("a different occurrence inherited the count: %+v %+v", f, s)
	}
	s.failure(io.ErrUnexpectedEOF, true, true, true)
	for i := 1; i <= maxConsecutiveMCPEventFailures; i++ {
		f := s.failure(eventLocalAt("local_prepare_failed", "", errors.New("open /srv/pogo/data/agents/a1/runs/afr_X/witness: no space left on device")), true, false, false)
		if i < maxConsecutiveMCPEventFailures && f.pause {
			t.Fatalf("paused after %d failures", i)
		}
		if i == maxConsecutiveMCPEventFailures && (!f.pause || f.state != "blocked_mapping" || f.eventID != "" || f.reason != "local_prepare_failed") {
			t.Fatalf("the occurrence with an empty ID was not blocked: %+v", f)
		}
		if f.detail != "open …/witness: no space left on device" {
			t.Fatalf("detail kept a local path: %q", f.detail)
		}
	}
	// Failures outside any occurrence never pause.
	var t2 eventRetryState
	for i := 0; i < 2*maxConsecutiveMCPEventFailures; i++ {
		if f := t2.failure(eventLocal("local_store_failed", errors.New("database is locked")), false, false, false); f.pause {
			t.Fatal(f)
		}
	}
}

func TestMCPEventDetailNeverCarriesUpstreamTextOrAddresses(t *testing.T) {
	for _, c := range []struct {
		err  error
		want string
	}{
		{&mcpclient.EventHTTPError{StatusCode: 429, RetryAfter: 3 * time.Second}, "HTTP 429 · Retry-After 3s"},
		{&mcpclient.EventHTTPError{StatusCode: 400, RPC: &mcpclient.EventRPCError{Code: -32602, Message: "secret=abc"}}, "HTTP 400 · RPC -32602"},
		{&mcpclient.EventRPCError{Code: -32025, Message: "Too many event streams from 10.1.2.3"}, "RPC -32025"},
		{&net.OpError{Op: "read", Net: "tcp", Addr: &net.TCPAddr{IP: net.IPv4(10, 1, 2, 3), Port: 8079}, Err: os.NewSyscallError("read", syscall.ECONNRESET)}, "connection reset by peer"},
		{errors.New(`Post "http://10.1.2.3:8079/_pogo/web/abc/mcp/events": boom from 10.9.8.7:19770`), "Post \"<url>\": boom from <addr>"},
		{eventLocal("local_prepare_failed", errors.New("节点 s1 绑定的技能已撤销或不存在")), "节点 s1 绑定的技能已撤销或不存在"},
	} {
		if got := eventErrorDetail(c.err); got != c.want {
			t.Errorf("%v: got %q want %q", c.err, got, c.want)
		}
	}
	if got := classifyEventError(&mcpclient.EventRPCError{Code: -32025}, 0); got.state != "backpressure" || got.detail != "RPC -32025" {
		t.Fatal(got)
	}
}
