package webunit

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// What an Agent asked its owner for while nobody could be asked (a run nobody
// is in: one Pogo woke it for, a scheduled task, a workflow) is not done: it is
// kept as a request that waits for its owner, who is told, and who decides on
// it in the service's panel or, back in that conversation, above its input. A
// version to put into use is kept as the version's request (requests.go); the
// rest is kept here. A request does not run out: it waits until it is decided,
// or until it is of no use any more (the service came back by itself, it was
// changed since, …), which the owner is shown until they saw it.

// States of a kept ask.
const (
	AskPending  = "pending"
	AskAccepted = "accepted"
	AskDeclined = "declined"
	// AskStale: of no use any more; Reason says why. It is shown until the
	// owner saw it (AskSeen).
	AskStale = "stale"
	AskSeen  = "seen"
)

// Why a kept ask became of no use (KeptAsk.Reason of an AskStale one).
const (
	StaleGone         = "gone"         // the service was deleted
	StaleRunning      = "running"      // it runs already
	StaleStopped      = "stopped"      // it does not run any more
	StaleRestarted    = "restarted"    // it was started again since
	StaleRecovered    = "recovered"    // it works again by itself
	StaleRenamed      = "renamed"      // it has another name since
	StaleReconfigured = "reconfigured" // its settings were changed since
	StaleFilled       = "filled"       // the secret was filled in since
	StaleAgain        = "again"        // the Agent asked for it again
)

// KeptAsk is what was asked for, as the owner is shown it. Card is the card
// it would have been asked on, under the service's name as it is now.
type KeptAsk struct {
	ID        string     `json:"id"`
	Kind      string     `json:"kind"`
	Unit      string     `json:"service_id,omitempty"`
	Agent     string     `json:"agent"`
	Session   string     `json:"session"`
	Place     string     `json:"place,omitempty"`
	Card      AskCard    `json:"card"`
	State     string     `json:"state"`
	Reason    string     `json:"reason,omitempty"`
	Failure   string     `json:"failure,omitempty"`
	CreatedAt time.Time  `json:"created_at"`
	DecidedAt *time.Time `json:"decided_at,omitempty"`
	DecidedBy string     `json:"decided_by,omitempty"`

	ask       Ask
	basis     askBasis
	owner     string
	workspace string
}

// askBasis is what an ask was made against. Once that is not so any more, the
// ask is of no use.
type askBasis struct {
	Name       string `json:"name,omitempty"`
	State      string `json:"state,omitempty"`
	Running    bool   `json:"running,omitempty"`
	Generation int    `json:"generation,omitempty"`
	Config     string `json:"config,omitempty"`
	SecretAt   int64  `json:"secret_at,omitempty"`
}

// asksPending is how many asks of a service, or new services of an Agent, can
// wait at once; asksKept how many of an account's are remembered.
const (
	asksPending = 10
	asksKept    = 200
)

const askColumns = "id,owner,agent,unit,kind,ask,card,basis,state,reason,failure,session,workspace,place,created_at,decided_at,decided_by"

func scanAsk(row scanner) (KeptAsk, error) {
	var k KeptAsk
	var ask, card, basis string
	var created, decided int64
	err := row.Scan(&k.ID, &k.owner, &k.Agent, &k.Unit, &k.Kind, &ask, &card, &basis, &k.State, &k.Reason, &k.Failure, &k.Session, &k.workspace, &k.Place, &created, &decided, &k.DecidedBy)
	if errors.Is(err, sql.ErrNoRows) {
		return k, fail(CodeNotFound, "request not found")
	}
	if err != nil {
		return k, err
	}
	k.CreatedAt = unstamp(created)
	if decided > 0 {
		at := unstamp(decided)
		k.DecidedAt = &at
	}
	if err = errors.Join(json.Unmarshal([]byte(ask), &k.ask), json.Unmarshal([]byte(card), &k.Card), json.Unmarshal([]byte(basis), &k.basis)); err != nil {
		return k, fail(CodeStoreDamaged, "a stored request cannot be read")
	}
	return k, nil
}

// askKey is what tells two asks for the same thing apart from others: the
// later one of two such takes the place of the earlier.
func askKey(a Ask) string {
	switch a.Kind {
	case AskCreate:
		return a.Kind + "\x00" + a.Website + "\x00" + strings.ToLower(a.Name)
	case AskSecret:
		return a.Kind + "\x00" + a.Secret
	}
	return a.Kind
}

// putAsk keeps an ask. One that asked for the same before and waits still is
// taken back: the newer one says it.
func putAsk(tx *sql.Tx, k KeptAsk, now time.Time) error {
	rows, err := tx.Query("SELECT "+askColumns+" FROM asks WHERE owner=? AND agent=? AND unit=? AND kind=? AND state='pending'", k.owner, k.Agent, k.Unit, k.Kind)
	if err != nil {
		return err
	}
	again := []string{}
	pending := 0
	for rows.Next() {
		other, err := scanAsk(rows)
		if err != nil {
			rows.Close()
			return err
		}
		if askKey(other.ask) == askKey(k.ask) {
			again = append(again, other.ID)
		}
	}
	if err = errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	for _, id := range again {
		if _, err = tx.Exec("UPDATE asks SET state=?, reason=?, decided_at=? WHERE id=?", AskSeen, StaleAgain, stamp(now), id); err != nil {
			return err
		}
	}
	if err = tx.QueryRow("SELECT count(*) FROM asks WHERE owner=? AND agent=? AND unit=? AND state='pending'", k.owner, k.Agent, k.Unit).Scan(&pending); err != nil {
		return err
	}
	if pending >= asksPending {
		return failWith(CodeQuotaExceeded, fmt.Sprintf("%d requests wait for the owner already; some have to be decided first", pending), map[string]any{"scope": "requests", "current": pending, "limit": asksPending})
	}
	_, err = tx.Exec("INSERT INTO asks("+askColumns+") VALUES(?,?,?,?,?,?,?,?,?,'','',?,?,?,?,0,'')",
		k.ID, k.owner, k.Agent, k.Unit, k.Kind, column(k.ask), column(k.Card), column(k.basis), AskPending, k.Session, k.workspace, k.Place, stamp(k.CreatedAt))
	if err == nil {
		_, err = tx.Exec("DELETE FROM asks WHERE owner=? AND state NOT IN ('pending','stale') AND id NOT IN (SELECT id FROM asks WHERE owner=? ORDER BY created_at DESC, id DESC LIMIT ?)", k.owner, k.owner, asksKept)
	}
	return err
}

// keepAsk keeps what nobody could be asked about for its owner, and tells them.
func (h *Host) keepAsk(ctx context.Context, w Work, a Ask, p prepared, place string) (Asked, error) {
	ctx = context.WithoutCancel(ctx)
	if a.Kind == AskActivate {
		return h.keepActivation(ctx, w, a, p, place)
	}
	k := KeptAsk{ID: randomID("wa_"), Kind: a.Kind, Unit: p.unit.ID, Agent: w.Agent, Session: w.Session, Place: place, Card: p.card, CreatedAt: h.now(),
		ask: a, owner: w.Owner, workspace: w.Workspace}
	k.Card.Message = a.Message
	if u := p.unit; u.ID != "" {
		v, err := h.view(ctx, u)
		if err != nil {
			return Asked{}, err
		}
		k.basis = askBasis{Name: u.Name, State: v.State, Running: v.Running, Generation: v.Generation, Config: orderDigest(u.Config)}
		if a.Kind == AskSecret {
			if k.basis.SecretAt, err = h.secretAt(ctx, u, a.Secret); err != nil {
				return Asked{}, err
			}
		}
	}
	err := h.tx(ctx, func(tx *sql.Tx) error {
		if err := putAsk(tx, k, k.CreatedAt); err != nil {
			return err
		}
		return audit(tx, k.CreatedAt, w.Owner, k.Unit, w.Agent, "ask-kept", a.Kind+" "+k.ID)
	})
	if err != nil {
		return Asked{}, err
	}
	h.tellAsked(k)
	if p.unit.ID != "" {
		h.changed(p.unit)
	}
	return Asked{Kind: a.Kind, Answer: AnswerPending, Unit: p.unit, Request: k.ID}, nil
}

// keepActivation keeps a version to put into use as the version's request, as
// a proposed one is kept.
func (h *Host) keepActivation(ctx context.Context, w Work, a Ask, p prepared, place string) (Asked, error) {
	u := p.unit
	v, err := h.version(ctx, u.ID, p.card.Version) // as prepareActivate found it
	if err != nil {
		return Asked{}, err
	}
	r := Request{ID: randomID("wr_"), Unit: u.ID, Version: v.Number, Base: v.Base, Current: u.Current, Agent: w.Agent, Session: w.Session, Message: a.Message,
		CreatedBy: u.CreatedBy, Away: true, Place: place, Changes: []Changed{}}
	if r.Message == "" {
		r.Message = v.Note
	}
	if p.card.Files != nil {
		r.Files, r.Changes = *p.card.Files, p.card.Changes
	}
	if v.BuildID != "" {
		if run, err := h.services.BuildRun(h.scope(u), v.BuildID); err == nil && run.Tests != nil {
			r.Tests = testsOf(run)
		}
	}
	var superseded []string
	err = h.tx(ctx, func(tx *sql.Tx) error {
		r.CreatedAt = h.now()
		// Waiting for its owner keeps it whole; it has to be whole still.
		var whole int
		if err := tx.QueryRow("SELECT count(*) FROM versions WHERE unit=? AND number=?", u.ID, v.Number).Scan(&whole); err != nil || whole == 0 {
			return errors.Join(err, fail(CodeVersionRecordOnly, "only the record of "+v.Label+" is kept: its files were let go just now"))
		}
		var err error
		if superseded, err = putRequest(tx, r); err != nil {
			return err
		}
		return audit(tx, r.CreatedAt, w.Owner, u.ID, w.Agent, "ask-kept", fmt.Sprintf("activate %d %s", r.Version, r.ID))
	})
	if err != nil {
		return Asked{}, err
	}
	h.tellDecided(superseded...)
	h.tellProposed(u, r)
	h.changed(u)
	return Asked{Kind: a.Kind, Answer: AnswerPending, Unit: u, Request: r.ID}, nil
}

// secretAt is when a service's secret was last given a value, in ms, zero
// for one that has none.
func (h *Host) secretAt(ctx context.Context, u Unit, name string) (int64, error) {
	secrets, err := h.secrets(ctx, u)
	if err != nil {
		return 0, err
	}
	for _, s := range secrets {
		if s.Name == name && !s.Lost && !s.UpdatedAt.IsZero() {
			return stamp(s.UpdatedAt), nil
		}
	}
	return 0, nil
}

// AskFilter says whose kept asks are listed.
type AskFilter struct {
	// Unit lists a service's that wait, or are stale and were not seen.
	Unit string
	// Creates lists the new services that wait to be made, of Agent or of
	// every Agent.
	Creates bool
	Agent   string
	// Session lists a conversation's, of every state, newest first.
	Session string
}

// askListed is how many of a conversation's are listed.
const askListed = 50

// KeptAsks lists an account's kept asks. One that waits and is of no use any
// more is found so here.
func (h *Host) KeptAsks(ctx context.Context, owner string, f AskFilter) ([]KeptAsk, error) {
	var where string
	args := []any{owner}
	switch {
	case f.Unit != "":
		if _, err := h.owned(ctx, owner, f.Unit); err != nil {
			return nil, err
		}
		where, args = "unit=? AND state IN ('pending','stale') ORDER BY created_at DESC, id DESC", append(args, f.Unit)
	case f.Creates:
		where, args = "unit='' AND kind='create' AND state IN ('pending','stale') AND (?='' OR agent=?) ORDER BY created_at DESC, id DESC", append(args, f.Agent, f.Agent)
	case f.Session != "":
		where, args = fmt.Sprintf("session=? ORDER BY created_at DESC, id DESC LIMIT %d", askListed), append(args, f.Session)
	default:
		return nil, fail(CodeInvalidArgument, "name a service, a conversation, or the new services")
	}
	rows, err := h.db.QueryContext(ctx, "SELECT "+askColumns+" FROM asks WHERE owner=? AND "+where, args...)
	if err != nil {
		return nil, err
	}
	asks := []KeptAsk{}
	for rows.Next() {
		k, err := scanAsk(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		asks = append(asks, k)
	}
	if err = errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	for i := range asks {
		if err = h.lookOver(ctx, &asks[i]); err != nil {
			return nil, err
		}
	}
	return asks, nil
}

// lookOver finds whether an ask that waits is of any use still, and gives its
// card the service's name as it is now.
func (h *Host) lookOver(ctx context.Context, k *KeptAsk) error {
	if k.Unit == "" {
		return nil
	}
	u, err := h.owned(ctx, k.owner, k.Unit)
	gone := codeOf(err) == CodeNotFound || err == nil && u.State != UnitActive
	if err != nil && !gone {
		return err
	}
	if !gone {
		k.Card.Name = u.Name
	}
	if k.State != AskPending {
		return nil
	}
	reason := StaleGone
	if !gone {
		if reason, err = h.staleness(ctx, *k, u); err != nil || reason == "" {
			return err
		}
	}
	return h.settleAsk(ctx, k, AskPending, AskStale, reason, "", "")
}

// staleness says why an ask that waits is of no use any more, "" while it is.
func (h *Host) staleness(ctx context.Context, k KeptAsk, u Unit) (string, error) {
	v, err := h.view(ctx, u)
	if err != nil {
		return "", err
	}
	b := k.basis
	switch k.Kind {
	case AskStart:
		if v.Running {
			return StaleRunning, nil
		}
	case AskStop:
		if !v.Running {
			return StaleStopped, nil
		}
	case AskRestart:
		switch {
		case v.Generation != b.Generation && v.Running:
			return StaleRestarted, nil
		case b.Running && !v.Running:
			return StaleStopped, nil
		case b.State != "ready" && v.State == "ready":
			return StaleRecovered, nil
		}
	case AskRename:
		if u.Name != b.Name {
			return StaleRenamed, nil
		}
	case AskConfigure:
		if orderDigest(u.Config) != b.Config {
			return StaleReconfigured, nil
		}
	case AskSecret:
		at, err := h.secretAt(ctx, u, k.ask.Secret)
		if err != nil {
			return "", err
		}
		if at > b.SecretAt {
			return StaleFilled, nil
		}
	}
	return "", nil
}

// settleAsk moves an ask from one state to the next, unless it was moved since.
func (h *Host) settleAsk(ctx context.Context, k *KeptAsk, from, to, reason, failure, by string) error {
	now := h.now()
	res, err := h.db.ExecContext(ctx, "UPDATE asks SET state=?, reason=?, failure=?, decided_at=?, decided_by=? WHERE id=? AND state=?", to, reason, failure, stamp(now), by, k.ID, from)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		if err == nil {
			// Moved meanwhile: as it is now.
			fresh, err := scanAsk(h.db.QueryRowContext(ctx, "SELECT "+askColumns+" FROM asks WHERE id=?", k.ID))
			if err == nil {
				fresh.Card.Name = k.Card.Name
				*k = fresh
			}
			return err
		}
		return err
	}
	k.State, k.Reason, k.Failure, k.DecidedAt, k.DecidedBy = to, reason, failure, &now, by
	return nil
}

// AskDecision is what an owner decided of a kept ask.
type AskDecision struct {
	Accept bool
	// Seen: the owner saw that it is of no use any more.
	Seen bool
	// Reason is what they wrote with a refusal.
	Reason string
	// Name is a new service's, as they changed it.
	Name string
	// Value is the secret's, as they typed it. It goes into the service's
	// secrets and nowhere else.
	Value string
	By    string
}

// DecideAsk decides a kept ask: does it on a yes, as it would have been done
// on its card. One that is of no use any more is not done; one that cannot be
// done waits on, with why.
func (h *Host) DecideAsk(ctx context.Context, owner, id string, d AskDecision) (KeptAsk, error) {
	done, err := h.orders.lock(ctx, "\x00"+id)
	if err != nil {
		return KeptAsk{}, err
	}
	defer done()
	k, err := scanAsk(h.db.QueryRowContext(ctx, "SELECT "+askColumns+" FROM asks WHERE owner=? AND id=?", owner, id))
	if err != nil {
		return KeptAsk{}, err
	}
	if err = h.lookOver(ctx, &k); err != nil {
		return KeptAsk{}, err
	}
	switch {
	case d.Seen && k.State == AskStale:
		return k, h.settleAsk(ctx, &k, AskStale, AskSeen, k.Reason, "", d.By)
	case k.State != AskPending:
		return k, failWith(CodeRequestDecided, "this request is "+k.State+" already", map[string]any{"state": k.State, "reason": k.Reason})
	case d.Seen:
		return k, fail(CodeInvalidArgument, "only a request that is of no use any more is set aside as seen")
	case !d.Accept:
		reason, err := cleanNote(d.Reason)
		if err != nil {
			return k, err
		}
		if err = h.settleAsk(ctx, &k, AskPending, AskDeclined, asNote(reason), "", d.By); err == nil {
			h.askDecided(k)
		}
		return k, err
	}
	a, w := k.ask, Work{Owner: owner, Agent: k.Agent, Session: k.Session, Workspace: k.workspace, By: d.By}
	if a.Kind == AskCreate && strings.TrimSpace(d.Name) != "" {
		a.Name = d.Name
	}
	asked := h.now()
	if a.Kind == AskSecret {
		if d.Value == "" {
			return k, failWith(CodeInvalidArgument, "the secret's value is missing", map[string]any{"field": "value"})
		}
		if _, err := h.SetSecret(ctx, owner, k.Unit, a.Secret, d.Value, d.By); err != nil {
			return k, err
		}
	}
	p, err := h.prepareAsk(ctx, w, a)
	if err == nil && p.unneeded != "" {
		reason := StaleRunning
		if a.Kind == AskStop {
			reason = StaleStopped
		}
		err = h.settleAsk(ctx, &k, AskPending, AskStale, reason, "", d.By)
		return k, errors.Join(err, failWith(CodeRequestDecided, "this request is of no use any more: "+p.unneeded, map[string]any{"state": AskStale, "reason": reason}))
	}
	var out Asked
	if err == nil {
		out, err = p.do(context.WithoutCancel(ctx), asked)
		if err == nil && out.Failure != nil {
			err = out.Failure
		}
	}
	if err != nil {
		refused := asError(err)
		if refused == nil {
			return k, err
		}
		_, _ = h.db.ExecContext(ctx, "UPDATE asks SET failure=? WHERE id=? AND state='pending'", clip(refused.Message, 500), k.ID)
		k.Failure = refused.Message
		return k, err
	}
	if out.Unit.ID != "" && k.Unit == "" {
		_, _ = h.db.ExecContext(ctx, "UPDATE asks SET unit=? WHERE id=?", out.Unit.ID, k.ID)
		k.Unit = out.Unit.ID
	}
	if err = h.settleAsk(ctx, &k, AskPending, AskAccepted, "", "", d.By); err != nil {
		return k, err
	}
	if out.Unit.ID != "" {
		k.Card.Name = out.Unit.Name
		h.changed(out.Unit)
	}
	h.askDecided(k)
	return k, nil
}

// askDecided tells whoever looks at the service that one of its asks was
// decided.
func (h *Host) askDecided(k KeptAsk) {
	if k.Unit == "" {
		return
	}
	if u, err := h.byID(context.Background(), k.Unit); err == nil {
		h.changed(u)
	}
}

// askCounts counts the asks of a unit its owner has not decided, and those of
// no use any more that they have not seen.
func (s *Store) askCounts(ctx context.Context, unit string) (pending, stale int, err error) {
	err = s.db.QueryRowContext(ctx, "SELECT count(CASE WHEN state=? THEN 1 END), count(CASE WHEN state=? THEN 1 END) FROM asks WHERE unit=?", AskPending, AskStale, unit).Scan(&pending, &stale)
	return pending, stale, err
}

// ---- telling the owner ----

// NoticeAsked is the kind of notice an owner gets of what an Agent asked for
// while nobody could be asked: it waits for them. Notice.Ask is what.
const NoticeAsked = "asked"

// tellAsked tells the owner of an ask that waits for them.
func (h *Host) tellAsked(k KeptAsk) {
	notice := askNotice(k)
	h.mu.Lock()
	defer h.mu.Unlock()
	h.tellLocked(Event{Unit: k.Unit, Owner: k.owner, Agent: k.Agent, Notice: &notice})
}

func askNotice(k KeptAsk) Notice {
	return Notice{ID: "ask-" + k.ID, Unit: k.Unit, Name: k.Card.Name, Agent: k.Agent, Kind: NoticeAsked, Ask: k.Kind, At: k.CreatedAt}
}

// noticesWaiting is how many of the requests that wait are listed as notices.
const noticesWaiting = 20

// WaitingNotices lists, as notices, what waits for an account's decision
// without anybody having been asked about it, newest first: of all its
// services, or of those on one Agent.
func (h *Host) WaitingNotices(ctx context.Context, owner string, agent *string) ([]Notice, error) {
	out := []Notice{}
	if owner == "" {
		return out, nil
	}
	filter, args := "", []any{owner, RequestPending}
	if agent != nil {
		filter, args = " AND u.agent=?", append(args, *agent)
	}
	rows, err := h.db.QueryContext(ctx, fmt.Sprintf("SELECT r.id,r.unit,r.version,r.created_at,u.name,u.agent,"+labelColumn("r.unit", "r.version")+" FROM requests r JOIN units u ON u.id=r.unit WHERE u.owner=? AND r.state=? AND r.away=1%s ORDER BY r.created_at DESC LIMIT %d", filter, noticesWaiting), args...)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var n Notice
		var request string
		var at int64
		if err = rows.Scan(&request, &n.Unit, &n.Version, &at, &n.Name, &n.Agent, &n.VersionLabel); err != nil {
			rows.Close()
			return nil, err
		}
		n.VersionLabel = labelOr(n.VersionLabel, n.Version)
		n.ID, n.Kind, n.At = "request-"+request, NoticeProposed, unstamp(at)
		out = append(out, n)
	}
	if err = errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	filter, args = "", []any{owner, AskPending}
	if agent != nil {
		filter, args = " AND agent=?", append(args, *agent)
	}
	rows, err = h.db.QueryContext(ctx, fmt.Sprintf("SELECT "+askColumns+" FROM asks WHERE owner=? AND state=?%s ORDER BY created_at DESC LIMIT %d", filter, noticesWaiting), args...)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		k, err := scanAsk(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, askNotice(k))
	}
	if err = errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	slices.SortFunc(out, func(a, b Notice) int { return b.At.Compare(a.At) })
	return out, nil
}

// SessionRequests lists the versions an Agent proposed in a conversation while
// nobody could be asked, newest first, of every state.
func (h *Host) SessionRequests(ctx context.Context, owner, session string) ([]Request, map[string]string, error) {
	rows, err := h.db.QueryContext(ctx, fmt.Sprintf("SELECT r.%s, u.name FROM requests r JOIN units u ON u.id=r.unit WHERE u.owner=? AND u.state=? AND r.session=? AND r.away=1 ORDER BY r.created_at DESC LIMIT %d",
		strings.ReplaceAll(requestColumns, ",", ",r."), askListed), owner, UnitActive, session)
	if err != nil {
		return nil, nil, err
	}
	out, names := []Request{}, map[string]string{}
	for rows.Next() {
		var name string
		r, err := scanRequest(scannerFunc(func(dest ...any) error { return rows.Scan(append(dest, &name)...) }))
		if err != nil {
			rows.Close()
			return nil, nil, err
		}
		out, names[r.Unit] = append(out, r), name
	}
	return out, names, errors.Join(rows.Err(), rows.Close())
}

// scannerFunc is a scanner made of a function.
type scannerFunc func(dest ...any) error

func (f scannerFunc) Scan(dest ...any) error { return f(dest...) }
