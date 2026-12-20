package web

// Outside content, and what a conversation is asked about after reading it.
//
// A web page, a search result, a page in the browser, an MCP server's answer
// and what curl prints are written by someone other than the person. Each is
// handed to the model marked as data, which asks the model not to take
// orders from it; nothing here assumes the model never will. What this file
// adds is on the other side: once a conversation has read such content, the
// steps by which what it can read could leave the machine are asked about
// first, by rules that do not depend on what the content said.
//
//   - The mark. A conversation that has read outside content says so for the
//     rest of its life: what was read stays in front of the model at the
//     person's next message as much as at the next tool call, so a mark that
//     ended with the run would be stepped over by one more sentence. It is
//     kept in the transcript (session.Meta.ExternalInput), and a transcript
//     from before the mark is read for what it fetched (readOutside), so an
//     idle eviction or a restart changes nothing. A new conversation starts
//     without it.
//   - Addresses. After the mark, web_fetch fetching an address, and the
//     browser sending a page to one (navigate, a new tab, open_pages, those
//     steps in a batch, devtools' Page.navigate: tools.BrowserDestinations),
//     are asked about unless the person gave the address or an earlier
//     result from outside showed it before any call carried it. An address
//     is where a request can carry something out, and an address neither of
//     them wrote is one the model put together. The card can be answered for
//     the host, for the rest of the conversation, and the hosts answered for
//     are one list for both tools.
//   - Code in the page. After the mark, a devtools call that can run code in
//     the page or change it (tools.BrowserDevToolsChangesPage) is asked
//     about: where such code sends what it reads cannot be seen from here.
//     The card can be answered for all such calls, for the rest of the
//     conversation.
//   - Commands in auto mode. After the mark, auto mode judges a command as
//     the default mode does: the read-only list, the saved rules and the
//     grants for this conversation spare the cards they always spare, and a
//     boundary without a network of its own still asks about nothing; every
//     other command asks. One of the account's checks, like the five before
//     it (policy_rules.go), which the account may switch off for an Agent;
//     in auto mode the two rules above are under the same check.
//
// Every card these raise says why it was raised (ExternalAsk).
//
// What it does not do is listed in docs/security.md: a file somebody else
// wrote is not outside content to it, nor is what a script fetched; MCP calls
// are not asked about again; where a page goes when it is clicked, typed into
// or submitted is the page's to say, and what is typed or uploaded into a
// page goes to whoever serves it; and a choice among addresses a page listed
// still says a little to whoever listed them.

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/yosukeno/pogo/addrscan"
	"github.com/yosukeno/pogo/agent"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/session"
	"github.com/yosukeno/pogo/tools"
)

// AutoCheckExternal is the account's check, in auto mode, for what is asked
// about after the conversation read outside content.
const AutoCheckExternal = "external"

// Why a card was raised because of outside content.
const (
	// ExternalAskAddress: web_fetch, or the browser, to an address neither
	// the person nor an earlier outside result gave.
	ExternalAskAddress = "address"
	// ExternalAskCommand: a command auto mode would have run without asking.
	ExternalAskCommand = "command"
	// ExternalAskDevTools: a devtools call that can run code in the page or
	// change it.
	ExternalAskDevTools = "devtools"
)

// ExternalAsk is on a gate_request raised because the conversation has read
// outside content, for the card to say so. Host is the address's host on an
// address card: the card offers not to ask about that host again.
type ExternalAsk struct {
	Kind string `json:"kind"`
	Host string `json:"host,omitempty"`
}

// policyByExternal is the By of the policy_changed event that reports the
// mark being set.
const policyByExternal = "external"

// outsideSource reports a call whose result is outside content, by naming
// what kind: a tool that reads from outside (externalTool), or a command
// that fetches from another machine (tools.FetchFragments). "" for any other.
func outsideSource(name string, args json.RawMessage) string {
	if name == "bash" {
		var call bashCall
		if json.Unmarshal(args, &call) == nil && len(tools.FetchFragments(call.Command)) > 0 {
			return "command"
		}
		return ""
	}
	if externalTool(name) {
		return name
	}
	return ""
}

// readOutside reports whether a transcript shows the conversation reading
// outside content: a call that is an outside source, with a result that is
// not an error. It is how a conversation from before the mark was kept gets
// its mark, and it reads less than the live rule does (outsideCallEnded marks
// on an error too, since the other party wrote that): a call that was refused
// left an error, and nothing was read.
func readOutside(history []llm.Message) bool {
	calls := map[string]llm.Block{}
	for _, m := range history {
		for _, b := range m.Content {
			switch b.Type {
			case llm.BlockToolUse:
				calls[b.ID] = b
			case llm.BlockToolResult:
				call, ok := calls[b.ToolUseID]
				if ok && !b.IsError && outsideSource(call.Name, call.Input) != "" {
					return true
				}
			}
		}
	}
	return false
}

// outsideShows reports whether a result from outside showed the address —
// written out in full, by the other party — before any call carried it. An
// address a call wrote is the model's own from then on, and whatever shows it
// back afterwards gives nothing: a search that repeats its query, an API that
// echoes its request, a page that shows what was typed into it (a text box
// in the browser's next snapshot). A result from a tool that reads nothing
// from outside (a file, a command's echo) is somewhere the model can write,
// and gives nothing either.
func outsideShows(history []llm.Message, address string) bool {
	if address == "" {
		return false
	}
	calls := map[string]llm.Block{}
	for _, m := range history {
		for _, b := range m.Content {
			switch b.Type {
			case llm.BlockToolUse:
				if writtenIn(b.Input, address) {
					return false
				}
				calls[b.ID] = b
			case llm.BlockToolResult:
				call, ok := calls[b.ToolUseID]
				if ok && strings.Contains(b.Text, address) && outsideSource(call.Name, call.Input) != "" && showsAddress(b.Text, address) {
					return true
				}
			}
		}
	}
	return false
}

// carriedIn reports whether any call in the record carried the address.
func carriedIn(history []llm.Message, address string) bool {
	for _, m := range history {
		for _, b := range m.Content {
			if b.Type == llm.BlockToolUse && writtenIn(b.Input, address) {
				return true
			}
		}
	}
	return false
}

// showsAddress reports whether text has address written out and ending
// there. The letters are compared as they are: an address is where a request
// goes, and two spellings a reader would call the same page (another case,
// an encoded character) are two requests to whoever serves them.
func showsAddress(text, address string) bool {
	for from := 0; from <= len(text); {
		i := strings.Index(text[from:], address)
		if i < 0 {
			return false
		}
		end := from + i + len(address)
		if addressEndsAt(text, end) {
			return true
		}
		from += i + 1
	}
	return false
}

// addressEndsAt reports whether the address that ends at text[end] ends
// there, rather than being the beginning of a longer one. A full stop, a
// comma or a bracket may close the sentence or go on with the address; what
// follows it decides. A fragment is never sent, so "#" ends an address.
func addressEndsAt(text string, end int) bool {
	for _, c := range []byte(text[end:]) {
		switch {
		case c >= '0' && c <= '9', c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z',
			strings.IndexByte("-_~/%=&+@", c) >= 0:
			return false
		case strings.IndexByte(".,;:!?'*()[]$", c) >= 0:
			// Punctuation: the next character says which it was.
		default:
			return true
		}
	}
	return true
}

// writtenIn reports whether a call's own arguments carry the address, in any
// string of them, whatever the case.
func writtenIn(input json.RawMessage, address string) bool {
	address = strings.ToLower(address)
	if strings.Contains(strings.ToLower(string(input)), address) {
		return true
	}
	var v any
	if json.Unmarshal(input, &v) != nil {
		return false
	}
	var in func(any) bool
	in = func(v any) bool {
		switch x := v.(type) {
		case string:
			return strings.Contains(strings.ToLower(x), address)
		case []any:
			for _, e := range x {
				if in(e) {
					return true
				}
			}
		case map[string]any:
			for k, e := range x {
				if strings.Contains(strings.ToLower(k), address) || in(e) {
					return true
				}
			}
		}
		return false
	}
	return in(v)
}

// typedAddress reports whether the person wrote the address in one of their
// own messages. Read as addrscan reads what people say: case, a trailing
// slash and http against https do not make two addresses, and naming a page
// names its host. The address has to be one address from end to end: one
// that goes on after what was said (a ";" and more) is not what was said.
func typedAddress(typed []string, address string) bool {
	found := addrscan.Scan(address)
	if len(found) != 1 || found[0].Kind == addrscan.Token {
		return false
	}
	whole := strings.TrimRight(strings.ToLower(address), ".:?#&=@%+~/")
	if found[0].Text != whole {
		return false
	}
	return addrscan.Said(typed...).Has(found[0])
}

// addressSpellings are the ways one request is written: with and without the
// slash that stands for an empty path. Nothing else is folded.
func addressSpellings(address string) []string {
	out := []string{address}
	scheme, rest, ok := strings.Cut(address, "://")
	if !ok || strings.ContainsAny(rest, "?#") {
		return out
	}
	switch host, path, hasPath := strings.Cut(rest, "/"); {
	case !hasPath:
		out = append(out, scheme+"://"+host+"/")
	case path == "":
		out = append(out, scheme+"://"+host)
	}
	return out
}

// addressGiven reports whether an address web_fetch or the browser would go
// to is one the person typed into this conversation, or one an outside
// result showed before any call carried it. The record on disk is what is
// read: it has every message, whatever the model's context has since been
// compacted to, and a turn is in it before the next one is asked for.
//
// The conversation's own calls and its subagents' are two streams with no
// common order between them, so each is held against the other whole: what
// the conversation's own results showed counts unless a subagent's call
// carried the address, and what a subagent's results showed unless one of
// the conversation's own calls did. An address found to be given stays so
// (givenSeen): a result that showed it first did not stop having done so
// when a call carried it afterwards, to go there.
func (s *Session) addressGiven(address string) bool {
	s.mu.Lock()
	var record []llm.Message
	if !s.closing && s.store != nil {
		record = s.store.Messages("")
	}
	s.mu.Unlock()
	typed := followupUserWords(record)
	for _, spelling := range addressSpellings(address) {
		if s.givenBefore(spelling) || typedAddress(typed, spelling) ||
			outsideShows(record, spelling) && !s.subagentsCarried(spelling) ||
			s.subagentsSaw(spelling) && !carriedIn(record, spelling) {
			s.keepGiven(spelling)
			return true
		}
	}
	return false
}

// maxGivenSeen bounds the addresses kept as given. Past it no more are kept,
// and one that was given is judged afresh each time.
const maxGivenSeen = 4096

func (s *Session) givenBefore(address string) bool {
	s.subMu.Lock()
	defer s.subMu.Unlock()
	return s.givenSeen[address]
}

func (s *Session) keepGiven(address string) {
	s.subMu.Lock()
	defer s.subMu.Unlock()
	if s.givenSeen == nil {
		s.givenSeen = map[string]bool{}
	}
	if len(s.givenSeen) < maxGivenSeen {
		s.givenSeen[address] = true
	}
}

// callAllowed hears every call the gate let through (WebGate.OnAllowed). A
// call that is an outside source marks the conversation once its result is
// in (outsideCallEnded): the calls reviewed beside it in the same batch were
// written before anyone read that result. A subagent's call marks it at once
// — its result is in another transcript, and what the subagent goes on to do
// comes back through this conversation's gate. What every call carries is
// kept, whatever the tool, before it runs (subagentsSaw).
func (s *Session) callAllowed(req agent.GateRequest) {
	s.noteCarried(req.Origin != "", req.Args)
	if outsideSource(req.ToolName, req.Args) == "" {
		return
	}
	if req.Origin != "" {
		s.noteOutsideRead()
		// Kept at once: a subagent sent to the background asks while no run
		// of this conversation is going, and no call of its own will end.
		s.keepExternalInput()
		return
	}
	if req.CallID != "" {
		s.outsideCalls.Store(req.CallID, struct{}{})
	}
}

// observeOutside is shown every event of a run as it passes (consume): a call
// of the conversation's own that ended, and what a subagent forwards of its
// own run while it works.
func (s *Session) observeOutside(e agent.Event) {
	switch {
	case e.Kind == agent.EventToolEnd:
		s.outsideCallEnded(e)
	case e.Kind == agent.EventToolPartial && len(e.ToolFrame) > 0:
		s.noteSubagentFrame(e.ToolCallID, e.ToolFrame)
	}
}

// outsideCallEnded is told of every tool call of the conversation's own that
// ended. One the gate passed as an outside source has now been read. The
// browser's failures are left out: the common one is that page operations
// were never opened for the run, and then no page was read.
func (s *Session) outsideCallEnded(e agent.Event) {
	if _, source := s.outsideCalls.LoadAndDelete(e.ToolCallID); source && !(e.IsError && e.ToolName == "browser") {
		s.noteOutsideRead()
	}
	s.keepExternalInput()
}

// noteOutsideRead marks the conversation as having read outside content. The
// first time, the pages are told (the policy's state carries it).
func (s *Session) noteOutsideRead() {
	if s == nil || s.policy == nil || !s.policy.MarkExternal() {
		return
	}
	state := s.policy.State()
	s.hub.Publish(Event{Type: EvPolicyChanged, Policy: &state, By: policyByExternal})
}

// keepExternalInput writes the mark into the transcript, once: as each call
// of the conversation's own ends (consume, where the run's goroutine takes
// the store's lock anyway), and as a subagent's outside call is let through.
// A moment at which the store cannot be written to is tried again at the
// next call that ends; a conversation closed before then is read for what it
// fetched when it loads (readOutside).
func (s *Session) keepExternalInput() {
	if s == nil || s.policy == nil || !s.policy.External() {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.externalKept || s.closing || s.compacting || s.store == nil {
		return
	}
	if err := s.store.AppendMeta(&session.Meta{ExternalInput: true}); err != nil {
		fmt.Fprintf(os.Stderr, "session %s: could not record that the conversation read outside content: %v\n", s.ID, err)
		return
	}
	s.externalKept = true
}

// subagentFrame is what a subagent's tool events carry, of the frames a
// delegated run forwards (tools.frameWorthForwarding).
type subagentFrame struct {
	Type string          `json:"type"`
	ID   string          `json:"call_id"`
	Name string          `json:"name"`
	Args json.RawMessage `json:"args"`
	Text string          `json:"text"`
}

// subagentOutside is one result a subagent got from outside: what it read,
// the arguments of the call that read it, and when it came (outsideClock).
type subagentOutside struct {
	args json.RawMessage
	text string
	at   int
}

// maxSubagentOutside bounds what is kept of subagents' outside results. They
// are kept so that a subagent following a link from a page it read is not
// asked about; past the bound the oldest go, and such a link is asked about.
const maxSubagentOutside = 256

// noteSubagentFrame keeps the outside results of the conversation's
// subagents. Their transcripts are their own, so the frames they forward are
// where this conversation sees what they read. call is the subagent call the
// frame came through, which keeps two subagents' call ids apart.
func (s *Session) noteSubagentFrame(call string, frame json.RawMessage) {
	if len(frame) == 0 {
		return
	}
	var f subagentFrame
	if json.Unmarshal(frame, &f) != nil || f.ID == "" {
		return
	}
	key := call + ":" + f.ID
	switch f.Type {
	case "tool_start":
		if outsideSource(f.Name, f.Args) == "" {
			return
		}
		s.subMu.Lock()
		if s.subStarted == nil {
			s.subStarted = map[string]json.RawMessage{}
		}
		s.subStarted[key] = f.Args
		s.subMu.Unlock()
	case "tool_end":
		s.subMu.Lock()
		args, ok := s.subStarted[key]
		if ok {
			delete(s.subStarted, key)
			s.outsideClock++
			s.subOutside = append(s.subOutside, subagentOutside{args: args, text: f.Text, at: s.outsideClock})
			if over := len(s.subOutside) - maxSubagentOutside; over > 0 {
				s.subOutside = append([]subagentOutside(nil), s.subOutside[over:]...)
			}
		}
		s.subMu.Unlock()
	}
}

// subagentsSaw is outsideShows over what the conversation's subagents read:
// a result of theirs from outside that showed the address before any call
// carried it, theirs or the conversation's own. Calls are heard as the gate
// lets them through (callAllowed), before they run, and subagents' results
// as they end, so all of it is in one order (outsideClock). The
// conversation's own calls are kept here too because a batch's calls are in
// its record only once the whole batch is done: a page it typed into, which
// a subagent then reads, is read back before the typing is on disk.
func (s *Session) subagentsSaw(address string) bool {
	s.subMu.Lock()
	defer s.subMu.Unlock()
	subAt, subCarried := s.subWrote.first(address)
	ownAt, ownCarried := s.ownWrote.first(address)
	for _, r := range s.subOutside {
		if subCarried && subAt < r.at || ownCarried && ownAt < r.at {
			return false
		}
		if showsAddress(r.text, address) && !writtenIn(r.args, address) {
			return true
		}
	}
	return false
}

// subagentsCarried reports whether a call of the conversation's subagents
// carried the address.
func (s *Session) subagentsCarried(address string) bool {
	s.subMu.Lock()
	defer s.subMu.Unlock()
	_, carried := s.subWrote.first(address)
	return carried
}

// noteCarried keeps what a call carries that an address can be part of, as
// the gate lets the call through: a subagent's, or the conversation's own.
func (s *Session) noteCarried(subagent bool, args json.RawMessage) {
	s.subMu.Lock()
	defer s.subMu.Unlock()
	s.outsideClock++
	if subagent {
		s.subWrote.add(args, s.outsideClock)
	} else {
		s.ownWrote.add(args, s.outsideClock)
	}
}

// carriedLog is what calls carried that an address can be part of
// (carriedRuns), each with when it was first carried. It is bounded: once
// full it keeps nothing more, and is read as having carried every address
// from the start — for subagents' calls, so that no subagent's sighting
// counts, nor one of the conversation's own that a subagent may have
// written; for the conversation's own, so that no subagent's sighting does.
type carriedLog struct {
	at   map[string]int
	size int
	full bool
}

// Bounds of a carriedLog: how many stretches, and their bytes.
const (
	maxCarried      = 4096
	maxCarriedBytes = 1 << 20
)

func (l *carriedLog) add(args json.RawMessage, at int) {
	if l.full {
		return
	}
	for _, run := range carriedRuns(args) {
		if _, ok := l.at[run]; ok {
			continue
		}
		if len(l.at) >= maxCarried || l.size+len(run) > maxCarriedBytes {
			l.at, l.size, l.full = nil, 0, true
			return
		}
		if l.at == nil {
			l.at = map[string]int{}
		}
		l.at[run] = at
		l.size += len(run)
	}
}

// first reports when the address was first carried, and whether it was.
func (l *carriedLog) first(address string) (at int, carried bool) {
	if l.full {
		return 0, true
	}
	address = strings.ToLower(address)
	for run, when := range l.at {
		if strings.Contains(run, address) && (!carried || when < at) {
			at, carried = when, true
		}
	}
	return at, carried
}

// carriedRuns are the stretches of a call's arguments that an address can be
// part of: each string in them, keys too, in lower case and cut at ASCII
// blanks, where "://" is; arguments that are not JSON are read as the text
// they are. An address has no blank in it, so a call carries it, as
// writtenIn reads arguments, when one of these holds it.
func carriedRuns(args json.RawMessage) []string {
	var texts []string
	var v any
	if json.Unmarshal(args, &v) != nil {
		texts = []string{string(args)}
	}
	var walk func(any)
	walk = func(v any) {
		switch x := v.(type) {
		case string:
			texts = append(texts, x)
		case []any:
			for _, e := range x {
				walk(e)
			}
		case map[string]any:
			for k, e := range x {
				texts = append(texts, k)
				walk(e)
			}
		}
	}
	walk(v)
	var runs []string
	for _, text := range texts {
		for _, run := range strings.FieldsFunc(strings.ToLower(text), asciiBlank) {
			if strings.Contains(run, "://") {
				runs = append(runs, run)
			}
		}
	}
	return runs
}

func asciiBlank(r rune) bool {
	return r == ' ' || r == '\t' || r == '\n' || r == '\r' || r == '\f' || r == '\v'
}
