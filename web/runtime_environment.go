package web

import (
	"context"
	"net/http"
	"regexp"
	"sort"
	"time"

	"github.com/yosukeno/pogo/tools"
)

// Stable deployment component names match Settings > About, including when
// Compose has prefixed the running container name with a project name.
const (
	baseContainer   = "pogo-base"
	pluginContainer = "pogo-plugin-runtime"
)

// Mirror system-tools.mjs identifiers and version strings, keeping raw RPC
// payloads (paths, diagnostics, etc.) out of the inventory.
var systemToolID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_+.-]{0,63}$`)
var systemToolVersion = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9~_.:+-]{0,94}$`)

type runtimeItem struct {
	tools.RuntimeEntry
	Container        string `json:"container"`
	AvailableVersion string `json:"available_version,omitempty"`
	Private          bool   `json:"private,omitempty"`
}

type runtimeEnvironment struct {
	CheckedAt    time.Time     `json:"checked_at"`
	PluginStatus string        `json:"plugin_status"`
	Entries      []runtimeItem `json:"entries"`
}

func (s *Server) handleRuntimeEnvironment(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	local := tools.RuntimeInventory(r.Method == http.MethodPost)
	out := runtimeEnvironment{CheckedAt: local.CheckedAt, PluginStatus: "disabled", Entries: make([]runtimeItem, 0, len(local.Entries)+8)}
	for _, e := range local.Entries {
		out.Entries = append(out.Entries, runtimeItem{RuntimeEntry: e, Container: baseContainer})
	}
	// The application has no Docker socket. Only report a second runtime
	// when it can attest to its own system tools over the private socket.
	if store := s.mgr.plugins; store != nil {
		out.PluginStatus = "offline"
		if store.client != nil && store.loadErr == nil {
			ctx, cancel := context.WithTimeout(r.Context(), 6*time.Second)
			defer cancel()
			report, err := store.dependencyReport(ctx)
			if err == nil && report.System != nil && report.Plugins != nil {
				out.addPluginTools(report)
			}
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// An installable archive is not proof of installation. A matching package
// private to a plugin is visible only in that plugin's sandbox.
func (out *runtimeEnvironment) addPluginTools(report pluginDependencyReport) {
	out.PluginStatus = "ready"
	private := map[string]map[string]bool{}
	for _, plugin := range report.Plugins {
		if plugin.Error != "" {
			out.PluginStatus = "partial"
			continue
		}
		for _, dep := range plugin.Dependencies {
			if dep.Kind == "system" && dep.Status == "ready" && systemToolVersion.MatchString(dep.Version) {
				if private[dep.Name] == nil {
					private[dep.Name] = map[string]bool{}
				}
				private[dep.Name][dep.Version] = true
			}
		}
	}
	// Whitelist only system entries declared by the runtime. Do not
	// expose plugin IDs, credentials, configuration, paths or RPC errors.
	for _, dep := range report.System {
		if dep.Kind != "system" || !systemToolID.MatchString(dep.Name) {
			continue
		}
		if !systemToolVersion.MatchString(dep.Version) {
			dep.Version = ""
		}
		entry := runtimeItem{RuntimeEntry: tools.RuntimeEntry{Name: dep.Name, Kind: "command", Group: "DSH"}, Container: pluginContainer}
		switch {
		case dep.Status == "ready":
			entry.Installed = true
			entry.Version = dep.Version
		case len(private[dep.Name]) > 0:
			entry.Installed = true
			entry.Private = true
			var versions []string
			for version := range private[dep.Name] {
				versions = append(versions, version)
			}
			sort.Strings(versions)
			for _, version := range versions {
				entry.Version = version
				out.Entries = append(out.Entries, entry)
			}
			continue
		case dep.Status == "install":
			entry.AvailableVersion = dep.Version
		}
		out.Entries = append(out.Entries, entry)
	}
}
