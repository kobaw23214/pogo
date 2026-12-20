package webservice

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"log"
	"maps"
	"math/rand"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestWebsitePoolAcceptsOnlyAPrivateRange(t *testing.T) {
	for _, text := range []string{"10.213.0.0/16", "10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "192.168.40.0/24", "10.1.2.8/29"} {
		if _, err := parseWebsitePool(text); err != nil {
			t.Errorf("%s: %v", text, err)
		}
	}
	for _, text := range []string{
		"", "10.213.0.0", "pool", "fd00::/48", "::ffff:10.213.0.0/112",
		"10.213.0.1/16",                            // not the first address of its range
		"10.213.0.0/30",                            // too small for one website
		"10.0.0.0/7", "172.16.0.0/11", "0.0.0.0/0", // reaches outside the private range it starts in
		"8.8.8.0/24", "127.0.0.0/8", "169.254.0.0/16", "100.64.0.0/10", "224.0.0.0/8",
	} {
		_, err := parseWebsitePool(text)
		requireCode(t, err, "INVALID_RUNNER_CONFIG")
	}
	r, _ := newFakeDocker(t)
	if got := r.pool.String(); got != "10.213.0.0/16" {
		t.Errorf("default pool %s", got)
	}
	options := r.opts
	options.WebsitePool = "8.8.8.0/24"
	_, err := NewDockerRunner(options)
	requireCode(t, err, "INVALID_RUNNER_CONFIG")
}

func TestWebsitePoolBlocks(t *testing.T) {
	pool, err := parseWebsitePool("10.213.0.0/16")
	if err != nil {
		t.Fatal(err)
	}
	if pool.blocks() != 8192 {
		t.Fatalf("%d blocks", pool.blocks())
	}
	for i, want := range map[int]string{
		0:    "10.213.0.0/29 gateway 10.213.0.1 website 10.213.0.2 others 10.213.0.4/30",
		1:    "10.213.0.8/29 gateway 10.213.0.9 website 10.213.0.10 others 10.213.0.12/30",
		32:   "10.213.1.0/29 gateway 10.213.1.1 website 10.213.1.2 others 10.213.1.4/30",
		8191: "10.213.255.248/29 gateway 10.213.255.249 website 10.213.255.250 others 10.213.255.252/30",
	} {
		b := pool.block(i)
		if got := fmt.Sprintf("%s gateway %s website %s others %s", b.subnet, b.gateway, b.website, b.others); got != want {
			t.Errorf("block %d: %s, want %s", i, got, want)
		}
		back, ok := pool.parseBlock(b.subnet.String())
		if !ok || back != b {
			t.Errorf("block %d is not recognized from its subnet", i)
		}
	}
	for _, text := range []string{"10.214.0.0/29", "10.213.0.0/28", "10.213.0.0/30", "10.213.0.4/29", "172.29.0.0/16", "", "invalid Prefix"} {
		if _, ok := pool.parseBlock(text); ok {
			t.Errorf("%q taken for a block of the pool", text)
		}
	}
	tiny, _ := parseWebsitePool("10.1.2.8/29")
	if tiny.blocks() != 1 || tiny.block(0).website.String() != "10.1.2.10" {
		t.Errorf("smallest pool: %d blocks, %v", tiny.blocks(), tiny.block(0))
	}
}

func loopbackRecord() Record {
	rec := javaRecord()
	rec.Runtime = RuntimeConfig{InternalPort: 8080, CPUs: 1, MemoryMiB: 512, Network: NetworkLoopback}
	return rec
}

func startLoopback(t *testing.T, r *DockerRunner, rec Record) Record {
	t.Helper()
	instance, err := r.Start(context.Background(), Launch{Record: rec, Archive: jarArchive(t)})
	if err != nil {
		t.Fatal(err)
	}
	rec.Instance = instance
	return rec
}

func TestLoopbackLayoutOfAServicesNetwork(t *testing.T) {
	r, f := newServiceRunner(t)
	rec := startLoopback(t, r, loopbackRecord())
	_, network, _, _, _ := r.names(rec)
	f.mu.Lock()
	body := f.networkBodies[network]
	create := f.lastCreate
	connect := f.lastGatewayConnect
	f.mu.Unlock()
	config := body["IPAM"].(map[string]any)["Config"].([]any)[0].(map[string]any)
	block, ok := r.pool.parseBlock(config["Subnet"].(string))
	if !ok || config["Gateway"] != block.gateway.String() || config["IPRange"] != block.others.String() {
		t.Fatalf("address configuration %v", config)
	}
	options := body["Options"].(map[string]any)
	if body["Internal"] != true || body["Driver"] != "bridge" || body["EnableIPv6"] != false || len(options) != 1 || options["com.docker.network.bridge.inhibit_ipv4"] != "true" {
		t.Fatalf("network %v", body)
	}
	endpoint := create["NetworkingConfig"].(map[string]any)["EndpointsConfig"].(map[string]any)[network].(map[string]any)
	if endpoint["GwPriority"] != float64(0) || endpoint["IPAMConfig"].(map[string]any)["IPv4Address"] != block.website.String() {
		t.Fatalf("endpoint %v", endpoint)
	}
	// The gateway takes any other address, so a recreated one always fits.
	if len(connect["EndpointConfig"].(map[string]any)) != 1 {
		t.Fatalf("gateway endpoint %v", connect)
	}
	if rec.Instance.Upstream != block.website.String()+":8080" || rec.Instance.NetworkID == "" {
		t.Fatalf("instance %+v", rec.Instance)
	}
	// No outbound filter: everything the filter kept out is now unreachable.
	if controlJSON(t, r, f, rec, "config.json")["network"] != "loopback" {
		t.Fatal("the supervisor would still install the outbound filter")
	}
	host := create["HostConfig"].(map[string]any)
	if host["PortBindings"] != nil || host["ReadonlyRootfs"] != true || fmt.Sprint(host["CapAdd"]) != "[SETUID SETGID]" || fmt.Sprint(host["CapDrop"]) != "[ALL]" || fmt.Sprint(host["SecurityOpt"]) != "[no-new-privileges:true]" {
		t.Fatalf("isolation changed: %v", host)
	}
	if err := r.Stop(context.Background(), rec); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.networks) != 0 {
		t.Fatal("the network, and its part of the pool, was not given back")
	}
}

// A service that uses something new but not this layout keeps today's network
// and today's filter.
func TestServiceOutsideTheLoopbackLayoutKeepsTheOldNetworkAndTheFilter(t *testing.T) {
	r, f := newServiceRunner(t)
	rec := startLoopback(t, r, javaRecord())
	_, network, _, _, _ := r.names(rec)
	f.mu.Lock()
	body := f.networkBodies[network]
	endpoint := f.lastCreate["NetworkingConfig"].(map[string]any)["EndpointsConfig"].(map[string]any)[network].(map[string]any)
	f.mu.Unlock()
	if len(body) != 4 || body["Internal"] != true || body["IPAM"] != nil || body["Options"] != nil || len(endpoint) != 1 {
		t.Fatalf("network %v endpoint %v", body, endpoint)
	}
	if controlJSON(t, r, f, rec, "config.json")["network"] != nil {
		t.Fatal("outbound filter lost outside the loopback layout")
	}
}

func TestLoopbackTakesTheNextBlockThatDockerAccepts(t *testing.T) {
	r, f := newServiceRunner(t)
	options := r.opts
	options.WebsitePool = "10.50.0.0/27" // four blocks
	r, err := NewDockerRunner(options)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	f.mu.Lock()
	f.gatewayArgs = []string{"-website-pool", options.WebsitePool}
	f.mu.Unlock()
	subnets := map[string]bool{}
	for i := 0; i < 4; i++ {
		rec := loopbackRecord()
		rec.ServiceID = fmt.Sprintf("service-%d", i)
		rec = startLoopback(t, r, rec)
		_, network, _, _, _ := r.names(rec)
		f.mu.Lock()
		subnet := f.networkBodies[network]["IPAM"].(map[string]any)["Config"].([]any)[0].(map[string]any)["Subnet"].(string)
		f.mu.Unlock()
		subnets[subnet] = true
	}
	if len(subnets) != 4 {
		t.Fatalf("blocks given out twice: %v", subnets)
	}
	rec := loopbackRecord()
	rec.ServiceID = "service-too-many"
	_, err = r.Start(context.Background(), Launch{Record: rec, Archive: jarArchive(t)})
	requireCode(t, err, "NETWORK_POOL_EXHAUSTED")
	f.mu.Lock()
	creates, containers := f.creates, len(f.containers)
	f.mu.Unlock()
	if creates != 4 || containers != 4 {
		t.Fatalf("an exhausted pool left a container: %d %d", creates, containers)
	}
	// Stopping one returns its block.
	first := loopbackRecord()
	first.ServiceID = "service-0"
	if err := r.Stop(context.Background(), first); err != nil {
		t.Fatal(err)
	}
	rec.ServiceID = "service-after"
	startLoopback(t, r, rec)
}

func TestLoopbackNetworkFailuresOtherThanOverlapAreNotTriedAgain(t *testing.T) {
	r, f := newServiceRunner(t)
	f.mu.Lock()
	f.networkCreateErr = 500
	f.mu.Unlock()
	_, err := r.Start(context.Background(), Launch{Record: loopbackRecord(), Archive: jarArchive(t)})
	if !statusIs(err, 500) {
		t.Fatal(err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.networkCreates != 1 {
		t.Fatalf("%d attempts", f.networkCreates)
	}
}

// The outbound filter may go only if the network really has the layout. An
// engine that ignores the request must not leave a website on an open network.
func TestLoopbackRefusesANetworkThatDoesNotHaveTheLayout(t *testing.T) {
	for name, change := range map[string]func(map[string]any){
		"host keeps an address": func(b map[string]any) { delete(b, "Options") },
		"option not applied":    func(b map[string]any) { b["Options"] = map[string]any{inhibitIPv4: "false"} },
		"not internal":          func(b map[string]any) { b["Internal"] = false },
		"IPv6":                  func(b map[string]any) { b["EnableIPv6"] = true },
		"another driver":        func(b map[string]any) { b["Driver"] = "overlay" },
		"a subnet of its choosing": func(b map[string]any) {
			b["IPAM"] = map[string]any{"Config": []any{map[string]any{"Subnet": "172.31.0.0/16"}}}
		},
		"no subnet": func(b map[string]any) { delete(b, "IPAM") },
		"two subnets": func(b map[string]any) {
			b["IPAM"] = map[string]any{"Config": []any{map[string]any{"Subnet": "10.213.0.0/29"}, map[string]any{"Subnet": "10.213.0.8/29"}}}
		},
	} {
		t.Run(name, func(t *testing.T) {
			r, f := newServiceRunner(t)
			f.mu.Lock()
			f.networkChange = change
			f.mu.Unlock()
			_, err := r.Start(context.Background(), Launch{Record: loopbackRecord(), Archive: jarArchive(t)})
			if err == nil {
				t.Fatal("started on a network without the layout")
			}
			f.mu.Lock()
			defer f.mu.Unlock()
			if f.creates != 0 || len(f.networks) != 0 || len(f.gatewayNetworks) != 0 {
				t.Fatalf("left %d containers, networks %v, gateway on %v", f.creates, f.networks, f.gatewayNetworks)
			}
		})
	}
}

// A start that failed after the network was made is continued on it; a network
// that is not ours, or that has the wrong layout, is neither used nor removed.
func TestLoopbackReusesOnlyItsOwnNetwork(t *testing.T) {
	r, f := newServiceRunner(t)
	f.mu.Lock()
	f.initExit = 1
	f.mu.Unlock()
	rec := loopbackRecord()
	if _, err := r.Start(context.Background(), Launch{Record: rec, Archive: jarArchive(t)}); err == nil {
		t.Fatal("fixture did not fail")
	}
	_, network, _, _, _ := r.names(rec)
	f.mu.Lock()
	f.initExit = 0
	if f.networks[network] == nil {
		t.Fatal("fixture lost the network")
	}
	first := f.networkBodies[network]
	f.mu.Unlock()
	started := startLoopback(t, r, rec)
	f.mu.Lock()
	again := f.networkBodies[network]
	creates := f.networkCreates
	f.mu.Unlock()
	if creates != 1 || fmt.Sprint(first) != fmt.Sprint(again) || started.Instance.Upstream == "" {
		t.Fatalf("network made again: %d", creates)
	}
	for name, change := range map[string]func(*fakeDocker){
		"foreign label": func(f *fakeDocker) { f.networks[network]["pogo.web.owner"] = "foreign" },
		"older layout":  func(f *fakeDocker) { delete(f.networkBodies[network], "Options") },
		"outside the pool": func(f *fakeDocker) {
			f.networkBodies[network]["IPAM"] = map[string]any{"Config": []any{map[string]any{"Subnet": "10.99.0.0/29"}}}
		},
	} {
		t.Run(name, func(t *testing.T) {
			r, f := newServiceRunner(t)
			f.mu.Lock()
			f.initExit = 1
			f.mu.Unlock()
			_, _ = r.Start(context.Background(), Launch{Record: rec, Archive: jarArchive(t)})
			f.mu.Lock()
			f.initExit = 0
			change(f)
			f.mu.Unlock()
			_, err := r.Start(context.Background(), Launch{Record: rec, Archive: jarArchive(t)})
			requireCode(t, err, "PERMISSION_DENIED")
			f.mu.Lock()
			defer f.mu.Unlock()
			if f.creates != 0 || f.networks[network] == nil {
				t.Fatal("used or removed a network that is not this generation's")
			}
		})
	}
}

// The gateway may be put back only on a network that still keeps websites off
// the host and that the gateway's own rule covers.
func TestLoopbackGatewayRecoveryChecksTheLayout(t *testing.T) {
	for name, change := range map[string]func(*fakeDocker, string){
		"":             func(*fakeDocker, string) {},
		"older layout": func(f *fakeDocker, n string) { delete(f.networkBodies[n], "Options") },
		"IPv6":         func(f *fakeDocker, n string) { f.networkBodies[n]["EnableIPv6"] = true },
		"outside the pool": func(f *fakeDocker, n string) {
			f.networkBodies[n]["IPAM"] = map[string]any{"Config": []any{map[string]any{"Subnet": "10.99.0.0/29"}}}
		},
	} {
		t.Run("change "+name, func(t *testing.T) {
			r, f := newServiceRunner(t)
			rec := startLoopback(t, r, loopbackRecord())
			_, network, _, _, _ := r.names(rec)
			f.mu.Lock()
			f.gatewayID = "replacement-gateway"
			f.gatewayNetworks = map[string]int{}
			change(f, network)
			f.mu.Unlock()
			status, err := r.Inspect(context.Background(), rec)
			f.mu.Lock()
			_, attached := f.gatewayNetworks[network]
			f.mu.Unlock()
			if name == "" {
				if err != nil || !attached || !status.Running {
					t.Fatalf("gateway not restored: %+v %v", status, err)
				}
				return
			}
			if name == "outside the pool" {
				// Not a fault of this service: the pool was changed. It runs on,
				// unreachable, until it is started again.
				if err != nil || !status.Running {
					t.Fatalf("%+v %v", status, err)
				}
			} else {
				requireCode(t, err, "PERMISSION_DENIED")
			}
			if attached {
				t.Fatal("gateway attached to a network without the layout")
			}
		})
	}
}

// The gateway is what keeps websites of this layout off the main site. One that
// was not told to turn them away is not let on their network.
func TestLoopbackNeedsAGatewayThatTurnsWebsitesAway(t *testing.T) {
	for name, args := range map[string][]string{
		"an older gateway":    {"-listen", "0.0.0.0:19770"},
		"another pool":        {"-website-pool", "10.214.0.0/16"},
		"the rule turned off": {"-website-pool", ""},
		"no arguments":        nil,
	} {
		t.Run(name, func(t *testing.T) {
			r, f := newServiceRunner(t)
			f.mu.Lock()
			f.gatewayArgs = args
			f.mu.Unlock()
			_, err := r.Start(context.Background(), Launch{Record: loopbackRecord(), Archive: jarArchive(t)})
			requireCode(t, err, "FEATURE_UNAVAILABLE")
			if !strings.Contains(err.Error(), "-website-pool 10.213.0.0/16") {
				t.Errorf("what is missing is not named: %v", err)
			}
			f.mu.Lock()
			if f.creates+f.initCreates != 0 || len(f.networks)+len(f.volumes) != 0 || f.gatewayConnects != 0 {
				t.Fatalf("made %d containers, networks %v, volumes %v, %d connects", f.creates+f.initCreates, f.networks, f.volumes, f.gatewayConnects)
			}
			f.mu.Unlock()
			// A website of the old layout has its own filter.
			startWebsite(t, r, websiteRecord())
		})
	}
	r, f := newServiceRunner(t)
	startLoopback(t, r, loopbackRecord())
	f.mu.Lock()
	defer f.mu.Unlock()
	// By ID: another container that takes the name is not the one that was asked.
	if f.lastGatewayConnect["Container"] != f.gatewayID {
		t.Fatalf("connected %v", f.lastGatewayConnect)
	}
}

func TestGatewayArgumentsAreReadAsTheGatewayReadsThem(t *testing.T) {
	pool, _ := parseWebsitePool("10.213.0.0/16")
	for line, want := range map[string]bool{
		"-website-pool 10.213.0.0/16":  true,
		"--website-pool 10.213.0.0/16": true,
		"-website-pool=10.213.0.0/16":  true,
		"--website-pool=10.213.0.0/16": true,
		"-listen 0.0.0.0:19770 -allow-http -website-pool 10.213.0.0/16 -probe-ca _": true,
		"-browser-route-verified=false -website-pool 10.213.0.0/16":                 true,
		"-preview-domain _ -website-pool 10.213.0.0/16":                             true,
		"-website-pool 10.213.0.0/16 -website-pool 10.213.0.0/16":                   true,
		"":                                            false,
		"-website-pool":                               false,
		"-website-pool _":                             false,
		"-website-pool=":                              false,
		"-website-pool 10.213.0.0/17":                 false,
		"-website-pool 10.213.0.1/16":                 false,
		"-website-pool 010.213.0.0/16":                false,
		"-website-pools 10.213.0.0/16":                false,
		"website-pool 10.213.0.0/16":                  false,
		"---website-pool 10.213.0.0/16":               false,
		"-website-pool 10.213.0.0/16 -website-pool _": false, // the last one counts
		"-website-pool 10.213.0.0/16 -website-pool=10.214.0.0/16":             false,
		"-website-pool _ -website-pool 10.213.0.0/16":                         false, // not worth telling apart
		"-- -website-pool 10.213.0.0/16":                                      false, // no longer options
		"serve -website-pool 10.213.0.0/16":                                   false,
		"-allow-http serve -website-pool 10.213.0.0/16":                       false,
		"-listen 0.0.0.0:19770 serve -website-pool 10.213.0.0/16":             false,
		"-probe-ca -website-pool 10.213.0.0/16":                               false, // the value of another option
		"-c exec_pogo-web-gateway_-website-pool_10.213.0.0/16":                false,
		"-listen=0.0.0.0:19770 10.213.0.0/16 --website-pool=10.213.0.0/16":    false,
		"-website-pool 10.213.0.0/16 serve -website-pool 10.214.0.0/16":       true,
		"-allow-http=true -website-pool 10.213.0.0/16 -- -website-pool= none": true,
	} {
		args := strings.Fields(line)
		for i, arg := range args {
			if arg == "_" {
				args[i] = ""
			}
		}
		if got := pool.guardedBy(dockerContainer{Args: args}); got != want {
			t.Errorf("%q: %t", line, got)
		}
	}
}

// gatewayOptions are the options that the gateway's source declares, those that
// take no value and those that take one. Whatever declares one in a way that is
// not known here fails the test: it might be either.
func gatewayOptions(t *testing.T) (switches, valued map[string]bool) {
	t.Helper()
	// Where the name is among the arguments, of the functions that declare one.
	without := map[string]int{"Bool": 0, "BoolVar": 1, "BoolFunc": 0}
	with := map[string]int{"String": 0, "StringVar": 1, "Int": 0, "IntVar": 1, "Int64": 0, "Int64Var": 1, "Uint": 0, "UintVar": 1, "Uint64": 0, "Uint64Var": 1, "Float64": 0, "Float64Var": 1, "Duration": 0, "DurationVar": 1, "Func": 0, "TextVar": 1}
	harmless := []string{"Parse", "Parsed", "Args", "Arg", "NArg", "NFlag", "Usage", "PrintDefaults", "ErrHelp"}
	switches, valued = map[string]bool{}, map[string]bool{}
	var files []string
	for _, dir := range []string{"../cmd/pogo-web-gateway", "../internal/webgateway"} {
		found, err := filepath.Glob(dir + "/*.go")
		if err != nil || len(found) == 0 {
			t.Fatalf("%s: %v", dir, err)
		}
		files = append(files, found...)
	}
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		local := ""
		for _, spec := range file.Imports {
			if spec.Path.Value == `"flag"` {
				local = "flag"
				if spec.Name != nil {
					local = spec.Name.Name
				}
			}
		}
		if local == "" {
			continue
		}
		if local == "." || local == "_" {
			t.Errorf("%s imports flag as %s, which this test cannot read", name, local)
		}
		known := map[ast.Node]bool{}
		ast.Inspect(file, func(n ast.Node) bool {
			call, isCall := n.(*ast.CallExpr)
			if isCall {
				n = call.Fun
			}
			use, ok := n.(*ast.SelectorExpr)
			if !ok || known[use] {
				return true
			}
			if from, ok := use.X.(*ast.Ident); !ok || from.Name != local || from.Obj != nil {
				return true
			}
			known[use] = true
			list, at := switches, 0
			if i, ok := without[use.Sel.Name]; ok {
				at = i
			} else if i, ok := with[use.Sel.Name]; ok {
				list, at = valued, i
			} else {
				if !slices.Contains(harmless, use.Sel.Name) {
					t.Errorf("%s uses flag.%s: does it declare an option?", name, use.Sel.Name)
				}
				return true
			}
			if !isCall || len(call.Args) <= at {
				t.Errorf("%s uses flag.%s without calling it", name, use.Sel.Name)
				return true
			}
			literal, ok := call.Args[at].(*ast.BasicLit)
			if !ok || literal.Kind != token.STRING {
				t.Errorf("%s declares an option whose name is not written out", name)
				return true
			}
			option, _ := strconv.Unquote(literal.Value)
			list[option] = true
			return true
		})
	}
	return switches, valued
}

// The gateway is another program; which of its options take no value is known
// to the runner only by name. One that is missing here keeps every service of the
// loopback layout from starting.
func TestGatewaySwitchesAreTheGatewaysOwn(t *testing.T) {
	switches, valued := gatewayOptions(t)
	if !maps.Equal(switches, gatewaySwitches) {
		t.Errorf("the gateway's options without a value are %v; gatewaySwitches lists %v", slices.Sorted(maps.Keys(switches)), slices.Sorted(maps.Keys(gatewaySwitches)))
	}
	if !valued["website-pool"] || len(valued) < 10 {
		t.Errorf("the gateway's options with a value: %v", slices.Sorted(maps.Keys(valued)))
	}
}

// Whatever it is started with, the runner takes it as the gateway does.
func TestGatewayArgumentsAreReadLikeTheFlagPackageReadsThem(t *testing.T) {
	switches, valued := gatewayOptions(t)
	pool, _ := parseWebsitePool("10.213.0.0/16")
	names := slices.Sorted(maps.Keys(switches))
	names = append(names, "website-pool", "website-pool", "website-pool", "listen", "probe-ca", "unknown", "", "website-pools")
	values := []string{"10.213.0.0/16", "10.213.0.0/16", "10.213.0.0/16", "10.214.0.0/16", "", "true", "false", "x", "-", "--", "-website-pool", "=10.213.0.0/16"}
	random := rand.New(rand.NewSource(1))
	pick := func(list []string) string { return list[random.Intn(len(list))] }
	guarded, unguarded := 0, 0
	for range 50_000 {
		args := []string{}
		for range random.Intn(7) {
			switch option := strings.Repeat("-", 1+random.Intn(10)/4) + pick(names); random.Intn(3) {
			case 0:
				args = append(args, option)
			case 1:
				args = append(args, option+"="+pick(values))
			default:
				args = append(args, pick(values))
			}
		}
		var pools []string
		gateway := flag.NewFlagSet("gateway", flag.ContinueOnError)
		gateway.SetOutput(io.Discard)
		for name := range switches {
			gateway.Bool(name, false, "")
		}
		for name := range valued {
			gateway.Func(name, "", func(value string) error {
				if name == "website-pool" {
					pools = append(pools, value)
				}
				return nil
			})
		}
		if gateway.Parse(args) != nil {
			continue // it does not start
		}
		// Several are too odd to be told apart, unless they are all the same.
		want := len(pools) > 0 && !slices.ContainsFunc(pools, func(value string) bool { return value != pool.String() })
		if got := pool.guardedBy(dockerContainer{Args: args}); got != want {
			t.Fatalf("%q: %t, the gateway has %q", args, got, pools)
		}
		if want {
			guarded++
		} else {
			unguarded++
		}
	}
	if guarded < 200 || unguarded < 200 {
		t.Errorf("fixture: %d with the pool, %d without", guarded, unguarded)
	}
}

func TestLoopbackGatewayRecoverySkipsAGatewayThatDoesNotTurnWebsitesAway(t *testing.T) {
	var logged bytes.Buffer
	log.SetOutput(&logged)
	defer log.SetOutput(os.Stderr)
	r, f := newServiceRunner(t)
	rec := startLoopback(t, r, loopbackRecord())
	_, network, _, _, _ := r.names(rec)
	replace := func(id string, args ...string) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.gatewayID, f.gatewayArgs, f.gatewayNetworks = id, args, map[string]int{}
	}
	attached := func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		_, ok := f.gatewayNetworks[network]
		return ok
	}
	replace("older-gateway", "-listen", "0.0.0.0:19770")
	for range 3 {
		status, err := r.Inspect(context.Background(), rec)
		if err != nil || !status.Running || status.Instance != rec.Instance {
			t.Fatalf("%+v %v", status, err)
		}
		if err := r.ReconcileOwned(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if attached() {
		t.Fatal("a gateway without the rule was attached")
	}
	if lines := strings.Count(logged.String(), "-website-pool 10.213.0.0/16"); lines != 1 {
		t.Fatalf("%d lines in the log:\n%s", lines, logged.String())
	}
	replace("older-gateway-again")
	if _, err := r.Inspect(context.Background(), rec); err != nil || attached() || strings.Count(logged.String(), "-website-pool 10.213.0.0/16") != 2 {
		t.Fatalf("%v attached=%t\n%s", err, attached(), logged.String())
	}
	replace("new-gateway", "-website-pool", "10.213.0.0/16")
	if _, err := r.Inspect(context.Background(), rec); err != nil || !attached() {
		t.Fatalf("the right gateway was not attached: %v", err)
	}
	// A service whose gateway is withheld can still be stopped.
	replace("older-gateway")
	if err := r.Stop(context.Background(), rec); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.networks) != 0 || len(f.containers) != 0 {
		t.Fatalf("left networks %v, containers %v", f.networks, f.containers)
	}
}

// While Docker starts a container again it has no address; the route to it must
// not become an empty one.
func TestLoopbackAddressIsKnownWhileTheContainerIsDown(t *testing.T) {
	r, f := newServiceRunner(t)
	rec := startLoopback(t, r, loopbackRecord())
	name, _, _, _, _ := r.names(rec)
	f.mu.Lock()
	f.containers[name].Running = false
	f.mu.Unlock()
	status, err := r.Inspect(context.Background(), rec)
	if err != nil || status.Instance.Upstream != rec.Instance.Upstream {
		t.Fatalf("%+v %v, want %s", status.Instance, err, rec.Instance.Upstream)
	}
}

func TestCapabilitiesOfferTheLoopbackLayoutWithItsPool(t *testing.T) {
	r, _ := newServiceRunner(t)
	capabilities, err := r.Capabilities(context.Background())
	if err != nil || capabilities.WebsitePool != "10.213.0.0/16" || !capabilities.Has(FeatureLoopbackNetwork) {
		t.Fatalf("%+v %v", capabilities, err)
	}
	if body, _ := json.Marshal(capabilities); !strings.Contains(string(body), `"website_pool":"10.213.0.0/16"`) {
		t.Fatalf("%s", body)
	}
}

func TestPoolOverlapIsRecognized(t *testing.T) {
	for message, want := range map[string]bool{
		"invalid pool request: Pool overlaps with other one on this address space":                               true, // Docker 29
		"Pool overlaps with other one on this address space":                                                     true, // Docker 28
		"cannot create network a (br-a): conflicts with network b (br-b): networks have overlapping IPv4":        true,
		"network with name qa already exists":                                                                    false,
		"could not find an available, non-overlapping IPv4 address pool among the defaults to assign to the net": false,
	} {
		if got := poolOverlap(&dockerError{Status: http.StatusForbidden, Message: message}); got != want {
			t.Errorf("%q: %t", message, got)
		}
	}
	if poolOverlap(context.DeadlineExceeded) || poolOverlap(nil) {
		t.Error("not a Docker refusal")
	}
}
