package agent

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/session"
)

// longSession is the conversation the repository keeps for replays
// (cmd/context-replay/testdata): three runs, 37 model calls.
func longSession(t *testing.T) []llm.Message {
	t.Helper()
	f, err := os.Open("../cmd/context-replay/testdata/long-session.jsonl")
	if err != nil {
		t.Skipf("the replay fixture is not here: %v", err)
	}
	defer f.Close()
	type node struct {
		parent string
		rec    session.Record
	}
	nodes, last := map[string]node{}, ""
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64<<10), 64<<20)
	for sc.Scan() {
		var r session.Record
		if json.Unmarshal(sc.Bytes(), &r) != nil || r.ID == "" {
			continue
		}
		nodes[r.ID], last = node{parent: r.ParentID, rec: r}, r.ID
	}
	var chain []session.Record
	for id := last; id != ""; {
		n, ok := nodes[id]
		if !ok {
			break
		}
		chain, id = append(chain, n.rec), n.parent
	}
	var msgs []llm.Message
	for i := len(chain) - 1; i >= 0; i-- {
		if r := chain[i]; r.Type == "message" && r.Message != nil {
			msgs = append(msgs, *r.Message)
		}
	}
	if len(msgs) == 0 {
		t.Fatal("the replay fixture holds no messages")
	}
	return msgs
}

// oneLongRun strings the tool exchanges of msgs — each a model call that asked
// for tools, and the results it got — into a single run of calls model calls:
// one opening request, the exchanges over and over with ids of their own, and
// a closing answer. It is what a run would look like that did the same kind
// of work for much longer without the person saying anything.
func oneLongRun(msgs []llm.Message, calls int) []llm.Message {
	type exchange struct{ call, results llm.Message }
	var exchanges []exchange
	for i := 0; i+1 < len(msgs); i++ {
		if msgs[i].Role == llm.RoleAssistant && len(msgs[i].ToolCalls()) > 0 && msgs[i+1].Role == llm.RoleUser {
			exchanges = append(exchanges, exchange{msgs[i], msgs[i+1]})
		}
	}
	out := []llm.Message{llm.UserText("keep going until it is all done")}
	for n := 0; n < calls-1; n++ {
		e := exchanges[n%len(exchanges)]
		suffix := fmt.Sprintf("-r%d", n)
		call := llm.Message{Role: llm.RoleAssistant}
		for _, b := range e.call.Content {
			if b.Type == llm.BlockToolUse {
				b.ID += suffix
			}
			call.Content = append(call.Content, b)
		}
		results := llm.Message{Role: llm.RoleUser}
		for _, b := range e.results.Content {
			if b.Type != llm.BlockToolResult {
				continue // what a person said in between is not part of this run
			}
			b.ToolUseID += suffix
			if b.ResultID != "" {
				b.ResultID += suffix
			}
			results.Content = append(results.Content, b)
		}
		out = append(out, call, results)
	}
	return append(out, llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{{Type: llm.BlockText, Text: "all done"}}})
}

// The measurement behind the decision on compacting inside a run
// (docs/auto-compact.md, section 8): with clearing as it is, how large does a
// single run of 300 model calls get, and does it reach the compaction
// threshold before it ends — the only case compaction between runs cannot
// help? The run is built from the tool exchanges of a real conversation, so
// what each call leaves behind once its result is cleared is what real calls
// leave.
//
// The figures are logged for the document; what is asserted is the part the
// decision rests on, loosely enough that a change to clearing or to the budget
// that keeps the answer does not have to come and edit this test.
func TestALongRunUnderClearingAlone(t *testing.T) {
	const calls, fixed = 300, 13_600
	run := oneLongRun(longSession(t), calls)
	replay := func(w int64, clearing bool) ReplayResult {
		compact, err := ParseCompactSpec("auto", 1_048_576, int(w))
		if err != nil {
			t.Fatal(err)
		}
		cfg := ReplayConfig{
			FixedTokens: fixed, Window: 1 << 40, CompactThreshold: compact.Threshold,
			Budget: ToolOutputBudgetConfig{ContextWindow: 200_000, MaxOutputTokens: 16_384},
		}
		if clearing {
			cfg.ContextEdit, err = ParseContextEdit("auto", 1_048_576, int(w))
			if err != nil {
				t.Fatal(err)
			}
		}
		return Replay(run, cfg)
	}
	crossing := func(r ReplayResult, threshold int64) int {
		for _, req := range r.Requests {
			if req.TriggerTokens >= threshold {
				return req.N
			}
		}
		return 0
	}
	at := func(r ReplayResult, n int) int64 { return r.Requests[n-1].PromptTokens }

	uncleared := replay(200_000, false)
	if len(uncleared.Requests) != calls || uncleared.Runs != 1 {
		t.Fatalf("the synthetic run is %d requests in %d runs, want %d in 1", len(uncleared.Requests), uncleared.Runs, calls)
	}
	t.Logf("without clearing: request 100 = %d, 200 = %d, 300 = %d tokens", at(uncleared, 100), at(uncleared, 200), at(uncleared, 300))

	var rows []string
	results := map[int64]ReplayResult{}
	for _, w := range []int64{128_000, 200_000, 272_000} {
		r := replay(w, true)
		results[w] = r
		compact, _ := ParseCompactSpec("auto", 1_048_576, int(w))
		edit, _ := ParseContextEdit("auto", 1_048_576, int(w))
		threshold := compact.Threshold
		rows = append(rows, fmt.Sprintf("W=%d: clears from %d tokens, compacts at %d | request 100 = %d, 200 = %d, 300 = %d | max %d | clearing passes %d (first at #%d), results cleared %d | first request over the compaction threshold: #%d",
			w, edit.Trigger, threshold, at(r, 100), at(r, 200), at(r, 300), r.MaxPrompt, r.ClearingPasses, r.FirstClearing, r.ClearedResults, crossing(r, threshold)))
	}
	t.Log("\n" + strings.Join(rows, "\n"))

	// What a call leaves behind for good once its result has been cleared:
	// the same run with clearing from the first token, so that everything
	// clearable is cleared as soon as the policy allows. What is left at the
	// end, over the fixed part, is the floor a longer run climbs along.
	floor := Replay(run, ReplayConfig{
		FixedTokens: fixed, Window: 1 << 40, ContextEdit: ContextEditConfig{Trigger: 1},
		Budget: ToolOutputBudgetConfig{ContextWindow: 200_000, MaxOutputTokens: 16_384},
	})
	perCall := float64(at(floor, calls)-fixed) / calls
	t.Logf("cleared as early as the policy allows: request 300 = %d tokens, %.0f a call over the fixed part", at(floor, calls), perCall)

	// The decision rests on these:
	// 1. With clearing, the run stays under the compaction threshold at all
	//    three working windows: compaction between runs is enough.
	for w, r := range results {
		compact, _ := ParseCompactSpec("auto", 1_048_576, int(w))
		threshold := compact.Threshold
		if n := crossing(r, threshold); n != 0 {
			t.Errorf("at W=%d the run reaches the compaction threshold (%d) at request %d; the decision not to compact inside a run assumed it would not", w, threshold, n)
		}
	}
	// 2. Without clearing the same run does cross it, so the run is long
	//    enough for the question to mean something.
	if n := crossing(uncleared, 180_000); n == 0 {
		t.Errorf("even without clearing the run stays under 180,000 tokens (%d at the end): too short to say anything", at(uncleared, calls))
	}
}
