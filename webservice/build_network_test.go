package webservice

import (
	"context"
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"testing"
)

// proxied is a runner whose builds may use the dependency proxy.
func proxied(t *testing.T, change func(*DockerRunnerOptions), entries ...string) (*DockerRunner, *fakeBuilds) {
	t.Helper()
	r, f := newFakeBuilds(t, func(o *DockerRunnerOptions) {
		o.DependencyProxy = "deps"
		if change != nil {
			change(o)
		}
	}, entries...)
	f.mu.Lock()
	f.proxy = &fakeProxy{id: "proxy-1", running: true}
	f.mu.Unlock()
	return r, f
}

func twoSteps(q *BuildRequest) {
	q.Steps = append([]BuildStep{{Toolchain: "go", Argv: []string{"go", "mod", "download"}}}, q.Steps...)
}

// A build is on a network of its own, where there is the proxy and nothing else.
func TestBuildReachesTheDependencyProxy(t *testing.T) {
	r, f := proxied(t, func(o *DockerRunnerOptions) { o.BuildPool = "10.199.0.0/24" })
	req := buildRequestOf(twoSteps)
	name := r.buildName(req.BuildID)
	network := name + "-net"
	var seen []string
	f.step = func(c *fakeBuildContainer) int {
		defer c.lock()()
		n := f.networks[network]
		if n == nil {
			t.Errorf("%s runs without its network", c.name)
			return 1
		}
		seen = append(seen, fmt.Sprint(c.host()["NetworkMode"], " ", mustJSON(t, c.body["NetworkingConfig"]), " ", mustJSON(t, n.members), " ", c.host()["ExtraHosts"], " ", c.host()["Dns"]))
		return 0
	}
	build := buildNow(t, r, req)
	if build.State != BuildSucceeded {
		t.Fatalf("%s", mustJSON(t, build))
	}
	var subnet string
	for _, entry := range f.made {
		if entry.labels[roleLabel] != roleBuildStep && entry.host()["NetworkMode"] != "none" {
			t.Errorf("%s is on %v", entry.name, entry.host()["NetworkMode"])
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(seen) != 2 || seen[0] != seen[1] {
		t.Fatalf("%v", seen)
	}
	for _, text := range strings.Fields(seen[0]) {
		if _, address, ok := strings.Cut(text, `"IPv4Address":"`); ok {
			subnet, _, _ = strings.Cut(address, `"`)
			break
		}
	}
	address, err := netip.ParseAddr(subnet)
	if err != nil || !netip.MustParsePrefix("10.199.0.0/24").Contains(address) || address.As4()[3]%8 != 2 {
		t.Errorf("a step is at %q", subnet)
	}
	// Which is what the proxy knows what the build asked for by.
	if build.StepAddress != subnet {
		t.Errorf("the runner says the steps were at %q", build.StepAddress)
	}
	proxy := address.Next().Next().String() // not one of those before it
	if want := network + ` {"EndpointsConfig":{"` + network + `":{"IPAMConfig":{"IPv4Address":"` + subnet + `"}}}} {"proxy-1":{"Aliases":["pogo-deps"],"GwPriority":0,"IPAMConfig":{"IPv4Address":"` + proxy + `"}}} [pogo-deps:` + proxy + `] [192.0.2.1]`; seen[0] != want {
		t.Errorf("got  %s\nwant %s", seen[0], want)
	}
	if len(f.networks) != 0 {
		t.Errorf("left %v", f.networks)
	}
	order := slices.DeleteFunc(slices.Clone(f.order), func(e string) bool {
		return !strings.Contains(e, "network") && !strings.Contains(e, "connect") && !strings.Contains(e, "-s0") && !strings.Contains(e, "-s1")
	})
	want := []string{"make network " + network, "connect proxy-1 " + network, "create " + name + "-s0", "start " + name + "-s0", "remove " + name + "-s0", "create " + name + "-s1", "start " + name + "-s1", "remove " + name + "-s1", "disconnect proxy-1 " + network, "remove network " + network}
	if !slices.Equal(order, want) {
		t.Errorf("got  %v\nwant %v", order, want)
	}
}

func TestBuildNetworkIsMadeForNobodyElse(t *testing.T) {
	r, f := proxied(t, nil)
	var made map[string]any
	var labels map[string]string
	f.step = func(c *fakeBuildContainer) int {
		// A look after the builds leaves one alone that runs.
		if err := r.ReconcileBuilds(context.Background()); err != nil {
			t.Error(err)
		}
		defer c.lock()()
		for _, n := range f.networks {
			made, labels = n.body, n.labels
		}
		return 0
	}
	req := buildRequestOf(nil)
	if build := buildNow(t, r, req); build.State != BuildSucceeded {
		t.Fatalf("%s", mustJSON(t, build))
	}
	if made["Internal"] != true || made["EnableIPv6"] != false || made["Driver"] != "bridge" || mustJSON(t, made["Options"]) != `{"com.docker.network.bridge.inhibit_ipv4":"true"}` {
		t.Errorf("%v", made)
	}
	if want := r.buildLabels(req, roleBuildNetwork); !matchLabels(labels, want) || len(labels) != len(want) {
		t.Errorf("%v", labels)
	}
	if subnet := netip.MustParsePrefix(fmt.Sprint(fakeSubnet(made))); !netip.MustParsePrefix(DefaultBuildPool).Contains(subnet.Addr()) || subnet.Bits() != 29 {
		t.Errorf("%s", subnet)
	}
}

func TestBuildsThatNeedNoNetworkHaveNone(t *testing.T) {
	for name, tc := range map[string]struct {
		runner func(t *testing.T) (*DockerRunner, *fakeBuilds)
		change func(*BuildRequest)
	}{
		"no proxy": {func(t *testing.T) (*DockerRunner, *fakeBuilds) { return newFakeBuilds(t, nil) }, nil},
		"no steps": {func(t *testing.T) (*DockerRunner, *fakeBuilds) {
			r, f := proxied(t, nil)
			f.mu.Lock()
			f.proxy = nil // nor does anybody ask for it
			f.mu.Unlock()
			return r, f
		}, func(q *BuildRequest) { q.Steps = nil }},
	} {
		t.Run(name, func(t *testing.T) {
			r, f := tc.runner(t)
			asked := []string{}
			f.mu.Lock()
			f.refuse = func(method, endpoint string) int {
				if strings.HasPrefix(endpoint, "/networks") || strings.HasPrefix(endpoint, "/containers/deps") {
					asked = append(asked, method+" "+endpoint)
				}
				return 0
			}
			f.mu.Unlock()
			req := buildRequestOf(tc.change)
			if build := buildNow(t, r, req); build.State != BuildSucceeded || build.StepAddress != "" {
				t.Fatalf("%s", mustJSON(t, build))
			}
			f.mu.Lock()
			defer f.mu.Unlock()
			if len(asked) != 0 {
				t.Errorf("%v", asked)
			}
			for _, c := range f.made {
				if c.host()["NetworkMode"] != "none" || c.body["NetworkingConfig"] != nil || c.host()["ExtraHosts"] != nil || c.host()["Dns"] != nil {
					t.Errorf("%s: %v %v", c.name, c.host(), c.body["NetworkingConfig"])
				}
			}
		})
	}
}

// Without the proxy such a build would fail in a way that looks like its own
// fault.
func TestBuildNeedsTheDependencyProxyThatIsConfigured(t *testing.T) {
	for name, tc := range map[string]struct {
		prepare func(f *fakeBuilds)
		code    string
	}{
		"there is none":      {func(f *fakeBuilds) { f.proxy = nil }, "RUNNER_UNAVAILABLE"},
		"it does not run":    {func(f *fakeBuilds) { f.proxy.running = false }, "RUNNER_UNAVAILABLE"},
		"no network is left": {func(f *fakeBuilds) { f.subnets = func(string) bool { return true } }, "NETWORK_POOL_EXHAUSTED"},
		"it cannot be put on the network": {func(f *fakeBuilds) {
			f.refuse = func(method, endpoint string) int {
				if strings.HasSuffix(endpoint, "/connect") {
					return 500
				}
				return 0
			}
		}, "RUNNER_UNAVAILABLE"},
		"the network is not as it was asked for": {func(f *fakeBuilds) {
			f.refuse = func(method, endpoint string) int {
				if method == "GET" && strings.Contains(endpoint, "/networks/net-") {
					for _, n := range f.networks {
						n.body["Options"] = map[string]any{}
					}
				}
				return 0
			}
		}, "PERMISSION_DENIED"},
	} {
		t.Run(name, func(t *testing.T) {
			r, f := proxied(t, func(o *DockerRunnerOptions) { o.BuildPool = "10.199.0.0/28" })
			f.mu.Lock()
			tc.prepare(f)
			f.mu.Unlock()
			req := buildRequestOf(nil)
			build := buildNow(t, r, req)
			if build.State != BuildFailed || build.Error == nil || build.Error.Code != tc.code || build.Error.Retryable != (tc.code == "RUNNER_UNAVAILABLE") {
				t.Fatalf("%s", mustJSON(t, build))
			}
			if build.Steps[0].State != BuildQueued {
				t.Errorf("%s", mustJSON(t, build.Steps))
			}
			f.mu.Lock()
			defer f.mu.Unlock()
			if len(f.networks) != 0 {
				t.Errorf("left %v", f.networks)
			}
			for _, c := range f.made {
				if c.labels[roleLabel] == roleBuildStep {
					t.Errorf("%s was made", c.name)
				}
			}
		})
	}
	// A network that others have is not taken, and the next one is.
	r, f := proxied(t, func(o *DockerRunnerOptions) { o.BuildPool = "10.199.0.0/28" })
	refused := ""
	f.mu.Lock()
	f.subnets = func(subnet string) bool {
		if refused == "" {
			refused = subnet
		}
		return subnet == refused
	}
	f.mu.Unlock()
	if build := buildNow(t, r, buildRequestOf(nil)); build.State != BuildSucceeded || refused == "" {
		t.Fatalf("%q %s", refused, mustJSON(t, build))
	}
}

// The proxy that was looked at is the one that is put there, and no other that
// takes its name meanwhile. Whoever is on the network when the build is over is
// taken off it.
func TestBuildNetworkGoesWithTheBuild(t *testing.T) {
	r, f := proxied(t, nil)
	f.step = func(c *fakeBuildContainer) int {
		c.update(func() {
			for _, n := range f.networks {
				n.members["somebody"] = map[string]any{}
			}
		})
		c.print("working\n")
		<-c.killed
		return 137
	}
	req := buildRequestOf(nil)
	createBuild(t, r, req)
	sendSource(t, r, req)
	soon(t, "working", func() bool { return buildLogText(t, r, req, 0) == "working\n" })
	if build, err := r.CancelBuild(context.Background(), req.BuildID); err != nil || build.State != BuildCancelled {
		t.Fatalf("%s %v", mustJSON(t, build), err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.networks) != 0 {
		t.Errorf("left %v", f.networks)
	}
}

// While its network may be there a build is not over.
func TestBuildIsNotOverBeforeItsNetworkIsGone(t *testing.T) {
	r, f := proxied(t, nil)
	times := 2
	f.mu.Lock()
	f.refuse = func(method, endpoint string) int {
		if method == "DELETE" && strings.HasPrefix(endpoint, "/networks/") && times > 0 {
			times--
			return 500
		}
		return 0
	}
	f.mu.Unlock()
	if build := buildNow(t, r, buildRequestOf(nil)); build.State != BuildSucceeded {
		t.Fatalf("%s", mustJSON(t, build))
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.networks) != 0 || times != 0 {
		t.Errorf("left %v, %d", f.networks, times)
	}
}

// A runner that was killed leaves the proxy on the networks of its builds.
func TestBuildNetworksOfAnEarlierRunnerAreRemoved(t *testing.T) {
	r, f := proxied(t, nil)
	f.step = func(c *fakeBuildContainer) int { c.print("began\n"); <-c.killed; return 137 }
	req := buildRequestOf(nil)
	createBuild(t, r, req)
	sendSource(t, r, req)
	soon(t, "running", func() bool { return buildLogText(t, r, req, 0) == "began\n" })
	f.mu.Lock()
	f.networks["foreign"] = &fakeBuildNetwork{id: "net-foreign", labels: map[string]string{managedLabel: "true", "pogo.web.installation": "another", buildLabel: "x", roleLabel: roleBuildNetwork}, members: map[string]map[string]any{}}
	f.networks["odd"] = &fakeBuildNetwork{id: "net-odd", labels: map[string]string{managedLabel: "true", "pogo.web.installation": "qa-install", buildLabel: "x", roleLabel: "something else"}, members: map[string]map[string]any{}}
	f.mu.Unlock()
	options := left(t, r)
	// Also where the next one has no proxy any more.
	options.DependencyProxy = ""
	next := f.runner(options)
	if err := next.ReconcileBuilds(context.Background()); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.networks[r.buildName(req.BuildID)+"-net"] != nil || f.networks["foreign"] == nil || f.networks["odd"] == nil {
		t.Errorf("%v", f.networks)
	}
}

func TestBuildNetworkThatIsAnothersIsLeftAlone(t *testing.T) {
	r, f := proxied(t, nil)
	name := r.buildName("bld_x") + "-net"
	for what, labels := range map[string]map[string]string{
		"installation": {managedLabel: "true", "pogo.web.installation": "another", buildLabel: "x", roleLabel: roleBuildNetwork},
		"role":         {managedLabel: "true", "pogo.web.installation": "qa-install", buildLabel: "x", roleLabel: "something else"},
		"manager":      {"pogo.web.installation": "qa-install", buildLabel: "x", roleLabel: roleBuildNetwork},
	} {
		f.mu.Lock()
		f.networks[name] = &fakeBuildNetwork{id: "net-" + name, labels: labels, members: map[string]map[string]any{"theirs": {}}}
		f.mu.Unlock()
		requireCode(t, r.removeBuildNetwork(context.Background(), name), "PERMISSION_DENIED")
		f.mu.Lock()
		if n := f.networks[name]; n == nil || len(n.members) != 1 {
			t.Errorf("another %s: %v", what, n)
		}
		f.mu.Unlock()
	}
	// Who leaves by itself meanwhile is no obstacle.
	f.mu.Lock()
	f.networks[name] = &fakeBuildNetwork{id: "net-" + name, labels: map[string]string{managedLabel: "true", "pogo.web.installation": "qa-install", buildLabel: "x", roleLabel: roleBuildNetwork}, members: map[string]map[string]any{"leaves": {}}}
	f.refuse = func(method, endpoint string) int {
		if strings.HasSuffix(endpoint, "/disconnect") {
			clear(f.networks[name].members)
		}
		return 0
	}
	f.mu.Unlock()
	if err := r.removeBuildNetwork(context.Background(), name); err != nil {
		t.Error(err)
	}
}

func TestBuildNetworkOptions(t *testing.T) {
	base, _ := newFakeBuilds(t, nil)
	for name, tc := range map[string]struct {
		change func(*DockerRunnerOptions)
		ok     bool
	}{
		"a proxy":                    {func(o *DockerRunnerOptions) { o.DependencyProxy = "pogo-web-deps" }, true},
		"a pool":                     {func(o *DockerRunnerOptions) { o.DependencyProxy, o.BuildPool = "x", "192.168.4.0/24" }, true},
		"no pool":                    {func(o *DockerRunnerOptions) { o.DependencyProxy, o.BuildPool = "x", "8.8.8.0/24" }, false},
		"not a pool":                 {func(o *DockerRunnerOptions) { o.BuildPool = "builds" }, false},
		"the websites' pool":         {func(o *DockerRunnerOptions) { o.DependencyProxy, o.BuildPool = "x", "10.213.0.0/16" }, false},
		"a part of the websites'":    {func(o *DockerRunnerOptions) { o.DependencyProxy, o.BuildPool = "x", "10.213.7.0/24" }, false},
		"more than the websites'":    {func(o *DockerRunnerOptions) { o.DependencyProxy, o.BuildPool = "x", "10.0.0.0/8" }, false},
		"the default is theirs":      {func(o *DockerRunnerOptions) { o.DependencyProxy, o.WebsitePool = "x", DefaultBuildPool }, false},
		"but nobody builds with one": {func(o *DockerRunnerOptions) { o.WebsitePool = DefaultBuildPool }, true},
		"a name that is none":        {func(o *DockerRunnerOptions) { o.DependencyProxy = "a/b" }, false},
		"an option":                  {func(o *DockerRunnerOptions) { o.DependencyProxy = "-x" }, false},
	} {
		options := base.opts
		options.BuildPool = ""
		tc.change(&options)
		_, err := NewDockerRunner(options)
		if tc.ok != (err == nil) {
			t.Errorf("%s: %v", name, err)
		}
		if !tc.ok {
			requireCode(t, err, "INVALID_RUNNER_CONFIG")
		}
	}
}
