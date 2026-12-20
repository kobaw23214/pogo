package webservice

import (
	"context"
	"sort"
	"time"

	"github.com/yosukeno/pogo/webegress"
)

// What a standing service may reach outside is the administrator's to say
// (docs/design/web-services-egress.md): a switch for the whole platform, and an
// approval for each service. A manifest's network.egress is only a request.
// Neither reaches a running generation: a service gets what it may reach when
// it is started, so the next start of it does.

// EgressState is kept in services.json, never in registry.json: an older host
// knows nothing of it, and would drop it when it rewrites the file.
type EgressState struct {
	// Enabled is the switch; off, no approval counts.
	Enabled bool `json:"enabled,omitempty"`
	// By and At are who last turned it, and when.
	By string    `json:"by,omitempty"`
	At time.Time `json:"at,omitzero"`
	// Approvals are by service ID.
	Approvals map[string]EgressApproval `json:"approvals,omitempty"`
}

// EgressApproval is what a service may reach, and who said so.
type EgressApproval struct {
	// Policy is webegress.Policy.String().
	Policy string    `json:"policy"`
	By     string    `json:"by"`
	At     time.Time `json:"at"`
}

// EgressStatus is a service's egress as the manager sees it.
type EgressStatus struct {
	ServiceID string `json:"service_id"`
	// Available: the platform can let a service reach outside.
	Available bool            `json:"available"`
	Enabled   bool            `json:"enabled"`
	Approved  *EgressApproval `json:"approved"`
	// Running is the policy of the current generation while it runs.
	Running string `json:"running,omitempty"`
	// RestartRequired: a start now would give it another.
	RestartRequired bool `json:"restart_required"`
}

// egressPolicyLocked is what a new generation of a service may reach: its
// approval, if the switch is on. Only a standing service (and not a preview of
// one) is ever approved.
func (m *Manager) egressPolicyLocked(r Record) string {
	e := m.disk.Egress
	if e == nil || !e.Enabled || r.Unit == "" || r.PreviewID != "" {
		return ""
	}
	return e.Approvals[r.ServiceID].Policy
}

// egressAvailableLocked: both peers agreed on the loopback layout, and the
// runner has an egress gateway.
func (m *Manager) egressAvailableLocked() bool {
	return m.view.Negotiated && m.view.Loopback && m.view.Has(FeatureEgress)
}

// EgressAvailable reports whether the platform can let services reach outside.
func (m *Manager) EgressAvailable() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.egressAvailableLocked()
}

// EgressEnabled reports the switch.
func (m *Manager) EgressEnabled() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.disk.Egress != nil && m.disk.Egress.Enabled
}

func (m *Manager) egressStatusLocked(r Record) EgressStatus {
	status := EgressStatus{ServiceID: r.ServiceID, Available: m.egressAvailableLocked(), Enabled: m.disk.Egress != nil && m.disk.Egress.Enabled}
	if e := m.disk.Egress; e != nil {
		if approval, ok := e.Approvals[r.ServiceID]; ok {
			status.Approved = &approval
		}
	}
	if active(r.State) && r.State != "stopping" {
		status.Running = r.Runtime.Egress
		status.RestartRequired = m.runtimeLocked(r).Egress != r.Runtime.Egress
	}
	return status
}

// EgressStatus reports a service's egress. It is for whoever already knows the
// service is theirs to see, or is an administrator.
func (m *Manager) EgressStatus(id string) (EgressStatus, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.disk.Records[id]
	if !ok || m.disk.Deleted[id] {
		return EgressStatus{}, Fail("NOT_FOUND", "service not found")
	}
	return m.egressStatusLocked(r), nil
}

// SetEgress keeps what a standing service may reach: a policy, or nothing.
// What runs is not touched; the status says whether a start would change it.
func (m *Manager) SetEgress(id string, policy *webegress.Policy, by string) (EgressStatus, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return EgressStatus{}, Fail("FEATURE_DISABLED", "service manager is closed")
	}
	r, ok := m.disk.Records[id]
	if !ok || m.disk.Deleted[id] || m.disk.DeletingServices[id] {
		return EgressStatus{}, Fail("NOT_FOUND", "service not found")
	}
	if r.Unit == "" || r.PreviewID != "" {
		return EgressStatus{}, Fail("INVALID_REQUEST", "only a standing service may reach outside")
	}
	err := m.commitLocked(func(d *diskState) {
		if policy == nil {
			if d.Egress != nil {
				delete(d.Egress.Approvals, id)
			}
			return
		}
		if d.Egress == nil {
			d.Egress = &EgressState{}
		}
		if d.Egress.Approvals == nil {
			d.Egress.Approvals = map[string]EgressApproval{}
		}
		d.Egress.Approvals[id] = EgressApproval{Policy: policy.String(), By: by, At: m.now()}
	})
	if err != nil {
		return EgressStatus{}, err
	}
	return m.egressStatusLocked(r), nil
}

// SetEgressEnabled turns the switch, and reports the services that run and
// that a start would now give another policy: the caller has them started
// again, so that turning it off takes what they reach away.
func (m *Manager) SetEgressEnabled(enabled bool, by string) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil, Fail("FEATURE_DISABLED", "service manager is closed")
	}
	err := m.commitLocked(func(d *diskState) {
		if d.Egress == nil {
			d.Egress = &EgressState{}
		}
		d.Egress.Enabled, d.Egress.By, d.Egress.At = enabled, by, m.now()
	})
	if err != nil {
		return nil, err
	}
	return m.egressChangedLocked(), nil
}

// EgressChanged lists the services that run with another policy than a start
// would give them now.
func (m *Manager) EgressChanged() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.egressChangedLocked()
}

func (m *Manager) egressChangedLocked() []string {
	ids := []string{}
	for id, r := range m.disk.Records {
		if r.Unit == "" || r.PreviewID != "" || m.disk.DeletingServices[id] {
			continue
		}
		if status := m.egressStatusLocked(r); status.RestartRequired {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	return ids
}

// EgressLog reads what the egress gateway logged for a service.
func (m *Manager) EgressLog(ctx context.Context, id string, limit int) (EgressLog, error) {
	m.mu.Lock()
	r, ok := m.disk.Records[id]
	available := m.view.Has(FeatureEgress)
	m.mu.Unlock()
	empty := EgressLog{LogPage: webegress.LogPage{Entries: []webegress.LogEntry{}}}
	if !ok {
		return empty, Fail("NOT_FOUND", "service not found")
	}
	logger, logs := m.options.Runner.(EgressLogger)
	if !logs || !available {
		return empty, nil
	}
	return logger.EgressLog(ctx, r, limit)
}

// EgressGatewayUp reports whether the runner's egress gateway runs and answers.
func (m *Manager) EgressGatewayUp(ctx context.Context) bool {
	logger, ok := m.options.Runner.(EgressLogger)
	if !ok || !m.EgressAvailable() {
		return false
	}
	_, err := logger.EgressHealth(ctx)
	return err == nil
}

// ServiceState is a service's state, empty for one there is not.
func (m *Manager) ServiceState(id string) string {
	r, ok := m.current(id)
	if !ok {
		return ""
	}
	return r.State
}

// forgetEgress drops the approvals of services that are gone.
func forgetEgress(d *diskState) {
	if d.Egress == nil {
		return
	}
	for id := range d.Egress.Approvals {
		if _, exists := d.Records[id]; !exists {
			delete(d.Egress.Approvals, id)
		}
	}
}
