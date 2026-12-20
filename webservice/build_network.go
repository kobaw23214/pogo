package webservice

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/netip"
	"net/url"
	"strings"
)

// Where a site has a dependency proxy, the steps of each build are on a network
// of their own with it, and with nothing else: the host has no address there,
// there is no way out of it, and no name is known on it but the proxy's. The
// proxy is on the networks of all builds that run. It is trusted; what it offers
// there it offers to whatever a project may run.
const (
	// DefaultBuildPool is the range that these networks come from. It must not
	// overlap the websites': a step is not one of them.
	DefaultBuildPool = "10.212.0.0/16"

	dependencyHost = "pogo-deps" // the proxy's name on them

	// noNameserver is nobody's address (RFC 5737). Docker answers for the names on
	// a network; it does not pass on the others from one that is internal, but not
	// every version of it has always been so careful.
	noNameserver = "192.0.2.1"
)

// buildNetwork is the network of a build's steps. The zero value is none.
type buildNetwork struct {
	name  string
	step  netip.Addr // of the one that runs
	proxy netip.Addr
}

func normalizeBuildNetwork(o *DockerRunnerOptions, websites websitePool) (websitePool, error) {
	if o.BuildPool == "" {
		o.BuildPool = DefaultBuildPool
	}
	pool, err := parseWebsitePool(o.BuildPool)
	if err != nil {
		return pool, Fail("INVALID_RUNNER_CONFIG", "build pool must be a private IPv4 range of /29 or larger, such as "+DefaultBuildPool)
	}
	if o.DependencyProxy == "" {
		return pool, nil
	}
	if !runnerID.MatchString(strings.ReplaceAll(o.DependencyProxy, ".", "_")) || strings.HasPrefix(o.DependencyProxy, "-") {
		return pool, Fail("INVALID_RUNNER_CONFIG", "the dependency proxy must be named like a Docker container")
	}
	if pool.overlaps(websites) {
		return pool, Fail("INVALID_RUNNER_CONFIG", "the build pool "+pool.String()+" overlaps the website pool "+websites.String())
	}
	return pool, nil
}

// dependencyProxy is the container of the proxy, if it runs. Without it a build
// would fail in a way that looks like its own fault.
func (r *DockerRunner) dependencyProxy(ctx context.Context) (dockerContainer, error) {
	var c dockerContainer
	err := r.request(ctx, "GET", "/containers/"+url.PathEscape(r.opts.DependencyProxy)+"/json", nil, &c)
	if statusIs(err, 404) || err == nil && (!c.State.Running || c.ID == "") {
		return c, runnerUnavailable("the dependency proxy does not run")
	}
	return c, err
}

// openBuildNetwork makes the network of a build's steps and puts the proxy on it.
func (r *DockerRunner) openBuildNetwork(ctx context.Context, req BuildRequest) (buildNetwork, error) {
	if r.opts.DependencyProxy == "" {
		return buildNetwork{}, nil
	}
	proxy, err := r.dependencyProxy(ctx)
	if err != nil {
		return buildNetwork{}, err
	}
	name := r.buildName(req.BuildID) + "-net"
	block, id, err := r.createPoolNetwork(ctx, r.buildPool, "build", name, r.buildLabels(req, roleBuildNetwork))
	if err != nil {
		return buildNetwork{}, err
	}
	network := buildNetwork{name: name, step: block.website, proxy: block.others.Addr()}
	// By its ID, and not another that has taken its name since.
	err = r.request(ctx, "POST", "/networks/"+id+"/connect", map[string]any{"Container": proxy.ID, "EndpointConfig": map[string]any{
		"Aliases": []string{dependencyHost}, "GwPriority": 0, "IPAMConfig": map[string]any{"IPv4Address": network.proxy.String()},
	}}, nil)
	return network, err
}

// removeBuildNetwork takes whoever is on the network of a build off it, and
// removes it.
func (r *DockerRunner) removeBuildNetwork(ctx context.Context, name string) error {
	var n struct {
		ID         string `json:"Id"`
		Labels     map[string]string
		Containers map[string]struct{}
	}
	err := r.request(ctx, "GET", "/networks/"+url.PathEscape(name), nil, &n)
	if statusIs(err, 404) {
		return nil
	}
	if err != nil {
		return err
	}
	if n.Labels[managedLabel] != "true" || n.Labels["pogo.web.installation"] != r.opts.Installation || n.Labels[roleLabel] != roleBuildNetwork || n.ID == "" {
		return Fail("PERMISSION_DENIED", "the network of a build is another's")
	}
	for container := range n.Containers {
		err := r.request(ctx, "POST", "/networks/"+n.ID+"/disconnect", map[string]any{"Container": container, "Force": true}, nil)
		if err != nil && !statusIs(err, 404) && !notConnected(err) {
			return err
		}
	}
	if err := r.request(ctx, "DELETE", "/networks/"+n.ID, nil, nil); err != nil && !statusIs(err, 404) {
		return err
	}
	return nil
}

// sweepBuildNetworks removes the networks of builds that are over. There may be
// some although no proxy is configured any more.
func (r *DockerRunner) sweepBuildNetworks(ctx context.Context, live func(id string) bool) error {
	query, _ := json.Marshal(map[string][]string{"label": {managedLabel + "=true", "pogo.web.installation=" + r.opts.Installation, roleLabel + "=" + roleBuildNetwork}})
	var networks []struct {
		Name   string
		Labels map[string]string
	}
	if err := r.request(ctx, "GET", "/networks?filters="+url.QueryEscape(string(query)), nil, &networks); err != nil {
		return err
	}
	var failures []error
	for _, n := range networks {
		if !live(n.Labels[buildLabel]) {
			if err := r.removeBuildNetwork(ctx, n.Name); err != nil {
				log.Printf("web build: network %s could not be removed: %v", n.Name, err)
				failures = append(failures, err)
			}
		}
	}
	return errors.Join(failures...)
}
