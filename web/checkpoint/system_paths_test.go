package checkpoint

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRestoreProtectsSystemFilesInHistoricalCheckpoints(t *testing.T) {
	for _, mode := range []string{"whole", "folder", "paths"} {
		t.Run(mode, func(t *testing.T) {
			r, root := shadowHarness(t)
			userPath := "agent/uploads/business.txt"
			legacyPath := "agent/uploads/report.pdf"
			systemPath := "agent/.pogo/uploads/attachment.txt"
			workflowPath := "agent/.pogo-workflows/run.json"
			ledger := "agent/uploads/.cache/sessions/room.json"
			writeRootFile(t, root, ledger, `["uploads/report.pdf"]`)
			for _, name := range []string{userPath, legacyPath, systemPath, workflowPath, "agent/public/uploads/logo.png", "agent/.github/ci.yml"} {
				writeRootFile(t, root, name, "before")
			}
			// A pre-upgrade private index used to contain both system and user files.
			if _, err := r.git("add", "--force", "--", "agent"); err != nil {
				t.Fatal(err)
			}
			if err := r.commitCheckpoint("old"); err != nil {
				t.Fatal(err)
			}
			for _, name := range []string{userPath, legacyPath, systemPath, workflowPath} {
				writeRootFile(t, root, name, "after")
			}
			if err := r.Checkpoint("new"); err != nil {
				t.Fatal(err)
			}
			tree, err := r.git("ls-tree", "-r", "--name-only", "refs/checkpoints/new")
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(tree, legacyPath) || strings.Contains(tree, ".pogo") || strings.Contains(tree, ledger) || !strings.Contains(tree, userPath) || !strings.Contains(tree, ".github/ci.yml") || !strings.Contains(tree, "public/uploads/logo.png") {
				t.Fatalf("unexpected shadow tree: %s", tree)
			}
			writeRootFile(t, root, "agent/uploads/fresh-business.txt", "created after new")
			writeRootFile(t, root, "agent/.pogo/uploads/fresh.txt", "protected")
			changes, ok := r.Preview("old")
			changed := changeSet(changes)
			if !ok || len(changed) != 2 || changed[userPath] != "M" || changed["agent/uploads/fresh-business.txt"] != "A" {
				t.Fatalf("preview = %v, %v", changed, ok)
			}
			switch mode {
			case "whole":
				err = r.Restore("old")
			case "folder":
				err = r.RestoreUnder("old", "agent")
			case "paths":
				err = r.RestorePaths("old", []string{"agent/uploads", "agent/.github", "agent/uploads/fresh-business.txt"})
			}
			if err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(filepath.Join(root, "agent/uploads/fresh-business.txt")); !os.IsNotExist(err) {
				t.Fatalf("rewind kept added user file: %v", err)
			}
			if got := readRootFile(t, root, userPath); got != "before" {
				t.Fatalf("business file = %q", got)
			}
			for _, name := range []string{legacyPath, systemPath, workflowPath} {
				if got := readRootFile(t, root, name); got != "after" {
					t.Errorf("%s = %q", name, got)
				}
			}
			if got := readRootFile(t, root, "agent/.pogo/uploads/fresh.txt"); got != "protected" {
				t.Fatalf("new attachment = %q", got)
			}
			if err = r.RestorePaths("old", []string{legacyPath}); err == nil {
				t.Fatal("legacy attachment accepted for explicit restore")
			}
		})
	}
}
