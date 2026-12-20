package webunit

import (
	"bytes"
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yosukeno/pogo/webservice"
)

// A version that nothing needs whole keeps its record: what it was, who
// stored it and when, its note, what it changed, how big it was and how putting
// it into use went. Its list of files goes, and the content no other version
// has, as does the last of what its build printed.
func TestARecordSaysWhatTheVersionWas(t *testing.T) {
	f := newFixture(t)
	id := f.imported(alice, plainProject(), true).Unit.ID
	f.ready(id)
	if _, err := f.host.Edit(ctx(), alice, id, Edit{Base: 1, Note: "只在第二版", By: "bob", Put: []EditedFile{{Path: "only-two.txt", Content: []byte("the content of the second version alone\n")}}}); err != nil {
		t.Fatal(err)
	}
	went := &Outcome{State: "failed", At: time.Now().UTC().Truncate(time.Millisecond), Error: &webservice.Error{Code: "HEALTH_CHECK_FAILED", Message: "did not answer", Details: map[string]any{"path": "/health"}}, Excerpt: "Traceback …", WaitedSeconds: 30}
	if err := f.store.setOutcome(ctx(), id, 2, went); err != nil {
		t.Fatal(err)
	}
	two, err := f.store.version(ctx(), id, 2)
	if err != nil {
		t.Fatal(err)
	}
	// The newest from now on, without the file of its own: the second is
	// needed whole no more.
	f.edited(id, 2, map[string]string{"app.py": "print(3)\n", "only-two.txt": ""})
	if got := f.keepsOf(id); got != "3:files 2:record 1:files" {
		t.Fatal(got)
	}
	r, err := f.store.recordOf(ctx(), id, 2)
	if err != nil {
		t.Fatal(err)
	}
	if r.Label != today(2) || r.Base != 1 || r.Source != SourceEdit || r.Note != "只在第二版" || r.Digest != two.Digest || r.Files != two.Files || r.Bytes != two.Bytes ||
		r.Added != 1 || r.Modified != 0 || r.Deleted != 0 || r.Profile != "python-web" || r.ProfileVersion != "3.11" || r.Builds ||
		!r.CreatedAt.Equal(two.CreatedAt) || r.CreatedBy != "bob" || !r.ReadyAt.IsZero() || r.RecordedAt.IsZero() {
		t.Fatalf("%+v\nof %+v", r, two)
	}
	if o := r.Outcome; o == nil || o.State != "failed" || o.Excerpt != "" || o.WaitedSeconds != 30 || o.Error == nil || o.Error.Code != "HEALTH_CHECK_FAILED" || o.Error.Message != "did not answer" || o.Error.Details != nil {
		t.Fatalf("%+v", r.Outcome)
	}
	if _, err = f.store.version(ctx(), id, 2); code(err) != CodeNotFound {
		t.Fatalf("still whole: %v", err)
	}
	var files int
	if err = f.store.db.QueryRow("SELECT count(*) FROM version_files WHERE vid=?", two.vid).Scan(&files); err != nil || files != 0 {
		t.Fatalf("%d files listed: %v", files, err)
	}
	if err = f.store.collect(ctx()); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(everything(t, filepath.Join(f.dir, "units", "objects")), []byte("the second version alone")) {
		t.Fatal("its content is still there")
	}
	// What the others have of it stays.
	if _, err = f.host.File(ctx(), alice, id, 3, "lib/util.py"); err != nil {
		t.Fatal(err)
	}
}

// Kept whole are the version in use, the one before it, the newest and one
// that is being read; whatever else there is keeps its record.
func TestWhichVersionsAreKeptWhole(t *testing.T) {
	f := newFixture(t)
	id := f.imported(alice, plainProject(), true).Unit.ID
	f.ready(id)
	use := func(number int) {
		t.Helper()
		if _, err := f.host.Activate(ctx(), alice, id, number, "alice"); err != nil {
			t.Fatal(err)
		}
		f.wait(id, "the version", func(v View) bool { return v.State == "ready" && v.CurrentVersion == number && v.Activation == nil })
	}
	f.edited(id, 1, map[string]string{"app.py": "print(2)\n"})
	use(2)
	f.edited(id, 2, map[string]string{"app.py": "print(3)\n"})
	f.edited(id, 3, map[string]string{"app.py": "print(4)\n"})
	if got := f.keepsOf(id); got != "4:files 3:record 2:files 1:files" {
		t.Fatalf("%s: 2 is in use, 1 is the one before it", got)
	}
	// One being read is kept whole until it is read.
	release, err := f.store.pin(ctx(), id, 4)
	if err != nil {
		t.Fatal(err)
	}
	f.edited(id, 4, map[string]string{"app.py": "print(5)\n"})
	if got := f.keepsOf(id); got != "5:files 4:files 3:record 2:files 1:files" {
		t.Fatal(got)
	}
	release()
	release() // once is enough
	f.edited(id, 5, map[string]string{"app.py": "print(6)\n"})
	if got := f.keepsOf(id); got != "6:files 5:record 4:record 3:record 2:files 1:files" {
		t.Fatal(got)
	}
	if pinned := f.store.pinned(id); len(pinned) != 0 {
		t.Fatalf("still pinned: %v", pinned)
	}
	// Going on to another: the one before is the one that was in use.
	use(6)
	if got, v := f.keepsOf(id), f.ready(id); got != "6:files 5:record 4:record 3:record 2:files 1:record" || v.PreviousVersion != 2 {
		t.Fatalf("%s, the one before %d", got, v.PreviousVersion)
	}
	// And back.
	use(2)
	if got, v := f.keepsOf(id), f.ready(id); got != "6:files 5:record 4:record 3:record 2:files 1:record" || v.PreviousVersion != 6 {
		t.Fatalf("%s, the one before %d", got, v.PreviousVersion)
	}
	// What is kept of them is read whole again after a restart.
	f.reopen()
	if got := f.keepsOf(id); got != "6:files 5:record 4:record 3:record 2:files 1:record" {
		t.Fatal(got)
	}
}

// What waits for its owner is whole, and so is the newest version that does
// not: when the one that waits is taken back, the newest is whole and numbers
// are given on from it, never again one a record has.
func TestTheNewestThatDoesNotWaitIsWhole(t *testing.T) {
	f := newFixture(t)
	id := f.imported(alice, plainProject(), true).Unit.ID
	f.ready(id)
	d := f.desk("c1")
	d.checkout(id, "copy", 0)
	d.write("copy", map[string]string{"app.py": "print('two')\n"})
	if p, err := f.host.Propose(ctx(), d.next(), "", "copy", "two", "", declines("").asking()); err != nil || p.Request.Version != 2 || p.Request.State != RequestDeclined {
		t.Fatalf("%+v %v", p, err)
	}
	d.write("copy", map[string]string{"app.py": "print('three')\n"})
	asking := (&people{}).asking()
	asking.Ask = func(context.Context, Card) (Answer, error) {
		// While it waits: 3 is whole, and so is 2, the newest that does not wait.
		if got := f.keepsOf(id); got != "3:files 2:files 1:files" {
			t.Errorf("while 3 waits: %s", got)
		}
		return Answer{}, webservice.Fail("CONFIRMATION_UNAVAILABLE", "nobody")
	}
	_, err := f.host.Propose(ctx(), d.next(), "", "copy", "three", "", asking)
	wantCode(t, err, "CONFIRMATION_UNAVAILABLE")
	if got, u := f.keepsOf(id), f.unit(id); got != "2:files 1:files" || u.Last != 2 {
		t.Fatalf("taken back: %s, the newest %d", got, u.Last)
	}
	f.edited(id, 2, map[string]string{"app.py": "print(3)\n"})
	if got := f.keepsOf(id); got != "3:files 2:record 1:files" {
		t.Fatal(got)
	}
}

// What needs the files of a version that keeps only its record, or that was
// dropped before records were kept, is refused as such: with what is kept of
// it, and the versions that are whole.
func TestWhatNeedsTheFilesOfARecordIsRefused(t *testing.T) {
	f := newFixture(t)
	id := f.imported(alice, plainProject(), true).Unit.ID
	f.ready(id)
	f.edited(id, 1, map[string]string{"app.py": "print(2)\n"})
	f.edited(id, 2, map[string]string{"app.py": "print(3)\n"})
	refused := func(what string, kept string, err error) {
		t.Helper()
		wantCode(t, err, CodeVersionRecordOnly)
		got := details(err)
		if got["version_label"] != today(2) || got["kept"] != kept || fmt.Sprint(got["versions"]) != "["+today(3)+" "+today(1)+"]" {
			t.Fatalf("%s: %v", what, err)
		}
	}
	all := func(kept string) {
		t.Helper()
		_, err := f.host.Activate(ctx(), alice, id, 2, "alice")
		refused("activate", kept, err)
		_, _, err = f.host.Files(ctx(), alice, id, 2)
		refused("files", kept, err)
		_, err = f.host.File(ctx(), alice, id, 2, "app.py")
		refused("file", kept, err)
		_, err = f.host.Diff(ctx(), alice, id, 2, 0, "")
		refused("diff", kept, err)
		_, err = f.host.Diff(ctx(), alice, id, 3, 2, "app.py")
		refused("diff against it", kept, err)
		_, _, err = f.host.Copy(ctx(), alice, id, 2, Copy{By: "alice"})
		refused("copy", kept, err)
		for _, kind := range []string{KindSource, KindDelivery} {
			_, err = f.host.Export(ctx(), alice, id, kind, 2, "alice")
			refused("export "+kind, kept, err)
		}
		_, _, err = f.host.VersionDetail(ctx(), alice, id, 2)
		refused("detail", kept, err)
		d := f.desk("c-" + kept)
		_, err = f.host.Checkout(ctx(), d.next(), id, "copy", webservice.VersionRef{Label: today(2)})
		refused("checkout", kept, err)
		_, _, err = f.host.AgentExport(ctx(), d.next(), id, KindSource, webservice.VersionRef{Label: today(2)})
		refused("an Agent's export", kept, err)
		_, _, err = f.host.AgentDiff(ctx(), d.next(), id, webservice.VersionRef{Label: today(2)}, webservice.VersionRef{})
		refused("an Agent's diff", kept, err)
		if pinned := f.store.pinned(id); len(pinned) != 0 {
			t.Fatalf("still pinned: %v", pinned)
		}
	}
	all(KeepsRecord)
	// The newest is still compared with it: it counts as made of nothing.
	_, detail, err := f.host.VersionDetail(ctx(), alice, id, 3)
	if err != nil || detail.Compared != KeepsRecord || len(detail.Changes) != detail.Files {
		t.Fatalf("%+v %v", detail, err)
	}
	for _, c := range detail.Changes {
		if c.Status != Added {
			t.Fatalf("%+v", detail.Changes)
		}
	}
	if _, e, err := f.host.Entry(ctx(), alice, id, 2); err != nil || e.Keeps != KeepsRecord || e.Record == nil || e.Label != today(2) {
		t.Fatalf("%+v %v", e, err)
	}
	if _, _, err = f.host.Entry(ctx(), alice, id, 4); code(err) != CodeNotFound {
		t.Fatalf("a version never given: %v", err)
	}
	// Dropped before records were kept, as a build from before them does: its
	// label is all that is known of it.
	f.close()
	rawExec(t, f.rawStore(), "DELETE FROM version_records WHERE number=2")
	f.open()
	if got := f.keepsOf(id); got != "3:files 2:name 1:files" {
		t.Fatal(got)
	}
	if _, e, err := f.host.Entry(ctx(), alice, id, 2); err != nil || e.Keeps != KeepsName || e.Label != today(2) || e.Version != nil || e.Record != nil {
		t.Fatalf("%+v %v", e, err)
	}
	all(KeepsName)
	if _, detail, err := f.host.VersionDetail(ctx(), alice, id, 3); err != nil || detail.Compared != KeepsName {
		t.Fatalf("%+v %v", detail, err)
	}
}

// An Agent reads what is kept of the versions: the newest whole or a record,
// and all that are whole.
func TestAnAgentReadsWhatIsKeptOfTheVersions(t *testing.T) {
	f := newFixture(t)
	id := f.imported(alice, plainProject(), true).Unit.ID
	f.ready(id)
	for i := 1; i <= 3; i++ {
		f.edited(id, i, map[string]string{"app.py": fmt.Sprintf("print(%d)\n", i+1)})
	}
	f.close()
	rawExec(t, f.rawStore(), "DELETE FROM version_records WHERE number=2")
	f.open()
	_, versions, whole, total, err := f.host.AgentVersions(ctx(), f.desk("c1").next(), id)
	if err != nil || total != 4 || fmt.Sprint(whole) != "["+today(4)+" "+today(1)+"]" {
		t.Fatalf("%+v %v %d %v", versions, whole, total, err)
	}
	listed := []string{}
	for _, v := range versions {
		listed = append(listed, v.Version+":"+v.Kept)
	}
	if got := strings.Join(listed, " "); got != today(4)+":files "+today(3)+":record "+today(1)+":files" {
		t.Fatal(got)
	}
	if v := versions[1]; v.Base != today(2) || v.Source != SourceEdit || v.Modified != 1 || v.CreatedAt.IsZero() || v.InUse {
		t.Fatalf("%+v", v)
	}
}

// How many versions a service has counts every one that something is kept of;
// how many of them are whole, and their size, beside it.
func TestUsageCountsWhatIsKept(t *testing.T) {
	f := newFixture(t)
	id := f.imported(alice, plainProject(), true).Unit.ID
	f.ready(id)
	f.edited(id, 1, map[string]string{"app.py": "print(2)\n"})
	f.edited(id, 2, map[string]string{"app.py": "print(3)\n"})
	usage, err := f.host.Usage(ctx(), alice, id)
	if err != nil || usage.Source.Versions != 3 || usage.Source.WithFiles != 2 || usage.Source.Bytes == 0 {
		t.Fatalf("%+v %v", usage.Source, err)
	}
}

// Records go with their unit; and they are no step of the schema, so the
// database keeps its version, and a build from before them opens it.
func TestRecordsGoWithTheirUnitAndLeaveTheSchemaAsItIs(t *testing.T) {
	f := newFixture(t)
	id := f.imported(alice, plainProject(), true).Unit.ID
	f.ready(id)
	f.edited(id, 1, map[string]string{"app.py": "print(2)\n"})
	f.edited(id, 2, map[string]string{"app.py": "print(3)\n"})
	if done, err := f.host.Delete(ctx(), alice, id, "alice"); err != nil || !done {
		t.Fatal(done, err)
	}
	f.close()
	db := f.rawStore()
	var version, records int
	if err := db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != len(schema) || version != 11 {
		t.Fatalf("user_version %d, %d steps: %v", version, len(schema), err)
	}
	for _, step := range schema {
		if strings.Contains(step, "version_records") {
			t.Fatal("the records are a step of the schema")
		}
	}
	if err := db.QueryRow("SELECT count(*) FROM version_records").Scan(&records); err != nil || records != 0 {
		t.Fatalf("%d records of a deleted unit: %v", records, err)
	}
}
