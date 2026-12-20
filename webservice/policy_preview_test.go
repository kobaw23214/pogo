package webservice

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
)

func previewOf(t *testing.T, m *Manager, policy Policy) SettingsPreview {
	t.Helper()
	preview, err := m.PreviewSettings(context.Background(), policy)
	if err != nil {
		t.Fatal(err)
	}
	return preview
}

func restartIDs(rows []SettingsPreviewRestart) []string {
	ids := []string{}
	for _, row := range rows {
		ids = append(ids, row.ServiceID)
	}
	sort.Strings(ids)
	return ids
}

func overLimitOf(t *testing.T, preview SettingsPreview, id string) SettingsPreviewOverLimit {
	t.Helper()
	for _, row := range preview.OverLimit {
		if row.ServiceID == id {
			return row
		}
	}
	t.Fatalf("service %s is not listed as over a limit: %+v", id, preview.OverLimit)
	return SettingsPreviewOverLimit{}
}

func sorted(ids ...string) []string {
	sort.Strings(ids)
	return ids
}

// Before a policy is saved, the administrator can see what the save would do:
// which services it restarts at once, and which services set or use more than
// a ceiling it lowers. Looking changes nothing.
func TestSettingsPreviewSaysWhatASaveWouldDo(t *testing.T) {
	m, s, runner, _ := contractFixture(t)
	ctx := context.Background()
	policy := DefaultPolicy()
	policy.MaxPerSession, policy.MaxPerUser = 8, 8
	if _, err := m.UpdateSettings(ctx, policy); err != nil {
		t.Fatal(err)
	}
	configure := func(scope Scope, r Record, config ServiceConfig) Record {
		t.Helper()
		update, err := m.SetServiceConfig(ctx, scope, r.ServiceID, config)
		if err != nil || update.Error != nil || !update.Restarted {
			t.Fatalf("settings of %s: %+v %v", r.Spec.Name, update, err)
		}
		return waitGeneration(t, m, r.ServiceID, r.Generation+1)
	}
	site := startReady(t, m, s, startRequest("site", "site"))
	big := configure(s, startReady(t, m, s, startRequest("big", "big")), ServiceConfig{CPUs: 2, MemoryMiB: 2048, PidsLimit: 400, StartTimeoutSeconds: 200})
	old := configure(s, startReady(t, m, s, startRequest("old", "old")), ServiceConfig{MemoryMiB: 2048})
	if _, err := m.Execute(ctx, s, Request{Action: "stop", OperationID: "stop-old", ServiceID: old.ServiceID}); err != nil {
		t.Fatal(err)
	}
	waitManager(t, m, s, old.ServiceID, "stopped")
	unit := unitScope(s, "wu_a")
	b, err := m.Execute(ctx, unit, startRequest("start-api", "api"))
	if err != nil {
		t.Fatal(err)
	}
	api := configure(unit, waitCurrent(t, m, decodeRecord(t, b).ServiceID, func(r Record) bool { return r.State == "ready" }), ServiceConfig{CPUs: 2})
	// A website whose manifest asks for a long start wait.
	patient := startRequest("start-slow", "slow")
	patient.StartTimeoutSeconds = 250
	slow := startReady(t, m, s, patient)
	// A standing service that set nothing for itself runs with the defaults.
	b, err = m.Execute(ctx, unitScope(s, "wu_b"), startRequest("start-jobs", "jobs"))
	if err != nil {
		t.Fatal(err)
	}
	jobs := waitCurrent(t, m, decodeRecord(t, b).ServiceID, func(r Record) bool { return r.State == "ready" })
	runner.mu.Lock()
	starts := runner.starts
	runner.mu.Unlock()
	untouched := func(step string) {
		t.Helper()
		if m.Settings().Settings != policy || len(m.Settings().Restarting) != 0 {
			t.Fatalf("%s: looking saved something: %+v", step, m.Settings())
		}
		for _, r := range []Record{site, big, api, jobs, slow} {
			if current, _ := m.current(r.ServiceID); current.Generation != r.Generation || current.State != "ready" || current.ControlID != r.ControlID {
				t.Fatalf("%s: looking touched %s: %+v", step, r.Spec.Name, current)
			}
		}
		runner.mu.Lock()
		defer runner.mu.Unlock()
		if runner.starts != starts {
			t.Fatalf("%s: looking started something", step)
		}
	}

	// The policy as it is.
	same := previewOf(t, m, policy)
	if same.Settings != policy || same.Limits != policy.Limits() || len(same.Effects.Immediate)+len(same.Effects.RestartRequired) != 0 || same.Restarts == nil || len(same.Restarts) != 0 || same.OverLimit == nil || len(same.OverLimit) != 0 {
		t.Fatalf("preview of an unchanged policy: %+v", same)
	}

	// Lower ceilings restart nothing; they reach a service at its next start.
	lower := policy
	lower.MaxCPUs, lower.MaxMemoryMiB, lower.MaxPidsLimit, lower.MaxStartTimeoutSeconds = 1.5, 1024, 256, 120
	preview := previewOf(t, m, lower)
	if len(preview.Restarts) != 0 || len(preview.Effects.RestartRequired) != 0 || preview.Limits != lower.Limits() {
		t.Fatalf("lower ceilings: %+v", preview)
	}
	ids := []string{}
	for _, row := range preview.OverLimit {
		ids = append(ids, row.ServiceID)
	}
	if !sort.StringsAreSorted(namesOf(preview.OverLimit)) || !reflect.DeepEqual(sorted(ids...), sorted(big.ServiceID, old.ServiceID, api.ServiceID, slow.ServiceID)) {
		t.Fatalf("services over the lower ceilings: %+v", preview.OverLimit)
	}
	row := overLimitOf(t, preview, big.ServiceID)
	wantBig := []SettingsPreviewExcess{
		{Field: "cpus", Own: 2, Running: 2, Limit: 1.5},
		{Field: "memory_mib", Own: 2048, Running: 2048, Limit: 1024},
		{Field: "pids_limit", Own: 400, Running: 400, Limit: 256},
		{Field: "start_timeout_seconds", Own: 200, Limit: 120},
	}
	if !reflect.DeepEqual(row.Excess, wantBig) || row.Restarted || row.State != "ready" || row.Name != "big" || row.Owner != s.Owner || row.Session != s.Session || row.Unit != "" {
		t.Fatalf("the website with its own settings: %+v", row)
	}
	row = overLimitOf(t, preview, api.ServiceID)
	if !reflect.DeepEqual(row.Excess, []SettingsPreviewExcess{{Field: "cpus", Own: 2, Running: 2, Limit: 1.5}}) || row.Unit != "wu_a" || row.Session != "" || row.Restarted {
		t.Fatalf("the standing service: %+v", row)
	}
	row = overLimitOf(t, preview, slow.ServiceID)
	if !reflect.DeepEqual(row.Excess, []SettingsPreviewExcess{{Field: "start_timeout_seconds", Own: 250, Limit: 120}}) {
		t.Fatalf("the website whose manifest asks for a long start wait: %+v", row)
	}
	row = overLimitOf(t, preview, old.ServiceID)
	if !reflect.DeepEqual(row.Excess, []SettingsPreviewExcess{{Field: "memory_mib", Own: 2048, Limit: 1024}}) || row.State != "stopped" {
		t.Fatalf("the stopped website: %+v", row)
	}
	untouched("lower ceilings")

	// A ceiling that is raised, or one a service is under, lists nothing.
	higher := policy
	higher.MaxCPUs, higher.MaxMemoryMiB = 4, 4096
	if preview = previewOf(t, m, higher); len(preview.OverLimit) != 0 || len(preview.Restarts) != 0 {
		t.Fatalf("higher ceilings: %+v", preview)
	}

	// A service that asks for nothing can still be using more than a ceiling:
	// one that runs with a default that is lowered together with the ceiling.
	// A standing service is not restarted for it, so it is listed.
	small := policy
	small.MemoryMiB, small.MaxMemoryMiB = 256, 384
	preview = previewOf(t, m, small)
	row = overLimitOf(t, preview, jobs.ServiceID)
	if !reflect.DeepEqual(row.Excess, []SettingsPreviewExcess{{Field: "memory_mib", Running: 512, Limit: 384}}) || row.Restarted || row.Unit != "wu_b" {
		t.Fatalf("the standing service that runs with the old default: %+v", row)
	}
	if !reflect.DeepEqual(restartIDs(preview.Restarts), sorted(site.ServiceID, big.ServiceID, slow.ServiceID)) || !overLimitOf(t, preview, big.ServiceID).Restarted {
		t.Fatalf("restarts of a lower default: %+v", preview.Restarts)
	}
	for _, listed := range preview.OverLimit {
		if listed.ServiceID == site.ServiceID {
			t.Fatalf("a website the save restarts with the new default is listed as over the ceiling it will be under: %+v", listed)
		}
	}
	untouched("a lower default")

	// A new default restarts the conversations' websites it changes, and with a
	// lower ceiling in the same save also the one the ceiling changes.
	both := lower
	both.MemoryMiB = 768
	preview = previewOf(t, m, both)
	if !reflect.DeepEqual(restartIDs(preview.Restarts), sorted(site.ServiceID, big.ServiceID, slow.ServiceID)) {
		t.Fatalf("restarts of a new default: %+v", preview.Restarts)
	}
	for _, restart := range preview.Restarts {
		want := []SettingsPreviewChange{{Field: "memory_mib", From: 512, To: 768}}
		if restart.ServiceID == big.ServiceID {
			want = []SettingsPreviewChange{{Field: "cpus", From: 2, To: 1.5}, {Field: "memory_mib", From: 2048, To: 1024}}
		}
		if !reflect.DeepEqual(restart.Changes, want) || restart.Error != nil || restart.State != "ready" {
			t.Fatalf("restart of %s: %+v", restart.Name, restart)
		}
	}
	if !overLimitOf(t, preview, big.ServiceID).Restarted || overLimitOf(t, preview, api.ServiceID).Restarted {
		t.Fatalf("which of the services over a limit the save restarts: %+v", preview.OverLimit)
	}
	untouched("a new default")
	data, err := json.Marshal(preview)
	if err != nil {
		t.Fatal(err)
	}
	for _, word := range []string{`"settings":{`, `"limits":{`, `"effects":{`, `"restarts":[{`, `"over_limit":[{`, `"excess":[{`, `"changes":[{`, `"restarted":true`} {
		if !strings.Contains(string(data), word) {
			t.Fatalf("the preview on the wire lacks %s: %s", word, data)
		}
	}
	if strings.Contains(string(data), s.Workspace) {
		t.Fatalf("the preview shows a private path: %s", data)
	}

	// What the preview said is what the save does.
	saved, err := m.UpdateSettings(ctx, both)
	if err != nil {
		t.Fatal(err)
	}
	restarted := []string{}
	for _, restart := range saved.Restarted {
		restarted = append(restarted, restart.ServiceID)
		if restart.State != "accepted" {
			t.Fatalf("the save could not restart what the preview listed: %+v", restart)
		}
	}
	if !reflect.DeepEqual(sorted(restarted...), restartIDs(preview.Restarts)) || !reflect.DeepEqual(saved.Effects, preview.Effects) {
		t.Fatalf("the save restarted %v, the preview said %v", restarted, restartIDs(preview.Restarts))
	}
	for _, r := range []Record{site, big, slow} {
		waitSettingsRestart(t, m, r.ServiceID, "completed")
	}
	// And once it is saved there is nothing left to say about it.
	if after := previewOf(t, m, both); len(after.Restarts) != 0 || len(after.OverLimit) != 0 {
		t.Fatalf("preview of the policy that was just saved: %+v", after)
	}
}

func namesOf(rows []SettingsPreviewOverLimit) []string {
	names := []string{}
	for _, row := range rows {
		names = append(names, row.Name)
	}
	return names
}

// A website whose source can no longer be read is not restarted by a save. The
// preview says so beforehand, with the reason the save would give.
func TestSettingsPreviewNamesWhatCannotBeRestarted(t *testing.T) {
	m, s, _, _ := managerFixture(t)
	ctx := context.Background()
	site := startReady(t, m, s, startRequest("start", "site"))
	policy := DefaultPolicy()
	policy.InternalPort = 9090
	moved := previewOf(t, m, policy)
	if len(moved.Restarts) != 1 || moved.Restarts[0].Error != nil || !reflect.DeepEqual(moved.Restarts[0].Changes, []SettingsPreviewChange{{Field: "internal_port", From: 8080, To: 9090}}) {
		t.Fatalf("preview of another port: %+v", moved.Restarts)
	}
	if err := os.RemoveAll(filepath.Join(s.Workspace, "app")); err != nil {
		t.Fatal(err)
	}
	policy = DefaultPolicy()
	policy.CPUs = 2
	preview := previewOf(t, m, policy)
	if len(preview.Restarts) != 1 || preview.Restarts[0].ServiceID != site.ServiceID || preview.Restarts[0].Error == nil || preview.Restarts[0].Error.Code != "WORKSPACE_UNAVAILABLE" {
		t.Fatalf("preview: %+v", preview.Restarts)
	}
	if !reflect.DeepEqual(preview.Restarts[0].Changes, []SettingsPreviewChange{{Field: "cpus", From: 1, To: 2}}) || preview.BuildLimits != nil {
		t.Fatalf("preview: %+v", preview)
	}
	saved, err := m.UpdateSettings(ctx, policy)
	if err != nil || len(saved.Restarted) != 1 || saved.Restarted[0].State != "failed" || saved.Restarted[0].Error.Code != preview.Restarts[0].Error.Code {
		t.Fatalf("the save: %+v %v", saved, err)
	}

	// A policy that could not be saved cannot be previewed, and neither can
	// anything once the manager is closed.
	policy.MaxCPUs = 1
	_, err = m.PreviewSettings(ctx, policy)
	requireCode(t, err, "INVALID_SETTINGS")
	if err = m.Close(); err != nil {
		t.Fatal(err)
	}
	_, err = m.PreviewSettings(ctx, DefaultPolicy())
	requireCode(t, err, "FEATURE_DISABLED")
}
