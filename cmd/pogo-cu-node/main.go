// Command pogo-cu-node connects one or more in-memory form simulators to a
// Computer Use lab gateway. It never interacts with the local desktop.
package main

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/yosukeno/pogo/computeruse/sim"
)

func main() {
	endpoint := flag.String("url", "", "gateway wss://host:port/node/v1/connect")
	dir := flag.String("dir", "", "directory containing ca.pem and <device>.crt / <device>.key")
	devices := flag.String("devices", "", "comma-separated simulated device IDs")
	timeout := flag.Duration("timeout", 90*time.Second, "maximum total run time")
	flag.Parse()
	if flag.NArg() != 0 || *endpoint == "" || *dir == "" || *devices == "" || *timeout <= 0 {
		flag.Usage()
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, *endpoint, *dir, *devices, *timeout); err != nil {
		fmt.Fprintln(os.Stderr, "pogo-cu-node:", err)
		os.Exit(1)
	}
}

var deviceID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,96}$`)

type device struct {
	node   *sim.Node
	config *tls.Config
}

// Validate the whole set before connecting any device. Never put input,
// file paths, PEM data or server-supplied diagnostics in the error stream.
func load(dir, devices string) ([]device, error) {
	ids := strings.Split(devices, ",")
	if len(ids) > 256 {
		return nil, errors.New("at most 256 simulated nodes per process")
	}
	raw, err := os.ReadFile(filepath.Join(dir, "ca.pem"))
	roots := x509.NewCertPool()
	if err != nil || !roots.AppendCertsFromPEM(raw) {
		return nil, errors.New("cannot load trusted server CA")
	}
	var all []device
	seen := make(map[string]bool)
	keys := make(map[[32]byte]bool)
	for _, id := range ids {
		if !deviceID.MatchString(id) || !filepath.IsLocal(id) || seen[id] {
			return nil, errors.New("invalid or duplicate device ID")
		}
		seen[id] = true
		pair, err := tls.LoadX509KeyPair(filepath.Join(dir, id+".crt"), filepath.Join(dir, id+".key"))
		if err != nil {
			return nil, errors.New("cannot load device certificate and key")
		}
		leaf, err := x509.ParseCertificate(pair.Certificate[0])
		if err != nil {
			return nil, errors.New("invalid device certificate")
		}
		key := sha256.Sum256(leaf.RawSubjectPublicKeyInfo)
		if keys[key] {
			return nil, errors.New("simulated devices must have distinct keys")
		}
		keys[key] = true
		all = append(all, device{node: &sim.Node{Device: id}, config: &tls.Config{
			MinVersion: tls.VersionTLS13, RootCAs: roots, Certificates: []tls.Certificate{pair},
		}})
	}
	return all, nil
}

func run(parent context.Context, endpoint, dir, devices string, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	all, err := load(dir, devices)
	if err != nil {
		return err
	}
	results := make(chan error, len(all))
	for _, d := range all {
		go func() { results <- d.node.Run(ctx, endpoint, d.config) }()
	}
	var first error
	for range all {
		if err := <-results; err != nil && first == nil && ctx.Err() == nil {
			first = err
			cancel()
		}
	}
	switch {
	case first != nil:
		return first
	case errors.Is(parent.Err(), context.Canceled):
		return nil
	default:
		return ctx.Err()
	}
}
