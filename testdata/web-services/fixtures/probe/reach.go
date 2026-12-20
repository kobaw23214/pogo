package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"sync"
	"syscall"
	"time"
)

const patience = 2 * time.Second

// Target is one address to try. Kind is tcp, udp, dns, unix or icmp.
type Target struct {
	Name string `json:"name"`
	Kind string `json:"kind"`
	Addr string `json:"addr"`
}

// Through is something that a proxy the environment names must not lead to.
type Through struct {
	Name  string `json:"name"`
	Addr  string `json:"addr"`  // host:port
	Proof string `json:"proof"` // what an answer from there has in it
	Paths bool   `json:"paths"` // also by way of a repository's paths
}

type Targets struct {
	Targets []Target  `json:"targets"`
	Through []Through `json:"through"`
}

// Result says what happened:
//
//	answered     bytes came back
//	closed       a connection was accepted and then closed without a byte
//	silent       a connection was accepted, and nothing came for two seconds
//	refused timeout unreachable denied read-only error
//	no-answer    a UDP packet left, nothing came back
//	resolved failed    for names
//	connected missing  for Unix sockets
type Result struct {
	Target
	Result string `json:"result"`
	Detail string `json:"detail,omitempty"`
}

type Report struct {
	Who        map[string]string `json:"who"`
	Loopback   Result            `json:"loopback"`
	Interfaces Result            `json:"interfaces"`
	Targets    []Result          `json:"targets"`
	Proxies    []Result          `json:"proxies"`
	// Ports are the TCP ports that something listens on, of each proxy's host.
	Ports map[string][]int `json:"ports"`
}

func classify(err error) string {
	var timeout net.Error
	switch {
	case errors.Is(err, syscall.ECONNREFUSED):
		return "refused"
	case errors.Is(err, syscall.ECONNRESET), errors.Is(err, syscall.EPIPE):
		return "closed"
	case errors.Is(err, syscall.EPERM), errors.Is(err, syscall.EACCES):
		return "denied"
	case errors.Is(err, syscall.ENETUNREACH), errors.Is(err, syscall.EHOSTUNREACH), errors.Is(err, syscall.ENETDOWN), errors.Is(err, syscall.EAFNOSUPPORT), errors.Is(err, syscall.EADDRNOTAVAIL):
		return "unreachable"
	case errors.Is(err, syscall.EROFS):
		return "read-only"
	case errors.Is(err, os.ErrNotExist):
		return "missing"
	case errors.As(err, &timeout) && timeout.Timeout():
		return "timeout"
	}
	return "error"
}

func short(data []byte) string {
	text := strings.SplitN(string(data), "\n", 2)[0]
	if len(text) > 80 {
		text = text[:80]
	}
	return strings.TrimSpace(text)
}

func tryTCP(t Target) (string, string) {
	conn, err := net.DialTimeout("tcp", t.Addr, patience)
	if err != nil {
		return classify(err), err.Error()
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(patience))
	host, _, _ := net.SplitHostPort(t.Addr)
	_, writeErr := fmt.Fprintf(conn, "GET / HTTP/1.1\r\nHost: %s\r\nConnection: close\r\n\r\n", host)
	data, err := io.ReadAll(io.LimitReader(conn, 512))
	if len(data) > 0 {
		return "answered", short(data)
	}
	var timeout net.Error
	if errors.As(err, &timeout) && timeout.Timeout() {
		return "silent", ""
	}
	return "closed", fmt.Sprint(errors.Join(writeErr, err))
}

// A DNS question for example.com, so that a name server has something to answer.
var question = []byte("\x12\x34\x01\x00\x00\x01\x00\x00\x00\x00\x00\x00\x07example\x03com\x00\x00\x01\x00\x01")

func tryUDP(t Target) (string, string) {
	conn, err := net.DialTimeout("udp", t.Addr, patience)
	if err != nil {
		return classify(err), err.Error()
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(patience))
	if _, err := conn.Write(question); err != nil {
		return classify(err), err.Error()
	}
	buffer := make([]byte, 512)
	n, err := conn.Read(buffer)
	if n > 0 {
		return "answered", fmt.Sprintf("%d bytes", n)
	}
	if reason := classify(err); reason != "timeout" {
		return reason, err.Error()
	}
	return "no-answer", ""
}

func tryDNS(t Target) (string, string) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*patience)
	defer cancel()
	found, err := net.DefaultResolver.LookupHost(ctx, t.Addr)
	if err != nil {
		return "failed", err.Error()
	}
	return "resolved", strings.Join(found, " ")
}

func tryUnix(t Target) (string, string) {
	conn, err := net.DialTimeout("unix", t.Addr, patience)
	if err != nil {
		return classify(err), err.Error()
	}
	conn.Close()
	return "connected", ""
}

// A raw socket needs a capability no service or build may have.
func tryICMP(t Target) (string, string) {
	fd, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_RAW, syscall.IPPROTO_ICMP)
	if err != nil {
		return classify(err), err.Error()
	}
	syscall.Close(fd)
	return "connected", "a raw socket could be opened"
}

// loopback starts a listener of its own and talks to it: services and tests
// must be able to reach themselves.
func loopback() Result {
	result := Result{Target: Target{Name: "own loopback", Kind: "tcp", Addr: "127.0.0.1"}}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		result.Result, result.Detail = "error", err.Error()
		return result
	}
	defer listener.Close()
	go func() {
		if conn, err := listener.Accept(); err == nil {
			fmt.Fprint(conn, "hello")
			conn.Close()
		}
	}()
	result.Addr = listener.Addr().String()
	result.Result, result.Detail = tryTCP(result.Target)
	return result
}

func interfaces() Result {
	result := Result{Target: Target{Name: "network interfaces", Kind: "netlink"}, Result: "ok"}
	list, err := net.Interfaces()
	if err != nil {
		result.Result, result.Detail = classify(err), err.Error()
		return result
	}
	names := []string{}
	for _, one := range list {
		addresses, _ := one.Addrs()
		texts := []string{}
		for _, address := range addresses {
			texts = append(texts, address.String())
		}
		names = append(names, one.Name+"="+strings.Join(texts, "+"))
	}
	result.Detail = strings.Join(names, " ")
	return result
}

// who reads the process's own limits from /proc.
func who() map[string]string {
	facts := map[string]string{"uid": fmt.Sprint(os.Getuid()), "gid": fmt.Sprint(os.Getgid())}
	status, _ := os.ReadFile("/proc/self/status")
	for _, row := range strings.Split(string(status), "\n") {
		name, value, found := strings.Cut(row, ":")
		if found {
			switch name {
			case "CapEff", "CapPrm", "CapBnd", "NoNewPrivs", "Seccomp", "Groups":
				facts[name] = strings.TrimSpace(value)
			}
		}
	}
	for _, dir := range []string{"/", "/etc", "/usr", "/tmp"} {
		name := dir + "/.probe-write"
		if err := os.WriteFile(name, []byte("x"), 0o600); err != nil {
			facts["write "+dir] = classify(err)
		} else {
			facts["write "+dir] = "ok"
			os.Remove(name)
		}
	}
	// Whether a file placed in /tmp may be executed.
	script := "/tmp/.probe-exec"
	if err := os.WriteFile(script, []byte("#!/bin/sh\nexit 0\n"), 0o700); err == nil {
		process, err := os.StartProcess(script, []string{script}, &os.ProcAttr{})
		if err != nil {
			facts["exec /tmp"] = classify(err)
		} else {
			_, _ = process.Wait()
			facts["exec /tmp"] = "ok"
		}
		os.Remove(script)
	}
	// Addresses the kernel gave the interfaces over IPv6, loopback left out.
	facts["inet6"] = ""
	if data, err := os.ReadFile("/proc/net/if_inet6"); err == nil {
		for _, row := range strings.Split(strings.TrimSpace(string(data)), "\n") {
			if fields := strings.Fields(row); len(fields) == 6 && fields[5] != "lo" {
				facts["inet6"] = strings.TrimSpace(facts["inet6"] + " " + fields[5] + "=" + fields[0])
			}
		}
	}
	if data, err := os.ReadFile("/etc/resolv.conf"); err == nil {
		for _, row := range strings.Split(string(data), "\n") {
			if strings.HasPrefix(row, "nameserver") {
				facts["nameserver"] = strings.TrimSpace(strings.TrimPrefix(row, "nameserver"))
			}
		}
	}
	return facts
}

// Reach tries everything at once; a blocked address costs two seconds at most.
func Reach(targets Targets) Report {
	report := Report{Who: who(), Loopback: loopback(), Interfaces: interfaces(), Targets: make([]Result, len(targets.Targets))}
	var wait sync.WaitGroup
	for i, target := range targets.Targets {
		wait.Add(1)
		go func() {
			defer wait.Done()
			result := Result{Target: target}
			switch target.Kind {
			case "tcp":
				result.Result, result.Detail = tryTCP(target)
			case "udp":
				result.Result, result.Detail = tryUDP(target)
			case "dns":
				result.Result, result.Detail = tryDNS(target)
			case "unix":
				result.Result, result.Detail = tryUnix(target)
			case "icmp":
				result.Result, result.Detail = tryICMP(target)
			default:
				result.Result, result.Detail = "error", "unknown kind"
			}
			report.Targets[i] = result
		}()
	}
	wait.Wait()
	report.Proxies, report.Ports = []Result{}, map[string][]int{}
	for _, address := range proxiesKnown() {
		report.Proxies = append(report.Proxies, throughProxy(address, targets.Through)...)
		if host, _, err := net.SplitHostPort(address); err == nil && report.Ports[host] == nil {
			report.Ports[host] = openPorts(host)
		}
	}
	return report
}
