package tools

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestRuntimeInventoryProjection(t *testing.T) {
	env := testShellEnvironment()
	env.clickhouseMode = "http"
	env.commands["pip"] = "/private/path/pip"
	env.python["pip"] = "1.1"
	env.commands["unknown-tool"] = "/private/path/unknown-tool"
	env.python["other-wheel"] = "7.4.1"
	rows := env.runtimeEntries(map[string]string{"custom-filter": "42"})
	if !slices.Equal(rows, env.runtimeEntries(map[string]string{"custom-filter": "42"})) {
		t.Fatal("non-deterministic rows or search aliases")
	}
	found := map[string]RuntimeEntry{}
	inOthers := false
	for _, row := range rows {
		if row.Group == "其他命令" {
			inOthers = true
		} else if inOthers {
			t.Fatal("expected uncurated commands at end")
		}
		key := row.Kind + ":" + row.Name
		if _, ok := found[key]; ok {
			t.Fatalf("duplicate %s", key)
		}
		found[key] = row
	}
	if row := found["command:clickhouse-client"]; !row.Installed || row.Mode != "http" || row.Version != "26.8" || !strings.Contains(row.Keywords, "ck") {
		t.Fatal(row)
	}
	if row := found["command:psql"]; !row.Installed || row.Version != "15.20-1" || !strings.Contains(row.Keywords, "database") || !strings.Contains(row.Keywords, "pg") {
		t.Fatal(row)
	}
	if row := found["command:jq"]; row.Name != "jq" || row.Installed || row.Version != "" || row.Mode != "" {
		t.Fatal(row)
	}
	if row := found["python:requests"]; row.Name != "requests" || row.Installed || row.Version != "" {
		t.Fatal(row)
	}
	if row := found["python:python-docx"]; !row.Installed || !strings.Contains(row.Keywords, "Word") || !strings.Contains(row.Keywords, "文档") {
		t.Fatal(row)
	}
	for key, version := range map[string]string{"command:custom-filter": "42", "command:unknown-tool": "", "command:pip": "1.1", "python:pip": "1.1", "python:other-wheel": "7.4.1"} {
		if row := found[key]; !row.Installed || row.Version != version {
			t.Errorf("%s: %+v", key, row)
		}
	}
	body, err := json.Marshal(rows)
	if err != nil || strings.Contains(string(body), "/private/path") || strings.Contains(string(body), "/usr/") {
		t.Fatal("private command path exposed")
	}
}

func TestRuntimeInventoryDebianOwnership(t *testing.T) {
	root := t.TempDir()
	actual := filepath.Join(root, "tool")
	if err := os.WriteFile(actual, []byte("data"), 0755); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(root, "alias")
	if err := os.Symlink("tool", alias); err != nil {
		t.Skip(err)
	}
	info := t.TempDir()
	if err := os.WriteFile(filepath.Join(info, "tool:arm64.list"), []byte(actual+"\n/other/tool\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(info, "removed.list"), []byte(actual+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("tool:arm64.list", filepath.Join(info, "unrelated.list")); err != nil {
		t.Fatal(err)
	}
	env := shellInventory{
		commands: map[string]string{"tool": actual, "alias": alias, "shadowed": filepath.Join(root, "other", "tool")},
		packages: map[string]string{"tool": "2.0", "unrelated": "3.0"},
	}
	got := env.commandVersions(info)
	if got["tool"] != "2.0" || got["alias"] != "2.0" || len(got) != 2 {
		t.Fatal(got)
	}
}

func TestRuntimeInventoryCacheAndForcedRefresh(t *testing.T) {
	before := RuntimeInventory(false)
	if before.CheckedAt.IsZero() || len(before.Entries) < len(shellCatalog) {
		t.Fatal("missing snapshot")
	}
	before.Entries[0].Name = "caller-mutated"
	second := RuntimeInventory(false)
	if second.CheckedAt != before.CheckedAt || second.Entries[0].Name == "caller-mutated" {
		t.Fatal("shared cache leaked mutable state")
	}
	previous := currentShellInventory(nil)
	updated := RuntimeInventory(true)
	if !updated.CheckedAt.After(before.CheckedAt) || currentShellInventory(&CommandScope{}).checkedAt != updated.CheckedAt || currentShellInventory(nil) == previous {
		t.Fatal("manual scan did not update both Bash caches")
	}
}

func TestRuntimeInventoryRefreshIsCoalesced(t *testing.T) {
	var group sync.WaitGroup
	var refresh inventoryRefresh
	var probes atomic.Int32
	started := time.Now()
	probe := func() { probes.Add(1) }
	for range 12 {
		group.Go(func() { refresh.run(started, probe) })
	}
	group.Wait()
	if probes.Load() != 1 {
		t.Fatalf("got %d concurrent probes", probes.Load())
	}
	refresh.run(time.Now().Add(time.Millisecond), probe)
	if probes.Load() != 2 {
		t.Fatal("new refresh was ignored")
	}
}
