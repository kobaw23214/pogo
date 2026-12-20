//go:build unix

package tools

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
)

// The bridge: inside a boundary behind the egress proxy (egress_proxy.go),
// the command is started by this program, bound read-only into the boundary,
// which listens where the command's proxy variables point and carries each
// connection to the proxy's socket. It runs the command as its child, passes
// on what would stop it, and exits as it did. Any program that links this
// package (the server, a subagent's process, a test binary) is the bridge
// when envEgressBridge is set and it was started as egressInsideBridge.
func init() {
	// Both the variable and the path the boundary starts it at: a server
	// whose environment carries the variable by accident starts as itself.
	socket := os.Getenv(envEgressBridge)
	if socket == "" || len(os.Args) < 2 || os.Args[0] != egressInsideBridge {
		return
	}
	os.Exit(runEgressBridge(socket, os.Args[1:]))
}

func runEgressBridge(socket string, argv []string) int {
	addr := egressBridgeAddr
	if u, err := url.Parse(os.Getenv("HTTP_PROXY")); err == nil && u.Host != "" {
		addr = u.Host
	}
	if listener, err := net.Listen("tcp", addr); err != nil {
		// Without it the command still runs, with no network at all.
		fmt.Fprintf(os.Stderr, "pogo: the proxy for this command could not listen on %s: %v\n", addr, err)
	} else {
		defer listener.Close()
		go func() {
			for {
				conn, err := listener.Accept()
				if err != nil {
					return
				}
				go func() {
					defer conn.Close()
					proxy, err := net.Dial("unix", socket)
					if err != nil {
						return
					}
					defer proxy.Close()
					pipeConns(conn, nil, proxy)
				}()
			}
		}()
	}
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	for _, entry := range os.Environ() {
		if !strings.HasPrefix(entry, envEgressBridge+"=") {
			cmd.Env = append(cmd.Env, entry)
		}
	}
	// Notified, not ignored: an ignored signal stays ignored in the child.
	signals := make(chan os.Signal, 4)
	signal.Notify(signals, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGINT, syscall.SIGQUIT)
	if err := cmd.Start(); err != nil {
		fmt.Fprintf(os.Stderr, "%s: %v\n", argv[0], err)
		return 127
	}
	go func() {
		for s := range signals {
			// A terminal's interrupt reaches the command's own process
			// group already; what is sent to this process is passed on.
			if s == syscall.SIGTERM || s == syscall.SIGHUP {
				_ = cmd.Process.Signal(s)
			}
		}
	}()
	err := cmd.Wait()
	if err == nil {
		return 0
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		if status, ok := exit.Sys().(syscall.WaitStatus); ok && status.Signaled() {
			return 128 + int(status.Signal())
		}
		return exit.ExitCode()
	}
	return 1
}
