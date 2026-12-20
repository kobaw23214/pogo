package webunit

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	_ "time/tzdata" // the zone of the days is there wherever the program runs

	"github.com/yosukeno/pogo/webservice"
)

// What a version is called. A version has a number, which says which it is and
// is never shown, and a label, which is what people and Agents call it: the day
// it was stored and which of that day's versions of its unit it is.
// v26.11.30-rc.2 is the second version stored on 30 November 2026: v, the
// last two digits of the year, the month and the day, without leading zeros,
// and after rc the count of the day. Days are Beijing time unless
// POGO_VERSION_TIME_ZONE names another zone. Each version of a unit is
// labelled higher than every one before it, so the newest is also the highest,
// and no label is used twice; whoever stores a version may call it after
// another day or count, as long as it is higher.
//
// Versions were called v1.0.0, v2.0.0 and so on before (r88). A store with
// labels like that has them renamed when it is opened, after the day each
// version was stored (prepareLabels). A version dropped before versions had
// labels at all is called after its number: version 3 is v3.0.0.

// Error codes of labels. Details: "label", what was given, and "latest", the
// label of the highest version there is.
const (
	CodeLabelInvalid   = "VERSION_LABEL_INVALID"
	CodeLabelTaken     = "VERSION_LABEL_TAKEN"
	CodeLabelNotHigher = "VERSION_LABEL_NOT_HIGHER"
)

// Label is what a version is called: the day, as Major (the year's last two
// digits), Minor (the month) and Patch (the day), and RC, which of that day's
// versions it is. A label from before, v2.0.0, has no RC.
type Label struct{ Major, Minor, Patch, RC int }

// labelPartMax is the highest a part of a label goes: nine digits.
const labelPartMax = 999_999_999

func (l Label) String() string {
	if l.RC > 0 {
		return fmt.Sprintf("v%d.%d.%d-rc.%d", l.Major, l.Minor, l.Patch, l.RC)
	}
	return fmt.Sprintf("v%d.%d.%d", l.Major, l.Minor, l.Patch)
}

// Less reports whether l is lower than other: by the day, then by the count
// of the day. A label from before, without a count, is above every one of its
// numbers that has one, as a release is above its candidates.
func (l Label) Less(other Label) bool {
	switch {
	case l.Major != other.Major:
		return l.Major < other.Major
	case l.Minor != other.Minor:
		return l.Minor < other.Minor
	case l.Patch != other.Patch:
		return l.Patch < other.Patch
	case l.RC == other.RC:
		return false
	case l.RC == 0:
		return false
	case other.RC == 0:
		return true
	}
	return l.RC < other.RC
}

// dated reports whether l is called after a day that there is, with a count
// of the day: what a new version is called.
func (l Label) dated() bool {
	if l.RC < 1 || l.Major > 99 || l.Minor < 1 || l.Minor > 12 || l.Patch < 1 || l.Patch > 31 {
		return false
	}
	day := time.Date(2000+l.Major, time.Month(l.Minor), l.Patch, 12, 0, 0, 0, time.UTC)
	return day.Month() == time.Month(l.Minor) && day.Day() == l.Patch
}

// labelZoneName is the zone whose days versions are called after where
// POGO_VERSION_TIME_ZONE names none: Beijing time.
const labelZoneName = "Asia/Shanghai"

// labelZone is the zone whose days versions are called after.
var labelZone = sync.OnceValue(func() *time.Location {
	for _, name := range []string{strings.TrimSpace(os.Getenv("POGO_VERSION_TIME_ZONE")), labelZoneName} {
		if name == "" || name == "Local" {
			continue
		}
		if zone, err := time.LoadLocation(name); err == nil {
			return zone
		}
	}
	return time.FixedZone("UTC+8", 8*60*60)
})

// DayLabel is what the nth version stored on the day of t is called.
func DayLabel(t time.Time, nth int) Label {
	t = t.In(labelZone())
	return Label{Major: t.Year() % 100, Minor: int(t.Month()), Patch: t.Day(), RC: nth}
}

// labelText is how a label may be written: v, the three numbers of the day and
// the count of the day after -rc., v26.11.30-rc.2; leading zeros, a capital V
// or RC and the dot after rc may be there or not, and the v left out. Without
// the count, it is a label from before, v2.0.0.
var labelText = regexp.MustCompile(`^[vV]?([0-9]{1,9})\.([0-9]{1,9})\.([0-9]{1,9})(?:-[rR][cC]\.?([0-9]{1,9}))?$`)

// labelHow is how a label is written, for a refusal.
const labelHow = "a version is called after the day it is stored, like v26.11.30-rc.1: v, the year's last two digits, the month and the day, and after -rc. which version of that day it is"

// ParseLabel reads a label as it is written: v26.11.30-rc.2, or 26.11.30-rc.2,
// or a label from before, v2.0.0.
func ParseLabel(text string) (Label, error) {
	m := labelText.FindStringSubmatch(strings.TrimSpace(text))
	if m == nil {
		return Label{}, failWith(CodeLabelInvalid, labelHow, map[string]any{"label": text})
	}
	var parts [4]int
	for i := range parts {
		if m[i+1] != "" {
			parts[i], _ = strconv.Atoi(m[i+1])
		}
	}
	if m[4] != "" && parts[3] == 0 {
		return Label{}, failWith(CodeLabelInvalid, labelHow, map[string]any{"label": text})
	}
	return Label{parts[0], parts[1], parts[2], parts[3]}, nil
}

// legacyLabel is what a version dropped before versions had labels is called.
func legacyLabel(number int) Label { return Label{Major: number} }

// Labels are what a unit's versions are called, by number: those that are
// kept, and those that were dropped since they were labelled.
type Labels map[int]Label

// Of is what a version is called. One that was dropped before versions had
// labels is called after its number; no version, zero, is "".
func (l Labels) Of(number int) string {
	if number <= 0 {
		return ""
	}
	if label, ok := l[number]; ok {
		return label.String()
	}
	return legacyLabel(number).String()
}

// highest is the highest label, and whether there is one.
func (l Labels) highest() (Label, bool) {
	var top Label
	found := false
	for _, label := range l {
		if !found || top.Less(label) {
			top, found = label, true
		}
	}
	return top, found
}

// Next is what the next version is called unless it is called something else,
// stored at now.
func (l Labels) Next(now time.Time) string {
	next, err := l.next(now)
	if err != nil {
		return ""
	}
	return next.String()
}

// next is what a version stored at now is called by default: the first of the
// day, or the next one of the day after the highest there is. That is the day
// of the highest where it is called after now's day or a later one: today has
// versions already, or the clock was set back, or one was called so.
func (l Labels) next(now time.Time) (Label, error) {
	today := DayLabel(now, 1)
	top, found := l.highest()
	if !found || top.Less(today) {
		return today, nil
	}
	if top.RC == 0 {
		// Called v26.0.0 or higher before: after the day it would be.
		if top.Patch >= labelPartMax {
			return Label{}, failWith(CodeLabelInvalid, "there is no next version after "+top.String()+": say what the new version is called", map[string]any{"latest": top.String()})
		}
		return Label{Major: top.Major, Minor: top.Minor, Patch: top.Patch + 1, RC: 1}, nil
	}
	if top.RC >= labelPartMax {
		return Label{}, failWith(CodeLabelInvalid, "there is no next version after "+top.String()+": say what the new version is called", map[string]any{"latest": top.String()})
	}
	return Label{Major: top.Major, Minor: top.Minor, Patch: top.Patch, RC: top.RC + 1}, nil
}

// choose is what a version stored at now is called: what was asked for, which
// must be called after a day and higher than every version there is, or the
// next one of the day.
func (l Labels) choose(asked string, now time.Time) (Label, error) {
	if strings.TrimSpace(asked) == "" {
		return l.next(now)
	}
	label, err := ParseLabel(asked)
	if err != nil {
		return Label{}, err
	}
	top, found := l.highest()
	details := map[string]any{"label": label.String()}
	if found {
		details["latest"] = top.String()
	}
	if !label.dated() {
		return Label{}, failWith(CodeLabelInvalid, labelHow+"; "+label.String()+" is not", details)
	}
	for _, taken := range l {
		if taken == label {
			return Label{}, failWith(CodeLabelTaken, "there is a version "+label.String()+" already: a new version is called higher than "+top.String(), details)
		}
	}
	if found && !top.Less(label) {
		return Label{}, failWith(CodeLabelNotHigher, label.String()+" is not higher than "+top.String()+", the highest version there is: a new version is called higher", details)
	}
	return label, nil
}

// labelSQL is, in a query of version_labels, what the row is called.
const labelSQL = "'v'||major||'.'||minor||'.'||patch||CASE WHEN rc>0 THEN '-rc.'||rc ELSE '' END"

// labelColumn is, in a query, what the version numbered by numberExpr of the
// unit unitExpr is called where it has a label, else "" (labelOr).
func labelColumn(unitExpr, numberExpr string) string {
	return "coalesce((SELECT " + labelSQL + " FROM version_labels l WHERE l.unit=" + unitExpr + " AND l.number=" + numberExpr + "),'')"
}

// labelOr is a label as labelColumn read it, or what a version without one is
// called.
func labelOr(label string, number int) string {
	if label == "" && number > 0 {
		return legacyLabel(number).String()
	}
	return label
}

// labelTable keeps the labels, by unit and number, also of versions that were
// dropped: whatever still names one of those names it as it was. A label goes
// with its unit.
//
// It is not one of the steps of the schema, which would raise the database's
// version: a build from before versions had labels refuses a database newer
// than it knows, and going back to one is to work as it did. Such a build
// opens the store as it is, leaves the table alone, and deletes what is in it
// of a unit with the unit; a version it stores meanwhile is labelled the next
// time a build that knows of labels opens the store (prepareLabels). A build
// that called versions v2.0.0 (r88) reads major, minor and patch and leaves rc
// as it is, 0 for what it labels; the next build that calls versions after
// days renames those.
const labelTable = `CREATE TABLE IF NOT EXISTS version_labels (
	unit   TEXT NOT NULL REFERENCES units(id) ON DELETE CASCADE,
	number INTEGER NOT NULL CHECK(number > 0),
	major  INTEGER NOT NULL CHECK(major >= 0),
	minor  INTEGER NOT NULL CHECK(minor >= 0),
	patch  INTEGER NOT NULL CHECK(patch >= 0),
	rc     INTEGER NOT NULL DEFAULT 0 CHECK(rc >= 0),
	PRIMARY KEY(unit, number),
	UNIQUE(unit, major, minor, patch, rc)
) STRICT, WITHOUT ROWID`

// readLabels reads the labels of a unit.
func readLabels(ctx context.Context, q querier, unit string) (Labels, error) {
	rows, err := q.QueryContext(ctx, "SELECT number, major, minor, patch, rc FROM version_labels WHERE unit=?", unit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	labels := Labels{}
	for rows.Next() {
		var number int
		var l Label
		if err = rows.Scan(&number, &l.Major, &l.Minor, &l.Patch, &l.RC); err != nil {
			return nil, err
		}
		labels[number] = l
	}
	return labels, rows.Err()
}

// labels reads the labels of a unit.
func (s *Store) labels(ctx context.Context, unit string) (Labels, error) {
	return readLabels(ctx, s.db, unit)
}

// Labels reads what the versions of a unit are called.
func (s *Store) Labels(ctx context.Context, u Unit) (Labels, error) {
	return s.labels(ctx, u.ID)
}

// NextLabel is what the next version of a unit with these labels is called
// unless it is called otherwise, were it stored now.
func (s *Store) NextLabel(labels Labels) string { return labels.Next(s.now()) }

// label is what one version of a unit is called.
func (s *Store) label(ctx context.Context, unit string, number int) (string, error) {
	labels, err := s.labels(ctx, unit)
	if err != nil {
		return "", err
	}
	return labels.Of(number), nil
}

// insertLabel writes what a version is called.
func insertLabel(ctx context.Context, tx *sql.Tx, unit string, number int, label Label) error {
	_, err := tx.ExecContext(ctx, "INSERT INTO version_labels(unit,number,major,minor,patch,rc) VALUES(?,?,?,?,?,?)", unit, number, label.Major, label.Minor, label.Patch, label.RC)
	return err
}

// labelVersion labels a new version, stored at now: as asked, or the next one
// of the day.
func labelVersion(ctx context.Context, tx *sql.Tx, unit string, number int, asked string, now time.Time) (Label, error) {
	labels, err := readLabels(ctx, tx, unit)
	if err != nil {
		return Label{}, err
	}
	label, err := labels.choose(asked, now)
	if err != nil {
		return Label{}, err
	}
	return label, insertLabel(ctx, tx, unit, number, label)
}

// prepareLabels makes sure of the table and that every version is called
// after a day. The table is made over where it is from before a day could
// have more than one version (r88). Then each unit that has a version without
// a label (stored before versions had labels, or by a build from before them,
// meanwhile) or labels from before, v2.0.0, has those called after the day
// they were stored, in the order of their numbers; each higher than the one
// before it, which takes the next count of a day where it has to.
func (s *Store) prepareLabels() error {
	ctx := context.Background()
	return s.tx(ctx, func(tx *sql.Tx) error {
		if err := remakeLabelTable(ctx, tx); err != nil {
			return err
		}
		var units []string
		rows, err := tx.QueryContext(ctx, `SELECT unit FROM versions v WHERE NOT EXISTS (SELECT 1 FROM version_labels l WHERE l.unit=v.unit AND l.number=v.number)
			UNION SELECT unit FROM version_records r WHERE NOT EXISTS (SELECT 1 FROM version_labels l WHERE l.unit=r.unit AND l.number=r.number)
			UNION SELECT unit FROM version_labels WHERE rc=0 ORDER BY 1`)
		if err != nil {
			return err
		}
		for rows.Next() {
			var unit string
			if err = rows.Scan(&unit); err != nil {
				rows.Close()
				return err
			}
			units = append(units, unit)
		}
		if err = errors.Join(rows.Err(), rows.Close()); err != nil {
			return err
		}
		for _, unit := range units {
			if err = relabel(ctx, tx, unit, s.now()); err != nil {
				return err
			}
		}
		return nil
	})
}

// remakeLabelTable makes the table, or makes it over with rc where it is from
// before (r88): what was in it stays, with no count of the day.
func remakeLabelTable(ctx context.Context, tx *sql.Tx) error {
	var tables, rc int
	if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_schema WHERE type='table' AND name='version_labels'").Scan(&tables); err != nil {
		return err
	}
	if tables == 0 {
		_, err := tx.ExecContext(ctx, labelTable)
		return err
	}
	if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM pragma_table_info('version_labels') WHERE name='rc'").Scan(&rc); err != nil || rc > 0 {
		return err
	}
	for _, statement := range []string{
		strings.Replace(labelTable, "IF NOT EXISTS version_labels", "version_labels_by_day", 1),
		"INSERT INTO version_labels_by_day(unit,number,major,minor,patch) SELECT unit,number,major,minor,patch FROM version_labels",
		"DROP TABLE version_labels",
		"ALTER TABLE version_labels_by_day RENAME TO version_labels",
	} {
		if _, err := tx.ExecContext(ctx, statement); err != nil {
			return err
		}
	}
	return nil
}

// relabel calls the versions of a unit that have no label, or one from
// before, after the day they were stored, whole or a record (records.go). One
// dropped since is called after the day of the version before it, or of the
// first that is kept, else now.
func relabel(ctx context.Context, tx *sql.Tx, unit string, now time.Time) error {
	labels, err := readLabels(ctx, tx, unit)
	if err != nil {
		return err
	}
	stored := map[int]time.Time{}
	rows, err := tx.QueryContext(ctx, "SELECT number, created_at FROM versions WHERE unit=? UNION ALL SELECT number, created_at FROM version_records WHERE unit=?", unit, unit)
	if err != nil {
		return err
	}
	first := now
	for rows.Next() {
		var number int
		var at int64
		if err = rows.Scan(&number, &at); err != nil {
			rows.Close()
			return err
		}
		stored[number] = unstamp(at)
		if stored[number].Before(first) {
			first = stored[number]
		}
	}
	if err = errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	numbers := []int{}
	taken := map[Label]bool{}
	for number, label := range labels {
		numbers = append(numbers, number)
		if label.RC > 0 {
			taken[label] = true
		}
	}
	for number := range stored {
		if _, ok := labels[number]; !ok {
			numbers = append(numbers, number)
		}
	}
	slices.Sort(numbers)
	if _, err = tx.ExecContext(ctx, "DELETE FROM version_labels WHERE unit=? AND rc=0", unit); err != nil {
		return err
	}
	var before Label
	for _, number := range numbers {
		if label, ok := labels[number]; ok && label.RC > 0 {
			before = label
			continue
		}
		label := DayLabel(first, 1)
		if at, ok := stored[number]; ok {
			label = DayLabel(at, 1)
		}
		if before.RC > 0 && !before.Less(label) {
			label = before
			label.RC++
		}
		for taken[label] {
			label.RC++
		}
		if label.RC > labelPartMax {
			return fmt.Errorf("version %d of %s cannot be called after a day", number, unit)
		}
		if err = insertLabel(ctx, tx, unit, number, label); err != nil {
			return err
		}
		taken[label], before = true, label
	}
	return nil
}

// findVersion is the version of a unit that ref names: by label, or by number,
// as calls from before versions had labels name it. One that is not kept whole
// is refused with what is kept of it (records.go), one that there is no such
// version of with the labels of those that are whole.
func (h *Host) findVersion(ctx context.Context, u Unit, ref webservice.VersionRef) (Version, error) {
	labels, err := h.labels(ctx, u.ID)
	if err != nil {
		return Version{}, err
	}
	number, asked := ref.Number, labels.Of(ref.Number)
	if ref.Label != "" {
		label, err := ParseLabel(ref.Label)
		if err != nil {
			return Version{}, err
		}
		number, asked = 0, label.String()
		for n, l := range labels {
			if l == label {
				number = n
			}
		}
	}
	v, err := h.version(ctx, u.ID, number)
	if codeOf(err) != CodeNotFound && !(err == nil && number == 0) {
		return v, err
	}
	if number > 0 {
		if refused := h.notWhole(ctx, u, number); refused != nil {
			return Version{}, refused
		}
	}
	kept := []string{}
	if versions, listErr := h.versions(ctx, u.ID); listErr == nil {
		for _, v := range versions {
			kept = append(kept, v.Label)
		}
	}
	return Version{}, failWith(CodeNotFound, fmt.Sprintf("“%s” has no version %s; it keeps %s", u.Name, asked, strings.Join(kept, ", ")), map[string]any{"versions": kept})
}

// labelled adds to a refusal's details what the versions it names by number
// are called: "based_on_label" beside "based_on", and so on.
func (h *Host) labelled(ctx context.Context, unit string, err error) error {
	var refused *webservice.Error
	if !errors.As(err, &refused) || refused.Details == nil {
		return err
	}
	var labels Labels
	for _, key := range []string{"base", "based_on", "latest", "version", "current", "restored"} {
		n, ok := refused.Details[key].(int)
		if _, has := refused.Details[key+"_label"]; !ok || n <= 0 || has {
			continue
		}
		if labels == nil {
			if labels, err = h.labels(ctx, unit); err != nil {
				return errors.Join(refused, err)
			}
		}
		refused.Details[key+"_label"] = labels.Of(n)
	}
	return refused
}
