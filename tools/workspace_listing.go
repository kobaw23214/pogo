package tools

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"

	"github.com/yosukeno/pogo/internal/workspacepaths"
)

// Count only the current level. Never descend into memory or read cache files
// to answer a question about a project. Old uploads/ may also hold project files.
type workspaceCounts struct {
	Files       int `json:"files"`
	Directories int `json:"directories"`
	System      int `json:"system_directories"`
}

// add returns whether this entry belongs in the project listing.
func (n *workspaceCounts) add(name string) bool {
	switch {
	case !strings.HasSuffix(name, "/"):
		n.Files++
	case workspacepaths.IsSystemComponent(strings.TrimSuffix(name, "/")):
		n.System++
		return false
	default:
		n.Directories++
	}
	return true
}

// For optional subdirectories, stay inside cwd even if full access is enabled.
// Refuse links at every level, and keep the same held roots and memory fence
// as the original listing. An unavailable directory is not proof of emptiness.
func workspaceChildren(ops fileOps, cwd, rel string) ([]fs.DirEntry, error) {
	dir := cwd
	for _, part := range strings.Split(rel, "/") {
		dir = filepath.Join(dir, part)
		st, err := ops.Lstat(dir)
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		if err != nil || !st.IsDir() {
			return nil, fs.ErrPermission
		}
	}
	if _, err := resolve(cwd, rel); err != nil {
		return nil, err
	}
	return ops.ReadDir(dir)
}

func uploadSummary(ops fileOps, cwd string) string {
	children, err := workspaceChildren(ops, cwd, workspacepaths.UploadsDir)
	if err != nil {
		return "附件区无法确认"
	}
	files, dirs := 0, 0
	for _, item := range children {
		if item.Name() == ".cache" {
			continue
		}
		switch {
		case item.IsDir():
			dirs++
		case item.Type().IsRegular():
			files++
		default:
			return "附件区含未检查的条目"
		}
	}
	if dirs == 0 && files == 0 {
		return ".pogo/uploads/ 附件区暂无文件"
	}
	return fmt.Sprintf(".pogo/uploads/ 顶层有 %d 个文件、%d 个目录", files, dirs)
}

// Keep the original entry lines, limit and counts intact. ZIP listings and
// user projects outside this workspace never acquire host-directory labels.
func (l *dirListing) describeWorkspace(ops fileOps, cwd, dir string, access *FileAccess) {
	if access == nil || access.Workspace == nil || l.limited {
		return
	}
	switch filepath.Clean(dir) {
	case filepath.Clean(cwd):
		var n workspaceCounts
		for _, name := range l.names {
			n.add(name)
		}
		if n.System == 0 && !slices.Contains(l.names, "uploads/") {
			return
		}
		l.note = fmt.Sprintf("本层有 %d 个项目文件、%d 个项目目录、%d 个 Pogo 系统目录。", n.Files, n.Directories, n.System)
		if slices.Contains(l.names, ".pogo/") {
			l.note += ".pogo/ 由 Pogo 管理，" + uploadSummary(ops, cwd) + "。"
		}
		if slices.Contains(l.names, "uploads/") {
			l.note += "uploads/ 可能含旧版附件及普通项目文件。"
		}
	case filepath.Join(cwd, ".pogo"):
		l.note = "Pogo 管理目录。memory/ 存放记忆，uploads/ 存放用户附件，doc-updates/ 存放文档历史。"
	case filepath.Join(cwd, workspacepaths.UploadsDir):
		l.note = "用户附件目录。.cache/ 是元数据，非附件。"
	case filepath.Join(cwd, ".pogo", "memory"):
		l.note = "Pogo 记忆目录，笔记不计作项目文件。"
	}
}

func (l dirListing) withNote(result Result) Result {
	if l.note != "" {
		note := "\n\n[工作区概览] " + l.note
		if len(result.Text)+len(note) <= MaxBytes {
			result.Text += note
		}
	}
	return result
}
