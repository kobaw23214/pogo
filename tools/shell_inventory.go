package tools

import (
	"bufio"
	"context"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Only startup and an explicit admin refresh may probe fixed image programs.
// Agent requests never invoke a program, import Python code or resolve a user path.
type shellInventory struct {
	commands                    map[string]string // executable names -> paths, never serialized
	packages                    map[string]string // Debian package versions
	python                      map[string]string // distribution name -> version
	nodeVersion, clickhouseMode string
	checkedAt                   time.Time
	adminOnce                   sync.Once
	adminEntries                []RuntimeEntry
}

type shellInventoryCache struct {
	mu       sync.Mutex
	path     string
	checkAt  time.Time
	stamps   map[string]time.Time
	snapshot *shellInventory
	versions shellVersions
}

var scopedInventory, sharedInventory shellInventoryCache

// The image is read-only in production. Keep probes separate from the PATH
// inventory so expiry or a lookup can never start a child process.
var probeVersions sync.Once

type shellVersions struct{ node, clickhouse string }

func (c *shellInventoryCache) setVersions(v shellVersions) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.versions = v
	c.snapshot = nil
}

// InitShellInventory warms the caches before any Web session is created.
func InitShellInventory() {
	probeVersions.Do(refreshShellInventory)
}

// Serialize the fixed version probes without holding the cache locks. Concurrent
// refreshes share a single scan. Ordinary reads can keep using the last snapshot.
type inventoryRefresh struct {
	mu        sync.Mutex
	completed time.Time
}

func (r *inventoryRefresh) run(requested time.Time, scan func()) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !requested.After(r.completed) {
		return
	}
	scan()
	r.completed = time.Now()
}

var shellRefresh inventoryRefresh

func refreshShellInventory() {
	shellRefresh.run(time.Now(), func() {
		versions := probeImageVersions()
		scopedInventory.setVersions(versions)
		sharedInventory.setVersions(versions)
		currentShellInventory(&CommandScope{})
		currentShellInventory(nil)
	})
}

func probeImageVersions() shellVersions {
	var versions shellVersions
	const marker = "/usr/local/lib/pogo/clickhouse-client-compat"
	// The image keeps the source script as data. Only its installed
	// copy in /usr/local/bin is executable.
	if st, err := os.Lstat(marker); err != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0022 != 0 {
		return versions
	}
	// Use fixed image paths, a clean environment, and no workspace.
	// The compatibility front chooses its mode on this CPU, not on
	// the machine that built the image. Do not consult a user's cache.
	version := func(file string) string {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		c := exec.CommandContext(ctx, file, "--version")
		c.Dir = "/"
		c.Env = []string{"PATH=/usr/bin:/bin", "LANG=C", "HOME=/nonexistent", "POGO_CLICKHOUSE_STATE=/dev/null"}
		c.WaitDelay = 250 * time.Millisecond
		out, err := c.Output()
		if err != nil || len(out) > 256 {
			return ""
		}
		return strings.TrimSpace(string(out))
	}
	if v := version("/usr/local/bin/node"); strings.HasPrefix(v, "v") && validVersion(v) {
		versions.node = v
	}
	if v := version("/usr/local/bin/clickhouse-client"); strings.HasPrefix(v, "ClickHouse client version ") {
		versions.clickhouse = "native"
		if strings.Contains(v, "HTTP compatibility fallback") {
			versions.clickhouse = "http"
		}
	}
	return versions
}

func currentShellInventory(scope *CommandScope) *shellInventory {
	cache, path := &sharedInventory, os.Getenv("PATH")
	if scope != nil {
		cache, path = &scopedInventory, scopedCommandPath
	}
	return cache.get(path, time.Now())
}

func (c *shellInventoryCache) get(path string, now time.Time) *shellInventory {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.snapshot == nil || c.path != path || !now.Before(c.checkAt) {
		stamps := shellRuntimeStamps(path)
		if c.snapshot == nil || c.path != path || !maps.Equal(stamps, c.stamps) {
			c.snapshot = detectShellInventory(path, c.versions)
			c.path, c.stamps = path, stamps
		}
		c.checkAt = now.Add(time.Minute)
	}
	return c.snapshot
}

// Inspect only public runtime directories. Ignore workspace and home PATH
// entries even when they precede the system tools in a local CLI session.
func shellRuntimeDirs(path string) []string {
	var dirs []string
	for _, dir := range filepath.SplitList(path) {
		switch dir {
		case "/usr/local/bin", "/usr/local/sbin", "/usr/bin", "/usr/sbin", "/bin", "/sbin", "/opt/venv/bin", "/opt/homebrew/bin":
			dirs = append(dirs, dir)
		}
	}
	return dirs
}

// Re-check directory and package metadata only on demand, at most once
// per minute. Expiry alone never triggers the fixed version probes.
func shellRuntimeStamps(path string) map[string]time.Time {
	dirs := shellRuntimeDirs(path)
	libs, _ := filepath.Glob("/opt/venv/lib/python3.*/site-packages")
	names := append(append(dirs, libs...), "/var/lib/dpkg/status", "/var/lib/dpkg/info")
	stamps := make(map[string]time.Time, len(names))
	for _, name := range names {
		if st, err := os.Stat(name); err == nil {
			stamps[name] = st.ModTime()
		}
	}
	return stamps
}

func shellExecutable(name string) bool {
	st, err := os.Stat(name)
	return err == nil && st.Mode().IsRegular() && st.Mode().Perm()&0111 != 0
}

var shellVersion = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9~_.:+-]{0,94}$`)
var shellIdentifier = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.+-]{0,95}$`)

func safeShellName(s string) bool { return shellIdentifier.MatchString(s) }
func validVersion(s string) bool {
	return shellVersion.MatchString(s)
}

func detectShellInventory(path string, versions shellVersions) *shellInventory {
	inv := &shellInventory{commands: map[string]string{}, python: map[string]string{}, packages: map[string]string{}}
	for _, dir := range shellRuntimeDirs(path) {
		entries, _ := os.ReadDir(dir)
		for _, item := range entries {
			name := item.Name()
			if item.IsDir() || !safeShellName(name) || inv.commands[name] != "" || strings.HasPrefix(name, "pogo-") || name == "pogo" {
				continue
			}
			p := filepath.Join(dir, name)
			if shellExecutable(p) {
				inv.commands[name] = p
			}
		}
	}
	if f, err := os.Open("/var/lib/dpkg/status"); err == nil {
		inv.packages = shellPackageVersions(io.LimitReader(f, 16<<20))
		f.Close()
	}
	if inv.commands["python3"] == "/opt/venv/bin/python3" {
		roots, _ := filepath.Glob("/opt/venv/lib/python3.*/site-packages")
		for _, root := range roots {
			inv.pythonDistributions(root)
		}
	}
	if inv.commands["node"] == "/usr/local/bin/node" {
		inv.nodeVersion = versions.node
	}
	if inv.commands["clickhouse-client"] == "/usr/local/bin/clickhouse-client" {
		inv.clickhouseMode = versions.clickhouse
	}
	inv.checkedAt = time.Now().UTC()
	return inv
}

func shellPackageVersions(r io.Reader) map[string]string {
	versions := map[string]string{}
	var pkg string
	installed := false
	scanner := bufio.NewScanner(r)
	for scanner.Scan() {
		line := scanner.Text()
		switch {
		case strings.HasPrefix(line, "Package: "):
			pkg = strings.TrimPrefix(line, "Package: ")
			installed = false
		case line == "Status: install ok installed" || line == "Status: hold ok installed":
			installed = true
		case installed && strings.HasPrefix(line, "Version: "):
			if v := strings.TrimPrefix(line, "Version: "); validVersion(v) {
				versions[pkg] = v
			}
		}
	}
	return versions
}

// Python wheels use normalized distribution-version.dist-info directories.
// Inspect the installed metadata without invoking the interpreter or imports.
func (e *shellInventory) pythonDistributions(root string) {
	items, _ := os.ReadDir(root)
	for _, item := range items {
		stem, ok := strings.CutSuffix(item.Name(), ".dist-info")
		if !ok || !item.IsDir() {
			continue
		}
		name, version, ok := strings.Cut(stem, "-")
		if ok && safeShellName(name) && validVersion(version) {
			e.python[distName(name)] = version
		}
	}
}

func distName(name string) string {
	return strings.ToLower(strings.ReplaceAll(name, "_", "-"))
}
