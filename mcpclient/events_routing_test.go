package mcpclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// Stdio has no per-POST context. A null error ID can be associated only when
// exactly one request is pending; a null result ID never proves correlation.
func TestEventsStdioRoutesNullErrorAndIgnoresUnknownNotifications(t *testing.T) {
	mb := &eventMailbox{frames: make(chan eventMessage, 8), overflow: make(chan struct{})}
	s := &eventsStdio{pending: map[string]*eventMailbox{"request-4": mb}}
	input := strings.Join([]string{
		`{"jsonrpc":"2.0","method":"notifications/vendor-progress","params":["future shape"]}`,
		`{"jsonrpc":"2.0","method":"notifications/events/future","params":{"_meta":{"io.modelcontextprotocol/subscriptionId":"request-4"}}}`,
		`{"jsonrpc":"2.0","id":null,"error":{"code":-32603,"message":"upstream error"}}`,
	}, "\n")
	if err := s.read(strings.NewReader(input)); !errors.Is(err, io.EOF) {
		t.Fatal(err)
	}
	if len(mb.frames) != 1 {
		t.Fatalf("null error and extension notification queued %d frames", len(mb.frames))
	}
	if m := <-mb.frames; m.Error == nil || m.Error.Code != -32603 {
		t.Fatalf("wrong routed frame: %+v", m)
	}
}

func TestEventsIgnoreExtensionTrafficWithoutRenewingHeartbeat(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var q eventRequest
		_ = json.NewDecoder(r.Body).Decode(&q)
		w.Header().Set("Content-Type", "text/event-stream")
		active, _ := json.Marshal(eventTestFrame(q.ID, "active", map[string]any{"heartbeatMs": 30, "cursor": "committed"}))
		fmt.Fprintf(w, "data: %s\n\n", active)
		w.(http.Flusher).Flush()
		tick := time.NewTicker(5 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-r.Context().Done():
				return
			case <-tick.C:
				fmt.Fprint(w, "data: "+`{"jsonrpc":"2.0","method":"notifications/events/future"}`+"\n\n")
				w.(http.Flusher).Flush()
			}
		}
	}))
	defer srv.Close()
	c, e := NewEventsClient(t.Context(), &ServerConfig{URL: srv.URL})
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	c.ready.Store(true)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	count := 0
	err := c.Stream(ctx, testEventType("Region"), nil, nil, func(f EventFrame) error { count++; return nil })
	if count != 1 || !errors.Is(err, ErrEventHeartbeat) {
		t.Fatalf("callback count %d, error %v", count, err)
	}
}

func TestEventsNullSuccessOrAmbiguousStdioErrorNeverAttributed(t *testing.T) {
	if _, err := readEventMessage([]byte(`{"jsonrpc":"2.0","id":null,"result":{}}`)); !errors.Is(err, ErrEventProtocol) {
		t.Fatal("null result ID", err)
	}
	s := &eventsStdio{pending: map[string]*eventMailbox{"1": {frames: make(chan eventMessage, 1)}, "2": {frames: make(chan eventMessage, 1)}}}
	err := s.read(strings.NewReader(`{"jsonrpc":"2.0","id":null,"error":{"code":-32024,"message":"forbidden"}}`))
	var rpc *EventRPCError
	if err == nil || errors.As(err, &rpc) || errors.Is(err, ErrEventProtocol) {
		t.Fatalf("unattributed error leaked request-specific classification: %v", err)
	}
	for _, mb := range s.pending {
		if len(mb.frames) != 0 {
			t.Fatal("attributed an ambiguous error")
		}
	}
}

func TestEventsHTTPMislabeledGatewayPage(t *testing.T) {
	for _, media := range []string{"application/json", "text/event-stream"} {
		t.Run(media, func(t *testing.T) {
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", media)
				fmt.Fprint(w, "<!doctype html><html><title>login</title></html>")
			}))
			defer s.Close()
			c, err := NewEventsClient(t.Context(), &ServerConfig{URL: s.URL})
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			if err = c.Discover(t.Context()); !errors.Is(err, ErrEventContentType) {
				t.Errorf("HTML in HTTP 200 %s: %v", media, err)
			}
		})
	}
}
