//go:build !linux && !darwin

package webdeps

import (
	"os"
	"path/filepath"
)

func lockDir(dir string) (*os.File, error) {
	return os.OpenFile(filepath.Join(dir, "lock"), os.O_RDWR|os.O_CREATE, 0o600)
}

func syncDisks() {}

func freeBytes(string) (int64, bool) { return 0, false }

func diskFull(error) bool { return false }
