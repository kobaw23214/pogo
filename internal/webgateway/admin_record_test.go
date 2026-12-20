package webgateway

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	"github.com/yosukeno/pogo/webservice"
)

// The application never tells a gateway where a service may reach outside: a
// gateway from before that, r85's, reads its control requests strictly and
// refuses a record that says so. In the rehearsal of 12-11 an approved
// service, with the master switch on, stayed stopping for good. What it is sent
// instead is webservice.GatewayRecord, which r85's shape of a record reads
// (webservice.TestOlderPartsReadWhatTheyAreSent).
func TestGatewaysAreNotToldWhereServicesReach(t *testing.T) {
	socket := adminSocketPath(t)
	if err := os.MkdirAll(filepath.Dir(socket), 0o700); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var bodies [][]byte
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, body)
		mu.Unlock()
		var request adminRequest
		decoder := json.NewDecoder(bytes.NewReader(body))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&request) != nil {
			adminReply(w, nil, webservice.Fail("INVALID_REQUEST", "invalid control request"))
			return
		}
		switch request.Action {
		case "probe":
			adminReply(w, webservice.Health{}, nil)
		case "open":
			adminReply(w, webservice.Grant{}, nil)
		default:
			adminReply(w, nil, nil)
		}
	})}
	go func() { _ = server.Serve(listener) }()
	defer server.Close()
	client := NewAdminClient(socket)
	defer client.Close()
	rec := webservice.Record{ServiceID: "svc_one", Owner: "o", Generation: 2, Unit: "wu_one",
		Runtime: webservice.RuntimeConfig{InternalPort: 8080, CPUs: 1, MemoryMiB: 512, Network: webservice.NetworkLoopback, Egress: "list api.example.com:443"}}
	ctx := context.Background()
	if err := client.Apply(ctx, rec); err != nil {
		t.Fatal(err)
	}
	if err := client.Revoke(ctx, rec); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Probe(ctx, rec); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Open(ctx, rec); err != nil {
		t.Fatal(err)
	}
	if err := client.CloseGrant(ctx, rec, "grant"); err != nil {
		t.Fatal(err)
	}
	want, _ := json.Marshal(webservice.GatewayRecord(rec))
	mu.Lock()
	defer mu.Unlock()
	var actions []string
	for _, body := range bodies {
		if bytes.Contains(body, []byte(`"egress"`)) {
			t.Errorf("a gateway was told where a service may reach: %s", body)
		}
		var request struct {
			Action string          `json:"action"`
			Record json.RawMessage `json:"record"`
		}
		if err := json.Unmarshal(body, &request); err != nil {
			t.Fatal(err)
		}
		if slices.Contains([]string{"apply", "revoke", "probe", "open", "close_grant"}, request.Action) {
			actions = append(actions, request.Action)
			if !bytes.Equal(request.Record, want) {
				t.Errorf("%s: told %s, not %s", request.Action, request.Record, want)
			}
		}
	}
	if !slices.Equal(actions, []string{"apply", "revoke", "probe", "open", "close_grant"}) {
		t.Fatalf("%v", actions)
	}
}
