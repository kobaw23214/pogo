package mcpclient

import (
	"context"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// For independent interop, set POGO_EVENTS_REFERENCE_DIR to a built checkout of
// modelcontextprotocol/typescript-sdk at 5ebb589b970bfc8f98e344e13299f8eb76ff8cd1.
// The same checked-in example server drives both transports, including the
// demo's HTTP bearer principal; ordinary Go test runs need no Node dependency.
func TestEventsOfficialReference(t *testing.T) {
	root := os.Getenv("POGO_EVENTS_REFERENCE_DIR")
	if root == "" {
		t.Skip("no official TypeScript Events reference checkout configured")
	}
	work := filepath.Join(root, "examples", "events")
	node, err := exec.LookPath("node")
	if err != nil {
		t.Fatal(err)
	}
	serverArgs := []string{"--import", filepath.Join(work, "node_modules", "tsx", "dist", "loader.mjs"), "server.ts"}
	for _, transport := range []string{"stdio", "http"} {
		t.Run(transport, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			cfg := &ServerConfig{Command: node, Cwd: work, Args: serverArgs}
			if transport == "http" {
				port, err := net.Listen("tcp", "127.0.0.1:0")
				if err != nil {
					t.Fatal(err)
				}
				addr := port.Addr().String()
				port.Close()
				_, portNumber, _ := net.SplitHostPort(addr)
				cmd := exec.CommandContext(ctx, node, append(slices.Clone(serverArgs), "--http", "--port", portNumber)...)
				cmd.Dir = work
				cmd.Stderr = os.Stderr
				if err = cmd.Start(); err != nil {
					t.Fatal(err)
				}
				defer func() { cancel(); _ = cmd.Wait() }()
				cfg = &ServerConfig{URL: "http://" + addr + "/mcp", BearerToken: "demo-token"}
			}
			c, err := NewEventsClient(ctx, cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			for {
				err = c.Discover(ctx)
				if err == nil {
					break
				}
				if transport == "stdio" {
					t.Fatalf("discover: %v", err)
				}
				select {
				case <-ctx.Done():
					t.Fatalf("discover: %v", err)
				case <-time.After(100 * time.Millisecond):
				}
			}
			ds, err := c.List(ctx)
			if err != nil {
				t.Fatal(err)
			}
			i := slices.IndexFunc(ds, func(d EventDescriptor) bool { return d.Name == "timer.tick" && slices.Contains(d.Delivery, "push") })
			if i < 0 {
				t.Fatalf("timer.tick unavailable in %v", ds)
			}
			done := errors.New("reference event received")
			var anchor bool
			err = c.Stream(ctx, ds[i], nil, nil, func(f EventFrame) error {
				t.Logf("notification=%s cursor_present=%t", f.Kind, f.Cursor != nil)
				if f.Kind == "active" {
					anchor = true
				}
				if f.Kind == "event" {
					if !anchor || f.EventID == "" {
						return errors.New("invalid reference occurrence")
					}
					if err := ds[i].ValidatePayload(f.Data); err != nil {
						return err
					}
					return done
				}
				return nil
			})
			if !errors.Is(err, done) {
				t.Fatal(err)
			}
		})
	}
}
