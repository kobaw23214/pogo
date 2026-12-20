package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/yosukeno/pogo/tools"
)

// Only the host owns grants and credentials. A runtime installation supplies
// immutable content and a catalog, never permission to run or an Agent ID.
type pluginField struct {
	Name     string `json:"name"`
	Label    string `json:"label,omitempty"`
	Type     string `json:"type"`
	Default  any    `json:"default,omitempty"`
	Required bool   `json:"required,omitempty"`
}
type pluginMethod struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

func (m pluginMethod) acceptsFile() bool {
	properties, _ := m.InputSchema["properties"].(map[string]any)
	_, ok := properties["path"]
	return ok
}

type pluginEntry struct {
	ID          string         `json:"id"`
	Version     string         `json:"version"`
	Ref         string         `json:"ref,omitempty"`
	Description string         `json:"description,omitempty"`
	Fields      []pluginField  `json:"fields"`
	Tools       []pluginMethod `json:"tools"`
	Source      string         `json:"source"`
	Spec        string         `json:"spec,omitempty"`
	Revision    int            `json:"revision"`
	Enabled     bool           `json:"enabled"`
	AgentIDs    []string       `json:"agent_ids"`
	Hosts       []string       `json:"hosts"`
	AllowFile   bool           `json:"allow_file"`
	Config      map[string]any `json:"config"`
}
type pluginRecord struct {
	At         time.Time `json:"at"`
	Plugin     string    `json:"plugin"`
	Agent      string    `json:"agent"`
	Tool       string    `json:"tool"`
	DurationMS int64     `json:"duration_ms"`
	OK         bool      `json:"ok"`
	Error      string    `json:"error,omitempty"`
}
type pluginState struct {
	Revision int                    `json:"revision"`
	Entries  map[string]pluginEntry `json:"entries"`
	Pending  []string               `json:"pending,omitempty"`
}
type pluginStore struct {
	// edit serializes installation, retirement and revision swaps. Never wait
	// for a download while holding mu: existing tools keep working.
	edit     sync.Mutex
	mu       sync.RWMutex
	entries  map[string]pluginEntry
	revision int
	pending  []string
	active   map[*pluginExecution]struct{}
	dir      string
	client   *http.Client
	loadErr  error
	release  func()
	auditMu  sync.Mutex
	calls    []pluginRecord
}

type pluginExecution struct {
	id     string
	cancel context.CancelFunc
}

func openPluginStore(sessionDir, socket string) *pluginStore {
	dir := filepath.Join(sessionDir, ".plugins")
	if socket == "" {
		if _, err := os.Stat(dir); errors.Is(err, os.ErrNotExist) {
			return nil
		}
	}
	p := &pluginStore{dir: dir}
	private := []string{dir}
	if socket != "" {
		if !filepath.IsAbs(socket) || filepath.Dir(socket) == "/" {
			p.loadErr = errors.New("请将 POGO_PLUGIN_SOCKET 设置为专用目录中的绝对路径")
		} else {
			private = append(private, filepath.Dir(socket))
			p.client = pluginHTTPClient(socket)
		}
	}
	p.release = tools.RegisterHostPrivateDirs(private)
	var state pluginState
	if err := readJSONIfPresent(filepath.Join(dir, "registry.json"), &state); err != nil {
		p.loadErr = errors.New("插件配置无法读取，已停止加载，请检查 registry.json")
	}
	for id, e := range state.Entries {
		if id != e.ID || e.Revision < 1 || e.Revision > state.Revision || validatePluginCatalog(e) != nil {
			p.loadErr = errors.New("插件配置无效，已停止加载，请检查 registry.json")
			return p
		}
	}
	p.entries, p.revision, p.pending = state.Entries, state.Revision, state.Pending
	if p.loadErr != nil {
		p.entries = nil
		return p
	}
	if err := readJSONIfPresent(filepath.Join(dir, "calls.json"), &p.calls); err != nil {
		fmt.Fprintln(os.Stderr, "plugins: could not load call history")
	}
	p.cleanup(context.Background())
	return p
}

func (p *pluginStore) close() {
	if p == nil {
		return
	}
	if p.client != nil {
		p.client.CloseIdleConnections()
	}
	if p.release != nil {
		p.release()
	}
}

func (p *pluginStore) currentRevision() int {
	if p == nil {
		return 0
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.revision
}

func (p *pluginStore) hasFileTools() bool {
	if p == nil || p.client == nil || p.loadErr != nil {
		return false
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	for _, e := range p.entries {
		if slices.ContainsFunc(e.Tools, pluginMethod.acceptsFile) {
			return true
		}
	}
	return false
}

func (p *pluginStore) granted(agentID string) []pluginEntry {
	if p == nil || p.client == nil || p.loadErr != nil || agentID == "" {
		return nil
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	var out []pluginEntry
	for _, e := range p.entries {
		if e.Enabled && slices.Contains(e.AgentIDs, agentID) {
			// Session snapshots must never hold a credential.
			e.Config = nil
			out = append(out, e)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func (p *pluginStore) saveLocked(state pluginState) error {
	data, err := json.Marshal(state)
	if err != nil {
		return err
	}
	if err = writePrivateFileAtomic(filepath.Join(p.dir, "registry.json"), data); err != nil {
		return errors.New("无法保存插件配置，原配置未变更")
	}
	p.entries, p.revision, p.pending = state.Entries, state.Revision, state.Pending
	return nil
}

// Called with edit held. Publishing and revoking the old revision happen
// together. Reinstalling an identical archive must not revive an old grant.
func (p *pluginStore) commit(id string, next *pluginEntry) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	state := pluginState{p.revision + 1, maps.Clone(p.entries), slices.Clone(p.pending)}
	if state.Entries == nil {
		state.Entries = map[string]pluginEntry{}
	}
	old := state.Entries[id]
	if next == nil {
		delete(state.Entries, id)
	} else {
		next.Revision = state.Revision
		state.Entries[id] = *next
		state.Pending = slices.DeleteFunc(state.Pending, func(ref string) bool { return ref == next.Ref })
	}
	if old.Ref != "" && (next == nil || old.Ref != next.Ref) {
		state.Pending = append(state.Pending, old.Ref)
	}
	if err := p.saveLocked(state); err != nil {
		return err
	}
	for c := range p.active {
		if c.id == id {
			c.cancel()
		}
	}
	return nil
}

// The runtime may be offline during a revocation. Keep the content hashes
// queued on disk until it acknowledges deletion. Never delete a live hash.
func (p *pluginStore) cleanup(ctx context.Context) {
	if p.client == nil || len(p.pending) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	var left []string
	for _, ref := range p.pending {
		if p.inUse(ref) {
			continue
		}
		if err := p.rpc(ctx, "/remove", map[string]string{"ref": ref}, nil); err != nil {
			left = append(left, ref)
		}
	}
	if len(left) == len(p.pending) {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.saveLocked(pluginState{p.revision, p.entries, left}); err != nil {
		fmt.Fprintln(os.Stderr, "plugins: could not update cleanup queue")
	}
}

func (p *pluginStore) inUse(ref string) bool {
	for _, e := range p.entries {
		if ref == e.Ref {
			return true
		}
	}
	return false
}

const pluginHistoryLimit = 200

func (p *pluginStore) record(r pluginRecord) {
	p.auditMu.Lock()
	defer p.auditMu.Unlock()
	p.calls = append([]pluginRecord{r}, p.calls[:min(len(p.calls), pluginHistoryLimit-1)]...)
	if p.dir == "" {
		return
	}
	raw, err := json.Marshal(p.calls)
	if err != nil || writePrivateFileAtomic(filepath.Join(p.dir, "calls.json"), raw) != nil {
		fmt.Fprintln(os.Stderr, "plugins: could not save call history")
	}
}
