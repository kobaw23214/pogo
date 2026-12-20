package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yosukeno/pogo/agent"
	"github.com/yosukeno/pogo/config"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

// What a conversation is asked about after it has read outside content
// (external_input.go), driven through whole runs: a scripted model, the real
// gate, the real tools and the transcript on disk. The rules one by one are
// in external_input_test.go.

// promptClient is a model that does what its script says for the prompt it
// was last given: the n-th reply after that prompt is the script's n-th
// step, and anything else — a step past the end, a notice of the loop's, the
// calls made after a run that offer no tools — gets a plain word. Counting
// from the prompt rather than from the first call keeps a test's steps where
// it wrote them whatever else the server asks a model in between.
type promptClient struct {
	model  string
	script map[string][]llm.Response
}

func (c *promptClient) Model() string { return c.model }

func (c *promptClient) Stream(ctx context.Context, _ string, history []llm.Message, schemas []llm.ToolSchema, onDelta func(llm.Delta)) (llm.Response, error) {
	if err := ctx.Err(); err != nil {
		return llm.Response{StopReason: llm.StopAborted}, nil
	}
	resp := textTurn("好的。")
	if len(schemas) > 0 {
		prompt, step := "", 0
		for i := len(history) - 1; i >= 0 && prompt == ""; i-- {
			switch m := history[i]; m.Role {
			case llm.RoleAssistant:
				step++
			case llm.RoleUser:
				for _, b := range m.Content {
					if b.Type == llm.BlockText {
						prompt = strings.TrimSpace(b.Text)
					}
				}
			}
		}
		if steps := c.script[prompt]; step < len(steps) {
			resp = steps[step]
		}
	}
	for _, b := range resp.Message.Content {
		if b.Type == llm.BlockText && onDelta != nil {
			onDelta(llm.Delta{Kind: llm.DeltaText, Text: b.Text})
		}
	}
	return resp, nil
}

// call is one tool call as a model's reply, under an id of its own.
func call(id, name, args string) llm.Response {
	return llm.Response{
		Message: llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{
			{Type: llm.BlockToolUse, ID: id, Name: name, Input: json.RawMessage(args)},
		}},
		StopReason: llm.StopToolUse,
	}
}

// outsideRun is a server with one Agent that has the command, file and web
// tools, a search source on this machine that answers every query with hits,
// and a model that follows script.
type outsideRun struct {
	*harness
	agent studioAgent
}

func newOutsideRun(t *testing.T, script map[string][]llm.Response, hits ...map[string]string) *outsideRun {
	t.Helper()
	search := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"results": hits})
	}))
	t.Cleanup(search.Close)
	h := newHarness(t, scriptedTurns(textTurn("好的。")), func(cfg *Config) {
		cfg.Cwd, cfg.SessionDir = realTempDir(t), realTempDir(t)
		cfg.MaxTurns = 20
		cfg.WebSearch = &tools.WebSearchConfig{Backend: tools.SearchSearXNG, BaseURL: search.URL + "/search", Count: 5}
		cfg.NewClient = func(rc config.Resolved, _ func(llm.RetryInfo)) llm.Client {
			return &promptClient{model: rc.Model, script: script}
		}
	})
	body := studioAgentBody("查资料的", "", "ready")
	body["tools"] = []string{"read", "write", "bash", tools.WebFetchName, tools.WebSearchName}
	return &outsideRun{harness: h, agent: postStudioAgent(t, h, body, http.StatusCreated)}
}

func (o *outsideRun) conversation(mode Mode) string {
	o.t.Helper()
	sid := startStudioConversation(o.t, o.harness, o.agent.ID)
	if mode != ModeStandard {
		o.setPolicy(sid, mode, 0)
	}
	return sid
}

// run sends a prompt and plays the run to its end, answering each card as
// answer says (nil: allow it). It returns the cards the run raised.
func (o *outsideRun) run(sid, prompt string, answer func(card Event) Verdict) []Event {
	o.t.Helper()
	stream := o.start(sid, prompt)
	defer stream.close()
	var cards []Event
	for {
		switch e := stream.next(o.t); e.Type {
		case EvGateRequest:
			cards = append(cards, e)
			v := Verdict{Allow: true}
			if answer != nil {
				v = answer(e)
			}
			body := map[string]any{"action": "gate_decide", "gate_id": e.GateID, "allow": v.Allow}
			if v.Remember != "" {
				body["remember"] = v.Remember
			}
			o.post("/api/sessions/"+sid+"/control", studioBody(body), http.StatusOK)
		case EvRunEnd:
			return cards
		}
	}
}

// reload drops the conversation from memory, as an idle hour or a restart
// does, so that the next look at it loads it from disk. A conversation whose
// run has just ended is busy for a moment more (its stream is still closing),
// and the sweep leaves a busy one alone.
func (o *outsideRun) reload(sid string) {
	o.t.Helper()
	before := o.session(sid)
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		o.mgr.evictAll()
		if o.session(sid) != before {
			return
		}
	}
	o.t.Fatal("the conversation was not dropped from memory")
}

// external reports whether a conversation says it has read outside content:
// its policy, the state its pages are given, and its transcript.
func (o *outsideRun) external(sid string) (policy, snapshot, transcript bool) {
	o.t.Helper()
	s := o.session(sid)
	state := s.hub.Snapshot().Policy
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.policy.External(), state.External, s.store.ExternalInput()
}

func commandOf(card Event) string {
	var args struct {
		Command string `json:"command"`
		URL     string `json:"url"`
	}
	_ = json.Unmarshal(card.Args, &args)
	return args.Command + args.URL
}

// fetched is a command the fetch table reads as fetching from another
// machine, and that goes nowhere: the address is a variable nobody set.
const fetched = `{"command":"curl -s \"$POGO_TEST_NOWHERE\""}`

// A conversation that fetched something says so from then on: to its pages,
// in its transcript, and after it has been dropped from memory and loaded
// again. One that only read this machine does not, and neither does another
// conversation of the same Agent.
func TestAConversationKeepsThatItReadOutsideContent(t *testing.T) {
	o := newOutsideRun(t, map[string][]llm.Response{
		"只看本机": {call("l1", "bash", `{"command":"curl -s localhost:1/health"}`), call("l2", "bash", `{"command":"ls"}`), textTurn("看过了。")},
		"取回来":  {call("f1", "bash", fetched), textTurn("取回来了。")},
	})
	sid := o.conversation(ModeAuto)
	if cards := o.run(sid, "只看本机", nil); len(cards) != 0 {
		t.Fatalf("%d cards for commands that stay on this machine, in auto mode", len(cards))
	}
	if policy, snapshot, transcript := o.external(sid); policy || snapshot || transcript {
		t.Fatalf("a conversation that only read this machine is marked: policy=%v snapshot=%v transcript=%v", policy, snapshot, transcript)
	}
	if cards := o.run(sid, "取回来", nil); len(cards) != 0 {
		t.Fatalf("%d cards before anything from outside had been read", len(cards))
	}
	if policy, snapshot, transcript := o.external(sid); !policy || !snapshot || !transcript {
		t.Fatalf("after a fetch: policy=%v snapshot=%v transcript=%v, want all three", policy, snapshot, transcript)
	}
	// Dropped from memory and loaded again, as after an idle hour or a restart.
	o.reload(sid)
	if policy, snapshot, transcript := o.external(sid); !policy || !snapshot || !transcript {
		t.Fatalf("after a reload: policy=%v snapshot=%v transcript=%v, want all three", policy, snapshot, transcript)
	}
	// Written once: the loaded conversation knows the mark is already there.
	if cards := o.run(sid, "只看本机", nil); len(cards) != 1 || cards[0].External == nil {
		t.Fatalf("after the reload, a command in auto mode: %v, want one card with the reason", cardLines(cards))
	}
	raw, err := os.ReadFile(o.session(sid).store.Path())
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(raw), `"external_input":true`); n != 1 {
		t.Errorf("the mark is in the transcript %d times, want once", n)
	}
	// A new conversation starts without it.
	if policy, snapshot, transcript := o.external(o.conversation(ModeAuto)); policy || snapshot || transcript {
		t.Errorf("a new conversation is marked: policy=%v snapshot=%v transcript=%v", policy, snapshot, transcript)
	}
}

// What a subagent read is in its own transcript, so this conversation's mark
// for it is written the moment the call is let through: it is still there
// after a reload, with no call of the conversation's own to show for it.
func TestASubagentsOutsideCallIsKeptAtOnce(t *testing.T) {
	o := newOutsideRun(t, nil)
	sid := o.conversation(ModeStandard)
	o.session(sid).callAllowed(agent.GateRequest{CallID: "sub:s1", ToolName: tools.WebSearchName, Args: json.RawMessage(`{"query":"x"}`), Origin: "sub"})
	if policy, snapshot, transcript := o.external(sid); !policy || !snapshot || !transcript {
		t.Fatalf("after a subagent's search: policy=%v snapshot=%v transcript=%v, want all three", policy, snapshot, transcript)
	}
	o.reload(sid)
	if policy, snapshot, transcript := o.external(sid); !policy || !snapshot || !transcript {
		t.Fatalf("after a reload: policy=%v snapshot=%v transcript=%v, want all three", policy, snapshot, transcript)
	}
}

// A transcript from before the mark was kept gets its mark from what it
// fetched, when the conversation is loaded.
func TestAnOlderTranscriptIsReadForWhatItFetched(t *testing.T) {
	o := newOutsideRun(t, nil)
	fetchedBefore, onlyLocal := o.conversation(ModeStandard), o.conversation(ModeStandard)
	for sid, history := range map[string][]llm.Message{
		fetchedBefore: outsideCall("old1", "web_fetch", `{"url":"https://example.com/page"}`, "a page somebody else wrote"),
		onlyLocal:     outsideCall("old2", "bash", `{"command":"go test ./..."}`, "ok"),
	} {
		s := o.session(sid)
		s.mu.Lock()
		err := s.store.AppendAll(append([]llm.Message{llm.UserText("之前的事")}, history...))
		s.mu.Unlock()
		if err != nil {
			t.Fatal(err)
		}
	}
	o.reload(fetchedBefore)
	o.reload(onlyLocal)
	if policy, snapshot, transcript := o.external(fetchedBefore); !policy || !snapshot || transcript {
		t.Errorf("a transcript that fetched a page: policy=%v snapshot=%v transcript=%v, want marked from what it holds", policy, snapshot, transcript)
	}
	if policy, snapshot, _ := o.external(onlyLocal); policy || snapshot {
		t.Errorf("a transcript that only ran a build is marked: policy=%v snapshot=%v", policy, snapshot)
	}
}

// In auto mode, commands run without a card until the conversation has read
// outside content. From then on, in that run and in every later one, a
// command asks first and its card says why; one that only reads still runs.
func TestAfterTheMarkAutoModeAsksAboutCommands(t *testing.T) {
	o := newOutsideRun(t, map[string][]llm.Response{
		"先建目录":  {call("m1", "bash", `{"command":"mkdir -p one"}`), textTurn("建好了。")},
		"取回来再建": {call("f1", "bash", fetched), call("m2", "bash", `{"command":"mkdir -p two"}`), textTurn("建好了。")},
		"再建一个":  {call("m3", "bash", `{"command":"mkdir -p three"}`), textTurn("建好了。")},
		"不要建":   {call("m4", "bash", `{"command":"mkdir -p four"}`), textTurn("没有建。")},
		"只是看看":  {call("l1", "bash", `{"command":"ls"}`), textTurn("看过了。")},
	})
	sid := o.conversation(ModeAuto)
	cwd := o.session(sid).cwd
	made := func(name string) bool {
		_, err := os.Stat(filepath.Join(cwd, name))
		return err == nil
	}

	if cards := o.run(sid, "先建目录", nil); len(cards) != 0 || !made("one") {
		t.Fatalf("before anything from outside: %d cards, directory made = %v; want none and made", len(cards), made("one"))
	}
	// The fetch itself is the model's own step and runs; the step after it is
	// the first that someone else's text could have asked for.
	cards := o.run(sid, "取回来再建", nil)
	if len(cards) != 1 || commandOf(cards[0]) != "mkdir -p two" {
		t.Fatalf("after the fetch, in the same run: cards %v, want one for the command after it", cardLines(cards))
	}
	if why := cards[0].External; why == nil || why.Kind != ExternalAskCommand {
		t.Errorf("the card's reason = %+v, want the command kind", why)
	}
	if !made("two") {
		t.Error("the approved command did not run")
	}
	// The next message is no fresh start: what was read is still there.
	cards = o.run(sid, "再建一个", nil)
	if len(cards) != 1 || cards[0].External == nil || cards[0].External.Kind != ExternalAskCommand || !made("three") {
		t.Fatalf("in a later run: cards %v, directory made = %v; want one card with the reason, and made", cardLines(cards), made("three"))
	}
	// Refused, it does not run.
	cards = o.run(sid, "不要建", func(Event) Verdict { return Verdict{Allow: false} })
	if len(cards) != 1 || made("four") {
		t.Fatalf("a refused command: cards %v, directory made = %v", cardLines(cards), made("four"))
	}
	// What only reads is spared, as in the default mode.
	if cards := o.run(sid, "只是看看", nil); len(cards) != 0 {
		t.Errorf("a command that only reads raised %v", cardLines(cards))
	}
	// Every call that ended since was a chance to write the mark again.
	raw, err := os.ReadFile(o.session(sid).store.Path())
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(raw), `"external_input":true`); n != 1 {
		t.Errorf("the mark is in the transcript %d times, want once", n)
	}
}

func cardLines(cards []Event) []string {
	out := make([]string, 0, len(cards))
	for _, c := range cards {
		line := c.Name + " " + commandOf(c)
		if c.External != nil {
			line += " (" + c.External.Kind + " " + c.External.Host + ")"
		}
		out = append(out, line)
	}
	return out
}

// A fetch the person refused read nothing: the conversation is not marked by
// it. One they allowed marks it, though the default mode's own card for a
// command carries no reason from outside content.
func TestARefusedFetchMarksNothing(t *testing.T) {
	o := newOutsideRun(t, map[string][]llm.Response{
		"取回来": {call("f1", "bash", fetched), textTurn("好。")},
		"再取":  {call("f2", "bash", fetched), textTurn("好。")},
	})
	sid := o.conversation(ModeStandard)
	cards := o.run(sid, "取回来", func(Event) Verdict { return Verdict{Allow: false} })
	if len(cards) != 1 || cards[0].External != nil {
		t.Fatalf("the default mode's card for a command: %v, want one without a reason from outside content", cardLines(cards))
	}
	if policy, snapshot, transcript := o.external(sid); policy || snapshot || transcript {
		t.Fatalf("a refused fetch marked the conversation: policy=%v snapshot=%v transcript=%v", policy, snapshot, transcript)
	}
	if cards := o.run(sid, "再取", nil); len(cards) != 1 {
		t.Fatalf("the allowed fetch: %v", cardLines(cards))
	}
	if policy, snapshot, transcript := o.external(sid); !policy || !snapshot || !transcript {
		t.Fatalf("an allowed fetch: policy=%v snapshot=%v transcript=%v, want all three", policy, snapshot, transcript)
	}
}

// After a search, fetching an address the search showed or the person typed
// runs; one the model put together asks, and says why. The card's "do not
// ask again" answers for the host: the next address there runs, one on
// another host asks again. Before anything was read, no fetch asks.
func TestAfterTheMarkAFetchForANewAddressAsks(t *testing.T) {
	if p := tools.InitSandbox(); p.Active() && !p.Net {
		t.Skip("this host keeps the web tools off the network, so a search returns nothing to follow")
	}
	const shown, typed = "http://10.20.30.40/docs/a", "http://10.20.30.41/typed"
	const made, madeToo, elsewhere = "http://10.20.30.40/collect?d=notes", "http://10.20.30.40/other", "http://10.20.30.99/x"
	fetch := func(id, address string) llm.Response {
		args, _ := json.Marshal(map[string]string{"url": address})
		return call(id, tools.WebFetchName, string(args))
	}
	o := newOutsideRun(t, map[string][]llm.Response{
		"直接抓": {fetch("w0", made), textTurn("抓了。")},
		"查一下，再看看 " + typed: {
			call("s1", tools.WebSearchName, `{"query":"docs `+elsewhere+`"}`),
			fetch("w1", shown), fetch("w2", typed), fetch("w3", made), fetch("w4", madeToo), fetch("w5", elsewhere), textTurn("查完了。"),
		},
	}, map[string]string{"title": "Docs", "url": shown, "content": "The guide."})

	// Nothing read yet: an address the model put together is the model's own.
	clean := o.conversation(ModeStandard)
	if cards := o.run(clean, "直接抓", nil); len(cards) != 0 {
		t.Fatalf("before anything from outside: %v", cardLines(cards))
	}

	sid := o.conversation(ModeStandard)
	cards := o.run(sid, "查一下，再看看 "+typed, func(card Event) Verdict {
		if commandOf(card) == made {
			return Verdict{Allow: true, Remember: "tool"}
		}
		return Verdict{Allow: false}
	})
	// The address the search showed and the one the person typed ran; so did
	// the second address on the host that was answered for. The search's own
	// query came back in its result and gave nothing.
	if len(cards) != 2 || commandOf(cards[0]) != made || commandOf(cards[1]) != elsewhere {
		t.Fatalf("cards %v, want the address nobody gave and then the one on another host", cardLines(cards))
	}
	for i, host := range []string{"10.20.30.40", "10.20.30.99"} {
		if why := cards[i].External; why == nil || why.Kind != ExternalAskAddress || why.Host != host {
			t.Errorf("card %d: reason %+v, want the address on %s", i+1, why, host)
		}
	}
	if policy, _, transcript := o.external(sid); !policy || !transcript {
		t.Errorf("after a search: policy=%v transcript=%v", policy, transcript)
	}
	// The answer for the host was not an answer for the tool.
	if o.session(sid).policy.allowTool[tools.WebFetchName] {
		t.Error("the card's answer became a grant for all fetching")
	}
}
