package webservice

import (
	"context"
	"math"
	"time"
)

const (
	statusFile     = "status.json"
	maxStatusFile  = 64 << 10
	serviceTimeout = 2 * time.Second
	abandonedAfter = time.Minute
)

// reportService adds what is known only of a service: how its supervisor keeps
// it up, why it last ended by itself, and what it uses. Whether it exists and
// runs is Docker's word; nothing here makes an inspection fail.
func (r *DockerRunner) reportService(ctx context.Context, rec Record, c dockerContainer, result *RuntimeStatus) {
	if !serviceRecord(rec) || c.Config.Labels[supervisorLabel] == "" {
		return
	}
	bounded, cancel := context.WithTimeout(ctx, serviceTimeout)
	defer cancel()
	name, _, _, _, _ := r.names(rec)
	var status supervisorStatus
	if data, err := r.controlFile(bounded, name, statusFile, maxStatusFile); err == nil {
		if status, err = parseSupervisorStatus(data); err != nil {
			status = supervisorStatus{}
		}
	}
	result.Restarts, result.GaveUp = status.Restarts, status.State == supervisorGaveUp
	if status.ExitReason != "" {
		result.ExitReason, result.ExitCode = status.ExitReason, status.ExitCode
	}
	down := r.downFor(c)
	if c.State.Running {
		// Running is the application's: not while it is between two attempts of
		// the supervisor's or of Docker's, nor once it is not kept up any more.
		// The container then stays, with the supervisor alone in it, until it
		// is stopped; Docker would start one that exits again.
		switch status.State {
		case supervisorWaiting, supervisorGaveUp, supervisorExpired:
			result.Running = false
		default:
			result.Running = !c.State.Restarting
		}
		if result.Running {
			result.Usage = r.serviceUsage(bounded, name, c)
		}
		return
	}
	// Docker starts such a container again at once, or, after it was itself
	// restarted, within moments. Not if someone else stopped it, or if it could
	// not be started.
	if rec.Runtime.Restart == RestartOnFailure && down >= abandonedAfter {
		result.GaveUp = true
	}
	if (status.State == "" || status.State == supervisorRunning) && c.State.Status != "created" {
		// The supervisor did not have the last word: it was ended itself, or
		// never came to write any.
		result.ExitCode, result.ExitReason = c.State.ExitCode, ExitReasonExit
		if c.State.ExitCode > 128 {
			result.ExitReason = ExitReasonSignal
		}
		if c.State.OOMKilled {
			result.ExitReason = ExitReasonOOM
		}
	}
}

// cpuSample is the reading that the next ones of a container are compared with.
type cpuSample struct {
	started time.Time // of the container: its counters begin again with it
	at      time.Time
	total   uint64
}

// serviceUsage is Docker's reading of a running container, or nil.
func (r *DockerRunner) serviceUsage(ctx context.Context, name string, c dockerContainer) *Usage {
	var stats struct {
		Read     time.Time `json:"read"`
		CPUStats struct {
			CPUUsage struct {
				TotalUsage uint64 `json:"total_usage"`
			} `json:"cpu_usage"`
		} `json:"cpu_stats"`
		MemoryStats struct {
			Usage uint64            `json:"usage"`
			Stats map[string]uint64 `json:"stats"`
		} `json:"memory_stats"`
		PidsStats struct {
			Current uint64 `json:"current"`
		} `json:"pids_stats"`
	}
	// One reading, without the second that Docker otherwise waits for another.
	if r.request(ctx, "GET", "/containers/"+name+"/stats?stream=false&one-shot=true", nil, &stats) != nil || stats.Read.IsZero() {
		return nil
	}
	// Like docker stats: what can be given back at once is not counted.
	memory, cache := stats.MemoryStats.Usage, stats.MemoryStats.Stats["inactive_file"]
	if v1, ok := stats.MemoryStats.Stats["total_inactive_file"]; ok {
		cache = v1
	}
	memory -= min(memory, cache)
	return &Usage{
		CPUPercent:       r.cpuPercent(c, stats.CPUStats.CPUUsage.TotalUsage, stats.Read),
		MemoryBytes:      int64(min(memory, math.MaxInt64)),
		MemoryLimitBytes: c.HostConfig.Memory,
		Pids:             int(min(stats.PidsStats.Current, math.MaxInt32)),
		PidsLimit:        int(c.HostConfig.PidsLimit),
		CheckedAt:        stats.Read,
	}
}

// cpuPercent is the processor time used between two readings; 100 is one
// processor. The first reading of a container, or of one that was started
// again, is compared with its start.
func (r *DockerRunner) cpuPercent(c dockerContainer, total uint64, at time.Time) float64 {
	started, _ := time.Parse(time.RFC3339Nano, c.State.StartedAt)
	r.usageMu.Lock()
	defer r.usageMu.Unlock()
	last, known := r.cpuSamples[c.ID]
	if !known || !last.started.Equal(started) || total < last.total || !at.After(last.at) {
		last = cpuSample{started: started, at: started}
		known = false
	}
	// Readings less than a second apart are mostly noise, so an older one stays
	// to be compared with.
	if !known || at.Sub(last.at) >= time.Second {
		r.cpuSamples[c.ID] = cpuSample{started: started, at: at, total: total}
	}
	elapsed := at.Sub(last.at)
	if elapsed <= 0 {
		return 0
	}
	return math.Round(1000*float64(total-last.total)/float64(elapsed)) / 10
}

// downFor is how long this runner has seen a container that once ran neither
// running nor being started again. It is not measured from when the container
// ended, which may be long before Docker or this runner came up.
func (r *DockerRunner) downFor(c dockerContainer) time.Duration {
	r.usageMu.Lock()
	defer r.usageMu.Unlock()
	if c.State.Running || c.State.Status == "created" {
		delete(r.downSince, c.ID)
		return 0
	}
	since, known := r.downSince[c.ID]
	if !known {
		r.downSince[c.ID] = time.Now()
		return 0
	}
	return time.Since(since)
}

func (r *DockerRunner) forgetService(id string) {
	r.usageMu.Lock()
	defer r.usageMu.Unlock()
	delete(r.cpuSamples, id)
	delete(r.downSince, id)
}
