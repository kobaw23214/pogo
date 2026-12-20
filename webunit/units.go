package webunit

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/yosukeno/pogo/webservice"
)

// Unit.Origin values: how the unit came about.
const (
	OriginNew    = "new"    // from a skeleton
	OriginImport = "import" // from a package
	OriginKeep   = "keep"   // a conversation's website that was kept
)

// Unit.State values. A unit that is being kept or deleted has an intent on
// disk that is finished the next time the store is opened.
const (
	UnitActive   = "active"
	UnitKeeping  = "keeping"
	UnitDeleting = "deleting"
)

// Unit is a service unit as it is stored. Owner is the account's key as
// webservice records have it, Session the session column of the unit's
// records: "unit:<id>", or the conversation it was kept from.
type Unit struct {
	ID      string
	Owner   string
	Agent   string
	Name    string
	Slot    string
	Session string
	Service string // the service's ID, once it has one
	Origin  string
	State   string
	// Current is the version that is in use, or would be if the service were
	// started, and Previous the one that was before it. Last is the highest
	// version number ever given.
	Current    int
	Previous   int
	Last       int
	Config     Config
	Failure    *webservice.Error // why the last order started nothing
	Activation *Activation       // a version that is being put into use
	CreatedAt  time.Time
	CreatedBy  string
	UpdatedAt  time.Time
}

// Config is what the unit sets for itself: plain variables, over the
// manifest's, and resources. Neither belongs to a version.
type Config struct {
	Env       map[string]string        `json:"env,omitempty"`
	Resources webservice.ServiceConfig `json:"resources,omitzero"`
	// SwapWhenTested puts a version an Agent proposes into use without asking,
	// when tests of exactly that source ran and all passed.
	SwapWhenTested bool `json:"swap_when_tested,omitempty"`
	// AgentRestart lets the service's Agent restart it without asking: its
	// owner allowed that beforehand (asks.go).
	AgentRestart bool `json:"agent_restart,omitempty"`
	// NoWake keeps the Agent on it from being asked to look into what went
	// wrong with it (wake.go), and WakesPerDay is how often it may be asked in
	// a day, zero for DefaultWakesPerDay.
	NoWake      bool `json:"no_wake,omitempty"`
	WakesPerDay int  `json:"wakes_per_day,omitempty"`
}

// Activation is a version being put into use, until it answers or is given up.
type Activation struct {
	Version   int       `json:"version"`
	Operation string    `json:"operation"`
	Starting  int       `json:"generation"` // the generation that runs it
	At        time.Time `json:"at"`
	By        string    `json:"by,omitempty"`
}

// Version.Source values: where a version came from.
const (
	SourceNew    = "new"
	SourceImport = "import"
	SourceKeep   = "keep"
	SourceEdit   = "edit"
	SourceAgent  = "agent" // a working copy that an Agent proposed
	SourceCopy   = "copy"  // an earlier version stored again as the newest one
)

// Version is one version of a unit's source. Result is the build result made
// of it, once there is one.
type Version struct {
	vid    int64
	Unit   string
	Number int
	// Label is what it is called (label.go).
	Label     string
	Base      int
	Source    string
	Note      string
	Digest    string
	Files     int
	Bytes     int64
	Added     int
	Modified  int
	Deleted   int
	Manifest  Manifest
	CreatedAt time.Time
	CreatedBy string
	ReadyAt   time.Time // when it first answered its health check
	Outcome   *Outcome
	Result    *webservice.ArtifactRef
	BuildID   string // the newest run that read its source
}

// Outcome is how putting a version into use last went: "ready", "failed", or
// "rolled-back" when it failed and the manager started the version that last
// worked again, which is Restored.
type Outcome struct {
	State    string            `json:"state"`
	At       time.Time         `json:"at"`
	Error    *webservice.Error `json:"error,omitempty"`
	Restored int               `json:"restored,omitempty"`
	// WaitedSeconds is how long the version was given to answer, DownSeconds how
	// long nothing did.
	WaitedSeconds float64 `json:"waited_seconds,omitempty"`
	DownSeconds   float64 `json:"down_seconds,omitempty"`
	// BuildID is the build run that failed, Excerpt the last of what it printed.
	BuildID string `json:"build_id,omitempty"`
	Excerpt string `json:"excerpt,omitempty"`
}

// newVersion is a version to be stored. Base is the version it was made from,
// zero for none. Label is what it is to be called, empty for the next one of
// the day (label.go).
type newVersion struct {
	tree     Tree
	manifest Manifest
	base     int
	source   string
	note     string
	label    string
	by       string
	against  Tree     // what the counts of changed files are taken against
	held     []func() // versions kept whole until it is stored, let go of before what is kept is settled
}

const unitColumns = "id,owner,agent,name,slot,session,service,origin,state,current,previous,last,config,failure,activation,created_at,created_by,updated_at"

type scanner interface{ Scan(...any) error }

func scanUnit(row scanner) (Unit, error) {
	var u Unit
	var config, failure, activation string
	var created, updated int64
	err := row.Scan(&u.ID, &u.Owner, &u.Agent, &u.Name, &u.Slot, &u.Session, &u.Service, &u.Origin, &u.State, &u.Current, &u.Previous, &u.Last, &config, &failure, &activation, &created, &u.CreatedBy, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return u, notFound()
	}
	if err != nil {
		return u, err
	}
	u.CreatedAt, u.UpdatedAt = unstamp(created), unstamp(updated)
	for _, kept := range []struct {
		text string
		into any
	}{{config, &u.Config}, {failure, &u.Failure}, {activation, &u.Activation}} {
		if kept.text == "" {
			continue
		}
		if err = json.Unmarshal([]byte(kept.text), kept.into); err != nil {
			return u, fail(CodeStoreDamaged, "a stored service cannot be read")
		}
	}
	return u, nil
}

// column is how a value is kept in a text column: empty when there is none.
func column(v any) string {
	switch v := v.(type) {
	case *webservice.Error:
		if v == nil {
			return ""
		}
	case *Activation:
		if v == nil {
			return ""
		}
	case *Tests:
		if v == nil {
			return ""
		}
	case *Outcome:
		if v == nil {
			return ""
		}
	}
	data, _ := json.Marshal(v)
	return string(data)
}

// unit reads a unit for its owner. One of another account is not there.
func (s *Store) unit(ctx context.Context, owner, id string) (Unit, error) {
	u, err := scanUnit(s.db.QueryRowContext(ctx, "SELECT "+unitColumns+" FROM units WHERE id=? AND owner=?", id, owner))
	if err == nil && owner == "" {
		return Unit{}, notFound()
	}
	return u, err
}

// byID reads a unit for the host itself.
func (s *Store) byID(ctx context.Context, id string) (Unit, error) {
	return scanUnit(s.db.QueryRowContext(ctx, "SELECT "+unitColumns+" FROM units WHERE id=?", id))
}

// units lists an account's units, or those on one Agent, in the order they
// were made.
func (s *Store) units(ctx context.Context, owner string, agent *string) ([]Unit, error) {
	query, args := "SELECT "+unitColumns+" FROM units WHERE owner=?", []any{owner}
	if agent != nil {
		query, args = query+" AND agent=?", append(args, *agent)
	}
	return s.list(ctx, query+" ORDER BY created_at, id", args...)
}

func (s *Store) list(ctx context.Context, query string, args ...any) ([]Unit, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	units := []Unit{}
	for rows.Next() {
		u, err := scanUnit(rows)
		if err != nil {
			return nil, err
		}
		units = append(units, u)
	}
	return units, rows.Err()
}

// count is how many units an account has. One that is being deleted does not
// take a place.
func count(tx *sql.Tx, owner string) (int, error) {
	var n int
	err := tx.QueryRow("SELECT count(*) FROM units WHERE owner=? AND state<>?", owner, UnitDeleting).Scan(&n)
	return n, err
}

// Count is how many units an account has.
func (s *Store) Count(ctx context.Context, owner string) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, "SELECT count(*) FROM units WHERE owner=? AND state<>?", owner, UnitDeleting).Scan(&n)
	return n, err
}

// create stores a new unit, with its first version if it has one. limit is how
// many units the account may have.
func (s *Store) create(ctx context.Context, u Unit, first *newVersion, from *staged, limit int) (Unit, error) {
	now := s.now()
	u.CreatedAt, u.UpdatedAt = now.UTC().Truncate(time.Millisecond), now.UTC().Truncate(time.Millisecond)
	if first != nil {
		s.gc.RLock()
		defer s.gc.RUnlock()
		if err := s.objects.adopt(ctx, first.tree, from); err != nil {
			return Unit{}, err
		}
		u.Current, u.Last = 1, 1
	}
	err := s.tx(ctx, func(tx *sql.Tx) error {
		n, err := count(tx, u.Owner)
		if err != nil {
			return err
		}
		if n >= limit {
			return failWith(CodeQuotaExceeded, "Your account has reached its limit of standing services. Delete one or ask an administrator to increase the limit.", map[string]any{"scope": "services", "current": n, "limit": limit})
		}
		if _, err = tx.Exec("INSERT INTO units("+unitColumns+") VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)",
			u.ID, u.Owner, u.Agent, u.Name, u.Slot, u.Session, u.Service, u.Origin, u.State, u.Current, u.Previous, u.Last, column(u.Config), column(u.Failure), column(u.Activation), stamp(u.CreatedAt), u.CreatedBy, stamp(u.UpdatedAt)); err != nil {
			return err
		}
		if first != nil {
			if err = s.insertVersion(tx, u, 1, *first, now); err != nil {
				return err
			}
		}
		return audit(tx, now, u.Owner, u.ID, u.CreatedBy, "create", u.Origin)
	})
	if err != nil {
		s.collectSoon() // what was put in the store for it is not needed
		return Unit{}, err
	}
	return u, nil
}

func (s *Store) insertVersion(tx *sql.Tx, u Unit, number int, v newVersion, now time.Time) error {
	added, modified, deleted := 0, 0, 0
	for _, change := range Compare(v.against, v.tree) {
		switch change.Status {
		case Added:
			added++
		case Modified:
			modified++
		default:
			deleted++
		}
	}
	res, err := tx.Exec("INSERT INTO versions(unit,number,base,source,note,digest,files,bytes,added,modified,deleted,manifest,created_at,created_by,ready_at,outcome,build_id,result_digest,result_entry) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,0,'','','','')",
		u.ID, number, v.base, v.source, v.note, v.tree.Digest(), len(v.tree), v.tree.Bytes(), added, modified, deleted, column(v.manifest), stamp(now), v.by)
	if err != nil {
		return err
	}
	vid, err := res.LastInsertId()
	if err != nil {
		return err
	}
	if _, err = labelVersion(context.Background(), tx, u.ID, number, v.label, now); err != nil {
		return err
	}
	insert, err := tx.Prepare("INSERT INTO version_files(vid,path,hash,size,exec,text,mtime) VALUES(?,?,?,?,?,?,?)")
	if err != nil {
		return err
	}
	defer insert.Close()
	for _, f := range v.tree {
		if _, err = insert.Exec(vid, f.Path, f.Hash[:], f.Size, f.Exec, f.Text, f.Time.Unix()); err != nil {
			return err
		}
	}
	// What the account keeps is counted with this version in: distinct content,
	// however many versions have it.
	var kept int64
	if err = tx.QueryRow("SELECT coalesce(sum(size),0) FROM (SELECT DISTINCT f.hash, f.size FROM version_files f JOIN versions v ON v.vid=f.vid JOIN units u ON u.id=v.unit WHERE u.owner=?)", u.Owner).Scan(&kept); err != nil {
		return err
	}
	if kept > s.limits.OwnerBytes {
		return failWith(CodeStorageQuota, "the source your account keeps would grow to "+size(kept)+", more than the "+size(s.limits.OwnerBytes)+" it may have. Delete a service, or versions by deleting the services they belong to, and try again", map[string]any{"limit": s.limits.OwnerBytes, "bytes": kept})
	}
	return nil
}

// addVersion stores a unit's next version and returns its number. When latest
// is not zero the newest version must still be that one. What then does is
// stored with the version or not at all.
func (s *Store) addVersion(ctx context.Context, owner, id string, latest int, v newVersion, from *staged, then func(tx *sql.Tx, number int, now time.Time) error) (int, error) {
	s.gc.RLock()
	defer s.gc.RUnlock()
	if err := s.objects.adopt(ctx, v.tree, from); err != nil {
		return 0, err
	}
	number, now := 0, s.now()
	trimmed := false
	err := s.tx(ctx, func(tx *sql.Tx) error {
		u, err := scanUnit(tx.QueryRow("SELECT "+unitColumns+" FROM units WHERE id=? AND owner=?", id, owner))
		if err != nil {
			return err
		}
		if u.State == UnitDeleting {
			return fail(CodeUnitDeleting, "this service is being deleted")
		}
		if latest != 0 && u.Last != latest {
			labels, err := readLabels(ctx, tx, u.ID)
			if err != nil {
				return err
			}
			return staleVersion(labels, latest, u.Last, map[string]any{})
		}
		number = u.Last + 1
		if err = s.insertVersion(tx, u, number, v, now); err != nil {
			return err
		}
		current := u.Current
		if current == 0 {
			current = number // the first source of a unit that had none
		}
		if _, err = tx.Exec("UPDATE units SET last=?, current=?, updated_at=? WHERE id=?", number, current, stamp(now), id); err != nil {
			return err
		}
		if err = audit(tx, now, owner, id, v.by, "version", fmt.Sprintf("%d %s", number, v.source)); err != nil {
			return err
		}
		if then != nil {
			if err = then(tx, number, now); err != nil {
				return err
			}
		}
		// After what then did: a version it asked its owner about is whole. What
		// was held for it is in it now, as far as it is still needed.
		for _, release := range v.held {
			release()
		}
		u.Last, u.Current = number, current
		trimmed, err = s.trim(tx, u)
		return err
	})
	if err != nil || trimmed {
		s.collectSoon()
	}
	if err != nil {
		return 0, err
	}
	return number, nil
}

var versionColumns = "vid,unit,number,base,source,note,digest,files,bytes,added,modified,deleted,manifest,created_at,created_by,ready_at,outcome,build_id,result_digest,result_entry," +
	"coalesce((SELECT run FROM runs WHERE runs.unit=versions.unit AND runs.version=versions.number AND built<>0 ORDER BY at DESC, run LIMIT 1),'')," +
	labelColumn("versions.unit", "versions.number")

func scanVersion(row scanner) (Version, error) {
	var v Version
	var manifest, outcome string
	var created, ready int64
	var result webservice.ArtifactRef
	err := row.Scan(&v.vid, &v.Unit, &v.Number, &v.Base, &v.Source, &v.Note, &v.Digest, &v.Files, &v.Bytes, &v.Added, &v.Modified, &v.Deleted, &manifest, &created, &v.CreatedBy, &ready, &outcome, &result.BuildID, &result.Digest, &result.Entry, &v.BuildID, &v.Label)
	if errors.Is(err, sql.ErrNoRows) {
		return v, fail(CodeNotFound, "version not found")
	}
	if err != nil {
		return v, err
	}
	if v.Label == "" {
		v.Label = legacyLabel(v.Number).String()
	}
	v.CreatedAt, v.ReadyAt = unstamp(created), unstamp(ready)
	if err = json.Unmarshal([]byte(manifest), &v.Manifest); err != nil {
		return v, fail(CodeStoreDamaged, "a stored version cannot be read")
	}
	if outcome != "" {
		if err = json.Unmarshal([]byte(outcome), &v.Outcome); err != nil {
			return v, fail(CodeStoreDamaged, "a stored version cannot be read")
		}
	}
	if result.Digest != "" {
		v.Result = &result
	}
	return v, nil
}

func (s *Store) version(ctx context.Context, unit string, number int) (Version, error) {
	return scanVersion(s.db.QueryRowContext(ctx, "SELECT "+versionColumns+" FROM versions WHERE unit=? AND number=?", unit, number))
}

// versions lists a unit's versions, newest first.
func (s *Store) versions(ctx context.Context, unit string) ([]Version, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT "+versionColumns+" FROM versions WHERE unit=? ORDER BY number DESC", unit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	versions := []Version{}
	for rows.Next() {
		v, err := scanVersion(rows)
		if err != nil {
			return nil, err
		}
		versions = append(versions, v)
	}
	return versions, rows.Err()
}

// tree reads a version's files.
func (s *Store) tree(ctx context.Context, v Version) (Tree, error) {
	return readVersionTree(ctx, s.db, v)
}

func readVersionTree(ctx context.Context, q interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}, v Version) (Tree, error) {
	rows, err := q.QueryContext(ctx, "SELECT path,hash,size,exec,text,mtime FROM version_files WHERE vid=? ORDER BY path", v.vid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	tree := make(Tree, 0, v.Files)
	for rows.Next() {
		var f File
		var sum []byte
		var mtime int64
		if err = rows.Scan(&f.Path, &sum, &f.Size, &f.Exec, &f.Text, &mtime); err != nil {
			return nil, err
		}
		copy(f.Hash[:], sum)
		f.Time = time.Unix(mtime, 0).UTC()
		tree = append(tree, f)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	tree.sort() // by bytes, whatever order the database compares in
	if len(tree) != v.Files || tree.Digest() != v.Digest {
		return nil, fail(CodeStoreDamaged, fmt.Sprintf("the file list of version %d is damaged", v.Number))
	}
	return tree, nil
}

// update changes a unit in one transaction. Where that changes the version in
// use, the one before it or the one being put into use, a version that is not
// needed whole any more keeps only its record (records.go).
func (s *Store) update(ctx context.Context, id string, change func(*Unit) error) (Unit, error) {
	return s.updateTx(ctx, id, func(_ *sql.Tx, u *Unit) error { return change(u) })
}

// updateTx is update for a change that reads what it rests on in the same
// transaction.
func (s *Store) updateTx(ctx context.Context, id string, change func(*sql.Tx, *Unit) error) (Unit, error) {
	var u Unit
	trimmed := false
	err := s.tx(ctx, func(tx *sql.Tx) error {
		var err error
		if u, err = scanUnit(tx.QueryRow("SELECT "+unitColumns+" FROM units WHERE id=?", id)); err != nil {
			return err
		}
		was := u
		if err = change(tx, &u); err != nil {
			return err
		}
		if u.Current != was.Current && was.Current > 0 {
			u.Previous = was.Current
		}
		u.UpdatedAt = s.now().UTC().Truncate(time.Millisecond)
		_, err = tx.Exec("UPDATE units SET agent=?,name=?,session=?,service=?,state=?,current=?,previous=?,config=?,failure=?,activation=?,updated_at=? WHERE id=?",
			u.Agent, u.Name, u.Session, u.Service, u.State, u.Current, u.Previous, column(u.Config), column(u.Failure), column(u.Activation), stamp(u.UpdatedAt), id)
		if err == nil && (u.Current != was.Current || u.Previous != was.Previous || u.activating() != was.activating()) {
			trimmed, err = s.trim(tx, u)
		}
		return err
	})
	if err == nil && trimmed {
		s.collectSoon()
	}
	return u, err
}

// activating is the version being put into use, zero for none.
func (u Unit) activating() int {
	if u.Activation == nil {
		return 0
	}
	return u.Activation.Version
}

// setOutcome records how putting a version into use went. A version that
// answered once keeps the time it first did.
func (s *Store) setOutcome(ctx context.Context, unit string, number int, outcome *Outcome) error {
	ready := int64(0)
	if outcome != nil && outcome.State == "ready" {
		ready = stamp(outcome.At)
	}
	_, err := s.db.ExecContext(ctx, "UPDATE versions SET outcome=?, ready_at=CASE WHEN ready_at=0 THEN ? ELSE ready_at END WHERE unit=? AND number=?", column(outcome), ready, unit, number)
	return err
}

// SetResult records the build result made of a version, or with a nil result
// that it has none any more. It is the place the build of a version leaves
// what ActivateResult and HoldResults of package webservice take.
func (s *Store) SetResult(ctx context.Context, owner, unit string, number int, result *webservice.ArtifactRef) error {
	if result == nil {
		result = &webservice.ArtifactRef{}
	}
	res, err := s.db.ExecContext(ctx, "UPDATE versions SET build_id=?, result_digest=?, result_entry=? WHERE number=? AND unit=(SELECT id FROM units WHERE id=? AND owner=?)", result.BuildID, result.Digest, result.Entry, number, unit, owner)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return errors.Join(err, fail(CodeNotFound, "version not found"))
	}
	return nil
}

// Results lists the digests of the build results of a unit's versions that are
// kept whole (records.go): the one in use, the one to go back to, the newest,
// one being put into use and those that wait for their owner are started from
// what was built of them. A version that keeps only its record has none.
func (s *Store) Results(ctx context.Context, owner, unit string) ([]string, error) {
	u, err := s.unit(ctx, owner, unit)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, "SELECT result_digest FROM versions WHERE unit=? AND result_digest<>'' ORDER BY number DESC", u.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	digests := []string{}
	for rows.Next() {
		var digest string
		if err = rows.Scan(&digest); err != nil {
			return nil, err
		}
		if !slices.Contains(digests, digest) {
			digests = append(digests, digest)
		}
	}
	return digests, rows.Err()
}

// keepResults takes every other build result from the versions of a unit: what
// is not kept is gone, or about to be.
func (s *Store) keepResults(ctx context.Context, unit string, kept []string) (gone bool, err error) {
	list, err := json.Marshal(kept)
	if err != nil {
		return false, err
	}
	res, err := s.db.ExecContext(ctx, "UPDATE versions SET build_id='', result_digest='', result_entry='' WHERE unit=? AND result_digest<>'' AND result_digest NOT IN (SELECT value FROM json_each(?))", unit, string(list))
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// forgetResult takes a build result that is gone from the versions it was made
// of. Those have to be built again.
func (s *Store) forgetResult(ctx context.Context, unit, digest string) error {
	_, err := s.db.ExecContext(ctx, "UPDATE versions SET build_id='', result_digest='', result_entry='' WHERE unit=? AND result_digest=?", unit, digest)
	return err
}

// versionWithResult is the version a build result was made of, zero if that is
// not known. Versions that came to the same result are the same program; of
// those it is the preferred one, else the newest.
func (s *Store) versionWithResult(ctx context.Context, unit, digest string, preferred int) (int, error) {
	var number int
	err := s.db.QueryRowContext(ctx, "SELECT number FROM versions WHERE unit=? AND result_digest=? ORDER BY number=? DESC, number DESC LIMIT 1", unit, digest, preferred).Scan(&number)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return number, err
}

// recordRun remembers which version a build run is about, and whether the run
// read its source: that is the one that says how the version was built.
func (s *Store) recordRun(ctx context.Context, unit, run string, version int, built bool) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.Exec("INSERT INTO runs(unit,run,version,built,at) VALUES(?,?,?,?,?) ON CONFLICT(unit,run) DO UPDATE SET version=excluded.version, built=excluded.built", unit, run, version, built, stamp(s.now())); err != nil {
			return err
		}
		_, err := tx.Exec("DELETE FROM runs WHERE unit=? AND run NOT IN (SELECT run FROM runs WHERE unit=? ORDER BY at DESC, run LIMIT ?)", unit, unit, runsKept)
		return err
	})
}

// setRunToolchains remembers what a run was made with: the images, by toolchain.
func (s *Store) setRunToolchains(ctx context.Context, unit, run string, images map[string]string) error {
	if len(images) == 0 {
		return nil
	}
	_, err := s.db.ExecContext(ctx, "UPDATE runs SET toolchains=? WHERE unit=? AND run=?", column(images), unit, run)
	return err
}

func (s *Store) runToolchains(ctx context.Context, unit, run string) (map[string]string, error) {
	var text string
	err := s.db.QueryRowContext(ctx, "SELECT toolchains FROM runs WHERE unit=? AND run=?", unit, run).Scan(&text)
	if errors.Is(err, sql.ErrNoRows) || err == nil && text == "" {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var images map[string]string
	if err = json.Unmarshal([]byte(text), &images); err != nil {
		return nil, fail(CodeStoreDamaged, "a stored build cannot be read")
	}
	return images, nil
}

// runsKept is how many runs of a unit are remembered: more than the manager
// keeps of them.
const runsKept = 100

// versionsOfRuns maps the runs of a unit that are remembered to the version
// each is about.
func (s *Store) versionsOfRuns(ctx context.Context, unit string) (map[string]int, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT run, version FROM runs WHERE unit=?", unit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	versions := map[string]int{}
	for rows.Next() {
		var run string
		var version int
		if err = rows.Scan(&run, &version); err != nil {
			return nil, err
		}
		versions[run] = version
	}
	return versions, rows.Err()
}

// startsKept is how many starts of a unit are remembered.
const startsKept = 50

// recordStart remembers which version a generation runs, and since when.
func (s *Store) recordStart(ctx context.Context, unit string, generation, version int, at time.Time) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.Exec("INSERT INTO starts(unit,generation,version,at) VALUES(?,?,?,?) ON CONFLICT(unit,generation) DO UPDATE SET version=excluded.version, at=excluded.at", unit, generation, version, stamp(at)); err != nil {
			return err
		}
		_, err := tx.Exec("DELETE FROM starts WHERE unit=? AND generation <= ?", unit, generation-startsKept)
		return err
	})
}

// versionOf is the version a generation ran, zero if that is not known.
func (s *Store) versionOf(ctx context.Context, unit string, generation int) (int, error) {
	var number int
	err := s.db.QueryRowContext(ctx, "SELECT version FROM starts WHERE unit=? AND generation=?", unit, generation).Scan(&number)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return number, err
}

// startedAt is when a generation was started, zero if that is not known.
func (s *Store) startedAt(ctx context.Context, unit string, generation int) (time.Time, error) {
	var at int64
	err := s.db.QueryRowContext(ctx, "SELECT at FROM starts WHERE unit=? AND generation=?", unit, generation).Scan(&at)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, nil
	}
	return unstamp(at), err
}

// remove forgets a unit: its versions, its settings and its secrets. What was
// done to it stays in the audit trail.
func (s *Store) remove(ctx context.Context, u Unit, actor string) error {
	err := s.tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.Exec("DELETE FROM units WHERE id=?", u.ID); err != nil {
			return err
		}
		return audit(tx, s.now(), u.Owner, u.ID, actor, "deleted", u.Name)
	})
	if err == nil {
		s.dropWork(u.ID)
		s.collectSoon()
	}
	return err
}
