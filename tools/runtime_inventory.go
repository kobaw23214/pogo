package tools

import (
	"bufio"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"
)

// RuntimeSnapshot is the public, path-free projection of the local Bash
// environment. A separate runtime (e.g. plugins) reports its own inventory.
type RuntimeSnapshot struct {
	CheckedAt time.Time      `json:"checked_at"`
	Entries   []RuntimeEntry `json:"entries"`
}

type RuntimeEntry struct {
	Name      string `json:"name"`
	Kind      string `json:"kind"`
	Group     string `json:"group"`
	Version   string `json:"version"`
	Mode      string `json:"mode"`
	Keywords  string `json:"keywords"`
	Installed bool   `json:"installed"`
}

// RuntimeInventory uses the same fixed PATH and metadata as scoped Bash.
// Only the authenticated management endpoint should request a fresh probe.
func RuntimeInventory(refresh bool) RuntimeSnapshot {
	if refresh {
		refreshShellInventory()
	}
	env := currentShellInventory(&CommandScope{})
	env.adminOnce.Do(func() {
		env.adminEntries = env.runtimeEntries(env.commandVersions("/var/lib/dpkg/info"))
	})
	return RuntimeSnapshot{CheckedAt: env.checkedAt, Entries: slices.Clone(env.adminEntries)}
}

// Curated entries retain the shell_describe ordering and include absent
// packages. Additional discoveries are sorted within their own groups.
func (e *shellInventory) runtimeEntries(versions map[string]string) []RuntimeEntry {
	result := make([]RuntimeEntry, 0, len(shellCatalog)+len(e.commands)+len(e.python))
	commands, libs := map[string]bool{}, map[string]bool{}
	for _, spec := range shellCatalog {
		item := e.describe(spec)
		if spec.python() {
			libs[spec.name] = true
		} else {
			commands[spec.name] = true
			if item.Installed && item.Version == "" {
				item.Version = versions[spec.name]
			}
		}
		var aliases []string
		for alias, name := range shellAliases {
			if name == spec.name {
				aliases = append(aliases, alias)
			}
		}
		sort.Strings(aliases)
		keys := []string{spec.description, spec.keywords, shellGroupKeywords[spec.group]}
		result = append(result, RuntimeEntry{
			Name: item.Name, Kind: item.Kind, Group: item.Group, Installed: item.Installed,
			Version: item.Version, Mode: item.Mode, Keywords: strings.Join(append(keys, aliases...), " "),
		})
	}
	// Do not look these up through aliases. E.g. python and python3 may
	// both exist, and pip denotes both an executable and a distribution.
	additional := func(items map[string]string, known map[string]bool) []string {
		var names []string
		for name := range items {
			if !known[name] {
				names = append(names, name)
			}
		}
		sort.Strings(names)
		return names
	}
	for _, name := range additional(e.python, libs) {
		result = append(result, RuntimeEntry{Name: name, Kind: "python", Group: pythonGroup, Version: e.python[name], Installed: true, Keywords: shellGroupKeywords[pythonGroup]})
	}
	for _, name := range additional(e.commands, commands) {
		result = append(result, RuntimeEntry{Name: name, Kind: "command", Group: "其他命令", Version: versions[name], Installed: true})
	}
	return result
}

// Resolve package ownership from local Debian manifests. Never run discovered
// commands to obtain versions. Match by path rather than executable basename,
// since a different program may shadow a packaged one earlier on PATH.
func (e *shellInventory) commandVersions(infoDir string) map[string]string {
	versions := make(map[string]string)
	if len(e.packages) == 0 {
		return versions
	}
	wanted := map[string][]string{}
	for name, p := range e.commands {
		wanted[p] = append(wanted[p], name)
		if resolved, err := filepath.EvalSymlinks(p); err == nil && resolved != p {
			wanted[resolved] = append(wanted[resolved], name)
		}
	}
	// On merged-/usr installations .list files can keep the old spelling.
	for _, dir := range []string{"/bin", "/sbin"} {
		if target, err := filepath.EvalSymlinks(dir); err == nil && target == "/usr"+dir {
			for p, names := range wanted {
				if filepath.Dir(p) == target {
					wanted[strings.TrimPrefix(p, "/usr")] = names
				}
			}
		}
	}
	lists, _ := os.ReadDir(infoDir)
	const budget = 64 << 20
	remaining := int64(budget)
	for _, file := range lists {
		stem, ok := strings.CutSuffix(file.Name(), ".list")
		if !ok || !file.Type().IsRegular() {
			continue
		}
		pkg, _, _ := strings.Cut(stem, ":")
		version := e.packages[pkg]
		if version == "" {
			continue
		}
		f, err := os.Open(filepath.Join(infoDir, file.Name()))
		if err != nil {
			continue
		}
		reader := &io.LimitedReader{R: f, N: remaining}
		lines := bufio.NewScanner(reader)
		for lines.Scan() {
			for _, name := range wanted[lines.Text()] {
				versions[name] = version
			}
		}
		f.Close()
		remaining = reader.N
		if remaining == 0 {
			break
		}
	}
	return versions
}
