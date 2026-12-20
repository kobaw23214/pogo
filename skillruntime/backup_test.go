package skillruntime

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestBackupRuntimeSkillsAndLegacyManagementEntryPoint(t *testing.T) {
	for _, failure := range []string{"revoked", "platform", "integrity"} {
		t.Run(failure, func(t *testing.T) {
			s := newStubService(t)
			arch := "amd64"
			if failure == "platform" {
				arch = "arm64"
			}
			installed, _ := installSkillFixtureForPlatform(t, s, arch)
			if failure == "revoked" {
				if err := s.Revoke(installed.Ref.PackageDigest); err != nil {
					t.Fatal(err)
				}
			}
			if failure == "integrity" {
				p, err := s.Store.Load(installed.Ref)
				if err != nil {
					t.Fatal(err)
				}
				path := filepath.Join(p.Root, "package", "SKILL.md")
				if err := os.Chmod(path, 0600); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte("changed"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			// The upload spool belongs to its own lifecycle, including old bytes.
			spool := filepath.Join(s.Root, ".skill-uploads", "keep.zip")
			if err := os.MkdirAll(filepath.Dir(spool), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(spool, []byte("untouched"), 0600); err != nil {
				t.Fatal(err)
			}
			moved, err := s.BackupUnusable("20261117-103000")
			if err != nil || len(moved) != 1 {
				t.Fatalf("moved=%+v err=%v", moved, err)
			}
			move := moved[0]
			want := filepath.Join(s.Root, "backups", "20261117-103000", "packages", installed.Ref.ID, installed.Ref.Version)
			if move.BackupPath != want || move.ID != installed.Ref.ID || move.Version != installed.Ref.Version || len(move.Issues) == 0 {
				t.Fatalf("bad manifest entry: %+v", move)
			}
			if _, err := os.Stat(filepath.Join(want, "install.json")); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(move.OriginalPath); !os.IsNotExist(err) {
				t.Fatal("original remains", err)
			}
			raw, err := os.ReadFile(filepath.Join(s.Root, "backups", "20261117-103000", "moved.json"))
			if err != nil {
				t.Fatal(err)
			}
			var records []BackupMove
			if err := json.Unmarshal(raw, &records); err != nil || len(records) != 1 || records[0].Ref != installed.Ref {
				t.Fatalf("manifest=%s %v", raw, err)
			}
			// NewManagementService is unchanged from r68: it reads catalog.json,
			// the packages store and .delete-*.json, never backups/.
			legacy, err := NewManagementService(s.Root)
			if err != nil || len(legacy.List()) != 0 {
				t.Fatalf("legacy open=%+v %v", legacy, err)
			}
			journals, _ := filepath.Glob(filepath.Join(s.Root, ".delete-*.json"))
			if len(journals) != 0 {
				t.Fatalf("backup created deletion journals: %v", journals)
			}
			if raw, err := os.ReadFile(spool); err != nil || string(raw) != "untouched" {
				t.Fatal("backup touched upload spool", err)
			}
			later, err := s.Import(bytes.NewReader(skillFixtureArchive(t, "amd64")))
			if err != nil {
				t.Fatal(err)
			}
			if err := s.Revoke(later.Ref.PackageDigest); err != nil {
				t.Fatal(err)
			}
			if again, err := s.BackupUnusable("20261118-103000"); err != nil || len(again) != 0 {
				t.Fatal("marker ignored", again, err)
			}
			if len(s.List()) != 1 {
				t.Fatal("second cleanup removed a later installation")
			}
		})
	}
}

func TestBackupRuntimeSkillsPreservesUsableAndDeploymentFailures(t *testing.T) {
	for _, deployment := range []string{"ready", "executor", "macos", "memory", "invalid-platform"} {
		t.Run(deployment, func(t *testing.T) {
			s := newStubService(t)
			installed, _ := installSkillFixture(t, s)
			before, _ := os.ReadFile(filepath.Join(s.Root, "catalog.json"))
			switch deployment {
			case "executor":
				s.Executor = nil
			case "macos":
				p := detectPlatform("darwin", "arm64", "")
				s.platform, s.Executor = &p, nil
			case "memory":
				s.Executor = &LocalExecutor{memoryBudgetMiB: 256, platform: platformSpec{name: "linux/amd64"}}
			case "invalid-platform":
				p := detectPlatform("linux", "arm64", "linux/amd64")
				s.platform, s.Executor = &p, nil
			}
			moved, err := s.BackupUnusable("20261117-103000")
			if err != nil || len(moved) != 0 {
				t.Fatalf("deployment quarantined: %v %v", moved, err)
			}
			after, _ := os.ReadFile(filepath.Join(s.Root, "catalog.json"))
			if !bytes.Equal(before, after) {
				t.Fatal("deployment changed catalog")
			}
			if _, err := s.Store.Load(installed.Ref); err != nil {
				t.Fatal("good package moved", err)
			}
			legacy, err := NewManagementService(s.Root)
			if err != nil || len(legacy.List()) != 1 || legacy.List()[0].Ref != installed.Ref {
				t.Fatalf("legacy open lost remaining skill: %v", err)
			}
		})
	}
}

func TestBackupRuntimeSkillsMissingDirectoryAndInterruptedMove(t *testing.T) {
	for _, missing := range []bool{false, true} {
		t.Run(map[bool]string{false: "interrupted", true: "missing"}[missing], func(t *testing.T) {
			s := newStubService(t)
			installed, _ := installSkillFixture(t, s)
			if err := s.Revoke(installed.Ref.PackageDigest); err != nil {
				t.Fatal(err)
			}
			if missing {
				if err := s.Store.Remove(installed.Ref); err != nil {
					t.Fatal(err)
				}
				if moved, err := s.BackupUnusable("20261117-103000"); err != nil || len(moved) != 0 || len(s.List()) != 0 {
					t.Fatal(moved, err)
				}
				return
			}
			// An unusable backup target forces a failure after unpublication.
			target := filepath.Join(s.Root, "backups", "20261117-103000", "packages", installed.Ref.ID, installed.Ref.Version)
			if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(target, []byte("occupied"), 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := s.BackupUnusable("20261117-103000"); err == nil {
				t.Fatal("backup target conflict ignored")
			}
			if _, err := os.Stat(filepath.Join(s.Root, "backups", "cleanup-v1.json")); !os.IsNotExist(err) {
				t.Fatal("failed cleanup wrote marker")
			}
			if err := os.Remove(target); err != nil {
				t.Fatal(err)
			}
			reopened, err := NewManagementService(s.Root)
			if err != nil {
				t.Fatal(err)
			}
			moved, err := reopened.BackupUnusable("20261118-103000")
			if err != nil || len(moved) != 1 || moved[0].BackupPath != target {
				t.Fatalf("pending move not recovered: %+v %v", moved, err)
			}
		})
	}
}

func TestBackupRuntimeSkillsRejectsUnsafeParentsAndRecords(t *testing.T) {
	for _, unsafe := range []string{"parent-link", "record-mismatch"} {
		t.Run(unsafe, func(t *testing.T) {
			s := newStubService(t)
			installed, _ := installSkillFixture(t, s)
			if err := s.Revoke(installed.Ref.PackageDigest); err != nil {
				t.Fatal(err)
			}
			before, _ := os.ReadFile(filepath.Join(s.Root, "catalog.json"))
			dir, err := s.Store.CheckBackup(installed.Ref)
			if err != nil {
				t.Fatal(err)
			}
			if unsafe == "parent-link" {
				parent := filepath.Dir(dir)
				away := filepath.Join(s.Root, "original")
				if err := os.Rename(parent, away); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(away, parent); err != nil {
					t.Fatal(err)
				}
			} else {
				path := filepath.Join(dir, "install.json")
				if err := os.Chmod(path, 0600); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(`{"packageId":"wrong"}`), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := s.BackupUnusable("20261117-103000"); err == nil {
				t.Fatal("unsafe move accepted")
			}
			after, _ := os.ReadFile(filepath.Join(s.Root, "catalog.json"))
			if !bytes.Equal(before, after) {
				t.Fatal("unsafe backup unpublished package")
			}
			if _, err := os.Stat(filepath.Join(s.Root, "backups", "cleanup-v1.json")); !os.IsNotExist(err) {
				t.Fatal("failed cleanup wrote marker")
			}
		})
	}
}
