package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

type privateComputerLab struct{ input string }

func (d *privateComputerLab) ExecuteComputer(_ context.Context, r tools.ComputerRequest) (tools.Result, error) {
	if r.Action == "fill" {
		d.input = r.Text
	} else {
		d.input = r.Op.Text
	}
	return tools.Result{Text: "verified"}, nil
}
func (*privateComputerLab) ComputerPrompt(ctx context.Context, msgs []llm.Message) (context.Context, []llm.Message, context.CancelFunc) {
	return ctx, msgs, func() {}
}

func TestComputerEventsAndTranscriptOnlyIncludeSummary(t *testing.T) {
	call := toolCalls("computer")
	call.Message.Content[0].Input = json.RawMessage(`{"action":"act","observation":"private-observation","op":{"kind":"set_value","ref":"private-ref","text":"private-entry"}}`)
	call.Message.Content = append(call.Message.Content, llm.Block{Type: llm.BlockThinking, Text: "private-thinking"}, llm.Block{Type: llm.BlockText, Text: "private-intermediate"})
	fake := &fakeClient{responses: []llm.Response{call}, deltas: func(n int, send func(llm.Delta)) {
		send(llm.Delta{Kind: llm.DeltaThinking, Text: "private-fragment"})
		send(llm.Delta{Kind: llm.DeltaText, Text: "private-fragment"})
		send(llm.Delta{Kind: llm.DeltaToolCallArgs, Text: "private-fragment"})
	}}
	a := newWithEvidence(Config{Client: fake, Registry: tools.NewRegistry(&tools.Computer{})})
	device := &privateComputerLab{}
	events := drain(a.Run(tools.WithComputer(t.Context(), device), "go"))
	if device.input != "private-entry" {
		t.Fatal("original arguments not delivered")
	}
	for _, item := range []any{a.Messages(), events, fake.lastSeen()} {
		b, err := json.Marshal(item)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b), "private-") || !strings.Contains(string(b), "set_value") {
			t.Fatal("missing action summary or leaked private content")
		}
	}
	msgs := a.Messages()
	if msgs[len(msgs)-1].Text() != "done" {
		t.Fatal("final answer missing")
	}
}

func TestComputerFillEventsAndTranscriptKeepOnlyAction(t *testing.T) {
	call := toolCalls("computer")
	args := json.RawMessage(`{"action":"fill","anchor":"private-anchor","field":"private-field","text":"private-entry"}`)
	const summary = `{"action":"fill"}`
	if string(computerSummary(args)) != summary ||
		string(computerSummary(json.RawMessage(`{"action":"fill","op":{"kind":"invoke"},"visual":true,"text":"private-value"}`))) != summary {
		t.Fatal("fill summary should never include any arguments")
	}
	call.Message.Content[0].Input = args
	call.Message.Content = append(call.Message.Content, llm.Block{Type: llm.BlockText, Text: "private-prose"}, llm.Block{Type: llm.BlockThinking, Text: "private-reasoning"})
	client := &fakeClient{responses: []llm.Response{call}, deltas: func(n int, send func(llm.Delta)) {
		send(llm.Delta{Kind: llm.DeltaToolCallArgs, Text: "private-stream"})
	}}
	gate := &fakeGate{}
	a := newWithEvidence(Config{Client: client, Registry: tools.NewRegistry(&tools.Computer{}), Gate: gate})
	device := &privateComputerLab{}
	events := drain(a.Run(tools.WithComputer(t.Context(), device), "go"))
	if len(gate.seen) != 1 || string(gate.seen[0].Args) != summary {
		t.Fatal("review must receive only the fill action")
	}
	if device.input != "private-entry" {
		t.Fatal("real value not delivered to host")
	}
	for _, item := range []any{a.Messages(), events, client.lastSeen()} {
		b, err := json.Marshal(item)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b), "private-") || !strings.Contains(string(b), summary) {
			t.Fatal("fill summary missing or private values escaped")
		}
	}
}
