package web

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	af "github.com/yosukeno/pogo/agentworkflow"
	"github.com/yosukeno/pogo/identity"
	"github.com/yosukeno/pogo/mcpclient"
	"github.com/yosukeno/pogo/taskqueue"
)

type mcpEventOwner struct {
	Scope                        *identity.Scope
	OwnerID, AccountID, Username string
}

func (s *Server) eventOwner(r *http.Request) (mcpEventOwner, error) {
	id, ok := identityFrom(r)
	if !s.multiuser() {
		if ok && (id.Scope.Valid() || id.Username != "") && !id.Local {
			return mcpEventOwner{}, ErrNotFound
		}
		return s.eventOwnerForGrant("")
	}
	if !ok || !id.Local || id.Scope != identity.LocalScope(id.Username) {
		return mcpEventOwner{}, ErrNotFound
	}
	return s.eventOwnerForGrant(id.Username)
}

// All IDs for real accounts come from the auth store. Legacy accounts acquire
// their instance ID under its write lock before a grant can refer to them.
func (s *Server) eventOwnerForGrant(username string) (mcpEventOwner, error) {
	var scope *identity.Scope
	if s.multiuser() {
		v := identity.LocalScope(username)
		scope = &v
		s.auth.mu.Lock()
		defer s.auth.mu.Unlock()
		if rec, ok := s.auth.users[username]; ok {
			if rec.EventAccountID == "" {
				previous := rec
				rec.EventAccountID = rand.Text()
				s.auth.users[username] = rec
				if err := s.auth.save(); err != nil {
					s.auth.users[username] = previous
					return mcpEventOwner{}, err
				}
			}
			return mcpEventOwner{scope, sessionResultOwnerKey(scope), rec.EventAccountID, username}, nil
		}
		if username != bootstrapUser || s.opts.Token == "" {
			return mcpEventOwner{}, ErrNotFound
		}
	} else if username != "" && username != "single-user" {
		return mcpEventOwner{}, ErrNotFound
	}
	// The bootstrap operator can exist without a users.json row. Keep this
	// identity distinct from both a real row and the single-user deployment.
	key, err := s.events.identityKey()
	if err != nil {
		return mcpEventOwner{}, err
	}
	h := hmac.New(sha256.New, key)
	h.Write([]byte("account:" + sessionResultOwnerKey(scope)))
	return mcpEventOwner{scope, sessionResultOwnerKey(scope), hex.EncodeToString(h.Sum(nil)), username}, nil
}

func (r *mcpEventRuntime) identityKey() ([]byte, error) {
	r.keyMu.Lock()
	defer r.keyMu.Unlock()
	if len(r.key) > 0 {
		return r.key, nil
	}
	dir := filepath.Join(r.s.mgr.cfg.SessionDir, "task-runs")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "mcp-events.key")
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		f, e := os.CreateTemp(dir, ".events-key-*")
		if e != nil {
			return nil, e
		}
		defer os.Remove(f.Name())
		data = make([]byte, 32)
		if _, e = rand.Read(data); e == nil {
			_, e = f.Write(data)
		}
		if e == nil {
			e = f.Sync()
		}
		ce := f.Close()
		if e == nil {
			e = ce
		}
		if e != nil {
			return nil, e
		}
		if e = os.Link(f.Name(), path); errors.Is(e, os.ErrExist) {
			data, err = os.ReadFile(path)
		} else if e == nil {
			err = syncEventDir(dir)
		} else {
			err = e
		}
	}
	if err != nil {
		return nil, err
	}
	if len(data) != 32 {
		return nil, errors.New("MCP 事件身份密钥损坏")
	}
	r.key = data
	return r.key, nil
}

func (s *Server) eventOwnerScope(scope *identity.Scope) (mcpEventOwner, error) {
	if scope == nil {
		if s.multiuser() {
			return mcpEventOwner{}, ErrNotFound
		}
		return s.eventOwnerForGrant("")
	}
	if !s.multiuser() || !scope.Valid() || scope.IsRoom() {
		return mcpEventOwner{}, ErrNotFound
	}
	username := ""
	s.auth.mu.RLock()
	for name := range s.auth.users {
		if identity.LocalScope(name) == *scope {
			username = name
			break
		}
	}
	s.auth.mu.RUnlock()
	if username == "" && *scope == identity.LocalScope(bootstrapUser) && s.opts.Token != "" {
		username = bootstrapUser
	}
	if username == "" {
		return mcpEventOwner{}, ErrNotFound
	}
	return s.eventOwnerForGrant(username)
}

func (s *Server) grantOwner(g taskqueue.MCPEventGrant) (mcpEventOwner, error) {
	var scope *identity.Scope
	if json.Unmarshal(g.Owner, &scope) != nil || sessionResultOwnerKey(scope) != g.OwnerID {
		return mcpEventOwner{}, ErrNotFound
	}
	owner, err := s.eventOwnerScope(scope)
	if err != nil {
		return mcpEventOwner{}, err
	}
	if owner.AccountID != g.AccountID {
		return mcpEventOwner{}, ErrNotFound
	}
	return owner, nil
}

func (s *Server) newMCPEventGrant(username, sourceName, identityMode string) (taskqueue.MCPEventGrant, error) {
	if err := s.events.reconcileSources(); err != nil {
		return taskqueue.MCPEventGrant{}, err
	}
	owner, err := s.eventOwnerForGrant(username)
	if err != nil {
		return taskqueue.MCPEventGrant{}, err
	}
	snapshot, _ := json.Marshal(owner.Scope)
	g := taskqueue.MCPEventGrant{Owner: snapshot, OwnerID: owner.OwnerID, AccountID: owner.AccountID, SourceName: sourceName, IdentityMode: identityMode}
	cfg, fp, err := s.resolveEventSource(owner, g)
	if err == nil && !cfg.IsEnabled() {
		return g, errEventSource
	}
	g.SourceFingerprint = fp
	return g, err
}

func (s *Server) resolveEventSource(owner mcpEventOwner, g taskqueue.MCPEventGrant) (*mcpclient.ServerConfig, string, error) {
	cfg, fp, matchedLegacy, err := s.eventSourceIdentity(owner, g)
	// A live reader may hold the pre-upgrade row across a harmless edit.
	// Trust the canonical seal only if this same active grant recorded it.
	if err == nil && !matchedLegacy && g.ID != "" && strings.HasPrefix(fp, "http-v2:") && !strings.HasPrefix(g.SourceFingerprint, "http-v2:") {
		db, e := s.mgr.taskRuns.database(false)
		if e != nil {
			return nil, "", e
		}
		if db != nil {
			fresh, e := db.MCPEventGrant(g.ID)
			if e != nil {
				return nil, "", e
			}
			matchedLegacy = !fresh.Revoked && fresh.SourceFingerprint == fp
		}
	}
	if matchedLegacy {
		fp = g.SourceFingerprint
	}
	return cfg, fp, err
}

func (s *Server) eventSourceIdentity(owner mcpEventOwner, g taskqueue.MCPEventGrant) (*mcpclient.ServerConfig, string, bool, error) {
	sources, err := s.mgr.loadMCPServerConfigs()
	if err != nil {
		return nil, "", false, errors.New("MCP 来源配置暂不可读取")
	}
	base := sources[g.SourceName]
	if base == nil || base.Transport == "sse" {
		return nil, "", false, errEventSource
	}
	c := *base
	c.Headers = maps.Clone(base.Headers)
	for k := range c.Headers {
		k = strings.ToLower(k)
		if strings.HasPrefix(k, "mcp-") || k == "last-event-id" || k == "content-type" || k == "accept" || k == "host" || k == "proxy-authorization" {
			return nil, "", false, errEventSource
		}
	}
	switch g.IdentityMode {
	case "account":
		if owner.Scope == nil || c.URL == "" {
			return nil, "", false, errEventSource
		}
		// Account-scoped streams may inherit presentation headers only. An
		// arbitrary X-API-Key, Cookie or tenant-routing header is an identity.
		for k := range c.Headers {
			if !strings.EqualFold(k, "Accept-Language") && !strings.EqualFold(k, "User-Agent") {
				return nil, "", false, errEventSource
			}
		}
		s.auth.mu.RLock()
		rec := s.auth.users[owner.Username]
		tok := rec.MCPTokens[g.SourceName]
		s.auth.mu.RUnlock()
		if tok == "" || rec.EventAccountID != owner.AccountID {
			return nil, "", false, errEventSource
		}
		c.BearerToken, c.BearerTokenEnv = tok, ""
	case "operator":
		// Explicitly delegated service identity. Use an account-specific
		// working directory for stdio even when the executable is shared.
		if c.Command != "" {
			launchBase, e := filepath.Abs(base.Cwd)
			if e != nil {
				return nil, "", false, e
			}
			if !filepath.IsAbs(c.Command) && strings.ContainsAny(c.Command, `/\`) {
				c.Command = filepath.Join(launchBase, c.Command)
			}
			c.Args = append([]string(nil), base.Args...)
			for i, arg := range c.Args {
				// Resolve explicit relative paths against the original launch
				// directory. Plain option values and package identifiers stay literal.
				if strings.HasPrefix(filepath.ToSlash(arg), "./") || strings.HasPrefix(filepath.ToSlash(arg), "../") {
					c.Args[i] = filepath.Join(launchBase, arg)
				}
			}
			sum := sha256.Sum256([]byte(g.SourceName + "\000" + owner.AccountID))
			c.Cwd = filepath.Join(s.mgr.cfg.SessionDir, "task-runs", "mcp-event-sources", hex.EncodeToString(sum[:12]))
		}
	default:
		return nil, "", false, errEventSource
	}
	key, err := s.events.identityKey()
	if err != nil {
		return nil, "", false, err
	}
	// Seal the effective authorization separately from unrelated tool-catalog
	// settings. A changed opaque static credential cannot prove the same principal.
	headers := maps.Clone(c.Headers)
	for k, v := range headers {
		headers[k] = os.ExpandEnv(v)
	}
	env := maps.Clone(c.Env)
	for k, v := range env {
		env[k] = os.ExpandEnv(v)
	}
	token := c.BearerToken
	if c.BearerTokenEnv != "" {
		token = os.Getenv(c.BearerTokenEnv)
		if token == "" {
			return nil, "", false, errEventSource
		}
	}
	digest := func(transport string) string {
		h := hmac.New(sha256.New, key)
		json.NewEncoder(h).Encode([]any{g.SourceName, g.IdentityMode, owner.AccountID, c.Command, c.Args, c.URL, transport, base.Cwd, c.Cwd, headers, env, token})
		return hex.EncodeToString(h.Sum(nil))
	}
	if c.URL == "" {
		return &c, digest(c.Transport), false, nil
	}
	// For HTTP, freeze what the peer uses to route or authenticate requests.
	// Process launch parameters are never sent over this transport.
	endpoint, e := url.Parse(c.URL)
	if e != nil {
		return nil, "", false, errEventSource
	}
	hostname := endpoint.Hostname()
	if !strings.Contains(hostname, ":") {
		hostname = strings.ToLower(hostname)
	}
	port := endpoint.Port()
	if port == "443" && endpoint.Scheme == "https" || port == "80" && endpoint.Scheme == "http" {
		port = ""
	}
	endpoint.Host = hostname
	if port != "" {
		endpoint.Host = net.JoinHostPort(hostname, port)
	} else if strings.Contains(hostname, ":") {
		endpoint.Host = "[" + hostname + "]"
	}
	if endpoint.Path == "" {
		endpoint.Path = "/"
	}
	endpoint.Fragment, endpoint.RawFragment = "", ""
	identityHeaders := map[string]string{}
	for name, value := range headers {
		name = strings.ToLower(name)
		if name == "accept-language" || name == "user-agent" {
			continue
		}
		value = strings.Trim(value, " \t")
		if other, ok := identityHeaders[name]; ok && other != value {
			return nil, "", false, errEventSource
		}
		identityHeaders[name] = value
	}
	if token != "" {
		if _, conflict := identityHeaders["authorization"]; conflict {
			return nil, "", false, errEventSource
		}
		identityHeaders["authorization"] = strings.Trim("Bearer "+token, " \t")
	}
	h := hmac.New(sha256.New, key)
	_ = json.NewEncoder(h).Encode([]any{g.SourceName, g.IdentityMode, owner.AccountID, endpoint.String(), identityHeaders})
	fp := "http-v2:" + hex.EncodeToString(h.Sum(nil))
	legacy := g.SourceFingerprint != "" && !strings.HasPrefix(g.SourceFingerprint, "http-v2:") && (digest("") == g.SourceFingerprint || digest("streamable") == g.SourceFingerprint)
	return &c, fp, legacy, nil
}

var errEventSource = errors.New("事件来源或上游身份授权不可用")

// errEventVersionMoved: the workflow has an enabled version, but not the one
// the binding was saved with. It is still a conflict to every caller; the
// account is told to rebind, not to enable a version that already is enabled.
var errEventVersionMoved = fmt.Errorf("%w: the workflow enabled another version", taskqueue.ErrConflict)

func (s *Server) eventTarget(owner mcpEventOwner, aid, wid, version string) (studioAgent, af.Definition, error) {
	a, d, err := s.eventPublishedTarget(owner, aid, wid, version)
	if err == nil && d.EffectiveStartMode() != af.StartDataflow {
		err = taskqueue.ErrConflict
	}
	return a, d, err
}

func (s *Server) eventPublishedTarget(owner mcpEventOwner, aid, wid, version string) (studioAgent, af.Definition, error) {
	a, ok := s.mgr.studio.get(aid)
	if !ok || a.Deleted || a.Status != "ready" || !s.mgr.studioNativeSelected(a, "agent_workflow_run") {
		return studioAgent{}, af.Definition{}, ErrNotFound
	}
	if key, super := s.mgr.studio.superOwnerKey(aid); super && key != owner.OwnerID {
		return studioAgent{}, af.Definition{}, ErrNotFound
	}
	db, err := s.mgr.taskRuns.database(false)
	if err != nil {
		return a, af.Definition{}, err
	}
	if db == nil {
		return a, af.Definition{}, ErrNotFound
	}
	d, err := db.AWGet(owner.OwnerID, aid, wid)
	if err != nil {
		return a, d, err
	}
	if d.Deleted || d.Archived || d.EnabledVersion == "" {
		return a, d, taskqueue.ErrConflict
	}
	if version != "" && d.EnabledVersion != version {
		return a, d, errEventVersionMoved
	}
	d, err = db.AWVersion(owner.OwnerID, aid, wid, d.EnabledVersion)
	return a, d, err
}

// Run origins survive all later retry and confirmation segments. Revoking an
// intake switch leaves accepted runs alone. Source/owner revocation does not.
func (m *Manager) eventRunAllowed(db *taskqueue.Store, scope *identity.Scope, runID string, execute bool) error {
	origin, err := db.MCPEventRunOrigin(runID)
	if errors.Is(err, taskqueue.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	m.mu.Lock()
	r := m.eventRuntime
	m.mu.Unlock()
	if r == nil || origin.OwnerID != sessionResultOwnerKey(scope) {
		return ErrNotFound
	}
	g, err := db.MCPEventGrant(origin.GrantID)
	if err != nil {
		return err
	}
	account, err := r.s.grantOwner(g)
	if err != nil || account.AccountID != origin.AccountID {
		return ErrNotFound
	}
	if execute {
		if g.Revoked {
			return errEventSource
		}
		_, fp, err := r.s.resolveEventSource(account, g)
		// A transient config read failure blocks new intake. It does not
		// revoke the already admitted Run's durable execution grant.
		if errors.Is(err, errEventSource) || err == nil && fp != g.SourceFingerprint {
			return errEventSource
		}
	}
	return nil
}

// Extra session checks are needed only when an account name was reused. A
// newly created instance must not inherit conversations of the old event runs.
func (s *Server) hasOldEventAccount(scope identity.Scope) (bool, error) {
	if s.events == nil {
		return false, nil
	}
	db, e := s.mgr.taskRuns.database(false)
	if db == nil || e != nil {
		return false, e
	}
	// Most accounts don't have an Events grant. This read does not create an
	// account instance ID or write the users file for an ordinary session list.
	var account string
	s.auth.mu.RLock()
	for username, rec := range s.auth.users {
		if identity.LocalScope(username) == scope {
			account = rec.EventAccountID
			break
		}
	}
	s.auth.mu.RUnlock()
	return db.MCPEventHasPreviousAccount(sessionResultOwnerKey(&scope), account)
}
func (s *Server) eventSessionVisible(scope identity.Scope, sid string) bool {
	marker := s.mgr.agentWorkflowMarker(sid)
	if marker == nil {
		return true
	}
	db, e := s.mgr.taskRuns.database(false)
	return e == nil && db != nil && s.mgr.eventRunAllowed(db, &scope, marker.RunID, false) == nil
}
