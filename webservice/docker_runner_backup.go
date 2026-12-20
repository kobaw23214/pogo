package webservice

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// A backup of a service's data is a tree, as a build result is (see
// build_content.go), in a volume of its own, and a record of it in the state
// directory. The manifest comes last into the volume and makes it a backup: the
// record can be made again from it, and a volume without one is what an attempt
// has left.

const (
	roleDataBackup = "data-backup" // of the volumes

	backupLabel           = "pogo.web.backup" // the ID
	backupGenerationLabel = "pogo.web.backup-generation"

	backupPatience = time.Minute
	backupPause    = 90 * time.Second // the longest that a service is paused
	backupFinish   = 5 * time.Minute
)

// savedBackup is the record of a backup.
type savedBackup struct {
	Labels  map[string]string `json:"labels"` // of the service
	Volume  string            `json:"volume"`
	Deleted bool              `json:"deleted,omitempty"` // its volume could not be removed yet
	DataBackup
}

// makingBackup is a backup that is made, which what deletes it, or the data, calls
// off.
type makingBackup struct {
	service, volume string
	sent            bool // by somebody
	cancel          context.CancelFunc
	ended           chan struct{}
}

// beginBackup begins to make a backup. Only one of an ID is being sent at a time.
func (r *DockerRunner) beginBackup(ctx context.Context, rec Record, id string, sent bool) (task context.Context, end func(), err error) {
	task, done, err := r.dataTask(ctx)
	if err != nil {
		return nil, nil, err
	}
	task, cancel := context.WithCancel(task)
	m := &makingBackup{service: r.dataBase(rec), volume: r.backupVolume(rec, id), sent: sent, cancel: cancel, ended: make(chan struct{})}
	l := &r.data
	l.mu.Lock()
	defer l.mu.Unlock()
	for other := range l.making {
		if sent && other.sent && other.volume == m.volume {
			cancel()
			done()
			return nil, nil, &Error{Code: "RUNNER_CAPACITY", Message: "the backup is already being received", Retryable: true}
		}
	}
	l.making[m] = true
	return task, func() {
		l.mu.Lock()
		delete(l.making, m)
		l.mu.Unlock()
		close(m.ended)
		cancel()
		done()
	}, nil
}

// endBackups calls off what is being made of these, and waits until it is.
func (r *DockerRunner) endBackups(ctx context.Context, these func(*makingBackup) bool) error {
	l := &r.data
	l.mu.Lock()
	var making []*makingBackup
	for m := range l.making {
		if these(m) {
			m.cancel()
			making = append(making, m)
		}
	}
	l.mu.Unlock()
	for _, m := range making {
		select {
		case <-m.ended:
		case <-ctx.Done():
			return runnerUnavailable("a backup of the service is still being made")
		}
	}
	return nil
}

func (r *DockerRunner) checkBackup(rec Record, id string) error {
	if err := r.validate(rec); err != nil {
		return err
	}
	if !runnerID.MatchString(id) {
		return Fail("INVALID_ARGUMENT", "a backup has an ID of letters, digits, hyphens and underscores")
	}
	return nil
}

func (r *DockerRunner) backupVolume(rec Record, id string) string {
	return r.dataBase(rec) + "-backup-" + digestID(id)[:20]
}

func (r *DockerRunner) backupLabels(service map[string]string, id string, generation int) map[string]string {
	labels := map[string]string{}
	for name, value := range service {
		labels[name] = value
	}
	labels[roleLabel], labels[backupLabel], labels[backupGenerationLabel] = roleDataBackup, id, strconv.Itoa(generation)
	return labels
}

var errDamagedBackup = errors.New("the record of a backup is damaged")

// loadBackup returns the record of a backup, whether or not there is a volume.
func (r *DockerRunner) loadBackup(file string) (savedBackup, error) {
	var saved savedBackup
	data, err := os.ReadFile(file)
	if err != nil {
		return saved, err
	}
	if json.Unmarshal(data, &saved) != nil || saved.Volume+".json" != filepath.Base(file) || !sourceDigestForm.MatchString(saved.Digest) {
		return saved, fmt.Errorf("%w: %s", errDamagedBackup, filepath.Base(file))
	}
	return saved, nil
}

func (r *DockerRunner) saveBackup(saved savedBackup) error {
	data, err := json.Marshal(saved)
	if err != nil {
		return err
	}
	return writePrivate(r.backupState(saved.Volume+".json"), data)
}

func backupNotFound() error {
	return Fail(CodeBackupNotFound, "there is no such backup of the service")
}

// findBackup returns a backup whose volume is there.
func (r *DockerRunner) findBackup(ctx context.Context, rec Record, id string) (savedBackup, error) {
	volume := r.backupVolume(rec, id)
	saved, err := r.loadBackup(r.backupState(volume + ".json"))
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, errDamagedBackup) {
		return saved, backupNotFound()
	}
	if err != nil {
		return saved, err
	}
	if saved.Deleted || saved.ID != id || !matchLabels(saved.Labels, r.labels(rec, false)) {
		return saved, backupNotFound()
	}
	err = r.ownedResource(ctx, "/volumes/"+volume, r.backupLabels(saved.Labels, saved.ID, saved.Generation))
	if statusIs(err, 404) {
		return saved, backupNotFound()
	}
	return saved, err
}

// BackupData copies the data of a service into a volume. While its files are
// copied, and no longer, a service that runs is paused.
func (r *DockerRunner) BackupData(ctx context.Context, rec Record, id string) (DataBackup, error) {
	if err := r.checkBackup(rec, id); err != nil {
		return DataBackup{}, err
	}
	release, unlock, err := r.lockBackup(ctx, rec, id)
	if err != nil {
		return DataBackup{}, err
	}
	defer unlock()
	defer release()
	ctx, end, err := r.beginBackup(ctx, rec, id, false)
	if err != nil {
		return DataBackup{}, err
	}
	defer end()
	if err := r.finishRestore(ctx, r.dataBase(rec)); err != nil {
		return DataBackup{}, err
	}
	return r.makeBackup(ctx, rec, id, func(volume string) (treeSummary, time.Time, error) {
		return r.copyData(ctx, rec, volume, release)
	})
}

// lockBackup waits for the data of a service and for a backup of it. It does not
// keep the data waiting for the backup.
func (r *DockerRunner) lockBackup(ctx context.Context, rec Record, id string) (unlockData, unlock func(), err error) {
	for {
		unlockData, err := r.lockData(ctx, r.dataBase(rec))
		if err != nil {
			return nil, nil, err
		}
		if unlock, free := r.tryLockData(r.backupVolume(rec, id)); free {
			return sync.OnceFunc(unlockData), unlock, nil
		}
		unlockData()
		unlock, err := r.lockData(ctx, r.backupVolume(rec, id))
		if err != nil {
			return nil, nil, err
		}
		unlock()
	}
}

// treeSummary is what a helper says of a backup that it has made.
type treeSummary struct {
	Digest       string
	Bytes        int64
	Files        int
	Skipped      int
	SkippedNames []string `json:"skipped_names"`
}

// makeBackup makes a volume, has it filled, and records that it is a backup. What
// is left of one that does not become one is removed, or swept later. The caller
// has the backup's lock.
func (r *DockerRunner) makeBackup(ctx context.Context, rec Record, id string, fill func(volume string) (treeSummary, time.Time, error)) (DataBackup, error) {
	saved := savedBackup{Labels: r.labels(rec, false), Volume: r.backupVolume(rec, id)}
	if found, err := r.findBackup(ctx, rec, id); err == nil {
		return found.DataBackup, nil
	} else if !isCode(err, CodeBackupNotFound) {
		return DataBackup{}, err
	}
	if err := r.dropBackup(ctx, saved); err != nil { // what an earlier attempt left
		return DataBackup{}, err
	}
	var summary treeSummary
	var at time.Time
	err := r.making(ctx, "", func(ctx context.Context) error {
		return r.ensureVolume(ctx, saved.Volume, r.backupLabels(saved.Labels, id, rec.Generation))
	})
	if err == nil {
		summary, at, err = fill(saved.Volume)
	}
	if err == nil && !sourceDigestForm.MatchString(summary.Digest) {
		err = errors.New("the copy did not say what it has")
	}
	if err == nil {
		saved.DataBackup = DataBackup{ID: id, Generation: rec.Generation, Files: summary.Files, Bytes: summary.Bytes, Digest: summary.Digest, CreatedAt: at.UTC(), Skipped: summary.Skipped, SkippedNames: summary.SkippedNames}
		err = r.saveBackup(saved)
	}
	if err != nil {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), volumeTimeout)
		defer cancel()
		if drop := r.dropBackup(cleanup, saved); drop != nil {
			log.Printf("web backup: volume %s could not be removed: %v", saved.Volume, drop)
		}
		return DataBackup{}, err
	}
	return saved.DataBackup, nil
}

// dropBackup removes what there is of a backup.
func (r *DockerRunner) dropBackup(ctx context.Context, saved savedBackup) error {
	for _, suffix := range []string{"-load", "-help"} {
		if err := r.removeContainer(ctx, saved.Volume+suffix); err != nil {
			return err
		}
	}
	// Only a volume that is one of these is removed.
	labels := map[string]string{roleLabel: roleDataBackup}
	for name, value := range saved.Labels {
		labels[name] = value
	}
	err := r.deleteVolume(ctx, saved.Volume, labels)
	// For a moment a volume is in use by what is gone.
	for attempt := 0; attempt < 5 && statusIs(err, 409); attempt++ {
		time.Sleep(100 * time.Millisecond)
		err = r.deleteVolume(ctx, saved.Volume, labels)
	}
	if err != nil {
		return err
	}
	if err := os.Remove(r.backupState(saved.Volume + ".json")); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// copyData copies the files of a service, which is paused as soon as the copy can
// begin, until it has all of them. Then nothing more is done to the data: copied
// is called, and what is left of the work takes its time.
func (r *DockerRunner) copyData(ctx context.Context, rec Record, volume string, copied func()) (summary treeSummary, at time.Time, err error) {
	_, _, _, _, data := r.names(rec)
	if err := r.ownedResource(ctx, "/volumes/"+data, r.labels(rec, false)); statusIs(err, 404) {
		return summary, at, Fail("NOT_FOUND", "the service has no data yet")
	} else if err != nil {
		return summary, at, err
	}
	ctx, cancel := context.WithTimeout(ctx, backupPatience+backupPause+backupFinish)
	defer cancel()
	// A name that nobody else has told Docker of, also not when it was killed.
	begin := "go-" + randomID("")
	// Also of more than there may be: it may be had, if not put back.
	h := r.dataHelper(r.labels(rec, false), volume+"-help", "backup", map[string]any{"live": true, "source": serviceDataDir, "result": resultDir, "go": resultDir + "/" + begin, "patience": backupPatience.Seconds(), "max_bytes": int64(math.MaxInt64)},
		[]string{"DAC_READ_SEARCH"}, 0, volumeMount(data, serviceDataDir, true), volumeMount(volume, resultDir, false))
	if err := r.createHelper(ctx, h); err != nil {
		return summary, at, err
	}
	defer r.dropHelper(h.name)
	if err := r.startHelper(ctx, h.name); err != nil {
		return summary, at, err
	}
	// The first line is that all is copied, the last what became of it.
	first := &awaitedLine{line: `{"copied": true}`, seen: make(chan struct{})}
	followed := make(chan error, 1)
	go func() { followed <- r.followLog(ctx, h.name, first) }()
	resume, paused, err := r.pause(ctx, rec)
	if err != nil {
		return summary, at, err
	}
	at = time.Now()
	limit := backupPause
	if !paused {
		limit = backupFinish // nobody waits for it
	}
	limited, stop := context.WithTimeout(ctx, limit)
	defer stop()
	copying := func() error {
		defer resume()
		if err := r.putArchive(limited, h.name, resultDir, emptyFile(begin)); err != nil {
			return err
		}
		select {
		case <-first.seen:
			return nil
		case err := <-followed:
			if err == nil {
				// It has ended, and will say why. If nobody hears how far it is, then not
				// before it has.
				err = r.waitExit(limited, h.name)
			}
			return err
		case <-limited.Done():
			return limited.Err()
		}
	}
	err = copying()
	if err != nil && ctx.Err() == nil && limited.Err() != nil {
		err = runnerUnavailable("copying the data took too long")
	}
	if err != nil {
		return summary, at, err
	}
	log.Printf("web backup %s: the files were copied in %s", volume, time.Since(at).Round(time.Millisecond))
	copied()
	if err := r.waitExit(ctx, h.name); err != nil {
		return summary, at, err
	}
	return summary, at, r.lastLine(ctx, h.name, &summary)
}

// emptyFile is an archive of one.
func emptyFile(name string) []byte {
	var data bytes.Buffer
	w := tar.NewWriter(&data)
	_ = w.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: 0600})
	_ = w.Close()
	return data.Bytes()
}

// awaitedLine notices when a line is there. It is the first.
type awaitedLine struct {
	line  string
	begin []byte
	once  sync.Once
	seen  chan struct{}
}

func (a *awaitedLine) Write(p []byte) (int, error) {
	if len(a.begin) <= len(a.line) {
		a.begin = append(a.begin, p[:min(len(p), len(a.line)+1-len(a.begin))]...)
		if string(a.begin) == a.line+"\n" {
			a.once.Do(func() { close(a.seen) })
		}
	}
	return len(p), nil
}

// DataBackups are the backups of a service, the first made first.
func (r *DockerRunner) DataBackups(ctx context.Context, rec Record) ([]DataBackup, error) {
	if err := r.validate(rec); err != nil {
		return nil, err
	}
	saved, err := r.savedBackups(r.dataBase(rec) + "-backup-")
	if err != nil {
		return nil, err
	}
	volumes, err := r.backupVolumes(ctx)
	if err != nil {
		return nil, err
	}
	backups := []DataBackup{}
	for _, s := range saved {
		if !s.Deleted && matchLabels(s.Labels, r.labels(rec, false)) && matchLabels(volumes[s.Volume], r.backupLabels(s.Labels, s.ID, s.Generation)) {
			backups = append(backups, s.DataBackup)
		}
	}
	slices.SortFunc(backups, func(a, b DataBackup) int {
		if at := a.CreatedAt.Compare(b.CreatedAt); at != 0 {
			return at
		}
		return strings.Compare(a.ID, b.ID)
	})
	return backups, nil
}

// savedBackups are the records of the volumes whose names begin so. What is
// missing is taken for gone: any that cannot be read is an error, but for one that
// is damaged, which no backup is had from.
func (r *DockerRunner) savedBackups(prefix string) ([]savedBackup, error) {
	entries, err := os.ReadDir(r.backupState(""))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var all []savedBackup
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), prefix) || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		saved, err := r.loadBackup(r.backupState(entry.Name()))
		switch {
		case errors.Is(err, os.ErrNotExist): // deleted since
		case errors.Is(err, errDamagedBackup):
			r.logOnce("damaged backup "+entry.Name(), "web backup: %v", err)
		case err != nil:
			return nil, err
		default:
			all = append(all, saved)
		}
	}
	return all, nil
}

// backupVolumes are the volumes of backups, also of those that are being made, by
// name with their labels.
func (r *DockerRunner) backupVolumes(ctx context.Context) (map[string]map[string]string, error) {
	query, _ := json.Marshal(map[string][]string{"label": {managedLabel + "=true", "pogo.web.installation=" + r.opts.Installation, roleLabel + "=" + roleDataBackup}})
	var list struct {
		Volumes []struct {
			Name   string
			Labels map[string]string
		}
	}
	if err := r.request(ctx, "GET", "/volumes?filters="+url.QueryEscape(string(query)), nil, &list); err != nil {
		return nil, err
	}
	volumes := map[string]map[string]string{}
	for _, v := range list.Volumes {
		volumes[v.Name] = v.Labels
	}
	return volumes, nil
}

// ReadDataBackup streams a backup. It can be deleted meanwhile, and goes when it
// was read.
func (r *DockerRunner) ReadDataBackup(ctx context.Context, rec Record, id string) (io.ReadCloser, error) {
	if err := r.checkBackup(rec, id); err != nil {
		return nil, err
	}
	if _, err := r.findBackup(ctx, rec, id); err != nil {
		return nil, err
	}
	// Not deleted between being found and being read: Docker would make an empty
	// volume of its name.
	unlock, err := r.lockData(ctx, r.backupVolume(rec, id))
	if err != nil {
		return nil, err
	}
	saved, err := r.findBackup(ctx, rec, id)
	var reader string
	var drop func()
	if err == nil {
		reader, drop, err = r.openReader(ctx, saved.Volume, map[string]string{managedLabel: "true", "pogo.web.installation": r.opts.Installation, "pogo.web.owner": digestID(rec.Owner)})
	}
	unlock()
	if err != nil {
		return nil, err
	}
	return r.streamTree(ctx, storedBackup, reader, saved.Digest, func() {
		drop()
		r.removeDeletedBackup(saved.Volume)
	})
}

// removeDeletedBackup removes the volume of a backup that was deleted while it was
// read.
func (r *DockerRunner) removeDeletedBackup(volume string) {
	ctx, cancel := context.WithTimeout(context.Background(), volumeTimeout)
	defer cancel()
	unlock, err := r.lockData(ctx, volume)
	if err != nil {
		return
	}
	defer unlock()
	saved, err := r.loadBackup(r.backupState(volume + ".json"))
	if err != nil || !saved.Deleted {
		return
	}
	if err := r.dropBackup(ctx, saved); err != nil {
		log.Printf("web backup: volume %s could not be removed: %v", volume, err)
	}
}

// DeleteDataBackup forgets a backup and removes its volume. It is no error if
// there is none.
func (r *DockerRunner) DeleteDataBackup(ctx context.Context, rec Record, id string) error {
	if err := r.checkBackup(rec, id); err != nil {
		return err
	}
	// Not while it is put into the place of the data.
	unlockData, err := r.lockData(ctx, r.dataBase(rec))
	if err != nil {
		return err
	}
	defer unlockData()
	volume := r.backupVolume(rec, id)
	if err := r.endBackups(ctx, func(m *makingBackup) bool { return m.volume == volume }); err != nil {
		return err
	}
	unlock, err := r.lockData(ctx, volume)
	if err != nil {
		return err
	}
	defer unlock()
	saved, err := r.findBackup(ctx, rec, id)
	if isCode(err, CodeBackupNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	// From here on nothing finds it. Its volume can go in its own time.
	saved.Deleted = true
	if err := r.saveBackup(saved); err != nil {
		return err
	}
	if err := r.dropBackup(ctx, saved); err != nil && !statusIs(err, 409) {
		log.Printf("web backup: volume %s could not be removed: %v", saved.Volume, err)
	}
	return nil
}

// deleteBackups removes all that there is of a service's backups, whoever reads
// one, when its data is deleted. The caller has the lock of the data.
func (r *DockerRunner) deleteBackups(ctx context.Context, rec Record) error {
	base := r.dataBase(rec)
	if err := r.resume(ctx, r.backupState(base+".paused"), true); err != nil {
		return err
	}
	if err := os.Remove(r.backupState(base + ".restore")); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	r.notReplaced(base)
	volumes, err := r.backupVolumes(ctx)
	if err != nil {
		return err
	}
	// Also what is only in the records.
	saved, err := r.savedBackups(base + "-backup-")
	if err != nil {
		return err
	}
	labels := r.labels(rec, false)
	mine := map[string]bool{}
	for _, s := range saved {
		mine[s.Volume] = matchLabels(s.Labels, labels)
	}
	for volume, has := range volumes {
		if matchLabels(has, labels) {
			mine[volume] = true
		}
	}
	for volume, delete := range mine {
		if !delete {
			continue
		}
		if err := r.deleteBackupVolume(ctx, savedBackup{Labels: labels, Volume: volume}); err != nil {
			return err
		}
	}
	return nil
}

func (r *DockerRunner) deleteBackupVolume(ctx context.Context, saved savedBackup) error {
	unlock, err := r.lockData(ctx, saved.Volume)
	if err != nil {
		return err
	}
	defer unlock()
	// Streams of it end, also such as an earlier process had begun.
	query, _ := json.Marshal(map[string][]string{"volume": {saved.Volume}, "label": {managedLabel + "=true", "pogo.web.installation=" + r.opts.Installation, roleLabel + "=" + roleTreeRead}})
	var readers []struct {
		ID string `json:"Id"`
	}
	if err := r.request(ctx, "GET", "/containers/json?all=1&filters="+url.QueryEscape(string(query)), nil, &readers); err != nil {
		return err
	}
	for _, reader := range readers {
		if err := r.removeContainer(ctx, reader.ID); err != nil {
			return err
		}
	}
	err = r.dropBackup(ctx, saved)
	if statusIs(err, 409) {
		return Fail("STOP_UNCONFIRMED", "a backup of the service is still in use")
	}
	return err
}

// sweepBackups removes what is left of backups that did not become any, and makes
// the record again of one that has none.
func (r *DockerRunner) sweepBackups(ctx context.Context) error {
	helpers, err := r.dataHelpers(ctx, map[string]string{managedLabel: "true", "pogo.web.installation": r.opts.Installation})
	if err != nil {
		return err
	}
	var failures []error
	for _, name := range helpers {
		// Those of a backup have its lock, the others that of the data.
		lock := strings.TrimSuffix(strings.TrimSuffix(strings.TrimSuffix(name, "-data-help"), "-help"), "-load")
		if unlock, free := r.tryLockData(lock); free {
			failures = append(failures, r.removeDataHelper(ctx, name))
			unlock()
		}
	}
	volumes, err := r.backupVolumes(ctx)
	if err != nil {
		return errors.Join(append(failures, err)...)
	}
	for volume, labels := range volumes {
		failures = append(failures, r.sweepBackup(ctx, volume, labels))
	}
	saved, err := r.savedBackups("")
	failures = append(failures, err)
	for _, s := range saved {
		if volumes[s.Volume] == nil {
			failures = append(failures, r.sweepBackup(ctx, s.Volume, nil))
		}
	}
	return errors.Join(failures...)
}

func (r *DockerRunner) sweepBackup(ctx context.Context, volume string, labels map[string]string) error {
	unlock, free := r.tryLockData(volume)
	if !free {
		return nil
	}
	defer unlock()
	saved, err := r.loadBackup(r.backupState(volume + ".json"))
	if labels == nil {
		// There was no volume when they were listed. There may be one by now.
		labels = r.backupLabels(saved.Labels, saved.ID, saved.Generation)
		if gone := r.ownedResource(ctx, "/volumes/"+volume, labels); err != nil || !statusIs(gone, 404) {
			return nil
		}
		return os.Remove(r.backupState(volume + ".json"))
	}
	service := map[string]string{}
	for name, value := range labels {
		if name != roleLabel && name != backupLabel && name != backupGenerationLabel {
			service[name] = value
		}
	}
	switch {
	case err == nil && !saved.Deleted:
		return nil
	case err != nil && !errors.Is(err, os.ErrNotExist) && !errors.Is(err, errDamagedBackup):
		return err // it may be there
	case err != nil:
		found, whole, err := r.readBackup(ctx, volume, labels, service)
		if err != nil {
			return err
		}
		if whole {
			log.Printf("web backup: the record of %s is made again", volume)
			return r.saveBackup(found)
		}
	}
	err = r.dropBackup(ctx, savedBackup{Labels: service, Volume: volume})
	if statusIs(err, 409) {
		return nil // who uses it does not for ever
	}
	return err
}

// readBackup is the record of a backup, from its volume.
func (r *DockerRunner) readBackup(ctx context.Context, volume string, labels, service map[string]string) (saved savedBackup, whole bool, err error) {
	var made struct{ CreatedAt time.Time }
	if err := r.request(ctx, "GET", "/volumes/"+volume, nil, &made); err != nil {
		if statusIs(err, 404) {
			err = nil
		}
		return saved, false, err
	}
	id := labels[backupLabel]
	generation, numberErr := strconv.Atoi(labels[backupGenerationLabel])
	if numberErr != nil || !runnerID.MatchString(id) || !strings.HasSuffix(volume, "-backup-"+digestID(id)[:20]) {
		return saved, false, nil
	}
	reader, drop, err := r.openReader(ctx, volume, map[string]string{managedLabel: "true", "pogo.web.installation": r.opts.Installation, "pogo.web.owner": service["pogo.web.owner"]})
	if err != nil {
		return saved, false, err
	}
	defer drop()
	t, forget, err := r.readManifest(ctx, storedBackup, reader, "")
	if isCode(err, CodeBackupInvalid) || errors.Is(err, errNoManifest) {
		return saved, false, nil
	}
	if err != nil {
		return saved, false, err
	}
	defer forget()
	saved = savedBackup{Labels: service, Volume: volume, DataBackup: DataBackup{ID: id, Generation: generation, Files: len(t.files), Digest: t.digest(), CreatedAt: made.CreatedAt.UTC()}}
	for _, f := range t.files {
		saved.Bytes += f.size
	}
	return saved, true, nil
}
