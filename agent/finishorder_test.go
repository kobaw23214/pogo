package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

// The checks at the finish of a run stand in a fixed order: the unsaved
// document, the task list, the completion audit, the reviewer, the coverage of
// saved results, the verbatim quotations, the citations, and the review of a
// report built on repeated reads. Each test below pins one neighbour in that
// order; the first three, and the audit before the reviewer, are pinned by
// TestFinishRemindersAreOneAtATimeInOrderAndStopAtThree and
// TestFinishReviewHasItsOwnCeiling.

// finishKinds names the reminders a run was sent, in the order it was sent
// them.
func finishKinds(events []Event) []string {
	var kinds []string
	for _, text := range steerTexts(events) {
		switch {
		case strings.Contains(text, "document_session_id="):
			kinds = append(kinds, "document")
		case strings.Contains(text, "Your task list still has"):
			kinds = append(kinds, "tasks")
		case strings.Contains(text, "Completion audit"):
			kinds = append(kinds, "audit")
		case strings.Contains(text, "Review, round"):
			kinds = append(kinds, "review")
		case strings.Contains(text, "saved-result coverage checkpoint"):
			kinds = append(kinds, "coverage")
		case strings.Contains(text, "verbatim quotation check"):
			kinds = append(kinds, "quote")
		case strings.Contains(text, "citation check"):
			kinds = append(kinds, "citation")
		case strings.Contains(text, "Evidence review"):
			kinds = append(kinds, "report")
		case strings.Contains(text, "host check"):
			kinds = append(kinds, "host")
		default:
			kinds = append(kinds, "other")
		}
	}
	return kinds
}

// twentyOneRows is a saved result whose first page of matches, twenty rows,
// leaves one undelivered: a claim about all of them is due a coverage check.
func twentyOneRows() string {
	var body strings.Builder
	for i := 0; i < 21; i++ {
		fmt.Fprintf(&body, "row=%d observed=true\n", i)
	}
	return body.String()
}

func readFirstPage(id string) llm.Response {
	return evidenceReviewRead(id, "page-one", map[string]any{"view": "search", "pattern": "row=", "limit": 20, "context_lines": 0})
}

// The reviewer before the coverage check: a run that changed a file and claims
// more than it read hears the reviewer first.
func TestTheReviewerComesBeforeTheCoverageCheck(t *testing.T) {
	edit := &fakeTool{name: "edit", run: func(_ context.Context, raw json.RawMessage) (tools.Result, error) {
		var args struct {
			Path string `json:"path"`
		}
		_ = json.Unmarshal(raw, &args)
		return tools.Result{Text: "ok", Details: tools.EditDetails{Path: args.Path, Patch: "@@ edit " + args.Path}}, nil
	}}
	registry, history, id := nativeCitationCheckpointWith(t, []tools.Tool{edit}, twentyOneRows())
	broad := citationAnswer(`{"coverage":"Every matching row was observed.","sources":["[1](#cite:S2)"]}`)
	r := &scriptedReviewer{verdicts: []FinishReviewVerdict{{Findings: "- the last row"}}}
	c := &citationClient{fakeClient: fakeClient{responses: []llm.Response{
		readFirstPage(id), auditEdit("e1", "a.go"), broad, broad, broad, broad,
	}}}
	a := newWithEvidence(Config{Client: c, Registry: registry, Citations: true, FinishReview: r.review})
	a.SetMessages(history)
	events := citeRun(t, a, "Summarize the rows and fix a.go.")
	if got := strings.Join(finishKinds(events), ", "); got != "review, coverage" {
		t.Errorf("reminders = %s; want review, coverage", got)
	}
}

// The coverage check before the quotation check: an answer that both claims
// more than was read and misquotes it is first told what it did not read.
func TestTheCoverageCheckComesBeforeTheQuoteCheck(t *testing.T) {
	registry, history, id := nativeCitationCheckpoint(t, twentyOneRows())
	wrong := citationAnswer(quoteReviewAnswer("row=5 observed=false", 21))
	c := &citationClient{fakeClient: fakeClient{responses: []llm.Response{
		readFirstPage(id), wrong, wrong, citationAnswer(quoteReviewAnswer("row=5 observed=true", 21)), wrong,
	}}}
	a := newWithEvidence(Config{Client: c, Registry: registry, Citations: true})
	a.SetMessages(history)
	events := citeRun(t, a, "Count the rows, with a verbatim line.")
	if got := finishKinds(events); len(got) < 2 || got[0] != "coverage" || got[1] != "quote" {
		t.Errorf("reminders = %q; want coverage, then quote", got)
	}
}

// The quotation check before the citation check: an answer with a misquote
// and an unknown label is first sent back for the quotation.
func TestTheQuoteCheckComesBeforeTheCitationCheck(t *testing.T) {
	registry, history, id := nativeCitationCheckpoint(t, "record=1 note=\"审核需要逐项签字\"\n")
	answer := func(quote string) llm.Response {
		raw, _ := json.Marshal(map[string]any{"count": 1, "evidence": []map[string]string{{"quote": quote}},
			"sources": []string{"[1](#cite:S2)", "[1](#cite:S9)"}})
		return citationAnswer(string(raw))
	}
	c := &citationClient{fakeClient: fakeClient{responses: []llm.Response{
		evidenceReviewRead(id, "quote-read", map[string]any{"view": "search", "pattern": "record=1"}),
		answer("审核需要签字"), answer("审核需要逐项签字"), answer("审核需要逐项签字"), answer("审核需要逐项签字"),
	}}}
	a := newWithEvidence(Config{Client: c, Registry: registry, Citations: true})
	a.SetMessages(history)
	events := citeRun(t, a, "Return the observation with its verbatim evidence.")
	if got := finishKinds(events); len(got) < 2 || got[0] != "quote" || got[1] != "citation" {
		t.Errorf("reminders = %q; want quote, then citation", got)
	}
}

// The citation check before the review of a report built on repeated reads:
// a report with an unknown label is sent back for the label first, and the
// text-only rewrite that follows is not reviewed again (the checks that would
// have the model use its tools wait for an answer it wrote with them). Without
// the unknown label, the same run is reviewed.
func TestTheCitationCheckComesBeforeTheReportReview(t *testing.T) {
	allow := gateFunc(func(GateRequest) GateDecision { return Allow })
	for _, tc := range []struct {
		answer, want string
	}{
		{"Finding with its scope. [1](#cite:S1) [1](#cite:S2) [1](#cite:S9)", "citation"},
		{"Finding with its scope. [1](#cite:S1) [1](#cite:S2)", "report"},
	} {
		registry, _ := guideCatalog(t, &stampingCaller{})
		client := &viewClient{responses: []llm.Response{
			toolUseResp("first", "mcp_synthetic_readonly", `{"query":"first"}`),
			toolUseResp("second", "mcp_synthetic_readonly", `{"query":"second"}`),
			answerTurn(tc.answer), answerTurn(tc.answer), answerTurn(tc.answer),
		}}
		a := newWithEvidence(Config{Client: client, Registry: registry, Citations: true, Gate: allow})
		if got := finishKinds(drainEvents(t, a, "research")); len(got) != 1 || got[0] != tc.want {
			t.Errorf("%q: reminders = %q; want %s and nothing else", tc.answer, got, tc.want)
		}
	}
}

// A run cancelled while the reviewer looks ends there, as stopped: the answer
// is not sent round again.
func TestARunCancelledDuringTheReviewEndsAsStopped(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	reviewer := func(ctx context.Context, _ llm.Client, _ FinishReviewRequest) (FinishReviewVerdict, error) {
		cancel()
		return FinishReviewVerdict{}, ctx.Err()
	}
	c := &fakeClient{responses: []llm.Response{auditEdit("e1", "a.go"), final("done"), final("again")}}
	a := newWithEvidence(Config{Client: c, Registry: reviewTools(), FinishReview: reviewer})
	events := drain(a.Run(ctx, "把 a.go 改一下"))
	if end := endOf(t, events); end.EndReason != EndAborted {
		t.Errorf("EndReason = %q (err: %v), want aborted", end.EndReason, end.Err)
	}
	if n := c.callCount(); n != 2 {
		t.Errorf("model calls = %d, want 2", n)
	}
	if got := steerTexts(events); len(got) != 0 {
		t.Errorf("notices after the review was stopped: %q", got)
	}
}

// An answer the provider cut off at its token limit is not a finished answer:
// the checks that look at one leave it alone, and the run ends on it. Here a
// wrong citation in it is not sent back for a rewrite.
func TestACutOffAnswerIsNotSentBackForItsCitations(t *testing.T) {
	cut := final("The sky is green. [1](#cite:S9)")
	cut.StopReason = llm.StopMaxTokens
	c := &fakeClient{responses: []llm.Response{cut, final("The sky is green.")}}
	a := newWithEvidence(Config{Client: c, Registry: tools.NewRegistry(), Citations: true})
	events := drain(a.Run(context.Background(), "go"))
	if got := finishKinds(events); len(got) != 0 {
		t.Errorf("reminders = %q; want none for an answer that was cut off", got)
	}
	if n := c.callCount(); n != 1 {
		t.Errorf("model calls = %d, want 1", n)
	}
	// The same answer, finished, is sent back: it is the cut that held it.
	c = &fakeClient{responses: []llm.Response{final("The sky is green. [1](#cite:S9)"), final("The sky is green.")}}
	a = newWithEvidence(Config{Client: c, Registry: tools.NewRegistry(), Citations: true})
	if got := finishKinds(drain(a.Run(context.Background(), "go"))); len(got) != 1 || got[0] != "citation" {
		t.Errorf("the finished answer: reminders = %q; want citation", got)
	}
}
