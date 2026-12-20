package webunit

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"
)

// AgentUnit is one account's service on an Agent, as deleting the Agent
// needs it: whose it is, and how it is now.
type AgentUnit struct {
	Owner string
	View  View
}

// OnAgent lists every account's services on one Agent, in the order they
// were made. Deleting an Agent deletes them with their data (web/agent_purge.go);
// an owner who wants one kept moves it to another Agent first (Move).
func (h *Host) OnAgent(ctx context.Context, agent string) ([]AgentUnit, error) {
	if agent == "" {
		return nil, errors.New("webunit: agent is required")
	}
	units, err := h.list(ctx, "SELECT "+unitColumns+" FROM units WHERE agent=? ORDER BY created_at, id", agent)
	if err != nil {
		return nil, err
	}
	out := make([]AgentUnit, 0, len(units))
	for _, u := range units {
		v, err := h.view(ctx, u)
		if err != nil {
			return nil, err
		}
		out = append(out, AgentUnit{Owner: u.Owner, View: v})
	}
	return out, nil
}

// Deleting reports whether a unit is already going: deleting it again only
// finishes that.
func (u AgentUnit) Deleting() bool { return u.View.State == UnitDeleting }

// Busy reports whether something is under way on a unit that is not being
// deleted: a version built or put into use, the service started or stopped.
// Deleting its Agent waits for that to end.
func (u AgentUnit) Busy() bool { return u.View.Busy && !u.Deleting() }

// ForgetAgent removes, once an Agent's services are gone, what the store
// still keeps of the Agent elsewhere: what it asked owners to decide (asks
// name their unit without holding it, so they outlive it), the orders its
// conversations gave (actions, kept for answering a repeated order), and
// the versions it proposed that nobody decided on. A version it proposed
// that was decided on, on a service that lives on because it was moved to
// another Agent, keeps its decision (state, who decided, when, why) but no
// longer says which Agent and conversation proposed it, what that
// conversation was called, or what the Agent wrote with it. The versions of
// such a service keep their own notes: a note is the version's description
// and stays with the version. The audit trail keeps what was done, as it
// does for any service that is gone, without the Agent's id as the one who
// did it or as where a service was moved to (that line stays, with an empty
// detail) and without its conversations' ids. It can be repeated.
func (h *Host) ForgetAgent(ctx context.Context, agent string, sessions []string) error {
	if agent == "" {
		return errors.New("webunit: agent is required")
	}
	// An empty id would match every row made outside a conversation, another
	// Agent's too.
	sessions = slices.DeleteFunc(slices.Clone(sessions), func(s string) bool { return s == "" })
	if sessions == nil {
		sessions = []string{}
	}
	list, err := json.Marshal(sessions)
	if err != nil {
		return err
	}
	const theirs = ` IN (SELECT value FROM json_each(?))`
	var pending []string
	err = h.tx(ctx, func(tx *sql.Tx) error {
		rows, err := tx.Query(`SELECT id FROM requests WHERE state='pending' AND (agent=? OR session`+theirs+`)`, agent, string(list))
		if err != nil {
			return err
		}
		for rows.Next() {
			var id string
			if err = rows.Scan(&id); err != nil {
				rows.Close()
				return err
			}
			pending = append(pending, id)
		}
		if err = rows.Close(); err != nil {
			return err
		}
		for _, step := range []struct {
			query string
			args  []any
		}{
			{`DELETE FROM asks WHERE agent=? OR session` + theirs, []any{agent, string(list)}},
			{`DELETE FROM actions WHERE session` + theirs, []any{string(list)}},
			{`DELETE FROM requests WHERE state='pending' AND (agent=? OR session` + theirs + `)`, []any{agent, string(list)}},
			// What is left of its requests was decided on: the decision stays
			// with the service, the Agent's part of it goes, the title its
			// conversation had (place) with it. The columns are NOT NULL
			// without a check, and no lookup needs them set on a decided
			// request (a wake looks for the unit's current Agent, the kept
			// list for a named conversation).
			{`UPDATE requests SET agent='', session='', message='', place='' WHERE state<>'pending' AND (agent=? OR session` + theirs + `)`, []any{agent, string(list)}},
		} {
			if _, err = tx.Exec(step.query, step.args...); err != nil {
				return err
			}
		}
		if _, err = tx.Exec(`UPDATE audit SET actor='' WHERE actor=?`, agent); err != nil {
			return err
		}
		// A service moved onto the Agent says so with the Agent's id as the
		// whole detail (Move), and it says so still on a service moved away
		// again. Only that detail: an id from before ids were generated can
		// be short, and inside another detail (another Agent's longer id)
		// it is not this Agent.
		if _, err = tx.Exec(`UPDATE audit SET detail='' WHERE action='agent' AND detail=?`, agent); err != nil {
			return err
		}
		for _, session := range sessions {
			if _, err = tx.Exec(`UPDATE audit SET detail=replace(detail,?,'') WHERE instr(detail,?)>0`, session, session); err != nil {
				return err
			}
		}
		return nil
	})
	if err == nil {
		h.tellDecided(pending...) // nobody needs to decide those any more
	}
	return err
}

// ForgetWorkspaces removes what the store keeps of the working copies in
// folders that are going, a deleted Agent's, and in every folder below them:
// the records of the copies there, of whatever service, and of the previews
// there that are not running. A preview still running of a copy removed so
// is set to stop (retire_workspace_previews), and the preview watcher stops
// it and removes it with its containers. The copies' files are the folders'
// and go with them. A folder is absolute and is cleaned as the records'
// workspaces are (filepath.Clean). A record is in it when its workspace is
// the folder or a path below it — a conversation can work in a folder
// inside the Agent's (agents/<id>/sub) — and not when it is a sibling whose
// name only begins as the folder's does (agents/<id>2). It can be repeated.
func (h *Host) ForgetWorkspaces(ctx context.Context, folders []string) error {
	sep := string(filepath.Separator)
	clean := make([]string, 0, len(folders))
	below := make([]string, 0, len(folders))
	for _, folder := range folders {
		if !filepath.IsAbs(folder) {
			return errors.New("webunit: a workspace is an absolute folder")
		}
		folder = filepath.Clean(folder)
		clean = append(clean, folder)
		// What every path below it begins with; a root ends in the
		// separator already.
		if !strings.HasSuffix(folder, sep) {
			folder += sep
		}
		below = append(below, folder)
	}
	folderList, err := json.Marshal(clean)
	if err != nil {
		return err
	}
	belowList, err := json.Marshal(below)
	if err != nil {
		return err
	}
	// The workspace is one of the folders, or begins with what the paths
	// below one begin with. Not LIKE or GLOB, whose wildcards a folder's name
	// can hold (an Agent's id has a _); substr and length both count
	// characters.
	const inFolders = `(workspace IN (SELECT value FROM json_each(?)) OR EXISTS (SELECT 1 FROM json_each(?) WHERE substr(workspace, 1, length(value)) = value))`
	return h.tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.Exec(`DELETE FROM workspace_copies WHERE `+inFolders, string(folderList), string(belowList)); err != nil {
			return err
		}
		_, err := tx.Exec(`DELETE FROM workspace_previews WHERE state='inactive' AND `+inFolders, string(folderList), string(belowList))
		return err
	})
}
