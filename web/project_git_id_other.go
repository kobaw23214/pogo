//go:build !unix && !windows

package web

import "os"

func projectGitDirID(*os.Root) (string, error) { return "", nil }
