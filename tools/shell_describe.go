package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

const ShellDescribeName = "shell_describe"

// ShellDescribe is a read-only view of the local Bash runtime. It accepts no
// command lines, paths, endpoints or credentials. Execution stays with Bash.
type ShellDescribe struct {
	Scope *CommandScope
}

func (*ShellDescribe) Name() string                 { return ShellDescribeName }
func (*ShellDescribe) IsReadOnly() bool             { return true }
func (*ShellDescribe) ExecutionMode() ExecutionMode { return Parallel }
func (*ShellDescribe) Description() string {
	return "Inspect local Bash commands and Python libraries offline. Omit arguments for groups, use query for Chinese or English search, or name for version, usage, limitations and alternatives. No execution, installation, network test or approval."
}
func (*ShellDescribe) InputSchema() map[string]any {
	return map[string]any{"type": "object", "required": []string{}, "additionalProperties": false, "properties": map[string]any{
		"query": prop("string", "Keyword or category, e.g. 数据库, remote access, Excel"),
		"name":  prop("string", "Exact command, alias or Python package, e.g. clickhouse-client, python:pandas"),
	}}
}

type shellDescribeArgs struct {
	Query string `json:"query"`
	Name  string `json:"name"`
}

func (t *ShellDescribe) Execute(ctx context.Context, raw json.RawMessage) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	if t.Scope.Refuses() {
		return Result{}, ErrScopedCommandUnavailable
	}
	var a shellDescribeArgs
	raw = bytes.TrimSpace(raw)
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if len(raw) == 0 || raw[0] != '{' || d.Decode(&a) != nil || d.Decode(new(any)) != io.EOF {
		return Result{}, errors.New("shell_describe 仅接受 query 或 name，可用 {} 查看概览")
	}
	a.Query, a.Name = strings.TrimSpace(a.Query), strings.TrimSpace(a.Name)
	if a.Name != "" && (a.Query != "" || !safeShellName(strings.TrimPrefix(strings.ToLower(a.Name), "python:"))) || len(a.Query) > 256 {
		return Result{}, errors.New("请只传一个简短的 query 关键词或 name 名称")
	}
	env := currentShellInventory(t.Scope)
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	reply := map[string]any{
		"network": shellNetwork(t.Scope), "scope": "local Bash", "execution": "bash",
		"notice": "仅检查本地系统命令和 Pogo 默认 Python 环境。执行仍需遵循会话权限，未测试目标连接。版本来自本地软件包或启动检测。",
	}
	switch {
	case a.Name != "":
		entry, ok := env.lookup(a.Name)
		if !ok {
			reply["found"] = false
			reply["notice"] = "未收录该名称。用 query 搜索用途，或在当前 Bash 用 command -v 核对命令。"
		} else {
			reply["found"] = true
			reply["tool"] = entry
		}
	case a.Query != "":
		results := env.search(a.Query)
		reply["results"] = results
		if len(results) == shellSearchLimit {
			reply["hint"] = "最多显示 16 项，请缩小关键词或用 name 精确查询。"
		}
	default:
		reply["groups"] = env.groups()
	}
	data, err := json.Marshal(reply)
	return Result{Text: string(data)}, err
}

func shellNetwork(s *CommandScope) string {
	if s != nil {
		switch {
		case s.Refuses():
			return "unavailable"
		case s.Network:
			return "enabled"
		case s.Egress != "":
			return "proxy_allowlist"
		default:
			return "disabled"
		}
	}
	p := InitSandbox()
	if p.Refuses() {
		return "unavailable"
	}
	if p.Active() && !p.Net {
		return "disabled"
	}
	return "enabled"
}

func shellMissingHint(scope *CommandScope, name string) string {
	if scope.Refuses() || !safeShellName(strings.TrimPrefix(name, "python:")) {
		return ""
	}
	env := currentShellInventory(scope)
	entry, known := env.lookup(name)
	if !strings.HasPrefix(name, "python:") && env.commands[name] != "" {
		return ""
	}
	hint := fmt.Sprintf("请用 shell_describe(query=%q) 查询当前 Bash 环境。", name)
	if known && len(entry.Alternatives) > 0 {
		hint += " 可用替代项：" + strings.Join(entry.Alternatives, "、") + "。"
	}
	if strings.HasPrefix(name, "python:") {
		hint += " 请核对调用的 Python 解释器和虚拟环境。"
	}
	return hint
}

// Keep the permanent part small and stable. Only local, present clients from
// the curated list go into Bash's description; details are opt-in.
func (e *shellInventory) summary() string {
	var names, libraries []string
	for _, name := range []string{"ssh", "sshpass", "scp", "sftp", "psql", "mysql", "clickhouse-client", "curl", "zip", "unzip", "python3", "node", "git"} {
		if e.commands[name] != "" {
			names = append(names, name)
		}
	}
	for _, name := range []string{"pandas", "numpy", "openpyxl", "python-docx", "pymupdf", "matplotlib"} {
		if e.python[name] != "" {
			libraries = append(libraries, name)
		}
	}
	var b strings.Builder
	if len(names) != 0 {
		b.WriteString(" Local commands: " + strings.Join(names, ", ") + ".")
	}
	if len(libraries) != 0 {
		b.WriteString(" Python: " + strings.Join(libraries, ", ") + ".")
	}
	return b.String() + " Use shell_describe for local commands and Python libraries. Prefer installed tools. Do not download dependencies offline."
}
