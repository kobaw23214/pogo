package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const pluginFileLimit = 25 << 20

type pluginFile struct {
	Name string `json:"name"`
	Data []byte `json:"data"`
}

type pluginInvocation struct {
	Ref    string         `json:"ref"`
	Tool   string         `json:"tool"`
	Args   map[string]any `json:"args"`
	Config map[string]any `json:"config"`
	Hosts  []string       `json:"hosts"`
	File   *pluginFile    `json:"file,omitempty"`
}

var errPluginOffline = errors.New("未连接插件运行容器，请检查 pogo-plugin-runtime 和 POGO_PLUGIN_SOCKET")
var errPluginChanged = errors.New("插件配置或权限已变化，请刷新后重试")

func pluginHTTPClient(socket string) *http.Client {
	dialer := net.Dialer{Timeout: 2 * time.Second}
	return &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return dialer.DialContext(ctx, "unix", socket)
			},
			IdleConnTimeout: 30 * time.Second,
		},
	}
}

func (p *pluginStore) rpc(ctx context.Context, path string, in, out any) error {
	if p == nil || p.client == nil {
		return errPluginOffline
	}
	var body io.Reader
	method := http.MethodGet
	if in != nil {
		data, err := json.Marshal(in)
		if err != nil {
			return errors.New("插件请求参数无效")
		}
		method, body = http.MethodPost, bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://plugin-runtime"+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := p.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errPluginOffline
	}
	defer res.Body.Close()
	limit := int64(2 << 20)
	if res.StatusCode == http.StatusOK {
		switch path {
		case "/export":
			limit = pluginZipBodyLimit
		case "/dependencies":
			// Includes the full dependency tree of up to 100 plugins.
			limit = 16 << 20
		}
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil || int64(len(data)) > limit {
		return errors.New("插件响应无法读取或超过大小限制")
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		var problem struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(data, &problem) == nil && problem.Error != "" && len(problem.Error) <= 1024 {
			return errors.New(problem.Error)
		}
		return errors.New("插件运行容器拒绝了请求")
	}
	if out != nil && json.Unmarshal(data, out) != nil {
		return errors.New("插件运行容器返回了无效的数据")
	}
	return nil
}

// Check the current grant again at execution time, including tool identity.
// No file reference from an LLM is ever forwarded to the runtime as a path.
func (p *pluginStore) call(ctx context.Context, agentID string, entry pluginEntry, toolName string, args map[string]any, file *pluginFile) (string, error) {
	if p == nil {
		return "", errPluginOffline
	}
	p.mu.Lock()
	e, ok := p.entries[entry.ID]
	if !ok || !e.Enabled || e.Revision != entry.Revision || e.Ref != entry.Ref || agentID == "" || !slices.Contains(e.AgentIDs, agentID) || !slices.ContainsFunc(e.Tools, func(t pluginMethod) bool { return t.Name == toolName }) {
		p.mu.Unlock()
		return "", errPluginChanged
	}
	ctx, cancel := context.WithTimeout(ctx, 6*time.Minute)
	run := &pluginExecution{e.ID, cancel}
	if p.active == nil {
		p.active = map[*pluginExecution]struct{}{}
	}
	p.active[run] = struct{}{}
	p.mu.Unlock()
	defer cancel()
	start := time.Now()
	text, err := p.invoke(ctx, e, toolName, args, file)
	p.mu.Lock()
	delete(p.active, run)
	if p.entries[e.ID].Revision != e.Revision {
		text, err = "", errPluginChanged
	}
	p.mu.Unlock()
	// Keep operational data only. Even error bodies can contain file paths,
	// frames, transcripts, tokens or prompt material.
	rec := pluginRecord{At: time.Now().UTC(), DurationMS: time.Since(start).Milliseconds(), Agent: agentID, Plugin: e.ID, Tool: toolName, OK: err == nil}
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		rec.Error = "调用超时"
	case errors.Is(err, context.Canceled):
		rec.Error = "已取消"
	case errors.Is(err, errPluginOffline):
		rec.Error = "未连接运行容器"
	case errors.Is(err, errPluginChanged):
		rec.Error = "配置或权限已变化"
	case err != nil:
		rec.Error = "调用失败"
	}
	p.record(rec)
	return text, err
}

func (p *pluginStore) invoke(ctx context.Context, e pluginEntry, tool string, args map[string]any, file *pluginFile) (string, error) {
	if file != nil {
		if !e.AllowFile || len(file.Data) > pluginFileLimit || file.Name == "" || file.Name == "." || file.Name == ".." || filepath.Base(file.Name) != file.Name || strings.ContainsAny(file.Name, "\\\x00\r\n") {
			return "", errors.New("插件未获准读取该附件，或文件超过 25 MiB")
		}
	} else if _, hasPath := args["path"]; hasPath {
		return "", errors.New("请先在当前对话或工作流输入中选择文件")
	}
	input := maps.Clone(args)
	if input == nil {
		input = map[string]any{}
	}
	delete(input, "path")
	var result struct {
		Text    string `json:"text"`
		IsError bool   `json:"isError"`
	}
	err := p.rpc(ctx, "/call", pluginInvocation{e.Ref, tool, input, e.Config, e.Hosts, file}, &result)
	redact := func(text string) string {
		for _, field := range e.Fields {
			if v, ok := e.Config[field.Name].(string); field.Type == "secret" && ok && v != "" {
				text = strings.ReplaceAll(text, v, "[已隐藏]")
			}
		}
		return text
	}
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if errors.Is(err, errPluginOffline) {
			return "", err
		}
		return "", errors.New(redact(err.Error()))
	}
	if result.IsError || strings.HasPrefix(result.Text, "ERROR:") {
		if result.Text == "" {
			return "", errors.New("插件执行失败")
		}
		return "", errors.New(redact(result.Text))
	}
	return redact(result.Text), nil
}
