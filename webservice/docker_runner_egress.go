package webservice

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/yosukeno/pogo/webegress"
)

// A service that may reach outside (RuntimeConfig.Egress) keeps the network it
// has without that, which the gateway reaches it on, and gets a second one: a
// block of the website pool that is not internal, with nothing on it but the
// service (at the website address) and the deployment's egress gateway (at the
// address after it). Docker routes the service out through the block's first
// address, which Docker gives nobody; the egress gateway takes it, and a setup
// run in its network namespace sends every TCP connection and every DNS
// question that comes from the pool to its own ports, where it decides
// (docs/design/web-services-egress.md). Without the egress gateway there the
// service reaches nothing: nobody answers for that address.
//
// The gateway (the one that serves websites) is never put on an egress
// network: before Docker 28 a container's default route comes from the first of
// its networks that are not internal, by name, and the gateway has to keep its
// edge (soleWayOut). The egress gateway has the same need; its own network out
// is checked to come first.

const (
	roleEgressNetwork = "egress-network"
	roleEgressSetup   = "egress-setup"
	egressSuffix      = "-egress"
	// In the directory that the runner shares with the egress gateway.
	egressSocket = "admin.sock"
	egressToken  = "token"

	egressSetupTimeout = 30 * time.Second
	// How often a running gateway is asked what it was told, so that what it
	// lost is told again.
	egressCheckEvery = time.Minute
)

// egressState is what the runner remembers of the egress gateway.
type egressState struct {
	// mu: one setup at a time. Its rules are one table.
	mu sync.Mutex
	// state guards what follows.
	state sync.Mutex
	// setUp names the gateway (container and start) that was last set up: one
	// that starts again has lost its rules and the addresses it took.
	setUp string
	// told is what the gateway was told since, by service address.
	told    map[string]string
	checked time.Time
	client  *http.Client
	// seen is the gateway as it was last looked at, until seenUntil: a pass
	// over many services looks once.
	seen      egressGateway
	seenUntil time.Time
}

// DefaultEgressAdmin is where the runner finds the egress gateway's socket and
// token, unless it is told otherwise: the directory of the volume the two share.
const DefaultEgressAdmin = "/run/pogo-web-egress"

func normalizeEgress(o *DockerRunnerOptions) error {
	if o.EgressGateway == "" {
		if o.EgressAdmin != "" {
			return Fail("INVALID_RUNNER_CONFIG", "the egress gateway's administrative directory is given without the egress gateway")
		}
		return nil
	}
	if o.EgressAdmin == "" {
		o.EgressAdmin = DefaultEgressAdmin
	}
	if !runnerID.MatchString(strings.ReplaceAll(o.EgressGateway, ".", "_")) || strings.HasPrefix(o.EgressGateway, "-") {
		return Fail("INVALID_RUNNER_CONFIG", "the egress gateway must be named like a Docker container")
	}
	if !path.IsAbs(o.EgressAdmin) || path.Clean(o.EgressAdmin) != o.EgressAdmin {
		return Fail("INVALID_RUNNER_CONFIG", "the egress gateway's administrative directory must be an absolute path")
	}
	return nil
}

// validEgress checks a record's egress policy before any use of it.
func validEgress(c RuntimeConfig) error {
	if c.Egress == "" {
		return nil
	}
	if c.Network != NetworkLoopback {
		return Fail("INVALID_RUNNER_CONFIG", "only a service of the loopback layout may reach outside")
	}
	if _, err := webegress.ParsePolicy(c.Egress); err != nil {
		return Fail("INVALID_RUNNER_CONFIG", "invalid egress policy: "+err.Error())
	}
	return nil
}

func (r *DockerRunner) egressNetworkName(rec Record) string {
	name, _, _, _, _ := r.names(rec)
	return name + egressSuffix
}

func (r *DockerRunner) egressLabels(rec Record) map[string]string {
	labels := r.labels(rec, true)
	labels[roleLabel] = roleEgressNetwork
	return labels
}

// egressGateway is the egress gateway's container, checked.
type egressGateway struct {
	c dockerContainer
	// out is its network to the outside, and route the address it is routed
	// out through there.
	out   string
	route netip.Addr
}

func (g egressGateway) identity() string { return g.c.ID + "@" + g.c.State.StartedAt }

// egressGateway finds the egress gateway and checks that it has one way out of
// its own: one network that is not internal and not a service's.
func (r *DockerRunner) egressGateway(ctx context.Context) (egressGateway, error) {
	var g egressGateway
	if r.opts.EgressGateway == "" {
		return g, Fail("FEATURE_UNAVAILABLE", "this runner has no egress gateway")
	}
	err := r.request(ctx, "GET", "/containers/"+url.PathEscape(r.opts.EgressGateway)+"/json", nil, &g.c)
	if statusIs(err, 404) || err == nil && (!g.c.State.Running || g.c.ID == "") {
		return g, runnerUnavailable("the egress gateway does not run")
	}
	if err != nil {
		return g, err
	}
	if why := g.c.egressUnsafe(); why != "" {
		return g, Fail("FEATURE_UNAVAILABLE", "the egress gateway does not run as it must: "+why)
	}
	outs := 0
	for name, endpoint := range g.c.NetworkSettings.Networks {
		// Its services' networks are known by their names; only the others
		// are looked at.
		if strings.HasPrefix(name, r.opts.Prefix+"-") && strings.HasSuffix(name, egressSuffix) {
			continue
		}
		var n dockerGenerationNetwork
		if endpoint.NetworkID == "" || r.request(ctx, "GET", "/networks/"+url.PathEscape(endpoint.NetworkID), nil, &n) != nil {
			return g, runnerUnavailable("the egress gateway's networks cannot be read")
		}
		if n.Internal || n.Labels[roleLabel] == roleEgressNetwork && n.Labels[managedLabel] == "true" {
			continue
		}
		outs++
		g.out = name
		g.route, _ = netip.ParseAddr(endpoint.Gateway)
		if r.gatewayPriority() && endpoint.GwPriority <= 0 {
			return g, Fail("FEATURE_UNAVAILABLE", "the egress gateway's way out needs a positive gateway priority")
		}
	}
	if outs != 1 {
		return g, Fail("FEATURE_UNAVAILABLE", "the egress gateway needs exactly one network of its own that is not internal, its way out")
	}
	return g, nil
}

// egressUnsafe says what is wrong with how the egress gateway's container
// runs, if anything (docs/design/web-services-egress.md §3): in a network
// namespace of its own, which forwards no packet and takes none for one of its
// networks on another; and with no power over it, which the setup alone has,
// for a moment. The gateway checks the first and the last itself, as it
// starts; the runner does not set up one that is not so, nor puts it on any
// service's network.
func (c dockerContainer) egressUnsafe() string {
	h := c.HostConfig
	sysctl := func(name string) string {
		if value, ok := h.Sysctls[name]; ok {
			return value
		}
		return h.Sysctls[strings.ReplaceAll(name, ".", "/")]
	}
	user, _, _ := strings.Cut(c.Config.User, ":")
	switch {
	case h.Privileged:
		return "it is privileged"
	case len(h.CapAdd) > 0:
		return "it has capabilities added (" + strings.Join(h.CapAdd, ", ") + ")"
	case user == "" || user == "0" || user == "root":
		return "it runs as root"
	case h.NetworkMode == "host" || strings.HasPrefix(h.NetworkMode, "container:"):
		return "it has no network namespace of its own"
	case sysctl("net.ipv4.ip_forward") != "0":
		return "it needs the sysctl net.ipv4.ip_forward=0"
	case sysctl("net.ipv4.conf.all.rp_filter") != "1":
		return "it needs the sysctl net.ipv4.conf.all.rp_filter=1"
	}
	return ""
}

// lookedAtEgress is egressGateway, as it was a moment ago if it was looked at
// then: the runner's look over its services asks once.
func (r *DockerRunner) lookedAtEgress(ctx context.Context) (egressGateway, error) {
	r.egress.state.Lock()
	if time.Now().Before(r.egress.seenUntil) {
		g := r.egress.seen
		r.egress.state.Unlock()
		return g, nil
	}
	r.egress.state.Unlock()
	g, err := r.egressGateway(ctx)
	if err == nil {
		r.egress.state.Lock()
		r.egress.seen, r.egress.seenUntil = g, time.Now().Add(2*time.Second)
		r.egress.state.Unlock()
	}
	return g, err
}

// forgetEgressLook drops what lookedAtEgress keeps: the gateway was changed.
func (r *DockerRunner) forgetEgressLook() {
	r.egress.state.Lock()
	r.egress.seenUntil = time.Time{}
	r.egress.state.Unlock()
}

// ensureEgressNetwork makes a generation's egress network, or continues on the
// one an earlier attempt made.
func (r *DockerRunner) ensureEgressNetwork(ctx context.Context, rec Record) (websiteBlock, string, error) {
	name, labels := r.egressNetworkName(rec), r.egressLabels(rec)
	var n dockerGenerationNetwork
	err := r.request(ctx, "GET", "/networks/"+url.PathEscape(name), nil, &n)
	if statusIs(err, 404) {
		return r.createBlockNetwork(ctx, r.pool, "egress", name, labels, false)
	}
	if err != nil {
		return websiteBlock{}, "", err
	}
	if n.Name != name || n.ID == "" || !matchLabels(n.Labels, labels) {
		return websiteBlock{}, "", Fail("PERMISSION_DENIED", "egress network identity mismatch")
	}
	block, err := r.pool.egressLayout(n)
	return block, n.ID, err
}

// egressOpening is a generation's egress network, ready for its container.
type egressOpening struct {
	id    string
	block websiteBlock
}

// openEgress readies a generation's egress before its container is made: the
// network, the egress gateway on it and set up, and told what the service may
// reach. The service must not start before: it would take the missing route
// for one that is not there, for a while.
func (r *DockerRunner) openEgress(ctx context.Context, rec Record) (egressOpening, error) {
	g, err := r.egressGateway(ctx)
	if err != nil {
		return egressOpening{}, err
	}
	name := r.egressNetworkName(rec)
	if !r.gatewayPriority() && g.out >= name {
		return egressOpening{}, Fail("FEATURE_UNAVAILABLE", fmt.Sprintf("before Docker 28 the egress gateway's own network (%s) must come before %s by name: Docker routes it out of the first one", g.out, name))
	}
	block, id, err := r.ensureEgressNetwork(ctx, rec)
	if err != nil {
		return egressOpening{}, err
	}
	joined, err := r.joinEgress(ctx, g, id, name, block)
	if joined {
		r.forgetEgressLook()
	}
	if err != nil {
		return egressOpening{}, err
	}
	if err := r.setUpEgress(ctx, g, joined); err != nil {
		return egressOpening{}, err
	}
	if err := r.tellEgress(ctx, rec, block, true); err != nil {
		return egressOpening{}, err
	}
	return egressOpening{id: id, block: block}, nil
}

// joinEgress puts the egress gateway on an egress network, at its address
// there, and reports whether it was not on it before.
func (r *DockerRunner) joinEgress(ctx context.Context, g egressGateway, id, name string, block websiteBlock) (bool, error) {
	peer := block.egressPeer().String()
	if endpoint, on := g.c.NetworkSettings.Networks[name]; on {
		if endpoint.NetworkID != id || endpoint.IPAddress != "" && endpoint.IPAddress != peer {
			return false, Fail("PERMISSION_DENIED", "the egress gateway's endpoint on an egress network does not match")
		}
		return false, nil
	}
	// Docker gives it a new hardware address there whenever it starts it; the
	// setup tells the network where the first address is now.
	err := r.request(ctx, "POST", "/networks/"+id+"/connect", map[string]any{"Container": g.c.ID, "EndpointConfig": map[string]any{
		"GwPriority": 0, "IPAMConfig": map[string]any{"IPv4Address": peer},
	}}, nil)
	if err != nil && !statusIs(err, 403) && !statusIs(err, 409) {
		return false, err
	}
	return true, nil
}

// setUpEgress runs the egress gateway's setup in its network namespace, unless
// it is set up as it is: since it last started and on every network it is on.
func (r *DockerRunner) setUpEgress(ctx context.Context, g egressGateway, joined bool) error {
	r.egress.mu.Lock()
	defer r.egress.mu.Unlock()
	r.egress.state.Lock()
	done := r.egress.setUp == g.identity() && !joined
	r.egress.state.Unlock()
	if done {
		return nil
	}
	if len(g.c.Config.Entrypoint) == 0 || g.c.Image == "" {
		return Fail("FEATURE_UNAVAILABLE", "the egress gateway's container has no program to set it up with")
	}
	ctx, cancel := context.WithTimeout(ctx, egressSetupTimeout)
	defer cancel()
	name := r.opts.Prefix + "-egress-setup"
	labels := map[string]string{managedLabel: "true", "pogo.web.installation": r.opts.Installation, roleLabel: roleEgressSetup}
	if err := r.removeEgressSetup(ctx, name, labels); err != nil {
		return err
	}
	defer func() {
		cleanup, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		if err := r.removeEgressSetup(cleanup, name, labels); err != nil {
			r.logOnce("egress setup "+name, "web runner: the egress gateway's setup container was not removed: %v", err)
		}
	}()
	command := []string{"setup", "-website-pool", r.pool.String()}
	if g.route.IsValid() {
		command = append(command, "-out-gateway", g.route.String())
	}
	body := map[string]any{
		"Image": g.c.Image, "Entrypoint": g.c.Config.Entrypoint, "Cmd": command, "User": "0:0", "WorkingDir": "/", "Labels": labels,
		"HostConfig": map[string]any{
			"NetworkMode": "container:" + g.c.ID, "ReadonlyRootfs": true, "CapDrop": []string{"ALL"}, "CapAdd": []string{"NET_ADMIN", "NET_RAW"},
			"SecurityOpt": []string{"no-new-privileges:true"}, "Memory": 64 << 20, "NanoCpus": 1_000_000_000, "PidsLimit": 32,
			"Tmpfs":     map[string]string{"/run": "rw,nosuid,nodev,size=1m", "/tmp": "rw,nosuid,nodev,size=8m"},
			"LogConfig": map[string]any{"Type": "json-file", "Config": map[string]string{"max-size": "64k", "max-file": "1"}},
		},
	}
	if err := r.request(ctx, "POST", "/containers/create?name="+name, body, nil); err != nil {
		return err
	}
	if err := r.request(ctx, "POST", "/containers/"+name+"/start", nil, nil); err != nil {
		return err
	}
	if err := r.waitExit(ctx, name); err != nil {
		return err
	}
	var state dockerContainer
	if err := r.request(ctx, "GET", "/containers/"+name+"/json", nil, &state); err != nil {
		return err
	}
	if !matchLabels(state.Config.Labels, labels) || state.State.Running {
		return Fail("PERMISSION_DENIED", "the egress gateway's setup container is not the runner's")
	}
	if state.State.ExitCode != 0 {
		said := ""
		if res, err := r.long(ctx, "GET", "/containers/"+name+"/logs?stdout=1&stderr=1", nil, ""); err == nil {
			var output limitedBuffer
			_ = copyDockerLog(&output, res.Body)
			res.Body.Close()
			said = strings.TrimSpace(string(output.data))
		}
		return runnerUnavailable(fmt.Sprintf("the egress gateway could not be set up (%d): %.500s", state.State.ExitCode, said))
	}
	r.egress.state.Lock()
	if r.egress.setUp != g.identity() {
		r.egress.told = nil // it started again: it lost those too, unless it kept them
	}
	r.egress.setUp = g.identity()
	r.egress.state.Unlock()
	return nil
}

func (r *DockerRunner) removeEgressSetup(ctx context.Context, name string, labels map[string]string) error {
	var state dockerContainer
	err := r.request(ctx, "GET", "/containers/"+name+"/json", nil, &state)
	if statusIs(err, 404) {
		return nil
	}
	if err != nil {
		return err
	}
	if !matchLabels(state.Config.Labels, labels) {
		return Fail("PERMISSION_DENIED", "a container that is not the runner's has the name of the egress setup")
	}
	if err := r.request(ctx, "DELETE", "/containers/"+name+"?force=true&v=false", nil, nil); err != nil && !statusIs(err, 404) {
		return err
	}
	return nil
}

// egressService is what the egress gateway is told about a generation.
func (r *DockerRunner) egressService(rec Record, block websiteBlock) webegress.Service {
	return webegress.Service{Address: block.website.String(), Network: block.subnet.String(), ServiceID: rec.ServiceID, Generation: rec.Generation, Owner: digestID(rec.Owner), Unit: rec.Unit, Policy: rec.Runtime.Egress}
}

// egressMAC is the hardware address of a service on its egress network, the
// same whenever Docker starts it again: the egress gateway keeps it in its
// neighbour table, and an address that changed with a restart would leave the
// gateway's answers going nowhere until that entry expires. Docker takes one
// only when it makes the container (egressEndpoint). A locally administered
// address from the IPv4 one, apart from the 02:42 of older Docker.
func egressMAC(a netip.Addr) string {
	b := a.As4()
	return fmt.Sprintf("02:65:%02x:%02x:%02x:%02x", b[0], b[1], b[2], b[3])
}

// egressEndpoint is a service's endpoint on its egress network: the website
// address of the block, at a hardware address of its own.
func egressEndpoint(block websiteBlock) map[string]any {
	return map[string]any{"GwPriority": 0, "IPAMConfig": map[string]any{"IPv4Address": block.website.String()}, "MacAddress": egressMAC(block.website)}
}

func egressTold(s webegress.Service) string {
	return s.ServiceID + "\x00" + strconv.Itoa(s.Generation) + "\x00" + s.Network + "\x00" + s.Policy
}

// tellEgress tells the egress gateway what a generation may reach, unless it
// was told since it last started.
func (r *DockerRunner) tellEgress(ctx context.Context, rec Record, block websiteBlock, always bool) error {
	service := r.egressService(rec, block)
	r.egress.state.Lock()
	known := r.egress.told[service.Address] == egressTold(service)
	r.egress.state.Unlock()
	if known && !always {
		return nil
	}
	if err := r.egressCall(ctx, "PUT", webegress.PathServices+"/"+url.PathEscape(service.Address), service, nil); err != nil {
		return err
	}
	r.egress.state.Lock()
	if r.egress.told == nil {
		r.egress.told = map[string]string{}
	}
	r.egress.told[service.Address] = egressTold(service)
	r.egress.state.Unlock()
	return nil
}

// closeEgress takes a generation's egress network away: the egress gateway is
// told to forget the service and taken off it. Nothing is there once it is gone.
func (r *DockerRunner) closeEgress(ctx context.Context, rec Record) error {
	name := r.egressNetworkName(rec)
	var n dockerGenerationNetwork
	err := r.request(ctx, "GET", "/networks/"+url.PathEscape(name), nil, &n)
	if statusIs(err, 404) {
		return nil
	}
	if err != nil {
		return err
	}
	if n.ID == "" || !matchLabels(n.Labels, r.egressLabels(rec)) {
		return Fail("PERMISSION_DENIED", "egress network identity mismatch")
	}
	if block, err := r.pool.egressLayout(n); err == nil && r.opts.EgressGateway != "" {
		address := block.website.String()
		if err := r.egressCall(ctx, "DELETE", webegress.PathServices+"/"+url.PathEscape(address), nil, nil); err != nil {
			// The service is gone; what the gateway keeps of it reaches nothing.
			r.logOnce("egress forget "+address, "web runner: the egress gateway was not told to forget %s: %v", address, err)
		}
		r.egress.state.Lock()
		delete(r.egress.told, address)
		r.egress.state.Unlock()
	}
	var members struct{ Containers map[string]struct{} }
	if err := r.request(ctx, "GET", "/networks/"+n.ID, nil, &members); err != nil && !statusIs(err, 404) {
		return err
	}
	for container := range members.Containers {
		err := r.request(ctx, "POST", "/networks/"+n.ID+"/disconnect", map[string]any{"Container": container, "Force": true}, nil)
		if err != nil && !statusIs(err, 404) && !notConnected(err) {
			return err
		}
	}
	r.forgetEgressLook()
	if err := r.request(ctx, "DELETE", "/networks/"+n.ID, nil, nil); err != nil && !statusIs(err, 404) {
		return err
	}
	return nil
}

// restoreEgress brings back what a running generation's egress needs after the
// egress gateway was recreated, started again, or lost what it was told. It
// never makes a network: a generation without one reaches nothing until it is
// started again.
func (r *DockerRunner) restoreEgress(ctx context.Context, rec Record, c dockerContainer) error {
	if rec.Runtime.Egress == "" || !c.State.Running || !active(rec.State) || rec.State == "stopping" {
		return nil
	}
	if r.opts.EgressGateway == "" {
		r.logOnce("egress missing "+rec.ServiceID, "web runner: %s may reach outside, but this runner has no egress gateway", rec.ServiceID)
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, egressSetupTimeout)
	defer cancel()
	g, err := r.lookedAtEgress(ctx)
	if err != nil {
		// What needs the gateway reaches nothing meanwhile, which is safe.
		r.logOnce("egress gateway "+err.Error(), "web runner: egress gateway: %v", err)
		return nil
	}
	name := r.egressNetworkName(rec)
	var n dockerGenerationNetwork
	if err := r.request(ctx, "GET", "/networks/"+url.PathEscape(name), nil, &n); err != nil {
		if statusIs(err, 404) {
			return nil
		}
		return err
	}
	if n.ID == "" || !matchLabels(n.Labels, r.egressLabels(rec)) {
		return Fail("PERMISSION_DENIED", "egress network identity mismatch")
	}
	block, err := r.pool.egressLayout(n)
	if err != nil {
		return err
	}
	if !r.gatewayPriority() && g.out >= name {
		r.logOnce("egress order "+name, "web runner: before Docker 28 the egress gateway's own network (%s) must come before %s by name", g.out, name)
		return nil
	}
	joined, err := r.joinEgress(ctx, g, n.ID, name, block)
	if joined {
		r.forgetEgressLook()
	}
	if err != nil {
		return err
	}
	// The setup first: it needs no answer from the gateway, which may not be
	// listening yet after a start.
	if err := r.setUpEgress(ctx, g, joined); err != nil {
		return err
	}
	if err := r.checkEgressTold(ctx, g); err != nil {
		return err
	}
	return r.tellEgress(ctx, rec, block, false)
}

// checkEgressTold forgets, now and then, what the egress gateway no longer has,
// and, before Docker 28, whether it was set up if its route has moved: Docker
// may have given it a service's network as its way out.
func (r *DockerRunner) checkEgressTold(ctx context.Context, g egressGateway) error {
	r.egress.state.Lock()
	due := time.Since(r.egress.checked) >= egressCheckEvery
	if due {
		r.egress.checked = time.Now()
	}
	r.egress.state.Unlock()
	if !due {
		return nil
	}
	if !r.gatewayPriority() && g.route.IsValid() {
		var health webegress.Health
		if r.egressCall(ctx, "GET", webegress.PathHealth, nil, &health) == nil && health.Route != "" && health.Route != g.route.String() {
			r.logOnce("egress route "+health.Route, "web runner: the egress gateway went out through %s instead of %s; it is set up again", health.Route, g.route)
			r.egress.state.Lock()
			r.egress.setUp = ""
			r.egress.state.Unlock()
		}
	}
	var services []webegress.Service
	if err := r.egressCall(ctx, "GET", webegress.PathServices, nil, &services); err != nil {
		return err
	}
	has := map[string]string{}
	for _, s := range services {
		has[s.Address] = egressTold(s)
	}
	r.egress.state.Lock()
	for address, told := range r.egress.told {
		if has[address] != told {
			delete(r.egress.told, address)
		}
	}
	r.egress.state.Unlock()
	return nil
}

// EgressLog reads what the egress gateway logged for a service, of every
// generation of it.
func (r *DockerRunner) EgressLog(ctx context.Context, rec Record, limit int) (EgressLog, error) {
	if err := r.validate(rec); err != nil {
		return EgressLog{}, err
	}
	empty := EgressLog{LogPage: webegress.LogPage{Entries: []webegress.LogEntry{}}}
	if r.opts.EgressGateway == "" {
		return empty, nil
	}
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	var page webegress.LogPage
	query := url.Values{"service": {rec.ServiceID}, "limit": {strconv.Itoa(limit)}}
	if err := r.egressCall(ctx, "GET", webegress.PathLog+"?"+query.Encode(), nil, &page); err != nil {
		r.logOnce("egress log "+err.Error(), "web runner: the egress gateway's log could not be read: %v", err)
		return empty, nil
	}
	if page.Entries == nil {
		page.Entries = []webegress.LogEntry{}
	}
	return EgressLog{Available: true, LogPage: page}, nil
}

// EgressHealth asks the egress gateway how it is.
func (r *DockerRunner) EgressHealth(ctx context.Context) (webegress.Health, error) {
	var health webegress.Health
	if _, err := r.egressGateway(ctx); err != nil {
		return health, err
	}
	err := r.egressCall(ctx, "GET", webegress.PathHealth, nil, &health)
	return health, err
}

// egressCall asks the egress gateway's administrative interface.
func (r *DockerRunner) egressCall(ctx context.Context, method, endpoint string, body, out any) error {
	token, err := os.ReadFile(filepath.Join(r.opts.EgressAdmin, egressToken))
	if err != nil {
		return runnerUnavailable("the egress gateway's token cannot be read")
	}
	r.egress.state.Lock()
	if r.egress.client == nil {
		socket := filepath.Join(r.opts.EgressAdmin, egressSocket)
		r.egress.client = &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{Proxy: nil, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", socket)
		}}}
	}
	client := r.egress.client
	r.egress.state.Unlock()
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://egress"+endpoint, reader)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(string(token)))
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := client.Do(req)
	if err != nil {
		return runnerUnavailable("the egress gateway does not answer")
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode > 299 {
		said, _ := io.ReadAll(io.LimitReader(res.Body, 4<<10))
		return &Error{Code: "EGRESS_REFUSED", Message: fmt.Sprintf("the egress gateway refused %s %s (%d): %s", method, strings.SplitN(endpoint, "?", 2)[0], res.StatusCode, strings.TrimSpace(string(said)))}
	}
	if out == nil {
		_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 1<<20))
		return nil
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 8<<20)).Decode(out); err != nil {
		return errors.Join(runnerUnavailable("the egress gateway's answer cannot be read"), err)
	}
	return nil
}
