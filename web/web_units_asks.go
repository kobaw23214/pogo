package web

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/yosukeno/pogo/agent"
	"github.com/yosukeno/pogo/webservice"
	"github.com/yosukeno/pogo/webunit"
)

// What an Agent asks its owner to do to a standing service (webunit.AgentAsk):
// make one, start, stop or restart it, put a version into use, rename it,
// change its settings, fill in a secret. The owner answers on a card in the
// conversation, as they answer a proposed version.

// WebServiceRequestCard is the synthetic tool name under which the person of a
// conversation is asked to let something be done to a standing service that
// its Agent asked for. Like WebServiceSwapRequest it is no tool: no mode, grant
// or rule answers it, plan mode refuses it, and only a person in Pogo answers
// it (answeredByPerson). Its arguments are a webunit.AskCard.
const WebServiceRequestCard = "web-service-request"

// askWebServiceRequest asks the person of this run, on one card, whether what
// the Agent asked for is done, and waits for the answer. It fails, with
// nothing shown, where nobody would answer.
func (m *Manager) askWebServiceRequest(ctx context.Context, s *Session, card webunit.AskCard) (webunit.Answer, error) {
	gate := m.proposalGate(ctx, s)
	if gate == nil {
		return webunit.Answer{}, webunit.NobodyToAsk("nobody can be asked here")
	}
	if gate.before != nil {
		if reason := gate.before(); reason != "" {
			return webunit.Answer{}, webservice.Fail(webunit.CodeConfirmationUnavailable, reason)
		}
	}
	shown, err := json.Marshal(card)
	if err != nil {
		return webunit.Answer{}, err
	}
	decision := gate.Review(ctx, agent.GateRequest{ToolName: WebServiceRequestCard, Args: shown})
	switch {
	case decision.Allow:
		// The owner may have named a new service otherwise on its card: that
		// comes back in the card's arguments, and nothing else of them does.
		answer := webunit.Answer{Accepted: true}
		if card.Kind == webunit.AskCreate && len(decision.Args) > 0 {
			var edited struct {
				Name string `json:"name"`
			}
			if json.Unmarshal(decision.Args, &edited) == nil {
				answer.Name = edited.Name
			}
		}
		return answer, nil
	case ctx.Err() != nil || decision.Reason == PlanRefusal:
		return webunit.Answer{}, nil
	case decision.Reason == gateRejected:
		return webunit.Answer{Declined: true}, nil
	}
	return webunit.Answer{Declined: true, Reason: decision.Reason}, nil
}

// askConfirming is how the owner of this conversation's Agent is asked.
func (l *webUnitLayer) askConfirming(ctx context.Context) webunit.Confirming {
	return webunit.Confirming{
		Answered: func() error {
			gate := l.manager.proposalGate(ctx, l.session)
			if gate == nil {
				return webunit.NobodyToAsk("nobody can be asked here")
			}
			if gate.before != nil {
				if reason := gate.before(); reason != "" {
					return webservice.Fail(webunit.CodeConfirmationUnavailable, reason)
				}
			}
			return nil
		},
		Confirm: func(ctx context.Context, card webunit.AskCard) (webunit.Answer, error) {
			if card.Kind == webunit.AskCreate {
				card.AgentName = l.session.studioName
			}
			return l.manager.askWebServiceRequest(ctx, l.session, card)
		},
		// Nobody to ask: it waits for its owner, who is told.
		Keep:  true,
		Place: func() string { return sessionTitleOf(l.session) },
	}
}

// keptReason is what an Agent is told of what waits for its owner because
// nobody could be asked: a proposed version, or anything else it asked for.
const keptReason = "nobody to ask now: it waits for the owner, who was told"

// KeepsProposals: a version proposed where nobody can be asked waits for its
// owner, who is told (webunit.Asking.Keep), instead of being refused; so does
// anything else asked of the owner (webunit.Confirming.Keep).
func (l *webUnitLayer) KeepsProposals() bool { return true }

// askFor carries out what the Agent asked for, once its owner said yes, and
// says what came of it. A version being put into use is waited for, up to
// wait.
func (l *webUnitLayer) askFor(ctx context.Context, work webunit.Work, a webunit.Ask, wait time.Duration) (any, error) {
	out, err := l.host.AgentAsk(ctx, work, a, l.askConfirming(ctx))
	if err != nil {
		return nil, err
	}
	if out.Run != nil && !out.Run.Over() && out.Failure == nil {
		// What was said yes to stands whether or not this call sees the end of it.
		if run, err := l.host.WaitForBuild(ctx, out.Unit, out.Run.ID, wait); err == nil {
			out.Run = &run
		} else if ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}
	return askReceipt(ctx, l.host, out), nil
}

// askReceipt is what an Agent is told of what it asked for: the answer, and
// as much of the outcome as it needs to go on. Never a secret's value.
func askReceipt(ctx context.Context, host *webunit.Host, out webunit.Asked) map[string]any {
	receipt := map[string]any{"request": out.Kind, "answer": out.Answer}
	if u := out.Unit; u.ID != "" {
		receipt["service_id"], receipt["name"] = u.ID, u.Name
		if view, err := host.ViewOf(context.WithoutCancel(ctx), u); err == nil {
			receipt["state"] = view.State
			if view.CurrentVersion > 0 {
				receipt["service_version"] = view.CurrentVersionLabel
			}
		}
	}
	reason := out.Reason
	if out.Failure != nil {
		reason = "it was accepted, but could not be done: " + out.Failure.Error()
	}
	if out.Answer == webunit.AnswerPending {
		receipt["request_id"], reason = out.Request, keptReason
	}
	if reason != "" {
		receipt["reason"] = reason
	}
	if out.Restarted {
		receipt["restarted"] = true
	}
	if out.Secret != nil {
		receipt["secret"] = out.Secret.Name
		receipt["filled"] = out.Secret.Set
	}
	if r := out.Restore; r != nil {
		// A restore goes on after the answer: backups says how it ended.
		restore := map[string]any{"backup_id": r.BackupID, "state": r.State}
		if r.Kept && r.PreviousID != "" {
			restore["previous_backup_id"] = r.PreviousID
		}
		receipt["restore"] = restore
	}
	if out.Deleted {
		receipt["deleted"] = true
		delete(receipt, "service_version")
	}
	if out.Run != nil {
		receipt["build"] = out.Run.Brief(time.Now())
	}
	if len(out.Warnings) > 0 {
		notes := []string{}
		for _, w := range out.Warnings {
			notes = append(notes, w.Message)
		}
		receipt["warnings"] = notes
	}
	return receipt
}

// asksOwner reports a call of the tool that is a request for the owner
// (tools/web_service_asks.go): one of the requests' own actions, or one of a
// website's that names a standing service.
func asksOwner(r webservice.Request) bool {
	switch r.Action {
	case webunit.AskCreate, webunit.AskActivate, webunit.AskConfigure, webunit.AskSecret, webunit.AskRestore, webunit.AskDelete, webunit.AskUnsetSecret:
		return true
	case webunit.AskStart, webunit.AskStop, webunit.AskRestart, webunit.AskRename:
		return strings.HasPrefix(r.ServiceID, webunit.Prefix)
	}
	return false
}

// askOf is a call of the tool as what it asks the owner for.
func askOf(r webservice.Request) webunit.Ask {
	a := webunit.Ask{Kind: r.Action, Unit: r.ServiceID, Message: r.Message}
	switch r.Action {
	case webunit.AskCreate:
		a.Unit, a.Name, a.Profile, a.ProfileVersion = "", r.DisplayName, r.Profile, r.Version
		if strings.HasPrefix(r.ServiceID, "ws_") {
			a.Website = r.ServiceID
		}
	case webunit.AskRename:
		a.Name = r.DisplayName
	case webunit.AskActivate:
		a.Version, a.Label = r.ServiceVersion.Number, r.ServiceVersion.Label
	case webunit.AskConfigure:
		if s := r.Settings; s != nil {
			a.Env, a.Resources, a.SwapWhenTested = s.Env, s.Resources, s.SwapWhenTested
		}
	case webunit.AskSecret, webunit.AskUnsetSecret:
		a.Secret = r.Secret
	case webunit.AskRestore:
		a.Backup = r.BackupID
	}
	return a
}

// ask carries out a request of the tool: asked on the owner's card, done on a yes.
func (l *webUnitLayer) ask(ctx context.Context, work webunit.Work, r webservice.Request) (any, error) {
	return l.askFor(ctx, work, askOf(r), buildWait(r.WaitSeconds))
}
