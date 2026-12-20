// Package-level protocol implementation for the Beta io.modelcontextprotocol/events
// extension. Each EventsClient belongs to one configured source and principal.
package mcpclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

const (
	eventExtension       = "io.modelcontextprotocol/events"
	eventCoreVersion     = "2026-07-28"
	eventSubscriptionKey = "io.modelcontextprotocol/subscriptionId"
	eventFrameLimit      = 1 << 20
	eventCatalogLimit    = 1024
	eventCatalogBytes    = 8 << 20
)

var (
	ErrEventsUnsupported = errors.New("MCP source does not support the requested Events capability")
	ErrEventProtocol     = errors.New("invalid MCP Events message")
	ErrEventContentType  = errors.New("unexpected MCP Events HTTP content type")
	ErrEventHeartbeat    = errors.New("MCP Events heartbeat timed out")
)

type EventRPCError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

// Never concatenate the upstream's error string into an ordinary log; providers
// can put subscription arguments, addresses, or credentials there.
func (e *EventRPCError) Error() string { return fmt.Sprintf("MCP Events RPC error %d", e.Code) }

type EventHTTPError struct {
	StatusCode int
	RetryAfter time.Duration
	RPC        *EventRPCError
}

func (e *EventHTTPError) Error() string {
	return fmt.Sprintf("MCP Events HTTP status %d", e.StatusCode)
}
func (e *EventHTTPError) Unwrap() error {
	// An HTTP 400 can carry a typed protocol error (notably HeaderMismatch).
	// Authentication, throttling and upstream failures keep their HTTP semantics.
	if e.StatusCode == http.StatusBadRequest && e.RPC != nil {
		return e.RPC
	}
	return nil
}

type EventFrame struct {
	// Descriptor is the catalog entry used by the current wire attempt. A
	// HeaderMismatch refresh may have replaced the original entry.
	Descriptor  *EventDescriptor
	Kind        string
	EventID     string
	Name        string
	Timestamp   string
	Data        json.RawMessage
	Cursor      *string
	Truncated   bool
	HeartbeatMs int64
	RPCError    *EventRPCError
}

type eventRequest struct {
	JSONRPC string         `json:"jsonrpc"`
	ID      string         `json:"id,omitempty"`
	Method  string         `json:"method"`
	Params  map[string]any `json:"params"`
}

type eventMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  json.RawMessage `json:"result"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
	Error   *EventRPCError  `json:"error"`
}

func invalidEvent(reason string) error { return fmt.Errorf("%w: %s", ErrEventProtocol, reason) }

func readEventMessage(raw []byte) (eventMessage, error) {
	var m eventMessage
	if len(raw) > eventFrameLimit || json.Unmarshal(raw, &m) != nil || m.JSONRPC != "2.0" {
		return m, invalidEvent("invalid JSON-RPC envelope")
	}
	if m.Method != "" {
		if len(m.ID) != 0 || m.Error != nil || len(m.Result) != 0 {
			return m, invalidEvent("expected a notification")
		}
	} else if len(m.ID) == 0 || (m.Error == nil && bytes.Equal(m.ID, []byte("null"))) || ((m.Error == nil) == (len(m.Result) == 0)) {
		return m, invalidEvent("expected a result or error")
	}
	return m, nil
}

func decodeResult(raw json.RawMessage, dst any) error {
	var envelope struct {
		ResultType string `json:"resultType"`
	}
	if !isEventObject(raw) || json.Unmarshal(raw, &envelope) != nil || (envelope.ResultType != "" && envelope.ResultType != "complete") || json.Unmarshal(raw, dst) != nil {
		return invalidEvent("invalid complete result")
	}
	return nil
}

func isEventObject(raw []byte) bool { b := bytes.TrimSpace(raw); return len(b) > 0 && b[0] == '{' }

// EventsClient never opens an upstream poll, webhook, legacy SSE, or general
// subscriptions/listen stream. Reconnection and checkpoints belong to its caller.
type EventsClient struct {
	ctx      context.Context
	cancel   context.CancelFunc
	ready    atomic.Bool
	nextID   atomic.Uint64
	timeout  time.Duration
	endpoint string
	http     *http.Client
	stdio    *eventsStdio
}

func NewEventsClient(ctx context.Context, cfg *ServerConfig) (*EventsClient, error) {
	if err := validateServer("events", cfg); err != nil {
		return nil, errors.New("invalid MCP Events source configuration")
	}
	if !cfg.IsEnabled() || cfg.Transport == "sse" {
		return nil, ErrEventsUnsupported
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	life, cancel := context.WithCancel(ctx)
	c := &EventsClient{ctx: life, cancel: cancel, timeout: cfg.StartupTimeout(), endpoint: cfg.URL}
	if cfg.Command != "" {
		s, err := startEventsStdio(life, cfg)
		if err != nil {
			cancel()
			return nil, err
		}
		c.stdio = s
	} else {
		for key := range cfg.Headers {
			k := strings.ToLower(key)
			if strings.HasPrefix(k, "mcp-") || k == "content-type" || k == "accept" || k == "host" || k == "last-event-id" || (k == "authorization" && (cfg.BearerToken != "" || cfg.BearerTokenEnv != "")) {
				cancel()
				return nil, errors.New("MCP Events source config conflicts with protocol or credential headers")
			}
		}
		h, err := (&conn{cfg: cfg}).httpClient()
		if err != nil {
			cancel()
			return nil, err
		}
		origin, _ := url.Parse(cfg.URL)
		scope := headerTransport{origin: origin}
		h.CheckRedirect = func(req *http.Request, via []*http.Request) error {
			// 301/302 may turn a POST into a GET. Never switch transports.
			if req.Method != http.MethodPost {
				return http.ErrUseLastResponse
			}
			return scope.checkRedirect(req, via)
		}
		c.http = h
	}
	return c, nil
}

func (c *EventsClient) Close() error {
	c.cancel()
	if c.stdio != nil {
		c.stdio.close()
	}
	return nil
}

func (c *EventsClient) request(method string, params map[string]any) eventRequest {
	params["_meta"] = map[string]any{
		"io.modelcontextprotocol/protocolVersion":    eventCoreVersion,
		"io.modelcontextprotocol/clientCapabilities": map[string]any{"extensions": map[string]any{eventExtension: map[string]any{}}},
		"io.modelcontextprotocol/clientInfo":         map[string]any{"name": "Pogo", "version": "1"},
	}
	return eventRequest{"2.0", strconv.FormatUint(c.nextID.Add(1), 10), method, params}
}

// Each request uses a string ID. Matching it as a string (rather than formatting
// a decoded number) prevents another stream's integer ID from aliasing it.
func eventStringID(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return ""
	}
	return s
}

// A null error ID reports a request the server could not identify. The HTTP
// POST or the stdio dispatcher supplies the request context. Results must
// always identify their request, with the same JSON type.
func (m eventMessage) responseTo(id string) bool {
	return eventStringID(m.ID) == id || (m.Error != nil && bytes.Equal(m.ID, []byte("null")))
}

func knownEventNotification(method string) bool {
	switch method {
	case "notifications/events/active", "notifications/events/event", "notifications/events/heartbeat", "notifications/events/error", "notifications/events/terminated":
		return true
	}
	return false
}

func (c *EventsClient) exchange(ctx context.Context, req eventRequest, headers http.Header, consume func(eventMessage) (bool, error)) error {
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(c.ctx, cancel)
	defer func() { stop(); cancel() }()
	if c.ctx.Err() != nil {
		return c.ctx.Err()
	}
	if c.stdio != nil {
		return c.stdio.exchange(ctx, req, consume)
	}
	return c.httpExchange(ctx, req, headers, func(m eventMessage) (bool, error) {
		if m.Method != "" && !knownEventNotification(m.Method) {
			return false, nil
		}
		return consume(m)
	})
}

func (c *EventsClient) query(ctx context.Context, method string, params map[string]any, dst any) error {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	req := c.request(method, params)
	return c.exchange(ctx, req, nil, func(m eventMessage) (bool, error) {
		if m.Method != "" || !m.responseTo(req.ID) {
			return false, invalidEvent("unexpected discovery response")
		}
		if m.Error != nil {
			return true, m.Error
		}
		return true, decodeResult(m.Result, dst)
	})
}

func (c *EventsClient) Discover(ctx context.Context) error {
	c.ready.Store(false)
	var r struct {
		SupportedVersions []string `json:"supportedVersions"`
		Capabilities      struct {
			Extensions map[string]json.RawMessage `json:"extensions"`
		} `json:"capabilities"`
	}
	if err := c.query(ctx, "server/discover", map[string]any{}, &r); err != nil {
		return err
	}
	if !slices.Contains(r.SupportedVersions, eventCoreVersion) || !isEventObject(r.Capabilities.Extensions[eventExtension]) {
		return ErrEventsUnsupported
	}
	c.ready.Store(true)
	return nil
}

func (c *EventsClient) List(ctx context.Context) ([]EventDescriptor, error) {
	if !c.ready.Load() {
		return nil, ErrEventsUnsupported
	}
	result := []EventDescriptor{}
	names := map[string]bool{}
	seen := map[string]bool{}
	params := map[string]any{}
	totalBytes := 0
	for {
		var page struct {
			Events     []EventDescriptor `json:"events"`
			NextCursor *string           `json:"nextCursor"`
		}
		if err := c.query(ctx, "events/list", params, &page); err != nil {
			return nil, err
		}
		if page.Events == nil {
			return nil, invalidEvent("missing event types")
		}
		for _, d := range page.Events {
			totalBytes += len(d.InputSchema) + len(d.PayloadSchema) + len(d.Name) + len(d.Description)
			if d.Name == "" || names[d.Name] || len(names) >= eventCatalogLimit || totalBytes > eventCatalogBytes {
				return nil, invalidEvent("invalid or oversized event catalog")
			}
			names[d.Name] = true
			if err := d.prepare(c.http != nil); err != nil {
				slog.Warn("MCP Events descriptor excluded", "reason", err.Error())
				continue
			}
			result = append(result, d)
		}
		if page.NextCursor == nil {
			return result, nil
		}
		if seen[*page.NextCursor] || len(seen) >= eventCatalogLimit {
			return nil, invalidEvent("invalid pagination")
		}
		seen[*page.NextCursor] = true
		params = map[string]any{"cursor": *page.NextCursor}
	}
}

// Stream calls handle synchronously, in wire order. Returning an error cancels
// reception immediately. ValidatePayload belongs after the caller's durable
// dedup lookup, so old accepted IDs survive subsequent schema changes.
func (c *EventsClient) Stream(ctx context.Context, d EventDescriptor, args map[string]any, cursor *string, handle func(EventFrame) error) error {
	if !c.ready.Load() || !slices.Contains(d.Delivery, "push") {
		return ErrEventsUnsupported
	}
	if handle == nil {
		return errors.New("missing MCP Events handler")
	}
	for attempt := 0; ; attempt++ {
		if err := d.prepare(c.http != nil); err != nil {
			return err
		}
		if err := d.ValidateArguments(args); err != nil {
			return err
		}
		headers := http.Header{}
		if c.http != nil {
			var err error
			headers, err = d.routingHeaders(args)
			if err != nil {
				return err
			}
		}
		active, err := c.openStream(ctx, d.Name, args, cursor, headers, func(frame EventFrame) error {
			frame.Descriptor = &d
			return handle(frame)
		})
		var rpc *EventRPCError
		if attempt != 0 || active || !errors.As(err, &rpc) || rpc.Code != -32020 {
			return err
		}
		list, refreshErr := c.List(ctx)
		if refreshErr != nil {
			return refreshErr
		}
		i := slices.IndexFunc(list, func(next EventDescriptor) bool { return next.Name == d.Name && slices.Contains(next.Delivery, "push") })
		if i < 0 {
			return ErrEventsUnsupported
		}
		d = list[i]
	}
}

func (c *EventsClient) openStream(ctx context.Context, name string, args map[string]any, cursor *string, headers http.Header, handle func(EventFrame) error) (bool, error) {
	params := map[string]any{"name": name, "cursor": cursor}
	if args != nil {
		params["arguments"] = args
	}
	req := c.request("events/stream", params)
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	timer := time.AfterFunc(c.timeout, func() { cancel(ErrEventHeartbeat) })
	defer timer.Stop()
	var grant time.Duration
	active := false
	err := c.exchange(ctx, req, headers, func(m eventMessage) (bool, error) {
		if m.Method == "" {
			if !m.responseTo(req.ID) {
				return false, invalidEvent("response ID mismatch")
			}
			if m.Error != nil {
				return true, m.Error
			}
			var result struct {
				Meta map[string]json.RawMessage `json:"_meta"`
			}
			if !active || decodeResult(m.Result, &result) != nil || eventStringID(result.Meta[eventSubscriptionKey]) != req.ID {
				return false, invalidEvent("invalid stream completion")
			}
			return true, io.EOF
		}
		frame, err := parseEventFrame(m, req.ID, name)
		if err != nil {
			return false, err
		}
		if !active && frame.Kind != "active" {
			return false, invalidEvent("event stream did not start with active")
		}
		if frame.Kind == "active" {
			active = true
			grant = 3 * time.Duration(frame.HeartbeatMs) * time.Millisecond
		}
		// Backpressure in a durable consumer is intentional; only measure
		// silence while waiting for the peer, never time spent committing.
		timer.Stop()
		if err := handle(frame); err != nil {
			return true, err
		}
		if frame.Kind == "terminated" {
			return true, frame.RPCError
		}
		timer.Reset(grant)
		return false, nil
	})
	if cause := context.Cause(ctx); cause != nil {
		return active, cause
	}
	return active, err
}

func parseEventFrame(m eventMessage, id, name string) (EventFrame, error) {
	var p struct {
		Meta        map[string]json.RawMessage `json:"_meta"`
		Cursor      *string                    `json:"cursor"`
		Truncated   bool                       `json:"truncated"`
		HeartbeatMs int64                      `json:"heartbeatMs"`
		EventID     *string                    `json:"eventId"`
		Name        string                     `json:"name"`
		Timestamp   string                     `json:"timestamp"`
		Data        json.RawMessage            `json:"data"`
		Error       *EventRPCError             `json:"error"`
	}
	if json.Unmarshal(m.Params, &p) != nil || eventStringID(p.Meta[eventSubscriptionKey]) != id {
		return EventFrame{}, invalidEvent("invalid notification or subscription ID")
	}
	kind, ok := strings.CutPrefix(m.Method, "notifications/events/")
	if !ok {
		return EventFrame{}, invalidEvent("unexpected notification method")
	}
	f := EventFrame{Kind: kind, Cursor: p.Cursor, Truncated: p.Truncated, HeartbeatMs: p.HeartbeatMs, Name: p.Name, Timestamp: p.Timestamp, Data: p.Data, RPCError: p.Error}
	switch kind {
	case "active":
		if p.HeartbeatMs <= 0 || p.HeartbeatMs > math.MaxInt64/int64(3*time.Millisecond) {
			return f, invalidEvent("invalid heartbeat interval")
		}
	case "event":
		if p.EventID == nil || p.Name != name || !isEventObject(p.Data) {
			return f, invalidEvent("invalid event occurrence")
		}
		if _, err := time.Parse(time.RFC3339Nano, p.Timestamp); err != nil {
			return f, invalidEvent("invalid occurrence timestamp")
		}
		f.EventID = *p.EventID
	case "error", "terminated":
		if p.Error == nil {
			return f, invalidEvent("missing notification error")
		}
	case "heartbeat":
	default:
		return f, invalidEvent("unknown event notification")
	}
	return f, nil
}
