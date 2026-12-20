package webunit

import (
	"context"
	"database/sql"
	"io"
	"strings"
	"sync/atomic"

	"github.com/yosukeno/pogo/webservice"
)

// A service's data is the platform's to keep and to copy. A unit says whose it
// is, and which version a service is started with again when its data was put
// back.

// CodeNoData: the service was never started.
const CodeNoData = "NO_DATA"

// Backup.Kind values.
const (
	BackupMade     = "made"     // when it was asked for
	BackupUploaded = "uploaded" // as a tar
	BackupReplaced = "replaced" // of the data that another backup was put in the place of
)

// Backup is a copy of a service's data.
type Backup struct {
	webservice.DataBackup
	Kind string `json:"kind"`
}

// kindOfBackup reads what the manager named a backup for.
func kindOfBackup(id string) string {
	switch {
	case strings.HasPrefix(id, "upl_"):
		return BackupUploaded
	case strings.HasPrefix(id, "pre_"):
		return BackupReplaced
	}
	return BackupMade
}

func backupOf(b webservice.DataBackup) Backup { return Backup{DataBackup: b, Kind: kindOfBackup(b.ID)} }

// Backups are the copies of a service's data, newest first, how many there may
// be, and how the last order to put one back went.
type Backups struct {
	Backups []Backup                `json:"backups"`
	Limit   int                     `json:"limit"`
	Restore *webservice.DataRestore `json:"restore,omitempty"`
}

// dataOf is a unit whose service has data.
func (h *Host) dataOf(ctx context.Context, owner, id string) (Unit, error) {
	u, err := h.owned(ctx, owner, id)
	if err == nil && u.Service == "" {
		err = fail(CodeNoData, "this service was never started, so it has no data yet")
	}
	return u, err
}

// DataBackups lists the copies of a service's data.
func (h *Host) DataBackups(ctx context.Context, owner, id string) (Backups, error) {
	out := Backups{Backups: []Backup{}, Limit: webservice.MaxDataBackups}
	u, err := h.dataOf(ctx, owner, id)
	if codeOf(err) == CodeNoData {
		return out, nil
	}
	if err != nil {
		return out, err
	}
	list, err := h.services.DataBackups(ctx, h.scope(u), u.Service)
	if err != nil {
		return out, err
	}
	for _, b := range list {
		out.Backups = append(out.Backups, backupOf(b))
	}
	last, there, err := h.services.LastDataRestore(ctx, h.scope(u), u.Service)
	if there {
		out.Restore = &last
	}
	return out, err
}

// BackupData copies a service's data as it is now. The same operation again
// waits for the same copy, which goes on when ctx ends.
func (h *Host) BackupData(ctx context.Context, owner, id, operation, by string) (Backup, error) {
	u, err := h.dataOf(ctx, owner, id)
	if err != nil {
		return Backup{}, err
	}
	b, err := h.services.BackupData(ctx, h.scope(u), u.Service, operation)
	if err != nil {
		return Backup{}, err
	}
	return backupOf(b), h.recordOnce(ctx, u, by, "backup", b.ID)
}

// ReceiveDataBackup makes a backup of an uploaded tar. Nothing is put back.
func (h *Host) ReceiveDataBackup(ctx context.Context, owner, id, operation string, content io.Reader, by string) (Backup, error) {
	u, err := h.dataOf(ctx, owner, id)
	if err != nil {
		return Backup{}, err
	}
	arriving := &arriving{from: content}
	b, err := h.services.ReceiveDataBackup(ctx, h.scope(u), u.Service, operation, arriving)
	if err != nil {
		if arriving.broke.Load() {
			err = fail(CodeUploadInterrupted, "the upload ended before all of the backup arrived, nothing was changed")
		}
		return Backup{}, err
	}
	return backupOf(b), h.recordOnce(ctx, u, by, "upload-backup", b.ID)
}

// arriving is an upload that may break off.
type arriving struct {
	from  io.Reader
	broke atomic.Bool
}

func (a *arriving) Read(p []byte) (int, error) {
	n, err := a.from.Read(p)
	if err != nil && err != io.EOF {
		a.broke.Store(true)
	}
	return n, err
}

// ReadDataBackup streams a backup as a tar. It ends without an error only when
// all of it was read and is what it was when it was made.
func (h *Host) ReadDataBackup(ctx context.Context, owner, id, backup string) (Unit, Backup, io.ReadCloser, error) {
	u, err := h.dataOf(ctx, owner, id)
	if err != nil {
		return u, Backup{}, nil, err
	}
	list, err := h.services.DataBackups(ctx, h.scope(u), u.Service)
	if err != nil {
		return u, Backup{}, nil, err
	}
	for _, b := range list {
		if b.ID != backup {
			continue
		}
		content, err := h.services.ReadDataBackup(ctx, h.scope(u), u.Service, backup)
		return u, backupOf(b), content, err
	}
	return u, Backup{}, nil, fail(webservice.CodeBackupNotFound, "this service has no such backup")
}

// DeleteDataBackup deletes a backup. There may be none of that name any more.
func (h *Host) DeleteDataBackup(ctx context.Context, owner, id, backup, by string) error {
	u, err := h.dataOf(ctx, owner, id)
	if err == nil {
		err = h.services.DeleteDataBackup(ctx, h.scope(u), u.Service, backup)
	}
	if err != nil {
		return err
	}
	return h.recordOnce(ctx, u, by, "delete-backup", backup)
}

// Restore puts a backup in the place of a service's data. Start starts the
// service then, also if it does not run now; one that runs is stopped for it and
// started again in any case.
type Restore struct {
	Backup    string
	Operation string
	Start     bool
	By        string
}

// RestoreData accepts an order to put a backup back. What it comes to is
// DataBackups' Restore. The service runs the version it ran, or would be started
// with.
func (h *Host) RestoreData(ctx context.Context, owner, id string, order Restore) (Unit, webservice.DataRestore, error) {
	u, unlock, err := h.turn(ctx, owner, id)
	if err != nil {
		return Unit{}, webservice.DataRestore{}, err
	}
	defer unlock()
	if u, err = h.dataOf(ctx, owner, id); err != nil {
		return Unit{}, webservice.DataRestore{}, err
	}
	scope := h.scope(u)
	if last, there, err := h.services.LastDataRestore(ctx, scope, u.Service); err == nil && there && last.OperationID == order.Operation && last.BackupID == order.Backup {
		return u, last, nil // it was accepted before
	}
	st, err := h.status(ctx, u)
	if err != nil {
		return Unit{}, webservice.DataRestore{}, err
	}
	if st != nil && (st.running() || order.Start) {
		number := h.versionRunning(ctx, u, st)
		if st.Artifact == nil {
			// It runs its source as it is, and is given that again.
			v, tree, err := h.source(ctx, u, cmpOr(number, u.wanted()))
			if err != nil {
				return Unit{}, webservice.DataRestore{}, err
			}
			number = v.Number
			if scope.Workspace, err = h.materialize(ctx, u.ID, tree); err != nil {
				return Unit{}, webservice.DataRestore{}, err
			}
		}
		if number > 0 {
			if err = h.recordStart(ctx, u.ID, st.Generation+1, number, h.now()); err != nil {
				return Unit{}, webservice.DataRestore{}, err
			}
		}
	}
	restore, err := h.services.RestoreData(ctx, scope, webservice.RestoreOrder{OperationID: order.Operation, ServiceID: u.Service, BackupID: order.Backup, Start: order.Start})
	if err != nil {
		if scope.Workspace != "" {
			h.removeDir(u.ID, scope.Workspace)
		}
		return Unit{}, webservice.DataRestore{}, err
	}
	err = h.record(context.WithoutCancel(ctx), owner, id, order.By, "restore", order.Backup)
	h.lookAt(id)
	h.changed(u)
	return u, restore, err
}

// recordOnce records what is answered again when it is asked for again.
func (s *Store) recordOnce(ctx context.Context, u Unit, actor, action, detail string) error {
	return s.tx(context.WithoutCancel(ctx), func(tx *sql.Tx) error {
		var known int
		if err := tx.QueryRow("SELECT count(*) FROM audit WHERE unit=? AND action=? AND detail=?", u.ID, action, detail).Scan(&known); err != nil || known > 0 {
			return err
		}
		return audit(tx, s.now(), u.Owner, u.ID, actor, action, detail)
	})
}
