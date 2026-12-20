package web

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/yosukeno/pogo/webunit"
)

// An Agent's native browser has no account and cannot sign in. The address an
// Agent is given for a preview (web_units_agent.go) leads it here once: the
// server checks what it signed into the address and gives the browser a cookie
// for that one preview's path, which the gateway passes on when it asks
// whether to serve a request (handleAuthorizeWorkspacePreview). The cookie lets
// in one start of one preview, for the Agent it was given to, for 30 minutes at
// most; a person's own navigation cookie is never one of these.

const (
	agentPreviewTTL = 30 * time.Minute
	// agentPreviewMark begins an Agent's ticket; a person's navigation grant
	// (previewNavigation) is base64 and never does.
	agentPreviewMark = "a."
	agentPreviewPath = "/api/web-service-previews/"
)

// agentPreviewGrant is what a ticket says: the preview and the start of it,
// the Agent, and until when.
type agentPreviewGrant struct {
	Preview string `json:"p"`
	Epoch   int    `json:"e"`
	Agent   string `json:"g"`
	Expires int64  `json:"x"`
}

type agentPreviewGrantKey struct{}

func (s *Server) agentPreviewRoutes() {
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return // no key, no address: an Agent is told browser_url null
	}
	s.agentPreviewKey = key
	s.mgr.agentPreviewsViewable = func() bool { return s.opts.Token != "" || s.multiuser() }
	s.mgr.agentPreviewEntry = func(id string, epoch int, agent string) string {
		ticket := s.agentPreviewTicket(id, epoch, agent, time.Now())
		if ticket == "" || s.opts.Token == "" && !s.multiuser() {
			return ""
		}
		return agentPreviewPath + id + "/enter?k=" + url.QueryEscape(ticket)
	}
	s.mux.HandleFunc("GET "+agentPreviewPath+"{previewID}/enter", s.handleAgentPreviewEntry)
	s.mux.HandleFunc("GET /api/web-units/{id}/previews", s.handleUnitPreviews)
	s.mux.HandleFunc("DELETE /api/web-units/{id}/previews/{previewID}", s.handleUnitPreviews)
}

func (s *Server) agentPreviewMAC(payload string) []byte {
	h := hmac.New(sha256.New, s.agentPreviewKey)
	h.Write([]byte("pogo-agent-preview/v1\n" + payload))
	return h.Sum(nil)
}

func (s *Server) agentPreviewTicket(id string, epoch int, agent string, now time.Time) string {
	if len(s.agentPreviewKey) == 0 || !validWorkspacePreviewID(id) || agent == "" {
		return ""
	}
	payload, err := json.Marshal(agentPreviewGrant{Preview: id, Epoch: epoch, Agent: agent, Expires: now.Add(agentPreviewTTL).UnixMilli()})
	if err != nil {
		return ""
	}
	encoded := base64.RawURLEncoding.EncodeToString(payload)
	return agentPreviewMark + encoded + "." + base64.RawURLEncoding.EncodeToString(s.agentPreviewMAC(encoded))
}

// readAgentPreviewTicket is what a ticket for a preview says, when this server
// signed it, it has not expired, and it is for that preview.
func (s *Server) readAgentPreviewTicket(ticket, id string, now time.Time) (agentPreviewGrant, bool) {
	rest, marked := strings.CutPrefix(ticket, agentPreviewMark)
	payload, sig, signed := strings.Cut(rest, ".")
	if !marked || !signed || len(ticket) > 1024 || len(s.agentPreviewKey) == 0 {
		return agentPreviewGrant{}, false
	}
	mac, err := base64.RawURLEncoding.DecodeString(sig)
	if err != nil || !hmac.Equal(mac, s.agentPreviewMAC(payload)) {
		return agentPreviewGrant{}, false
	}
	data, err := base64.RawURLEncoding.DecodeString(payload)
	var grant agentPreviewGrant
	if err != nil || json.Unmarshal(data, &grant) != nil || grant.Preview != id || !validWorkspacePreviewID(id) || grant.Agent == "" ||
		now.UnixMilli() >= grant.Expires || grant.Expires > now.Add(agentPreviewTTL).UnixMilli() {
		return agentPreviewGrant{}, false
	}
	return grant, true
}

func isAgentPreviewEntry(r *http.Request) bool {
	id, ok := strings.CutPrefix(r.URL.Path, agentPreviewPath)
	if r.Method != http.MethodGet || !ok {
		return false
	}
	id, ok = strings.CutSuffix(id, "/enter")
	return ok && validWorkspacePreviewID(id)
}

// agentPreviewCookie is the grant an Agent's native browser carries for the
// preview a gateway asks about.
func (s *Server) agentPreviewCookie(r *http.Request) (agentPreviewGrant, bool) {
	c, err := r.Cookie(workspacePreviewCookie)
	if err != nil || !strings.HasPrefix(c.Value, agentPreviewMark) {
		return agentPreviewGrant{}, false
	}
	id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, agentPreviewPath), "/authorize")
	return s.readAgentPreviewTicket(c.Value, id, time.Now())
}

// handleAgentPreviewEntry gives the native browser that brings a ticket the
// cookie for its preview, and sends it there.
func (s *Server) handleAgentPreviewEntry(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("Referrer-Policy", "no-referrer")
	id, ticket, now := r.PathValue("previewID"), r.URL.Query().Get("k"), time.Now()
	grant, ok := s.readAgentPreviewTicket(ticket, id, now)
	host := webunit.Of(s.mgr.cfg.WebServices)
	if ok && host != nil {
		_, err := host.AuthorizeAgentPreview(r.Context(), id, grant.Epoch, grant.Agent, false)
		ok = err == nil
	}
	if !ok {
		http.Error(w, "This preview address has expired, or the preview stopped. Ask for its address again.", http.StatusNotFound)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: workspacePreviewCookie, Value: ticket, Path: workspacePreviewPath + id + "/",
		MaxAge: max(1, int(time.UnixMilli(grant.Expires).Sub(now).Seconds())), HttpOnly: true, SameSite: http.SameSiteStrictMode, Secure: r.TLS != nil})
	http.Redirect(w, r, workspacePreviewPath+id+"/", http.StatusSeeOther)
}

// authorizeAgentPreview answers the gateway about a request of an Agent's
// native browser.
func (s *Server) authorizeAgentPreview(w http.ResponseWriter, r *http.Request, grant agentPreviewGrant) {
	w.Header().Set("Cache-Control", "no-store")
	host := webunit.Of(s.mgr.cfg.WebServices)
	if host == nil || !isWorkspacePreviewCheck(r) {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	view, err := host.AuthorizeAgentPreview(r.Context(), r.PathValue("previewID"), grant.Epoch, grant.Agent, r.URL.Query().Get("touch") == "1")
	if err != nil {
		writeWebUnitErr(w, err)
		return
	}
	w.Header().Set("X-Pogo-Preview-Generation", strconv.Itoa(view.Generation))
	w.WriteHeader(http.StatusNoContent)
}

// handleUnitPreviews lists the previews of a service's copies that run for
// the caller, and stops one: the service's page shows them.
func (s *Server) handleUnitPreviews(w http.ResponseWriter, r *http.Request) {
	caller, ok := s.webUnitCaller(w, r)
	if !ok {
		return
	}
	ctx, id := s.webUnitEditContext(r, caller), r.PathValue("id")
	if r.Method == http.MethodDelete {
		if err := caller.host.StopUnitPreview(ctx, caller.owner, id, r.PathValue("previewID")); err != nil {
			writeWebUnitErr(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	previews, err := caller.host.UnitPreviews(ctx, caller.owner, id)
	if err != nil {
		writeWebUnitErr(w, err)
		return
	}
	// Which conversation an Agent's preview is in, by its name: one that ran
	// lately is in memory, and nothing is read from disk for a list.
	for i := range previews {
		if p := &previews[i]; p.Session != "" {
			p.SessionTitle = s.mgr.loadedSessionTitle(p.Session)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"previews": previews})
}

// A shared answer must not hand anyone the way into a preview, short as it
// lives: the ticket is cut out of the address, which then leads nowhere.
var agentPreviewEntryTicket = regexp.MustCompile(`(/api/web-service-previews/wp_[0-9a-f]{32}/enter)\?k=[A-Za-z0-9._%-]+`)

func redactAgentPreviewEntries(text string) string {
	return agentPreviewEntryTicket.ReplaceAllString(text, "$1")
}

// redactSharedAddresses takes out of a shared answer every address that lets
// someone into a website or a preview.
func (s *Server) redactSharedAddresses(text string) string {
	return redactAgentPreviewEntries(s.mgr.cfg.WebServices.RedactPreviewURLs(text))
}

// loadedSessionTitle is what a conversation that is in memory is called, ""
// for one that is not, or has no name yet.
func (m *Manager) loadedSessionTitle(id string) string {
	m.mu.Lock()
	sess, ok := m.sessions[id]
	m.mu.Unlock()
	if !ok || sess == nil {
		return ""
	}
	return sessionTitleOf(sess)
}
