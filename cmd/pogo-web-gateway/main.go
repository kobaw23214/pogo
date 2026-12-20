// pogo-web-gateway is the opt-in shared TCP gateway. It does not control Docker;
// its management plane is a private Unix socket shared only with Pogo Manager.
package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/yosukeno/pogo/internal/buildinfo"
	"github.com/yosukeno/pogo/internal/webgateway"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "pogo-web-gateway:", err)
		os.Exit(1)
	}
}

func run() error {
	listen := flag.String("listen", "0.0.0.0:19770", "shared HTTP/TURN TCP listener")
	mainUpstream := flag.String("main-upstream", "http://pogo:7777", "fixed private Pogo HTTP origin")
	mainHosts := flag.String("main-hosts", "", "comma-separated exact public Pogo authorities; one reached through another machine's port forward keeps that port")
	publicOrigin := flag.String("public-origin", "", "canonical public Pogo origin, including external port")
	previewMode := flag.String("preview-mode", "subdomain", "preview routing: subdomain or path (private HTTP IP/localhost supported)")
	previewDomain := flag.String("preview-domain", "", "wildcard preview DNS domain, excluding the grant label")
	previewListen := flag.String("preview-listen", "", "optional separate path website listener, for example 0.0.0.0:19771")
	previewOrigin := flag.String("preview-origin", "", "canonical website origin; defaults to the public scheme/hostname and preview listener port")
	previewProbeAddress := flag.String("preview-probe-address", "", "private website self-probe address; defaults to 127.0.0.1 and the preview listener port")
	websitePool := flag.String("website-pool", "", "private IPv4 network that website networks are cut from, for example 10.213.0.0/16; its peers are disconnected from both public listeners")
	turnAddress := flag.String("turn-address", "pogo:7777", "fixed private plaintext Pogo shared TURN listener")
	adminSocket := flag.String("admin-socket", "/run/pogo-gateway/admin/control.sock", "private management Unix socket")
	statePath := flag.String("state-path", "", "private durable access state; defaults to gateway-state.json beside the admin socket")
	certFile := flag.String("tls-cert", "", "PEM certificate including main and wildcard preview names")
	keyFile := flag.String("tls-key", "", "PEM private key; never supplied to applications")
	allowHTTP := flag.Bool("allow-http", false, "explicit permission for plaintext public origin (path mode requires private IP/localhost)")
	allowLoopback := flag.Bool("allow-loopback-upstream", false, "explicit local QA mode: allow loopback runtime addresses")
	browserRouteVerified := flag.Bool("browser-route-verified", false, "administrator assertion: the configured native browser page/API/WebSocket route was actually verified")
	probeAddress := flag.String("probe-address", "", "optional private address for self-probes; public Host/SNI are preserved")
	probeCA := flag.String("probe-ca", "", "optional PEM CA used to verify public self-probe TLS")
	// The runner reads these from the container's arguments (webservice/netpool.go):
	// an option without a value has to be added to its gatewaySwitches, which its
	// tests check.
	version := flag.Bool("version", false, "print the version and exit")
	flag.Parse()
	if *version {
		fmt.Println(buildinfo.Current().Version)
		return nil
	}
	if *previewMode != "subdomain" && *previewMode != "path" {
		return errors.New("preview mode must be subdomain or path")
	}
	sitePool, err := webgateway.ParseWebsitePool(*websitePool, log.New(os.Stderr, "pogo-web-gateway: ", log.LstdFlags).Printf)
	if err != nil {
		return err
	}
	derivedOrigin, derivedProbe, err := previewAddresses(*previewMode, *previewListen, *previewOrigin, *previewProbeAddress, *publicOrigin)
	if err != nil {
		return err
	}
	*previewOrigin = derivedOrigin
	mainURL, err := url.Parse(*mainUpstream)
	if err != nil || mainURL.Host != *turnAddress || mainURL.Scheme != "http" {
		return errors.New("main upstream and TURN address must name the same private plaintext Pogo listener")
	}
	publicURL, err := url.Parse(*publicOrigin)
	if err != nil {
		return errors.New("invalid public origin")
	}
	var tlsConfig *tls.Config
	if publicURL.Scheme == "https" {
		if *certFile == "" || *keyFile == "" {
			return errors.New("HTTPS requires explicit certificate and key")
		}
		certificate, err := tls.LoadX509KeyPair(*certFile, *keyFile)
		if err != nil {
			return errors.New("unable to load gateway certificate")
		}
		leaf, err := x509.ParseCertificate(certificate.Certificate[0])
		if err != nil {
			return errors.New("unable to parse gateway certificate")
		}
		if err := validateCertificateNames(leaf, publicURL.Hostname(), *previewDomain, *previewMode); err != nil {
			return err
		}
		if *previewOrigin != "" {
			previewURL, _ := url.Parse(*previewOrigin)
			if leaf.VerifyHostname(previewURL.Hostname()) != nil {
				return errors.New("certificate must cover the public preview hostname or IP")
			}
		}
		tlsConfig = &tls.Config{Certificates: []tls.Certificate{certificate}, MinVersion: tls.VersionTLS12}
	} else if publicURL.Scheme != "http" || !*allowHTTP || *certFile != "" || *keyFile != "" {
		return errors.New("plaintext HTTP requires explicit -allow-http and no TLS files")
	}
	// Self-probes use distinct short-lived grant hosts. Never retain a pool
	// entry per host on the same listener that serves normal browser traffic.
	transport := &http.Transport{Proxy: nil, DisableKeepAlives: true, MaxIdleConns: 4, MaxIdleConnsPerHost: 1, IdleConnTimeout: 5 * time.Second}
	defer transport.CloseIdleConnections()
	probeTarget := *probeAddress
	if *previewListen != "" {
		probeTarget = derivedProbe
	}
	if probeTarget != "" {
		if host, port, err := net.SplitHostPort(probeTarget); err != nil || host == "" || port == "" {
			return errors.New("invalid private probe address")
		}
		transport.DialContext = func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, "tcp", probeTarget)
		}
	}
	if *probeCA != "" {
		data, err := os.ReadFile(*probeCA)
		if err != nil {
			return errors.New("unable to load probe CA")
		}
		pool, err := x509.SystemCertPool()
		if err != nil {
			pool = x509.NewCertPool()
		}
		if !pool.AppendCertsFromPEM(data) {
			return errors.New("invalid probe CA")
		}
		transport.TLSClientConfig = &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
	}
	if *statePath == "" {
		*statePath = filepath.Join(filepath.Dir(*adminSocket), "gateway-state.json")
	}
	router, err := webgateway.NewRouter(webgateway.RouterOptions{MainUpstream: *mainUpstream, MainHosts: strings.Split(*mainHosts, ","), PublicOrigin: *publicOrigin, PreviewOrigin: *previewOrigin, PreviewDomain: *previewDomain, PreviewMode: *previewMode, AllowInsecureHTTP: *allowHTTP, AllowLoopbackUpstream: *allowLoopback, BrowserURLVerified: *browserRouteVerified, StatePath: *statePath, WebsitePool: sitePool, ProbeClient: &http.Client{Transport: transport, Timeout: 3 * time.Second}})
	if err != nil {
		return err
	}
	defer router.Close()
	listener, err := listenPublic(*listen, sitePool)
	if err != nil {
		return err
	}
	entry, err := webgateway.New(listener, webgateway.Config{TURNAddress: *turnAddress, TLSConfig: tlsConfig})
	if err != nil {
		listener.Close()
		return err
	}
	defer entry.Close()
	admin, err := webgateway.ListenAdmin(*adminSocket, router)
	if err != nil {
		return err
	}
	defer admin.Close()
	server := gatewayHTTPServer(entry.HTTPHandler(router.Handler()))
	server.ConnContext = entry.ConnContext
	defer server.Close()
	var previewServer *http.Server
	var previewListener net.Listener
	if *previewListen != "" {
		previewListener, err = listenPublic(*previewListen, sitePool)
		if err != nil {
			return err
		}
		previewListener = &limitedListener{Listener: previewListener, slots: make(chan struct{}, 256)}
		if tlsConfig != nil {
			previewListener = tls.NewListener(previewListener, tlsConfig.Clone())
		}
		defer previewListener.Close()
		previewServer = gatewayHTTPServer(router.PreviewHandler())
		defer previewServer.Close()
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	served := make(chan error, 2)
	go func() { served <- server.Serve(entry.HTTPListener()) }()
	if previewServer != nil {
		go func() { served <- previewServer.Serve(previewListener) }()
	}
	select {
	case err := <-served:
		if errors.Is(err, http.ErrServerClosed) || errors.Is(err, net.ErrClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
	}
	admin.Close()
	shutdown, cancelShutdown := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelShutdown()
	if previewServer == nil {
		if err := server.Shutdown(shutdown); err != nil {
			return server.Close()
		}
		return nil
	}
	// Both servers start draining together, sharing the shutdown deadline.
	stopped := make(chan error, 2)
	go func() { stopped <- server.Shutdown(shutdown) }()
	go func() { stopped <- previewServer.Shutdown(shutdown) }()
	var shutdownErr error
	for range 2 {
		shutdownErr = errors.Join(shutdownErr, <-stopped)
	}
	return shutdownErr
}

// listenTCP is replaced by tests that connect from addresses they do not own.
var listenTCP = net.Listen

// listenPublic opens everything the gateway listens on except the private
// management socket, so there is no other listener for a website to try.
func listenPublic(address string, pool *webgateway.WebsitePool) (net.Listener, error) {
	listener, err := listenTCP("tcp", address)
	if err != nil {
		return nil, err
	}
	return pool.Guard(listener), nil
}

func previewAddresses(mode, listen, origin, probe, publicOrigin string) (string, string, error) {
	if listen == "" {
		if origin != "" || probe != "" {
			return "", "", errors.New("preview origin and probe address require -preview-listen")
		}
		return "", "", nil
	}
	if mode != "path" {
		return "", "", errors.New("separate preview listener requires path mode")
	}
	_, port, err := net.SplitHostPort(listen)
	number, portErr := strconv.Atoi(port)
	if err != nil || portErr != nil || number < 1 || number > 65535 {
		return "", "", errors.New("invalid preview listener address")
	}
	public, err := url.Parse(publicOrigin)
	if err != nil || public.Hostname() == "" || (public.Scheme != "http" && public.Scheme != "https") {
		return "", "", errors.New("invalid public origin")
	}
	if origin == "" {
		origin = (&url.URL{Scheme: public.Scheme, Host: net.JoinHostPort(public.Hostname(), port)}).String()
	}
	preview, err := url.Parse(origin)
	if err != nil || preview.Scheme != public.Scheme {
		return "", "", errors.New("preview and main listeners must use the same protocol")
	}
	if probe == "" {
		probe = net.JoinHostPort("127.0.0.1", port)
	}
	return origin, probe, nil
}

func gatewayHTTPServer(handler http.Handler) *http.Server {
	return &http.Server{Handler: handler, ReadHeaderTimeout: 10 * time.Second, ErrorLog: log.New(io.Discard, "", 0)}
}

// Bound open website connections before TLS handshakes or HTTP parsing.
type limitedListener struct {
	net.Listener
	slots chan struct{}
}

func (l *limitedListener) Accept() (net.Conn, error) {
	for {
		conn, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		select {
		case l.slots <- struct{}{}:
			return &limitedConn{Conn: conn, release: func() { <-l.slots }}, nil
		default:
			conn.Close()
		}
	}
}

type limitedConn struct {
	net.Conn
	once    sync.Once
	release func()
}

func (c *limitedConn) Close() error {
	err := c.Conn.Close()
	c.once.Do(c.release)
	return err
}

func validateCertificateNames(leaf *x509.Certificate, mainHost, previewDomain, previewMode string) error {
	if leaf.VerifyHostname(mainHost) != nil {
		return errors.New("certificate must cover the public main hostname or IP")
	}
	if previewMode == "path" {
		return nil
	}
	if leaf.VerifyHostname("probe."+previewDomain) != nil {
		return errors.New("certificate must cover main and wildcard preview hostnames")
	}
	for _, name := range leaf.DNSNames {
		if strings.EqualFold(strings.TrimSuffix(name, "."), "*."+strings.TrimSuffix(previewDomain, ".")) {
			return nil
		}
	}
	return errors.New("certificate requires an explicit wildcard preview DNS name")
}
