//go:build linux || darwin

package webegress

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
)

// lockDir is held until the file is closed, which the end of the process does.
func lockDir(dir string) (*os.File, error) {
	f, err := os.OpenFile(filepath.Join(dir, "lock"), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, errors.New("another gateway has it")
		}
		return nil, err
	}
	return f, nil
}
