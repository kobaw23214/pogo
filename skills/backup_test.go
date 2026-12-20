package skills

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func backupFixtureFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestBackupUnusableInstructionsAndLegacyLoader(t *testing.T) {
	base := t.TempDir()
	user := filepath.Join(base, "skills")
	good := "---\nname: good\ndescription: Good skill.\n---\nInstructions.\n"
	bad := "---\nname: broken\n---\nMissing description.\n"
	backupFixtureFile(t, filepath.Join(user, "healthy", "SKILL.md"), "---\nname: healthy\ndescription: Healthy skill.\n---\nKeep.\n")
	backupFixtureFile(t, filepath.Join(user, "good", "SKILL.md"), good)
	backupFixtureFile(t, filepath.Join(user, "broken", "SKILL.md"), bad)
	backupFixtureFile(t, filepath.Join(user, "duplicate", "SKILL.md"), good)
	backupFixtureFile(t, filepath.Join(user, "a.md"), good)
	backupFixtureFile(t, filepath.Join(user, "loose.md"), bad)
	backupFixtureFile(t, filepath.Join(user, "deep", "nested", "SKILL.md"), bad)
	backupFixtureFile(t, filepath.Join(user, "browser", "SKILL.md"), "---\nname: browser\ndescription: Uses a browser.\nbrowser-task: true\n---\nInstructions.\n")
	o := Options{UserDir: user}
	moved, err := BackupUnusable(o, "20261117-103000")
	if err != nil || len(moved) != 3 {
		t.Fatalf("moved=%+v err=%v", moved, err)
	}
	for _, move := range moved {
		if len(move.Issues) == 0 || move.Issues[0].Code == "" {
			t.Fatal(move)
		}
		if _, err := os.Stat(move.OriginalPath); !os.IsNotExist(err) {
			t.Fatalf("original remains: %v", err)
		}
		if _, err := os.Stat(filepath.Join(move.BackupPath, "SKILL.md")); err != nil {
			t.Fatal(err)
		}
	}
	for _, path := range []string{"a.md", "loose.md", "deep/nested/SKILL.md", "browser/SKILL.md", "healthy/SKILL.md"} {
		if _, err := os.Stat(filepath.Join(user, path)); err != nil {
			t.Fatalf("unrelated file moved: %s %v", path, err)
		}
	}
	manifest := filepath.Join(base, "skill-backups", "20261117-103000", "moved.json")
	raw, err := os.ReadFile(manifest)
	if err != nil {
		t.Fatal(err)
	}
	var record []BackupMove
	if err := json.Unmarshal(raw, &record); err != nil || len(record) != len(moved) {
		t.Fatalf("manifest=%s %v", raw, err)
	}
	// This is the r68 discovery entry point with the same Options. Backup
	// directories are siblings of UserDir, so no new loader exclusion is needed.
	list, _ := Load(o)
	if len(list) != 3 {
		t.Fatalf("legacy loader read backups or lost good skills: %+v", list)
	}
	backupFixtureFile(t, filepath.Join(user, "new-broken", "SKILL.md"), bad)
	if again, err := BackupUnusable(o, "20261118-103000"); err != nil || len(again) != 0 {
		t.Fatalf("marker ignored: %+v %v", again, err)
	}
	if _, err := os.Stat(filepath.Join(user, "new-broken")); err != nil {
		t.Fatal(err)
	}
}

func TestBackupInstructionsSkipsDisabledMissingAndCanonicalAliases(t *testing.T) {
	base := t.TempDir()
	user := filepath.Join(base, "skills")
	o := Options{UserDir: user}
	if moved, err := BackupUnusable(o, "20261117-103000"); err != nil || len(moved) != 0 {
		t.Fatal(moved, err)
	}
	backupFixtureFile(t, filepath.Join(user, "bad", "SKILL.md"), "missing description")
	o.Disabled = true
	if moved, err := BackupUnusable(o, "20261117-103000"); err != nil || len(moved) != 0 {
		t.Fatal(moved, err)
	}
	if _, err := os.Stat(filepath.Join(base, "skill-backups")); !os.IsNotExist(err) {
		t.Fatal("disabled cleanup wrote state")
	}
	// A hidden directory is reachable only through its explicit symlink path.
	// Its real SKILL.md must still be recognised as loaded.
	backupFixtureFile(t, filepath.Join(user, ".hidden", "SKILL.md"), "---\nname: alias\ndescription: Alias.\n---\nInstructions")
	alias := filepath.Join(base, "alias")
	if err := os.Symlink(filepath.Join(user, ".hidden"), alias); err != nil {
		t.Fatal(err)
	}
	o = Options{UserDir: user, Paths: []string{alias}}
	moved, err := BackupUnusable(o, "20261117-103000")
	if err != nil || len(moved) != 1 || moved[0].ID != "bad" {
		t.Fatalf("canonical alias quarantined: %+v %v", moved, err)
	}
	if _, err := os.Stat(filepath.Join(user, ".hidden", "SKILL.md")); err != nil {
		t.Fatal(err)
	}
}

func TestBackupInstructionsResumesAfterManifestFailure(t *testing.T) {
	base := t.TempDir()
	user := filepath.Join(base, "skills")
	backupFixtureFile(t, filepath.Join(user, "broken", "SKILL.md"), "Missing description.")
	manifest := filepath.Join(base, "skill-backups", "20261117-103000", "moved.json")
	backupFixtureFile(t, manifest, "invalid JSON")
	moved, err := BackupUnusable(Options{UserDir: user}, "20261117-103000")
	if err == nil || len(moved) != 1 {
		t.Fatalf("manifest failure did not preserve completed move: %+v %v", moved, err)
	}
	if _, err := os.Stat(filepath.Join(base, "skill-backups", "cleanup-v1.json")); !os.IsNotExist(err) {
		t.Fatal("failed cleanup wrote marker")
	}
	if err := os.Remove(manifest); err != nil {
		t.Fatal(err)
	}
	moved, err = BackupUnusable(Options{UserDir: user}, "20261118-103000")
	if err != nil || len(moved) != 1 || filepath.Dir(filepath.Dir(moved[0].BackupPath)) != filepath.Dir(manifest) {
		t.Fatalf("interrupted move not recovered: %+v %v", moved, err)
	}
	raw, err := os.ReadFile(manifest)
	if err != nil {
		t.Fatal(err)
	}
	var records []BackupMove
	if err := json.Unmarshal(raw, &records); err != nil || len(records) != 1 {
		t.Fatalf("manifest=%s %v", raw, err)
	}
}

func TestBackupInstructionsRejectsSymlinkDestination(t *testing.T) {
	base := t.TempDir()
	user := filepath.Join(base, "skills")
	backupFixtureFile(t, filepath.Join(user, "broken", "SKILL.md"), "Missing description.")
	other := filepath.Join(base, "other")
	if err := os.Mkdir(other, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, filepath.Join(base, "skill-backups")); err != nil {
		t.Fatal(err)
	}
	if _, err := BackupUnusable(Options{UserDir: user}, "20261117-103000"); err == nil {
		t.Fatal("symlink backup destination accepted")
	}
	if entries, err := os.ReadDir(other); err != nil || len(entries) != 0 {
		t.Fatal("backup followed destination link", entries, err)
	}
	if _, err := os.Stat(filepath.Join(user, "broken", "SKILL.md")); err != nil {
		t.Fatal("unsafe destination moved source", err)
	}
}
