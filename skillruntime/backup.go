package skillruntime

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/yosukeno/pogo/skillruntime/core"
)

type BackupMove struct {
	Name         string           `json:"name"`
	ID           string           `json:"id"`
	Version      string           `json:"version"`
	OriginalPath string           `json:"original_path"`
	BackupPath   string           `json:"backup_path"`
	Issues       []SelectionIssue `json:"issues"`
	Ref          core.PackageRef  `json:"ref"`
}

type pendingBackup struct {
	Timestamp string     `json:"timestamp"`
	Move      BackupMove `json:"move"`
}

// BackupUnusable runs once after executor initialization. Only single-Skill
// plans with content failures are unpublished; deployment failures stay put.
func (s *Service) BackupUnusable(timestamp string) (moved []BackupMove, err error) {
	backups := filepath.Join(s.Root, "backups")
	if err := prepareBackupDirectory(s.Root, "backups"); err != nil {
		return nil, err
	}
	if _, err := os.Lstat(filepath.Join(backups, "cleanup-v1.json")); err == nil {
		return nil, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	// This private intent survives the catalog-before-rename crash window. It
	// lives outside the old binary's deletion-journal namespace.
	pendingPath := filepath.Join(backups, ".cleanup-pending.json")
	if raw, readErr := readBackupJSON(pendingPath); readErr == nil {
		var pending pendingBackup
		if err := json.Unmarshal(raw, &pending); err != nil {
			return nil, err
		}
		move, err := s.finishBackup(pending)
		if move != nil {
			moved = append(moved, *move)
		}
		if err != nil {
			return moved, err
		}
	} else if !errors.Is(readErr, os.ErrNotExist) {
		return nil, readErr
	}
	for _, installed := range s.List() {
		usability := s.SkillUsability(PackageSkillID(installed.Ref))
		if usability.Usable || !usability.SkillProblem {
			continue
		}
		pending := pendingBackup{Timestamp: timestamp, Move: BackupMove{
			Name: installed.Name, ID: installed.Ref.ID, Version: installed.Ref.Version,
			Ref: installed.Ref, Issues: usability.Issues,
		}}
		if err := atomicJSON(pendingPath, pending); err != nil {
			return moved, err
		}
		move, err := s.finishBackup(pending)
		if move != nil {
			moved = append(moved, *move)
		}
		if err != nil {
			return moved, err
		}
	}
	return moved, atomicJSON(filepath.Join(backups, "cleanup-v1.json"), map[string]string{"timestamp": timestamp})
}

func (s *Service) finishBackup(pending pendingBackup) (*BackupMove, error) {
	timestamp, move := pending.Timestamp, pending.Move
	if timestamp == "" || filepath.Base(timestamp) != timestamp || timestamp == "." || timestamp == ".." {
		return nil, errors.New("invalid Skill backup timestamp")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.Store.CheckBackup(move.Ref); err != nil {
		return nil, err
	}
	backups := filepath.Join(s.Root, "backups")
	backupDir := filepath.Join(backups, timestamp)
	move.OriginalPath = filepath.Join(s.Root, "packages", "packages", move.Ref.ID, move.Ref.Version)
	move.BackupPath = filepath.Join(backupDir, "packages", move.Ref.ID, move.Ref.Version)
	if err := prepareBackupDirectory(s.Root, "backups", timestamp, "packages", move.Ref.ID); err != nil {
		return nil, err
	}
	next := []Installed{}
	for _, installed := range s.installed {
		if installed.Ref != move.Ref {
			next = append(next, installed)
		}
	}
	if len(next) != len(s.installed) {
		if err := atomicJSON(filepath.Join(s.Root, "catalog.json"), next); err != nil {
			return nil, err
		}
		s.installed = next
		s.catalogMu.Lock()
		delete(s.metadata, move.Ref)
		s.catalogMu.Unlock()
	}
	source, err := s.Store.Backup(move.Ref, move.BackupPath)
	if err != nil {
		return nil, err
	}
	if source == "" {
		if _, err := os.Lstat(move.BackupPath); errors.Is(err, os.ErrNotExist) {
			return nil, os.Remove(filepath.Join(backups, ".cleanup-pending.json"))
		} else if err != nil {
			return nil, err
		}
	}
	manifest := filepath.Join(backupDir, "moved.json")
	var moves []BackupMove
	if raw, err := readBackupJSON(manifest); err == nil {
		if err := json.Unmarshal(raw, &moves); err != nil {
			return &move, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return &move, err
	}
	found := false
	for _, previous := range moves {
		found = found || previous.Ref == move.Ref
	}
	if !found {
		moves = append(moves, move)
	}
	if err := atomicJSON(manifest, moves); err != nil {
		return &move, err
	}
	return &move, os.Remove(filepath.Join(backups, ".cleanup-pending.json"))
}

func prepareBackupDirectory(root string, parts ...string) error {
	for _, part := range parts {
		if part == "" || filepath.Base(part) != part || part == "." || part == ".." {
			return errors.New("invalid Skill backup path")
		}
		root = filepath.Join(root, part)
		info, err := os.Lstat(root)
		if errors.Is(err, os.ErrNotExist) {
			if err := os.Mkdir(root, 0700); err != nil {
				return err
			}
		} else if err != nil {
			return err
		} else if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return errors.New("Skill backup requires real directories")
		}
	}
	return nil
}

func readBackupJSON(path string) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("Skill backup record must be a regular file")
	}
	return os.ReadFile(path)
}
