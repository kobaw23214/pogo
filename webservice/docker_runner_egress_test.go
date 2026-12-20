package webservice

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/yosukeno/pogo/webegress"
)

func TestEgressOptionsAreCheckedAtStart(t *testing.T) {
	for _, c := range []struct {
		gateway, admin, want string
		ok                   bool
	}{
		{"", "", "", true},
		{"pogo-web-egress", "", DefaultEgressAdmin, true},
		{"pogo-web-egress", "/run/other", "/run/other", true},
		{"", "/run/pogo-web-egress", "", false},
		{"-bad", "", "", false},
		{"pogo web", "", "", false},
		{"pogo-web-egress", "relative", "", false},
		{"pogo-web-egress", "/run/x/../y", "", false},
	} {
		o := DockerRunnerOptions{EgressGateway: c.gateway, EgressAdmin: c.admin}
		err := normalizeEgress(&o)
		if (err == nil) != c.ok || err == nil && o.EgressAdmin != c.want {
			t.Errorf("%q %q: %v %q", c.gateway, c.admin, err, o.EgressAdmin)
		}
	}
}

func TestEgressPolicyIsARuntimeSetting(t *testing.T) {
	base := RuntimeConfig{InternalPort: 8080, CPUs: 1, MemoryMiB: 512, Network: NetworkLoopback}
	good := base
	good.Egress = "list api.example.com:443"
	if err := validRuntime(good); err != nil {
		t.Fatal(err)
	}
	if !serviceRecord(Record{Runtime: good}) {
		t.Fatal("a record with a policy uses the contract")
	}
	legacy := good
	legacy.Network = NetworkLegacy
	for _, bad := range []RuntimeConfig{legacy, {InternalPort: 8080, CPUs: 1, MemoryMiB: 512, Network: NetworkLoopback, Egress: "list b.example.com a.example.com"}, {InternalPort: 8080, CPUs: 1, MemoryMiB: 512, Network: NetworkLoopback, Egress: "everything"}} {
		if err := validRuntime(bad); err == nil {
			t.Errorf("%+v was taken", bad)
		}
	}
	if err := validRuntime(base); err != nil {
		t.Fatal(err)
	}
}

func TestEgressNetworkLayout(t *testing.T) {
	pool, _ := parseWebsitePool(DefaultWebsitePool)
	block := pool.block(5)
	if block.egressPeer().String() != "10.213.0.43" || block.website.String() != "10.213.0.42" || block.gateway.String() != "10.213.0.41" {
		t.Fatalf("%v %v %v", block.gateway, block.website, block.egressPeer())
	}
	if egressMAC(block.egressPeer()) != "02:65:0a:d5:00:2b" || egressMAC(block.website) != "02:65:0a:d5:00:2a" {
		t.Fatal(egressMAC(block.egressPeer()), egressMAC(block.website))
	}
	network := dockerGenerationNetwork{Driver: "bridge", Options: map[string]string{inhibitIPv4: "true", noMasquerade: "false"}}
	network.IPAM.Config = []struct{ Subnet string }{{Subnet: block.subnet.String()}}
	if got, err := pool.egressLayout(network); err != nil || got != block {
		t.Fatalf("%v %v", got, err)
	}
	for _, change := range []func(*dockerGenerationNetwork){
		func(n *dockerGenerationNetwork) { n.Internal = true },
		func(n *dockerGenerationNetwork) { n.EnableIPv6 = true },
		func(n *dockerGenerationNetwork) { n.Options = map[string]string{inhibitIPv4: "true"} },
		func(n *dockerGenerationNetwork) { n.Driver = "macvlan" },
		func(n *dockerGenerationNetwork) { n.IPAM.Config[0].Subnet = "10.214.0.0/29" },
	} {
		bad := network
		bad.IPAM.Config = []struct{ Subnet string }{{Subnet: block.subnet.String()}}
		change(&bad)
		if _, err := pool.egressLayout(bad); err == nil {
			t.Errorf("%+v passed", bad)
		}
	}
	// The website network of the same block is the loopback layout, not this one.
	network.Internal = true
	network.Options = map[string]string{inhibitIPv4: "true"}
	if _, err := pool.layout(network, "website"); err != nil {
		t.Fatal(err)
	}
}

// fakeEgressAdmin is the egress gateway's administrative interface.
type fakeEgressAdmin struct {
	mu       sync.Mutex
	services map[string]webegress.Service
	puts     int
	auth     []string
}

func startFakeEgressAdmin(t *testing.T) (string, *fakeEgressAdmin) {
	t.Helper()
	dir, err := os.MkdirTemp("", "pwe-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	if err := os.WriteFile(filepath.Join(dir, egressToken), []byte("secret-token\n"), 0600); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("unix", filepath.Join(dir, egressSocket))
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeEgressAdmin{services: map[string]webegress.Service{}}
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.auth = append(f.auth, r.Header.Get("Authorization"))
		if r.Header.Get("Authorization") != "Bearer secret-token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch {
		case r.Method == "PUT" && strings.HasPrefix(r.URL.Path, webegress.PathServices+"/"):
			var s webegress.Service
			if json.NewDecoder(r.Body).Decode(&s) != nil || s.Address != strings.TrimPrefix(r.URL.Path, webegress.PathServices+"/") {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			f.services[s.Address] = s
			f.puts++
			w.WriteHeader(http.StatusNoContent)
		case r.Method == "DELETE" && strings.HasPrefix(r.URL.Path, webegress.PathServices+"/"):
			delete(f.services, strings.TrimPrefix(r.URL.Path, webegress.PathServices+"/"))
			w.WriteHeader(http.StatusNoContent)
		case r.Method == "GET" && r.URL.Path == webegress.PathServices:
			list := []webegress.Service{}
			for _, s := range f.services {
				list = append(list, s)
			}
			_ = json.NewEncoder(w).Encode(list)
		case r.Method == "GET" && r.URL.Path == webegress.PathLog:
			_ = json.NewEncoder(w).Encode(webegress.LogPage{Entries: []webegress.LogEntry{{ServiceID: r.URL.Query().Get("service"), Kind: webegress.KindTCP, Address: "93.184.215.14", Port: 443, Allowed: true, Count: 2}}})
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte("no such thing"))
		}
	})}
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { _ = server.Close() })
	return dir, f
}

// The runner tells the egress gateway once what a generation may reach, and
// again when the gateway no longer has it.
func TestEgressGatewayIsToldOnceAndAgainWhenItForgot(t *testing.T) {
	dir, admin := startFakeEgressAdmin(t)
	r, _ := newFakeDocker(t)
	r.opts.EgressGateway, r.opts.EgressAdmin = "pogo-web-egress", dir
	pool, _ := parseWebsitePool(DefaultWebsitePool)
	block := pool.block(9)
	rec := Record{ServiceID: "svc_one", Generation: 3, Owner: "owner-a", Unit: "wu_one", Runtime: RuntimeConfig{Network: NetworkLoopback, Egress: "list api.example.com:443"}}
	ctx := context.Background()
	for range 3 {
		if err := r.tellEgress(ctx, rec, block, false); err != nil {
			t.Fatal(err)
		}
	}
	if admin.puts != 1 {
		t.Fatalf("told %d times", admin.puts)
	}
	told := admin.services[block.website.String()]
	if told.ServiceID != "svc_one" || told.Generation != 3 || told.Network != block.subnet.String() || told.Owner != digestID("owner-a") || told.Policy != "list api.example.com:443" {
		t.Fatalf("%+v", told)
	}
	// It is told again when it says it was not.
	admin.mu.Lock()
	delete(admin.services, block.website.String())
	admin.mu.Unlock()
	r.egress.checked = r.egress.checked.AddDate(0, 0, -1)
	if err := r.checkEgressTold(ctx, egressGateway{}); err != nil {
		t.Fatal(err)
	}
	if err := r.tellEgress(ctx, rec, block, false); err != nil {
		t.Fatal(err)
	}
	if admin.puts != 2 {
		t.Fatalf("told %d times", admin.puts)
	}
	// Another generation is another thing to tell.
	rec.Generation++
	if err := r.tellEgress(ctx, rec, block, false); err != nil || admin.puts != 3 {
		t.Fatalf("%d %v", admin.puts, err)
	}
	// What the gateway refuses comes back as a refusal, with what it said.
	err := r.egressCall(ctx, "GET", "/v1/nothing", nil, nil)
	if err == nil || !strings.Contains(err.Error(), "no such thing") {
		t.Fatal(err)
	}
	// The log is the gateway's, for the service it is asked about.
	if !runnerID.MatchString(rec.ServiceID) {
		t.Fatal("bad test service ID")
	}
}

// Without a token the gateway is not asked; without a gateway the log is empty
// and says so.
func TestEgressWithoutTheGateway(t *testing.T) {
	r, _ := newFakeDocker(t)
	ctx := context.Background()
	rec := Record{Installation: "qa-install", ServiceID: "svc_two", Generation: 1, Owner: "owner-a", Session: "s", SpecDigest: "d", Runtime: RuntimeConfig{InternalPort: 8080, CPUs: 1, MemoryMiB: 512}}
	rec.LeaseExpiresAt = rec.LeaseExpiresAt.AddDate(3000, 0, 0)
	log, err := r.EgressLog(ctx, rec, 10)
	if err != nil || log.Available || log.Entries == nil {
		t.Fatalf("%+v %v", log, err)
	}
	dir, _ := startFakeEgressAdmin(t)
	r.opts.EgressGateway, r.opts.EgressAdmin = "pogo-web-egress", dir
	log, err = r.EgressLog(ctx, rec, 10)
	if err != nil || !log.Available || len(log.Entries) != 1 || log.Entries[0].ServiceID != "svc_two" {
		t.Fatalf("%+v %v", log, err)
	}
	if err := os.Remove(filepath.Join(dir, egressToken)); err != nil {
		t.Fatal(err)
	}
	if err := r.egressCall(ctx, "GET", webegress.PathHealth, nil, nil); err == nil || !strings.Contains(err.Error(), "token") {
		t.Fatal(err)
	}
	if caps, err := r.Capabilities(ctx); err != nil || !caps.Has(FeatureEgress) {
		t.Fatalf("%v %v", caps.Features, err)
	}
}

// The runner opens no egress through a gateway that does not run as it must:
// privileged, with capabilities, as root, in another's network namespace, or
// one that forwards packets or takes them for one network on another (a
// review found nothing checked, 2026-12-11).
func TestEgressGatewayMustRunAsItMust(t *testing.T) {
	r, f := newFakeDocker(t)
	r.opts.EgressGateway = "pogo-web-egress"
	good := func() map[string]any {
		return map[string]any{
			"Id":     "egress-id",
			"Config": map[string]any{"User": "1000:1000"},
			"HostConfig": map[string]any{
				"Privileged": false, "CapAdd": nil, "NetworkMode": "pogo-0-egress-out",
				"Sysctls": map[string]any{"net.ipv4.ip_forward": "0", "net.ipv4.conf.all.rp_filter": "1"},
			},
			"State":           map[string]any{"Running": true, "StartedAt": "2026-12-11T10:00:00Z"},
			"NetworkSettings": map[string]any{"Networks": map[string]any{"pogo-0-egress-out": map[string]any{"NetworkID": "egress-out-id", "Gateway": "172.30.0.1", "GwPriority": 100}}},
		}
	}
	ctx := context.Background()
	f.egressGateway = good()
	g, err := r.egressGateway(ctx)
	if err != nil || g.out != "pogo-0-egress-out" || g.route.String() != "172.30.0.1" {
		t.Fatalf("%+v %v", g, err)
	}
	// The image's user is as good, and sysctls may be written with slashes.
	f.egressGateway["Config"] = map[string]any{"User": "1000"}
	f.egressGateway["HostConfig"].(map[string]any)["Sysctls"] = map[string]any{"net/ipv4/ip_forward": "0", "net/ipv4/conf/all/rp_filter": "1"}
	if _, err := r.egressGateway(ctx); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		change func(host, config map[string]any)
		says   string
	}{
		{func(host, _ map[string]any) { host["Privileged"] = true }, "privileged"},
		{func(host, _ map[string]any) { host["CapAdd"] = []string{"NET_ADMIN"} }, "capabilities added (NET_ADMIN)"},
		{func(_, config map[string]any) { config["User"] = "" }, "root"},
		{func(_, config map[string]any) { config["User"] = "0:1000" }, "root"},
		{func(_, config map[string]any) { config["User"] = "root" }, "root"},
		{func(host, _ map[string]any) { host["NetworkMode"] = "host" }, "network namespace"},
		{func(host, _ map[string]any) { host["NetworkMode"] = "container:abc" }, "network namespace"},
		{func(host, _ map[string]any) { delete(host["Sysctls"].(map[string]any), "net.ipv4.ip_forward") }, "net.ipv4.ip_forward=0"},
		{func(host, _ map[string]any) { host["Sysctls"].(map[string]any)["net.ipv4.ip_forward"] = "1" }, "net.ipv4.ip_forward=0"},
		{func(host, _ map[string]any) { host["Sysctls"].(map[string]any)["net.ipv4.conf.all.rp_filter"] = "2" }, "rp_filter=1"},
		{func(host, _ map[string]any) { host["Sysctls"] = nil }, "net.ipv4.ip_forward=0"},
	} {
		f.egressGateway = good()
		c.change(f.egressGateway["HostConfig"].(map[string]any), f.egressGateway["Config"].(map[string]any))
		_, err := r.egressGateway(ctx)
		if !hasCode(err, "FEATURE_UNAVAILABLE") || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s: %v", c.says, err)
		}
		// Nor is a generation's egress opened through it.
		rec := Record{ServiceID: "svc_one", Generation: 1, Owner: "owner-a", Runtime: RuntimeConfig{Network: NetworkLoopback, Egress: "list api.example.com:443"}}
		if _, err := r.openEgress(ctx, rec); !hasCode(err, "FEATURE_UNAVAILABLE") {
			t.Errorf("%s: opened: %v", c.says, err)
		}
	}
}

// hasCode is whether an error is the runner's, with a code.
func hasCode(err error, code string) bool {
	var e *Error
	return errors.As(err, &e) && e.Code == code
}
