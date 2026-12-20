package web

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/yosukeno/pogo/webegress"
	"github.com/yosukeno/pogo/webservice"
	"github.com/yosukeno/pogo/webunit"
)

// What a standing service may reach outside (docs/design/web-services-egress.md).
// Its owner and its Agent ask, in network.egress of its manifest; an
// administrator says what it may reach, here, and has the platform's switch.
// A service gets what it may reach when it is started.

const webEgressRestartWait = 2 * time.Minute

func (s *Server) webEgressRoutes() {
	s.mux.HandleFunc("GET /api/web-units/{id}/egress/log", s.handleWebUnitEgressLog)
	s.mux.HandleFunc("GET /api/web-services/egress", s.admin(s.handleWebServicesEgress))
	s.mux.HandleFunc("PUT /api/web-services/egress", s.admin(s.handleSetWebServicesEgress))
	s.mux.HandleFunc("PUT /api/web-services/egress/services/{serviceID}", s.admin(s.handleSetServiceEgress))
	s.mux.HandleFunc("GET /api/web-services/egress/services/{serviceID}/log", s.admin(s.handleServiceEgressLog))
}

type egressPolicyView struct {
	Mode    string   `json:"mode"`
	Entries []string `json:"entries"`
	// HostPorts are the ports of this machine it may reach, at this machine's
	// own addresses (webegress/host.go); never among Entries.
	HostPorts []uint16 `json:"host_ports"`
}

func policyViewOf(policy webegress.Policy) egressPolicyView {
	return egressPolicyView{Mode: policy.Mode, Entries: policy.Lines(), HostPorts: policy.HostPorts()}
}

type egressApprovalView struct {
	egressPolicyView
	By string    `json:"by"`
	At time.Time `json:"at"`
}

// egressView is a service's egress as its page shows it.
type egressView struct {
	ServiceID string `json:"service_id"`
	// Available: the platform can let services reach outside.
	Available bool `json:"available"`
	Enabled   bool `json:"enabled"`
	// Requested is the manifest's network.egress as it is written; Unreadable
	// the entries of it that cannot be read, and Pending those the approval
	// does not cover.
	Requested       []string            `json:"requested"`
	Unreadable      []string            `json:"unreadable"`
	Pending         []string            `json:"pending"`
	Approved        *egressApprovalView `json:"approved"`
	Running         *egressPolicyView   `json:"running"`
	RestartRequired bool                `json:"restart_required"`
	CanApprove      bool                `json:"can_approve"`
}

// egressAdminService is a service as the administrator's card lists it.
type egressAdminService struct {
	egressView
	Unit    string `json:"unit"`
	Name    string `json:"name"`
	Owner   string `json:"owner"`
	Account string `json:"account"`
	State   string `json:"state"`
}

func policyView(text string) *egressPolicyView {
	if text == "" {
		return nil
	}
	policy, err := webegress.ParsePolicy(text)
	if err != nil {
		return nil
	}
	view := policyViewOf(policy)
	return &view
}

// egressViewOf puts what the manager knows and what the manifest asks for
// together.
func egressViewOf(status webservice.EgressStatus, requested []string) egressView {
	view := egressView{ServiceID: status.ServiceID, Available: status.Available, Enabled: status.Enabled, Requested: requested, Unreadable: []string{}, Pending: []string{}, RestartRequired: status.RestartRequired}
	if view.Requested == nil {
		view.Requested = []string{}
	}
	var approved webegress.Policy
	if status.Approved != nil {
		if policy, err := webegress.ParsePolicy(status.Approved.Policy); err == nil {
			approved = policy
			view.Approved = &egressApprovalView{policyViewOf(policy), status.Approved.By, status.Approved.At}
		}
	}
	for _, text := range view.Requested {
		entry, err := webegress.ParseEntry(text)
		switch {
		case err != nil || entry.OfHostName():
			// The name that stands for this machine is no address a manifest
			// asks for: only an administrator names its ports.
			view.Unreadable = append(view.Unreadable, text)
		case view.Approved == nil || !approved.Covers(entry):
			view.Pending = append(view.Pending, text)
		}
	}
	view.Running = policyView(status.Running)
	return view
}

// unitEgress is the egress of a caller's unit, or nothing where there is none
// to speak of: no manager, no service yet.
func (s *Server) unitEgress(r *http.Request, caller webUnitCaller, id string) *egressView {
	manager := s.mgr.cfg.WebServices
	if manager == nil {
		return nil
	}
	request, err := caller.host.EgressRequest(r.Context(), caller.owner, id)
	if err != nil || request.Service == "" {
		return nil
	}
	status, err := manager.EgressStatus(request.Service)
	if err != nil {
		return nil
	}
	view := egressViewOf(status, request.Requested)
	view.CanApprove = s.adminRequest(r)
	return &view
}

// withEgress is a unit's settings with its egress beside them.
type webUnitConfigAnswer struct {
	webunit.ConfigView
	Egress *egressView `json:"egress,omitempty"`
}

type webUnitConfigUpdateAnswer struct {
	webunit.ConfigUpdate
	Egress *egressView `json:"egress,omitempty"`
}

func (s *Server) handleWebUnitEgressLog(w http.ResponseWriter, r *http.Request) {
	caller, ok := s.webUnitCaller(w, r)
	if !ok {
		return
	}
	request, err := caller.host.EgressRequest(r.Context(), caller.owner, r.PathValue("id"))
	if err != nil {
		writeWebUnitErr(w, err)
		return
	}
	s.writeEgressLog(w, r, request.Service)
}

func (s *Server) handleServiceEgressLog(w http.ResponseWriter, r *http.Request) {
	if s.webEgressManager(w) == nil {
		return
	}
	host := webunit.Of(s.mgr.cfg.WebServices)
	if host == nil {
		writeWebServiceErr(w, http.StatusServiceUnavailable, webservice.Fail(webunit.CodeUnitsUnavailable, "the service store of this deployment could not be opened"))
		return
	}
	request, err := host.EgressRequestOfService(r.Context(), r.PathValue("serviceID"))
	if err != nil {
		writeWebUnitErr(w, err)
		return
	}
	s.writeEgressLog(w, r, request.Service)
}

func (s *Server) writeEgressLog(w http.ResponseWriter, r *http.Request, service string) {
	w.Header().Set("Cache-Control", "no-store")
	if service == "" {
		// A unit that never started has nothing to read, which is no failure.
		writeJSON(w, http.StatusOK, webservice.EgressLog{Available: true, LogPage: webegress.LogPage{Entries: []webegress.LogEntry{}}})
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	page, err := s.mgr.cfg.WebServices.EgressLog(ctx, service, limit)
	if err != nil {
		writeWebUnitErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, page)
}

func (s *Server) webEgressManager(w http.ResponseWriter) *webservice.Manager {
	w.Header().Set("Cache-Control", "no-store")
	manager := s.mgr.cfg.WebServices
	if manager == nil {
		writeWebServiceErr(w, http.StatusServiceUnavailable, webservice.Fail("FEATURE_DISABLED", "Web services are not configured on this deployment"))
	}
	return manager
}

// webEgressGateway says how the platform stands: "unconfigured" where the
// runner has no egress gateway (or an older runner, none at all), "down" where
// it has one that does not run, else "ok".
func webEgressGateway(manager *webservice.Manager) string {
	if !manager.EgressAvailable() {
		return "unconfigured"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if manager.EgressGatewayUp(ctx) {
		return "ok"
	}
	return "down"
}

func (s *Server) handleWebServicesEgress(w http.ResponseWriter, r *http.Request) {
	manager := s.webEgressManager(w)
	if manager == nil {
		return
	}
	services, err := s.egressAdminServices(r.Context(), manager, false)
	if err != nil {
		writeWebUnitErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"available": manager.EgressAvailable(), "gateway": webEgressGateway(manager), "enabled": manager.EgressEnabled(), "services": services})
}

// egressAdminServices lists the services that ask for something or may reach
// something; all the units that have a service with all.
func (s *Server) egressAdminServices(ctx context.Context, manager *webservice.Manager, all bool) ([]egressAdminService, error) {
	host := webunit.Of(manager)
	if host == nil {
		return nil, webservice.Fail(webunit.CodeUnitsUnavailable, "the service store of this deployment could not be opened")
	}
	requests, err := host.EgressRequests(ctx)
	if err != nil {
		return nil, err
	}
	names := s.accountNames()
	services := []egressAdminService{}
	for _, request := range requests {
		status, err := manager.EgressStatus(request.Service)
		if err != nil {
			continue // a unit whose service is being deleted
		}
		view := egressViewOf(status, request.Requested)
		if !all && len(view.Requested) == 0 && view.Approved == nil && view.Running == nil {
			continue
		}
		view.CanApprove = true
		services = append(services, egressAdminService{egressView: view, Unit: request.Unit, Name: request.Name, Owner: request.Owner, Account: names[request.Owner], State: manager.ServiceState(request.Service)})
	}
	return services, nil
}

type egressRestartFailure struct {
	ServiceID string `json:"service_id"`
	Name      string `json:"name"`
	Account   string `json:"account"`
	Code      string `json:"code"`
	Message   string `json:"message"`
}

func (s *Server) handleSetWebServicesEgress(w http.ResponseWriter, r *http.Request) {
	manager := s.webEgressManager(w)
	if manager == nil {
		return
	}
	var body struct {
		Enabled *bool `json:"enabled"`
	}
	if !webUnitBody(w, r, 1<<10, &body) {
		return
	}
	if body.Enabled == nil {
		writeWebServiceErr(w, http.StatusBadRequest, webservice.Fail("INVALID_REQUEST", "enabled is required"))
		return
	}
	by := callerName(r)
	who := by
	if who == "" {
		who = "the operator"
	}
	changed, err := manager.SetEgressEnabled(*body.Enabled, by)
	if err != nil {
		writeWebUnitErr(w, err)
		return
	}
	if s.opts.Logger != nil {
		s.opts.Logger.Printf("web egress: %s turned the switch %s; %d running services are started again (%s)", who, map[bool]string{true: "on", false: "off"}[*body.Enabled], len(changed), strings.Join(changed, " "))
	}
	restarted, failed := s.restartEgressServices(r, manager, changed, who)
	writeJSON(w, http.StatusOK, map[string]any{"enabled": *body.Enabled, "restarted": restarted, "failed": failed})
}

// restartEgressServices starts services again so that they get what they may
// reach now. Each is its owner's, which the administrator acts for.
func (s *Server) restartEgressServices(r *http.Request, manager *webservice.Manager, ids []string, who string) (int, []egressRestartFailure) {
	failed := []egressRestartFailure{}
	host := webunit.Of(manager)
	if len(ids) == 0 {
		return 0, failed
	}
	names := s.accountNames()
	ctx, cancel := context.WithTimeout(r.Context(), webEgressRestartWait)
	defer cancel()
	restarted := 0
	for _, id := range ids {
		var request webunit.EgressRequest
		err := webservice.Fail(webunit.CodeUnitsUnavailable, "the service store of this deployment could not be opened")
		if host != nil {
			if request, err = host.EgressRequestOfService(ctx, id); err == nil {
				_, err = host.Restart(ctx, request.Owner, request.Unit, who)
			}
		}
		if err != nil {
			refused := &webservice.Error{Code: webunit.CodeUnitsUnavailable, Message: "it could not be started again"}
			if failure, ok := err.(*webservice.Error); ok {
				refused = failure
			}
			failed = append(failed, egressRestartFailure{ServiceID: id, Name: request.Name, Account: names[request.Owner], Code: refused.Code, Message: refused.Message})
			continue
		}
		restarted++
	}
	return restarted, failed
}

func (s *Server) handleSetServiceEgress(w http.ResponseWriter, r *http.Request) {
	manager := s.webEgressManager(w)
	if manager == nil {
		return
	}
	var body struct {
		Mode    string   `json:"mode"`
		Entries []string `json:"entries"`
		// HostPorts are the ports of this machine, a line each as typed
		// (2026-12-12).
		HostPorts []string `json:"host_ports"`
		Restart   bool     `json:"restart"`
	}
	if !webUnitBody(w, r, 256<<10, &body) {
		return
	}
	host := webunit.Of(manager)
	if host == nil {
		writeWebServiceErr(w, http.StatusServiceUnavailable, webservice.Fail(webunit.CodeUnitsUnavailable, "the service store of this deployment could not be opened"))
		return
	}
	request, err := host.EgressRequestOfService(r.Context(), r.PathValue("serviceID"))
	if err != nil {
		writeWebUnitErr(w, err)
		return
	}
	var policy *webegress.Policy
	switch body.Mode {
	case webegress.ModeOff:
	case webegress.ModeList, webegress.ModeOpen:
		// Open reaches local networks as well as the internet (2026-12-12): a
		// list would add nothing to it, so none is kept; the ports of this
		// machine are kept under either.
		parsed, problems := webegress.NewApproval(body.Mode, body.Entries, body.HostPorts)
		if len(problems) > 0 {
			writeWebServiceErr(w, http.StatusUnprocessableEntity, &webservice.Error{Code: "EGRESS_INVALID", Message: problems[0].Message, Details: map[string]any{"problems": problems}})
			return
		}
		policy = &parsed
	default:
		writeWebServiceErr(w, http.StatusUnprocessableEntity, &webservice.Error{Code: "EGRESS_INVALID", Message: "the mode is off, list or open", Details: map[string]any{"problems": []webegress.Problem{{Code: webegress.ProblemMode, Message: "the mode is off, list or open"}}}})
		return
	}
	if policy != nil && !manager.EgressAvailable() {
		writeWebServiceErr(w, http.StatusConflict, webservice.Fail("FEATURE_UNAVAILABLE", "this platform cannot let services reach outside: its runner has no egress gateway"))
		return
	}
	// Without accounts there is nobody to name: the page then says only when.
	by := callerName(r)
	who := by
	if who == "" {
		who = "the operator"
	}
	status, err := manager.SetEgress(request.Service, policy, by)
	if err != nil {
		writeWebUnitErr(w, err)
		return
	}
	if s.opts.Logger != nil {
		said := webegress.ModeOff
		if policy != nil {
			said = policy.String()
		}
		s.opts.Logger.Printf("web egress: %s set what %s (%s) may reach: %s", who, request.Service, request.Name, said)
	}
	answer := struct {
		egressAdminService
		Restarted    bool              `json:"restarted"`
		RestartError *webservice.Error `json:"restart_error,omitempty"`
	}{}
	if body.Restart && status.RestartRequired {
		ctx, cancel := context.WithTimeout(r.Context(), webEgressRestartWait)
		_, err := host.Restart(ctx, request.Owner, request.Unit, who)
		cancel()
		if err != nil {
			refused, ok := err.(*webservice.Error)
			if !ok {
				refused = &webservice.Error{Code: webunit.CodeUnitsUnavailable, Message: "it could not be started again"}
			}
			answer.RestartError = refused
		} else {
			answer.Restarted = true
			if again, err := manager.EgressStatus(request.Service); err == nil {
				status = again
			}
		}
	}
	view := egressViewOf(status, request.Requested)
	view.CanApprove = true
	answer.egressAdminService = egressAdminService{egressView: view, Unit: request.Unit, Name: request.Name, Owner: request.Owner, Account: s.accountNames()[request.Owner], State: manager.ServiceState(request.Service)}
	writeJSON(w, http.StatusOK, answer)
}
