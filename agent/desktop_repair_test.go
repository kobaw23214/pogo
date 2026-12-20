package agent

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

type rejectedDesktopLab struct {
	desktopModelLab
	state    tools.ComputerState
	rejected []string
	executed int
}

func (l *rejectedDesktopLab) ComputerState() tools.ComputerState { return l.state }
func (l *rejectedDesktopLab) RejectedComputerDecision(s tools.ComputerState, code string) {
	if s.View != l.state.View {
		panic("incorrect source view")
	}
	l.rejected = append(l.rejected, code)
}
func (l *rejectedDesktopLab) ExecuteComputer(context.Context, tools.ComputerRequest) (tools.Result, error) {
	l.executed++
	return tools.Result{Text: "verified"}, nil
}

func TestComputerDesktopCorrectionCategories(t *testing.T) {
	offscreen := screenProposal(`{"action":"act","op":{"kind":"click","x":1387,"y":2}}`)
	good := screenProposal(`{"action":"act","op":{"kind":"click","x":124,"y":2}}`)
	for _, tc := range []struct {
		name, receipt string
		in            []llm.Response
		wantCode      string
		calls         int
	}{
		{"same image", "verified", []llm.Response{offscreen, good}, "", 2},
		{"no change of other values", "", []llm.Response{offscreen, screenProposal(`{"action":"act","op":{"kind":"click","x":124,"y":3}}`)}, "repair_mismatch", 2},
		{"bounded", "", []llm.Response{offscreen, offscreen, good}, "invalid_coordinates", 2},
		{"no replay unknown", "unknown", []llm.Response{offscreen, good}, "invalid_coordinates", 1},
		{"no replay dispatched", "dispatched", []llm.Response{offscreen, good}, "invalid_coordinates", 1},
		{"direction", "", []llm.Response{screenProposal(`{"action":"act","op":{"kind":"wheel","x":0,"y":2,"steps":3,"direction":"bad"}}`), screenProposal(`{"action":"act","op":{"kind":"wheel","x":0,"y":2,"steps":3,"direction":"up"}}`)}, "", 2},
		{"invalid key", "", []llm.Response{screenProposal(`{"action":"act","op":{"kind":"press","key":"private-key"}}`)}, "key_unavailable", 1},
		{"expired ref", "", []llm.Response{screenProposal(`{"action":"act","op":{"kind":"invoke","ref":"private-ref"}}`)}, "binding", 1},
		{"foreign target", "", []llm.Response{screenProposal(`{"action":"act","op":{"kind":"click","x":2,"y":1,"frame_id":"private-frame"}}`)}, "binding", 1},
		{"unknown op", "", []llm.Response{screenProposal(`{"action":"act","op":{"kind":"private-kind"}}`)}, "scope", 1},
		{"unknown field", "", []llm.Response{screenProposal(`{"action":"act","op":{"kind":"type","text":"private","private-field":"private"}}`)}, "extra_fields", 1},
		{"watch with arguments", "", []llm.Response{screenProposal(`{"action":"watch","text":"private-comment"}`)}, "extra_fields", 1},
		{"parallel", "", []llm.Response{toolCalls("computer", "computer")}, "call_shape", 1},
		{"foreign", "", []llm.Response{toolCalls("private-tool")}, "call_shape", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := &rejectedDesktopLab{state: screenDecision()}
			d.state.Receipt = tc.receipt
			d.client = &fakeClient{responses: tc.in}
			d.allow = true
			a := newWithEvidence(Config{Client: d.client, Registry: tools.NewRegistry(&tools.Computer{})})
			got, err := a.streamComputer(t.Context(), d, d.state, nil)
			if d.client.callCount() != tc.calls || d.executed != 0 || d.claimed {
				t.Fatal("wrong model call or premature dispatch")
			}
			if tc.wantCode == "" {
				if err != nil || len(d.rejected) > 0 || !slices.Equal(d.notes, []string{"correction"}) || len(got.Message.ToolCalls()) != 1 {
					t.Fatalf("correction failed err=%v notes=%v", err, d.notes)
				}
				return
			}
			if !errors.Is(err, errComputerDecision) || err.Error() != "computer_decision/"+tc.wantCode ||
				!slices.Equal(d.rejected, []string{tc.wantCode}) || d.notes[len(d.notes)-1] != tc.wantCode {
				t.Fatalf("err=%v rejected=%v notes=%v", err, d.rejected, d.notes)
			}
		})
	}
}

func TestComputerDesktopDecisionFailureInLoop(t *testing.T) {
	d := &rejectedDesktopLab{state: screenDecision()}
	d.client = &fakeClient{responses: []llm.Response{screenProposal(`{"action":"act","op":{"kind":"press","key":"private-key"}}`)}}
	a := newWithEvidence(Config{Client: d.client, Registry: tools.NewRegistry(&tools.Computer{})})
	events := drain(a.Run(tools.WithComputer(t.Context(), d), "observe"))
	end := endOf(t, events)
	if end.EndReason != EndComputerDecision || end.EndReason.Disposition() != DispositionIntervene ||
		!errors.Is(end.Err, errComputerDecision) || end.Err.Error() != "computer_decision/key_unavailable" ||
		d.executed != 0 || d.client.callCount() != 1 || !slices.Equal(d.rejected, []string{"key_unavailable"}) {
		t.Fatalf("end=%v err=%v calls=%d executed=%d diagnostics=%v", end.EndReason, end.Err, d.client.callCount(), d.executed, d.rejected)
	}
	for _, item := range []any{events, a.Messages(), d.notes} {
		raw, err := json.Marshal(item)
		if err != nil || strings.Contains(string(raw), "private-") || strings.Contains(string(raw), "wire-") || strings.Contains(string(raw), "base64") {
			t.Fatal("rejected argument, frame or observation leaked")
		}
	}
}

func TestComputerDesktopNoRetryOnCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	d := &rejectedDesktopLab{state: screenDecision()}
	d.allow = true
	d.client = &fakeClient{responses: []llm.Response{screenProposal(`{"action":"act","op":{"kind":"click","x":3}}`)}, onStream: func(n int) { cancel() }}
	a := newWithEvidence(Config{Client: d.client, Registry: tools.NewRegistry(&tools.Computer{})})
	if _, err := a.streamComputer(ctx, d, d.state, nil); !errors.Is(err, context.Canceled) || d.client.callCount() != 1 || len(d.rejected) != 0 || len(d.notes) != 0 {
		t.Fatal("cancelled decision was classified or retried", err, d.rejected)
	}
}

func TestComputerExtendedKeyboardInstructionsFollowNegotiation(t *testing.T) {
	st := screenDecision()
	if strings.Contains(decisionPrompt(st), "f11") {
		t.Fatal("advertised new key on older client")
	}
	st.ExtendedKeyboard = true
	if !strings.Contains(decisionPrompt(st), "f11") {
		t.Fatal("missing negotiated function key")
	}
}
