// Package workspacepaths defines the workspace names reserved by the Pogo host.
// These rules describe storage and visibility, not permission to open a file.
package workspacepaths

import (
	"io/fs"
	"path"
	"strings"
	"unicode"
)

const (
	UploadsDir       = ".pogo/uploads"
	LegacyUploadsDir = "uploads"
)

// NativeGitExcludes is the local ignore policy for system files. Git patterns
// without a slash also apply in nested Agent and session workspaces.
var NativeGitExcludes = []string{".pogo", ".pogo-*"}

func IsSystemComponent(name string) bool {
	name = strings.ToLower(strings.TrimRight(name, ". "))
	return name == ".pogo" || strings.HasPrefix(name, ".pogo-")
}

// SplitUpload accepts only the exact, workspace-relative spelling of a file
// below either attachment root. Callers decide separately how to handle .cache.
func SplitUpload(name string) (string, bool) {
	if !validRelative(name) {
		return "", false
	}
	for _, root := range []string{UploadsDir, LegacyUploadsDir} {
		if rel, ok := strings.CutPrefix(name, root+"/"); ok {
			return rel, true
		}
	}
	return "", false
}

func validRelative(name string) bool {
	return name != "." && len(name) <= 4096 && fs.ValidPath(name) && path.Clean(name) == name &&
		!strings.ContainsAny(name, "\\:") && strings.IndexFunc(name, unicode.IsControl) < 0
}
