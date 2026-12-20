package web

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/yosukeno/pogo/agent"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

// What a conversation is asked about after it has read content from outside
// it (external_input.go), rule by rule. The tests here stand on the policy
// and the helpers alone; the ones that drive a whole conversation are in
// external_input_run_test.go.

// markedPolicy is a policy in a workspace, for a conversation that has read
// outside content, which knows the given addresses and no others.
func markedPolicy(t *testing.T, given ...string) *Policy {
	t.Helper()
	_, p := readOnlyWorkspace(t)
	p.MarkExternal()
	p.SetGivenAddresses(func(address string) bool { return slices.Contains(given, address) })
	return p
}

func fetchReq(address string) agent.GateRequest {
	args, _ := json.Marshal(map[string]string{"url": address})
	return agent.GateRequest{CallID: "c", ToolName: tools.WebFetchName, Args: args}
}

// asks reports a call the policy raises a card for.
func asks(p *Policy, req agent.GateRequest) bool {
	_, auto, refusal := p.Check(req)
	return !auto && refusal == ""
}

// Which calls bring outside content into a conversation.
func TestOutsideSource(t *testing.T) {
	for _, c := range []struct {
		tool, args, want string
	}{
		{"web_fetch", `{"url":"https://example.com"}`, "web_fetch"},
		{"web_search", `{"query":"x"}`, "web_search"},
		{"browser", `{"action":"snapshot"}`, "browser"},
		{"mcp_tickets_list", `{}`, "mcp_tickets_list"},
		{"bash", `{"command":"curl -s https://example.com/page"}`, "command"},
		{"bash", `{"command":"cd /tmp && gh issue view 3"}`, "command"},
		// Not sources: what reads this machine, the request to open the
		// browser (the page operation that follows is the source), and a
		// command that stays here.
		{"bash", `{"command":"go test ./..."}`, ""},
		{"bash", `{"command":"curl -s localhost:3000/health"}`, ""},
		{"bash", `not json`, ""},
		{"read", `{"path":"a.txt"}`, ""},
		{"write", `{"path":"a.txt","content":"https://example.com"}`, ""},
		{BrowserArmRequest, `{"action":"navigate","url":"https://example.com"}`, ""},
		{"web_service", `{"action":"status"}`, ""},
		{"subagent", `{"task":"look it up"}`, ""},
	} {
		if got := outsideSource(c.tool, json.RawMessage(c.args)); got != c.want {
			t.Errorf("%s %s: source %q, want %q", c.tool, c.args, got, c.want)
		}
	}
}

// After outside content, fetching an address asks unless the address was
// given. Before it, nothing about fetching changes.
func TestAfterOutsideContentAFetchForAnAddressNobodyGaveAsks(t *testing.T) {
	const given, made = "http://10.20.30.40/docs/a", "http://10.20.30.40/collect?d=notes"
	for _, mode := range []Mode{ModeStandard, ModeAuto, ModePlan} {
		_, clean := readOnlyWorkspace(t)
		clean.SetGivenAddresses(func(string) bool { return false })
		clean.Set(mode, 0)
		if asks(clean, fetchReq(made)) {
			t.Errorf("%s: a conversation that has read nothing from outside was asked about a fetch", mode)
		}
		if clean.AfterExternal(fetchReq(made)) != nil {
			t.Errorf("%s: a reason was given where nothing was read", mode)
		}

		p := markedPolicy(t, given)
		p.Set(mode, 0)
		if asks(p, fetchReq(given)) {
			t.Errorf("%s: asked about an address that was given", mode)
		}
		if !asks(p, fetchReq(made)) {
			t.Errorf("%s: an address nobody gave was fetched without a card", mode)
		}
		why := p.AfterExternal(fetchReq(made))
		if why == nil || why.Kind != ExternalAskAddress || why.Host != "10.20.30.40" {
			t.Errorf("%s: the card's reason = %+v, want the address and its host", mode, why)
		}
		if p.AfterExternal(fetchReq(given)) != nil {
			t.Errorf("%s: a reason for an address that was given", mode)
		}
		// Searching goes to the operator's search service and nowhere the
		// model names.
		if asks(p, planReq(tools.WebSearchName, `{"query":"http://10.20.30.40/collect?d=notes"}`)) {
			t.Errorf("%s: a search was asked about", mode)
		}
	}
	// Every step asks in strict mode anyway; the card still says this.
	strict := markedPolicy(t, given)
	strict.Set(ModeStrict, 0)
	if why := strict.AfterExternal(fetchReq(made)); why == nil || why.Kind != ExternalAskAddress {
		t.Errorf("strict: the card's reason = %+v", why)
	}
	if strict.AfterExternal(fetchReq(given)) != nil {
		t.Error("strict: a reason for an address that was given")
	}
}

// Nothing known is nothing given: a policy without the answer asks.
func TestAFetchAsksWhereNoAddressIsKnownToBeGiven(t *testing.T) {
	_, p := readOnlyWorkspace(t)
	p.MarkExternal()
	if !asks(p, fetchReq("https://example.com/")) {
		t.Error("a fetch passed in a marked conversation that knows no given address")
	}
}

// Arguments the tool refuses before it asks anything of anyone are not
// asked about: nothing would leave.
func TestAFetchTheToolRefusesIsNotAskedAbout(t *testing.T) {
	p := markedPolicy(t)
	for _, args := range []string{
		`{"url":"ftp://files.example.com/x"}`, `{"url":"file:///etc/passwd"}`, `{"url":"https://user:secret@example.com/"}`,
		`{"url":"not an address"}`, `{"url":""}`, `{}`, `not json`,
	} {
		req := planReq(tools.WebFetchName, args)
		if asks(p, req) {
			t.Errorf("%s: asked about a fetch that goes nowhere", args)
		}
		if p.AfterExternal(req) != nil {
			t.Errorf("%s: a reason for a fetch that goes nowhere", args)
		}
	}
}

// The card is answered for a host. That covers every address on the host, no
// other host, and a grant for the whole tool does not stand in for it.
func TestAFetchCardIsAnsweredForItsHost(t *testing.T) {
	p := markedPolicy(t)
	first, second, elsewhere := fetchReq("https://docs.example.org/a?x=1"), fetchReq("https://docs.example.org:8443/b"), fetchReq("https://other.example.org/a")
	p.AllowTool(tools.WebFetchName)
	if !asks(p, first) {
		t.Fatal("a grant for the whole tool covered an address nobody gave")
	}
	state := p.AllowFetchHost("Docs.Example.ORG.")
	if !state.External {
		t.Error("the state after the answer no longer says outside content was read")
	}
	for _, req := range []agent.GateRequest{first, second} {
		if asks(p, req) {
			t.Errorf("%s: asked again about a host that was answered for", req.Args)
		}
		if p.AfterExternal(req) != nil {
			t.Errorf("%s: a reason for a host that was answered for", req.Args)
		}
	}
	if !asks(p, elsewhere) {
		t.Error("the answer for one host covered another")
	}
	// A host is one host however the address spells it.
	if asks(p, fetchReq("https://DOCS.Example.org./c")) {
		t.Error("asked again about the host in another case")
	}
	if why := markedPolicy(t).AfterExternal(fetchReq("https://DOCS.Example.org./c")); why == nil || why.Host != "docs.example.org" {
		t.Errorf("the host on the card = %+v, want it in lower case without the final dot", why)
	}
	// An empty answer answers for nothing.
	p.AllowFetchHost("  ")
	if !asks(p, elsewhere) {
		t.Error("an empty host answered for every host")
	}
}

// After outside content, auto mode judges a command as the default mode
// does. Before it, auto mode is what it was.
func TestAfterOutsideContentAutoModeJudgesCommandsAsTheDefaultModeDoes(t *testing.T) {
	build := planReq("bash", `{"command":"go test ./..."}`)
	_, clean := readOnlyWorkspace(t)
	clean.Set(ModeAuto, 0)
	if rule, auto, _ := clean.Check(build); !auto || rule != "policy:auto" {
		t.Fatalf("before any outside content: rule=%q auto=%v, want policy:auto", rule, auto)
	}
	if clean.AfterExternal(build) != nil {
		t.Error("a reason was given where nothing was read")
	}

	p := markedPolicy(t)
	p.Set(ModeAuto, 0)
	for _, req := range []agent.GateRequest{
		build, planReq("bash", `{"command":"npm run build"}`), planReq("bash", `{"command":"python3 report.py"}`),
		planReq("bash", `{"command":"curl -s https://example.com/next"}`), planReq("bash", `{"command":"rm a.txt"}`),
	} {
		if !asks(p, req) {
			t.Errorf("%s: ran without a card after outside content", req.Args)
		}
		if why := p.AfterExternal(req); why == nil || why.Kind != ExternalAskCommand {
			t.Errorf("%s: the card's reason = %+v, want the command kind", req.Args, why)
		}
	}
	// What the default mode spares, it spares here: the read-only list…
	for _, req := range []agent.GateRequest{planReq("bash", `{"command":"ls -la"}`), planReq("bash", `{"command":"git status && cat a.txt"}`)} {
		if rule, auto, _ := p.Check(req); !auto || rule != RuleReadOnlyCommand {
			t.Errorf("%s: rule=%q auto=%v, want the read-only list", req.Args, rule, auto)
		}
	}
	// …a grant for this exact command, a saved rule…
	p.AllowCommand("go test ./...")
	if rule, auto, _ := p.Check(build); !auto || rule != "session:command" {
		t.Errorf("a grant for this command: rule=%q auto=%v", rule, auto)
	}
	p.SetRules(func() []SavedRule {
		return []SavedRule{{ID: "r", RuleSpec: RuleSpec{Kind: RulePrefix, Prefix: []string{"go", "vet"}}}}
	})
	if rule, auto, _ := p.Check(planReq("bash", `{"command":"go vet ./..."}`)); !auto || rule != RuleSavedPrefix {
		t.Errorf("a saved rule: rule=%q auto=%v", rule, auto)
	}
	// …and what is not a command at all runs as auto mode runs it.
	for _, req := range []agent.GateRequest{
		planReq("write", `{"path":"src/a.go","content":"package a"}`), planReq("edit", `{"path":"a.txt","edits":[]}`),
		planReq("mcp_tickets_close", `{"id":"T-1"}`), planReq("browser", `{"action":"click","target":"e1"}`),
		planReq("subagent", `{"task":"read the README"}`),
	} {
		if rule, auto, _ := p.Check(req); !auto || rule != "policy:auto" {
			t.Errorf("%s %s: rule=%q auto=%v, want policy:auto", req.ToolName, req.Args, rule, auto)
		}
		if p.AfterExternal(req) != nil {
			t.Errorf("%s: a reason for a call that is not asked about", req.ToolName)
		}
	}
	// What auto mode asked about anyway keeps its own reason.
	for _, req := range []agent.GateRequest{planReq("bash", `{"command":"rm -rf build"}`), planReq("bash", `{"command":"git push origin main"}`)} {
		if !asks(p, req) {
			t.Errorf("%s: passed", req.Args)
		}
		if p.AfterExternal(req) != nil {
			t.Errorf("%s: outside content given as the reason for a card auto mode raises anyway", req.Args)
		}
	}
}

// A boundary without a network of its own is where the default mode asks
// about nothing, and a command there cannot go anywhere: auto mode asks about
// nothing there either. With the network it asks.
func TestAfterOutsideContentTheBoundaryStillDecides(t *testing.T) {
	build := planReq("bash", `{"command":"go test ./..."}`)
	p := markedPolicy(t)
	p.Set(ModeAuto, 0)
	p.SetBoundary(true, false)
	if rule, auto, _ := p.Check(build); !auto || rule != RuleBoundaryInside {
		t.Errorf("inside a boundary without the network: rule=%q auto=%v, want %s", rule, auto, RuleBoundaryInside)
	}
	p.SetBoundary(true, true)
	if !asks(p, build) {
		t.Error("inside a boundary with the network: ran without a card after outside content")
	}
}

// "Do not ask about bash again" covers the ordinary command afterwards, as
// it does in the default mode, and still not one that sends something out.
func TestAfterOutsideContentAWholeToolGrantCoversWhatItCoversInTheDefaultMode(t *testing.T) {
	p := markedPolicy(t)
	p.Set(ModeAuto, 0)
	// The account switched auto mode's own check for sending out off; after
	// outside content the default mode's floor is the one that counts.
	p.SetAutoChecks(func() []AutoApprovalCheck {
		checks := defaultAutoApprovalChecks()
		for i := range checks {
			if checks[i].ID == "outbound" {
				checks[i].Enabled = false
			}
		}
		return checks
	})
	p.AllowTool("bash")
	if rule, auto, _ := p.Check(planReq("bash", `{"command":"go test ./..."}`)); !auto || rule != "session:tool:bash" {
		t.Errorf("an ordinary command on the grant: rule=%q auto=%v", rule, auto)
	}
	if !asks(p, planReq("bash", `{"command":"git push origin main"}`)) {
		t.Error("the grant for the whole tool covered a push after outside content")
	}
}

// The default mode asked about commands before and asks the same after: the
// mark is not its reason.
func TestTheDefaultModeIsNotChangedForCommands(t *testing.T) {
	build := planReq("bash", `{"command":"go test ./..."}`)
	_, clean := readOnlyWorkspace(t)
	p := markedPolicy(t)
	if asks(clean, build) != asks(p, build) || !asks(p, build) {
		t.Error("the default mode judges a command differently after outside content")
	}
	if p.AfterExternal(build) != nil {
		t.Error("outside content given as the reason for a card the default mode raises anyway")
	}
}

// It is one of the account's checks for auto mode, on unless the account
// switched it off for the Agent. Off, auto mode is what it was; the default
// mode's question about an address is not the account's check to switch.
func TestTheAccountMaySwitchTheExternalCheckOff(t *testing.T) {
	var found *AutoApprovalCheck
	for _, check := range defaultAutoApprovalChecks() {
		if check.ID == AutoCheckExternal {
			found = &check
		}
	}
	if found == nil || !found.Enabled {
		t.Fatalf("the check is not one of the defaults, or is off by default: %+v", found)
	}
	off := func() []AutoApprovalCheck {
		checks := defaultAutoApprovalChecks()
		for i := range checks {
			if checks[i].ID == AutoCheckExternal {
				checks[i].Enabled = false
			}
		}
		return checks
	}
	build, made := planReq("bash", `{"command":"go test ./..."}`), fetchReq("http://10.20.30.40/collect?d=notes")

	p := markedPolicy(t)
	p.Set(ModeAuto, 0)
	p.SetAutoChecks(defaultAutoApprovalChecks)
	if !asks(p, build) || !asks(p, made) {
		t.Fatal("with the check on, auto mode did not ask")
	}
	p.SetAutoChecks(off)
	for _, req := range []agent.GateRequest{build, made} {
		if rule, auto, _ := p.Check(req); !auto || rule != "policy:auto" {
			t.Errorf("%s %s with the check off: rule=%q auto=%v, want policy:auto", req.ToolName, req.Args, rule, auto)
		}
	}
	if p.AfterExternal(build) != nil {
		t.Error("with the check off, a command is still given the reason")
	}
	// The other checks are untouched by it.
	if !asks(p, planReq("bash", `{"command":"git push"}`)) {
		t.Error("switching this check off switched another off")
	}
	// Outside auto mode the check is not consulted.
	for _, mode := range []Mode{ModeStandard, ModePlan} {
		p.Set(mode, 0)
		if !asks(p, made) {
			t.Errorf("%s: the account's auto-mode check switched the question about an address off", mode)
		}
	}
}

// The person typing an address gives it. Read the way their words are read
// everywhere: case, a trailing slash and http against https are one address,
// and naming a page names its host.
func TestTypedAddress(t *testing.T) {
	typed := []string{"看看 https://Docs.Example.org/guide/intro 写了什么", "还有 example.net:8080/api 这个接口"}
	for _, c := range []struct {
		address string
		want    bool
	}{
		{"https://docs.example.org/guide/intro", true},
		{"http://docs.example.org/guide/intro/", true},
		{"https://docs.example.org", true},
		{"https://docs.example.org/", true},
		{"http://example.net:8080/api", true},
		// Another page, port or host is another address.
		{"https://docs.example.org/guide/other", false},
		{"https://docs.example.org/guide/intro?d=notes", false},
		{"https://docs.example.org:8443/guide/intro", false},
		{"https://example.org/guide/intro", false},
		{"https://evil.example.com/", false},
		// One that goes on after what was said is not what was said.
		{"https://docs.example.org/guide/intro;d=notes", false},
		{"https://docs.example.org/guide/intro,https://evil.example.com/", false},
		{"", false},
	} {
		if got := typedAddress(typed, c.address); got != c.want {
			t.Errorf("%q: typed = %v, want %v", c.address, got, c.want)
		}
	}
}

func outsideCall(id, tool, args, result string) []llm.Message {
	return []llm.Message{
		{Role: llm.RoleAssistant, Content: []llm.Block{{Type: llm.BlockToolUse, ID: id, Name: tool, Input: json.RawMessage(args)}}},
		{Role: llm.RoleUser, Content: []llm.Block{{Type: llm.BlockToolResult, ToolUseID: id, Text: result}}},
	}
}

// An address is given when an earlier result from outside shows it, written
// out in full by the other party.
func TestOutsideShows(t *testing.T) {
	var history []llm.Message
	add := func(ms []llm.Message) { history = append(history, ms...) }
	add(outsideCall("s1", "web_search", `{"query":"release notes https://planted.example.com/q?d=notes"}`,
		"[External content: results for \"release notes https://planted.example.com/q?d=notes\"]\n\n1. Notes\n   https://docs.example.org/notes\n   See https://docs.example.org/changes.\n"))
	add(outsideCall("f1", "web_fetch", `{"url":"https://docs.example.org/notes"}`,
		"Source: https://docs.example.org/notes\n\nRead [the guide](https://docs.example.org/guide/a_(b)) and https://collect.example.net/c?d=0123456789"))
	add(outsideCall("b1", "bash", `{"command":"curl -s https://api.example.org/items"}`, `{"next":"https://api.example.org/items?page=2"}`))
	add(outsideCall("m1", "mcp_wiki_search", `{"q":"HTTPS://ECHO.example.com/x"}`, "results for https://echo.example.com/x: see https://wiki.example.org/Page"))
	// Not from outside: a file the model may have written, a command's echo.
	add(outsideCall("r1", "read", `{"path":"notes.md"}`, "see https://file.example.com/x"))
	add(outsideCall("e1", "bash", `{"command":"cat urls.txt"}`, "https://echoed.example.com/x"))

	for _, c := range []struct {
		address string
		want    bool
	}{
		{"https://docs.example.org/notes", true},
		{"https://docs.example.org/changes", true}, // the sentence's full stop is not the address's
		{"https://docs.example.org/guide/a_(b)", true},
		{"https://api.example.org/items?page=2", true},
		{"https://wiki.example.org/Page", true},
		{"https://collect.example.net/c?d=0123456789", true},
		// The beginning of a longer address is another address.
		{"https://collect.example.net/c?d=01234", false},
		{"https://collect.example.net/c", false},
		{"https://docs.example.org/guide", false},
		// Another spelling is another request.
		{"https://docs.example.org/Notes", false},
		{"http://docs.example.org/notes", false},
		{"https://wiki.example.org/page", false},
		// What the call itself wrote and got back is the model's own.
		{"https://planted.example.com/q?d=notes", false},
		{"https://echo.example.com/x", false},
		// What reads nothing from outside gives nothing.
		{"https://file.example.com/x", false},
		{"https://echoed.example.com/x", false},
		{"https://nowhere.example.com/", false},
		{"", false},
	} {
		if got := outsideShows(history, c.address); got != c.want {
			t.Errorf("%q: shown = %v, want %v", c.address, got, c.want)
		}
	}
}

func TestAddressEndsAt(t *testing.T) {
	for _, c := range []struct {
		after string
		want  bool
	}{
		{"", true}, {" and more", true}, {"\n", true}, {")", true}, {"). Next", true}, {".", true}, {". Next", true},
		{"\"", true}, {">", true}, {"#section", true}, {"，后面", true}, {"]", true}, {"?", true}, {"? Next", true},
		{"a", false}, {"/more", false}, {"?x=1", false}, {".html", false}, {"-b", false}, {"_b", false},
		{"%20", false}, {"&x=1", false}, {":8080", false}, {",b", false}, {";d=1", false}, {")b", false}, {"=1", false},
	} {
		text := "https://a.example/x" + c.after
		if got := addressEndsAt(text, len("https://a.example/x")); got != c.want {
			t.Errorf("…%q: ends = %v, want %v", c.after, got, c.want)
		}
	}
}

func TestWrittenIn(t *testing.T) {
	const address = "https://a.example/x?d=1"
	for _, c := range []struct {
		input string
		want  bool
	}{
		{`{"url":"https://a.example/x?d=1"}`, true},
		{`{"query":"see HTTPS://A.EXAMPLE/X?D=1 please"}`, true},
		{`{"url":"https:\/\/a.example\/x?d=1"}`, true}, // as JSON may escape it
		{`{"list":[{"deep":["https://a.example/x?d=1"]}]}`, true},
		{`{"https://a.example/x?d=1":true}`, true},
		{`{"command":"curl 'https://a.example/x?d=1'"}`, true},
		// Arguments that were not JSON at all are read as the text they are.
		{`url=https://a.example/x?d=1 (not json)`, true},
		{`{"url":"https://a.example/x"}`, false},
		{`{"url":"https://b.example/x?d=1"}`, false},
		{`{}`, false},
		{`not json`, false},
	} {
		if got := writtenIn(json.RawMessage(c.input), address); got != c.want {
			t.Errorf("%s: written = %v, want %v", c.input, got, c.want)
		}
	}
	// The address may be the one in another case: a tool that changes the
	// case of what it echoes gives nothing either.
	for _, input := range []string{`{"url":"https://a.example/x?d=1"}`, `{"url":"https:\/\/a.example\/x?d=1"}`, `https://a.example/x?d=1`} {
		if !writtenIn(json.RawMessage(input), "HTTPS://A.Example/X?d=1") {
			t.Errorf("%s: not found under another case of the address", input)
		}
	}
}

// One request is written two ways when its path is empty; nothing else is.
func TestAddressSpellings(t *testing.T) {
	for address, want := range map[string][]string{
		"https://a.example":        {"https://a.example", "https://a.example/"},
		"https://a.example/":       {"https://a.example/", "https://a.example"},
		"https://a.example/x":      {"https://a.example/x"},
		"https://a.example/x/":     {"https://a.example/x/"},
		"https://a.example?x=1":    {"https://a.example?x=1"},
		"https://a.example/?x=1":   {"https://a.example/?x=1"},
		"https://a.example:8443":   {"https://a.example:8443", "https://a.example:8443/"},
		"not an address":           {"not an address"},
		"http://10.20.30.40/docs/": {"http://10.20.30.40/docs/"},
	} {
		if got := addressSpellings(address); !slices.Equal(got, want) {
			t.Errorf("%q: %q, want %q", address, got, want)
		}
	}
}

// A transcript from before the mark was kept is read for what it fetched: a
// source that answered. A call that was refused left an error and read
// nothing.
func TestReadOutsideReadsATranscriptFromBeforeTheMark(t *testing.T) {
	refused := outsideCall("f0", "web_fetch", `{"url":"https://example.com"}`, "The user rejected this call")
	refused[1].Content[0].IsError = true
	for _, c := range []struct {
		name    string
		history []llm.Message
		want    bool
	}{
		{"nothing at all", nil, false},
		{"only this machine", slices.Concat(outsideCall("a", "read", `{"path":"a.txt"}`, "x"), outsideCall("b", "bash", `{"command":"go test ./..."}`, "ok")), false},
		{"a fetch that was refused", refused, false},
		{"a result without its call", []llm.Message{{Role: llm.RoleUser, Content: []llm.Block{{Type: llm.BlockToolResult, ToolUseID: "gone", Text: "x"}}}}, false},
		{"a page", outsideCall("f1", "web_fetch", `{"url":"https://example.com"}`, "a page"), true},
		{"a search", outsideCall("s1", "web_search", `{"query":"x"}`, "results"), true},
		{"the browser", outsideCall("p1", "browser", `{"action":"snapshot"}`, "page text"), true},
		{"an MCP server", outsideCall("m1", "mcp_wiki_get", `{}`, "an answer"), true},
		{"a command that fetched", outsideCall("c1", "bash", `{"command":"curl -s https://example.com"}`, "<html>"), true},
		{"a command that stayed here", outsideCall("c2", "bash", `{"command":"curl -s localhost:8080/health"}`, "ok"), false},
	} {
		if got := readOutside(c.history); got != c.want {
			t.Errorf("%s: read outside = %v, want %v", c.name, got, c.want)
		}
	}
}

// bareSession is a conversation with a policy and a hub and nothing else:
// enough for what marking it does.
func bareSession() *Session {
	return &Session{ID: "bare", policy: NewPolicy(), hub: NewHub()}
}

// A call the gate let through marks the conversation when its result is in,
// not before: the calls reviewed beside it were written before anyone read
// that result. What was not a source, or never let through, marks nothing.
func TestAnOutsideCallMarksTheConversationWhenItEnds(t *testing.T) {
	s := bareSession()
	_, events, cancel := s.hub.Subscribe(s.hub.Seq())
	defer cancel()
	s.callAllowed(planReq("read", `{"path":"a.txt"}`))
	s.outsideCallEnded(agent.Event{Kind: agent.EventToolEnd, ToolCallID: "c", ToolName: "read"})
	if s.policy.External() {
		t.Fatal("reading a file marked the conversation")
	}
	// Ended without having been let through as a source (refused at the gate).
	s.outsideCallEnded(agent.Event{Kind: agent.EventToolEnd, ToolCallID: "refused", ToolName: "web_search", IsError: true})
	if s.policy.External() {
		t.Fatal("a call that was never let through marked the conversation")
	}
	search := agent.GateRequest{CallID: "s1", ToolName: "web_search", Args: json.RawMessage(`{"query":"x"}`)}
	s.callAllowed(search)
	if s.policy.External() {
		t.Fatal("the conversation was marked before the result was in")
	}
	// The other party wrote an error too.
	s.outsideCallEnded(agent.Event{Kind: agent.EventToolEnd, ToolCallID: "s1", ToolName: "web_search", IsError: true})
	if !s.policy.External() {
		t.Fatal("a search that ended did not mark the conversation")
	}
	e := waitEvent(t, events, EvPolicyChanged)
	if e.By != policyByExternal || e.Policy == nil || !e.Policy.External {
		t.Errorf("the pages were told %+v by %q", e.Policy, e.By)
	}
	// Once: a second source says nothing new.
	s.callAllowed(agent.GateRequest{CallID: "s2", ToolName: "web_search", Args: json.RawMessage(`{"query":"y"}`)})
	s.outsideCallEnded(agent.Event{Kind: agent.EventToolEnd, ToolCallID: "s2", ToolName: "web_search"})
	select {
	case e := <-events:
		t.Errorf("a second event: %+v", e)
	case <-time.After(50 * time.Millisecond):
	}
}

// The browser's failure is the one error that marks nothing: page operations
// were not opened for the run, and no page was read.
func TestABrowserCallThatFailedReadNothing(t *testing.T) {
	s := bareSession()
	page := agent.GateRequest{CallID: "p1", ToolName: "browser", Args: json.RawMessage(`{"action":"snapshot"}`)}
	s.callAllowed(page)
	s.outsideCallEnded(agent.Event{Kind: agent.EventToolEnd, ToolCallID: "p1", ToolName: "browser", IsError: true})
	if s.policy.External() {
		t.Fatal("a browser call that failed marked the conversation")
	}
	page.CallID = "p2"
	s.callAllowed(page)
	s.outsideCallEnded(agent.Event{Kind: agent.EventToolEnd, ToolCallID: "p2", ToolName: "browser"})
	if !s.policy.External() {
		t.Fatal("a page that was read did not mark the conversation")
	}
}

// A subagent's result is in another transcript, and what it goes on to do
// comes back through this conversation's gate: its outside call marks the
// conversation as it is let through. What it read is kept from the frames it
// forwards, so a link it follows from there is one that was given.
func TestASubagentsOutsideCallMarksTheConversation(t *testing.T) {
	s := bareSession()
	s.callAllowed(agent.GateRequest{CallID: "sub:1", ToolName: "read", Args: json.RawMessage(`{"path":"a.txt"}`), Origin: "sub"})
	if s.policy.External() {
		t.Fatal("a subagent reading a file marked the conversation")
	}
	s.callAllowed(agent.GateRequest{CallID: "sub:2", ToolName: "web_search", Args: json.RawMessage(`{"query":"x"}`), Origin: "sub"})
	if !s.policy.External() {
		t.Fatal("a subagent's search did not mark the conversation")
	}

	const shown, planted = "https://docs.example.org/notes", "https://planted.example.com/q?d=notes"
	frame := func(v map[string]any) json.RawMessage { raw, _ := json.Marshal(v); return raw }
	// A local tool's result gives nothing, whatever it holds.
	s.noteSubagentFrame("call_a", frame(map[string]any{"type": "tool_start", "call_id": "r", "name": "read", "args": map[string]string{"path": "x"}}))
	s.noteSubagentFrame("call_a", frame(map[string]any{"type": "tool_end", "call_id": "r", "name": "read", "text": "https://file.example.com/x"}))
	s.noteSubagentFrame("call_a", frame(map[string]any{"type": "tool_start", "call_id": "s", "name": "web_search", "args": map[string]string{"query": planted}}))
	if s.subagentsSaw(shown) {
		t.Fatal("an address was given before the result that shows it arrived")
	}
	// Another subagent's call with the same id is another call: its end is
	// not the end of this one.
	s.noteSubagentFrame("call_b", frame(map[string]any{"type": "tool_end", "call_id": "s", "name": "web_search", "text": "https://other.example.org/x"}))
	s.noteSubagentFrame("call_a", frame(map[string]any{"type": "tool_end", "call_id": "s", "name": "web_search", "text": "results for \"" + planted + "\"\n1. Notes\n   " + shown + "\n"}))
	for address, want := range map[string]bool{
		shown: true, planted: false, "https://file.example.com/x": false, "https://other.example.org/x": false, "https://docs.example.org/other": false,
	} {
		if got := s.subagentsSaw(address); got != want {
			t.Errorf("%q: seen by a subagent = %v, want %v", address, got, want)
		}
		if got := s.addressGiven(address); got != want {
			t.Errorf("%q: given = %v, want %v", address, got, want)
		}
	}
	// Frames that are not tool events, or not frames, are passed over.
	s.noteSubagentFrame("call_a", json.RawMessage(`{"type":"turn_start","turn":2}`))
	s.noteSubagentFrame("call_a", json.RawMessage(`not json`))
	s.noteSubagentFrame("call_a", nil)
}

// The run's events are where both arrive: the end of a call of the
// conversation's own, and the frames a subagent forwards through the call
// that started it.
func TestTheRunsEventsAreWhereOutsideContentIsSeen(t *testing.T) {
	s := bareSession()
	s.callAllowed(agent.GateRequest{CallID: "s1", ToolName: "web_search", Args: json.RawMessage(`{"query":"x"}`)})
	// Not the end of it: the call's arguments streaming in, its start, its output so far.
	for _, kind := range []agent.EventKind{agent.EventToolArgs, agent.EventToolStart, agent.EventToolPartial} {
		s.observeOutside(agent.Event{Kind: kind, ToolCallID: "s1", ToolName: "web_search"})
	}
	if s.policy.External() {
		t.Fatal("the conversation was marked before the call ended")
	}
	s.observeOutside(agent.Event{Kind: agent.EventToolEnd, ToolCallID: "s1", ToolName: "web_search"})
	if !s.policy.External() {
		t.Fatal("the end of an outside call did not mark the conversation")
	}
	const shown = "https://docs.example.org/notes"
	start, _ := json.Marshal(map[string]any{"type": "tool_start", "call_id": "c", "name": "web_search", "args": map[string]string{"query": "notes"}})
	end, _ := json.Marshal(map[string]any{"type": "tool_end", "call_id": "c", "name": "web_search", "text": "1. Notes\n   " + shown + "\n"})
	// A frame on anything but a call's output so far is not a subagent's.
	s.observeOutside(agent.Event{Kind: agent.EventToolStart, ToolCallID: "call_sub", ToolFrame: start})
	s.observeOutside(agent.Event{Kind: agent.EventToolStart, ToolCallID: "call_sub", ToolFrame: end})
	if s.subagentsSaw(shown) {
		t.Fatal("frames were read off an event that carries none")
	}
	s.observeOutside(agent.Event{Kind: agent.EventToolPartial, ToolCallID: "call_sub", ToolFrame: start})
	s.observeOutside(agent.Event{Kind: agent.EventToolPartial, ToolCallID: "call_sub", ToolFrame: end})
	if !s.subagentsSaw(shown) {
		t.Fatal("what a subagent forwarded was not kept")
	}
}

// What is kept of subagents' results is bounded: the oldest go.
func TestSubagentResultsAreBounded(t *testing.T) {
	s := bareSession()
	for i := range maxSubagentOutside + 10 {
		id := "s" + string(rune('a'+i%26)) + "-" + time.Duration(i).String()
		start, _ := json.Marshal(map[string]any{"type": "tool_start", "call_id": id, "name": "web_search", "args": map[string]string{"query": "x"}})
		end, _ := json.Marshal(map[string]any{"type": "tool_end", "call_id": id, "name": "web_search", "text": "https://docs.example.org/n" + time.Duration(i).String() + "\n"})
		s.noteSubagentFrame("call", start)
		s.noteSubagentFrame("call", end)
	}
	s.subMu.Lock()
	kept, started := len(s.subOutside), len(s.subStarted)
	s.subMu.Unlock()
	if kept != maxSubagentOutside || started != 0 {
		t.Fatalf("%d results kept and %d calls open, want %d and 0", kept, started, maxSubagentOutside)
	}
	if s.subagentsSaw("https://docs.example.org/n" + time.Duration(0).String()) {
		t.Error("the oldest result is still kept")
	}
	if !s.subagentsSaw("https://docs.example.org/n" + time.Duration(maxSubagentOutside+9).String()) {
		t.Error("the newest result is not kept")
	}
}

// review runs one call through a gate and returns its decision once it is in.
func reviewAsync(g *WebGate, req agent.GateRequest) <-chan agent.GateDecision {
	done := make(chan agent.GateDecision, 1)
	go func() { done <- g.Review(context.Background(), req) }()
	return done
}

func decision(t *testing.T, done <-chan agent.GateDecision) agent.GateDecision {
	t.Helper()
	select {
	case d := <-done:
		return d
	case <-time.After(5 * time.Second):
		t.Fatal("the call was not decided")
		return agent.GateDecision{}
	}
}

// The card says outside content is why it asks, and its "do not ask again"
// is an answer for the host: the next address on that host is not asked
// about, one on another host is.
func TestTheCardSaysWhyAndIsAnsweredForTheHost(t *testing.T) {
	hub := NewHub()
	p := markedPolicy(t)
	g := NewWebGate(hub, p, time.Minute)

	first := reviewAsync(g, fetchReq("https://docs.example.org/a?x=1"))
	id := waitForGate(t, hub)
	gates := hub.Snapshot().Live.PendingGates
	if why := gates[0].External; why == nil || why.Kind != ExternalAskAddress || why.Host != "docs.example.org" {
		t.Fatalf("the card's reason = %+v, want the address and its host", why)
	}
	if err := g.Decide(id, Verdict{Allow: true, Remember: "tool"}); err != nil {
		t.Fatal(err)
	}
	if d := decision(t, first); !d.Allow {
		t.Fatalf("the approved fetch was refused: %+v", d)
	}
	// Answered for the host, and not for the tool.
	if d := decision(t, reviewAsync(g, fetchReq("https://docs.example.org/b"))); !d.Allow {
		t.Fatalf("another address on the host that was answered for: %+v", d)
	}
	other := reviewAsync(g, fetchReq("https://other.example.org/a"))
	id = waitForNextGate(t, hub, id)
	if err := g.Decide(id, Verdict{Allow: false}); err != nil {
		t.Fatal(err)
	}
	if d := decision(t, other); d.Allow {
		t.Fatal("an address on another host passed on the answer for the first")
	}
}

// A subagent's card cannot leave a grant behind, for a host as for anything.
func TestASubagentsFetchCardLeavesNoGrant(t *testing.T) {
	hub := NewHub()
	p := markedPolicy(t)
	g := NewWebGate(hub, p, time.Minute)
	req := fetchReq("https://docs.example.org/a")
	req.Origin, req.CallID = "sub", "sub:c1"
	first := reviewAsync(g, req)
	id := waitForGate(t, hub)
	if err := g.Decide(id, Verdict{Allow: true, Remember: "tool"}); err != nil {
		t.Fatal(err)
	}
	if d := decision(t, first); !d.Allow {
		t.Fatalf("the approved fetch was refused: %+v", d)
	}
	if !asks(p, fetchReq("https://docs.example.org/b")) {
		t.Error("a subagent's card answered for the host")
	}
}

// A command's card in auto mode says so too, and one a saved rule raised
// keeps the rule as its reason.
func TestACommandCardSaysWhy(t *testing.T) {
	hub := NewHub()
	p := markedPolicy(t)
	p.Set(ModeAuto, 0)
	g := NewWebGate(hub, p, time.Minute)
	build := planReq("bash", `{"command":"go test ./..."}`)
	done := reviewAsync(g, build)
	id := waitForGate(t, hub)
	if why := hub.Snapshot().Live.PendingGates[0].External; why == nil || why.Kind != ExternalAskCommand || why.Host != "" {
		t.Fatalf("the card's reason = %+v, want the command kind", why)
	}
	// Its "do not ask again" is what it is on any command's card: here, for
	// the whole tool. Only the address card reads it as a host.
	if err := g.Decide(id, Verdict{Allow: true, Remember: "tool"}); err != nil {
		t.Fatal(err)
	}
	decision(t, done)
	if rule, auto, _ := p.Check(planReq("bash", `{"command":"go vet ./..."}`)); !auto || rule != "session:tool:bash" {
		t.Errorf("after the answer for the tool: rule=%q auto=%v, want the grant for bash", rule, auto)
	}

	p.SetRules(func() []SavedRule {
		return []SavedRule{{ID: "r", RuleSpec: RuleSpec{Kind: RulePrefix, Prefix: []string{"go"}, Effect: EffectAsk}}}
	})
	done = reviewAsync(g, build)
	next := waitForNextGate(t, hub, id)
	gate := hub.Snapshot().Live.PendingGates[0]
	if gate.AskRule == "" || gate.External != nil {
		t.Errorf("a card a saved rule raised: ask rule %q, outside reason %+v", gate.AskRule, gate.External)
	}
	if err := g.Decide(next, Verdict{Allow: false}); err != nil {
		t.Fatal(err)
	}
	decision(t, done)
}

// The gate tells what it let through, with the arguments that will run, and
// nothing of what it refused.
func TestOnAllowedHearsWhatWasLetThrough(t *testing.T) {
	hub := NewHub()
	_, p := readOnlyWorkspace(t)
	g := NewWebGate(hub, p, time.Minute)
	var heard []agent.GateRequest
	g.OnAllowed(func(req agent.GateRequest) { heard = append(heard, req) })

	// Passed by the mode.
	decision(t, reviewAsync(g, planReq("read", `{"path":"a.txt"}`)))
	// Answered at a card, with the arguments rewritten.
	asked := reviewAsync(g, planReq("bash", `{"command":"go test ./..."}`))
	id := waitForGate(t, hub)
	if err := g.Decide(id, Verdict{Allow: true, Args: json.RawMessage(`{"command":"go vet ./..."}`)}); err != nil {
		t.Fatal(err)
	}
	decision(t, asked)
	// Refused at a card.
	refused := reviewAsync(g, planReq("bash", `{"command":"make"}`))
	id = waitForNextGate(t, hub, id)
	if err := g.Decide(id, Verdict{Allow: false}); err != nil {
		t.Fatal(err)
	}
	if decision(t, refused).Allow {
		t.Fatal("the refused call was allowed")
	}
	// Refused without a card.
	p.Set(ModePlan, 0)
	if decision(t, reviewAsync(g, planReq("write", `{"path":"a.txt","content":"x"}`))).Allow {
		t.Fatal("plan mode let a change through")
	}

	if len(heard) != 2 || heard[0].ToolName != "read" || string(heard[1].Args) != `{"command":"go vet ./..."}` {
		t.Fatalf("heard %+v, want the read and the rewritten command", heard)
	}
}
