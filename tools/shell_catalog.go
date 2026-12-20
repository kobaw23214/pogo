package tools

import (
	"sort"
	"strconv"
	"strings"
)

// Curated local references. Never ingest third-party help text or executable
// output as model instructions. Examples describe use without connections.
type shellSpec struct {
	name, group, description, keywords, pkg, usage, alternatives string
}

const (
	shellSearchLimit = 16
	remoteGroup      = "远程连接"
	dbGroup          = "数据库"
	netGroup         = "网络与传输"
	fileGroup        = "文件与压缩"
	codeGroup        = "开发环境"
	pythonGroup      = "Python 库"
)

func (s shellSpec) python() bool { return s.group == pythonGroup }

var shellGroupKeywords = map[string]string{
	remoteGroup: "remote access ssh 登录 远程连接 文件传输",
	dbGroup:     "database sql 数据库",
	netGroup:    "network 网络 传输",
	fileGroup:   "files filesystem 文件",
	codeGroup:   "development 开发 运行时 runtime",
	pythonGroup: "python库 python packages libraries modules 包 依赖",
}

var shellCatalog = []shellSpec{
	{"ssh", remoteGroup, "OpenSSH 远程登录客户端", "openssh 远程登录 remote login secure shell", "openssh-client", "ssh -V", ""},
	{"scp", remoteGroup, "SSH 文件复制", "上传 下载 文件传输 transfer copy", "openssh-client", "scp [选项] 源 目标", "sftp"},
	{"sftp", remoteGroup, "SSH 文件传输", "上传 下载 文件传输 transfer", "openssh-client", "sftp [选项] 目标", "scp"},
	{"sshpass", remoteGroup, "SSH 非交互认证辅助程序", "认证 password", "sshpass", "sshpass -V", "ssh"},
	{"psql", dbGroup, "PostgreSQL 客户端", "postgres postgresqldb pg SQL", "postgresql-client", "psql --version", ""},
	{"mysql", dbGroup, "MySQL 客户端，Pogo 镜像使用 MariaDB 实现", "mariadb SQL", "mariadb-client-core", "mysql --version", "mariadb"},
	{"mariadb", dbGroup, "MariaDB 客户端", "mysql SQL", "mariadb-client-core", "mariadb --version", "mysql"},
	{"clickhouse-client", dbGroup, "ClickHouse 查询客户端", "clickhouse ck OLAP 列式 SQL", "clickhouse-client", "clickhouse-client --version", "curl"},
	{"sqlite3", dbGroup, "SQLite 命令行客户端", "sqlite SQL 本地数据库", "sqlite3", "sqlite3 --version", "python3:sqlite3"},
	{"redis-cli", dbGroup, "Redis 客户端", "redis 缓存", "redis-tools", "redis-cli --version", ""},
	{"curl", netGroup, "HTTP 请求与数据传输", "http https API 下载 transfer", "curl", "curl --version", "wget"},
	{"wget", netGroup, "下载文件", "http https download", "wget", "wget --version", "curl"},
	{"lftp", netGroup, "FTP 文件传输", "ftp sftp 上传 下载 transfer", "lftp", "lftp --version", "sftp"},
	{"openssl", netGroup, "证书与 TLS 工具", "证书 tls ssl certificate", "openssl", "openssl version", ""},
	{"dig", netGroup, "DNS 查询客户端", "域名 解析 dns", "bind9-dnsutils", "dig -v", ""},
	{"ping", netGroup, "网络连通性诊断", "icmp connectivity", "iputils-ping", "ping -V", ""},
	{"traceroute", netGroup, "路由诊断", "route 路由", "traceroute", "traceroute --version", ""},
	{"ip", netGroup, "网络接口与路由信息", "iproute2 网卡 route", "iproute2", "ip -V", ""},
	{"nc", netGroup, "网络连接客户端", "netcat tcp udp", "netcat-openbsd", "nc -h", ""},
	{"zip", fileGroup, "创建 ZIP 压缩包", "归档 打包 archive compress", "zip", "zip -v", "python3:zipfile"},
	{"unzip", fileGroup, "列出或解压 ZIP 文件", "解压 归档 archive extract", "unzip", "unzip -l archive.zip", "python3:zipfile"},
	{"tar", fileGroup, "打包和解包 tar 归档", "归档 打包 解压 archive extract", "tar", "tar -tf archive.tar", "python3:tarfile"},
	{"gzip", fileGroup, "gzip 压缩与解压", "gz archive compress", "gzip", "gzip --version", "python3:gzip"},
	{"file", fileGroup, "识别文件类型", "类型 格式 mime", "file", "file --version", ""},
	{"jq", fileGroup, "JSON 查询与格式化", "json 格式化", "jq", "jq --version", "python3:json.tool"},
	{"rg", fileGroup, "递归搜索文本", "ripgrep 文本 搜索 grep search", "ripgrep", "rg --version", "grep"},
	{"grep", fileGroup, "文本搜索", "文本 匹配 search", "grep", "grep --version", "rg"},
	{"ffmpeg", fileGroup, "音视频处理", "视频 音频 video audio 转码", "ffmpeg", "ffmpeg -version", ""},
	{"ffprobe", fileGroup, "读取媒体信息", "视频 音频 video audio", "ffmpeg", "ffprobe -version", ""},
	{"git", codeGroup, "版本控制", "版本库 仓库 repository", "git", "git --version", ""},
	{"bash", codeGroup, "Shell 命令解释器", "shell 终端", "bash", "bash --version", ""},
	{"python3", codeGroup, "Python 3 解释器", "python py 脚本 数据分析", "python3", "python3 --version", ""},
	{"pip", codeGroup, "Python 包管理器", "python pip3 包管理", "", "python3 -m pip --version", ""},
	{"node", codeGroup, "Node.js 运行时", "nodejs javascript js", "", "node --version", ""},
	{"npm", codeGroup, "Node.js 包管理器", "nodejs javascript js", "npm", "npm --version", ""},
	{"pandas", pythonGroup, "表格与数据分析", "数据分析 csv excel dataframe", "", "import pandas as pd", ""},
	{"numpy", pythonGroup, "数组与数值计算", "数据分析 数学 array", "", "import numpy as np", ""},
	{"matplotlib", pythonGroup, "绘图与可视化", "图表 chart plot 数据分析", "", "import matplotlib.pyplot as plt", ""},
	{"openpyxl", pythonGroup, "读取和生成 Excel 文件", "office xlsx 表格", "", "import openpyxl", ""},
	{"python-docx", pythonGroup, "读取和生成 Word 文档", "office docx 文档", "", "import docx", ""},
	{"pymupdf", pythonGroup, "处理 PDF 文档", "office pdf fitz 文档", "", "import pymupdf", ""},
	{"pillow", pythonGroup, "图像处理", "图片 pil image", "", "from PIL import Image", ""},
	{"requests", pythonGroup, "Python HTTP 客户端", "http 请求", "", "import requests", "python3:urllib.request curl"},
	{"clickhouse-connect", pythonGroup, "ClickHouse Python 客户端", "clickhouse ck SQL 数据库", "", "import clickhouse_connect", "clickhouse-client"},
	{"clickhouse-driver", pythonGroup, "ClickHouse Python 驱动", "clickhouse ck SQL 数据库", "", "import clickhouse_driver", "clickhouse-client"},
	{"psycopg2", pythonGroup, "PostgreSQL Python 驱动", "postgres SQL 数据库", "", "import psycopg2", "psql"},
	{"pymysql", pythonGroup, "MySQL Python 驱动", "mysql SQL 数据库", "", "import pymysql", "mysql mariadb"},
}

var shellAliases = map[string]string{
	"clickhouse": "clickhouse-client", "ck": "clickhouse-client", "postgres": "psql", "postgresql": "psql", "pg": "psql",
	"redis": "redis-cli", "netcat": "nc", "ripgrep": "rg", "nodejs": "node", "node.js": "node", "python": "python3", "py": "python3",
	"fitz": "pymupdf", "docx": "python-docx", "pil": "pillow", "openssh": "ssh", "sqlite": "sqlite3",
}

type shellEntry struct {
	Name         string   `json:"name"`
	Group        string   `json:"group"`
	Kind         string   `json:"kind"`
	Description  string   `json:"description,omitempty"`
	Installed    bool     `json:"installed"`
	Version      string   `json:"version,omitempty"`
	Mode         string   `json:"mode,omitempty"`
	Usage        string   `json:"usage,omitempty"`
	Limitations  string   `json:"limitations,omitempty"`
	Alternatives []string `json:"alternatives,omitempty"`
}

func (e *shellInventory) describe(s shellSpec) shellEntry {
	v := shellEntry{Name: s.name, Group: s.group, Kind: "command", Description: s.description}
	if s.python() {
		v.Kind = "python"
		v.Version = e.python[s.name]
		v.Installed = v.Version != ""
	} else {
		v.Installed = e.commands[s.name] != ""
		if v.Installed {
			v.Version = e.packages[s.pkg]
		}
	}
	if !v.Installed {
		for _, alt := range strings.Fields(s.alternatives) {
			cmd, module, _ := strings.Cut(alt, ":")
			if e.commands[cmd] != "" {
				switch module {
				case "":
				case "json.tool", "zipfile", "tarfile", "gzip":
					alt = cmd + " -m " + module
				default:
					alt = cmd + " (import " + module + ")"
				}
				v.Alternatives = append(v.Alternatives, alt)
			}
		}
		return v
	}
	v.Usage = s.usage
	switch s.name {
	case "psql":
		// Debian's postgresql-client is a metapackage. pg_wrapper uses
		// the newest installed major for psql.
		highest := 0
		for pkg, version := range e.packages {
			if tag, ok := strings.CutPrefix(pkg, "postgresql-client-"); ok {
				if major, err := strconv.Atoi(tag); err == nil && major > highest {
					highest, v.Version = major, version
				}
			}
		}
	case "node":
		v.Version = e.nodeVersion
	case "pip":
		v.Version = e.python["pip"]
	case "clickhouse-client":
		v.Mode = e.clickhouseMode
		switch v.Mode {
		case "http":
			v.Limitations = "HTTP 兼容模式仅支持有限参数，不支持交互、参数化查询或 --ask-password。请先查看 clickhouse-client --help。"
		case "":
			v.Mode = "unknown"
			v.Limitations = "请用 clickhouse-client --version 确认运行模式。"
		}
	case "ssh", "scp", "sftp", "sshpass":
		v.Limitations = "仅为本地客户端。目标地址、身份验证与访问权限需另行确认，勿在命令中写入密码。"
	}
	return v
}

func (e *shellInventory) lookup(name string) (shellEntry, bool) {
	q := strings.ToLower(strings.TrimSpace(name))
	python := strings.HasPrefix(q, "python:")
	q = strings.TrimPrefix(q, "python:")
	if alias, ok := shellAliases[q]; ok && (!python || q == "fitz" || q == "docx" || q == "pil") {
		q = alias
	}
	for _, s := range shellCatalog {
		if (!s.python() && !python && s.name == q) || (s.python() && s.name == distName(q)) {
			return e.describe(s), true
		}
	}
	if !python && e.commands[q] != "" {
		return shellEntry{Name: q, Kind: "command", Group: "其他命令", Installed: true}, true
	}
	if version := e.python[distName(q)]; version != "" {
		return shellEntry{Name: distName(q), Group: pythonGroup, Kind: "python", Installed: true, Version: version}, true
	}
	return shellEntry{}, false
}

func (e *shellInventory) groups() map[string][]string {
	groups := map[string][]string{}
	for _, s := range shellCatalog {
		if e.describe(s).Installed {
			groups[s.group] = append(groups[s.group], s.name)
		}
	}
	return groups
}

func (e *shellInventory) search(query string) []shellEntry {
	query = strings.ToLower(strings.TrimSpace(query))
	python := strings.HasPrefix(query, "python:")
	q := strings.TrimSpace(strings.TrimPrefix(query, "python:"))
	if q == "" {
		q = "python"
	}
	results := []shellEntry{}
	seen := map[string]bool{}
	add := func(v shellEntry) {
		if !seen[v.Name] && len(results) < shellSearchLimit {
			results = append(results, v)
			seen[v.Name] = true
		}
	}
	if v, ok := e.lookup(query); ok {
		add(v)
	}
	for _, s := range shellCatalog {
		if python && !s.python() {
			continue
		}
		haystack := strings.ToLower(strings.Join([]string{s.name, s.group, shellGroupKeywords[s.group], s.description, s.keywords}, " "))
		for _, word := range strings.Fields(q) {
			if !strings.Contains(haystack, word) {
				haystack = ""
				break
			}
		}
		if haystack != "" {
			add(e.describe(s))
		}
	}
	var names []string
	for name := range e.python {
		if strings.Contains(name, distName(q)) {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	for _, name := range names {
		if v, ok := e.lookup("python:" + name); ok {
			add(v)
		}
	}
	if !python && len(q) >= 2 && len(results) < shellSearchLimit {
		names = names[:0]
		for name := range e.commands {
			if strings.Contains(name, q) {
				names = append(names, name)
			}
		}
		sort.Strings(names)
		for _, name := range names {
			if v, ok := e.lookup(name); ok {
				add(v)
			}
			if len(results) == shellSearchLimit {
				break
			}
		}
	}
	return results
}
