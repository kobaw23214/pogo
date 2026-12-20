// Command fakeplatform is a runner and a gateway for standing services that
// run nothing: for looking at Pogo's pages about them on this machine,
// without Docker. It is for trials, not shipped.
//
// A service it is told to start "runs" until it is told to stop, or until
// POST /fake/crash says it fell over (?service=<record ID>, or every service
// without it). Its log is a few lines of a Python service that starts, and,
// once it fell over, the traceback of why. Its health check always passes.
// It builds nothing: only profiles that run without building are offered.
//
// Usage:
//
//	fakeplatform -runner 127.0.0.1:6246 -token-file <file> -gateway <absolute socket path>
//
// and start pogo with POGO_WEB_SERVICE_ENABLED=1,
// POGO_WEB_SERVICE_RUNNER_URL=http://127.0.0.1:6246,
// POGO_WEB_SERVICE_RUNNER_TOKEN=<the same token>,
// POGO_WEB_SERVICE_GATEWAY_SOCKET=<the same socket>, and a private root and
// installation of its own (scripts/trial/README.md, "常驻服务").
package main

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/yosukeno/pogo/webegress"
	"github.com/yosukeno/pogo/webservice"
)

type service struct {
	running bool
	crashed bool
	started time.Time
}

// runner keeps what runs in memory, and the data backups of each service: a
// backup is a small tar of one file that says when it was made.
type runner struct {
	mu       sync.Mutex
	services map[string]*service
	backups  map[string][]webservice.DataBackup
	// egress: it says it has an egress gateway (-egress), and its log is a few
	// lines made up for what a service may reach.
	egress bool
}

// EgressLog is what an egress gateway might have seen of a service that may
// reach outside: one of each kind of line.
func (r *runner) EgressLog(_ context.Context, rec webservice.Record, limit int) (webservice.EgressLog, error) {
	page := webegress.LogPage{Entries: []webegress.LogEntry{}, Summary: webegress.Summary{Since: time.Now().Add(-24 * time.Hour).UTC()}}
	if !r.egress || rec.Runtime.Egress == "" {
		return webservice.EgressLog{Available: r.egress, LogPage: page}, nil
	}
	minute := time.Now().UTC().Truncate(time.Minute)
	at := func(minutes int) time.Time { return minute.Add(-time.Duration(minutes) * time.Minute) }
	page.Entries = []webegress.LogEntry{
		{At: at(0), Kind: webegress.KindTCP, Name: "api.example.com", Address: "93.184.215.14", Port: 443, Allowed: true, Count: 12, BytesOut: 4310, BytesIn: 38912},
		{At: at(1), Kind: webegress.KindDNS, Name: "www.google.com", Allowed: false, Reason: webegress.ReasonName, Count: 2},
		{At: at(3), Kind: webegress.KindTCP, Address: "169.254.169.254", Port: 80, Allowed: false, Reason: webegress.ReasonNowhere, Count: 1},
		{At: at(6), Kind: webegress.KindTCP, Address: "1.1.1.1", Port: 443, Allowed: false, Reason: webegress.ReasonNotListed, Count: 1},
		{At: at(9), Kind: webegress.KindTCP, Name: "db.corp", Address: "10.20.1.5", Port: 5432, Allowed: true, Count: 3, BytesOut: 1820, BytesIn: 9216},
		{At: at(14), Kind: webegress.KindTCP, Name: "api.example.com", Address: "93.184.215.14", Port: 443, Allowed: true, Reason: webegress.ReasonUnreachable, Count: 1},
	}
	// With ports of this machine: one of them reached at this machine's
	// address, the platform's port and one not named turned away.
	if policy, err := webegress.ParsePolicy(rec.Runtime.Egress); err == nil && len(policy.HostPorts()) > 0 {
		port := int(policy.HostPorts()[0])
		page.Entries = append([]webegress.LogEntry{
			{At: at(0), Kind: webegress.KindTCP, Address: "192.168.75.249", Port: port, Allowed: true, Count: 4, BytesOut: 2048, BytesIn: 65536},
			{At: at(2), Kind: webegress.KindTCP, Address: "192.168.75.249", Port: 19770, Allowed: false, Reason: webegress.ReasonPlatformPort, Count: 1},
			{At: at(2), Kind: webegress.KindTCP, Address: "192.168.75.249", Port: 22, Allowed: false, Reason: webegress.ReasonHostPort, Count: 1},
		}, page.Entries...)
		// Newest first, as the gateway gives them.
		slices.SortStableFunc(page.Entries, func(a, b webegress.LogEntry) int { return b.At.Compare(a.At) })
	}
	for i := range page.Entries {
		page.Entries[i].ServiceID, page.Entries[i].Generation = rec.ServiceID, rec.Generation
		if page.Entries[i].Allowed {
			page.Summary.Allowed += int64(page.Entries[i].Count)
		} else {
			page.Summary.Denied += int64(page.Entries[i].Count)
		}
		page.Summary.BytesOut += page.Entries[i].BytesOut
		page.Summary.BytesIn += page.Entries[i].BytesIn
	}
	if limit > 0 && limit < len(page.Entries) {
		page.Entries = page.Entries[:limit]
	}
	return webservice.EgressLog{Available: true, LogPage: page}, nil
}

func (r *runner) EgressHealth(context.Context) (webegress.Health, error) {
	if !r.egress {
		return webegress.Health{}, &webservice.Error{Code: "FEATURE_UNAVAILABLE", Message: "no egress gateway"}
	}
	return webegress.Health{Version: "fake", Services: 1}, nil
}

func (r *runner) BackupData(_ context.Context, rec webservice.Record, id string) (webservice.DataBackup, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, b := range r.backups[rec.ServiceID] {
		if b.ID == id {
			return b, nil
		}
	}
	b := webservice.DataBackup{ID: id, Generation: rec.Generation, Files: 1, Bytes: 2048, Digest: "sha256:fake", CreatedAt: time.Now().UTC()}
	r.backups[rec.ServiceID] = append(r.backups[rec.ServiceID], b)
	return b, nil
}

func (r *runner) ReceiveDataBackup(ctx context.Context, rec webservice.Record, id string, _ io.Reader) (webservice.DataBackup, error) {
	return r.BackupData(ctx, rec, id)
}

func (r *runner) DataBackups(_ context.Context, rec webservice.Record) ([]webservice.DataBackup, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]webservice.DataBackup(nil), r.backups[rec.ServiceID]...), nil
}

func (r *runner) ReadDataBackup(_ context.Context, rec webservice.Record, id string) (io.ReadCloser, error) {
	var out bytes.Buffer
	w := tar.NewWriter(&out)
	text := "backup " + id + " of " + rec.ServiceID + "\n"
	_ = w.WriteHeader(&tar.Header{Name: "data.txt", Mode: 0o644, Size: int64(len(text))})
	_, _ = io.WriteString(w, text)
	_ = w.Close()
	return io.NopCloser(&out), nil
}

func (r *runner) RestoreData(_ context.Context, rec webservice.Record, id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, b := range r.backups[rec.ServiceID] {
		if b.ID == id {
			return nil
		}
	}
	return &webservice.Error{Code: webservice.CodeBackupNotFound, Message: "no such backup"}
}

func (r *runner) DeleteDataBackup(_ context.Context, rec webservice.Record, id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	kept := r.backups[rec.ServiceID][:0]
	for _, b := range r.backups[rec.ServiceID] {
		if b.ID != id {
			kept = append(kept, b)
		}
	}
	r.backups[rec.ServiceID] = kept
	return nil
}

func (*runner) Preflight(context.Context) error { return nil }

func (r *runner) Start(_ context.Context, l webservice.Launch) (webservice.Instance, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.services[l.Record.ServiceID] = &service{running: true, started: time.Now()}
	return webservice.Instance{ID: "fake-" + l.Record.ServiceID, Upstream: "127.0.0.1:9"}, nil
}

func (r *runner) Inspect(_ context.Context, v webservice.Record) (webservice.RuntimeStatus, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := r.services[v.ServiceID]
	on := s != nil && s.running
	status := webservice.RuntimeStatus{Exists: on, Running: on, Instance: v.Instance}
	if s != nil && s.crashed {
		// It exited, was started again three times, and was given up on.
		status.Exists, status.ExitCode, status.Restarts, status.GaveUp, status.ExitReason = true, 1, 3, true, "exited"
	}
	return status, nil
}

func (r *runner) Stop(_ context.Context, v webservice.Record) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if s := r.services[v.ServiceID]; s != nil {
		s.running = false
	}
	return nil
}

func (*runner) Renew(context.Context, webservice.Record) error { return nil }

func (r *runner) Logs(_ context.Context, v webservice.Record, _ string, _ int) (webservice.LogPage, error) {
	r.mu.Lock()
	s := r.services[v.ServiceID]
	r.mu.Unlock()
	text := "INFO     Started server process [7]\nINFO     Uvicorn running on http://0.0.0.0:8080 (Press CTRL+C to quit)\nINFO     GET /health 200\nINFO     GET /api/leaves 200\n"
	if s != nil && s.crashed {
		text += "INFO     POST /api/leaves/approve 500\nTraceback (most recent call last):\n  File \"/app/app.py\", line 21, in approve\n    rate = float(os.environ[\"LEAVE_RATE\"])\n  File \"/usr/local/lib/python3.11/os.py\", line 679, in __getitem__\n    raise KeyError(key) from None\nKeyError: 'LEAVE_RATE'\nERROR    worker exited with code 1\n"
	}
	return webservice.LogPage{Generation: v.Generation, Text: text, EOF: s == nil || !s.running}, nil
}

func (*runner) DeleteData(context.Context, webservice.Record) error { return nil }

func (r *runner) Capabilities(context.Context) (webservice.Capabilities, error) {
	caps := webservice.Capabilities{
		Profiles: []webservice.ProfileInfo{{Profile: "python-web", Version: "3.11", Run: true}, {Profile: "node-web", Version: "22", Run: true}},
		Features: []string{webservice.FeatureSecretsFile, webservice.FeatureRestartLoop, webservice.FeatureDataBackup},
	}
	if r.egress {
		caps.Features = append(caps.Features, webservice.FeatureLoopbackNetwork, webservice.FeatureEgress)
		caps.WebsitePool = "10.213.0.0/16"
	}
	return caps, nil
}

// crash has a service, or every one, fall over.
func (r *runner) crash(w http.ResponseWriter, req *http.Request) {
	if req.Method != http.MethodPost {
		http.Error(w, "POST it", http.StatusMethodNotAllowed)
		return
	}
	only := req.URL.Query().Get("service")
	r.mu.Lock()
	n := 0
	for id, s := range r.services {
		if s.running && (only == "" || only == id) {
			s.running, s.crashed = false, true
			n++
		}
	}
	r.mu.Unlock()
	fmt.Fprintf(w, "%d fell over\n", n)
}

// gateway answers the management requests of pogo's gateway client
// (internal/webgateway/admin.go) for services that are never reached.
func gateway(w http.ResponseWriter, req *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	var request struct {
		Action string            `json:"action"`
		Record webservice.Record `json:"record"`
	}
	answer := func(result any, err *webservice.Error) {
		out := map[string]any{}
		if err != nil {
			out["error"] = err
		} else if result != nil {
			out["result"] = result
		}
		_ = json.NewEncoder(w).Encode(out)
	}
	if req.Method != http.MethodPost || req.URL.Path != "/control" || json.NewDecoder(req.Body).Decode(&request) != nil {
		answer(nil, &webservice.Error{Code: "INVALID_REQUEST", Message: "invalid control request"})
		return
	}
	r := request.Record
	switch request.Action {
	case "probe":
		answer(webservice.Health{Generation: r.Generation, CheckedAt: time.Now().UTC(), RelativePath: "/health", UpstreamStatus: 200, GatewayStatus: 200, Result: "passed"}, nil)
	case "open":
		answer(webservice.Grant{ServiceID: r.ServiceID, Generation: r.Generation, GrantID: "fake-grant", PreviewURL: "http://127.0.0.1:9/fake-preview/", ExpiresAt: time.Now().Add(30 * time.Minute), LeaseExpiresAt: r.LeaseExpiresAt}, nil)
	case "capabilities":
		answer(webservice.GatewayCapabilities{WebsitePool: "10.213.0.0/16", DropsWebsitePeers: true}, nil)
	default:
		answer(nil, nil)
	}
}

func main() {
	listen := flag.String("runner", "127.0.0.1:6246", "where the runner listens")
	tokenFile := flag.String("token-file", "", "a file that holds the runner's token, at least 32 characters")
	socket := flag.String("gateway", "", "the absolute path of the gateway's management socket")
	egress := flag.Bool("egress", false, "say that there is an egress gateway, and the loopback layout it needs")
	flag.Parse()
	raw, err := os.ReadFile(*tokenFile)
	token := strings.TrimSpace(string(raw))
	if err != nil || len(token) < 32 || !strings.HasPrefix(*socket, "/") {
		log.Fatal("fakeplatform needs -token-file with a token of 32 characters or more, and an absolute -gateway socket path")
	}
	if err = os.Remove(*socket); err != nil && !errors.Is(err, os.ErrNotExist) {
		log.Fatal(err)
	}
	unix, err := net.Listen("unix", *socket)
	if err != nil {
		log.Fatal(err)
	}
	_ = os.Chmod(*socket, 0o600)
	go func() { log.Fatal(http.Serve(unix, http.HandlerFunc(gateway))) }()
	r := &runner{services: map[string]*service{}, backups: map[string][]webservice.DataBackup{}, egress: *egress}
	mux := http.NewServeMux()
	mux.HandleFunc("/fake/crash", r.crash)
	mux.Handle("/", webservice.NewRunnerRPCHandler(r, token))
	log.Printf("fakeplatform: runner on %s, gateway on %s", *listen, *socket)
	log.Fatal(http.ListenAndServe(*listen, mux))
}
