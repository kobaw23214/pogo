// Package buildinfo exposes metadata injected through Go linker -X flags at
// github.com/yosukeno/pogo/internal/buildinfo.Version, .Commit, and .BuiltAt.
// Release Docker builds pass POGO_VERSION (for example v26.12.1-rc.1, the day of
// the build, Beijing time, and after rc which build of that day it is),
// POGO_COMMIT (the Git commit hash), and POGO_BUILT_AT (a UTC RFC3339 timestamp)
// as build arguments. Other builds keep the development version and empty
// commit and build time.
package buildinfo

import "strings"

// DevVersion is what a build outside the release (a trial instance, go build,
// go run) calls itself.
const DevVersion = "v1.0.0-dev"

// Version, Commit and BuiltAt are set by the linker: the release build passes
// vYY.M.D-rc.N, the full commit hash and a UTC RFC 3339 time. Read them
// through Current, which cleans them up.
var (
	Version = DevVersion
	Commit  = ""
	BuiltAt = ""
)

// Info is the build as the server reports it to a signed-in page.
type Info struct {
	Version string
	Commit  string
	BuiltAt string
}

// Current returns the build metadata with a usable version and a short,
// validated commit hash: 12 hex digits at most, nothing when the injected
// value is not a hash.
func Current() Info {
	version := strings.TrimSpace(Version)
	if version == "" {
		version = DevVersion
	}
	return Info{
		Version: version,
		Commit:  shortCommit(Commit),
		BuiltAt: strings.TrimSpace(BuiltAt),
	}
}

func shortCommit(commit string) string {
	if len(commit) < 7 || len(commit) > 40 {
		return ""
	}
	for _, c := range commit {
		if !('0' <= c && c <= '9' || 'a' <= c && c <= 'f' || 'A' <= c && c <= 'F') {
			return ""
		}
	}
	if len(commit) > 12 {
		return commit[:12]
	}
	return commit
}
