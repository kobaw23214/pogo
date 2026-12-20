package webservice

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// What a runner keeps of builds, next to its launch records:
//
//	builds/<build ID>/build.json    the record
//	builds/<build ID>/step-N.log    the output of a step that is over
//	builds/<build ID>/reports.json  a test's reports
//	artifacts/<owner>-<digest>.json where a result is
//
// Records and their output go with age, results only when the host says so.
const (
	keepBuildsPerService = 50
	keepBuildBytes       = 1 << 30
	keepBuildAge         = 90 * 24 * time.Hour
	maxBuildFile         = 4 << 20

	sweepInterval = 10 * time.Minute
)

func (r *DockerRunner) buildDir(id string) string {
	return filepath.Join(r.opts.StateDir, "builds", id)
}
func (r *DockerRunner) buildLogPath(id string, step int) string {
	return filepath.Join(r.buildDir(id), "step-"+strconv.Itoa(step)+".log")
}

// writePrivate replaces a file of the state directory as a whole. Once it has,
// the host may be told of what the file says.
func writePrivate(file string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(file), ".new-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if closed := f.Close(); err == nil {
		err = closed
	}
	if err == nil {
		err = os.Rename(f.Name(), file)
	}
	if err != nil {
		return err
	}
	if dir, err := os.Open(filepath.Dir(file)); err == nil {
		_ = dir.Sync() // as lasting as this file system makes it
		dir.Close()
	}
	return nil
}

// saveBuild writes the record as it is now. Callers hold the lock, or are the
// only ones that know the job.
func (r *DockerRunner) saveBuild(job *buildJob) error {
	job.Build.UpdatedAt = time.Now().UTC()
	saved := job.savedBuild
	saved.Build = job.view()
	data, err := json.Marshal(saved)
	if err != nil {
		return err
	}
	return writePrivate(filepath.Join(r.buildDir(job.Request.BuildID), "build.json"), data)
}

func (r *DockerRunner) saveBuildOrLog(job *buildJob) {
	if err := r.saveBuild(job); err != nil {
		log.Printf("web build %s: its record could not be written: %v", job.Request.BuildID, err)
	}
}

// loadBuilds reads what an earlier process left. What was running then has
// ended with it, though its containers may not have: the first sweep sees to
// them.
func (r *DockerRunner) loadBuilds() error {
	entries, err := os.ReadDir(filepath.Join(r.opts.StateDir, "builds"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	interrupted := map[string]BuildRequest{}
	known := map[string]bool{} // results, by the files of their records
	for _, entry := range entries {
		id := entry.Name()
		if !entry.IsDir() || !runnerID.MatchString(id) {
			continue
		}
		file, err := os.Open(filepath.Join(r.buildDir(id), "build.json"))
		if err != nil {
			log.Printf("web build %s: its record cannot be read: %v", id, err)
			continue
		}
		job := &buildJob{over: make(chan struct{})}
		err = json.NewDecoder(io.LimitReader(file, maxBuildFile)).Decode(&job.savedBuild)
		file.Close()
		if err != nil || job.Request.BuildID != id || len(job.Build.Steps) != len(job.Request.Steps) {
			log.Printf("web build %s: its record is not valid: %v", id, err)
			continue
		}
		if job.Build.State == BuildRunning {
			now := time.Now().UTC()
			for i := range job.Build.Steps {
				if step := &job.Build.Steps[i]; step.State == BuildRunning {
					step.State, step.FinishedAt = BuildFailed, now
				}
			}
			job.Build.State, job.Build.Error = BuildFailed, buildInterrupted()
			r.saveBuildOrLog(job)
			interrupted[id] = job.Request
		}
		if buildOver(job.Build.State) {
			close(job.over)
		}
		if job.Build.Artifact != nil {
			known[filepath.Base(r.artifactPath(job.Request.Owner, job.Build.Artifact.Digest))] = true
		}
		r.builds.jobs[id] = job
	}
	r.dropUnknownResults(interrupted, known)
	r.builds.held = len(interrupted) > 0
	return nil
}

// dropUnknownResults forgets results of builds that did not come to say that
// they had one: nobody could ever ask for them, or delete them.
func (r *DockerRunner) dropUnknownResults(interrupted map[string]BuildRequest, known map[string]bool) {
	if len(interrupted) == 0 {
		return
	}
	saved, err := r.savedArtifacts()
	if err != nil {
		log.Printf("web build: results cannot be listed: %v", err)
		return
	}
	for file, artifact := range saved {
		if req, ok := interrupted[artifact.BuildID]; ok && !known[file] {
			r.dropArtifact(req, artifact.Digest)
		}
	}
}

func buildInterrupted() *Error {
	return &Error{Code: CodeBuildFailed, Message: "the runner was restarted while the build was running; it has to be built again", Retryable: true, Details: map[string]any{"reason": "runner-restarted"}}
}

func sourceMissing(message string) *Error {
	return &Error{Code: CodeBuildFailed, Message: message, Retryable: true, Details: map[string]any{"reason": "source-missing"}}
}

func (r *DockerRunner) storeBuildLog(id string, step int, l *buildLog) (int64, error) {
	data, total := l.kept()
	return total, writePrivate(r.buildLogPath(id, step), data)
}

// linkBuildLogs gives a build that reuses a result the output it came with.
func (r *DockerRunner) linkBuildLogs(from, to string, steps int) {
	if err := os.MkdirAll(r.buildDir(to), 0700); err != nil {
		return
	}
	for step := range steps {
		_ = os.Link(r.buildLogPath(from, step), r.buildLogPath(to, step))
	}
}

func (r *DockerRunner) saveReports(id string, reports []ReportFile) error {
	data, err := json.Marshal(reports)
	if err != nil {
		return err
	}
	return writePrivate(filepath.Join(r.buildDir(id), "reports.json"), data)
}

func (r *DockerRunner) loadReports(id string) ([]ReportFile, error) {
	data, err := os.ReadFile(filepath.Join(r.buildDir(id), "reports.json"))
	if errors.Is(err, os.ErrNotExist) {
		return []ReportFile{}, nil
	}
	reports := []ReportFile{}
	if err == nil {
		err = json.Unmarshal(data, &reports)
	}
	return reports, err
}

// savedArtifact says where a result is. Its volume carries the labels of the
// build that made it.
type savedArtifact struct {
	Owner     string    `json:"owner"` // a digest
	Account   string    `json:"account"`
	Digest    string    `json:"digest"`
	Volume    string    `json:"volume"`
	BuildID   string    `json:"build_id"`
	Bytes     int64     `json:"bytes"`
	Files     int       `json:"files"`
	CreatedAt time.Time `json:"created_at"`
}

func (r *DockerRunner) artifactPath(owner, digest string) string {
	return filepath.Join(r.opts.StateDir, "artifacts", digestID(owner)[:32]+"-"+digest+".json")
}

func (r *DockerRunner) loadArtifact(owner, digest string) (savedArtifact, error) {
	var saved savedArtifact
	if owner == "" || !sourceDigestForm.MatchString(digest) {
		return saved, Fail(CodeArtifactInvalid, "a build result is named by its owner and SHA-256")
	}
	data, err := os.ReadFile(r.artifactPath(owner, digest))
	if errors.Is(err, os.ErrNotExist) {
		return saved, Fail(CodeArtifactInvalid, "there is no such build result; build it again")
	}
	if err != nil {
		return saved, err
	}
	if json.Unmarshal(data, &saved) != nil || saved.Owner != digestID(owner) || saved.Digest != digest || !runnerID.MatchString(saved.Volume) {
		return saved, Fail(CodeArtifactInvalid, "the record of the build result is damaged; build it again")
	}
	return saved, nil
}

// findArtifact returns a result whose volume is there and is this runner's.
func (r *DockerRunner) findArtifact(ctx context.Context, owner, digest string) (savedArtifact, error) {
	saved, err := r.loadArtifact(owner, digest)
	if err != nil {
		return saved, err
	}
	err = r.ownedResource(ctx, "/volumes/"+saved.Volume, r.artifactLabels(owner))
	if statusIs(err, 404) {
		err = Fail(CodeArtifactInvalid, "the volume of the build result is gone; build it again")
	}
	return saved, err
}

func (r *DockerRunner) artifactLabels(owner string) map[string]string {
	return map[string]string{managedLabel: "true", "pogo.web.installation": r.opts.Installation, "pogo.web.owner": digestID(owner), roleLabel: roleBuildResult}
}

// keepArtifact records a result. Content that the owner has already is not
// kept twice: the volume it is in stays, and the new one is not needed.
func (r *DockerRunner) keepArtifact(ctx context.Context, req BuildRequest, info ArtifactInfo, volume string) (kept bool, err error) {
	r.builds.results.Lock()
	defer r.builds.results.Unlock()
	if _, err := r.findArtifact(ctx, req.Owner, info.Digest); err == nil {
		return false, nil
	}
	data, err := json.Marshal(savedArtifact{Owner: digestID(req.Owner), Account: req.Owner, Digest: info.Digest, Volume: volume, BuildID: req.BuildID, Bytes: info.Bytes, Files: info.Files, CreatedAt: time.Now().UTC()})
	if err != nil {
		return false, err
	}
	return true, writePrivate(r.artifactPath(req.Owner, info.Digest), data)
}

// dropArtifact forgets a result that this build made, and that nobody but the
// build knows.
func (r *DockerRunner) dropArtifact(req BuildRequest, digest string) {
	r.builds.results.Lock()
	defer r.builds.results.Unlock()
	if saved, err := r.loadArtifact(req.Owner, digest); err == nil && saved.BuildID == req.BuildID {
		if err := os.Remove(r.artifactPath(req.Owner, digest)); err != nil {
			log.Printf("web build %s: the record of its result could not be removed: %v", req.BuildID, err)
		}
	}
}

const maxArtifactPage = 1000

// ListArtifacts is every result that a start would find.
func (r *DockerRunner) ListArtifacts(ctx context.Context, owner, cursor string, limit int) ([]StoredArtifact, string, error) {
	if limit < 0 || limit > maxArtifactPage {
		return nil, "", Fail("INVALID_ARGUMENT", fmt.Sprintf("a page has at most %d results", maxArtifactPage))
	}
	after, err := parseArtifactCursor(cursor)
	if err != nil {
		return nil, "", err
	}
	saved, err := r.savedArtifacts()
	if errors.Is(err, errDamagedArtifact) {
		// One that is damaged cannot be started from. It hides no other.
		r.logOnce("damaged artifact", "web build: %v", err)
	} else if err != nil {
		// What is missing from the list is taken for gone.
		return nil, "", err
	}
	volumes, err := r.resultVolumes(ctx)
	if err != nil {
		return nil, "", err
	}
	stored := []StoredArtifact{}
	for file, a := range saved {
		if owner != "" && a.Account != owner || file != filepath.Base(r.artifactPath(a.Account, a.Digest)) || !matchLabels(volumes[a.Volume], r.artifactLabels(a.Account)) {
			continue
		}
		if item := (StoredArtifact{Owner: a.Account, Digest: a.Digest, Bytes: a.Bytes, Files: a.Files, CreatedAt: a.CreatedAt}); compareArtifacts(item, after) > 0 {
			stored = append(stored, item)
		}
	}
	slices.SortFunc(stored, compareArtifacts)
	if limit == 0 {
		limit = maxArtifactPage
	}
	if len(stored) <= limit {
		return stored, "", nil
	}
	return stored[:limit], artifactCursor(stored[limit-1]), nil
}

func compareArtifacts(a, b StoredArtifact) int {
	return cmp.Or(strings.Compare(a.Owner, b.Owner), strings.Compare(a.Digest, b.Digest))
}

// artifactCursor names the last result of a page. The next one begins after it,
// whatever was stored or deleted meanwhile.
func artifactCursor(last StoredArtifact) string {
	return base64.RawURLEncoding.EncodeToString([]byte(last.Digest + last.Owner))
}

func parseArtifactCursor(cursor string) (last StoredArtifact, err error) {
	if cursor == "" {
		return last, nil
	}
	data, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil || len(data) <= sha256.Size*2 || !sourceDigestForm.Match(data[:sha256.Size*2]) {
		return last, Fail("INVALID_ARGUMENT", "the cursor is not one of this list")
	}
	return StoredArtifact{Owner: string(data[sha256.Size*2:]), Digest: string(data[:sha256.Size*2])}, nil
}

// resultVolumes are the volumes of results, also of those still being collected,
// by name with their labels.
func (r *DockerRunner) resultVolumes(ctx context.Context) (map[string]map[string]string, error) {
	query, _ := json.Marshal(map[string][]string{"label": {managedLabel + "=true", "pogo.web.installation=" + r.opts.Installation, roleLabel + "=" + roleBuildResult}})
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

// DeleteArtifact forgets a result and removes its volume. Generations that were
// started from it have their own copy. It is no error if there is none.
func (r *DockerRunner) DeleteArtifact(ctx context.Context, owner, digest string) error {
	if owner == "" || !sourceDigestForm.MatchString(digest) {
		return Fail("INVALID_ARGUMENT", "a build result is named by its owner and SHA-256")
	}
	// Not while a start copies it. From then on nothing finds it, and its volume
	// can go in its own time. One that cannot be removed now, or whose record
	// was damaged, is removed by the next sweep.
	r.builds.results.Lock()
	saved, loadErr := r.loadArtifact(owner, digest)
	err := os.Remove(r.artifactPath(owner, digest))
	r.builds.results.Unlock()
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if loadErr == nil && r.ownedResource(ctx, "/volumes/"+saved.Volume, r.artifactLabels(owner)) == nil {
		r.removeVolume(ctx, saved.Volume)
	}
	return nil
}

// ReconcileBuilds is the runner's regular look after its builds. After a start
// it first removes what an earlier process left, then starts what waits.
func (r *DockerRunner) ReconcileBuilds(ctx context.Context) error {
	b := &r.builds
	if !b.sweepMu.TryLock() {
		return nil
	}
	defer b.sweepMu.Unlock()
	b.mu.Lock()
	for _, job := range b.jobs {
		if job.Build.State == BuildWaitingSource && !job.uploading && time.Since(job.Build.CreatedAt) > sourceExpires {
			r.endLocked(job, BuildFailed, sourceMissing("the source of the build never came"))
		}
	}
	b.mu.Unlock()
	if time.Since(b.swept) < sweepInterval {
		return nil
	}
	if err := r.sweepBuilds(ctx); err != nil {
		return err
	}
	r.pruneBuilds()
	if err := r.sweepCaches(ctx); err != nil {
		return err
	}
	b.swept = time.Now()
	b.mu.Lock()
	defer b.mu.Unlock()
	b.held = false
	r.scheduleLocked()
	return nil
}

// sweepBuilds removes containers, networks and volumes of builds that are over,
// and results that no record names.
func (r *DockerRunner) sweepBuilds(ctx context.Context) error {
	query, _ := json.Marshal(map[string][]string{"label": {managedLabel + "=true", "pogo.web.installation=" + r.opts.Installation, buildLabel}})
	filter := url.QueryEscape(string(query))
	var containers []struct {
		Names  []string
		Labels map[string]string
	}
	var volumes struct {
		Volumes []struct {
			Name   string
			Labels map[string]string
		}
	}
	// What is live is asked after the list was made: a build that begins
	// meanwhile is not on it.
	if err := r.request(ctx, "GET", "/containers/json?all=1&filters="+filter, nil, &containers); err != nil {
		return err
	}
	if err := r.request(ctx, "GET", "/volumes?filters="+filter, nil, &volumes); err != nil {
		return err
	}
	live := func(id string) bool {
		r.builds.mu.Lock()
		defer r.builds.mu.Unlock()
		job := r.builds.jobs[id]
		return job != nil && !buildOver(job.Build.State)
	}
	var over []string
	for _, c := range containers {
		id := c.Labels[buildLabel]
		if len(c.Names) == 0 || !strings.HasPrefix(c.Labels[roleLabel], roleBuild) || live(id) {
			continue
		}
		name := strings.TrimPrefix(c.Names[0], "/")
		if c.Labels[roleLabel] == roleBuildStep {
			r.rescueLog(ctx, id, name)
		}
		over = append(over, name)
	}
	for _, name := range over {
		if err := r.removeContainer(ctx, name); err != nil {
			return err
		}
	}
	if err := r.sweepReaders(ctx); err != nil {
		return err
	}
	if err := r.sweepBuildNetworks(ctx, live); err != nil {
		return err
	}
	var candidates []string
	for _, v := range volumes.Volumes {
		if strings.HasPrefix(v.Labels[roleLabel], roleBuild) && !live(v.Labels[buildLabel]) {
			candidates = append(candidates, v.Name)
		}
	}
	// Asked last: the result of a build that is over has its record by then.
	kept, err := r.keptVolumes()
	if err != nil {
		// Better to keep everything than to guess.
		r.logOnce("artifacts", "web build: results cannot be listed, so no volume is removed: %v", err)
		return nil
	}
	for _, name := range candidates {
		if !kept[name] {
			r.removeVolume(ctx, name)
		}
	}
	return nil
}

// sweepCaches removes the caches of services of which no build is remembered.
func (r *DockerRunner) sweepCaches(ctx context.Context) error {
	query, _ := json.Marshal(map[string][]string{"label": {managedLabel + "=true", "pogo.web.installation=" + r.opts.Installation, roleLabel + "=" + roleBuildCache}})
	var volumes struct{ Volumes []struct{ Name string } }
	if err := r.request(ctx, "GET", "/volumes?filters="+url.QueryEscape(string(query)), nil, &volumes); err != nil {
		return err
	}
	for _, v := range volumes.Volumes {
		r.sweepCache(ctx, v.Name)
	}
	return nil
}

func (r *DockerRunner) sweepCache(ctx context.Context, name string) {
	b := &r.builds
	b.mu.Lock()
	wanted := b.busy[name]
	for _, job := range b.jobs {
		wanted = wanted || r.cacheVolume(job.Request) == name
	}
	if !wanted {
		b.busy[name] = true // a build of the service that comes now waits
	}
	b.mu.Unlock()
	if wanted {
		return
	}
	r.removeVolume(ctx, name)
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.busy, name)
	r.scheduleLocked()
}

var errDamagedArtifact = errors.New("the record of a build result is damaged")

// savedArtifacts are the records of results, by file. With errDamagedArtifact
// they are all there are but the damaged ones, with any other error there may be
// more.
func (r *DockerRunner) savedArtifacts() (map[string]savedArtifact, error) {
	all := map[string]savedArtifact{}
	entries, unread := os.ReadDir(filepath.Join(r.opts.StateDir, "artifacts"))
	if errors.Is(unread, os.ErrNotExist) {
		unread = nil
	}
	var damaged error
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(r.opts.StateDir, "artifacts", entry.Name()))
		if errors.Is(err, os.ErrNotExist) {
			continue // deleted since
		}
		if err != nil {
			unread = err
			continue
		}
		var saved savedArtifact
		if err := json.Unmarshal(data, &saved); err != nil {
			damaged = fmt.Errorf("%w: %s: %v", errDamagedArtifact, entry.Name(), err)
			continue
		}
		all[entry.Name()] = saved
	}
	if unread != nil {
		return all, unread
	}
	return all, damaged
}

func (r *DockerRunner) keptVolumes() (map[string]bool, error) {
	saved, err := r.savedArtifacts()
	kept := map[string]bool{}
	for _, artifact := range saved {
		kept[artifact.Volume] = true
	}
	return kept, err
}

// rescueLog keeps what a step had written when the runner went away.
func (r *DockerRunner) rescueLog(ctx context.Context, id, container string) {
	at := strings.LastIndex(container, "-s")
	if at < 0 {
		return
	}
	step, err := strconv.Atoi(container[at+2:])
	r.builds.mu.Lock()
	job := r.builds.jobs[id]
	r.builds.mu.Unlock()
	if err != nil || job == nil || step < 0 || step >= len(job.Request.Steps) {
		return
	}
	if _, err := os.Lstat(r.buildLogPath(id, step)); err == nil {
		return
	}
	res, err := r.raw(ctx, "GET", "/containers/"+container+"/logs?stdout=1&stderr=1", nil, "")
	if err != nil {
		return
	}
	defer res.Body.Close()
	output := &buildLog{}
	_ = copyDockerLog(output, res.Body)
	output.note("the runner was restarted; the build ends here")
	if total, err := r.storeBuildLog(id, step, output); err == nil {
		r.builds.mu.Lock()
		job.Build.Steps[step].LogBytes = total
		r.saveBuildOrLog(job)
		r.builds.mu.Unlock()
	}
}

// pruneBuilds forgets builds that have been over for long, the oldest first:
// each service's beyond a number, and all beyond a size.
func (r *DockerRunner) pruneBuilds() {
	b := &r.builds
	b.mu.Lock()
	defer b.mu.Unlock()
	type old struct {
		id, service string
		at          time.Time
		size        int64
	}
	var over []old
	var total int64
	for id, job := range b.jobs {
		if !buildOver(job.Build.State) {
			continue
		}
		size := treeSize(r.buildDir(id))
		total += size
		over = append(over, old{id, r.cacheVolume(job.Request), job.Build.UpdatedAt, size})
	}
	slices.SortFunc(over, func(x, y old) int { return cmp.Or(y.at.Compare(x.at), strings.Compare(x.id, y.id)) }) // newest first
	count := map[string]int{}
	keep := make([]bool, len(over))
	for i, o := range over {
		count[o.service]++
		keep[i] = count[o.service] <= keepBuildsPerService && time.Since(o.at) < keepBuildAge
	}
	for i := len(over) - 1; i >= 0; i-- {
		if keep[i] && total <= keepBuildBytes {
			continue
		}
		total -= over[i].size
		if err := os.RemoveAll(r.buildDir(over[i].id)); err != nil {
			log.Printf("web build %s: its record could not be removed: %v", over[i].id, err)
			continue
		}
		delete(b.jobs, over[i].id)
	}
}

func treeSize(dir string) int64 {
	var total int64
	_ = filepath.WalkDir(dir, func(_ string, entry fs.DirEntry, err error) error {
		if err == nil && entry.Type().IsRegular() {
			if info, err := entry.Info(); err == nil {
				total += info.Size()
			}
		}
		return nil
	})
	return total
}

// deleteBuilds removes what builds leave for a service that is deleted: its
// cache, and the records of its builds. Their results are the host's to delete.
func (r *DockerRunner) deleteBuilds(ctx context.Context, rec Record) error {
	req := BuildRequest{Owner: rec.Owner, Scope: rec.Session, ServiceID: rec.ServiceID}
	b := &r.builds
	b.mu.Lock()
	var mine []*buildJob
	for _, job := range b.jobs {
		if job.Request.Owner == req.Owner && job.Request.Scope == req.Scope && job.Request.ServiceID == req.ServiceID {
			mine = append(mine, job)
		}
	}
	b.mu.Unlock()
	// A website that has nothing to do with builds is deleted as it always was.
	if len(mine) == 0 && !serviceRecord(rec) {
		return nil
	}
	for _, job := range mine {
		if _, err := r.CancelBuild(ctx, job.Request.BuildID); err != nil {
			var typed *Error
			if !errors.As(err, &typed) || typed.Code != CodeBuildNotFound {
				return err
			}
		}
		select {
		case <-job.over:
		default:
			return Fail("STOP_UNCONFIRMED", "a build of the service is still running")
		}
	}
	b.mu.Lock()
	for _, job := range mine {
		if err := os.RemoveAll(r.buildDir(job.Request.BuildID)); err != nil {
			b.mu.Unlock()
			return err
		}
		delete(b.jobs, job.Request.BuildID)
	}
	b.mu.Unlock()
	err := r.deleteVolume(ctx, r.cacheVolume(req), r.cacheLabels(req))
	if statusIs(err, 409) {
		return Fail("STOP_UNCONFIRMED", "the cache of the service's builds is still in use")
	}
	return err
}

func (r *DockerRunner) ClearWorkspacePreviewCache(ctx context.Context, owner, id string) error {
	if owner == "" || !previewIDForm.MatchString(id) {
		return Fail("INVALID_ARGUMENT", "invalid workspace preview cache")
	}
	return r.deleteBuilds(ctx, Record{Owner: owner, Unit: id, Session: unitSessionPrefix + id, ServiceID: id})
}
