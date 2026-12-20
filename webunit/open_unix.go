//go:build unix

package webunit

import (
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

// openPlain opens a file without waiting: one that was replaced by a pipe
// since it was listed is found out by the caller instead of being waited for.
func openPlain(root *os.Root, name string) (*os.File, error) {
	return root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
}

// os.Root.Rename deliberately rejects even an empty destination directory.
// Both names are basenames in the same held parent. Unix renameat atomically
// accepts an empty directory and refuses a file, symlink, or nonempty one.
func installCopyDirectory(root *os.Root, parent, source, dest string) error {
	dir, err := root.OpenFile(parent, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	defer dir.Close()
	return unix.Renameat(int(dir.Fd()), source, int(dir.Fd()), dest)
}
