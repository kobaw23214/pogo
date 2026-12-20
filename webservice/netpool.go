package webservice

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"log"
	"net/netip"
	"strings"
)

// DefaultWebsitePool is the range that the networks of the loopback layout come
// from (docs/design/web-services.md §3.2). The gateway has to be given the same
// one: it closes every connection that comes from it, unread.
const DefaultWebsitePool = "10.213.0.0/16"

// Docker then leaves the host without an address on the network. That, and the
// gateway's rule, are what stand in for the outbound filter of the old layout.
const inhibitIPv4 = "com.docker.network.bridge.inhibit_ipv4"

// noMasquerade is set false on a service's egress network.
const noMasquerade = "com.docker.network.bridge.enable_ip_masquerade"

const websiteBlockBits = 29

// privateRanges are the ranges a pool may lie in. The gateway routes to private
// addresses only, and a public range would hide part of the internet from it.
var privateRanges = []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8"), netip.MustParsePrefix("172.16.0.0/12"), netip.MustParsePrefix("192.168.0.0/16")}

// websitePool is a range cut into blocks of eight addresses, one per network.
type websitePool struct{ prefix netip.Prefix }

// websiteBlock is the address plan of one network.
type websiteBlock struct {
	subnet  netip.Prefix
	gateway netip.Addr   // named to Docker so that it is not chosen; nobody has it
	website netip.Addr   // fixed, so that it outlives restarts of the container, Docker and the host
	others  netip.Prefix // what Docker chooses from: the gateway's container
}

func parseWebsitePool(text string) (websitePool, error) {
	prefix, err := netip.ParsePrefix(text)
	if err == nil && prefix.Addr().Is4() && prefix == prefix.Masked() && prefix.Bits() <= websiteBlockBits {
		for _, private := range privateRanges {
			if prefix.Bits() >= private.Bits() && private.Contains(prefix.Addr()) {
				return websitePool{prefix}, nil
			}
		}
	}
	return websitePool{}, Fail("INVALID_RUNNER_CONFIG", "website pool must be a private IPv4 range of /29 or larger, such as "+DefaultWebsitePool)
}

func (p websitePool) String() string { return p.prefix.String() }

func (p websitePool) blocks() int { return 1 << (websiteBlockBits - p.prefix.Bits()) }

func (p websitePool) block(i int) websiteBlock {
	base := p.prefix.Addr().As4()
	first := binary.BigEndian.Uint32(base[:]) + uint32(i)<<(32-websiteBlockBits)
	at := func(n uint32) netip.Addr {
		var a [4]byte
		binary.BigEndian.PutUint32(a[:], first+n)
		return netip.AddrFrom4(a)
	}
	return websiteBlock{subnet: netip.PrefixFrom(at(0), websiteBlockBits), gateway: at(1), website: at(2), others: netip.PrefixFrom(at(4), websiteBlockBits+1)}
}

// parseBlock recognizes a block of the pool by its subnet.
func (p websitePool) parseBlock(subnet string) (websiteBlock, bool) {
	prefix, err := netip.ParsePrefix(subnet)
	if err != nil || prefix.Bits() != websiteBlockBits || prefix != prefix.Masked() || !p.prefix.Contains(prefix.Addr()) {
		return websiteBlock{}, false
	}
	base, first := p.prefix.Addr().As4(), prefix.Addr().As4()
	return p.block(int((binary.BigEndian.Uint32(first[:]) - binary.BigEndian.Uint32(base[:])) >> (32 - websiteBlockBits))), true
}

// loopbackBlock checks that a network has the loopback layout and returns its
// addresses. It is asked before a website is put on a network and before the
// gateway is: without the layout the missing outbound filter would expose the
// host or the gateway.
func (r *DockerRunner) loopbackBlock(n dockerGenerationNetwork) (websiteBlock, error) {
	return r.pool.layout(n, "website")
}

// layout checks that a network is one of the pool's, and made as they are: for
// nobody but who is put on it, and not for the host.
func (p websitePool) layout(n dockerGenerationNetwork, whose string) (websiteBlock, error) {
	if !n.loopbackLayout() {
		return websiteBlock{}, Fail("PERMISSION_DENIED", whose+" network does not have the loopback layout")
	}
	block, ok := p.parseBlock(n.IPAM.Config[0].Subnet)
	if !ok {
		return websiteBlock{}, Fail("PERMISSION_DENIED", whose+" network is not in the "+whose+" pool "+p.String())
	}
	return block, nil
}

// egressLayout checks a service's egress network: a block of the pool, made as
// the others are but not internal, so that Docker gives the service a default
// route through the block's first address.
func (p websitePool) egressLayout(n dockerGenerationNetwork) (websiteBlock, error) {
	if !(n.Driver == "bridge" && !n.Internal && !n.EnableIPv6 && n.Options[inhibitIPv4] == "true" && n.Options[noMasquerade] == "false" && len(n.IPAM.Config) == 1) {
		return websiteBlock{}, Fail("PERMISSION_DENIED", "egress network does not have the egress layout")
	}
	block, ok := p.parseBlock(n.IPAM.Config[0].Subnet)
	if !ok {
		return websiteBlock{}, Fail("PERMISSION_DENIED", "egress network is not in the website pool "+p.String())
	}
	return block, nil
}

// egressPeer is the egress gateway's own address on an egress network: in the
// block, outside the range Docker chooses from.
func (b websiteBlock) egressPeer() netip.Addr { return b.website.Next() }

func (p websitePool) overlaps(other websitePool) bool { return p.prefix.Overlaps(other.prefix) }

func (n dockerGenerationNetwork) loopbackLayout() bool {
	return n.Driver == "bridge" && n.Internal && !n.EnableIPv6 && n.Options[inhibitIPv4] == "true" && len(n.IPAM.Config) == 1
}

// errGatewayWithheld: the gateway is not put back on a website's network, which
// is no fault of the website's. It runs on, but nobody reaches it.
var errGatewayWithheld = errors.New("gateway withheld")

// mayRejoin decides whether the gateway may be put back on the network of a
// website of the loopback layout. A network cannot change, but the administrator
// may have changed the pool, or the gateway, since it was made.
func (r *DockerRunner) mayRejoin(network dockerGenerationNetwork, gateway dockerContainer) error {
	if !network.loopbackLayout() {
		return Fail("PERMISSION_DENIED", "website network does not have the loopback layout")
	}
	if _, ok := r.pool.parseBlock(network.IPAM.Config[0].Subnet); !ok {
		r.logOnce(network.ID, "web runner: network %s is outside the website pool %s; the gateway is not attached to it again until its service is started again", network.Name, r.pool)
		return errGatewayWithheld
	}
	if !r.pool.guardedBy(gateway) {
		r.logOnce(gateway.ID, "web runner: gateway container %.12s was not started with -website-pool %s; it is not attached to the networks of services that rely on it", gateway.ID, r.pool)
		return errGatewayWithheld
	}
	return nil
}

// logOnce writes one line about something that is found again at every look.
func (r *DockerRunner) logOnce(key, format string, args ...any) {
	r.usageMu.Lock()
	known := r.logged[key]
	if len(r.logged) > 1000 {
		clear(r.logged)
	}
	r.logged[key] = true
	r.usageMu.Unlock()
	if !known {
		log.Printf(format, args...)
	}
}

// createLoopbackNetwork makes the network of a website.
func (r *DockerRunner) createLoopbackNetwork(ctx context.Context, name string, labels map[string]string) (websiteBlock, string, error) {
	return r.createPoolNetwork(ctx, r.pool, "website", name, labels)
}

// createPoolNetwork makes an internal network of a pool.
func (r *DockerRunner) createPoolNetwork(ctx context.Context, pool websitePool, whose, name string, labels map[string]string) (websiteBlock, string, error) {
	return r.createBlockNetwork(ctx, pool, whose, name, labels, true)
}

// createBlockNetwork takes the first block that Docker accepts. Docker keeps
// the books: it refuses a block that any of its networks overlaps. The search
// starts at a place that differs by name, and so by generation or build, so that
// a block is seldom used again right after it was given back and runners that
// share a pool seldom meet. A network that is not internal is a service's egress
// network (docker_runner_egress.go): Docker routes its containers out through
// the first address of the block, which nobody has until the egress gateway
// takes it.
func (r *DockerRunner) createBlockNetwork(ctx context.Context, pool websitePool, whose, name string, labels map[string]string, internal bool) (websiteBlock, string, error) {
	sum := sha256.Sum256([]byte(name))
	total := pool.blocks()
	start := int(binary.BigEndian.Uint32(sum[:4]) % uint32(total))
	var created struct {
		ID string `json:"Id"`
	}
	options := map[string]string{inhibitIPv4: "true"}
	if !internal {
		// Nothing leaves it but through the egress gateway: should the host
		// ever forward for it, the host does not stand in for it either.
		options[noMasquerade] = "false"
	}
	for i := 0; ; i++ {
		if i == total {
			return websiteBlock{}, "", Fail(CodeNetworkPoolExhausted, fmt.Sprintf("every network of the %s pool %s is in use", whose, pool))
		}
		block := pool.block((start + i) % total)
		err := r.request(ctx, "POST", "/networks/create", map[string]any{
			"Name": name, "Driver": "bridge", "Internal": internal, "EnableIPv6": false, "Labels": labels,
			"IPAM":    map[string]any{"Driver": "default", "Config": []any{map[string]any{"Subnet": block.subnet.String(), "Gateway": block.gateway.String(), "IPRange": block.others.String()}}},
			"Options": options,
		}, &created)
		if err == nil {
			break
		}
		if !poolOverlap(err) {
			return websiteBlock{}, "", err
		}
	}
	// An engine may accept an option and not apply it.
	var network dockerGenerationNetwork
	err := r.request(ctx, "GET", "/networks/"+created.ID, nil, &network)
	var block websiteBlock
	if err == nil && internal {
		block, err = pool.layout(network, whose)
	} else if err == nil {
		block, err = pool.egressLayout(network)
	}
	if err != nil {
		if removed := r.request(ctx, "DELETE", "/networks/"+created.ID, nil, nil); removed != nil && !statusIs(removed, 404) {
			err = errors.Join(err, removed)
		}
		return websiteBlock{}, "", err
	}
	return block, network.ID, nil
}

// gatewaySwitches are the gateway's options that take no value.
var gatewaySwitches = map[string]bool{"allow-http": true, "allow-loopback-upstream": true, "browser-route-verified": true, "version": true}

// guardedBy reports whether a gateway's container was started with this pool.
// The gateway then closes every connection that comes from it, unread. What a
// container was started with does not change, and a gateway from before the
// option does not start with it.
func (p websitePool) guardedBy(gateway dockerContainer) bool {
	guarded := false
	// The way Go's flag package reads them. Whatever is not certain is a no.
	for args := gateway.Args; len(args) > 0; {
		name, isOption := strings.CutPrefix(args[0], "-")
		args = args[1:]
		if !isOption || name == "" || name == "-" {
			break // the rest are not options
		}
		name, value, hasValue := strings.Cut(strings.TrimPrefix(name, "-"), "=")
		if !hasValue && !gatewaySwitches[name] {
			if len(args) == 0 {
				return false
			}
			value, args = args[0], args[1:]
		}
		if name == "website-pool" {
			if value != p.String() {
				return false
			}
			guarded = true
		}
	}
	return guarded
}

// guardingGateway is the gateway that a website of the loopback layout may be
// given: without the rule, the missing outbound filter would open the main site
// to the website through it.
func (r *DockerRunner) guardingGateway(ctx context.Context) (dockerContainer, error) {
	gateway, err := r.configuredGateway(ctx)
	if err == nil && !r.pool.guardedBy(gateway) {
		err = Fail("FEATURE_UNAVAILABLE", fmt.Sprintf("the gateway container was not started with -website-pool %s; a service of this network layout needs a gateway that turns websites away", r.pool))
	}
	return gateway, err
}

func poolOverlap(err error) bool {
	var refused *dockerError
	if !errors.As(err, &refused) {
		return false
	}
	message := strings.ToLower(refused.Message)
	return strings.Contains(message, "pool overlaps") || strings.Contains(message, "networks have overlapping")
}
