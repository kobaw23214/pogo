package mcpclient

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const eventTestName = "测试.changed"

func testEventType(header string) EventDescriptor {
	return EventDescriptor{Name: eventTestName, Delivery: []string{"push"}, InputSchema: json.RawMessage(fmt.Sprintf(`{"type":"object","properties":{"filter":{"type":"object","properties":{"zone":{"type":"string","x-mcp-header":%q}}}}}`, header)), PayloadSchema: json.RawMessage(`{"type":"object","required":["value"],"properties":{"value":{"type":"integer"}}}`)}
}
func eventTestResult(id string, result any) map[string]any {
	return map[string]any{"jsonrpc": "2.0", "id": id, "result": result}
}
func eventTestDiscover() map[string]any {
	return map[string]any{"resultType": "complete", "supportedVersions": []string{eventCoreVersion}, "capabilities": map[string]any{"extensions": map[string]any{eventExtension: map[string]any{}}}}
}
func eventTestFrame(id any, kind string, p map[string]any) map[string]any {
	p["_meta"] = map[string]any{eventSubscriptionKey: id}
	return map[string]any{"jsonrpc": "2.0", "method": "notifications/events/" + kind, "params": p}
}
func eventTestOccurrence(cursor any) map[string]any {
	return map[string]any{"name": eventTestName, "eventId": "id-1", "timestamp": "2026-11-23T12:34:56Z", "data": map[string]any{"value": 3}, "cursor": cursor}
}

func TestEventsHTTPDiscoveryPushAndHeaderRefresh(t *testing.T) {
	var streams, lists atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var q eventRequest
		if err := json.NewDecoder(r.Body).Decode(&q); err != nil {
			t.Error(err)
			return
		}
		meta, ok := q.Params["_meta"].(map[string]any)
		if !ok || meta["io.modelcontextprotocol/protocolVersion"] != eventCoreVersion || meta["io.modelcontextprotocol/clientCapabilities"] == nil {
			t.Error("missing per-request metadata")
		}
		if r.Method != "POST" || r.Header.Get("Mcp-Method") != q.Method || r.Header.Get("MCP-Protocol-Version") != eventCoreVersion || r.Header.Get("Authorization") != "Bearer account-token" {
			t.Error("wrong request headers")
		}
		if r.Header.Get("Last-Event-ID") != "" || !strings.Contains(r.Header.Get("Accept"), "text/event-stream") {
			t.Error("incorrect stream negotiation")
		}
		w.Header().Set("Content-Type", "application/json")
		enc := json.NewEncoder(w)
		switch q.Method {
		case "server/discover":
			enc.Encode(eventTestResult(q.ID, eventTestDiscover()))
		case "events/list":
			if r.Header.Get("Mcp-Name") != "" {
				t.Error("list sent Mcp-Name")
			}
			if q.Params["cursor"] == nil {
				lists.Add(1)
				enc.Encode(eventTestResult(q.ID, map[string]any{"resultType": "complete", "events": []any{}, "nextCursor": "page2"}))
				return
			}
			if q.Params["cursor"] != "page2" {
				t.Errorf("invalid page %v", q.Params["cursor"])
			}
			header := "Region"
			if lists.Load() > 1 {
				header = "Area"
			}
			enc.Encode(eventTestResult(q.ID, map[string]any{"resultType": "complete", "events": []EventDescriptor{testEventType(header)}}))
		case "events/stream":
			if q.Params["cursor"] != "" || q.Params["maxAgeMs"] != nil || r.Header.Get("Mcp-Name") != eventHeaderValue(eventTestName) {
				t.Errorf("invalid stream request %v", q)
			}
			header := "Mcp-Param-Region"
			count := streams.Add(1)
			if count > 1 {
				header = "Mcp-Param-Area"
			}
			if r.Header.Get(header) != eventHeaderValue(" 西 ") {
				t.Error("missing encoded parameter")
			}
			if count == 1 {
				w.WriteHeader(400)
				enc.Encode(map[string]any{"jsonrpc": "2.0", "id": q.ID, "error": map[string]any{"code": -32020, "message": "Header mismatch"}})
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			for _, frame := range []any{
				eventTestFrame(q.ID, "active", map[string]any{"heartbeatMs": 5000, "cursor": ""}),
				eventTestFrame(q.ID, "event", eventTestOccurrence("c1")),
				eventTestFrame(q.ID, "error", map[string]any{"error": map[string]any{"code": -32603, "message": "transient"}}),
				eventTestFrame(q.ID, "heartbeat", map[string]any{"cursor": "c2"}),
				eventTestFrame(q.ID, "active", map[string]any{"cursor": "fresh", "truncated": true, "heartbeatMs": 3000}),
				eventTestFrame(q.ID, "terminated", map[string]any{"error": map[string]any{"code": -32024, "message": "forbidden"}}),
			} {
				b, _ := json.Marshal(frame)
				fmt.Fprintf(w, ": comment\r\nevent: message\r\ndata: %s\r\n\r\n", b)
			}
		default:
			t.Errorf("forbidden Events method %q", q.Method)
		}
	}))
	defer srv.Close()
	c, err := NewEventsClient(t.Context(), &ServerConfig{URL: srv.URL, BearerToken: "account-token"})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err = c.List(t.Context()); !errors.Is(err, ErrEventsUnsupported) {
		t.Fatal("catalog before discovery", err)
	}
	if err = c.Discover(t.Context()); err != nil {
		t.Fatal(err)
	}
	ds, err := c.List(t.Context())
	if err != nil || len(ds) != 1 {
		t.Fatal(ds, err)
	}
	var kinds []string
	cur := ""
	err = c.Stream(t.Context(), ds[0], map[string]any{"filter": map[string]any{"zone": " 西 "}}, &cur, func(f EventFrame) error {
		kinds = append(kinds, f.Kind)
		switch f.Kind {
		case "event":
			if f.EventID != "id-1" || ds[0].ValidatePayload(f.Data) != nil {
				t.Errorf("invalid event %+v", f)
			}
		case "active":
			if f.Cursor == nil {
				t.Fatal("lost string cursor")
			}
		}
		return nil
	})
	var rpc *EventRPCError
	if !errors.As(err, &rpc) || rpc.Code != -32024 || !reflect.DeepEqual(kinds, []string{"active", "event", "error", "heartbeat", "active", "terminated"}) || streams.Load() != 2 || lists.Load() != 2 {
		t.Fatal(err, kinds, streams.Load(), lists.Load())
	}
}

func TestEventsHTTPIdleCommentsDoNotAdvanceWatchdog(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var q eventRequest
		json.NewDecoder(r.Body).Decode(&q)
		w.Header().Set("Content-Type", "text/event-stream")
		b, _ := json.Marshal(eventTestFrame(q.ID, "active", map[string]any{"heartbeatMs": 30, "cursor": "c0"}))
		fmt.Fprintf(w, "data: %s\n\n", b)
		w.(http.Flusher).Flush()
		ticker := time.NewTicker(10 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-r.Context().Done():
				return
			case <-ticker.C:
				fmt.Fprint(w, ": proxy keepalive\n\n")
				w.(http.Flusher).Flush()
			}
		}
	}))
	defer srv.Close()
	c, err := NewEventsClient(t.Context(), &ServerConfig{URL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.ready.Store(true)
	start := time.Now()
	if err = c.Stream(t.Context(), testEventType("Region"), nil, nil, func(EventFrame) error { return nil }); !errors.Is(err, ErrEventHeartbeat) {
		t.Fatal(err)
	}
	if elapsed := time.Since(start); elapsed < 80*time.Millisecond || elapsed > 3*time.Second {
		t.Fatal("incorrect heartbeat grant", elapsed)
	}
}

func TestEventsStdioChild(t *testing.T) {
	if os.Getenv("MCP_EVENT_TEST_CHILD") != "1" {
		return
	}
	scan := bufio.NewScanner(os.Stdin)
	enc := json.NewEncoder(os.Stdout)
	for scan.Scan() {
		var q eventRequest
		if json.Unmarshal(scan.Bytes(), &q) != nil {
			os.Exit(2)
		}
		if q.Method != "notifications/cancelled" && q.Params["_meta"] == nil {
			os.Exit(3)
		}
		switch q.Method {
		case "server/discover":
			enc.Encode(eventTestResult(q.ID, eventTestDiscover()))
		case "events/list":
			enc.Encode(eventTestResult(q.ID, map[string]any{"resultType": "complete", "events": []EventDescriptor{testEventType("Region")}}))
		case "events/stream":
			// Same digits, different JSON-RPC ID type; must not reach this stream.
			enc.Encode(eventTestFrame(json.Number(q.ID), "event", eventTestOccurrence("wrong")))
			enc.Encode(eventTestFrame(q.ID, "active", map[string]any{"heartbeatMs": 5000, "cursor": q.Params["cursor"]}))
			enc.Encode(eventTestFrame(q.ID, "event", eventTestOccurrence("s1")))
		case "notifications/cancelled":
			if _, ok := q.Params["requestId"].(string); !ok {
				os.Exit(4)
			}
			f, err := os.OpenFile(os.Getenv("MCP_EVENT_TEST_CANCELS"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
			if err != nil {
				os.Exit(5)
			}
			fmt.Fprintln(f, q.Params["requestId"])
			f.Close()
		default:
			os.Exit(6)
		}
	}
	os.Exit(0)
}

func TestEventsStdioMultiplexCancellationAndIDs(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cancel")
	c, err := NewEventsClient(t.Context(), &ServerConfig{Command: os.Args[0], Args: []string{"-test.run=^TestEventsStdioChild$"}, Env: map[string]string{"MCP_EVENT_TEST_CHILD": "1", "MCP_EVENT_TEST_CANCELS": path}})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err = c.Discover(t.Context()); err != nil {
		t.Fatal(err)
	}
	list, err := c.List(t.Context())
	if err != nil || len(list) != 1 {
		t.Fatal(err, list)
	}
	stop := errors.New("test committed")
	results := make(chan error, 2)
	for _, cur := range []string{"subA", "subB"} {
		go func() {
			count := 0
			err := c.Stream(t.Context(), list[0], nil, &cur, func(f EventFrame) error {
				count++
				if count == 1 && (f.Kind != "active" || f.Cursor == nil || *f.Cursor != cur) {
					return fmt.Errorf("misrouted opening %v", f)
				}
				if count == 2 {
					if f.Kind != "event" || f.Cursor == nil || *f.Cursor != "s1" {
						return errors.New("incorrect event")
					}
					return stop
				}
				return nil
			})
			results <- err
		}()
	}
	for range 2 {
		if err := <-results; !errors.Is(err, stop) {
			t.Fatal(err)
		}
	}
	// A discovery round-trip proves the child consumed both preceding cancels.
	if err = c.Discover(t.Context()); err != nil {
		t.Fatal(err)
	}
	cancelled, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	ids := strings.Fields(string(cancelled))
	if len(ids) != 2 || ids[0] == ids[1] {
		t.Fatalf("cancelled %q", cancelled)
	}
}

func TestEventsWireLimitsAndCatalogSchemas(t *testing.T) {
	read := func(src string) (int, error) {
		count := 0
		err := readEventSSE(strings.NewReader(src), func(m eventMessage) (bool, error) { count++; return true, nil })
		return count, err
	}
	n, err := read("data: {\"jsonrpc\":\"2.0\",\rdata: \"id\":\"x\",\"result\":{}}\r\r")
	if n != 1 || err != nil {
		t.Fatal(n, err)
	}
	n, err = read("data: {\"jsonrpc\":\"2.0\",\"id\":\"x\",\"result\":{}}")
	if n != 0 || !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatal(n, err)
	}
	n, err = read("data: " + strings.Repeat("x", eventFrameLimit) + "\n\n")
	if n != 0 || !errors.Is(err, ErrEventProtocol) {
		t.Fatal(n, err)
	}
	for _, raw := range []string{
		`{"type":"object","items":{"type":"string","x-mcp-header":"Bad"}}`,
		`{"type":"object","properties":{"a":{"type":"integer","x-mcp-header":"Dupe"},"b":{"type":"string","x-mcp-header":"DUPE"}}}`,
		`{"type":"object","properties":{"a":{"type":"number","x-mcp-header":"No"}}}`,
		`{"$ref":"https://fetch-should-never-happen.invalid/schema"}`,
	} {
		d := testEventType("Region")
		d.InputSchema = json.RawMessage(raw)
		if err := d.prepare(true); !errors.Is(err, ErrEventProtocol) {
			t.Fatal("accepted invalid schema", raw, err)
		}
	}
	d := testEventType("Region")
	if err := d.prepare(true); err != nil {
		t.Fatal(err)
	}
	if err := d.ValidatePayload(json.RawMessage(`{"value":"3"}`)); err == nil {
		t.Fatal("accepted wrong type")
	}
	if err := d.ValidatePayload(json.RawMessage(`{"value":9223372036854775809}`)); err != nil {
		t.Fatal(err)
	}
	if got := eventHeaderValue("=?base64?literal?="); got == "=?base64?literal?=" {
		t.Fatal("ambiguous header")
	}
	for _, s := range []string{"1e309", "1e10000000", "9007199254740992", "-9007199254740992", "9007199254740991.1"} {
		if _, err := eventHeaderInteger(s); err == nil {
			t.Fatal("unsafe integer", s)
		}
	}
	if s, err := eventHeaderInteger("1.25e2"); s != "125" || err != nil {
		t.Fatal(s, err)
	}
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		var q eventRequest
		json.NewDecoder(r.Body).Decode(&q)
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(eventTestResult(q.ID, map[string]any{"supportedVersions": []string{eventCoreVersion}, "capabilities": map[string]any{}}))
	}))
	defer srv.Close()
	c, err := NewEventsClient(t.Context(), &ServerConfig{URL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err = c.Discover(t.Context()); !errors.Is(err, ErrEventsUnsupported) {
		t.Fatal(err)
	}
	if _, err = c.List(t.Context()); !errors.Is(err, ErrEventsUnsupported) {
		t.Fatal(err)
	}
	if err = c.Stream(t.Context(), d, nil, nil, func(EventFrame) error { return nil }); !errors.Is(err, ErrEventsUnsupported) {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Errorf("unsupported source received %d requests", calls)
	}
}

func TestEventsNoCrossOriginRedirectEvenWithoutConfiguredAuth(t *testing.T) {
	var leaked atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { leaked.Add(1) }))
	defer other.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, other.URL, 307) }))
	defer srv.Close()
	c, err := NewEventsClient(t.Context(), &ServerConfig{URL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	var httpErr *EventHTTPError
	if err = c.Discover(t.Context()); !errors.As(err, &httpErr) || httpErr.StatusCode != 307 || leaked.Load() != 0 {
		t.Fatal(err, leaked.Load())
	}
}

func TestEventsRejectInvalidFrames(t *testing.T) {
	for _, v := range []any{
		eventTestFrame(1, "heartbeat", map[string]any{}),
		eventTestFrame("1", "active", map[string]any{}),
		eventTestFrame("1", "error", map[string]any{}),
		eventTestFrame("1", "event", map[string]any{"name": "other", "eventId": "1", "timestamp": "yesterday", "data": nil}),
	} {
		b, _ := json.Marshal(v)
		m, err := readEventMessage(b)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = parseEventFrame(m, "1", eventTestName); !errors.Is(err, ErrEventProtocol) {
			t.Fatal("accepted invalid frame", string(b), err)
		}
	}
	// Same event after crashing with a new schema remains a valid wire envelope.
	p := eventTestOccurrence(nil)
	p["data"] = map[string]any{"legacy": true}
	b, _ := json.Marshal(eventTestFrame("1", "event", p))
	m, err := readEventMessage(b)
	if err != nil {
		t.Fatal(err)
	}
	f, err := parseEventFrame(m, "1", eventTestName)
	if err != nil || f.Cursor != nil || !bytes.Contains(f.Data, []byte("legacy")) {
		t.Fatal(f, err)
	}
}
