package web

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/yosukeno/pogo/agent"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/session"
)

// The model call behind an assistant message reaches every place the page
// reads a message from: the live event, the snapshot a reconnect gets, and a
// conversation reopened from its transcript.
func TestAssistantMessagesKeepTheirCallRecord(t *testing.T) {
	call := &llm.CallStats{Model: "m", TTFBMS: 90, TTFTMS: 4800, FirstTextMS: 5200, LastContentMS: 6800, TotalMS: 7100,
		Usage: llm.Usage{Input: 12000, Output: 60, CacheRead: 11000}}
	message := llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{{Type: llm.BlockText, Text: "hi"}}, Call: call}

	live, ok := fromAgentEvent(agent.Event{Kind: agent.EventMessage, Message: message})
	if !ok || live.Call == nil || *live.Call != *call {
		t.Fatalf("live message event call = %+v, want %+v", live.Call, call)
	}
	blob, err := json.Marshal(live)
	if err != nil || !strings.Contains(string(blob), `"ttft_ms":4800`) || !strings.Contains(string(blob), `"last_content_ms":6800`) {
		t.Fatalf("marshalled live event = %s (%v), want both content timing measurements in it", blob, err)
	}

	h := NewHub()
	h.Publish(Event{Type: EvRunStart, RunID: "r1"})
	h.Publish(live)
	settled := h.Snapshot().Messages
	if len(settled) != 1 || settled[0].Call == nil || *settled[0].Call != *call {
		t.Fatalf("snapshot after the live event = %+v, want the message with its call", settled)
	}

	reopened := NewHub()
	reopened.Seed([]session.Timed{
		{Message: llm.UserText("go"), Time: 1},
		{Message: message, Time: 2},
		// Written before calls were recorded: no record, and none invented.
		{Message: llm.UserText("again"), Time: 3},
		{Message: llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{{Type: llm.BlockText, Text: "old"}}}, Time: 4},
	})
	var withCall, without int
	for _, m := range reopened.Snapshot().Messages {
		if m.Role != string(llm.RoleAssistant) {
			continue
		}
		if m.Call != nil && *m.Call == *call {
			withCall++
		} else if m.Call == nil {
			without++
		}
	}
	if withCall != 1 || without != 1 {
		t.Errorf("reopened conversation: %d messages with the call, %d without, want 1 and 1", withCall, without)
	}
}
