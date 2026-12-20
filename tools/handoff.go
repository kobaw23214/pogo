package tools

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"sync"
	"time"

	"github.com/yosukeno/pogo/mcpobserve"
)

// A foreground command that reaches its time limit is handed to the
// background instead of being killed, where the session has a job runner.
//
// Killing it threw away whatever the command had done, and the usual next move
// was to run the same thing again with a longer timeout or in the background:
// minutes spent twice on a build or a test suite that only needed a little
// longer. yield_after already let a model hand a command over on purpose; this
// is the same handover for the model that did not know it would be needed.
//
// What it must not do is make every command pay for the possibility. A job is
// durable: a record written and synced at each step, a log, a slot in the
// scheduler. So until its time limit a foreground command is none of that. It
// has no record, no log and no slot, no listing shows it, and one that finishes
// in time returns exactly what it always did. The one thing that differs from
// the start is whose context the process hangs off: the session's, like every
// job's, so that it can outlive the call that started it.
//
// At the limit the runner takes it over if it can: the session has room for
// another job (maxShellJobs), the scheduler has a slot free now, and the record
// can be saved. The command becomes a background job whose log starts with what
// it has printed so far, and the call returns a receipt. From then on it is a
// job like any other: its completion is reported to the model, shell_task
// reads or stops it, and it ends at MaxBashTimeout from its start
// if it has not ended before. If the runner cannot take it over, or the limit
// already is that ceiling, the command ends the way it used to: stopped, and
// reported as timed out.

// errTimeLimit is the cause a foreground command is cancelled with when it
// reaches its time limit and cannot be handed over.
var errTimeLimit = errors.New("command reached its time limit")

// handoffCeiling is how long after its start a command that was handed over
// may still be running: the original foreground ceiling. A variable so that a
// test does not have to wait ten minutes to see it enforced.
var handoffCeiling = MaxBashTimeout

// handoffKeepBytes is how much of a command's output from before the handover
// is carried into the job's log: the newest megabyte. The foreground result
// would have shown less than that. What came before is counted in a first line
// of the log and not kept.
const handoffKeepBytes = 1 << 20

// foregroundRun is one foreground command the runner may take over.
type foregroundRun struct {
	mu       sync.Mutex
	pending  []byte          // raw output so far, the newest handoffKeepBytes of it
	dropped  int64           // bytes that fell off the front of pending
	writer   *shellJobWriter // set at the handover; output goes to the job from then on
	job      *shellJob       // set at the handover
	observer func(Partial)   // the call's live output; cleared when the call returns
	finished bool
	result   Result
	err      error
	done     chan struct{}
}

// Write receives the command's raw output: held until a handover, the job's
// from then on.
func (f *foregroundRun) Write(p []byte) (int, error) {
	f.mu.Lock()
	if w := f.writer; w != nil {
		f.mu.Unlock()
		return w.Write(p)
	}
	f.pending = append(f.pending, p...)
	if over := len(f.pending) - handoffKeepBytes; over > 0 {
		f.dropped += int64(over)
		f.pending = append([]byte(nil), f.pending[over:]...)
	}
	f.mu.Unlock()
	return len(p), nil
}

func (f *foregroundRun) partial(p Partial) {
	f.mu.Lock()
	observer := f.observer
	f.mu.Unlock()
	if observer != nil {
		observer(p)
	}
}

func (f *foregroundRun) detach() {
	f.mu.Lock()
	f.observer = nil
	f.mu.Unlock()
}

// foreground runs a plain foreground command, and hands it to the background
// at its time limit when it can.
func (r *ShellJobRunner) foreground(ctx context.Context, t *Bash, args bashArgs, onPartial func(Partial)) (Result, error) {
	limit := t.timeLimit(args)
	if limit >= handoffCeiling {
		// Nothing to hand over to: the limit is the ceiling.
		return t.executeCommand(ctx, args, onPartial, nil)
	}
	r.mu.Lock()
	if r.closed || r.ctx.Err() != nil {
		r.mu.Unlock()
		return t.executeCommand(ctx, args, onPartial, nil)
	}
	// Close waits for this process like any other the runner started.
	r.wg.Add(1)
	r.mu.Unlock()

	jobCtx, cancel := context.WithCancelCause(mcpobserve.WithMetadata(r.ctx, mcpobserve.MetadataFrom(ctx)))
	f := &foregroundRun{observer: onPartial, done: make(chan struct{})}
	started := time.Now()
	managed := args
	managed.ceiling = handoffCeiling
	go func() {
		defer r.wg.Done()
		defer cancel(nil)
		res, err := t.executeCommand(jobCtx, managed, f.partial, f)
		f.mu.Lock()
		f.finished, f.result, f.err = true, res, err
		job := f.job
		f.mu.Unlock()
		if job != nil {
			r.settle(jobCtx, job, res, err)
		}
		close(f.done)
	}()

	timer := time.NewTimer(limit)
	defer timer.Stop()
	select {
	case <-f.done:
	case <-ctx.Done():
		cancel(nil)
		<-f.done
	case <-timer.C:
		if record, ok := r.takeOver(t, args, f, started, func() { cancel(nil) }); ok {
			f.detach()
			return handoffReceipt(record, limit), nil
		}
		// No room, or it finished in the same instant. Stopping a finished
		// command changes nothing; stopping a running one is the old timeout.
		cancel(errTimeLimit)
		<-f.done
	}
	f.detach()
	return f.result, f.err
}

// takeOver makes a running foreground command a background job. It reports
// false, having changed nothing, when the command has already finished or the
// session cannot hold another job right now.
func (r *ShellJobRunner) takeOver(t *Bash, args bashArgs, f *foregroundRun, started time.Time, cancel context.CancelFunc) (ShellJobRecord, bool) {
	// Held throughout: the command's output waits, and so does its ending, so
	// the job is either made before the command is seen to finish or not at all.
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.finished {
		return ShellJobRecord{}, false
	}
	dir, err := t.workdir(args.Workdir)
	if err != nil {
		return ShellJobRecord{}, false
	}
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return ShellJobRecord{}, false
	}
	id := "shell_" + hex.EncodeToString(nonce[:])

	r.hookMu.Lock()
	r.mu.Lock()
	if r.closed || r.ctx.Err() != nil || r.countLocked("running") >= maxShellJobs {
		r.mu.Unlock()
		r.hookMu.Unlock()
		return ShellJobRecord{}, false
	}
	release, ok := r.scheduler.tryAcquire(r.owner, r.session)
	if !ok {
		r.mu.Unlock()
		r.hookMu.Unlock()
		return ShellJobRecord{}, false
	}
	log, err := r.root.OpenFile(id+".log", os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err != nil {
		release()
		r.mu.Unlock()
		r.hookMu.Unlock()
		return ShellJobRecord{}, false
	}
	job := &shellJob{
		disk: shellJobDisk{Version: 1, ShellJobRecord: ShellJobRecord{
			TaskID: id, Command: args.Command, Workdir: dir, Description: boundResultText(args.Description, 512, 4),
			Status: "running", StartedAt: started.UnixMilli(), Revision: 1, Background: true,
		}},
		log: log, done: make(chan struct{}),
		// The slot is the job's for as long as its process lives, and the
		// process ends with this context: settle runs right after.
		cancel: cancel,
	}
	if err := r.save(job.disk); err != nil {
		release()
		log.Close()
		r.root.Remove(id + ".log")
		r.mu.Unlock()
		r.hookMu.Unlock()
		return ShellJobRecord{}, false
	}
	r.jobs[id] = job
	record := job.disk.ShellJobRecord
	r.mu.Unlock()
	r.hook(r.hooks.OnStart, record)
	r.hookMu.Unlock()

	// The slot goes back when the job has settled, whichever way it ends.
	go func() {
		<-job.done
		release()
	}()

	// The log begins with what the command printed while it was in the
	// foreground, through the job's own writer so that its counts, its tail and
	// its limit all see it.
	w := &shellJobWriter{runner: r, job: job}
	if f.dropped > 0 {
		fmt.Fprintf(w, "[pogo: %d bytes of earlier output, printed before this command was moved to the background, are not kept]\n", f.dropped)
	}
	if len(f.pending) > 0 {
		_, _ = w.Write(f.pending)
	}
	f.pending = nil
	f.writer, f.job = w, job

	r.mu.Lock()
	record = cloneShellRecord(job.disk.ShellJobRecord)
	r.mu.Unlock()
	return record, true
}

// handoffReceipt is what the model is told when its foreground command was
// moved to the background at its time limit.
func handoffReceipt(record ShellJobRecord, limit time.Duration) Result {
	receipt := shellJobReceipt(record)
	text := fmt.Sprintf("The command reached its %.0f-second foreground limit. It was not stopped. Shell task %s continues in the background "+
		"with a total limit of %.0f seconds. Do not run the command again. Its result will be delivered to this session.",
		limit.Seconds(), record.TaskID, handoffCeiling.Seconds())
	receipt.Text = text
	if receipt.Payload != nil {
		receipt.Payload.Text = text
	}
	return receipt
}
