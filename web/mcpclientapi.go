package web

// MCP client configuration API: GET/PUT /api/mcp, GET /api/mcp/status and /api/mcp/tools,
// POST /api/mcp/probe and POST /api/mcp/reconnect — the editing surface for mcp.json, the file that
// connects this agent to *other* MCP servers (mcpclient/). Not to be confused
// with the bare /mcp route, which is the opposite direction: other agents
// connecting to this one.
//
// mcpclient owns the file and its semantics; this file only adapts them to
// HTTP, and it follows prefsapi's one rule: a config file that cannot be read
// never blocks the editor — GET reports the error alongside an empty config,
// and PUT (which validates, then reconciles the pool) is also how a broken
// file gets fixed. Same trust bar as the rest of /api: the token holder can
// already point bash at any host.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/yosukeno/pogo/mcpclient"
)

// mcpPath is where this server's mcp.json lives: the store wired in serveWeb,
// with mcpclient.Path() as the same default the CLI resolves.
func (s *Server) mcpPath() string {
	if s.opts.MCPClientStore != "" {
		return s.opts.MCPClientStore
	}
	return mcpclient.Path()
}

// mcpView is what GET /api/mcp answers: the file's raw content beside the
// pool's live per-server status and the server side's effective state
// (mcpserve.go). load_error carries the parse failure when the file will not
// load — the dialog renders the section anyway (with an empty config to
// edit), because a broken file is precisely when the user needs the editor.
type mcpView struct {
	Path      string             `json:"path"`
	Config    mcpclient.Config   `json:"config"`
	LoadError string             `json:"load_error,omitempty"`
	Status    []mcpclient.Status `json:"status"`
	// ServerState is the MCP server side's effective configuration. Absent
	// only when the layer is absent too (no store, no static options — a
	// test arrangement, never production).
	ServerState *ServeState `json:"server_state,omitempty"`
	// ServeCatalog is the picker inventory for the server side's exposure:
	// the builtin agent_* tools, the skill manifest tools, and every pooled
	// server's tools under the <server>.<tool> names a forwarding whitelist
	// entry would match. Same presence rule as ServerState.
	ServeCatalog *mcpServeCatalog `json:"serve_catalog,omitempty"`
}

// mcpServeCatalog is serve_catalog's shape: four families, each row named
// exactly as tools/list and include_tools know it, so the whitelist editor
// ticks rows instead of typing strings.
type mcpServeCatalog struct {
	Builtin []mcpServeBuiltinTool `json:"builtin"`
	Skills  []mcpServeSkillTool   `json:"skills"`
	Servers []mcpServeServer      `json:"servers"`
	Runtime []mcpServeRuntimePkg  `json:"runtime"`
}

type mcpServeBuiltinTool struct {
	Name  string `json:"name"`
	Title string `json:"title,omitempty"`
}

type mcpServeSkillTool struct {
	Name       string `json:"name"`
	Title      string `json:"title,omitempty"`
	Registered bool   `json:"registered"`
}

// mcpServeRuntimePkg is one installed runtime Skill package as the picker
// lists it: identity and state, plus one row per contract tool the package
// exposes under its skill_* name once whitelisted. Revoked versions keep
// their row (state says so, tools is empty), like a disconnected server's.
type mcpServeRuntimePkg struct {
	ID          string                `json:"id"`
	Name        string                `json:"name"`
	PackageName string                `json:"package_name"`
	Version     string                `json:"version"`
	State       string                `json:"state"`
	Tools       []mcpServeRuntimeTool `json:"tools"`
}

// mcpServeRuntimeTool is one contract's tool row: name is the exposed
// skill_* name an include_tools entry matches, contract the honest identity.
type mcpServeRuntimeTool struct {
	Name            string `json:"name"`
	Contract        string `json:"contract"`
	Description     string `json:"description,omitempty"`
	ReadOnly        bool   `json:"read_only"`
	FileInputs      bool   `json:"file_inputs"`
	WritesArtifacts bool   `json:"writes_artifacts"`
}

type mcpServeServer struct {
	Name      string               `json:"name"`
	State     string               `json:"state"`
	LastError string               `json:"last_error,omitempty"`
	Tools     []mcpServeForwardRow `json:"tools"`
}

// mcpServeForwardRow is one external tool as this server would forward it:
// name is the exposed <server>.<tool> form an include_tools entry matches,
// remote the name the owning server knows the tool by.
type mcpServeForwardRow struct {
	Name        string `json:"name"`
	Remote      string `json:"remote"`
	Title       string `json:"title,omitempty"`
	Description string `json:"description,omitempty"`
	ReadOnly    bool   `json:"read_only,omitempty"`
}

func (s *Server) mcpSnapshot() mcpView {
	v := mcpView{Path: s.mcpPath(), Status: s.mcpStatus()}
	c, err := mcpclient.Load(v.Path)
	if err != nil {
		// A file that fails validation says why by quoting the entry at
		// fault, and the quote can be an address with a token in it.
		v.LoadError = mcpSecrets(storedMCP(v.Path)).Apply(err.Error())
	} else {
		// A view is for a browser: saved tokens and the like go out as their
		// stand-in (secretmask.go).
		v.Config = maskMCP(c)
	}
	if s.mcp != nil {
		st := s.mcp.serveState()
		v.ServerState = &st
		v.ServeCatalog = s.mcp.serveCatalog()
	}
	return v
}

// mcpStatus is the pool's per-server projection; an absent pool (the feature
// off) is an empty list, not an error — the file is still editable.
func (s *Server) mcpStatus() []mcpclient.Status {
	status := []mcpclient.Status{}
	if s.mgr.mcpPool != nil {
		if _, _, st := s.mgr.mcpPool.Snapshot(); st != nil {
			status = st
		}
	}
	// Accounts with their own credentials surface their pools alongside the
	// shared ones, prefixed by owner (see ownerMCPStatus).
	return append(status, s.mgr.ownerMCPStatus()...)
}

func (s *Server) handleGetMCPClient(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.mcpSnapshot())
}

func (s *Server) handleMCPClientStatus(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"status": s.mcpStatus()})
}

// The editor's connection rows describe the shared pool. Using the caller's
// session catalog here could select or even create an account-specific pool.
func (s *Server) handleMCPClientTools(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	q, err := url.ParseQuery(r.URL.RawQuery)
	name := strings.TrimSpace(q.Get("name"))
	if err != nil || len(q) != 1 || len(q["name"]) != 1 || name == "" {
		writeErr(w, http.StatusBadRequest, errors.New("expected a single MCP connection name"))
		return
	}
	if pool := s.mgr.mcpPool; pool != nil {
		if catalogs := pool.Catalogs(map[string]bool{name: true}); len(catalogs) == 1 {
			entry := mcpServerEntryOf(catalogs[0])
			for i, t := range entry.Tools {
				entry.Tools[i].InputSchema = mcpDisplaySchema(t.InputSchema)
			}
			// Include the freshness flag even when false, keeping /api/tools'
			// existing omission of that value intact.
			writeJSON(w, http.StatusOK, struct {
				mcpServerEntry
				CatalogStale bool `json:"catalog_stale"`
			}{entry, entry.CatalogStale})
			return
		}
	}
	writeErr(w, http.StatusNotFound, errors.New("MCP connection not found"))
}

// mcpDisplaySchema keeps just the fields shown by the connection inspector.
// Tool-supplied defaults, examples, enum values and nested schemas can contain
// private data. The full schema stays available to existing tool consumers.
func mcpDisplaySchema(schema map[string]any) map[string]any {
	properties := map[string]any{}
	raw, _ := schema["properties"].(map[string]any)
	for name, value := range raw {
		param, _ := value.(map[string]any)
		fields := map[string]any{}
		if typ := mcpDisplayType(param["type"]); typ != nil {
			fields["type"] = typ
		}
		if desc, ok := param["description"].(string); ok {
			fields["description"] = desc
		}
		properties[name] = fields
	}
	out := map[string]any{"properties": properties}
	if typ := mcpDisplayType(schema["type"]); typ != nil {
		out["type"] = typ
	}
	if list, ok := schema["required"].([]any); ok {
		names := make([]string, 0, len(list))
		for _, item := range list {
			if name, ok := item.(string); ok && properties[name] != nil {
				names = append(names, name)
			}
		}
		out["required"] = names
	}
	return out
}

func mcpDisplayType(value any) any {
	valid := func(v any) bool {
		switch v {
		case "null", "boolean", "object", "array", "number", "integer", "string":
			return true
		}
		return false
	}
	if valid(value) {
		return value
	}
	if list, ok := value.([]any); ok && len(list) > 0 {
		for _, v := range list {
			if !valid(v) {
				return nil
			}
		}
		return list
	}
	return nil
}

// handleSaveMCPClient replaces mcp.json wholesale. Decoding is strict for the
// same reason the file load is — this file names commands to run and hosts to
// call, so an unknown field is a misspelling the user believes is in effect
// (config/file.go's stance). The saved configuration reconciles into the pool
// immediately; connections are the pool's background business, so the answer
// does not wait on them — status shows the new servers as connecting.
func (s *Server) handleSaveMCPClient(w http.ResponseWriter, r *http.Request) {
	rawBody, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	var c mcpclient.Config
	dec := json.NewDecoder(bytes.NewReader(rawBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("invalid mcp.json: %w", err))
		return
	}
	// What came in as a stand-in for a saved secret gets the saved value back
	// before validation; a stand-in with nothing saved behind it is an error
	// rather than a token of eight asterisks.
	if err := restoreMCP(&c, storedMCP(s.mcpPath())); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	// From here on c holds the real values, and a message about it may quote
	// one (a URL that fails validation is quoted whole).
	secrets := mcpSecrets(c)
	if err := c.Validate(); err != nil {
		writeErr(w, http.StatusBadRequest, errors.New(secrets.Apply(err.Error())))
		return
	}
	if s.events != nil {
		if err := s.events.prepareSourceEdit(); err != nil {
			writeErr(w, http.StatusServiceUnavailable, errors.New("MCP 事件授权暂不可读取"))
			return
		}
	}
	if err := mcpclient.Save(s.mcpPath(), c); err != nil {
		writeErr(w, http.StatusInternalServerError, errors.New(secrets.Apply(err.Error())))
		return
	}
	// The conns Reconcile spawns derive their lifetime from this context, so
	// it cannot be the request's — a conn parented on r.Context() would die
	// with the response that created it. The pool's own Close (Manager.Close,
	// at server shutdown) is their deadline instead.
	// ReconcileMCP fans the new base out to the shared pool and every
	// per-account pool, so an editor save reaches all owners at once.
	s.mgr.ReconcileMCP(context.Background(), c)

	// The server section hot-applies: enabled, token and policy take effect
	// on the next request; the caps are construction-fixed, and serveState
	// flags their drift as restart_required (see mcpserve.go).
	if s.mcp != nil {
		s.mcp.setFileConfig(c.Server)
		// include_tools also gates which external tools are forwarded, so an
		// edit registers/removes them now rather than at the next tools/list.
		s.mcp.resyncForward()
		// The runtime Skill contract tools are gated by the same whitelist —
		// same edit, same eager resync.
		s.mcp.resyncRuntime()
	}
	if s.opts.Logger != nil {
		s.opts.Logger.Printf("mcp client configuration updated (%d servers)", len(c.Servers))
	}
	if s.events != nil {
		if err := s.events.reconcileSources(); err != nil {
			writeErr(w, http.StatusServiceUnavailable, errors.New("MCP 配置已保存，事件来源授权等待重新核对"))
			return
		}
	}
	writeJSON(w, http.StatusOK, s.mcpSnapshot())
}

// handleMCPClientProbe trial-connects one server entry without joining the
// pool — the editor's "test this entry" button. A connect failure is a 200
// with ok:false and the reason: a probe is a diagnostic, not an accident
// (handleProbeConfig's style), and a half-configured server is the normal
// thing to point it at. Validation goes through the same validateServer a
// file load applies, under a stand-in name that satisfies the name rule.
func (s *Server) handleMCPClientProbe(w http.ResponseWriter, r *http.Request) {
	rawBody, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	var sc mcpclient.ServerConfig
	dec := json.NewDecoder(bytes.NewReader(rawBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&sc); err != nil {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("invalid server entry: %w", err))
		return
	}
	// Testing an entry that is already saved: the form holds its secrets as
	// stand-ins, and ?name= says which saved entry they belong to. A new entry
	// has no name to give and must carry real values.
	name := strings.TrimSpace(r.URL.Query().Get("name"))
	label := name
	if label == "" {
		label = "probe"
	}
	if err := restoreMCPServer(label, &sc, storedMCP(s.mcpPath()).Servers[name]); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	probeCfg := mcpclient.Config{Servers: map[string]*mcpclient.ServerConfig{"probe": &sc}}
	if err := probeCfg.Validate(); err != nil {
		writeErr(w, http.StatusBadRequest, errors.New(mcpSecrets(probeCfg).Apply(err.Error())))
		return
	}
	// r.Context() is right here, unlike in PUT: a probe is request-scoped,
	// and a client that hung up has no use for the answer.
	writeJSON(w, http.StatusOK, mcpclient.Probe(r.Context(), "probe", &sc, nil))
}

// handleMCPClientReconnect redials one configured server now instead of at
// the end of its backoff — the editor's "retry" beside a server that is not
// connected. Body: {"name": "..."}. It answers at once with the status list,
// where the server now reads "connecting"; how the attempt went is the next
// status read's to say. A name the pool holds no connection for — disabled,
// or not in the file — is a 404: there is nothing to retry.
func (s *Server) handleMCPClientReconnect(w http.ResponseWriter, r *http.Request) {
	rawBody, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<16))
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	var body struct {
		Name string `json:"name"`
	}
	dec := json.NewDecoder(bytes.NewReader(rawBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("invalid JSON body: %w", err))
		return
	}
	name := strings.TrimSpace(body.Name)
	if name == "" {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("name is required"))
		return
	}
	// Not the request's context, for the reason handleSaveMCPClient gives: the
	// connection outlives the response that asked for it.
	if !s.mgr.ReconnectMCP(context.Background(), name) {
		writeErr(w, http.StatusNotFound, fmt.Errorf("no MCP connection named %q: it is disabled or not configured", name))
		return
	}
	if s.opts.Logger != nil {
		s.opts.Logger.Printf("mcp client reconnect requested (%s)", name)
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": s.mcpStatus()})
}
