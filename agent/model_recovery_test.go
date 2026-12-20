package agent

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

func TestWorkflowRateLimitObserverIsScopedToItsOwnModel(t *testing.T) {
	tool := &fakeTool{name: "auxiliary_call", run: func(ctx context.Context, _ json.RawMessage) (tools.Result, error) {
		// A tool's auxiliary call can run alongside other tools in this step.
		llm.ObserveRateLimitWait(ctx, time.Second)()
		return tools.Result{Text: "done"}, nil
	}}
	client := &recoveryTestModel{failFrom: 2}
	client.responses = []llm.Response{toolCalls(tool.name)}
	a := newWithEvidence(Config{Client: client, Registry: tools.NewRegistry(tool)})
	var waits []time.Duration
	ctx := llm.WithRateLimitWaitObserver(context.Background(), func(d time.Duration) func() {
		waits = append(waits, d)
		return func() {}
	})
	events := drain(a.RunMessageWithModelRecovery(ctx, llm.UserText("call the tool"), nil, func(ctx context.Context, _ int, _ func(string, bool)) (bool, error) {
		llm.ObserveRateLimitWait(ctx, time.Minute)()
		return false, nil
	}))
	if end := events[len(events)-1]; end.EndReason != EndTransportError || len(tool.callArgs()) != 1 || !reflect.DeepEqual(waits, []time.Duration{time.Minute}) {
		t.Fatalf("end=%s tool calls=%d waits=%v", end.EndReason, len(tool.callArgs()), waits)
	}
}

type recoveryTestModel struct {
	fakeClient
	name     string
	failFrom int
}

func (c *recoveryTestModel) Model() string { return c.name }

func (c *recoveryTestModel) Stream(ctx context.Context, system string, history []llm.Message, schemas []llm.ToolSchema, delta func(llm.Delta)) (llm.Response, error) {
	reply, err := c.fakeClient.Stream(ctx, system, history, schemas, delta)
	if c.failFrom > 0 && c.calls >= c.failFrom {
		return llm.Response{}, &llm.APIError{Status: 429}
	}
	reply.Usage = llm.Usage{Input: 1, Output: 1}
	return reply, err
}

func TestModelRecoveryKeepsTheRejectedTurnAndItsToolHistory(t *testing.T) {
	tool := &fakeTool{name: "side_effect"}
	browser := &tools.Browser{ImageMode: tools.BrowserImageDirect}
	primary := &recoveryTestModel{name: "primary", failFrom: 2}
	primary.responses = []llm.Response{toolCalls(tool.Name())}
	backup := &recoveryTestModel{name: "backup"}
	a := newWithEvidence(Config{Client: primary, Registry: tools.NewRegistry(tool, browser), MaxTurns: 2, SoftTurns: 1})
	var attempts []int
	var expired func(string, bool)
	recoverModel := func(ctx context.Context, turn int, setTools func(string, bool)) (bool, error) {
		attempts = append(attempts, turn)
		if a.SetBrowserModelVision(false) == nil || a.SetDelegationParentModel("other") == nil {
			t.Error("a public model setter accepted a change while the run was active")
		}
		if len(attempts) == 2 {
			expired = setTools
			setTools(backup.Model(), false)
			a.SetClient(backup)
		}
		return true, nil
	}
	events := drain(a.RunMessageWithModelRecovery(context.Background(), llm.UserText("run the tool once"), nil, recoverModel))
	if end := events[len(events)-1]; end.EndReason != EndCompleted {
		t.Fatalf("run ended with %s: %v", end.EndReason, end.Err)
	}
	var starts []int
	for _, event := range events {
		if event.Kind == EventTurnStart {
			starts = append(starts, event.Turn)
		}
	}
	if !reflect.DeepEqual(starts, []int{1, 2}) || !reflect.DeepEqual(attempts, []int{2, 2}) {
		t.Fatalf("turn starts %v, recovery turns %v", starts, attempts)
	}
	if len(tool.callArgs()) != 1 || primary.calls != 3 || backup.calls != 1 {
		t.Fatalf("tool calls %d, model calls primary %d, backup %d", len(tool.callArgs()), primary.calls, backup.calls)
	}
	if !reflect.DeepEqual(primary.seen[1], primary.seen[2]) || !reflect.DeepEqual(primary.seen[1], backup.seen[0]) {
		t.Fatal("a repeated request changed the conversation or repeated the turn checkpoint")
	}
	messages := a.Messages()
	if last := messages[len(messages)-1]; last.Call == nil || last.Call.Model != "backup" {
		t.Fatalf("actual responding model was lost: %+v", last.Call)
	}
	expired("other", true)
	if browser.ImageMode != tools.BrowserImageNone {
		t.Fatalf("expired recovery callback changed browser mode: %v", browser.ImageMode)
	}
}

func TestModelRecoveryCancellationEndsTheOriginalRun(t *testing.T) {
	model := &recoveryTestModel{failFrom: 1}
	a := newWithEvidence(Config{Client: model, Registry: tools.NewRegistry()})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events := drain(a.RunMessageWithModelRecovery(ctx, llm.UserText("wait"), nil, func(ctx context.Context, turn int, setTools func(string, bool)) (bool, error) {
		cancel()
		return false, ctx.Err()
	}))
	if end := events[len(events)-1]; end.EndReason != EndAborted || model.calls != 1 {
		t.Fatalf("end %s, requests %d", end.EndReason, model.calls)
	}
}

func TestModelRecoveryDoesNotInterceptOtherProviderErrors(t *testing.T) {
	e := &llm.APIError{Status: 503}
	a := newWithEvidence(Config{Client: &failingClient{err: e}, Registry: tools.NewRegistry()})
	events := drain(a.RunMessageWithModelRecovery(context.Background(), llm.UserText("go"), nil, func(context.Context, int, func(string, bool)) (bool, error) {
		t.Error("invoked 429 recovery for a 503")
		return false, nil
	}))
	if end := events[len(events)-1]; end.EndReason != EndTransportError || !errors.Is(end.Err, e) {
		t.Fatalf("provider error changed: %s, %v", end.EndReason, end.Err)
	}
}
