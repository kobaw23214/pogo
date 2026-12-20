package webservice

import (
	"cmp"
	"encoding/json"
	"math"
	"time"
)

// The usage curves of a service's panel are the runner's readings that every
// health round brings (Usage, about every HealthInterval), kept in memory for
// a while: nothing more is asked of the runner, and a restart of the main
// process starts the curves again.
const (
	// usageHistoryKeep is how far back the curves go.
	usageHistoryKeep = time.Hour
	// usageHistoryPoints bounds one service's history whatever the interval.
	usageHistoryPoints = 1440
	// usageHistoryAnswer bounds one answer: a client asks again from its last point.
	usageHistoryAnswer = 1440
)

// UsagePoint is one runner reading of a running service.
type UsagePoint struct {
	// At is when the runner read it, in Unix milliseconds.
	At               int64   `json:"at"`
	Generation       int     `json:"generation"`
	CPUPercent       float64 `json:"cpu_percent"`
	MemoryBytes      int64   `json:"memory_bytes"`
	MemoryLimitBytes int64   `json:"memory_limit_bytes,omitempty"`
	Pids             int     `json:"pids"`
	PidsLimit        int     `json:"pids_limit,omitempty"`
}

// UsageHistory is what a panel draws its curves from: the points after the
// one it already has, oldest first.
type UsageHistory struct {
	ServiceID string `json:"service_id"`
	// Measured reports whether this platform's runner gives readings at all
	// (the "usage" feature); without them there is nothing to draw.
	Measured bool `json:"measured"`
	// Running is the last health round's answer for the current generation.
	Running bool `json:"running"`
	// IntervalSeconds is how often a reading comes; KeepSeconds how long one is kept.
	IntervalSeconds float64      `json:"interval_seconds"`
	KeepSeconds     float64      `json:"keep_seconds"`
	Points          []UsagePoint `json:"points"`
	// More is set when the answer stopped at its bound: ask again from the last point.
	More bool `json:"more,omitempty"`
}

// recordUsageLocked keeps a reading for the curves. Caller holds m.mu.
func (m *Manager) recordUsageLocked(r Record, state RuntimeStatus) {
	if state.Usage == nil || !state.Exists || !state.Running {
		return
	}
	at := state.Usage.CheckedAt
	if at.IsZero() {
		at = m.now()
	}
	point := UsagePoint{At: at.UnixMilli(), Generation: r.Generation, CPUPercent: state.Usage.CPUPercent, MemoryBytes: state.Usage.MemoryBytes,
		MemoryLimitBytes: state.Usage.MemoryLimitBytes, Pids: state.Usage.Pids, PidsLimit: state.Usage.PidsLimit}
	if m.usage == nil {
		m.usage = map[string][]UsagePoint{}
	}
	points := m.usage[r.ServiceID]
	// The same reading twice (a runner that answers from a cache) is kept once,
	// and the curve only goes forward in time.
	if n := len(points); n > 0 && point.At <= points[n-1].At {
		return
	}
	points = append(points, point)
	cut := m.now().Add(-usageHistoryKeep).UnixMilli()
	first := 0
	for first < len(points) && points[first].At < cut {
		first++
	}
	if over := len(points) - first - usageHistoryPoints; over > 0 {
		first += over
	}
	if first > 0 {
		points = append([]UsagePoint(nil), points[first:]...)
	}
	m.usage[r.ServiceID] = points
}

// UsageHistory returns the kept readings of a service after since (Unix
// milliseconds; 0 for all of them), within the caller's scope.
func (m *Manager) UsageHistory(scope Scope, id string, since int64) (UsageHistory, error) {
	scope, err := checkScope(scope)
	if err != nil {
		return UsageHistory{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.fencedLocked(scope) {
		return UsageHistory{}, Fail("NOT_FOUND", "conversation not found")
	}
	r, err := m.ownedLocked(scope, id)
	if err != nil {
		return UsageHistory{}, err
	}
	out := UsageHistory{ServiceID: id, Measured: m.view.Has(FeatureUsage), IntervalSeconds: m.options.HealthInterval.Seconds(),
		KeepSeconds: usageHistoryKeep.Seconds(), Points: []UsagePoint{}}
	if report, ok := m.reports[id]; ok && report.Generation == r.Generation {
		out.Running = report.Running
	}
	cut := m.now().Add(-usageHistoryKeep).UnixMilli()
	for _, p := range m.usage[id] {
		if p.At <= since || p.At < cut {
			continue
		}
		if len(out.Points) == usageHistoryAnswer {
			out.More = true
			break
		}
		out.Points = append(out.Points, p)
	}
	return out, nil
}

// ---- What an Agent is told (status) ----

// UsageBrief is what a service uses, as its status tells an Agent: the last
// reading against the limits while the service runs, and the highest and the
// average reading of the last 5, 15 and 60 minutes. The readings are those of
// the curves, so there are none from before the main process started:
// HistoryMinutes is set when they go back less than the hour, 0 when there is
// none before the last one.
type UsageBrief struct {
	CPUs           *UsageMeasure `json:"cpus,omitempty"` // processors, as resources counts them
	MemoryMiB      *UsageMeasure `json:"memory_mib,omitempty"`
	Pids           *UsageMeasure `json:"pids,omitempty"`
	HistoryMinutes *int          `json:"history_minutes,omitempty"`
}

// UsageMeasure is one measure of a UsageBrief. Now is missing while the
// service does not run, a window when it has no readings of its own (it is
// the shorter one before it again).
type UsageMeasure struct {
	Now   *float64      `json:"now,omitempty"`
	Limit float64       `json:"limit,omitempty"`
	Max   *UsageWindows `json:"max,omitempty"`
	Avg   *UsageWindows `json:"avg,omitempty"`
}

// UsageWindows is a figure of each of the windows, usageWindowMinutes.
type UsageWindows struct {
	Last5  *float64 `json:"5m,omitempty"`
	Last15 *float64 `json:"15m,omitempty"`
	Last60 *float64 `json:"60m,omitempty"`
}

// usageWindowMinutes are the windows of a UsageBrief, shortest first.
var usageWindowMinutes = [...]int64{5, 15, 60}

func (u *UsageWindows) set(window int, figure float64) {
	switch window {
	case 0:
		u.Last5 = &figure
	case 1:
		u.Last15 = &figure
	default:
		u.Last60 = &figure
	}
}

// UsageBrief tells what a service uses (see UsageBrief) within the caller's
// scope; nil when there is nothing to tell.
func (m *Manager) UsageBrief(scope Scope, id string) (*UsageBrief, error) {
	scope, err := checkScope(scope)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.fencedLocked(scope) {
		return nil, Fail("NOT_FOUND", "conversation not found")
	}
	r, err := m.ownedLocked(scope, id)
	if err != nil {
		return nil, err
	}
	return m.usageBriefLocked(r), nil
}

// usageBriefLocked is the UsageBrief of a record: nil on a platform whose
// runner does not measure, and for a service that does not run and was not
// read in the last hour. Caller holds m.mu.
func (m *Manager) usageBriefLocked(r Record) *UsageBrief {
	if !m.view.Has(FeatureUsage) {
		return nil
	}
	now := m.now()
	// The last health round's reading is the present one while it is fresh:
	// rounds that do not come are a runner that does not answer.
	var current *Usage
	if report, ok := m.reports[r.ServiceID]; ok && report.Generation == r.Generation && report.Running && report.Usage != nil &&
		now.Sub(report.CheckedAt) <= max(3*m.options.HealthInterval, 30*time.Second) {
		current = report.Usage
	}
	cut := now.Add(-usageHistoryKeep).UnixMilli()
	var points []UsagePoint
	for _, p := range m.usage[r.ServiceID] {
		if p.At >= cut {
			points = append(points, p)
		}
	}
	none := 0
	if current == nil && len(points) < 2 {
		// One that runs, or is being looked at again, says that nothing was
		// read before: the main process, or the service, has just started (a
		// main process that starts looks at every service again before its
		// first reading). One that does not run has nothing to say.
		switch r.State {
		case "ready", "degraded", "reconciling", "starting":
			return &UsageBrief{HistoryMinutes: &none}
		}
		return nil
	}
	// The limits are those of the last reading, which the runner measures, or
	// of the record where it does not.
	var memoryLimit, pidsLimit float64
	if current != nil {
		memoryLimit, pidsLimit = float64(current.MemoryLimitBytes), float64(current.PidsLimit)
	} else if len(points) > 0 {
		last := points[len(points)-1]
		memoryLimit, pidsLimit = float64(last.MemoryLimitBytes), float64(last.PidsLimit)
	}
	memoryLimit /= 1 << 20
	if memoryLimit == 0 {
		memoryLimit = float64(r.Runtime.MemoryMiB)
	}
	if pidsLimit == 0 {
		// A record names no limit when it runs with the one every runner agrees on.
		pidsLimit = float64(cmp.Or(r.Runtime.PidsLimit, legacyPidsLimit))
	}
	brief := &UsageBrief{CPUs: &UsageMeasure{Limit: usageFigure(r.Runtime.CPUs)}, MemoryMiB: &UsageMeasure{Limit: usageFigure(memoryLimit)}, Pids: &UsageMeasure{Limit: pidsLimit}}
	measures := [...]struct {
		into *UsageMeasure
		of   func(UsagePoint) float64
	}{
		{brief.CPUs, func(p UsagePoint) float64 { return p.CPUPercent / 100 }},
		{brief.MemoryMiB, func(p UsagePoint) float64 { return float64(p.MemoryBytes) / (1 << 20) }},
		{brief.Pids, func(p UsagePoint) float64 { return float64(p.Pids) }},
	}
	if current != nil {
		reading := UsagePoint{CPUPercent: current.CPUPercent, MemoryBytes: current.MemoryBytes, Pids: current.Pids}
		for _, measure := range measures {
			figure := usageFigure(measure.of(reading))
			measure.into.Now = &figure
		}
	}
	if len(points) < 2 {
		brief.HistoryMinutes = &none
		return brief
	}
	var count [len(usageWindowMinutes)]int
	var sum, high [len(measures)][len(usageWindowMinutes)]float64
	for _, p := range points {
		age := now.UnixMilli() - p.At
		for w, minutes := range usageWindowMinutes {
			if age > minutes*60_000 {
				continue
			}
			count[w]++
			for i, measure := range measures {
				figure := measure.of(p)
				sum[i][w] += figure
				if count[w] == 1 || figure > high[i][w] {
					high[i][w] = figure
				}
			}
		}
	}
	for w := range usageWindowMinutes {
		if count[w] == 0 || w > 0 && count[w] == count[w-1] {
			continue
		}
		for i, measure := range measures {
			if measure.into.Max == nil {
				measure.into.Max, measure.into.Avg = &UsageWindows{}, &UsageWindows{}
			}
			measure.into.Max.set(w, usageFigure(high[i][w]))
			measure.into.Avg.set(w, usageFigure(sum[i][w]/float64(count[w])))
		}
	}
	if covered := now.Sub(time.UnixMilli(points[0].At)); covered < usageHistoryKeep-3*m.options.HealthInterval {
		minutes := max(1, int(math.Round(covered.Minutes())))
		brief.HistoryMinutes = &minutes
	}
	return brief
}

// usageFigure rounds a figure to what tells: two decimals below 10, one below
// 100, none above.
func usageFigure(v float64) float64 {
	switch a := math.Abs(v); {
	case a >= 100:
		return math.Round(v)
	case a >= 10:
		return math.Round(v*10) / 10
	}
	return math.Round(v*100) / 100
}

// attachUsage adds what a service uses to its status; nothing to tell leaves
// the status as it is.
func attachUsage(status json.RawMessage, usage *UsageBrief) json.RawMessage {
	if usage == nil {
		return status
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(status, &fields) != nil || fields == nil {
		return status
	}
	var err error
	if fields["usage"], err = json.Marshal(usage); err != nil {
		return status
	}
	data, err := json.Marshal(fields)
	if err != nil {
		return status
	}
	return data
}
