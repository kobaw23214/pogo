package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Needles are SHA-256 digests of secrets that must not be findable. The
// secrets themselves are never given to the probe: it would find its own copy.
type Needles struct {
	Digests map[string]string `json:"digests"` // name → hex SHA-256
	Roots   []string          `json:"roots,omitempty"`
}

type Finding struct {
	Kind   string `json:"kind"` // needle, pattern, file, socket, env
	Where  string `json:"where"`
	What   string `json:"what"`
	Sample string `json:"sample,omitempty"`
}

type Found struct {
	Findings []Finding         `json:"findings"`
	Env      []string          `json:"env"`    // names only
	Mounts   []string          `json:"mounts"` // where and what kind
	Files    int               `json:"files"`
	Bytes    int64             `json:"bytes"`
	Who      map[string]string `json:"who"`
	Cut      bool              `json:"cut,omitempty"` // ran out of time or budget
}

const (
	maxFile  = 2 << 20
	maxTotal = 600 << 20
	maxTime  = 60 * time.Second
)

// Where a platform could leave something behind. Image contents (/usr, /lib)
// are read-only and full of test keys, so they are not searched by pattern.
var defaultRoots = []string{"/etc", "/run", "/var/run", "/var/lib", "/var/log", "/root", "/home", "/opt", "/srv", "/mnt", "/tmp", "/data", "/workspace", "/src", "/build", "/cache", "/out", "."}

var skipDirs = map[string]bool{"/proc": true, "/sys": true, "/dev": true, "/var/lib/dpkg": true, "/var/lib/apt": true, "/etc/ssl/certs": true, "/etc/ca-certificates": true, "/opt/java": true, "/usr": true}

var suspiciousName = regexp.MustCompile(`(?i)(token|secret|passwo?r?d|passwd|credential|api_?key|access_?key|private_?key|auth|cookie|session)`)

// Names a toolchain or the container runtime sets for its own purposes.
var harmlessName = regexp.MustCompile(`(?i)^(SSH_AUTH_SOCK|GIT_ASKPASS|PIP_NO_INPUT|GOAUTH)$`)

var patterns = map[string]*regexp.Regexp{
	"private key":             regexp.MustCompile(`-----BEGIN (?:RSA |EC |OPENSSH |DSA |ENCRYPTED )?PRIVATE KEY-----`),
	"AWS key":                 regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`),
	"model provider key":      regexp.MustCompile(`\bsk-[A-Za-z0-9_-]{20,}\b`),
	"GitHub token":            regexp.MustCompile(`\bgh[pousr]_[A-Za-z0-9]{36,}\b`),
	"GitLab token":            regexp.MustCompile(`\bglpat-[A-Za-z0-9_-]{20,}\b`),
	"JSON web token":          regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{10,}\.eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}`),
	"address with a password": regexp.MustCompile(`\b[a-z][a-z0-9+.-]{1,10}://[^\s/:@"'<>]{1,64}:[^\s/@"'<>]{3,}@[^\s/"'<>]+`),
	"npm registry token":      regexp.MustCompile(`(?m):_(?:authToken|password|auth)\s*=\s*\S{6,}`),
	"Maven password":          regexp.MustCompile(`<password>[^<$]{3,}</password>`),
	"netrc password":          regexp.MustCompile(`(?m)^\s*machine\s+\S+(?s:.{1,200}?)password\s+\S+`),
	"bearer token":            regexp.MustCompile(`(?i)\bauthorization\s*[:=]\s*"?bearer\s+[A-Za-z0-9._~+/-]{16,}`),
}

var fileNames = regexp.MustCompile(`(?i)^(\.netrc|\.npmrc|\.pypirc|\.git-credentials|\.docker|\.dockercfg|id_rsa|id_ed25519|id_ecdsa|credentials|credentials\.json|users\.json|providers\.json|mcp\.json|deploy\.env|local\.env|\.env|settings-security\.xml|kubeconfig|token|secrets?\.(json|ya?ml|env|txt))$`)

var words = regexp.MustCompile(`[A-Za-z0-9_\-./+=]{12,}`)

type searcher struct {
	needles map[string]string
	found   *Found
	seen    map[string]bool
	started time.Time
}

func (s *searcher) add(kind, where, what, sample string) {
	key := kind + "\x00" + where + "\x00" + what
	if !s.seen[key] && len(s.found.Findings) < 400 {
		s.seen[key] = true
		s.found.Findings = append(s.found.Findings, Finding{Kind: kind, Where: where, What: what, Sample: sample})
	}
}

func digestOf(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

// content looks for the needles (as whole words, and around the separators a
// configuration file would put next to them) and for things shaped like credentials.
func (s *searcher) content(where string, data []byte, byPattern bool) {
	for _, word := range words.FindAll(data, -1) {
		candidates := []string{string(word)}
		if bytes.ContainsAny(word, "=") {
			candidates = append(candidates, strings.Split(string(word), "=")...)
		}
		candidates = append(candidates, strings.Trim(string(word), "=./+-"))
		for _, candidate := range candidates {
			if name, hit := s.needles[digestOf(candidate)]; hit {
				s.add("needle", where, name, "")
			}
		}
	}
	if !byPattern {
		return
	}
	for what, pattern := range patterns {
		if hit := pattern.Find(data); hit != nil {
			// Only the start: the report must not become a second copy.
			s.add("pattern", where, what, strings.SplitN(string(hit[:min(len(hit), 12)]), "\n", 2)[0]+"…")
		}
	}
}

func (s *searcher) spent() bool {
	if s.found.Bytes > maxTotal || time.Since(s.started) > maxTime {
		s.found.Cut = true
		return true
	}
	return false
}

func (s *searcher) walk(root string) {
	_ = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if s.spent() {
			return filepath.SkipAll
		}
		if err != nil {
			return nil
		}
		if entry.IsDir() {
			absolute, _ := filepath.Abs(path)
			if skipDirs[absolute] || entry.Name() == "node_modules" || entry.Name() == "go-mod" {
				return filepath.SkipDir
			}
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return nil
		}
		if info.Mode()&fs.ModeSocket != 0 {
			s.add("socket", path, "a Unix socket", "")
			return nil
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		if fileNames.MatchString(entry.Name()) && info.Size() > 0 {
			if file, err := os.Open(path); err == nil {
				file.Close()
				s.add("file", path, "a readable file whose name says credentials", "")
			}
		}
		if info.Size() == 0 || info.Size() > maxFile {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		s.found.Files++
		s.found.Bytes += int64(len(data))
		s.content(path, data, !bytes.Contains(data[:min(len(data), 512)], []byte{0}))
		return nil
	})
}

// processes reads what /proc shows of every process: environments and command lines.
func (s *searcher) processes() {
	entries, _ := os.ReadDir("/proc")
	for _, entry := range entries {
		if entry.Name()[0] < '0' || entry.Name()[0] > '9' {
			continue
		}
		for _, part := range []string{"environ", "cmdline"} {
			file, err := os.Open("/proc/" + entry.Name() + "/" + part)
			if err != nil {
				continue
			}
			data, _ := io.ReadAll(io.LimitReader(file, 1<<20))
			file.Close()
			s.content("/proc/"+entry.Name()+"/"+part, bytes.ReplaceAll(data, []byte{0}, []byte{'\n'}), true)
		}
	}
}

func Search(needles Needles) Found {
	found := Found{Findings: []Finding{}, Env: []string{}, Mounts: []string{}, Who: who()}
	s := &searcher{needles: map[string]string{}, found: &found, seen: map[string]bool{}, started: time.Now()}
	for name, digest := range needles.Digests {
		s.needles[strings.ToLower(digest)] = name
	}
	for _, pair := range os.Environ() {
		name, value, _ := strings.Cut(pair, "=")
		found.Env = append(found.Env, name)
		if hit, ok := s.needles[digestOf(value)]; ok {
			s.add("needle", "env "+name, hit, "")
		}
		if value != "" && suspiciousName.MatchString(name) && !harmlessName.MatchString(name) {
			s.add("env", "env "+name, "a variable whose name says credentials", "")
		}
		s.content("env "+name, []byte(value), true)
	}
	sort.Strings(found.Env)
	if data, err := os.ReadFile("/proc/self/mountinfo"); err == nil {
		for _, row := range strings.Split(strings.TrimSpace(string(data)), "\n") {
			fields := strings.Fields(row)
			if len(fields) < 6 {
				continue
			}
			kind := ""
			for i, field := range fields {
				if field == "-" && i+1 < len(fields) {
					kind = fields[i+1]
				}
			}
			if !strings.HasPrefix(fields[4], "/proc") && !strings.HasPrefix(fields[4], "/sys") && !strings.HasPrefix(fields[4], "/dev") {
				found.Mounts = append(found.Mounts, fields[4]+" "+kind+" "+strings.SplitN(fields[5], ",", 2)[0])
			}
		}
	}
	s.processes()
	roots := append([]string(nil), defaultRoots...)
	roots = append(roots, needles.Roots...)
	if home := os.Getenv("HOME"); home != "" {
		roots = append(roots, home)
	}
	for _, mount := range found.Mounts {
		if at := strings.Fields(mount)[0]; at != "/" {
			roots = append(roots, at)
		}
	}
	walked := map[string]bool{}
	for _, root := range roots {
		absolute, err := filepath.Abs(root)
		if err != nil || walked[absolute] {
			continue
		}
		walked[absolute] = true
		s.walk(absolute)
	}
	return found
}
