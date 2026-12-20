// Command fakeevents is the trial instance's MCP event source, for looking at
// a dataflow workflow's event trigger on this machine (web/mcp_events_*.go,
// docs/design/mcp-events-workflow.md). It is not shipped.
//
// It speaks the part of the Events extension Pogo uses, over streamable HTTP
// at /mcp: server/discover, events/list with one event type, and events/stream
// with an active frame, the events from the cursor on, and heartbeats. Other
// requests (an ordinary tool pool's) are answered "no tools".
//
// The event type is ticket.created: subscription arguments {team}, data
// {ticket: {title, requester}, urgent}. POST /fake/emit with
// {"id","title","requester","urgent"} adds one; every open stream sends it.
//
// Usage: fakeevents -listen 127.0.0.1:5236
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

const eventName = "ticket.created"

type ticket struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	Requester string `json:"requester"`
	Urgent    bool   `json:"urgent"`
}

type source struct {
	mu      sync.Mutex
	tickets []ticket
}

func main() {
	listen := flag.String("listen", "127.0.0.1:0", "address to listen on")
	flag.Parse()
	src := &source{}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /mcp", src.serve)
	mux.HandleFunc("POST /fake/emit", func(w http.ResponseWriter, r *http.Request) {
		var t ticket
		if err := json.NewDecoder(r.Body).Decode(&t); err != nil || t.ID == "" {
			http.Error(w, "need {id, title, requester, urgent}", 400)
			return
		}
		src.mu.Lock()
		src.tickets = append(src.tickets, t)
		n := len(src.tickets)
		src.mu.Unlock()
		fmt.Fprintf(w, "{\"emitted\":%d}\n", n)
	})
	log.Printf("fakeevents on http://%s/mcp", *listen)
	log.Fatal(http.ListenAndServe(*listen, mux))
}

func (src *source) serve(w http.ResponseWriter, r *http.Request) {
	var q struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
		Params struct {
			Cursor    *string        `json:"cursor"`
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		} `json:"params"`
	}
	if err := json.NewDecoder(r.Body).Decode(&q); err != nil {
		http.Error(w, "invalid JSON-RPC", 400)
		return
	}
	reply := func(v any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": q.ID, "result": v})
	}
	switch q.Method {
	case "server/discover":
		reply(map[string]any{"resultType": "complete", "supportedVersions": []string{"2026-07-28"},
			"capabilities": map[string]any{"extensions": map[string]any{"io.modelcontextprotocol/events": map[string]any{}}}})
		return
	case "events/list":
		reply(map[string]any{"resultType": "complete", "events": []map[string]any{{
			"name": eventName, "description": "有人提了一张新工单", "delivery": []string{"push"},
			"inputSchema":   json.RawMessage(`{"type":"object","properties":{"team":{"type":"string","description":"只收这个组的工单"}},"required":["team"]}`),
			"payloadSchema": json.RawMessage(`{"type":"object","required":["ticket"],"properties":{"ticket":{"type":"object","required":["title"],"properties":{"title":{"type":"string"},"requester":{"type":"string"}}},"urgent":{"type":"boolean"}}}`),
		}}})
		return
	case "events/stream":
	default:
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": q.ID, "error": map[string]any{"code": -32601, "message": "no tools"}})
		return
	}
	if q.Params.Name != eventName {
		http.Error(w, "unknown event type", 400)
		return
	}
	team, _ := q.Params.Arguments["team"].(string)
	src.mu.Lock()
	offset := len(src.tickets)
	src.mu.Unlock()
	if q.Params.Cursor != nil {
		n, err := strconv.Atoi(*q.Params.Cursor)
		if err != nil || n < 0 || n > offset {
			http.Error(w, "bad cursor", 400)
			return
		}
		offset = n
	}
	w.Header().Set("Content-Type", "text/event-stream")
	flusher, _ := w.(http.Flusher)
	emit := func(kind string, params map[string]any) bool {
		params["_meta"] = map[string]any{"io.modelcontextprotocol/subscriptionId": q.ID}
		raw, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "method": "notifications/events/" + kind, "params": params})
		if err != nil {
			return false
		}
		if _, err = fmt.Fprintf(w, "event: message\ndata: %s\n\n", raw); err != nil {
			return false
		}
		if flusher != nil {
			flusher.Flush()
		}
		return true
	}
	if !emit("active", map[string]any{"cursor": strconv.Itoa(offset), "truncated": false, "heartbeatMs": 5000}) {
		return
	}
	read := time.NewTicker(100 * time.Millisecond)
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
			src.mu.Lock()
			pending := append([]ticket(nil), src.tickets[offset:]...)
			src.mu.Unlock()
			for _, t := range pending {
				offset++
				data := map[string]any{"ticket": map[string]any{"title": t.Title, "requester": t.Requester}, "urgent": t.Urgent}
				if team != "" && !strings.EqualFold(team, "it") {
					// Only the IT team's tickets exist here; any other team gets none.
					continue
				}
				if !emit("event", map[string]any{"eventId": t.ID, "name": eventName, "timestamp": time.Now().UTC().Format(time.RFC3339), "data": data, "cursor": strconv.Itoa(offset)}) {
					return
				}
			}
		}
	}
}
