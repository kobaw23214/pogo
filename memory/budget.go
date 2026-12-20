package memory

import (
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
)

const (
	// AgentBudgetBytes keeps an Agent's entire memory within one consolidation
	// call (the host's consolidateMemoryBudget is 48000 characters).
	AgentBudgetBytes   = 40 << 10
	AgentMaxNotes      = 60
	HistoryBudgetBytes = 4 * AgentBudgetBytes
)

var ErrAgentBudgetExceeded = errors.New("memory_budget_exceeded")

// Usage counts top-level, non-hidden regular Markdown files, including their
// frontmatter. History, directories and symbolic links do not count.
func Usage(root string) (bytes int64, notes int, err error) {
	handle, err := OpenDir(root)
	if os.IsNotExist(err) {
		return 0, 0, nil
	}
	if err != nil {
		return 0, 0, err
	}
	defer handle.Close()
	files, err := budgetFiles(handle)
	for _, f := range files {
		bytes += f.Size()
	}
	return bytes, len(files), err
}

func budgetFiles(handle *os.Root) ([]os.FileInfo, error) {
	dir, err := handle.Open(".")
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	entries, err := dir.ReadDir(-1)
	if err != nil {
		return nil, err
	}
	var out []os.FileInfo
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") || !strings.HasSuffix(e.Name(), ".md") {
			continue
		}
		info, err := handle.Lstat(e.Name())
		if err != nil {
			return nil, err
		}
		if info.Mode().IsRegular() {
			out = append(out, info)
		}
	}
	return out, nil
}

type TrimResult struct {
	Bytes   int64
	Notes   int
	Removed []string
	// Reason explains why protected notes still exceed the budget.
	Reason string
}

// Trim serializes with note writers, archives the oldest unprotected notes and
// removes them until both limits are met. It never follows a note symlink.
// An optional host check runs under the lock before any files are opened.
func Trim(root string, before ...func() error) (TrimResult, error) {
	unlock := LockNoteRoot(root)
	defer unlock()
	result := TrimResult{}
	if len(before) > 0 && before[0] != nil {
		if err := before[0](); err != nil {
			return result, err
		}
	}
	handle, err := OpenDir(root)
	if os.IsNotExist(err) {
		return result, nil
	}
	if err != nil {
		return result, err
	}
	defer handle.Close()
	files, err := budgetFiles(handle)
	if err != nil {
		return result, err
	}
	result.Notes = len(files)
	for _, f := range files {
		result.Bytes += f.Size()
	}
	sort.Slice(files, func(i, j int) bool {
		if !files[i].ModTime().Equal(files[j].ModTime()) {
			return files[i].ModTime().Before(files[j].ModTime())
		}
		return files[i].Name() < files[j].Name()
	})
	for _, f := range files {
		if result.Bytes <= AgentBudgetBytes && result.Notes <= AgentMaxNotes {
			return result, nil
		}
		if strings.HasPrefix(f.Name(), "pref-") {
			continue
		}
		file, err := handle.Open(f.Name())
		if err != nil {
			return result, err
		}
		// Only the frontmatter is needed to protect a manual note, even one
		// larger than the managed note size limit.
		header, err := io.ReadAll(io.LimitReader(file, MaxManagedNoteBytes*2))
		file.Close()
		if err != nil {
			return result, err
		}
		meta, _ := splitNoteFrontmatter(string(header))
		manual := false
		for _, line := range strings.Split(meta, "\n") {
			key, value, _ := strings.Cut(line, ":")
			manual = manual || (strings.TrimSpace(key) == "origin" && strings.TrimSpace(value) == OriginManual)
		}
		if manual {
			continue
		}
		if f.Size() > HistoryBudgetBytes || !snapshotNote(handle, f.Name()) {
			return result, fmt.Errorf("cannot archive memory note %s; left in place", f.Name())
		}
		if err := handle.Remove(f.Name()); err != nil {
			return result, err
		}
		result.Bytes -= f.Size()
		result.Notes--
		result.Removed = append(result.Removed, f.Name())
	}
	if result.Bytes > AgentBudgetBytes || result.Notes > AgentMaxNotes {
		result.Reason = "protected manual notes and preferences exceed the Agent memory budget"
	}
	return result, nil
}
