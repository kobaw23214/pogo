package webservice

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"
)

const (
	watchPause = 300 * time.Millisecond
	// A build that its own limit would allow must still not take the last of
	// the machine's disk.
	watchReserve  = 512 << 20
	watchPatience = 15 * time.Second
)

// watchReading is one line of the watcher's output.
type watchReading struct {
	Reading int     `json:"reading"`
	Used    []int64 `json:"used"` // of the source, the temporary and the cache volume
	Free    int64   `json:"free"` // on the file system they are on
	Deep    bool    `json:"deep"` // directories nested too deep to be measured
}

// buildWatch measures a build's volumes while its steps run. Docker cannot
// limit them. A single file is limited by the kernel to what the build may use
// altogether; everything else is noticed at the next reading.
type buildWatch struct {
	limit int64
	stop  func()
	over  chan struct{} // closed when the build uses too much
	ended chan struct{} // closed when there will be no more readings

	mu      sync.Mutex
	last    watchReading
	cache   int64 // what was in the service's cache before
	changed chan struct{}
	partial []byte
	why     string
}

func newBuildWatch(limit int64, stop func()) *buildWatch {
	return &buildWatch{limit: limit, stop: stop, over: make(chan struct{}), ended: make(chan struct{}), changed: make(chan struct{})}
}

// Write takes the watcher's output.
func (w *buildWatch) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.partial = append(w.partial, p...)
	for {
		line, rest, found := bytes.Cut(w.partial, []byte("\n"))
		if !found {
			if len(w.partial) > 4096 {
				return 0, errors.New("unexpected watcher output")
			}
			return len(p), nil
		}
		var reading watchReading
		if err := json.Unmarshal(line, &reading); err != nil || !reading.Deep && len(reading.Used) != 3 {
			return 0, fmt.Errorf("unexpected watcher output: %.200q", line)
		}
		w.partial = append(w.partial[:0], rest...)
		w.take(reading)
	}
}

func (w *buildWatch) take(reading watchReading) {
	if w.last.Reading == 0 && !reading.Deep {
		w.cache = reading.Used[2]
	}
	why := ""
	switch {
	case reading.Deep:
		why = fmt.Sprintf("directories are nested deeper than %d, which cannot be measured", maxTreeDepth)
		reading.Used = w.last.Used
	case w.total(reading) > w.limit:
		why = fmt.Sprintf("the build needs more than the %d MiB of disk it may use", w.limit>>20)
	case reading.Free < watchReserve:
		why = fmt.Sprintf("the disk of this machine has only %d MiB left", reading.Free>>20)
	}
	w.last = reading
	if why != "" && w.why == "" {
		w.why = why
		close(w.over)
	}
	close(w.changed)
	w.changed = make(chan struct{})
}

func (w *buildWatch) total(reading watchReading) int64 {
	if len(reading.Used) != 3 {
		return 0
	}
	return reading.Used[0] + reading.Used[1] + max(0, reading.Used[2]-w.cache)
}

// exceeded reports whether the build used too much. A step that just ended may
// have done so after the last reading, so if it came near, another is waited for.
func (w *buildWatch) exceeded(ctx context.Context) (string, bool) {
	ctx, cancel := context.WithTimeout(ctx, watchPatience)
	defer cancel()
	for fresh := 0; ; {
		w.mu.Lock()
		why, near, changed := w.why, w.total(w.last) > w.limit/2, w.changed
		w.mu.Unlock()
		// The next reading may have begun before the step ended.
		if why != "" || !near || fresh == 2 {
			return why, why != ""
		}
		select {
		case <-changed:
			fresh++
		case <-w.ended:
			return why, false
		case <-ctx.Done():
			return why, false
		}
	}
}

// reason is why a build that used too much is stopped.
func (w *buildWatch) reason() string {
	if w == nil {
		return ""
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.why
}

// details are those of a build that used too much disk.
func (w *buildWatch) details(limitMiB int) map[string]any {
	w.mu.Lock()
	defer w.mu.Unlock()
	return map[string]any{"limit": "disk", "disk_mib": limitMiB, "used_mib": w.total(w.last) >> 20}
}

// cacheBytes is what the service's cache holds by the last reading.
func (w *buildWatch) cacheBytes() int64 {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.last.Used) != 3 {
		return 0
	}
	return w.last.Used[2]
}
