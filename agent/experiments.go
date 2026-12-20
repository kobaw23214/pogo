package agent

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// Experiments are behaviours that are built and tested but not adopted. Each
// is off unless it is named, and exists so that it can be measured against the
// default on a real model before anyone decides (the trial list in
// docs/sota-agent-core-roadmap.md, item 12, says what to measure for each and
// what result would adopt it).
//
// They are named on the command line with -experiment, as a comma-separated
// list: "summary-prefix,clear-keep=10". A name that is not known is an error,
// not a silent no-op — an evaluation that believes it switched something on
// has to have switched it on. The zero value is the default behaviour in every
// respect, which is what keeps a build with this file in it identical to one
// without for anyone who names nothing.
type Experiments struct {
	// SummaryPrefix sends a compaction's summarising call with the main
	// conversation's own prefix — the same system prompt, the same tool
	// declarations, the conversation as messages — and the request to
	// summarise as one more message at the end, instead of a separate prompt
	// over a flattened transcript (compact.go, summariseInPlace). The point is
	// the provider's cache: the prefix is the one the last request left warm.
	SummaryPrefix bool
	// ClearKeep is how many of the most recent tool results context clearing
	// leaves alone, when it is not the default of three (contextedit.go).
	ClearKeep int
	// ClearKeepTokens keeps recent tool results by size instead of by count:
	// the most recent results that fit in this many tokens are left alone.
	ClearKeepTokens int64
	// RecallHint adds one sentence to the message a compaction leaves, saying
	// that results the host saved can still be looked up by their id.
	RecallHint bool
	// TidyHint adds one sentence to the system prompt saying that the context
	// is tidied automatically and is no reason to wrap up early.
	TidyHint bool
	// NestedInstructions loads an instruction file from a subdirectory the
	// first time the agent reads or writes a file under it, as a message
	// (nested_instructions.go).
	NestedInstructions bool
	// MemoryProvenance has memory notes carry where each came from in a form
	// that can be checked, and asks for a look at the source before a note is
	// relied on. It is the host's to act on: the agent only carries the switch.
	MemoryProvenance bool
	// MemoryOutside has a memory consolidation read a conversation the way
	// extraction already does: without the text of results that came from
	// outside it — a page in the browser, an MCP server's answer, a fetched
	// page — and tells both what to make of the agent's own report of such
	// content: a fact the user asked for or said they would go by is kept,
	// with its source; the rest of the report is not for memory. The host's to
	// act on, like MemoryProvenance (web/memory_outside.go).
	MemoryOutside bool
}

// Names of the experiments, as -experiment takes them.
const (
	ExperimentSummaryPrefix      = "summary-prefix"
	ExperimentClearKeep          = "clear-keep"
	ExperimentClearKeepTokens    = "clear-keep-tokens"
	ExperimentRecallHint         = "recall-hint"
	ExperimentTidyHint           = "tidy-hint"
	ExperimentNestedInstructions = "nested-instructions"
	ExperimentMemoryProvenance   = "memory-provenance"
	ExperimentMemoryOutside      = "memory-outside"
)

// ExperimentNames lists every name ParseExperiments accepts, for help text.
func ExperimentNames() []string {
	return []string{
		ExperimentSummaryPrefix, ExperimentClearKeep + "=N", ExperimentClearKeepTokens + "=N", ExperimentRecallHint,
		ExperimentTidyHint, ExperimentNestedInstructions, ExperimentMemoryProvenance, ExperimentMemoryOutside,
	}
}

// ParseExperiments reads a -experiment value. Empty is no experiments.
func ParseExperiments(spec string) (Experiments, error) {
	var e Experiments
	for _, item := range strings.Split(spec, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		name, value, hasValue := strings.Cut(item, "=")
		name, value = strings.TrimSpace(name), strings.TrimSpace(value)
		flag := func(target *bool) error {
			if hasValue {
				return fmt.Errorf("experiment %q takes no value", name)
			}
			*target = true
			return nil
		}
		count := func() (int64, error) {
			n, err := strconv.ParseInt(value, 10, 64)
			if !hasValue || err != nil || n < 1 {
				return 0, fmt.Errorf("experiment %q needs a positive number, as in %s=10", name, name)
			}
			return n, nil
		}
		var err error
		switch name {
		case ExperimentSummaryPrefix:
			err = flag(&e.SummaryPrefix)
		case ExperimentClearKeep:
			var n int64
			if n, err = count(); err == nil {
				e.ClearKeep = int(n)
			}
		case ExperimentClearKeepTokens:
			e.ClearKeepTokens, err = count()
		case ExperimentRecallHint:
			err = flag(&e.RecallHint)
		case ExperimentTidyHint:
			err = flag(&e.TidyHint)
		case ExperimentNestedInstructions:
			err = flag(&e.NestedInstructions)
		case ExperimentMemoryProvenance:
			err = flag(&e.MemoryProvenance)
		case ExperimentMemoryOutside:
			err = flag(&e.MemoryOutside)
		default:
			err = fmt.Errorf("unknown experiment %q; the experiments are %s", name, strings.Join(ExperimentNames(), ", "))
		}
		if err != nil {
			return Experiments{}, err
		}
	}
	if e.ClearKeep > 0 && e.ClearKeepTokens > 0 {
		return Experiments{}, fmt.Errorf("%s and %s are two ways to say the same thing; name one", ExperimentClearKeep, ExperimentClearKeepTokens)
	}
	return e, nil
}

// String is the experiments switched on, in the form ParseExperiments reads,
// in a fixed order. Empty when there are none.
func (e Experiments) String() string {
	var on []string
	add := func(set bool, name string) {
		if set {
			on = append(on, name)
		}
	}
	add(e.SummaryPrefix, ExperimentSummaryPrefix)
	add(e.ClearKeep > 0, ExperimentClearKeep+"="+strconv.Itoa(e.ClearKeep))
	add(e.ClearKeepTokens > 0, ExperimentClearKeepTokens+"="+strconv.FormatInt(e.ClearKeepTokens, 10))
	add(e.RecallHint, ExperimentRecallHint)
	add(e.TidyHint, ExperimentTidyHint)
	add(e.NestedInstructions, ExperimentNestedInstructions)
	add(e.MemoryProvenance, ExperimentMemoryProvenance)
	add(e.MemoryOutside, ExperimentMemoryOutside)
	sort.Strings(on)
	return strings.Join(on, ",")
}
