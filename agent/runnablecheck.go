package agent

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// Is there anything here to run?
//
// The completion audit asks a model that changed files to run what the project
// already has. Where the project has nothing to run, the audit can only buy "I
// read it again" for the price of a round: notes in a folder of notes, a script
// among scripts. So before it is sent the host looks, by name alone, for a test
// or for a build or test manifest beside the files that were changed and in the
// directories above them, up to the working directory.
//
// It reads names, and the scripts of a package.json; it runs nothing and opens
// no source file. The answer errs toward "yes": an unknown working directory, a
// manifest that only might hold a test command, a project file two levels up
// all keep the audit, which is what it did before this question was asked.

// checkManifests are the files that give a directory a build or a test command
// of its own.
var checkManifests = map[string]bool{
	"go.mod": true, "go.work": true,
	"Makefile": true, "makefile": true, "GNUmakefile": true, "justfile": true, "Justfile": true,
	"Taskfile.yml": true, "Taskfile.yaml": true,
	"pyproject.toml": true, "setup.py": true, "setup.cfg": true, "pytest.ini": true, "tox.ini": true, "noxfile.py": true,
	"Cargo.toml": true, "pom.xml": true, "build.gradle": true, "build.gradle.kts": true, "build.sbt": true,
	"CMakeLists.txt": true, "meson.build": true, "build.zig": true, "Package.swift": true,
	"Rakefile": true, "Gemfile": true, "composer.json": true, "mix.exs": true, "pubspec.yaml": true,
	"deno.json": true, "deno.jsonc": true,
}

// checkManifestSuffixes are the project files that are named after the project.
var checkManifestSuffixes = []string{".csproj", ".fsproj", ".sln", ".cabal", ".gemspec"}

// testDirs are the directory names that hold tests, the ones looksLikeTestFile
// goes by.
var testDirs = map[string]bool{"test": true, "tests": true, "__tests__": true, "spec": true, "specs": true, "e2e": true}

// checkScripts are what a package.json script that checks something is called,
// in whole or in part: "test", "test:unit", "build:prod", "typecheck".
var checkScripts = []string{"test", "build", "lint", "check", "compile", "verify", "tsc"}

const (
	// runnableCheckMaxDirs and runnableCheckMaxEntries bound the looking: a run
	// that changed files all over a deep tree, or one inside a directory of a
	// hundred thousand files, still asks a question that costs nothing.
	runnableCheckMaxDirs    = 64
	runnableCheckMaxEntries = 4096
	packageJSONMaxBytes     = 1 << 20
)

// runnableCheckNear reports whether anything beside the changed files, or in a
// directory above them up to cwd, looks like a check that could be run. Paths
// are as the model gave them: relative to cwd, or absolute. A file outside cwd
// is looked at in its own directory only. With no cwd nothing can be looked at,
// and the answer is yes.
func runnableCheckNear(cwd string, changed []string) bool {
	if strings.TrimSpace(cwd) == "" {
		return true
	}
	root := filepath.Clean(cwd)
	seen := map[string]bool{}
	look := func(dir string) bool {
		if seen[dir] || len(seen) >= runnableCheckMaxDirs {
			return false
		}
		seen[dir] = true
		return dirHasCheck(dir)
	}
	for _, p := range changed {
		if strings.TrimSpace(p) == "" {
			continue
		}
		if !filepath.IsAbs(p) {
			p = filepath.Join(root, p)
		}
		dir := filepath.Dir(filepath.Clean(p))
		rel, err := filepath.Rel(root, dir)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
			if look(dir) {
				return true
			}
			continue
		}
		for {
			if look(dir) {
				return true
			}
			if dir == root || dir == filepath.Dir(dir) {
				break
			}
			dir = filepath.Dir(dir)
		}
	}
	return false
}

// dirHasCheck reports a test file, a directory of tests or a manifest among
// the entries of dir.
func dirHasCheck(dir string) bool {
	f, err := os.Open(dir)
	if err != nil {
		return false
	}
	defer f.Close()
	// What was read before an error still counts.
	entries, _ := f.ReadDir(runnableCheckMaxEntries)
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() {
			if testDirs[strings.ToLower(name)] {
				return true
			}
			continue
		}
		if name == "package.json" {
			if packageHasCheckScript(filepath.Join(dir, name)) {
				return true
			}
			continue
		}
		if checkManifests[name] || looksLikeTestFile(name) {
			return true
		}
		for _, suffix := range checkManifestSuffixes {
			if strings.HasSuffix(name, suffix) {
				return true
			}
		}
	}
	return false
}

// packageHasCheckScript reports a package.json with a script that tests or
// builds. One that only starts a server has nothing to check a change with.
func packageHasCheckScript(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, packageJSONMaxBytes))
	if err != nil {
		return false
	}
	var pkg struct {
		Scripts map[string]json.RawMessage `json:"scripts"`
	}
	if json.Unmarshal(raw, &pkg) != nil {
		return false
	}
	for name := range pkg.Scripts {
		name = strings.ToLower(name)
		for _, word := range checkScripts {
			if strings.Contains(name, word) {
				return true
			}
		}
	}
	return false
}
