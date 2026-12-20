package webunit

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/yosukeno/pogo/webservice"
)

// When something goes wrong with a service and nobody did it (it stopped and is
// not started again, it went back to the version before, putting its data back
// was cut short, or a version an Agent made was accepted and could not be put
// into use), the Agent on it is asked to look into it, in a conversation of
// its owner's (web/web_units_wake.go). What is decided here is whether it is
// asked: not when its owner switched that off, once per thing, and so many
// times a day. Its owner may ask for it all the same, on the service's page
// ("让 Agent 排查"); that is not counted.
//
// What was decided, and what came of it, is written into the audit trail, one
// line each, the notice's ID first in its detail:
//
//	wake           the Agent is asked; counts against the day's
//	wake-owner     the Agent is asked because its owner said so; not counted
//	wake-capped    not asked: the day's (its number follows) were used up
//	wake-off       not asked: its owner switched asking off
//	wake-no-agent  not asked: no Agent is on the service
//	woke           the conversation it is asked in follows
//	wake-started   the run that answers it started, in that conversation
//	wake-done      that run is over; how many requests it left follows, and
//	               "restarted" where a restart of Pogo cut it short
//	wake-skipped   nothing was asked after all: nobody needed it by then
//	wake-failed    nothing was asked: why follows (WakeAgentGone, ...)
//	wake-dropped   a "wake" that came to nothing, which no longer counts
//
// and "notice-dismissed" for a notice its owner put away from the service's
// recent ones. No table of their own: the store keeps the schema that the
// version before reads.

// How often an Agent may be asked about one service in a day.
const (
	DefaultWakesPerDay = 3
	MaxWakesPerDay     = 10
)

// wakeDay is what "a day" is for that: the last 24 hours.
const wakeDay = 24 * time.Hour

// wakeActor is who asks, in the audit trail.
const wakeActor = "pogo"

// The audit trail's actions.
const (
	actionWake        = "wake"
	actionWakeOwner   = "wake-owner"
	actionWakeCapped  = "wake-capped"
	actionWakeOff     = "wake-off"
	actionWakeNoAgent = "wake-no-agent"
	actionWoke        = "woke"
	actionWakeStarted = "wake-started"
	actionWakeDone    = "wake-done"
	actionWakeSkipped = "wake-skipped"
	actionWakeFailed  = "wake-failed"
	actionWakeDropped = "wake-dropped"
	actionDismissed   = "notice-dismissed"
)

// NoticeWake.State values.
const (
	WakeAsking  = "asking"   // asked; the conversation is not known yet
	WakeAsked   = "asked"    // in Session; the run waits for it to be free
	WakeLooking = "looking"  // the run that answers it is going, in Session
	WakeDone    = "done"     // that run is over; it left Requests
	WakeCapped  = "capped"   // not asked: the day's (Limit) were used up
	WakeOff     = "off"      // not asked: its owner switched asking off
	WakeNoAgent = "no-agent" // not asked: no Agent is on the service
	WakeSkipped = "skipped"  // not asked after all: nobody needed it by then (At)
	WakeFailed  = "failed"   // not asked: there was no conversation to ask in (Why)
)

// NoticeWake.Why values.
const (
	WakeAgentGone = "agent-gone" // the Agent is deleted, paused or another account's
	WakeBusy      = "busy"       // its conversation stayed busy
	WakeRestarted = "restarted"  // Pogo was restarted meanwhile
)

// NoticeWake is what became of asking the Agent about a notice, as its owner is
// shown it.
type NoticeWake struct {
	State   string `json:"state"`
	Session string `json:"session,omitempty"`
	// ByOwner: its owner asked for it, which was not counted.
	ByOwner bool `json:"by_owner,omitempty"`
	// Requests is how many requests the run left for the owner (WakeDone).
	Requests int `json:"requests,omitempty"`
	// Limit is the day's that were used up (WakeCapped).
	Limit int `json:"limit,omitempty"`
	// Why nothing was asked (WakeFailed, WakeSkipped), or why the run is over
	// before it ended (WakeDone, WakeRestarted).
	Why string `json:"why,omitempty"`
	// At is when it came to that (WakeSkipped).
	At *time.Time `json:"at,omitempty"`
}

// busy reports whether the Agent is being asked, or is at work on it.
func (w *NoticeWake) busy() bool {
	return w != nil && (w.State == WakeAsking || w.State == WakeAsked || w.State == WakeLooking)
}

// Wake is the Agent on a service being asked to look into something that
// became of it.
type Wake struct {
	Key      string // what it is about, once: the notice's ID
	Unit     string
	Owner    string
	Agent    string
	Name     string
	Kind     string // the notice's
	Version  int
	Restored int
	// What the two are called (label.go).
	VersionLabel, RestoredLabel string
	Reason                      *webservice.Error
	At                          time.Time
	// Build is the run whose end it is about, where it is about one: an Agent
	// that was shown how it ended knows already.
	Build string
	// Sessions are the conversations it may be asked in, in order: the one the
	// version was proposed in, then those that worked on the service, the
	// latest first. Where none of them will do, it is asked in a new one.
	Sessions []string
	// ByOwner: its owner asked for it. It is asked whatever became of the
	// service meanwhile.
	ByOwner bool
	// Last is the service's latest version when it was decided: one made since
	// means that somebody is at it.
	Last int
}

// wakes reports whether the Agent is asked about a notice of that kind. A
// service whose time is over was stopped by an administrator's rule: there is
// nothing in its source to look into.
func wakes(kind string) bool {
	return kind == NoticeGaveUp || kind == NoticeRolledBack || kind == NoticeRestoreInterrupted || kind == NoticeNotUsed
}

// wakesFor is how often the Agent on a unit may be asked in a day.
func wakesFor(c Config) int {
	if c.WakesPerDay > 0 {
		return min(c.WakesPerDay, MaxWakesPerDay)
	}
	return DefaultWakesPerDay
}

// wakeSessionsKept is how many conversations that worked on a service a Wake
// names.
const wakeSessionsKept = 5

// WakeAgents has the Agents on services asked about them, or not. A host does
// not until it is told to: whoever is told of its events asks them.
func (h *Host) WakeAgents(on bool) { h.waking.Store(on) }

// querier is a transaction, or the store's database.
type querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// wakeTx decides whether the Agent on a unit is asked about a notice, and
// writes that down. The Wake is nil where it is not asked; what the owner is
// shown of that is nil where there is nothing to show.
func (h *Host) wakeTx(tx *sql.Tx, u Unit, w Wake) (*Wake, *NoticeWake, error) {
	if !h.waking.Load() || u.State != UnitActive {
		return nil, nil, nil
	}
	ctx := context.Background()
	if known, err := wakeKnown(ctx, tx, u.ID, w.Key); err != nil || known {
		return nil, nil, err
	}
	labels, err := readLabels(ctx, tx, u.ID)
	if err != nil {
		return nil, nil, err
	}
	w.VersionLabel, w.RestoredLabel = labels.Of(w.Version), labels.Of(w.Restored)
	now := h.now()
	switch {
	case u.Agent == "":
		return nil, &NoticeWake{State: WakeNoAgent}, audit(tx, now, u.Owner, u.ID, wakeActor, actionWakeNoAgent, w.Key)
	case u.Config.NoWake:
		return nil, &NoticeWake{State: WakeOff}, audit(tx, now, u.Owner, u.ID, wakeActor, actionWakeOff, w.Key)
	}
	used, _, err := wakesUsed(ctx, tx, u.ID, now)
	if err != nil {
		return nil, nil, err
	}
	if limit := wakesFor(u.Config); used >= limit {
		return nil, &NoticeWake{State: WakeCapped, Limit: limit}, audit(tx, now, u.Owner, u.ID, wakeActor, actionWakeCapped, w.Key+" "+strconv.Itoa(limit))
	}
	sessions, err := wakeSessions(tx, u, w.Version)
	if err != nil {
		return nil, nil, err
	}
	if err = audit(tx, now, u.Owner, u.ID, wakeActor, actionWake, w.Key); err != nil {
		return nil, nil, err
	}
	w.Unit, w.Owner, w.Agent, w.Name, w.Sessions, w.Last = u.ID, u.Owner, u.Agent, u.Name, sessions, u.Last
	if w.At.IsZero() {
		w.At = now.UTC()
	}
	return &w, &NoticeWake{State: WakeAsking}, nil
}

// wakeKnown reports whether anything was decided about asking about a notice.
func wakeKnown(ctx context.Context, q querier, unit, key string) (bool, error) {
	var known int
	err := q.QueryRowContext(ctx, "SELECT count(*) FROM audit WHERE unit=? AND (action LIKE 'wake%' OR action=?) AND (detail=? OR substr(detail,1,?)=?)", unit, actionWoke, key, len(key)+1, key+" ").Scan(&known)
	return known > 0, err
}

// wakesUsed is how often the Agent on a unit was asked in the day before now,
// and when the first of those was.
func wakesUsed(ctx context.Context, q querier, unit string, now time.Time) (int, time.Time, error) {
	var n int
	var first int64
	err := q.QueryRowContext(ctx, "SELECT count(*), coalesce(min(at),0) FROM audit WHERE unit=? AND action=? AND at>?", unit, actionWake, stamp(now.Add(-wakeDay))).Scan(&n, &first)
	return n, unstamp(first), err
}

// wakeSessions are the conversations an Agent may be asked about a version of
// a unit in, in order. Which of them may be continued, and whether they are
// the owner's and the Agent's still, is for the conversations to say.
func wakeSessions(tx *sql.Tx, u Unit, version int) ([]string, error) {
	out := []string{}
	add := func(session string) {
		if session != "" && len(out) < wakeSessionsKept && !slices.Contains(out, session) {
			out = append(out, session)
		}
	}
	if version > 0 {
		var proposed string
		err := tx.QueryRow("SELECT session FROM requests WHERE unit=? AND version=? AND agent=? ORDER BY created_at DESC LIMIT 1", u.ID, version, u.Agent).Scan(&proposed)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		add(proposed)
	}
	rows, err := tx.Query("SELECT session FROM actions WHERE unit=? AND owner=? GROUP BY session ORDER BY max(at) DESC LIMIT ?", u.ID, u.Owner, wakeSessionsKept+1)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var session string
		if err = rows.Scan(&session); err != nil {
			return nil, err
		}
		add(session)
	}
	return out, rows.Err()
}

// troubled tells the owner of a version an Agent made that was accepted and
// could not be put into use, and has the Agent asked about it. One its owner
// made is theirs to look into, and they are looking. The caller has the unit's
// lock.
func (h *Host) troubled(ctx context.Context, u Unit, a *Activation, build string, why *webservice.Error) {
	// Not being put into use any more, it may keep only its record by now
	// (records.go), which says who made it all the same.
	e, err := h.entry(ctx, u, a.Version)
	if stored, ok := e.Stored(); err != nil || !ok || stored.Source != SourceAgent {
		return
	}
	// About the version: its notice is kept under its number (NoticeNotUsed).
	h.tell(ctx, u, a.Version, Notice{Kind: NoticeNotUsed, Version: a.Version, Restored: u.Current, Reason: why}, build)
}

// noticeOf reads one of a unit's notices by its ID.
func (h *Host) noticeOf(ctx context.Context, u Unit, id string) (Notice, error) {
	list, err := h.unitNotices(ctx, u, "SELECT generation,kind,version,restored,reason,at FROM notices WHERE unit=? AND at>0", u.ID)
	if err != nil {
		return Notice{}, err
	}
	for _, n := range list {
		if n.ID == id {
			return n, nil
		}
	}
	return Notice{}, fail(CodeNotFound, "no such notice")
}

// unitNotices reads a unit's notices as a query has them.
func (h *Host) unitNotices(ctx context.Context, u Unit, query string, args ...any) ([]Notice, error) {
	rows, err := h.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []Notice{}
	for rows.Next() {
		n := Notice{Name: u.Name, Agent: u.Agent}
		var generation int
		var reason string
		var at int64
		if err = rows.Scan(&generation, &n.Kind, &n.Version, &n.Restored, &reason, &at); err != nil {
			return nil, err
		}
		if reason != "" {
			if err = json.Unmarshal([]byte(reason), &n.Reason); err != nil {
				return nil, err
			}
		}
		n.identify(u.ID, generation)
		n.At = unstamp(at)
		list = append(list, n)
	}
	return list, rows.Err()
}

// WakeByOwner has the Agent on a unit asked about one of its notices because
// its owner said so ("让 Agent 排查"): whatever was decided about it before,
// whether or not asking is switched on, and without counting against the
// day's. What it is looking into already is not asked about again.
func (h *Host) WakeByOwner(ctx context.Context, owner, id, notice, by string) (Wake, error) {
	u, err := h.owned(ctx, owner, id)
	if err != nil {
		return Wake{}, err
	}
	if u.Agent == "" {
		return Wake{}, fail(CodeInvalidArgument, "no Agent is on this service")
	}
	n, err := h.noticeOf(ctx, u, notice)
	if err != nil {
		return Wake{}, err
	}
	if !wakes(n.Kind) {
		return Wake{}, fail(CodeInvalidArgument, "an Agent is not asked about this")
	}
	labels, err := h.labels(ctx, u.ID)
	if err != nil {
		return Wake{}, err
	}
	w := Wake{Key: n.ID, Unit: u.ID, Owner: u.Owner, Agent: u.Agent, Name: u.Name, Kind: n.Kind, Version: n.Version, Restored: n.Restored,
		VersionLabel: labels.Of(n.Version), RestoredLabel: labels.Of(n.Restored), Reason: n.Reason, At: n.At, ByOwner: true, Last: u.Last}
	err = h.tx(ctx, func(tx *sql.Tx) error {
		states, err := wakesOfUnit(ctx, tx, u.ID)
		if err != nil {
			return err
		}
		if states.of[n.ID].busy() {
			return fail(CodeUnitBusy, "its Agent is looking into it already")
		}
		if w.Sessions, err = wakeSessions(tx, u, n.Version); err != nil {
			return err
		}
		return audit(tx, h.now(), u.Owner, u.ID, by, actionWakeOwner, n.ID)
	})
	if err != nil {
		return Wake{}, err
	}
	return w, nil
}

// Why an Agent was not asked after all (WakeSkipped).
const (
	WakeRunning = "running" // the service runs again
	WakeNewer   = "newer"   // a version was made since
	WakeSeen    = "seen"    // the Agent was shown how the run it is about ended
	WakeOffNow  = "off"     // its owner switched asking off meanwhile
	WakeGone    = "gone"    // the service, or its Agent, is not what it was
)

// WakeWanted reports whether what an Agent is about to be asked about still
// needs it (WakeUnwanted).
func (h *Host) WakeWanted(ctx context.Context, w Wake) bool {
	return h.WakeUnwanted(ctx, w) == ""
}

// WakeUnwanted says why what an Agent is about to be asked about no longer
// needs it, "" where it does: its owner switched asking off meanwhile, somebody
// saw to it (the service runs again, or a version was made since it was
// decided), or the Agent was shown already how the run it is about ended.
// What its owner asked for is asked about as long as the Agent is on the
// service.
func (h *Host) WakeUnwanted(ctx context.Context, w Wake) string {
	u, err := h.byID(ctx, w.Unit)
	if err != nil || u.State != UnitActive || u.Owner != w.Owner || u.Agent != w.Agent || u.Agent == "" {
		return WakeGone
	}
	if w.ByOwner {
		return ""
	}
	if u.Config.NoWake {
		return WakeOffNow
	}
	if w.Build != "" && h.runShown(w.Build) {
		return WakeSeen
	}
	if w.Version > 0 && (u.Last > max(w.Last, w.Version) || w.Kind == NoticeNotUsed && u.Current == w.Version) {
		return WakeNewer
	}
	if w.Kind == NoticeGaveUp || w.Kind == NoticeRestoreInterrupted {
		if u.Activation != nil {
			return WakeNewer
		}
		st, err := h.status(ctx, u)
		if err != nil || st == nil {
			return WakeGone
		}
		if st.running() {
			return WakeRunning
		}
	}
	return ""
}

// WokeIn writes down the conversation an Agent is asked in.
func (h *Host) WokeIn(ctx context.Context, w Wake, session string) error {
	return h.wakeLine(ctx, w, actionWoke, session)
}

// WakeStarted writes down that the run that answers it started.
func (h *Host) WakeStarted(ctx context.Context, w Wake, session string) error {
	return h.wakeLine(ctx, w, actionWakeStarted, session)
}

// WakeDone writes down that the run that answers it is over, with how many
// requests made in that conversation since it started wait for the owner.
func (h *Host) WakeDone(ctx context.Context, w Wake, session string, since time.Time) (int, error) {
	n := 0
	err := h.tx(ctx, func(tx *sql.Tx) error {
		var err error
		if n, err = leftWaiting(tx, w.Owner, w.Unit, session, since); err != nil {
			return err
		}
		return audit(tx, h.now(), w.Owner, w.Unit, wakeActor, actionWakeDone, w.Key+" "+session+" "+strconv.Itoa(n))
	})
	return n, err
}

// leftWaiting counts what a run in the conversation session left for the
// owner since it started: the versions it proposed for the unit, and anything
// else it asked for (asked.go) that was kept as a request while nobody was
// there to answer.
func leftWaiting(tx *sql.Tx, owner, unit, session string, since time.Time) (int, error) {
	var versions, asks int
	if err := tx.QueryRow("SELECT count(*) FROM requests WHERE unit=? AND session=? AND created_at>=? AND state=?", unit, session, stamp(since), RequestPending).Scan(&versions); err != nil {
		return 0, err
	}
	if err := tx.QueryRow("SELECT count(*) FROM asks WHERE owner=? AND session=? AND created_at>=? AND state=?", owner, session, stamp(since), AskPending).Scan(&asks); err != nil {
		return 0, err
	}
	return versions + asks, nil
}

func (h *Host) wakeLine(ctx context.Context, w Wake, action, about string) error {
	return h.tx(ctx, func(tx *sql.Tx) error {
		return audit(tx, h.now(), w.Owner, w.Unit, wakeActor, action, w.Key+" "+about)
	})
}

// WakeDropped writes down that nothing came of asking an Agent (WakeSkipped,
// WakeFailed with why), which then does not count against the day's.
func (h *Host) WakeDropped(ctx context.Context, w Wake, state, why string) error {
	if state != WakeSkipped && state != WakeFailed {
		return fmt.Errorf("webunit: no such way for a wake to end: %q", state)
	}
	return h.tx(ctx, func(tx *sql.Tx) error {
		return dropWake(tx, h.now(), w.Owner, w.Unit, w.Key, state, why)
	})
}

func dropWake(tx *sql.Tx, now time.Time, owner, unit, key, state, why string) error {
	if _, err := tx.Exec("UPDATE audit SET action=? WHERE unit=? AND action=? AND detail=?", actionWakeDropped, unit, actionWake, key); err != nil {
		return err
	}
	detail := key
	if why != "" {
		detail += " " + why
	}
	return audit(tx, now, owner, unit, wakeActor, "wake-"+state, detail)
}

// WakesCutShort settles what a restart of Pogo cut short: an Agent that was
// being asked was not, and a run that answered a notice is over. Call it
// before Agents are asked again (WakeAgents).
func (h *Host) WakesCutShort(ctx context.Context) error {
	type last struct {
		owner, action string
		fields        []string
		at            time.Time
	}
	rows, err := h.db.QueryContext(ctx, "SELECT unit,owner,action,detail,at FROM audit WHERE action LIKE 'wake%' OR action=? ORDER BY id", actionWoke)
	if err != nil {
		return err
	}
	lasts := map[[2]string]last{}
	order := [][2]string{}
	for rows.Next() {
		var unit, owner, action, detail string
		var at int64
		if err = rows.Scan(&unit, &owner, &action, &detail, &at); err != nil {
			rows.Close()
			return err
		}
		fields := strings.Fields(detail)
		if len(fields) == 0 || action == actionWakeDropped {
			continue
		}
		key := [2]string{unit, fields[0]}
		if _, ok := lasts[key]; !ok {
			order = append(order, key)
		}
		lasts[key] = last{owner: owner, action: action, fields: fields, at: unstamp(at)}
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return err
	}
	return h.tx(ctx, func(tx *sql.Tx) error {
		now := h.now()
		for _, key := range order {
			l := lasts[key]
			switch l.action {
			case actionWake, actionWakeOwner, actionWoke:
				if err := dropWake(tx, now, l.owner, key[0], key[1], WakeFailed, WakeRestarted); err != nil {
					return err
				}
			case actionWakeStarted:
				session, n := "", 0
				if len(l.fields) > 1 {
					session = l.fields[1]
				}
				var err error
				if n, err = leftWaiting(tx, l.owner, key[0], session, l.at); err != nil {
					return err
				}
				if err := audit(tx, now, l.owner, key[0], wakeActor, actionWakeDone, key[1]+" "+session+" "+strconv.Itoa(n)+" "+WakeRestarted); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// DismissNotice puts one of a unit's notices away from its recent ones
// ("知道了"), unless its Agent is looking into it still.
func (h *Host) DismissNotice(ctx context.Context, owner, id, notice, by string) error {
	u, err := h.unit(ctx, owner, id)
	if err != nil {
		return err
	}
	n, err := h.noticeOf(ctx, u, notice)
	if err != nil {
		return err
	}
	return h.tx(ctx, func(tx *sql.Tx) error {
		states, err := wakesOfUnit(ctx, tx, u.ID)
		if err != nil {
			return err
		}
		if states.of[n.ID].busy() {
			return fail(CodeUnitBusy, "its Agent is looking into it still")
		}
		if states.dismissed[n.ID] {
			return nil
		}
		return audit(tx, h.now(), u.Owner, u.ID, by, actionDismissed, n.ID)
	})
}

// How long a notice is one of a service's recent ones, and how many are.
const (
	recentFor    = 7 * 24 * time.Hour
	recentListed = 20
)

// RecentNotices are what a unit's page lists as what happened to it lately
// ("最近的事"), newest first: its notices of the last week that its owner did
// not put away. A service whose time ran out is not among them: its state says
// so, and nobody needs to do anything about it.
func (h *Host) RecentNotices(ctx context.Context, owner, id string) ([]Notice, error) {
	u, err := h.unit(ctx, owner, id)
	if err != nil {
		return nil, err
	}
	// Those put away are left out before the list is cut: a unit keeps few notices (noticesKept).
	list, err := h.unitNotices(ctx, u, "SELECT generation,kind,version,restored,reason,at FROM notices WHERE unit=? AND at>? AND kind<>? ORDER BY at DESC, generation DESC", u.ID, stamp(h.now().Add(-recentFor)), NoticeExpired)
	if err != nil {
		return nil, err
	}
	states, err := wakesOfUnit(ctx, h.db, u.ID)
	if err != nil {
		return nil, err
	}
	out := list[:0]
	for _, n := range list {
		if states.dismissed[n.ID] {
			continue
		}
		if wakes(n.Kind) {
			n.Wake = states.of[n.ID]
		}
		if out = append(out, n); len(out) == recentListed {
			break
		}
	}
	return out, nil
}

// WakeUse is how often the Agent on a unit was asked in the last day, and,
// where that used up the day's, when it may be asked again.
type WakeUse struct {
	Used int
	Next *time.Time
}

func (h *Host) wakeUse(ctx context.Context, u Unit) (WakeUse, error) {
	now := h.now()
	used, first, err := wakesUsed(ctx, h.db, u.ID, now)
	if err != nil || used < wakesFor(u.Config) || first.IsZero() {
		return WakeUse{Used: used}, err
	}
	next := first.Add(wakeDay).UTC()
	return WakeUse{Used: used, Next: &next}, nil
}

// wakesOf fills in what became of asking about each of a list of notices.
func (s *Store) wakesOf(ctx context.Context, list []Notice) error {
	units := map[string]unitWakes{}
	for i := range list {
		n := &list[i]
		if !wakes(n.Kind) {
			continue
		}
		known, ok := units[n.Unit]
		if !ok {
			var err error
			if known, err = wakesOfUnit(ctx, s.db, n.Unit); err != nil {
				return err
			}
			units[n.Unit] = known
		}
		n.Wake = known.of[n.ID]
	}
	return nil
}

// unitWakes is what the audit trail says of a unit's notices: what became of
// asking about each, and which its owner put away.
type unitWakes struct {
	of        map[string]*NoticeWake
	dismissed map[string]bool
}

func wakesOfUnit(ctx context.Context, q querier, unit string) (unitWakes, error) {
	out := unitWakes{of: map[string]*NoticeWake{}, dismissed: map[string]bool{}}
	rows, err := q.QueryContext(ctx, "SELECT action,detail,at FROM audit WHERE unit=? AND (action LIKE 'wake%' OR action=? OR action=?) ORDER BY id", unit, actionWoke, actionDismissed)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var action, detail string
		var at int64
		if err = rows.Scan(&action, &detail, &at); err != nil {
			return out, err
		}
		fields := strings.Fields(detail)
		if len(fields) == 0 {
			continue
		}
		key, arg := fields[0], func(i int) string {
			if i < len(fields) {
				return fields[i]
			}
			return ""
		}
		number := func(i int) int { n, _ := strconv.Atoi(arg(i)); return n }
		before := out.of[key]
		byOwner := before != nil && before.ByOwner
		switch action {
		case actionWake, actionWakeOwner:
			out.of[key] = &NoticeWake{State: WakeAsking, ByOwner: action == actionWakeOwner}
		case actionWoke:
			if arg(1) != "" {
				out.of[key] = &NoticeWake{State: WakeAsked, Session: arg(1), ByOwner: byOwner}
			}
		case actionWakeStarted:
			out.of[key] = &NoticeWake{State: WakeLooking, Session: arg(1), ByOwner: byOwner}
		case actionWakeDone:
			// A run a restart cut short says so after its requests.
			out.of[key] = &NoticeWake{State: WakeDone, Session: arg(1), Requests: number(2), Why: arg(3), ByOwner: byOwner}
		case actionWakeCapped:
			out.of[key] = &NoticeWake{State: WakeCapped, Limit: number(1)}
		case actionWakeOff:
			out.of[key] = &NoticeWake{State: WakeOff}
		case actionWakeNoAgent:
			out.of[key] = &NoticeWake{State: WakeNoAgent}
		case actionWakeSkipped:
			when := unstamp(at).UTC()
			out.of[key] = &NoticeWake{State: WakeSkipped, At: &when, Why: arg(1), ByOwner: byOwner}
		case actionWakeFailed:
			out.of[key] = &NoticeWake{State: WakeFailed, Why: arg(1), ByOwner: byOwner}
		case actionDismissed:
			out.dismissed[key] = true
		}
	}
	return out, rows.Err()
}

// runsShownKept is how many runs are remembered to have been shown.
const runsShownKept = 1024

// sawRun remembers that an Agent was shown how a build run ended.
func (h *Host) sawRun(run webservice.BuildRun) {
	if run.ID == "" || !run.Over() {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	now := h.now()
	if h.shownRuns == nil {
		h.shownRuns = map[string]time.Time{}
	}
	if len(h.shownRuns) >= runsShownKept {
		for id, at := range h.shownRuns {
			if now.Sub(at) > wakeDay {
				delete(h.shownRuns, id)
			}
		}
		if len(h.shownRuns) >= runsShownKept {
			clear(h.shownRuns)
		}
	}
	h.shownRuns[run.ID] = now
}

// runShown reports whether an Agent was shown how a build run ended.
func (h *Host) runShown(id string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	_, ok := h.shownRuns[id]
	return ok
}
