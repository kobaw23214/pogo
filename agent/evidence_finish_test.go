package agent

import (
	"context"
	"slices"
	"testing"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

// newWithEvidence is New for a host that registers the checks on evidence and
// citations, as every host whose runs read saved results or cite them does.
// The tests that were written while those checks were the loop's own run with
// them registered, so that they test what they tested then.
func newWithEvidence(c Config) *Agent {
	c.FinishChecks = append(EvidenceFinishChecks(), c.FinishChecks...)
	return New(c)
}

// The checks on evidence and citations are the host's to register: without
// them, a run with citations on is not sent back for a citation that is
// wrong, and they are not among its checks; registered, they stand where they
// stood, after the reviewer, in their order.
func TestTheEvidenceChecksAreTheHostsToRegister(t *testing.T) {
	wrong := func() llm.Response { return final("The sky is green. [1](#cite:S9)") }
	c := &fakeClient{responses: []llm.Response{wrong(), final("The sky is green.")}}
	a := New(Config{Client: c, Registry: tools.NewRegistry(), Citations: true})
	if got := finishKinds(drain(a.Run(context.Background(), "go"))); len(got) != 0 {
		t.Errorf("reminders without the host's checks: %q", got)
	}
	if names := a.FinishCheckNames(); !slices.Equal(names, []string{"tasks", "audit", "review"}) {
		t.Errorf("the loop's own checks = %q", names)
	}

	c = &fakeClient{responses: []llm.Response{wrong(), final("The sky is green.")}}
	a = New(Config{Client: c, Registry: tools.NewRegistry(), Citations: true, FinishChecks: EvidenceFinishChecks()})
	if got := finishKinds(drain(a.Run(context.Background(), "go"))); len(got) != 1 || got[0] != "citation" {
		t.Errorf("reminders with the host's checks = %q, want citation", got)
	}
	want := []string{"tasks", "audit", "review", "coverage", "quote", "citation", "report"}
	if names := a.FinishCheckNames(); !slices.Equal(names, want) {
		t.Errorf("checks = %q, want %q", names, want)
	}
}
