package webunit

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yosukeno/pogo/webservice"
)

// day is what the nth version stored days from today is called: today(1) is
// what the first one stored today is called.
func day(days, nth int) string { return DayLabel(time.Now().AddDate(0, 0, days), nth).String() }

func today(nth int) string { return day(0, nth) }

// beijing is a time of a day in Beijing.
func beijing(year int, month time.Month, d, hour, minute int) time.Time {
	return time.Date(year, month, d, hour, minute, 0, 0, time.FixedZone("CST", 8*60*60))
}

// What a version may be called: v, the day and after rc the count of the day;
// leading zeros, capitals and the dot after rc may be there or not, the v may
// be left out, and comes back. A label from before, v2.0.0, is read too.
func TestParseLabel(t *testing.T) {
	for text, want := range map[string]string{
		"v26.11.30-rc.2": "v26.11.30-rc.2", "26.11.30-rc.2": "v26.11.30-rc.2", " V26.12.01-RC.1 ": "v26.12.1-rc.1", "v26.11.30-rc2": "v26.11.30-rc.2",
		"v26.1.5-rc.10": "v26.1.5-rc.10", "v26.11.30-rc.999999999": "v26.11.30-rc.999999999",
		"v1.2.3": "v1.2.3", "2.10.0": "v2.10.0", " v0.0.0 ": "v0.0.0", "v999999999.0.25": "v999999999.0.25", "v01.0.0": "v1.0.0",
	} {
		label, err := ParseLabel(text)
		if err != nil || label.String() != want {
			t.Errorf("%q: %v %v, want %s", text, label, err, want)
		}
	}
	for _, text := range []string{
		"", "v", "1", "v1", "v1.2", "1.2.3.4", "v1.2.3-beta", "v1.2.3+7", "vv1.2.3", "v-1.0.0", "v1.0.0 x", "x v1.0.0", "v1234567890.0.0",
		"版本1.0.0", "v１.0.0", "v1 .0.0", "第 3 版", "3", "v26.11.30-rc.0", "v26.11.30-rc", "v26.11.30-rc.", "v26.11.30-rc.1.2", "v26.11.30-b.1",
		"v26.11.30 -rc.1", "v26.11.30-rc.1234567890", "v26.11.30rc.1", "26-11-30",
	} {
		_, err := ParseLabel(text)
		wantCode(t, err, CodeLabelInvalid)
	}
}

// Labels are ordered by their day and then by the count of the day, as
// numbers, not as text; one from before is below one called after a day of
// this century and above its own counts.
func TestLabelsAreOrderedByDayThenCount(t *testing.T) {
	for _, pair := range [][2]string{
		{"v26.11.30-rc.1", "v26.11.30-rc.2"}, {"v26.11.30-rc.9", "v26.11.30-rc.10"}, {"v26.11.30-rc.3", "v26.12.1-rc.1"},
		{"v26.9.30-rc.7", "v26.10.1-rc.1"}, {"v25.12.31-rc.5", "v26.1.1-rc.1"}, {"v9.0.0", "v26.11.30-rc.1"}, {"v26.11.30-rc.4", "v26.11.30"},
	} {
		lower, _ := ParseLabel(pair[0])
		higher, _ := ParseLabel(pair[1])
		if !lower.Less(higher) || higher.Less(lower) || lower.Less(lower) {
			t.Errorf("%s < %s does not hold", pair[0], pair[1])
		}
	}
	for text, dated := range map[string]bool{
		"v26.2.28-rc.1": true, "v24.2.29-rc.1": true, "v26.12.31-rc.3": true, "v0.1.1-rc.1": true, "v99.12.31-rc.1": true,
		"v26.2.29-rc.1": false, "v26.13.1-rc.1": false, "v26.4.31-rc.1": false, "v26.0.1-rc.1": false, "v26.1.0-rc.1": false,
		"v100.1.1-rc.1": false, "v26.1.1": false, "v2.0.0": false,
	} {
		label, err := ParseLabel(text)
		if err != nil || label.dated() != dated {
			t.Errorf("%s: dated %v, %v", text, label.dated(), err)
		}
	}
	labels := Labels{1: {Major: 26, Minor: 11, Patch: 29, RC: 3}, 2: {Major: 26, Minor: 11, Patch: 30, RC: 1}}
	if top, _ := labels.highest(); top.String() != "v26.11.30-rc.1" {
		t.Fatalf("highest: %s", top)
	}
	// A label from before is called after its number where it is not there:
	// one dropped before versions had labels. Zero is none.
	if got := labels.Of(1) + " " + labels.Of(7) + " " + labels.Of(0); got != "v26.11.29-rc.3 v7.0.0 " {
		t.Fatalf("of: %q", got)
	}
}

// The next version is the first of the day where the day has none, else the
// next one of the day; days are Beijing time. Where the highest is called
// after a later day, it is the next one of that day: never lower.
func TestTheNextVersionIsCalledAfterTheDay(t *testing.T) {
	noon := beijing(2026, 11, 30, 12, 0)
	for _, c := range []struct {
		labels Labels
		now    time.Time
		want   string
	}{
		{Labels{}, noon, "v26.11.30-rc.1"},
		{Labels{1: {26, 11, 29, 3}}, noon, "v26.11.30-rc.1"},
		{Labels{1: {26, 11, 30, 1}, 2: {26, 11, 30, 2}}, noon, "v26.11.30-rc.3"},
		{Labels{1: {26, 11, 30, 1}, 2: {26, 11, 30, 2}}, beijing(2026, 12, 1, 0, 30), "v26.12.1-rc.1"},
		{Labels{1: {26, 11, 30, 1}}, time.Date(2026, 11, 30, 16, 0, 0, 0, time.UTC), "v26.12.1-rc.1"},
		{Labels{1: {26, 11, 30, 1}}, time.Date(2026, 11, 30, 15, 59, 0, 0, time.UTC), "v26.11.30-rc.2"},
		{Labels{1: {26, 12, 25, 1}}, noon, "v26.12.25-rc.2"},
		{Labels{1: {Major: 3}}, noon, "v26.11.30-rc.1"},
		{Labels{1: {Major: 30}}, noon, "v30.0.1-rc.1"},
		{Labels{1: {Major: 26, Minor: 11, Patch: 30}}, noon, "v26.11.31-rc.1"},
		{Labels{1: {26, 1, 1, labelPartMax}}, beijing(2025, 1, 1, 9, 0), ""},
	} {
		if got := c.labels.Next(c.now); got != c.want {
			t.Errorf("%v at %v: %q, want %q", c.labels, c.now, got, c.want)
		}
	}
	if got := DayLabel(beijing(2027, 1, 5, 23, 59), 12).String(); got != "v27.1.5-rc.12" {
		t.Fatalf("day label: %s", got)
	}
}

// labelsOf are what the versions of a unit are called, newest first: each
// that it was given, whole or not (records.go).
func (f *fixture) labelsOf(id string) string {
	f.t.Helper()
	_, history, err := f.host.History(ctx(), alice, id)
	if err != nil {
		f.t.Fatal(err)
	}
	out := []string{}
	for _, e := range history {
		out = append(out, fmt.Sprintf("%d=%s", e.Number, e.Label))
	}
	return strings.Join(out, " ")
}

// edit stores a version that changes one file, called as asked.
func (f *fixture) edit(id string, base int, content, label string) (Version, error) {
	return f.host.Edit(ctx(), alice, id, Edit{Base: base, Put: []EditedFile{{Path: "app.py", Content: []byte(content)}}, Label: label, By: "alice"})
}

// The first version stored today is today's first, and each next one the next
// of the day, unless whoever stores it says what it is called: after a day,
// higher than every one there is. A label that is taken, is not higher, is
// from before or is not one at all is refused, and nothing is stored.
func TestVersionsAreLabelled(t *testing.T) {
	f := newFixture(t)
	out := f.imported(alice, plainProject(), false)
	id := out.Unit.ID
	if out.Label != today(1) {
		t.Fatalf("first: %q", out.Label)
	}
	v, err := f.host.View(ctx(), alice, id)
	if err != nil || v.CurrentVersionLabel != today(1) || v.LatestVersionLabel != today(1) || v.NextVersionLabel != today(2) {
		t.Fatalf("view: %+v %v", v, err)
	}
	second, err := f.edit(id, 1, "print(2)\n", "")
	if err != nil || second.Label != today(2) {
		t.Fatalf("second: %+v %v", second, err)
	}
	// Written without its v, and with spaces around: it is called as labels are.
	third, err := f.edit(id, 2, "print(3)\n", " "+strings.TrimPrefix(day(1, 1), "v")+" ")
	if err != nil || third.Label != day(1, 1) {
		t.Fatalf("third: %+v %v", third, err)
	}
	for label, code := range map[string]string{
		day(1, 1): CodeLabelTaken, today(1): CodeLabelTaken, strings.TrimPrefix(today(2), "v"): CodeLabelTaken,
		today(5): CodeLabelNotHigher, day(-1, 1): CodeLabelNotHigher,
		"v3": CodeLabelInvalid, "v99.0.0": CodeLabelInvalid, "v26.2.30-rc.1": CodeLabelInvalid, "2026.11.30-rc.1": CodeLabelInvalid, "第 4 版": CodeLabelInvalid,
	} {
		_, err := f.edit(id, 3, "print('refused')\n", label)
		wantCode(t, err, code)
		if code != CodeLabelInvalid && details(err)["latest"] != day(1, 1) {
			t.Errorf("%s: %v", label, details(err))
		}
	}
	if got, want := f.labelsOf(id), "3="+day(1, 1)+" 2="+today(2)+" 1="+today(1); got != want {
		t.Fatalf("after the refusals: %s, want %s", got, want)
	}
	fourth, err := f.edit(id, 3, "print(4)\n", "")
	if err != nil || fourth.Label != day(1, 2) {
		t.Fatalf("after one called after tomorrow, tomorrow's next: %+v %v", fourth, err)
	}
	// Storing an earlier one again is a new version as well.
	unit, copied, err := f.host.Copy(ctx(), alice, id, 1, Copy{Base: 4, Label: day(2, 1), By: "alice"})
	if err != nil || copied.Label != day(2, 1) || copied.Note != "以 "+today(1)+" 为准" || unit.Last != 5 {
		t.Fatalf("copy: %+v %+v %v", unit, copied, err)
	}
	// 2 keeps only its record by now; 1, in use, is whole, and so is the newest.
	_, _, err = f.host.Copy(ctx(), alice, id, 2, Copy{Base: 5, By: "alice"})
	wantCode(t, err, CodeVersionRecordOnly)
	if _, err = f.edit(id, 5, "print(6)\n", ""); err != nil {
		t.Fatal(err)
	}
	_, _, err = f.host.Copy(ctx(), alice, id, 1, Copy{Base: 6, Label: day(2, 1), By: "alice"})
	wantCode(t, err, CodeLabelTaken)
	_, copied, err = f.host.Copy(ctx(), alice, id, 1, Copy{Base: 6, By: "alice"})
	if err != nil || copied.Label != day(2, 3) {
		t.Fatalf("copy by default: %+v %v", copied, err)
	}
	if got, want := f.labelsOf(id), "7="+day(2, 3)+" 6="+day(2, 2)+" 5="+day(2, 1)+" 4="+day(1, 2)+" 3="+day(1, 1)+" 2="+today(2)+" 1="+today(1); got != want {
		t.Fatalf("labels: %s, want %s", got, want)
	}
	v, err = f.host.View(ctx(), alice, id)
	if err != nil || v.CurrentVersionLabel != today(1) || v.LatestVersionLabel != day(2, 3) || v.NextVersionLabel != day(2, 4) {
		t.Fatalf("view: %+v %v", v, err)
	}
	// What the versions of the other service of the account are called is its own.
	other := f.imported(alice, merged(plainProject(), map[string]string{"app.py": "print('other')\n"}), false)
	if other.Label != today(1) {
		t.Fatalf("another service's first: %q", other.Label)
	}
}

// What a new service's first version is called can be said too, also of one
// made from a skeleton.
func TestTheFirstVersionCanBeLabelled(t *testing.T) {
	f := newFixture(t)
	imp := f.check(alice, zipped(t, plainProject()))
	out, err := f.host.Confirm(ctx(), alice, Confirmation{Token: imp.Token, Mode: imp.Mode, Name: "演示", Label: day(1, 3), By: "alice"}, false)
	if err != nil || out.Label != day(1, 3) {
		t.Fatalf("import: %+v %v", out, err)
	}
	if v, err := f.host.View(ctx(), alice, out.Unit.ID); err != nil || v.NextVersionLabel != day(1, 4) {
		t.Fatalf("next after %s: %+v %v", day(1, 3), v, err)
	}
	u, err := f.host.Create(ctx(), alice, New{Agent: "agent-1", Name: "新服务", Label: day(2, 1), By: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	if got := f.labelsOf(u.ID); got != "1="+day(2, 1) {
		t.Fatalf("skeleton: %s", got)
	}
	// One that is not a label, or one from before, stores no service at all.
	before, _ := f.host.Count(ctx(), alice)
	for _, label := range []string{"2.0", "v2.0.0"} {
		_, err = f.host.Create(ctx(), alice, New{Agent: "agent-1", Name: "另一个", Label: label, By: "alice"})
		wantCode(t, err, CodeLabelInvalid)
	}
	if after, _ := f.host.Count(ctx(), alice); after != before {
		t.Fatalf("%d services, %d before", after, before)
	}
}

// A label outlives its version: whatever names a version that was dropped,
// names it by what it was called; and no label is given twice.
func TestLabelsOutliveTheirVersions(t *testing.T) {
	f := newFixture(t)
	id := f.imported(alice, plainProject(), false).Unit.ID
	if _, err := f.edit(id, 1, "print(2)\n", day(1, 1)); err != nil {
		t.Fatal(err)
	}
	if _, err := f.edit(id, 2, "print(3)\n", ""); err != nil {
		t.Fatal(err)
	}
	if got, want := f.labelsOf(id), "3="+day(1, 2)+" 2="+day(1, 1)+" 1="+today(1); got != want {
		t.Fatalf("labels: %s, want %s", got, want)
	}
	if got := f.keepsOf(id); got != "3:files 2:record 1:files" {
		t.Fatalf("kept whole: %s", got) // the one in use and the newest
	}
	u, err := f.host.unit(ctx(), alice, id)
	if err != nil {
		t.Fatal(err)
	}
	labels, err := f.host.Labels(ctx(), u)
	if err != nil || labels.Of(2) != day(1, 1) {
		t.Fatalf("a dropped version: %q %v", labels.Of(2), err)
	}
	_, err = f.edit(id, 3, "print(4)\n", day(1, 1))
	wantCode(t, err, CodeLabelTaken)
}

// rawStore is the store's database, opened beside it while the host is closed.
func (f *fixture) rawStore() *sql.DB {
	f.t.Helper()
	name := filepath.Join(f.store.Dir(), "units.db")
	db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: filepath.ToSlash(name)}).String()+"?_pragma=foreign_keys(ON)")
	if err != nil {
		f.t.Fatal(err)
	}
	f.t.Cleanup(func() { _ = db.Close() })
	return db
}

// rawExec runs statements on a database, or fails the test.
func rawExec(t *testing.T, db *sql.DB, statements ...string) {
	t.Helper()
	for _, statement := range statements {
		if _, err := db.Exec(statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
}

// Labels do not raise the version of the database: a build from before them
// opens a store that has them, and going back to one takes nothing to undo.
func TestLabelsLeaveTheSchemaVersionAsItIs(t *testing.T) {
	f := newFixture(t)
	f.imported(alice, plainProject(), false)
	f.close()
	db := f.rawStore()
	var version int
	if err := db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != len(schema) || version != 11 {
		t.Fatalf("user_version %d, %d steps: %v", version, len(schema), err)
	}
	for _, step := range schema {
		if strings.Contains(step, "version_labels") {
			t.Fatal("the labels are a step of the schema")
		}
	}
	var n, rc int
	if err := db.QueryRow("SELECT count(*), sum(rc) FROM version_labels").Scan(&n, &rc); err != nil || n != 1 || rc != 1 {
		t.Fatalf("labels: %d, rc %d: %v", n, rc, err)
	}
	_ = db.Close()
	f.open()
}

// storedAt sets when versions were stored, by number, whole or a record.
func storedAt(t *testing.T, db *sql.DB, unit string, times map[int]time.Time) {
	t.Helper()
	for number, when := range times {
		for _, table := range []string{"versions", "version_records"} {
			if _, err := db.Exec("UPDATE "+table+" SET created_at=? WHERE unit=? AND number=?", stamp(when), unit, number); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// A store from before versions had labels has its versions called after the
// days they were stored, Beijing time, in the order of their numbers, when it
// is opened; the next one carries on from today. So are versions that a build
// from before stored meanwhile, going back to it and forth again: one from
// before labels (no label) and one from before days (v27.0.0, without rc).
func TestVersionsFromBeforeLabels(t *testing.T) {
	f := newFixture(t)
	id := f.imported(alice, plainProject(), false).Unit.ID
	f.edited(id, 1, map[string]string{"app.py": "print(2)\n"})
	f.edited(id, 2, map[string]string{"app.py": "print(3)\n"})
	f.close()
	db := f.rawStore()
	// The store as a build from before labels left it.
	rawExec(t, db, "DROP TABLE version_labels")
	// 23:30 and 00:30 Beijing time are on the 26th and 27th, though both are on
	// the 26th in UTC.
	storedAt(t, db, id, map[int]time.Time{1: beijing(2026, 11, 26, 10, 0), 2: beijing(2026, 11, 26, 23, 30), 3: beijing(2026, 11, 27, 0, 30)})
	_ = db.Close()
	f.open()
	if got := f.labelsOf(id); got != "3=v26.11.27-rc.1 2=v26.11.26-rc.2 1=v26.11.26-rc.1" {
		t.Fatalf("called after their days: %s", got)
	}
	if v, err := f.host.View(ctx(), alice, id); err != nil || v.NextVersionLabel != today(1) {
		t.Fatalf("next: %+v %v", v, err)
	}
	f.edited(id, 3, map[string]string{"app.py": "print(4)\n"})
	f.edited(id, 4, map[string]string{"app.py": "print(5)\n"})
	f.close()
	db = f.rawStore()
	// Version 4 as a build from before labels stored it, version 5 as one from
	// before days (r88) did.
	rawExec(t, db, "DELETE FROM version_labels WHERE number=4", "UPDATE version_labels SET major=27, minor=0, patch=0, rc=0 WHERE number=5")
	storedAt(t, db, id, map[int]time.Time{4: beijing(2026, 11, 28, 9, 0), 5: beijing(2026, 11, 28, 9, 5)})
	_ = db.Close()
	f.open()
	if got := f.labelsOf(id); got != "5=v26.11.28-rc.2 4=v26.11.28-rc.1 3=v26.11.27-rc.1 2=v26.11.26-rc.2 1=v26.11.26-rc.1" {
		t.Fatalf("labelled again: %s", got)
	}
	// And a build from before that deletes the service deletes its labels.
	f.close()
	db = f.rawStore()
	rawExec(t, db, "DELETE FROM units WHERE id='"+id+"'")
	var n int
	if err := db.QueryRow("SELECT count(*) FROM version_labels WHERE unit=?", id).Scan(&n); err != nil || n != 0 {
		t.Fatalf("%d labels left: %v", n, err)
	}
	_ = db.Close()
	f.open()
}

// A store whose versions were called v1.0.0, v2.0.0 (r88), in a table that
// could not hold two versions of a day, has the table made over and every
// label called after the day of its version, the dropped ones too: after the
// version before them, or the first that is kept. Nothing else changes, and
// opening it again changes nothing.
func TestLabelsFromBeforeAreCalledAfterTheirDays(t *testing.T) {
	f := newFixture(t)
	id := f.imported(alice, plainProject(), false).Unit.ID
	f.edited(id, 1, map[string]string{"app.py": "print(2)\n"})
	f.edited(id, 2, map[string]string{"app.py": "print(3)\n"})
	f.edited(id, 3, map[string]string{"app.py": "print(4)\n"})
	other := f.imported(alice, merged(plainProject(), map[string]string{"app.py": "print('other')\n"}), false).Unit.ID
	f.close()
	db := f.rawStore()
	rawExec(t, db,
		"DROP TABLE version_labels",
		`CREATE TABLE version_labels (
	unit   TEXT NOT NULL REFERENCES units(id) ON DELETE CASCADE,
	number INTEGER NOT NULL CHECK(number > 0),
	major  INTEGER NOT NULL CHECK(major >= 0),
	minor  INTEGER NOT NULL CHECK(minor >= 0),
	patch  INTEGER NOT NULL CHECK(patch >= 0),
	PRIMARY KEY(unit, number),
	UNIQUE(unit, major, minor, patch)
) STRICT, WITHOUT ROWID`,
		// Version 1 was dropped since; version 3 was called v2.1.0 when it was stored.
		"INSERT INTO version_labels VALUES('"+id+"',1,1,0,0),('"+id+"',2,2,0,0),('"+id+"',3,2,1,0),('"+id+"',4,3,0,0),('"+other+"',1,1,0,0)",
		"DELETE FROM versions WHERE unit='"+id+"' AND number=1",
	)
	storedAt(t, db, id, map[int]time.Time{2: beijing(2026, 11, 26, 10, 0), 3: beijing(2026, 11, 26, 11, 0), 4: beijing(2026, 11, 27, 9, 0)})
	storedAt(t, db, other, map[int]time.Time{1: beijing(2026, 11, 29, 21, 0)})
	// Of every version something is kept: whole, or a record.
	const kept = "SELECT (SELECT count(*) FROM versions) + (SELECT count(*) FROM version_records)"
	var before int
	if err := db.QueryRow(kept).Scan(&before); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()
	f.open()
	want := "4=v26.11.27-rc.1 3=v26.11.26-rc.3 2=v26.11.26-rc.2 1=v26.11.26-rc.1"
	if got := f.labelsOf(id); got != want {
		t.Fatalf("called after their days: %s", got)
	}
	u, err := f.host.unit(ctx(), alice, id)
	if err != nil {
		t.Fatal(err)
	}
	if labels, err := f.host.Labels(ctx(), u); err != nil || labels.Of(1) != "v26.11.26-rc.1" {
		t.Fatalf("the dropped one: %q %v", labels.Of(1), err)
	}
	if got := f.labelsOf(other); got != "1=v26.11.29-rc.1" {
		t.Fatalf("the other service: %s", got)
	}
	// A day holds more than one version now.
	f.edited(id, 4, map[string]string{"app.py": "print(5)\n"})
	f.edited(id, 5, map[string]string{"app.py": "print(6)\n"})
	want = "6=" + today(2) + " 5=" + today(1) + " " + want
	if got := f.labelsOf(id); got != want {
		t.Fatalf("two of today: %s", got)
	}
	f.close()
	db = f.rawStore()
	var version, after, rc, dated int
	if err := db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != 11 {
		t.Fatalf("user_version %d: %v", version, err)
	}
	if err := db.QueryRow(kept).Scan(&after); err != nil || after != before+2 {
		t.Fatalf("%d versions, %d before: %v", after, before, err)
	}
	if err := db.QueryRow("SELECT count(*), count(*) FILTER (WHERE rc>0) FROM version_labels").Scan(&rc, &dated); err != nil || rc != 7 || dated != 7 {
		t.Fatalf("%d labels, %d after days: %v", rc, dated, err)
	}
	_ = db.Close()
	f.open()
	if got := f.labelsOf(id); got != want {
		t.Fatalf("opened again: %s", got)
	}
}

// What names versions by number names them by label as well: requests,
// builds, notices, settings, differences and refusals.
func TestWhatNamesAVersionSaysWhatItIsCalled(t *testing.T) {
	f := newFixture(t)
	id := f.imported(alice, plainProject(), false).Unit.ID
	if _, err := f.edit(id, 1, "print(2)\n", day(1, 1)); err != nil {
		t.Fatal(err)
	}
	d, err := f.host.Diff(ctx(), alice, id, 2, 0, "")
	if err != nil || d.VersionLabel != day(1, 1) || d.BaseLabel != today(1) {
		t.Fatalf("diff: %+v %v", d, err)
	}
	file, err := f.host.File(ctx(), alice, id, 2, "app.py")
	if err != nil || file.Label != day(1, 1) {
		t.Fatalf("file: %+v %v", file, err)
	}
	config, err := f.host.Config(ctx(), alice, id)
	if err != nil || config.VersionLabel != today(1) {
		t.Fatalf("settings: %+v %v", config, err)
	}
	_, err = f.edit(id, 1, "print('late')\n", "")
	wantCode(t, err, CodeVersionStale)
	if got := details(err); got["base_label"] != today(1) || got["latest_label"] != day(1, 1) || !strings.Contains(err.Error(), today(1)+" is not the newest version any more: there is "+day(1, 1)) {
		t.Fatalf("stale: %v %v", got, err)
	}
	u, err := f.host.unit(ctx(), alice, id)
	if err != nil {
		t.Fatal(err)
	}
	// A label from before, in an old conversation, names none of them.
	for _, gone := range []string{"v7.0.0", "v1.0.0", "v26.1.1-rc.1"} {
		_, err = f.host.findVersion(ctx(), u, webservice.VersionRef{Label: gone})
		wantCode(t, err, CodeNotFound)
		if !strings.Contains(err.Error(), "has no version "+gone+"; it keeps "+day(1, 1)+", "+today(1)) {
			t.Fatalf("not found: %v", err)
		}
	}
	for _, ref := range []webservice.VersionRef{{Label: day(1, 1)}, {Label: strings.TrimPrefix(day(1, 1), "v")}, {Number: 2}} {
		if v, err := f.host.findVersion(ctx(), u, ref); err != nil || v.Number != 2 {
			t.Fatalf("%+v: %+v %v", ref, v, err)
		}
	}
}

// An Agent says what the version it proposes is called, or leaves it to the
// day. A label that will not do is refused before anything is stored or
// anybody asked; one whose card could not be shown is taken back, label and
// all.
func TestAnAgentLabelsWhatItProposes(t *testing.T) {
	f := newFixture(t)
	id := f.imported(alice, plainProject(), true).Unit.ID
	f.ready(id)
	d := f.desk("c1")
	d.checkout(id, "copy", 0)
	d.write("copy", map[string]string{"app.py": "print('two')\n"})
	nobody := &people{}
	for label, code := range map[string]string{today(1): CodeLabelTaken, day(-1, 1): CodeLabelNotHigher, "v1.1": CodeLabelInvalid, "第二版": CodeLabelInvalid, "v1.1.0": CodeLabelInvalid} {
		_, err := f.host.Propose(ctx(), d.next(), "", "copy", "two", label, nobody.asking())
		wantCode(t, err, code)
	}
	if nobody.asked != 0 || len(nobody.seen()) != 0 || f.numbers(id) != "[1]" {
		t.Fatalf("asked %d, cards %v, versions %s", nobody.asked, nobody.seen(), f.numbers(id))
	}
	// A card that cannot be shown: the version goes, and its label is free again.
	refused := &people{fail: webservice.Fail("CONFIRMATION_UNAVAILABLE", "nobody")}
	_, err := f.host.Propose(ctx(), d.next(), "", "copy", "two", strings.TrimPrefix(day(1, 1), "v"), refused.asking())
	wantCode(t, err, "CONFIRMATION_UNAVAILABLE")
	if cards := refused.seen(); len(cards) != 1 || cards[0].VersionLabel != day(1, 1) || cards[0].CurrentLabel != today(1) || cards[0].BaseLabel != today(1) || f.numbers(id) != "[1]" {
		t.Fatalf("%+v %s", cards, f.numbers(id))
	}
	people := declines("")
	p, err := f.host.Propose(ctx(), d.next(), "", "copy", "two", day(1, 1), people.asking())
	if err != nil || p.Request.Version != 2 || p.Request.Label != day(1, 1) || p.Request.BaseLabel != today(1) || people.seen()[0].VersionLabel != day(1, 1) {
		t.Fatalf("%+v %v", p, err)
	}
	// Repeated under the same name with another label, it is another order.
	w := d.next()
	d.write("copy", map[string]string{"app.py": "print('three')\n"})
	if p, err = f.host.Propose(ctx(), w, "", "copy", "three", "", declines("").asking()); err != nil || p.Request.Label != day(1, 2) {
		t.Fatalf("by default: %+v %v", p, err)
	}
	_, err = f.host.Propose(ctx(), w, "", "copy", "three", day(1, 2), declines("").asking())
	wantCode(t, err, CodeIdempotencyConflict)
	if p, err = f.host.Propose(ctx(), w, "", "copy", "three", "", declines("").asking()); err != nil || p.Request.Label != day(1, 2) || p.Request.Version != 3 {
		t.Fatalf("repeated: %+v %v", p, err)
	}
	// Checked out by its label, or by its number as calls from before name it.
	for _, ref := range []webservice.VersionRef{{Label: day(1, 1)}, {Number: 2}} {
		out, err := f.host.Checkout(ctx(), f.desk(fmt.Sprint("c-", ref.Number)).next(), id, "", ref)
		if err != nil || out.Version != 2 {
			t.Fatalf("%+v: %+v %v", ref, out, err)
		}
	}
	_, err = f.host.Checkout(ctx(), f.desk("c-gone").next(), id, "", webservice.VersionRef{Label: "v9.0.0"})
	wantCode(t, err, CodeNotFound)
	if got, want := fmt.Sprint(details(err)["versions"]), "["+day(1, 2)+" "+day(1, 1)+" "+today(1)+"]"; got != want {
		t.Fatalf("what it keeps: %v, want %s", got, want)
	}
}

// An activation an Agent asks for names the version by its label, and the
// card says what the versions are called.
func TestAnAgentAsksForAVersionByItsLabel(t *testing.T) {
	f := newFixture(t)
	id := f.imported(alice, plainProject(), true).Unit.ID
	f.ready(id)
	if _, err := f.edit(id, 1, "print(2)\n", day(1, 1)); err != nil {
		t.Fatal(err)
	}
	d := f.desk("c1")
	var shown []AskCard
	confirming := Confirming{
		Answered: func() error { return nil },
		Confirm: func(_ context.Context, card AskCard) (Answer, error) {
			shown = append(shown, card)
			return Answer{Declined: true}, nil
		},
	}
	if _, err := f.host.AgentAsk(ctx(), d.next(), Ask{Kind: AskActivate, Unit: id, Label: strings.TrimPrefix(day(1, 1), "v")}, confirming); err != nil {
		t.Fatal(err)
	}
	if len(shown) != 1 || shown[0].Version != 2 || shown[0].VersionLabel != day(1, 1) || shown[0].Current != 1 || shown[0].CurrentLabel != today(1) {
		t.Fatalf("%+v", shown)
	}
	_, err := f.host.AgentAsk(ctx(), d.next(), Ask{Kind: AskActivate, Unit: id, Label: "v3.0.0"}, confirming)
	wantCode(t, err, CodeNotFound)
	if !strings.Contains(err.Error(), "has no version v3.0.0; it keeps "+day(1, 1)+", "+today(1)) || len(shown) != 1 {
		t.Fatalf("%v, %d cards", err, len(shown))
	}
}
