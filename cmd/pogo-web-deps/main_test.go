package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime/debug"
	"strings"
	"syscall"
	"testing"
	"time"

	proxy "github.com/yosukeno/pogo/internal/webdeps"
	"github.com/yosukeno/pogo/webdeps"
)

// The test's own program is the command when it is told to.
func TestMain(m *testing.M) {
	if os.Getenv("POGO_WEB_DEPS_TEST_MAIN") == "1" {
		main()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func shortDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "d") // a socket's path must be short
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

func freeAddress(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().String()
}

func command(args ...string) *exec.Cmd {
	cmd := exec.Command(os.Args[0], args...)
	cmd.Env = append(os.Environ(), "POGO_WEB_DEPS_TEST_MAIN=1")
	return cmd
}

func TestTheCommand(t *testing.T) {
	dir := shortDir(t)
	listen, socket, tokenFile, state := freeAddress(t), filepath.Join(dir, "s"), filepath.Join(dir, "token"), filepath.Join(dir, "state")
	var output strings.Builder
	cmd := command("-listen", listen, "-admin-listen", "unix://"+socket, "-admin-token-file", tokenFile, "-state-dir", state, "-cache-mib", "7", "-forbid", "10.213.0.0/16, 172.18.0.0/16")
	cmd.Stderr = &output
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	ended := make(chan error, 1)
	go func() { ended <- cmd.Wait() }()
	defer cmd.Process.Kill()
	check := func() error { return command("-healthcheck", "-listen", listen).Run() }
	deadline := time.Now().Add(20 * time.Second)
	for check() != nil {
		if time.Now().After(deadline) {
			t.Fatalf("it does not answer: %s", output.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
	client, err := webdeps.NewClient("unix:"+socket, tokenFile)
	if err != nil {
		t.Fatal(err)
	}
	s, err := client.State(context.Background())
	if err != nil || s.Cache.LimitBytes != 7<<20 {
		t.Errorf("%+v %v", s, err)
	}
	if info, err := os.Stat(socket); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("%v %v", info.Mode(), err)
	}
	res, err := http.Get("http://" + listen + "/v1/state")
	if err != nil {
		t.Fatal(err)
	}
	if res.Body.Close(); res.StatusCode != http.StatusNotFound {
		t.Errorf("the builds' listener manages: %s", res.Status)
	}
	// Another one cannot have the same state, whatever it listens on.
	other := command("-listen", "127.0.0.1:0", "-admin-listen", "unix:"+filepath.Join(dir, "t"), "-admin-token-file", tokenFile, "-state-dir", state)
	if text, err := other.CombinedOutput(); err == nil || !strings.Contains(string(text), "another proxy has it") {
		t.Errorf("%v %s", err, text)
	}
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-ended:
		if err != nil {
			t.Errorf("%v %s", err, output.String())
		}
	case <-time.After(20 * time.Second):
		t.Fatal("it does not end")
	}
	if check() == nil {
		t.Error("it is healthy after its end")
	}
	// It begins again where it was: an old socket is in nobody's way.
	if _, err := net.Dial("unix", socket); err == nil {
		t.Error("somebody listens")
	}
}

func TestOptionsThatCannotBe(t *testing.T) {
	dir := shortDir(t)
	good := func(more ...string) []string {
		return append([]string{"-listen", "127.0.0.1:0", "-admin-listen", "unix:" + filepath.Join(dir, "s"), "-admin-token-file", filepath.Join(dir, "token"), "-state-dir", filepath.Join(dir, "state")}, more...)
	}
	short := filepath.Join(dir, "short")
	if err := os.WriteFile(short, []byte("short"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		good("extra"), good("-unknown"), good("-cache-mib", "-1"), good("-max-file-mib", "-1"), good("-fresh", "-1s"), good("-forbid", "10.0.0.1/8"), good("-forbid", "everything"), good("-ca-file", short), good("-ca-file", filepath.Join(dir, "none")),
		good("-admin-token-file", short), good("-admin-token-file", filepath.Join(dir, "none", "token")), good("-state-dir", "relative"), good("-admin-listen", "0.0.0.0:0"), good("-admin-listen", ":0"), good("-admin-listen", "[::]:0"), good("-admin-listen", "unix:relative"),
		good("-admin-listen", "unix:"+short), good("-admin-listen", "nonsense"), good("-listen", "nonsense"),
	} {
		cmd := command(args...)
		timer := time.AfterFunc(20*time.Second, func() { _ = cmd.Process.Kill() })
		text, err := cmd.CombinedOutput()
		if !timer.Stop() || err == nil || strings.Contains(string(text), "panic") {
			t.Errorf("%v: %v %s", args[8:], err, text)
		}
	}
	if text, err := command("-help").CombinedOutput(); err != nil || !strings.Contains(string(text), "-admin-token-file") {
		t.Errorf("%v %s", err, text)
	}
}

func TestHealthOfSomethingElse(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadGateway) }))
	defer server.Close()
	if text, err := command("-healthcheck", "-listen", server.Listener.Addr().String()).CombinedOutput(); err == nil || !strings.Contains(string(text), "502") {
		t.Errorf("%v %s", err, text)
	}
	// An address that is for listening only.
	_, port, _ := net.SplitHostPort(server.Listener.Addr().String())
	if text, err := command("-healthcheck", "-listen", "0.0.0.0:"+port).CombinedOutput(); err == nil || !strings.Contains(string(text), "502") {
		t.Errorf("%v %s", err, text)
	}
}

func TestMemoryIsLimited(t *testing.T) {
	before := debug.SetMemoryLimit(-1)
	t.Cleanup(func() { debug.SetMemoryLimit(before) })
	t.Setenv("GOMEMLIMIT", "1GiB")
	if limitMemory(proxy.Options{}); debug.SetMemoryLimit(-1) != before {
		t.Error("it does not count what the environment says")
	}
	t.Setenv("GOMEMLIMIT", "")
	// With the default, the proxy fits into a container with 512 MiB.
	if limitMemory(proxy.Options{}); debug.SetMemoryLimit(-1)>>20 != 385 {
		t.Errorf("%d MiB", debug.SetMemoryLimit(-1)>>20)
	}
	if limitMemory(proxy.Options{CacheBytes: 100 << 30}); debug.SetMemoryLimit(-1)>>30 != 1 {
		t.Errorf("%d MiB for 100 GiB", debug.SetMemoryLimit(-1)>>20)
	}
}

func TestNetworks(t *testing.T) {
	list, err := networks(" 10.213.0.0/16,, fd00::/8 ")
	if err != nil || !reflect.DeepEqual(list, []netip.Prefix{netip.MustParsePrefix("10.213.0.0/16"), netip.MustParsePrefix("fd00::/8")}) {
		t.Errorf("%v %v", list, err)
	}
	if list, err := networks(""); err != nil || len(list) != 0 {
		t.Errorf("%v %v", list, err)
	}
}

// One build cannot take all connections, and all of them not more than there
// are.
func TestConnectionsAreLimited(t *testing.T) {
	inner, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	limited := &limitedListener{Listener: inner, all: 3, each: 2, peers: map[string]int{}}
	defer limited.Close()
	accepted := make(chan net.Conn, 10)
	go func() {
		for {
			conn, err := limited.Accept()
			if err != nil {
				return
			}
			accepted <- conn
		}
	}()
	dial := func() net.Conn {
		conn, err := net.Dial("tcp", inner.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { conn.Close() })
		return conn
	}
	dial()
	dial()
	first, _ := <-accepted, <-accepted
	third := dial()
	_ = third.SetReadDeadline(time.Now().Add(10 * time.Second))
	if _, err := third.Read(make([]byte, 1)); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
		t.Errorf("a third one is not turned away: %v", err)
	}
	if !limited.enter("10.0.0.1") || limited.enter("10.0.0.2") {
		t.Error("all together are not limited")
	}
	limited.leave("10.0.0.1")
	first.Close()
	first.Close() // which counts once
	dial()
	select {
	case <-accepted:
	case <-time.After(10 * time.Second):
		t.Error("one that has ended still counts")
	}
	limited.mu.Lock()
	defer limited.mu.Unlock()
	if limited.open != 2 || fmt.Sprint(limited.peers) != "map[127.0.0.1:2]" {
		t.Errorf("%d %v", limited.open, limited.peers)
	}
}

// A request that never ends keeps nothing.
func TestRequestsThatNeverEnd(t *testing.T) {
	if testing.Short() {
		t.Skip("waits for ten seconds")
	}
	dir := shortDir(t)
	listen := freeAddress(t)
	cmd := command("-listen", listen, "-admin-listen", "unix:"+filepath.Join(dir, "s"), "-admin-token-file", filepath.Join(dir, "token"), "-state-dir", filepath.Join(dir, "state"))
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	var conns []net.Conn
	for _, request := range []string{"GET /maven/x HTTP/1.1\r\nHost: x\r\nContent-Length: 1000\r\n\r\n", "GET /maven/x HTTP/1.1\r\nHost: x\r\nX: "} {
		var conn net.Conn
		var err error
		for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
			if conn, err = net.Dial("tcp", listen); err == nil {
				break
			}
		}
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		if _, err := io.WriteString(conn, request); err != nil {
			t.Fatal(err)
		}
		conns = append(conns, conn)
	}
	for i, conn := range conns {
		_ = conn.SetReadDeadline(time.Now().Add(30 * time.Second))
		if _, err := io.Copy(io.Discard, conn); err != nil && !errors.Is(err, syscall.ECONNRESET) {
			t.Errorf("%d: %v", i, err)
		}
	}
}
