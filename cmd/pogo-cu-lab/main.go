// Command pogo-cu-lab exercises the real Pogo device protocol against
// synthetic forms. The only exposed endpoint is a temporary mTLS listener.
package main

import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"slices"
	"strings"
	"sync"
	"time"

	cu "github.com/yosukeno/pogo/computeruse"
	"github.com/yosukeno/pogo/computeruse/ledger"
	"github.com/yosukeno/pogo/computeruse/protocol"
	"github.com/yosukeno/pogo/computeruse/sim"
	"github.com/yosukeno/pogo/internal/culabcert"
)

const principal = "lab_owner"

type options struct {
	listen, external, dir   string
	local, parallel, rounds int
	timeout, hold           time.Duration
}

func main() {
	var o options
	flag.StringVar(&o.listen, "listen", "127.0.0.1:0", "specific private or loopback IP:port for this test")
	flag.IntVar(&o.local, "local", 2, "number of independent local simulators")
	flag.IntVar(&o.parallel, "parallel", 2, "maximum simultaneous tasks")
	flag.IntVar(&o.rounds, "rounds", 1, "number of complete test rounds per device")
	flag.StringVar(&o.external, "external", "", "additional external simulator IDs, comma-separated")
	flag.StringVar(&o.dir, "dir", "", "new private directory for external simulator credentials only")
	flag.DurationVar(&o.timeout, "timeout", 2*time.Minute, "overall deadline including external startup")
	flag.DurationVar(&o.hold, "hold", 0, "hold first batch of leases to test renewal")
	flag.Parse()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	err := run(ctx, o)
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, "pogo-cu-lab:", err)
		os.Exit(1)
	}
}

func run(parent context.Context, o options) error {
	addr, err := net.ResolveTCPAddr("tcp", o.listen)
	if err != nil || !(addr.IP.IsLoopback() || addr.IP.IsPrivate()) || (!addr.IP.IsLoopback() && o.external == "") {
		return errors.New("use a loopback address or explicitly select external nodes with a private IP")
	}
	if o.local < 0 || o.local > 256 || o.parallel < 1 || o.parallel > 256 || o.rounds < 1 || o.rounds > 1000 || o.timeout <= 0 || o.timeout > 25*time.Minute || o.hold < 0 || o.hold >= time.Minute {
		return errors.New("invalid device count, concurrency, repeat count, or duration")
	}
	var ids []string
	if o.external != "" {
		if o.dir == "" {
			return errors.New("-external needs a new -dir")
		}
		ids = strings.Split(o.external, ",")
	}
	external := len(ids)
	if o.local+external < 1 || o.local+external > 256 {
		return errors.New("use 1 to 256 devices")
	}
	for i := range o.local {
		ids = append(ids, fmt.Sprintf("local_%03d", i+1))
	}
	ca, err := culabcert.New(addr.IP)
	if err != nil {
		return err
	}
	store, err := ledger.Open(":memory:")
	if err != nil {
		return err
	}
	defer store.Close()
	g := cu.New(store)
	configs := map[string]*tls.Config{}
	for i, id := range ids {
		cert, err := ca.Issue(id)
		if err != nil {
			return err
		}
		if err = store.Register(ledger.Device{ID: id, Principal: principal, Fingerprint: cu.Fingerprint(cert.Leaf)}); err != nil {
			return err
		}
		if i < external {
			if err := ca.Export(o.dir, id, cert); err != nil {
				return err
			}
		} else {
			configs[id] = &tls.Config{RootCAs: ca.Pool, Certificates: []tls.Certificate{cert}}
		}
	}
	ln, err := net.ListenTCP("tcp", addr)
	if err != nil {
		return err
	}
	endpoint := "wss://" + ln.Addr().String() + cu.ConnectPath
	ctx, cancel := context.WithTimeout(parent, o.timeout)
	defer cancel()
	srv := http.Server{Handler: g, TLSConfig: cu.ServerTLS(ca.Server, ca.Pool), ReadHeaderTimeout: 5 * time.Second, MaxHeaderBytes: 8192}
	go func() {
		if err := srv.ServeTLS(ln, "", ""); !errors.Is(err, http.ErrServerClosed) {
			cancel()
		}
	}()
	var nodes sync.WaitGroup
	defer func() {
		srv.Close()
		g.Close()
		cancel()
		nodes.Wait()
	}()
	fmt.Printf("endpoint=%s local=%d external=%d\n", endpoint, o.local, external)
	for id, cfg := range configs {
		nodes.Go(func() {
			n := &sim.Node{Device: id}
			if err := n.Run(ctx, endpoint, cfg); err != nil && ctx.Err() == nil {
				fmt.Fprintln(os.Stderr, id, err)
				cancel()
			}
		})
	}
	for {
		list, err := g.Devices(principal)
		if err != nil {
			return err
		}
		if len(list) == len(ids) && !slices.ContainsFunc(list, func(d cu.DeviceStatus) bool { return d.State != "ready" }) {
			break
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("waiting for devices: %w", ctx.Err())
		case <-time.After(50 * time.Millisecond):
		}
	}
	fmt.Printf("ready=%d parallel=%d rounds=%d\n", len(ids), min(o.parallel, len(ids)), o.rounds)
	started := time.Now()
	for round := 1; round <= o.rounds; round++ {
		jobs := make([]cu.Job, len(ids))
		for i, id := range ids {
			b := cu.Binding{Principal: principal, Device: id, Agent: "test_agent", Revision: "r1", Session: protocol.NewID(), Run: protocol.NewID(), ModelRoute: "no_model", Slot: "demo", TTL: 90 * time.Second, Capabilities: []string{"tree", "set_value", "invoke"}}

			jobs[i] = cu.Job{Binding: b, Execute: func(ctx context.Context, lease *cu.Lease) error {
				hold := time.Duration(0)
				if round == 1 && i < o.parallel {
					hold = o.hold
				}
				return exercise(ctx, g, b, lease, round, hold)
			}}
		}
		for i, err := range g.Schedule(ctx, o.parallel, jobs) {
			if err != nil {
				return fmt.Errorf("device %s round %d: %w", ids[i], round, err)
			}
		}
	}
	list, err := g.Devices(principal)
	if err != nil {
		return err
	}
	for _, d := range list {
		unresolved, err := store.Unresolved(principal, d.Device)
		if err != nil || len(unresolved) != 0 || d.Busy || d.State != "ready" {
			return fmt.Errorf("device %s did not settle", d.Device)
		}
	}
	n := len(ids) * o.rounds
	fmt.Printf("PASS tasks=%d verified_actions=%d busy_refusals=%d stale_refusals=%d unresolved=0 elapsed=%v\n", n, 2*n, n, n, time.Since(started).Round(time.Millisecond))
	return nil
}

// Exercise only the synthetic simulator's well-known controls. A second
// request must not acquire this device. An old screenshot/ref must not write.
func exercise(ctx context.Context, g *cu.Gateway, b cu.Binding, lease *cu.Lease, round int, hold time.Duration) error {
	id := b.Device
	b.Run = protocol.NewID()
	if _, err := g.Acquire(ctx, b); !errors.Is(err, cu.ErrBusy) {
		return errors.New("second reservation not rejected as busy")
	}
	if hold > 0 {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(hold):
		}
	}
	text := fmt.Sprintf("合成测试 %s %d", id, round)
	before, err := lease.Observe(ctx)
	if err != nil {
		return fmt.Errorf("observe: %w", err)
	}
	receipt, err := lease.Act(ctx, before.ID, protocol.Operation{Kind: "set_value", Ref: "title", Text: text})
	if err != nil {
		return fmt.Errorf("set: %w", err)
	}
	if receipt.Status != "verified" {
		return errors.New("set was not verified")
	}
	save := protocol.Operation{Kind: "invoke", Ref: "save"}
	if _, err = lease.Act(ctx, before.ID, save); !errors.Is(err, cu.ErrStale) {
		return errors.New("stale observation not rejected")
	}
	edited, err := lease.Observe(ctx)
	if err != nil {
		return err
	}
	if !matches(edited, "title", text) || !matches(edited, "save", fmt.Sprintf("保存（%d）", round-1)) {
		return errors.New("incorrect target or duplicate save")
	}
	receipt, err = lease.Act(ctx, edited.ID, save)
	if err != nil {
		return fmt.Errorf("save: %w", err)
	}
	if receipt.Status != "verified" {
		return errors.New("save was not verified")
	}
	after, err := lease.Observe(ctx)
	if err != nil {
		return err
	}
	if !matches(after, "title", text) || !matches(after, "save", fmt.Sprintf("保存（%d）", round)) {
		return errors.New("unexpected state after save")
	}
	return nil
}

func matches(o cu.Observation, ref, name string) bool {
	return slices.ContainsFunc(o.Nodes, func(n protocol.Node) bool { return n.Ref == ref && n.Name == name })
}
