package webservice

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// r85Runtime and r85Record are RuntimeConfig and Record as r85's gateway
// (20541b54, live since 11-28) and r99's runner (e4adc8d2) have them, word for
// word. The types inside them are today's: testdata/record-fields-r85.txt holds
// their fields as they were, and TestOlderPartsReadWhatTheyAreSent checks that
// they are the same.
type r85Runtime struct {
	InternalPort int     `json:"internal_port"`
	CPUs         float64 `json:"cpus"`
	MemoryMiB    int     `json:"memory_mib"`
	PidsLimit    int     `json:"pids_limit,omitempty"`
	Network      string  `json:"network,omitempty"`
	Restart      string  `json:"restart,omitempty"`
}

type r85Record struct {
	SchemaVersion  int           `json:"schema_version"`
	ServiceID      string        `json:"service_id"`
	Owner          string        `json:"owner"`
	Session        string        `json:"session"`
	Installation   string        `json:"installation"`
	Spec           Spec          `json:"spec"`
	DisplayName    string        `json:"display_name,omitempty"`
	Workspace      string        `json:"workspace,omitempty"`
	LeaseID        string        `json:"lease_id,omitempty"`
	Runtime        r85Runtime    `json:"runtime,omitempty"`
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
	Unit           string        `json:"unit,omitempty"`
	Artifact       *ArtifactRef  `json:"artifact,omitempty"`
	PreviewID      string        `json:"preview_id,omitempty"`
}

// readByR85 reads a record as r85's gateway and r99's runner do: strictly.
func readByR85(data []byte) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var old r85Record
	if err := decoder.Decode(&old); err != nil {
		return err
	}
	if decoder.More() {
		return errors.New("more than a record")
	}
	return nil
}

// recordFields are the fields of a type as JSON has them, with their Go types:
// a slice's or a map's are under [] or {}.
func recordFields(prefix string, typ reflect.Type, seen map[reflect.Type]bool, out *[]string) {
	for typ.Kind() == reflect.Pointer || typ.Kind() == reflect.Slice || typ.Kind() == reflect.Map {
		if typ.Kind() == reflect.Map {
			prefix += "{}"
		} else if typ.Kind() == reflect.Slice {
			prefix += "[]"
		}
		typ = typ.Elem()
	}
	if typ.Kind() != reflect.Struct || typ == reflect.TypeOf(time.Time{}) || seen[typ] {
		return
	}
	seen[typ] = true
	defer delete(seen, typ)
	for i := range typ.NumField() {
		field := typ.Field(i)
		name, options, _ := strings.Cut(field.Tag.Get("json"), ",")
		if name == "-" && options == "" || !field.IsExported() {
			continue
		}
		if name == "" {
			name = field.Name
		}
		*out = append(*out, prefix+name+" "+field.Type.String())
		recordFields(prefix+name+".", field.Type, seen, out)
	}
}

// everyField is a value of a type with every field set, all the way down.
func everyField(t *testing.T, typ reflect.Type) reflect.Value {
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
		v.Set(reflect.Append(v, everyField(t, typ.Elem())))
	case reflect.Map:
		v.Set(reflect.MakeMap(typ))
		v.SetMapIndex(everyField(t, typ.Key()), everyField(t, typ.Elem()))
	case reflect.Interface:
		v.Set(reflect.ValueOf("x"))
	case reflect.Pointer:
		v.Set(everyField(t, typ.Elem()).Addr())
	case reflect.Struct:
		if typ == reflect.TypeOf(time.Time{}) {
			v.Set(reflect.ValueOf(time.Unix(1, 0).UTC()))
			break
		}
		for i := range typ.NumField() {
			if typ.Field(i).IsExported() {
				v.Field(i).Set(everyField(t, typ.Field(i).Type))
			}
		}
	default:
		t.Fatalf("no value for %s", typ)
	}
	return v
}

// A record has the fields that r85's gateway and r99's runner know, and
// runtime.egress: nothing else. They read their control requests strictly and
// refuse a record with a field they do not know; the gateway is sent no record
// with egress (GatewayRecord), nor is an older runner (RunnerRPCClient). In the
// rehearsal of 12-11 an approved service, with the master switch on, stayed
// stopping for good: r85's gateway refused each of its records.
func TestOlderPartsReadWhatTheyAreSent(t *testing.T) {
	data, err := os.ReadFile("testdata/record-fields-r85.txt")
	if err != nil {
		t.Fatal(err)
	}
	var then []string
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if !strings.HasPrefix(line, "#") {
			then = append(then, line)
		}
	}
	var now []string
	recordFields("Record.", reflect.TypeOf(Record{}), map[reflect.Type]bool{}, &now)
	added := []string{"Record.runtime.egress string"}
	var unknown, gone []string
	for _, field := range now {
		if !slices.Contains(then, field) && !slices.Contains(added, field) {
			unknown = append(unknown, field)
		}
	}
	for _, field := range append(slices.Clone(then), added...) {
		if !slices.Contains(now, field) {
			gone = append(gone, field)
		}
	}
	if len(unknown) > 0 || len(gone) > 0 || len(then) < 80 {
		t.Fatalf("a record has fields that r85's gateway or r99's runner does not know: %q, or no longer has %q. They refuse a record with a field they do not know: leave it out of what they are sent, as runtime.egress is (GatewayRecord, RunnerRPCClient.forRunner), and list it here", unknown, gone)
	}

	full := everyField(t, reflect.TypeOf(Record{})).Interface().(Record)
	if full.Runtime.Egress == "" || full.Spec.Name == "" || full.LastError == nil || full.Artifact == nil {
		t.Fatalf("not every field is set: %+v", full)
	}
	sent, _ := json.Marshal(GatewayRecord(full))
	if err := readByR85(sent); err != nil {
		t.Fatalf("r85's gateway does not read what it is sent: %v", err)
	}
	whole, _ := json.Marshal(full)
	if err := readByR85(whole); err == nil || !strings.Contains(err.Error(), `"egress"`) {
		t.Fatalf("r85's gateway reads a record with egress (%v): the copy of its shape is not its shape", err)
	}
	back := GatewayRecord(full)
	back.Runtime.Egress = full.Runtime.Egress
	if !reflect.DeepEqual(back, full) {
		t.Fatal("a gateway is told less than the record but for egress")
	}
}

// olderRunner is a runner as r99's: it reads its requests strictly, and has
// no FeatureEgress; or, with egress, a runner that has it.
type olderRunner struct {
	mu       sync.Mutex
	features []string // nil: it predates the registry, and has no capabilities
	egress   bool
	told     []string // the egress of each record it was sent
	refused  int
}

func (o *olderRunner) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	o.mu.Lock()
	defer o.mu.Unlock()
	reply := func(v any) { _ = json.NewEncoder(w).Encode(v) }
	action := strings.TrimPrefix(r.URL.Path, "/v1/runner/")
	if action == "capabilities" {
		if o.features == nil {
			w.WriteHeader(404)
			reply(runnerRPCResponse{Error: &Error{Code: "NOT_FOUND", Message: "unknown runner operation"}})
			return
		}
		reply(map[string]any{"result": Capabilities{Profiles: []ProfileInfo{}, Features: o.features}})
		return
	}
	body, _ := io.ReadAll(r.Body)
	if action == "data-backup-receive" {
		body, _, _ = bytes.Cut(body, []byte("\n"))
	}
	// Its request types are today's (compared on 12-11) but for the record.
	var request map[string]json.RawMessage
	err := json.Unmarshal(body, &request)
	for key, value := range request {
		switch {
		case err != nil:
		case key == "record":
			var rec Record
			_ = json.Unmarshal(value, &rec)
			if action != "start" {
				o.told = append(o.told, rec.Runtime.Egress)
			}
			if !o.egress {
				err = readByR85(value)
			}
		case key == "launch":
			var launch map[string]json.RawMessage
			if err = json.Unmarshal(value, &launch); err == nil && !o.egress {
				err = readByR85(launch["record"])
			}
		case !slices.Contains([]string{"cursor", "limit", "run", "lines", "before", "build", "build_id", "step", "owner", "digest", "backup_id"}, key):
			err = fmt.Errorf("unknown field %q", key)
		}
	}
	if err != nil {
		o.refused++
		w.WriteHeader(400)
		reply(runnerRPCResponse{Error: &Error{Code: "INVALID_REQUEST", Message: "invalid runner request"}})
		return
	}
	switch action {
	case "data-backup-list":
		reply(map[string]any{"result": []DataBackup{}})
	case "stop", "renew", "delete-data", "data-backup-restore", "data-backup-delete":
		reply(map[string]any{})
	default:
		reply(map[string]any{"result": map[string]any{}})
	}
}

// A record may be from when the runner was a newer one, with runtime.egress;
// a runner that says it has no FeatureEgress is sent it without, so that it
// reads it (an older one refuses what it does not know). Until it has said, it
// is sent as it is; a start always is, as the Manager asks for egress only of
// a runner that has it.
func TestRunnersWithoutEgressAreNotSentIt(t *testing.T) {
	old := &olderRunner{}
	server := httptest.NewServer(old)
	defer server.Close()
	c, err := NewRunnerRPCClient(server.URL, strings.Repeat("t", 32))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	rec := Record{Installation: "i", ServiceID: "svc_one", Owner: "o", Session: "s", Generation: 2, SpecDigest: "d", Unit: "wu_one",
		Runtime: RuntimeConfig{InternalPort: 8080, CPUs: 1, MemoryMiB: 512, Network: NetworkLoopback, Egress: "list api.example.com:443"}}
	each := func() (refused int) {
		t.Helper()
		before := old.refused
		_, _ = c.Inspect(ctx, rec)
		_ = c.Stop(ctx, rec)
		_ = c.Renew(ctx, rec)
		_, _ = c.Logs(ctx, rec, "", 10)
		_ = c.DeleteData(ctx, rec)
		_, _ = c.BackupData(ctx, rec, "b1")
		_, _ = c.DataBackups(ctx, rec)
		_ = c.RestoreData(ctx, rec, "b1")
		_ = c.DeleteDataBackup(ctx, rec, "b1")
		_, _ = c.ReceiveDataBackup(ctx, rec, "b1", strings.NewReader("data"))
		old.mu.Lock()
		defer old.mu.Unlock()
		return old.refused - before
	}
	// Not asked yet: as it is, and an older runner refuses each.
	if refused := each(); refused != 10 {
		t.Fatalf("%d of 10 refused before the runner said what it has", refused)
	}
	// One that predates the registry, and one that answers without egress.
	for _, features := range [][]string{nil, {FeatureLoopbackNetwork}} {
		old.features = features
		_, _ = c.Capabilities(ctx)
		if refused := each(); refused != 0 {
			t.Fatalf("%v: %d refused", features, refused)
		}
		// A start is sent as it is.
		if _, err := c.Start(ctx, Launch{Record: rec}); !hasCode(err, "INVALID_REQUEST") {
			t.Fatalf("%v: a start with egress was not sent as it is: %v", features, err)
		}
	}
	// A runner that has it is sent it, start and all.
	old.features, old.egress = []string{FeatureLoopbackNetwork, FeatureEgress}, true
	old.told = nil
	if _, err := c.Capabilities(ctx); err != nil {
		t.Fatal(err)
	}
	if refused := each(); refused != 0 {
		t.Fatal(refused)
	}
	if _, err := c.Start(ctx, Launch{Record: rec}); err != nil {
		t.Fatal(err)
	}
	if len(old.told) != 10 || slices.ContainsFunc(old.told, func(egress string) bool { return egress != rec.Runtime.Egress }) {
		t.Fatalf("%q", old.told)
	}
	// A runner that cannot be asked keeps what it last said.
	server.Close()
	if _, err := c.Capabilities(ctx); err == nil || c.noEgress.Load() {
		t.Fatalf("%v %v", err, c.noEgress.Load())
	}
}
