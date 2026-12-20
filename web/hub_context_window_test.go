package web

import (
	"encoding/json"
	"testing"

	"github.com/yosukeno/pogo/agent"
	"github.com/yosukeno/pogo/config"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

func TestModelChangeClearsUnknownContextWindowAndRestoresKnownWindow(t *testing.T) {
	h := NewHub()
	h.SetRunInfo("known-first", "fixture", 128000, 64000)
	for _, next := range []struct {
		model  string
		window int
	}{
		{model: "unknown-window", window: 0},
		{model: "known-again", window: 256000},
	} {
		h.Publish(Event{Type: EvModelChanged, Model: next.model, Provider: "fixture", ContextWindow: next.window, WorkingWindow: meterWorkingWindow(next.window, 0)})
		run := h.Snapshot().Run
		if run.Model != next.model || run.ContextWindow != next.window || run.WorkingWindow != next.window {
			t.Fatalf("model change to %s: snapshot model=%q window=%d, want %d", next.model, run.Model, run.ContextWindow, next.window)
		}
	}
}

func TestContextMeasurementProvenanceSurvivesModelChangeAndSnapshot(t *testing.T) {
	h := NewHub()
	h.SetRunInfo("first", "fixture", 128000, 0)
	h.Publish(Event{Type: EvMessage, Role: "assistant", Usage: &llm.Usage{Input: 1234}})
	if h.Snapshot().ContextEstimated {
		t.Fatal("provider input was marked estimated")
	}
	h.Publish(Event{Type: EvModelChanged, Model: "next", Provider: "fixture", ContextWindow: 256000})
	if snap := h.Snapshot(); snap.ContextTokens != 1234 || !snap.ContextEstimated {
		t.Fatalf("model change lost provenance: tokens=%d estimated=%t", snap.ContextTokens, snap.ContextEstimated)
	}
	// A same-model policy commit must not turn the retained estimate into a measurement.
	h.Publish(Event{Type: EvModelChanged, Model: "next", Provider: "fixture", ContextWindow: 256000})
	if !h.Snapshot().ContextEstimated {
		t.Fatal("same-model update relabelled an old count")
	}
	h.Publish(Event{Type: EvMessage, Role: "assistant", Usage: &llm.Usage{Input: 4321}})
	if snap := h.Snapshot(); snap.ContextTokens != 4321 || snap.ContextEstimated {
		t.Fatalf("new provider measurement not authoritative: tokens=%d estimated=%t", snap.ContextTokens, snap.ContextEstimated)
	}
	h.Publish(Event{Type: EvModelChanged, Model: "third", Provider: "fixture"})
	h.Reset(nil, llm.Usage{Input: 999999})
	if snap := h.Snapshot(); snap.ContextTokens != 0 || snap.ContextEstimated {
		t.Fatalf("replaced history retained stale count: tokens=%d estimated=%t", snap.ContextTokens, snap.ContextEstimated)
	}
}

func TestWorkingWindowTravelsInEventsAndSnapshotsOnlyForDeclaredModels(t *testing.T) {
	for _, tc := range []struct {
		name                      string
		model, configured, window int
	}{
		{"full model window", 1_048_576, 0, 1_048_576},
		{"configured budget", 1_048_576, 128_000, 128_000},
		{"capped at model limit", 64_000, 272_000, 64_000},
		{"unknown with configured budget", 0, 64_000, 0},
		{"unknown with fallback budget", 0, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := NewHub()
			h.SetRunInfo("fixture", "fixture", tc.model, tc.configured)
			if got := h.Snapshot().Run.WorkingWindow; got != tc.window {
				t.Fatalf("initial snapshot working window = %d, want %d", got, tc.window)
			}
			event := Event{Type: EvModelChanged, Model: "next", Provider: "fixture", ContextWindow: tc.model, WorkingWindow: meterWorkingWindow(tc.model, tc.configured)}
			h.Publish(event)
			run := h.Snapshot().Run
			if run.ContextWindow != tc.model || run.WorkingWindow != tc.window {
				t.Fatalf("event fold: %+v, want L=%d W=%d", run, tc.model, tc.window)
			}
			for _, value := range []any{event, run} {
				data, err := json.Marshal(value)
				if err != nil {
					t.Fatal(err)
				}
				var fields map[string]json.RawMessage
				if err := json.Unmarshal(data, &fields); err != nil {
					t.Fatal(err)
				}
				for field, want := range map[string]int{"context_window": tc.model, "working_window": tc.window} {
					raw, present := fields[field]
					if present != (tc.model > 0) {
						t.Errorf("%T %s presence=%t, want %t: %s", value, field, present, tc.model > 0, data)
					}
					if present {
						var got int
						if err := json.Unmarshal(raw, &got); err != nil || got != want {
							t.Errorf("%T %s=%s (%v), want %d", value, field, raw, err, want)
						}
					}
				}
			}
		})
	}
}

// Exercise the real publisher without opening an HTTP listener. Clearing uses
// C_auto even when compaction is manual or has an explicit threshold.
func TestModelCommitPublishesWorkingWindowAndKeepsPanelInSync(t *testing.T) {
	for _, compactSpec := range []string{"off", "auto", "auto:1"} {
		t.Run(compactSpec, func(t *testing.T) {
			client := &scriptedClient{model: "fixture"}
			s := &Session{
				mgr: &Manager{cfg: Config{ContextEdit: "auto", Compact: compactSpec,
					NewClient: func(config.Resolved, func(llm.RetryInfo)) llm.Client { return client }}},
				agent: agent.New(agent.Config{Client: client, Registry: tools.NewRegistry()}),
				hub:   NewHub(),
			}
			for _, tc := range []struct {
				model, configured, meter int
				clear                    int64
			}{
				{1_048_576, 0, 1_048_576, 851_968},
				{1_048_576, 272_000, 272_000, 136_000},
				{0, 64_000, 0, 32_000},
				{0, 0, 0, 100_000},
				{64_000, 128_000, 64_000, 32_000},
			} {
				mark := s.hub.Seq()
				cfg := config.Resolved{Model: "fixture", Provider: "fixture", ContextWindow: tc.model, WorkingWindow: tc.configured}
				s.mu.Lock()
				err := s.applyModelLocked(cfg)
				s.mu.Unlock()
				if err != nil {
					t.Fatal(err)
				}
				events, _, cancel := s.hub.Subscribe(mark)
				cancel()
				if len(events) != 1 || events[0].Type != EvModelChanged {
					t.Fatalf("commit events: %+v", events)
				}
				e := events[0]
				run := s.hub.Snapshot().Run
				if e.ContextWindow != tc.model || e.WorkingWindow != tc.meter || run.ContextWindow != tc.model || run.WorkingWindow != tc.meter || e.ClearTrigger == nil || *e.ClearTrigger != tc.clear {
					t.Fatalf("L=%d configured=%d: event=%+v run=%+v, want meter=%d clear=%d", tc.model, tc.configured, e, run, tc.meter, tc.clear)
				}
				panel, err := s.ContextUsage()
				if err != nil || panel.WorkingWindow != int64(agent.WorkingWindow(tc.model, tc.configured)) || panel.ClearAt != tc.clear {
					t.Fatalf("L=%d configured=%d: panel=%+v (%v)", tc.model, tc.configured, panel, err)
				}
			}
		})
	}
}
