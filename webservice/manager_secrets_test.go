package webservice

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
)

type secretStore struct {
	mu       sync.Mutex
	values   map[string]string
	failing  error
	requests []SecretRequest
}

func (s *secretStore) ServiceSecrets(_ context.Context, request SecretRequest) (map[string]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requests = append(s.requests, request)
	if s.failing != nil {
		return nil, s.failing
	}
	out := map[string]string{}
	for name, value := range s.values {
		out[name] = value
	}
	return out, nil
}

// Secret values exist only in the call that starts a generation. They are read
// again for every start and appear in nothing the manager stores or reports.
func TestSecretsAreDeliveredAtEveryStartAndStoredNowhere(t *testing.T) {
	const first, second, stray = "s3cr3t-value-one", "s3cr3t-value-two", "undeclared-value"
	store := &secretStore{values: map[string]string{"API_TOKEN": first, "NOT_DECLARED": stray, "EMPTY": ""}}
	var seen bytes.Buffer
	var seenMu sync.Mutex
	m, s, runner, _ := contractFixture(t, func(o *Options) {
		o.Secrets = store
		o.OnChange = func(r Record) {
			seenMu.Lock()
			defer seenMu.Unlock()
			data, _ := json.Marshal(r)
			seen.Write(data)
			seen.Write(PublicRecord(r))
		}
	})
	ctx := context.Background()
	q := startRequest("start", "svc")
	q.Secrets = []string{"UNSET", "API_TOKEN", "EMPTY"}
	receipt, err := m.Execute(ctx, s, q)
	if err != nil {
		t.Fatal(err)
	}
	id := decodeRecord(t, receipt).ServiceID
	waitManager(t, m, s, id, "ready")
	launch := runner.lastLaunch(t)
	if !reflect.DeepEqual(launch.Secrets, map[string]string{"API_TOKEN": first}) {
		t.Fatalf("launched with %v", launch.Secrets)
	}
	store.mu.Lock()
	asked := store.requests[0]
	store.values["API_TOKEN"] = second
	store.mu.Unlock()
	if asked.Owner != s.Owner || asked.Session != s.Session || asked.ServiceID != id || asked.Unit != "" || !reflect.DeepEqual(asked.Names, []string{"API_TOKEN", "EMPTY", "UNSET"}) {
		t.Fatalf("the store was asked for the wrong service or names: %+v", asked)
	}
	if _, err = m.Execute(ctx, s, Request{Action: "restart", OperationID: "restart", ServiceID: id}); err != nil {
		t.Fatal(err)
	}
	waitGeneration(t, m, id, 2)
	if again := runner.lastLaunch(t); !reflect.DeepEqual(again.Secrets, map[string]string{"API_TOKEN": second}) {
		t.Fatalf("a restart did not read the secrets again: %v", again.Secrets)
	}
	status, _ := m.Execute(ctx, s, Request{Action: "status", ServiceID: id})
	list, _ := m.Execute(ctx, s, Request{Action: "list"})
	logs, _ := m.Execute(ctx, s, Request{Action: "logs", ServiceID: id})
	config, _ := m.ServiceConfig(s, id)
	configJSON, _ := json.Marshal(config)
	if err = m.Close(); err != nil {
		t.Fatal(err)
	}
	registry, _ := os.ReadFile(filepath.Join(m.Root(), hostRegistryFile))
	services, _ := os.ReadFile(filepath.Join(m.Root(), hostServicesFile))
	memory, _ := json.Marshal(m.disk)
	seenMu.Lock()
	events := seen.Bytes()
	seenMu.Unlock()
	for where, data := range map[string][]byte{"start receipt": receipt, "status": status, "list": list, "logs": logs, "settings": configJSON, "registry.json": registry, "services.json": services, "state": memory, "change events": events} {
		for _, value := range []string{first, second, stray} {
			if bytes.Contains(data, []byte(value)) {
				t.Errorf("%s contains a secret value", where)
			}
		}
	}
	if !bytes.Contains(services, []byte(`"secrets":["API_TOKEN","EMPTY","UNSET"]`)) {
		t.Fatalf("the names of the secrets were not kept: %s", services)
	}
}

func TestSecretsThatCannotBeReadStopTheStart(t *testing.T) {
	store := &secretStore{failing: errors.New("decrypt failed for value hunter2")}
	m, s, runner, _ := contractFixture(t, func(o *Options) { o.Secrets = store })
	q := startRequest("start", "svc")
	q.Secrets = []string{"API_TOKEN"}
	b, err := m.Execute(context.Background(), s, q)
	if err != nil {
		t.Fatal(err)
	}
	failed := waitManager(t, m, s, decodeRecord(t, b).ServiceID, "failed")
	if failed.LastError == nil || failed.LastError.Code != "SECRETS_UNAVAILABLE" || bytes.Contains([]byte(failed.LastError.Message), []byte("hunter2")) {
		t.Fatalf("unreadable secrets: %+v", failed.LastError)
	}
	runner.mu.Lock()
	starts := runner.starts
	runner.mu.Unlock()
	if starts != 0 {
		t.Fatal("a service was started without the secrets it declares")
	}
	// A value the runner could not write safely is refused by name, not by value.
	store.mu.Lock()
	store.failing, store.values = nil, map[string]string{"API_TOKEN": "line\x00break"}
	store.mu.Unlock()
	again := startRequest("again", "svc")
	again.Secrets = []string{"API_TOKEN"}
	if b, err = m.Execute(context.Background(), s, again); err != nil {
		t.Fatal(err)
	}
	failed = waitManager(t, m, s, decodeRecord(t, b).ServiceID, "failed")
	if failed.LastError == nil || failed.LastError.Code != "SECRETS_UNAVAILABLE" || !bytes.Contains([]byte(failed.LastError.Message), []byte("API_TOKEN")) || bytes.Contains([]byte(failed.LastError.Message), []byte("line")) {
		t.Fatalf("an unusable value: %+v", failed.LastError)
	}
}

func TestSecretsNeedAStoreAndARunnerThatDeliversThem(t *testing.T) {
	// No store: the names are kept, and the service starts with no values.
	m, s, runner, _ := contractFixture(t)
	q := startRequest("start", "svc")
	q.Secrets = []string{"API_TOKEN"}
	startReady(t, m, s, q)
	if launch := runner.lastLaunch(t); launch.Secrets != nil {
		t.Fatalf("secrets without a store: %v", launch.Secrets)
	}
	// The store may be attached after the manager was built.
	late := &secretStore{values: map[string]string{"API_TOKEN": "late-value"}}
	m.SetSecretSource(late)
	q = startRequest("late", "late")
	q.Secrets = []string{"API_TOKEN"}
	startReady(t, m, s, q)
	if launch := runner.lastLaunch(t); launch.Secrets["API_TOKEN"] != "late-value" {
		t.Fatalf("a store attached later was not asked: %v", launch.Secrets)
	}
	// A store, but a runner that cannot write the secrets file.
	store := &secretStore{values: map[string]string{"API_TOKEN": "x"}}
	m, s, runner, _ = contractFixture(t, func(o *Options) { o.Secrets = store })
	runner.set(func(r *capabilityRunner) { r.caps.Features = []string{FeatureLoopbackNetwork} })
	if err := m.Preflight(context.Background()); err != nil {
		t.Fatal(err)
	}
	q = startRequest("start", "svc")
	q.Secrets = []string{"API_TOKEN"}
	_, err := m.Execute(context.Background(), s, q)
	requireCode(t, err, "FEATURE_UNAVAILABLE")
	plain := startReady(t, m, s, startRequest("plain", "plain"))
	store.mu.Lock()
	asked := len(store.requests)
	store.mu.Unlock()
	if asked != 0 || plain.State != "ready" {
		t.Fatal("the store was asked for a service that declares no secrets")
	}
}
