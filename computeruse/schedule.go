package computeruse

import (
	"context"
	"errors"
	"sync"
	"time"
)

// Job holds a task intent for one explicitly selected PC. Execute must honor
// cancellation and obtain live observations from its lease, never enqueue
// already-planned input or carry a lease out of the callback.
type Job struct {
	Binding Binding
	Execute func(context.Context, *Lease) error
}

// Schedule limits parallelism for this submission. Independent callers share
// the gateway's device and run exclusions. Results keep input order. An
// unavailable target is not substituted, and a failed job is never retried.
func (g *Gateway) Schedule(ctx context.Context, parallel int, jobs []Job) []error {
	results := make([]error, len(jobs))
	if parallel <= 0 {
		for i := range results {
			results[i] = ErrDenied
		}
		return results
	}
	type target struct{ principal, device string }
	devices := make(map[target]bool)
	runs := make(map[runKey]bool)
	indices := make(chan int)
	var wg sync.WaitGroup
	for range min(parallel, len(jobs)) {
		wg.Go(func() {
			for i := range indices {
				results[i] = g.execute(ctx, jobs[i])
			}
		})
	}
	for i, j := range jobs {
		if ctx.Err() != nil {
			results[i] = ctx.Err()
			continue
		}
		b := j.Binding
		d := target{b.Principal, b.Device}
		r := runKey{b.Principal, b.Run}
		switch {
		case j.Execute == nil:
			results[i] = ErrDenied
		case devices[d] || runs[r]:
			// Deterministic first intent wins, even when dispatch is serial.
			results[i] = ErrBusy
		default:
			devices[d], runs[r] = true, true
			select {
			case indices <- i:
			case <-ctx.Done():
				results[i] = ctx.Err()
			}
		}
	}
	close(indices)
	wg.Wait()
	return results
}

func (g *Gateway) execute(ctx context.Context, j Job) (err error) {
	l, err := g.Acquire(ctx, j.Binding)
	if err != nil {
		return err
	}
	task, cancel := context.WithCancel(ctx)
	finished := make(chan struct{})
	// A slow host callback must not keep a cancelled desktop armed. Join
	// the same stop request on return instead of issuing another one.
	stop := sync.OnceValue(func() error {
		cleanup, end := context.WithTimeout(context.Background(), watchdog+time.Second)
		defer end()
		return l.Stop(cleanup)
	})
	detach := context.AfterFunc(ctx, func() { _ = stop() })
	go func() {
		select {
		case <-l.Done():
			cancel()
		case <-finished:
		}
	}()
	defer func() {
		detach()
		close(finished)
		cancel()
		// Do not release a later grant or treat a lost stop ACK as success.
		err = errors.Join(err, stop())
	}()
	if task.Err() != nil {
		return task.Err()
	}
	err = j.Execute(task, l)
	return errors.Join(err, task.Err())
}
