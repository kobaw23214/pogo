package webservice

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// The data of a service is copied and replaced by helpers, which are programs of the
// runner's own (see pythonData) that have its volume while nothing else is done to
// it. See docker_runner_backup.go and docker_runner_restore.go.

const (
	roleDataHelper = "data-helper"

	maxDataFiles = 200_000  // as many as are measured
	maxDataPath  = 3800     // bytes, with room for where it is
	maxDataNames = 32 << 20 // what there is to be known of them all
	dataReserve  = watchReserve

	// dataBlock is what the least of a file takes, and is measured of it.
	dataBlock = 4096
)

// dataLocks are held while the data of a service is copied or replaced, and while
// the service is started, renewed, stopped or deleted; and, by the names of their
// volumes, while a backup is made or found. A service's comes before those of its
// backups, and that before the lifecycle lock.
type dataLocks struct {
	mu   sync.Mutex
	held map[string]*dataLock
	// Backups that are being made.
	making map[*makingBackup]bool
	// Volumes of data that is being replaced, and is not measured, and how often
	// that was begun.
	replaced     map[string]bool
	replacements map[string]int

	sweepMu sync.Mutex
	swept   time.Time

	meters time.Duration // that what measures data is waited for
}

type dataLock struct {
	place chan struct{}
	users int
}

func newDataLocks() dataLocks {
	return dataLocks{held: map[string]*dataLock{}, making: map[*makingBackup]bool{}, replaced: map[string]bool{}, replacements: map[string]int{}, meters: meterPatience}
}

func (r *DockerRunner) dataBase(rec Record) string {
	_, _, _, _, data := r.names(rec)
	return strings.TrimSuffix(data, "-data")
}

func (r *DockerRunner) backupState(name string) string {
	return filepath.Join(r.opts.StateDir, "backups", name)
}

// lockData waits for the data of a service, or for a backup.
func (r *DockerRunner) lockData(ctx context.Context, name string) (unlock func(), err error) {
	l := &r.data
	l.mu.Lock()
	lock := l.held[name]
	if lock == nil {
		lock = &dataLock{place: make(chan struct{}, 1)}
		l.held[name] = lock
	}
	lock.users++
	l.mu.Unlock()
	leave := func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		if lock.users--; lock.users == 0 {
			delete(l.held, name)
		}
	}
	select {
	case lock.place <- struct{}{}:
		return func() { <-lock.place; leave() }, nil
	case <-ctx.Done():
		leave()
		return nil, runnerUnavailable("the data of the service is being copied or replaced")
	}
}

// tryLockData does not wait.
func (r *DockerRunner) tryLockData(name string) (unlock func(), ok bool) {
	l := &r.data
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.held[name] != nil {
		return nil, false
	}
	lock := &dataLock{place: make(chan struct{}, 1), users: 1}
	lock.place <- struct{}{}
	l.held[name] = lock
	return func() {
		<-lock.place
		l.mu.Lock()
		defer l.mu.Unlock()
		if lock.users--; lock.users == 0 {
			delete(l.held, name)
		}
	}, true
}

// dataTask begins something that the runner waits for when it stops, and which is
// given up then.
func (r *DockerRunner) dataTask(ctx context.Context) (task context.Context, end func(), err error) {
	b := &r.builds
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return nil, nil, runnerUnavailable("the runner is stopping")
	}
	b.wg.Add(1)
	task, cancel := context.WithCancel(ctx)
	stopped := context.AfterFunc(b.ctx, cancel)
	return task, func() { stopped(); cancel(); b.wg.Done() }, nil
}

// lasting is a context that only time ends. When the runner is told to stop there
// is little left of that, and what is not done by then the next one does.
func (r *DockerRunner) lasting(ctx context.Context, timeout time.Duration) (context.Context, func()) {
	lasting, cancel := context.WithTimeout(context.WithoutCancel(ctx), timeout)
	stop := context.AfterFunc(r.builds.ctx, func() {
		select {
		case <-time.After(r.builds.grace):
			cancel()
		case <-lasting.Done():
		}
	})
	return lasting, func() { stop(); cancel() }
}

// dataHelper is a helper of a service's: there is one of a name at a time.
func (r *DockerRunner) dataHelper(service map[string]string, name, action string, config map[string]any, capabilities []string, timeout time.Duration, mounts ...any) helper {
	labels := map[string]string{}
	for label, value := range service {
		labels[label] = value
	}
	labels[roleLabel] = roleDataHelper
	settings := map[string]any{"action": action, "reserve": dataReserve, "max_bytes": r.opts.DataBytesLimit, "max_files": maxDataFiles, "max_depth": maxTreeDepth, "max_path": maxDataPath, "max_manifest": maxDataNames}
	for key, value := range config {
		settings[key] = value
	}
	return helper{name: name, labels: labels, program: pythonData, config: settings, user: "0:0", capabilities: capabilities, mounts: mounts, memoryMiB: 512, timeout: timeout, replace: true}
}

// dataHelpers are the names of the helpers that there are with these labels.
func (r *DockerRunner) dataHelpers(ctx context.Context, labels map[string]string) ([]string, error) {
	filter := []string{roleLabel + "=" + roleDataHelper}
	for name, value := range labels {
		filter = append(filter, name+"="+value)
	}
	query, _ := json.Marshal(map[string][]string{"label": filter})
	var list []struct{ Names []string }
	if err := r.request(ctx, "GET", "/containers/json?all=1&filters="+url.QueryEscape(string(query)), nil, &list); err != nil {
		return nil, err
	}
	var names []string
	for _, h := range list {
		if len(h.Names) > 0 {
			names = append(names, strings.TrimPrefix(h.Names[0], "/"))
		}
	}
	return names, nil
}

func (r *DockerRunner) removeDataHelpers(ctx context.Context, labels map[string]string) error {
	names, err := r.dataHelpers(ctx, labels)
	if err != nil {
		return err
	}
	for _, name := range names {
		if err := r.removeDataHelper(ctx, name); err != nil {
			return err
		}
	}
	return nil
}

// removeDataHelper removes a helper that nobody waits for. With one that Docker
// made late it also made what it found no volume for: those have no labels.
func (r *DockerRunner) removeDataHelper(ctx context.Context, name string) error {
	var helper struct {
		Mounts []struct{ Type, Name string }
	}
	if err := r.request(ctx, "GET", "/containers/"+name+"/json", nil, &helper); statusIs(err, 404) {
		return nil
	} else if err != nil {
		return err
	}
	if err := r.removeContainer(ctx, name); err != nil {
		return err
	}
	for _, m := range helper.Mounts {
		if m.Type != "volume" {
			continue
		}
		var volume struct{ Labels map[string]string }
		err := r.request(ctx, "GET", "/volumes/"+m.Name, nil, &volume)
		if err == nil && len(volume.Labels) == 0 {
			err = r.request(ctx, "DELETE", "/volumes/"+m.Name, nil, nil)
		}
		if err != nil && !statusIs(err, 404) && !statusIs(err, 409) {
			return err
		}
	}
	return nil
}

// lastLine decodes the last line of a helper that has ended.
func (r *DockerRunner) lastLine(ctx context.Context, name string, out any) error {
	var state dockerContainer
	if err := r.request(ctx, "GET", "/containers/"+name+"/json", nil, &state); err != nil {
		return err
	}
	res, err := r.long(ctx, "GET", "/containers/"+name+"/logs?stdout=1&stderr=1", nil, "")
	if err != nil {
		return err
	}
	defer res.Body.Close()
	var output limitedBuffer
	if err := copyDockerLog(&output, res.Body); err != nil {
		return err
	}
	text := bytes.TrimSuffix(output.data, []byte("\n"))
	return helperSays(name, state, text[bytes.LastIndexByte(text, '\n')+1:], out)
}

// serviceContainers are the containers that a service's program is, or was, in.
func (r *DockerRunner) serviceContainers(ctx context.Context, rec Record) ([]dockerContainer, error) {
	var filter []string
	for name, value := range r.labels(rec, false) {
		filter = append(filter, name+"="+value)
	}
	query, _ := json.Marshal(map[string][]string{"label": filter})
	var list []struct {
		ID     string `json:"Id"`
		Labels map[string]string
	}
	if err := r.request(ctx, "GET", "/containers/json?all=1&filters="+url.QueryEscape(string(query)), nil, &list); err != nil {
		return nil, err
	}
	var containers []dockerContainer
	for _, item := range list {
		if item.Labels[roleLabel] != "" || !matchLabels(item.Labels, r.labels(rec, false)) {
			continue
		}
		var c dockerContainer
		err := r.request(ctx, "GET", "/containers/"+url.PathEscape(item.ID)+"/json", nil, &c)
		if statusIs(err, 404) {
			continue
		}
		if err != nil {
			return nil, err
		}
		containers = append(containers, c)
	}
	return containers, nil
}

// endData ends what is done with the data of a service, which is about to be
// deleted. The caller has its lock.
func (r *DockerRunner) endData(ctx context.Context, rec Record) error {
	base := r.dataBase(rec)
	if err := r.endBackups(ctx, func(m *makingBackup) bool { return m.service == base }); err != nil {
		return err
	}
	// Also what an earlier process began, or Docker made when nobody waited for it
	// any more.
	return r.removeDataHelpers(ctx, r.labels(rec, false))
}

func isCode(err error, code string) bool {
	var typed *Error
	return errors.As(err, &typed) && typed.Code == code
}
