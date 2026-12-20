package web

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/yosukeno/pogo/sentinel"
)

func sentinelLiveModel() string { return os.Getenv("POGO_SENTINEL_LIVE_MODEL") }

func sentinelLiveAwait(t *testing.T, timeout time.Duration, description string, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", description)
}

func sentinelLiveWatches(t *testing.T, h *sentinelLiveHarness) []sentinel.Watch {
	t.Helper()
	db, err := h.mgr.sentinels.database(true)
	if err != nil {
		t.Fatal(err)
	}
	watches, err := db.ListAll()
	if err != nil {
		t.Fatal(err)
	}
	return watches
}

func sentinelLiveBatches(t *testing.T, h *sentinelLiveHarness, id string) []sentinel.Batch {
	t.Helper()
	db, err := h.mgr.sentinels.database(true)
	if err != nil {
		t.Fatal(err)
	}
	batches, err := db.ListBatches(id, 100)
	if err != nil {
		t.Fatal(err)
	}
	return batches
}

func sentinelLiveReport(t *testing.T, h *sentinelLiveHarness, watch sentinel.Watch, expectedID, expectedText string, count int) sentinel.Batch {
	t.Helper()
	var result sentinel.Batch
	sentinelLiveAwait(t, 4*time.Minute, "durable real-model report for "+expectedID, func() bool {
		batches := sentinelLiveBatches(t, h, watch.Spec.ID)
		for _, b := range batches {
			if b.Status == "interrupted" {
				t.Fatalf("event processing interrupted: %+v", b)
			}
			if b.Status == "completed" && b.Decision == "report" && strings.Contains(b.Summary, expectedID) && strings.Contains(b.Summary, expectedText) {
				result = b
				return true
			}
		}
		return false
	})
	batches := sentinelLiveBatches(t, h, watch.Spec.ID)
	if len(batches) != count {
		t.Fatalf("expected %d logical report batches, got %+v", count, batches)
	}
	matched := false
	for _, event := range result.Events {
		matched = matched || strings.Contains(string(event.Data), expectedID) && strings.Contains(string(event.Data), expectedText)
	}
	if !matched || result.SessionID == "" || result.RunID == "" {
		t.Fatalf("report lost observed event or execution identity: %+v", result)
	}
	sess, err := h.mgr.Get(result.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := sess.readWakeReceipt(fmt.Sprintf("%s-%d", result.ID, result.Attempt))
	if err != nil || receipt.Status != "completed" || receipt.RunID != result.RunID || receipt.Summary != result.Summary || receipt.Decision != result.Decision {
		t.Fatalf("durable receipt mismatch: %+v %v", receipt, err)
	}
	h.evidence(t, "report-"+expectedID, result)
	return result
}

func sentinelLiveQuiet(t *testing.T, h *sentinelLiveHarness, watch sentinel.Watch, duration time.Duration) {
	t.Helper()
	calls := h.capture.Count()
	if calls != len(h.capture.Snapshot()) {
		t.Fatal("quiet measurement began with a model call still in progress")
	}
	for _, batch := range sentinelLiveBatches(t, h, watch.Spec.ID) {
		if batch.Status != "completed" {
			t.Fatalf("quiet measurement has unsettled model work: %+v", batch)
		}
	}
	batches := len(sentinelLiveBatches(t, h, watch.Spec.ID))
	time.Sleep(duration)
	if h.capture.Count() != calls || len(sentinelLiveBatches(t, h, watch.Spec.ID)) != batches {
		t.Fatal("quiet or duplicate observations caused additional model work")
	}
	for _, current := range sentinelLiveWatches(t, h) {
		if current.Spec.ID == watch.Spec.ID && (current.Pending != 0 || current.Error != "") {
			t.Fatalf("quiet collector is unhealthy or has pending work: %+v", current)
		}
	}
}
