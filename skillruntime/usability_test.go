package skillruntime

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yosukeno/pogo/skillruntime/core"
)

func TestSkillUsabilityUsesSingleSelectionAndClassifiesFailures(t *testing.T) {
	for _, tc := range []struct {
		name, code string
		problem    bool
		change     func(*testing.T, *Service, Installed, *core.Package)
	}{
		{"usable", "", false, func(*testing.T, *Service, Installed, *core.Package) {}},
		{"revoked", "REVOKED", true, func(t *testing.T, s *Service, i Installed, _ *core.Package) {
			if err := s.Revoke(i.Ref.PackageDigest); err != nil {
				t.Fatal(err)
			}
		}},
		{"integrity", "INTEGRITY_FAILED", true, func(t *testing.T, s *Service, i Installed, p *core.Package) {
			delete(s.metadata, i.Ref)
			file := filepath.Join(p.Root, "package", "SKILL.md")
			if err := os.Chmod(file, 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(file, []byte("tampered"), 0600); err != nil {
				t.Fatal(err)
			}
		}},
		{"platform", "UNSUPPORTED_PLATFORM", true, func(_ *testing.T, _ *Service, _ Installed, p *core.Package) {
			p.Manifest.Runtimes[0].Platform.Arch = "arm64"
		}},
		{"development-host", "UNSUPPORTED_PLATFORM", false, func(_ *testing.T, s *Service, _ Installed, p *core.Package) {
			platform := detectPlatform("darwin", "arm64", "")
			s.platform = &platform
			s.Executor = nil
			p.Manifest.Runtimes[0].Platform.Arch = "amd64"
		}},
		{"invalid-deployment-platform", "UNSUPPORTED_PLATFORM", false, func(_ *testing.T, s *Service, _ Installed, p *core.Package) {
			platform := detectPlatform("linux", "amd64", "linux/arm64")
			s.platform, s.Executor = &platform, nil
			p.Manifest.Runtimes[0].Platform.Arch = "arm64"
		}},
		{"executor", "EXECUTOR_REQUIRED", false, func(_ *testing.T, s *Service, _ Installed, _ *core.Package) { s.Executor = nil }},
		{"startup-error", "SANDBOX_UNAVAILABLE", false, func(_ *testing.T, s *Service, _ Installed, _ *core.Package) {
			s.Executor = nil
			s.SetExecutionError(executionError("SANDBOX_UNAVAILABLE", "服务器缺少沙箱"))
		}},
		{"memory-budget", "MEMORY_BUDGET_EXCEEDED", false, func(_ *testing.T, s *Service, _ Installed, _ *core.Package) {
			s.Executor = &LocalExecutor{memoryBudgetMiB: 256, platform: platformSpec{name: "linux/amd64"}}
		}},
		{"host-ceiling", "RESOURCE_NOT_AUTHORIZED", true, func(_ *testing.T, _ *Service, _ Installed, p *core.Package) {
			p.Manifest.Providers[0].Requests.Limits.CPUMilliCores = 4001
		}},
		{"driver", "SELECTION_INVALID", true, func(_ *testing.T, _ *Service, _ Installed, p *core.Package) { p.Manifest.Providers[0].Driver = "other" }},
		{"external-effects", "SELECTION_INVALID", true, func(_ *testing.T, _ *Service, _ Installed, p *core.Package) {
			id := p.Manifest.Providers[0].Implements.ID
			contract := p.Contracts[id]
			contract.Effects.MutatesExternalState = true
			p.Contracts[id] = contract
		}},
		{"network", "SELECTION_INVALID", true, func(_ *testing.T, _ *Service, _ Installed, p *core.Package) {
			p.Manifest.Providers[0].Requests.Network = "external"
		}},
		{"external-slot", "SELECTION_INVALID", true, func(_ *testing.T, _ *Service, _ Installed, p *core.Package) {
			p.Manifest.ResourceSlots[0].Kind = "external"
		}},
		{"duplicate-capability", "SELECTION_INVALID", true, func(_ *testing.T, _ *Service, _ Installed, p *core.Package) {
			p.Manifest.Providers = append(p.Manifest.Providers, p.Manifest.Providers[0])
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newStubService(t)
			installed, _ := installSkillFixture(t, s)
			p, err := s.catalogPackage(installed.Ref)
			if err != nil {
				t.Fatal(err)
			}
			tc.change(t, s, installed, p)
			id := PackageSkillID(installed.Ref)
			plan, planErr := s.PlanSelection(Selection{SkillIDs: []string{id}})
			got := s.SkillUsability(id)
			if got.Usable != (planErr == nil && plan.Ready) || got.SkillProblem != tc.problem {
				t.Fatalf("usability=%+v plan=%+v err=%v", got, plan, planErr)
			}
			if tc.code == "" {
				if len(got.Issues) != 0 {
					t.Fatal(got)
				}
				return
			}
			found := false
			for _, issue := range got.Issues {
				found = found || issue.Code == tc.code
			}
			if !found {
				t.Fatalf("missing %s: %+v", tc.code, got)
			}
			if tc.name == "memory-budget" && !strings.Contains(got.Issues[0].Message, "技能声明需要 512 MiB 内存，当前容器为分析预留的预算为 256 MiB；请提高 POGO_MEMORY_LIMIT 后重启") {
				t.Fatalf("memory diagnostic changed: %+v", got)
			}
		})
	}
}

func TestCheckArchiveIsolatedAndRemovesSealedStages(t *testing.T) {
	s := newStubService(t)
	installed, _ := installSkillFixture(t, s)
	before, err := os.ReadFile(filepath.Join(s.Root, "catalog.json"))
	if err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(s.Root, "check.zip")
	if err := os.WriteFile(archive, skillFixtureArchive(t, "arm64"), 0640); err != nil {
		t.Fatal(err)
	}
	stale := filepath.Join(s.Root, ".skill-checks", "abandoned", "sealed")
	if err := os.MkdirAll(stale, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stale, "file"), []byte("debris"), 0400); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(stale, 0500); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-25 * time.Hour)
	if err := os.Chtimes(filepath.Dir(stale), old, old); err != nil {
		t.Fatal(err)
	}
	for _, valid := range []bool{false, true} {
		if valid {
			if err := os.WriteFile(archive, skillFixtureArchive(t, "amd64"), 0600); err != nil {
				t.Fatal(err)
			}
		}
		got, err := s.CheckArchive(archive)
		if err != nil || got.Usable != valid {
			t.Fatalf("preflight=%+v %v", got, err)
		}
		if info, err := os.Stat(archive); err != nil || info.Mode().Perm() != 0640 {
			t.Fatalf("preflight changed the original archive permissions: %v %v", info, err)
		}
		entries, err := os.ReadDir(filepath.Join(s.Root, ".skill-checks"))
		if err != nil || len(entries) != 0 {
			t.Fatalf("check stages remain: %v %v", entries, err)
		}
		after, _ := os.ReadFile(filepath.Join(s.Root, "catalog.json"))
		if !bytes.Equal(before, after) || len(s.List()) != 1 || s.List()[0].Ref != installed.Ref {
			t.Fatal("preflight changed live catalog")
		}
		if _, err := s.Store.Load(installed.Ref); err != nil {
			t.Fatalf("preflight damaged installation: %v", err)
		}
	}
	if err := os.WriteFile(archive, []byte("not a zip"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CheckArchive(archive); err == nil {
		t.Fatal("invalid archive accepted")
	}
	entries, _ := os.ReadDir(filepath.Join(s.Root, ".skill-checks"))
	if len(entries) != 0 {
		t.Fatal("failed preflight left sealed stages")
	}
}
