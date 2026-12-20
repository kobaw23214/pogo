package web

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/yosukeno/pogo/webservice"
	"github.com/yosukeno/pogo/webunit"
)

const (
	workspacePreviewCookie = "pogo_workspace_preview"
	workspacePreviewPath   = "/_pogo/workspace/"
)

func isWorkspacePreviewCheck(r *http.Request) bool {
	if r.Method != http.MethodGet {
		return false
	}
	id, ok := strings.CutPrefix(r.URL.Path, "/api/web-service-previews/")
	if !ok {
		return false
	}
	id, ok = strings.CutSuffix(id, "/authorize")
	return ok && validWorkspacePreviewID(id)
}

func validWorkspacePreviewID(id string) bool {
	if len(id) != 35 || !strings.HasPrefix(id, "wp_") {
		return false
	}
	for _, b := range id[3:] {
		if !(b >= '0' && b <= '9' || b >= 'a' && b <= 'f') {
			return false
		}
	}
	return true
}

// Navigation from a token-login tab cannot add the account's Authorization
// header. Give the browser a path-scoped credential that only this check accepts.
type previewNavigation struct {
	User       string `json:"u,omitempty"`
	Instance   string `json:"i,omitempty"`
	Issued     int64  `json:"t"`
	Deployment bool   `json:"d,omitempty"`
}

func previewNavigationMAC(key, payload string) []byte {
	h := hmac.New(sha256.New, []byte(key))
	h.Write([]byte("pogo-workspace-preview/v1\n" + payload))
	return h.Sum(nil)
}

func (s *Server) grantWorkspacePreviewOnKey(w http.ResponseWriter, r *http.Request) {
	if s.mgr.cfg.WebServices == nil || !s.mgr.cfg.WebServices.Capabilities().Has(webservice.FeatureWorkspacePreview) {
		return
	}
	s.writeWorkspacePreviewCookie(w, r, time.Now())
}

func (s *Server) writeWorkspacePreviewCookie(w http.ResponseWriter, r *http.Request, now time.Time) {
	key, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || key == "" {
		return
	}
	user, ok := s.keyAccount(key)
	if !ok {
		return
	}
	grant := previewNavigation{User: user, Issued: now.UnixMilli(), Deployment: key == s.opts.Token}
	if s.multiuser() {
		s.auth.mu.RLock()
		grant.Instance = s.auth.users[user].EventAccountID
		s.auth.mu.RUnlock()
	} else {
		grant.User = ""
	}
	encoded, err := json.Marshal(grant)
	if err != nil {
		return
	}
	payload := base64.RawURLEncoding.EncodeToString(encoded)
	http.SetCookie(w, &http.Cookie{Name: workspacePreviewCookie, Path: workspacePreviewPath,
		Value:    payload + "." + base64.RawURLEncoding.EncodeToString(previewNavigationMAC(key, payload)),
		HttpOnly: true, SameSite: http.SameSiteStrictMode, Secure: r.TLS != nil})
}

func (s *Server) workspacePreviewCaller(r *http.Request) (requestIdentity, bool) {
	if r.URL.Query().Has("token") {
		return requestIdentity{}, false
	}
	// A tab using an access key may also carry an older password login.
	// Use its explicit credential first, then its restricted navigation
	// cookie. A fresh password login clears the navigation cookie below.
	if r.Header.Get("Authorization") != "" {
		return s.authenticate(r)
	}
	if caller, ok := s.workspaceNavigationUser(r); ok {
		return caller, true
	}
	return s.authenticate(r)
}

func clearWorkspacePreviewCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{Name: workspacePreviewCookie, Path: workspacePreviewPath, HttpOnly: true, MaxAge: -1, SameSite: http.SameSiteStrictMode})
}

func (s *Server) workspaceNavigationUser(r *http.Request) (requestIdentity, bool) {
	c, err := r.Cookie(workspacePreviewCookie)
	if err != nil || len(c.Value) > 2048 {
		return requestIdentity{}, false
	}
	payload, sig, ok := strings.Cut(c.Value, ".")
	if !ok {
		return requestIdentity{}, false
	}
	data, err := base64.RawURLEncoding.DecodeString(payload)
	var grant previewNavigation
	if err != nil || json.Unmarshal(data, &grant) != nil {
		return requestIdentity{}, false
	}
	mac, err := base64.RawURLEncoding.DecodeString(sig)
	now := time.Now()
	if err != nil || grant.Issued > now.UnixMilli() || grant.Issued < now.Add(-sessionTTL).UnixMilli() {
		return requestIdentity{}, false
	}
	var key string
	if s.multiuser() {
		s.auth.mu.RLock()
		rec, exists := s.auth.users[grant.User]
		s.auth.mu.RUnlock()
		if grant.User == "" || (!exists && grant.User != bootstrapUser) || grant.Instance != rec.EventAccountID || grant.Issued < rec.SessionsFrom {
			return requestIdentity{}, false
		}
		key = rec.Token
		if grant.Deployment && grant.User != bootstrapUser {
			return requestIdentity{}, false
		}
	} else if grant.User != "" || !grant.Deployment {
		return requestIdentity{}, false
	}
	if grant.Deployment {
		key = s.opts.Token
	}
	if key == "" || !hmac.Equal(mac, previewNavigationMAC(key, payload)) {
		return requestIdentity{}, false
	}
	if s.multiuser() {
		return s.localIdentity(grant.User), true
	}
	return requestIdentity{}, true
}

func (s *Server) handleAuthorizeWorkspacePreview(w http.ResponseWriter, r *http.Request) {
	if grant, ok := r.Context().Value(agentPreviewGrantKey{}).(agentPreviewGrant); ok {
		s.authorizeAgentPreview(w, r, grant)
		return
	}
	if _, ok := identityFrom(r); !ok || !isWorkspacePreviewCheck(r) {
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	caller, ok := s.webUnitCaller(w, r)
	if !ok {
		return
	}
	view, err := caller.host.AuthorizeWorkspacePreview(s.webUnitEditContext(r, caller), caller.owner, r.PathValue("previewID"), r.URL.Query().Get("touch") == "1")
	if err != nil {
		writeWebUnitErr(w, err)
		return
	}
	w.Header().Set("X-Pogo-Preview-Generation", strconv.Itoa(view.Generation))
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleWorkspacePreview(w http.ResponseWriter, r *http.Request) {
	caller, ok := s.webUnitCaller(w, r)
	if !ok {
		return
	}
	if s.opts.Token == "" && !s.multiuser() || !s.mgr.cfg.WebServices.Capabilities().Has(webservice.FeatureWorkspacePreview) {
		writeWebUnitErr(w, webservice.Fail("FEATURE_UNAVAILABLE", "private workspace previews require sign-in and a compatible runner and gateway"))
		return
	}
	var result webunit.PreviewView
	var err error
	status := http.StatusOK
	id := r.PathValue("id")
	if r.Method == http.MethodGet {
		q := r.URL.Query()
		work, _, ok := s.workspaceWork(w, r, caller, q.Get("session_id"), "")
		if !ok {
			return
		}
		result, err = caller.host.WorkspacePreview(s.webUnitEditContext(r, caller), work, id, q.Get("project_root"))
	} else {
		var req workspaceRequest
		if !webUnitBody(w, r, 8<<10, &req) {
			return
		}
		ctx, work, _, release, ok := s.workspaceOperation(w, r, caller, req)
		if !ok {
			return
		}
		defer release()
		if r.Method == http.MethodPost {
			result, err = caller.host.OpenWorkspacePreview(ctx, work, id, req.Root)
			status = http.StatusAccepted
		} else {
			result, err = caller.host.StopWorkspacePreview(ctx, work, id, req.Root)
		}
	}
	if err != nil {
		writeWebUnitErr(w, err)
		return
	}
	s.grantWorkspacePreviewOnKey(w, r)
	response := struct {
		webunit.PreviewView
		URL string `json:"preview_url,omitempty"`
	}{PreviewView: result}
	if result.Ready && validWorkspacePreviewID(result.PreviewID) {
		response.URL = workspacePreviewPath + result.PreviewID + "/"
	}
	writeJSON(w, status, response)
}
