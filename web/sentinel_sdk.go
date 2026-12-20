package web

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/yosukeno/pogo/sentinelsdk"
	"github.com/yosukeno/pogo/tools"
)

const sentinelSDKGuide = `Import Watcher and event from the adjacent pogo_watch.py. Implement the prepared entry for your source.
Use checkpoint() to save progress and emit() to report events. See docs/sentinels.md for the protocol and recovery rules.`

const sentinelSDKVersionConflict = "pogo_watch.py 与当前 SDK 版本不一致（可能是旧版或内容改动）；准备操作不会覆盖已有文件。请保留业务代码与已确认进度，在新目录准备并测试当前 SDK 后显式替换注册。旧封存版本不会自动升级或重置游标"

// prepareSDK only publishes constant helper/template files. It does not open
// the event store or grant execution/network rights. Identity remains host-bound.
func (b *sentinelToolBackend) prepareSDK(ctx context.Context, req tools.WatchRequest) (any, error) {
	if err := b.m.validateSentinelWorkspace(b.workspace); err != nil {
		return nil, err
	}
	canonical, err := filepath.EvalSymlinks(b.workspace)
	if err != nil || canonical != b.workspace {
		return nil, errors.New("哨兵工作区路径已变化或包含符号链接")
	}
	before, err := os.Lstat(b.workspace)
	if err != nil || !before.IsDir() || before.Mode()&os.ModeSymlink != 0 {
		return nil, errors.New("哨兵工作区必须是原绑定目录")
	}
	root, err := os.OpenRoot(b.workspace)
	if err != nil {
		return nil, err
	}
	actual, err := root.Stat(".")
	if err != nil || !os.SameFile(before, actual) {
		root.Close()
		return nil, errors.New("哨兵工作区已改变，请重新检查")
	}
	parent, err := sentinelSDKDirectory(root, filepath.Dir(req.ScriptPath))
	root.Close()
	if err != nil {
		return nil, err
	}
	defer parent.Close()
	entry := filepath.Base(req.ScriptPath)
	// Preflight both destinations before publishing either one. All existing
	// files are preserved, including a conflicting/tampered helper.
	if _, err = sentinelSDKExisting(parent, entry, nil); err != nil {
		return nil, err
	}
	source := sentinelsdk.Source()
	if _, err = sentinelSDKExisting(parent, sentinelsdk.FileName, source); err != nil {
		return nil, err
	}
	starter, err := sentinelsdk.Starter(req.Mode)
	if err != nil {
		return nil, err
	}
	sdkCreated, err := sentinelSDKPublish(ctx, parent, sentinelsdk.FileName, source, true)
	if err != nil {
		return nil, err
	}
	entryCreated, err := sentinelSDKPublish(ctx, parent, entry, starter, false)
	if err != nil {
		return nil, err
	}
	if exists, err := sentinelSDKExisting(parent, sentinelsdk.FileName, source); err != nil {
		return nil, err
	} else if !exists {
		return nil, errors.New("SDK 文件已变化，请重试准备")
	}
	if exists, err := sentinelSDKExisting(parent, entry, nil); err != nil {
		return nil, err
	} else if !exists {
		return nil, errors.New("业务入口已变化，请重试准备")
	}
	return map[string]any{
		"sdk_version": sentinelsdk.Version, "sdk_path": filepath.ToSlash(filepath.Join(filepath.Dir(req.ScriptPath), sentinelsdk.FileName)),
		"script_path": req.ScriptPath, "mode": req.Mode, "sdk_created": sdkCreated, "entry_created": entryCreated,
		"documentation": sentinelSDKGuide, "registered": false, "enabled": false,
	}, nil
}

// Walk with directory handles. Root confines access but also permits symlinks
// inside itself, so explicitly refuse aliases at every level as well.
func sentinelSDKDirectory(root *os.Root, relative string) (*os.Root, error) {
	current, err := root.OpenRoot(".")
	if err != nil {
		return nil, err
	}
	for _, part := range strings.Split(relative, string(filepath.Separator)) {
		if part == "" || part == "." || part == ".." {
			current.Close()
			return nil, errors.New("SDK 需要独立的工作区子目录")
		}
		before, err := current.Lstat(part)
		if errors.Is(err, os.ErrNotExist) {
			if err = current.Mkdir(part, 0700); err != nil && !errors.Is(err, os.ErrExist) {
				current.Close()
				return nil, err
			}
			before, err = current.Lstat(part)
		}
		if err != nil || !before.IsDir() || before.Mode()&os.ModeSymlink != 0 {
			current.Close()
			return nil, errors.New("SDK 目录不可为符号链接或普通文件")
		}
		next, err := current.OpenRoot(part)
		if err != nil {
			current.Close()
			return nil, err
		}
		actual, statErr := next.Stat(".")
		after, afterErr := current.Lstat(part)
		current.Close()
		if statErr != nil || afterErr != nil || after.Mode()&os.ModeSymlink != 0 || !os.SameFile(before, actual) || !os.SameFile(before, after) {
			next.Close()
			return nil, errors.New("SDK 目录已变化，请重试")
		}
		current = next
	}
	return current, nil
}

func sentinelSDKExisting(root *os.Root, name string, expected []byte) (bool, error) {
	before, err := root.Lstat(name)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !before.Mode().IsRegular() || before.Mode()&os.ModeSymlink != 0 {
		return false, fmt.Errorf("%s 必须是普通文件，不能使用符号链接", name)
	}
	file, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return false, err
	}
	defer file.Close()
	actual, err := file.Stat()
	if err != nil || !actual.Mode().IsRegular() || !os.SameFile(before, actual) {
		return false, fmt.Errorf("%s 已变化，请重试", name)
	}
	if expected != nil {
		if actual.Size() != int64(len(expected)) {
			return false, errors.New(sentinelSDKVersionConflict)
		}
		data, err := io.ReadAll(io.LimitReader(file, int64(len(expected))+1))
		if err != nil {
			return false, err
		}
		if !bytes.Equal(data, expected) {
			return false, errors.New(sentinelSDKVersionConflict)
		}
	}
	return true, nil
}

// Publish complete files with a no-replace hard link. Rename would clobber an
// entry another writer created after our check. A failed second publication
// leaves a valid helper in place for an idempotent retry, never rolls it back.
func sentinelSDKPublish(ctx context.Context, root *os.Root, name string, data []byte, sdk bool) (bool, error) {
	var expected []byte
	if sdk {
		expected = data
	}
	if exists, err := sentinelSDKExisting(root, name, expected); exists || err != nil {
		return false, err
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	temp := ".pogo-sdk-prepare-" + rand.Text()
	file, err := root.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return false, err
	}
	defer root.Remove(temp)
	if _, err = file.Write(data); err == nil {
		err = file.Sync()
	}
	info, statErr := file.Stat()
	closeErr := file.Close()
	if err != nil {
		return false, err
	}
	if statErr != nil {
		return false, statErr
	}
	if closeErr != nil {
		return false, closeErr
	}
	if err = ctx.Err(); err != nil {
		return false, err
	}
	if err = root.Link(temp, name); err != nil {
		if errors.Is(err, os.ErrExist) {
			var exists bool
			exists, err = sentinelSDKExisting(root, name, expected)
			if err == nil && !exists {
				err = fmt.Errorf("%s 已变化，请重试准备", name)
			}
		}
		return false, err
	}
	published, err := root.Lstat(name)
	if err != nil || !published.Mode().IsRegular() || !os.SameFile(info, published) {
		return false, fmt.Errorf("%s 发布期间发生变化，请检查后重试", name)
	}
	directory, err := root.Open(".")
	if err != nil {
		return false, err
	}
	err = directory.Sync()
	directory.Close()
	return true, err
}
