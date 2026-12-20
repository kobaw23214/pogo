package agent

// EvidenceFinishChecks are the checks on what an answer says against what the
// run read: the coverage of saved results it read only part of
// (evidenceCoverageCheck), its verbatim quotations (evidenceQuoteCheck), its
// citations (citationFinishCheck), and a report built on repeated reads of an
// MCP server (mcpReportCheck), at FinishOrderCoverage to FinishOrderReport.
//
// They are a product's, not the loop's: a host whose runs read saved results
// (the tool_result tool) or cite their sources (Config.Citations) registers
// them. Each says nothing where its feature is off: the first two where the
// run read no saved result, the last two where citations are off. What they
// keep for a run, and the text-only rewrites they lead to, stay with the run
// (finishRun), so they come from this package rather than being written by
// the host.
func EvidenceFinishChecks() []FinishCheck {
	return []FinishCheck{
		{Name: "coverage", Order: FinishOrderCoverage, own: evidenceCoverageCheck},
		{Name: "quote", Order: FinishOrderQuote, own: evidenceQuoteCheck},
		{Name: "citation", Order: FinishOrderCitation, own: citationFinishCheck},
		{Name: "report", Order: FinishOrderReport, own: mcpReportCheck},
	}
}
