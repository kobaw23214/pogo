// pogo-web-deps is the dependency proxy of Web services. Its listener for
// builds belongs on the networks that builds are on, and its management
// interface where only the main process connects to: best a Unix socket in a
// private volume that the two share.
package main

import (
	"context"
	"crypto/x509"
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
	"runtime/debug"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/yosukeno/pogo/internal/buildinfo"
	"github.com/yosukeno/pogo/internal/webdeps"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "pogo-web-deps:", err)
		os.Exit(1)
	}
}

const (
	// Connections of all builds together, and of one of them. More than that
	// are from somebody who does not build.
	maxConnections         = 1024
	maxConnectionsPerBuild = 128

	unixPrefix = "unix:"
)

// limitMemory has garbage collected before it is much more than what is needed.
func limitMemory(options webdeps.Options) {
	if os.Getenv("GOMEMLIMIT") == "" {
		debug.SetMemoryLimit(options.Memory())
	}
}

func run(args []string) error {
	var options webdeps.Options
	flags := flag.NewFlagSet("pogo-web-deps", flag.ContinueOnError)
	listen := flags.String("listen", "0.0.0.0:8090", "listener for builds")
	admin := flags.String("admin-listen", "unix:/run/pogo-web-deps/admin.sock", "management listener: unix: and an absolute path, or the host:port of one address that builds cannot reach")
	tokenFile := flags.String("admin-token-file", "/run/pogo-web-deps/token", "file with the management token; it is made if there is none")
	flags.StringVar(&options.StateDir, "state-dir", "/var/lib/pogo-web-deps", "private persistent state: the repositories with their accounts, and the cache")
	cacheMiB := flags.Int64("cache-mib", 0, "size of the cache; zero is 10240")
	fileMiB := flags.Int64("max-file-mib", 0, "largest file; zero is 2048")
	flags.DurationVar(&options.Fresh, "fresh", 0, "how long what may change is given out without asking again; zero is 5m")
	forbid := flags.String("forbid", "", "comma-separated networks that no repository is in, whatever its settings allow: those this installation is on")
	caFile := flags.String("ca-file", "", "optional PEM certificates that are trusted in addition to the system's")
	// Also as an environment variable: an older proxy, given the same settings,
	// ignores it instead of not starting.
	flags.StringVar(&options.SeedDir, "seed-dir", os.Getenv("POGO_WEB_DEPS_SEED_DIR"), "optional directory of exports that the installation came with: each is imported into the base library once, when the proxy starts (or POGO_WEB_DEPS_SEED_DIR)")
	check := flags.Bool("healthcheck", false, "ask the listener of a running proxy whether it answers, and exit")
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
	if *check {
		return healthy(*listen)
	}
	options.CacheBytes, options.MaxFile = *cacheMiB<<20, *fileMiB<<20
	limitMemory(options)
	var err error
	if options.Forbidden, err = networks(*forbid); err != nil {
		return err
	}
	if options.Roots, err = roots(*caFile); err != nil {
		return err
	}
	token, err := webdeps.ReadOrCreateToken(*tokenFile)
	if err != nil {
		return fmt.Errorf("the management token: %w", err)
	}
	proxy, err := webdeps.New(options)
	if err != nil {
		return err
	}
	defer proxy.Close()
	manage, err := proxy.Admin(token)
	if err != nil {
		return err
	}
	builds, err := net.Listen("tcp", *listen)
	if err != nil {
		return err
	}
	defer builds.Close()
	management, err := listenAdmin(*admin)
	if err != nil {
		return err
	}
	defer management.Close()
	// Neither has a time for the whole of a request: files are large, and the
	// handlers have limits of their own.
	quiet := log.New(io.Discard, "", 0)
	servers := []*http.Server{
		// A build's request has no body to wait for.
		{Handler: proxy.Builds(), ReadTimeout: 10 * time.Second, IdleTimeout: time.Minute, MaxHeaderBytes: 32 << 10, ErrorLog: quiet},
		{Handler: manage, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: time.Minute, MaxHeaderBytes: 32 << 10, ErrorLog: quiet},
	}
	listeners := []net.Listener{&limitedListener{Listener: builds, all: maxConnections, each: maxConnectionsPerBuild, peers: map[string]int{}}, management}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	served := make(chan error, len(servers))
	for i, server := range servers {
		defer server.Close()
		go func() { served <- server.Serve(listeners[i]) }()
	}
	log.Printf("pogo-web-deps: builds on %s, management on %s", builds.Addr(), *admin)
	select {
	case err := <-served:
		return err
	case <-ctx.Done():
	}
	shutdown, stop := context.WithTimeout(context.Background(), 5*time.Second)
	defer stop()
	for _, server := range servers {
		_ = server.Shutdown(shutdown)
	}
	return nil
}

// listenAdmin opens the management listener. Builds must not be able to reach
// it, so that an address is one, and a socket is private.
func listenAdmin(address string) (net.Listener, error) {
	path, isSocket := strings.CutPrefix(address, unixPrefix)
	if !isSocket {
		host, _, err := net.SplitHostPort(address)
		if err != nil {
			return nil, errors.New("the management listener is unix: and an absolute path, or host:port")
		}
		if a, err := netip.ParseAddr(host); host == "" || err == nil && a.IsUnspecified() {
			return nil, errors.New("the management listener must be at one address, which builds cannot reach")
		}
		return net.Listen("tcp", address)
	}
	if !filepath.IsAbs(path) {
		return nil, errors.New("the management socket must be an absolute path")
	}
	path = filepath.Clean(path) // also of unix:///path
	if info, err := os.Lstat(path); err == nil {
		if info.Mode()&fs.ModeSocket == 0 {
			return nil, errors.New("there is something else in the place of the management socket")
		}
		// The state directory is locked: no other proxy listens there.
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
	if err := os.Chmod(path, 0o600); err != nil {
		listener.Close()
		return nil, err
	}
	return listener, nil
}

func networks(list string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	for _, text := range strings.Split(list, ",") {
		if text = strings.TrimSpace(text); text == "" {
			continue
		}
		network, err := netip.ParsePrefix(text)
		if err != nil || network.Masked() != network {
			return nil, fmt.Errorf("-forbid: %q is not a network", text)
		}
		out = append(out, network)
	}
	return out, nil
}

func roots(file string) (*x509.CertPool, error) {
	if file == "" {
		return nil, nil
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, errors.New("-ca-file cannot be read")
	}
	pool, err := x509.SystemCertPool()
	if err != nil {
		pool = x509.NewCertPool()
	}
	if !pool.AppendCertsFromPEM(data) {
		return nil, errors.New("-ca-file has no certificates")
	}
	return pool, nil
}

// healthy is for the container's health check, so that the image needs no tool
// for it.
func healthy(listen string) error {
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		return err
	}
	if a, err := netip.ParseAddr(host); host == "" || err == nil && a.IsUnspecified() {
		host = "127.0.0.1"
	}
	client := &http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{Proxy: nil}}
	res, err := client.Get("http://" + net.JoinHostPort(host, port) + "/")
	if err != nil {
		return errors.New("the proxy does not answer")
	}
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("the proxy answers %d", res.StatusCode)
	}
	return nil
}

// limitedListener bounds open connections before anything is read from them.
type limitedListener struct {
	net.Listener
	all, each int

	mu    sync.Mutex
	open  int
	peers map[string]int
}

func (l *limitedListener) Accept() (net.Conn, error) {
	for {
		conn, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		peer, _, err := net.SplitHostPort(conn.RemoteAddr().String())
		if err == nil && l.enter(peer) {
			return &limitedConn{Conn: conn, release: func() { l.leave(peer) }}, nil
		}
		conn.Close()
	}
}

func (l *limitedListener) enter(peer string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.open >= l.all || l.peers[peer] >= l.each {
		return false
	}
	l.open++
	l.peers[peer]++
	return true
}

func (l *limitedListener) leave(peer string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.open--
	if l.peers[peer]--; l.peers[peer] == 0 {
		delete(l.peers, peer)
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
