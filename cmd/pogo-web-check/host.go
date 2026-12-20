//go:build !acceptbaseline

package main

import (
	"bytes"
	"encoding/json"
	"net/http"

	"github.com/yosukeno/pogo/webservice"
)

// hostCall reaches what the Manager does beyond the Agent's tool
// (webservice/manager_builds.go): services with build and test steps, new
// versions that are built before the old one is stopped, and the build results
// it keeps. The pages reach the same through the product's own API; this
// judges the Manager without it.
//
// The acceptance suite also builds this program from commits that have none of
// it, to upgrade from: those are built with the acceptbaseline tag.
func (h *qaHost) hostCall(w http.ResponseWriter, r *http.Request, scope webservice.Scope, action string, body []byte) {
	if action == "execute" {
		// The tool takes no build, test or artifact; the Manager does.
		var request webservice.Request
		if !strict(w, body, &request) {
			return
		}
		result, err := h.manager.Execute(r.Context(), scope, request)
		reply(w, result, err)
		return
	}
	var input struct {
		OperationID string                 `json:"operation_id"`
		ServiceID   string                 `json:"service_id"`
		Spec        *webservice.Spec       `json:"spec"`
		Test        bool                   `json:"test"`
		Purpose     string                 `json:"purpose"`
		Artifact    webservice.ArtifactRef `json:"artifact"`
		BuildID     string                 `json:"build_id"`
		Step        int                    `json:"step"`
		Cursor      string                 `json:"cursor"`
		LimitBytes  int                    `json:"limit_bytes"`
		Digests     []string               `json:"digests"`
	}
	if !strict(w, body, &input) {
		return
	}
	spec := webservice.Spec{}
	if input.Spec != nil {
		spec = *input.Spec
	}
	var result any
	var err error
	switch action {
	case "deploy":
		result, err = h.manager.Deploy(r.Context(), scope, webservice.DeployOrder{OperationID: input.OperationID, ServiceID: input.ServiceID, Spec: spec, Test: input.Test})
	case "activate":
		result, err = h.manager.ActivateResult(r.Context(), scope, webservice.ActivateOrder{OperationID: input.OperationID, ServiceID: input.ServiceID, Artifact: input.Artifact, Spec: input.Spec})
	case "build":
		result, err = h.manager.Build(r.Context(), scope, webservice.BuildOrder{OperationID: input.OperationID, ServiceID: input.ServiceID, Spec: spec, Purpose: input.Purpose, Test: input.Test})
	case "run":
		result, err = h.manager.BuildRun(scope, input.BuildID)
	case "runs":
		result, err = h.manager.BuildRuns(scope, input.ServiceID)
	case "run-logs":
		result, err = h.manager.BuildRunLogs(r.Context(), scope, input.BuildID, input.Step, input.Cursor, input.LimitBytes)
	case "cancel":
		result, err = h.manager.CancelBuildRun(r.Context(), scope, input.BuildID)
	case "results":
		result, err = h.manager.Results(scope, input.ServiceID)
	case "hold":
		result, err = h.manager.HoldResults(r.Context(), scope, input.ServiceID, input.Digests)
	default:
		http.NotFound(w, r)
		return
	}
	reply(w, result, err)
}

// strict decodes one JSON object: a misspelled field must not pass for one that
// was left out.
func strict(w http.ResponseWriter, body []byte, into any) bool {
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(into); err != nil {
		http.Error(w, err.Error(), 400)
		return false
	}
	return true
}
