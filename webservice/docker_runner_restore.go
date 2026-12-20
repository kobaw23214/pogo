package webservice

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// What replaces data is laid out beside it first, in the same volume, and then
// takes its place by a few renames. A record in the state directory says how far
// that has come. Before the point of no return the data is as it was; from then
// on it is the backup, whoever finishes it, and no generation starts before that.

const (
	stagePrefix  = ".pogo-restore-" // as in pythonData
	restoreStage = 10 * time.Minute
	restoreSwap  = 2 * time.Minute

	meterPatience = 10 * time.Second
	sweepAgain    = time.Minute

	// The states of a stagedRestore.
	restoreStaging   = "staging"   // the data is as it was
	restoreReplacing = "replacing" // and is the backup's when this is over
)

// stagedRestore is the record of a backup that takes the place of data.
type stagedRestore struct {
	Labels map[string]string `json:"labels"` // of the service
	Data   string            `json:"data"`   // its volume
	Stage  string            `json:"stage"`  // where in it
	State  string            `json:"state"`
}

// RestoreData puts a backup in the place of the data of a service that does not
// run. Until all of the backup lies beside the data, the data is as it was: a
// failure that is not of a kind of its own says in details.replaced which it is.
func (r *DockerRunner) RestoreData(ctx context.Context, rec Record, id string) (err error) {
	if err := r.checkBackup(rec, id); err != nil {
		return err
	}
	parent, replaced := ctx, false
	defer func() {
		var typed *Error
		if err == nil || parent.Err() != nil || errors.As(err, &typed) && typed.Code != "RUNNER_UNAVAILABLE" {
			return
		}
		message := "the backup could not be put into the place of the data, which is as it was"
		if typed != nil {
			message = typed.Message
		} else {
			log.Printf("web backup: %v", err)
		}
		err = &Error{Code: "RUNNER_UNAVAILABLE", Message: message, Retryable: true, Details: map[string]any{"replaced": replaced}}
	}()
	ctx, end, err := r.dataTask(ctx)
	if err != nil {
		return err
	}
	defer end()
	base := r.dataBase(rec)
	unlock, err := r.lockData(ctx, base)
	if err != nil {
		return err
	}
	defer unlock()
	if err := r.finishRestore(ctx, base); err != nil {
		return err
	}
	saved, err := r.findBackup(ctx, rec, id)
	if err != nil {
		return err
	}
	containers, err := r.serviceContainers(ctx, rec)
	if err != nil {
		return err
	}
	for _, c := range containers {
		// Also one that Docker may start again at any time.
		if c.State.Running || c.State.Restarting || c.State.Paused || c.restarted() {
			return &Error{Code: "STOP_UNCONFIRMED", Message: "the service is not stopped; its data is replaced only while it is", Retryable: true}
		}
	}
	if err := r.checkRestore(ctx, rec, saved); err != nil {
		return err
	}
	_, _, _, _, data := r.names(rec)
	if err := r.ensureVolume(ctx, data, r.labels(rec, false)); err != nil {
		return err
	}
	restore := stagedRestore{Labels: r.labels(rec, false), Data: data, Stage: stagePrefix + randomID(""), State: restoreStaging}
	err = r.saveStaged(base, restore)
	if err == nil {
		r.awaitMeters(ctx, data)
	}
	stage := r.dataHelper(restore.Labels, base+"-data-help", "stage", map[string]any{"data": serviceDataDir, "backup": resultDir, "digest": saved.Digest, "stage": restore.Stage, "owner": []int{1000, 1000}},
		[]string{"CHOWN", "DAC_OVERRIDE", "FOWNER"}, restoreStage, volumeMount(data, serviceDataDir, false), volumeMount(saved.Volume, resultDir, true))
	if err == nil {
		err = r.helper(ctx, stage, nil, nil)
	}
	if err == nil {
		err = ctx.Err()
	}
	if err == nil {
		restore.State = restoreReplacing
		err = r.saveStaged(base, restore)
	}
	if err != nil {
		// Back to what was. If that cannot be done now, it is done before anything
		// else happens to the data.
		back, cancel := r.lasting(ctx, restoreSwap)
		defer cancel()
		if undo := r.finishRestore(back, base); undo != nil {
			log.Printf("web backup: what was staged in %s could not be removed: %v", data, undo)
		}
		return err
	}
	// Nobody calls this off any more.
	replaced = true
	finish, cancel := r.lasting(ctx, restoreSwap)
	defer cancel()
	if err := r.finishRestore(finish, base); err != nil {
		log.Printf("web backup: the data in %s could not be replaced: %v", data, err)
		return runnerUnavailable("the backup is being put into its place")
	}
	return nil
}

// checkRestore refuses a backup that would be too much for the service or its
// account. An account that has too much is stopped, with all its services.
func (r *DockerRunner) checkRestore(ctx context.Context, rec Record, saved savedBackup) error {
	var of struct{ Need int64 }
	if err := r.helper(ctx, r.dataHelper(r.labels(rec, false), r.dataBase(rec)+"-data-help", "need", map[string]any{"backup": resultDir, "digest": saved.Digest}, nil, backupFinish, volumeMount(saved.Volume, resultDir, true)), &of, nil); err != nil {
		return err
	}
	need := of.Need
	tooMuch := func(what string, limit int64) error {
		return &Error{Code: "STORAGE_LIMIT_EXCEEDED", Message: fmt.Sprintf("the backup takes %d MiB, and with it %s would have more than %d MiB of data", (need+1<<20-1)>>20, what, limit>>20), Details: map[string]any{"limit": "data"}}
	}
	if need > r.opts.DataBytesLimit {
		return tooMuch("the service", r.opts.DataBytesLimit)
	}
	records, err := r.storageRecords(rec.Owner)
	if err != nil {
		return storageUnavailable()
	}
	result, err := r.measureOwnerLocked(ctx, records)
	if err != nil {
		return err
	}
	if len(result.warnings) > 0 {
		return storageUnavailable()
	}
	var all, own int64
	for _, other := range records {
		name, _, _, _, data := r.names(other)
		if r.dataReplaced(data) {
			return storageUnavailable() // and how much it will be is not known
		}
		if usage := result.usage[name]; usage != nil {
			all = max(all, usage.OwnerDataBytes)
			if r.dataBase(other) == r.dataBase(rec) {
				own = max(own, usage.DataBytes)
			}
		}
	}
	if storageAdd(all-own, need) > r.opts.OwnerDataBytesLimit {
		return tooMuch("the account", r.opts.OwnerDataBytesLimit)
	}
	return nil
}

func (r *DockerRunner) saveStaged(base string, restore stagedRestore) error {
	data, err := json.Marshal(restore)
	if err != nil {
		return err
	}
	// Not measured from before there is more in it than its data.
	r.data.mu.Lock()
	r.data.replaced[restore.Data] = true
	r.data.replacements[restore.Data]++
	r.data.mu.Unlock()
	return writePrivate(r.backupState(base+".restore"), data)
}

func loadStaged(file string) (stagedRestore, error) {
	var restore stagedRestore
	data, err := os.ReadFile(file)
	if err != nil {
		return restore, err
	}
	base := strings.TrimSuffix(filepath.Base(file), ".restore")
	if json.Unmarshal(data, &restore) != nil || restore.Data != base+"-data" || !strings.HasPrefix(restore.Stage, stagePrefix) || !runnerID.MatchString(strings.TrimPrefix(restore.Stage, ".")) || restore.State != restoreStaging && restore.State != restoreReplacing {
		return restore, fmt.Errorf("the record %s of a restore is damaged", filepath.Base(file))
	}
	return restore, nil
}

// finishRestore takes a restore that was begun to its end: back to what was, or
// on to the backup. The caller has the lock of the data.
func (r *DockerRunner) finishRestore(ctx context.Context, base string) error {
	file := r.backupState(base + ".restore")
	restore, err := loadStaged(file)
	if errors.Is(err, os.ErrNotExist) {
		r.notReplaced(base)
		return nil
	}
	if err != nil {
		return err
	}
	action := "discard"
	if restore.State == restoreReplacing {
		action = "swap"
	}
	help := r.dataHelper(restore.Labels, base+"-data-help", action, map[string]any{"data": serviceDataDir, "stage": restore.Stage}, []string{"DAC_OVERRIDE", "FOWNER"}, restoreSwap, volumeMount(restore.Data, serviceDataDir, false))
	// What an earlier process began may still go on.
	if err := r.removeContainer(ctx, help.name); err != nil {
		return err
	}
	// Docker would make an empty one.
	err = r.ownedResource(ctx, "/volumes/"+restore.Data, restore.Labels)
	if err == nil {
		err = r.helper(ctx, help, nil, nil)
	}
	if err != nil && !statusIs(err, 404) {
		return err
	}
	if err := os.Remove(file); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	r.notReplaced(base)
	return nil
}

// awaitMeters waits a while until who has begun to measure data is done: it would
// find its directories changing. Nobody begins to measure what is replaced, and
// what was found of it meanwhile is not used.
func (r *DockerRunner) awaitMeters(ctx context.Context, volume string) {
	limited, cancel := context.WithTimeout(ctx, r.data.meters)
	defer cancel()
	r.storageMu.Lock()
	if r.awaitMetersLocked(limited, []string{volume}) != nil && ctx.Err() == nil {
		log.Printf("web backup: %s is still being measured, and is replaced all the same", volume)
	}
}

func (r *DockerRunner) notReplaced(base string) {
	r.data.mu.Lock()
	defer r.data.mu.Unlock()
	delete(r.data.replaced, base+"-data")
}

func (r *DockerRunner) dataReplaced(volume string) bool {
	r.data.mu.Lock()
	defer r.data.mu.Unlock()
	return r.data.replaced[volume]
}

func (r *DockerRunner) dataReplacements(volume string) int {
	r.data.mu.Lock()
	defer r.data.mu.Unlock()
	return r.data.replacements[volume]
}

// loadRestores finds the data that an earlier process was replacing.
func (r *DockerRunner) loadRestores() error {
	unfinished, _ := filepath.Glob(r.backupState(".new-*")) // see writePrivate
	for _, file := range unfinished {
		_ = os.Remove(file)
	}
	files, err := filepath.Glob(r.backupState("*.restore"))
	for _, file := range files {
		if restore, err := loadStaged(file); err == nil {
			r.data.replaced[restore.Data] = true
		}
	}
	return err
}

// ReconcileBackups is the runner's regular look after the data of services. It
// resumes what an earlier process had paused, and finishes what it was replacing;
// now and then it removes what attempts have left.
func (r *DockerRunner) ReconcileBackups(ctx context.Context) error {
	l := &r.data
	if !l.sweepMu.TryLock() {
		return nil
	}
	defer l.sweepMu.Unlock()
	entries, err := os.ReadDir(r.backupState(""))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	var failures []error
	for _, entry := range entries {
		base, isPause := strings.CutSuffix(entry.Name(), ".paused")
		if !isPause {
			var isRestore bool
			if base, isRestore = strings.CutSuffix(entry.Name(), ".restore"); !isRestore {
				continue
			}
		}
		unlock, free := r.tryLockData(base)
		if !free {
			continue // somebody is at it
		}
		if isPause {
			// One that was asked for may come about only now.
			info, missing := entry.Info()
			err = r.resume(ctx, r.backupState(entry.Name()), missing == nil && time.Since(info.ModTime()) > pauseLate)
		} else {
			err = r.finishRestore(ctx, base)
		}
		unlock()
		if err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", entry.Name(), err))
		}
	}
	if time.Since(l.swept) >= sweepInterval {
		l.swept = time.Now()
		if err := r.sweepBackups(ctx); err != nil {
			failures = append(failures, err)
			l.swept = l.swept.Add(sweepAgain - sweepInterval)
		}
	}
	return errors.Join(failures...)
}
