//go:build !unix

package webunit

import (
	"os"
	"path/filepath"
)

func openPlain(root *os.Root, name string) (*os.File, error) { return root.Open(name) }

func installCopyDirectory(root *os.Root, parent, source, dest string) error {
	return root.Rename(filepath.Join(parent, source), filepath.Join(parent, dest))
}
