package llm

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestStreamRequiresExplicitCompletion(t *testing.T) {
	text := "data: {\"choices\":[{\"delta\":{\"content\":\"partial\"}}]}\n\n"
	tool := "data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"c1\",\"function\":{\"name\":\"write\",\"arguments\":\"{}\"}}]}}]}\n\n"
	finish := func(reason string) string {
		return fmt.Sprintf("data: {\"choices\":[{\"delta\":{},\"finish_reason\":%q}]}\n\n", reason)
	}
	for _, tc := range []struct {
		name, stream string
		want         StopReason
		bad          bool
	}{
		{"empty EOF", "", "", true},
		{"text EOF", text, "", true},
		{"tool EOF", tool, "", true},
		{"unknown reason", text + finish("unexpected") + "data: [DONE]\n\n", "", true},
		{"corrupt frame", text + "data: {broken}\n\n" + finish("stop"), "", true},
		{"filtered tool", tool + finish("content_filter"), "", true},
		{"finish without DONE", text + finish("stop"), StopEndTurn, false},
		{"DONE without finish", text + "data: [DONE]\n\n", StopEndTurn, false},
		{"tool DONE", tool + "data: [DONE]\n\n", StopToolUse, false},
		{"truncated", tool + finish("length"), StopMaxTokens, false},
		{"filtered text", text + finish("content_filter"), "", true},
		{"repetition cut-off", text + finish("repeat"), StopRepetition, false},
		{"provider error", text + finish("network_error"), StopProviderError, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, err := (&OpenAIClient{}).readStream(context.Background(), strings.NewReader(tc.stream), nil, time.Now(), nil)
			if tc.bad {
				if err == nil || len(out.Message.Content) != 0 {
					t.Fatalf("unsafe completion: response=%+v err=%v", out, err)
				}
			} else if err != nil || out.StopReason != tc.want {
				t.Fatalf("stop=%s err=%v, want %s", out.StopReason, err, tc.want)
			}
		})
	}
}

// A repetition cut-off is a delivered stream with the provider's verdict on it,
// not a failure: everything that arrived is returned, tool calls included, and it
// is the agent loop that refuses to let any of it act.
func TestRepetitionCutoffKeepsWhatArrived(t *testing.T) {
	stream := "data: {\"choices\":[{\"delta\":{\"reasoning_content\":\"x'\\\"'\\\"'x'\\\"'\\\"'\"}}]}\n\n" +
		"data: {\"choices\":[{\"delta\":{\"content\":\"again again\"}}]}\n\n" +
		"data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"c1\",\"function\":{\"name\":\"bash\",\"arguments\":\"{\\\"command\\\":\\\"echo '\"}}]}}]}\n\n" +
		"data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"repeat\"}],\"usage\":{\"prompt_tokens\":10,\"completion_tokens\":7}}\n\n" +
		"data: [DONE]\n\n"
	out, err := (&OpenAIClient{}).readStream(context.Background(), strings.NewReader(stream), nil, time.Now(), nil)
	if err != nil || out.StopReason != StopRepetition {
		t.Fatalf("stop=%s err=%v", out.StopReason, err)
	}
	var kinds []BlockType
	for _, b := range out.Message.Content {
		kinds = append(kinds, b.Type)
	}
	if fmt.Sprint(kinds) != fmt.Sprint([]BlockType{BlockThinking, BlockText, BlockToolUse}) || out.Usage.Output != 7 {
		t.Fatalf("blocks=%v usage=%+v", kinds, out.Usage)
	}
}

// Zhipu's "network_error" before anything was shown is a failed request like any
// other: replayed under the retry budget, invisible to the caller.
func TestProviderErrorBeforeOutputIsReplayed(t *testing.T) {
	attempts := 0
	c, seen := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		attempts++
		if attempts == 1 {
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"network_error\"}]}\n\ndata: [DONE]\n\n")
			return
		}
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	})
	out, err := c.Stream(context.Background(), "", nil, nil, nil)
	if err != nil || attempts != 2 || len(*seen) != 1 || out.StopReason != StopEndTurn || out.Message.Text() != "ok" {
		t.Fatalf("attempts=%d retries=%+v response=%+v err=%v", attempts, *seen, out, err)
	}
	if !strings.Contains((*seen)[0].Reason, "network_error") {
		t.Fatalf("retry reason = %q", (*seen)[0].Reason)
	}
}

// After output has been shown the request cannot be replayed (it would duplicate
// what the caller already printed), so the cut-off reply goes to the agent loop.
func TestProviderErrorAfterOutputIsNotReplayed(t *testing.T) {
	attempts := 0
	c, _ := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		attempts++
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"partial\"}}]}\n\n"+
			"data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"network_error\"}]}\n\ndata: [DONE]\n\n")
	})
	var text strings.Builder
	out, err := c.Stream(context.Background(), "", nil, nil, func(d Delta) { text.WriteString(d.Text) })
	if err != nil || attempts != 1 || out.StopReason != StopProviderError || text.String() != "partial" || out.Message.Text() != "partial" {
		t.Fatalf("attempts=%d text=%q response=%+v err=%v", attempts, text.String(), out, err)
	}
}

func TestCleanEOFDoesNotReplayVisibleOutput(t *testing.T) {
	attempts := 0
	c, _ := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		attempts++
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"partial\"}}]}\n\n")
	})
	var text strings.Builder
	out, err := c.Stream(context.Background(), "", nil, nil, func(d Delta) { text.WriteString(d.Text) })
	if !errors.Is(err, ErrIncompleteStream) || attempts != 1 || text.String() != "partial" || len(out.Message.Content) != 0 {
		t.Fatalf("attempts=%d text=%q response=%+v err=%v", attempts, text.String(), out, err)
	}
}
