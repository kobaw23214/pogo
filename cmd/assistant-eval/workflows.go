package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	af "github.com/yosukeno/pogo/agentworkflow"
	"github.com/yosukeno/pogo/taskqueue"
)

// Workflows (workload "workflows"): the Agent's own workflows, seeded and
// enabled before the run so the Router's workflow list names them from its
// first request. A check can then ask whether a hand-off brief named a
// workflow (work_brief_contains) and whether a run of it started with the
// given inputs (workflow_ran).

// WorkflowSpec is one workflow with a single agent step.
type WorkflowSpec struct {
	Name        string     `json:"name"`
	Description string     `json:"description,omitempty"`
	Inputs      []af.Input `json:"inputs,omitempty"`
	// Task is the agent step's instruction; it may use {{ inputs.<key> }}.
	Task string `json:"task"`
}

// evalOwner is the owner key of the single-user server the harness starts
// (sessionResultOwnerKey(nil) in package web).
const evalOwner = "single-user"

// workflowPlaceholder lets a check name a seeded workflow's id: {workflow:Name}.
var workflowPlaceholder = regexp.MustCompile(`\{workflow:([^{}]+)\}`)

func validateWorkflows(specs []WorkflowSpec) (map[string]bool, error) {
	names := map[string]bool{}
	for _, s := range specs {
		if strings.TrimSpace(s.Name) == "" || names[s.Name] || strings.TrimSpace(s.Task) == "" {
			return nil, fmt.Errorf("workflow %q needs a unique name and a task", s.Name)
		}
		names[s.Name] = true
	}
	return names, nil
}

// seedWorkflows creates and enables the workflows in the stopped server's
// task database and returns name -> workflow id.
func seedWorkflows(dbPath, agentID string, specs []WorkflowSpec) (map[string]string, error) {
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o700); err != nil {
		return nil, err
	}
	db, err := taskqueue.Open(dbPath)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	ids := map[string]string{}
	for i, s := range specs {
		d, _, err := db.AWEdit(evalOwner, agentID, af.EditRequest{Action: "create", RequestID: fmt.Sprintf("eval-workflow-%d", i),
			Name: s.Name, Description: s.Description, Inputs: s.Inputs,
			Steps: []af.Step{{ID: "work", Kind: "agent", Task: s.Task, OutputFile: "result.md"}}})
		if err != nil {
			return nil, fmt.Errorf("%s: %w", s.Name, err)
		}
		if _, err := db.AWEnable(evalOwner, agentID, d.ID, d.Revision, d.DefinitionHash, true); err != nil {
			return nil, fmt.Errorf("%s: enable: %w", s.Name, err)
		}
		ids[s.Name] = d.ID
	}
	return ids, nil
}

// workflowWatch reads the runs of the seeded workflows through the API.
type workflowWatch struct {
	c       *client
	agentID string
	ids     map[string]string // name -> workflow id
}

// poll returns, per workflow name, the inputs of each of its runs.
func (w *workflowWatch) poll(ctx context.Context) (map[string][]map[string]string, error) {
	if w == nil {
		return nil, nil
	}
	out := map[string][]map[string]string{}
	for name, id := range w.ids {
		var res struct {
			Runs []struct {
				Inputs map[string]string `json:"inputs"`
			} `json:"runs"`
		}
		if err := w.c.do(ctx, http.MethodPost, "/api/apps/"+w.agentID+"/agent-workflows/read", map[string]any{"action": "runs", "workflow_id": id}, &res); err != nil {
			return nil, fmt.Errorf("runs of workflow %s: %w", name, err)
		}
		for _, r := range res.Runs {
			out[name] = append(out[name], r.Inputs)
		}
	}
	return out, nil
}

func (w *workflowWatch) names() map[string]string {
	if w == nil {
		return nil
	}
	return w.ids
}

// expandWorkflowTerms replaces {workflow:Name} with that workflow's id.
func expandWorkflowTerms(terms []string, ids map[string]string) []string {
	out := make([]string, len(terms))
	for i, term := range terms {
		out[i] = workflowPlaceholder.ReplaceAllStringFunc(term, func(ref string) string {
			if id, ok := ids[workflowPlaceholder.FindStringSubmatch(ref)[1]]; ok {
				return id
			}
			return ref
		})
	}
	return out
}

// briefText is a work item's title and every text of its brief, one per line.
func (it workItemObs) briefText() string {
	parts := []string{it.Title}
	var v any
	if json.Unmarshal(it.Brief, &v) == nil {
		collectStrings(v, &parts)
	}
	return strings.Join(parts, "\n")
}

func collectStrings(v any, out *[]string) {
	switch x := v.(type) {
	case string:
		*out = append(*out, x)
	case []any:
		for _, e := range x {
			collectStrings(e, out)
		}
	case map[string]any:
		for _, e := range x {
			collectStrings(e, out)
		}
	}
}
