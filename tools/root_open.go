package tools

import (
	"errors"
	"os"
	"syscall"
)

// scopedOpen opens rel beneath root for reading: a regular file or, with
// directory, a directory, and nothing else. For the files the host keeps
// beneath a handle of its own: the result store and its retention, the
// background shells' logs.
func scopedOpen(root *os.Root, rel string, directory bool) (*os.File, error) {
	// Nonblocking open prevents a file swapped to a FIFO from hanging before
	// the descriptor's own Stat can reject it. Never stat a pathname then rely
	// on that result to establish the type of a subsequently opened descriptor.
	f, err := root.OpenFile(rel, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err != nil || (directory && !info.IsDir()) || (!directory && !info.Mode().IsRegular()) {
		f.Close()
		return nil, errors.New("scoped file operation requires a regular file or the requested directory")
	}
	return f, nil
}
