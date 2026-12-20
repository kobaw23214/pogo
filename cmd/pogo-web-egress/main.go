// pogo-web-egress is the egress gateway of Web services
// (docs/design/web-services-egress.md): the only way out for a service that
// may reach outside. Every TCP connection and every DNS question of such a
// service comes to it, and it decides each by the service's policy.
//
//	pogo-web-egress [serve] -website-pool 10.213.0.0/16 [options]
//	pogo-web-egress setup -website-pool 10.213.0.0/16 [-out-gateway 172.30.0.1]
//
// serve runs for good, without any capability. Its management interface is a
// Unix socket in a directory that it shares with the runner, its only client.
// setup is run once, and again whenever the gateway started again, by the
// runner in the gateway's network namespace, as root with NET_ADMIN and
// NET_RAW: it puts in place what serve cannot.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/yosukeno/pogo/internal/buildinfo"
	"github.com/yosukeno/pogo/internal/webegress"
	api "github.com/yosukeno/pogo/webegress"
)

// What serve and setup look at, to say whether they may run where they are:
// Linux's files, and only there, where the gateway can work at all.
var (
	forwardingFile  = webegress.ForwardingFile
	statusFile      = webegress.StatusFile
	lookAtNamespace = runtime.GOOS == "linux"
)

// mayServe says what is wrong with where the gateway is to serve: in a network
// namespace that forwards a packet, what the setup's rules do not bring to it
// would go out past it; and it is to have no capability, so that whatever a
// service makes of it cannot change those rules.
func mayServe() error {
	if !lookAtNamespace {
		return nil
	}
	if err := webegress.CheckForwarding(forwardingFile); err != nil {
		return err
	}
	return webegress.CheckNoCapabilities(statusFile)
}

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "pogo-web-egress:", err)
		os.Exit(1)
	}
}

const unixPrefix = "unix:"

func run(args []string, stdout io.Writer) error {
	if len(args) > 0 {
		switch args[0] {
		case "setup":
			return setup(args[1:], stdout)
		case "serve":
			return serve(args[1:])
		}
	}
	return serve(args)
}

func serve(args []string) error {
	flags := flag.NewFlagSet("pogo-web-egress", flag.ContinueOnError)
	admin := flags.String("admin-listen", "unix:/run/pogo-web-egress/admin.sock", "management listener: unix: and an absolute path, in a directory only the runner shares")
	tokenFile := flags.String("admin-token-file", "/run/pogo-web-egress/token", "file with the management token; it is made, 0640, if there is none")
	stateDir := flags.String("state-dir", "/var/lib/pogo-web-egress", "private persistent state: the services, the addresses given to them, and the log")
	pool := flags.String("website-pool", "", "private IPv4 range that egress networks are cut from: the runner's -website-pool (required)")
	forbid := flags.String("forbid", "", "comma-separated networks that no service reaches, whatever its policy says: this installation's networks, and the host's addresses as /32, of which a policy may name ports (never 19770, 19771, 2375, 2376)")
	dns := flags.String("dns", "", "DNS server that questions are passed on to, address:port; empty is the first nameserver of /etc/resolv.conf")
	maxConnections := flags.Int("max-connections", 8192, "connections out at a time, of all services")
	maxPerService := flags.Int("max-per-service", 512, "connections out at a time of one service")
	dialTimeout := flags.Duration("dial-timeout", 10*time.Second, "how long a connection out may take to be made")
	logDays := flags.Int("log-days", 14, "days that the log's files are kept")
	logMiB := flags.Int64("log-mib", 200, "size of the log's files together: a day's file has its part (over -log-days), and each service a sixteenth of a day's")
	proxyListen := flags.String("proxy-listen", "0.0.0.0:"+strconv.Itoa(api.ProxyPort), "listener of the connections that the setup's rules bring; their port is fixed")
	dnsListen := flags.String("dns-listen", "0.0.0.0:"+strconv.Itoa(api.DNSPort), "listener of DNS, over UDP and TCP, that the setup's rules bring; their port is fixed")
	check := flags.Bool("healthcheck", false, "ask a running gateway's management interface whether it answers, and exit")
	version := flags.Bool("version", false, "print the version and exit")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() > 0 {
		return errors.New("there are arguments that are no options")
	}
	if *version {
		fmt.Println(buildinfo.Current().Version)
		return nil
	}
	socket, err := socketPath(*admin)
	if err != nil {
		return err
	}
	if err := mayServe(); err != nil {
		return err
	}
	if *check {
		return healthy(socket, *tokenFile)
	}
	options := webegress.Options{
		StateDir: *stateDir, MaxConnections: *maxConnections, MaxPerService: *maxPerService, DialTimeout: *dialTimeout,
		LogDays: *logDays, LogBytes: *logMiB << 20, Version: buildinfo.Current().Version,
	}
	if *pool == "" {
		return errors.New("-website-pool is required")
	}
	if options.Pool, err = webegress.ParsePool(*pool); err != nil {
		return fmt.Errorf("-website-pool: %w", err)
	}
	if options.Forbid, err = webegress.ParseNetworks(*forbid); err != nil {
		return fmt.Errorf("-forbid: %w", err)
	}
	if *dns == "" {
		options.Upstream, err = webegress.ResolvConfServer("/etc/resolv.conf")
	} else {
		options.Upstream, err = webegress.ParseServer(*dns)
	}
	if err != nil {
		return fmt.Errorf("-dns: %w", err)
	}
	switch {
	case *maxConnections < 1 || *maxPerService < 1:
		return errors.New("-max-connections and -max-per-service must be at least 1")
	case *dialTimeout <= 0:
		return errors.New("-dial-timeout must be positive")
	case *logDays < 1 || *logMiB < 1 || *logMiB > 1<<20:
		return errors.New("-log-days and -log-mib must be at least 1")
	}
	token, err := webegress.ReadOrCreateToken(*tokenFile)
	if err != nil {
		return fmt.Errorf("the management token: %w", err)
	}
	gateway, err := webegress.New(options)
	if err != nil {
		return err
	}
	defer gateway.Close()
	handler, err := gateway.Admin(token)
	if err != nil {
		return err
	}
	connections, err := net.Listen("tcp4", *proxyListen)
	if err != nil {
		return err
	}
	defer connections.Close()
	questions, err := net.ListenPacket("udp4", *dnsListen)
	if err != nil {
		return err
	}
	defer questions.Close()
	streams, err := net.Listen("tcp4", *dnsListen)
	if err != nil {
		return err
	}
	defer streams.Close()
	management, err := listenAdmin(socket)
	if err != nil {
		return err
	}
	defer management.Close()
	server := &http.Server{Handler: handler, ReadHeaderTimeout: 10 * time.Second, ReadTimeout: time.Minute, WriteTimeout: time.Minute, IdleTimeout: time.Minute, MaxHeaderBytes: 32 << 10, ErrorLog: log.New(io.Discard, "", 0)}
	defer server.Close()
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	served := make(chan error, 4)
	go func() { served <- gateway.ServeProxy(connections) }()
	go func() { served <- gateway.ServeDNS(questions) }()
	go func() { served <- gateway.ServeDNSStream(streams) }()
	go func() { served <- server.Serve(management) }()
	log.Printf("pogo-web-egress: connections on %s, DNS on %s (UDP) and %s (TCP), passed on to %s; management on %s", connections.Addr(), questions.LocalAddr(), streams.Addr(), options.Upstream, socket)
	select {
	case err := <-served:
		return err
	case <-ctx.Done():
	}
	shutdown, stop := context.WithTimeout(context.Background(), 5*time.Second)
	defer stop()
	_ = server.Shutdown(shutdown)
	return gateway.Close()
}

// socketPath reads -admin-listen. Only a socket is allowed: on an address, a
// service or the host could reach the gateway's management.
func socketPath(address string) (string, error) {
	path, isSocket := strings.CutPrefix(address, unixPrefix)
	if !isSocket || !filepath.IsAbs(path) {
		return "", errors.New("-admin-listen must be unix: and an absolute path")
	}
	return filepath.Clean(path), nil // also of unix:///path
}

// listenAdmin opens the management socket. The runner reaches it as a member
// of the gateway's group, as it has no power over files that are not its own.
func listenAdmin(path string) (net.Listener, error) {
	if info, err := os.Lstat(path); err == nil {
		if info.Mode()&fs.ModeSocket == 0 {
			return nil, errors.New("there is something else in the place of the management socket")
		}
		// The state directory is locked: no other gateway listens there.
		if err := os.Remove(path); err != nil {
			return nil, err
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	listener, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0o660); err != nil {
		listener.Close()
		return nil, err
	}
	return listener, nil
}

// healthy is for the container's health check, so that the image needs no
// tool for it.
func healthy(socket, tokenFile string) error {
	token, err := webegress.ReadToken(tokenFile)
	if err != nil {
		return fmt.Errorf("the management token: %w", err)
	}
	client := &http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{Proxy: nil, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}}}
	req, err := http.NewRequest(http.MethodGet, "http://pogo-web-egress"+api.PathHealth, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	res, err := client.Do(req)
	if err != nil {
		return errors.New("the gateway does not answer")
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("the gateway answers %d", res.StatusCode)
	}
	var health api.Health
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&health); err != nil || health.StartedAt.IsZero() {
		return errors.New("the gateway's answer is not its health")
	}
	return nil
}

// setup is run by the runner in the gateway's network namespace. It says on
// standard output what it did, in a line of JSON, and why it failed on
// standard error.
func setup(args []string, stdout io.Writer) error {
	flags := flag.NewFlagSet("pogo-web-egress setup", flag.ContinueOnError)
	pool := flags.String("website-pool", "", "private IPv4 range that egress networks are cut from: the runner's -website-pool (required)")
	outGateway := flags.String("out-gateway", "", "optional: the gateway's own way out, which its default route is made to go through")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() > 0 {
		return errors.New("setup: there are arguments that are no options")
	}
	if *pool == "" {
		return errors.New("setup: -website-pool is required")
	}
	var options webegress.SetupOptions
	var err error
	if options.Pool, err = webegress.ParsePool(*pool); err != nil {
		return fmt.Errorf("setup: -website-pool: %w", err)
	}
	if *outGateway != "" {
		if options.OutGateway, err = netip.ParseAddr(*outGateway); err != nil || options.OutGateway.String() != *outGateway {
			return errors.New("setup: -out-gateway is not an address in its usual form")
		}
	}
	// It has NET_ADMIN; the namespace is the gateway's, which is to forward
	// nothing. It cannot be made to: the sysctl is the container's.
	if lookAtNamespace {
		if err := webegress.CheckForwarding(forwardingFile); err != nil {
			return fmt.Errorf("setup: %w", err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	report, err := webegress.Setup(ctx, options)
	if err != nil {
		return fmt.Errorf("setup: %w", err)
	}
	data, err := json.Marshal(report)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(stdout, "%s\n", data)
	return err
}
