package skillruntime

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"time"
)

// Usability is the single-Skill selection result. SkillProblem distinguishes
// content to quarantine from failures that a deployment change can resolve.
type Usability struct {
	Usable       bool
	SkillProblem bool
	Issues       []SelectionIssue
}

var issuePrefix = regexp.MustCompile(`^([A-Z][A-Z0-9_]+): `)

func (s *Service) SkillUsability(id string) Usability {
	plan, err := s.PlanSelection(Selection{SkillIDs: []string{id}})
	out := Usability{Usable: err == nil && plan.Ready, Issues: append([]SelectionIssue{}, plan.Issues...)}
	// Platform failures belong to the archive only on a supported deployment.
	_, supported := localPlatformSpec(s.executionPlatform())
	if supported && s.platformState().issue == nil {
		for _, issue := range plan.Issues {
			if issue.Code == "UNSUPPORTED_PLATFORM" {
				out.SkillProblem = true
			}
		}
	}
	if err != nil {
		issue := SelectionIssue{Code: "SELECTION_INVALID", Message: err.Error()}
		var memory *MemoryBudgetError
		var selection *selectionError
		var execution *ExecutionError
		switch {
		case errors.As(err, &memory):
			issue.Code = "MEMORY_BUDGET_EXCEEDED"
		case errors.As(err, &selection):
			issue.Code = selection.code
			if selection.code == "REVOKED" {
				issue.Message = "此技能版本已停用，请上传新的版本。"
			}
			out.SkillProblem = true
		case errors.As(err, &execution):
			issue.Code, issue.Message = execution.Code, execution.Message
			out.SkillProblem = true
		default:
			if match := issuePrefix.FindStringSubmatch(err.Error()); match != nil {
				issue.Code = match[1]
			}
			issue.Message = fmt.Errorf("技能包没有通过校验：%w", err).Error()
			out.SkillProblem = true
		}
		out.Issues = append(out.Issues, issue)
	}
	return out
}

// CheckArchive installs into an isolated, short-lived catalog. No package code
// runs and neither the live catalog nor its installed versions are modified.
func (s *Service) CheckArchive(archive string) (out Usability, err error) {
	if _, err := confinedPath(s.Root, archive); err != nil {
		return out, err
	}
	info, err := os.Lstat(archive)
	if err != nil {
		return out, err
	}
	if !info.Mode().IsRegular() {
		return out, errors.New("技能上传文件必须是普通文件")
	}
	checks := filepath.Join(s.Root, ".skill-checks")
	if err := os.MkdirAll(checks, 0700); err != nil {
		return out, err
	}
	if info, err := os.Lstat(checks); err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return out, errors.New("技能预检目录不可用")
	}
	entries, err := os.ReadDir(checks)
	if err != nil {
		return out, err
	}
	for _, entry := range entries {
		if info, err := entry.Info(); err == nil && info.ModTime().Before(time.Now().Add(-24*time.Hour)) {
			if err := removeCheckTree(filepath.Join(checks, entry.Name())); err != nil {
				return out, err
			}
		}
	}
	dir, err := os.MkdirTemp(checks, "check-*")
	if err != nil {
		return out, err
	}
	defer func() { err = errors.Join(err, removeCheckTree(dir)) }()
	check, err := NewManagementService(dir)
	if err != nil {
		return out, err
	}
	check.Executor, check.ExecutionIssue, check.ExecutionIssueCode, check.platform = s.Executor, s.ExecutionIssue, s.ExecutionIssueCode, s.platform
	staged := filepath.Join(dir, "archive.zip")
	if err := os.Link(archive, staged); err != nil {
		if err := copyCheckArchive(archive, staged); err != nil {
			return out, err
		}
	}
	installed, err := check.ImportFile(staged)
	if err != nil {
		return out, err
	}
	return check.SkillUsability(PackageSkillID(installed.Ref)), nil
}

func copyCheckArchive(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	return errors.Join(err, out.Close())
}

// Sealed installations need owner permissions restored before recursive
// removal. WalkDir never follows child links or changes their targets.
func removeCheckTree(root string) error {
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return nil
		}
		if entry.IsDir() {
			return os.Chmod(path, 0700)
		}
		// Unlinking needs a writable parent; chmod would also change the
		// original staged archive when this file is a hard link.
		return nil
	})
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	return os.RemoveAll(root)
}
