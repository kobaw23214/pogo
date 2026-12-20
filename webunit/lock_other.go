//go:build !unix

package webunit

import "os"

// A standing service needs a runner and a gateway reached over private
// sockets, which is Unix; elsewhere the store only has to compile.
func takeLock(*os.File) error { return nil }

// A directory cannot be flushed on its own outside Unix.
func syncDir(string) error { return nil }
