//go:build dockerit

package webservice

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

const seamKeeper = `import http.server, os
class H(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        try:
            if self.path.startswith("/set/"):
                with open("/data/new", "w") as f:
                    f.write(self.path[5:])
                os.rename("/data/new", "/data/value")
            answer = open("/data/value").read()
        except OSError as error:
            answer = "none: " + type(error).__name__
        self.send_response(200); self.end_headers()
        self.wfile.write(answer.encode())
    def log_message(self, *a): pass
http.server.HTTPServer(("0.0.0.0", int(os.environ["PORT"])), H).serve_forever()
`

// A standing service's data, backed up, put back, taken out and sent in, through
// the host, its client and the runner, on a real Docker.
func TestDockerITSeamData(t *testing.T) {
	d := &itBuilds{dockerIT: newDockerIT(t)}
	d.goImage = itImageID(t, "golang:1.26-bookworm")
	r := d.newRunner(t, nil)
	client, _, _ := buildRPC(t, r)
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	gate := seamGateway{&capabilityGateway{memoryGateway: &memoryGateway{routes: map[string]Record{}}, caps: GatewayCapabilities{WebsitePool: itPool, DropsWebsitePeers: true}}}
	m, err := NewManager(Options{Root: filepath.Join(base, "private"), Installation: itPrefix, Runner: client, Gateway: gate, PollInterval: 100 * time.Millisecond, HealthInterval: time.Second, StartTimeout: 20 * time.Second, ArtifactInterval: time.Second, ReconcileInterval: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Close() })
	ctx := context.Background()
	if err := m.Preflight(ctx); err != nil {
		t.Fatal(err)
	}
	if !m.Capabilities().Has(FeatureDataBackup) {
		t.Fatalf("%s", mustJSON(t, m.Capabilities()))
	}
	s := Scope{Owner: "owner-it", Session: "session-seam", Workspace: filepath.Join(base, "workspace")}
	unit := unitScope(s, "wu_keeper")
	bare := Scope{Owner: s.Owner, Unit: "wu_keeper"}
	if err := os.MkdirAll(filepath.Join(s.Workspace, "app"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(s.Workspace, "app", "server.py"), []byte(seamKeeper), 0644); err != nil {
		t.Fatal(err)
	}
	run, err := m.Deploy(ctx, unit, DeployOrder{OperationID: "one", Spec: Spec{Name: "keeper", ProjectRoot: "app", Profile: "python-web", Version: "3.11", StartArgv: []string{"python3", "server.py"}, HealthPath: "/"}})
	if err != nil {
		t.Fatal(err)
	}
	id := run.ServiceID
	until := func(what string, done func() bool) {
		t.Helper()
		for deadline := time.Now().Add(2 * time.Minute); !done(); time.Sleep(50 * time.Millisecond) {
			if time.Now().After(deadline) {
				record, _ := m.current(id)
				t.Fatalf("not %s: %s", what, mustJSON(t, record))
			}
		}
	}
	until("deployed", func() bool { run, err = m.BuildRun(bare, run.ID); return err != nil || run.Over() })
	if err != nil || run.State != RunSucceeded {
		t.Fatalf("%v %s", err, mustJSON(t, run))
	}
	ask := func(path string) string {
		record, _ := m.current(id)
		if record.Instance.Upstream == "" {
			return "(nothing runs)"
		}
		_, body := gatewayGet("http://" + record.Instance.Upstream + path)
		return body
	}
	if got := ask("/set/one"); got != "one" {
		t.Fatal(got)
	}
	restore := func(operation, backup string) DataRestore {
		t.Helper()
		began := time.Now()
		if _, err := m.RestoreData(ctx, bare, RestoreOrder{OperationID: operation, ServiceID: id, BackupID: backup}); err != nil {
			t.Fatal(err)
		}
		var last DataRestore
		until("restored", func() bool {
			var err error
			last, _, err = m.LastDataRestore(ctx, bare, id)
			return err != nil || last.State != RestoreRunning
		})
		t.Logf("%s in %s: %s", operation, time.Since(began).Round(10*time.Millisecond), mustJSON(t, last))
		return last
	}
	began := time.Now()
	first, err := m.BackupData(ctx, bare, id, "first")
	if err != nil || first.Files != 1 || first.Bytes != 3 {
		t.Fatalf("%v %s", err, mustJSON(t, first))
	}
	t.Logf("backed up in %s: %s", time.Since(began).Round(10*time.Millisecond), mustJSON(t, first))
	if again, err := m.BackupData(ctx, bare, id, "first"); err != nil || mustJSON(t, again) != mustJSON(t, first) {
		t.Errorf("%v %s", err, mustJSON(t, again))
	}
	if got := ask("/set/two"); got != "two" {
		t.Fatal(got)
	}
	done := restore("back", first.ID)
	if done.State != RestoreSucceeded || !done.Replaced || !done.Started || !done.Kept || ask("/") != "one" {
		t.Errorf("%s: %q", mustJSON(t, done), ask("/"))
	}
	if list, err := m.DataBackups(ctx, bare, id); err != nil || len(list) != 2 {
		t.Errorf("%v %s", err, mustJSON(t, list))
	}
	// What it had before that is there too.
	forth := restore("forth", done.PreviousID)
	if forth.State != RestoreSucceeded || ask("/") != "two" {
		t.Errorf("%s: %q", mustJSON(t, forth), ask("/"))
	}
	// Taken out, and sent in to be put back.
	content, err := m.ReadDataBackup(ctx, bare, id, first.ID)
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(content)
	if closing := content.Close(); err != nil || closing != nil {
		t.Fatal(err, closing)
	}
	sent, err := m.ReceiveDataBackup(ctx, bare, id, "sent", bytes.NewReader(data))
	if err != nil || sent.Digest != first.Digest {
		t.Fatalf("%v %s", err, mustJSON(t, sent))
	}
	_, err = m.ReceiveDataBackup(ctx, bare, id, "bad", bytes.NewReader(entriesTar(t, tarFile("value", "x"), tarKind("link", '2'))))
	var typed *Error
	if !errors.As(err, &typed) || typed.Code != CodeBackupInvalid || typed.Details["path"] != "link" {
		t.Errorf("%v %+v", err, typed)
	}
	if done := restore("sent-back", sent.ID); done.State != RestoreSucceeded || ask("/") != "one" {
		t.Errorf("%s: %q", mustJSON(t, done), ask("/"))
	}
	list, err := m.DataBackups(ctx, bare, id)
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range list {
		if err := m.DeleteDataBackup(ctx, bare, id, b.ID); err != nil {
			t.Error(err)
		}
	}
	if volumes := itVolumes(t); len(volumes) > 0 {
		t.Errorf("%q", volumes)
	}
	if _, err := m.BackupData(ctx, bare, id, "last"); err != nil {
		t.Error(err)
	}
	if err := m.DeleteService(ctx, bare, id); err != nil {
		t.Fatal(err)
	}
	until("deleted", func() bool { return len(itVolumes(t)) == 0 })
	names := strings.Fields(dockerDo(t, "volume", "ls", "--format", "{{.Name}}", "--filter", "name="+itPrefix))
	if slices.ContainsFunc(names, func(name string) bool { return strings.HasSuffix(name, "-data") }) {
		t.Errorf("%q", names)
	}
}
