package webservice

import (
	"context"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/yosukeno/pogo/webdeps"
)

// What a build that failed did not get from the dependency proxy, and what it
// could take instead (docs/design/web-deps-offline.md). The proxy keeps what
// builds did not get, with the address of who asked and when. While a build's
// steps run they have an address of their own on their network with the proxy
// (Build.StepAddress), so that what this build missed is what the proxy noted
// for that address then. Where a tool finds no version that fits what it was
// asked for, it asks the proxy for nothing that is not there: npm and pnpm
// without a lock file, and pip. What they say about it at the end of their
// output is read too.

const (
	// MissingAbsent: neither the cache nor the base library has it, and there is
	// no repository to get it from.
	MissingAbsent = "absent"
	// MissingNoMatch: the tool found no version that fits what was asked for.
	MissingNoMatch = "no-match"

	maxMissing     = 20 // that a run keeps
	keptVersions   = 20 // of each, that a run keeps; the page shows fewer, and so is the Agent told
	missingTimeout = 20 * time.Second
	// The proxy's clock and the runner's are the host's; what a step asked for
	// is noted while it runs.
	missingMargin = 2 * time.Second
)

// DependencyIndex is the dependency proxy, as far as the manager asks it;
// *webdeps.Client is one.
type DependencyIndex interface {
	Problems(ctx context.Context, client string, since time.Time) ([]webdeps.Problem, error)
	Versions(ctx context.Context, request webdeps.VersionsRequest) (webdeps.Versions, error)
}

// MissingDependency is a dependency that a build did not get, and the versions
// of it that builds here get instead.
type MissingDependency struct {
	Kind string `json:"kind"` // maven, go, pypi or npm
	// Name as the kind names packages: groupId:artifactId, a module's path, a
	// project's or a package's name. Of a proxy that cannot say, what was asked
	// for.
	Name string `json:"name"`
	// Version: what the build asked for; where a tool found none that fits, what
	// it was asked for, which may be a range.
	Version string `json:"version,omitempty"`
	// Path: what the build asked the dependency proxy for, which a list of misses
	// has; none where a tool found no version that fits.
	Path string `json:"path,omitempty"`
	// Reason: MissingAbsent, MissingNoMatch, or the proxy's code of a failure of
	// the repository (webdeps.Problem.Code).
	Reason string `json:"reason"`
	// Available are the versions that builds get here, releases first and each
	// the newest first; nil where the proxy cannot tell.
	Available     *[]webdeps.AvailableVersion `json:"available,omitempty"`
	MoreAvailable int                         `json:"more_available,omitempty"`
}

var (
	pipNoMatch = regexp.MustCompile(`(?m)(?:No matching distribution found for|Could not find a version that satisfies the requirement) ([A-Za-z0-9][A-Za-z0-9._-]*)(?:\[[^\]\s]*\])?([^\s;(]*)`)
	npmNoMatch = regexp.MustCompile(`(?m)No matching version found for ((?:@[A-Za-z0-9._~-]+/)?[A-Za-z0-9._~-]+)@(\S+)`)
	// What builds ask for besides what they need: checksums and signatures,
	// which the proxy makes of what it gives out, the lists of plugins of
	// Maven's two groups of them, and Go's checksum database.
	missNoise = regexp.MustCompile(`(\.(md5|sha1|sha256|sha512|asc)$)|(^/maven/org/(apache/maven/plugins|codehaus/mojo)/maven-metadata\.xml$)|(^/go/sumdb/)|(\.\.\.$)`)
)

// findMissing is what a part of a run that failed did not get. There is none
// without a dependency proxy. python is the version of the build's Python,
// where it is known, by which PyPI's files that fit are told apart.
func (m *Manager) findMissing(ctx context.Context, build Build, excerpt, python string) []MissingDependency {
	index := m.options.Dependencies
	if index == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, missingTimeout)
	defer cancel()
	var found []MissingDependency
	if from, to := stepsWindow(build.Steps); build.StepAddress != "" && !from.IsZero() {
		if problems, err := index.Problems(ctx, build.StepAddress, from.Add(-missingMargin)); err == nil {
			found = missedOf(problems, to.Add(missingMargin))
		}
	}
	found = append(found, toolMisses(excerpt)...)
	if len(found) == 0 {
		return nil
	}
	found = found[:min(len(found), webdeps.MaxVersionQueries)]
	withVersions(ctx, index, found, python)
	return keptMisses(found)
}

// stepsWindow is from when the first step began to when the last ended, or
// until now for one that has not.
func stepsWindow(steps []BuildStepState) (from, to time.Time) {
	for _, step := range steps {
		if step.StartedAt.IsZero() {
			continue
		}
		if from.IsZero() || step.StartedAt.Before(from) {
			from = step.StartedAt
		}
		end := step.FinishedAt
		if end.IsZero() {
			end = time.Now()
		}
		if end.After(to) {
			to = end
		}
	}
	return from, to
}

// missedOf is what the proxy noted until then, the earliest first, each path
// once.
func missedOf(problems []webdeps.Problem, until time.Time) []MissingDependency {
	var out []MissingDependency
	seen := map[string]bool{}
	for i := len(problems) - 1; i >= 0; i-- {
		p := problems[i]
		kind := string(p.Kind)
		if p.At.After(until) || p.Code == webdeps.ProblemStale || !slices.Contains(webdeps.Kinds, p.Kind) || !strings.HasPrefix(p.Path, "/"+kind+"/") || missNoise.MatchString(p.Path) || seen[kind+" "+p.Path] {
			continue
		}
		seen[kind+" "+p.Path] = true
		reason := p.Code
		if reason == webdeps.ProblemNotConfigured {
			reason = MissingAbsent
		}
		out = append(out, MissingDependency{Kind: kind, Path: p.Path, Reason: reason})
	}
	return out
}

// toolMisses is what npm, pnpm and pip said they found no version for.
func toolMisses(text string) []MissingDependency {
	var out []MissingDependency
	add := func(kind, name, version string) {
		if !slices.ContainsFunc(out, func(d MissingDependency) bool { return d.Kind == kind && d.Name == name }) {
			out = append(out, MissingDependency{Kind: kind, Name: name, Version: version, Reason: MissingNoMatch})
		}
	}
	for _, m := range pipNoMatch.FindAllStringSubmatch(text, -1) {
		version := m[2]
		if exact, ok := strings.CutPrefix(version, "=="); ok && !strings.HasPrefix(exact, "=") {
			version = exact
		}
		add(string(webdeps.PyPI), m[1], version)
	}
	for _, m := range npmNoMatch.FindAllStringSubmatch(text, -1) {
		add(string(webdeps.NPM), m[1], strings.TrimRight(m[2], ".,;:'\""))
	}
	return out
}

// withVersions names what was missed as the proxy does, and adds the versions
// that there are. Of a proxy that cannot say, a miss is named by its path.
func withVersions(ctx context.Context, index DependencyIndex, found []MissingDependency, python string) {
	queries := make([]webdeps.PackageQuery, len(found))
	for i, d := range found {
		if d.Path != "" {
			queries[i] = webdeps.PackageQuery{Kind: webdeps.Kind(d.Kind), Path: d.Path}
		} else {
			queries[i] = webdeps.PackageQuery{Kind: webdeps.Kind(d.Kind), Name: d.Name}
		}
	}
	answer, err := index.Versions(ctx, webdeps.VersionsRequest{Packages: queries, Target: webdeps.Target{Python: python}})
	if err != nil || len(answer.Packages) != len(found) {
		answer = webdeps.Versions{Packages: make([]webdeps.PackageVersions, len(found))}
	}
	for i := range found {
		p, d := answer.Packages[i], &found[i]
		if p.Name == "" {
			if d.Name == "" {
				d.Name = strings.TrimPrefix(d.Path, "/"+d.Kind+"/")
			}
			continue
		}
		d.Name = p.Name
		if d.Version == "" {
			d.Version = p.Version
		}
		versions := slices.Clone(p.Versions[:min(len(p.Versions), keptVersions)])
		if versions == nil {
			versions = []webdeps.AvailableVersion{}
		}
		d.Available, d.MoreAvailable = &versions, p.More+max(0, len(p.Versions)-keptVersions)
	}
}

// keptMisses is each package and version once, as it was first asked for: a
// version's pom and its jar are one miss, and what a tool said of a package
// that the proxy noted adds its version.
func keptMisses(found []MissingDependency) []MissingDependency {
	var out []MissingDependency
	for _, d := range found {
		i := slices.IndexFunc(out, func(o MissingDependency) bool {
			return o.Kind == d.Kind && o.Name == d.Name && (o.Version == d.Version || d.Reason == MissingNoMatch && o.Version == "")
		})
		switch {
		case i < 0:
			out = append(out, d)
		case out[i].Version == "":
			out[i].Version = d.Version
		}
	}
	return out[:min(len(out), maxMissing)]
}
