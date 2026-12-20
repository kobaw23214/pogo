package agent

import (
	"strings"
	"testing"

	"github.com/yosukeno/pogo/tools"
)

// The rules about page numbers and browser download receipts follow the tools
// whose results they are about, and the contract for quotations in a declared
// JSON answer arrives with the answer that fails it. The full section — what
// a host that does not know its tools sends (the terminal, the evals) — is
// unchanged; the core is the full section without exactly those three and
// three fragments that such a conversation is told elsewhere.
func TestCitationRulesThatFollowATool(t *testing.T) {
	full, core := CitationSection(), CitationSectionCore()
	contract := "\n\n" + EvidenceQuoteContract()
	moved := []string{citationPageRule, citationDownloadRule, contract, citationStoredNoRefresh, citationStoredSummaries}
	for _, rule := range append(moved, citationPagePseudoAnchor) {
		if !strings.Contains(full, rule) || strings.Contains(core, rule) {
			t.Fatalf("rule placement wrong for %.40q", rule)
		}
	}
	rest := strings.Replace(full, citationPagePseudoAnchor, ",", 1)
	for _, rule := range moved {
		rest = strings.Replace(rest, rule, "", 1)
	}
	if rest != core {
		t.Error("the core section differs from the full one by more than what was moved")
	}
	// The two sentences about stored reads are left out because a conversation
	// that can read a stored result has the tool_result declaration, which
	// says both.
	stored := (&tools.ToolResultRead{}).Description()
	for _, said := range []string{"never refresh or complete the source", "an overview, not evidence"} {
		if !strings.Contains(stored, said) {
			t.Errorf("tool_result no longer says %q, which the core citation section relies on it for", said)
		}
	}
	// What the contract asks is what the repair notice asks of an answer that
	// failed the check, so leaving the contract out of the core loses no rule.
	notice := EvidenceQuoteRepairNotice(EvidenceQuoteCheck{OptedIn: true, Verifiable: true, Paths: []string{"/evidence/0/quote"}})
	for _, rule := range []string{
		"character-for-character", "saved-result body text actually delivered by successful native reads",
		"Do not paraphrase, normalize punctuation", "preview/scan count", "/evidence/0/quote",
	} {
		if !strings.Contains(notice, rule) {
			t.Errorf("the repair notice no longer says %q, which the core section relies on it for", rule)
		}
	}

	prompts := CitationToolPrompts()
	browser := &fakeTool{name: citationBrowserTool}
	docs := &fakeTool{name: citationDocsTool}
	for _, tc := range []struct {
		name             string
		registry         *tools.Registry
		pages, downloads bool
	}{
		{"neither tool", tools.NewRegistry(&fakeTool{name: "read"}), false, false},
		{"docs_read", tools.NewRegistry(docs), true, false},
		{"the browser", tools.NewRegistry(browser), true, true},
		{"both", tools.NewRegistry(docs, browser), true, true},
	} {
		a := newWithEvidence(Config{Client: &viewClient{}, Registry: tc.registry, SystemPrompt: core, ToolPrompts: prompts})
		prompt := a.modelSystemPrompt()
		if got := strings.Count(prompt, strings.TrimSpace(citationPageRule)); got != map[bool]int{true: 1}[tc.pages] {
			t.Errorf("%s: page rule %d times", tc.name, got)
		}
		if got := strings.Count(prompt, strings.TrimSpace(citationPagePseudoAnchorRule)); got != map[bool]int{true: 1}[tc.pages] {
			t.Errorf("%s: pseudo-anchor rule %d times", tc.name, got)
		}
		// The download rule is in no prompt a host that knows its tools sends:
		// each download receipt carries it (tools.TestBrowserDownloadReceiptsCarryTheCitationRule).
		if got := strings.Count(prompt, strings.TrimSpace(citationDownloadRule)); got != 0 {
			t.Errorf("%s: download rule %d times", tc.name, got)
		}
		// The context meter lists one citations entry, whatever carries it.
		_, parts := a.OverheadBreakdown()
		n := 0
		for _, p := range parts {
			if p.Kind == OverheadPrompt && p.Name == PromptPartCitations {
				n++
			}
		}
		if n > 1 {
			t.Errorf("%s: %d citations entries in the breakdown", tc.name, n)
		}
	}
}
