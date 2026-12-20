package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func testShellEnvironment() *shellInventory {
	return &shellInventory{
		commands:       map[string]string{"ssh": "/usr/bin/ssh", "clickhouse-client": "/usr/local/bin/clickhouse-client", "psql": "/usr/bin/psql", "python3": "/opt/venv/bin/python3", "grep": "/usr/bin/grep", "custom-filter": "/usr/bin/custom-filter"},
		python:         map[string]string{"python-docx": "1.2.0", "openpyxl": "3.1.5", "pandas": "3.0", "custom-driver": "1.2"},
		packages:       map[string]string{"openssh-client": "1:9.2", "clickhouse-client": "26.8", "postgresql-client": "15+248", "postgresql-client-15": "15.20-1"},
		clickhouseMode: "native",
	}
}

func TestShellDescribeCatalog(t *testing.T) {
	env := testShellEnvironment()
	for query, want := range map[string]string{"数据库": "clickhouse-client", "database": "psql", "远程连接": "ssh", "remote access": "ssh", "Excel": "openpyxl", "custom-filter": "custom-filter", "python:custom_driver": "custom-driver", "PYTHON 库": "pandas", "CK": "clickhouse-client", "postgres": "psql", "python:docx": "python-docx"} {
		rows := env.search(query)
		if !slices.ContainsFunc(rows, func(e shellEntry) bool { return e.Name == want && e.Installed }) {
			t.Errorf("%q missing %q: %+v", query, want, rows)
		}
	}
	for alias, version := range map[string]string{"OpenSSH": "1:9.2", "ClickHouse": "26.8", "PG": "15.20-1", "docx": "1.2.0", "python:custom_driver": "1.2"} {
		v, ok := env.lookup(alias)
		if !ok || !v.Installed || v.Version != version {
			t.Errorf("%s: %+v", alias, v)
		}
	}
	if _, ok := env.lookup("python:ssh"); ok {
		t.Fatal("CLI leaked into library lookup")
	}
	if v, _ := env.lookup("ck"); v.Mode != "native" || v.Limitations != "" {
		t.Errorf("native: %+v", v)
	}
	env.clickhouseMode = "http"
	if v, _ := env.lookup("ck"); v.Mode != "http" || !strings.Contains(v.Limitations, "HTTP") {
		t.Errorf("fallback: %+v", v)
	}
	for name, alt := range map[string]string{"jq": "python3 -m json.tool", "rg": "grep", "python:clickhouse_driver": "clickhouse-client", "sqlite3": "python3 (import sqlite3)"} {
		if v, ok := env.lookup(name); !ok || v.Installed || !slices.Contains(v.Alternatives, alt) {
			t.Errorf("%s: %+v", name, v)
		}
	}
	if v, _ := env.lookup("redis-cli"); len(v.Alternatives) > 0 {
		t.Fatal("unexpected alternative")
	}
	for i := 0; i < 100; i++ {
		env.commands[fmt.Sprintf("demo-%d", i)] = "present"
	}
	first, second := env.search("demo"), env.search("demo")
	if len(first) != shellSearchLimit || fmt.Sprint(first) != fmt.Sprint(second) {
		t.Fatal("search must be bounded and stable")
	}
	summary := env.summary()
	if !strings.Contains(summary, "ssh") || !strings.Contains(summary, "pandas") || !strings.Contains(summary, "shell_describe") || strings.Contains(summary, "mysql") || strings.Contains(summary, "/usr") {
		t.Fatal(summary)
	}
	if slices.Contains(env.groups()[dbGroup], "redis-cli") {
		t.Fatal("overview contains unavailable command")
	}
}

func TestShellDescribeOfflineAndScopes(t *testing.T) {
	for _, tc := range []struct {
		net          bool
		egress, want string
	}{{false, "", "disabled"}, {false, "/secret/path", "proxy_allowlist"}, {true, "", "enabled"}} {
		s := &ShellDescribe{Scope: &CommandScope{Cwd: "/secret/project", Network: tc.net, Egress: tc.egress}}
		for args, field := range map[string]string{`{}`: "groups", `{"query":"数据库"}`: "results", `{"name":"ssh"}`: "tool", `{"name":"unknown_1234"}`: "found"} {
			r, err := s.Execute(t.Context(), json.RawMessage(args))
			var reply map[string]any
			if err != nil || json.Unmarshal([]byte(r.Text), &reply) != nil || reply[field] == nil || reply["network"] != tc.want || strings.Contains(r.Text, "/secret/") {
				t.Fatalf("%s: %v %q", args, err, r.Text)
			}
		}
	}
	s := &ShellDescribe{Scope: &CommandScope{Cwd: "/workspace"}}
	for _, args := range []string{`{"name":"../ssh"}`, `{"query":"sql","name":"mysql"}`, `{"name":"ssh;echo bad"}`, `{"command":"pwd"}`, `{}{}`, `null`} {
		if _, err := s.Execute(t.Context(), json.RawMessage(args)); err == nil {
			t.Errorf("accepted %s", args)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := s.Execute(ctx, json.RawMessage("{}")); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := (&ShellDescribe{Scope: NoCommandScope()}).Execute(t.Context(), json.RawMessage("{}")); err == nil {
		t.Fatal("refused scope")
	}
}

func TestShellInventoryOnlyUsesRuntimeFiles(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "executed")
	if err := os.WriteFile(filepath.Join(dir, "ssh"), []byte("#!/bin/sh\ntouch "+marker), 0755); err != nil {
		t.Fatal(err)
	}
	env := detectShellInventory(dir, shellVersions{})
	if len(env.commands) != 0 {
		t.Fatal("enumerated private PATH")
	}
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("executed a PATH candidate")
	}
	for _, name := range []string{"Data_lib-2.0.dist-info", "no-version", "unrelated"} {
		if err := os.Mkdir(filepath.Join(dir, name), 0755); err != nil {
			t.Fatal(err)
		}
	}
	env.pythonDistributions(dir)
	if len(env.python) != 1 || env.python["data-lib"] != "2.0" {
		t.Fatal(env.python)
	}
	versions := shellPackageVersions(strings.NewReader("Package: first\nStatus: install ok installed\nVersion: 1:2.3-1\n\nPackage: second\nStatus: deinstall ok config-files\nVersion: 4\n"))
	if len(versions) != 1 || versions["first"] != "1:2.3-1" {
		t.Fatal(versions)
	}
	var cache shellInventoryCache
	now := time.Now()
	one := cache.get("", now)
	if cache.get("", now.Add(time.Second)) != one || cache.get("", now.Add(time.Minute)) != one {
		t.Fatal("cache lifetime")
	}
	cache.stamps["changed"] = now
	if cache.get("", now.Add(2*time.Minute)) == one {
		t.Fatal("missed changed package metadata")
	}
	if cache.get("a", now) == cache.get("b", now) {
		t.Fatal("cache survived PATH change")
	}
}

func TestShellInventoryInPogoImage(t *testing.T) {
	if os.Getenv("POGO_SHELL_INVENTORY_TEST") != "1" {
		t.Skip("requires the Pogo Linux container")
	}
	InitShellInventory()
	s := &CommandScope{Cwd: t.TempDir()}
	env := currentShellInventory(s)
	for _, name := range []string{"ssh", "sshpass", "psql", "mysql", "clickhouse-client", "zip", "unzip", "python3", "node", "pandas", "openpyxl", "python-docx", "pymupdf"} {
		v, ok := env.lookup(name)
		if !ok || !v.Installed || v.Version == "" {
			t.Errorf("%s: %+v", name, v)
		}
		t.Log(name, v.Version, v.Mode)
	}
	if env.clickhouseMode != "native" && env.clickhouseMode != "http" {
		t.Fatalf("unknown ClickHouse mode: %s", env.clickhouseMode)
	}
	for name, alt := range map[string]string{"jq": "json.tool", "python:clickhouse_connect": "clickhouse-client"} {
		if h := shellMissingHint(s, name); !strings.Contains(h, alt) {
			t.Errorf("%s: %s", name, h)
		}
	}
	if shellMissingHint(s, "ssh") != "" {
		t.Fatal("available program marked missing")
	}
}
