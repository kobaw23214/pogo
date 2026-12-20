package webunit

import (
	"strings"
	"sync"
	"testing"
)

func TestWorkspaceEditorMigrationAndConcurrentChanges(t *testing.T) {
	original := schema
	defer func() { schema = original }()
	for i, step := range original {
		if strings.Contains(step, "CREATE TABLE unit_editors") {
			schema = original[:i]
			break
		}
	}
	if len(schema) == len(original) {
		t.Fatal("no upgrade step")
	}
	f := newFixture(t)
	id := f.imported(alice, plainProject(), false).Unit.ID
	f.close()
	schema = original
	f.open()
	if _, err := f.host.File(ctx(), alice, id, 1, "app.py"); err != nil {
		t.Fatal(err)
	}
	e, err := f.host.Editors(ctx(), alice, id)
	if err != nil || e.Revision != 0 || len(e.Accounts) != 0 {
		t.Fatalf("migrated grants: %+v %v", e, err)
	}
	if _, err = f.host.EditableUnit(ctx(), bob, id); code(err) != CodeNotFound {
		t.Fatalf("old unit is shared: %v", err)
	}

	var wg sync.WaitGroup
	ch := make(chan error, 2)
	for _, principal := range []string{"instance-A", "instance-B"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, e := f.host.SetEditors(ctx(), alice, id, 0, []string{principal}, alice)
			ch <- e
		}()
	}
	wg.Wait()
	close(ch)
	var success, stale int
	for e := range ch {
		switch {
		case e == nil:
			success++
		case code(e) == "EDITORS_CHANGED":
			stale++
		default:
			t.Fatal(e)
		}
	}
	if success != 1 || stale != 1 {
		t.Fatalf("lost concurrent roster updates: %d committed, %d stale", success, stale)
	}
	f.reopen()
	e, err = f.host.Editors(ctx(), alice, id)
	if err != nil || e.Revision != 1 || len(e.Accounts) != 1 {
		t.Fatalf("persistent grants: %+v %v", e, err)
	}
	editorCtx := WithWorkspaceAccount(ctx(), bob, e.Accounts[0])
	if u, err := f.host.EditableUnit(editorCtx, bob, id); err != nil || u.Owner != alice {
		t.Fatalf("grant after restart: %v", err)
	}
	if _, err := f.host.EditableUnit(editorCtx, "another-scope", id); code(err) != CodeNotFound {
		t.Fatalf("grant replayed for another scope: %v", err)
	}
	if _, err := f.host.EditableUnit(WithWorkspaceAccount(ctx(), bob, "replacement"), bob, id); code(err) != CodeNotFound {
		t.Fatalf("old grant survived account recreation: %v", err)
	}
	if err = f.host.DeleteOwner(editorCtx, bob, bob); err != nil {
		t.Fatal(err)
	}
	e, err = f.host.Editors(ctx(), alice, id)
	if err != nil || e.Revision != 2 || len(e.Accounts) != 0 {
		t.Fatalf("deleted editor left in roster: %+v %v", e, err)
	}
}
