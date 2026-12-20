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

func TestComputerTimingThinkingToolAndUsage(t *testing.T) {
	const gap = 2 * time.Millisecond
	frames := []string{
		`{"choices":[{"delta":{"role":"assistant"}}]}`,
		`{"choices":[{"delta":{"reasoning_content":"only reasoning"}}]}`,
		`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"item","function":{"name":"computer","arguments":"{"}}]}}]}`,
		`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"}"}}]},"finish_reason":"tool_calls"}]}`,
		`{"choices":[],"usage":{"prompt_tokens":1234,"completion_tokens":99,"prompt_tokens_details":{"cached_tokens":765},"completion_tokens_details":{"reasoning_tokens":34}}}`,
		"[DONE]",
	}
	out, err := (&OpenAIClient{}).readStream(t.Context(), strings.NewReader("data: "+strings.Join(frames, "\n\ndata: ")+"\n"), func(Delta) { time.Sleep(gap) }, time.Now().Add(-time.Millisecond), nil)
	if err != nil {
		t.Fatal(err)
	}
	m := out.Timing
	if m.TTFT <= 0 || m.FirstTool != m.FirstOutput || m.FirstText != 0 || m.Thinking < gap || m.Generation < gap ||
		m.FirstOutput-m.TTFT != m.Thinking || m.LastContent-m.FirstOutput != m.Generation {
		t.Fatalf("incorrect tool-only timing: %+v", m)
	}
	if !m.UsageReported || out.Usage != (Usage{Input: 1234, Output: 99, CacheRead: 765, Reasoning: 34}) {
		t.Fatalf("usage mismatch: %+v", out.Usage)
	}
	c := NewCallStats("model", m, out.Usage)
	if c.FirstToolMS != m.FirstTool.Milliseconds() || c.FirstOutputMS != m.FirstOutput.Milliseconds() ||
		c.ThinkingMS != m.Thinking.Milliseconds() || c.GenerationMS != m.Generation.Milliseconds() || !c.UsageReported || c.Usage != out.Usage {
		t.Fatalf("call stats lost telemetry: %+v", c)
	}
}

func TestComputerTimingEarlyToolArgumentsWithoutID(t *testing.T) {
	// A provider can produce arguments before its tool name. Measuring that
	// delta must never expose it as an executable action or a UI preview.
	const data = `data: {"choices":[{"delta":{"tool_calls":[{"function":{"arguments":"{}"}}]}}]}

data: {"choices":[],"usage":{"prompt_tokens":0,"completion_tokens":0}}

`
	out, err := (&OpenAIClient{}).readStream(t.Context(), strings.NewReader(data), func(Delta) { t.Error("premature preview") }, time.Now().Add(-time.Millisecond), nil)
	m := out.Timing
	if !errors.Is(err, ErrIncompleteStream) || len(out.Message.Content) != 0 || !m.UsageReported ||
		m.TTFT <= 0 || m.FirstOutput != m.TTFT || m.FirstTool != m.TTFT || m.FirstText != 0 ||
		m.LastContent != m.TTFT || m.Thinking != 0 || m.Generation != 0 {
		t.Fatalf("partial tool timing=%+v err=%v", m, err)
	}
}

func TestComputerTimingOnlyThinkingAndCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	const data = `data: {"choices":[{"delta":{"reasoning_content":"one"}}]}

data: {"choices":[{"delta":{"reasoning_content":"two"}}]}

data: {"choices":[{"delta":{"content":"unused"}}]}

`
	n := 0
	out, err := (&OpenAIClient{}).readStream(ctx, strings.NewReader(data), func(Delta) {
		n++
		if n == 2 {
			cancel()
		} else {
			time.Sleep(time.Millisecond)
		}
	}, time.Now().Add(-time.Millisecond), nil)
	m := out.Timing
	if err != nil || out.StopReason != StopAborted || len(out.Message.Content) != 0 || m.UsageReported ||
		m.Thinking <= 0 || m.Thinking != m.LastContent-m.TTFT || m.FirstTool != 0 || m.FirstOutput != 0 || m.FirstText != 0 || m.Generation != 0 {
		t.Fatalf("cancelled stream timing=%+v err=%v", m, err)
	}
}

func TestComputerTimingHeaderAndSingleChunk(t *testing.T) {
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"answer"},"finish_reason":"stop"}]}

data: [DONE]

`)
	})
	out, err := c.Stream(WithPrivateComputer(t.Context()), "", []Message{UserText("task")}, nil, nil)
	m := out.Timing
	if err != nil || m.Attempts != 1 || m.HTTPStatus != http.StatusOK || !m.HeadersReceived || m.TTFB <= 0 ||
		m.TTFB > m.TTFT || m.TTFT != m.FirstText || m.FirstText != m.FirstOutput || m.Thinking != 0 || m.Generation != 0 ||
		m.FirstTool != 0 || m.LastContent > m.AttemptTotal || m.Total < m.AttemptTotal || m.UsageReported {
		t.Fatalf("single-chunk timing=%+v err=%v", m, err)
	}
}

func TestComputerTimingFailedHTTP(t *testing.T) {
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "bad request", http.StatusBadRequest)
	})
	out, err := c.Stream(WithPrivateComputer(t.Context()), "", []Message{UserText("task")}, nil, nil)
	m := out.Timing
	if err == nil || m.HTTPStatus != http.StatusBadRequest || !m.HeadersReceived || m.Attempts != 1 ||
		m.Total < m.AttemptTotal || m.AttemptTotal < m.TTFB || m.TTFT != 0 || m.FirstOutput != 0 || m.FirstTool != 0 || m.UsageReported {
		t.Fatalf("HTTP failure timing=%+v err=%v", m, err)
	}
}
