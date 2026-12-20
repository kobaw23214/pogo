package webegress

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io/fs"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	api "github.com/yosukeno/pogo/webegress"
)

const (
	servicesFile = "services.json"
	answersFile  = "answers.json"
)

// loadServices takes back the services that the gateway was told about: the
// runner tells it again, but until then a service that runs reaches what it
// did.
func (g *Gateway) loadServices() error {
	data, err := os.ReadFile(filepath.Join(g.opts.StateDir, servicesFile))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var list []api.Service
	if err := json.Unmarshal(data, &list); err != nil {
		// Without them services reach nothing until the runner tells the
		// gateway again, which is safe.
		g.opts.Logf("pogo-web-egress: %s cannot be read, and the services in it are forgotten: %v", servicesFile, err)
		return nil
	}
	for _, s := range list {
		a, p, err := g.check(s)
		if err != nil {
			g.opts.Logf("pogo-web-egress: the service at %q is forgotten: %v", s.Address, err)
			continue
		}
		g.services[a] = newService(s, a, p)
	}
	return nil
}

func (g *Gateway) saveServices(list []api.Service) error {
	data, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	return writeFile(filepath.Join(g.opts.StateDir, servicesFile), append(data, '\n'))
}

// What is kept of the addresses that services were given, so that a service
// that keeps an address for a while is not turned away after the gateway
// started again.
type savedService struct {
	Address    string        `json:"address"`
	ServiceID  string        `json:"service_id"`
	Generation int           `json:"generation"`
	Answers    []savedAnswer `json:"answers"`
}

type savedAnswer struct {
	Address string    `json:"address"`
	Name    string    `json:"name"`
	Until   time.Time `json:"until"`
}

// saveAnswers keeps the addresses given, if they changed.
func (g *Gateway) saveAnswers(now time.Time) {
	g.mu.Lock()
	if !g.answersChanged {
		g.mu.Unlock()
		return
	}
	g.answersChanged = false
	var saved []savedService
	for _, s := range g.services {
		if s.policy.Mode != api.ModeList {
			continue
		}
		kept := savedService{Address: s.Address, ServiceID: s.ServiceID, Generation: s.Generation}
		for a, list := range s.answers {
			for _, x := range list {
				if now.Before(x.until) {
					kept.Answers = append(kept.Answers, savedAnswer{Address: a.String(), Name: x.name, Until: x.until.UTC()})
				}
			}
		}
		if len(kept.Answers) > 0 {
			saved = append(saved, kept)
		}
	}
	g.mu.Unlock()
	data, err := json.Marshal(saved)
	if err == nil {
		err = writeFile(filepath.Join(g.opts.StateDir, answersFile), append(data, '\n'))
	}
	if err != nil {
		g.mu.Lock()
		g.answersChanged = true
		g.mu.Unlock()
		g.oops("answers", "the addresses given to services cannot be kept: %v", err)
	}
}

// loadAnswers takes back what is still valid of the addresses given, for the
// generations that are still there.
func (g *Gateway) loadAnswers(now time.Time) {
	data, err := os.ReadFile(filepath.Join(g.opts.StateDir, answersFile))
	if err != nil {
		return
	}
	var saved []savedService
	if err := json.Unmarshal(data, &saved); err != nil {
		g.opts.Logf("pogo-web-egress: %s cannot be read: %v", answersFile, err)
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, kept := range saved {
		a, err := netip.ParseAddr(kept.Address)
		s := g.services[a]
		if err != nil || s == nil || s.ServiceID != kept.ServiceID || s.Generation != kept.Generation {
			continue
		}
		for _, x := range kept.Answers {
			given, err := netip.ParseAddr(x.Address)
			if err != nil || !given.Is4() || !now.Before(x.Until) || x.Until.After(now.Add(rememberAtMost)) {
				continue
			}
			s.remember(given, x.Name, x.Until, now)
		}
	}
}

// writeFile replaces a file whole, or not at all.
func writeFile(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+"-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if closed := f.Close(); err == nil {
		err = closed
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

// interfaceNetworks are the networks of the gateway's own interfaces.
func interfaceNetworks() ([]netip.Prefix, error) {
	addresses, err := net.InterfaceAddrs()
	if err != nil {
		return nil, err
	}
	var out []netip.Prefix
	for _, a := range addresses {
		if p, err := netip.ParsePrefix(a.String()); err == nil {
			out = append(out, netip.PrefixFrom(p.Addr().Unmap(), p.Bits()-unmappedBits(p)).Masked())
		}
	}
	return out, nil
}

// unmappedBits are the bits of a mapped IPv4 address's prefix that belong to
// the mapping.
func unmappedBits(p netip.Prefix) int {
	if p.Addr().Is4In6() {
		return 96
	}
	return 0
}

// hostNames are what Docker Desktop's names for the host mean, if they mean
// anything here: the deployment cannot know them.
func hostNames(ctx context.Context) []netip.Addr {
	var out []netip.Addr
	for _, name := range []string{"host.docker.internal", "gateway.docker.internal"} {
		addresses, err := net.DefaultResolver.LookupNetIP(ctx, "ip4", name)
		if err != nil {
			continue
		}
		for _, a := range addresses {
			out = append(out, a.Unmap())
		}
	}
	return out
}

func defaultRoute() string {
	data, err := os.ReadFile("/proc/net/route")
	if err != nil {
		return ""
	}
	return routeGateway(string(data))
}

// routeGateway is the address that the default route of a /proc/net/route
// goes through: of the one with the lowest metric, if there are several.
func routeGateway(table string) string {
	const up, gateway = 0x1, 0x2
	var best netip.Addr
	metric := -1
	for _, line := range strings.Split(table, "\n") {
		f := strings.Fields(line)
		if len(f) < 8 || f[1] != "00000000" || f[7] != "00000000" {
			continue
		}
		flags, err := strconv.ParseUint(f[3], 16, 16)
		if err != nil || flags&(up|gateway) != up|gateway {
			continue
		}
		via, err := strconv.ParseUint(f[2], 16, 32)
		if err != nil {
			continue
		}
		m, err := strconv.Atoi(f[6])
		if err != nil {
			continue
		}
		// The kernel writes the address as a number in the machine's order.
		var b [4]byte
		binary.NativeEndian.PutUint32(b[:], uint32(via))
		if metric < 0 || m < metric {
			best, metric = netip.AddrFrom4(b), m
		}
	}
	if !best.IsValid() {
		return ""
	}
	return best.String()
}
