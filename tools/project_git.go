package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
)

const ProjectGitName = "project_git"

// ProjectGitBackend is bound to the session by the Web host. Neither the
// account, working directory root, nor the ability to enable Git is an input.
type ProjectGitBackend func(context.Context, ProjectGitRequest) (Result, error)

type ProjectGitRequest struct {
	Action   string   `json:"action"`
	Dir      string   `json:"dir,omitempty"`
	Revision string   `json:"revision,omitempty"`
	Message  string   `json:"message,omitempty"`
	Paths    []string `json:"paths,omitempty"`
}

type ProjectGit struct{ Backend ProjectGitBackend }

func (*ProjectGit) Name() string { return ProjectGitName }
func (*ProjectGit) Description() string {
	return "Inspect a Git-managed folder with status. Commit only on request, using its revision and exact task paths. " +
		"Staged files use staged content. On revision change, review status again. Only committedHash confirms success. " +
		"If disabled, direct the user to Files. Never initialize, stage all, or change Git settings as a fallback."
}

func (*ProjectGit) InputSchema() map[string]any {
	s := object([]string{"action"}, map[string]any{
		"action":   map[string]any{"type": "string", "enum": []string{"status", "commit"}},
		"dir":      prop("string", "Project folder relative to the working directory (default .)"),
		"revision": prop("string", "commit: latest status revision"),
		"message":  prop("string", "commit: message"),
		"paths":    map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "minItems": 1, "maxItems": 1000, "description": "commit: changed paths from status, relative to dir"},
	})
	s["additionalProperties"] = false
	return s
}

func (*ProjectGit) IsReadOnly() bool             { return false }
func (*ProjectGit) ExecutionMode() ExecutionMode { return Sequential }
func (*ProjectGit) ExecutionModeForArgs(raw json.RawMessage) ExecutionMode {
	if ProjectGitReadOnly(raw) {
		return Parallel
	}
	return Sequential
}

func parseProjectGit(raw json.RawMessage) (ProjectGitRequest, error) {
	var req ProjectGitRequest
	if err := ValidateArgs(&ProjectGit{}, raw); err != nil {
		return req, err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		return req, err
	}
	switch req.Action {
	case "status":
		if len(req.Paths) != 0 || req.Message != "" || req.Revision != "" {
			return req, errors.New("status accepts only dir")
		}
	case "commit":
		if len(req.Paths) == 0 || req.Revision == "" || strings.TrimSpace(req.Message) == "" {
			return req, errors.New("commit requires exact paths, the revision from status, and a message")
		}
	default:
		return req, errors.New("action must be status or commit")
	}
	return req, nil
}

func ProjectGitReadOnly(raw json.RawMessage) bool {
	req, err := parseProjectGit(raw)
	return err == nil && req.Action == "status"
}

func (t *ProjectGit) Execute(ctx context.Context, raw json.RawMessage) (Result, error) {
	req, err := parseProjectGit(raw)
	if err != nil {
		return Result{}, err
	}
	if t.Backend == nil {
		return Result{}, errors.New("project Git is unavailable in this session")
	}
	return t.Backend(ctx, req)
}
