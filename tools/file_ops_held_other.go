//go:build !unix

package tools

import (
	"io/fs"
	"os"
)

// Without directory handles that hold (os.Root is weaker here, and there is
// no command boundary to run beside), the file tools work by path.
func newHeldOps(string, []string, *FileAccess) fileOps { return nil }

func openDirBeneath(dir, _ string, _ bool) (*os.Root, error) { return os.OpenRoot(dir) }

func mkdirAllBeneath(dir, _ string, _ bool, perm fs.FileMode) error { return os.MkdirAll(dir, perm) }
