package web

import "github.com/yosukeno/pogo/agent"

// sessionFinishChecks are the checks a conversation's Agent adds to the
// finish of its runs (agent/finishchecks.go), a new set for each Agent: the
// reminder for an unsaved Office document, and the checks on an answer's
// evidence and citations (agent.EvidenceFinishChecks), since a conversation
// reads saved results and cites them.
//
// The reminder for an Office document a run changed and did not save is the
// Web host's to register: the loop knows nothing of documents. Any
// conversation may be given the docs_office tool, at its start or when a
// skill selects it later (studio_skill_policy.go), so each one carries the
// reminder; it says nothing until the tool reports a change.
func sessionFinishChecks() []agent.FinishCheck {
	return append([]agent.FinishCheck{agent.OfficeFinishCheck()}, agent.EvidenceFinishChecks()...)
}
