package webunit

import (
	"archive/tar"
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yosukeno/pogo/webservice"
)

func untar(t *testing.T, data []byte) map[string]string {
	t.Helper()
	files := map[string]string{}
	r := tar.NewReader(bytes.NewReader(data))
	for {
		h, err := r.Next()
		if errors.Is(err, io.EOF) {
			return files
		}
		if err != nil {
			t.Fatal(err)
		}
		content, err := io.ReadAll(r)
		if err != nil {
			t.Fatal(err)
		}
		files[h.Name] = string(content)
	}
}

func TestUnitsAndVersionsSurviveReopening(t *testing.T) {
	f := newFixture(t)
	made := f.imported(alice, plainProject(), false)
	edited, err := f.host.Edit(ctx(), alice, made.Unit.ID, Edit{Base: 1, Note: "改一处", Put: []EditedFile{{Path: "app.py", Content: []byte("print('two')\n")}}, By: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	if err = f.store.SetResult(ctx(), alice, made.Unit.ID, 2, &webservice.ArtifactRef{BuildID: "bld_1", Digest: strings.Repeat("a", 64), Entry: "app"}); err != nil {
		t.Fatal(err)
	}
	before, err := f.store.tree(ctx(), edited)
	if err != nil {
		t.Fatal(err)
	}
	f.reopen()
	u, err := f.store.unit(ctx(), alice, made.Unit.ID)
	if err != nil {
		t.Fatal(err)
	}
	if u.Name != "演示" || u.Agent != "agent-1" || u.Last != 2 || u.Current != 1 || u.Origin != OriginImport || u.Session != "unit:"+u.ID || u.CreatedBy != "alice" {
		t.Fatalf("the unit came back as %+v", u)
	}
	versions, err := f.store.versions(ctx(), u.ID)
	if err != nil || len(versions) != 2 || versions[0].Number != 2 || versions[0].Note != "改一处" || versions[0].Base != 1 || versions[0].Modified != 1 || versions[0].Added != 0 {
		t.Fatalf("versions: %+v %v", versions, err)
	}
	if r := versions[0].Result; r == nil || r.BuildID != "bld_1" || r.Entry != "app" {
		t.Fatalf("the build result was not kept: %+v", r)
	}
	if digests, err := f.store.Results(ctx(), alice, u.ID); err != nil || len(digests) != 1 || digests[0] != strings.Repeat("a", 64) {
		t.Fatalf("results: %v %v", digests, err)
	}
	after, err := f.store.tree(ctx(), versions[0])
	if err != nil || len(Compare(before, after)) != 0 || len(after) != 5 {
		t.Fatalf("the files came back as %v %v", after, err)
	}
	for _, file := range after {
		if file.Path == "lib/util.py" && !file.Time.Equal(time.Date(2026, 11, 1, 12, 30, 0, 0, time.UTC)) {
			t.Fatalf("a file's time is %v", file.Time)
		}
		if file.Exec != (file.Path == "run.sh") || !file.Text {
			t.Fatalf("%s: executable %v, text %v", file.Path, file.Exec, file.Text)
		}
	}
	content, err := f.host.File(ctx(), alice, u.ID, 2, "资料/说明.txt")
	if err != nil || content.Content != "中文的文件名\n" {
		t.Fatalf("%+v %v", content, err)
	}
}

// One file of the same content is kept once, whichever versions and accounts
// have it, and goes with the last of them.
func TestContentIsKeptOnceAndCollected(t *testing.T) {
	f := newFixture(t)
	objects := func() int {
		n := 0
		if err := f.store.objects.walk(func(Hash, string) error { n++; return nil }); err != nil {
			t.Fatal(err)
		}
		return n
	}
	first := f.imported(alice, plainProject(), false)
	one := objects()
	if one != len(plainProject()) {
		t.Fatalf("%d objects for %d files", one, len(plainProject()))
	}
	second := f.imported(bob, plainProject(), false)
	if objects() != one {
		t.Fatal("the same content was stored twice")
	}
	if _, err := f.host.Edit(ctx(), alice, first.Unit.ID, Edit{Base: 1, Put: []EditedFile{{Path: "new.txt", Content: []byte("only here")}}}); err != nil {
		t.Fatal(err)
	}
	if objects() != one+1 {
		t.Fatalf("%d objects after adding one file", objects())
	}
	if done, err := f.host.Delete(ctx(), alice, first.Unit.ID, "alice"); err != nil || !done {
		t.Fatal(done, err)
	}
	if err := f.store.collect(ctx()); err != nil {
		t.Fatal(err)
	}
	if objects() != one {
		t.Fatalf("%d objects are left", objects())
	}
	if content, err := f.host.File(ctx(), bob, second.Unit.ID, 1, "app.py"); err != nil || content.Content == "" {
		t.Fatalf("the other account's file went with it: %v", err)
	}
}

func TestAnotherAccountSeesAndChangesNothing(t *testing.T) {
	f := newFixture(t)
	made := f.imported(alice, plainProject(), false)
	id := made.Unit.ID
	if _, err := f.host.SetSecret(ctx(), alice, id, "API_TOKEN", "alice-only-value", "alice"); err != nil {
		t.Fatal(err)
	}
	waiting := f.check(alice, zipped(t, plainProject()))
	for name, try := range map[string]func(owner string) error{
		"view":    func(o string) error { _, err := f.host.View(ctx(), o, id); return err },
		"start":   func(o string) error { _, err := f.host.Start(ctx(), o, id, o); return err },
		"stop":    func(o string) error { _, err := f.host.Stop(ctx(), o, id, o); return err },
		"restart": func(o string) error { _, err := f.host.Restart(ctx(), o, id, o); return err },
		"open":    func(o string) error { _, err := f.host.Open(ctx(), o, id); return err },
		"config":  func(o string) error { _, err := f.host.Config(ctx(), o, id); return err },
		"set config": func(o string) error {
			_, err := f.host.SetConfig(ctx(), o, id, ConfigPatch{Env: map[string]*string{"X": new(string)}})
			return err
		},
		"set secret":    func(o string) error { _, err := f.host.SetSecret(ctx(), o, id, "API_TOKEN", "v", o); return err },
		"delete secret": func(o string) error { _, err := f.host.DeleteSecret(ctx(), o, id, "API_TOKEN", o); return err },
		"versions":      func(o string) error { _, _, err := f.host.Versions(ctx(), o, id); return err },
		"version":       func(o string) error { _, _, err := f.host.VersionDetail(ctx(), o, id, 1); return err },
		"files":         func(o string) error { _, _, err := f.host.Files(ctx(), o, id, 1); return err },
		"file":          func(o string) error { _, err := f.host.File(ctx(), o, id, 1, "app.py"); return err },
		"diff":          func(o string) error { _, err := f.host.Diff(ctx(), o, id, 1, 0, ""); return err },
		"edit": func(o string) error {
			_, err := f.host.Edit(ctx(), o, id, Edit{Base: 1, Put: []EditedFile{{Path: "x", Content: []byte("x")}}})
			return err
		},
		"activate": func(o string) error { _, err := f.host.Activate(ctx(), o, id, 1, o); return err },
		"export":   func(o string) error { _, err := f.host.Export(ctx(), o, id, KindSource, 0, o); return err },
		"logs":     func(o string) error { _, err := f.host.Logs(ctx(), o, id, "", "", 0); return err },
		"usage":    func(o string) error { _, err := f.host.Usage(ctx(), o, id); return err },
		"delete":   func(o string) error { _, err := f.host.Delete(ctx(), o, id, o); return err },
		"result":   func(o string) error { return f.store.SetResult(ctx(), o, id, 1, nil) },
	} {
		for _, owner := range []string{bob, "", "owner-alice' OR '1'='1"} {
			if err := try(owner); code(err) != CodeNotFound {
				t.Errorf("%s as %q: %v", name, owner, err)
			}
		}
	}
	for _, owner := range []string{bob, ""} {
		if _, err := f.host.Confirm(ctx(), owner, Confirmation{Token: waiting.Token, Mode: ModeNew}, false); code(err) != CodeImportExpired {
			t.Errorf("another account confirmed an import: %v", err)
		}
		if err := f.store.Discard(owner, waiting.Token); code(err) != CodeImportExpired {
			t.Errorf("another account dropped an import: %v", err)
		}
		if units, err := f.host.Units(ctx(), owner, nil); err != nil || len(units) != 0 {
			t.Errorf("%q sees %v %v", owner, units, err)
		}
		values, err := f.store.ServiceSecrets(ctx(), webservice.SecretRequest{Owner: owner, Unit: id, Names: []string{"API_TOKEN"}})
		if err != nil || len(values) != 0 {
			t.Errorf("%q got secrets: %v %v", owner, len(values), err)
		}
	}
	if v, err := f.host.View(ctx(), alice, id); err != nil || v.LatestVersion != 1 {
		t.Fatalf("the unit is %+v %v", v, err)
	}
	if units, err := f.host.Units(ctx(), alice, ptr("agent-2")); err != nil || len(units) != 0 {
		t.Fatalf("another Agent lists %v %v", units, err)
	}
	if units, err := f.host.Units(ctx(), alice, ptr("agent-1")); err != nil || len(units) != 1 {
		t.Fatalf("its Agent lists %v %v", units, err)
	}
}

func ptr[T any](v T) *T { return &v }

// Two writers never get the same version number, and what one of them based
// on an older version is refused instead of overwriting the other's.
func TestConcurrentEditsAreNumberedAndNeverLost(t *testing.T) {
	f := newFixture(t)
	id := f.imported(alice, plainProject(), false).Unit.ID
	const n = 12
	var wg sync.WaitGroup
	results := make(chan error, n)
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := f.host.Edit(ctx(), alice, id, Edit{Base: 1, Put: []EditedFile{{Path: "app.py", Content: fmt.Appendf(nil, "print(%d)\n", i)}}})
			results <- err
		}()
	}
	wg.Wait()
	close(results)
	stored := 0
	for err := range results {
		switch code(err) {
		case CodeVersionStale:
		case "":
			if err != nil {
				t.Fatal(err)
			}
			stored++
		default:
			t.Fatal(err)
		}
	}
	if stored != 1 {
		t.Fatalf("%d of the edits of one version were stored", stored)
	}
	// Imports of updates are not edits of a version: each is stored.
	base := f.export(alice, id, 2)
	var update sync.WaitGroup
	for i := range n {
		update.Add(1)
		go func() {
			defer update.Done()
			files, _ := unzipped(t, base)
			files["app.py"] = fmt.Sprintf("print('import %d')\n", i)
			imp, err := f.host.Check(ctx(), alice, Upload{Content: bytes.NewReader(zipped(t, files))})
			for code(err) == CodeImportBusy {
				imp, err = f.host.Check(ctx(), alice, Upload{Content: bytes.NewReader(zipped(t, files))})
			}
			if err != nil {
				t.Error(err)
				return
			}
			_, err = f.host.Confirm(ctx(), alice, Confirmation{Token: imp.Token, Mode: ModeUpdate}, false)
			if err != nil && code(err) != CodeImportExpired { // an account's oldest waiting import makes room
				t.Error(err)
			}
		}()
	}
	update.Wait()
	// Every number is given once: of each version its files or its record is kept.
	_, history, err := f.host.History(ctx(), alice, id)
	if err != nil {
		t.Fatal(err)
	}
	for i, e := range history {
		if e.Number != len(history)-i || e.Keeps == KeepsName {
			t.Fatalf("version %d is numbered %d of %d, and keeps %s", i, e.Number, len(history), e.Keeps)
		}
		if e.Version == nil {
			continue
		}
		if _, err = f.store.tree(ctx(), *e.Version); err != nil {
			t.Fatal(err)
		}
	}
}

// The same content arriving several times at once is stored once, and nobody
// finds it missing meanwhile; nor does the collector take what is arriving.
func TestTheSameContentArrivesAtTheSameTime(t *testing.T) {
	f := newFixture(t)
	policy := f.manager.Settings().Settings
	policy.MaxServicesPerUser = 100
	if _, err := f.manager.UpdateSettings(ctx(), policy); err != nil {
		t.Fatal(err)
	}
	project := plainProject()
	for i := range 40 {
		project[fmt.Sprintf("shared/%02d.txt", i)] = fmt.Sprintf("shared %d", i)
	}
	data := zipped(t, project)
	stop := make(chan struct{})
	var collecting sync.WaitGroup
	collecting.Add(1)
	go func() {
		defer collecting.Done()
		for {
			select {
			case <-stop:
				return
			default:
				if err := f.store.collect(ctx()); err != nil {
					t.Error(err)
					return
				}
			}
		}
	}()
	var wg sync.WaitGroup
	for i := range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			owner := fmt.Sprintf("owner-%d", i)
			for range 3 {
				imp, err := f.host.Check(ctx(), owner, Upload{Content: bytes.NewReader(data)})
				if err != nil {
					t.Error(err)
					return
				}
				made, err := f.host.Confirm(ctx(), owner, Confirmation{Token: imp.Token, Mode: ModeNew}, false)
				if err != nil {
					t.Error(err)
					return
				}
				_, tree, err := f.host.Files(ctx(), owner, made.Unit.ID, 1)
				for _, file := range tree {
					if err == nil {
						_, err = f.store.objects.read(file, 1<<20)
					}
				}
				if err != nil {
					t.Error(err)
					return
				}
				if _, err = f.host.Delete(ctx(), owner, made.Unit.ID, ""); err != nil {
					t.Error(err)
				}
			}
		}()
	}
	wg.Wait()
	close(stop)
	collecting.Wait()
}

func TestOneProcessHoldsTheStore(t *testing.T) {
	f := newFixture(t)
	if other, err := Open(f.options()); err == nil {
		_ = other.Close()
		t.Fatal("a second process opened the store")
	}
	f.close()
	again, err := Open(f.options())
	if err != nil {
		t.Fatal(err)
	}
	_ = again.Close()
}

// What a crash leaves behind is cleared away, and nothing that was committed
// is touched by it.
func TestOpeningClearsWhatACrashLeft(t *testing.T) {
	f := newFixture(t)
	id := f.imported(alice, plainProject(), false).Unit.ID
	f.close()
	root := filepath.Join(f.dir, "units")
	for _, name := range []string{"staging/upload-half", "staging/files-x/in-1", "objects/ab/" + strings.Repeat("ab", 32), "work/wu_gone/v-1/app.py", "work/" + id + "/v-9/app.py"} {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("left over"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	f.open()
	deadline := time.Now().Add(5 * time.Second)
	for {
		left := string(everything(t, filepath.Join(root, "staging"))) + string(everything(t, filepath.Join(root, "work")))
		_, orphan := os.Stat(filepath.Join(root, "objects", "ab", strings.Repeat("ab", 32)))
		if !strings.Contains(left, "left over") && errors.Is(orphan, os.ErrNotExist) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("left over: %q %v", left, orphan)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if content, err := f.host.File(ctx(), alice, id, 1, "app.py"); err != nil || content.Content != "print('hello')\n" {
		t.Fatalf("%+v %v", content, err)
	}
}

// A transaction that did not commit leaves the store as it was.
func TestAnInterruptedWriteChangesNothing(t *testing.T) {
	f := newFixture(t)
	id := f.imported(alice, plainProject(), false).Unit.ID
	interrupted := errors.New("power cut")
	err := f.store.tx(ctx(), func(tx *sql.Tx) error {
		if _, err := tx.Exec("DELETE FROM versions WHERE unit=?", id); err != nil {
			return err
		}
		if _, err := tx.Exec("UPDATE units SET name='half', last=9 WHERE id=?", id); err != nil {
			return err
		}
		return interrupted
	})
	if !errors.Is(err, interrupted) {
		t.Fatal(err)
	}
	// The same with a context that ends while files are being stored.
	stopped, cancel := context.WithCancel(ctx())
	cancel()
	if _, err = f.host.Edit(stopped, alice, id, Edit{Base: 1, Put: []EditedFile{{Path: "app.py", Content: []byte("x")}}}); err == nil {
		t.Fatal("a cancelled edit was stored")
	}
	f.reopen()
	if v, err := f.host.View(ctx(), alice, id); err != nil || v.Name != "演示" || v.LatestVersion != 1 {
		t.Fatalf("%+v %v", v, err)
	}
	if _, _, err = f.host.Files(ctx(), alice, id, 1); err != nil {
		t.Fatal(err)
	}
}

// A damaged object or file list is an error that says so, never other content.
func TestDamageIsNoticed(t *testing.T) {
	f := newFixture(t)
	id := f.imported(alice, plainProject(), false).Unit.ID
	_, tree, err := f.host.Files(ctx(), alice, id, 1)
	if err != nil {
		t.Fatal(err)
	}
	app, _ := tree.Find("app.py")
	path := f.store.objects.path(app.Hash)
	if err = os.WriteFile(path, []byte("print('HELLO')\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err = f.host.File(ctx(), alice, id, 1, "app.py")
	wantCode(t, err, CodeStoreDamaged)
	_, err = f.host.Start(ctx(), alice, id, "alice")
	wantCode(t, err, CodeStoreDamaged)
	if f.launchCount() != 0 {
		t.Fatal("a damaged version was started")
	}
	p, err := f.host.Export(ctx(), alice, id, KindSource, 0, "alice")
	if err == nil {
		var out bytes.Buffer
		err = p.WriteTo(ctx(), &out)
	}
	wantCode(t, err, CodeStoreDamaged)
	if err = os.Remove(path); err != nil {
		t.Fatal(err)
	}
	_, err = f.host.Export(ctx(), alice, id, KindSource, 0, "alice")
	wantCode(t, err, CodeStoreDamaged)
	if _, err = f.store.db.Exec("UPDATE version_files SET size=size+1 WHERE path='lib/util.py'"); err != nil {
		t.Fatal(err)
	}
	_, _, err = f.host.Files(ctx(), alice, id, 1)
	wantCode(t, err, CodeStoreDamaged)
	// Importing the same content again heals the object.
	fresh := f.imported(alice, merged(plainProject(), map[string]string{"extra.txt": "x"}), false)
	if content, err := f.host.File(ctx(), alice, fresh.Unit.ID, 1, "app.py"); err != nil || content.Content != "print('hello')\n" {
		t.Fatalf("%+v %v", content, err)
	}
}

// A store of another build, or something that is not one, is left alone.
func TestAForeignDatabaseIsRefused(t *testing.T) {
	for name, statement := range map[string]string{
		"a newer version":   "PRAGMA user_version=99",
		"another program's": "PRAGMA application_id=7",
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.imported(alice, plainProject(), false)
			if _, err := f.store.db.Exec(statement); err != nil {
				t.Fatal(err)
			}
			f.close()
			before, err := os.ReadFile(filepath.Join(f.dir, "units", "units.db"))
			if err != nil {
				t.Fatal(err)
			}
			if s, err := Open(f.options()); err == nil {
				_ = s.Close()
				t.Fatal("it was opened")
			}
			after, err := os.ReadFile(filepath.Join(f.dir, "units", "units.db"))
			if err != nil || !bytes.Equal(before, after) {
				t.Fatalf("it was changed: %v", err)
			}
		})
	}
}

// A later build adds steps to the schema; a store from before gets them, with
// everything in it. The build before refuses what it does not know.
func TestTheSchemaGrowsByAddedSteps(t *testing.T) {
	f := newFixture(t)
	id := f.imported(alice, plainProject(), false).Unit.ID
	f.close()
	was := schema
	t.Cleanup(func() { schema = was })
	schema = append(slices.Clone(was), "CREATE TABLE later (unit TEXT NOT NULL REFERENCES units(id) ON DELETE CASCADE) STRICT; INSERT INTO later SELECT id FROM units;")
	f.open()
	var n int
	if err := f.store.db.QueryRow("SELECT count(*) FROM later WHERE unit=?", id).Scan(&n); err != nil || n != 1 {
		t.Fatalf("%d %v", n, err)
	}
	f.reopen()
	if _, err := f.host.File(ctx(), alice, id, 1, "app.py"); err != nil {
		t.Fatal(err)
	}
	f.close()
	schema = was
	if s, err := Open(f.options()); err == nil {
		_ = s.Close()
		t.Fatal("a store of a later build was opened")
	}
	schema = append(slices.Clone(was), "CREATE TABLE later (unit TEXT)", "CREATE TABLE broken (")
	f.closed = true
	if s, err := Open(f.options()); err == nil {
		_ = s.Close()
		t.Fatal("a step that fails is taken for done")
	}
	schema = append(slices.Clone(was), "CREATE TABLE later (unit TEXT)")
	f.open()
	if _, err := f.host.File(ctx(), alice, id, 1, "app.py"); err != nil {
		t.Fatal(err)
	}
}

// Of the versions in between, only the record is kept; the one that runs and
// the newest keep their files.
func TestOnlyTheVersionsNeededWholeKeepTheirFiles(t *testing.T) {
	f := newFixture(t)
	id := f.imported(alice, plainProject(), true).Unit.ID
	f.ready(id)
	for i := 1; i <= 5; i++ {
		if _, err := f.host.Edit(ctx(), alice, id, Edit{Base: i, Put: []EditedFile{{Path: "app.py", Content: fmt.Appendf(nil, "print(%d)\n", i)}}}); err != nil {
			t.Fatal(err)
		}
	}
	if got := f.numbers(id); got != "[6 1]" {
		t.Fatalf("kept whole %s; version 1 is the one that runs", got)
	}
	if got := f.keepsOf(id); got != "6:files 5:record 4:record 3:record 2:record 1:files" {
		t.Fatal(got)
	}
	_, err := f.host.Activate(ctx(), alice, id, 3, "alice")
	wantCode(t, err, CodeVersionRecordOnly)
	if _, err = f.host.Activate(ctx(), alice, id, 6, "alice"); err != nil {
		t.Fatal(err)
	}
}

func TestQuotas(t *testing.T) {
	f := newFixture(t, func(f *fixture) { f.limits = Limits{OwnerBytes: 4000} })
	policy := f.manager.Settings().Settings
	policy.MaxServicesPerUser = 2
	if _, err := f.manager.UpdateSettings(ctx(), policy); err != nil {
		t.Fatal(err)
	}
	first := f.imported(alice, plainProject(), false)
	if _, err := f.host.Create(ctx(), alice, New{Name: "第二个", Profile: "python-web"}); err != nil {
		t.Fatal(err)
	}
	_, err := f.host.Create(ctx(), alice, New{Name: "第三个", Profile: "python-web"})
	wantCode(t, err, CodeQuotaExceeded)
	var e *webservice.Error
	if errors.As(err, &e); e.Details["scope"] != "services" || e.Details["limit"] != 2 {
		t.Fatalf("details: %v", e.Details)
	}
	imp := f.check(alice, zipped(t, plainProject()))
	_, err = f.host.Confirm(ctx(), alice, Confirmation{Token: imp.Token, Mode: ModeNew}, false)
	wantCode(t, err, CodeQuotaExceeded)
	// A refused import still waits: make room and confirm it again.
	if done, err := f.host.Delete(ctx(), alice, first.Unit.ID, "alice"); err != nil || !done {
		t.Fatal(done, err)
	}
	if err = f.store.collect(ctx()); err != nil {
		t.Fatal(err)
	}
	second, err := f.host.Confirm(ctx(), alice, Confirmation{Token: imp.Token, Mode: ModeNew, Name: "补上"}, false)
	if err != nil {
		t.Fatal(err)
	}
	if quota, err := f.host.Quota(ctx(), alice); err != nil || quota != (Quota{2, 2}) {
		t.Fatalf("%+v %v", quota, err)
	}
	// What an account keeps is counted as distinct content.
	_, err = f.host.Edit(ctx(), alice, second.Unit.ID, Edit{Base: 1, Put: []EditedFile{{Path: "large.txt", Content: bytes.Repeat([]byte("x"), 5000)}}})
	wantCode(t, err, CodeStorageQuota)
	if v, err := f.host.View(ctx(), alice, second.Unit.ID); err != nil || v.LatestVersion != 1 {
		t.Fatalf("%+v %v", v, err)
	}
	if _, err = f.host.Create(ctx(), bob, New{Name: "别人的", Profile: "python-web"}); err != nil {
		t.Fatalf("another account is held to this one's places: %v", err)
	}
}

func TestAuditNamesWhoDidWhat(t *testing.T) {
	f := newFixture(t)
	id := f.imported(alice, plainProject(), false).Unit.ID
	if _, err := f.host.SetSecret(ctx(), alice, id, "API_TOKEN", "value-not-to-be-seen", "alice"); err != nil {
		t.Fatal(err)
	}
	f.export(alice, id, 1)
	if _, err := f.host.Start(ctx(), alice, id, "alice"); err != nil {
		t.Fatal(err)
	}
	f.ready(id)
	if done, err := f.host.Delete(ctx(), alice, id, "alice"); err != nil || !done {
		t.Fatal(done, err)
	}
	entries, err := f.store.Audit(ctx(), alice, id)
	if err != nil {
		t.Fatal(err)
	}
	actions := []string{}
	for _, e := range entries {
		actions = append(actions, e.Action)
		if strings.Contains(e.Detail, "value-not") {
			t.Fatal("the audit trail holds a secret")
		}
	}
	if got := strings.Join(actions, " "); got != "create secret-set export activate delete deleted" {
		t.Fatalf("audit: %s", got)
	}
	if other, err := f.store.Audit(ctx(), bob, id); err != nil || len(other) != 0 {
		t.Fatalf("another account reads the audit trail: %v %v", other, err)
	}
}
