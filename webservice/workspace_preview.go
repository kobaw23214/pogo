package webservice

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"time"
)

var previewIDForm = regexp.MustCompile(`^wp_[a-f0-9]{32}$`)

// The last healthy runtime is independent of any new candidate under test.
type PreviewRuntimeStatus struct {
	CurrentServiceID string
	BuildID          string
	URL              string
	ExpiresAt        time.Time
}

// The reservation counts once, even as a second isolated candidate is checked.
type previewLease struct {
	Owner     string    `json:"owner"`
	Epoch     string    `json:"epoch"`
	Current   string    `json:"current,omitempty"`
	BuildID   string    `json:"build_id,omitempty"`
	URL       string    `json:"url,omitempty"`
	ExpiresAt time.Time `json:"expires_at"`
	Stopping  bool      `json:"stopping,omitempty"`
}

func (m *Manager) previewCountLocked(owner string) int {
	n := 0
	for _, p := range m.disk.Previews {
		if p.Owner == owner {
			n++
		}
	}
	return n
}

func (m *Manager) activePreviewLocked(owner, id string) (previewLease, error) {
	p, ok := m.disk.Previews[id]
	if !ok || owner == "" || p.Owner != owner || p.Stopping || m.disk.DeletedOwners[owner] || !m.now().Before(p.ExpiresAt) {
		return previewLease{}, Fail("NOT_FOUND", "workspace preview not found")
	}
	return p, nil
}

// ReserveWorkspacePreview also extends a live lease. An expiring incarnation
// keeps its slot until its runtime and data have been removed.
func (m *Manager) ReserveWorkspacePreview(ctx context.Context, owner, id string, expires time.Time) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !previewIDForm.MatchString(id) || owner == "" {
		return Fail("INVALID_ARGUMENT", "a preview ID and an account are required")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	if !expires.After(now) || expires.After(now.Add(time.Duration(MaxLeaseSeconds)*time.Second)) {
		return Fail("INVALID_ARGUMENT", "invalid preview expiry")
	}
	if m.closed || !m.view.Has(FeatureWorkspacePreview) {
		return contractUnavailable("a private workspace preview")
	}
	if m.disk.DeletedOwners[owner] {
		return Fail("NOT_FOUND", "account not found")
	}
	p, exists := m.disk.Previews[id]
	if exists {
		var err error
		if p, err = m.activePreviewLocked(owner, id); err != nil {
			return err
		}
		if !expires.After(p.ExpiresAt) {
			return nil
		}
	} else {
		usage := m.quotaUsageLocked(Scope{Owner: owner})
		for _, c := range []struct {
			name  string
			count QuotaCount
		}{
			{"previews", QuotaCount{m.previewCountLocked(owner), m.policyLocked().Limits().MaxPreviewsPerUser}},
			{"user", usage.User}, {"total", usage.Total},
		} {
			if c.count.Current >= c.count.Limit {
				return &Error{Code: "QUOTA_EXCEEDED", Message: "the workspace preview would exceed the " + c.name + " limit", Details: map[string]any{"scope": c.name, "current": c.count.Current, "limit": c.count.Limit}}
			}
		}
		p = previewLease{Owner: owner, Epoch: randomID("lease_")}
	}
	p.ExpiresAt = expires.UTC()
	return m.commitLocked(func(d *diskState) {
		if d.Previews == nil {
			d.Previews = map[string]previewLease{}
		}
		d.Previews[id] = p
	})
}

func (m *Manager) WorkspacePreviewRuntime(owner, id string) (PreviewRuntimeStatus, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, err := m.activePreviewLocked(owner, id)
	if err != nil {
		return PreviewRuntimeStatus{}, err
	}
	if !m.view.Has(FeatureWorkspacePreview) {
		return PreviewRuntimeStatus{}, contractUnavailable("a private workspace preview")
	}
	s := PreviewRuntimeStatus{BuildID: p.BuildID, ExpiresAt: p.ExpiresAt}
	if r, ok := m.disk.Records[p.Current]; ok && r.State == "ready" {
		s.CurrentServiceID, s.URL = p.Current, p.URL
	}
	return s, nil
}

// WorkspacePreviewLogs reads what the preview's healthy candidate printed. A
// preview with none yet has nothing to read.
func (m *Manager) WorkspacePreviewLogs(ctx context.Context, owner, id, cursor string, limit int) (LogPage, error) {
	m.mu.Lock()
	p, err := m.activePreviewLocked(owner, id)
	r, running := m.disk.Records[p.Current]
	m.mu.Unlock()
	if err != nil {
		return LogPage{}, err
	}
	if !running || p.Current == "" {
		return LogPage{EOF: true}, nil
	}
	raw, err := m.read(ctx, scopeOf(r), Request{Action: "logs", ServiceID: r.ServiceID, Cursor: cursor, LimitBytes: limit})
	if err != nil {
		return LogPage{}, err
	}
	var page LogPage
	if err = json.Unmarshal(raw, &page); err != nil {
		return LogPage{}, err
	}
	return page, nil
}

// WorkspacePreviewBuild is one of the build runs of a preview's candidates,
// with what its steps printed last.
func (m *Manager) WorkspacePreviewBuild(owner, id, build string) (BuildRun, error) {
	if !previewIDForm.MatchString(id) || owner == "" {
		return BuildRun{}, Fail("INVALID_ARGUMENT", "invalid workspace preview")
	}
	return m.BuildRun(Scope{Owner: owner, Session: unitSessionPrefix + id, Unit: id}, build)
}

// Build the source under a private unit, with a separate runtime and data
// volume per candidate. A failed build or health probe cannot change the
// gateway route to the previous healthy candidate.
func (m *Manager) BuildWorkspacePreview(ctx context.Context, scope Scope, id string, spec Spec, operation string) (BuildRun, error) {
	if !operationName.MatchString(operation) {
		return BuildRun{}, Fail("INVALID_ARGUMENT", "a preview build requires an operation ID")
	}
	m.mu.Lock()
	p, err := m.activePreviewLocked(scope.Owner, id)
	var retired []Record
	if err == nil && !m.view.Has(FeatureWorkspacePreview) {
		err = contractUnavailable("a private workspace preview")
	}
	if err == nil && m.previewBuilding[id] == p.Epoch {
		err = Fail("BUILD_IN_PROGRESS", "a preview candidate is already being built")
	}
	if err == nil {
		m.previewBuilding[id] = p.Epoch
		// A previous cancellation or unconfirmed cleanup must not let rapid
		// updates accumulate extra running candidates. Keep the healthy one.
		for _, r := range m.disk.Records {
			if r.PreviewID == id && r.ServiceID != p.Current {
				retired = append(retired, r)
			}
		}
	}
	m.mu.Unlock()
	if err != nil {
		return BuildRun{}, err
	}
	defer func() {
		m.mu.Lock()
		if m.previewBuilding[id] == p.Epoch {
			delete(m.previewBuilding, id)
		}
		m.mu.Unlock()
	}()
	for _, r := range retired {
		if err = m.DeleteService(ctx, scopeOf(r), r.ServiceID); err != nil {
			return BuildRun{}, err
		}
	}
	scope.Unit, scope.Session = id, unitSessionPrefix+id
	// Stable for this operation, distinct from other candidates and leases.
	spec.Name = "candidate-" + digest([]string{p.Epoch, operation})[:24]
	spec.Secrets = nil
	spec.LeaseSeconds = 0
	request := Request{Action: "start", OperationID: "preview-" + digest([]string{p.Epoch, operation})[:40], Spec: spec}
	response, err := m.execute(ctx, scope, request, &deployment{PreviewID: id, PreviewEpoch: p.Epoch})
	if err != nil {
		return BuildRun{}, err
	}
	run, err := runOfReceipt(response)
	if err != nil {
		return run, err
	}
	m.mu.Lock()
	job := m.runs[run.ID]
	var done <-chan struct{}
	if job != nil {
		done = job.done
	}
	m.mu.Unlock()
	if job == nil {
		return run, Fail("BUILD_NOT_FOUND", "the preview build is no longer available")
	}
	select {
	case <-ctx.Done():
		return run, ctx.Err()
	case <-m.ctx.Done():
		return run, m.ctx.Err()
	case <-done:
	}
	run, err = m.BuildRun(scope, run.ID)
	if err != nil {
		return run, err
	}
	if run.State != RunSucceeded {
		if run.Error != nil {
			return run, run.Error
		}
		return run, Fail("BUILD_FAILED", "the preview candidate did not start")
	}
	return run, m.publishWorkspacePreview(ctx, scope.Owner, id, p.Epoch, run.ServiceID)
}

func (m *Manager) previewTransition(id string) func() {
	m.mu.Lock()
	lock := m.serviceLockLocked("preview:" + id)
	m.mu.Unlock()
	lock.Lock()
	return lock.Unlock
}

func (m *Manager) publishWorkspacePreview(ctx context.Context, owner, id, epoch, target string) error {
	unlock := m.previewTransition(id)
	defer unlock()
	m.mu.Lock()
	p, err := m.activePreviewLocked(owner, id)
	r, ok := m.disk.Records[target]
	m.mu.Unlock()
	if err != nil {
		return err
	}
	if !ok || r.State != "ready" || r.PreviewID != id || r.Owner != owner || p.Epoch != epoch {
		return Fail("SERVICE_NOT_READY", "the preview candidate is no longer ready")
	}
	gw, ok := m.options.Gateway.(PreviewGateway)
	if !ok {
		return contractUnavailable("a private workspace preview")
	}
	url, err := gw.PublishPreview(ctx, id, r)
	if err == nil {
		m.mu.Lock()
		// A genuine view may have extended the lease during the acknowledgment.
		p, err = m.activePreviewLocked(owner, id)
		if err == nil {
			p.Current, p.URL = target, url
			err = m.commitLocked(func(d *diskState) { d.Previews[id] = p })
		}
		m.mu.Unlock()
	}
	if err == nil {
		return nil
	}
	// A lost RPC acknowledgment can also mean the gateway already switched.
	// Restore the durable target before exposing an error. If the gateway is
	// unreachable, its control timeout closes access, and maintenance replays
	// the durable route on reconnection.
	m.mu.Lock()
	stored, accessErr := m.activePreviewLocked(owner, id)
	previous := m.disk.Records[stored.Current]
	m.mu.Unlock()
	recovery, cancel := context.WithTimeout(m.ctx, 5*time.Second)
	defer cancel()
	var restoreErr error
	if accessErr == nil && previous.State == "ready" {
		_, restoreErr = gw.PublishPreview(recovery, id, previous)
	} else {
		restoreErr = gw.UnpublishPreview(recovery, id)
	}
	return errors.Join(err, restoreErr)
}

func (m *Manager) StopWorkspacePreview(ctx context.Context, owner, id string) error {
	if !previewIDForm.MatchString(id) || owner == "" {
		return Fail("INVALID_ARGUMENT", "invalid workspace preview")
	}
	unlock := m.previewTransition(id)
	defer unlock()
	return m.stopWorkspacePreview(ctx, owner, id)
}

// Caller holds the logical transition lock. Keep a durable tombstone until
// all candidates, routes and the copy-specific build cache are gone.
func (m *Manager) stopWorkspacePreview(ctx context.Context, owner, id string) error {
	m.mu.Lock()
	p, ok := m.disk.Previews[id]
	if !ok {
		m.mu.Unlock()
		return nil
	}
	if p.Owner != owner {
		m.mu.Unlock()
		return Fail("NOT_FOUND", "workspace preview not found")
	}
	if !p.Stopping {
		p.Stopping = true
		if err := m.commitLocked(func(d *diskState) { d.Previews[id] = p }); err != nil {
			m.mu.Unlock()
			return err
		}
	}
	var records []Record
	for _, r := range m.disk.Records {
		if r.PreviewID == id {
			records = append(records, r)
		}
	}
	negotiated := m.view.Has(FeatureWorkspacePreview)
	privateGateway := m.gatewayCaps != nil && m.gatewayCaps.WorkspacePreview
	m.mu.Unlock()
	if !negotiated {
		// A downgraded peer cannot consume these records. Authorization has
		// already closed; retain the cleanup intent and independent runner lease.
		if gw, ok := m.options.Gateway.(PreviewGateway); ok && privateGateway {
			if err := gw.UnpublishPreview(ctx, id); err != nil {
				return err
			}
		}
		return contractUnavailable("cleaning a workspace preview")
	}
	var failed []error
	if gw, ok := m.options.Gateway.(PreviewGateway); ok {
		failed = append(failed, gw.UnpublishPreview(ctx, id))
	} else {
		failed = append(failed, contractUnavailable("withdrawing a private workspace preview"))
	}
	for _, r := range records {
		if err := m.DeleteService(ctx, scopeOf(r), r.ServiceID); err != nil {
			failed = append(failed, err)
		}
	}
	if err := errors.Join(failed...); err != nil {
		return err
	}
	if cleaner, ok := m.options.Runner.(PreviewCacheCleaner); ok {
		if err := cleaner.ClearWorkspacePreviewCache(ctx, owner, id); err != nil {
			return err
		}
	} else {
		return contractUnavailable("cleaning the workspace preview cache")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.commitLocked(func(d *diskState) { delete(d.Previews, id) })
}

// Reconcile independent runner leases, re-publish after a gateway restart,
// and reclaim abandoned candidates after a build or host process stops.
func (m *Manager) sweepPreviewsLocked(now time.Time) {
	for id, p := range m.disk.Previews {
		key := "preview:" + id
		if m.busy[key] > 0 || now.Before(m.nextHealth[key]) {
			continue
		}
		m.nextHealth[key] = now.Add(m.options.HealthInterval)
		m.queueLocked(key, func() { m.maintainWorkspacePreview(id, p.Owner) })
	}
}

func (m *Manager) maintainWorkspacePreview(id, owner string) {
	ctx, cancel := context.WithTimeout(m.ctx, 30*time.Second)
	defer cancel()
	m.mu.Lock()
	p, exists := m.disk.Previews[id]
	if !exists {
		m.mu.Unlock()
		return
	}
	expired := p.Stopping || m.disk.DeletedOwners[owner] || !m.now().Before(p.ExpiresAt)
	if !expired && !m.view.Has(FeatureWorkspacePreview) {
		m.mu.Unlock()
		return
	}
	candidate := ""
	if run := m.runs[p.BuildID]; m.previewBuilding[id] == p.Epoch && run != nil {
		candidate = run.ServiceID
	}
	var records []Record
	for _, r := range m.disk.Records {
		if r.PreviewID == id {
			records = append(records, r)
		}
	}
	m.mu.Unlock()
	if expired {
		_ = m.stopWorkspacePreview(ctx, owner, id)
		return
	}
	for _, r := range records {
		if r.ServiceID != p.Current && r.ServiceID != candidate {
			_ = m.DeleteService(ctx, scopeOf(r), r.ServiceID)
			continue
		}
		if r.State != "ready" {
			continue
		}
		if p.ExpiresAt.After(r.LeaseExpiresAt) {
			r.LeaseExpiresAt = p.ExpiresAt
			if err := m.options.Runner.Renew(ctx, r); err != nil {
				continue
			}
			if err := m.saveRecord(r); err != nil {
				continue
			}
			r, _ = m.current(r.ServiceID)
			if err := m.options.Gateway.Apply(ctx, r); err != nil {
				continue
			}
		}
		if r.ServiceID == p.Current {
			if gw, ok := m.options.Gateway.(PreviewGateway); ok {
				_, _ = gw.PublishPreview(ctx, id, r)
			}
		}
	}
}
