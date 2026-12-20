//go:build unix

package webunit

import (
	"os"
	"syscall"
)

// takeLock holds an exclusive lock on the store for as long as the file stays
// open. It ends with the process, however that ends.
func takeLock(f *os.File) error { return syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) }

func syncDir(name string) error { return syncFile(name) }
