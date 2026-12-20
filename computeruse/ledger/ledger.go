// Package ledger stores the device bindings, lease fences and minimal action
// receipts for one Computer Use gateway. Only the gateway owns live leases.
// Opening the ledger is a restart boundary; do not share it between gateways.
package ledger

import (
	"database/sql"
	"errors"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	_ "modernc.org/sqlite"
)

type Store struct{ db *sql.DB }

// Device has an opaque account instance ID and the SHA-256 fingerprint of
// the DER client certificate. Neither the private key nor a login is stored.
type Device struct {
	ID, Principal, Fingerprint string
}

// Receipt contains no action arguments or UI data. Evidence is a category.
type Receipt struct {
	ActionID, Run, Status, Evidence string
	Fence                           int64
}

var (
	// ErrUnresolved blocks writes while an operation is in flight or the
	// applicable run has an uncertain outcome.
	ErrUnresolved = errors.New("computer use: action needs reconciliation")
	// ErrRunBound prevents a run or one of its fences from changing targets.
	ErrRunBound      = errors.New("computer use: run already bound to another target")
	errDenied        = errors.New("computer use: device or receipt unavailable")
	errConflict      = errors.New("computer use: conflicting ledger entry")
	errInvalid       = errors.New("computer use: invalid ledger entry")
	validID          = regexp.MustCompile(`^[A-Za-z0-9_-]{1,96}$`)
	validFingerprint = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

const maxFence = 1<<53 - 1 // v1 uses JSON integers.
const unresolved = `status IN ('pending','unknown','dispatched')`

const schema = `
CREATE TABLE devices (
 id TEXT PRIMARY KEY,
 principal TEXT NOT NULL,
 fingerprint TEXT NOT NULL UNIQUE,
 revoked INTEGER NOT NULL DEFAULT 0 CHECK (revoked IN (0,1)),
 fence INTEGER NOT NULL DEFAULT 0 CHECK (fence BETWEEN 0 AND 9007199254740991),
 current_run TEXT NOT NULL DEFAULT '',
 writable INTEGER NOT NULL DEFAULT 0 CHECK (writable IN (0,1))
) STRICT;
CREATE UNIQUE INDEX devices_by_principal ON devices(principal,id);
CREATE TABLE run_devices (
 principal TEXT NOT NULL,
 run TEXT NOT NULL,
 device TEXT NOT NULL,
 PRIMARY KEY(principal,run),
 FOREIGN KEY(principal,device) REFERENCES devices(principal,id)
) STRICT;
CREATE TABLE actions (
 action_id TEXT PRIMARY KEY,
 device TEXT NOT NULL REFERENCES devices(id),
 run TEXT NOT NULL,
 fence INTEGER NOT NULL CHECK (fence BETWEEN 1 AND 9007199254740991),
 status TEXT NOT NULL CHECK (status IN ('pending','unknown','dispatched','verified','not_executed')),
 evidence TEXT NOT NULL DEFAULT '' CHECK (
   (status='verified' AND evidence IN ('ui_state','application_receipt','fresh_observation'))
   OR (status<>'verified' AND evidence='')
 )
) STRICT;
PRAGMA application_id=0x50435531;
PRAGMA user_version=1;`

// Open requires a private database file. The explicit :memory: option is for
// isolated simulations only; a file error never falls back to memory.
func Open(path string) (*Store, error) {
	dsn := ":memory:"
	if path != dsn {
		if strings.TrimSpace(path) == "" || strings.HasPrefix(strings.ToLower(path), "file:") {
			return nil, errInvalid
		}
		abs, err := filepath.Abs(path)
		if err != nil {
			return nil, err
		}
		if err = os.MkdirAll(filepath.Dir(abs), 0700); err != nil {
			return nil, err
		}
		// Refuse unsafe files rather than chmod a possibly unrelated path.
		// Only files that we create get a mode from this package.
		missing, empty := false, false
		for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
			info, err := os.Lstat(abs + suffix)
			if errors.Is(err, os.ErrNotExist) {
				if suffix == "" {
					missing = true
				}
				continue
			}
			if err != nil {
				return nil, err
			}
			if missing || empty || !info.Mode().IsRegular() || runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0 {
				return nil, errInvalid
			}
			// SQLite may remove a sibling WAL during connection setup, before
			// initDB can check application_id. A private file (e.g. umask
			// 077) need not be a database. Reject unrelated files up front.
			if suffix == "" {
				empty = info.Size() == 0
				if !empty {
					f, err := os.Open(abs)
					if err != nil {
						return nil, err
					}
					var magic [16]byte
					_, err = io.ReadFull(f, magic[:])
					f.Close()
					if err != nil || string(magic[:]) != "SQLite format 3\x00" {
						return nil, errInvalid
					}
				}
			}
		}
		if missing {
			f, err := os.OpenFile(abs, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
			if err != nil {
				return nil, err
			}
			if err = f.Close(); err != nil {
				return nil, err
			}
		}
		u := url.URL{Scheme: "file", Path: filepath.ToSlash(abs)}
		dsn = u.String() + "?mode=rw&_pragma=busy_timeout(5000)&_pragma=synchronous(FULL)&_pragma=foreign_keys(ON)&_txlock=immediate"
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	// One writer and, for :memory:, one database shared by every call.
	db.SetMaxOpenConns(1)
	if err = initDB(db, path == ":memory:"); err != nil {
		db.Close()
		return nil, err
	}
	return &Store{db}, nil
}

func initDB(db *sql.DB, memory bool) error {
	// Journal mode is persistent. Establish ownership before changing it,
	// even if an operator passed the path of another private SQLite file.
	var appID, version int
	if err := db.QueryRow("SELECT application_id,user_version FROM pragma_application_id,pragma_user_version").Scan(&appID, &version); err != nil {
		return err
	}
	var startup string
	switch {
	case appID == 0 && version == 0:
		var pages int64
		if err := db.QueryRow("PRAGMA page_count").Scan(&pages); err != nil {
			return err
		}
		if pages != 0 {
			return errors.New("computer use: expected a dedicated ledger")
		}
		startup = schema
	case appID == 0x50435531 && version == 1: // PCU1
		// Preserve fences and run bindings, but never restore live permission.
		// A crash before the send and a lost result are indistinguishable.
		startup = `UPDATE devices SET writable=0,current_run='' WHERE writable=1 OR current_run<>'';
			UPDATE actions SET status='unknown' WHERE status='pending'`
	default:
		return errors.New("computer use: unsupported ledger version")
	}
	if memory {
		if _, err := db.Exec("PRAGMA foreign_keys=ON"); err != nil {
			return err
		}
	} else {
		var journal string
		var synchronous int
		if err := db.QueryRow("PRAGMA journal_mode=WAL").Scan(&journal); err != nil {
			return err
		}
		if err := db.QueryRow("PRAGMA synchronous").Scan(&synchronous); err != nil {
			return err
		}
		if journal != "wal" || synchronous != 2 {
			return errors.New("computer use: durable WAL/FULL required")
		}
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Index-only migration, compatible with v1 readers. Older gateways still
	// apply their stricter per-device check in the same write transaction.
	if _, err = tx.Exec(startup + `;
		CREATE UNIQUE INDEX IF NOT EXISTS one_pending_per_device ON actions(device) WHERE status='pending';
		CREATE UNIQUE INDEX IF NOT EXISTS one_unresolved_per_run ON actions(device,run) WHERE ` + unresolved + `;
		DROP INDEX IF EXISTS one_unresolved_per_device;
		CREATE TABLE IF NOT EXISTS device_names(device TEXT PRIMARY KEY REFERENCES devices(id),name TEXT NOT NULL) STRICT;
		CREATE TABLE IF NOT EXISTS device_keys(device TEXT PRIMARY KEY REFERENCES devices(id),spki TEXT NOT NULL) STRICT;`); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) Close() error { return s.db.Close() }

// Register pins both the device ID and certificate permanently. Revocation
// keeps the binding as a tombstone so replayed provisioning cannot revive it.
func (s *Store) Register(d Device) error {
	if !validID.MatchString(d.ID) || !validID.MatchString(d.Principal) || !validFingerprint.MatchString(d.Fingerprint) {
		return errInvalid
	}
	_, err := s.db.Exec(`INSERT INTO devices(id,principal,fingerprint) VALUES(?,?,?) ON CONFLICT DO NOTHING`, d.ID, d.Principal, d.Fingerprint)
	if err != nil {
		return err
	}
	got, err := s.Authenticate(d.Fingerprint)
	if err != nil {
		return err
	}
	if got != d {
		return errConflict
	}
	return nil
}

func (s *Store) Authenticate(fingerprint string) (Device, error) {
	var d Device
	err := s.db.QueryRow(`SELECT id,principal,fingerprint FROM devices WHERE fingerprint=? AND revoked=0`, fingerprint).
		Scan(&d.ID, &d.Principal, &d.Fingerprint)
	return d, scoped(err)
}

func (s *Store) Revoke(principal, device string) error {
	return changed(s.db.Exec(`UPDATE devices SET revoked=1,writable=0,current_run='' WHERE principal=? AND id=?`, principal, device))
}

func (s *Store) List(principal string) ([]Device, error) {
	rows, err := s.db.Query(`SELECT id,principal,fingerprint FROM devices WHERE principal=? AND revoked=0 ORDER BY id`, principal)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Device{}
	for rows.Next() {
		var d Device
		if err = rows.Scan(&d.ID, &d.Principal, &d.Fingerprint); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

type fenceState struct {
	number   int64
	run      string
	writable bool
}

// withFence checks ownership and unresolved work in the same transaction as
// the fence increment or pending insert. The gateway checks live lease scope.
func (s *Store) withFence(principal, device, scope string, write bool, apply func(*sql.Tx, fenceState) error) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var current fenceState
	var blocked bool
	err = tx.QueryRow(`SELECT fence,current_run,writable,EXISTS(SELECT 1 FROM actions WHERE device=devices.id AND `+unresolved+`
			AND (status='pending' OR ?1='' OR run=?1))
		FROM devices WHERE principal=?2 AND id=?3 AND revoked=0`, scope, principal, device).Scan(&current.number, &current.run, &current.writable, &blocked)
	if err != nil {
		return scoped(err)
	}
	if write && blocked {
		return ErrUnresolved
	}
	if err = apply(tx, current); err != nil {
		return err
	}
	return tx.Commit()
}

// NextFence is for standalone use without a run reservation. A gateway must
// use ReserveRun so read-only and write leases both pin the selected target.
func (s *Store) NextFence(principal, device string, write bool) (int64, error) {
	return s.reserve(principal, device, "", "", write)
}

// ReserveRun pins the target for the entire run, including after disconnect,
// revocation, or restart. Reacquiring the same device takes a higher fence.
func (s *Store) ReserveRun(principal, device, run string, write bool) (int64, error) {
	if !validID.MatchString(run) {
		return 0, errInvalid
	}
	return s.reserve(principal, device, run, "", write)
}

// ReserveConnectedRun is only for a new run on a v9 managed connection.
// Preserve old unknown/dispatched receipts exactly as recorded. They still
// fence their original run and can be reconciled by action ID. Pending work
// always fences the entire device, even across different runs.
func (s *Store) ReserveConnectedRun(principal, device, run string, write bool) (int64, error) {
	if !validID.MatchString(run) {
		return 0, errInvalid
	}
	return s.reserve(principal, device, run, run, write)
}

func bindRun(tx *sql.Tx, principal, device, run string) error {
	if _, err := tx.Exec(`INSERT INTO run_devices(principal,run,device) VALUES(?,?,?)
		ON CONFLICT(principal,run) DO NOTHING`, principal, run, device); err != nil {
		return err
	}
	var bound string
	if err := tx.QueryRow(`SELECT device FROM run_devices WHERE principal=? AND run=?`, principal, run).Scan(&bound); err != nil {
		return err
	}
	if bound != device {
		return ErrRunBound
	}
	return nil
}

func (s *Store) reserve(principal, device, run, scope string, write bool) (int64, error) {
	var next int64
	err := s.withFence(principal, device, scope, write, func(tx *sql.Tx, current fenceState) error {
		if current.number >= maxFence {
			return errConflict
		}
		if run != "" {
			if err := bindRun(tx, principal, device, run); err != nil {
				return err
			}
		}
		next = current.number + 1
		return changed(tx.Exec(`UPDATE devices SET fence=?,writable=?,current_run=? WHERE id=?`, next, write, run, device))
	})
	if err != nil {
		return 0, err
	}
	return next, nil
}

// Begin commits the unique action ID before the caller sends anything.
// Even an identical second Begin is rejected, never permission to resend.
func (s *Store) Begin(principal, device, run, action string, fence int64) error {
	if !validID.MatchString(run) || !validID.MatchString(action) {
		return errInvalid
	}
	return s.withFence(principal, device, run, true, func(tx *sql.Tx, current fenceState) error {
		if !current.writable || current.number != fence {
			return errDenied
		}
		if current.run != "" && current.run != run {
			return ErrRunBound
		}
		if current.run == "" {
			// Standalone fences bind on the first action. They cannot be
			// used to bypass an existing reservation on another device.
			if err := bindRun(tx, principal, device, run); err != nil {
				return err
			}
			if err := changed(tx.Exec(`UPDATE devices SET current_run=? WHERE id=?`, run, device)); err != nil {
				return err
			}
		}
		return changed(tx.Exec(`INSERT INTO actions(action_id,device,run,fence,status)
			VALUES(?,?,?,?,'pending') ON CONFLICT(action_id) DO NOTHING`, action, device, run, fence))
	})
}

// Finish matches the original device and action, not the current fence: a
// fresh connection can resolve old work but cannot rewrite a final receipt.
func (s *Store) Finish(principal, device, action, status, evidence string) error {
	switch status {
	case "verified":
		if evidence != "ui_state" && evidence != "application_receipt" && evidence != "fresh_observation" {
			return errInvalid
		}
	case "unknown", "dispatched", "not_executed":
		if evidence != "" {
			return errInvalid
		}
	default:
		return errInvalid
	}
	return changed(s.db.Exec(`UPDATE actions SET status=?1,evidence=?2
		WHERE action_id=?3 AND device=?4 AND EXISTS(SELECT 1 FROM devices WHERE id=?4 AND principal=?5 AND revoked=0)
		AND (status IN ('pending','unknown') OR (status='dispatched' AND ?1='verified')
			OR (status=?1 AND evidence=?2))`, status, evidence, action, device, principal))
}

const receipts = `SELECT action_id,run,status,evidence,actions.fence FROM actions
	JOIN devices ON actions.device=devices.id WHERE principal=? AND device=? AND revoked=0`

func (s *Store) Lookup(principal, device, action string) (Receipt, error) {
	var r Receipt
	err := s.db.QueryRow(receipts+` AND action_id=?`, principal, device, action).
		Scan(&r.ActionID, &r.Run, &r.Status, &r.Evidence, &r.Fence)
	return r, scoped(err)
}

func (s *Store) Unresolved(principal, device string) ([]Receipt, error) {
	rows, err := s.db.Query(receipts+` AND `+unresolved, principal, device)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Receipt{}
	for rows.Next() {
		var r Receipt
		if err = rows.Scan(&r.ActionID, &r.Run, &r.Status, &r.Evidence, &r.Fence); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func scoped(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return errDenied
	}
	return err
}

func changed(result sql.Result, err error) error {
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return errConflict
	}
	return nil
}
