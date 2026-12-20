package protocol

import (
	"regexp"
	"strings"
)

var applicationName = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_. -]{0,63}$`)

// Workspace entries are process labels from the local inventory. Resolution
// to a unique live window is performed again on the client, never by a PID
// or path supplied by the host. Case variants may not alias two entries.
func ValidWorkspace(names []string) bool {
	if len(names) < 2 || len(names) > 4 {
		return false
	}
	seen := map[string]bool{}
	for _, name := range names {
		key := strings.ToLower(name)
		if !applicationName.MatchString(name) || strings.HasSuffix(name, " ") || seen[key] {
			return false
		}
		seen[key] = true
	}
	return true
}
