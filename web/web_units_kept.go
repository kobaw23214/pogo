package web

import (
	"net/http"
	"strings"

	"github.com/yosukeno/pogo/webservice"
	"github.com/yosukeno/pogo/webunit"
)

// What an Agent asked its owner for while nobody could be asked waits for them
// (webunit/asked.go): in the service's panel, with the versions it proposed
// then, and above the input of the conversation it was asked in, once they
// are back in it. Either place decides it.

// handleWebUnitAsks lists what waits: ?session= a conversation's, of every
// state, with the versions proposed there while nobody could be asked; or
// ?creates=1, the new services that wait to be made, of ?agent= or of every
// Agent. A service's own are listed with its requests.
func (s *Server) handleWebUnitAsks(w http.ResponseWriter, r *http.Request) {
	caller, ok := s.webUnitCaller(w, r)
	if !ok {
		return
	}
	query := r.URL.Query()
	switch {
	case query.Get("session") != "":
		session := query.Get("session")
		asks, err := caller.host.KeptAsks(r.Context(), caller.owner, webunit.AskFilter{Session: session})
		if err != nil {
			writeWebUnitErr(w, err)
			return
		}
		requests, names, err := caller.host.SessionRequests(r.Context(), caller.owner, session)
		if err != nil {
			writeWebUnitErr(w, err)
			return
		}
		rows := make([]map[string]any, 0, len(requests))
		for _, request := range requests {
			row := webUnitRequest(request)
			row["service_id"], row["name"] = request.Unit, names[request.Unit]
			rows = append(rows, row)
		}
		writeJSON(w, http.StatusOK, map[string]any{"asks": asks, "requests": rows})
	case query.Get("creates") == "1":
		asks, err := caller.host.KeptAsks(r.Context(), caller.owner, webunit.AskFilter{Creates: true, Agent: query.Get("agent")})
		if err != nil {
			writeWebUnitErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"asks": asks})
	default:
		writeWebServiceErr(w, http.StatusBadRequest, webservice.Fail(webunit.CodeInvalidArgument, "name a conversation with session, or ask for the new services with creates=1"))
	}
}

// handleDecideWebUnitAsk decides what waits: accept (with the new service's
// name as the owner changed it, or the secret's value as they typed it: that
// goes into the service's secrets and nowhere else), decline (with a reason),
// or seen, for one that is of no use any more.
func (s *Server) handleDecideWebUnitAsk(w http.ResponseWriter, r *http.Request) {
	caller, ok := s.webUnitCaller(w, r)
	if !ok {
		return
	}
	var body struct {
		Reason string `json:"reason"`
		Name   string `json:"name"`
		Value  string `json:"value"`
	}
	if !webUnitBody(w, r, 64<<10, &body) {
		return
	}
	d := webunit.AskDecision{Accept: strings.HasSuffix(r.URL.Path, "/accept"), Seen: strings.HasSuffix(r.URL.Path, "/seen"), Reason: body.Reason, Name: body.Name, Value: body.Value, By: caller.name}
	ask, err := caller.host.DecideAsk(r.Context(), caller.owner, r.PathValue("aid"), d)
	if err != nil {
		writeWebUnitErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ask": ask})
}
