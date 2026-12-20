package webunit

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
)

// What is kept of a unit's versions (the user's word, 2026-12-05): their
// files only where something needs them whole, and of every other version its
// record. Whole are the version in use, the one before it (the one to go back
// to), the newest, the newest that does not wait for its owner (where one that
// does is withdrawn, that one is the newest again), one being put into use,
// those that wait for their owner to decide, and one that is being read whole
// right now (pin). A record says what the version was: who stored it and when,
// its note, where it came from, what it changed, how many files and how big,
// what kind of service it was, how putting it into use went. Nothing of one can
// be put into use, read, compared, stored again or taken along.
//
// Every number given stays known: from here on each version has a record at
// least, and one dropped before records were kept still has its label
// (label.go), so a unit's history runs from its newest version to its first.
//
// The records are a table of their own, made when the store is opened, as the
// labels are: not one of the steps of the schema, so the database keeps its
// version, and a build from before records opens it as it is. Such a build does
// not know the table and leaves it alone: to it a version of which only the
// record is kept is one that was dropped, as it dropped old versions itself,
// and every version it reads is whole. A record goes with its unit.
const recordTable = `CREATE TABLE IF NOT EXISTS version_records (
	unit            TEXT NOT NULL REFERENCES units(id) ON DELETE CASCADE,
	number          INTEGER NOT NULL CHECK(number > 0),
	base            INTEGER NOT NULL,
	source          TEXT NOT NULL,
	note            TEXT NOT NULL,
	digest          TEXT NOT NULL,
	files           INTEGER NOT NULL,
	bytes           INTEGER NOT NULL,
	added           INTEGER NOT NULL,
	modified        INTEGER NOT NULL,
	deleted         INTEGER NOT NULL,
	profile         TEXT NOT NULL,
	profile_version TEXT NOT NULL,
	builds          INTEGER NOT NULL,
	created_at      INTEGER NOT NULL,
	created_by      TEXT NOT NULL,
	ready_at        INTEGER NOT NULL,
	outcome         TEXT NOT NULL,
	recorded_at     INTEGER NOT NULL,
	PRIMARY KEY(unit, number)
) STRICT, WITHOUT ROWID`

// What is kept of a version (Entry.Keeps).
const (
	KeepsFiles  = "files"  // all of it: it can be put into use, read, compared
	KeepsRecord = "record" // what it was
	KeepsName   = "name"   // what it was called: it was dropped before records were kept
)

// CodeVersionRecordOnly refuses what needs the files of a version that is not
// kept whole. Details: version, version_label, kept ("record" or "name") and
// versions, the labels of those that are whole, newest first.
const CodeVersionRecordOnly = "VERSION_RECORD_ONLY"

// Record is what is kept of a version whose files were let go.
type Record struct {
	Unit   string
	Number int
	Label  string
	Base   int
	Source string
	Note   string
	Digest string
	Files  int
	Bytes  int64
	// What it changed against the version it was made from, in files.
	Added    int
	Modified int
	Deleted  int
	// What kind of service it was, from its manifest.
	Profile        string
	ProfileVersion string
	Builds         bool
	CreatedAt      time.Time
	CreatedBy      string
	ReadyAt        time.Time // when it first answered its health check
	Outcome        *Outcome  // without what a build printed, or the details of an error
	RecordedAt     time.Time // since when only its record is kept
}

// Entry is one version of a unit's history: whole, a record, or only what it
// was called.
type Entry struct {
	Number  int
	Label   string
	Keeps   string
	Version *Version // with KeepsFiles
	Record  *Record  // with KeepsRecord
}

// Stored is what a version says of itself whether it is whole or only its
// record is kept: where it came from, when it was stored, and how putting it
// into use last went (a record's without what a build printed, or the details
// of an error). What counts a unit's versions, or looks for the last one put
// into use, reads it of every entry of the history: the versions table alone
// (Host.Versions) has only those that are whole, and most are records.
type Stored struct {
	Source    string
	CreatedAt time.Time
	Outcome   *Outcome
}

// Stored is that of the version; ok is false for one dropped before records
// were kept, of which only the name is.
func (e Entry) Stored() (s Stored, ok bool) {
	switch {
	case e.Version != nil:
		return Stored{Source: e.Version.Source, CreatedAt: e.Version.CreatedAt, Outcome: e.Version.Outcome}, true
	case e.Record != nil:
		return Stored{Source: e.Record.Source, CreatedAt: e.Record.CreatedAt, Outcome: e.Record.Outcome}, true
	}
	return Stored{}, false
}

// prepareRecords makes sure of the table.
func (s *Store) prepareRecords() error {
	_, err := s.db.Exec(recordTable)
	return err
}

var recordColumns = "unit,number,base,source,note,digest,files,bytes,added,modified,deleted,profile,profile_version,builds,created_at,created_by,ready_at,outcome,recorded_at," +
	labelColumn("version_records.unit", "version_records.number")

func scanRecord(row scanner) (Record, error) {
	var r Record
	var created, ready, recorded int64
	var outcome string
	err := row.Scan(&r.Unit, &r.Number, &r.Base, &r.Source, &r.Note, &r.Digest, &r.Files, &r.Bytes, &r.Added, &r.Modified, &r.Deleted,
		&r.Profile, &r.ProfileVersion, &r.Builds, &created, &r.CreatedBy, &ready, &outcome, &recorded, &r.Label)
	if errors.Is(err, sql.ErrNoRows) {
		return r, fail(CodeNotFound, "version not found")
	}
	if err != nil {
		return r, err
	}
	r.Label = labelOr(r.Label, r.Number)
	r.CreatedAt, r.ReadyAt, r.RecordedAt = unstamp(created), unstamp(ready), unstamp(recorded)
	if outcome != "" {
		if err = json.Unmarshal([]byte(outcome), &r.Outcome); err != nil {
			return r, fail(CodeStoreDamaged, "a stored version cannot be read")
		}
	}
	return r, nil
}

// records lists what is kept of a unit's versions that are not whole, newest
// first.
func (s *Store) records(ctx context.Context, unit string) ([]Record, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT "+recordColumns+" FROM version_records WHERE unit=? ORDER BY number DESC", unit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Record{}
	for rows.Next() {
		r, err := scanRecord(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// recordOf is what is kept of one version that is not whole.
func (s *Store) recordOf(ctx context.Context, unit string, number int) (Record, error) {
	return scanRecord(s.db.QueryRowContext(ctx, "SELECT "+recordColumns+" FROM version_records WHERE unit=? AND number=?", unit, number))
}

// recorded is how putting a version into use went, as its record keeps it:
// without the last of what its build printed, or the details of an error.
func recorded(o *Outcome) *Outcome {
	if o == nil {
		return nil
	}
	out := *o
	out.Excerpt = ""
	if o.Error != nil {
		e := *o.Error
		e.Details = nil
		out.Error = &e
	}
	return &out
}

// trim keeps only the record of each version of a unit that nothing needs
// whole, in the transaction that changed what needs them, and reports whether
// it let go of any: their files are collected, and their build results let go
// of (Results), once it is committed.
func (s *Store) trim(tx *sql.Tx, u Unit) (bool, error) {
	whole, err := s.wholeOf(tx, u)
	if err != nil {
		return false, err
	}
	rows, err := tx.Query("SELECT "+versionColumns+" FROM versions WHERE unit=? ORDER BY number", u.ID)
	if err != nil {
		return false, err
	}
	var gone []Version
	for rows.Next() {
		v, err := scanVersion(rows)
		if err != nil {
			rows.Close()
			return false, err
		}
		if !whole[v.Number] {
			gone = append(gone, v)
		}
	}
	if err = errors.Join(rows.Err(), rows.Close()); err != nil {
		return false, err
	}
	now := stamp(s.now())
	for _, v := range gone {
		ready := int64(0)
		if !v.ReadyAt.IsZero() {
			ready = stamp(v.ReadyAt)
		}
		if _, err = tx.Exec("INSERT INTO version_records(unit,number,base,source,note,digest,files,bytes,added,modified,deleted,profile,profile_version,builds,created_at,created_by,ready_at,outcome,recorded_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(unit,number) DO NOTHING",
			u.ID, v.Number, v.Base, v.Source, v.Note, v.Digest, v.Files, v.Bytes, v.Added, v.Modified, v.Deleted, v.Manifest.Profile, v.Manifest.Version, len(v.Manifest.Build) > 0,
			stamp(v.CreatedAt), v.CreatedBy, ready, column(recorded(v.Outcome)), now); err != nil {
			return false, err
		}
		// Its list of files goes with it, and with that what no other version has.
		if _, err = tx.Exec("DELETE FROM versions WHERE vid=?", v.vid); err != nil {
			return false, err
		}
	}
	// A number that a build from before records gave again belongs to the
	// version it gave it: what was recorded of the one it had before goes.
	if _, err = tx.Exec("DELETE FROM version_records WHERE unit=? AND number IN (SELECT number FROM versions WHERE unit=?)", u.ID, u.ID); err != nil {
		return false, err
	}
	return len(gone) > 0, nil
}

// wholeOf is which versions of a unit are kept whole, by number.
func (s *Store) wholeOf(tx *sql.Tx, u Unit) (map[int]bool, error) {
	whole := map[int]bool{u.Current: true, u.Previous: true, u.Last: true}
	if u.Activation != nil {
		whole[u.Activation.Version] = true
	}
	rows, err := tx.Query("SELECT version FROM requests WHERE unit=? AND state='pending'", u.ID)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var number int
		if err = rows.Scan(&number); err != nil {
			rows.Close()
			return nil, err
		}
		whole[number] = true
	}
	if err = errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	// The newest that does not wait: where those above it are withdrawn
	// (requests.go), it is the newest again, and numbers are given on from it.
	var newest sql.NullInt64
	if err = tx.QueryRow("SELECT max(number) FROM versions WHERE unit=? AND number NOT IN (SELECT version FROM requests WHERE unit=? AND state='pending')", u.ID, u.ID).Scan(&newest); err != nil {
		return nil, err
	}
	if newest.Valid {
		whole[int(newest.Int64)] = true
	}
	for _, number := range s.pinned(u.ID) {
		whole[number] = true
	}
	return whole, nil
}

// pins are the versions being read whole right now, by unit and number, and
// how many times each: their files are not let go of meanwhile.
type pins struct {
	mu   sync.Mutex
	held map[string]map[int]int
}

// pin keeps versions of a unit whole until release is called. Once it returns,
// none of them is let go of: a trim reads the pins with the database's write
// lock held, so one that did not see these is over, and any later one sees
// them. What is read of them afterwards is whole, or not there. It is never
// called inside a transaction.
func (s *Store) pin(ctx context.Context, unit string, numbers ...int) (release func(), err error) {
	s.pins.mu.Lock()
	if s.pins.held == nil {
		s.pins.held = map[string]map[int]int{}
	}
	if s.pins.held[unit] == nil {
		s.pins.held[unit] = map[int]int{}
	}
	for _, number := range numbers {
		s.pins.held[unit][number]++
	}
	s.pins.mu.Unlock()
	var once sync.Once
	release = func() {
		once.Do(func() {
			s.pins.mu.Lock()
			defer s.pins.mu.Unlock()
			for _, number := range numbers {
				if s.pins.held[unit][number]--; s.pins.held[unit][number] <= 0 {
					delete(s.pins.held[unit], number)
				}
			}
			if len(s.pins.held[unit]) == 0 {
				delete(s.pins.held, unit)
			}
		})
	}
	if err = s.tx(ctx, func(*sql.Tx) error { return nil }); err != nil {
		release()
		return func() {}, err
	}
	return release, nil
}

// holdNewest keeps the version a new one is made from whole until that is
// stored: a version stored meanwhile would leave it only a record otherwise,
// and what the new one has of it would go with it. It answers with the unit as
// it is now, and whether that version is still the newest; where it is not,
// nothing is held.
func (s *Store) holdNewest(ctx context.Context, unit string, base int) (release func(), now Unit, newest bool, err error) {
	if release, err = s.pin(ctx, unit, base); err != nil {
		return release, now, false, err
	}
	if now, err = s.byID(ctx, unit); err != nil || now.Last != base {
		release()
		return func() {}, now, false, err
	}
	return release, now, true, nil
}

// pinned lists the versions of a unit that are being read whole.
func (s *Store) pinned(unit string) []int {
	s.pins.mu.Lock()
	defer s.pins.mu.Unlock()
	out := make([]int, 0, len(s.pins.held[unit]))
	for number := range s.pins.held[unit] {
		out = append(out, number)
	}
	return out
}

// history lists every version a unit was given, newest first.
func (s *Store) history(ctx context.Context, u Unit) ([]Entry, error) {
	versions, err := s.versions(ctx, u.ID)
	if err != nil {
		return nil, err
	}
	records, err := s.records(ctx, u.ID)
	if err != nil {
		return nil, err
	}
	labels, err := s.labels(ctx, u.ID)
	if err != nil {
		return nil, err
	}
	whole, kept := map[int]*Version{}, map[int]*Record{}
	top := u.Last
	for i := range versions {
		whole[versions[i].Number], top = &versions[i], max(top, versions[i].Number)
	}
	for i := range records {
		kept[records[i].Number], top = &records[i], max(top, records[i].Number)
	}
	out := make([]Entry, 0, top)
	for n := top; n >= 1; n-- {
		switch {
		case whole[n] != nil:
			out = append(out, Entry{Number: n, Label: whole[n].Label, Keeps: KeepsFiles, Version: whole[n]})
		case kept[n] != nil:
			out = append(out, Entry{Number: n, Label: kept[n].Label, Keeps: KeepsRecord, Record: kept[n]})
		default:
			out = append(out, Entry{Number: n, Label: labels.Of(n), Keeps: KeepsName})
		}
	}
	return out, nil
}

// entry is one version of a unit as its history has it; one that was never
// given is not found.
func (s *Store) entry(ctx context.Context, u Unit, number int) (Entry, error) {
	v, err := s.version(ctx, u.ID, number)
	if err == nil {
		return Entry{Number: number, Label: v.Label, Keeps: KeepsFiles, Version: &v}, nil
	}
	if codeOf(err) != CodeNotFound || number < 1 {
		return Entry{}, err
	}
	r, err := s.recordOf(ctx, u.ID, number)
	if err == nil {
		return Entry{Number: number, Label: r.Label, Keeps: KeepsRecord, Record: &r}, nil
	}
	if codeOf(err) != CodeNotFound {
		return Entry{}, err
	}
	if number > u.Last {
		return Entry{}, fail(CodeNotFound, "version not found")
	}
	label, err := s.label(ctx, u.ID, number)
	return Entry{Number: number, Label: label, Keeps: KeepsName}, err
}

// wholeLabels are what the versions of a unit that are kept whole are called,
// newest first.
func (s *Store) wholeLabels(ctx context.Context, unit string) ([]string, error) {
	versions, err := s.versions(ctx, unit)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(versions))
	for _, v := range versions {
		out = append(out, v.Label)
	}
	return out, nil
}

// whole is a version of a unit with its files, for what needs them; one of
// which only the record, or the name, is kept is refused as such.
func (s *Store) whole(ctx context.Context, u Unit, number int) (Version, error) {
	v, err := s.version(ctx, u.ID, number)
	if codeOf(err) != CodeNotFound {
		return v, err
	}
	if refused := s.notWhole(ctx, u, number); refused != nil {
		return Version{}, refused
	}
	return v, err
}

// notWhole refuses what needs the files of a version that was given and is
// not whole: it says what is kept of it, and which versions are whole. It is
// nil for a version that is whole, or was never given.
func (s *Store) notWhole(ctx context.Context, u Unit, number int) error {
	e, err := s.entry(ctx, u, number)
	if codeOf(err) == CodeNotFound || err == nil && e.Keeps == KeepsFiles {
		return nil
	}
	if err != nil {
		return err
	}
	whole, err := s.wholeLabels(ctx, u.ID)
	if err != nil {
		return err
	}
	details := map[string]any{"version": number, "version_label": e.Label, "kept": e.Keeps, "versions": whole}
	these := strings.Join(whole, ", ")
	if e.Keeps == KeepsRecord {
		return failWith(CodeVersionRecordOnly, fmt.Sprintf("“%s” keeps only the record of %s: its files were let go, so it cannot be put into use, read, compared, stored again or exported. Versions with their files: %s", u.Name, e.Label, these), details)
	}
	return failWith(CodeVersionRecordOnly, fmt.Sprintf("%s of “%s” was dropped before records were kept: only its number is known. Versions with their files: %s", e.Label, u.Name, these), details)
}

// counts is how many versions of a unit are whole, and how many there are
// that something is kept of: whole or a record.
func (s *Store) counts(ctx context.Context, unit string) (whole, all int, err error) {
	err = s.db.QueryRowContext(ctx, "SELECT (SELECT count(*) FROM versions WHERE unit=?), (SELECT count(*) FROM version_records WHERE unit=?)", unit, unit).Scan(&whole, &all)
	return whole, whole + all, err
}

// withRecords lists the entries of a history that are not only a name, as many as
// most, newest first.
func withRecords(entries []Entry, most int) []Entry {
	out := slices.DeleteFunc(slices.Clone(entries), func(e Entry) bool { return e.Keeps == KeepsName })
	return out[:min(len(out), most)]
}
