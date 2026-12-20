package webservice

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// usageBriefFixture is a manager that has kept readings of one service, taken
// so many minutes before now, and whose last health round read the first of
// them when it is taken now.
type usageReading struct {
	ago               time.Duration
	cpuPercent        float64
	memoryMiB         int64
	pids              int
	memoryLimitMiB    int64
	pidsLimit         int
	notOfThisInstance bool
}

func usageBriefFixture(now time.Time, state string, readings ...usageReading) (*Manager, Record) {
	m := &Manager{options: Options{Now: func() time.Time { return now }, HealthInterval: 5 * time.Second}, view: CapabilityView{Features: []string{FeatureUsage}}}
	r := Record{ServiceID: "ws_1", Generation: 2, State: state, Runtime: RuntimeConfig{CPUs: 0.5, MemoryMiB: 512, PidsLimit: 128}}
	m.usage = map[string][]UsagePoint{}
	m.reports = map[string]RuntimeReport{}
	for i := len(readings) - 1; i >= 0; i-- {
		read := readings[i]
		limit, pids := read.memoryLimitMiB, read.pidsLimit
		if limit == 0 {
			limit, pids = 512, 128
		}
		at := now.Add(-read.ago)
		m.usage[r.ServiceID] = append(m.usage[r.ServiceID], UsagePoint{At: at.UnixMilli(), Generation: r.Generation, CPUPercent: read.cpuPercent,
			MemoryBytes: read.memoryMiB << 20, MemoryLimitBytes: limit << 20, Pids: read.pids, PidsLimit: pids})
		if i == 0 && !read.notOfThisInstance {
			m.reports[r.ServiceID] = RuntimeReport{ServiceID: r.ServiceID, Generation: r.Generation, CheckedAt: at, Running: true,
				Usage: &Usage{CPUPercent: read.cpuPercent, MemoryBytes: read.memoryMiB << 20, MemoryLimitBytes: limit << 20, Pids: read.pids, PidsLimit: pids, CheckedAt: at}}
		}
	}
	return m, r
}

func briefJSON(t *testing.T, brief *UsageBrief) string {
	t.Helper()
	if brief == nil {
		return "null"
	}
	data, err := json.Marshal(brief)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// An Agent is told what a service uses now against its limits, and the highest
// and the average reading of each window, in few words.
func TestUsageBriefTellsTheLastHourInShort(t *testing.T) {
	now := time.Date(2026, 11, 27, 16, 0, 0, 0, time.UTC)
	m, r := usageBriefFixture(now, "ready",
		usageReading{ago: 0, cpuPercent: 20, memoryMiB: 300, pids: 8},
		usageReading{ago: 2 * time.Minute, cpuPercent: 40, memoryMiB: 280, pids: 8},
		usageReading{ago: 4 * time.Minute, cpuPercent: 30, memoryMiB: 260, pids: 9},
		usageReading{ago: 10 * time.Minute, cpuPercent: 90, memoryMiB: 200, pids: 12},
		usageReading{ago: 14 * time.Minute, cpuPercent: 10, memoryMiB: 180, pids: 8},
		usageReading{ago: 30 * time.Minute, cpuPercent: 10, memoryMiB: 150, pids: 8},
		usageReading{ago: 59*time.Minute + 54*time.Second, cpuPercent: 10, memoryMiB: 100, pids: 8},
		usageReading{ago: 61 * time.Minute, cpuPercent: 100, memoryMiB: 500, pids: 99}, // more than an hour ago
	)
	got := briefJSON(t, m.usageBriefLocked(r))
	want := `{"cpus":{"now":0.2,"limit":0.5,"max":{"5m":0.4,"15m":0.9,"60m":0.9},"avg":{"5m":0.3,"15m":0.38,"60m":0.3}},` +
		`"memory_mib":{"now":300,"limit":512,"max":{"5m":300,"15m":300,"60m":300},"avg":{"5m":280,"15m":244,"60m":210}},` +
		`"pids":{"now":8,"limit":128,"max":{"5m":9,"15m":12,"60m":12},"avg":{"5m":8.33,"15m":9,"60m":8.71}}}`
	if got != want {
		t.Fatalf("brief:\n got %s\nwant %s", got, want)
	}
	// It is short: the status of a service grows by this much at most.
	if len(`,"usage":`)+len(got) > 400 {
		t.Fatalf("a brief of %d bytes", len(got))
	}
}

// Readings are kept in memory: after the main process starts again there are
// none from before, and the brief says so instead of telling an hour.
func TestUsageBriefSaysHowFarBackItGoes(t *testing.T) {
	now := time.Date(2026, 11, 27, 16, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name     string
		state    string
		readings []usageReading
		want     string
	}{{
		name:  "nothing read yet",
		state: "ready",
		want:  `{"history_minutes":0}`,
	}, {
		// A main process that has just started looks at every service again
		// before it reads anything.
		name:  "looked at again after the main process started",
		state: "reconciling",
		want:  `{"history_minutes":0}`,
	}, {
		name:     "only the present reading",
		state:    "ready",
		readings: []usageReading{{ago: 0, cpuPercent: 3, memoryMiB: 41, pids: 5}},
		want:     `{"cpus":{"now":0.03,"limit":0.5},"memory_mib":{"now":41,"limit":512},"pids":{"now":5,"limit":128},"history_minutes":0}`,
	}, {
		// The 60 minutes would be the 15 again: they are not told.
		name:  "ten minutes since the main process started",
		state: "degraded",
		readings: []usageReading{
			{ago: 0, cpuPercent: 20, memoryMiB: 300, pids: 8},
			{ago: 2 * time.Minute, cpuPercent: 40, memoryMiB: 280, pids: 8},
			{ago: 10 * time.Minute, cpuPercent: 90, memoryMiB: 200, pids: 12},
		},
		want: `{"cpus":{"now":0.2,"limit":0.5,"max":{"5m":0.4,"15m":0.9},"avg":{"5m":0.3,"15m":0.5}},` +
			`"memory_mib":{"now":300,"limit":512,"max":{"5m":300,"15m":300},"avg":{"5m":290,"15m":260}},` +
			`"pids":{"now":8,"limit":128,"max":{"5m":8,"15m":12},"avg":{"5m":8,"15m":9.33}},"history_minutes":10}`,
	}, {
		// Stopped ten minutes ago: nothing now and nothing of the last 5 minutes,
		// but how it went before, against the limits it had.
		name:  "stopped",
		state: "stopped",
		readings: []usageReading{
			{ago: 10 * time.Minute, cpuPercent: 50, memoryMiB: 255, pids: 20, memoryLimitMiB: 256, pidsLimit: 64, notOfThisInstance: true},
			{ago: 12 * time.Minute, cpuPercent: 30, memoryMiB: 200, pids: 20, memoryLimitMiB: 256, pidsLimit: 64},
			{ago: 20 * time.Minute, cpuPercent: 10, memoryMiB: 100, pids: 10, memoryLimitMiB: 256, pidsLimit: 64},
		},
		want: `{"cpus":{"limit":0.5,"max":{"15m":0.5,"60m":0.5},"avg":{"15m":0.4,"60m":0.3}},` +
			`"memory_mib":{"limit":256,"max":{"15m":255,"60m":255},"avg":{"15m":228,"60m":185}},` +
			`"pids":{"limit":64,"max":{"15m":20,"60m":20},"avg":{"15m":20,"60m":16.7}},"history_minutes":20}`,
	}, {
		name:     "stopped long ago",
		state:    "stopped",
		readings: []usageReading{{ago: 70 * time.Minute, cpuPercent: 50, memoryMiB: 255, pids: 20}},
		want:     `null`,
	}, {
		name:  "not running, and not read",
		state: "stopped",
		want:  `null`,
	}} {
		t.Run(tc.name, func(t *testing.T) {
			m, r := usageBriefFixture(now, tc.state, tc.readings...)
			if got := briefJSON(t, m.usageBriefLocked(r)); got != tc.want {
				t.Fatalf("brief:\n got %s\nwant %s", got, tc.want)
			}
		})
	}
}

// What was read a while ago is not told as the present: health rounds that do
// not come are a runner that does not answer. Another start's reading is not
// this one's either, and a platform that does not measure tells nothing.
func TestUsageBriefTellsOnlyAFreshReadingAsNow(t *testing.T) {
	now := time.Date(2026, 11, 27, 16, 0, 0, 0, time.UTC)
	m, r := usageBriefFixture(now, "reconciling",
		usageReading{ago: 2 * time.Minute, cpuPercent: 20, memoryMiB: 300, pids: 8},
		usageReading{ago: 3 * time.Minute, cpuPercent: 40, memoryMiB: 280, pids: 8},
	)
	want := `{"cpus":{"limit":0.5,"max":{"5m":0.4},"avg":{"5m":0.3}},"memory_mib":{"limit":512,"max":{"5m":300},"avg":{"5m":290}},"pids":{"limit":128,"max":{"5m":8},"avg":{"5m":8}},"history_minutes":3}`
	if got := briefJSON(t, m.usageBriefLocked(r)); got != want {
		t.Fatalf("a stale reading:\n got %s\nwant %s", got, want)
	}
	m, r = usageBriefFixture(now, "ready", usageReading{ago: time.Second, cpuPercent: 20, memoryMiB: 300, pids: 8})
	r.Generation++
	if got := briefJSON(t, m.usageBriefLocked(r)); got != `{"history_minutes":0}` {
		t.Fatalf("another start's reading: %s", got)
	}
	m, r = usageBriefFixture(now, "ready", usageReading{ago: time.Second, cpuPercent: 20, memoryMiB: 300, pids: 8})
	m.view = CapabilityView{}
	if brief := m.usageBriefLocked(r); brief != nil {
		t.Fatalf("a platform that does not measure: %s", briefJSON(t, brief))
	}
	// A runner that does not say the limits: the record's, and a record that
	// names no process limit runs with the one every runner agrees on.
	m, r = usageBriefFixture(now, "ready", usageReading{ago: time.Second, cpuPercent: 20, memoryMiB: 300, pids: 8})
	report := m.reports[r.ServiceID]
	report.Usage.MemoryLimitBytes, report.Usage.PidsLimit = 0, 0
	m.reports[r.ServiceID] = report
	r.Runtime = RuntimeConfig{CPUs: 2, MemoryMiB: 1024}
	if got := briefJSON(t, m.usageBriefLocked(r)); got != `{"cpus":{"now":0.2,"limit":2},"memory_mib":{"now":300,"limit":1024},"pids":{"now":8,"limit":128},"history_minutes":0}` {
		t.Fatalf("limits of the record: %s", got)
	}
}

func TestUsageFigures(t *testing.T) {
	for _, tc := range []struct{ in, want float64 }{{0.004, 0}, {0.126, 0.13}, {9.996, 10}, {12.34, 12.3}, {99.94, 99.9}, {182.4, 182}, {1023.5, 1024}, {-0.126, -0.13}} {
		if got := usageFigure(tc.in); got != tc.want {
			t.Errorf("%v: %v, want %v", tc.in, got, tc.want)
		}
	}
}

// The status of a conversation's website tells what it uses, within the
// conversation's scope; the list of them does not.
func TestWebsiteStatusTellsWhatItUses(t *testing.T) {
	m, s, runner, _ := contractFixture(t)
	r := startReady(t, m, s, startRequest("start-usage", "api"))
	runner.set(func(c *capabilityRunner) {
		c.status[r.ServiceID] = RuntimeStatus{Exists: true, Running: true, Usage: &Usage{CPUPercent: 37.5, MemoryBytes: 180 << 20, MemoryLimitBytes: 512 << 20, Pids: 48, PidsLimit: 128}}
	})
	var status struct {
		ServiceID string     `json:"service_id"`
		Usage     UsageBrief `json:"usage"`
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		b, err := m.Execute(context.Background(), s, Request{Action: "status", ServiceID: r.ServiceID})
		if err != nil {
			t.Fatal(err)
		}
		status.Usage = UsageBrief{}
		if err := json.Unmarshal(b, &status); err != nil {
			t.Fatal(err)
		}
		if u := status.Usage; u.Pids != nil && u.Pids.Now != nil && *u.Pids.Now == 48 && u.Pids.Max != nil || time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	u := status.Usage
	if status.ServiceID != r.ServiceID || u.CPUs == nil || u.CPUs.Now == nil || *u.CPUs.Now != 0.38 || u.CPUs.Limit != r.Runtime.CPUs || u.MemoryMiB == nil || *u.MemoryMiB.Now != 180 || u.MemoryMiB.Limit != 512 ||
		u.Pids == nil || *u.Pids.Now != 48 || u.Pids.Limit != 128 || u.Pids.Max == nil || u.Pids.Max.Last5 == nil || *u.Pids.Max.Last5 != 48 || u.HistoryMinutes == nil || *u.HistoryMinutes != 1 {
		t.Fatalf("usage of a website: %s", briefJSON(t, &u))
	}
	list, err := m.Execute(context.Background(), s, Request{Action: "list"})
	if err != nil || strings.Contains(string(list), `"usage"`) {
		t.Fatalf("list: %s %v", list, err)
	}
	brief, err := m.UsageBrief(s, r.ServiceID)
	if err != nil || brief == nil || brief.Pids == nil {
		t.Fatalf("brief: %+v %v", brief, err)
	}
	_, err = m.UsageBrief(unitScope(s, "wu_1"), r.ServiceID) // a unit's, not the conversation's
	requireCode(t, err, "NOT_FOUND")
	_, err = m.UsageBrief(s, "ws_missing")
	requireCode(t, err, "NOT_FOUND")
}
