package webunit

import (
	"context"

	"github.com/yosukeno/pogo/webservice"
)

// EgressRequest is what a standing service asks to reach outside: network.egress
// in the manifest of the version it runs, or would run if it were started. It
// is a request only; an administrator says what it may reach
// (webservice.Manager.SetEgress).
type EgressRequest struct {
	Unit      string   `json:"unit"`
	Owner     string   `json:"owner"`
	Name      string   `json:"name"`
	Service   string   `json:"service_id"`
	Requested []string `json:"requested"`
}

// EgressRequest reads a unit's, for its owner.
func (h *Host) EgressRequest(ctx context.Context, owner, id string) (EgressRequest, error) {
	u, err := h.unit(ctx, owner, id)
	if err != nil {
		return EgressRequest{}, err
	}
	return h.egressRequestOf(ctx, u)
}

// EgressRequestOfService reads the request of the unit of a service, whoever's
// it is: for an administrator.
func (h *Host) EgressRequestOfService(ctx context.Context, service string) (EgressRequest, error) {
	units, err := h.list(ctx, "SELECT "+unitColumns+" FROM units WHERE service=? AND state=?", service, UnitActive)
	if err != nil {
		return EgressRequest{}, err
	}
	if len(units) == 0 || service == "" {
		return EgressRequest{}, webservice.Fail("NOT_FOUND", "service not found")
	}
	return h.egressRequestOf(ctx, units[0])
}

// EgressRequests reads the requests of every unit that has a service, of every
// account: for an administrator.
func (h *Host) EgressRequests(ctx context.Context) ([]EgressRequest, error) {
	units, err := h.list(ctx, "SELECT "+unitColumns+" FROM units WHERE state=? AND service<>'' ORDER BY owner, name, id", UnitActive)
	if err != nil {
		return nil, err
	}
	requests := make([]EgressRequest, 0, len(units))
	for _, u := range units {
		request, err := h.egressRequestOf(ctx, u)
		if err != nil {
			return nil, err
		}
		requests = append(requests, request)
	}
	return requests, nil
}

func (h *Host) egressRequestOf(ctx context.Context, u Unit) (EgressRequest, error) {
	request := EgressRequest{Unit: u.ID, Owner: u.Owner, Name: u.Name, Service: u.Service, Requested: []string{}}
	if number := cmpOr(u.Current, u.Last); number > 0 {
		v, err := h.version(ctx, u.ID, number)
		if err != nil {
			return request, err
		}
		if v.Manifest.Network != nil {
			request.Requested = append(request.Requested, v.Manifest.Network.Egress...)
		}
	}
	return request, nil
}
