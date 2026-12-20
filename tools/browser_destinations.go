package tools

import (
	"encoding/json"
	"net/url"
	"regexp"
	"strings"
	"unicode"
)

// Where a browser call sends a page, and whether it only looks, read from its
// arguments before it runs.
//
// Once a conversation has read outside content, the web package asks before
// the browser goes to an address nobody gave, and before a devtools call that
// can run code in the page or change it (web/external_input.go). This file is
// the reading those two rules stand on. What a page does by itself when it is
// clicked, typed into or submitted is not in a call's arguments and is not
// read here.

// BrowserName is the browser tool's name.
const BrowserName = "browser"

// BrowserDestination is one address a browser call would send a page to.
type BrowserDestination struct {
	// Address is the address as the call writes it.
	Address string
	// Host is the address's host in lower case, without its port or a
	// trailing dot. It is "" when the address does not say where it goes by
	// itself: one without a scheme and a host, which the executor reads
	// against the page it is on, or one written so that two readers of
	// addresses could read it differently (browserAddressHost).
	Host string
}

// BrowserDestinations returns the addresses a browser call names as places to
// send a page: navigate's url, the url of a new tab, open_pages' urls, the
// same steps inside a batch, and devtools' Page.navigate. A call that names
// none, or whose arguments do not read, returns nil: the tool refuses those
// before anything is asked of anyone.
func BrowserDestinations(raw json.RawMessage) []BrowserDestination {
	var a browserGoes
	if json.Unmarshal(raw, &a) != nil {
		return nil
	}
	return a.destinations(true)
}

// browserGoes is the part of a browser call's arguments that says where pages
// go.
type browserGoes struct {
	Action    string          `json:"action"`
	URL       string          `json:"url"`
	TabAction string          `json:"tab_action"`
	URLs      []string        `json:"urls"`
	Actions   []browserGoes   `json:"actions"`
	Method    string          `json:"method"`
	Params    json.RawMessage `json:"params"`
}

func (a browserGoes) destinations(top bool) []BrowserDestination {
	var out []BrowserDestination
	switch strings.TrimSpace(a.Action) {
	case BrowserActionNavigate:
		if a.URL != "" {
			out = append(out, browserDestination(a.URL))
		}
	case BrowserActionTab:
		if a.TabAction == "new" && a.URL != "" {
			out = append(out, browserDestination(a.URL))
		}
	case BrowserActionOpenPages:
		for _, address := range a.URLs {
			out = append(out, browserDestination(address))
		}
	case BrowserActionBatch:
		// A batch is one level deep: the tool refuses a batch inside one.
		if top {
			for _, step := range a.Actions {
				out = append(out, step.destinations(false)...)
			}
		}
	case BrowserActionDevTools:
		if a.Method != devToolsNavigate {
			break
		}
		var params map[string]json.RawMessage
		if json.Unmarshal(a.Params, &params) != nil || params["url"] == nil {
			// The executor refuses Page.navigate without an address.
			break
		}
		var address string
		if json.Unmarshal(params["url"], &address) != nil {
			// Not a string: where it would go cannot be told from here.
			out = append(out, BrowserDestination{})
			break
		}
		out = append(out, browserDestination(address))
	}
	return out
}

func browserDestination(address string) BrowserDestination {
	return BrowserDestination{Address: address, Host: browserAddressHost(address)}
}

// browserAddressHost is the host an address goes to, when the address says so
// by itself and every reader of addresses reads it the same: http or https,
// "://" and a host, and nothing a browser drops, maps away or reads another
// way — a blank, a control or formatting character, a backslash — nor any of
// the characters an address may not carry as they are. Anything else is "":
// the executor reads an address without a scheme against the page it is on,
// and Chromium reads "https://a.example\@b.example/" as a.example where Go
// reads b.example.
func browserAddressHost(address string) string {
	if address == "" || strings.ContainsAny(address, "\\\"<>`{}|^") || strings.IndexFunc(address, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r) || unicode.Is(unicode.Cf, r)
	}) >= 0 {
		return ""
	}
	scheme, _, ok := strings.Cut(address, "://")
	if !ok || !strings.EqualFold(scheme, "http") && !strings.EqualFold(scheme, "https") {
		return ""
	}
	u, err := url.Parse(address)
	if err != nil || u.Hostname() == "" {
		return ""
	}
	return strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
}

// devToolsNavigate is the devtools method that names an address to go to. It
// is judged by its address, like navigate.
const devToolsNavigate = "Page.navigate"

// BrowserDevToolsChangesPage reports a devtools call that can run code in the
// page or change it, as against one that only looks: Runtime.evaluate, a
// write to the DOM or to a style sheet, headers or a user agent sent with the
// page's requests, a reload with a script, a breakpoint with a condition. What
// such a call sends, and where, is up to the code it runs, which nothing here
// can read; a call that only looks sends nothing. Page.navigate is one only
// when it carries more than its address (a referrer goes to the page it
// opens). A method this file does not know is taken to change the page.
func BrowserDevToolsChangesPage(raw json.RawMessage) bool {
	var a struct {
		Action string          `json:"action"`
		Method string          `json:"method"`
		Params json.RawMessage `json:"params"`
	}
	if json.Unmarshal(raw, &a) != nil || strings.TrimSpace(a.Action) != BrowserActionDevTools {
		return false
	}
	return !devToolsLooks(a.Method, a.Params)
}

// devToolsLooks reports a devtools method that only reads the page or what the
// executor recorded, or steers the debugger through code the page already
// runs. Names are compared as they are: the protocol's method names are.
func devToolsLooks(method string, params json.RawMessage) bool {
	if devToolsHelpers[method] || devToolsLooking[method] {
		return true
	}
	switch method {
	case "Debugger.setBreakpoint", "Debugger.setBreakpointByUrl", "Debugger.setBreakpointOnFunctionCall":
		// A breakpoint's condition is code the page runs each time it is
		// reached.
		return !devToolsParam(params, "condition")
	case "Page.reload":
		return !devToolsParam(params, "scriptToEvaluateOnLoad")
	case devToolsNavigate:
		return !devToolsParam(params, "referrer")
	case "Network.getCertificate":
		// Named for reading, but it names an origin of its own.
		return false
	}
	if !devToolsMethodShape.MatchString(method) {
		return false
	}
	domain, name, _ := strings.Cut(method, ".")
	if devToolsLookingDomains[domain] || name == "enable" || name == "disable" {
		return true
	}
	for _, verb := range devToolsLookingVerbs {
		if rest, found := strings.CutPrefix(name, verb); found && rest != "" && unicode.IsUpper(rune(rest[0])) {
			return true
		}
	}
	return false
}

// devToolsParam reports a parameter that is there and not an empty string.
// Parameters that do not read are taken to be there.
func devToolsParam(params json.RawMessage, name string) bool {
	if len(params) == 0 {
		return false
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(params, &fields) != nil {
		return true
	}
	value, ok := fields[name]
	if !ok {
		return false
	}
	var text string
	return json.Unmarshal(value, &text) != nil || text != ""
}

// devToolsMethodShape is how the executor wants a protocol method written
// (browser-runtime/src/devtools.js). Anything else it refuses; here it is
// taken to change the page, as an unknown method is.
var devToolsMethodShape = regexp.MustCompile(`^[A-Za-z]+\.[A-Za-z][A-Za-z0-9]+$`)

// devToolsHelpers are the executor's reads of what it recorded.
var devToolsHelpers = map[string]bool{
	"help": true, "targets.list": true, "network.list": true, "network.read": true, "console.list": true, "events.list": true,
}

// devToolsLookingDomains only read the page or measure it.
var devToolsLookingDomains = map[string]bool{
	"Accessibility": true, "DOMSnapshot": true, "Performance": true, "Profiler": true, "HeapProfiler": true, "Log": true, "Schema": true,
}

// devToolsLookingVerbs begin the names of methods that only read:
// DOM.getDocument, DOM.querySelector, DOM.describeNode,
// Debugger.searchInContent, Page.captureScreenshot,
// CSS.takeComputedStyleUpdates.
var devToolsLookingVerbs = []string{"get", "query", "describe", "search", "capture", "take"}

// devToolsLooking are the other methods that only look.
var devToolsLooking = map[string]bool{
	// Reads not named for it.
	"DOM.performSearch": true, "DOM.discardSearchResults": true, "DOM.requestChildNodes": true, "DOM.requestNode": true,
	"DOM.resolveNode": true, "DOM.pushNodeByPathToFrontend": true, "DOM.pushNodesByBackendIdsToFrontend": true,
	"DOM.collectClassNamesFromSubtree": true, "CSS.collectClassNames": true,
	"Runtime.releaseObject": true, "Runtime.releaseObjectGroup": true, "Runtime.discardConsoleEntries": true,
	"Runtime.globalLexicalScopeNames": true, "Runtime.awaitPromise": true, "Runtime.runIfWaitingForDebugger": true,
	"Runtime.terminateExecution": true, "Runtime.setAsyncCallStackDepth": true,
	// Moving about the page as a person does, which the page answers itself.
	"DOM.scrollIntoViewIfNeeded": true, "DOM.focus": true, "DOM.setInspectedNode": true, "DOM.markUndoableState": true,
	"CSS.forcePseudoState": true, "CSS.trackComputedStyleUpdates": true, "CSS.startRuleUsageTracking": true, "CSS.stopRuleUsageTracking": true,
	"Page.bringToFront": true, "Page.stopLoading": true, "Page.navigateToHistoryEntry": true, "Page.resetNavigationHistory": true,
	"Page.printToPDF": true, "Page.setLifecycleEventsEnabled": true, "Page.startScreencast": true, "Page.stopScreencast": true,
	"Page.screencastFrameAck": true,
	// The debugger stepping through code the page already runs.
	"Debugger.pause": true, "Debugger.resume": true, "Debugger.stepInto": true, "Debugger.stepOut": true, "Debugger.stepOver": true,
	"Debugger.continueToLocation": true, "Debugger.removeBreakpoint": true, "Debugger.setBreakpointsActive": true,
	"Debugger.setPauseOnExceptions": true, "Debugger.setSkipAllPauses": true, "Debugger.setAsyncCallStackDepth": true,
	"Debugger.setBlackboxPatterns": true, "Debugger.setBlackboxedRanges": true, "Debugger.setInstrumentationBreakpoint": true,
	"Debugger.disassembleWasmModule": true, "Debugger.nextWasmDisassemblyChunk": true,
	// How the page's own requests are made, with nothing of the model's in them.
	"Network.setCacheDisabled": true, "Network.emulateNetworkConditions": true, "Network.setBypassServiceWorker": true,
	"Network.setBlockedURLs": true, "Network.setAttachDebugStack": true,
}
