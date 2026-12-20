package webunit

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

// Store is an account's service units on disk: what they are in SQLite, the
// content of their files once each under objects, uploads that are being
// looked at under staging, and the directories a version runs from under work.
// One process holds a store at a time.
type Store struct {
	dir     string
	limits  Limits
	db      *sql.DB
	lock    *os.File
	objects objects
	keys    *sealer
	now     func() time.Time
	ctx     context.Context
	cancel  context.CancelFunc
	wg      sync.WaitGroup

	pins            pins      // versions being read whole (records.go)
	workspaceAccess unitLocks // serializes workspace operations with grant changes on that unit

	// gc is held for reading from the moment the files of a version are made
	// sure of until the version that needs them is committed, and for writing
	// while files nothing needs are removed.
	gc sync.RWMutex

	importsMu sync.Mutex
	imports   map[string]*Import
	uploads   map[string]int // arriving now, by account
	reading   chan struct{}  // being unpacked

	collectMu   sync.Mutex
	collecting  bool
	collectNext bool
}

// Options say where a store is. Dir must be outside the private root of the
// website manager: a version runs from a directory under it. KeyFile holds the
// key the secrets are encrypted with and belongs on other storage than Dir, so
// that a copy of either says nothing about them.
type Options struct {
	Dir     string
	KeyFile string
	Limits  Limits
	// LockWait is how long to wait for another process to let go of the store;
	// five seconds by default.
	LockWait time.Duration
	Now      func() time.Time
}

const applicationID = 0x50575543 // "PWUC"

// schema is how the database came to be, a step per version. A step that was
// released is never changed: the next one is added after it.
var schema = []string{`
CREATE TABLE units (
	id         TEXT PRIMARY KEY,
	owner      TEXT NOT NULL CHECK(owner <> ''),
	agent      TEXT NOT NULL,
	name       TEXT NOT NULL,
	slot       TEXT NOT NULL,
	session    TEXT NOT NULL CHECK(session <> ''),
	service    TEXT NOT NULL,
	origin     TEXT NOT NULL CHECK(origin IN ('new','import','keep')),
	state      TEXT NOT NULL CHECK(state IN ('active','keeping','deleting')),
	current    INTEGER NOT NULL,
	last       INTEGER NOT NULL,
	config     TEXT NOT NULL,
	failure    TEXT NOT NULL,
	activation TEXT NOT NULL,
	created_at INTEGER NOT NULL,
	created_by TEXT NOT NULL,
	updated_at INTEGER NOT NULL
) STRICT;
CREATE INDEX units_owner ON units(owner, agent);

CREATE TABLE versions (
	vid           INTEGER PRIMARY KEY,
	unit          TEXT NOT NULL REFERENCES units(id) ON DELETE CASCADE,
	number        INTEGER NOT NULL CHECK(number > 0),
	base          INTEGER NOT NULL,
	source        TEXT NOT NULL,
	note          TEXT NOT NULL,
	digest        TEXT NOT NULL,
	files         INTEGER NOT NULL,
	bytes         INTEGER NOT NULL,
	added         INTEGER NOT NULL,
	modified      INTEGER NOT NULL,
	deleted       INTEGER NOT NULL,
	manifest      TEXT NOT NULL,
	created_at    INTEGER NOT NULL,
	created_by    TEXT NOT NULL,
	ready_at      INTEGER NOT NULL,
	outcome       TEXT NOT NULL,
	build_id      TEXT NOT NULL,
	result_digest TEXT NOT NULL,
	result_entry  TEXT NOT NULL,
	UNIQUE(unit, number)
) STRICT;

CREATE TABLE version_files (
	vid   INTEGER NOT NULL REFERENCES versions(vid) ON DELETE CASCADE,
	path  TEXT NOT NULL,
	hash  BLOB NOT NULL CHECK(length(hash) = 32),
	size  INTEGER NOT NULL,
	exec  INTEGER NOT NULL,
	text  INTEGER NOT NULL,
	mtime INTEGER NOT NULL,
	PRIMARY KEY(vid, path)
) STRICT, WITHOUT ROWID;
CREATE INDEX version_files_hash ON version_files(hash, size);

CREATE TABLE starts (
	unit       TEXT NOT NULL REFERENCES units(id) ON DELETE CASCADE,
	generation INTEGER NOT NULL,
	version    INTEGER NOT NULL,
	at         INTEGER NOT NULL,
	PRIMARY KEY(unit, generation)
) STRICT, WITHOUT ROWID;

CREATE TABLE secrets (
	unit       TEXT NOT NULL REFERENCES units(id) ON DELETE CASCADE,
	name       TEXT NOT NULL,
	key_id     TEXT NOT NULL,
	sealed     BLOB NOT NULL,
	updated_at INTEGER NOT NULL,
	updated_by TEXT NOT NULL,
	PRIMARY KEY(unit, name)
) STRICT, WITHOUT ROWID;

CREATE TABLE audit (
	id     INTEGER PRIMARY KEY,
	at     INTEGER NOT NULL,
	owner  TEXT NOT NULL,
	unit   TEXT NOT NULL,
	actor  TEXT NOT NULL,
	action TEXT NOT NULL,
	detail TEXT NOT NULL
) STRICT;
CREATE INDEX audit_unit ON audit(unit, id);
`, `
CREATE TABLE runs (
	unit    TEXT NOT NULL REFERENCES units(id) ON DELETE CASCADE,
	run     TEXT NOT NULL,
	version INTEGER NOT NULL,
	built   INTEGER NOT NULL,
	at      INTEGER NOT NULL,
	PRIMARY KEY(unit, run)
) STRICT, WITHOUT ROWID;
CREATE INDEX runs_version ON runs(unit, version, at);
`, `
ALTER TABLE units ADD COLUMN previous INTEGER NOT NULL DEFAULT 0;
`, `
CREATE TABLE requests (
	id         TEXT PRIMARY KEY,
	unit       TEXT NOT NULL REFERENCES units(id) ON DELETE CASCADE,
	version    INTEGER NOT NULL,
	base       INTEGER NOT NULL,
	current    INTEGER NOT NULL,
	added      INTEGER NOT NULL,
	modified   INTEGER NOT NULL,
	deleted    INTEGER NOT NULL,
	changes    TEXT NOT NULL,
	state      TEXT NOT NULL CHECK(state IN ('pending','accepted','declined','superseded')),
	agent      TEXT NOT NULL,
	session    TEXT NOT NULL,
	message    TEXT NOT NULL,
	tests      TEXT NOT NULL,
	reason     TEXT NOT NULL,
	run        TEXT NOT NULL,
	created_at INTEGER NOT NULL,
	created_by TEXT NOT NULL,
	decided_at INTEGER NOT NULL,
	decided_by TEXT NOT NULL,
	automatic  INTEGER NOT NULL DEFAULT 0
) STRICT;
CREATE INDEX requests_unit ON requests(unit, state);

CREATE TABLE actions (
	owner     TEXT NOT NULL,
	session   TEXT NOT NULL,
	operation TEXT NOT NULL,
	digest    TEXT NOT NULL,
	unit      TEXT NOT NULL REFERENCES units(id) ON DELETE CASCADE,
	ref       TEXT NOT NULL,
	folder    TEXT NOT NULL,
	version   INTEGER NOT NULL,
	at        INTEGER NOT NULL,
	PRIMARY KEY(owner, session, operation)
) STRICT, WITHOUT ROWID;
`, `
ALTER TABLE runs ADD COLUMN toolchains TEXT NOT NULL DEFAULT '';
`, `
CREATE TABLE notices (
	unit       TEXT NOT NULL REFERENCES units(id) ON DELETE CASCADE,
	generation INTEGER NOT NULL,
	kind       TEXT NOT NULL,
	version    INTEGER NOT NULL,
	restored   INTEGER NOT NULL,
	reason     TEXT NOT NULL,
	at         INTEGER NOT NULL,
	PRIMARY KEY(unit, generation, kind)
) STRICT, WITHOUT ROWID;
`, `
CREATE TABLE settings (
	name  TEXT PRIMARY KEY,
	value INTEGER NOT NULL
) STRICT, WITHOUT ROWID;
`, `
ALTER TABLE units ADD COLUMN editor_revision INTEGER NOT NULL DEFAULT 0;
CREATE TABLE unit_editors (
	unit TEXT NOT NULL REFERENCES units(id) ON DELETE CASCADE,
	account TEXT NOT NULL CHECK(account <> ''),
	PRIMARY KEY(unit, account)
) STRICT, WITHOUT ROWID;
CREATE INDEX unit_editors_account ON unit_editors(account, unit);
`, `
CREATE TABLE workspace_copies (
    workspace TEXT NOT NULL,
    unit TEXT NOT NULL REFERENCES units(id) ON DELETE CASCADE,
    folder TEXT NOT NULL,
    base INTEGER NOT NULL,
    digest TEXT NOT NULL,
    files BLOB NOT NULL,
    previous_base INTEGER NOT NULL DEFAULT 0,
    previous_digest TEXT NOT NULL DEFAULT '',
    previous_files BLOB,
    PRIMARY KEY(workspace, unit)
) STRICT, WITHOUT ROWID;
`, `
-- Keep the runtime identity until its containers have actually been removed,
-- even if the source unit or its working copy was deleted in the meantime.
CREATE TABLE workspace_previews (
    id TEXT PRIMARY KEY,
    unit TEXT NOT NULL,
    workspace TEXT NOT NULL,
    folder TEXT NOT NULL,
    owner TEXT NOT NULL,
    account TEXT NOT NULL,
    state TEXT NOT NULL,
    epoch INTEGER NOT NULL DEFAULT 0,
    expires INTEGER NOT NULL DEFAULT 0,
    digest TEXT NOT NULL DEFAULT '',
    operation TEXT NOT NULL DEFAULT '',
    generation INTEGER NOT NULL DEFAULT 0,
    build_id TEXT NOT NULL DEFAULT '',
    failure TEXT NOT NULL DEFAULT '',
    UNIQUE(workspace, unit)
) STRICT;
CREATE TRIGGER retire_workspace_previews AFTER DELETE ON workspace_copies BEGIN
	DELETE FROM workspace_previews WHERE workspace=OLD.workspace AND unit=OLD.unit AND state='inactive';
	UPDATE workspace_previews SET state='stopping',epoch=epoch+1
	WHERE workspace=OLD.workspace AND unit=OLD.unit AND state NOT IN ('stopping','inactive');
END;

`, `
-- What an Agent asked its owner for while nobody could be asked (asked.go):
-- it waits for them until they decide, or until it is of no use any more.
-- A new service has no unit yet, so the unit is '' then and not a reference.
CREATE TABLE asks (
	id         TEXT PRIMARY KEY,
	owner      TEXT NOT NULL,
	agent      TEXT NOT NULL,
	unit       TEXT NOT NULL,
	kind       TEXT NOT NULL,
	ask        TEXT NOT NULL,
	card       TEXT NOT NULL,
	basis      TEXT NOT NULL,
	state      TEXT NOT NULL CHECK(state IN ('pending','accepted','declined','stale','seen')),
	reason     TEXT NOT NULL,
	failure    TEXT NOT NULL,
	session    TEXT NOT NULL,
	workspace  TEXT NOT NULL,
	place      TEXT NOT NULL,
	created_at INTEGER NOT NULL,
	decided_at INTEGER NOT NULL,
	decided_by TEXT NOT NULL
) STRICT;
CREATE INDEX asks_owner ON asks(owner, state, created_at);
CREATE INDEX asks_unit ON asks(unit, state);
CREATE INDEX asks_session ON asks(owner, session);
-- A version's request that was stored with nobody there to ask (away), and the
-- conversation it was proposed in by its title then (place).
ALTER TABLE requests ADD COLUMN away INTEGER NOT NULL DEFAULT 0;
ALTER TABLE requests ADD COLUMN place TEXT NOT NULL DEFAULT '';
`}

// Open opens a store, creating it if it is not there. A store written by a
// newer build, or one that cannot be read, is refused and left as it is.
func Open(o Options) (*Store, error) {
	if !filepath.IsAbs(o.Dir) || filepath.Dir(filepath.Clean(o.Dir)) == filepath.Clean(o.Dir) {
		return nil, errors.New("web units: the store needs an absolute directory of its own")
	}
	if o.LockWait <= 0 {
		o.LockWait = 5 * time.Second
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if err := os.MkdirAll(o.Dir, 0o700); err != nil {
		return nil, fmt.Errorf("web units: %w", err)
	}
	// A version runs from a directory under this one, and the manager refuses
	// a workspace that is reached through a link.
	dir, err := filepath.EvalSymlinks(o.Dir)
	if err != nil {
		return nil, fmt.Errorf("web units: %w", err)
	}
	if err = os.Chmod(dir, 0o700); err != nil {
		return nil, fmt.Errorf("web units: %w", err)
	}
	s := &Store{dir: dir, limits: o.Limits.filled(), now: o.Now, imports: map[string]*Import{}, uploads: map[string]int{}, reading: make(chan struct{}, 2)}
	s.objects = objects{dir: filepath.Join(dir, "objects"), tmp: filepath.Join(dir, "staging")}
	s.keys = &sealer{path: o.KeyFile}
	s.ctx, s.cancel = context.WithCancel(context.Background())
	ready := false
	defer func() {
		if !ready {
			s.cancel()
			if s.db != nil {
				_ = s.db.Close()
			}
			if s.lock != nil {
				_ = s.lock.Close()
			}
		}
	}()
	if s.lock, err = os.OpenFile(filepath.Join(dir, "lock"), os.O_CREATE|os.O_RDWR, 0o600); err != nil {
		return nil, fmt.Errorf("web units: %w", err)
	}
	for deadline := time.Now().Add(o.LockWait); ; {
		if err = takeLock(s.lock); err == nil {
			break
		}
		if !time.Now().Before(deadline) {
			return nil, errors.New("web units: another process is using the store")
		}
		time.Sleep(50 * time.Millisecond)
	}
	// An upload that was being looked at when the process ended is gone with
	// it: the person sends it again.
	if err = os.RemoveAll(s.objects.tmp); err != nil {
		return nil, fmt.Errorf("web units: %w", err)
	}
	for _, name := range []string{s.objects.dir, s.objects.tmp, s.workRoot()} {
		if err = os.MkdirAll(name, 0o700); err != nil {
			return nil, fmt.Errorf("web units: %w", err)
		}
	}
	// The records first: versions of which only the record is kept are
	// labelled as well.
	if err = s.openDB(); err == nil {
		err = s.prepareRecords()
	}
	if err == nil {
		err = s.prepareLabels()
	}
	if err != nil {
		return nil, fmt.Errorf("web units: %w", err)
	}
	ready = true
	s.wg.Add(1)
	go s.maintain()
	s.collectSoon()
	return s, nil
}

func (s *Store) openDB() error {
	name := filepath.Join(s.dir, "units.db")
	if info, err := os.Lstat(name); err == nil && !info.Mode().IsRegular() {
		return errors.New("the database is not a regular file")
	}
	// Created here, so that it and the files SQLite puts beside it are private.
	f, err := os.OpenFile(name, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	if err = f.Chmod(0o600); err == nil {
		err = f.Close()
	}
	if err != nil {
		return err
	}
	u := url.URL{Scheme: "file", Path: filepath.ToSlash(name)}
	s.db, err = sql.Open("sqlite", u.String()+"?_pragma=journal_mode(WAL)&_pragma=synchronous(FULL)&_pragma=busy_timeout(10000)&_pragma=foreign_keys(ON)&_pragma=secure_delete(ON)&_txlock=immediate")
	if err != nil {
		return err
	}
	s.db.SetMaxOpenConns(8)
	var journal string
	var synchronous, foreign, version, application int
	for pragma, into := range map[string]any{"journal_mode": &journal, "synchronous": &synchronous, "foreign_keys": &foreign, "user_version": &version, "application_id": &application} {
		if err = s.db.QueryRow("PRAGMA " + pragma).Scan(into); err != nil {
			return err
		}
	}
	if journal != "wal" || synchronous != 2 || foreign != 1 {
		return errors.New("the database cannot be written durably")
	}
	switch {
	case version > len(schema) || version < 0:
		return fmt.Errorf("the database has version %d, and this build knows up to version %d", version, len(schema))
	case version > 0 && application != applicationID, version == 0 && application != 0:
		return errors.New("the database is not a service store")
	case version == len(schema):
		return nil
	case version == 0:
		var tables int
		if err = s.db.QueryRow("SELECT count(*) FROM sqlite_master").Scan(&tables); err != nil {
			return err
		}
		if tables != 0 {
			return errors.New("the database is not a service store")
		}
	}
	return s.tx(context.Background(), func(tx *sql.Tx) error {
		for _, step := range schema[version:] {
			if _, err := tx.Exec(step); err != nil {
				return err
			}
		}
		_, err := tx.Exec(fmt.Sprintf("PRAGMA user_version=%d; PRAGMA application_id=%d;", len(schema), applicationID))
		return err
	})
}

// tx runs work in one transaction, which takes the write lock at once.
func (s *Store) tx(ctx context.Context, work func(*sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err = work(tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

// Dir is the store's directory.
func (s *Store) Dir() string { return s.dir }

// Limits are the limits in force.
func (s *Store) Limits() Limits { return s.limits }

// Close waits for what is being written and lets go of the store.
func (s *Store) Close() error {
	s.cancel()
	s.wg.Wait()
	err := s.db.Close()
	if closeErr := s.lock.Close(); err == nil {
		err = closeErr
	}
	return err
}

// maintain drops uploads nobody confirmed, and now and then whatever the store
// holds that nothing needs.
func (s *Store) maintain() {
	defer s.wg.Done()
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for round := 1; ; round++ {
		select {
		case <-s.ctx.Done():
			return
		case <-ticker.C:
			s.dropExpired()
			if round%360 == 0 {
				s.collectSoon()
			}
		}
	}
}

// collectSoon removes the files no version needs any more, in the background.
func (s *Store) collectSoon() {
	s.collectMu.Lock()
	defer s.collectMu.Unlock()
	if s.collecting {
		s.collectNext = true
		return
	}
	if s.ctx.Err() != nil {
		return
	}
	s.collecting = true
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		for {
			_ = s.collect(s.ctx)
			s.collectMu.Lock()
			if !s.collectNext || s.ctx.Err() != nil {
				s.collecting = false
				s.collectMu.Unlock()
				return
			}
			s.collectNext = false
			s.collectMu.Unlock()
		}
	}()
}

// collect removes objects that no version refers to. It finds the candidates
// without holding anyone up, and looks at each again with the door closed.
func (s *Store) collect(ctx context.Context) error {
	type candidate struct {
		hash Hash
		path string
	}
	var unused []candidate
	err := s.objects.walk(func(h Hash, path string) error {
		needed, err := s.needed(ctx, h)
		if err == nil && !needed {
			unused = append(unused, candidate{h, path})
		}
		return err
	})
	if err != nil || len(unused) == 0 {
		return err
	}
	s.gc.Lock()
	defer s.gc.Unlock()
	for _, c := range unused {
		needed, err := s.needed(ctx, c.hash)
		if err != nil {
			return err
		}
		if needed {
			continue
		}
		if err = os.Remove(c.path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

func (s *Store) needed(ctx context.Context, h Hash) (bool, error) {
	var found int
	err := s.db.QueryRowContext(ctx, "SELECT 1 FROM version_files WHERE hash=? LIMIT 1", h[:]).Scan(&found)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// auditKept is how many lines of the audit trail are kept.
const auditKept = 20000

// audit records who did what to a unit. Detail names things; it never holds
// the value of a secret.
func audit(tx *sql.Tx, at time.Time, owner, unit, actor, action, detail string) error {
	_, err := tx.Exec("INSERT INTO audit(at,owner,unit,actor,action,detail) VALUES(?,?,?,?,?,?)", stamp(at), owner, unit, actor, action, detail)
	if err == nil {
		_, err = tx.Exec("DELETE FROM audit WHERE id <= (SELECT max(id) FROM audit) - ?", auditKept)
	}
	return err
}

// AuditEntry is one line of the audit trail.
type AuditEntry struct {
	At     time.Time
	Owner  string
	Unit   string
	Actor  string
	Action string
	Detail string
}

// Audit lists what was done to a unit, oldest first. It answers for a unit
// that is gone as well.
func (s *Store) Audit(ctx context.Context, owner, unit string) ([]AuditEntry, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT at,owner,unit,actor,action,detail FROM audit WHERE owner=? AND unit=? ORDER BY id", owner, unit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	entries := []AuditEntry{}
	for rows.Next() {
		var e AuditEntry
		var at int64
		if err = rows.Scan(&at, &e.Owner, &e.Unit, &e.Actor, &e.Action, &e.Detail); err != nil {
			return nil, err
		}
		e.At = unstamp(at)
		entries = append(entries, e)
	}
	return entries, rows.Err()
}

func (s *Store) record(ctx context.Context, owner, unit, actor, action, detail string) error {
	return s.tx(ctx, func(tx *sql.Tx) error { return audit(tx, s.now(), owner, unit, actor, action, detail) })
}
