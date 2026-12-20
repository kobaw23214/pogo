package web

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/yosukeno/pogo/skills"
)

// The runtime enforces the smaller limit on ordinary source ZIPs after
// distinguishing them from offline packages. Leave room for JSON framing.
const (
	pluginZipEncodedLimit = (48 << 20) / 3 * 4
	pluginZipBodyLimit    = pluginZipEncodedLimit + (1 << 20)
)

var errPluginZip = errors.New("插件 ZIP 为空、编码无效或超过 48 MiB")

func validPluginZip(zip string) bool {
	if len(zip) == 0 || len(zip) > pluginZipEncodedLimit || len(zip)%4 != 0 || strings.ContainsAny(zip, "\r\n") {
		return false
	}
	// Reject padding inside the stream without allocating a second archive.
	if strings.Contains(zip[:len(zip)-2], "=") {
		return false
	}
	_, err := io.Copy(io.Discard, base64.NewDecoder(base64.StdEncoding.Strict(), strings.NewReader(zip)))
	return err == nil
}

type pluginDependency struct {
	Name    string `json:"name"`
	Kind    string `json:"kind"`
	Range   string `json:"range"`
	Version string `json:"version"`
	Status  string `json:"status"`
	Detail  string `json:"detail,omitempty"`
}

// Inspect accepts only an uploaded ZIP. It cannot select a download source,
// request a system tool, or modify the registry.
func (s *Server) handlePluginInspect(w http.ResponseWriter, r *http.Request) {
	p := s.pluginAdminStore(w)
	if p == nil {
		return
	}
	var q struct {
		Source string `json:"source"`
		Zip    string `json:"zip"`
	}
	if !readPluginRequest(w, r, &q, pluginZipBodyLimit) {
		return
	}
	if q.Source != "zip" || !validPluginZip(q.Zip) {
		writeErr(w, http.StatusBadRequest, errPluginZip)
		return
	}
	var result struct {
		ID           string             `json:"id"`
		Version      string             `json:"version"`
		Offline      bool               `json:"offline"`
		Dependencies []pluginDependency `json:"dependencies"`
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	if err := p.rpc(ctx, "/inspect", q, &result); err != nil {
		writePluginError(w, err)
		return
	}
	if !skills.ValidPluginID(result.ID) || result.Version == "" || result.Dependencies == nil {
		writeErr(w, http.StatusBadGateway, errors.New("插件运行容器未返回完整的依赖检查结果"))
		return
	}
	writeJSON(w, http.StatusOK, result)
}

// Only the host can translate a currently installed plugin into a store
// reference. Never send grants, per-user settings or credentials to export.
func (s *Server) handlePluginExport(w http.ResponseWriter, r *http.Request) {
	p := s.pluginAdminStore(w)
	if p == nil {
		return
	}
	var q struct {
		ID       string `json:"id"`
		Revision int    `json:"revision"`
	}
	if !readPluginRequest(w, r, &q, 4<<10) {
		return
	}
	p.mu.RLock()
	e, exists := p.entries[q.ID]
	p.mu.RUnlock()
	if !exists || e.Revision != q.Revision {
		writePluginError(w, errPluginChanged)
		return
	}
	var result struct {
		Zip string `json:"zip"`
	}
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	if err := p.rpc(ctx, "/export", map[string]string{"ref": e.Ref}, &result); err != nil {
		writePluginError(w, err)
		return
	}
	if !validPluginZip(result.Zip) {
		writeErr(w, http.StatusBadGateway, errPluginZip)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

type pluginDependencyReport struct {
	Plugins []struct {
		ID           string             `json:"id"`
		Version      string             `json:"version"`
		Dependencies []pluginDependency `json:"dependencies"`
		Error        string             `json:"error,omitempty"`
	} `json:"plugins"`
	System []pluginDependency `json:"system"`
}

func (s *Server) handlePluginDependencies(w http.ResponseWriter, r *http.Request) {
	p := s.pluginAdminStore(w)
	if p == nil {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	result, err := p.dependencyReport(ctx)
	if err != nil {
		writePluginError(w, err)
		return
	}
	if result.Plugins == nil || result.System == nil {
		writeErr(w, http.StatusBadGateway, errors.New("插件运行容器未返回完整的依赖清单"))
		return
	}
	writeJSON(w, http.StatusOK, result)
}

// Both admin views query the runtime with installed references only.
func (p *pluginStore) dependencyReport(ctx context.Context) (pluginDependencyReport, error) {
	type packageRef struct {
		ID      string `json:"id"`
		Version string `json:"version"`
		Ref     string `json:"ref"`
	}
	p.mu.RLock()
	plugins := make([]packageRef, 0, len(p.entries))
	for _, e := range p.entries {
		plugins = append(plugins, packageRef{e.ID, e.Version, e.Ref})
	}
	p.mu.RUnlock()
	sort.Slice(plugins, func(i, j int) bool { return plugins[i].ID < plugins[j].ID })

	var result pluginDependencyReport
	err := p.rpc(ctx, "/dependencies", map[string][]packageRef{"plugins": plugins}, &result)
	return result, err
}
