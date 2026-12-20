package webservice

import (
	"context"
	"sort"
	"time"
)

// What runs on the newer network is out of reach of a gateway and a runner from
// before it. Before they are put back, an administrator has it stopped; these
// are the two calls for that. They span accounts and are for an administrator
// only.

// NetworkService is a service that has a place on the newer network.
type NetworkService struct {
	ServiceID string `json:"service_id"`
	Name      string `json:"name"`
	// Owner is the account's key, as in PolicyUsage, and Account its name, which
	// the manager does not know: who answers an administrator fills it in.
	Owner   string `json:"owner"`
	Account string `json:"account,omitempty"`
	// Unit is empty for a conversation's website.
	Unit  string `json:"unit"`
	State string `json:"state"`
	// StartedAt is when its present generation was started.
	StartedAt time.Time `json:"started_at"`
}

// NetworkStop is what became of an order to stop them all. The numbers add up
// to what was listed when it was given.
type NetworkStop struct {
	Stopped int                  `json:"stopped"`
	Failed  []NetworkStopFailure `json:"failed"`
}

// NetworkStopFailure is a service that was not confirmed stopped, and why.
type NetworkStopFailure struct {
	ServiceID string `json:"service_id"`
	Name      string `json:"name"`
	Owner     string `json:"owner"`
	Account   string `json:"account,omitempty"` // as in NetworkService
	Code      string `json:"code"`
	Message   string `json:"message"`
}

// onNetwork reports a record that has, or is about to get, a place on the newer
// network. One that is being stopped has it until that is confirmed.
func onNetwork(r Record) bool {
	return active(r.State) && r.Runtime.Network != NetworkLegacy
}

// networkRecordsLocked are those records, in the order of their accounts and
// names.
func (m *Manager) networkRecordsLocked() []Record {
	records := []Record{}
	for _, r := range m.disk.Records {
		if onNetwork(r) {
			records = append(records, r)
		}
	}
	sort.Slice(records, func(i, j int) bool {
		a, b := records[i], records[j]
		if a.Owner != b.Owner {
			return a.Owner < b.Owner
		}
		if a, b := displayName(a), displayName(b); a != b {
			return a < b
		}
		return a.ServiceID < b.ServiceID
	})
	return records
}

// NetworkServices lists every service that has a place on the newer network
// now, of whichever account.
func (m *Manager) NetworkServices() []NetworkService {
	m.mu.Lock()
	defer m.mu.Unlock()
	services := []NetworkService{}
	for _, r := range m.networkRecordsLocked() {
		services = append(services, NetworkService{ServiceID: r.ServiceID, Name: displayName(r), Owner: r.Owner, Unit: r.Unit, State: r.State, StartedAt: m.startedLocked(r)})
	}
	return services
}

// startedLocked is when a record's generation was started: by the run that
// started it, or else by the order that did. One that was gone back to counts
// from the one that did not start.
func (m *Manager) startedLocked(r Record) time.Time {
	started, generation := r.CreatedAt, 0
	for _, op := range m.disk.Operations {
		if op.ServiceID != r.ServiceID || op.Action != "start" && op.Action != "restart" && op.Action != "restore" || op.Generation > r.Generation || op.Generation < generation {
			continue
		}
		// A start of what runs already is an order for the same generation.
		if op.Generation > generation || op.Created.Before(started) {
			started, generation = op.Created, op.Generation
		}
	}
	for _, run := range m.runs {
		if run.ServiceID == r.ServiceID && run.Generation == generation && !run.LaunchedAt.IsZero() {
			started = run.LaunchedAt
		}
	}
	return started
}

// StopNetworkServices stops every service that has a place on the newer network
// and waits until each is confirmed stopped, for as long as ctx allows. None is
// started again by the host; its owner may. What is on its way there, a start, a
// restart or the next version of a service, is stopped like the rest.
//
// A platform whose peers do not know that network cannot stop anything there,
// and nothing is changed.
func (m *Manager) StopNetworkServices(ctx context.Context) (NetworkStop, error) {
	result := NetworkStop{Failed: []NetworkStopFailure{}}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	failed := func(r Record, why *Error) {
		result.Failed = append(result.Failed, NetworkStopFailure{ServiceID: r.ServiceID, Name: displayName(r), Owner: r.Owner, Code: why.Code, Message: why.Message})
	}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return result, Fail("FEATURE_DISABLED", "service manager is closed")
	}
	records := m.networkRecordsLocked()
	if !m.view.Negotiated {
		m.mu.Unlock()
		for _, r := range records {
			failed(r, contractUnavailable("stopping this service"))
		}
		return result, nil
	}
	ordered := []Record{}
	err := m.commitLocked(func(d *diskState) {
		for _, r := range records {
			if d.DeletingServices[r.ServiceID] || m.fencedLocked(scopeOf(r)) {
				continue // it is being deleted, which stops it as well
			}
			r.ControlID = scopeKey(scopeOf(r)) + ":" + randomID("network_")
			r.State, r.TerminalTarget = "stopping", "stopped"
			r.Revision++
			r.UpdatedAt = m.now()
			d.Records[r.ServiceID] = r
			d.Operations[r.ControlID] = operation{Action: "stop", Digest: digest("network"), ServiceID: r.ServiceID, Generation: r.Generation, Status: "accepted", Created: m.now()}
			ordered = append(ordered, r)
		}
	})
	if err != nil {
		m.mu.Unlock()
		return result, err
	}
	for _, r := range ordered {
		id, key := r.ServiceID, r.ControlID
		if cancel := m.launchCancel[id]; cancel != nil {
			cancel()
		}
		m.interruptRunsLocked(id, "")
		m.cancelDataLocked(id, false)
		m.queueLocked(id, func() {
			current, ok := m.current(id)
			if !ok || current.ControlID != key {
				m.completeOp(key, context.Canceled)
				return
			}
			m.stop(current, key, "stopped")
		})
	}
	m.mu.Unlock()
	for _, r := range ordered {
		m.notify(r)
	}

	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for waiting := records; ; {
		left := []Record{}
		for _, r := range waiting {
			// Another generation of it can only be there after this one was
			// confirmed stopped.
			if current, ok := m.current(r.ServiceID); ok && current.Generation == r.Generation && onNetwork(current) {
				left = append(left, current)
			} else {
				result.Stopped++
			}
		}
		if waiting = left; len(waiting) == 0 {
			return result, nil
		}
		select {
		case <-ticker.C:
			continue
		case <-ctx.Done():
		case <-m.ctx.Done():
		}
		for _, r := range waiting {
			why := &Error{Code: "STOP_UNCONFIRMED", Message: "it was told to stop, and is not confirmed stopped yet"}
			if r.LastError != nil && r.LastError.Code == why.Code {
				why = r.LastError
			}
			failed(r, why)
		}
		return result, nil
	}
}
