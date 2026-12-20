package webunit

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/yosukeno/pogo/webservice"
)

// What an Agent asks the owner of a service to do that the panel did alone
// before: put a data backup back, delete the service, take a secret's value
// away, let other accounts edit it, put it on another Agent. Like the other
// asks they are done on a yes on the owner's card. Unlike them they are not
// kept where nobody can be asked (keptKinds): they undo or give away, and the
// owner decides them with the Agent's reason in front of them, or in the panel.

// Ask kinds of the owner's management of a service.
const (
	AskRestore     = "restore"
	AskDelete      = "delete"
	AskUnsetSecret = "unset_secret"
	AskShare       = "share"
	AskMove        = "move"
)

// manageKinds are those kinds.
var manageKinds = []string{AskRestore, AskDelete, AskUnsetSecret, AskShare, AskMove}

// keptKinds reports the asks that wait for the owner where nobody can be asked.
func keptKinds(kind string) bool { return !slices.Contains(manageKinds, kind) }

// askManage is what the management kinds take besides an Ask's own fields.
// Empty, it is no part of an ask's digest (orderDigest), so the asks there
// were before are the same orders as they were.
type askManage struct {
	// Backup is the data backup AskRestore puts back.
	Backup string `json:",omitempty"`
	// Editors are the accounts AskShare lets edit the service: all of them, the
	// ones that edit it now among them; empty takes all away.
	Editors []string `json:",omitempty"`
	// Agent is the Agent AskMove puts the service on, AgentName its name; the
	// host that resolved the Agent from what the conversation said fills both.
	Agent     string `json:",omitempty"`
	AgentName string `json:",omitempty"`
}

// askCardManage is what the owner is shown of a management ask.
type askCardManage struct {
	// AskRestore: the backup that is put back.
	Backup *AskBackup `json:"backup,omitempty"`
	// AskDelete: what goes with the service.
	Gone *AskGone `json:"gone,omitempty"`
	// AskShare: who may edit it now, and after a yes.
	Editors *AskEditors `json:"editors,omitempty"`
	// AskMove: the Agent it goes to. AgentName is the one it is on.
	MoveTo string `json:"move_to,omitempty"`
}

// AskBackup is a data backup as a restore's card shows it.
type AskBackup struct {
	ID    string    `json:"backup_id"`
	At    time.Time `json:"created_at"`
	Bytes int64     `json:"bytes"`
	Files int       `json:"files"`
	Kind  string    `json:"kind"`
}

// AskGone is what deleting a service deletes with it. Versions are all that
// something is kept of, whole or a record (records.go).
type AskGone struct {
	Versions int  `json:"versions"`
	Backups  int  `json:"backups"`
	Data     bool `json:"data"`
}

// AskEditors are the accounts that may edit a service.
type AskEditors struct {
	Before []string `json:"before"`
	After  []string `json:"after"`
}

// prepareManage checks a management ask and makes its card.
func (h *Host) prepareManage(ctx context.Context, w Work, p prepared, a Ask, v View, by string) (prepared, error) {
	u := p.unit
	owner, id := u.Owner, u.ID
	switch a.Kind {
	case AskRestore:
		if a.Backup == "" {
			return prepared{}, fail(CodeInvalidArgument, "restore needs backup_id: one of the backups that backups lists")
		}
		list, err := h.DataBackups(ctx, owner, id)
		if err != nil {
			return prepared{}, err
		}
		ids := []string{}
		for _, b := range list.Backups {
			ids = append(ids, b.ID)
			if b.ID == a.Backup {
				p.card.Backup = &AskBackup{ID: b.ID, At: b.CreatedAt, Bytes: b.Bytes, Files: b.Files, Kind: b.Kind}
			}
		}
		if p.card.Backup == nil {
			return prepared{}, failWith(webservice.CodeBackupNotFound, fmt.Sprintf("“%s” has no backup %s", u.Name, clip(a.Backup, 64)), map[string]any{"backups": ids})
		}
		// Put back once under one order, however often it is asked again.
		sum := sha256.Sum256([]byte(w.Session + "\x00" + w.Operation))
		order := Restore{Backup: a.Backup, Operation: "agent-restore-" + hex.EncodeToString(sum[:12]), By: by}
		p.card.Restarts = v.Running
		p.do = func(ctx context.Context, _ time.Time) (Asked, error) {
			u, restore, err := h.RestoreData(ctx, owner, id, order)
			return Asked{Unit: u, Restore: &restore}, err
		}
	case AskDelete:
		// Their records go with it too: counted as the panel counts them (Usage).
		_, versions, err := h.counts(ctx, id)
		if err != nil {
			return prepared{}, err
		}
		gone := &AskGone{Versions: versions, Data: u.Service != ""}
		if gone.Data {
			if list, err := h.DataBackups(ctx, owner, id); err == nil {
				gone.Backups = len(list.Backups)
			}
		}
		p.card.Gone = gone
		session := w.Session
		p.do = func(ctx context.Context, _ time.Time) (Asked, error) {
			// Who asked is recorded while there is a service to record it of.
			if err := h.record(ctx, owner, id, by, "agent-"+AskDelete, session); err != nil {
				return Asked{}, err
			}
			_, err := h.Delete(ctx, owner, id, by)
			return Asked{Deleted: err == nil}, err
		}
	case AskUnsetSecret:
		name := a.Secret
		if !envName.MatchString(name) {
			return prepared{}, fail(CodeInvalidArgument, "secret must name one of the service's secrets")
		}
		secrets, err := h.secrets(ctx, u)
		if err != nil {
			return prepared{}, err
		}
		set := false
		for _, secret := range secrets {
			if secret.Name == name && secret.Set {
				set, p.card.SecretSet = true, true
				at := secret.UpdatedAt
				p.card.SecretAt = &at
			}
		}
		if !set {
			p.unneeded = name + " has no value"
		}
		p.card.Secret, p.card.Restarts = name, v.Running
		restart := v.Running
		p.do = func(ctx context.Context, _ time.Time) (Asked, error) {
			if _, err := h.DeleteSecret(ctx, owner, id, name, by); err != nil {
				return Asked{}, err
			}
			out := Asked{Secret: &Secret{Name: name}}
			if restart {
				_, err := h.Restart(ctx, owner, id, by)
				out.Restarted = err == nil
				return out, err
			}
			return out, nil
		}
	case AskShare:
		if w.Owner != owner {
			return prepared{}, failWith("PERMISSION_DENIED", "only the service's owner shares it", map[string]any{"role": "editor"})
		}
		now, err := h.Editors(ctx, owner, id)
		if err != nil {
			return prepared{}, err
		}
		after := []string{}
		for _, account := range a.Editors {
			if account = strings.TrimSpace(account); account != "" && !slices.Contains(after, account) {
				after = append(after, account)
			}
		}
		before := slices.Clone(now.Accounts)
		if before == nil {
			before = []string{}
		}
		slices.Sort(before)
		slices.Sort(after)
		if slices.Equal(before, after) {
			p.unneeded = "those are the accounts that edit it already"
		}
		p.card.Editors = &AskEditors{Before: before, After: after}
		revision := now.Revision
		p.do = func(ctx context.Context, _ time.Time) (Asked, error) {
			list, err := h.SetEditors(ctx, owner, id, revision, after, by)
			return Asked{Editors: list.Accounts}, err
		}
	case AskMove:
		if a.Agent == "" {
			return prepared{}, fail(CodeInvalidArgument, "move needs the Agent to put the service on")
		}
		if a.Agent == u.Agent {
			p.unneeded = "it is on that Agent already"
		}
		p.card.MoveTo = a.AgentName
		agent := a.Agent
		p.do = func(ctx context.Context, _ time.Time) (Asked, error) {
			u, err := h.Move(ctx, owner, id, agent, by)
			return Asked{Unit: u, Moved: true}, err
		}
	}
	return p, nil
}
