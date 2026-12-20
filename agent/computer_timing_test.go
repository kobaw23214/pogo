package agent

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

type timingDesk struct {
	desktopModelLab
	samples []ComputerDecisionSample
	legacy  []time.Duration
}

func (d *timingDesk) ComputerDecisionTiming(s ComputerDecisionSample) {
	d.samples = append(d.samples, s)
}
func (d *timingDesk) ComputerDecisionCompleted(elapsed time.Duration) {
	d.legacy = append(d.legacy, elapsed)
}

func TestComputerTimingCorrectionDoesNotDoubleCount(t *testing.T) {
	first := screenProposal(`{"action":"act","op":{"kind":"click","x":10}}`)
	first.Usage = llm.Usage{Input: 1211, CacheRead: 120, Output: 72, Reasoning: 30}
	first.Timing = llm.Timing{UsageReported: true, HeadersReceived: true, HTTPStatus: 200, Attempts: 1, Total: time.Second, AttemptTotal: 950 * time.Millisecond, TTFT: 800 * time.Millisecond}
	second := screenProposal(`{"action":"act","op":{"kind":"click","x":10,"y":9}}`)
	second.Usage = llm.Usage{Input: 1312, CacheRead: 1000, Output: 47, Reasoning: 2}
	second.Timing = llm.Timing{UsageReported: true, HeadersReceived: true, HTTPStatus: 200, Attempts: 2, Total: 3 * time.Second, AttemptTotal: time.Second, TTFT: 300 * time.Millisecond, FirstTool: 440 * time.Millisecond}
	first.Message.Content[0].ID = "cu_private-provider-id"
	second.Message.Content[0].ID = "cu_private-provider-id"
	d := &timingDesk{}
	d.allow = true
	d.client = &fakeClient{responses: []llm.Response{first, second}}
	a := newWithEvidence(Config{Client: d.client, Registry: tools.NewRegistry(&tools.Computer{})})
	got, err := a.streamComputer(t.Context(), d, screenDecision(), nil)
	if err != nil || d.client.callCount() != 2 || len(d.samples) != 2 || len(d.legacy) != 2 {
		t.Fatal(err, d.samples)
	}
	for i, want := range []llm.Response{first, second} {
		s := d.samples[i]
		if s.Attempt != i+1 || s.Model != "fake" || s.HTTPStatus != 200 || s.Usage != want.Usage || !s.UsageReported || s.Timing != want.Timing ||
			s.StartedAt.IsZero() || s.EndedAt.Before(s.StartedAt) || s.EndedAt.Sub(s.StartedAt) != d.legacy[i] {
			t.Fatalf("stream %d mismatch %+v", i, s)
		}
	}
	if d.samples[0].Outcome != "rejected" || d.samples[0].Reason != "missing_argument" || d.samples[0].CallID != "" ||
		d.samples[1].Outcome != "accepted" || d.samples[1].Reason != "" || !strings.HasPrefix(d.samples[1].CallID, "cu_") ||
		d.samples[1].CallID != got.Message.ToolCalls()[0].ID || d.samples[1].CallID == "cu_private-provider-id" {
		t.Fatal("wrong outcome or call binding", d.samples)
	}
	if got.Usage != (llm.Usage{Input: 2523, CacheRead: 1120, Output: 119, Reasoning: 32}) ||
		got.Timing.Total != 4*time.Second || got.Timing.Attempts != 3 || got.Timing.AttemptTotal != time.Second ||
		got.Message.Call == nil || got.Message.Call.TTFTMS != 300 || got.Message.Call.FirstToolMS != 440 {
		t.Fatalf("turn accounting changed: timing=%+v usage=%+v", got.Timing, got.Usage)
	}
}

type timingProvider struct {
	response llm.Response
	err      error
}

func (timingProvider) Model() string { return "https://private-provider.example/key" }
func (c timingProvider) Stream(context.Context, string, []llm.Message, []llm.ToolSchema, func(llm.Delta)) (llm.Response, error) {
	return c.response, c.err
}

func TestComputerTimingOutcomeIsolation(t *testing.T) {
	for _, tc := range []struct {
		name            string
		resp            llm.Response
		err             error
		outcome, reason string
		status          int
	}{
		{"invalid", screenProposal(`{"action":"act","op":{"kind":"press","key":"private-key"}}`), nil, "rejected", "key_unavailable", 0},
		{"protocol", llm.Response{ProtocolIssue: &llm.ToolProtocolIssue{}}, nil, "rejected", "protocol", 0},
		{"abort", llm.Response{StopReason: llm.StopAborted}, nil, "cancelled", "aborted", 0},
		{"cancelled", llm.Response{}, context.Canceled, "cancelled", "cancelled", 0},
		{"http", llm.Response{}, &llm.APIError{Status: 400, Message: "private response"}, "error", "http", 400},
		{"transport", llm.Response{}, errors.New("private body"), "error", "transport", 0},
		{"finish", screenProposal(`{"action":"finish","text":"private answer"}`), nil, "finish", "", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := screenDecision()
			d := &timingDesk{}
			var clock proposalClock
			c := timingProvider{response: tc.resp, err: tc.err}
			_, _ = boundedDecision(&clock, t.Context(), d, st, c, "private system", []llm.Message{llm.UserText("private request")}, []llm.ToolSchema{tools.ComputerDecisionSchema(st)})
			if len(d.samples) != 1 {
				t.Fatal("wrong sample count", d.samples)
			}
			s := d.samples[0]
			if s.Attempt != 1 || s.Model != "" || s.HTTPStatus != tc.status || s.CallID != "" || s.Outcome != tc.outcome || s.Reason != tc.reason {
				t.Fatalf("outcome mismatch %+v", s)
			}
			b, err := json.Marshal(s)
			if err != nil || strings.Contains(string(b), "private") || strings.Contains(string(b), "wire-") || strings.Contains(string(b), "call0") {
				t.Fatal("telemetry leaked request/response metadata")
			}
		})
	}
}

func TestComputerTimingCancellationAndRejectedCorrection(t *testing.T) {
	req := screenProposal(`{"action":"act","op":{"kind":"click","x":12}}`)
	changed := screenProposal(`{"action":"act","op":{"kind":"click","x":18,"y":28}}`)
	for _, cancelDuring := range []bool{false, true} {
		ctx, cancel := context.WithCancel(t.Context())
		d := &timingDesk{}
		d.allow = true
		d.client = &fakeClient{responses: []llm.Response{req, changed}, onStream: func(n int) {
			if n == 2 && cancelDuring {
				cancel()
			}
		}}
		a := newWithEvidence(Config{Client: d.client, Registry: tools.NewRegistry(&tools.Computer{})})
		_, err := a.streamComputer(ctx, d, screenDecision(), nil)
		cancel()
		if err == nil || d.client.callCount() != 2 || len(d.samples) != 2 || d.samples[0].Outcome != "rejected" || d.samples[1].CallID != "" {
			t.Fatal("invalid correction samples", d.samples)
		}
		if cancelDuring {
			if d.samples[1].Outcome != "cancelled" || !errors.Is(err, context.Canceled) {
				t.Fatal("cancelled correction classified incorrectly", d.samples)
			}
		} else if d.samples[1].Outcome != "rejected" || d.samples[1].Reason != "repair_mismatch" || !slices.Contains(d.notes, "repair_mismatch") {
			t.Fatal("rejected correction was lost", d.samples)
		}
	}
}
