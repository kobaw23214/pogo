package webservice

import (
	"context"
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"
	"unicode/utf8"
)

// Where a step finds its volumes.
const (
	buildSourceDir = "/src"
	buildCacheDir  = "/cache" // the service's own, kept between builds
	buildDepsDir   = "/deps"  // the site's, read only
	buildTempDir   = "/tmp"   // on disk, and programs in it may be executed

	maxBuildSteps = 20
	buildPids     = 512
)

// A toolchain is the build image of the registry entry for its language: "java"
// is that of java-web, in the version that is built for, or, for a step in
// another language than the profile's, of its first usable entry.
func toolchainProfile(toolchain string) string { return toolchain + "-web" }

// toolchainEnv says where a toolchain keeps what it downloads and compiles. None
// of it is a secret: a build has none.
var toolchainEnv = map[string]map[string]string{
	"go": {
		"GOCACHE": buildCacheDir + "/go-build", "GOMODCACHE": buildCacheDir + "/go-mod", "GOPATH": buildCacheDir + "/go",
		"GOTOOLCHAIN": "local", "GOFLAGS": "-buildvcs=false", "CGO_ENABLED": "0",
	},
	"java": {
		// The image's MAVEN_CONFIG would be taken for arguments by a project's
		// own wrapper script.
		"MAVEN_CONFIG": "",
	},
	"node": {
		// Only what npm itself knows: it complains about anything else.
		"npm_config_cache":           buildCacheDir + "/npm",
		"npm_config_update_notifier": "false", "npm_config_fund": "false", "npm_config_audit": "false",
	},
	"python": {
		"PIP_CACHE_DIR": buildCacheDir + "/pip", "PIP_DISABLE_PIP_VERSION_CHECK": "1", "PIP_BREAK_SYSTEM_PACKAGES": "1",
		"PYTHONDONTWRITEBYTECODE": "1",
	},
}

// offlineEnv says that there is no network, so that a toolchain says what it
// misses instead of waiting for it.
var offlineEnv = map[string]map[string]string{
	"go": {"GOPROXY": "off"}, "java": {"MAVEN_ARGS": "-o"}, "node": {"npm_config_offline": "true"}, "python": {"PIP_NO_INDEX": "1"},
}

// buildEnv is the whole environment of a step beyond its image's own. tail says
// that the site has dependencies of its own, proxy that the step has the
// dependency proxy.
func buildEnv(step BuildStep, index int, tail, proxy bool) []string {
	env := map[string]string{"HOME": buildTempDir, "TMPDIR": buildTempDir, "LANG": "C.UTF-8"}
	maps.Copy(env, toolchainEnv[step.Toolchain])
	if proxy {
		maps.Copy(env, proxyEnv(step, index))
	} else {
		maps.Copy(env, offlineEnv[step.Toolchain])
	}
	if step.Toolchain == "java" {
		// The mvn script gives MAVEN_ARGS to Maven before the step's own, so
		// that a step may name another repository.
		env["MAVEN_ARGS"] += " -Dmaven.repo.local=" + buildCacheDir + "/m2 -Dstyle.color=never"
		if tail {
			// What the site has is read first and never written; what is missing
			// there is the service's own.
			env["MAVEN_ARGS"] += " -Dmaven.repo.local.tail=" + buildDepsDir + "/maven"
		}
	}
	list := make([]string, 0, len(env))
	for name, value := range env {
		list = append(list, name+"="+value)
	}
	slices.Sort(list)
	return list
}

// buildImage checks an entry's build image and returns its ID. The reason says
// why the entry cannot build; the error is only that Docker could not be asked.
// Nothing is asked of the image but that it is the pinned one: what runs in it
// is untrusted anyway, and no part of the runner does.
func (r *DockerRunner) buildImage(ctx context.Context, e profileEntry) (id, reason string, err error) {
	if e.BuildImage == "" {
		return "", "no build image is configured", nil
	}
	if len(e.BuildCommands) == 0 {
		return "", "no build_commands are listed", nil
	}
	image, err := r.image(ctx, e.BuildImage)
	if statusIs(err, 404) {
		return "", "build image " + e.BuildImage + " is not present on this Docker host", nil
	}
	if err != nil {
		return "", "", err
	}
	if e.Arch != "" && image.Architecture != "" && image.Architecture != e.Arch {
		return "", fmt.Sprintf("build image is built for %s, not %s", image.Architecture, e.Arch), nil
	}
	return image.ID, "", nil
}

// dependenciesMissing: Docker would make an empty volume of that name.
func (r *DockerRunner) dependenciesMissing(ctx context.Context) (string, error) {
	if r.opts.DependenciesVolume == "" {
		return "", nil
	}
	err := r.request(ctx, "GET", "/volumes/"+r.opts.DependenciesVolume, nil, nil)
	if statusIs(err, 404) {
		return "the dependencies volume " + r.opts.DependenciesVolume + " does not exist on this Docker host", nil
	}
	return "", err
}

// toolchains resolves the images of a build's steps, and checks what they run. A
// build without steps has none, but it must be one that can be started too.
func (r *DockerRunner) toolchains(ctx context.Context, req BuildRequest) (map[string]string, error) {
	main, err := r.findProfile(Spec{Profile: req.Profile, Version: req.Version})
	if err != nil {
		return nil, err
	}
	// What cannot be started is not built either.
	_, reason, err := r.programs(ctx, main)
	if err != nil {
		reason = "its run image could not be inspected"
	}
	if reason != "" {
		return nil, main.unavailable(reason)
	}
	images := map[string]string{}
	entries := map[string]profileEntry{}
	for i, step := range req.Steps {
		e, known := entries[step.Toolchain]
		if !known {
			var id string
			if e, id, err = r.toolchain(ctx, main, step.Toolchain); err != nil {
				return nil, err
			}
			entries[step.Toolchain], images[step.Toolchain] = e, id
		}
		if !slices.Contains(e.BuildCommands, step.Argv[0]) {
			return nil, Fail("PROFILE_UNAVAILABLE", fmt.Sprintf("step %d: the %s toolchain runs one of: %s", i+1, step.Toolchain, strings.Join(e.BuildCommands, ", ")))
		}
	}
	return images, nil
}

func (r *DockerRunner) toolchain(ctx context.Context, main profileEntry, name string) (profileEntry, string, error) {
	profile := toolchainProfile(name)
	var candidates []profileEntry
	if main.Profile == profile {
		candidates = []profileEntry{main}
	} else {
		for _, e := range r.registry() {
			if e.Profile == profile {
				candidates = append(candidates, e)
			}
		}
	}
	refused := Fail("PROFILE_UNAVAILABLE", "the "+name+" toolchain is not one of this runner's: "+strings.Join(r.toolchainNames(), ", "))
	for i, e := range candidates {
		id, reason, err := r.buildImage(ctx, e)
		if err != nil {
			reason = "its build image could not be inspected"
		}
		if reason == "" {
			return e, id, nil
		}
		if i == 0 {
			refused = Fail("PROFILE_UNAVAILABLE", e.title()+" cannot build: "+reason)
		}
	}
	return profileEntry{}, "", refused
}

func (r *DockerRunner) toolchainNames() []string {
	var names []string
	for _, e := range r.registry() {
		name := strings.TrimSuffix(e.Profile, "-web")
		if e.BuildImage != "" && !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	return names
}

// checkSteps are the rules for the steps themselves, whoever runs them.
func checkSteps(steps []BuildStep, purpose string) error {
	if len(steps) == 0 && purpose == purposeTest {
		return Fail("INVALID_ARGUMENT", "a test has at least one step")
	}
	if len(steps) > maxBuildSteps {
		return Fail("INVALID_ARGUMENT", fmt.Sprintf("a build has at most %d steps", maxBuildSteps))
	}
	for i, step := range steps {
		invalid := func(format string, args ...any) error {
			return Fail("INVALID_ARGUMENT", fmt.Sprintf("step %d: ", i+1)+fmt.Sprintf(format, args...))
		}
		if !profileName.MatchString(toolchainProfile(step.Toolchain)) {
			return invalid("toolchain must be a name like java")
		}
		if len(step.Argv) == 0 || len(step.Argv) > 128 || step.Argv[0] == "" {
			return invalid("a command needs at least its program")
		}
		for _, arg := range step.Argv {
			if len(arg) > 16384 || strings.ContainsRune(arg, 0) || !utf8.ValidString(arg) {
				return invalid("invalid argument")
			}
		}
		if step.Workdir != "" && !insideProject(step.Workdir) {
			return invalid("workdir must be a directory inside the project")
		}
		if step.Report != "" && (purpose != purposeTest || !validPattern(step.Report)) {
			return invalid("report is a pattern of files under workdir, and only of a test step")
		}
	}
	return nil
}

func insideProject(name string) bool {
	return len(name) <= maxSourcePath && utf8.ValidString(name) && !strings.ContainsAny(name, "\x00\\") && !path.IsAbs(name) &&
		path.Clean(name) != ".." && !strings.HasPrefix(path.Clean(name), "../")
}

// validPattern: "*" and "?" inside a name, "**" for any number of directories;
// every other character stands for itself.
func validPattern(pattern string) bool {
	if pattern == "" || !insideProject(pattern) {
		return false
	}
	return !slices.Contains(strings.Split(pattern, "/"), "..")
}

func checkArtifactSpec(spec *ArtifactSpec) error {
	if spec == nil || len(spec.Include) == 0 || len(spec.Include) > 100 {
		return Fail(CodeArtifactInvalid, "artifact.include must list 1 to 100 patterns of the files to keep")
	}
	for _, pattern := range spec.Include {
		if !validPattern(pattern) {
			return Fail(CodeArtifactInvalid, fmt.Sprintf("artifact.include: %q is not a pattern of files inside the project", shorten(pattern)))
		}
	}
	if spec.Entry != "" && !validPattern(spec.Entry) {
		return Fail(CodeArtifactInvalid, fmt.Sprintf("artifact.entry: %q is not a pattern of files inside the project", shorten(spec.Entry)))
	}
	return nil
}

func shorten(text string) string {
	if len(text) > 200 {
		text = text[:200] + "…"
	}
	return strings.ToValidUTF8(text, "�")
}
