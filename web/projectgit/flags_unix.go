//go:build unix

package projectgit

import "syscall"

// A racing rename to a FIFO must not block the request before fstat.
const readFlags = syscall.O_RDONLY | syscall.O_NONBLOCK | syscall.O_NOFOLLOW
