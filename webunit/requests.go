package webunit

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/yosukeno/pogo/webservice"
)

// Request.State values. A request that is pending outlives the conversation it
// was made in: whoever owns the service decides it whenever they like.
const (
	RequestPending    = "pending"
	RequestAccepted   = "accepted"
	RequestDeclined   = "declined"
	RequestSuperseded = "superseded" // a later version was decided on instead
)

// Request asks the owner of a service whether a version an Agent made is put
// into use.
type Request struct {
	ID      string
	Unit    string
	Version int
	Base    int
	// Current is the version that was in use, Files how many files are other than
	// in that one and Changes which, the first of them: what accepting it changes,
	// whatever lies between.
	Current int
	// What the three are called (label.go), as they are read.
	Label, BaseLabel, CurrentLabel string
	Files                          Counts
	Changes                        []Changed
	State                          string
	Agent                          string
	Session                        string
	Message                        string
	// Tests is what the newest tests of exactly this source came to, nil when
	// there were none.
	Tests *Tests
	// Reason is what the owner wrote with a refusal.
	Reason string
	// BuildID is the run that puts the version into use, once it was accepted.
	BuildID   string
	CreatedAt time.Time
	CreatedBy string
	DecidedAt time.Time
	DecidedBy string
	// Automatic is set for one that was accepted without asking.
	Automatic bool
	// Away: nobody could be asked when it was proposed, so it waited for its
	// owner. Place is what its conversation was called then.
	Away  bool
	Place string
}

// Tests is what tests of a source came to. State is the run's. The run itself
// is forgotten in time, the request with them is not.
type Tests struct {
	Passed   int          `json:"passed"`
	Failed   int          `json:"failed"`
	Skipped  int          `json:"skipped"`
	State    string       `json:"state"`
	BuildID  string       `json:"build_id"`
	Failures []FailedTest `json:"failures,omitempty"`
	Omitted  int          `json:"failures_omitted,omitempty"`
}

// FailedTest is a case that did not pass.
type FailedTest struct {
	Suite   string `json:"suite,omitempty"`
	Name    string `json:"name"`
	Message string `json:"message,omitempty"`
}

// requestFailures is how many of them a request lists.
const requestFailures = 10

// Pass reports tests that ran and all passed.
func (t *Tests) Pass() bool {
	return t != nil && t.State == webservice.RunSucceeded && t.Failed == 0 && t.Passed > 0
}

// Changed is a file that is different.
type Changed struct {
	Path   string `json:"path"`
	Status string `json:"status"`
}

// requestChanges is how many of them a request lists.
const requestChanges = 100

// against says what a request changes of the version that is in use.
func (r *Request) against(current int, changes []Change) {
	r.Current, r.Files, r.Changes = current, countOf(changes), []Changed{}
	for _, c := range changes[:min(len(changes), requestChanges)] {
		r.Changes = append(r.Changes, Changed{Path: c.Path, Status: c.Status})
	}
}

// Counts is how many files are different.
type Counts struct {
	Added    int `json:"added"`
	Modified int `json:"modified"`
	Deleted  int `json:"deleted"`
}

func countOf(changes []Change) Counts {
	var n Counts
	for _, c := range changes {
		switch c.Status {
		case Added:
			n.Added++
		case Modified:
			n.Modified++
		case Deleted:
			n.Deleted++
		}
	}
	return n
}

const requestColumns = "id,unit,version,base,current,added,modified,deleted,changes,state,agent,session,message,tests,reason,run,created_at,created_by,decided_at,decided_by,automatic,away,place"

func scanRequest(row scanner) (Request, error) {
	var r Request
	var tests, changes string
	var created, decided int64
	err := row.Scan(&r.ID, &r.Unit, &r.Version, &r.Base, &r.Current, &r.Files.Added, &r.Files.Modified, &r.Files.Deleted, &changes, &r.State, &r.Agent, &r.Session, &r.Message, &tests, &r.Reason, &r.BuildID, &created, &r.CreatedBy, &decided, &r.DecidedBy, &r.Automatic, &r.Away, &r.Place)
	if errors.Is(err, sql.ErrNoRows) {
		return r, fail(CodeNotFound, "request not found")
	}
	if err != nil {
		return r, err
	}
	r.CreatedAt, r.DecidedAt = unstamp(created), unstamp(decided)
	err = json.Unmarshal([]byte(changes), &r.Changes)
	if err == nil && tests != "" {
		err = json.Unmarshal([]byte(tests), &r.Tests)
	}
	if err != nil {
		return r, fail(CodeStoreDamaged, "a stored request cannot be read")
	}
	return r, nil
}

func (s *Store) request(ctx context.Context, unit, id string) (Request, error) {
	r, err := scanRequest(s.db.QueryRowContext(ctx, "SELECT "+requestColumns+" FROM requests WHERE unit=? AND id=?", unit, id))
	if err != nil {
		return r, err
	}
	labels, err := s.labels(ctx, unit)
	r.labelled(labels)
	return r, err
}

// labelled says what the versions a request names are called.
func (r *Request) labelled(labels Labels) {
	r.Label, r.BaseLabel, r.CurrentLabel = labels.Of(r.Version), labels.Of(r.Base), labels.Of(r.Current)
}

// requests lists a unit's requests, newest first; an empty state is any.
func (s *Store) requests(ctx context.Context, unit, state string) ([]Request, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT "+requestColumns+" FROM requests WHERE unit=? AND (?='' OR state=?) ORDER BY created_at DESC, id DESC", unit, state, state)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	requests := []Request{}
	for rows.Next() {
		r, err := scanRequest(rows)
		if err != nil {
			return nil, err
		}
		requests = append(requests, r)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	labels, err := s.labels(ctx, unit)
	for i := range requests {
		requests[i].labelled(labels)
	}
	return requests, err
}

// pendingRequests counts the requests of a unit its owner has not decided.
func (s *Store) pendingRequests(ctx context.Context, unit string) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, "SELECT count(*) FROM requests WHERE unit=? AND state=?", unit, RequestPending).Scan(&n)
	return n, err
}

// ---- what Agents ordered ----

// CodeIdempotencyConflict: an operation ID was used for something else.
const CodeIdempotencyConflict = "IDEMPOTENCY_CONFLICT"

// action is what an Agent's operation came to: of which unit, and the build
// run, the request or the checked out version it made. folder is the working
// copy that was a version of the unit by it, version.
type action struct {
	digest  string
	unit    string
	ref     string
	folder  string
	version int
}

// actionsKept is for how long an operation is remembered: repeated later, it
// is a new one.
const actionsKept = 30 * 24 * time.Hour

// orderDigest is what an operation ordered, to tell a repeated one by.
func orderDigest(parts ...any) string {
	data, _ := json.Marshal(parts)
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// findAction is what an operation came to, nil for one that is new. One that
// ordered something else is refused.
func (s *Store) findAction(ctx context.Context, owner, session, operation, digest string) (*action, error) {
	var a action
	err := s.db.QueryRowContext(ctx, "SELECT digest, unit, ref FROM actions WHERE owner=? AND session=? AND operation=?", owner, session, operation).Scan(&a.digest, &a.unit, &a.ref)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err == nil && a.digest != digest {
		err = fail(CodeIdempotencyConflict, "operation_id was already used with different arguments")
	}
	if err != nil {
		return nil, err
	}
	return &a, nil
}

func putAction(tx *sql.Tx, owner, session, operation string, a action, now time.Time) error {
	if _, err := tx.Exec("DELETE FROM actions WHERE at<?", stamp(now.Add(-actionsKept))); err != nil {
		return err
	}
	_, err := tx.Exec("INSERT INTO actions(owner,session,operation,digest,unit,ref,folder,version,at) VALUES(?,?,?,?,?,?,?,?,?)", owner, session, operation, a.digest, a.unit, a.ref, a.folder, a.version, stamp(now))
	return err
}

// copied is the version a conversation last made a working copy, zero when it
// made it none.
func (s *Store) copied(ctx context.Context, owner, session, unit, folder string) (int, error) {
	var version int
	err := s.db.QueryRowContext(ctx, "SELECT version FROM actions WHERE owner=? AND session=? AND unit=? AND folder=? AND version>0 ORDER BY at DESC, version DESC LIMIT 1", owner, session, unit, folder).Scan(&version)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return version, err
}

// ---- deciding ----

// CodeRequestDecided: the request is not pending any more. Details: state.
const CodeRequestDecided = "REQUEST_DECIDED"

// putRequest stores a request. One that its conversation made before and nobody
// decided is superseded by it.
func putRequest(tx *sql.Tx, r Request) (superseded []string, err error) {
	if superseded, err = supersede(tx, "unit=? AND session=?", r.CreatedAt, r.Unit, r.Session); err != nil {
		return nil, err
	}
	var pending int
	if err = tx.QueryRow("SELECT count(*) FROM requests WHERE unit=? AND state='pending'", r.Unit).Scan(&pending); err != nil {
		return nil, err
	}
	if pending >= requestsPending {
		return nil, failWith(CodeQuotaExceeded, fmt.Sprintf("%d versions of this service wait for its owner to decide on them; some have to be decided first", pending), map[string]any{"scope": "requests", "current": pending, "limit": requestsPending})
	}
	_, err = tx.Exec("INSERT INTO requests(id,unit,version,base,current,added,modified,deleted,changes,state,agent,session,message,tests,reason,run,created_at,created_by,decided_at,decided_by,away,place) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,'','',?,?,0,'',?,?)",
		r.ID, r.Unit, r.Version, r.Base, r.Current, r.Files.Added, r.Files.Modified, r.Files.Deleted, column(r.Changes), RequestPending, r.Agent, r.Session, r.Message, column(r.Tests), stamp(r.CreatedAt), r.CreatedBy, r.Away, r.Place)
	if err == nil {
		_, err = tx.Exec("DELETE FROM requests WHERE unit=? AND state<>'pending' AND id NOT IN (SELECT id FROM requests WHERE unit=? ORDER BY created_at DESC, id DESC LIMIT ?)", r.Unit, r.Unit, requestsKept)
	}
	return superseded, err
}

// supersede ends pending requests that need no decision any more.
func supersede(tx *sql.Tx, where string, now time.Time, args ...any) ([]string, error) {
	rows, err := tx.Query("SELECT id FROM requests WHERE state='pending' AND "+where, args...)
	if err != nil {
		return nil, err
	}
	ids := []string{}
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			break
		}
		ids = append(ids, id)
	}
	if err = errors.Join(err, rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	for _, id := range ids {
		if _, err = tx.Exec("UPDATE requests SET state=?, decided_at=? WHERE id=?", RequestSuperseded, stamp(now), id); err != nil {
			return nil, err
		}
	}
	return ids, nil
}

func requestDecided(state string) error {
	return failWith(CodeRequestDecided, "this request is "+state+" already", map[string]any{"state": state})
}

// declineRequest declines a request that is pending.
func (s *Store) declineRequest(ctx context.Context, u Unit, id, reason, by string) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		r, err := scanRequest(tx.QueryRow("SELECT "+requestColumns+" FROM requests WHERE unit=? AND id=?", u.ID, id))
		if err == nil && r.State != RequestPending {
			err = requestDecided(r.State)
		}
		if err != nil {
			return err
		}
		now := s.now()
		if _, err = tx.Exec("UPDATE requests SET state=?, reason=?, decided_at=?, decided_by=? WHERE id=?", RequestDeclined, reason, stamp(now), by, id); err != nil {
			return err
		}
		return audit(tx, now, u.Owner, u.ID, by, "decline", id)
	})
}

// automatic notes of an accepted request that nobody was asked.
func (s *Store) automatic(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, "UPDATE requests SET automatic=1 WHERE id=?", id)
	return err
}

// requestsSettled decides the requests of a unit that putting a version into
// use decides: that version's is accepted, those of earlier ones need no
// decision any more.
func (s *Store) requestsSettled(ctx context.Context, u Unit, number int, run, by string) ([]string, error) {
	var decided []string
	err := s.tx(ctx, func(tx *sql.Tx) error {
		now := s.now()
		rows, err := tx.Query("SELECT id FROM requests WHERE state='pending' AND unit=? AND version=?", u.ID, number)
		if err != nil {
			return err
		}
		for rows.Next() {
			var id string
			if err = rows.Scan(&id); err != nil {
				break
			}
			decided = append(decided, id)
		}
		if err = errors.Join(err, rows.Err(), rows.Close()); err != nil {
			return err
		}
		for _, id := range decided {
			if _, err = tx.Exec("UPDATE requests SET state=?, run=?, decided_at=?, decided_by=? WHERE id=?", RequestAccepted, run, stamp(now), by, id); err != nil {
				return err
			}
			if err = audit(tx, now, u.Owner, u.ID, by, "accept", id); err != nil {
				return err
			}
		}
		earlier, err := supersede(tx, "unit=? AND version<?", now, u.ID, number)
		decided = append(decided, earlier...)
		return err
	})
	return decided, err
}

// requestsKept is how many requests of a unit are remembered, requestsPending
// how many of them can be pending.
const (
	requestsKept    = 100
	requestsPending = 10
)

// RequestsPending is how many versions of a service can wait for its owner.
const RequestsPending = requestsPending

// withdraw takes a request back that nobody could be asked about, and the version
// that was stored for it unless something was done with that since. It reports
// which of the two it took: neither once the request was decided.
func (s *Store) withdraw(ctx context.Context, u Unit, r Request, revertCopy func(*sql.Tx) error) (request, version bool, err error) {
	err = s.tx(ctx, func(tx *sql.Tx) error {
		now, err := scanUnit(tx.QueryRow("SELECT "+unitColumns+" FROM units WHERE id=?", u.ID))
		if err != nil {
			return err
		}
		res, err := tx.Exec("DELETE FROM requests WHERE id=? AND state='pending'", r.ID)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n == 0 {
			return err
		}
		request = true
		if _, err = tx.Exec("DELETE FROM actions WHERE unit=? AND ref=?", u.ID, r.ID); err != nil {
			return err
		}
		if now.Last != r.Version || now.Current == r.Version || now.Activation != nil && now.Activation.Version == r.Version {
			return nil
		}
		version = true
		if err = revertCopy(tx); err != nil {
			return err
		}
		if _, err = tx.Exec("DELETE FROM versions WHERE unit=? AND number=?", u.ID, r.Version); err != nil {
			return err
		}
		// Its number is given again, and its label is free again.
		if _, err = tx.Exec("DELETE FROM version_labels WHERE unit=? AND number=?", u.ID, r.Version); err != nil {
			return err
		}
		_, err = tx.Exec("UPDATE units SET last=(SELECT coalesce(max(number),0) FROM versions WHERE unit=?) WHERE id=?", u.ID, u.ID)
		return err
	})
	s.collectSoon()
	if err != nil {
		return false, false, err
	}
	return request, version, nil
}
