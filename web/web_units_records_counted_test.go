package web

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yosukeno/pogo/identity"
	"github.com/yosukeno/pogo/webservice"
)

// webUnitStartFails is a runner on which nothing starts while fail is set: a
// version put into use then does not.
type webUnitStartFails struct {
	*webUnitRunner
	fail atomic.Bool
}

func (r *webUnitStartFails) Start(ctx context.Context, l webservice.Launch) (webservice.Instance, error) {
	if r.fail.Load() {
		return webservice.Instance{}, webservice.Fail("START_FAILED", "this version does not start")
	}
	return r.webUnitRunner.Start(ctx, l)
}

// The usage page's activity and the assistant's work report count every
// version of a Web service stored in the period as its version list has them:
// most keep only their record (webunit/records.go), and so does one that could
// not be put into use, once a newer one was stored.
func TestWebServiceActivityCountsTheVersionsThatKeepOnlyTheirRecord(t *testing.T) {
	runner := &webUnitStartFails{webUnitRunner: &webUnitRunner{webServiceHostRunner: &webServiceHostRunner{running: map[string]bool{}}}}
	w := newWebUnitHarnessOn(t, runner)
	id := w.imported(aliceToken, webUnitProject(), true)["id"].(string)
	w.ready(aliceToken, id)
	unit := "/api/web-units/" + id
	edit := func(base int) {
		t.Helper()
		w.call(aliceToken, http.MethodPost, unit+"/versions", map[string]any{"base": base, "files": []any{map[string]any{"path": "app.py", "content": fmt.Sprintf("print(%d)\n", base+1)}}}, http.StatusCreated)
	}
	for base := 1; base <= 4; base++ {
		edit(base)
	}
	// The newest does not start; then one more is stored, and it keeps only
	// its record, with how it went.
	runner.fail.Store(true)
	w.call(aliceToken, http.MethodPost, unit+"/versions/5/activate", map[string]any{}, http.StatusOK)
	waitFor(t, 10*time.Second, func() bool {
		view := w.call(aliceToken, http.MethodGet, unit, nil, http.StatusOK)
		return view["activation"] == nil && view["failure"] != nil
	})
	runner.fail.Store(false)
	edit(5)
	listed := w.call(aliceToken, http.MethodGet, unit+"/versions", nil, http.StatusOK)
	kept, labels, failed := []string{}, []string{}, ""
	for _, row := range listed["versions"].([]any) {
		version := row.(map[string]any)
		kept = append(kept, fmt.Sprintf("%v:%v", version["number"], version["keeps"]))
		labels = append(labels, version["label"].(string))
		if outcome, _ := version["outcome"].(map[string]any); outcome != nil && (outcome["state"] == "failed" || outcome["state"] == "rolled-back") {
			failed += fmt.Sprintf("%v:%v ", version["number"], version["keeps"])
		}
	}
	if got := fmt.Sprint(kept); got != "[6:files 5:record 4:record 3:record 2:record 1:files]" || failed != "5:record " || listed["with_files"] != 2.0 || listed["total"] != 6.0 {
		t.Fatalf("%s, failed %q: %v", got, failed, listed)
	}
	slices.Reverse(labels) // oldest first, as the report says them

	// Yesterday to tomorrow: today whichever day it is when the test runs.
	since, until := time.Now().AddDate(0, 0, -1).Format("2006-01-02"), time.Now().AddDate(0, 0, 1).Format("2006-01-02")
	rows, err := w.mgr.accountActivity(context.Background(), w.psrv.activityAccounts(), since, until)
	if err != nil {
		t.Fatal(err)
	}
	counted := false
	for _, r := range rows {
		if r.Name != "alice" {
			if r.WebVersions != 0 {
				t.Errorf("another account's versions: %+v", r)
			}
			continue
		}
		counted = true
		if r.WebVersions != 6 || r.WebFailed != 1 {
			t.Errorf("the usage page counts %d new versions, %d of them failed; the version list has 6, 1 failed", r.WebVersions, r.WebFailed)
		}
	}
	if !counted {
		t.Fatalf("alice has no row: %+v", rows)
	}

	alice := identity.LocalScope("alice")
	from, to := dayBounds(since, until)
	sites := (&superReportBackend{m: w.mgr, owner: &alice}).periodWebVersions(context.Background(), "", "", from, to)
	if len(sites) != 1 || sites[0].name != "演示" {
		t.Fatalf("%+v", sites)
	}
	if s := sites[0]; !slices.Equal(s.labels, labels) || s.failed != 1 {
		t.Fatalf("the report says new %v, %d failed; the version list has %v, 1 failed", s.labels, s.failed, labels)
	}
}
