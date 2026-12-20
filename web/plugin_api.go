package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/netip"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/yosukeno/pogo/skills"
)

func (s *Server) pluginRoutes() {
	s.mux.HandleFunc("GET /api/plugins", s.admin(s.handlePlugins))
	s.mux.HandleFunc("GET /api/plugins/dependencies", s.admin(s.handlePluginDependencies))
	s.mux.HandleFunc("POST /api/plugins/inspect", s.admin(s.handlePluginInspect))
	s.mux.HandleFunc("POST /api/plugins/export", s.admin(s.handlePluginExport))
	for _, action := range []string{"install", "configure", "remove"} {
		s.mux.HandleFunc("POST /api/plugins/"+action, s.admin(func(w http.ResponseWriter, r *http.Request) {
			s.handlePluginChange(w, r, action)
		}))
	}
}

type pluginView struct {
	pluginEntry
	Secrets []string `json:"secrets"`
}

func (e pluginEntry) view() pluginView {
	e.Ref = ""
	e.Config = maps.Clone(e.Config)
	e.Fields = slices.Clone(e.Fields)
	keys := []string{}
	for i, f := range e.Fields {
		if f.Type != "secret" {
			continue
		}
		e.Fields[i].Default = nil
		if v, _ := e.Config[f.Name].(string); v != "" {
			keys = append(keys, f.Name)
		}
		delete(e.Config, f.Name)
	}
	return pluginView{e, keys}
}

func (s *Server) handlePlugins(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	agents := []map[string]string{}
	manageable := map[string]bool{}
	for _, a := range s.studioAgentsFor(r, true) {
		manageable[a.ID] = true
		agents = append(agents, map[string]string{"id": a.ID, "name": a.Name})
	}
	list := []pluginView{}
	calls := []pluginRecord{}
	p := s.mgr.plugins
	var health struct {
		Version string `json:"version"`
	}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	err := p.rpc(ctx, "/health", nil, &health)
	if p != nil {
		if p.loadErr != nil {
			err = p.loadErr
		}
		p.mu.RLock()
		for _, e := range p.entries {
			item := e.view()
			item.AgentIDs = slices.DeleteFunc(slices.Clone(e.AgentIDs), func(id string) bool { return !manageable[id] })
			list = append(list, item)
		}
		p.mu.RUnlock()
		sort.Slice(list, func(i, j int) bool { return list[i].ID < list[j].ID })
		p.auditMu.Lock()
		calls = append(calls, p.calls...)
		p.auditMu.Unlock()
		for i := range calls {
			if !manageable[calls[i].Agent] {
				calls[i].Agent = ""
			}
		}
	}
	out := map[string]any{"agents": agents, "plugins": list, "calls": calls, "available": err == nil, "version": health.Version}
	if err != nil {
		out["error"] = err.Error()
	}
	writeJSON(w, http.StatusOK, out)
}

var (
	pluginMethodName = regexp.MustCompile(`^[a-zA-Z0-9_.-]{1,128}$`)
	pluginDigest     = regexp.MustCompile(`^[a-f0-9]{64}$`)
	pluginHostLabel  = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
)

func validatePluginCatalog(e pluginEntry) error {
	if !skills.ValidPluginID(e.ID) || !pluginDigest.MatchString(e.Ref) || e.Version == "" || len(e.Version) > 96 || len(e.Tools) == 0 || len(e.Tools) > 64 || len(e.Fields) > 100 {
		return errors.New("插件清单无效，或未提供可独立调用的工具")
	}
	names := map[string]bool{}
	for _, t := range e.Tools {
		if !pluginMethodName.MatchString(t.Name) || names[t.Name] || t.InputSchema["type"] != "object" || len(t.Description) > 16384 {
			return errors.New("插件工具名称或输入格式无效")
		}
		names[t.Name] = true
	}
	names = map[string]bool{}
	for _, f := range e.Fields {
		if !pluginMethodName.MatchString(f.Name) || names[f.Name] || f.Name == "__proto__" || f.Name == "constructor" || f.Name == "prototype" || !slices.Contains([]string{"string", "number", "boolean", "secret"}, f.Type) ||
			(f.Default != nil && (f.Type == "secret" || !pluginValueOK(f, f.Default))) {
			return errors.New("插件配置项无效")
		}
		names[f.Name] = true
	}
	return nil
}

func pluginValueOK(field pluginField, value any) bool {
	switch v := value.(type) {
	case string:
		return (field.Type == "secret" || field.Type == "string") && len(v) <= 8192 && !strings.ContainsRune(v, 0)
	case float64:
		return field.Type == "number"
	case bool:
		return field.Type == "boolean"
	}
	return false
}

func pluginHostValid(s string) bool {
	h, port, hasPort := strings.Cut(s, ":")
	if hasPort {
		n, err := strconv.ParseUint(port, 10, 16)
		if err != nil || n == 0 || strconv.Itoa(int(n)) != port {
			return false
		}
	}
	if len(h) > 253 || h == "localhost" || strings.HasSuffix(h, ".localhost") {
		return false
	}
	if ip, err := netip.ParseAddr(h); err == nil {
		return ip.IsGlobalUnicast() && (!ip.IsPrivate() || hasPort)
	}
	for _, label := range strings.Split(h, ".") {
		if !pluginHostLabel.MatchString(label) {
			return false
		}
	}
	return true
}

type pluginSettings struct {
	ID        string         `json:"id"`
	Revision  int            `json:"revision"`
	Enabled   bool           `json:"enabled"`
	Hosts     []string       `json:"hosts"`
	AllowFile bool           `json:"allow_file"`
	AgentIDs  []string       `json:"agent_ids"`
	Config    map[string]any `json:"config"`
}
type pluginInstall struct {
	Source        string `json:"source"`
	Spec          string `json:"spec,omitempty"`
	Zip           string `json:"zip,omitempty"`
	Replace       string `json:"replace,omitempty"`
	Revision      int    `json:"revision,omitempty"`
	Registry      string `json:"registry,omitempty"`
	InstallSystem bool   `json:"install_system,omitempty"`
}

func (s *Server) pluginAdminStore(w http.ResponseWriter) *pluginStore {
	w.Header().Set("Cache-Control", "no-store")
	p := s.mgr.plugins
	if p == nil {
		writeErr(w, 503, errPluginOffline)
		return nil
	}
	if p.loadErr != nil {
		writeErr(w, 503, p.loadErr)
		return nil
	}
	return p
}

func readPluginRequest(w http.ResponseWriter, r *http.Request, dst any, limit int64) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	dec.DisallowUnknownFields()
	if r.ContentLength > limit || dec.Decode(dst) != nil || dec.Decode(new(any)) != io.EOF {
		msg := "插件请求无效或过大"
		if limit == pluginZipBodyLimit {
			msg += "，普通 ZIP 上限为 20 MiB，离线包上限为 48 MiB"
		}
		writeErr(w, http.StatusBadRequest, errors.New(msg))
		return false
	}
	return true
}

func writePluginError(w http.ResponseWriter, err error) {
	code := http.StatusBadRequest
	switch {
	case errors.Is(err, errPluginChanged):
		code = http.StatusConflict
	case errors.Is(err, errPluginOffline):
		code = http.StatusServiceUnavailable
	case errors.Is(err, context.DeadlineExceeded):
		code = http.StatusGatewayTimeout
		err = errors.New("插件操作超时，请稍后重试")
	}
	writeErr(w, code, err)
}

func (s *Server) handlePluginChange(w http.ResponseWriter, r *http.Request, action string) {
	p := s.pluginAdminStore(w)
	if p == nil {
		return
	}
	if !p.edit.TryLock() {
		writeErr(w, 409, errors.New("正在处理其他插件操作，请稍后重试"))
		return
	}
	defer p.edit.Unlock()
	var cfg pluginSettings
	var install pluginInstall
	var dst any = &cfg
	limit := int64(1 << 20)
	if action == "install" {
		dst = &install
		limit = pluginZipBodyLimit
	}
	if !readPluginRequest(w, r, dst, limit) {
		return
	}
	e, exists := p.entries[cfg.ID]
	var err error
	switch {
	case action == "install":
		err = p.install(r.Context(), install)
	case !exists || cfg.Revision != e.Revision:
		err = errPluginChanged
	case action == "remove":
		err = p.commit(e.ID, nil)
	default:
		err = s.configurePlugin(r, e, cfg)
	}
	if err != nil {
		writePluginError(w, err)
		return
	}
	if action != "configure" {
		p.cleanup(r.Context())
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (p *pluginStore) install(ctx context.Context, q pluginInstall) error {
	q.Spec = strings.TrimSpace(q.Spec)
	if len(q.Spec) > 512 || strings.ContainsAny(q.Spec, "\n\r\x00?") || (q.Source == "zip") != (q.Zip != "") {
		return errors.New("请检查安装来源")
	}
	switch q.Registry {
	case "", "npm", "npmmirror":
	case "offline":
		if q.Source == "npm" || q.Source == "github" {
			return errors.New("离线安装不能使用网络来源")
		}
	default:
		return errors.New("不支持的依赖安装源")
	}
	switch q.Source {
	case "zip":
		if !validPluginZip(q.Zip) {
			return errPluginZip
		}
		q.Spec = ""
	case "video":
		q.Spec = ""
	case "npm", "github":
		if q.Spec == "" {
			return errors.New("请填写插件来源")
		}
	default:
		return errors.New("不支持的插件来源")
	}
	old, upgrading := p.entries[q.Replace]
	if q.Replace != "" && (!upgrading || old.Revision != q.Revision) {
		return errPluginChanged
	}
	if !upgrading && len(p.entries) >= 100 {
		return errors.New("最多安装 100 个插件")
	}
	q.Replace, q.Revision = "", 0
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	var e pluginEntry
	if err := p.rpc(ctx, "/install", q, &e); err != nil {
		return err
	}
	if err := validatePluginCatalog(e); err != nil {
		return err
	}
	if (upgrading && e.ID != old.ID) || (!upgrading && p.entries[e.ID].ID != "") {
		if !p.inUse(e.Ref) {
			_ = p.rpc(ctx, "/remove", map[string]string{"ref": e.Ref}, nil)
		}
		return errors.New("插件已安装或升级包的插件标识不一致，请检查后从原插件选择升级")
	}
	if upgrading && e.Ref == old.Ref {
		return errors.New("已安装相同的插件包，无需升级")
	}
	e.Source, e.Spec = q.Source, q.Spec
	e.Enabled = false
	e.Hosts, e.AgentIDs = []string{}, []string{}
	e.AllowFile = false
	e.Config = map[string]any{}
	if e.Fields == nil {
		e.Fields = []pluginField{}
	}
	for _, field := range e.Fields {
		if field.Default != nil {
			e.Config[field.Name] = field.Default
		}
		if upgrading && slices.ContainsFunc(old.Fields, func(f pluginField) bool { return f.Name == field.Name && f.Type == field.Type }) {
			if v, ok := old.Config[field.Name]; ok {
				e.Config[field.Name] = v
			}
		}
	}
	if upgrading {
		e.AgentIDs, e.Hosts, e.AllowFile = old.AgentIDs, old.Hosts, old.AllowFile
	}
	if err := p.commit(e.ID, &e); err != nil {
		if !p.inUse(e.Ref) {
			_ = p.rpc(ctx, "/remove", map[string]string{"ref": e.Ref}, nil)
		}
		return err
	}
	return nil
}

func (s *Server) configurePlugin(r *http.Request, e pluginEntry, c pluginSettings) error {
	if err := s.validatePluginSettings(&e, c, func(id string) bool { return s.authorsStudioAgent(r, id) }); err != nil {
		return err
	}
	return s.mgr.plugins.commit(e.ID, &e)
}

// Direct edits and chat proposals use the same validation. Callers pass a
// detached draft, and publish it only after the requested review succeeds.
func (s *Server) validatePluginSettings(e *pluginEntry, c pluginSettings, canManage func(string) bool) error {
	c.Hosts = slices.Clone(c.Hosts)
	c.AgentIDs = slices.Clone(c.AgentIDs)
	c.Config = maps.Clone(c.Config)
	for i, h := range c.Hosts {
		c.Hosts[i] = strings.ToLower(strings.TrimSpace(h))
		if !pluginHostValid(c.Hosts[i]) {
			return errors.New("请填写准确的主机名或主机名加端口，内网 IP 需指定端口")
		}
	}
	if len(c.Hosts) > 32 {
		return errors.New("每个插件最多允许 32 个目标地址")
	}
	for _, id := range c.AgentIDs {
		if _, ok := s.mgr.studio.get(id); !ok || !canManage(id) {
			return errors.New("只能授权自己可管理的 Agent")
		}
	}
	// Keep unrelated grants from other administrators out of this edit.
	for _, id := range e.AgentIDs {
		if _, ok := s.mgr.studio.get(id); ok && !canManage(id) {
			c.AgentIDs = append(c.AgentIDs, id)
		}
	}
	slices.Sort(c.AgentIDs)
	slices.Sort(c.Hosts)
	e.AgentIDs = append([]string{}, slices.Compact(c.AgentIDs)...)
	e.Hosts = append([]string{}, slices.Compact(c.Hosts)...)
	e.Enabled, e.AllowFile = c.Enabled, c.AllowFile
	e.Config = maps.Clone(e.Config)
	if e.Config == nil {
		e.Config = map[string]any{}
	}
	for _, field := range e.Fields {
		if v, ok := c.Config[field.Name]; ok {
			if !pluginValueOK(field, v) {
				return fmt.Errorf("配置项 %s 的值格式有误", field.Name)
			}
			if field.Type == "secret" && v == "" {
				delete(e.Config, field.Name)
			} else {
				e.Config[field.Name] = v
			}
			delete(c.Config, field.Name)
		}
		if c.Enabled && field.Required && (e.Config[field.Name] == nil || e.Config[field.Name] == "") {
			return fmt.Errorf("请填写 %s", field.Name)
		}
	}
	if len(c.Config) > 0 {
		return errors.New("配置含有未知字段，请重新打开插件设置")
	}
	return nil
}
