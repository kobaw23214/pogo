package webservice

import (
	"context"
	"testing"
	"time"
)

// The curves keep a health round's reading once, in time order, for an hour and
// at most usageHistoryPoints of them; a stopped service adds nothing.
func TestUsageHistoryKeepsTheLastHourOfReadings(t *testing.T) {
	now := time.Date(2026, 11, 27, 10, 0, 0, 0, time.UTC)
	m := &Manager{options: Options{Now: func() time.Time { return now }}}
	r := Record{ServiceID: "ws_1", Generation: 3}
	read := func(at time.Time, pids int) RuntimeStatus {
		return RuntimeStatus{Exists: true, Running: true, Usage: &Usage{CPUPercent: 12.5, MemoryBytes: 64 << 20, MemoryLimitBytes: 512 << 20, Pids: pids, PidsLimit: 128, CheckedAt: at}}
	}
	m.recordUsageLocked(r, read(now.Add(-10*time.Second), 5))
	m.recordUsageLocked(r, read(now.Add(-10*time.Second), 6)) // the same reading again
	m.recordUsageLocked(r, read(now.Add(-20*time.Second), 7)) // an older one
	m.recordUsageLocked(r, read(now.Add(-5*time.Second), 8))
	m.recordUsageLocked(r, RuntimeStatus{Exists: true, Running: false, Usage: &Usage{Pids: 9, CheckedAt: now}})
	m.recordUsageLocked(r, RuntimeStatus{Exists: true, Running: true})
	got := m.usage["ws_1"]
	if len(got) != 2 || got[0].Pids != 5 || got[1].Pids != 8 || got[1].Generation != 3 || got[1].MemoryLimitBytes != 512<<20 || got[0].At != now.Add(-10*time.Second).UnixMilli() {
		t.Fatalf("kept: %+v", got)
	}
	// A reading without a time of its own is taken as now.
	m.recordUsageLocked(r, RuntimeStatus{Exists: true, Running: true, Usage: &Usage{Pids: 10}})
	if last := m.usage["ws_1"][2]; last.At != now.UnixMilli() || last.Pids != 10 {
		t.Fatalf("untimed reading: %+v", last)
	}
	// An hour later the first ones are gone.
	now = now.Add(time.Hour - 7*time.Second)
	m.recordUsageLocked(r, read(now, 11))
	if got = m.usage["ws_1"]; len(got) != 3 || got[0].Pids != 8 {
		t.Fatalf("after an hour: %+v", got)
	}
	// However often the readings come, a service keeps a bounded number.
	for i := 1; i <= usageHistoryPoints+50; i++ {
		m.recordUsageLocked(r, read(now.Add(time.Duration(i)*time.Millisecond), i))
	}
	if got = m.usage["ws_1"]; len(got) != usageHistoryPoints || got[len(got)-1].Pids != usageHistoryPoints+50 {
		t.Fatalf("bounded: %d, last %+v", len(got), got[len(got)-1])
	}
}

// A service's readings are its owner's to read, newer than since, and go with
// the service.
func TestUsageHistoryOfAServiceFollowsItsHealthRounds(t *testing.T) {
	m, s, runner, _ := contractFixture(t)
	scope, r := standingService(t, m, s, "wu_1")
	runner.set(func(c *capabilityRunner) {
		c.status[r.ServiceID] = RuntimeStatus{Exists: true, Running: true, Usage: &Usage{CPUPercent: 37.5, MemoryBytes: 180 << 20, MemoryLimitBytes: 512 << 20, Pids: 48, PidsLimit: 128}}
	})
	var history UsageHistory
	deadline := time.Now().Add(5 * time.Second)
	for {
		var err error
		if history, err = m.UsageHistory(scope, r.ServiceID, 0); err != nil {
			t.Fatal(err)
		}
		if len(history.Points) >= 3 || time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(history.Points) < 3 || !history.Running || history.ServiceID != r.ServiceID || history.KeepSeconds != 3600 || history.IntervalSeconds != m.options.HealthInterval.Seconds() {
		t.Fatalf("history: %+v", history)
	}
	if history.Measured != m.Capabilities().Has(FeatureUsage) {
		t.Fatalf("measured %v, capabilities %v", history.Measured, m.Capabilities().Features)
	}
	last := history.Points[len(history.Points)-1]
	if last.Pids != 48 || last.MemoryBytes != 180<<20 || last.CPUPercent != 37.5 || last.Generation != r.Generation {
		t.Fatalf("last point: %+v", last)
	}
	newer, err := m.UsageHistory(scope, r.ServiceID, history.Points[1].At)
	if err != nil || len(newer.Points) == 0 || newer.Points[0].At <= history.Points[1].At {
		t.Fatalf("after since: %+v %v", newer.Points, err)
	}
	_, err = m.UsageHistory(s, r.ServiceID, 0) // the conversation, not the unit it belongs to
	requireCode(t, err, "NOT_FOUND")
	_, err = m.UsageHistory(scope, "ws_missing", 0)
	requireCode(t, err, "NOT_FOUND")
	if err := m.DeleteService(context.Background(), scope, r.ServiceID); err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	_, kept := m.usage[r.ServiceID]
	m.mu.Unlock()
	if kept {
		t.Fatal("a deleted service's readings are kept")
	}
}
