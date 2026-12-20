package webunit

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/yosukeno/pogo/webservice"
)

// Notice.Kind values.
const (
	// NoticeGaveUp: it is not running, nobody stopped it, and it is not started
	// again by itself.
	NoticeGaveUp = "gave-up"
	// NoticeExpired: the time it may run for, which an administrator set, is over.
	NoticeExpired = "expired"
	// NoticeRolledBack: a version did not answer, and the one that last did runs
	// again.
	NoticeRolledBack = "rolled-back"
	// NoticeRestoreInterrupted: the host was restarted while its data was being
	// put back. It is stopped, and is not started again by itself.
	NoticeRestoreInterrupted = "restore-interrupted"
	// NoticeNotUsed: a version an Agent made was accepted, and could not be put
	// into use; the one before runs on. It is about a version, not a run of the
	// service: its notice is kept under the version's number where the others
	// have the generation's.
	NoticeNotUsed = "not-used"
)

// Notice is something that became of a service and that its owner did not do
// and may not see: they are told of it, once.
type Notice struct {
	ID      string `json:"id"`
	Unit    string `json:"unit_id"`
	Name    string `json:"name"`
	Agent   string `json:"agent"`
	Kind    string `json:"kind"`
	Version int    `json:"version,omitempty"` // the one it became of, where that is known
	// Restored is the version that runs again, of a service that was rolled back.
	Restored int `json:"restored_version,omitempty"`
	// What the two are called (label.go).
	VersionLabel  string            `json:"version_label,omitempty"`
	RestoredLabel string            `json:"restored_version_label,omitempty"`
	Reason        *webservice.Error `json:"reason,omitempty"`
	At            time.Time         `json:"at"`
	// Wake is what became of asking the Agent on it to look into it (wake.go),
	// nil where it was not.
	Wake *NoticeWake `json:"wake,omitempty"`
	// Ask is what an Agent asked for, of a NoticeAsked.
	Ask string `json:"ask,omitempty"`
}

// noticesListed is how many of an account's notices are listed, noticesKept how
// many generations of a unit they are kept for.
const (
	noticesListed = 50
	noticesKept   = 50
)

func (n *Notice) identify(unit string, generation int) {
	n.ID, n.Unit = fmt.Sprintf("%s-%d-%s", unit, generation, n.Kind), unit
}

// note writes a notice about a generation down. It reports whether that is news.
// One without a time is known already: it is not listed.
func (s *Store) note(ctx context.Context, unit string, generation int, n Notice) (fresh bool, err error) {
	return s.noteWith(ctx, unit, generation, n, nil)
}

// noteWith is note, and also, in the same transaction, when the notice is news.
func (s *Store) noteWith(ctx context.Context, unit string, generation int, n Notice, also func(*sql.Tx) error) (fresh bool, err error) {
	reason := ""
	if n.Reason != nil {
		data, err := json.Marshal(n.Reason)
		if err != nil {
			return false, err
		}
		reason = string(data)
	}
	err = s.tx(ctx, func(tx *sql.Tx) error {
		done, err := tx.Exec("INSERT INTO notices(unit,generation,kind,version,restored,reason,at) VALUES(?,?,?,?,?,?,?) ON CONFLICT DO NOTHING", unit, generation, n.Kind, n.Version, n.Restored, reason, stamp(n.At))
		if err != nil {
			return err
		}
		added, err := done.RowsAffected()
		if fresh = added > 0; err != nil || !fresh {
			return err
		}
		// The old ones go: those of the generations long past, or of versions
		// long past for the kind that is about a version (NoticeNotUsed).
		if _, err = tx.Exec("DELETE FROM notices WHERE unit=? AND generation <= ? AND (kind=?)=?", unit, generation-noticesKept, NoticeNotUsed, n.Kind == NoticeNotUsed); err != nil || also == nil {
			return err
		}
		return also(tx)
	})
	return fresh && err == nil, err
}

// Notices lists what an account was told of its services, or with an Agent of
// those on it, newest first.
func (s *Store) Notices(ctx context.Context, owner string, agent *string) ([]Notice, error) {
	query, args := "SELECT n.unit,n.generation,n.kind,n.version,n.restored,n.reason,n.at,u.name,u.agent,"+labelColumn("n.unit", "n.version")+","+labelColumn("n.unit", "n.restored")+" FROM notices n JOIN units u ON u.id=n.unit WHERE n.at>0 AND u.owner=? AND u.state<>?", []any{owner, UnitDeleting}
	if agent != nil {
		query, args = query+" AND u.agent=?", append(args, *agent)
	}
	rows, err := s.db.QueryContext(ctx, query+" ORDER BY n.at DESC, n.unit, n.generation DESC, n.kind LIMIT ?", append(args, noticesListed)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []Notice{}
	for rows.Next() {
		var n Notice
		var generation int
		var reason string
		var at int64
		if err = rows.Scan(&n.Unit, &generation, &n.Kind, &n.Version, &n.Restored, &reason, &at, &n.Name, &n.Agent, &n.VersionLabel, &n.RestoredLabel); err != nil {
			return nil, err
		}
		n.VersionLabel, n.RestoredLabel = labelOr(n.VersionLabel, n.Version), labelOr(n.RestoredLabel, n.Restored)
		if reason != "" {
			if err = json.Unmarshal([]byte(reason), &n.Reason); err != nil {
				return nil, err
			}
		}
		n.identify(n.Unit, generation)
		n.At = unstamp(at)
		list = append(list, n)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	return list, s.wakesOf(ctx, list)
}

// endedAs is what there is to tell of a service that does not run, and did not
// end as it was asked to.
func (h *Host) endedAs(ctx context.Context, u Unit, st *status) (Notice, bool) {
	n := Notice{Reason: st.LastError}
	switch {
	case st.State == "failed" || st.State == "interrupted":
		n.Kind = NoticeGaveUp
	case st.State == "expired":
		n.Kind = NoticeExpired
	case st.State == "stopped" && st.OperationError != nil && st.OperationError.Code == webservice.CodeRestoreInterrupted:
		// The last order for it was to put its data back. Whatever is ordered
		// next is the latest operation instead.
		n.Kind, n.Reason = NoticeRestoreInterrupted, st.OperationError
	default:
		return n, false
	}
	n.Version, _ = h.versionOf(ctx, u.ID, st.Generation)
	return n, true
}

// tell has an account told of something that became of a generation of one of
// its services, and the Agent on it asked to look into it where it is to be.
// build is the run whose end it is about, if it is about one. The caller has
// the unit's lock.
func (h *Host) tell(ctx context.Context, u Unit, generation int, n Notice, build string) {
	n.Name, n.Agent, n.At = u.Name, u.Agent, h.now().UTC()
	n.identify(u.ID, generation)
	var wake *Wake
	fresh, err := h.noteWith(ctx, u.ID, generation, n, func(tx *sql.Tx) (err error) {
		labels, err := readLabels(ctx, tx, u.ID)
		if err != nil {
			return err
		}
		n.VersionLabel, n.RestoredLabel = labels.Of(n.Version), labels.Of(n.Restored)
		if !wakes(n.Kind) {
			return nil
		}
		wake, n.Wake, err = h.wakeTx(tx, u, Wake{Key: n.ID, Kind: n.Kind, Version: n.Version, Restored: n.Restored, Reason: n.Reason, At: n.At, Build: build})
		return err
	})
	if err != nil || !fresh {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.tellLocked(Event{Unit: u.ID, Owner: u.Owner, Agent: u.Agent, Notice: &n, Wake: wake})
}
