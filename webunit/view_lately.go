package webunit

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"sort"
	"time"

	"github.com/yosukeno/pogo/webservice"
)

// What the list of services says of one on its second line besides how it
// runs (ui-details 50, second phase): something that became of it by itself
// and is still so, and previews of its working copies that run. Both are read
// with the rest of a View; neither has a table of its own.

// Lately is something that became of a service by itself and is still so. It
// is the newest of the service's notices (notices.go), while it holds:
//   - it was given up on, or putting its data back was cut short, and it has
//     not been started since;
//   - a version did not answer and the one before runs again, and nothing has
//     been made or put into use since.
//
// One its owner put away from the service's recent ones ("知道了") is not said
// again.
type Lately struct {
	// ID is the notice's: a page that has shown it need not say it again.
	ID       string `json:"id"`
	Kind     string `json:"kind"`
	Version  int    `json:"version,omitempty"`
	Restored int    `json:"restored_version,omitempty"`
	// What the two are called (label.go).
	VersionLabel  string            `json:"version_label,omitempty"`
	RestoredLabel string            `json:"restored_version_label,omitempty"`
	Reason        *webservice.Error `json:"reason,omitempty"`
	At            time.Time         `json:"at"`
	// Wake is what became of asking the Agent on it to look into it (wake.go).
	Wake *NoticeWake `json:"wake,omitempty"`
	// Looking: the Agent is being asked to look into it, waits for its
	// conversation to be free, or is at it.
	Looking bool `json:"looking,omitempty"`
}

// PreviewMark is what runs of the previews of a service's working copies:
// how many, and whose the one the list names is. One an Agent started is
// named first, then one of the owner's, then a collaborator's.
type PreviewMark struct {
	Count int `json:"count"`
	// Agent is set where an Agent started the one named.
	Agent bool `json:"agent,omitempty"`
	// Account is whose workspace the one named runs from, where that is not
	// the owner's: a collaborator's.
	Account string `json:"account,omitempty"`
}

// lately is what the list says became of a unit by itself, nil where nothing
// holds any more.
func (h *Host) lately(ctx context.Context, u Unit, st *status) (*Lately, error) {
	var generation, version, restored int
	var kind, reason string
	var at int64
	err := h.db.QueryRowContext(ctx, "SELECT generation,kind,version,restored,reason,at FROM notices WHERE unit=? AND at>0 ORDER BY at DESC, generation DESC LIMIT 1", u.ID).
		Scan(&generation, &kind, &version, &restored, &reason, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	switch kind {
	case NoticeGaveUp, NoticeRestoreInterrupted:
		if st == nil || st.running() || st.Generation != generation || u.Activation != nil {
			return nil, nil
		}
	case NoticeRolledBack:
		if u.Activation != nil || restored == 0 || u.Current != restored || u.Last != version {
			return nil, nil
		}
	default:
		// A time that is over was an administrator's rule, said where the
		// service says how it runs.
		return nil, nil
	}
	n := Notice{Kind: kind}
	n.identify(u.ID, generation)
	out := &Lately{ID: n.ID, Kind: kind, Version: version, Restored: restored, At: unstamp(at)}
	if reason != "" {
		if err = json.Unmarshal([]byte(reason), &out.Reason); err != nil {
			return nil, err
		}
	}
	wakes, err := wakesOfUnit(ctx, h.db, u.ID)
	if err != nil {
		return nil, err
	}
	if wakes.dismissed[out.ID] {
		return nil, nil
	}
	out.Wake = wakes.of[out.ID]
	out.Looking = out.Wake.busy()
	return out, nil
}

// previewMark is what runs of the previews of a unit's working copies, nil
// where none does.
func (h *Host) previewMark(ctx context.Context, u Unit) (*PreviewMark, error) {
	rows, err := h.db.QueryContext(ctx, "SELECT "+previewColumns+" FROM workspace_previews WHERE unit=? AND state NOT IN ('inactive','stopping') AND expires>?", u.ID, stamp(h.now()))
	if err != nil {
		return nil, err
	}
	var found []previewRecord
	for rows.Next() {
		p, err := scanPreview(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		found = append(found, p)
	}
	rows.Close()
	if err = rows.Err(); err != nil || len(found) == 0 {
		return nil, err
	}
	rank := func(p previewRecord) int {
		h.mu.Lock()
		start, agent := h.agentStarts[p.id]
		h.mu.Unlock()
		switch {
		case agent && start.epoch == p.epoch:
			return 0
		case p.owner == u.Owner:
			return 1
		}
		return 2
	}
	sort.SliceStable(found, func(i, j int) bool {
		a, b := rank(found[i]), rank(found[j])
		return a < b || a == b && found[i].id < found[j].id
	})
	first := found[0]
	out := &PreviewMark{Count: len(found), Agent: rank(first) == 0}
	if first.owner != u.Owner {
		out.Account = first.owner
	}
	return out, nil
}
