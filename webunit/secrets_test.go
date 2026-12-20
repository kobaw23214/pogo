package webunit

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/yosukeno/pogo/webservice"
)

const tokenValue = "tok-7f3a91c4e0b84d2d-\"quoted\"-秘密"

// spelled are the ways a value is commonly written down.
func spelled(value string) [][]byte {
	quoted, _ := json.Marshal(value)
	return [][]byte{[]byte(value), quoted[1 : len(quoted)-1], []byte(base64.StdEncoding.EncodeToString([]byte(value))), []byte(hex.EncodeToString([]byte(value)))}
}

func holds(data []byte, value string) bool {
	for _, form := range spelled(value) {
		if bytes.Contains(data, form) {
			return true
		}
	}
	return false
}

// The value of a secret reaches the runner in a launch, and is nowhere else:
// not in any file of the store or of the manager, not in anything the host
// answers, announces, logs or exports.
func TestTheValueOfASecretIsNowhere(t *testing.T) {
	f := newFixture(t)
	var mu sync.Mutex
	var announced []Event
	f.host.Subscribe(func(e Event) {
		mu.Lock()
		defer mu.Unlock()
		announced = append(announced, e)
	})
	id := f.imported(alice, plainProject(), false).Unit.ID
	update, err := f.host.SetSecret(ctx(), alice, id, "API_TOKEN", tokenValue, "alice")
	if err != nil || !update.Set || !update.Declared || update.UpdatedBy != "alice" || update.RestartRequired {
		t.Fatalf("%+v %v", update, err)
	}
	if _, err = f.host.SetSecret(ctx(), alice, id, "EXTRA_KEY", tokenValue, "alice"); err != nil {
		t.Fatal(err)
	}
	if _, err = f.host.Start(ctx(), alice, id, "alice"); err != nil {
		t.Fatal(err)
	}
	f.ready(id)
	launch := f.lastLaunch()
	if launch.Secrets["API_TOKEN"] != tokenValue || launch.Secrets["EXTRA_KEY"] != tokenValue || len(launch.Secrets) != 2 {
		t.Fatalf("the program got %d secrets", len(launch.Secrets))
	}
	if fmt.Sprint(launch.Record.Spec.Secrets) != "[API_TOKEN EXTRA_KEY]" {
		t.Fatalf("declared: %v", launch.Record.Spec.Secrets)
	}
	launch.Secrets = nil
	seen := map[string]any{"the record and the source of a launch": launch}
	seen["view"], _ = f.host.View(ctx(), alice, id)
	seen["list"], _ = f.host.Units(ctx(), alice, nil)
	seen["config"], _ = f.host.Config(ctx(), alice, id)
	seen["config update"], _ = f.host.SetConfig(ctx(), alice, id, ConfigPatch{Env: map[string]*string{"APP_MODE": ptr("prod")}, By: "alice"})
	f.ready(id)
	seen["usage"], _ = f.host.Usage(ctx(), alice, id)
	seen["open"], _ = f.host.Open(ctx(), alice, id)
	_, seen["versions"], _ = f.host.Versions(ctx(), alice, id)
	seen["audit"], _ = f.store.Audit(ctx(), alice, id)
	seen["secret update"], _ = f.host.SetSecret(ctx(), alice, id, "API_TOKEN", tokenValue, "alice")
	seen["status"], _ = f.manager.Execute(ctx(), f.host.scope(f.unit(id)), webservice.Request{Action: "status", ServiceID: f.unit(id).Service})
	seen["settings"] = f.manager.Settings()
	for what, answer := range seen {
		data, err := json.Marshal(answer)
		if err != nil || len(data) < 10 {
			t.Fatalf("%s: %v", what, err)
		}
		if holds(data, tokenValue) {
			t.Errorf("%s holds the value", what)
		}
	}
	mu.Lock()
	for _, e := range announced {
		if e.Record != nil && holds(webservice.PublicRecord(*e.Record), tokenValue) {
			t.Error("an event holds the value")
		}
	}
	mu.Unlock()
	package1 := f.export(alice, id, 0)
	files, _ := unzipped(t, package1)
	for name, content := range files {
		if holds([]byte(content), tokenValue) {
			t.Errorf("%s of the exported package holds the value", name)
		}
	}
	if holds(package1, tokenValue) || !strings.Contains(files[EnvExampleFile], "API_TOKEN=\n") {
		t.Error("the package holds the value, or not the name")
	}
	errs := []error{}
	_, err = f.host.SetSecret(ctx(), alice, id, "bad name", tokenValue, "alice")
	errs = append(errs, err)
	_, err = f.host.SetSecret(ctx(), alice, id, "HOST", tokenValue, "alice")
	errs = append(errs, err)
	_, err = f.host.SetSecret(ctx(), alice, id, "LONG", tokenValue+strings.Repeat("x", 64<<10), "alice")
	errs = append(errs, err)
	_, err = f.host.SetSecret(ctx(), alice, id, "NUL", tokenValue+"\x00", "alice")
	errs = append(errs, err)
	for _, err := range errs {
		if code(err) != CodeInvalidArgument || holds([]byte(err.Error()), tokenValue) {
			t.Errorf("a refusal: %v", code(err))
		}
	}
	// On the disk, of a running process and of one that ended.
	for range 2 {
		if holds(everything(t, f.dir), tokenValue) {
			t.Fatal("a file on the disk holds the value")
		}
		f.reopen()
	}
	// It is read back all the same.
	values, err := f.store.ServiceSecrets(ctx(), webservice.SecretRequest{Owner: alice, Unit: id, Names: []string{"API_TOKEN", "NOT_SET"}})
	if err != nil || len(values) != 1 || values["API_TOKEN"] != tokenValue {
		t.Fatalf("%d %v", len(values), err)
	}
}

func (f *fixture) unit(id string) Unit {
	f.t.Helper()
	u, err := f.store.byID(ctx(), id)
	if err != nil {
		f.t.Fatal(err)
	}
	return u
}

// A secret is only given to the service it belongs to.
func TestSecretsAreGivenToTheirServiceOnly(t *testing.T) {
	f := newFixture(t)
	id := f.imported(alice, plainProject(), false).Unit.ID
	other := f.imported(alice, plainProject(), false).Unit.ID
	if _, err := f.host.SetSecret(ctx(), alice, id, "API_TOKEN", tokenValue, "alice"); err != nil {
		t.Fatal(err)
	}
	for name, request := range map[string]webservice.SecretRequest{
		"another account":              {Owner: bob, Unit: id, Names: []string{"API_TOKEN"}},
		"another unit":                 {Owner: alice, Unit: other, Names: []string{"API_TOKEN"}},
		"a conversation's website":     {Owner: alice, Session: id, ServiceID: id, Names: []string{"API_TOKEN"}},
		"a name that was not asked":    {Owner: alice, Unit: id, Names: []string{"OTHER"}},
		"no names":                     {Owner: alice, Unit: id},
		"a unit that does not exist":   {Owner: alice, Unit: "wu_x", Names: []string{"API_TOKEN"}},
		"no account, and no unit":      {Names: []string{"API_TOKEN"}},
		"an account that names itself": {Owner: "", Unit: id, Names: []string{"API_TOKEN"}},
	} {
		if values, err := f.store.ServiceSecrets(ctx(), request); err != nil || len(values) != 0 {
			t.Errorf("%s got %d secrets: %v", name, len(values), err)
		}
	}
	// A sealed value moved to another row does not open there.
	if _, err := f.store.db.Exec("INSERT INTO secrets SELECT ?, name, key_id, sealed, updated_at, updated_by FROM secrets WHERE unit=?", other, id); err != nil {
		t.Fatal(err)
	}
	if values, err := f.store.ServiceSecrets(ctx(), webservice.SecretRequest{Owner: alice, Unit: other, Names: []string{"API_TOKEN"}}); err == nil {
		t.Fatalf("a moved value opened: %d", len(values))
	}
	if _, err := f.store.db.Exec("UPDATE secrets SET name='OTHER_NAME' WHERE unit=?", id); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.ServiceSecrets(ctx(), webservice.SecretRequest{Owner: alice, Unit: id, Names: []string{"OTHER_NAME"}}); err == nil {
		t.Fatal("a renamed value opened")
	}
}

func TestDeletingASecretAndAUnitForgetsTheValue(t *testing.T) {
	f := newFixture(t)
	id := f.imported(alice, plainProject(), false).Unit.ID
	if _, err := f.host.SetSecret(ctx(), alice, id, "API_TOKEN", tokenValue, "alice"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.host.SetSecret(ctx(), alice, id, "SECOND", "second-value", "alice"); err != nil {
		t.Fatal(err)
	}
	update, err := f.host.DeleteSecret(ctx(), alice, id, "API_TOKEN", "alice")
	if err != nil || update.Set || !update.Declared {
		t.Fatalf("%+v %v", update, err)
	}
	_, err = f.host.DeleteSecret(ctx(), alice, id, "API_TOKEN", "alice")
	wantCode(t, err, CodeNotFound)
	view, err := f.host.Config(ctx(), alice, id)
	if err != nil || len(view.Secrets) != 2 || view.Secrets[0].Name != "API_TOKEN" || view.Secrets[0].Set || !view.Secrets[0].Declared || !view.Secrets[1].Set || view.Secrets[1].Declared {
		t.Fatalf("%+v %v", view.Secrets, err)
	}
	if done, err := f.host.Delete(ctx(), alice, id, ""); err != nil || !done {
		t.Fatal(done, err)
	}
	var n int
	if err = f.store.db.QueryRow("SELECT count(*) FROM secrets").Scan(&n); err != nil || n != 0 {
		t.Fatalf("%d secrets are left: %v", n, err)
	}
}

func TestTheKeyIsPrivateAndElsewhere(t *testing.T) {
	f := newFixture(t)
	id := f.imported(alice, plainProject(), false).Unit.ID
	key := f.options().KeyFile
	if _, err := os.Stat(key); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("there is a key before there is a secret: %v", err)
	}
	if _, err := f.host.SetSecret(ctx(), alice, id, "API_TOKEN", tokenValue, "alice"); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(key)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("%v %v", info, err)
	}
	data, err := os.ReadFile(key)
	if err != nil || len(strings.TrimSpace(string(data))) != 64 {
		t.Fatal(err)
	}
	if bytes.Contains(everything(t, f.store.dir), bytes.TrimSpace(data)) {
		t.Fatal("the key is in the store's directory")
	}
	for _, name := range []string{"units.db", "units.db-wal", "lock"} {
		if info, err := os.Stat(filepath.Join(f.store.dir, name)); err != nil || info.Mode().Perm()&0o077 != 0 {
			t.Errorf("%s: %v %v", name, info.Mode(), err)
		}
	}
	for _, dir := range []string{f.store.dir, f.store.objects.dir, f.store.workRoot(), f.store.objects.tmp} {
		if info, err := os.Stat(dir); err != nil || info.Mode().Perm() != 0o700 {
			t.Errorf("%s: %v %v", dir, info.Mode(), err)
		}
	}
	// A second store does not make another key.
	f.reopen()
	if _, err = f.host.SetSecret(ctx(), alice, id, "SECOND", "second-value", "alice"); err != nil {
		t.Fatal(err)
	}
	if again, err := os.ReadFile(key); err != nil || !bytes.Equal(data, again) {
		t.Fatal("the key was replaced")
	}
}

// Without its key a value is lost, and said to be: the service is not started
// without it, and filling it in again heals it. A file that is not a key is
// never replaced by one.
func TestALostKeyIsNoticed(t *testing.T) {
	f := newFixture(t)
	id := f.imported(alice, plainProject(), false).Unit.ID
	if _, err := f.host.SetSecret(ctx(), alice, id, "API_TOKEN", tokenValue, "alice"); err != nil {
		t.Fatal(err)
	}
	key := f.options().KeyFile
	original, err := os.ReadFile(key)
	if err != nil {
		t.Fatal(err)
	}
	lost := func() Secret {
		t.Helper()
		view, err := f.host.Config(ctx(), alice, id)
		if err != nil || len(view.Secrets) != 1 {
			t.Fatalf("%+v %v", view.Secrets, err)
		}
		return view.Secrets[0]
	}
	f.close()
	if err = os.Remove(key); err != nil {
		t.Fatal(err)
	}
	f.open()
	if s := lost(); !s.Lost || !s.Set {
		t.Fatalf("%+v", s)
	}
	if _, err = f.host.Start(ctx(), alice, id, "alice"); err != nil {
		t.Fatal(err)
	}
	v := f.wait(id, "a refused start", func(v View) bool { return v.State == "failed" && v.Activation == nil })
	if v.LastError == nil || v.LastError.Code != "SECRETS_UNAVAILABLE" || f.launchCount() != 0 {
		t.Fatalf("%+v", v.LastError)
	}
	if _, err = f.host.Export(ctx(), alice, id, KindSource, 0, ""); err != nil {
		t.Fatalf("a lost secret keeps the source from being exported: %v", err)
	}
	if _, err = f.host.SetSecret(ctx(), alice, id, "API_TOKEN", "filled in again", "alice"); err != nil {
		t.Fatal(err)
	}
	if s := lost(); s.Lost {
		t.Fatalf("%+v", s)
	}
	if _, err = f.host.Start(ctx(), alice, id, "alice"); err != nil {
		t.Fatal(err)
	}
	f.ready(id)
	if got := f.lastLaunch().Secrets["API_TOKEN"]; got != "filled in again" {
		t.Fatalf("the program got %q", got)
	}
	// Another key in its place: the same.
	f.close()
	if err = os.WriteFile(key, original, 0o600); err != nil {
		t.Fatal(err)
	}
	f.open()
	if s := lost(); !s.Lost {
		t.Fatalf("%+v", s)
	}
	// Something that is not a key is left alone.
	for _, broken := range []struct {
		name string
		make func() error
	}{
		{"empty", func() error { return os.WriteFile(key, nil, 0o600) }},
		{"short", func() error { return os.WriteFile(key, []byte("abcd\n"), 0o600) }},
		{"a link", func() error { return os.Symlink(filepath.Join(f.dir, "elsewhere"), key) }},
		{"a directory", func() error { return os.Mkdir(key, 0o700) }},
	} {
		f.close()
		if err = errors.Join(os.RemoveAll(key), broken.make()); err != nil {
			t.Fatal(err)
		}
		f.open()
		_, err = f.host.SetSecret(ctx(), alice, id, "API_TOKEN", "v", "alice")
		if code(err) != CodeSecretsUnavailable {
			t.Errorf("%s: %v", broken.name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(f.dir, "elsewhere")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a key was written through a link")
	}
}

// Source that has a secret's value written into it does not leave.
func TestSourceWithASecretInItIsNotExported(t *testing.T) {
	f := newFixture(t)
	id := f.imported(alice, plainProject(), false).Unit.ID
	if _, err := f.host.SetSecret(ctx(), alice, id, "API_TOKEN", tokenValue, "alice"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.host.SetSecret(ctx(), alice, id, "SHORT", "hello", "alice"); err != nil {
		t.Fatal(err)
	}
	f.export(alice, id, 1) // "hello" is in app.py, and is no secret worth the name
	// Across the boundary of what is read at once.
	padded := strings.Repeat("x", 1<<20-9) + tokenValue + "\n"
	if _, err := f.host.Edit(ctx(), alice, id, Edit{Base: 1, Put: []EditedFile{{Path: "src/config.py", Content: []byte("TOKEN = '" + tokenValue + "'\n")}, {Path: "big.txt", Content: []byte(padded)}}}); err != nil {
		t.Fatal(err)
	}
	_, err := f.host.Export(ctx(), alice, id, KindSource, 2, "")
	wantCode(t, err, CodeSecretInSource)
	var e *webservice.Error
	if errors.As(err, &e); fmt.Sprint(e.Details["files"]) != "[big.txt src/config.py]" || fmt.Sprint(e.Details["secrets"]) != "[API_TOKEN]" || holds([]byte(err.Error()+fmt.Sprint(e.Details)), tokenValue) {
		t.Fatalf("%v %v", err, e.Details)
	}
	f.export(alice, id, 1)
	if _, err = f.host.DeleteSecret(ctx(), alice, id, "API_TOKEN", ""); err != nil {
		t.Fatal(err)
	}
	f.export(alice, id, 2)
}

func TestAServiceOfAStoreThatCouldNotBeOpenedIsNotStartedWithoutItsSecrets(t *testing.T) {
	none := Unavailable{Err: errors.New("x")}
	if _, err := none.ServiceSecrets(ctx(), webservice.SecretRequest{Owner: alice, Unit: "wu_x", Names: []string{"API_TOKEN"}}); err == nil {
		t.Fatal("it would be started")
	}
	if values, err := none.ServiceSecrets(ctx(), webservice.SecretRequest{Owner: alice, Unit: "wu_x"}); err != nil || values != nil {
		t.Fatal(err)
	}
}

func TestOnlySoManySecrets(t *testing.T) {
	f := newFixture(t)
	id := f.imported(alice, plainProject(), false).Unit.ID
	for i := range maxSecrets {
		if _, err := f.host.SetSecret(ctx(), alice, id, fmt.Sprintf("KEY_%d", i), "v", ""); err != nil {
			t.Fatal(err)
		}
	}
	_, err := f.host.SetSecret(ctx(), alice, id, "ONE_MORE", "v", "")
	wantCode(t, err, CodeInvalidArgument)
	if _, err = f.host.SetSecret(ctx(), alice, id, "KEY_0", "another", ""); err != nil {
		t.Fatal(err)
	}
}
