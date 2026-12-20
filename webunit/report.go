package webunit

import (
	"context"
	"encoding/json"
	"strconv"
	"time"

	"github.com/yosukeno/pogo/webservice"
)

// How a service does, as an Agent that works on it is told: names, states and
// reasons. What a variable or a secret is set to is not among them. Versions
// are what they are called (label.go).

// Report is the state of a service.
type Report struct {
	Service    string            `json:"service_id"`
	Name       string            `json:"name"`
	Profile    string            `json:"profile"`
	Version    string            `json:"version,omitempty"`
	Current    string            `json:"service_version,omitempty"`
	Latest     string            `json:"latest_version"`
	State      string            `json:"state"`
	Phase      string            `json:"phase,omitempty"`
	Running    bool              `json:"running"`
	Busy       bool              `json:"busy"`
	Generation int               `json:"generation"`
	StartedAt  *time.Time        `json:"started_at,omitempty"`
	ExpiresAt  *time.Time        `json:"expires_at,omitempty"`
	Restarts   int               `json:"restarts,omitempty"`
	ExitReason string            `json:"exit_reason,omitempty"`
	Health     json.RawMessage   `json:"last_health_check,omitempty"`
	LastError  *Reason           `json:"last_error,omitempty"`
	Failure    *Reason           `json:"failure,omitempty"`
	Warning    *Reason           `json:"storage_warning,omitempty"`
	Activation *ReportActivation `json:"activation,omitempty"`
	Attempt    *ReportAttempt    `json:"last_attempt,omitempty"`
	Pending    *ReportRequest    `json:"pending_request,omitempty"`
	Env        []string          `json:"env"`
	Missing    []string          `json:"missing_secrets"`
	Resources  Resources         `json:"resources"`
	// Usage is what it uses against its limits, now and over the last hour.
	Usage *webservice.UsageBrief `json:"usage,omitempty"`
}

// Reason is why something is as it is.
type Reason struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func reason(e *webservice.Error) *Reason {
	if e == nil {
		return nil
	}
	return &Reason{Code: e.Code, Message: e.Message}
}

// ReportActivation is a version that is being put into use.
type ReportActivation struct {
	Version string                 `json:"service_version"`
	State   string                 `json:"state"`
	Build   *webservice.BuildBrief `json:"build,omitempty"`
}

// ReportAttempt is what came of the last version that was put into use.
type ReportAttempt struct {
	Version  string    `json:"service_version"`
	State    string    `json:"state"`
	At       time.Time `json:"at"`
	Error    *Reason   `json:"error,omitempty"`
	Restored string    `json:"restored,omitempty"`
	BuildID  string    `json:"build_id,omitempty"`
	Excerpt  string    `json:"excerpt,omitempty"`
}

// ReportRequest is a version that waits for the owner's decision.
type ReportRequest struct {
	ID      string    `json:"request_id"`
	Version string    `json:"service_version"`
	At      time.Time `json:"at"`
}

// reportExcerpt is how much of what a failed step printed a report has.
const reportExcerpt = 2000

// AgentStatus says how one of an Agent's services does.
func (h *Host) AgentStatus(ctx context.Context, w Work, unit string) (Report, error) {
	u, err := h.agentUnit(ctx, w, unit)
	if err != nil {
		return Report{}, err
	}
	v, err := h.view(ctx, u)
	if err != nil {
		return Report{}, err
	}
	out := Report{
		Service: u.ID, Name: u.Name, Profile: v.Profile, Version: v.ProfileVersion, Current: v.CurrentVersionLabel, Latest: v.LatestVersionLabel,
		State: v.State, Phase: v.Phase, Running: v.Running, Busy: v.Busy, Generation: v.Generation, StartedAt: v.StartedAt, ExpiresAt: v.ExpiresAt,
		Health: v.Health, LastError: reason(v.LastError), Failure: reason(v.Failure), Warning: reason(v.Warning), Env: []string{}, Missing: []string{},
	}
	if a := v.Activation; a != nil {
		out.Activation = &ReportActivation{Version: a.VersionLabel, State: a.State}
		if a.Build != nil {
			brief := a.Build.Brief(h.now())
			out.Activation.Build = &brief
		}
	}
	// Of every version, whole or a record: one that could not be put into use
	// often keeps only its record right after (records.go).
	history, err := h.history(ctx, u)
	if err != nil {
		return Report{}, err
	}
	labels, err := h.labels(ctx, u.ID)
	if err != nil {
		return Report{}, err
	}
	for _, e := range history {
		stored, _ := e.Stored()
		o := stored.Outcome
		if o == nil || out.Attempt != nil && !o.At.After(out.Attempt.At) {
			continue
		}
		out.Attempt = &ReportAttempt{Version: e.Label, State: o.State, At: o.At, Error: reason(o.Error), Restored: labels.Of(o.Restored), BuildID: o.BuildID, Excerpt: lastOf(o.Excerpt, reportExcerpt)}
	}
	pending, err := h.requests(ctx, u.ID, RequestPending)
	if err != nil {
		return Report{}, err
	}
	if len(pending) > 0 {
		out.Pending = &ReportRequest{ID: pending[0].ID, Version: pending[0].Label, At: pending[0].CreatedAt}
	}
	config, err := h.configOf(ctx, u)
	if err != nil {
		return Report{}, err
	}
	for _, variable := range config.Env {
		out.Env = append(out.Env, variable.Name)
	}
	for _, secret := range config.Secrets {
		if secret.Declared && (!secret.Set || secret.Lost) {
			out.Missing = append(out.Missing, secret.Name)
		}
	}
	out.Resources = config.Resources.Effective
	if u.Service != "" {
		// One that was not inspected yet, or is gone, has nothing to tell.
		if r, err := h.services.Runtime(h.scope(u), u.Service); err == nil {
			out.Restarts, out.ExitReason = r.Restarts, r.ExitReason
		}
		if usage, err := h.services.UsageBrief(h.scope(u), u.Service); err == nil {
			out.Usage = usage
		}
	}
	return out, nil
}

// lastOf is the end of a text, of so many bytes at most.
func lastOf(text string, most int) string {
	if len(text) <= most {
		return text
	}
	text = text[len(text)-most:]
	for len(text) > 0 && text[0]&0xC0 == 0x80 {
		text = text[1:] // the rest of a character that was cut
	}
	return text
}

// AgentLogs reads what one of an Agent's services prints: of its present start,
// or of the one that is named.
func (h *Host) AgentLogs(ctx context.Context, w Work, unit string, generation int, previous bool, cursor string, limit int) (webservice.LogPage, error) {
	u, err := h.agentUnit(ctx, w, unit)
	if err != nil {
		return webservice.LogPage{}, err
	}
	start := ""
	if generation != 0 {
		start = strconv.Itoa(generation)
	}
	if previous {
		start = "previous"
	}
	return h.Logs(ctx, w.Owner, u.ID, start, cursor, limit)
}

// AgentOpen is the address of one of an Agent's services, and the service's
// record. Asked for again under the same name it is the same.
func (h *Host) AgentOpen(ctx context.Context, w Work, unit string) (grant json.RawMessage, record string, err error) {
	u, err := h.agentUnit(ctx, w, unit)
	if err != nil {
		return nil, "", err
	}
	if u.Service == "" {
		return nil, "", fail("SERVICE_NOT_READY", "the service is not running")
	}
	grant, err = h.services.Execute(ctx, h.scope(u), webservice.Request{Action: "open", OperationID: w.operation(), ServiceID: u.Service})
	return grant, u.Service, err
}
