package web

import (
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
)

// ConfigureComputerGateway is opt-in even when another proxy is trusted for
// logins. The intended peer is Pogo's own gateway on an isolated network.
// Its router strips all forwarding headers before constructing the three
// fields checked here. HTTP is for a trusted LAN, never an Internet ingress.
func (o *ServerOptions) ConfigureComputerGateway(peer, authorities string) error {
	o.ComputerGatewayPeer, o.ComputerGatewayHosts = "", nil
	if peer == "" && authorities == "" {
		return nil
	}
	ip, err := netip.ParseAddr(peer)
	if err != nil || ip.Zone() != "" || !ip.IsPrivate() || ip.Is4In6() {
		return errors.New("POGO_COMPUTER_GATEWAY_PEER must be one private gateway IP")
	}
	hosts := make(map[string]bool)
	for _, value := range strings.Split(authorities, ",") {
		authority := strings.TrimSpace(value)
		host, port, err := net.SplitHostPort(authority)
		n, parseErr := strconv.ParseUint(port, 10, 16)
		if err != nil || parseErr != nil || n == 0 || strconv.FormatUint(n, 10) != port ||
			net.JoinHostPort(host, port) != authority || (host != "localhost" && !computerLANAddress(host)) {
			return errors.New("POGO_COMPUTER_GATEWAY_HOSTS must list private IP or localhost authorities with explicit ports")
		}
		hosts[authority] = true
	}
	o.ComputerGatewayPeer, o.ComputerGatewayHosts = ip.String(), hosts
	return nil
}

func computerLANAddress(value string) bool {
	ip, err := netip.ParseAddr(value)
	return err == nil && ip.Zone() == "" && !ip.Is4In6() && (ip.IsPrivate() || ip.IsLoopback())
}

func computerForwardingHeader(name string) bool {
	k := strings.ToLower(name)
	return k == "forwarded" || k == "x-real-ip" || strings.HasPrefix(k, "x-forwarded-")
}

func hasComputerForwarding(h http.Header) bool {
	for key := range h {
		if computerForwardingHeader(key) {
			return true
		}
	}
	return false
}

// Only called after the TCP peer has been matched. The public authority
// comes from the original Host, never from a caller-supplied forwarding hint.
func (o *ServerOptions) computerGatewayRequest(r *http.Request) bool {
	if !o.ComputerGatewayHosts[r.Host] {
		return false
	}
	for key := range r.Header {
		switch strings.ToLower(key) {
		case "x-forwarded-for", "x-forwarded-host", "x-forwarded-proto":
			if len(r.Header[key]) != 1 {
				return false
			}
		default:
			if computerForwardingHeader(key) {
				return false
			}
		}
	}
	if r.Header.Get("X-Forwarded-Host") != r.Host || r.Header.Get("X-Forwarded-Proto") != "http" ||
		!computerLANAddress(r.Header.Get("X-Forwarded-For")) {
		return false
	}
	for _, key := range []string{"Sec-Fetch-Site", "Origin", "Referer"} {
		if len(r.Header.Values(key)) > 1 {
			return false
		}
	}
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" && site != "none" {
		return false
	}
	if origin := r.Header.Values("Origin"); len(origin) != 0 && origin[0] != "http://"+r.Host {
		return false
	}
	if ref := r.Referer(); ref != "" {
		u, err := url.Parse(ref)
		if err != nil || u.Scheme != "http" || u.Host != r.Host || u.User != nil {
			return false
		}
	}
	return true
}
