package webservice

import (
	"bytes"
	"context"
	"io"
	"maps"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// dataOverRPC backs data up the way a deployment does, through the runner's
// control connection; what runs is the fake's.
type dataOverRPC struct {
	*capabilityRunner
	client *RunnerRPCClient
}

func (d dataOverRPC) BackupData(ctx context.Context, rec Record, id string) (DataBackup, error) {
	return d.client.BackupData(ctx, rec, id)
}
func (d dataOverRPC) ReceiveDataBackup(ctx context.Context, rec Record, id string, content io.Reader) (DataBackup, error) {
	return d.client.ReceiveDataBackup(ctx, rec, id, content)
}
func (d dataOverRPC) DataBackups(ctx context.Context, rec Record) ([]DataBackup, error) {
	return d.client.DataBackups(ctx, rec)
}
func (d dataOverRPC) ReadDataBackup(ctx context.Context, rec Record, id string) (io.ReadCloser, error) {
	return d.client.ReadDataBackup(ctx, rec, id)
}
func (d dataOverRPC) RestoreData(ctx context.Context, rec Record, id string) error {
	return d.client.RestoreData(ctx, rec, id)
}
func (d dataOverRPC) DeleteDataBackup(ctx context.Context, rec Record, id string) error {
	return d.client.DeleteDataBackup(ctx, rec, id)
}

// A service's data through the host, its client and the runner's real code and
// programs (on a Docker whose volumes are directories here).
func TestSeamData(t *testing.T) {
	docker := newDataDocker(t, func(o *DockerRunnerOptions) { o.Installation = "test-installation" })
	runner := docker.runner("")
	client, _, _ := buildRPC(t, runner)
	m, s, _, _ := contractFixture(t, func(o *Options) {
		inner := o.Runner.(*capabilityRunner)
		inner.caps.Features = append(inner.caps.Features, FeatureDataBackup)
		o.Runner = dataOverRPC{inner, client}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	unit, r := standingService(t, m, s, "wu_api")
	id := r.ServiceID
	record, _ := m.current(id)
	dir := docker.setData(runner, record, someData)
	one, err := m.BackupData(ctx, unit, id, "one")
	if err != nil || one.Files != 7 || one.Generation != 1 {
		t.Fatalf("%+v %v", one, err)
	}
	if again, err := m.BackupData(ctx, unit, id, "one"); err != nil || again.ID != one.ID || again.Digest != one.Digest {
		t.Fatalf("%+v %v", again, err)
	}
	read := func(backup string) map[string]string {
		t.Helper()
		content, err := m.ReadDataBackup(ctx, unit, id, backup)
		if err != nil {
			t.Fatal(err)
		}
		tree, err := unpackedTree(t, content)
		if err != nil {
			t.Fatal(err)
		}
		return tree
	}
	if got := read(one.ID); !maps.Equal(got, someDataBackedUp()) {
		t.Fatalf("%q", got)
	}
	content, err := m.ReadDataBackup(ctx, unit, id, one.ID)
	if err != nil {
		t.Fatal(err)
	}
	twin, err := m.ReceiveDataBackup(ctx, unit, id, "up", content)
	content.Close()
	if err != nil || twin.Digest != one.Digest {
		t.Fatalf("%+v %v", twin, err)
	}
	_, err = m.ReceiveDataBackup(ctx, unit, id, "bad", bytes.NewReader(entriesTar(t, tarFile("../x", "1"))))
	requireCode(t, err, CodeBackupInvalid)
	if asError(err).Details["path"] != "../x" {
		t.Fatal(asError(err).Details)
	}

	// Put back, with the present data kept.
	docker.setData(runner, record, map[string]string{"new": "data"})
	if _, err = m.RestoreData(ctx, unit, restoreOrder(id, one.ID)); err != nil {
		t.Fatal(err)
	}
	last := restored(t, m, unit, id)
	if last.State != RestoreSucceeded || !last.Kept || !last.Replaced || !last.Started {
		t.Fatalf("%+v %v", last, last.Error)
	}
	if got := treeOf(t, dir); !maps.Equal(got, someDataBackedUp()) {
		t.Fatalf("%q", got)
	}
	if got := read(last.PreviousID); len(got) != 1 || got["new"] != "data" {
		t.Fatalf("%q", got)
	}
	if now := waitGeneration(t, m, id, 2); now.State != "ready" {
		t.Fatalf("%+v", now)
	}
	// And back again.
	if _, err = m.RestoreData(ctx, unit, RestoreOrder{OperationID: "back", ServiceID: id, BackupID: last.PreviousID}); err != nil {
		t.Fatal(err)
	}
	if last = restored(t, m, unit, id); last.State != RestoreSucceeded {
		t.Fatalf("%+v %v", last, last.Error)
	}
	if got := treeOf(t, dir); len(got) != 1 || got["new"] != "data" {
		t.Fatalf("%q", got)
	}
	backups, err := m.DataBackups(ctx, unit, id)
	if err != nil || len(backups) != 4 || backups[0].ID != last.PreviousID {
		t.Fatalf("%+v %v", backups, err)
	}
	if _, err = m.BackupData(ctx, unit, id, "five"); err != nil {
		t.Fatal(err)
	}
	_, err = m.BackupData(ctx, unit, id, "six")
	requireCode(t, err, "QUOTA_EXCEEDED")
	if oldest := asError(err).Details["oldest"].(map[string]any)["id"]; oldest != one.ID {
		t.Fatalf("%v, not %s", oldest, one.ID)
	}
	if err = m.DeleteDataBackup(ctx, unit, id, one.ID); err != nil {
		t.Fatal(err)
	}
	_, err = m.ReadDataBackup(ctx, unit, id, one.ID)
	requireCode(t, err, CodeBackupNotFound)
	_, err = m.RestoreData(ctx, unit, RestoreOrder{OperationID: "gone", ServiceID: id, BackupID: one.ID})
	requireCode(t, err, CodeBackupNotFound)

	// What is too much for it is refused before anything changes, and it goes on.
	before, _ := m.current(id)
	if before.State != "ready" || before.Generation != 3 {
		t.Fatalf("%+v", before)
	}
	if !strings.HasPrefix(filepath.Base(dir), "_data") {
		t.Fatal(dir)
	}
}

// A backup that its owner ends by stopping the service leaves nothing.
func TestSeamDataIsCalledOff(t *testing.T) {
	docker := newDataDocker(t, func(o *DockerRunnerOptions) { o.Installation = "test-installation" })
	runner := docker.runner("")
	client, _, _ := buildRPC(t, runner)
	m, s, _, _ := contractFixture(t, func(o *Options) {
		inner := o.Runner.(*capabilityRunner)
		inner.caps.Features = append(inner.caps.Features, FeatureDataBackup)
		o.Runner = dataOverRPC{inner, client}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	unit, r := standingService(t, m, s, "wu_api")
	record, _ := m.current(r.ServiceID)
	docker.setData(runner, record, someData)
	service := docker.service(runner, record, nil)
	gate := docker.hold(func(call string) bool { return strings.HasSuffix(call, "-help/archive") })
	ended := make(chan error, 1)
	go func() {
		_, err := m.BackupData(ctx, unit, r.ServiceID, "one")
		ended <- err
	}()
	<-gate.come
	if !service.is(func() bool { return service.paused }) {
		t.Error("it is not paused")
	}
	if _, err := m.Execute(ctx, unit, Request{Action: "stop", OperationID: "stop", ServiceID: r.ServiceID}); err != nil {
		t.Fatal(err)
	}
	requireCode(t, <-ended, "OPERATION_CANCELLED")
	soon(t, "resumed", func() bool { return !service.is(func() bool { return service.paused }) })
	soon(t, "cleaned", func() bool { return len(backupRecords(t, runner)) == 0 })
	waitManager(t, m, unit, r.ServiceID, "stopped")
	if backups, err := m.DataBackups(ctx, unit, r.ServiceID); err != nil || len(backups) != 0 {
		t.Fatalf("%+v %v", backups, err)
	}
}
