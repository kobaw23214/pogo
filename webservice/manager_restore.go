package webservice

import (
	"context"
	"errors"
	"slices"
	"time"
)

// Putting a copy of a standing service's data in the place of the data it has.

const (
	// CodeRestoreInterrupted: the host was restarted while a service's data was
	// being put back.
	CodeRestoreInterrupted = "RESTORE_INTERRUPTED"

	// PhaseRestoring is the phase of a service that was stopped for its data to
	// be replaced, and is started again when it was.
	PhaseRestoring = "restoring"
)

// RestoreOrder puts a copy of a standing service's data in the place of the data
// it has.
type RestoreOrder struct {
	OperationID string
	ServiceID   string
	BackupID    string
	// Start starts the service when its data was replaced, also if it did not
	// run when the order was given. One that ran is started again in any case.
	Start bool
}

// DataRestore.State values.
const (
	RestoreRunning   = "restoring"
	RestoreSucceeded = "restored"
	RestoreFailed    = "failed"
	RestoreCancelled = "cancelled"
)

// DataRestore is what is known of the last order to put a service's data back.
type DataRestore struct {
	ServiceID   string `json:"service_id"`
	OperationID string `json:"operation_id"`
	BackupID    string `json:"backup_id"`
	// PreviousID is the backup that is made of the data the service has before
	// that is replaced. It is there once Kept is set.
	PreviousID string `json:"previous_id"`
	Kept       bool   `json:"kept"`
	State      string `json:"state"`
	// Replaced is set once the service's data is the backup. A restore that
	// failed after that failed to start the service with it. Undecided is set
	// where it is not known whether it was replaced: it is then either what it
	// was or the backup, and nothing in between.
	Replaced  bool `json:"replaced"`
	Undecided bool `json:"undecided,omitempty"`
	// Started is set when the service was started again, with the data it has
	// now, and answered.
	Started    bool      `json:"started"`
	Error      *Error    `json:"error,omitempty"`
	CreatedAt  time.Time `json:"created_at"`
	FinishedAt time.Time `json:"finished_at,omitzero"`
}

// dataRestore is a DataRestore as the host keeps it.
type dataRestore struct {
	DataRestore
	Key string `json:"key"`
}

// LastDataRestore is the last order to put a service's data back, if there was
// one.
func (m *Manager) LastDataRestore(ctx context.Context, scope Scope, serviceID string) (DataRestore, bool, error) {
	if err := ctx.Err(); err != nil {
		return DataRestore{}, false, err
	}
	scope, err := checkScope(scope)
	if err != nil {
		return DataRestore{}, false, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, err = m.reachableLocked(scope, serviceID); err != nil {
		return DataRestore{}, false, err
	}
	last, there := m.disk.Restores[serviceID]
	return last.DataRestore, there, nil
}

// RestoreData puts a copy of a standing service's data back, and answers once
// the order is accepted. Follow it with LastDataRestore, the service's record
// (its phase is PhaseRestoring while a service that ran is stopped for it) and
// the operation.
//
// The service is stopped, a backup is made of the data it has, the data is
// replaced, and the service is started again. Where one of the first three does
// not work nothing is replaced, and the service is started again as it was; the
// backup that was made for that is deleted again. Where it does not start with
// the data that was put back, it is left failed, and the error says so; the data
// it had is the backup PreviousID, to be put back by another order. A later
// order for the service ends this one where it is: nothing is started by it any
// more.
func (m *Manager) RestoreData(ctx context.Context, scope Scope, order RestoreOrder) (DataRestore, error) {
	if err := ctx.Err(); err != nil {
		return DataRestore{}, err
	}
	scope, err := checkScope(scope)
	if err != nil {
		return DataRestore{}, err
	}
	if !operationName.MatchString(order.OperationID) {
		return DataRestore{}, Fail("INVALID_ARGUMENT", "operation_id is required")
	}
	if !backupName.MatchString(order.BackupID) {
		return DataRestore{}, Fail(CodeBackupNotFound, "this service has no such backup")
	}
	requested, key := digest(order), scopeKey(scope)+":"+order.OperationID
	previous := backupID(backupReplaced, scope, order.ServiceID, order.OperationID)
	workspace := ""
	if scope.Workspace != "" {
		if workspace, err = canonicalWorkspace(scope.Workspace, m.options.Root); err != nil {
			return DataRestore{}, err
		}
	}
	scope.Workspace = workspace
	m.mu.Lock()
	if known, done, err := m.restoreOrderedLocked(scope, order.ServiceID, key, requested); done || err != nil {
		m.mu.Unlock()
		return known, err
	}
	r, backuper, err := m.dataServiceLocked(scope, order.ServiceID)
	m.mu.Unlock()
	if err != nil {
		return DataRestore{}, err
	}
	// What can be known beforehand is, while the service still runs.
	backups, err := listBackups(ctx, backuper, r)
	if err != nil {
		return DataRestore{}, err
	}
	if !slices.ContainsFunc(backups, func(b DataBackup) bool { return b.ID == order.BackupID }) {
		return DataRestore{}, Fail(CodeBackupNotFound, "this service has no such backup")
	}
	if _, err = roomForBackup(ctx, backuper, r, previous, "before its data is replaced the service's present data is backed up, and it already has as many backups as it may have"); err != nil {
		return DataRestore{}, err
	}
	m.mu.Lock()
	// Two of the same order may both have come this far.
	if known, done, err := m.restoreOrderedLocked(scope, order.ServiceID, key, requested); done || err != nil {
		m.mu.Unlock()
		return known, err
	}
	var work *dataWork
	var working context.Context
	if r, backuper, err = m.dataServiceLocked(scope, order.ServiceID); err == nil {
		err = m.restorableLocked(scope, r, order)
	}
	if err == nil {
		work, working, err = m.beginDataLocked(r.ServiceID, "", true)
	}
	if err != nil {
		m.mu.Unlock()
		return DataRestore{}, err
	}
	now := m.now()
	restore := dataRestore{Key: key, DataRestore: DataRestore{ServiceID: r.ServiceID, OperationID: order.OperationID, BackupID: order.BackupID, PreviousID: previous, State: RestoreRunning, CreatedAt: now}}
	ran := active(r.State)
	r.ControlID = key
	r.Revision++
	r.UpdatedAt = now
	if ran {
		r.State, r.Phase, r.TerminalTarget, r.LastError = "stopping", PhaseRestoring, "stopped", nil
	}
	start := ran || order.Start
	op := operation{Action: "restore", Digest: requested, ServiceID: r.ServiceID, Generation: r.Generation, Status: "accepted", Created: now}
	if start {
		op.Generation++
	}
	err = m.commitLocked(func(d *diskState) {
		d.Records[r.ServiceID] = r
		d.Operations[key] = op
		if d.Restores == nil {
			d.Restores = map[string]dataRestore{}
		}
		d.Restores[r.ServiceID] = restore
	})
	if err != nil {
		m.endDataLocked(r.ServiceID, work, DataBackup{}, err)
		m.mu.Unlock()
		return DataRestore{}, err
	}
	if cancel := m.launchCancel[r.ServiceID]; cancel != nil {
		cancel()
	}
	m.queueLocked(r.ServiceID, func() {
		over := func() { m.endData(restore.ServiceID, work, DataBackup{}, nil) }
		defer over()
		m.putBack(working, scope, backuper, restore, r, ran, start, over)
	})
	m.mu.Unlock()
	m.notify(r)
	return restore.DataRestore, nil
}

// restoreOrderedLocked answers an order that was given before.
func (m *Manager) restoreOrderedLocked(scope Scope, serviceID, key, requested string) (DataRestore, bool, error) {
	op, used := m.disk.Operations[key]
	if !used {
		if m.runs[m.runKeys[key]] != nil {
			return DataRestore{}, false, Fail("IDEMPOTENCY_CONFLICT", "operation_id was already used with different arguments")
		}
		return DataRestore{}, false, nil
	}
	if _, err := m.reachableLocked(scope, serviceID); err != nil {
		return DataRestore{}, false, err
	}
	if op.Digest != requested || op.ServiceID != serviceID {
		return DataRestore{}, false, Fail("IDEMPOTENCY_CONFLICT", "operation_id was already used with different arguments")
	}
	last, there := m.disk.Restores[serviceID]
	if !there || last.Key != key {
		return DataRestore{}, false, Fail("OPERATION_RESULT_EXPIRED", "the details of this order are no longer kept; it was not repeated")
	}
	return last.DataRestore, true, nil
}

// restorableLocked refuses an order that could not be carried out, before
// anything is stopped for it.
func (m *Manager) restorableLocked(scope Scope, r Record, order RestoreOrder) error {
	if m.dataWork[r.ServiceID] != nil {
		return dataBusy() // a restore has it stopping, and says more than that
	}
	if r.State == "stopping" {
		return Fail("SERVICE_NOT_READY", "service is already stopping")
	}
	if m.pending[r.ServiceID] != "" {
		return &Error{Code: "SERVICE_NOT_READY", Message: "a version of this service is being built or started; restore its data when that is over, or cancel it", Retryable: true}
	}
	if !active(r.State) && !order.Start {
		return nil
	}
	if !m.now().Before(r.LeaseExpiresAt) {
		return Fail("LEASE_EXPIRED", "start a new lease for this service")
	}
	if !active(r.State) {
		if err := m.quotaLocked(scope, false, true); err != nil {
			return err
		}
	}
	if r.Artifact == nil {
		if scope.Workspace == "" {
			// It runs its source as it is, and that has to be read again.
			return Fail("INVALID_PROJECT_ROOT", "host workspace must be absolute")
		}
		if _, usable := m.view.Profile(r.Spec.Profile, r.Spec.Version); !usable {
			return m.view.unavailable(r.Spec.Profile, r.Spec.Version)
		}
		return nil
	}
	result := *r.Artifact
	_, err := m.presetLocked(r, &deployment{Preset: &result}, r.Spec, false)
	return err
}

// changeRestore notes how far a restore is, if it still is the service's last.
func (m *Manager) changeRestore(restore dataRestore, change func(*dataRestore)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	last, there := m.disk.Restores[restore.ServiceID]
	if !there || last.Key != restore.Key {
		return
	}
	change(&last)
	_ = m.commitLocked(func(d *diskState) { d.Restores[restore.ServiceID] = last })
}

// putBack carries an accepted restore out, on the service's turn: r is the
// service as it was accepted. over lets go of the service's backups: they are
// free as soon as the restore says it is over.
func (m *Manager) putBack(ctx context.Context, scope Scope, backuper DataBackuper, restore dataRestore, r Record, ran, start bool, over func()) {
	id, key := restore.ServiceID, restore.Key
	finish := func(state string, why error) {
		over()
		m.changeRestore(restore, func(r *dataRestore) {
			r.State, r.FinishedAt = state, m.now()
			if why != nil {
				r.Error = asError(why)
			}
		})
		if state == RestoreCancelled {
			m.completeOp(key, context.Canceled)
		} else {
			m.completeOp(key, why)
		}
		if r, there := m.current(id); there {
			m.notify(r)
		}
	}
	superseded := &Error{Code: "OPERATION_CANCELLED", Message: "a later request for this service came before its data was replaced"}
	either := "it is not known whether the data was replaced: it is either what it was or the backup. The data from before is kept as backup " + restore.PreviousID
	// told notes how far it is.
	told := func(change func(*dataRestore)) {
		m.changeRestore(restore, change)
		if r, there := m.current(id); there {
			m.notify(r)
		}
	}
	// mine is the service while this order is its last.
	mine := func() (Record, bool) {
		m.mu.Lock()
		defer m.mu.Unlock()
		r, there := m.disk.Records[id]
		return r, there && r.ControlID == key && !m.disk.DeletingServices[id] && !m.fencedLocked(scope)
	}
	// What stops or deletes the service has ended ctx. What was told to start in
	// the meantime waits for its turn, and has the data that is put back.
	if ctx.Err() != nil {
		finish(RestoreCancelled, superseded)
		return
	}
	if ran {
		stopping, stopped := context.WithTimeout(m.ctx, 20*time.Second)
		err := errors.Join(m.options.Gateway.Revoke(stopping, r), m.options.Runner.Stop(stopping, r))
		stopped()
		if err != nil {
			if m.ctx.Err() != nil {
				return
			}
			// It is stopped as soon as that can be confirmed, like any other.
			unconfirmed := &Error{Code: "STOP_UNCONFIRMED", Message: "the service was not confirmed stopped, so its data was left as it is", Retryable: true}
			if current, yes := mine(); yes {
				current.Phase = ""
				current.LastError = &Error{Code: "STOP_UNCONFIRMED", Message: "service stop or access revocation was not confirmed", Retryable: true}
				_ = m.saveRecord(current)
			}
			finish(RestoreFailed, unconfirmed)
			return
		}
	}
	err := ctx.Err()
	if err == nil {
		_, err = backuper.BackupData(ctx, r, restore.PreviousID)
	}
	replaced, undecided := false, false
	if err == nil {
		told(func(r *dataRestore) { r.Kept = true })
		err = backuper.RestoreData(ctx, r, restore.BackupID)
		put, left := restoreAnswer(err)
		if replaced = err == nil || put; replaced {
			told(func(r *dataRestore) { r.Replaced = true })
		} else if undecided = !left; undecided {
			told(func(r *dataRestore) { r.Undecided = true })
		} else if backuper.DeleteDataBackup(ctx, r, restore.PreviousID) == nil {
			// It is of the data the service still has.
			told(func(r *dataRestore) { r.Kept = false })
		}
	}
	if m.ctx.Err() != nil {
		return
	}
	current, yes := mine()
	if !yes {
		switch {
		case replaced:
			finish(RestoreSucceeded, nil) // what the later request starts has it
			return
		case undecided:
			finish(RestoreCancelled, &Error{Code: superseded.Code, Message: "a later request for this service came while its data was being replaced; " + either})
			return
		}
		finish(RestoreCancelled, superseded)
		return
	}
	if !replaced {
		failure := *asError(dataError(ctx, err, "the restore"))
		if undecided {
			failure.Message += "; " + either
		} else {
			failure.Message += "; the data was left as it is"
		}
		err = &failure
	}
	if !start || !replaced && !ran {
		if !replaced {
			finish(RestoreFailed, err)
			return
		}
		finish(RestoreSucceeded, nil)
		return
	}
	startErr := m.startAgain(scope, current, ran)
	if startErr == nil {
		m.changeRestore(restore, func(r *dataRestore) { r.Started = true })
	}
	if m.ctx.Err() != nil {
		return
	}
	if !replaced {
		failure := *asError(err)
		if startErr == nil {
			failure.Message += ". The service was started again"
		} else {
			failure.Message += ". The service did not start again: " + asError(startErr).Error()
		}
		finish(RestoreFailed, &failure)
		return
	}
	if errors.Is(startErr, errSuperseded) {
		finish(RestoreSucceeded, nil)
		return
	}
	if startErr != nil {
		why := *asError(startErr)
		why.Message = "the data was restored, but the service did not start with it: " + why.Message + ". The data it had before is kept as backup " + restore.PreviousID
		details := map[string]any{"backup_id": restore.BackupID, "previous_id": restore.PreviousID, "replaced": true}
		for name, value := range why.Details {
			details[name] = value
		}
		why.Details = details
		finish(RestoreFailed, &why)
		return
	}
	finish(RestoreSucceeded, nil)
}

// untouched are the codes a runner refuses a restore with before it changes
// anything: the data is as it was (a runner's NOT_FOUND is an older one's, that
// has no restore at all).
var untouched = []string{CodeBackupNotFound, CodeBackupInvalid, "STORAGE_LIMIT_EXCEEDED", "STORAGE_CHECK_UNAVAILABLE", "STOP_UNCONFIRMED", "RUNNER_CAPACITY", "NOT_FOUND", "INVALID_REQUEST"}

// restoreAnswer reads what a failed restore of a runner says of the data: put
// in place, or as it was. Neither when nobody can tell: the answer did not come
// (the connection was lost, the call ended), or a runner broke off without
// saying. A runner that broke off on the way says RUNNER_UNAVAILABLE with
// details.replaced: false before it passed the point of no return, so the data
// is as it was; true after it, so the backup is put in place, by that call or
// by the runner's next inspection or start of the service, which waits for it.
func restoreAnswer(err error) (put, left bool) {
	var e *Error
	if !errors.As(err, &e) {
		return false, false
	}
	if e.Code == "RUNNER_UNAVAILABLE" {
		replaced, said := e.Details["replaced"].(bool)
		return said && replaced, said && !replaced
	}
	return false, slices.Contains(untouched, e.Code)
}

// errSuperseded: a later request for the service came in between.
var errSuperseded = &Error{Code: "OPERATION_CANCELLED", Message: "a later request for this service replaced this one"}

// startAgain makes a stopped service's next generation, of what the last one
// ran. ran: it was stopped for this and is marked as being stopped.
func (m *Manager) startAgain(scope Scope, r Record, ran bool) error {
	m.mu.Lock()
	current, there := m.disk.Records[r.ServiceID]
	if !there || current.ControlID != r.ControlID || current.Generation != r.Generation || m.disk.DeletingServices[r.ServiceID] || m.fencedLocked(scope) {
		m.mu.Unlock()
		return errSuperseded
	}
	err := error(nil)
	if !m.now().Before(current.LeaseExpiresAt) {
		err = Fail("LEASE_EXPIRED", "start a new lease for this service")
	} else if !ran {
		err = m.quotaLocked(scope, false, true)
	}
	old := current
	if ran {
		old.State, old.Phase, old.TerminalTarget = "stopped", "", ""
	}
	if err != nil {
		if ran {
			old.Revision++
			old.UpdatedAt = m.now()
			_ = m.commitLocked(func(d *diskState) { d.Records[old.ServiceID] = old })
		}
		m.mu.Unlock()
		return err
	}
	next := m.nextLocked(old, nil)
	if next.Artifact != nil {
		next.Phase = "starting"
	}
	err = m.commitLocked(func(d *diskState) { remember(d, old); d.Records[next.ServiceID] = next })
	m.mu.Unlock()
	if err != nil {
		return err
	}
	m.notify(next)
	m.launch(scope, next.ServiceID, next.Generation, "")
	started, there := m.current(next.ServiceID)
	switch {
	case !there || started.Generation != next.Generation || started.ControlID != next.ControlID:
		return errSuperseded
	case started.State == "ready":
		return nil
	case started.LastError != nil:
		return started.LastError
	}
	return &Error{Code: "START_FAILED", Message: "the service did not start"}
}

// settleRestores says of the restores that a previous process was carrying out
// that they were interrupted. Their services are stopped, if they were not.
func settleRestores(d *diskState, now time.Time) {
	for id, restore := range d.Restores {
		if _, there := d.Records[id]; !there {
			delete(d.Restores, id)
			continue
		}
		if restore.State != RestoreRunning {
			continue
		}
		message := "the host was restarted while the data was being replaced: it is either what it was or the backup"
		switch {
		case restore.Replaced:
			message = "the host was restarted after the data was replaced and before the service was started again"
		case !restore.Kept:
			message = "the host was restarted before the data was replaced: it was left as it is"
		}
		if restore.Kept {
			message += ". The data from before is kept as backup " + restore.PreviousID
		}
		restore.State, restore.FinishedAt = RestoreFailed, now
		restore.Error = &Error{Code: CodeRestoreInterrupted, Message: message, Retryable: true}
		d.Restores[id] = restore
		if op, there := d.Operations[restore.Key]; there && op.Status == "accepted" {
			op.Status, op.Error = "failed", restore.Error
			d.Operations[restore.Key] = op
		}
	}
}
