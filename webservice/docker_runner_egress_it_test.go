//go:build dockerit

package webservice

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/yosukeno/pogo/webegress"
)

// TestDockerITEgress runs a service's egress against a real Docker engine and a
// real egress gateway (docs/design/web-services-egress.md):
//
//	POGO_IT_EGRESS_IMAGE=<image of pogo-web-egress> go test -tags dockerit ./webservice/ -run TestDockerITEgress -count=1 -v
//
// The image has to be there (pogo/Dockerfile, target web-service-egress, or the
// program on that base with iptables and iproute2). The name tests look up and
// reach example.com on port 80, so the engine's containers need the internet.
//
// Against another engine, such as docker:26.1.4-dind with its API published on
// a port: DOCKER_HOST=tcp://127.0.0.1:<port>, POGO_IT_ADMIN_PORT the port of
// the engine on which this machine reaches what it publishes, and
// POGO_IT_EGRESS_HOST the address that the engine's containers reach its own
// published ports on (the dind container's). The runner of the test speaks to
// that engine through a socket of its own here, which passes on to DOCKER_HOST.
func TestDockerITEgress(t *testing.T) {
	image := os.Getenv("POGO_IT_EGRESS_IMAGE")
	if image == "" {
		t.Skip("POGO_IT_EGRESS_IMAGE is not set")
	}
	d := newDockerIT(t)
	ctx := context.Background()
	if tcp, ok := strings.CutPrefix(os.Getenv("DOCKER_HOST"), "tcp://"); ok {
		d.socket = unixToTCP(t, tcp)
	}
	api := dockerDo(t, "version", "-f", "{{.Server.APIVersion}}")
	_, minor, _ := strings.Cut(api, ".")
	priority := false
	if n, err := strconv.Atoi(minor); err == nil && n >= 48 {
		priority, api = true, "1.48"
	}
	t.Logf("Docker API %s, gateway priority %t", api, priority)

	// The egress gateway: on a way out of its own, whose name comes before the
	// names of the services' egress networks.
	out, admin, state, egress := itPrefix+"-0-out", itPrefix+"-egress-admin", itPrefix+"-egress-state", itPrefix+"-egress"
	dockerDo(t, "network", "create", out)
	dockerDo(t, "volume", "create", admin)
	dockerDo(t, "volume", "create", state)
	dockerDo(t, "run", "--rm", "--user", "0:0", "--entrypoint", "/bin/sh", "-v", admin+":/run/pogo-web-egress", "-v", state+":/var/lib/pogo-web-egress", image,
		"-ec", "chown 1000:1000 /run/pogo-web-egress /var/lib/pogo-web-egress; chmod 0750 /run/pogo-web-egress; chmod 0700 /var/lib/pogo-web-egress")
	edge := dockerDo(t, "network", "inspect", "-f", "{{(index .IPAM.Config 0).Subnet}}", itEdge)
	network := "name=" + out
	if priority {
		network += ",gw-priority=100"
	}
	dockerDo(t, "run", "-d", "--name", egress, "--network", network, "--user", "1000:1000", "--read-only", "--cap-drop", "ALL", "--security-opt", "no-new-privileges",
		"--sysctl", "net.ipv4.ip_forward=0", "--sysctl", "net.ipv4.conf.all.rp_filter=1",
		"-v", admin+":/run/pogo-web-egress", "-v", state+":/var/lib/pogo-web-egress", image,
		"-admin-listen", "unix:/run/pogo-web-egress/admin.sock", "-admin-token-file", "/run/pogo-web-egress/token", "-state-dir", "/var/lib/pogo-web-egress",
		"-website-pool", itPool, "-forbid", edge)
	token := ""
	for deadline := time.Now().Add(20 * time.Second); token == ""; {
		token, _ = dockerTry("exec", egress, "cat", "/run/pogo-web-egress/token")
		if token == "" && time.Now().After(deadline) {
			logs, _ := dockerTry("logs", egress)
			t.Fatalf("the egress gateway wrote no token: %s", logs)
		}
		time.Sleep(200 * time.Millisecond)
	}
	dir := adminRelay(t, d, admin, token)
	r := d.runner(t, func(o *DockerRunnerOptions) { o.EgressGateway, o.EgressAdmin, o.APIVersion = egress, dir, api }, d.pythonEntry())
	if caps, err := r.Capabilities(ctx); err != nil || !caps.Has(FeatureEgress) {
		t.Fatalf("%v %v", caps.Features, err)
	}

	// The outside: a server that speaks first, as a database does, published on
	// the engine's host.
	// POGO_IT_EXTERNAL names one that runs somewhere else (address:port), such
	// as on the machine under a docker-in-docker engine, whose own published
	// ports its containers reach only across Docker's isolation of networks.
	external, port := itPrefix+"-external", itEnv("POGO_IT_EXTERNAL_PORT", "25432")
	host := os.Getenv("POGO_IT_EGRESS_HOST")
	if somewhere := os.Getenv("POGO_IT_EXTERNAL"); somewhere != "" {
		host, port, _ = net.SplitHostPort(somewhere)
	} else {
		dockerDo(t, "run", "-d", "--name", external, "-p", "0.0.0.0:"+port+":5432", "--entrypoint", "/usr/bin/python3", d.image, "-I", "-c", externalServer)
	}
	if host == "" {
		host = dockerDo(t, "run", "--rm", "--entrypoint", "/usr/bin/python3", d.image, "-I", "-c", "import socket; print(socket.gethostbyname('host.docker.internal'))")
	}
	target := net.JoinHostPort(host, port)
	other, _ := strconv.Atoi(port)
	elsewhere := net.JoinHostPort(host, strconv.Itoa(other+1))
	gateway := addressOn(t, itGate, itEdge) + ":19770"

	// A service that may reach nothing is what it was: no second network, and
	// nothing outside.
	plain := d.start(t, r, d.record(func(rec *Record) { rec.Runtime.Network = NetworkLoopback }), nil)
	plain.ready()
	if _, err := dockerTry("network", "inspect", r.egressNetworkName(plain.rec)); err == nil {
		t.Fatal("a service that may reach nothing has an egress network")
	}
	if got := plain.probe([]string{target}, nil, []string{"example.com"}); !strings.HasPrefix(got["tcp "+target], "error") || !strings.HasPrefix(got["dns example.com"], "error") {
		t.Fatalf("a service that may reach nothing reached: %v", got)
	}

	policy, problems := webegress.NewPolicy(webegress.ModeList, []string{target, "example.com:80", "example.com:443"})
	if len(problems) > 0 {
		t.Fatal(problems)
	}
	w := d.start(t, r, d.record(func(rec *Record) { rec.Runtime.Network, rec.Runtime.Egress = NetworkLoopback, policy.String() }), nil)
	w.ready()
	reached := func() map[string]string {
		got := w.probe([]string{target, elsewhere, "example.com:80", "example.com:8443", "1.1.1.1:443", "169.254.169.254:80", gateway}, nil, []string{"example.com", "www.iana.org"})
		// TLS at a name's address must name a name on the list (a review
		// found it need not, 2026-12-11): one that names another, or none,
		// is turned away.
		for k, v := range w.probeTLS("example.com:443@example.com", "example.com:443@www.iana.org", "example.com:443@") {
			got[k] = v
		}
		return got
	}
	expect := func(got map[string]string) {
		t.Helper()
		if !strings.HasPrefix(got["tcp "+target], "answered PGO-GREETING") {
			t.Errorf("what the list names: %q", got["tcp "+target])
		}
		if !strings.HasPrefix(got["tcp example.com:80"], "answered HTTP/") {
			t.Errorf("a name the list names: %q", got["tcp example.com:80"])
		}
		for _, refused := range []string{elsewhere, "example.com:8443", "1.1.1.1:443", "169.254.169.254:80", gateway} {
			if strings.HasPrefix(got["tcp "+refused], "answered") {
				t.Errorf("%s was reached: %q", refused, got["tcp "+refused])
			}
		}
		if !strings.HasPrefix(got["tls example.com:443@example.com"], "handshake TLS") {
			t.Errorf("TLS for a name the list names: %q", got["tls example.com:443@example.com"])
		}
		for _, refused := range []string{"example.com:443@www.iana.org", "example.com:443@"} {
			if !strings.HasPrefix(got["tls "+refused], "error") {
				t.Errorf("TLS %s got through: %q", refused, got["tls "+refused])
			}
		}
		if _, err := netip.ParseAddr(got["dns example.com"]); err != nil {
			t.Errorf("a name the list names was not answered: %q", got["dns example.com"])
		}
		if !strings.HasPrefix(got["dns www.iana.org"], "error") {
			t.Errorf("a name the list does not name was answered: %q", got["dns www.iana.org"])
		}
	}
	got := reached()
	expect(got)
	if t.Failed() {
		t.Fatalf("%v", got)
	}
	name := r.egressNetworkName(w.rec)
	if attached, _ := dockerTry("inspect", "-f", "{{range $k, $v := .NetworkSettings.Networks}}{{$k}} {{end}}", itGate); strings.Contains(attached, name) {
		t.Fatalf("the gateway is on an egress network: %s", attached)
	}

	// What the gateway saw is in its log: what it let through and what not.
	logged, err := r.EgressLog(ctx, w.rec, 100)
	if err != nil || !logged.Available {
		t.Fatalf("%+v %v", logged, err)
	}
	seen := map[string]bool{}
	for _, e := range logged.Entries {
		seen[fmt.Sprintf("%s %t %s", e.Kind, e.Allowed, e.Reason)] = true
	}
	for _, want := range []string{"tcp true ", "tcp false not_listed", "tcp false nowhere", "tcp false sni", "dns false name_not_listed"} {
		if !seen[want] {
			t.Errorf("no %q in %v", want, logged.Entries)
		}
	}

	// The egress gateway starts again: it has lost its rules and the address it
	// answered for, and the runner's next look gives them back.
	macOf := func() string {
		return dockerDo(t, "inspect", "-f", `{{(index .NetworkSettings.Networks "`+r.egressNetworkName(w.rec)+`").MacAddress}}`, egress)
	}
	before := macOf()
	dockerDo(t, "restart", egress)
	deadline := time.Now().Add(60 * time.Second)
	for err := r.ReconcileOwned(ctx); err != nil; err = r.ReconcileOwned(ctx) {
		if time.Now().After(deadline) {
			t.Fatalf("the runner did not set the egress gateway up again: %v", err)
		}
		time.Sleep(time.Second)
	}
	var arp string
	w.json("/read?path=/proc/net/arp", &arp)
	t.Logf("the egress gateway's address on the egress network: %s before, %s after; the service's neighbours: %q", before, macOf(), arp)
	expect(reached())

	// Its way out is still its own network.
	health, err := r.EgressHealth(ctx)
	route := dockerDo(t, "network", "inspect", "-f", "{{(index .IPAM.Config 0).Gateway}}", out)
	if err != nil || health.Route != route {
		t.Errorf("the egress gateway goes out through %q, not %q (%v)", health.Route, route, err)
	}

	// Stopped, its egress network is gone and the egress gateway is off it.
	if err := r.Stop(ctx, w.rec); err != nil {
		t.Fatal(err)
	}
	if _, err := dockerTry("network", "inspect", name); err == nil {
		t.Fatal("the egress network of a stopped service is still there")
	}
	if attached, _ := dockerTry("inspect", "-f", "{{range $k, $v := .NetworkSettings.Networks}}{{$k}} {{end}}", egress); strings.TrimSpace(attached) != out {
		t.Fatalf("the egress gateway is still on %s", attached)
	}
}

// externalServer speaks first, as a database does.
const externalServer = `
import socket, threading
s = socket.socket(); s.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1); s.bind(('0.0.0.0', 5432)); s.listen(16)
def serve(c):
    with c:
        c.sendall(b'PGO-GREETING\r\n')
        try:
            c.settimeout(5); c.recv(256)
        except OSError:
            pass
while True:
    threading.Thread(target=serve, args=(s.accept()[0],), daemon=True).start()
`

// adminRelay makes the egress gateway's administrative socket reachable here:
// a container that shares its volume passes a published port on to it, and a
// socket in a directory of this test passes on to that port.
func adminRelay(t *testing.T, d *dockerIT, volume, token string) string {
	t.Helper()
	port := itEnv("POGO_IT_ADMIN_PORT", "27071")
	dockerDo(t, "run", "-d", "--name", itPrefix+"-egress-relay", "--user", "1000:1000", "-p", "0.0.0.0:"+port+":7071", "-v", volume+":/run/pogo-web-egress",
		"--entrypoint", "/usr/bin/python3", d.image, "-I", "-c", `
import socket, threading
def pipe(a, b):
    try:
        while True:
            data = a.recv(65536)
            if not data:
                break
            b.sendall(data)
    except OSError:
        pass
    finally:
        try:
            b.shutdown(socket.SHUT_WR)
        except OSError:
            pass
s = socket.socket(); s.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1); s.bind(('0.0.0.0', 7071)); s.listen(16)
while True:
    c = s.accept()[0]
    u = socket.socket(socket.AF_UNIX); u.connect('/run/pogo-web-egress/admin.sock')
    threading.Thread(target=pipe, args=(c, u), daemon=True).start()
    threading.Thread(target=pipe, args=(u, c), daemon=True).start()
`)
	dir, err := os.MkdirTemp("", "pwe-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	if err := os.WriteFile(filepath.Join(dir, egressToken), []byte(token), 0600); err != nil {
		t.Fatal(err)
	}
	relay(t, filepath.Join(dir, egressSocket), "127.0.0.1:"+port)
	return dir
}

// unixToTCP is a socket here that passes on to a Docker engine's TCP port.
func unixToTCP(t *testing.T, address string) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "pwd-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	socket := filepath.Join(dir, "d.sock")
	relay(t, socket, address)
	return socket
}

func relay(t *testing.T, socket, address string) {
	t.Helper()
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				upstream, err := net.Dial("tcp", address)
				if err != nil {
					return
				}
				defer upstream.Close()
				done := make(chan struct{})
				go func() {
					_, _ = io.Copy(upstream, conn)
					if c, ok := upstream.(*net.TCPConn); ok {
						_ = c.CloseWrite()
					}
					close(done)
				}()
				_, _ = io.Copy(conn, upstream)
				<-done
			}()
		}
	}()
}
