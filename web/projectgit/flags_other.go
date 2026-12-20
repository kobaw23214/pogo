//go:build !unix

package projectgit

import "os"

const readFlags = os.O_RDONLY
