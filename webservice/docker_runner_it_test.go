//go:build dockerit

// Tests against a real Docker engine. They are not part of the ordinary run:
//
//	go test -tags dockerit ./webservice/ -run TestDockerIT -count=1 -timeout 30m -v
//
// Everything they create is named claude-runner-it…, and is removed before and
// after. Two runs at the same time need names and addresses of their own, set
// with POGO_IT_PREFIX, which has to begin with "claude-" and must not begin with
// the other run's, and POGO_IT_NET, the first two numbers of their addresses.
// They use images that are already there and no network: the Python
// runtime image (POGO_IT_PYTHON_IMAGE), and, for the Java part, which is skipped
// without them, a JRE image (POGO_IT_JRE_IMAGE) and an image with a Java
// compiler (POGO_IT_JDK_IMAGE).
package webservice

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

const (
	itPython = "pogo-web-python:rebuilt-20261112-arm64"
	itNode   = "pogo-web-node:rebuilt-20261112-arm64"
)

var (
	itPrefix = itName("POGO_IT_PREFIX", "claude-runner-it", `^claude-[a-z0-9-]*[a-z0-9]$`)
	itNet    = itName("POGO_IT_NET", "10.221", `^10\.(2[0-4][0-9]|25[0-5])$`)
	itPool   = itNet + ".0.0/24"
	itEdge   = itPrefix + "-edge"
	itGate   = itPrefix + "-gateway"
)

// itName is a name that everything is removed by, so it has to be one that only
// tests have.
func itName(variable, fallback, form string) string {
	name := itEnv(variable, fallback)
	if !regexp.MustCompile(form).MatchString(name) {
		panic(variable + " must be of the form " + form)
	}
	return name
}

func itEnv(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}

type dockerIT struct {
	image   string // pinned ID of the Python runtime image
	gateway string // the stand-in's
	socket  string
	state   string
	service int
}

func dockerTry(args ...string) (string, error) {
	var stdout, stderr bytes.Buffer
	command := exec.Command("docker", args...)
	command.Stdout, command.Stderr = &stdout, &stderr
	err := command.Run()
	if err != nil {
		err = fmt.Errorf("docker %s: %v: %s", strings.Join(args[:min(4, len(args))], " "), err, strings.TrimSpace(stderr.String()))
	}
	return strings.TrimSpace(stdout.String()), err
}

func dockerDo(t *testing.T, args ...string) string {
	t.Helper()
	out, err := dockerTry(args...)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func itCleanup() {
	remove := func(list []string, command ...string) {
		out, _ := dockerTry(list...)
		for _, name := range strings.Fields(out) {
			if strings.HasPrefix(name, itPrefix) {
				_, _ = dockerTry(append(command, name)...)
			}
		}
	}
	remove([]string{"ps", "-a", "--format", "{{.Names}}", "--filter", "name=" + itPrefix}, "rm", "-f")
	remove([]string{"network", "ls", "--format", "{{.Name}}", "--filter", "name=" + itPrefix}, "network", "rm")
	remove([]string{"volume", "ls", "--format", "{{.Name}}", "--filter", "name=" + itPrefix}, "volume", "rm", "-f")
	remove([]string{"images", "--format", "{{.Repository}}:{{.Tag}}", itPrefix + "*"}, "rmi", "-f")
}

func itSocket(t *testing.T) string {
	t.Helper()
	host := os.Getenv("DOCKER_HOST")
	if host == "" {
		host, _ = dockerTry("context", "inspect", "-f", "{{.Endpoints.docker.Host}}")
	}
	if socket, ok := strings.CutPrefix(host, "unix://"); ok {
		return socket
	}
	return "/var/run/docker.sock"
}

func itImageID(t *testing.T, reference string) string {
	t.Helper()
	return dockerDo(t, "image", "inspect", "-f", "{{.Id}}", reference)
}

// itGateway stands where pogo-web-gateway does. It listens on every interface
// and, told a website pool, closes what comes from it without reading it, which
// is what the gateway does in the new layout; the main site is behind it.
const itGateway = `
import ipaddress, socket, sys, threading
POOL = ipaddress.ip_network(sys.argv[2] if sys.argv[1:2] == ['-website-pool'] else '0.0.0.0/32')
server = socket.socket()
server.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
server.bind(('0.0.0.0', 19770))
server.listen(64)
def serve(conn, peer):
    with conn:
        if ipaddress.ip_address(peer[0]) in POOL:
            return
        try:
            conn.settimeout(3)
            conn.recv(4096)
            conn.sendall(b'HTTP/1.1 200 OK\r\nContent-Length: 13\r\nConnection: close\r\n\r\nmain-site-ok\n')
        except OSError:
            pass
while True:
    threading.Thread(target=serve, args=server.accept(), daemon=True).start()
`

// The Python interpreter and its script stand for the gateway's program, so that
// what follows them is where the gateway's own options are.
func (d *dockerIT) startGateway(t *testing.T, options ...string) {
	t.Helper()
	args := []string{"run", "-d", "--name", itGate, "--network", "name=" + itEdge + ",gw-priority=100", "--read-only", "--cap-drop", "ALL", "--user", "1000:1000",
		"--entrypoint", "/gateway", d.gateway}
	if _, err := dockerTry(append(args, options...)...); err != nil && strings.Contains(err.Error(), "gw-priority") {
		// A docker program from before 28 knows no gateway priority; on its
		// engine the edge is the stand-in's only network anyway.
		args[5] = "name=" + itEdge
		dockerDo(t, append(args, options...)...)
	} else if err != nil {
		t.Fatal(err)
	}
}

func (d *dockerIT) replaceGateway(t *testing.T, options ...string) {
	t.Helper()
	dockerDo(t, "rm", "-f", itGate)
	d.startGateway(t, options...)
}

// gatewayImage has the stand-in as one program, whose arguments are its options.
func (d *dockerIT) gatewayImage(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "gateway"), []byte("#!/usr/bin/python3 -I\n"+itGateway), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "Dockerfile"), []byte("FROM "+itEnv("POGO_IT_PYTHON_IMAGE", itPython)+"\nCOPY --chmod=0755 gateway /gateway\n"), 0644); err != nil {
		t.Fatal(err)
	}
	dockerDo(t, "build", "-q", "--network", "none", "-t", itPrefix+"-gateway:test", dir)
	return itPrefix + "-gateway:test"
}

func newDockerIT(t *testing.T) *dockerIT {
	t.Helper()
	if _, err := dockerTry("version"); err != nil {
		t.Skip("Docker is not available")
	}
	itCleanup()
	t.Cleanup(itCleanup)
	d := &dockerIT{socket: itSocket(t), state: t.TempDir()}
	d.image = itImageID(t, itEnv("POGO_IT_PYTHON_IMAGE", itPython))
	d.gateway = d.gatewayImage(t)
	dockerDo(t, "network", "create", itEdge)
	d.startGateway(t, "-website-pool", itPool)
	return d
}

func (d *dockerIT) pythonEntry() string {
	return `{"profile":"python-web","version":"3.11","run_image":"` + d.image + `","supervisor_python":"/usr/bin/python3","run_commands":["python3","python"]}`
}

func (d *dockerIT) goEntry() string {
	return `{"profile":"go-web","version":"1.26","run_image":"` + d.image + `","supervisor_python":"/usr/bin/python3","run_commands":["{{ARTIFACT}}","./app"],"default_start":["{{ARTIFACT}}"]}`
}

func (d *dockerIT) runner(t *testing.T, change func(*DockerRunnerOptions), entries ...string) *DockerRunner {
	t.Helper()
	options := DockerRunnerOptions{SocketPath: d.socket, Image: d.image, PythonPath: "/usr/bin/python3", GatewayContainer: itGate, Prefix: itPrefix, Installation: itPrefix, StateDir: d.state, WebsitePool: itPool}
	if len(entries) > 0 {
		options.ProfilesFile = writeRegistry(t, registryFile(entries...))
	}
	if change != nil {
		change(&options)
	}
	r, err := NewDockerRunner(options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	return r
}

// itSite is a website that does what a test asks of it.
const itSite = `
import errno, http.server, json, os, signal, socket, ssl, subprocess, sys, threading, time, urllib.parse
def tls(target):
    address, _, name = target.partition('@')
    host, _, port = address.rpartition(':')
    context = ssl.SSLContext(ssl.PROTOCOL_TLS_CLIENT)
    context.check_hostname = False
    context.verify_mode = ssl.CERT_NONE
    try:
        with socket.create_connection((host, int(port)), timeout=5) as s:
            with context.wrap_socket(s, server_hostname=name or None) as t:
                return 'handshake ' + t.version()
    except OSError as error:
        return 'error: ' + (error.strerror or type(error).__name__)
def tcp(target):
    host, _, port = target.rpartition(':')
    connected = False
    try:
        with socket.create_connection((host, int(port)), timeout=3) as s:
            connected = True
            s.sendall(b'GET /health HTTP/1.0\r\nHost: probe\r\n\r\n')
            data = s.recv(256)
            return 'answered ' + data.split(b'\r\n')[0].decode() if data else 'closed without an answer'
    except OSError as error:
        return ('closed without an answer: ' if connected else 'error: ') + (error.strerror or type(error).__name__)
def udp(target):
    host, _, port = target.rpartition(':')
    try:
        with socket.socket(socket.AF_INET, socket.SOCK_DGRAM) as s:
            s.sendto(b'x', (host, int(port)))
            return 'sent'
    except OSError as error:
        return 'error: ' + (error.strerror or type(error).__name__)
def attempt(action):
    try:
        return str(action())
    except OSError as error:
        return 'error: ' + (error.strerror or type(error).__name__)
def processes():
    found = []
    for name in os.listdir('/proc'):
        if name.isdecimal():
            try:
                status = open('/proc/' + name + '/status').read()
                found.append([int(name), status.split('Uid:')[1].split()[0], open('/proc/' + name + '/cmdline').read().replace('\0', ' ')[:60]])
            except (OSError, IndexError):
                pass
    return found
def vsock():
    with socket.socket(socket.AF_VSOCK, socket.SOCK_STREAM) as s:
        s.settimeout(3)
        s.connect((2, 22))
        return 'connected'
held = []
class Handler(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        url = urllib.parse.urlsplit(self.path)
        q = {k: v[0] for k, v in urllib.parse.parse_qs(url.query, keep_blank_values=True).items()}
        result = {}
        if url.path == '/probe':
            for kind, action in (('tcp', tcp), ('udp', udp), ('tls', tls)):
                for target in filter(None, q.get(kind, '').split(',')):
                    result[kind + ' ' + target] = action(target)
            for name in filter(None, q.get('dns', '').split(',')):
                result['dns ' + name] = attempt(lambda: socket.getaddrinfo(name, 80)[0][4][0])
            result['interfaces'] = attempt(lambda: ' '.join(name for _, name in socket.if_nameindex()))
            result['vsock'] = attempt(vsock)
            result['ipv6'] = attempt(lambda: open('/proc/net/if_inet6').read().strip() or 'none')
        elif url.path == '/env':
            result = dict(os.environ)
        elif url.path == '/read':
            result = attempt(lambda: open(q['path']).read(200))
        elif url.path == '/write':
            result = attempt(lambda: open(q['path'], 'w').write('x'))
        elif url.path == '/pid':
            result = os.getpid()
        elif url.path == '/ids':
            result = [os.getuid(), os.geteuid(), os.getgid(), os.getgroups()]
        elif url.path == '/processes':
            result = processes()
        elif url.path == '/log':
            print(q['text'], flush=True)
        elif url.path == '/orphan':
            # Outlives this process, in a session of its own.
            result = subprocess.Popen([sys.executable, '-c', 'import time; time.sleep(600)'], start_new_session=True).pid
        elif url.path == '/busy':
            end = time.monotonic() + float(q['seconds'])
            while time.monotonic() < end:
                pass
        elif url.path == '/exit':
            os._exit(int(q['code']))
        elif url.path == '/kill':
            os.kill(os.getpid(), signal.SIGKILL)
        elif url.path == '/oom':
            while True:
                held.append(bytearray(8 << 20))
        body = json.dumps(result).encode()
        self.send_response(200)
        self.send_header('Content-Length', str(len(body)))
        self.end_headers()
        self.wfile.write(body)
    def log_message(self, *args):
        pass
print('site up', flush=True)
http.server.ThreadingHTTPServer((os.environ['HOST'], int(os.environ['PORT'])), Handler).serve_forever()
`

type itFile struct {
	name, content string
	mode          int64
}

func itArchive(t *testing.T, files ...itFile) []byte {
	t.Helper()
	var b bytes.Buffer
	w := tar.NewWriter(&b)
	for _, f := range files {
		if err := w.WriteHeader(&tar.Header{Name: f.name, Typeflag: tar.TypeReg, Mode: f.mode, Size: int64(len(f.content)), ModTime: time.Now().Truncate(time.Second)}); err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte(f.content))
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// itWebsite is one started generation.
type itWebsite struct {
	t    *testing.T
	r    *DockerRunner
	rec  Record
	name string
}

func (d *dockerIT) record(change func(*Record)) Record {
	d.service++
	rec := Record{
		ServiceID: fmt.Sprintf("service-%d", d.service), Owner: "owner-it", Session: "session-it", Installation: itPrefix, SpecDigest: "spec-it", Generation: 1, State: "preparing",
		LeaseExpiresAt: time.Now().Add(time.Hour),
		Spec:           Spec{Name: "app", Profile: "python-web", StartArgv: []string{"python3", "app.py"}},
		Runtime:        RuntimeConfig{InternalPort: 8080, CPUs: 1, MemoryMiB: 256},
	}
	if change != nil {
		change(&rec)
	}
	return rec
}

func (d *dockerIT) start(t *testing.T, r *DockerRunner, rec Record, secrets map[string]string, files ...itFile) *itWebsite {
	t.Helper()
	if len(files) == 0 {
		files = []itFile{{"app.py", itSite, 0644}}
	}
	return d.launch(t, r, Launch{Record: rec, Archive: itArchive(t, files...), Secrets: secrets})
}

// startRecord starts a generation whose record says what it runs.
func (d *dockerIT) startRecord(t *testing.T, r *DockerRunner, rec Record) *itWebsite {
	t.Helper()
	return d.launch(t, r, Launch{Record: rec})
}

func (d *dockerIT) launch(t *testing.T, r *DockerRunner, l Launch) *itWebsite {
	t.Helper()
	w, err := d.tryLaunch(t, r, l)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	return w
}

// tryLaunch is a start that may fail. What it leaves is removed all the same.
func (d *dockerIT) tryLaunch(t *testing.T, r *DockerRunner, l Launch) (*itWebsite, error) {
	t.Helper()
	rec := l.Record
	instance, err := r.Start(context.Background(), l)
	rec.Instance = instance
	name, _, _, _, _ := r.names(rec)
	w := &itWebsite{t: t, r: r, rec: rec, name: name}
	t.Cleanup(func() {
		if t.Failed() {
			logs, _ := dockerTry("logs", "--tail", "30", name)
			state, _ := dockerTry("inspect", "-f", "{{json .State}} restarts={{.RestartCount}}", name)
			t.Logf("%s\n%s", state, logs)
		}
		if err := r.Stop(context.Background(), rec); err != nil {
			t.Errorf("stop: %v", err)
		}
		if err := r.DeleteData(context.Background(), rec); err != nil {
			t.Errorf("delete data: %v", err)
		}
	})
	return w, err
}

func gatewayGet(target string) (int, string) {
	const code = `
import sys, urllib.request
try:
    r = urllib.request.build_opener(urllib.request.ProxyHandler({})).open(sys.argv[1], timeout=40)
    sys.stdout.write(str(r.status) + '\n' + r.read().decode('utf-8', 'replace'))
except Exception as e:
    sys.stdout.write('0\n' + type(e).__name__ + ': ' + str(e))
`
	out, err := dockerTry("exec", itGate, "/usr/bin/python3", "-I", "-c", code, target)
	if err != nil {
		return 0, err.Error()
	}
	status, body, _ := strings.Cut(out, "\n")
	n, _ := strconv.Atoi(status)
	return n, body
}

// get asks the website through the place where the gateway stands.
func (w *itWebsite) get(path string) (int, string) {
	return gatewayGet("http://" + w.rec.Instance.Upstream + path)
}

func (w *itWebsite) ready() {
	w.t.Helper()
	w.until("ready", 60*time.Second, func() bool { status, _ := w.get("/health"); return status == 200 })
}

func (w *itWebsite) until(what string, limit time.Duration, done func() bool) {
	w.t.Helper()
	deadline := time.Now().Add(limit)
	for !done() {
		if time.Now().After(deadline) {
			status, err := w.r.Inspect(context.Background(), w.rec)
			w.t.Fatalf("not %s within %s: %s %v", what, limit, mustJSON(w.t, status), err)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

func (w *itWebsite) json(path string, out any) {
	w.t.Helper()
	status, body := w.get(path)
	if status != 200 {
		w.t.Fatalf("%s: %d %s", path, status, body)
	}
	if err := json.Unmarshal([]byte(body), out); err != nil {
		w.t.Fatalf("%s: %v in %s", path, err, body)
	}
}

func (w *itWebsite) probe(tcp, udp, dns []string) map[string]string {
	w.t.Helper()
	q := url.Values{"tcp": {strings.Join(tcp, ",")}, "udp": {strings.Join(udp, ",")}, "dns": {strings.Join(dns, ",")}}
	var result map[string]string
	w.json("/probe?"+q.Encode(), &result)
	return result
}

// probeTLS makes TLS handshakes, each to an address with a server name
// ("host:port@name"; no name after the @ says none).
func (w *itWebsite) probeTLS(targets ...string) map[string]string {
	w.t.Helper()
	var result map[string]string
	w.json("/probe?"+url.Values{"tls": {strings.Join(targets, ",")}}.Encode(), &result)
	return result
}

func (w *itWebsite) inspect() RuntimeStatus {
	w.t.Helper()
	status, err := w.r.Inspect(context.Background(), w.rec)
	if err != nil {
		w.t.Fatal(err)
	}
	return status
}

func addressOn(t *testing.T, container, network string) string {
	t.Helper()
	return dockerDo(t, "inspect", "-f", `{{(index .NetworkSettings.Networks "`+network+`").IPAddress}}`, container)
}

func (w *itWebsite) host() string {
	host, _, _ := net.SplitHostPort(w.rec.Instance.Upstream)
	return host
}

// hostAddresses are the ways a container may know of the machine under Docker.
var hostAddresses = []string{"192.168.65.254:22", "192.168.65.254:80", "192.168.65.1:22", "192.168.65.7:22", "172.17.0.1:22"}

func TestDockerIT(t *testing.T) {
	d := newDockerIT(t)
	t.Run("legacy website", d.testLegacy)
	t.Run("loopback layout", d.testLoopback)
	t.Run("pool exhausted", d.testPoolExhausted)
	t.Run("gateway recreated", d.testGatewayRecreated)
	t.Run("gateway without the rule", d.testGatewayWithoutTheRule)
	t.Run("secrets", d.testSecrets)
	t.Run("gives up", d.testGivesUp)
	t.Run("comes back", d.testComesBack)
	t.Run("ends without a restart policy", d.testEnds)
	t.Run("lease over", d.testLease)
	t.Run("usage and limits", d.testUsage)
	t.Run("go program", d.testGo)
	t.Run("java", d.testJava)
	t.Run("nothing left", func(t *testing.T) {
		for _, list := range [][]string{{"ps", "-a", "--format", "{{.Names}}"}, {"network", "ls", "--format", "{{.Name}}"}, {"volume", "ls", "--format", "{{.Name}}"}} {
			for _, name := range strings.Fields(dockerDo(t, list...)) {
				if strings.HasPrefix(name, itPrefix) && name != itEdge && name != itGate {
					t.Errorf("left behind: %s", name)
				}
			}
		}
	})
}

// A website that uses nothing new keeps its network, its supervisor and its
// filter.
func (d *dockerIT) testLegacy(t *testing.T) {
	r := d.runner(t, nil)
	w := d.start(t, r, d.record(nil), nil)
	w.ready()
	_, network, _, _, _ := r.names(w.rec)
	var info []struct {
		Internal bool
		Options  map[string]string
	}
	if err := json.Unmarshal([]byte(dockerDo(t, "network", "inspect", network)), &info); err != nil {
		t.Fatal(err)
	}
	if !info[0].Internal || info[0].Options[inhibitIPv4] != "" {
		t.Errorf("network %+v", info[0])
	}
	if dockerDo(t, "inspect", "-f", "{{index .Config.Entrypoint 3}}", w.name) != strings.TrimSpace(pythonSupervisor) {
		t.Error("another supervisor")
	}
	if got := dockerDo(t, "inspect", "-f", "{{.HostConfig.RestartPolicy.Name}} {{.HostConfig.PidsLimit}}", w.name); got != "no 128" {
		t.Errorf("restart policy and process limit: %s", got)
	}
	gateway := addressOn(t, itGate, network)
	result := w.probe([]string{"127.0.0.1:8080", w.host() + ":8080", gateway + ":19770"}, []string{"127.0.0.1:9", gateway + ":53"}, []string{"example.com"})
	t.Logf("%v", result)
	for what, got := range result {
		if what != "ipv6" && !strings.HasPrefix(got, "error: ") {
			t.Errorf("%s: %s", what, got)
		}
	}
	if result["tcp 127.0.0.1:8080"] != "error: Operation not permitted" {
		t.Errorf("the filter is gone: %s", result["tcp 127.0.0.1:8080"])
	}
	status := w.inspect()
	if got, want := mustJSON(t, RuntimeStatus{Running: status.Running, Exists: status.Exists, Instance: status.Instance, Storage: status.Storage}), mustJSON(t, status); got != want {
		t.Errorf("status has something new: %s", want)
	}
	w.rec.LeaseExpiresAt = time.Now().Add(2 * time.Hour)
	if err := r.Renew(context.Background(), w.rec); err != nil {
		t.Error(err)
	}
}

// The layout that stands in for the filter: a service reaches itself, and
// nothing else answers it.
func (d *dockerIT) testLoopback(t *testing.T) {
	r := d.runner(t, nil)
	loopback := func(rec *Record) { rec.Runtime.Network = NetworkLoopback }
	a := d.start(t, r, d.record(loopback), nil)
	b := d.start(t, r, d.record(loopback), nil)
	a.ready()
	b.ready()
	_, network, _, _, _ := r.names(a.rec)
	block, ok := r.pool.parseBlock(dockerDo(t, "network", "inspect", "-f", "{{range .IPAM.Config}}{{.Subnet}}{{end}}", network))
	if !ok || a.host() != block.website.String() {
		t.Fatalf("address %s in %v", a.host(), block)
	}
	gateway := addressOn(t, itGate, network)
	if !block.others.Contains(mustAddr(t, gateway)) {
		t.Errorf("the gateway took %s", gateway)
	}
	edge := addressOn(t, itGate, itEdge)
	tcp := []string{"127.0.0.1:8080", a.host() + ":8080", gateway + ":19770", edge + ":19770", b.host() + ":8080", block.gateway.String() + ":22", block.gateway.String() + ":19770", "1.1.1.1:53", "169.254.169.254:80"}
	tcp = append(tcp, hostAddresses...)
	result := a.probe(tcp, []string{"127.0.0.1:9", gateway + ":53", "1.1.1.1:53"}, []string{"example.com", "host.docker.internal", "gateway.docker.internal"})
	for _, what := range append(append([]string{}, tcp...), "udp 127.0.0.1:9", "udp "+gateway+":53", "udp 1.1.1.1:53", "dns example.com", "dns host.docker.internal", "dns gateway.docker.internal", "interfaces", "vsock", "ipv6") {
		if _, ok := result[what]; !ok {
			what = "tcp " + what
		}
		t.Logf("%-32s %s", what, result[what])
	}
	for _, target := range []string{"127.0.0.1:8080", a.host() + ":8080"} {
		if got := result["tcp "+target]; got != "answered HTTP/1.0 200 OK" {
			t.Errorf("a service cannot reach itself at %s: %s", target, got)
		}
	}
	if got := result["tcp "+gateway+":19770"]; !strings.HasPrefix(got, "closed without an answer") {
		t.Errorf("the gateway answered a website: %s", got)
	}
	for _, target := range tcp[3:] {
		if got := result["tcp "+target]; !strings.HasPrefix(got, "error: ") {
			t.Errorf("reached %s: %s", target, got)
		}
	}
	for _, what := range []string{"udp 1.1.1.1:53", "dns example.com", "dns host.docker.internal", "dns gateway.docker.internal", "vsock"} {
		if got := result[what]; !strings.HasPrefix(got, "error: ") {
			t.Errorf("%s: %s", what, got)
		}
	}
	// The kernel may add tunnels of its own that lead nowhere.
	if got := strings.Fields(result["interfaces"]); !slices.Contains(got, "lo") || !slices.Contains(got, "eth0") {
		t.Errorf("interfaces: %v", got)
	}
	if got := result["ipv6"]; strings.Contains(got, "eth0") {
		t.Errorf("IPv6 is on: %s", got)
	}
	// The stand-in does answer those it should.
	if status, body := gatewayGet("http://" + edge + ":19770/"); status != 200 || !strings.Contains(body, "main-site-ok") {
		t.Errorf("the main site: %d %s", status, body)
	}
	var ids []any
	a.json("/ids", &ids)
	if fmt.Sprint(ids) != "[1000 1000 1000 []]" {
		t.Errorf("identity %v", ids)
	}
	// The address survives its container being started again, in any order.
	dockerDo(t, "restart", "-t", "1", a.name, itGate)
	a.until("back", 30*time.Second, func() bool { status, _ := a.get("/health"); return status == 200 })
	if status := a.inspect(); status.Instance != a.rec.Instance {
		t.Errorf("instance changed: %+v", status.Instance)
	}
}

func (d *dockerIT) testPoolExhausted(t *testing.T) {
	pool := itNet + ".1.8/29"
	d.replaceGateway(t, "-website-pool", pool)
	t.Cleanup(func() { d.replaceGateway(t, "-website-pool", itPool) })
	r := d.runner(t, func(o *DockerRunnerOptions) { o.WebsitePool = pool })
	loopback := func(rec *Record) { rec.Runtime.Network = NetworkLoopback }
	d.start(t, r, d.record(loopback), nil).ready()
	rec := d.record(loopback)
	_, err := r.Start(context.Background(), Launch{Record: rec, Archive: itArchive(t, itFile{"app.py", itSite, 0644})})
	requireCode(t, err, "NETWORK_POOL_EXHAUSTED")
	t.Log(err)
	if err := r.Stop(context.Background(), rec); err != nil {
		t.Error(err)
	}
}

func (d *dockerIT) testGatewayRecreated(t *testing.T) {
	r := d.runner(t, nil)
	w := d.start(t, r, d.record(func(rec *Record) { rec.Runtime.Network = NetworkLoopback }), nil)
	w.ready()
	d.replaceGateway(t, "-website-pool", itPool)
	if status, _ := w.get("/health"); status == 200 {
		t.Fatal("fixture: the new gateway is already on the website's network")
	}
	w.inspect()
	w.until("reachable again", 10*time.Second, func() bool { status, _ := w.get("/health"); return status == 200 })
}

// A gateway that does not turn websites away, because it is an older one or was
// given another pool, is let on no network of the new layout: neither of a new
// service, nor, when it takes the place of the right one, of a running service.
func (d *dockerIT) testGatewayWithoutTheRule(t *testing.T) {
	var logged bytes.Buffer
	log.SetOutput(&logged)
	defer log.SetOutput(os.Stderr)
	t.Cleanup(func() { d.replaceGateway(t, "-website-pool", itPool) })
	r := d.runner(t, nil)
	loopback := func(rec *Record) { rec.Runtime.Network = NetworkLoopback }
	w := d.start(t, r, d.record(loopback), nil)
	w.ready()
	legacy := d.start(t, r, d.record(nil), nil)
	legacy.ready()
	_, network, _, _, _ := r.names(w.rec)
	onNetwork := func() bool {
		return strings.Contains(dockerDo(t, "inspect", "-f", "{{json .NetworkSettings.Networks}}", itGate), `"`+network+`"`)
	}
	for name, options := range map[string][]string{"an older gateway": {"-listen", "0.0.0.0:19770"}, "another pool": {"-website-pool", "10.222.0.0/24"}} {
		d.replaceGateway(t, options...)
		for range 3 {
			if status := w.inspect(); !status.Running || status.Instance != w.rec.Instance {
				t.Errorf("%s: %s", name, mustJSON(t, status))
			}
			if err := r.ReconcileOwned(context.Background()); err != nil {
				t.Errorf("%s: %v", name, err)
			}
		}
		if onNetwork() {
			t.Errorf("%s was attached", name)
		}
		if status, body := w.get("/health"); status == 200 {
			t.Errorf("%s reaches the service: %s", name, body)
		}
		// The old layout relies on its own filter, not on the gateway.
		legacy.until("reachable again", 10*time.Second, func() bool { status, _ := legacy.get("/health"); return status == 200 })
		rec := d.record(loopback)
		_, err := r.Start(context.Background(), Launch{Record: rec, Archive: itArchive(t, itFile{"app.py", itSite, 0644})})
		requireCode(t, err, "FEATURE_UNAVAILABLE")
		t.Log(err)
		container, net, work, _, _ := r.names(rec)
		for _, object := range [][]string{{"container", "inspect", container}, {"network", "inspect", net}, {"volume", "inspect", work}} {
			if out, err := dockerTry(object...); err == nil {
				t.Errorf("%s: a refused start left %s", name, out)
			}
		}
		if err := r.Stop(context.Background(), rec); err != nil {
			t.Error(err)
		}
	}
	if lines := strings.Count(logged.String(), "-website-pool "+itPool); lines != 2 {
		t.Errorf("%d lines for two gateways:\n%s", lines, logged.String())
	}
	d.replaceGateway(t, "-website-pool", itPool)
	w.inspect()
	w.until("reachable again", 10*time.Second, func() bool { status, _ := w.get("/health"); return status == 200 })
}

func (d *dockerIT) testSecrets(t *testing.T) {
	const value = `s3cr3t-Zugang-"<&>-密钥`
	r := d.runner(t, nil)
	rec := d.record(func(rec *Record) {
		rec.Spec.Secrets = []string{"API_TOKEN"}
		rec.Spec.Env = []EnvVar{{"APP_MODE", "demo"}, {"LD_PRELOAD", "/workspace/evil.so"}}
	})
	w := d.start(t, r, rec, map[string]string{"API_TOKEN": value})
	w.ready()
	var env map[string]string
	w.json("/env", &env)
	if env["API_TOKEN"] != value || env["APP_MODE"] != "demo" || env["LD_PRELOAD"] != "/workspace/evil.so" || env["PORT"] != "8080" {
		t.Errorf("the application's environment: %v", env)
	}
	_, network, work, control, data := r.names(rec)
	for name, text := range map[string]string{
		"container":   dockerDo(t, "inspect", w.name),
		"network":     dockerDo(t, "network", "inspect", network),
		"volumes":     dockerDo(t, "volume", "inspect", work, control, data),
		"exec's view": dockerDo(t, "exec", "-u", "0:0", w.name, "/usr/bin/python3", "-I", "-c", "import os; print(os.environ, open('/proc/1/environ').read(), open('/proc/1/cmdline').read())"),
		"runner":      stateFiles(t, r),
	} {
		if strings.Contains(text, "s3cr3t") || name != "runner" && strings.Contains(text, "evil.so") {
			t.Errorf("%s knows the secret or the service's environment", name)
		}
	}
	for path, want := range map[string]string{
		"/read?path=/run/pogo-control/secrets.json":  "error: Permission denied",
		"/write?path=/run/pogo-control/secrets.json": "error: Permission denied",
		"/write?path=/run/pogo-control/config.json":  "error: Permission denied",
		"/write?path=/run/pogo-control/status.json":  "error: Permission denied",
		"/write?path=/run/pogo-control/new":          "error: Permission denied",
		"/read?path=/proc/1/environ":                 "error: Permission denied",
		"/read?path=/proc/1/mem":                     "error: Permission denied",
	} {
		var got string
		w.json(path, &got)
		if got != want {
			t.Errorf("%s: %s", path, got)
		}
	}
	w.json("/log?"+url.Values{"text": {"token=" + value + ";"}}.Encode(), &struct{}{})
	w.json("/log?"+url.Values{"text": {"json=" + strings.TrimSpace(mustJSON(t, value))}}.Encode(), &struct{}{})
	raw := dockerDo(t, "logs", w.name)
	if !strings.Contains(raw, "token="+value) {
		t.Fatalf("fixture: the application did not log it: %s", raw)
	}
	check := func(when string) {
		t.Helper()
		page, err := r.Logs(context.Background(), w.rec, "", 64<<10)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(page.Text, "s3cr3t") || strings.Contains(page.Text, "Zugang") || !strings.Contains(page.Text, "token="+dots+";") || !strings.Contains(page.Text, `json="`+dots+`"`) {
			t.Errorf("%s: %q", when, page.Text)
		}
	}
	check("running")
	dockerDo(t, "stop", "-t", "2", w.name)
	check("container stopped")
	if err := r.Stop(context.Background(), w.rec); err != nil {
		t.Fatal(err)
	}
	check("generation stopped")
	if strings.Contains(stateFiles(t, r), "s3cr3t") {
		t.Error("the runner kept the secret")
	}
	if out, err := dockerTry("volume", "inspect", control); err == nil {
		t.Errorf("the control volume is still there: %s", out)
	}
}

// A program that never comes up is tried five times and then left alone.
func (d *dockerIT) testGivesUp(t *testing.T) {
	r := d.runner(t, nil)
	rec := d.record(func(rec *Record) {
		rec.Runtime.Network = NetworkLoopback
		rec.Runtime.Restart = RestartOnFailure
	})
	began := time.Now()
	w := d.start(t, r, rec, nil, itFile{"app.py", "print('attempt', flush=True)\nraise SystemExit(3)\n", 0644})
	w.until("given up", 60*time.Second, func() bool { return w.inspect().GaveUp })
	took := time.Since(began)
	status := w.inspect()
	t.Logf("gave up after %s: %s", took.Round(100*time.Millisecond), mustJSON(t, status))
	// 1 + 2 + 4 + 8 seconds of waiting between the five attempts.
	if took < 15*time.Second || took > 40*time.Second {
		t.Errorf("gave up after %s", took)
	}
	if status.Running || !status.Exists || status.Restarts != 4 || status.ExitCode != 3 || status.ExitReason != ExitReasonExit || status.Usage != nil {
		t.Errorf("%s", mustJSON(t, status))
	}
	// Each attempt is a run of its own: the last, and the one before it.
	page, err := r.Logs(context.Background(), w.rec, "", 64<<10)
	if err != nil || strings.Count(page.Text, "attempt\n") != 1 || !strings.Contains(page.Text, "pogo: the application exited with code 3") || !strings.Contains(page.Text, "not starting it again") || !page.HasPrevious || page.StartedAt == nil {
		t.Errorf("log %v:\n%s", err, page.Text)
	}
	previous, err := r.RunLogs(context.Background(), w.rec, LogRunPrevious, "", 64<<10)
	if err != nil || strings.Count(previous.Text, "attempt\n") != 1 || !strings.Contains(previous.Text, "starting it again in 8 s") || previous.StartedAt == nil || !previous.StartedAt.Before(*page.StartedAt) {
		t.Errorf("the run before %v:\n%s", err, previous.Text)
	}
	time.Sleep(3 * time.Second)
	if got := dockerDo(t, "inspect", "-f", "{{.State.Running}} {{.RestartCount}} {{.HostConfig.RestartPolicy.Name}}", w.name); got != "true 0 unless-stopped" {
		t.Errorf("Docker started it again: %s", got)
	}
	if again, _ := r.Logs(context.Background(), w.rec, "", 64<<10); again.Text != page.Text || again.StartedAt == nil || !again.StartedAt.Equal(*page.StartedAt) {
		t.Error("tried again")
	}
	// Nor does it try again because Docker started the container again.
	dockerDo(t, "restart", "-t", "2", w.name)
	time.Sleep(2 * time.Second)
	if status := w.inspect(); !status.GaveUp || status.Restarts != 4 {
		t.Errorf("after a restart of its container: %s", mustJSON(t, status))
	}
	// Once it is stopped its last two runs are kept, and nothing older.
	if err := r.Stop(context.Background(), w.rec); err != nil {
		t.Fatal(err)
	}
	if kept, err := r.Logs(context.Background(), w.rec, "", 64<<10); err != nil || !kept.EOF || kept.Text != page.Text {
		t.Errorf("the last run of a stopped service %v:\n%s", err, kept.Text)
	}
	if kept, err := r.RunLogs(context.Background(), w.rec, LogRunPrevious, "", 64<<10); err != nil || kept.Text != previous.Text {
		t.Errorf("the run before the last of a stopped service %v:\n%s", err, kept.Text)
	}
}

func (d *dockerIT) killSupervisor(t *testing.T, container string) {
	t.Helper()
	pid := dockerDo(t, "inspect", "-f", "{{.State.Pid}}", container)
	if n, err := strconv.Atoi(pid); err != nil || n < 2 {
		t.Fatalf("supervisor's process: %q", pid)
	}
	dockerDo(t, "run", "--rm", "--name", itPrefix+"-kill", "--network", "none", "--pid", "host", "--user", "0:0", "--entrypoint", "/usr/bin/python3", d.image, "-I", "-c", "import os, signal, sys; os.kill(int(sys.argv[1]), signal.SIGKILL)", pid)
}

// A service that ends for any reason comes back by itself, at the same address,
// and the reason can be told.
func (d *dockerIT) testComesBack(t *testing.T) {
	r := d.runner(t, nil)
	rec := d.record(func(rec *Record) {
		rec.Runtime.Network = NetworkLoopback
		rec.Runtime.Restart = RestartOnFailure
		rec.Runtime.MemoryMiB = 96
	})
	w := d.start(t, r, rec, nil)
	w.ready()
	if status := w.inspect(); !status.Running || status.Restarts != 0 || status.ExitReason != "" {
		t.Fatalf("%s", mustJSON(t, status))
	}
	back := func(what string, restarts, code int, reason string) {
		t.Helper()
		w.until("back after "+what, 60*time.Second, func() bool { status := w.inspect(); return status.Running && status.Restarts >= restarts })
		w.ready()
		status := w.inspect()
		t.Logf("%s: %s", what, mustJSON(t, status))
		if !status.Running || status.Restarts != restarts || status.ExitCode != code || status.ExitReason != reason || status.GaveUp || status.Instance != w.rec.Instance {
			t.Errorf("after %s: %s", what, mustJSON(t, status))
		}
	}
	// How a run ended is said at the end of its log, the run before the one
	// that is up now.
	before := func(what, says string) {
		t.Helper()
		page, err := r.RunLogs(context.Background(), w.rec, LogRunPrevious, "", 64<<10)
		if err != nil || !strings.Contains(page.Text, says) {
			t.Errorf("the run before %s %v:\n%s", what, err, page.Text)
		}
	}
	// A program it left behind would keep whatever it holds from the next run.
	var orphan int
	w.json("/orphan", &orphan)
	w.get("/kill")
	back("a kill", 1, 137, ExitReasonSignal)
	before("a kill", "ended by signal 9")
	var processes [][]any
	w.json("/processes", &processes)
	for _, p := range processes {
		if int(p[0].(float64)) == orphan || fmt.Sprint(p[1]) == "1000" && !strings.Contains(fmt.Sprint(p[2]), "app.py") {
			t.Errorf("left behind: %v", p)
		}
	}
	w.get("/oom")
	back("an OOM kill", 2, 137, ExitReasonOOM)
	before("an OOM kill", "killed at its memory limit")
	w.get("/exit?code=5")
	back("an exit", 3, 5, ExitReasonExit)
	before("an exit", "exited with code 5")
	page, err := r.Logs(context.Background(), w.rec, "", 64<<10)
	if err != nil || strings.Contains(page.Text, "exited with code 5") || strings.Contains(page.Text, "killed at its memory limit") || !page.HasPrevious {
		t.Errorf("the run that is up %v:\n%s", err, page.Text)
	}
	// As when Docker or the host goes down in order, and comes up again.
	dockerDo(t, "restart", "-t", "5", w.name)
	back("a restart of its container", 3, 5, ExitReasonExit)
	// As when it goes down without warning: Docker's policy brings it back.
	d.killSupervisor(t, w.name)
	back("the loss of its supervisor", 4, 137, ExitReasonSignal)
	before("the loss of its supervisor", "ended by signal 9")
	if got := dockerDo(t, "inspect", "-f", "{{.RestartCount}}", w.name); got != "1" {
		t.Errorf("Docker started the container %s times", got)
	}
	// What a person stops stays stopped. That is not being restarted, once it
	// has lasted longer than Docker needs to come up.
	dockerDo(t, "stop", "-t", "5", w.name)
	time.Sleep(3 * time.Second)
	if status := w.inspect(); status.Running || status.GaveUp || !status.Exists {
		t.Errorf("after a stop by hand: %s", mustJSON(t, status))
	}
	r.usageMu.Lock()
	for id := range r.downSince {
		r.downSince[id] = r.downSince[id].Add(-abandonedAfter)
	}
	r.usageMu.Unlock()
	if status := w.inspect(); status.Running || !status.GaveUp || status.Restarts != 4 {
		t.Errorf("a minute after a stop by hand: %s", mustJSON(t, status))
	}
}

// Without the policy a service ends with its program, and says why.
func (d *dockerIT) testEnds(t *testing.T) {
	for _, tc := range []struct {
		path, reason string
		code         int
	}{{"/exit?code=4", ExitReasonExit, 4}, {"/kill", ExitReasonSignal, 137}, {"/oom", ExitReasonOOM, 137}} {
		t.Run(tc.path, func(t *testing.T) {
			r := d.runner(t, nil)
			w := d.start(t, r, d.record(func(rec *Record) { rec.Runtime.PidsLimit = 64; rec.Runtime.MemoryMiB = 96 }), nil)
			w.ready()
			w.get(tc.path)
			w.until("down", 30*time.Second, func() bool { return !w.inspect().Running })
			status := w.inspect()
			if !status.Exists || status.ExitReason != tc.reason || status.ExitCode != tc.code || status.Restarts != 0 || status.GaveUp {
				t.Errorf("%s", mustJSON(t, status))
			}
			if got := dockerDo(t, "inspect", "-f", "{{.HostConfig.RestartPolicy.Name}}", w.name); got != "no" {
				t.Errorf("restart policy %s", got)
			}
			// The filter of the old layout is on under the new supervisor too.
		})
	}
	t.Run("filter", func(t *testing.T) {
		r := d.runner(t, nil)
		w := d.start(t, r, d.record(func(rec *Record) { rec.Runtime.Restart = RestartOnFailure }), nil)
		w.ready()
		result := w.probe([]string{"127.0.0.1:8080"}, []string{"127.0.0.1:9"}, nil)
		if result["tcp 127.0.0.1:8080"] != "error: Operation not permitted" || result["udp 127.0.0.1:9"] != "error: Operation not permitted" {
			t.Errorf("%v", result)
		}
	})
}

// An expired lease ends a service even while no runner is there to see it.
func (d *dockerIT) testLease(t *testing.T) {
	r := d.runner(t, nil)
	rec := d.record(func(rec *Record) {
		rec.Runtime.Network = NetworkLoopback
		rec.Runtime.Restart = RestartOnFailure
		rec.LeaseExpiresAt = time.Now().Add(20 * time.Second)
	})
	w := d.start(t, r, rec, nil)
	w.ready()
	w.until("expired", 40*time.Second, func() bool { return !w.inspect().Running })
	if got := dockerDo(t, "inspect", "-f", "{{.State.Running}} {{.RestartCount}}", w.name); got != "true 0" {
		t.Errorf("container: %s", got)
	}
	if out := dockerDo(t, "top", w.name, "-eo", "pid,uid,args"); strings.Contains(out, "app.py") {
		t.Errorf("still running:\n%s", out)
	}
	// Docker starting the container again does not start the service.
	dockerDo(t, "restart", "-t", "2", w.name)
	time.Sleep(2 * time.Second)
	if status, _ := w.get("/health"); status == 200 || w.inspect().Running {
		t.Error("started without a lease")
	}
	if err := r.ReconcileOwned(context.Background()); err != nil {
		t.Error(err)
	}
	if status := w.inspect(); status.Exists {
		t.Errorf("not cleaned up: %s", mustJSON(t, status))
	}
}

func (d *dockerIT) testUsage(t *testing.T) {
	r := d.runner(t, nil)
	rec := d.record(func(rec *Record) {
		rec.Runtime.Network = NetworkLoopback
		rec.Runtime.PidsLimit = 77
		rec.Runtime.MemoryMiB = 200
	})
	w := d.start(t, r, rec, nil)
	w.ready()
	w.inspect()
	w.get("/busy?seconds=3")
	usage := w.inspect().Usage
	if usage == nil {
		t.Fatal("no usage")
	}
	t.Logf("%s", mustJSON(t, usage))
	if usage.CPUPercent < 30 || usage.CPUPercent > 130 || usage.MemoryBytes < 4<<20 || usage.MemoryBytes > 200<<20 || usage.MemoryLimitBytes != 200<<20 || usage.Pids < 2 || usage.Pids > 77 || usage.PidsLimit != 77 || time.Since(usage.CheckedAt).Abs() > time.Minute {
		t.Errorf("%s", mustJSON(t, usage))
	}
	if err := r.ReconcileStorage(context.Background()); err != nil {
		t.Errorf("storage check: %v", err)
	}
	if status := w.inspect(); status.Storage == nil || status.StorageWarning != nil {
		t.Errorf("storage: %s", mustJSON(t, status))
	}
	w.rec.LeaseExpiresAt = time.Now().Add(2 * time.Hour)
	if err := r.Renew(context.Background(), w.rec); err != nil {
		t.Error(err)
	}
}

// A compiled program starts because its execute bit is kept, and may look at
// its network interfaces.
func (d *dockerIT) testGo(t *testing.T) {
	dir := t.TempDir()
	command := exec.Command("go", "build", "-trimpath", "-o", filepath.Join(dir, "app"), ".")
	command.Dir = filepath.Join("..", "scripts", "web-services", "phase0", "goprobe")
	command.Env = append(os.Environ(), "GOOS=linux", "GOARCH="+dockerDo(t, "version", "-f", "{{.Server.Arch}}"), "CGO_ENABLED=0", "GOFLAGS=", "GOWORK=off")
	if out, err := command.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	binary, err := os.ReadFile(filepath.Join(dir, "app"))
	if err != nil {
		t.Fatal(err)
	}
	r := d.runner(t, nil, d.pythonEntry(), d.goEntry())
	rec := d.record(func(rec *Record) {
		rec.Spec = Spec{Name: "go", Profile: "go-web", Version: "1.26", StartArgv: []string{"./app"}}
		rec.Runtime.Network = NetworkLoopback
	})
	w := d.start(t, r, rec, nil, itFile{"app", string(binary), 0755})
	w.ready()
	var result map[string]string
	w.json("/probe?tcp=127.0.0.1:8080,1.1.1.1:53", &result)
	if !strings.Contains(result["interfaces"], "eth0") || !strings.HasPrefix(result["tcp 127.0.0.1:8080"], "CONNECTED, answered") || !strings.HasPrefix(result["tcp 1.1.1.1:53"], "ERR") || result["uid"] != "1000" || result["write /"] == "ok" {
		t.Errorf("%v", result)
	}
	// Without the bit it does not, and the reason is in the log.
	rec = d.record(func(rec *Record) {
		rec.Spec = Spec{Name: "go", Profile: "go-web", Version: "1.26", StartArgv: []string{"./app"}}
		rec.Runtime.Network = NetworkLoopback
	})
	plain, err := d.tryLaunch(t, r, Launch{Record: rec, Archive: itArchive(t, itFile{"app", string(binary), 0644})})
	var refused *Error
	if err != nil && (!errors.As(err, &refused) || refused.Code != "START_FAILED") {
		t.Fatal(err) // on a busy machine it may be over before the start has looked at it
	}
	plain.until("down", 20*time.Second, func() bool { return !plain.inspect().Running })
	if page, err := r.Logs(context.Background(), plain.rec, "", 4096); err != nil || !strings.Contains(page.Text, "cannot start ./app: Permission denied") {
		t.Errorf("%q %v", page.Text, err)
	}
	if status := plain.inspect(); status.ExitCode != 126 || status.ExitReason != ExitReasonExit {
		t.Errorf("%s", mustJSON(t, status))
	}
}

const itJava = `
import com.sun.net.httpserver.HttpServer;
import java.io.File;
import java.net.*;
import java.util.*;
public class App {
    static String attempt(java.util.concurrent.Callable<String> action) {
        try { return action.call(); } catch (Exception e) { return "error: " + e; }
    }
    public static void main(String[] args) throws Exception {
        int port = Integer.parseInt(System.getenv("SERVER_PORT"));
        HttpServer server = HttpServer.create(new InetSocketAddress(port), 0);
        server.createContext("/", exchange -> {
            String body = "ok";
            if (exchange.getRequestURI().getPath().equals("/report")) {
                body = String.join("\n",
                    "version " + System.getProperty("java.specification.version"),
                    "argument " + String.join(" ", args),
                    "temp " + attempt(() -> { File f = File.createTempFile("itemp", ".bin"); boolean x = f.setExecutable(true); return f.getParent() + " " + (x && f.canExecute()); }),
                    "self " + attempt(() -> { URLConnection c = new URL("http://127.0.0.1:" + port + "/health").openConnection(); return new String(c.getInputStream().readAllBytes()); }),
                    "interfaces " + attempt(() -> { List<String> names = new ArrayList<>(); for (NetworkInterface n : Collections.list(NetworkInterface.getNetworkInterfaces())) names.add(n.getName()); Collections.sort(names); return names.toString(); }),
                    "heap " + (Runtime.getRuntime().maxMemory() >> 20));
            }
            byte[] data = body.getBytes();
            exchange.sendResponseHeaders(200, data.length);
            exchange.getResponseBody().write(data);
            exchange.close();
        });
        server.setExecutor(java.util.concurrent.Executors.newCachedThreadPool());
        server.start();
    }
}
`

// A Java service from a registry entry: the interpreter from the image's label,
// the port under the name Spring Boot knows, a temporary directory that exists
// and may hold programs.
func (d *dockerIT) testJava(t *testing.T) {
	jre, jdk := itEnv("POGO_IT_JRE_IMAGE", "eclipse-temurin:17-jre"), itEnv("POGO_IT_JDK_IMAGE", "maven:3.9-eclipse-temurin-17")
	for _, image := range []string{jre, jdk} {
		if _, err := dockerTry("image", "inspect", image); err != nil {
			t.Skipf("%s is not here", image)
		}
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "App.java"), []byte(itJava), 0644); err != nil {
		t.Fatal(err)
	}
	tag := itPrefix + "-java:17"
	dockerfile := "FROM " + jdk + " AS compile\nWORKDIR /src\nCOPY App.java .\nRUN javac -d classes App.java && printf 'Main-Class: App\\n' > manifest && jar cfm app.jar manifest -C classes .\n" +
		"FROM " + jre + " AS jre\nFROM " + itEnv("POGO_IT_PYTHON_IMAGE", "pogo-web-python:rebuilt-20261112-arm64") + "\nUSER root\nCOPY --from=jre /opt/java/openjdk /opt/java/openjdk\nCOPY --from=compile /src/app.jar /app.jar\n" +
		"LABEL io.pogo.web.profile=java-web io.pogo.web.version=17 io.pogo.web.python=/usr/bin/python3 io.pogo.web.java=/opt/java/openjdk/bin/java\n"
	if err := os.WriteFile(filepath.Join(dir, "Dockerfile"), []byte(dockerfile), 0644); err != nil {
		t.Fatal(err)
	}
	dockerDo(t, "build", "-q", "--network", "none", "--pull=false", "-t", tag, dir)
	image := itImageID(t, tag)
	jar := dockerDo(t, "run", "--rm", "--name", itPrefix+"-jar", "--network", "none", "--entrypoint", "/usr/bin/python3", image, "-I", "-c", "import base64; print(base64.b64encode(open('/app.jar','rb').read()).decode())")
	var archive []byte
	if err := json.Unmarshal([]byte(`"`+jar+`"`), &archive); err != nil {
		t.Fatal(err)
	}
	entry := `{"profile":"java-web","version":"17","run_image":"` + image + `","supervisor_python":"/usr/bin/python3","run_commands":["java"],"default_start":["java","-jar","{{ARTIFACT}}"],
		"default_env":{"JAVA_TOOL_OPTIONS":"-XX:MaxRAMPercentage=60 -Djava.io.tmpdir=/data/.tmp"},"port_env":["SERVER_PORT"],"default_pids":384,"arch":"` + runtime.GOARCH + `"}`
	absent := strings.NewReplacer(`"17"`, `"21"`, image, "sha256:"+strings.Repeat("0", 64)).Replace(entry)
	r := d.runner(t, nil, entry, absent, d.pythonEntry(), d.goEntry(), strings.Replace(d.pythonEntry(), "python-web", "node-web", 1))
	capabilities, err := r.Capabilities(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	usable := ""
	for _, p := range capabilities.Profiles {
		usable += fmt.Sprintf("%s %s %t; ", p.Profile, p.Version, p.Run)
		if p.Reason != "" {
			t.Logf("%s %s: %s", p.Profile, p.Version, p.Reason)
		}
	}
	if usable != "java-web 17 true; java-web 21 false; python-web 3.11 true; go-web 1.26 true; node-web 3.11 false; " {
		t.Errorf("capabilities: %s", usable)
	}
	rec := d.record(func(rec *Record) {
		rec.Spec = Spec{Name: "java", Profile: "java-web", Version: "17", StartArgv: []string{"java", "-jar", "app.jar", "--port={{PORT}}", "{{DATA_DIR}}/x"}}
		rec.Runtime.Network, rec.Runtime.MemoryMiB = NetworkLoopback, 512
	})
	began := time.Now()
	w := d.start(t, r, rec, nil, itFile{"app.jar", string(archive), 0644})
	w.ready()
	t.Logf("up %s after the start was asked for", time.Since(began).Round(100*time.Millisecond))
	_, report := w.get("/report")
	t.Log(report)
	for _, want := range []string{"version 17", "argument --port=8080 /data/x", "temp /data/.tmp true", "self ok", "interfaces [eth0, "} {
		if !strings.Contains(report, want) {
			t.Errorf("missing %q", want)
		}
	}
	// The entry's MaxRAMPercentage, not the 128 MiB that a JVM takes by itself.
	if _, heap, _ := strings.Cut(report, "heap "); len(heap) != 3 || heap < "250" {
		t.Errorf("heap %s MiB", heap)
	}
	if got := dockerDo(t, "inspect", "-f", "{{.HostConfig.PidsLimit}}", w.name); got != "384" {
		t.Errorf("process limit %s", got)
	}
	t.Logf("%s", mustJSON(t, w.inspect().Usage))
	_, err = r.Start(context.Background(), Launch{Record: d.record(func(rec *Record) {
		rec.Spec.Profile, rec.Spec.Version = "java-web", "21"
		rec.Spec.StartArgv = []string{"java"}
	}), Archive: itArchive(t, itFile{"app.jar", "x", 0644})})
	var typed *Error
	if !errors.As(err, &typed) || typed.Code != "PROFILE_UNAVAILABLE" || !strings.Contains(typed.Message, "not present") {
		t.Errorf("a version without an image: %v", err)
	}
}

func mustAddr(t *testing.T, text string) netip.Addr {
	t.Helper()
	addr, err := netip.ParseAddr(text)
	if err != nil {
		t.Fatal(err)
	}
	return addr
}
