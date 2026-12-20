package main

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/yosukeno/pogo/internal/testfs"
	"github.com/yosukeno/pogo/skillruntime"
	"github.com/yosukeno/pogo/skillruntime/core"
	"github.com/yosukeno/pogo/skills"
)

type cleanupExecutor struct{}

func (cleanupExecutor) Identity() string          { return "cleanup-test" }
func (cleanupExecutor) ExecutionPlatform() string { return "linux/amd64" }
func (cleanupExecutor) Execute(context.Context, skillruntime.Execution) ([]byte, error) {
	panic("startup cleanup executed a package")
}
func (cleanupExecutor) ExecuteDetailed(context.Context, skillruntime.Execution) (skillruntime.DetailedResult, error) {
	panic("startup cleanup executed a package")
}

func cleanupRuntimeArchive(t *testing.T, id, arch string) []byte {
	t.Helper()
	zipFiles := func(files map[string][]byte) []byte {
		var out bytes.Buffer
		zw := zip.NewWriter(&out)
		for name, data := range files {
			mode := os.FileMode(0644)
			if name == "bin/tool" {
				mode = 0755
			}
			h := &zip.FileHeader{Name: name, Method: zip.Deflate}
			h.SetMode(mode)
			file, err := zw.CreateHeader(h)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := file.Write(data); err != nil {
				t.Fatal(err)
			}
		}
		if err := zw.Close(); err != nil {
			t.Fatal(err)
		}
		return out.Bytes()
	}
	contract := []byte(`{"apiVersion":"pogo.skill/v1","kind":"CapabilityContract","id":"test.cleanup.check","version":"1.0.0","description":"Cleanup fixture","inputSchema":{"$schema":"https://json-schema.org/draft/2020-12/schema","type":"object","properties":{},"additionalProperties":false},"outputSchema":{"$schema":"https://json-schema.org/draft/2020-12/schema","type":"object","properties":{},"additionalProperties":false},"fileInputs":[],"effects":{"readsUserFiles":false,"writesArtifacts":false,"mutatesExternalState":false},"retry":"never-automatic"}`)
	ref := core.ContractRef{ID: "test.cleanup.check", Version: "1.0.0", Digest: core.DigestBytes(contract)}
	payload := zipFiles(map[string][]byte{"bin/tool": []byte("#!/bin/true\n")})
	manifest := map[string]any{
		"apiVersion": core.APIVersion, "kind": "SkillRuntime", "id": id, "version": "1.0.0", "displayName": id,
		"requiredFeatures": []string{"bundle.v1", "process-json.v1", "isolated-execution.v1"},
		"contracts":        []any{map[string]any{"ref": ref, "path": "./contracts/check.json"}}, "requiresCapabilities": []any{ref},
		"runtimes": []any{map[string]any{"id": "rt", "driver": "bundle", "artifact": core.Artifact{Path: "./payload/rt.zip", Digest: core.DigestBytes(payload), SizeBytes: int64(len(payload)), Format: "zip"}, "platform": core.Platform{OS: "linux", Arch: arch, Libc: "glibc", MinLibcVersion: "2.36"}, "requiresIsolation": []string{"filesystem", "network", "process-limits"}}},
		"assets":   []any{}, "resourceSlots": []any{},
		"providers": []any{map[string]any{"id": "check", "implements": ref, "driver": "process-json", "runtimeId": "rt", "entrypoint": "./bin/tool", "operation": "check", "resourceSlots": []string{}, "assetIds": []string{}, "requests": core.Permissions{Network: "none", Limits: core.Limits{TimeoutSeconds: 60, MemoryMiB: 512, CPUMilliCores: 1000, MaxOutputBytes: 1048576}}}},
	}
	raw, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	return zipFiles(map[string][]byte{core.ManifestFileName: raw, "contracts/check.json": contract, "payload/rt.zip": payload, "SKILL.md": []byte("---\nname: cleanup\ndescription: Cleanup fixture.\n---\nInstructions.")})
}

func cleanupInstruction(t *testing.T, root, name, content string) {
	t.Helper()
	dir := filepath.Join(root, name)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestStartupSkillCleanupBackupsLogsMarkersAndR68EntryPoints(t *testing.T) {
	base := testfs.SealedTempDir(t)
	user := filepath.Join(base, "user", "skills")
	cleanupInstruction(t, user, "good", "---\nname: good\ndescription: Good instructions.\n---\nKeep.")
	cleanupInstruction(t, user, "broken", "No description.")
	dirs, err := skills.MaterializeEmbedded(filepath.Join(base, "embedded"))
	if err != nil {
		t.Fatal(err)
	}
	options := skills.Options{UserDir: user, Embedded: dirs}
	service, err := skillruntime.NewManagementService(filepath.Join(base, "runtime"))
	if err != nil {
		t.Fatal(err)
	}
	service.Executor = cleanupExecutor{}
	var kept skillruntime.Installed
	for _, id := range []string{"org.cleanup.good", "org.cleanup.revoked", "org.cleanup.platform"} {
		arch := "amd64"
		if id == "org.cleanup.platform" {
			arch = "arm64"
		}
		installed, err := service.Import(bytes.NewReader(cleanupRuntimeArchive(t, id, arch)))
		if err != nil {
			t.Fatal(err)
		}
		if id == "org.cleanup.revoked" {
			if err := service.Revoke(installed.Ref.PackageDigest); err != nil {
				t.Fatal(err)
			}
		}
		if id == "org.cleanup.good" {
			kept = installed
		}
	}
	now := time.Date(2026, 11, 17, 11, 0, 5, 0, time.FixedZone("test-local", 8*60*60))
	var log bytes.Buffer
	list, _ := cleanupUnusableSkills(options, service, now, &log)
	if _, ok := skills.Find(list, "good"); !ok {
		t.Fatal("good instructions moved")
	}
	if _, ok := skills.Find(list, "broken"); ok {
		t.Fatal("broken instructions remain")
	}
	stamp := "20261117-110005"
	ordinaryManifest := filepath.Join(base, "user", "skill-backups", stamp, "moved.json")
	runtimeManifest := filepath.Join(service.Root, "backups", stamp, "moved.json")
	for _, path := range []string{ordinaryManifest, runtimeManifest, filepath.Join(base, "user", "skill-backups", "cleanup-v1.json"), filepath.Join(service.Root, "backups", "cleanup-v1.json")} {
		if _, err := os.Stat(path); err != nil {
			t.Fatal(err)
		}
	}
	if !strings.Contains(log.String(), "broken") || !strings.Contains(log.String(), "SKILL_NOT_LOADABLE") || !strings.Contains(log.String(), "org.cleanup.revoked") || !strings.Contains(log.String(), "REVOKED") || !strings.Contains(log.String(), stamp) || !strings.Contains(log.String(), "backups") {
		t.Fatalf("missing move diagnostics: %s", &log)
	}
	// Platform incompatibility is intrinsic only on a supported real host.
	remaining := 2
	if runtime.GOOS == "linux" && (runtime.GOARCH == "amd64" || runtime.GOARCH == "arm64") {
		remaining = 1
		if !strings.Contains(log.String(), "UNSUPPORTED_PLATFORM") {
			t.Fatal("platform move was not logged")
		}
	}
	// These are the same public entry points r68 used. No special compatibility
	// flags or new loader filters are involved in reopening either store.
	legacyInstructions, _ := skills.Load(options)
	if len(legacyInstructions) != len(list) {
		t.Fatal("legacy discovery scanned backups")
	}
	legacyRuntime, err := skillruntime.NewManagementService(service.Root)
	if err != nil || len(legacyRuntime.List()) != remaining {
		t.Fatalf("legacy runtime open: %v %+v", err, legacyRuntime)
	}
	if _, err := legacyRuntime.Store.Load(kept.Ref); err != nil {
		t.Fatal("remaining package changed", err)
	}
	cleanupInstruction(t, user, "later-broken", "Still no description.")
	log.Reset()
	cleanupUnusableSkills(options, service, now.Add(24*time.Hour), &log)
	if log.Len() != 0 {
		t.Fatalf("marker did not stop second cleanup: %s", &log)
	}
	if _, err := os.Stat(filepath.Join(user, "later-broken")); err != nil {
		t.Fatal("second startup moved new files")
	}
}

func TestStartupSkillCleanupSkipsDisabledAndContinuesAfterFailure(t *testing.T) {
	for _, mode := range []string{"disabled", "error", "deployment"} {
		t.Run(mode, func(t *testing.T) {
			base := testfs.SealedTempDir(t)
			user := filepath.Join(base, "user", "skills")
			cleanupInstruction(t, user, "good", "---\nname: good\ndescription: Keep.\n---\nInstructions")
			options := skills.Options{UserDir: user, Disabled: mode == "disabled"}
			if mode != "deployment" {
				cleanupInstruction(t, user, "bad", "No description")
			}
			var service *skillruntime.Service
			if mode == "error" {
				if err := os.WriteFile(filepath.Join(base, "user", "skill-backups"), []byte("blocked"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if mode == "deployment" {
				var err error
				service, err = skillruntime.NewManagementService(filepath.Join(base, "runtime"))
				if err != nil {
					t.Fatal(err)
				}
				if _, err := service.Import(bytes.NewReader(cleanupRuntimeArchive(t, "org.cleanup.deployment", runtime.GOARCH))); err != nil {
					t.Fatal(err)
				}
			}
			var log bytes.Buffer
			list, _ := cleanupUnusableSkills(options, service, time.Now(), &log)
			if mode == "error" {
				if !strings.Contains(log.String(), "cleanup failed") || len(list) != 1 {
					t.Fatalf("startup did not recover: %s %+v", &log, list)
				}
			} else if log.Len() != 0 {
				t.Fatalf("unexpected move: %s", &log)
			}
			if mode != "deployment" {
				if _, err := os.Stat(filepath.Join(user, "bad", "SKILL.md")); err != nil {
					t.Fatal("disabled/failed cleanup moved files")
				}
				if _, err := os.Stat(filepath.Join(base, "user", "skill-backups", "cleanup-v1.json")); err == nil {
					t.Fatal("skipped/failed cleanup wrote marker")
				}
			} else if len(service.List()) != 1 {
				t.Fatal("deployment failure moved package")
			}
		})
	}
}

func TestStartupCleanupOrderAfterMaterializationAndExecutorBeforeManager(t *testing.T) {
	raw, err := os.ReadFile("serve.go")
	if err != nil {
		t.Fatal(err)
	}
	source := string(raw)
	materialize := strings.Index(source, "skills.MaterializeEmbedded(")
	executor := strings.Index(source, "service.Executor = executor")
	cleanup := strings.Index(source, "cleanupUnusableSkills(o.skills,")
	manager := strings.Index(source, "web.NewManager(web.Config{")
	if materialize < 0 || executor < materialize || cleanup < executor || manager < cleanup {
		t.Fatal(fmt.Sprintf("invalid startup order: %d %d %d %d", materialize, executor, cleanup, manager))
	}
}
