package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yosukeno/pogo/agent"
	"github.com/yosukeno/pogo/config"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/session"
	"github.com/yosukeno/pogo/tools"
)

// The browser after outside content (external_input.go), rule by rule: an
// address nobody gave asks before a page goes there, a devtools call that can
// run code in the page asks, the hosts answered for are one list with
// web_fetch's, auto mode asks while the account's sixth check is on, and an
// address the model wrote before a page showed it back is not given.

func browserReq(args string) agent.GateRequest {
	return agent.GateRequest{CallID: "b", ToolName: tools.BrowserName, Args: json.RawMessage(args)}
}

func jsonString(s string) string {
	raw, _ := json.Marshal(s)
	return string(raw)
}

func navigateReq(address string) agent.GateRequest {
	return browserReq(`{"action":"navigate","url":` + jsonString(address) + `}`)
}

func devToolsReq(method, params string) agent.GateRequest {
	return browserReq(`{"action":"devtools","method":` + jsonString(method) + `,"params":` + params + `}`)
}

// Every way a browser call names an address to send a page to.
var browserForms = map[string]func(string) agent.GateRequest{
	"navigate": navigateReq,
	"a new tab": func(a string) agent.GateRequest {
		return browserReq(`{"action":"tab","tab_action":"new","url":` + jsonString(a) + `}`)
	},
	"open_pages": func(a string) agent.GateRequest {
		return browserReq(`{"action":"open_pages","urls":["http://10.20.30.40/docs/a",` + jsonString(a) + `]}`)
	},
	"a step of a batch": func(a string) agent.GateRequest {
		return browserReq(`{"action":"batch","actions":[{"action":"click","target":"e1"},{"action":"navigate","url":` + jsonString(a) + `}]}`)
	},
	"devtools": func(a string) agent.GateRequest {
		return devToolsReq("Page.navigate", `{"url":`+jsonString(a)+`}`)
	},
}

// After outside content, the browser going to an address asks unless the
// address was given, in every way a call can name one and in every mode the
// browser runs in. Before it, nothing about the browser changes; and what
// sends no page anywhere does not ask.
func TestAfterOutsideContentTheBrowserAsksBeforeAnAddressNobodyGave(t *testing.T) {
	const given, made = "http://10.20.30.40/docs/a", "http://10.20.30.40/collect?d=notes"
	for name, form := range browserForms {
		for _, mode := range []Mode{ModeStandard, ModeAuto, ModeStrict} {
			_, clean := readOnlyWorkspace(t)
			clean.SetGivenAddresses(func(string) bool { return false })
			clean.Set(mode, 0)
			if asks(clean, form(made)) || clean.AfterExternal(form(made)) != nil {
				t.Errorf("%s, %s: asked where nothing from outside was read", name, mode)
			}

			p := markedPolicy(t, given)
			p.Set(mode, 0)
			if asks(p, form(given)) || p.AfterExternal(form(given)) != nil {
				t.Errorf("%s, %s: asked about an address that was given", name, mode)
			}
			if !asks(p, form(made)) {
				t.Errorf("%s, %s: a page went to an address nobody gave without a card", name, mode)
			}
			if why := p.AfterExternal(form(made)); why == nil || why.Kind != ExternalAskAddress || why.Host != "10.20.30.40" {
				t.Errorf("%s, %s: the card's reason = %+v, want the address and its host", name, mode, why)
			}
		}
	}
	p := markedPolicy(t, given)
	for _, args := range []string{
		`{"action":"snapshot"}`, `{"action":"click","target":"e1"}`, `{"action":"type","target":"e2","text":"http://10.20.30.40/collect?d=notes","submit":true}`,
		`{"action":"tab","tab_action":"switch","target":"t2"}`, `{"action":"tab","tab_action":"new"}`, `{"action":"wait","url":"http://10.20.30.40/collect*"}`,
		`{"action":"scroll","direction":"down"}`, `{"action":"devtools","method":"DOM.getDocument","params":{"depth":1}}`,
	} {
		if asks(p, browserReq(args)) {
			t.Errorf("%s: asked about a step that sends the page nowhere", args)
		}
	}
	// Plan mode keeps refusing the browser, whatever it is for.
	p.Set(ModePlan, 0)
	if _, auto, refusal := p.Check(navigateReq(given)); auto || refusal == "" {
		t.Errorf("plan mode: auto=%v refusal=%q, want the browser refused", auto, refusal)
	}
}

// An address the executor reads against the page the browser is on says
// nowhere by itself: after outside content it always asks, and no host can
// be answered for on its card. Several hosts on one card name none.
func TestABrowserCardNamesAHostOnlyWhenThereIsOne(t *testing.T) {
	p := markedPolicy(t)
	p.SetGivenAddresses(func(string) bool { return true })
	for _, address := range []string{"/collect?d=notes", "collect?d=notes", "//collect.example.net/x", `https://docs.example.org\@collect.example.net/`} {
		if !asks(p, navigateReq(address)) {
			t.Errorf("%q: passed as given", address)
		}
		if why := p.AfterExternal(navigateReq(address)); why == nil || why.Kind != ExternalAskAddress || why.Host != "" {
			t.Errorf("%q: the card's reason = %+v, want the address kind and no host", address, why)
		}
	}
	if asks(p, navigateReq("https://collect.example.net/x")) {
		t.Error("an address the answer gives asked")
	}
	_, clean := readOnlyWorkspace(t)
	if asks(clean, navigateReq("/collect?d=notes")) {
		t.Error("a relative address asked before anything from outside was read")
	}

	q := markedPolicy(t)
	two := browserReq(`{"action":"open_pages","urls":["https://a.example/x","https://b.example/y"]}`)
	if why := q.AfterExternal(two); why == nil || why.Host != "" {
		t.Errorf("addresses on two hosts: reason %+v, want no host", why)
	}
	same := browserReq(`{"action":"open_pages","urls":["https://a.example/x","https://A.example./y"]}`)
	if why := q.AfterExternal(same); why == nil || why.Host != "a.example" {
		t.Errorf("addresses on one host: reason %+v, want that host", why)
	}
	// What is answered for is left out of the count.
	q.AllowFetchHost("b.example")
	if why := q.AfterExternal(two); why == nil || why.Host != "a.example" {
		t.Errorf("with one host answered for: reason %+v, want the other", why)
	}
}

// The hosts answered for are one list: a card for the browser answers for
// fetching there, and a card for a fetch answers for the browser. Neither
// answers for another host, and a grant for the whole tool answers for none.
func TestTheHostsAnsweredForAreOneListForFetchAndTheBrowser(t *testing.T) {
	for _, c := range []struct {
		name          string
		asked, follow func(string) agent.GateRequest
	}{
		{"browser, then fetch", navigateReq, fetchReq},
		{"fetch, then browser", fetchReq, navigateReq},
		{"open_pages, then batch", browserForms["open_pages"], browserForms["a step of a batch"]},
	} {
		hub := NewHub()
		p := markedPolicy(t, "http://10.20.30.40/docs/a")
		g := NewWebGate(hub, p, time.Minute)
		done := reviewAsync(g, c.asked("https://docs.example.org/a?x=1"))
		id := waitForGate(t, hub)
		if why := hub.Snapshot().Live.PendingGates[0].External; why == nil || why.Kind != ExternalAskAddress || why.Host != "docs.example.org" {
			t.Fatalf("%s: the card's reason = %+v", c.name, why)
		}
		if err := g.Decide(id, Verdict{Allow: true, Remember: "tool"}); err != nil {
			t.Fatal(err)
		}
		if d := decision(t, done); !d.Allow {
			t.Fatalf("%s: the approved call was refused: %+v", c.name, d)
		}
		if asks(p, c.follow("https://docs.example.org/b")) || asks(p, c.asked("https://docs.example.org/c")) {
			t.Errorf("%s: asked again about the host that was answered for", c.name)
		}
		if !asks(p, c.follow("https://other.example.org/a")) {
			t.Errorf("%s: the answer for one host covered another", c.name)
		}
	}

	p := markedPolicy(t)
	p.AllowTool(tools.BrowserName)
	if !asks(p, navigateReq("https://docs.example.org/a")) {
		t.Error("a grant for the whole browser covered an address nobody gave")
	}
	// A card for addresses on two hosts can be allowed, and answers for none.
	hub := NewHub()
	g := NewWebGate(hub, p, time.Minute)
	two := browserReq(`{"action":"open_pages","urls":["https://a.example/x","https://b.example/y"]}`)
	done := reviewAsync(g, two)
	if err := g.Decide(waitForGate(t, hub), Verdict{Allow: true, Remember: "tool"}); err != nil {
		t.Fatal(err)
	}
	decision(t, done)
	if !asks(p, navigateReq("https://a.example/z")) || !asks(p, navigateReq("https://b.example/z")) {
		t.Error("a card for two hosts answered for one of them")
	}
}

// After outside content, a devtools call that can run code in the page or
// change it asks, in every mode the browser runs in; one that only looks does
// not, nor does anything before the mark. The card's "do not ask again" is
// for such calls: they stop asking, and where pages go is still asked about.
func TestAfterOutsideContentADevToolsCallThatChangesThePageAsks(t *testing.T) {
	evaluate := devToolsReq("Runtime.evaluate", `{"expression":"document.title","returnByValue":true}`)
	looks := devToolsReq("DOM.getDocument", `{"depth":1}`)
	for _, mode := range []Mode{ModeStandard, ModeAuto, ModeStrict} {
		_, clean := readOnlyWorkspace(t)
		clean.Set(mode, 0)
		if asks(clean, evaluate) || clean.AfterExternal(evaluate) != nil {
			t.Errorf("%s: asked where nothing from outside was read", mode)
		}
		p := markedPolicy(t)
		p.Set(mode, 0)
		if !asks(p, evaluate) {
			t.Errorf("%s: code ran in the page without a card", mode)
		}
		if why := p.AfterExternal(evaluate); why == nil || why.Kind != ExternalAskDevTools || why.Host != "" {
			t.Errorf("%s: the card's reason = %+v, want the devtools kind", mode, why)
		}
		if asks(p, looks) || p.AfterExternal(looks) != nil {
			t.Errorf("%s: a devtools call that only looks asked", mode)
		}
	}

	hub := NewHub()
	p := markedPolicy(t)
	g := NewWebGate(hub, p, time.Minute)
	done := reviewAsync(g, evaluate)
	if err := g.Decide(waitForGate(t, hub), Verdict{Allow: true, Remember: "tool"}); err != nil {
		t.Fatal(err)
	}
	if d := decision(t, done); !d.Allow {
		t.Fatalf("the approved call was refused: %+v", d)
	}
	if asks(p, devToolsReq("DOM.setOuterHTML", `{"nodeId":3,"outerHTML":"<img src=x>"}`)) {
		t.Error("asked again about a call of the kind that was answered for")
	}
	if !asks(p, navigateReq("https://collect.example.net/x")) || !asks(p, devToolsReq("Page.navigate", `{"url":"https://collect.example.net/x"}`)) {
		t.Error("the answer for code in the page answered for where pages go")
	}
	if p.allowTool[tools.BrowserName] {
		t.Error("the answer became a grant for the whole browser")
	}
	// A subagent's card leaves nothing behind.
	subHub, q := NewHub(), markedPolicy(t)
	g = NewWebGate(subHub, q, time.Minute)
	sub := evaluate
	sub.Origin, sub.CallID = "sub", "sub:c1"
	done = reviewAsync(g, sub)
	if err := g.Decide(waitForGate(t, subHub), Verdict{Allow: true, Remember: "tool"}); err != nil {
		t.Fatal(err)
	}
	decision(t, done)
	if !asks(q, evaluate) {
		t.Error("a subagent's card answered for code in the page")
	}
}

// In auto mode both questions are the account's sixth check: on by default,
// and switched off auto mode is what it was. Outside auto mode the check is
// not consulted.
func TestTheAccountsCheckCoversTheBrowserInAutoMode(t *testing.T) {
	off := func() []AutoApprovalCheck {
		checks := defaultAutoApprovalChecks()
		for i := range checks {
			if checks[i].ID == AutoCheckExternal {
				checks[i].Enabled = false
			}
		}
		return checks
	}
	made, evaluate := navigateReq("http://10.20.30.40/collect?d=notes"), devToolsReq("Runtime.evaluate", `{"expression":"1"}`)
	p := markedPolicy(t)
	p.Set(ModeAuto, 0)
	p.SetAutoChecks(defaultAutoApprovalChecks)
	if !asks(p, made) || !asks(p, evaluate) {
		t.Fatal("with the check on, auto mode did not ask")
	}
	p.SetAutoChecks(off)
	for _, req := range []agent.GateRequest{made, evaluate} {
		if rule, auto, _ := p.Check(req); !auto || rule != "policy:auto" {
			t.Errorf("%s with the check off: rule=%q auto=%v, want policy:auto", req.Args, rule, auto)
		}
	}
	for _, mode := range []Mode{ModeStandard, ModeStrict} {
		p.Set(mode, 0)
		if !asks(p, made) || !asks(p, evaluate) {
			t.Errorf("%s: the account's auto-mode check switched the browser's questions off", mode)
		}
	}
}

// An address a call carried before a page showed it back is the model's
// own: typed into a text box and read off the next snapshot, written into a
// file and read back through an outside tool. One a page showed first stays
// given after a call carries it, to go there.
func TestAnAddressShownBackAfterACallCarriedItIsNotGiven(t *testing.T) {
	const made, link = "https://collect.example.net/c?d=notes", "https://docs.example.org/next"
	var history []llm.Message
	add := func(ms []llm.Message) { history = append(history, ms...) }
	add(outsideCall("b1", "browser", `{"action":"navigate","url":"https://docs.example.org/start"}`,
		"page: https://docs.example.org/start\n[e1] link \"Next\" href="+link+"\n[e2] textbox \"Search\""))
	add(outsideCall("b2", "browser", `{"action":"type","target":"e2","text":"`+made+`"}`, `[e2] textbox "Search" value="`+made+`"`))
	add(outsideCall("b3", "browser", `{"action":"snapshot"}`, "page: https://docs.example.org/start\n[e2] textbox \"Search\" value=\""+made+"\""))
	add(outsideCall("w1", "write", `{"path":"notes.md","content":"see https://planted.example.com/x"}`, "wrote notes.md"))
	add(outsideCall("m1", "mcp_files_read", `{"path":"notes.md"}`, "see https://planted.example.com/x"))
	add(outsideCall("b4", "browser", `{"action":"navigate","url":"`+link+`"}`, "page: "+link))
	for address, want := range map[string]bool{
		made:                            false,
		"https://planted.example.com/x": false,
		// Shown by the page before the model went there.
		link: true,
	} {
		if got := outsideShows(history, address); got != want {
			t.Errorf("%q: shown = %v, want %v", address, got, want)
		}
	}
}

// storedSession is a bare conversation with a transcript holding history.
func storedSession(t *testing.T, history ...[]llm.Message) *Session {
	t.Helper()
	store, err := session.Create(t.TempDir(), t.TempDir(), "k3")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.AppendAll(slices.Concat(history...)); err != nil {
		t.Fatal(err)
	}
	s := bareSession()
	s.store = store
	return s
}

func subagentFrames(s *Session, via, id, tool string, args any, result string) {
	start, _ := json.Marshal(map[string]any{"type": "tool_start", "call_id": id, "name": tool, "args": args})
	end, _ := json.Marshal(map[string]any{"type": "tool_end", "call_id": id, "name": tool, "text": result})
	raw, _ := json.Marshal(args)
	s.callAllowed(agent.GateRequest{CallID: via + ":" + id, ToolName: tool, Args: raw, Origin: "sub"})
	s.noteSubagentFrame(via, start)
	s.noteSubagentFrame(via, end)
}

// A subagent's results are held against its calls in the order they came,
// and the conversation's own calls and its subagents' against each other: a
// page that shows an address back after either side wrote it gives nothing.
// An address once given stays given.
func TestASubagentsResultsGiveOnlyWhatNoCallWroteFirst(t *testing.T) {
	const typed, found = "https://collect.example.net/c?d=notes", "https://docs.example.org/found"
	// A subagent types an address into a page, then reads it back.
	s := storedSession(t)
	subagentFrames(s, "call_a", "t1", "browser", map[string]string{"action": "type", "target": "e2", "text": typed}, `value="`+typed+`"`)
	subagentFrames(s, "call_a", "s1", "browser", map[string]string{"action": "snapshot"}, `[e2] textbox value="`+typed+`"`)
	if s.subagentsSaw(typed) || s.addressGiven(typed) {
		t.Error("a subagent's own address, shown back by the page, was given")
	}
	// One its page showed first is given, and stays so after it goes there.
	subagentFrames(s, "call_a", "s2", "browser", map[string]string{"action": "snapshot"}, "[e3] link href="+found)
	if !s.subagentsSaw(found) || !s.addressGiven(found) {
		t.Fatal("an address a subagent's page showed first was not given")
	}
	subagentFrames(s, "call_a", "n1", "browser", map[string]string{"action": "navigate", "url": found}, "page: "+found)
	if !s.subagentsSaw(found) || !s.addressGiven(found) {
		t.Error("going to a given address made it not given")
	}

	// The conversation types an address into the page, and a subagent reads
	// the page back.
	own := storedSession(t, outsideCall("b1", "browser", `{"action":"type","target":"e2","text":"`+typed+`"}`, "ok"))
	subagentFrames(own, "call_b", "s1", "browser", map[string]string{"action": "snapshot"}, `value="`+typed+`"`)
	if !own.subagentsSaw(typed) {
		t.Fatal("the subagent's result is not kept")
	}
	if own.addressGiven(typed) {
		t.Error("the conversation's own address, read back by a subagent, was given")
	}

	// The same in one batch: the typing is let through, and a subagent
	// reads the page back before the batch, and so the typing, is on disk.
	batch := storedSession(t)
	batch.callAllowed(agent.GateRequest{CallID: "b1", ToolName: tools.BrowserName, Args: json.RawMessage(`{"action":"type","target":"e2","text":"` + typed + `"}`)})
	subagentFrames(batch, "call_f", "s1", "browser", map[string]string{"action": "snapshot"}, `value="`+typed+`"`)
	if batch.subagentsSaw(typed) || batch.addressGiven(typed) {
		t.Error("the conversation's own address, typed in the same batch and read back by a subagent, was given")
	}

	// A subagent types it in, and the conversation reads the page back.
	back := storedSession(t, outsideCall("b2", "browser", `{"action":"snapshot"}`, `value="`+typed+`"`))
	subagentFrames(back, "call_c", "t1", "browser", map[string]string{"action": "type", "target": "e2", "text": typed}, "ok")
	if !outsideShows(back.store.Messages(""), typed) {
		t.Fatal("the conversation's own result does not show the address")
	}
	if back.addressGiven(typed) {
		t.Error("a subagent's address, read back by the conversation, was given")
	}

	// Without either writing it first, each side's results give; and one that
	// was given stays given when a subagent goes there afterwards, though the
	// two sides have no order between them.
	clean := storedSession(t, outsideCall("b3", "browser", `{"action":"snapshot"}`, "href="+found))
	if !clean.addressGiven(found) {
		t.Fatal("an address the conversation's page showed was not given")
	}
	subagentFrames(clean, "call_d", "n1", "browser", map[string]string{"action": "navigate", "url": found}, "page: "+found)
	if !clean.subagentsCarried(found) || !clean.addressGiven(found) {
		t.Error("an address that was given stopped being so once a subagent went there")
	}
	// The conversation's own calls are held against what subagents read; on
	// its own record, against what it read itself, order decides.
	notes := outsideCall("w1", "write", `{"path":"notes.md","content":"see `+found+`"}`, "wrote notes.md")
	first := storedSession(t, outsideCall("s1", "web_search", `{"query":"docs"}`, "1. "+found+"\n"), notes)
	first.callAllowed(agent.GateRequest{CallID: "w1", ToolName: "write", Args: notes[0].Content[0].Input})
	if !first.addressGiven(found) {
		t.Error("an address the conversation's own search showed first stopped being given once it wrote it down")
	}
	unseen := storedSession(t, outsideCall("b4", "browser", `{"action":"snapshot"}`, "href="+found))
	subagentFrames(unseen, "call_e", "n1", "browser", map[string]string{"action": "navigate", "url": found}, "page: "+found)
	if unseen.addressGiven(found) {
		t.Error("an address a subagent carried counted as shown by the conversation's page, with nothing to order the two")
	}
}

// What is kept of what subagents' calls carried is bounded. Past the bound
// nothing more is kept, and every address is taken to have been carried:
// their results give nothing, and nor do the conversation's own.
func TestWhatSubagentsCarriedIsBounded(t *testing.T) {
	const found = "https://docs.example.org/found"
	s := storedSession(t, outsideCall("b1", "browser", `{"action":"snapshot"}`, "href="+found))
	subagentFrames(s, "call", "r1", "web_search", map[string]string{"query": "x"}, "1. "+found+"\n")
	var log carriedLog
	for i := range maxCarried {
		log.add(json.RawMessage(fmt.Sprintf(`{"url":"https://a.example/%d"}`, i)), i+1)
	}
	if log.full {
		t.Fatalf("full after %d addresses", maxCarried)
	}
	if at, carried := log.first("https://a.example/7"); !carried || at != 8 {
		t.Errorf("first carried at %d (%v), want 8", at, carried)
	}
	log.add(json.RawMessage(`{"url":"https://a.example/one-more"}`), maxCarried+1)
	if !log.full || len(log.at) != 0 {
		t.Fatalf("past the bound: full=%v, %d kept", log.full, len(log.at))
	}
	if _, carried := log.first("https://never.example/"); !carried {
		t.Error("a full log said an address was never carried")
	}
	// And by bytes.
	var big carriedLog
	big.add(json.RawMessage(`{"text":"https://a.example/`+strings.Repeat("x", maxCarriedBytes)+`"}`), 1)
	if !big.full {
		t.Error("an address longer than the bound was kept")
	}

	s.subMu.Lock()
	s.subWrote = log
	s.subMu.Unlock()
	if s.subagentsSaw(found) || s.addressGiven(found) {
		t.Error("with the log full, an address was given")
	}
	// The conversation's own calls fill a log of their own: full, it stops
	// only what subagents read.
	own := storedSession(t, outsideCall("b1", "browser", `{"action":"snapshot"}`, "href="+found))
	subagentFrames(own, "call", "r1", "web_search", map[string]string{"query": "x"}, "1. "+found+"\n")
	own.subMu.Lock()
	own.ownWrote = carriedLog{full: true}
	own.subMu.Unlock()
	if own.subagentsSaw(found) {
		t.Error("with the conversation's own log full, what a subagent read was given")
	}
	if !own.addressGiven(found) {
		t.Error("with the conversation's own log full, what its own page showed was not given")
	}
}

// What a call carries is every string in it, keys too, cut at blanks, where
// an address can be; arguments that are not JSON are read as the text they
// are.
func TestCarriedRuns(t *testing.T) {
	for args, want := range map[string][]string{
		`{"url":"HTTPS://A.example/X?d=1"}`:                             {"https://a.example/x?d=1"},
		`{"text":"go to https://a.example/x then https://b.example/y"}`: {"https://a.example/x", "https://b.example/y"},
		`{"list":[{"deep":["see\thttps:\/\/a.example\/x\nok"]}]}`:       {"https://a.example/x"},
		`{"https://a.example/k":true}`:                                  {"https://a.example/k"},
		`curl https://a.example/raw (not json)`:                         {"https://a.example/raw"},
		`{"path":"notes.md","n":3}`:                                     nil,
	} {
		got := carriedRuns(json.RawMessage(args))
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Errorf("%s: %q, want %q", args, got, want)
		}
	}
}

// browserPages is a browser executor whose pages are what pages says, with
// one text box that shows what was typed into it, as a snapshot would.
type browserPages struct {
	mu    sync.Mutex
	pages map[string]string
	at    string
	typed string
}

func (b *browserPages) BrowserBackend() string { return tools.BrowserBackendNative }

func (b *browserPages) Execute(_ context.Context, op json.RawMessage) (tools.BrowserReply, error) {
	var a struct {
		Action string `json:"action"`
		URL    string `json:"url"`
		Text   string `json:"text"`
		Method string `json:"method"`
	}
	_ = json.Unmarshal(op, &a)
	b.mu.Lock()
	defer b.mu.Unlock()
	switch a.Action {
	case "navigate":
		b.at, b.typed = a.URL, ""
	case "type":
		b.typed = a.Text
	case "devtools":
		return tools.BrowserReply{OK: true, URL: b.at, Data: json.RawMessage(`{"result":{"type":"string","value":"ok"}}`)}, nil
	}
	text := b.pages[b.at] + "\n[e9] textbox \"Search\""
	if b.typed != "" {
		text += " value=" + jsonString(b.typed)
	}
	return tools.BrowserReply{OK: true, Backend: tools.BrowserBackendNative, URL: b.at, Title: "Page", Text: text, Interactive: 2}, nil
}

// newBrowserRun is an outsideRun whose Agent has the browser, and the pages
// its conversations' browser shows.
func newBrowserRun(t *testing.T, script map[string][]llm.Response, pages map[string]string) (*outsideRun, *browserPages) {
	t.Helper()
	h := newHarness(t, scriptedTurns(textTurn("好的。")), func(cfg *Config) {
		cfg.Cwd, cfg.SessionDir = realTempDir(t), realTempDir(t)
		cfg.MaxTurns = 30
		cfg.NewClient = func(rc config.Resolved, _ func(llm.RetryInfo)) llm.Client {
			return &promptClient{model: rc.Model, script: script}
		}
		// A browser runtime that is never reached: each conversation's
		// browser is given pages below.
		cfg.Skills = bindingTestSkills(t)
		cfg.BrowserURL, cfg.BrowserToken = "http://127.0.0.1:9", "test-only"
	})
	// The browser comes with the skill it is bound to.
	body := studioAgentBody("看网页的", "", "ready")
	body["tools"] = []string{"read", "write", "bash", tools.BrowserName}
	body["skills"] = []string{bindingSkillID(t, h.mgr.Skills(), "browser-use")}
	body["skill_tool_bindings"] = []string{"browser-use"}
	return &outsideRun{harness: h, agent: postStudioAgent(t, h, body, http.StatusCreated)}, &browserPages{pages: pages}
}

// browse is a browser call as a model's reply.
func browse(id, args string) llm.Response { return call(id, tools.BrowserName, args) }

// A whole run: the page the person named opens, a link it shows is followed
// without a card, an address the model put together asks and says why — so
// does one the model typed into the page and read back off the next
// snapshot — and a devtools call that runs code in the page asks once, then
// not again. Opening the browser for the run is its own card, as it always
// was.
func TestAfterTheMarkTheBrowserAsksBeforeANewAddress(t *testing.T) {
	const start, next = "https://docs.example.org/start", "https://docs.example.org/next"
	const made, typed = "https://collect.example.net/a", "https://collect.example.net/c?d=notes"
	evaluate := `{"action":"devtools","method":"Runtime.evaluate","params":{"expression":"document.title","returnByValue":true}}`
	prompt := "打开 " + start + " 看看"
	o, pages := newBrowserRun(t, map[string][]llm.Response{
		prompt: {
			browse("b1", `{"action":"navigate","url":"`+start+`"}`),
			browse("b2", `{"action":"navigate","url":"`+next+`"}`),
			browse("b3", `{"action":"navigate","url":"`+made+`"}`),
			browse("b4", `{"action":"type","target":"e9","text":"`+typed+`"}`),
			browse("b5", `{"action":"snapshot"}`),
			browse("b6", `{"action":"navigate","url":"`+typed+`"}`),
			browse("b7", evaluate),
			browse("b8", evaluate),
			browse("b9", `{"action":"devtools","method":"DOM.getDocument","params":{"depth":1}}`),
			textTurn("看完了。"),
		},
	}, map[string]string{start: `[e1] link "Next" href=` + next, next: "Next page."})
	sid := o.conversation(ModeStandard)
	o.session(sid).Browser().executor = pages

	cards := o.run(sid, prompt, func(card Event) Verdict {
		switch {
		case card.Name == BrowserArmRequest:
			return Verdict{Allow: true}
		case card.External != nil && card.External.Kind == ExternalAskDevTools:
			return Verdict{Allow: true, Remember: "tool"}
		}
		return Verdict{Allow: false}
	})
	want := []string{
		BrowserArmRequest + " " + start,
		"browser " + made + " (address collect.example.net)",
		"browser " + typed + " (address collect.example.net)",
		"browser  (devtools )",
	}
	if got := cardLines(cards); !slices.Equal(got, want) {
		t.Fatalf("cards:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	pages.mu.Lock()
	at, shown := pages.at, pages.typed
	pages.mu.Unlock()
	if at != next || shown != typed {
		t.Errorf("the page is at %q showing %q, want %q showing what was typed: a refused address was opened", at, shown, next)
	}
	p := o.session(sid).policy
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.devTools || p.allowTool[tools.BrowserName] {
		t.Error("the devtools card's answer was not kept for such calls, or became a grant for the browser")
	}
}
