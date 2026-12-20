package webservice

import (
	"archive/tar"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// launchFiles are the launch records on the runner's disk, by file name.
func launchFiles(t *testing.T, r *DockerRunner, suffix string) []string {
	t.Helper()
	entries, err := os.ReadDir(r.opts.StateDir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), suffix) {
			names = append(names, entry.Name())
		}
	}
	return names
}

func websiteRecord() Record {
	rec := runnerRecord()
	rec.Spec = Spec{Name: "site", Profile: "go-web", StartArgv: []string{"./app"}}
	return rec
}

func startWebsite(t *testing.T, r *DockerRunner, rec Record) Record {
	t.Helper()
	instance, err := r.Start(context.Background(), Launch{Record: rec, Archive: projectTar(t, "app", "ELF", tar.TypeReg)})
	if err != nil {
		t.Fatal(err)
	}
	rec.Instance = instance
	return rec
}

// A runner from before the contract drops the fields it does not know and then
// takes every label of such a generation for a mismatch. It must not see the
// record at all: it would write files this runner cannot accept, and refuse the
// owner every other website because it cannot measure this one.
func TestServiceLaunchesAreKeptWhereAnOlderRunnerDoesNotLook(t *testing.T) {
	r, f := newServiceRunner(t)
	website := startWebsite(t, r, websiteRecord())
	service := startLoopback(t, r, restartingRecord())
	websiteName, _, _, _, _ := r.names(website)
	serviceName, _, _, _, _ := r.names(service)
	if got := launchFiles(t, r, ".launch.json"); !slices.Equal(got, []string{websiteName + ".launch.json"}) {
		t.Fatalf("an older runner sees %v", got)
	}
	if got := launchFiles(t, r, ".service.json"); !slices.Equal(got, []string{serviceName + ".service.json"}) {
		t.Fatalf("services %v", got)
	}
	// This runner counts and looks after both.
	records, err := r.storageRecords(website.Owner)
	if err != nil || len(records) != 2 {
		t.Fatalf("%d records %v", len(records), err)
	}
	_, _, _, _, data := r.names(service)
	f.mu.Lock()
	f.storageSizes[data] = 4242
	f.mu.Unlock()
	if err := r.ReconcileStorage(context.Background()); err != nil {
		t.Fatal(err)
	}
	status, err := r.Inspect(context.Background(), website)
	if err != nil || status.Storage == nil || status.Storage.OwnerDataBytes != 4242 {
		t.Fatalf("the service's data is not its owner's: %+v %v", status.Storage, err)
	}
	// Its lease is enforced from its record alone.
	saved, exists, err := r.savedLaunch(service)
	if err != nil || !exists {
		t.Fatal(err)
	}
	saved.LeaseExpiresAt = time.Now().Add(-time.Second)
	if err := r.saveLaunch(saved, true); err != nil {
		t.Fatal(err)
	}
	if err := r.ReconcileOwned(context.Background()); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	_, left := f.containers[serviceName]
	_, kept := f.containers[websiteName]
	f.mu.Unlock()
	if left || !kept {
		t.Fatalf("service left %t, website kept %t", left, kept)
	}
	// Deleting its data deletes its records, and only its.
	if err := r.DeleteData(context.Background(), service); err != nil {
		t.Fatal(err)
	}
	if got := launchFiles(t, r, ".json"); !slices.Equal(got, launchFiles(t, r, "")) || slices.ContainsFunc(got, func(n string) bool { return strings.HasPrefix(n, serviceName) }) || len(launchFiles(t, r, ".launch.json")) != 1 {
		t.Fatalf("after deletion: %v", got)
	}
}

// Where a generation's record is kept is settled by its start. A website that
// is adopted by a service unit runs on unchanged, and a runner of either age
// keeps looking after it.
func TestAnAdoptedWebsiteKeepsItsLaunchRecord(t *testing.T) {
	r, f := newServiceRunner(t)
	rec := startWebsite(t, r, websiteRecord())
	rec.Unit = "wu_1"
	rec.LeaseExpiresAt = time.Now().Add(time.Hour)
	if err := r.Renew(context.Background(), rec); err != nil {
		t.Fatal(err)
	}
	if len(launchFiles(t, r, ".launch.json")) != 1 || len(launchFiles(t, r, ".service.json")) != 0 {
		t.Fatal(launchFiles(t, r, ".json"))
	}
	_, network, _, _, _ := r.names(rec)
	f.mu.Lock()
	f.gatewayID, f.gatewayNetworks = "replacement-gateway", map[string]int{}
	f.mu.Unlock()
	status, err := r.Inspect(context.Background(), rec)
	f.mu.Lock()
	_, attached := f.gatewayNetworks[network]
	f.mu.Unlock()
	if err != nil || !attached || !status.Running {
		t.Fatalf("gateway not restored: %+v %v", status, err)
	}
	if got, want := mustJSON(t, RuntimeStatus{Running: true, Exists: true, Instance: rec.Instance}), mustJSON(t, status); got != want {
		t.Errorf("reported as a service: %s", want)
	}
	if err := r.Stop(context.Background(), rec); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Start(context.Background(), Launch{Record: rec, Archive: projectTar(t, "app", "ELF", tar.TypeReg)}); err == nil {
		t.Fatal("a completed generation was executed again")
	}
}

// The tombstone of a service says nothing of the contract any more, and is
// still the same generation's.
func TestServiceHistoryKeepsItsTombstone(t *testing.T) {
	r, _ := newServiceRunner(t)
	rec := startLoopback(t, r, javaRecord()) // a service by its Spec alone
	if err := r.Stop(context.Background(), rec); err != nil {
		t.Fatal(err)
	}
	path := r.launchPath(rec)
	if !strings.HasSuffix(path, ".service.json") {
		t.Fatal(path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var stopped Record
	if err := json.Unmarshal(data, &stopped); err != nil {
		t.Fatal(err)
	}
	stopped.UpdatedAt = time.Now().Add(-8 * 24 * time.Hour)
	if err := r.saveLaunch(stopped, true); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := r.ReconcileOwned(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if len(launchFiles(t, r, ".launch.json")) != 0 || len(launchFiles(t, r, ".service.json")) != 1 {
		t.Fatal(launchFiles(t, r, ".json"))
	}
	var tombstone Record
	if data, err = os.ReadFile(path); err != nil || json.Unmarshal(data, &tombstone) != nil || len(tombstone.Spec.StartArgv) != 0 || tombstone.Spec.Version != "" || tombstone.Owner != rec.Owner {
		t.Fatalf("%s %v", data, err)
	}
	if _, err := r.storageRecords(""); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Start(context.Background(), Launch{Record: rec, Archive: jarArchive(t)}); err == nil {
		t.Fatal("a completed generation was executed again")
	}
	if err := r.DeleteData(context.Background(), rec); err != nil {
		t.Fatal(err)
	}
	if got := launchFiles(t, r, ""); len(got) != 0 {
		t.Fatalf("left %v", got)
	}
}

// One generation is one thing: not a website here and a service there. A
// restarted runner has only its files to tell by.
func TestAGenerationIsEitherAWebsiteOrAService(t *testing.T) {
	first, f := newServiceRunner(t)
	website := startWebsite(t, first, websiteRecord())
	if err := first.Stop(context.Background(), website); err != nil {
		t.Fatal(err)
	}
	r, err := NewDockerRunner(first.opts)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	service := website
	service.Instance = Instance{}
	service.Runtime = RuntimeConfig{InternalPort: 8080, CPUs: 1, MemoryMiB: 512, Network: NetworkLoopback}
	_, err = r.Start(context.Background(), Launch{Record: service, Archive: projectTar(t, "app", "ELF", tar.TypeReg)})
	requireCode(t, err, "PERMISSION_DENIED")
	other := restartingRecord()
	started := startLoopback(t, first, other)
	if err := first.Stop(context.Background(), started); err != nil {
		t.Fatal(err)
	}
	plain := other
	plain.Runtime, plain.Spec.Version = RuntimeConfig{}, ""
	_, err = r.Start(context.Background(), Launch{Record: plain, Archive: jarArchive(t)})
	var typed *Error
	if !errors.As(err, &typed) || (typed.Code != "PERMISSION_DENIED" && typed.Code != "SERVICE_EXITED") {
		t.Fatal(err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.creates != 2 {
		t.Fatalf("%d containers created", f.creates)
	}
	if names, _ := filepath.Glob(filepath.Join(r.opts.StateDir, "*")); len(names) == 0 {
		t.Fatal("fixture lost its state")
	}
}
