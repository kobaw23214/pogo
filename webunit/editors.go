package webunit

import (
	"context"
	"database/sql"
	"errors"
	"slices"

	"github.com/yosukeno/pogo/webservice"
)

type workspaceAccount struct{ scope, instance string }
type workspaceAccountKey struct{}

// WithWorkspaceAccount binds the authenticated account instance to its workspace
// scope. Local account names may be reused after deletion; a new instance
// cannot inherit the old account's invitations.
func WithWorkspaceAccount(ctx context.Context, scope, instance string) context.Context {
	return context.WithValue(ctx, workspaceAccountKey{}, workspaceAccount{scope, instance})
}

func editorAccount(ctx context.Context, actor string) string {
	if account, ok := ctx.Value(workspaceAccountKey{}).(workspaceAccount); ok {
		if account.scope != actor {
			return ""
		}
		return account.instance
	}
	// A host calling the store directly may already use an account instance
	// as its principal. Web callers always bind their catalog identity above.
	return actor
}

// HoldWorkspaceAccess keeps a grant valid while admitting an operation on a
// service. Other units and asynchronous builds run independently.
func (h *Host) HoldWorkspaceAccess(ctx context.Context, id string) (func(), error) {
	return h.workspaceAccess.lock(ctx, id)
}

const editableUnitWhere = `id=? AND state='active' AND
	(owner=? OR EXISTS (SELECT 1 FROM unit_editors e WHERE e.unit=units.id AND e.account=?))`

func (h *Host) EditableUnit(ctx context.Context, actor, id string) (Unit, error) {
	if actor == "" {
		return Unit{}, notFound()
	}
	return scanUnit(h.db.QueryRowContext(ctx, "SELECT "+unitColumns+" FROM units WHERE "+editableUnitWhere, id, actor, editorAccount(ctx, actor)))
}

// Both halves use an indexed owner or editor lookup. In particular, ordinary
// chat messages must not scan every account's units to resolve a service name.
func unitsOfEditorAgent(columns string) string {
	return "SELECT " + columns + ` FROM units WHERE owner=? AND agent=? AND state='active'
		UNION ALL SELECT ` + columns + ` FROM unit_editors e JOIN units ON units.id=e.unit
		WHERE e.account=? AND owner<>? AND agent=? AND state='active'`
}

func (h *Host) requireWorkspaceEditTx(ctx context.Context, tx *sql.Tx, actor, id string) error {
	if actor == "" {
		return notFound()
	}
	var exists int
	err := tx.QueryRowContext(ctx, "SELECT 1 FROM units WHERE "+editableUnitWhere, id, actor, editorAccount(ctx, actor)).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return notFound()
	}
	return err
}

// SourceOwner resolves a scoped read of version files or build receipts.
// Owner-only management routes never use this lookup.
func (h *Host) SourceOwner(ctx context.Context, actor, id string) (string, error) {
	var owner string
	err := h.db.QueryRowContext(ctx, `SELECT owner FROM units WHERE id=? AND
		(owner=? OR (state='active' AND EXISTS (SELECT 1 FROM unit_editors e WHERE e.unit=units.id AND e.account=?)))`,
		id, actor, editorAccount(ctx, actor)).Scan(&owner)
	if errors.Is(err, sql.ErrNoRows) || actor == "" {
		return "", notFound()
	}
	return owner, err
}

type SharedUnit struct {
	Agent          string `json:"-"`
	ID             string `json:"id"`
	Name           string `json:"name"`
	Profile        string `json:"profile"`
	Version        string `json:"version"`
	CurrentVersion int    `json:"current_version"`
	LatestVersion  int    `json:"latest_version"`
	// What the two are called (label.go).
	CurrentVersionLabel string `json:"current_version_label"`
	LatestVersionLabel  string `json:"latest_version_label"`
	Role                string `json:"role"`
}

// SharedUnits returns only information used to open an editable source copy.
func (h *Host) SharedUnits(ctx context.Context, actor string) ([]SharedUnit, error) {
	out := []SharedUnit{}
	account := editorAccount(ctx, actor)
	if account == "" || actor == "" {
		return out, nil
	}
	rows, err := h.db.QueryContext(ctx, `SELECT u.id,u.name,u.agent,u.current,u.last,
		coalesce(json_extract(v.manifest,'$.profile'),''),coalesce(json_extract(v.manifest,'$.version'),''),
		`+labelColumn("u.id", "u.current")+`,`+labelColumn("u.id", "u.last")+`
		FROM unit_editors e JOIN units u ON u.id=e.unit JOIN versions v ON v.unit=u.id AND v.number=u.last
		WHERE e.account=? AND u.owner<>? AND u.state='active' ORDER BY u.name,u.id`, account, actor)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		item := SharedUnit{Role: "editor"}
		if err = rows.Scan(&item.ID, &item.Name, &item.Agent, &item.CurrentVersion, &item.LatestVersion, &item.Profile, &item.Version, &item.CurrentVersionLabel, &item.LatestVersionLabel); err != nil {
			return nil, err
		}
		item.CurrentVersionLabel, item.LatestVersionLabel = labelOr(item.CurrentVersionLabel, item.CurrentVersion), labelOr(item.LatestVersionLabel, item.LatestVersion)
		out = append(out, item)
	}
	return out, rows.Err()
}

type EditorList struct {
	Revision int
	Accounts []string
}

func (h *Host) removeEditorAccount(ctx context.Context, account string) error {
	return h.tx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE units SET editor_revision=editor_revision+1
			WHERE id IN (SELECT unit FROM unit_editors WHERE account=?)`, account)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, "DELETE FROM unit_editors WHERE account=?", account)
		return err
	})
}

func (h *Host) Editors(ctx context.Context, owner, id string) (EditorList, error) {
	rows, err := h.db.QueryContext(ctx, `SELECT u.editor_revision, coalesce(e.account,'') FROM units u
		LEFT JOIN unit_editors e ON e.unit=u.id WHERE u.id=? AND u.owner=? AND u.state='active' ORDER BY e.account`, id, owner)
	if err != nil {
		return EditorList{}, err
	}
	defer rows.Close()
	var result EditorList
	found := false
	for rows.Next() {
		var account string
		if err = rows.Scan(&result.Revision, &account); err != nil {
			return EditorList{}, err
		}
		found = true
		if account != "" {
			result.Accounts = append(result.Accounts, account)
		}
	}
	if err = rows.Err(); err != nil {
		return EditorList{}, err
	}
	if !found {
		return EditorList{}, notFound()
	}
	return result, nil
}

func (h *Host) SetEditors(ctx context.Context, owner, id string, revision int, accounts []string, by string) (EditorList, error) {
	unlock, err := h.HoldWorkspaceAccess(ctx, id)
	if err != nil {
		return EditorList{}, err
	}
	defer unlock()
	accounts = slices.Clone(accounts)
	slices.Sort(accounts)
	err = h.tx(ctx, func(tx *sql.Tx) error {
		var current int
		err := tx.QueryRowContext(ctx, "SELECT editor_revision FROM units WHERE id=? AND owner=? AND state='active'", id, owner).Scan(&current)
		if errors.Is(err, sql.ErrNoRows) {
			return notFound()
		}
		if err != nil {
			return err
		}
		if current != revision {
			return &webservice.Error{Code: "EDITORS_CHANGED", Message: "the list of editors has changed; reload it before saving", Details: map[string]any{"revision": current}}
		}
		if _, err = tx.ExecContext(ctx, "DELETE FROM unit_editors WHERE unit=?", id); err != nil {
			return err
		}
		for i, account := range accounts {
			if account == "" || (i > 0 && accounts[i-1] == account) {
				return fail(CodeInvalidArgument, "an editor needs a distinct account")
			}
			if _, err = tx.ExecContext(ctx, "INSERT INTO unit_editors(unit,account) VALUES(?,?)", id, account); err != nil {
				return err
			}
		}
		if _, err = tx.ExecContext(ctx, "UPDATE units SET editor_revision=editor_revision+1 WHERE id=?", id); err != nil {
			return err
		}
		return audit(tx, h.now(), owner, id, by, "editors", "")
	})
	if err != nil {
		return EditorList{}, err
	}
	return EditorList{Revision: revision + 1, Accounts: accounts}, nil
}
