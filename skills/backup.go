package skills

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

type BackupIssue struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type BackupMove struct {
	Name         string        `json:"name"`
	ID           string        `json:"id"`
	OriginalPath string        `json:"original_path"`
	BackupPath   string        `json:"backup_path"`
	Issues       []BackupIssue `json:"issues"`
}

type pendingBackup struct {
	Timestamp string     `json:"timestamp"`
	Move      BackupMove `json:"move"`
}

// BackupUnusable quarantines only upload-shaped user directories rejected by
// Load. Deployment-dependent availability never participates in this scan.
func BackupUnusable(o Options, timestamp string) (moved []BackupMove, err error) {
	if o.Disabled {
		return nil, nil
	}
	userDir := o.UserDir
	if userDir == "" {
		userDir = UserDir()
	}
	if userDir == "" {
		return nil, nil
	}
	userDir, err = filepath.Abs(userDir)
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(userDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	backups := filepath.Join(filepath.Dir(userDir), "skill-backups")
	if err := prepareBackupDirectory(filepath.Dir(userDir), "skill-backups"); err != nil {
		return nil, err
	}
	if _, err := os.Lstat(filepath.Join(backups, "cleanup-v1.json")); err == nil {
		return nil, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if timestamp == "" || filepath.Base(timestamp) != timestamp || timestamp == "." || timestamp == ".." {
		return nil, errors.New("invalid Skill backup timestamp")
	}
	pendingPath := filepath.Join(backups, ".cleanup-pending.json")
	if raw, readErr := readBackupJSON(pendingPath); readErr == nil {
		var pending pendingBackup
		if err := json.Unmarshal(raw, &pending); err != nil {
			return nil, err
		}
		move, err := finishInstructionBackup(userDir, pending)
		if move != nil {
			moved = append(moved, *move)
		}
		if err != nil {
			return moved, err
		}
	} else if !errors.Is(readErr, os.ErrNotExist) {
		return nil, readErr
	}
	list, diagnostics := Load(o)
	loaded := map[string]bool{}
	for _, sk := range list {
		loaded[backupPathKey(sk.Path)] = true
		loaded[backupPathKey(canonical(sk.Path))] = true
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		dir := filepath.Join(userDir, entry.Name())
		document := filepath.Join(dir, "SKILL.md")
		info, statErr := os.Lstat(document)
		if errors.Is(statErr, os.ErrNotExist) {
			continue
		}
		if statErr != nil {
			return moved, statErr
		}
		if !info.Mode().IsRegular() || loaded[backupPathKey(document)] || loaded[backupPathKey(canonical(document))] {
			continue
		}
		name := entry.Name()
		if data, readErr := os.ReadFile(document); readErr == nil {
			fields, _ := parseFrontmatter(string(data))
			if fields["name"] != "" {
				name = fields["name"]
			}
		}
		issue := BackupIssue{"SKILL_NOT_LOADABLE", "技能无法加载，请检查 SKILL.md 和 description"}
		for _, diagnostic := range diagnostics {
			if diagnostic.Kind == "collision" && backupPathKey(canonical(diagnostic.Path)) == backupPathKey(canonical(document)) {
				issue = BackupIssue{"SKILL_NAME_COLLISION", fmt.Sprintf("技能名称 %q 已被其他技能占用，上传的技能无法加载", name)}
				break
			}
		}
		pending := pendingBackup{Timestamp: timestamp, Move: BackupMove{Name: name, ID: entry.Name(), Issues: []BackupIssue{issue}}}
		if err := writeBackupJSON(pendingPath, pending); err != nil {
			return moved, err
		}
		move, err := finishInstructionBackup(userDir, pending)
		if move != nil {
			moved = append(moved, *move)
		}
		if err != nil {
			return moved, err
		}
	}
	return moved, writeBackupJSON(filepath.Join(backups, "cleanup-v1.json"), map[string]string{"timestamp": timestamp})
}

func finishInstructionBackup(userDir string, pending pendingBackup) (*BackupMove, error) {
	move := pending.Move
	if move.ID == "" || filepath.Base(move.ID) != move.ID || move.ID == "." || move.ID == ".." {
		return nil, errors.New("invalid Skill backup directory")
	}
	parent := filepath.Dir(userDir)
	if err := prepareBackupDirectory(parent, "skill-backups", pending.Timestamp, "skills"); err != nil {
		return nil, err
	}
	backups := filepath.Join(parent, "skill-backups")
	backupDir := filepath.Join(backups, pending.Timestamp)
	move.OriginalPath = filepath.Join(userDir, move.ID)
	move.BackupPath = filepath.Join(backupDir, "skills", move.ID)
	info, err := os.Lstat(move.OriginalPath)
	if errors.Is(err, os.ErrNotExist) {
		if _, err := os.Lstat(move.BackupPath); errors.Is(err, os.ErrNotExist) {
			return nil, os.Remove(filepath.Join(backups, ".cleanup-pending.json"))
		} else if err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	} else {
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return nil, errors.New("Skill backup requires a real user directory")
		}
		document, err := os.Lstat(filepath.Join(move.OriginalPath, "SKILL.md"))
		if err != nil || !document.Mode().IsRegular() {
			return nil, errors.New("Skill backup requires a regular SKILL.md")
		}
		if _, err := os.Lstat(move.BackupPath); !errors.Is(err, os.ErrNotExist) {
			return nil, errors.New("Skill backup destination already exists or is unreadable")
		}
		if err := os.Chmod(move.OriginalPath, info.Mode().Perm()|0700); err != nil {
			return nil, err
		}
		if err := os.Rename(move.OriginalPath, move.BackupPath); err != nil {
			return nil, errors.Join(err, os.Chmod(move.OriginalPath, info.Mode().Perm()))
		}
		if err := os.Chmod(move.BackupPath, info.Mode().Perm()); err != nil {
			return &move, err
		}
	}
	// Record only completed moves. The private intent survives a crash between
	// rename and this manifest write, without exposing backups to the loader.
	manifest := filepath.Join(backupDir, "moved.json")
	var records []BackupMove
	if raw, err := readBackupJSON(manifest); err == nil {
		if err := json.Unmarshal(raw, &records); err != nil {
			return &move, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return &move, err
	}
	found := false
	for _, record := range records {
		found = found || record.OriginalPath == move.OriginalPath
	}
	if !found {
		records = append(records, move)
	}
	if err := writeBackupJSON(manifest, records); err != nil {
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

func backupPathKey(path string) string {
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	return filepath.Clean(path)
}

func writeBackupJSON(path string, value any) error {
	raw, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".cleanup-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(raw); err == nil {
		err = f.Sync()
	}
	err = errors.Join(err, f.Close())
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
