package webunit

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"time"

	"github.com/yosukeno/pogo/webservice"
)

// What an Agent reads and does about the services on it besides their source:
// their data backups, a new backup, a package of a version, and what it asked
// their owner for. Each is the panel's, for one of this account's services on
// this Agent; one on another Agent, or another account's, is not there.

// AgentBackups lists a service's data backups and its last restore.
func (h *Host) AgentBackups(ctx context.Context, w Work, unit string) (Unit, Backups, error) {
	u, err := h.agentUnit(ctx, w, unit)
	if err != nil {
		return Unit{}, Backups{}, err
	}
	list, err := h.DataBackups(ctx, u.Owner, u.ID)
	return u, list, err
}

// AgentBackupData makes a backup of a service's data now. Made twice under one
// order, it is made once.
func (h *Host) AgentBackupData(ctx context.Context, w Work, unit string) (Unit, Backup, error) {
	u, err := h.agentUnit(ctx, w, unit)
	if err != nil {
		return Unit{}, Backup{}, err
	}
	sum := sha256.Sum256([]byte(w.Session + "\x00" + w.Operation))
	b, err := h.BackupData(ctx, u.Owner, u.ID, "agent-"+hex.EncodeToString(sum[:12]), workBy(w, u))
	return u, b, err
}

// AgentExport prepares a version of a service as a package: KindSource or
// KindDelivery, the version in use where ref names none. It says what the
// version is called, which is how an Agent knows it.
func (h *Host) AgentExport(ctx context.Context, w Work, unit, kind string, ref webservice.VersionRef) (*Package, string, error) {
	u, err := h.agentUnit(ctx, w, unit)
	if err != nil {
		return nil, "", err
	}
	if kind != KindSource && kind != KindDelivery {
		return nil, "", fail(CodeInvalidArgument, "package is source or delivery")
	}
	number := 0
	if !ref.IsZero() {
		v, err := h.findVersion(ctx, u, ref)
		if err != nil {
			return nil, "", err
		}
		number = v.Number
	}
	pkg, err := h.Export(ctx, u.Owner, u.ID, kind, number, workBy(w, u))
	if err != nil {
		return nil, "", err
	}
	label, err := h.label(ctx, u.ID, pkg.Version.Number)
	if err != nil {
		pkg.Close()
		return nil, "", err
	}
	return pkg, label, nil
}

// AgentAsked is what a conversation asked the owner for that waited for them,
// and the versions it proposed that wait: what came of each.
type AgentAsked struct {
	Asks      []AgentAskState     `json:"asks"`
	Proposals []AgentProposalWait `json:"proposals"`
}

// AgentAskState is one kept ask as the Agent that asked reads it.
type AgentAskState struct {
	ID        string     `json:"request_id"`
	Kind      string     `json:"request"`
	Unit      string     `json:"service_id,omitempty"`
	State     string     `json:"state"`
	Reason    string     `json:"reason,omitempty"`
	Failure   string     `json:"failure,omitempty"`
	CreatedAt time.Time  `json:"created_at"`
	DecidedAt *time.Time `json:"decided_at,omitempty"`
}

// AgentProposalWait is a proposed version of a service on this Agent that
// waits for its owner, by what the version is called.
type AgentProposalWait struct {
	Unit      string    `json:"service_id"`
	Name      string    `json:"name"`
	Request   string    `json:"request_id"`
	Version   string    `json:"service_version"`
	CreatedAt time.Time `json:"created_at"`
}

// AgentAsks lists what this conversation asked for while nobody could answer,
// and the proposals that wait on the services of its Agent.
func (h *Host) AgentAsks(ctx context.Context, w Work) (AgentAsked, error) {
	out := AgentAsked{Asks: []AgentAskState{}, Proposals: []AgentProposalWait{}}
	kept, err := h.KeptAsks(ctx, w.Owner, AskFilter{Session: w.Session})
	if err != nil {
		return out, err
	}
	for _, k := range kept {
		if k.Agent != w.Agent {
			continue
		}
		out.Asks = append(out.Asks, AgentAskState{ID: k.ID, Kind: k.Kind, Unit: k.Unit, State: k.State, Reason: k.Reason, Failure: k.Failure, CreatedAt: k.CreatedAt, DecidedAt: k.DecidedAt})
	}
	if w.Agent == "" {
		return out, nil
	}
	agent := w.Agent
	units, err := h.Units(ctx, w.Owner, &agent)
	if err != nil {
		return out, err
	}
	for _, u := range units {
		pending, err := h.requests(ctx, u.ID, RequestPending)
		if err != nil {
			return out, err
		}
		if len(pending) == 0 {
			continue
		}
		labels, err := h.labels(ctx, u.ID)
		if err != nil {
			return out, err
		}
		for _, r := range pending {
			out.Proposals = append(out.Proposals, AgentProposalWait{Unit: u.ID, Name: u.Name, Request: r.ID, Version: labels.Of(r.Version), CreatedAt: r.CreatedAt})
		}
	}
	return out, nil
}

// workBy is whom an Agent's order is recorded as done by.
func workBy(w Work, u Unit) string {
	if w.By != "" {
		return w.By
	}
	return u.CreatedBy
}
