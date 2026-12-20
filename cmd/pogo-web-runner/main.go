// pogo-web-runner is an optional private Docker adapter for managed websites.
// It must not be published on a host port or exposed to application containers.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/yosukeno/pogo/internal/buildinfo"
	"github.com/yosukeno/pogo/webservice"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "web runner:", err)
		os.Exit(1)
	}
}
func run() error {
	var options webservice.DockerRunnerOptions
	listen := flag.String("listen", "127.0.0.1:9090", "private control listener (never publish a host port)")
	flag.StringVar(&options.SocketPath, "docker-socket", "/var/run/docker.sock", "administrator Docker socket")
	flag.StringVar(&options.APIVersion, "docker-api", "1.48", "Docker API version with gateway priority support")
	flag.StringVar(&options.Image, "image", "", "pinned Python runtime image ID or digest; also the image of the runner's own helpers")
	flag.StringVar(&options.PythonPath, "python", "/opt/venv/bin/python3", "absolute Python path inside runtime image")
	flag.StringVar(&options.NodeImage, "node-image", "", "optional pinned Node.js standard-library runtime image ID or digest")
	flag.StringVar(&options.NodePath, "node", "/usr/local/bin/node", "absolute Node.js path inside Node runtime image")
	flag.StringVar(&options.NodePythonPath, "node-python", "/usr/bin/python3", "trusted supervisor Python path inside Node runtime image")
	flag.StringVar(&options.ProfilesFile, "profiles-file", "", "optional JSON registry of runnable profiles; without it the image flags describe python-web and node-web")
	flag.StringVar(&options.WebsitePool, "website-pool", webservice.DefaultWebsitePool, "private IPv4 range for the networks of services that may use loopback; the gateway needs the same value")
	flag.StringVar(&options.GatewayContainer, "gateway-container", "", "trusted gateway container ID/name")
	flag.StringVar(&options.Installation, "installation", "", "persistent installation identity")
	flag.StringVar(&options.Prefix, "prefix", "pogo-web", "resource name prefix")
	flag.StringVar(&options.StateDir, "state-dir", "/var/lib/pogo-web-runner", "private persistent runner state volume")
	flag.Int64Var(&options.RuntimeBytesLimit, "runtime-bytes-limit", 0, "runtime soft storage budget; zero uses 1 GiB")
	flag.Int64Var(&options.DataBytesLimit, "data-bytes-limit", 0, "per-service data soft storage budget; zero uses 512 MiB")
	flag.Int64Var(&options.OwnerDataBytesLimit, "owner-data-bytes-limit", 0, "owner data soft storage budget; zero uses 2 GiB")
	flag.IntVar(&options.BuildConcurrency, "build-concurrency", 0, "how many builds run at the same time; zero is 2")
	flag.Float64Var(&options.BuildLimits.CPUs, "build-cpus", 0, "processors of a build that names none; zero is 2")
	flag.IntVar(&options.BuildLimits.MemoryMiB, "build-memory-mib", 0, "memory of a build that names none; zero is 2048")
	flag.IntVar(&options.BuildLimits.Seconds, "build-seconds", 0, "time of a build that names none; zero is 600")
	flag.IntVar(&options.BuildLimits.DiskMiB, "build-disk-mib", 0, "disk of a build that names none; zero is 4096")
	flag.IntVar(&options.BuildCacheMiB, "build-cache-mib", 0, "size at which a service's build cache is emptied; zero is 4096")
	flag.IntVar(&options.BuildSourceMiB, "build-source-mib", 0, "largest source of a build; zero is 200")
	flag.IntVar(&options.BuildSourceFiles, "build-source-files", 0, "most files in the source of a build; zero is 20000")
	flag.StringVar(&options.DependenciesVolume, "dependencies-volume", "", "optional Docker volume that every build reads but cannot write; its maven directory is a Maven repository")
	flag.StringVar(&options.DependencyProxy, "dependency-proxy", "", "optional container ID/name of the dependency proxy; builds then have a network with it and nothing else")
	flag.StringVar(&options.BuildPool, "build-pool", webservice.DefaultBuildPool, "private IPv4 range for the networks of builds and the dependency proxy; it must not overlap the website pool")
	flag.StringVar(&options.EgressGateway, "egress-gateway", "", "optional container ID/name of the egress gateway; services that may reach outside then get a network with it")
	flag.StringVar(&options.EgressAdmin, "egress-admin", "", "directory of the egress gateway's administrative socket and token, shared with it; empty is "+webservice.DefaultEgressAdmin)
	version := flag.Bool("version", false, "print the version and exit")
	flag.Parse()
	if *version {
		fmt.Println(buildinfo.Current().Version)
		return nil
	}
	token := os.Getenv("POGO_WEB_RUNNER_TOKEN")
	if len(token) < 32 {
		return fmt.Errorf("POGO_WEB_RUNNER_TOKEN must have at least 32 characters")
	}
	runner, err := webservice.NewDockerRunner(options)
	if err != nil {
		return err
	}
	defer runner.Close()
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	server := &http.Server{Addr: *listen, Handler: webservice.NewRunnerRPCHandler(runner, token), ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 30 * time.Second}
	maintenanceDone := make(chan struct{})
	storageDone := make(chan struct{})
	go func() {
		defer close(storageDone)
		delay := 15 * time.Second
		for {
			started := time.Now()
			pass, stop := context.WithTimeout(ctx, 15*time.Second)
			err := runner.ReconcileStorage(pass)
			stop()
			if err != nil {
				log.Printf("web storage pass incomplete: elapsed_ms=%d error=%v", time.Since(started).Milliseconds(), err)
				delay *= 2
				if delay > 2*time.Minute {
					delay = 2 * time.Minute
				}
			} else {
				delay = 15 * time.Second
			}
			timer := time.NewTimer(delay)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
		}
	}()
	go func() {
		defer close(maintenanceDone)
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			pass, stop := context.WithTimeout(ctx, 15*time.Second)
			_ = runner.ReconcileOwned(pass)
			stop()
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
	buildsDone := make(chan struct{})
	go func() {
		defer close(buildsDone)
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()
		for {
			pass, stop := context.WithTimeout(ctx, 2*time.Minute)
			if err := runner.ReconcileBuilds(pass); err != nil && ctx.Err() == nil {
				log.Printf("web builds: pass incomplete: %v", err)
			}
			stop()
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
	backupsDone := make(chan struct{})
	go func() {
		defer close(backupsDone)
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		var said time.Time
		for {
			pass, stop := context.WithTimeout(ctx, 2*time.Minute)
			if err := runner.ReconcileBackups(pass); err != nil && ctx.Err() == nil && time.Since(said) > time.Minute {
				log.Printf("web backups: pass incomplete: %v", err)
				said = time.Now()
			}
			stop()
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
	finished := make(chan error, 1)
	go func() { finished <- server.ListenAndServe() }()
	select {
	case err := <-finished:
		cancel()
		<-maintenanceDone
		<-storageDone
		<-buildsDone
		<-backupsDone
		return err
	case <-ctx.Done():
	}
	shutdown, stop := context.WithTimeout(context.Background(), 5*time.Second)
	defer stop()
	err = server.Shutdown(shutdown)
	<-maintenanceDone
	<-storageDone
	<-buildsDone
	<-backupsDone
	if err == context.DeadlineExceeded {
		_ = server.Close()
	}
	return err
}
