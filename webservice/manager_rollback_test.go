package webservice

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

// The r79 shapes: exactly what a host from before the Web 服务 contract decodes
// registry.json into and writes back. Rolling back to such a host must neither
// break it nor cost a newer service its fields.
type r79Spec struct {
	Name         string   `json:"name,omitempty"`
	DisplayName  string   `json:"display_name,omitempty"`
	ProjectRoot  string   `json:"project_root,omitempty"`
	Profile      string   `json:"profile,omitempty"`
	StartArgv    []string `json:"start_argv,omitempty"`
	BuildArgv    []string `json:"build_argv,omitempty"`
	HealthPath   string   `json:"health_path,omitempty"`
	LeaseSeconds int      `json:"lease_seconds,omitempty"`
}

type r79Runtime struct {
	InternalPort int     `json:"internal_port"`
	CPUs         float64 `json:"cpus"`
	MemoryMiB    int     `json:"memory_mib"`
}

type r79Record struct {
	SchemaVersion  int           `json:"schema_version"`
	ServiceID      string        `json:"service_id"`
	Owner          string        `json:"owner"`
	Session        string        `json:"session"`
	Installation   string        `json:"installation"`
	Spec           r79Spec       `json:"spec"`
	DisplayName    string        `json:"display_name,omitempty"`
	Workspace      string        `json:"workspace,omitempty"`
	LeaseID        string        `json:"lease_id,omitempty"`
	Runtime        r79Runtime    `json:"runtime,omitempty"`
	SourceDigest   string        `json:"source_digest,omitempty"`
	SpecDigest     string        `json:"spec_digest"`
	Generation     int           `json:"generation"`
	Revision       int64         `json:"revision"`
	State          string        `json:"state"`
	Phase          string        `json:"phase,omitempty"`
	CreatedAt      time.Time     `json:"created_at"`
	UpdatedAt      time.Time     `json:"updated_at"`
	LeaseExpiresAt time.Time     `json:"lease_expires_at"`
	Instance       Instance      `json:"instance"`
	LastError      *Error        `json:"last_error,omitempty"`
	LastHealth     *Health       `json:"last_health_check,omitempty"`
	TerminalTarget string        `json:"terminal_target,omitempty"`
	OperationID    string        `json:"operation_id,omitempty"`
	ControlID      string        `json:"control_id,omitempty"`
	Storage        *StorageUsage `json:"storage,omitempty"`
	StorageWarning *Error        `json:"storage_warning,omitempty"`
}

type r79Policy struct {
	DefaultLeaseSeconds int     `json:"default_lease_seconds"`
	MaxPerSession       int     `json:"max_per_session"`
	MaxPerUser          int     `json:"max_per_user"`
	MaxTotal            int     `json:"max_total"`
	InternalPort        int     `json:"internal_port"`
	CPUs                float64 `json:"cpus"`
	MemoryMiB           int     `json:"memory_mib"`
}

type r79Disk struct {
	Version          int                          `json:"version"`
	Installation     string                       `json:"installation"`
	Records          map[string]r79Record         `json:"records"`
	History          map[string]map[int]r79Record `json:"history"`
	Operations       map[string]operation         `json:"operations"`
	Deleted          map[string]bool              `json:"deleted"`
	DeletedOwners    map[string]bool              `json:"deleted_owners"`
	DeletingServices map[string]bool              `json:"deleting_services"`
	PreviewDomains   []string                     `json:"preview_domains,omitempty"`
	Policy           *r79Policy                   `json:"policy,omitempty"`
	PolicyRestarts   map[string]SettingsRestart   `json:"policy_restarts"`
}

// r79Rewrite does to registry.json what starting and stopping an older host
// does: read it into the old shape, optionally change something, write it back.
func r79Rewrite(t *testing.T, root string, change func(*r79Disk)) []byte {
	t.Helper()
	file := filepath.Join(root, hostRegistryFile)
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var disk r79Disk
	if err = json.Unmarshal(data, &disk); err != nil {
		t.Fatal(err)
	}
	if change != nil {
		change(&disk)
	}
	out, err := json.Marshal(disk)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(file, out, 0600); err != nil {
		t.Fatal(err)
	}
	return out
}

func readServices(t *testing.T, root string) (sideState, bool) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, hostServicesFile))
	if os.IsNotExist(err) {
		return sideState{}, false
	}
	if err != nil {
		t.Fatal(err)
	}
	var side sideState
	if err = json.Unmarshal(data, &side); err != nil {
		t.Fatal(err)
	}
	return side, true
}

// contractise gives a stored record every kind of contract field, the way the
// features built on the contract do, and keeps a contract generation in its
// history.
func contractise(t *testing.T, m *Manager, id string) Record {
	t.Helper()
	m.mu.Lock()
	defer m.mu.Unlock()
	var next Record
	if err := m.commitLocked(func(d *diskState) {
		r := d.Records[id]
		old := r
		old.Runtime.Network = NetworkLoopback
		remember(d, old)
		r.Generation++
		r.Unit = "wu_1"
		r.Spec.Version = "3.11"
		r.Spec.Env = []EnvVar{{Name: "APP_MODE", Value: "demo"}}
		r.Spec.Secrets = []string{"API_TOKEN"}
		r.Spec.StartTimeoutSeconds = 120
		r.SpecDigest = specDigest(r.Spec)
		r.Runtime.PidsLimit, r.Runtime.Network, r.Runtime.Restart = 256, NetworkLoopback, RestartOnFailure
		r.Revision++
		d.Records[id] = r
		next = r
	}); err != nil {
		t.Fatal(err)
	}
	return next
}

func TestRegistryStaysInTheOldFormatWithoutContractFields(t *testing.T) {
	m, s, _, _ := managerFixture(t)
	ctx := context.Background()
	for _, name := range []string{"first", "second"} {
		b, err := m.Execute(ctx, s, startRequest("start-"+name, name))
		if err != nil {
			t.Fatal(err)
		}
		waitManager(t, m, s, decodeRecord(t, b).ServiceID, "ready")
	}
	if _, err := m.Execute(ctx, s, Request{Action: "restart", OperationID: "again", ServiceID: func() string {
		b, _ := m.Execute(ctx, s, Request{Action: "list"})
		var list struct {
			Services []Record `json:"services"`
		}
		_ = json.Unmarshal(b, &list)
		return list.Services[0].ServiceID
	}()}); err != nil {
		t.Fatal(err)
	}
	policy := DefaultPolicy()
	policy.MaxPerUser = 9
	if _, err := m.UpdateSettings(ctx, policy); err != nil {
		t.Fatal(err)
	}
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	written, err := os.ReadFile(filepath.Join(m.Root(), hostRegistryFile))
	if err != nil {
		t.Fatal(err)
	}
	// Reading the file into the old shape and writing it back changes nothing:
	// it holds no field an older host does not know.
	if again := r79Rewrite(t, m.Root(), nil); !bytes.Equal(written, again) {
		t.Fatalf("registry.json is no longer in the old format:\n%s\n%s", written, again)
	}
	if _, exists := readServices(t, m.Root()); exists {
		t.Fatal("services.json was created although nothing uses the contract")
	}
}

func TestContractServiceSurvivesAnOlderHostRewritingTheRegistry(t *testing.T) {
	m, s, runner, _ := managerFixture(t)
	ctx := context.Background()
	ids := map[string]string{}
	for _, name := range []string{"plain", "next"} {
		b, err := m.Execute(ctx, s, startRequest("start-"+name, name))
		if err != nil {
			t.Fatal(err)
		}
		ids[name] = waitManager(t, m, s, decodeRecord(t, b).ServiceID, "ready").ServiceID
	}
	want := contractise(t, m, ids["next"])
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	registry, err := os.ReadFile(filepath.Join(m.Root(), hostRegistryFile))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(registry, []byte(ids["next"]+`":{"schema_version"`)) || !bytes.Contains(registry, []byte(ids["plain"])) {
		t.Fatalf("a contract record was left where an older host rewrites it: %s", registry)
	}
	side, exists := readServices(t, m.Root())
	if !exists || !reflect.DeepEqual(side.Records[ids["next"]].Spec, want.Spec) || side.Records[ids["next"]].Runtime != want.Runtime || len(side.History[ids["next"]]) != 1 || len(side.Records) != 1 {
		t.Fatalf("services.json does not hold the contract service: %+v", side)
	}
	// The older host starts, an administrator changes a setting on it, a health
	// round saves the website it knows, and it stops again.
	r79Rewrite(t, m.Root(), func(d *r79Disk) {
		if _, visible := d.Records[ids["next"]]; visible {
			t.Fatal("the older host can see the contract service")
		}
		d.Policy.CPUs = 2
		plain := d.Records[ids["plain"]]
		plain.Revision += 5
		d.Records[ids["plain"]] = plain
	})
	o := m.options
	next, err := NewManager(o)
	if err != nil {
		t.Fatal(err)
	}
	defer next.Close()
	deadline := time.Now().Add(3 * time.Second)
	var got Record
	for time.Now().Before(deadline) {
		if got, _ = next.current(ids["next"]); got.State == "ready" {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if got.State != "ready" {
		t.Fatalf("the contract service did not come back by itself: %+v", got)
	}
	if !reflect.DeepEqual(got.Spec, want.Spec) || got.Runtime != want.Runtime || got.Unit != want.Unit || got.SpecDigest != want.SpecDigest || got.Generation != want.Generation || got.LeaseID != want.LeaseID {
		t.Fatalf("the contract service lost fields while an older host ran:\n%+v\n%+v", got, want)
	}
	next.mu.Lock()
	kept := next.disk.History[ids["next"]][want.Generation-1]
	next.mu.Unlock()
	if kept.Runtime.Network != NetworkLoopback {
		t.Fatalf("its history lost fields: %+v", kept)
	}
	plain, _ := next.current(ids["plain"])
	if plain.Revision < 5 || next.Settings().Settings.CPUs != 2 {
		t.Fatalf("what the older host wrote was not kept: %+v %+v", plain, next.Settings().Settings)
	}
	runner.mu.Lock()
	starts := runner.starts
	runner.mu.Unlock()
	if starts != 2 {
		t.Fatalf("recovery restarted something: starts=%d", starts)
	}
}

// One commit writes two files. Whatever instant the process dies at, a service
// is in at least one of them, and loading picks the later copy.
func TestServiceIsNeverAbsentFromBothFiles(t *testing.T) {
	blockRegistry := func(t *testing.T, root string) func() {
		t.Helper()
		file := filepath.Join(root, hostRegistryFile)
		saved, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if err = os.Remove(file); err != nil {
			t.Fatal(err)
		}
		// A rename onto a non-empty directory fails, so only this file's write does.
		if err = os.MkdirAll(filepath.Join(file, "blocked"), 0700); err != nil {
			t.Fatal(err)
		}
		return func() {
			if err := os.RemoveAll(file); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(file, saved, 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	t.Run("moving into services.json", func(t *testing.T) {
		m, s, _, _ := managerFixture(t)
		b, err := m.Execute(context.Background(), s, startRequest("start", "site"))
		if err != nil {
			t.Fatal(err)
		}
		id := waitManager(t, m, s, decodeRecord(t, b).ServiceID, "ready").ServiceID
		_ = m.Close()
		before, _ := m.current(id)
		restore := blockRegistry(t, m.Root())
		m.mu.Lock()
		err = m.commitLocked(func(d *diskState) {
			r := d.Records[id]
			r.Runtime.Network = NetworkLoopback
			r.Revision++
			d.Records[id] = r
		})
		m.mu.Unlock()
		if err == nil {
			t.Fatal("the blocked registry write did not fail the commit")
		}
		if now, _ := m.current(id); now.Runtime != before.Runtime {
			t.Fatal("a failed commit changed the state in memory")
		}
		side, _ := readServices(t, m.Root())
		if side.Records[id].Runtime.Network != NetworkLoopback {
			t.Fatalf("services.json was not written before registry.json let go of the service: %+v", side)
		}
		restore()
		// Both files now hold it; the later revision is the contract one.
		reloaded, err := NewManager(m.options)
		if err != nil {
			t.Fatal(err)
		}
		defer reloaded.Close()
		if got, _ := reloaded.current(id); got.Runtime.Network != NetworkLoopback || got.Revision <= before.Revision {
			t.Fatalf("the later copy did not win: %+v", got)
		}
		registry, _ := os.ReadFile(filepath.Join(m.Root(), hostRegistryFile))
		if bytes.Contains(registry, []byte(id+`":{"schema_version"`)) {
			t.Fatal("the duplicate was left in registry.json")
		}
	})
	t.Run("moving back to registry.json", func(t *testing.T) {
		m, s, _, _ := managerFixture(t)
		b, err := m.Execute(context.Background(), s, startRequest("start", "site"))
		if err != nil {
			t.Fatal(err)
		}
		id := waitManager(t, m, s, decodeRecord(t, b).ServiceID, "ready").ServiceID
		_ = m.Close()
		m.mu.Lock()
		err = m.commitLocked(func(d *diskState) {
			r := d.Records[id]
			r.Runtime.Network = NetworkLoopback
			r.Revision++
			d.Records[id] = r
		})
		m.mu.Unlock()
		if err != nil {
			t.Fatal(err)
		}
		plain := func(d *diskState) {
			r := d.Records[id]
			r.Runtime.Network = NetworkLegacy
			r.Revision++
			d.Records[id] = r
		}
		restore := blockRegistry(t, m.Root())
		m.mu.Lock()
		err = m.commitLocked(plain)
		m.mu.Unlock()
		if err == nil {
			t.Fatal("the blocked registry write did not fail the commit")
		}
		if side, _ := readServices(t, m.Root()); side.Records[id].ServiceID != id {
			t.Fatalf("the service left services.json before registry.json held it: %+v", side)
		}
		restore()
		m.mu.Lock()
		err = m.commitLocked(plain)
		m.mu.Unlock()
		if err != nil {
			t.Fatal(err)
		}
		side, _ := readServices(t, m.Root())
		registry, _ := os.ReadFile(filepath.Join(m.Root(), hostRegistryFile))
		if len(side.Records) != 0 || !bytes.Contains(registry, []byte(id+`":{"schema_version"`)) {
			t.Fatalf("the service did not move back: %+v", side)
		}
		reloaded, err := NewManager(m.options)
		if err != nil {
			t.Fatal(err)
		}
		defer reloaded.Close()
		if got, ok := reloaded.current(id); !ok || got.Runtime.Network != NetworkLegacy {
			t.Fatalf("lost on the way back: %+v", got)
		}
	})
	t.Run("the registry copy is the later one", func(t *testing.T) {
		m, s, _, _ := managerFixture(t)
		b, err := m.Execute(context.Background(), s, startRequest("start", "site"))
		if err != nil {
			t.Fatal(err)
		}
		id := waitManager(t, m, s, decodeRecord(t, b).ServiceID, "ready").ServiceID
		_ = m.Close()
		current, _ := m.current(id)
		stale := current
		stale.Runtime.Network = NetworkLoopback
		stale.Revision = current.Revision - 1
		data, _ := json.Marshal(sideState{Version: 1, Installation: m.disk.Installation, Records: map[string]Record{id: stale}, History: map[string]map[int]Record{}})
		if err = os.WriteFile(filepath.Join(m.Root(), hostServicesFile), data, 0600); err != nil {
			t.Fatal(err)
		}
		reloaded, err := NewManager(m.options)
		if err != nil {
			t.Fatal(err)
		}
		defer reloaded.Close()
		if got, _ := reloaded.current(id); got.Runtime.Network != NetworkLegacy {
			t.Fatalf("an older copy replaced the newer one: %+v", got)
		}
		if side, _ := readServices(t, m.Root()); len(side.Records) != 0 {
			t.Fatalf("the stale copy was kept: %+v", side)
		}
	})
}

func TestDeletedContractServiceLeavesNoFile(t *testing.T) {
	m, s, _, _ := managerFixture(t)
	b, err := m.Execute(context.Background(), s, startRequest("start", "site"))
	if err != nil {
		t.Fatal(err)
	}
	id := waitManager(t, m, s, decodeRecord(t, b).ServiceID, "ready").ServiceID
	m.mu.Lock()
	err = m.commitLocked(func(d *diskState) {
		r := d.Records[id]
		old := r
		remember(d, old)
		r.Generation++
		r.Spec.Env = []EnvVar{{Name: "A", Value: "b"}}
		r.Revision++
		d.Records[id] = r
	})
	m.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if err = m.DeleteService(context.Background(), s, id); err != nil {
		t.Fatal(err)
	}
	awaitServiceAbsent(t, m, id)
	_ = m.Close()
	side, exists := readServices(t, m.Root())
	registry, _ := os.ReadFile(filepath.Join(m.Root(), hostRegistryFile))
	if !exists || len(side.Records) != 0 || len(side.History) != 0 || bytes.Contains(registry, []byte(id+`":`)) {
		t.Fatalf("a deleted service is still stored: %+v %s", side, registry)
	}
}

// nonZero builds a value of typ that is not its zero value.
func nonZero(t *testing.T, typ reflect.Type) reflect.Value {
	t.Helper()
	v := reflect.New(typ).Elem()
	switch typ.Kind() {
	case reflect.String:
		v.SetString("x")
	case reflect.Int, reflect.Int64:
		v.SetInt(1)
	case reflect.Float64:
		v.SetFloat(1)
	case reflect.Bool:
		v.SetBool(true)
	case reflect.Slice:
		v.Set(reflect.Append(v, nonZero(t, typ.Elem())))
	case reflect.Pointer:
		v.Set(reflect.New(typ.Elem()))
	case reflect.Struct:
		if typ == reflect.TypeOf(time.Time{}) {
			v.Set(reflect.ValueOf(time.Unix(1, 0).UTC()))
			break
		}
		v.Field(0).Set(nonZero(t, typ.Field(0).Type))
	default:
		t.Fatalf("no non-zero value for %s", typ)
	}
	return v
}

// contractRecord decides which file a service is stored in and whether a
// record may be sent to an older peer. It has to name every field the contract
// adds; this walks Record, Spec and RuntimeConfig one field at a time and
// compares the answer with what the old shape actually accepts.
func TestContractRecordMatchesWhatAnOlderHostDrops(t *testing.T) {
	fitsOldShape := func(r Record) bool {
		data, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		decoder := json.NewDecoder(bytes.NewReader(data))
		decoder.DisallowUnknownFields()
		var old r79Record
		return decoder.Decode(&old) == nil
	}
	if contractRecord(Record{}) || !fitsOldShape(Record{}) {
		t.Fatal("an empty record is a contract record")
	}
	checked := 0
	var walk func(path string, typ reflect.Type, set func(*Record, reflect.Value))
	walk = func(path string, typ reflect.Type, set func(*Record, reflect.Value)) {
		for i := 0; i < typ.NumField(); i++ {
			field := typ.Field(i)
			name := path + field.Name
			assign := func(r *Record, v reflect.Value) {
				parent := reflect.New(typ).Elem()
				parent.Field(i).Set(v)
				set(r, parent)
			}
			if field.Type == reflect.TypeOf(Spec{}) || field.Type == reflect.TypeOf(RuntimeConfig{}) {
				walk(name+".", field.Type, assign)
				continue
			}
			var r Record
			assign(&r, nonZero(t, field.Type))
			if got, want := contractRecord(r), !fitsOldShape(r); got != want {
				t.Errorf("%s: contractRecord=%v, but an older host %s it", name, got, map[bool]string{true: "drops", false: "keeps"}[want])
			}
			checked++
		}
	}
	walk("", reflect.TypeOf(Record{}), func(r *Record, v reflect.Value) { reflect.ValueOf(r).Elem().Set(v) })
	if checked < 40 {
		t.Fatalf("only %d fields were checked", checked)
	}
}
