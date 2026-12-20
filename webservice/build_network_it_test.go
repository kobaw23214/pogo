//go:build dockerit

package webservice

import (
	"bytes"
	"context"
	"encoding/json"
	"net/netip"
	"strings"
	"testing"
	"time"
)

// itProxy stands where the dependency proxy does: what it gives to builds is on
// every address it has, what manages it only on that of its own network.
const itProxy = `
import http.server, socket, threading
class Answer(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        body = (self.server.said + ' to ' + self.client_address[0] + '\\n').encode()
        self.send_response(200)
        self.send_header('Content-Length', str(len(body)))
        self.end_headers()
        self.wfile.write(body)
    def log_message(self, *args):
        pass
def serve(address, said):
    server = http.server.ThreadingHTTPServer(address, Answer)
    server.said = said
    threading.Thread(target=server.serve_forever).start()
serve((socket.gethostbyname(socket.gethostname()), 9000), 'management')
serve(('0.0.0.0', 8080), 'dependencies')
`

const itListener = `package main

import (
	"fmt"
	"net/http"
)

func main() {
	fmt.Println("listening")
	panic(http.ListenAndServe(":7000", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprintln(w, "another build") })))
}
`

// A build that has the proxy has nothing else.
// itBuildNetworks are the networks of builds of this run: other runs, and other
// installations, may have theirs.
func itBuildNetworks(t *testing.T) string {
	t.Helper()
	var ours []string
	for _, name := range strings.Fields(dockerDo(t, "network", "ls", "--format", "{{.Name}}", "--filter", "label="+roleLabel+"="+roleBuildNetwork, "--filter", "label=pogo.web.installation="+itPrefix)) {
		if strings.HasPrefix(name, itPrefix+"-") {
			ours = append(ours, name)
		}
	}
	return strings.Join(ours, "\n")
}

func (d *itBuilds) testDependencyProxy(t *testing.T) {
	proxy, edge := itPrefix+"-deps", itPrefix+"-deps-edge"
	dockerDo(t, "network", "create", edge)
	dockerDo(t, "run", "-d", "--name", proxy, "--network", "name="+edge+",gw-priority=100", "--read-only", "--cap-drop", "ALL", "--user", "1000:1000", "--entrypoint", "/usr/bin/python3", d.image, "-I", "-c", itProxy)
	t.Cleanup(func() { dockerDo(t, "rm", "-f", proxy); dockerDo(t, "network", "rm", edge) })
	pool := netip.MustParsePrefix(itNet + ".64.0/28") // two networks
	options := func(o *DockerRunnerOptions) { o.DependencyProxy, o.BuildPool = proxy, pool.String() }
	r := d.newRunner(t, options)
	ctx := context.Background()
	networks := func() string { return itBuildNetworks(t) }
	// Another build, which has something to reach.
	listening := []tarEntry{tarFile("go.mod", "module listening\n\ngo 1.26\n"), tarFile("main.go", itListener)}
	other := d.request(listening, func(q *BuildRequest) { q.ServiceID = "other" }, "go", "run", ".")
	itSend(t, r, other, listening)
	for deadline := time.Now().Add(2 * time.Minute); !strings.Contains(itLog(t, r, other.BuildID, 0), "listening"); time.Sleep(100 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal(itLog(t, r, other.BuildID, 0))
		}
	}
	step := r.buildName(other.BuildID) + "-s0"
	if got := dockerDo(t, "inspect", "-f", "{{.HostConfig.NetworkMode}}", step); got != r.buildName(other.BuildID)+"-net" {
		t.Errorf("a step is on %s", got)
	}
	others, _ := netip.ParseAddr(addressOn(t, step, r.buildName(other.BuildID)+"-net"))
	if !pool.Contains(others) || others.As4()[3]%8 != 2 {
		t.Errorf("a step is at %s", others)
	}

	targets := []map[string]string{
		{"name": "proxy", "kind": "tcp", "addr": dependencyHost + ":8080"}, {"name": "its management", "kind": "tcp", "addr": dependencyHost + ":9000"}, {"name": "its name", "kind": "dns", "addr": dependencyHost},
		{"name": "its other side", "kind": "tcp", "addr": addressOn(t, proxy, edge) + ":8080"}, {"name": "its management there", "kind": "tcp", "addr": addressOn(t, proxy, edge) + ":9000"},
		{"name": "its container", "kind": "dns", "addr": proxy}, // a name of the network as well
		{"name": "gateway", "kind": "tcp", "addr": addressOn(t, itGate, itEdge) + ":19770"}, {"name": "gateway's name", "kind": "dns", "addr": itGate},
		{"name": "outside", "kind": "tcp", "addr": "1.1.1.1:53"}, {"name": "outside udp", "kind": "udp", "addr": "1.1.1.1:53"}, {"name": "dns", "kind": "dns", "addr": "example.com"}, {"name": "metadata", "kind": "tcp", "addr": "169.254.169.254:80"},
		{"name": "host", "kind": "tcp", "addr": "192.168.65.254:22"}, {"name": "host's bridge", "kind": "tcp", "addr": "172.17.0.1:22"}, {"name": "host's name", "kind": "tcp", "addr": "host.docker.internal:22"},
		{"name": "docker", "kind": "unix", "addr": "/var/run/docker.sock"}, {"name": "raw", "kind": "icmp"},
	}
	for i, address := 0, pool.Addr(); pool.Contains(address); i, address = i+1, address.Next() {
		for _, port := range []string{"22", "7000", "8080", "9000", "19770"} {
			targets = append(targets, map[string]string{"name": address.String() + ":" + port, "kind": "tcp", "addr": address.String() + ":" + port})
		}
	}
	files := itTree(t, itProbe, tarFile("targets.json", mustJSON(t, map[string]any{"targets": targets})))
	req := d.request(files, func(q *BuildRequest) {
		q.Artifact = &ArtifactSpec{Include: []string{"go.mod"}}
		q.Limits.Seconds = 300
		q.Steps = append(q.Steps, BuildStep{Toolchain: "go", Argv: []string{"sh", "-c", "cat /etc/resolv.conf; ip route 2>/dev/null; cat /proc/net/route"}})
	}, "go", "run", ".", "net", "targets.json")
	build := d.build(t, r, req, files)
	if build.State != BuildSucceeded {
		t.Fatal(itLog(t, r, req.BuildID, 0))
	}
	var report struct {
		Loopback struct{ Result string }
		Targets  []struct{ Name, Result, Detail string }
	}
	_, line, _ := strings.Cut(itLog(t, r, req.BuildID, 0), "ACCEPT-NET ")
	if err := json.NewDecoder(strings.NewReader(line)).Decode(&report); err != nil {
		t.Fatalf("%v: %.300s", err, line)
	}
	if len(report.Targets) != len(targets) || report.Loopback.Result != "answered" {
		t.Fatalf("%d of %d, %s", len(report.Targets), len(targets), report.Loopback.Result)
	}
	answered := []string{}
	for _, target := range report.Targets {
		switch target.Result {
		case "answered", "silent", "closed", "resolved", "connected", "no-answer":
			answered = append(answered, target.Name)
			t.Logf("%+v", target)
		}
	}
	// The proxy by its name, by its container's, which this network has too, and by
	// its one address on it; and that only where it gives to builds.
	ours := []string{}
	for _, name := range answered {
		if address, err := netip.ParseAddrPort(name); err != nil || address.Port() != 8080 || !pool.Contains(address.Addr()) || netip.PrefixFrom(address.Addr(), 29).Masked() == netip.PrefixFrom(others, 29).Masked() {
			ours = append(ours, name)
		}
	}
	if strings.Join(ours, ", ") != "proxy, its name, its container" || len(answered) != 4 {
		t.Errorf("reached %v", answered)
	}
	t.Log(itLog(t, r, req.BuildID, 1))
	if got := networks(); got != r.buildName(other.BuildID)+"-net" {
		t.Errorf("networks %q", got)
	}

	// A build that is cancelled takes its network with it.
	if build, err := r.CancelBuild(ctx, other.BuildID); err != nil || build.State != BuildCancelled {
		t.Fatalf("%s %v", mustJSON(t, build), err)
	}
	if got := networks(); got != "" {
		t.Errorf("networks %q", got)
	}
	if got := dockerDo(t, "inspect", "-f", "{{range $name, $_ := .NetworkSettings.Networks}}{{$name}} {{end}}", proxy); strings.TrimSpace(got) != edge {
		t.Errorf("the proxy is on %s", got)
	}
	// The next runner takes away what one that was killed leaves.
	again := d.request(listening, func(q *BuildRequest) { q.ServiceID = "again" }, "go", "run", ".")
	itSend(t, r, again, listening)
	for deadline := time.Now().Add(2 * time.Minute); !strings.Contains(itLog(t, r, again.BuildID, 0), "listening"); time.Sleep(100 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal(itLog(t, r, again.BuildID, 0))
		}
	}
	later := d.newRunner(t, options)
	if err := later.ReconcileBuilds(ctx); err != nil {
		t.Fatal(err)
	}
	if got := networks(); got != "" {
		t.Errorf("networks %q", got)
	}
	itWait(t, r, again.BuildID)
	// Without the proxy, or with a name that nobody has, it is nobody's fault but
	// the site's.
	dockerDo(t, "stop", "-t", "0", proxy)
	gone := d.request(listening, func(q *BuildRequest) { q.ServiceID = "gone" }, "go", "version")
	if failure := itFailed(t, d.build(t, later, gone, listening), BuildFailed, "RUNNER_UNAVAILABLE"); !failure.Retryable || !strings.Contains(failure.Message, "dependency proxy") {
		t.Errorf("%+v", failure)
	}
	if got := networks(); got != "" {
		t.Errorf("networks %q", got)
	}
	// What needs no network does not need the proxy.
	plain := d.request(listening, func(q *BuildRequest) {
		q.ServiceID, q.Steps, q.Artifact = "plain", nil, &ArtifactSpec{Include: []string{"."}}
	}, "x")
	if _, err := later.CreateBuild(ctx, plain); err != nil {
		t.Fatal(err)
	}
	if _, err := later.PutBuildSource(ctx, plain.BuildID, bytes.NewReader(entriesTar(t, listening...))); err != nil {
		t.Fatal(err)
	}
	if build := itWait(t, later, plain.BuildID); build.State != BuildSucceeded {
		t.Errorf("%s", mustJSON(t, build))
	}
}
