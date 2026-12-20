package webunit

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strconv"
	"time"

	"github.com/yosukeno/pogo/webservice"
)

// View is a unit as its owner sees it.
type View struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	Agent          string `json:"agent"`
	SlotName       string `json:"slot_name"`
	Origin         string `json:"origin"`
	Profile        string `json:"profile"`
	ProfileVersion string `json:"profile_version"`
	Builds         bool   `json:"builds"`
	ServiceID      string `json:"service_id"`
	// State is the service's, as webservice has it; "stopped" for one that was
	// never started, "deleting" for one that is going.
	State   string `json:"state"`
	Phase   string `json:"phase,omitempty"`
	Running bool   `json:"running"`
	// Busy is set while something is under way, also for a service that goes on
	// running meanwhile: a version is being built or put into use, or the
	// service is being started, stopped or deleted.
	Busy           bool `json:"busy"`
	Generation     int  `json:"generation"`
	CurrentVersion int  `json:"current_version"`
	// PreviousVersion is the one that was in use before, to go back to.
	PreviousVersion int `json:"previous_version,omitempty"`
	LatestVersion   int `json:"latest_version"`
	// What the three are called (label.go), and what the next version stored
	// is called unless it is called otherwise.
	CurrentVersionLabel  string `json:"current_version_label,omitempty"`
	PreviousVersionLabel string `json:"previous_version_label,omitempty"`
	LatestVersionLabel   string `json:"latest_version_label,omitempty"`
	NextVersionLabel     string `json:"next_version_label"`
	// PendingRequests is how many requests wait for the owner to decide on:
	// versions, and what was asked for while nobody could be asked (asked.go).
	PendingRequests int `json:"pending_requests"`
	// StaleRequests is how many of what was asked for are of no use any more
	// and were not seen by the owner yet: shown until they are.
	StaleRequests int `json:"stale_requests,omitempty"`
	// LastError is what is wrong with the service now. Failure is why the last
	// order did not do what it was to; it is also the LastError of a service
	// that does not run.
	LastError  *webservice.Error `json:"last_error,omitempty"`
	Failure    *webservice.Error `json:"failure,omitempty"`
	Activation *ActivationView   `json:"activation,omitempty"`
	Health     json.RawMessage   `json:"last_health_check,omitempty"`
	ExpiresAt  *time.Time        `json:"expires_at,omitempty"`
	StartedAt  *time.Time        `json:"started_at,omitempty"`
	Warning    *webservice.Error `json:"storage_warning,omitempty"`
	// Lately and Preview are what the list says on a row's second line besides
	// how it runs (view_lately.go).
	Lately    *Lately      `json:"lately,omitempty"`
	Preview   *PreviewMark `json:"preview,omitempty"`
	CreatedAt time.Time    `json:"created_at"`
	CreatedBy string       `json:"created_by,omitempty"`
	UpdatedAt time.Time    `json:"updated_at"`
}

// ActivationView is a version that is being put into use.
type ActivationView struct {
	Version      int    `json:"version"`
	VersionLabel string `json:"version_label"`
	// State is "building" until there is a result to start, "activating" while
	// that is started, and "restoring" while the version that last worked is
	// started again instead.
	State string    `json:"state"`
	At    time.Time `json:"at"`
	// Build is the run that does it, with what it has done so far.
	Build *webservice.BuildRun `json:"build,omitempty"`
}

// A lease that ends this far off is one that does not end.
const endless = 50 * 365 * 24 * time.Hour

func (h *Host) view(ctx context.Context, u Unit) (View, error) {
	v := View{
		ID: u.ID, Name: u.Name, Agent: u.Agent, SlotName: u.Slot, Origin: u.Origin, ServiceID: u.Service, State: "stopped",
		CurrentVersion: u.Current, PreviousVersion: u.Previous, LatestVersion: u.Last, CreatedAt: u.CreatedAt, CreatedBy: u.CreatedBy, UpdatedAt: u.UpdatedAt,
	}
	labels, err := h.labels(ctx, u.ID)
	if err != nil {
		return v, err
	}
	v.CurrentVersionLabel, v.PreviousVersionLabel, v.LatestVersionLabel, v.NextVersionLabel = labels.Of(u.Current), labels.Of(u.Previous), labels.Of(u.Last), labels.Next(h.now())
	m, err := h.currentManifest(ctx, u)
	if err != nil {
		return v, err
	}
	v.Profile, v.ProfileVersion, v.Builds = m.Profile, m.Version, len(m.Build) > 0
	if a := u.Activation; a != nil {
		v.Activation = &ActivationView{Version: a.Version, VersionLabel: labels.Of(a.Version), State: "activating", At: a.At, Build: h.run(u, a.Operation)}
		if run := v.Activation.Build; run != nil {
			switch {
			case run.Rollback != nil:
				v.Activation.State = "restoring"
			case run.State != webservice.RunActivating && !run.Over() && readsSource(*run):
				v.Activation.State = "building"
			}
		}
	}
	st, err := h.status(ctx, u)
	if err != nil {
		return v, err
	}
	if v.PendingRequests, err = h.pendingRequests(ctx, u.ID); err != nil {
		return v, err
	}
	asks, stale, err := h.askCounts(ctx, u.ID)
	if err != nil {
		return v, err
	}
	v.PendingRequests += asks
	v.StaleRequests = stale
	if st != nil {
		v.State, v.Phase, v.Generation, v.Running = st.State, st.Phase, st.Generation, st.running()
		v.LastError, v.Warning = st.LastError, st.StorageWarning
		if st.LastHealth != nil {
			v.Health, _ = json.Marshal(st.LastHealth)
		}
		if v.Profile == "" {
			v.Profile, v.ProfileVersion = st.Spec.Profile, st.Spec.Version
		}
		if expires := st.LeaseExpiresAt; !expires.IsZero() && expires.Sub(h.now()) < endless {
			v.ExpiresAt = &expires
		}
		if at, err := h.startedAt(ctx, u.ID, st.Generation); err == nil && !at.IsZero() && st.running() {
			v.StartedAt = &at
		}
	}
	if v.Failure = u.Failure; u.Failure != nil && !st.running() {
		v.LastError = u.Failure
	}
	v.Busy = u.State != UnitActive || u.Activation != nil || st.busy()
	if u.State == UnitDeleting {
		v.State, v.Phase = "deleting", ""
		return v, nil
	}
	if v.Lately, err = h.lately(ctx, u, st); err != nil {
		return v, err
	}
	if l := v.Lately; l != nil {
		l.VersionLabel, l.RestoredLabel = labels.Of(l.Version), labels.Of(l.Restored)
	}
	if v.Preview, err = h.previewMark(ctx, u); err != nil {
		return v, err
	}
	return v, nil
}

// View reads one unit.
func (h *Host) View(ctx context.Context, owner, id string) (View, error) {
	u, err := h.unit(ctx, owner, id)
	if err != nil {
		return View{}, err
	}
	return h.view(ctx, u)
}

// ViewOf is View for a unit that was just changed.
func (h *Host) ViewOf(ctx context.Context, u Unit) (View, error) {
	fresh, err := h.unit(ctx, u.Owner, u.ID)
	if err != nil {
		return View{}, err
	}
	return h.view(ctx, fresh)
}

// Units lists an account's units, or with an Agent those on it.
func (h *Host) Units(ctx context.Context, owner string, agent *string) ([]View, error) {
	units, err := h.units(ctx, owner, agent)
	if err != nil {
		return nil, err
	}
	views := make([]View, 0, len(units))
	for _, u := range units {
		v, err := h.view(ctx, u)
		if err != nil {
			return nil, err
		}
		views = append(views, v)
	}
	return views, nil
}

// Quota is how many services an account has and may have.
type Quota struct {
	Current int `json:"current"`
	Limit   int `json:"limit"`
}

// Quota counts an account's services.
func (h *Host) Quota(ctx context.Context, owner string) (Quota, error) {
	n, err := h.Count(ctx, owner)
	return Quota{Current: n, Limit: h.limit()}, err
}

func (h *Host) limit() int { return h.services.Settings().Limits.MaxServicesPerUser }

// PlatformView says what an ordinary account needs to know of the platform:
// whether services can be started at all, and which kinds there are.
type PlatformView struct {
	Ready    bool           `json:"ready"`
	Reason   string         `json:"reason,omitempty"`
	Profiles []ProfileView  `json:"profiles"`
	Limits   map[string]any `json:"limits"`
}

// ProfileView is a kind of service that can be made here.
type ProfileView struct {
	Profile string `json:"profile"`
	Version string `json:"version"`
	Build   bool   `json:"build"`
}

// Platform describes what can be run.
func (h *Host) Platform() PlatformView {
	view := h.services.Capabilities()
	out := PlatformView{Ready: view.Negotiated, Profiles: []ProfileView{}, Limits: map[string]any{
		"package_bytes": h.limits.PackageBytes, "unpacked_bytes": h.limits.UnpackedBytes, "files": h.limits.Files, "edit_bytes": MaxEditBytes,
	}}
	if !out.Ready {
		out.Reason = "FEATURE_UNAVAILABLE"
	}
	for _, row := range view.Profiles {
		if row.Run {
			out.Profiles = append(out.Profiles, ProfileView{Profile: row.Profile, Version: row.Version, Build: row.Build && view.Has(webservice.FeatureBuild)})
		}
	}
	return out
}

// Create makes a service from a skeleton.
func (h *Host) Create(ctx context.Context, owner string, order New) (Unit, error) {
	u, err := h.Store.Create(ctx, owner, order, h.services.Capabilities(), h.limit())
	if err == nil {
		h.changed(u)
	}
	return u, err
}

// Check looks at an uploaded package.
func (h *Host) Check(ctx context.Context, owner string, upload Upload) (*Import, error) {
	return h.Store.Check(ctx, owner, upload, h.services.Capabilities())
}

// Runnable is why a manifest cannot be started here now, nil if it can.
func (h *Host) Runnable(m Manifest) *webservice.Error {
	if err := runnable(m, h.services.Capabilities()); err != nil {
		return asError(err)
	}
	return nil
}

// VersionRunnable is why a version cannot be started here now, nil if it can.
func (h *Host) VersionRunnable(ctx context.Context, u Unit, v Version) *webservice.Error {
	st, err := h.status(ctx, u)
	if err == nil {
		err = h.startable(v, st)
	}
	if err != nil {
		return asError(err)
	}
	return nil
}

// Confirmed is what came of a confirmed import. StartError is why it was not
// started, with the import stored all the same.
type Confirmed struct {
	Imported
	StartError *webservice.Error
}

// Confirm stores an import and, when that is asked for, puts it into use.
func (h *Host) Confirm(ctx context.Context, owner string, order Confirmation, start bool) (Confirmed, error) {
	imported, err := h.Store.Confirm(ctx, owner, order, h.limit())
	if err != nil {
		return Confirmed{}, err
	}
	out := Confirmed{Imported: imported}
	h.changed(imported.Unit)
	h.lookAt(imported.Unit.ID)
	if !start {
		return out, nil
	}
	number := imported.Version
	if number == 0 {
		number = imported.Unit.Last
	}
	u, err := h.Activate(ctx, owner, imported.Unit.ID, number, order.By)
	if err != nil {
		out.StartError = asError(err)
		return out, nil
	}
	out.Unit = u
	return out, nil
}

// Edit stores a changed version.
func (h *Host) Edit(ctx context.Context, owner, id string, e Edit) (Version, error) {
	v, err := h.Store.Edit(ctx, owner, id, e)
	if err == nil {
		if u, err := h.byID(ctx, id); err == nil {
			h.changed(u)
			h.lookAt(id)
		}
	}
	return v, err
}

// Copy stores an earlier version again as the newest one, and answers with the
// unit as it is then.
func (h *Host) Copy(ctx context.Context, owner, id string, number int, c Copy) (Unit, Version, error) {
	v, err := h.Store.Copy(ctx, owner, id, number, c)
	if err != nil {
		return Unit{}, v, err
	}
	u, err := h.unit(ctx, owner, id)
	if err == nil {
		h.changed(u)
		h.lookAt(id)
	}
	return u, v, err
}

// Versions lists a unit's versions that are whole, newest first: what has its
// files. What counts the versions a unit was given, or reads how they went,
// reads History, of which most are only a record (records.go).
func (h *Host) Versions(ctx context.Context, owner, id string) (Unit, []Version, error) {
	u, err := h.unit(ctx, owner, id)
	if err != nil {
		return Unit{}, nil, err
	}
	versions, err := h.versions(ctx, u.ID)
	return u, versions, err
}

// History lists every version a unit was given, newest first: whole, a
// record, or only what it was called (records.go).
func (h *Host) History(ctx context.Context, owner, id string) (Unit, []Entry, error) {
	u, err := h.unit(ctx, owner, id)
	if err != nil {
		return Unit{}, nil, err
	}
	history, err := h.history(ctx, u)
	return u, history, err
}

// VersionDetail is one version with what it changed, and what is kept of the
// version it is compared with (Compared): KeepsFiles, KeepsRecord, KeepsName,
// or "" where it is compared with none. Where that is not whole, every file
// counts as added.
type VersionDetail struct {
	Version
	Changes  []Change
	Compared string
}

// VersionDetail reads one version that is whole.
func (h *Host) VersionDetail(ctx context.Context, owner, id string, number int) (Unit, VersionDetail, error) {
	u, err := h.unit(ctx, owner, id)
	if err != nil {
		return Unit{}, VersionDetail{}, err
	}
	v, err := h.whole(ctx, u, number)
	if err != nil {
		return Unit{}, VersionDetail{}, err
	}
	detail := VersionDetail{Version: v, Changes: []Change{}}
	base := v.Base
	if base == 0 {
		base = v.Number - 1
	}
	if base > 0 {
		e, err := h.entry(ctx, u, base)
		if err != nil && codeOf(err) != CodeNotFound {
			return Unit{}, VersionDetail{}, err
		}
		detail.Compared = e.Keeps
	}
	old, err := h.baseTree(ctx, Unit{ID: u.ID, Last: base}, base)
	if err != nil {
		return Unit{}, VersionDetail{}, err
	}
	tree, err := h.tree(ctx, v)
	if err != nil {
		return Unit{}, VersionDetail{}, err
	}
	detail.Changes = Compare(old, tree)
	return u, detail, nil
}

// Entry reads one version of a unit's history: whole, a record, or a name.
func (h *Host) Entry(ctx context.Context, owner, id string, number int) (Unit, Entry, error) {
	u, err := h.unit(ctx, owner, id)
	if err != nil {
		return Unit{}, Entry{}, err
	}
	e, err := h.entry(ctx, u, number)
	return u, e, err
}

// Logs reads what a service prints: its current run, the run before it
// (previous), or the last run kept of a generation, by its number.
func (h *Host) Logs(ctx context.Context, owner, id, start, cursor string, limit int) (webservice.LogPage, error) {
	return h.ReadLogs(ctx, owner, id, LogQuery{Start: start, Cursor: cursor, Limit: limit})
}

// LogQuery is the part of a service's log a page is of: of the run Start
// names, as Logs takes it, from Cursor on; or, with Lines, from the run's end
// (webservice.LogRead), where the platform reads a log so.
type LogQuery struct {
	Start, Cursor, Before string
	Lines, Limit          int
}

// ReadLogs reads a page of what a service prints, as q says.
func (h *Host) ReadLogs(ctx context.Context, owner, id string, q LogQuery) (webservice.LogPage, error) {
	start, cursor, limit := q.Start, q.Cursor, q.Limit
	u, err := h.unit(ctx, owner, id)
	if err != nil {
		return webservice.LogPage{}, err
	}
	st, err := h.status(ctx, u)
	if err != nil {
		return webservice.LogPage{}, err
	}
	request := webservice.Request{Action: "logs", ServiceID: u.Service, Cursor: cursor, LimitBytes: limit, TailLines: q.Lines, Before: q.Before}
	switch start {
	case "", "current":
		if st == nil {
			return webservice.LogPage{EOF: true}, nil
		}
	case "previous":
		if st == nil {
			return webservice.LogPage{EOF: true}, nil
		}
		request.Previous = true
	default:
		n, err := strconv.Atoi(start)
		if err != nil || n < 1 || st == nil || n > st.Generation {
			return webservice.LogPage{}, fail(CodeInvalidArgument, "start must be current, previous or the number of a start")
		}
		request.Generation = n
	}
	raw, err := h.services.Execute(ctx, h.scope(u), request)
	if err != nil {
		return webservice.LogPage{}, err
	}
	var page webservice.LogPage
	return page, json.Unmarshal(raw, &page)
}

// Build is a build run of a service, with the version it is about: zero when
// that is none, or not known any more.
type Build struct {
	webservice.BuildRun
	Version      int    `json:"service_version,omitempty"`
	VersionLabel string `json:"service_version_label,omitempty"`
}

// Builds lists a service's build runs, newest first.
func (h *Host) Builds(ctx context.Context, owner, id string) ([]Build, error) {
	u, err := h.unit(ctx, owner, id)
	if err != nil {
		return nil, err
	}
	scope := h.scope(u)
	// What was built for it before it had a service belongs to none.
	runs, err := h.services.BuildRuns(scope, "")
	if err == nil && u.Service != "" {
		var more []webservice.BuildRun
		if more, err = h.services.BuildRuns(scope, u.Service); codeOf(err) == CodeNotFound {
			err = nil
		}
		runs = append(runs, more...)
	}
	if err != nil {
		return nil, err
	}
	sort.SliceStable(runs, func(i, j int) bool { return runs[i].CreatedAt.After(runs[j].CreatedAt) })
	versions, err := h.versionsOfRuns(ctx, u.ID)
	if err != nil {
		return nil, err
	}
	labels, err := h.labels(ctx, u.ID)
	if err != nil {
		return nil, err
	}
	builds := make([]Build, 0, len(runs))
	for _, run := range runs {
		builds = append(builds, Build{BuildRun: run, Version: versions[run.ID], VersionLabel: labels.Of(versions[run.ID])})
	}
	return builds, nil
}

// build reads one run of a service.
func (h *Host) build(ctx context.Context, owner, id, build string) (Unit, Build, error) {
	u, err := h.unit(ctx, owner, id)
	if err != nil {
		return Unit{}, Build{}, err
	}
	run, err := h.services.BuildRun(h.scope(u), build)
	if err != nil {
		return Unit{}, Build{}, err
	}
	versions, err := h.versionsOfRuns(ctx, u.ID)
	if err != nil {
		return u, Build{}, err
	}
	label, err := h.label(ctx, u.ID, versions[run.ID])
	return u, Build{BuildRun: run, Version: versions[run.ID], VersionLabel: label}, err
}

// Build reads one build run.
func (h *Host) Build(ctx context.Context, owner, id, build string) (Build, error) {
	_, b, err := h.build(ctx, owner, id, build)
	return b, err
}

// BuildLogs reads what one step of a build run printed.
func (h *Host) BuildLogs(ctx context.Context, owner, id, build string, step int, cursor string, limit int) (webservice.LogPage, error) {
	u, _, err := h.build(ctx, owner, id, build)
	if err != nil {
		return webservice.LogPage{}, err
	}
	return h.services.BuildRunLogs(ctx, h.scope(u), build, step, cursor, limit)
}

// CancelBuild cancels a build run that has not begun to put its result into
// use. One that is over is answered as it is.
func (h *Host) CancelBuild(ctx context.Context, owner, id, build, by string) (Build, error) {
	u, b, err := h.build(ctx, owner, id, build)
	if err != nil || b.Over() {
		return b, err
	}
	if b.BuildRun, err = h.services.CancelBuildRun(ctx, h.scope(u), build); err != nil {
		return Build{}, err
	}
	return b, h.record(context.WithoutCancel(ctx), owner, id, by, "cancel", build)
}

// Usage is what a service uses.
type Usage struct {
	webservice.RuntimeReport
	State     string    `json:"state"`
	Resources Resources `json:"resources"` // what the running service may use
	// Source is what is kept of its versions: how many there are, whole or a
	// record, how many of them are whole, and the size of their files.
	Source struct {
		Versions  int   `json:"versions"`
		WithFiles int   `json:"with_files"`
		Bytes     int64 `json:"bytes"`
	} `json:"source"`
}

// Usage reads what the runner last measured.
func (h *Host) Usage(ctx context.Context, owner, id string) (Usage, error) {
	u, err := h.unit(ctx, owner, id)
	if err != nil {
		return Usage{}, err
	}
	out := Usage{State: "stopped"}
	out.ServiceID = u.Service
	if out.Source.WithFiles, out.Source.Versions, err = h.counts(ctx, u.ID); err != nil {
		return Usage{}, err
	}
	if err = h.db.QueryRowContext(ctx, "SELECT coalesce(sum(size),0) FROM (SELECT DISTINCT f.hash, f.size FROM version_files f JOIN versions v ON v.vid=f.vid WHERE v.unit=?)", u.ID).Scan(&out.Source.Bytes); err != nil {
		return Usage{}, err
	}
	st, err := h.status(ctx, u)
	if err != nil || st == nil {
		return out, err
	}
	out.State = st.State
	report, err := h.services.Runtime(h.scope(u), u.Service)
	var refused *webservice.Error
	if err != nil && !(errors.As(err, &refused) && refused.Code == CodeNotFound) {
		return Usage{}, err
	}
	out.RuntimeReport = report
	if out.Storage == nil {
		out.Storage = st.Storage
	}
	if st.running() {
		m, err := h.currentManifest(ctx, u)
		if err != nil {
			return Usage{}, err
		}
		out.Resources = h.resourcesOf(u, m, st).Running
	}
	return out, nil
}

// UsageHistory is the recent readings of a unit's service for its usage
// curves (webservice.UsageHistory), after since in Unix milliseconds. A unit
// that has no service, or whose service is gone, has no points.
func (h *Host) UsageHistory(ctx context.Context, owner, id string, since int64) (webservice.UsageHistory, error) {
	u, err := h.unit(ctx, owner, id)
	if err != nil {
		return webservice.UsageHistory{}, err
	}
	none := webservice.UsageHistory{ServiceID: u.Service, Measured: h.services.Capabilities().Has(webservice.FeatureUsage), Points: []webservice.UsagePoint{}}
	if u.Service == "" {
		return none, nil
	}
	out, err := h.services.UsageHistory(h.scope(u), u.Service, since)
	var refused *webservice.Error
	if errors.As(err, &refused) && refused.Code == CodeNotFound {
		return none, nil
	}
	return out, err
}
