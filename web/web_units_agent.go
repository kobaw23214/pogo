package web

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/yosukeno/pogo/tools"
	"github.com/yosukeno/pogo/webservice"
	"github.com/yosukeno/pogo/webunit"
)

// What a conversation's Agent can do with the services that are on it: the
// actions of the web_service tool beside those for the conversation's own
// websites. It looks, takes copies, builds, tests and proposes; its owner
// decides.

func init() {
	layer := webServiceLayerFunc(webUnitsForAgent)
	webServiceLayer.Store(&layer)
}

func webUnitsForAgent(m *Manager, s *Session, scope webservice.Scope, below webservice.Backend) webservice.Backend {
	host := webunit.Of(m.cfg.WebServices)
	if host == nil || !s.personalWebUnits {
		return below
	}
	return &webUnitLayer{host: host, manager: m, session: s, scope: scope, below: below}
}

// webUnitMessageReference resolves a service mentioned by the user within the
// same scope as the session's selected tool. Lookup failure leaves the user's
// message usable; every later tool action still checks current ownership.
func (m *Manager) webUnitMessageReference(ctx context.Context, s *Session, text string) string {
	if s == nil || s.agent == nil || !s.personalWebUnits || s.studioID == "" || text == "" {
		return ""
	}
	registered, _ := s.agent.Tool(tools.WebServiceName)
	tool, ok := registered.(*tools.WebService)
	if !ok || !tool.Standing() {
		return ""
	}
	host := webunit.Of(m.cfg.WebServices)
	if host == nil {
		return ""
	}
	ctx, _ = m.webUnitAgentAccount(ctx, s)
	id, _ := host.AgentServiceReference(ctx, sessionResultOwnerKey(s.owner), s.studioID, text)
	return id
}

func (m *Manager) webUnitAgentAccount(ctx context.Context, s *Session) (context.Context, string) {
	var name, account string
	if m.workspaceActor != nil {
		name, account = m.workspaceActor(s.owner)
	}
	return webunit.WithWorkspaceAccount(ctx, sessionResultOwnerKey(s.owner), account), name
}

type webUnitLayer struct {
	host    *webunit.Host
	manager *Manager
	session *Session
	scope   webservice.Scope
	below   webservice.Backend
}

// StandingServices reports that this conversation can use the service host.
// The action set stays the same when a service is attached, moved or deleted.
// The host checks the account and current Agent again on each service action.
func (l *webUnitLayer) StandingServices() bool { return true }

// ConfirmsProposals: nothing comes of a proposal before its owner was asked.
func (l *webUnitLayer) ConfirmsProposals() bool { return true }

// WebsiteUnit is the service of this conversation's account on its Agent that
// a website's ID belongs to: a website kept as a standing service keeps
// running as its record, and leaves its conversation. An ID of anything else
// is not one; which is told apart only within the account and the Agent.
func (l *webUnitLayer) WebsiteUnit(ctx context.Context, website string) (tools.WebsiteUnit, bool) {
	if l.session.studioID == "" {
		return tools.WebsiteUnit{}, false
	}
	u, err := l.host.AgentWebsiteUnit(ctx, webunit.Work{Owner: l.scope.Owner, Agent: l.session.studioID}, website)
	if err != nil {
		return tools.WebsiteUnit{}, false
	}
	return tools.WebsiteUnit{ID: u.ID, Name: u.Name, Kept: u.Origin == webunit.OriginKeep}, true
}

func (l *webUnitLayer) Execute(ctx context.Context, r webservice.Request) (json.RawMessage, error) {
	answer, err := l.execute(ctx, r)
	if err != nil {
		return nil, webUnitRefusal(ctx, err)
	}
	if raw, ok := answer.(json.RawMessage); ok {
		return raw, nil
	}
	return json.Marshal(answer)
}

// webUnitRefusal is an error as an Agent is told it: one that is not a refusal
// is the host's own, and says nothing of where things are.
func webUnitRefusal(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return webunit.Refusal(err)
}

func (l *webUnitLayer) execute(ctx context.Context, r webservice.Request) (any, error) {
	ctx, by := l.manager.webUnitAgentAccount(ctx, l.session)
	work := webunit.Work{Owner: l.scope.Owner, Agent: l.session.studioID, Session: l.scope.Session, Workspace: l.scope.Workspace, Operation: r.OperationID, By: by}
	// What only the owner does is asked of them (web_units_asks.go).
	if asksOwner(r) {
		return l.ask(ctx, work, r)
	}
	// Backups, packages and what it asked for (web_units_manage.go).
	if out, handled, err := l.manage(ctx, work, r); handled {
		return out, err
	}
	switch r.Action {
	case "list":
		return l.list(ctx, r)
	case "checkout":
		out, err := l.host.Checkout(ctx, work, r.ServiceID, r.ProjectRoot, r.ServiceVersion)
		if err != nil {
			return nil, err
		}
		labels, err := l.host.Labels(ctx, out.Unit)
		if err != nil {
			return nil, err
		}
		// An Agent knows versions by what they are called.
		return struct {
			ServiceID string `json:"service_id"`
			Reused    bool   `json:"reused,omitempty"`
			Latest    string `json:"latest_version,omitempty"`
			Name      string `json:"name"`
			Version   string `json:"service_version"`
			Folder    string `json:"project_root"`
			Files     int    `json:"files"`
			Bytes     int64  `json:"bytes"`
		}{out.Unit.ID, out.Reused, labels.Of(out.Latest), out.Name, labels.Of(out.Version), out.Folder, out.Files, out.Bytes}, nil
	case "build", "test":
		purpose := webservice.PurposeArtifact
		if r.Action == "test" {
			purpose = webservice.PurposeTest
		}
		u, run, err := l.host.BuildCopy(ctx, work, r.ServiceID, r.ProjectRoot, purpose)
		if err == nil {
			run, err = l.host.WaitForAgentBuild(ctx, work, u, run.ID, buildWait(r.WaitSeconds))
		}
		if err != nil {
			return nil, err
		}
		return map[string]any{"service_id": u.ID, "project_root": webunit.CopyFolder(r.ProjectRoot), "build": run.Brief(time.Now())}, nil
	case "builds":
		return l.builds(ctx, work, r)
	case "cancel_build":
		u, run, err := l.host.StopBuild(ctx, work, r.BuildID)
		if err != nil {
			return nil, err
		}
		return map[string]any{"service_id": u.ID, "build": run.Brief(time.Now())}, nil
	case "propose":
		return l.propose(ctx, work, r)
	case "preview":
		if viewable := l.manager.agentPreviewsViewable; viewable == nil || !viewable() {
			return nil, webservice.Fail("FEATURE_UNAVAILABLE", "previews need sign-in, which this deployment does not have: test with build and test instead")
		}
		p, err := l.host.StartAgentPreview(ctx, work, r.ServiceID, r.ProjectRoot, buildWait(r.WaitSeconds))
		if err != nil {
			return nil, err
		}
		return l.previewResult(p, true), nil
	case "status", "logs", "open", "stop":
		if strings.HasPrefix(r.ServiceID, webunit.PreviewPrefix) {
			return l.lookPreview(ctx, work, r)
		}
		if strings.HasPrefix(r.ServiceID, webunit.Prefix) && r.Action != "stop" {
			return l.look(ctx, work, r)
		}
	}
	return l.below.Execute(ctx, r)
}

// lookPreview answers about a preview what the same actions answer about a
// website, and stops it.
func (l *webUnitLayer) lookPreview(ctx context.Context, work webunit.Work, r webservice.Request) (any, error) {
	switch r.Action {
	case "logs":
		if r.Previous {
			return nil, webservice.Fail("INVALID_ARGUMENT", "a preview's log is read of its current run only: each change of its copy starts it anew")
		}
		page, err := l.host.AgentPreviewLogs(ctx, work, r.ServiceID, r.Cursor, r.LimitBytes)
		if err != nil {
			return nil, err
		}
		return struct {
			ServiceID string `json:"service_id"`
			webservice.LogPage
		}{r.ServiceID, page}, nil
	case "stop":
		p, err := l.host.StopAgentPreview(ctx, work, r.ServiceID)
		if err != nil {
			return nil, err
		}
		return map[string]any{"preview_id": p.PreviewID, "state": p.State}, nil
	}
	p, err := l.host.AgentPreviewStatus(ctx, work, r.ServiceID)
	if err != nil {
		return nil, err
	}
	if r.Action == "open" && !p.Ready {
		return nil, webservice.Fail("SERVICE_NOT_READY", "the preview is not running yet: read its status")
	}
	return l.previewResult(p, r.Action == "open"), nil
}

// previewResult is a preview as the model reads it. Where it hands out the
// address, browser_url is there, and null where the native browser has no
// verified way to the preview.
func (l *webUnitLayer) previewResult(p webunit.AgentPreview, address bool) map[string]any {
	out := map[string]any{"preview_id": p.PreviewID, "service_id": p.Unit, "project_root": p.Folder, "state": p.State, "ready": p.Ready}
	if p.ExpiresAt != nil {
		out["expires_at"] = p.ExpiresAt
	}
	if p.Generation > 0 {
		out["generation"] = p.Generation
	}
	if p.Error != nil {
		out["error"] = p.Error
	}
	if address {
		var browser *string
		origin := l.manager.cfg.WebServices.Capabilities().BrowserOrigin
		if entry := l.manager.agentPreviewEntry; p.Ready && origin != "" && entry != nil {
			if path := entry(p.PreviewID, p.Epoch, l.session.studioID); path != "" {
				address := origin + path
				browser = &address
			}
		}
		out["browser_url"] = browser
	}
	return out
}

// look answers about a service what the same actions answer about a website.
func (l *webUnitLayer) look(ctx context.Context, work webunit.Work, r webservice.Request) (any, error) {
	switch r.Action {
	case "status":
		return l.host.AgentStatus(ctx, work, r.ServiceID)
	case "logs":
		page, err := l.host.AgentLogs(ctx, work, r.ServiceID, r.Generation, r.Previous, r.Cursor, r.LimitBytes)
		if err != nil {
			return nil, err
		}
		result := struct {
			ServiceID string `json:"service_id"`
			webservice.LogPage
			ReadHint string `json:"read_hint,omitempty"`
		}{ServiceID: r.ServiceID, LogPage: page}
		if !page.EOF {
			result.ReadHint = "A running log keeps eof=false even at its current end. For a one-time review, report your findings once you have enough evidence. Use next_cursor for missing evidence or to follow later output on request."
		}
		return result, nil
	}
	grant, record, err := l.host.AgentOpen(ctx, work, r.ServiceID)
	if err != nil {
		return nil, err
	}
	var fields map[string]any
	if err = json.Unmarshal(grant, &fields); err != nil {
		return nil, err
	}
	// The page that shows a service knows it by its record.
	fields["service_id"], fields["record_id"] = r.ServiceID, record
	return fields, nil
}

// buildWait is how long a call waits for a build: as long as it says, or the
// default.
func buildWait(seconds int) time.Duration {
	if seconds <= 0 {
		return webservice.DefaultBuildWait
	}
	return min(time.Duration(seconds)*time.Second, webservice.MaxBuildWait)
}

// list adds the services to the conversation's own websites.
func (l *webUnitLayer) list(ctx context.Context, r webservice.Request) (any, error) {
	raw, err := l.below.Execute(ctx, r)
	if err != nil {
		return nil, err
	}
	var fields map[string]json.RawMessage
	if err = json.Unmarshal(raw, &fields); err != nil {
		return nil, err
	}
	agent := l.session.studioID
	if agent == "" {
		// Empty Agent IDs on stored units are detached services. They are
		// managed in the owner's panel and belong to no conversation Agent.
		fields["standing_services"] = json.RawMessage("[]")
		return fields, nil
	}
	units, err := l.host.Units(ctx, l.scope.Owner, &agent)
	if err != nil {
		return nil, err
	}
	// The versions of a service are what they are called (webunit/label.go).
	// One that was kept from a conversation's website says by what ID it was
	// known there, which the Agent may have noted; one shared with the account
	// to edit says so, and nothing of how it runs, which is its owner's to read.
	type service struct {
		ID       string `json:"service_id"`
		Name     string `json:"name"`
		Profile  string `json:"profile"`
		Version  string `json:"version,omitempty"`
		Current  string `json:"service_version,omitempty"`
		Latest   string `json:"latest_version"`
		State    string `json:"state,omitempty"`
		Role     string `json:"role,omitempty"`
		KeptFrom string `json:"kept_from,omitempty"`
	}
	services := []service{}
	for _, u := range units {
		if u.State != "deleting" {
			one := service{ID: u.ID, Name: u.Name, Profile: u.Profile, Version: u.ProfileVersion, Current: u.CurrentVersionLabel, Latest: u.LatestVersionLabel, State: u.State}
			if u.Origin == webunit.OriginKeep && strings.HasPrefix(u.ServiceID, "ws_") {
				one.KeptFrom = u.ServiceID
			}
			services = append(services, one)
		}
	}
	shared, err := l.host.SharedUnits(ctx, l.scope.Owner)
	if err != nil {
		return nil, err
	}
	for _, u := range shared {
		if u.Agent == agent {
			services = append(services, service{ID: u.ID, Name: u.Name, Profile: u.Profile, Version: u.Version, Current: u.CurrentVersionLabel, Latest: u.LatestVersionLabel, Role: "editor"})
		}
	}
	fields["standing_services"], err = json.Marshal(services)
	return fields, err
}

func (l *webUnitLayer) builds(ctx context.Context, work webunit.Work, r webservice.Request) (any, error) {
	if r.BuildID == "" {
		builds, err := l.host.AgentBuilds(ctx, work, r.ServiceID)
		if err != nil {
			return nil, err
		}
		const most = 10
		summaries := []webservice.BuildSummary{}
		for _, b := range builds[:min(len(builds), most)] {
			summaries = append(summaries, b.Summary(time.Now()))
		}
		return map[string]any{"service_id": r.ServiceID, "builds": summaries}, nil
	}
	u, run, err := l.host.AgentBuild(ctx, work, r.BuildID)
	if err != nil {
		return nil, err
	}
	if r.Step > 0 {
		page, err := l.host.ReadBuild(ctx, u, r.BuildID, r.Step, r.Cursor, r.LimitBytes)
		if err != nil {
			return nil, err
		}
		return map[string]any{"service_id": u.ID, "build_id": r.BuildID, "step": r.Step, "text": page.Text, "next_cursor": page.NextCursor, "eof": page.EOF, "truncated": page.Truncated}, nil
	}
	if r.WaitSeconds > 0 {
		if run, err = l.host.WaitForAgentBuild(ctx, work, u, r.BuildID, buildWait(r.WaitSeconds)); err != nil {
			return nil, err
		}
	}
	return map[string]any{"service_id": u.ID, "build": run.Brief(time.Now())}, nil
}

func (l *webUnitLayer) propose(ctx context.Context, work webunit.Work, r webservice.Request) (any, error) {
	p, err := l.host.Propose(ctx, work, r.ServiceID, r.ProjectRoot, r.Message, r.ServiceVersion.Label, webunit.Asking{
		Answered: func() error {
			gate := l.manager.proposalGate(ctx, l.session)
			if gate == nil {
				// Nobody to ask at all: the version is kept for its owner (Keep).
				return webunit.NobodyToAsk("nobody can be asked here whether a new version is put into use")
			}
			if gate.before != nil {
				if reason := gate.before(); reason != "" {
					return webservice.Fail("CONFIRMATION_UNAVAILABLE", reason)
				}
			}
			return nil
		},
		Ask: func(ctx context.Context, card webunit.Card) (webunit.Answer, error) {
			shown, err := json.Marshal(card)
			if err != nil {
				return webunit.Answer{}, err
			}
			answer, err := l.manager.askWebServiceSwap(ctx, l.session, shown)
			return webunit.Answer{Accepted: answer.Accepted, Declined: answer.Declined, Reason: answer.Reason}, err
		},
		// Nobody to ask: the version waits for its owner, who is told.
		Keep:  true,
		Place: func() string { return sessionTitleOf(l.session) },
	})
	if err != nil {
		return nil, err
	}
	state, reason := p.Request.State, p.Request.Reason
	if state == webunit.RequestSuperseded {
		state, reason = webunit.RequestDeclined, "a later version was decided on instead"
	}
	out := map[string]any{"service_id": p.Unit.ID, "name": p.Unit.Name, "service_version": p.Request.Label, "based_on": p.Request.BaseLabel, "request_id": p.Request.ID, "state": state}
	if p.Failure != nil {
		reason = "it was accepted, but could not be put into use: " + p.Failure.Error()
	}
	if p.Kept {
		reason = keptReason
	}
	if reason != "" {
		out["reason"] = reason
	}
	if t := p.Request.Tests; t != nil {
		out["tests"] = map[string]any{"state": t.State, "passed": t.Passed, "failed": t.Failed, "skipped": t.Skipped}
	}
	if p.Run != nil {
		run := *p.Run
		if !run.Over() {
			// The decision stands whether or not this call sees the end of it.
			if run, err = l.host.WaitForBuild(ctx, p.Unit, run.ID, buildWait(r.WaitSeconds)); err != nil {
				return nil, err
			}
		}
		out["build"] = run.Brief(time.Now())
	}
	return out, nil
}
