package webservice

import (
	"context"
	"errors"
	"io"
	"regexp"
	"sort"
	"time"
)

// Copies of a standing service's data: made, taken out of the platform, put in
// and put back.

const (
	// MaxDataBackups is how many copies of its data a service may have. The one
	// that is made of the present data before a copy is put back counts.
	MaxDataBackups = 5

	// CodeDataBusy: a copy of this service's data is being made, received, put
	// back or deleted.
	CodeDataBusy = "DATA_BUSY"
	// CodeDataTimeout: a copy of it took longer than it may.
	CodeDataTimeout = "DATA_TIMEOUT"

	// dataWait bounds one copy of a service's data, in either direction.
	dataWait = 30 * time.Minute
)

// The host names a backup for the order that made it, so that the order can be
// given again: one made on request, one that was uploaded, and one of the data
// that a restore replaced.
const (
	backupMade     = "bak_"
	backupUploaded = "upl_"
	backupReplaced = "pre_"
)

var backupName = regexp.MustCompile(`^(bak|upl|pre)_[0-9a-f]{32}$`)

func backupID(kind string, scope Scope, serviceID, operationID string) string {
	return kind + digest([]string{kind, scopeKey(scope), serviceID, operationID})[:32]
}

// dataWork is one of the orders that have a service's backups to themselves.
type dataWork struct {
	making string // the backup that is made on request, if one is
	// turn: it has the service's turn, and what stops the service ends it.
	turn   bool
	cancel context.CancelFunc
	done   chan struct{}
	backup DataBackup
	err    error
}

// dataServiceLocked is a standing service whose data the platform can back up.
func (m *Manager) dataServiceLocked(scope Scope, id string) (Record, DataBackuper, error) {
	r, err := m.reachableLocked(scope, id)
	if err != nil {
		return Record{}, nil, err
	}
	if scope.Unit == "" {
		return Record{}, nil, Fail("INVALID_ARGUMENT", "only the data of a standing service is backed up")
	}
	backuper, backs := m.options.Runner.(DataBackuper)
	if !backs || !m.view.Negotiated || !m.view.Has(FeatureDataBackup) {
		return Record{}, nil, &Error{Code: "FEATURE_UNAVAILABLE", Message: "this platform's runner cannot back up a service's data"}
	}
	return r, backuper, nil
}

func (m *Manager) dataService(ctx context.Context, scope Scope, id string) (Record, DataBackuper, error) {
	if err := ctx.Err(); err != nil {
		return Record{}, nil, err
	}
	scope, err := checkScope(scope)
	if err != nil {
		return Record{}, nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.dataServiceLocked(scope, id)
}

func dataBusy() *Error {
	return &Error{Code: CodeDataBusy, Message: "a backup of this service's data is being made, received, restored or deleted; try again when that is over", Retryable: true}
}

// beginDataLocked gives an order a service's backups, or refuses it.
func (m *Manager) beginDataLocked(serviceID, making string, turn bool) (*dataWork, context.Context, error) {
	if m.dataWork[serviceID] != nil {
		return nil, nil, dataBusy()
	}
	ctx, cancel := context.WithTimeout(m.ctx, dataWait)
	work := &dataWork{making: making, turn: turn, cancel: cancel, done: make(chan struct{})}
	if m.dataWork == nil {
		m.dataWork = map[string]*dataWork{}
	}
	m.dataWork[serviceID] = work
	return work, ctx, nil
}

func (m *Manager) endData(serviceID string, work *dataWork, backup DataBackup, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.endDataLocked(serviceID, work, backup, err)
}

func (m *Manager) endDataLocked(serviceID string, work *dataWork, backup DataBackup, err error) {
	if m.dataWork[serviceID] != work {
		return // it has ended
	}
	delete(m.dataWork, serviceID)
	work.cancel()
	work.backup, work.err = backup, err
	close(work.done)
}

// cancelDataLocked ends what is being done with a service's data: all of it when
// the service is deleted, and what has its turn when it is stopped. A restart or
// the next version waits for its turn instead: who has a backup made before it
// wants to have both. A copy that is cut off leaves nothing; data that is being
// replaced is either what it was or the backup.
func (m *Manager) cancelDataLocked(serviceID string, deleted bool) {
	if work := m.dataWork[serviceID]; work != nil && (deleted || work.turn) {
		work.cancel()
	}
}

// DataBackups lists the copies of a standing service's data, newest first.
func (m *Manager) DataBackups(ctx context.Context, scope Scope, serviceID string) ([]DataBackup, error) {
	r, backuper, err := m.dataService(ctx, scope, serviceID)
	if err != nil {
		return nil, err
	}
	return listBackups(ctx, backuper, r)
}

func listBackups(ctx context.Context, backuper DataBackuper, r Record) ([]DataBackup, error) {
	all, err := backuper.DataBackups(ctx, r)
	if err != nil {
		return nil, err
	}
	backups := append([]DataBackup{}, all...)
	sort.Slice(backups, func(i, j int) bool {
		if !backups[i].CreatedAt.Equal(backups[j].CreatedAt) {
			return backups[i].CreatedAt.After(backups[j].CreatedAt)
		}
		return backups[i].ID < backups[j].ID
	})
	return backups, nil
}

// roomForBackup looks for a backup that exists already, and refuses another one
// for a service that has as many as it may.
func roomForBackup(ctx context.Context, backuper DataBackuper, r Record, id, why string) (*DataBackup, error) {
	backups, err := listBackups(ctx, backuper, r)
	if err != nil {
		return nil, err
	}
	for i := range backups {
		if backups[i].ID == id {
			return &backups[i], nil
		}
	}
	if len(backups) < MaxDataBackups {
		return nil, nil
	}
	oldest := backups[len(backups)-1]
	return nil, &Error{
		Code:    "QUOTA_EXCEEDED",
		Message: why + ". Delete one first; the oldest is " + oldest.ID + " of " + oldest.CreatedAt.UTC().Format(time.RFC3339),
		Details: map[string]any{"scope": "data_backups", "current": len(backups), "limit": MaxDataBackups, "oldest": map[string]any{"id": oldest.ID, "created_at": oldest.CreatedAt, "bytes": oldest.Bytes}},
	}
}

const backupsFull = "this service already has as many backups of its data as it may have"

// BackupData copies a standing service's data as it is now. One that runs is
// paused while its files are copied. The copy goes on when ctx ends, which only
// ends the wait for it; the same order again waits for the same copy or answers
// with it. What stops or deletes the service in the meantime ends it; a restart
// and the next version wait for it.
func (m *Manager) BackupData(ctx context.Context, scope Scope, serviceID, operationID string) (DataBackup, error) {
	if err := ctx.Err(); err != nil {
		return DataBackup{}, err
	}
	scope, err := checkScope(scope)
	if err != nil {
		return DataBackup{}, err
	}
	if !operationName.MatchString(operationID) {
		return DataBackup{}, Fail("INVALID_ARGUMENT", "operation_id is required")
	}
	id := backupID(backupMade, scope, serviceID, operationID)
	m.mu.Lock()
	r, backuper, err := m.dataServiceLocked(scope, serviceID)
	if err != nil {
		m.mu.Unlock()
		return DataBackup{}, err
	}
	work := m.dataWork[serviceID]
	if work == nil || work.making != id {
		var working context.Context
		if work, working, err = m.beginDataLocked(serviceID, id, true); err != nil {
			m.mu.Unlock()
			return DataBackup{}, err
		}
		m.wg.Add(1)
		go func() {
			defer m.wg.Done()
			backup, err := m.backUp(working, backuper, r, id)
			m.endData(serviceID, work, backup, err)
		}()
	}
	m.mu.Unlock()
	select {
	case <-work.done:
		return work.backup, work.err
	case <-ctx.Done():
		return DataBackup{}, ctx.Err()
	case <-m.ctx.Done():
		return DataBackup{}, Fail("FEATURE_DISABLED", "service manager is closed")
	}
}

func (m *Manager) backUp(ctx context.Context, backuper DataBackuper, r Record, id string) (DataBackup, error) {
	existing, err := roomForBackup(ctx, backuper, r, id, backupsFull)
	if err != nil {
		return DataBackup{}, err
	}
	if existing != nil {
		return *existing, nil
	}
	// On the service's turn: no start, stop or check of it comes in between, and
	// one that does not answer while it is paused is not taken for a failure.
	var backup DataBackup
	done := make(chan struct{})
	m.mu.Lock()
	m.queueLocked(r.ServiceID, func() {
		defer close(done)
		current, there := m.current(r.ServiceID)
		switch {
		case !there:
			err = Fail("NOT_FOUND", "service not found")
		case ctx.Err() != nil:
			err = ctx.Err()
		case current.State == "preparing" || current.State == "starting" || current.State == "stopping":
			err = &Error{Code: "SERVICE_NOT_READY", Message: "the service is being started or stopped; back up its data when that is over", Retryable: true}
		default:
			backup, err = backuper.BackupData(ctx, current, id)
		}
	})
	m.mu.Unlock()
	select {
	case <-done:
	case <-m.ctx.Done():
		return DataBackup{}, Fail("FEATURE_DISABLED", "service manager is closed")
	}
	return backup, dataError(ctx, err, "the backup")
}

// dataError says of what was cut off that it was, and not how that looked from
// where it happened.
func dataError(ctx context.Context, err error, what string) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(ctx.Err(), context.Canceled):
		return &Error{Code: "OPERATION_CANCELLED", Message: what + " was ended: the service was stopped or deleted"}
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return &Error{Code: CodeDataTimeout, Message: what + " took longer than " + dataWait.String(), Retryable: true}
	}
	return err
}

// ReceiveDataBackup makes a backup of a tar that was uploaded, such as one that
// was read with ReadDataBackup. The service is not touched.
func (m *Manager) ReceiveDataBackup(ctx context.Context, scope Scope, serviceID, operationID string, content io.Reader) (DataBackup, error) {
	if err := ctx.Err(); err != nil {
		return DataBackup{}, err
	}
	scope, err := checkScope(scope)
	if err != nil {
		return DataBackup{}, err
	}
	if !operationName.MatchString(operationID) {
		return DataBackup{}, Fail("INVALID_ARGUMENT", "operation_id is required")
	}
	id := backupID(backupUploaded, scope, serviceID, operationID)
	backup := DataBackup{}
	err = m.withData(ctx, scope, serviceID, func(ctx context.Context, backuper DataBackuper, r Record) error {
		existing, err := roomForBackup(ctx, backuper, r, id, backupsFull)
		if existing != nil {
			backup = *existing
		}
		if existing == nil && err == nil {
			backup, err = backuper.ReceiveDataBackup(ctx, r, id, content)
		}
		return dataError(ctx, err, "the upload")
	})
	return backup, err
}

// DeleteDataBackup deletes a copy of a standing service's data.
func (m *Manager) DeleteDataBackup(ctx context.Context, scope Scope, serviceID, id string) error {
	if !backupName.MatchString(id) {
		return Fail(CodeBackupNotFound, "this service has no such backup")
	}
	return m.withData(ctx, scope, serviceID, func(ctx context.Context, backuper DataBackuper, r Record) error {
		return dataError(ctx, backuper.DeleteDataBackup(ctx, r, id), "the deletion")
	})
}

// withData carries an order out that leaves the service alone and has its
// backups to itself. It ends with ctx, and when the service is deleted.
func (m *Manager) withData(ctx context.Context, scope Scope, serviceID string, do func(context.Context, DataBackuper, Record) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	scope, err := checkScope(scope)
	if err != nil {
		return err
	}
	m.mu.Lock()
	r, backuper, err := m.dataServiceLocked(scope, serviceID)
	var work *dataWork
	var working context.Context
	if err == nil {
		work, working, err = m.beginDataLocked(serviceID, "", false)
	}
	m.mu.Unlock()
	if err != nil {
		return err
	}
	stop := context.AfterFunc(ctx, work.cancel)
	defer stop()
	err = do(working, backuper, r)
	m.endData(serviceID, work, DataBackup{}, err)
	if ctx.Err() != nil && err != nil {
		return ctx.Err()
	}
	return err
}

// ReadDataBackup streams a copy of a standing service's data as a tar. It ends
// without an error only when all of the copy was read, and was found to be what
// its digest says.
func (m *Manager) ReadDataBackup(ctx context.Context, scope Scope, serviceID, id string) (io.ReadCloser, error) {
	r, backuper, err := m.dataService(ctx, scope, serviceID)
	if err != nil {
		return nil, err
	}
	if !backupName.MatchString(id) {
		return nil, Fail(CodeBackupNotFound, "this service has no such backup")
	}
	return backuper.ReadDataBackup(ctx, r, id)
}
